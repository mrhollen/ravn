package httpapi

import (
	"encoding/json"

	"github.com/mrhollen/ravn/internal/domain"
)

// --- realtime events ---------------------------------------------------------

// realtimeEventDTO is the compact payload streamed over SSE to subscribers.
// It carries task_id, kind, status, timestamp, and metadata so UI clients
// can immediately update their views or patch locally without full polling.
type realtimeEventDTO struct {
	EventID   string    `json:"event_id,omitempty"`
	ProjectID string    `json:"project_id,omitempty"`
	TaskID    string    `json:"task_id,omitempty"`
	Kind      string    `json:"kind"`
	Status    string    `json:"status,omitempty"`
	Actor     *actorDTO `json:"actor,omitempty"`
	Timestamp string    `json:"timestamp"`
}

func toRealtimeEventDTO(e domain.Event) realtimeEventDTO {
	dto := realtimeEventDTO{
		EventID:   string(e.ID),
		Kind:      string(e.Kind),
		Timestamp: rfc3339(e.At),
	}
	if e.ProjectID != nil {
		dto.ProjectID = string(*e.ProjectID)
	}
	if e.TaskID != nil {
		dto.TaskID = string(*e.TaskID)
	}
	if e.Actor.Name != "" || e.Actor.Type != "" {
		dto.Actor = toActor(&e.Actor)
	}
	dto.Status = extractEventStatus(e)
	return dto
}

func extractEventStatus(e domain.Event) string {
	if e.After != "" {
		var m map[string]any
		if err := json.Unmarshal([]byte(e.After), &m); err == nil {
			if s, ok := m["status"].(string); ok && s != "" {
				return s
			}
		}
	}
	switch e.Kind {
	case domain.EventClaimed:
		return "doing"
	case domain.EventReleased:
		return "todo"
	case domain.EventCreated:
		if e.TaskID != nil {
			return "todo"
		}
	}
	return ""
}

// openCodeStartReq is the optional body for POST /tasks/{id}/opencode/start.
type openCodeStartReq struct {
	Agent   *string `json:"agent"`
	Model   *string `json:"model"`
	Variant *string `json:"variant"`
}

// openCodeStartResponse is POST /tasks/{id}/opencode/start response body.
type openCodeStartResponse struct {
	SessionID  string `json:"session_id"`
	SessionURL string `json:"session_url"`
	Agent      string `json:"agent,omitempty"`
	Model      string `json:"model,omitempty"`
	Variant    string `json:"variant,omitempty"`
}

type openCodeAgentOptionDTO struct {
	Name    string `json:"name"`
	Mode    string `json:"mode,omitempty"`
	Model   string `json:"model,omitempty"` // "providerID/modelID" if agent has a default model
	Variant string `json:"variant,omitempty"`
}

type openCodeModelOptionDTO struct {
	Ref          string   `json:"ref"` // provider.ID + "/" + modelID
	ProviderID   string   `json:"provider_id"`
	ProviderName string   `json:"provider_name,omitempty"`
	ModelID      string   `json:"model_id"`
	ModelName    string   `json:"model_name,omitempty"`
	Variants     []string `json:"variants"` // sorted keys of Variants map; []string{} when empty, never null
}

type openCodeOptionsResponse struct {
	Reachable       bool                     `json:"reachable"`
	ResolvedAgent   string                   `json:"resolved_agent"`
	ResolvedModel   string                   `json:"resolved_model"`
	ResolvedVariant string                   `json:"resolved_variant"`
	Agents          []openCodeAgentOptionDTO `json:"agents"`
	Models          []openCodeModelOptionDTO `json:"models"`
}
