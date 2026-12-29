package northbound

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"

	"github.com/google/uuid"

	"agentos/core/hub"
)

type UploadRecord struct {
	Ref         string `json:"attachment_ref"`
	Name        string `json:"name"`
	Digest      string `json:"digest"`
	Size        int    `json:"size"`
	Path        string `json:"-"`
	CreatedAtMs int64  `json:"created_at_ms"`
	Owner       string `json:"-"`
}

func (s *Server) Uploads() map[string]UploadRecord {
	s.upMu.Lock()
	defer s.upMu.Unlock()
	out := make(map[string]UploadRecord, len(s.uploads))
	for k, v := range s.uploads {
		out[k] = v
	}
	return out
}

func (s *Server) handleDiscoveryIndex(w http.ResponseWriter, r *http.Request) {
	s.serveJSON(w, http.StatusOK, map[string]any{
		"name":        "天枢 · Dubhe Hub",
		"protocol":    ProtocolVersion,
		"description": "Discovery index for the 天枢 · Dubhe northbound gateway (hub.v1); links are relative to this origin.",
		"links": map[string]any{
			"agent_card": map[string]any{
				"url": "/.well-known/agent-card.json", "method": "GET", "auth": "none",
				"description": "A2A Agent Card: identity, capabilities, endpoints and docs_url.",
			},
			"onboarding_md": map[string]any{
				"url": "/hub/v1/docs/hub-onboarding.md", "method": "GET", "auth": "none",
				"description": "Onboarding manual (Markdown): auth, protocols, endpoints and minimal JSON examples.",
			},
			"onboarding_json": map[string]any{
				"url": "/hub/v1/docs/hub-onboarding.json", "method": "GET", "auth": "none",
				"description": "Onboarding manual (JSON): machine-readable version of the same content.",
			},
			"console": map[string]any{
				"url": "/console/", "method": "GET", "auth": "none",
				"description": "Web console for tasks, approvals, situation and audit.",
			},
			"healthz": map[string]any{
				"url": "/hub/v1/healthz", "method": "GET", "auth": "none",
				"description": "Public health check.",
			},
			"a2a": map[string]any{
				"url": "/hub/v1/a2a", "method": "POST", "auth": "bearer",
				"description": "A2A JSON-RPC endpoint (message/send, tasks/get, tasks/list); alias /a2a/v1.",
			},
		},
	})
}

func (s *Server) handleAgentCard(w http.ResponseWriter, r *http.Request) {
	base := s.baseURL
	if base == "" {
		scheme := "https"
		if r.TLS == nil {
			scheme = "http"
		}
		base = scheme + "://" + r.Host
	}
	skills := []map[string]any{}
	ident := hub.Identity{Subject: "agent-card", Roles: []string{"*"}, MaxSensitivity: "S3"}
	if reg, herr := s.backend.QueryRegistry(r.Context(), ident); herr == nil {
		if tps, ok := reg["touchpoints"].([]any); ok {
			for _, tp := range tps {
				tm, _ := tp.(map[string]any)
				list, _ := tm["skills"].([]any)
				for _, sk := range list {
					sm, _ := sk.(map[string]any)
					skills = append(skills, map[string]any{
						"id": fmt.Sprint(sm["skill_id"]), "name": fmt.Sprint(sm["name"]),
						"description": fmt.Sprint(sm["purpose"]), "tags": []string{"agentos"},
					})
				}
			}
		}
	}
	card := map[string]any{
		"name":            "天枢 · Dubhe Hub",
		"description":     "天枢 · Dubhe northbound hub (hub.v1): intent submission, approvals, task status and subscriptions.",
		"url":             base + "/hub/v1/a2a",
		"version":         ProtocolVersion,
		"docs_url":        base + "/hub/v1/docs/hub-onboarding.md",
		"protocolVersion": "0.3.0",
		"provider":        map[string]any{"organization": "天枢 · Dubhe", "url": base},
		"capabilities": map[string]any{
			"streaming": true, "pushNotifications": s.callbackEnabled(), "stateTransitionHistory": false,
		},
		"defaultInputModes":  []string{"text/plain", "application/json"},
		"defaultOutputModes": []string{"application/json"},
		"skills":             skills,
		"authentication":     map[string]any{"schemes": []string{"bearer"}, "idp_token": "OAuth2/OIDC access token"},
		"endpoints": map[string]any{
			"websocket": "/hub/v1/ws", "rest": "/hub/v1", "uploads": "/hub/v1/uploads",
			"healthz": "/hub/v1/healthz", "a2a": "/hub/v1/a2a",
		},
	}
	s.serveJSON(w, http.StatusOK, card)
}

func (s *Server) handleUpload(w http.ResponseWriter, r *http.Request) {
	ident, herr := s.authenticateHTTP(r)
	if herr != nil {
		s.writeHubError(w, herr)
		return
	}
	name := strings.TrimSpace(r.Header.Get("X-File-Name"))
	if name == "" {
		name = strings.TrimSpace(r.URL.Query().Get("name"))
	}
	var content []byte
	wantDigest := ""
	ct := strings.ToLower(r.Header.Get("Content-Type"))
	if strings.HasPrefix(ct, "multipart/form-data") {
		r.Body = http.MaxBytesReader(w, r.Body, int64(s.maxUpload)+65536)
		if perr := r.ParseMultipartForm(int64(s.maxUpload)); perr != nil {
			var mbe *http.MaxBytesError
			if errors.As(perr, &mbe) || strings.Contains(strings.ToLower(perr.Error()), "too large") {
				s.writeHubError(w, hub.NewError(hub.CodePayloadTooLarge, "upload exceeds max upload size"))
				return
			}
			s.writeHubError(w, hub.NewError(hub.CodeAttachmentInvalid, "invalid multipart upload: "+perr.Error()))
			return
		}
		if r.MultipartForm != nil {
			if v := r.MultipartForm.Value["name"]; len(v) > 0 && v[0] != "" {
				name = v[0]
			}
			for _, fhs := range r.MultipartForm.File {
				if len(fhs) == 0 {
					continue
				}
				hdr := fhs[0]
				f, ferr := hdr.Open()
				if ferr != nil {
					s.writeHubError(w, hub.NewError(hub.CodeAttachmentInvalid, "open upload file: "+ferr.Error()))
					return
				}
				data, rerr := io.ReadAll(io.LimitReader(f, int64(s.maxUpload)+1))
				_ = f.Close()
				if rerr != nil {
					s.writeHubError(w, hub.NewError(hub.CodeAttachmentInvalid, "read upload file: "+rerr.Error()))
					return
				}
				content = data
				if name == "" || name == strings.TrimSpace(r.Header.Get("X-File-Name")) {
					name = hdr.Filename
				}
				break
			}
		}
		if len(content) == 0 {
			s.writeHubError(w, hub.NewError(hub.CodeAttachmentInvalid, "multipart upload file is required"))
			return
		}
		if len(content) > s.maxUpload {
			s.writeHubError(w, hub.NewError(hub.CodePayloadTooLarge, "upload exceeds max upload size"))
			return
		}
	} else {
		limited := http.MaxBytesReader(w, r.Body, int64(s.maxUpload)+1)
		raw, err := io.ReadAll(limited)
		_ = r.Body.Close()
		if err != nil {
			var mbe *http.MaxBytesError
			if errors.As(err, &mbe) || len(raw) > s.maxUpload {
				s.writeHubError(w, hub.NewError(hub.CodePayloadTooLarge, "upload exceeds max upload size"))
				return
			}
			s.writeHubError(w, hub.NewError(hub.CodeAttachmentInvalid, "read upload: "+err.Error()))
			return
		}
		if len(raw) > s.maxUpload {
			s.writeHubError(w, hub.NewError(hub.CodePayloadTooLarge, "upload exceeds max upload size"))
			return
		}
		if strings.HasPrefix(ct, "application/json") || (len(raw) > 0 && raw[0] == '{') {
			var body struct {
				Name          string `json:"name"`
				FileName      string `json:"filename"`
				ContentBase64 string `json:"content_base64"`
				DataBase64    string `json:"data_base64"`
				Digest        string `json:"digest"`
			}
			if jerr := json.Unmarshal(raw, &body); jerr != nil {
				s.writeHubError(w, hub.NewError(hub.CodeAttachmentInvalid, "invalid upload JSON: "+jerr.Error()))
				return
			}
			if body.Name != "" {
				name = body.Name
			} else if body.FileName != "" {
				name = body.FileName
			}
			b64 := body.ContentBase64
			if b64 == "" {
				b64 = body.DataBase64
			}
			if b64 == "" {
				s.writeHubError(w, hub.NewError(hub.CodeAttachmentInvalid, "content_base64 is required"))
				return
			}
			decoded, derr := base64.StdEncoding.DecodeString(b64)
			if derr != nil {
				s.writeHubError(w, hub.NewError(hub.CodeAttachmentInvalid, "invalid base64 content: "+derr.Error()))
				return
			}
			content = decoded
			wantDigest = body.Digest
		} else {
			content = raw
		}
	}
	if name == "" {
		name = "upload.bin"
	}
	if len(content) == 0 {
		s.writeHubError(w, hub.NewError(hub.CodeAttachmentInvalid, "upload content is empty"))
		return
	}
	if len(content) > s.maxUpload {
		s.writeHubError(w, hub.NewError(hub.CodePayloadTooLarge, "upload exceeds max upload size"))
		return
	}
	sum := sha256.Sum256(content)
	digest := "sha256:" + hex.EncodeToString(sum[:])
	if wantDigest != "" && wantDigest != digest {
		s.writeHubError(w, hub.NewError(hub.CodeAttachmentInvalid, "attachment digest mismatch"))
		return
	}
	ref := "att-" + uuid.NewString()[:12]
	if err := os.MkdirAll(s.uploadDir, 0o755); err != nil {
		s.writeHubError(w, hub.NewError(hub.CodeInternal, err.Error()))
		return
	}
	fpath := filepath.Join(s.uploadDir, ref+".bin")
	if err := os.WriteFile(fpath, content, 0o600); err != nil {
		s.writeHubError(w, hub.NewError(hub.CodeInternal, err.Error()))
		return
	}
	rec := UploadRecord{Ref: ref, Name: name, Digest: digest, Size: len(content), Path: fpath, CreatedAtMs: s.nowMs(), Owner: ident.Subject}
	s.upMu.Lock()
	s.uploads[ref] = rec
	s.upMu.Unlock()
	s.serveJSON(w, http.StatusOK, rec)
}

func (s *Server) validateAttachments(atts []hub.Attachment) *hub.HubError {
	if len(atts) == 0 {
		return nil
	}
	s.upMu.Lock()
	defer s.upMu.Unlock()
	for _, a := range atts {
		if a.Ref == "" {
			return hub.NewError(hub.CodeAttachmentInvalid, "attachment ref is required")
		}
		rec, ok := s.uploads[a.Ref]
		if !ok {
			return hub.Errorf(hub.CodeAttachmentInvalid, "attachment %q not found", a.Ref)
		}
		if a.Digest != "" && a.Digest != rec.Digest {
			return hub.Errorf(hub.CodeAttachmentInvalid, "attachment %q digest mismatch", a.Ref)
		}
	}
	return nil
}
