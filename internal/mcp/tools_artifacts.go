package mcp

import (
	"bytes"
	"encoding/base64"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	mcpgo "github.com/mark3labs/mcp-go/mcp"
	mcpsrv "github.com/mark3labs/mcp-go/server"
	"github.com/mrhollen/ravn/internal/infrastructure/apiclient"
)

func registerAttachArtifact(s *mcpsrv.MCPServer, c Client, pol actorPolicy) {
	registerTool(s, c, toolDef{
		name: "attach_artifact",
		options: []mcpgo.ToolOption{
			mcpgo.WithDescription(
				"Attach a typed piece of evidence to a task: kind log | screenshot | command-output | trace | url | other. Provide either data_base64 (to upload binary data like images, video, audio, PDF, logs) or ref (a web URL or accessible server file path). When using data_base64, optional filename specifies the file extension for MIME detection. If data_base64 is provided (or ref is an accessible local file on the server), the file bytes are uploaded to the storage volume and ref becomes /artifacts/{id}. Returns the created artifact row (201). Append-only and NOT idempotent — after an error, check artifacts via get_task before re-attaching or you may duplicate. RECOMMENDED for verification: when your work includes running tests or verification commands, attach that evidence (kind \"command-output\", \"log\" or \"screenshot\") so a human can verify it — encouraged, never required." + actorHint),
			mcpgo.WithString("id", mcpgo.Required(),
				mcpgo.Description("Task ULID to attach the artifact to.")),
			mcpgo.WithString("kind", mcpgo.Required(), mcpgo.Enum("log", "screenshot", "command-output", "trace", "url", "other"),
				mcpgo.Description("Artifact kind.")),
			mcpgo.WithString("ref",
				mcpgo.Description("Web URL (http/https) or server filesystem path. Optional if data_base64 is provided. DO NOT pass local client filesystem paths here; use 'data_base64' to upload images and files so they render inline in the web UI.")),
			mcpgo.WithString("data_base64",
				mcpgo.Description("Base64-encoded file bytes (or data URI) to upload binary data like images (PNG, JPEG), video (MP4, WebM), audio (MP3, WAV), PDF, or logs. REQUIRED for screenshots and workspace test evidence files.")),
			mcpgo.WithString("filename",
				mcpgo.Description("Filename with extension (e.g. \"screenshot.png\", \"demo.mp4\", \"report.pdf\") to preserve file type for browser preview/playback when uploading with data_base64.")),
			mcpgo.WithString("summary",
				mcpgo.Description("Optional one-line description of what the artifact shows.")),
			actorProp(),
		},
		policy: &pol,
		invoke: func(h *toolHandler) (*mcpgo.CallToolResult, error) {
			id, res := h.toolID("id")
			if res != nil {
				return res, nil
			}
			ref := strings.TrimSpace(h.req.GetString("ref", ""))
			dataBase64 := strings.TrimSpace(h.req.GetString("data_base64", ""))
			filename := strings.TrimSpace(h.req.GetString("filename", ""))
			kind := strings.TrimSpace(h.req.GetString("kind", ""))
			summary := strings.TrimSpace(h.req.GetString("summary", ""))
			actor, actorErr := h.resolveActor()
			if actorErr != nil {
				return actorErr, nil
			}

			// Support data URI passed via ref if data_base64 was omitted
			if dataBase64 == "" && strings.HasPrefix(ref, "data:") {
				dataBase64 = ref
				ref = ""
			}

			if dataBase64 == "" && ref == "" {
				return mcpgo.NewToolResultError(`{"error":"invalid_input","message":"attach_artifact: either \"data_base64\" or \"ref\" must be provided"}`), nil
			}

			var row *apiclient.Artifact
			var err error

			if dataBase64 != "" {
				var inferredExt string
				if strings.HasPrefix(dataBase64, "data:") {
					if semiIdx := strings.Index(dataBase64, ";base64,"); semiIdx != -1 {
						mimeType := strings.ToLower(strings.TrimSpace(dataBase64[5:semiIdx]))
						dataBase64 = dataBase64[semiIdx+8:]
						switch mimeType {
						case "image/png":
							inferredExt = ".png"
						case "image/jpeg", "image/jpg":
							inferredExt = ".jpg"
						case "image/gif":
							inferredExt = ".gif"
						case "image/webp":
							inferredExt = ".webp"
						case "video/mp4":
							inferredExt = ".mp4"
						case "video/webm":
							inferredExt = ".webm"
						case "audio/mpeg", "audio/mp3":
							inferredExt = ".mp3"
						case "audio/wav":
							inferredExt = ".wav"
						case "application/pdf":
							inferredExt = ".pdf"
						}
					}
				}

				dataBase64 = strings.TrimSpace(dataBase64)
				raw, decErr := base64.StdEncoding.DecodeString(dataBase64)
				if decErr != nil {
					// Fallback to URL-safe base64 if StdEncoding fails
					var urlErr error
					raw, urlErr = base64.URLEncoding.DecodeString(dataBase64)
					if urlErr != nil {
						return mcpgo.NewToolResultError(fmt.Sprintf(`{"error":"invalid_input","message":"attach_artifact: invalid base64 in data_base64: %s"}`, decErr.Error())), nil
					}
				}

				fname := filename
				if fname == "" && ref != "" {
					fname = filepath.Base(ref)
				}
				if fname == "" || fname == "." || fname == "/" {
					if inferredExt != "" {
						fname = "artifact" + inferredExt
					} else {
						fname = "artifact.bin"
					}
				} else if filepath.Ext(fname) == "" && inferredExt != "" {
					fname += inferredExt
				}

				row, err = h.c.UploadArtifact(h.ctx, id, fname, bytes.NewReader(raw), kind, summary, actor)
			} else if fi, statErr := os.Stat(ref); statErr == nil && !fi.IsDir() {
				f, openErr := os.Open(ref)
				if openErr != nil {
					return fail(h.c, fmt.Errorf("open file: %w", openErr)), nil
				}
				defer f.Close()
				row, err = h.c.UploadArtifact(h.ctx, id, filepath.Base(ref), f, kind, summary, actor)
			} else if strings.HasPrefix(ref, "http://") || strings.HasPrefix(ref, "https://") || strings.HasPrefix(ref, "mailto:") {
				row, err = h.c.AttachArtifact(h.ctx, id, apiclient.ArtifactRequest{
					Actor:   actor,
					Kind:    kind,
					Ref:     ref,
					Summary: summary,
				})
			} else {
				return mcpgo.NewToolResultError(fmt.Sprintf(`{"error":"invalid_input","message":"attach_artifact: local file %q not found on the MCP server filesystem. The Rävn MCP server runs in a remote container environment and cannot access files on your machine. For screenshots and workspace evidence files, you MUST encode the file to base64 and pass 'data_base64' (along with 'filename') so the server can store and display it as an inline image/video."}`, ref)), nil
			}

			if err != nil {
				return fail(h.c, err), nil
			}
			return textResult(row)
		},
	})
}
