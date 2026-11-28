package httpapi

// This file carries the slice-3b routes: the claim lease lifecycle
// (claim/release/heartbeat), collaboration and evidence (typed comments,
// replace-on-write notes, acceptance-criteria toggles, artifact attachments)
// and task relations (add/remove). Responses stay compact — summary rows for
// tasks, single-row DTOs for child collections — consistent with slice 3a.
