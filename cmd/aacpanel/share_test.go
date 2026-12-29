package main

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"aacpanel/internal/auth"
	"aacpanel/web"
)

type unreadBody struct{ read bool }

func (b *unreadBody) Read([]byte) (int, error) {
	b.read = true
	return 0, errors.New("share fallback must not read request body")
}

func (b *unreadBody) Close() error { return nil }

func TestShareFallbackRedirectsWithoutReadingBody(t *testing.T) {
	s := testServer(t, auth.SessionTTL{Idle: auth.DefaultIdle, Absolute: auth.DefaultAbsolute})
	h := s.handler(s.publicGate())

	for _, authed := range []bool{false, true} {
		name := "anonymous"
		if authed {
			name = "signed-in"
		}
		t.Run(name, func(t *testing.T) {
			trap := &unreadBody{}
			req := httptest.NewRequest(http.MethodPost, "/share", nil)
			if authed {
				req = withSession(t, s, http.MethodPost, "/share")
			}
			req.Body = trap
			req.Header.Set("Content-Type", "multipart/form-data; boundary=abc")

			rec := httptest.NewRecorder()
			h.ServeHTTP(rec, req)

			if trap.read {
				t.Error("POST /share read the request body — the server must never read or store shared files")
			}
			if rec.Code != http.StatusSeeOther {
				t.Fatalf("status = %d, want 303 See Other", rec.Code)
			}
			if loc := rec.Header().Get("Location"); loc != "/app?share=retry" {
				t.Errorf("Location = %q, want /app?share=retry", loc)
			}
			if cc := rec.Header().Get("Cache-Control"); cc != "no-store" {
				t.Errorf("Cache-Control = %q, want no-store", cc)
			}
		})
	}
}

func TestSharePageServesMinimalDocumentWithoutAuth(t *testing.T) {
	s := testServer(t, auth.SessionTTL{Idle: auth.DefaultIdle, Absolute: auth.DefaultAbsolute})
	s.hostName = "SECRET-HOST-NAME"
	h := s.handler(s.publicGate())

	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/share", nil))

	if rec.Code != http.StatusOK {
		t.Fatalf("GET /share status = %d, want 200", rec.Code)
	}
	if ct := rec.Header().Get("Content-Type"); !strings.HasPrefix(ct, "text/html") {
		t.Errorf("Content-Type = %q, want text/html", ct)
	}
	if rec.Header().Get("X-Frame-Options") != "DENY" {
		t.Errorf("X-Frame-Options = %q, want DENY", rec.Header().Get("X-Frame-Options"))
	}
	if rec.Header().Get("Referrer-Policy") != "no-referrer" {
		t.Errorf("Referrer-Policy = %q, want no-referrer", rec.Header().Get("Referrer-Policy"))
	}
	if rec.Header().Get("X-Content-Type-Options") != "nosniff" {
		t.Errorf("X-Content-Type-Options = %q, want nosniff", rec.Header().Get("X-Content-Type-Options"))
	}
	csp := rec.Header().Get("Content-Security-Policy")
	for _, want := range []string{"default-src 'none'", "script-src 'self'", "connect-src 'none'", "frame-ancestors 'none'"} {
		if !strings.Contains(csp, want) {
			t.Errorf("CSP %q missing %q", csp, want)
		}
	}
	body := rec.Body.String()
	if !strings.Contains(body, `src="/dist/share.js"`) {
		t.Errorf("/share body missing /dist/share.js script: %s", body)
	}
	if strings.Contains(body, "SECRET-HOST-NAME") {
		t.Error("/share leaked the host name without sign-in")
	}
	if strings.Contains(body, "/api/") || strings.Contains(body, "/dist/bundle.js") {
		t.Error("/share must not load panel code or call panel APIs")
	}
}

func TestManifestShareAndFileHandlersSurviveRename(t *testing.T) {
	body, err := web.FS.ReadFile("manifest.webmanifest")
	if err != nil {
		t.Fatalf("manifest: %v", err)
	}
	named, err := renameManifest(body, "STAND-01")
	if err != nil {
		t.Fatalf("renameManifest: %v", err)
	}
	var meta struct {
		LaunchHandler struct {
			ClientMode []string `json:"client_mode"`
		} `json:"launch_handler"`
		ShareTarget struct {
			Action  string `json:"action"`
			Method  string `json:"method"`
			Enctype string `json:"enctype"`
			Params  struct {
				Files []struct {
					Name   string   `json:"name"`
					Accept []string `json:"accept"`
				} `json:"files"`
			} `json:"params"`
		} `json:"share_target"`
		FileHandlers []struct {
			Action string              `json:"action"`
			Accept map[string][]string `json:"accept"`
		} `json:"file_handlers"`
	}
	if err := json.Unmarshal(named, &meta); err != nil {
		t.Fatalf("parse renamed manifest: %v", err)
	}
	if meta.ShareTarget.Action != "/share" || meta.ShareTarget.Method != "POST" || meta.ShareTarget.Enctype != "multipart/form-data" {
		t.Errorf("unexpected share_target: %+v", meta.ShareTarget)
	}
	if len(meta.ShareTarget.Params.Files) == 0 || meta.ShareTarget.Params.Files[0].Name != "files" {
		t.Errorf("share_target files missing: %+v", meta.ShareTarget.Params.Files)
	}
	if len(meta.FileHandlers) == 0 || meta.FileHandlers[0].Action != "/app" || len(meta.FileHandlers[0].Accept) == 0 {
		t.Errorf("file_handlers missing: %+v", meta.FileHandlers)
	}
	if len(meta.LaunchHandler.ClientMode) == 0 || meta.LaunchHandler.ClientMode[0] != "navigate-existing" {
		t.Errorf("launch_handler client_mode = %v, want navigate-existing first", meta.LaunchHandler.ClientMode)
	}
	for _, mode := range meta.LaunchHandler.ClientMode {
		// Chromium drops share_target POST bodies when focus-existing skips navigation.
		if mode == "focus-existing" {
			t.Errorf("launch_handler must not include focus-existing: %v", meta.LaunchHandler.ClientMode)
		}
	}
}
