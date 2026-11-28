package httpapi

import (
	"context"
	"fmt"
	"strings"

	"github.com/mrhollen/ravn/internal/domain"
)

// --- actors ------------------------------------------------------------------

// actorDTO is the wire form of domain.Actor: {"type":"human|agent","name":...}.
type actorDTO struct {
	Type string `json:"type"`
	Name string `json:"name"`
}

func toActor(a *domain.Actor) *actorDTO {
	if a == nil {
		return nil
	}
	return &actorDTO{Type: string(a.Type), Name: a.Name}
}

// --- owner enrichment (multi-user epic T4) ---------------------------------------

// fillOwners resolves a SET of created_by identity ids into owner actor rows in ONE
// batched lookup (IdentityResolver.GetByIds — no N+1), and fills the Owner pointer
// on every row that carries a known creator. Rows whose id is unknown or whose
// identity was deleted keep their CreatedBy string and simply omit Owner (display
// metadata degrades, it never errors the request). A nil resolver (shared-token /
// off deployments) makes this a no-op — legacy responses stay byte-identical.
func (a *App) fillOwners(ctx context.Context, get func(int) string, set func(int, *actorDTO), rows int) error {
	if a.Identity == nil || rows == 0 {
		return nil
	}
	ids := make([]domain.ID, 0, rows)
	seen := make(map[domain.ID]struct{}, rows)
	for i := 0; i < rows; i++ {
		idStr := get(i)
		if idStr == "" {
			continue
		}
		id := domain.ID(idStr)
		if _, dup := seen[id]; dup {
			continue
		}
		seen[id] = struct{}{}
		ids = append(ids, id)
	}
	if len(ids) == 0 {
		return nil
	}
	resolved, err := a.Identity.GetByIds(ctx, ids)
	if err != nil {
		return fmt.Errorf("resolve created-by owners: %w", err)
	}
	for i := 0; i < rows; i++ { // one map hit per row; missing entries omit Owner
		idStr := get(i)
		if idStr == "" {
			continue
		}
		if id, ok := resolved[domain.ID(idStr)]; ok {
			set(i, &actorDTO{Type: string(id.Kind), Name: id.Name})
		}
	}
	return nil
}

// fillTaskOwners batch-fills Owner on task summary rows (list/board/create/detail).
func (a *App) fillTaskOwners(ctx context.Context, out []taskSummaryDTO) error {
	return a.fillOwners(ctx, func(i int) string { return out[i].CreatedBy }, func(i int, o *actorDTO) { out[i].Owner = o }, len(out))
}

// fillProjectOwners batch-fills Owner on project rows (list/get/create/update).
func (a *App) fillProjectOwners(ctx context.Context, out []projectDTO) error {
	return a.fillOwners(ctx, func(i int) string { return out[i].CreatedBy }, func(i int, o *actorDTO) { out[i].Owner = o }, len(out))
}

// statusCountDTO carries per-status open task counts (GET /projects rows and
// the board snapshot). All three canonical statuses are always present, zero
// when empty.
type statusCountDTO struct {
	Todo  int `json:"todo"`
	Doing int `json:"doing"`
	Done  int `json:"done"`
}

func toCounts(m map[domain.Status]int64) statusCountDTO {
	return statusCountDTO{
		Todo:  int(m[domain.StatusTodo]),
		Doing: int(m[domain.StatusDoing]),
		Done:  int(m[domain.StatusDone]),
	}
}

// --- request bodies ----------------------------------------------------------------

// actorInput is the self-declared acting identity every mutation carries
// (single-tenant MVP; the name is the lease/ownership key). Name is required;
// Type is optional and defaults to "human" when omitted — a bare name from a
// browser or curl is usually human, while agents should send type="agent"
// explicitly. An empty name or an unknown type fails with domain.ErrInvalid
// (→ 400).
type actorInput struct {
	Type string `json:"type"`
	Name string `json:"name"`
}

func (a actorInput) toDomain() (domain.Actor, error) {
	name := strings.TrimSpace(a.Name)
	if name == "" {
		return domain.Actor{}, fmt.Errorf("%w: actor.name is required", domain.ErrInvalid)
	}
	t := a.Type
	if t == "" {
		t = string(domain.ActorHuman) // default when the type is omitted (see doc above)
	}
	at := domain.ActorType(t)
	if !at.Valid() {
		return domain.Actor{}, fmt.Errorf(
			"%w: actor.type must be %q or %q, got %q", domain.ErrInvalid, domain.ActorHuman, domain.ActorAgent, t)
	}
	return domain.Actor{Type: at, Name: name}, nil
}
