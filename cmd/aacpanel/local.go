package main

import (
	"context"
	"fmt"
	"log"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"
)

func localOnly(port string, panel func(string) bool, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if reason := crossSite(r, port, panel); reason != "" {
			http.Error(w, "the local panel takes only its own requests: "+reason, http.StatusForbidden)
			log.Printf("the local panel rejected %s %s: %s", r.Method, r.URL.Path, reason)
			return
		}
		next.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), localKey{}, true)))
	})
}

type localKey struct{}

// deviceName names who made a request, for the journals: the device it signed
// in with; with none, over the local listener, the machine itself — its
// monitor or a script of one of its sessions, as nobody signs in there.
func (s *Server) deviceName(r *http.Request) string {
	if name, _ := r.Context().Value(automaticActionKey{}).(string); name != "" {
		return name
	}
	if voice, _ := r.Context().Value(voiceKey{}).(bool); voice {
		return "voice"
	}
	if peer, ok := r.Context().Value(peerKey{}).(*peerEntry); ok && peer != nil {
		return peerConversation(peer.Name)
	}
	if key, ok := peerKeyFromContext(r.Context()); ok && key.ID > 0 {
		return "peer:" + key.Name
	}
	var id int64
	if s.auth != nil {
		id = s.auth.CurrentDevice(r)
	}
	if name := s.passkey.DeviceName(r.Context(), id); name != "" {
		return name
	}
	if local, _ := r.Context().Value(localKey{}).(bool); local && id == 0 {
		return "this machine"
	}
	return "unknown device"
}

func crossSite(r *http.Request, port string, panel func(string) bool) string {
	if panel != nil && panel(r.Header.Get("Origin")) && (r.URL.Path == "/probe" || corsPath(r.URL.Path)) {
		if !loopbackHost(r.Host, port) {
			return "foreign host name " + r.Host
		}
		return ""
	}
	switch site := r.Header.Get("Sec-Fetch-Site"); site {
	case "", "same-origin", "none":
	default:
		if !navigation(r) {
			return "a request from outside (Sec-Fetch-Site: " + site + ")"
		}
	}

	if origin := r.Header.Get("Origin"); origin != "" && !loopbackURL(origin, port) {
		return "foreign origin " + origin
	}

	if !loopbackHost(r.Host, port) {
		return "foreign host name " + r.Host
	}
	return ""
}

func navigation(r *http.Request) bool {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		return false
	}
	if r.Header.Get("Sec-Fetch-Mode") != "navigate" {
		return false
	}
	switch r.Header.Get("Sec-Fetch-Dest") {
	case "document", "empty":
		return true
	}
	return false
}

func framedLocal(r *http.Request) bool {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		return false
	}
	path := r.URL.Path
	if strings.HasPrefix(path, "/api/n/") {
		rest := strings.TrimPrefix(path, "/api/n/")
		slash := strings.IndexByte(rest, '/')
		if slash <= 0 {
			return false
		}
		path = "/api" + rest[slash:]
	}
	switch path {
	case "/api/chat/file/page":
		return true
	case "/api/chat/file/download":
		return r.URL.Query().Get("inline") == "1"
	}
	if id, ok := strings.CutPrefix(path, "/api/artifacts/"); ok {
		id, ok = strings.CutSuffix(id, "/page")
		return ok && id != "" && !strings.ContainsRune(id, '/')
	}
	if rest, ok := strings.CutPrefix(path, "/api/plugins/instances/"); ok {
		inst, page, found := strings.Cut(rest, "/pages/")
		return found && inst != "" && page != "" && !strings.ContainsRune(inst, '/') && !strings.ContainsRune(page, '/')
	}
	return false
}

func frameDeny(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if framedLocal(r) {
			w.Header().Set("X-Frame-Options", "SAMEORIGIN")
			w.Header().Set("Content-Security-Policy", "frame-ancestors 'self'")
		} else {
			w.Header().Set("X-Frame-Options", "DENY")
			w.Header().Set("Content-Security-Policy", "frame-ancestors 'none'")
		}
		next.ServeHTTP(w, r)
	})
}

func loopbackURL(raw, port string) bool {
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "http" {
		return false
	}
	return loopbackHost(u.Host, port)
}

func loopbackHost(host, port string) bool {
	name, p, err := net.SplitHostPort(host)
	if err != nil {
		return false
	}
	if p != port {
		return false
	}
	switch strings.ToLower(name) {
	case "localhost", "127.0.0.1", "[::1]", "::1":
		return true
	}
	return false
}

func portOf(addr string) (string, error) {
	_, port, err := net.SplitHostPort(addr)
	if err != nil {
		return "", fmt.Errorf("the local panel address %q: %w (a form like :8777 is expected)", addr, err)
	}
	if port == "" {
		return "", fmt.Errorf("the local panel address %q has no port", addr)
	}
	return port, nil
}

func (s *Server) localServer(addr string) (*http.Server, error) {
	port, err := portOf(addr)
	if err != nil {
		return nil, err
	}
	return &http.Server{
		Addr:              addr,
		Handler:           logRequests(frameDeny(localOnly(port, s.endpoints.allowedOrigin, s.handler(s.localGate())))),
		ReadHeaderTimeout: 10 * time.Second,
		IdleTimeout:       120 * time.Second,
	}, nil
}
