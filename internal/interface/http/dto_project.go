package httpapi

import (
	"github.com/mrhollen/ravn/internal/domain"
)

// --- projects ------------------------------------------------------------------

// projectDTO is the wire form of domain.Project.
type projectDTO struct {
	ID                string `json:"id"`
	Name              string `json:"name"`
	Description       string `json:"description,omitempty"`
	OpenCodeServerURL string `json:"opencode_server_url,omitempty"`
	OpenCodeDirectory string `json:"opencode_directory,omitempty"`
	OpenCodeModel     string `json:"opencode_model,omitempty"`
	OpenCodeAgent     string `json:"opencode_agent,omitempty"`
	OpenCodeVariant   string `json:"opencode_variant,omitempty"`
	Archived          bool   `json:"archived"`
	CreatedAt         string `json:"created_at"`
	UpdatedAt         string `json:"updated_at"`

	// CreatedBy/Owner (multi-user epic T4) — same rules as task rows: omitted on
	// legacy/unattributed projects, Owner batch-filled by App.fillProjectOwners.
	CreatedBy string    `json:"created_by,omitempty"`
	Owner     *actorDTO `json:"owner,omitempty"`
}

func toProject(p domain.Project) projectDTO {
	dto := projectDTO{
		ID:                p.ID.String(),
		Name:              p.Name,
		Description:       p.Description,
		OpenCodeServerURL: p.OpenCodeServerURL,
		OpenCodeDirectory: p.OpenCodeDirectory,
		OpenCodeModel:     p.OpenCodeModel,
		OpenCodeAgent:     p.OpenCodeAgent,
		OpenCodeVariant:   p.OpenCodeVariant,
		Archived:          p.Archived,
		CreatedAt:         rfc3339(p.CreatedAt),
		UpdatedAt:         rfc3339(p.UpdatedAt),
	}
	if p.CreatedBy != nil { // legacy rows (NULL) omit the field entirely
		dto.CreatedBy = string(*p.CreatedBy)
	}
	return dto
}

// projectRowDTO is one GET /projects row: the project plus its per-status open
// task counts (ARCHITECTURE §5: "rows + per-status task counts").
type projectRowDTO struct {
	projectDTO
	TaskCounts statusCountDTO `json:"task_counts"`
}

// projectHealthDTO carries per-project operational health metrics for
// GET /api/v1/projects/overview. Every field is always present (zeros never
// omitted).
type projectHealthDTO struct {
	ActiveClaims   int    `json:"active_claims"`
	ExpiredClaims  int    `json:"expired_claims"`
	Stalled        int    `json:"stalled"`
	NeedsAttention int    `json:"needs_attention"`
	LastActivityAt string `json:"last_activity_at"`
}

// projectOverviewRowDTO is one GET /api/v1/projects/overview row: the project
// fields plus per-status open task counts and health rollup signals.
type projectOverviewRowDTO struct {
	projectDTO
	TaskCounts statusCountDTO   `json:"task_counts"`
	Health     projectHealthDTO `json:"health"`
}

// createProjectReq is POST /projects. Name is required (empty → 400 from the
// use case).
type createProjectReq struct {
	Actor       actorInput `json:"actor"`
	Name        string     `json:"name"`
	Description string     `json:"description"`
}

// updateProjectReq is PUT /projects/{id}. Pointer semantics: nil = unchanged;
// at least one field must be present (the use case rejects an empty update).
type updateProjectReq struct {
	Actor             actorInput `json:"actor"`
	Name              *string    `json:"name"`
	Description       *string    `json:"description"`
	OpenCodeServerURL *string    `json:"opencode_server_url"`
	OpenCodeDirectory *string    `json:"opencode_directory"`
	OpenCodeModel     *string    `json:"opencode_model"`
	OpenCodeAgent     *string    `json:"opencode_agent"`
	OpenCodeVariant   *string    `json:"opencode_variant"`
	Archived          *bool      `json:"archived"`
}
