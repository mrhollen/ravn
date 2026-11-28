package application

import (
	"context"
	"errors"
	"fmt"
	"sort"

	"github.com/mrhollen/ravn/internal/domain"
)

// FindDuplicateCandidates is the advisory duplicate check behind create_task's
// warnings[] (ARCHITECTURE §4 "duplicate warning on create", slice 2D2b). It
// returns up to `limit` open (not done, not archived) tasks of projectID whose
// titles look similar to `title`, most similar first. Matching is deliberately
// simple and deterministic — NO new DB migration, NO FTS (Tier 2): the port's
// OpenTitles capability fetches EVERY open task's title in the project (a
// titles-only read — no full rows are materialized), then a lightweight in-Go
// scorer ranks them on domain.TitleSimilarity's 0–3 scale:
//
//  1. both titles are normalized (lowercased + trimmed);
//  2. similarity scores 0–3, computed on token SETS, never byte strings —
//     3: normalized-equal; 2: whole-token containment either direction (every
//     significant token of one title is a WHOLE token of the other — "ui"
//     does not match "build suite"); 1: at least half of the query's
//     significant tokens (non-stopword alphanumeric runs) also occur in the
//     candidate; 0: not returned;
//  3. candidates rank score DESC, then ID ASC (deterministic), and are capped
//     at `limit` (default 5 when limit <= 0).
//
// The SCAN is complete — every open task of the project is considered,
// whatever its position in canonical order; only the RETURNED advisory list is
// bounded. Each surviving top-N ID is hydrated with a Get inside the same unit
// of work so the returned rows carry full summary fields (the advisory's JSON
// shape is unchanged); a survivor that vanished between scan and hydration
// (completed or archived) is dropped silently — this read is advisory only.
// This is a NON-BLOCKING advisory read — it never fails a create; callers
// surface hits as warnings ("possible_duplicate:<id>"). The task just created
// for this title is NOT excluded here (this method cannot know its ID):
// callers surfacing warnings for a fresh create must drop the entry matching
// that task's own ID first — otherwise the new row would warn about itself.
func (s *Tasks) FindDuplicateCandidates(ctx context.Context, projectID domain.ID, title string, limit int) ([]domain.Task, error) {
	if projectID.IsZero() {
		return nil, fmt.Errorf("%w: project id is required", domain.ErrInvalid)
	}
	if limit <= 0 {
		limit = defaultDuplicateLimit
	} else if limit > maxDuplicateLimit {
		limit = maxDuplicateLimit
	}

	qNorm := domain.NormalizeTitle(title)
	qTokens := domain.SignificantTokens(qNorm)

	var out []domain.Task
	var r Repos
	err := s.uow.Run(ctx, &r, func() error {
		titles, lerr := r.Tasks.OpenTitles(ctx, projectID) // ALL open tasks — titles only, unbounded
		if lerr != nil {
			return lerr
		}

		type scored struct {
			score int
			id    domain.ID
		}
		cands := make([]scored, 0)
		for _, tt := range titles {
			candNorm := domain.NormalizeTitle(tt.Title)
			sc := domain.TitleSimilarity(qNorm, candNorm, qTokens, domain.SignificantTokens(candNorm))
			if sc > 0 {
				cands = append(cands, scored{score: sc, id: tt.ID})
			}
		}

		sort.Slice(cands, func(i, j int) bool {
			if cands[i].score != cands[j].score {
				return cands[i].score > cands[j].score
			}
			return cands[i].id < cands[j].id // deterministic tie-break (ULIDs sort by creation time)
		})
		if len(cands) > limit {
			cands = cands[:limit]
		}

		out = make([]domain.Task, 0, len(cands))
		for _, c := range cands {
			t, gerr := r.Tasks.Get(ctx, c.id) // hydrate the full row for the summary JSON shape
			if errors.Is(gerr, domain.ErrNotFound) {
				continue // completed/archived between scan and read: advisory only, drop silently
			}
			if gerr != nil {
				return gerr
			}
			out = append(out, t)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}
