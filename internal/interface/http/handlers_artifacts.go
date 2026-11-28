package httpapi

import (
	"encoding/json"
	"fmt"
	"io"
	"mime"
	"net/http"
	"os"
	"path/filepath"
	"strings"

	"github.com/mrhollen/ravn/internal/domain"
)

// --- artifacts -----------------------------------------------------------------------

const maxArtifactUploadSize = 10 << 20 // 10MB

var fallbackMimeTypes = map[string]string{
	".png":  "image/png",
	".jpg":  "image/jpeg",
	".jpeg": "image/jpeg",
	".gif":  "image/gif",
	".webp": "image/webp",
	".svg":  "image/svg+xml",
	".bmp":  "image/bmp",
	".ico":  "image/x-icon",
	".avif": "image/avif",
	".pdf":  "application/pdf",
	".txt":  "text/plain; charset=utf-8",
	".log":  "text/plain; charset=utf-8",
	".json": "application/json",
	".csv":  "text/csv",
	".md":   "text/markdown; charset=utf-8",
	".html": "text/html",
	".htm":  "text/html",
	".js":   "text/javascript",
	".mp4":  "video/mp4",
	".webm": "video/webm",
	".mp3":  "audio/mpeg",
	".wav":  "audio/wav",
	".zip":  "application/zip",
	".tar":  "application/x-tar",
	".gz":   "application/gzip",
}

func isSafeImageContentType(ct string) bool {
	switch ct {
	case "image/png", "image/jpeg", "image/gif", "image/webp", "image/bmp", "image/x-icon", "image/avif":
		return true
	default:
		return false
	}
}

func isSafeInlineContentType(ct string) bool {
	switch ct {
	case "image/png", "image/jpeg", "image/gif", "image/webp", "image/bmp", "image/x-icon", "image/avif":
		return true
	case "video/mp4", "video/webm", "video/ogg":
		return true
	case "audio/mpeg", "audio/wav", "audio/ogg", "audio/aac", "audio/flac":
		return true
	case "application/pdf":
		return true
	default:
		return false
	}
}

func isMediaExt(ext string) bool {
	switch strings.ToLower(ext) {
	case ".mp4", ".webm", ".ogg", ".mov", ".mp3", ".wav", ".aac", ".flac", ".m4a", ".pdf":
		return true
	default:
		return false
	}
}

func isImageExt(ext string) bool {
	switch strings.ToLower(ext) {
	case ".png", ".jpg", ".jpeg", ".gif", ".webp", ".bmp", ".ico", ".avif", ".svg":
		return true
	default:
		return false
	}
}

func cleanExt(ext string) string {
	ext = strings.ToLower(strings.TrimSpace(ext))
	if ext == "" || ext == "." {
		return ""
	}
	if !strings.HasPrefix(ext, ".") {
		ext = "." + ext
	}
	for i := 1; i < len(ext); i++ {
		c := ext[i]
		if !((c >= '0' && c <= '9') || (c >= 'a' && c <= 'z')) {
			return ""
		}
	}
	return ext
}

func validArtifactID(id string) bool {
	baseID := strings.TrimSuffix(id, filepath.Ext(id))
	if len(baseID) != 26 {
		return false
	}
	for i := 0; i < len(baseID); i++ {
		c := baseID[i]
		if !((c >= '0' && c <= '9') || (c >= 'A' && c <= 'Z') || (c >= 'a' && c <= 'z')) {
			return false
		}
	}
	return true
}

func detectMimeType(ext string, r io.ReadSeeker) string {
	if ext != "" {
		if ct, ok := fallbackMimeTypes[ext]; ok {
			return ct
		}
		if ct := mime.TypeByExtension(ext); ct != "" {
			return ct
		}
	}
	if r != nil {
		buf := make([]byte, 512)
		n, err := r.Read(buf)
		_, _ = r.Seek(0, io.SeekStart)
		if n > 0 && (err == nil || err == io.EOF) {
			return http.DetectContentType(buf[:n])
		}
	}
	return "application/octet-stream"
}

func findArtifactFile(artifactsDir, id string) (string, error) {
	baseID := strings.TrimSuffix(id, filepath.Ext(id))
	pattern := filepath.Join(artifactsDir, baseID+".*")
	matches, err := filepath.Glob(pattern)
	if err == nil && len(matches) > 0 {
		return matches[0], nil
	}
	exact := filepath.Join(artifactsDir, baseID)
	if fi, err := os.Stat(exact); err == nil && !fi.IsDir() {
		return exact, nil
	}
	return "", nil
}

// handleAttachArtifact → POST /api/v1/tasks/{id}/artifacts. Evidence attach:
// typed kind + ref (URL or filesystem path) + optional one-line summary, OR
// multipart/form-data simple file upload.
// Append-only with one `artifact-added` event in the same unit of work;
// child-row rule — no task version bump. 201 fresh artifact; bad kind or empty
// ref → 400; unknown task → 404.
func (a *App) handleAttachArtifact(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	// T4 scoping gate — placed BEFORE the multipart dispatch so both artifact-
	// creation paths (JSON attach and file upload) are gated identically.
	if _, ok := a.gateTask(w, r, declaredName(r), id, domain.OpWrite); !ok {
		return
	}

	ct := r.Header.Get("Content-Type")
	mediaType, _, _ := mime.ParseMediaType(ct)
	if mediaType == "multipart/form-data" {
		a.handleUploadArtifact(w, r, id)
		return
	}

	var req artifactReq
	if !decodeJSON(w, r, &req) {
		return
	}
	actor, err := req.Actor.toDomain()
	if err != nil {
		writeAppError(w, err, "task", id)
		return
	}
	actor = a.authoritativeActor(ctx, actor) // T4: credential principals act as themselves (spoof prevention)
	art, err := a.Artifacts.Attach(ctx, actor, id, domain.ArtifactKind(req.Kind), req.Ref, req.Summary)
	if err != nil {
		writeAppError(w, err, "task", id) // bad kind / empty ref → 400; unknown task → 404
		return
	}
	writeJSON(w, http.StatusCreated, toArtifact(art))
}

func (a *App) handleUploadArtifact(w http.ResponseWriter, r *http.Request, taskID domain.ID) {
	ctx := r.Context()

	// Enforce max upload size limit
	r.Body = http.MaxBytesReader(w, r.Body, maxArtifactUploadSize)
	if err := r.ParseMultipartForm(maxArtifactUploadSize); err != nil {
		writeJSONError(w, http.StatusBadRequest, map[string]any{
			"error":   ErrCodeInvalidInput,
			"message": "upload exceeds maximum size limit (10MB) or malformed multipart data",
		})
		return
	}

	file, header, err := r.FormFile("file")
	if err != nil {
		writeJSONError(w, http.StatusBadRequest, map[string]any{
			"error":   ErrCodeInvalidInput,
			"message": "missing file field in upload request",
		})
		return
	}
	defer file.Close()

	if header.Size == 0 {
		writeJSONError(w, http.StatusBadRequest, map[string]any{
			"error":   ErrCodeInvalidInput,
			"message": "uploaded file is empty",
		})
		return
	}

	// Read initial chunk to detect empty files even when client does not set header.Size
	buf := make([]byte, 512)
	n, readErr := file.Read(buf)
	if (readErr == io.EOF && n == 0) || (readErr == nil && n == 0) {
		writeJSONError(w, http.StatusBadRequest, map[string]any{
			"error":   ErrCodeInvalidInput,
			"message": "uploaded file is empty",
		})
		return
	}

	// Extract actor
	var actInput actorInput
	if rawActor := r.FormValue("actor"); rawActor != "" {
		if strings.HasPrefix(strings.TrimSpace(rawActor), "{") {
			_ = json.Unmarshal([]byte(rawActor), &actInput)
		} else {
			actInput.Name = rawActor
		}
	}
	if actInput.Name == "" {
		actInput.Name = r.FormValue("actor_name")
	}
	if actInput.Type == "" {
		actInput.Type = r.FormValue("actor_type")
	}
	actor, err := actInput.toDomain()
	if err != nil {
		writeAppError(w, err, "task", taskID)
		return
	}
	actor = a.authoritativeActor(ctx, actor) // T4: credential principals act as themselves (spoof prevention; gating already applied in handleAttachArtifact)

	// Kind and extension
	ext := cleanExt(filepath.Ext(header.Filename))
	kindStr := strings.TrimSpace(r.FormValue("kind"))
	var kind domain.ArtifactKind
	if kindStr == "" {
		if isImageExt(ext) {
			kind = domain.ArtifactScreenshot
		} else {
			kind = domain.ArtifactOther
		}
	} else {
		kind = domain.ArtifactKind(kindStr)
	}
	if !kind.Valid() {
		writeJSONError(w, http.StatusBadRequest, map[string]any{
			"error":   ErrCodeInvalidInput,
			"message": fmt.Sprintf("unknown artifact kind %q", kindStr),
		})
		return
	}

	summary := strings.TrimSpace(r.FormValue("summary"))
	if isMediaExt(ext) {
		if summary == "" && header.Filename != "" && header.Filename != "artifact.bin" {
			summary = header.Filename
		} else if summary != "" && header.Filename != "" && !strings.Contains(summary, ext) {
			summary = fmt.Sprintf("%s (%s)", summary, header.Filename)
		}
	} else if summary == "" && header.Filename != "" && header.Filename != "artifact.bin" {
		summary = header.Filename
	}

	if err := os.MkdirAll(a.ArtifactsDir, 0755); err != nil {
		writeJSONError(w, http.StatusInternalServerError, map[string]any{
			"error":   ErrCodeInternal,
			"message": "cannot create artifacts directory",
		})
		return
	}

	artifactID := a.Artifacts.NewID()
	storedFilename := artifactID.String() + ext
	destPath := filepath.Join(a.ArtifactsDir, storedFilename)

	dst, err := os.OpenFile(destPath, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0644)
	if err != nil {
		writeJSONError(w, http.StatusInternalServerError, map[string]any{
			"error":   ErrCodeInternal,
			"message": "failed to store artifact file",
		})
		return
	}

	if _, err := dst.Write(buf[:n]); err != nil {
		dst.Close()
		_ = os.Remove(destPath)
		writeJSONError(w, http.StatusInternalServerError, map[string]any{
			"error":   ErrCodeInternal,
			"message": "failed to write file content",
		})
		return
	}

	if _, err := io.Copy(dst, file); err != nil {
		dst.Close()
		_ = os.Remove(destPath)
		writeJSONError(w, http.StatusBadRequest, map[string]any{
			"error":   ErrCodeInvalidInput,
			"message": "failed reading upload content or exceeds maximum size limit",
		})
		return
	}
	_ = dst.Close()

	ref := "/artifacts/" + artifactID.String()
	art, err := a.Artifacts.AttachWithID(ctx, artifactID, actor, taskID, kind, ref, summary)
	if err != nil {
		_ = os.Remove(destPath)
		writeAppError(w, err, "task", taskID)
		return
	}

	writeJSON(w, http.StatusCreated, toArtifact(art))
}

// handleRemoveArtifact → DELETE /api/v1/tasks/{id}/artifacts/{artifact_id}
func (a *App) handleRemoveArtifact(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	taskID, ok := pathID(w, r)
	if !ok {
		return
	}
	artifactIDStr := r.PathValue("artifact_id")
	if !validArtifactID(artifactIDStr) {
		writeJSONError(w, http.StatusNotFound, map[string]any{
			"error":   ErrCodeNotFound,
			"message": "artifact not found",
		})
		return
	}
	artifactID := domain.ID(artifactIDStr)

	var req artifactRemoveReq
	if _, ok := decodeOptionalJSON(w, r, &req); !ok {
		return
	}
	actorIn, hasActor := extractActor(r, req.Actor)
	if !hasActor {
		writeJSONError(w, http.StatusBadRequest, map[string]any{
			"error":   ErrCodeInvalidInput,
			"message": `actor is required for artifact removal: send a JSON body with {"actor":{"name":"..."}}, X-Actor-Name header, or ?actor_name query parameter`,
		})
		return
	}
	actor, err := actorIn.toDomain()
	if err != nil {
		writeAppError(w, err, "task", taskID)
		return
	}

	// T4: artifact REMOVAL is a destructive op — membership mode demands
	// admin-or-better in the owning project (zero queries in default mode). The
	// acting actor is spoof-proofed so the audit event records who ACTUALLY did it.
	if _, ok := a.gateTask(w, r, actor.Name, taskID, domain.OpDestructive); !ok {
		return
	}
	actor = a.authoritativeActor(ctx, actor)

	removed, err := a.Artifacts.Remove(ctx, actor, taskID, artifactID)
	if err != nil {
		writeAppError(w, err, "task", taskID)
		return
	}

	// If stored file exists on disk, remove it as well (unreferenced stored file)
	if a.ArtifactsDir != "" && (strings.HasPrefix(removed.Ref, "/artifacts/") || strings.Contains(removed.Ref, artifactIDStr)) {
		if filePath, ferr := findArtifactFile(a.ArtifactsDir, artifactIDStr); ferr == nil && filePath != "" {
			_ = os.Remove(filePath)
		}
	}

	w.WriteHeader(http.StatusNoContent)
}

func (a *App) handleGetArtifact(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if !validArtifactID(id) {
		writeJSONError(w, http.StatusNotFound, map[string]any{
			"error":   ErrCodeNotFound,
			"message": "artifact not found",
		})
		return
	}

	// T4: serving an artifact file is an OpRead on its OWNING TASK. Membership
	// mode resolves that task through the artifact row (one lookup each) and gates
	// it; DEFAULT/global mode skips this block entirely — pure file serving with
	// zero DB queries, exactly as pre-T4. An orphaned file with no DB row is 404
	// under membership (no ownership to grant); under default mode the row was
	// never consulted and behavior is unchanged.
	if a.scopingActive() {
		ctx := r.Context()
		artID := domain.ID(id)
		art, gerr := a.Artifacts.Get(ctx, artID)
		if gerr != nil {
			writeJSONError(w, http.StatusNotFound, map[string]any{
				"error":   ErrCodeNotFound,
				"message": "artifact not found",
			})
			return
		}
		t, terr := a.Tasks.Get(ctx, art.TaskID)
		if terr != nil {
			writeJSONError(w, http.StatusNotFound, map[string]any{
				"error":   ErrCodeNotFound,
				"message": "artifact not found",
			})
			return
		}
		if !a.checkTask(w, r, declaredName(r), t, domain.OpRead) {
			return
		}
	}

	filePath, err := findArtifactFile(a.ArtifactsDir, id)
	if err != nil || filePath == "" {
		writeJSONError(w, http.StatusNotFound, map[string]any{
			"error":   ErrCodeNotFound,
			"message": "artifact not found",
		})
		return
	}

	// Path traversal guard
	cleanDir := filepath.Clean(a.ArtifactsDir)
	cleanPath := filepath.Clean(filePath)
	rel, err := filepath.Rel(cleanDir, cleanPath)
	if err != nil || strings.HasPrefix(rel, "..") || strings.Contains(rel, "/") || strings.Contains(rel, "\\") {
		writeJSONError(w, http.StatusNotFound, map[string]any{
			"error":   ErrCodeNotFound,
			"message": "artifact not found",
		})
		return
	}

	info, err := os.Stat(cleanPath)
	if err != nil || info.IsDir() {
		writeJSONError(w, http.StatusNotFound, map[string]any{
			"error":   ErrCodeNotFound,
			"message": "artifact not found",
		})
		return
	}

	f, err := os.Open(cleanPath)
	if err != nil {
		writeJSONError(w, http.StatusInternalServerError, map[string]any{
			"error":   ErrCodeInternal,
			"message": "failed to read artifact",
		})
		return
	}
	defer f.Close()

	ext := filepath.Ext(cleanPath)
	contentType := detectMimeType(ext, f)

	// Keep-it-safe headers:
	// 1. nosniff to prevent mime-sniffing exploits
	w.Header().Set("X-Content-Type-Options", "nosniff")

	// 2. Safe media (images, video, audio, PDF): inline
	//    Non-media (HTML, JS, text, etc.): attachment (force download, preventing execution on origin)
	if isSafeInlineContentType(contentType) {
		w.Header().Set("Content-Type", contentType)
		w.Header().Set("Content-Disposition", "inline")
	} else {
		w.Header().Set("Content-Type", contentType)
		w.Header().Set("Content-Disposition", fmt.Sprintf(`attachment; filename=%q`, filepath.Base(cleanPath)))
	}

	http.ServeContent(w, r, filepath.Base(cleanPath), info.ModTime(), f)
}
