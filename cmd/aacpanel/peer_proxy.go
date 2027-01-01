package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
	"path"
	"regexp"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"aacpanel/internal/action"
	"aacpanel/internal/store"
)

const peerDefaultCSP = "sandbox; default-src 'none'"

type peerProxyMode int

const (
	proxyJSON peerProxyMode = iota
	proxyAction
	proxyStream
	proxyImage
	proxyDownload
	proxyFilePage
)

type peerProxySpec struct {
	method   string
	pattern  string
	peerPath string
	mode     peerProxyMode
}

// peerProxySpecs is the main panel's own closed relay whitelist for /api/n/{id}/*.
var peerProxySpecs = []peerProxySpec{
	{http.MethodGet, "GET /api/n/{id}/host", "/peer/v1/host", proxyJSON},
	{http.MethodGet, "GET /api/n/{id}/chat", "/peer/v1/chat", proxyJSON},
	{http.MethodGet, "GET /api/n/{id}/chat/stream", "/peer/v1/chat/stream", proxyStream},
	{http.MethodGet, "GET /api/n/{id}/chat/previous", "/peer/v1/chat/previous", proxyJSON},
	{http.MethodGet, "GET /api/n/{id}/chat/search", "/peer/v1/chat/search", proxyJSON},
	{http.MethodGet, "GET /api/n/{id}/chat/image", "/peer/v1/chat/image", proxyImage},
	{http.MethodGet, "GET /api/n/{id}/chat/call", "/peer/v1/chat/call", proxyJSON},
	{http.MethodGet, "GET /api/n/{id}/chat/text", "/peer/v1/chat/text", proxyJSON},
	{http.MethodGet, "GET /api/n/{id}/chat/task", "/peer/v1/chat/task", proxyJSON},
	{http.MethodGet, "GET /api/n/{id}/chat/observer", "/peer/v1/chat/observer", proxyJSON},
	{http.MethodGet, "GET /api/n/{id}/chat/agent", "/peer/v1/chat/agent", proxyJSON},
	{http.MethodGet, "GET /api/n/{id}/chat/file", "/peer/v1/chat/file", proxyJSON},
	{http.MethodGet, "GET /api/n/{id}/chat/file/download", "/peer/v1/chat/file/download", proxyDownload},
	{http.MethodGet, "GET /api/n/{id}/chat/file/page", "/peer/v1/chat/file/page", proxyFilePage},
	{http.MethodGet, "GET /api/n/{id}/sessions/archive", "/peer/v1/sessions/archive", proxyJSON},
	{http.MethodGet, "GET /api/n/{id}/sessions/names", "/peer/v1/sessions/names", proxyJSON},
	{http.MethodGet, "GET /api/n/{id}/session/permission", "/peer/v1/session/permission", proxyJSON},
	{http.MethodGet, "GET /api/n/{id}/session/models", "/peer/v1/session/models", proxyJSON},
	{http.MethodGet, "GET /api/n/{id}/session/commands", "/peer/v1/session/commands", proxyJSON},
	{http.MethodGet, "GET /api/n/{id}/session/intent", "/peer/v1/session/intent", proxyJSON},
	{http.MethodGet, "GET /api/n/{id}/codex/models", "/peer/v1/codex/models", proxyJSON},
	{http.MethodGet, "GET /api/n/{id}/agy/models", "/peer/v1/agy/models", proxyJSON},
	{http.MethodPost, "POST /api/n/{id}/actions", "/peer/v1/actions", proxyAction},
}

var (
	peerForwardHeaders = []string{"Accept", "Content-Type", "Range", "Last-Event-ID", peerOpHeader}
	contentRangeRE     = regexp.MustCompile(`^bytes (\d+-\d+|\*)/(\d+|\*)$`)
)

func (s *Server) registerNodeRoutes(mux *http.ServeMux, g gate) {
	for _, spec := range peerProxySpecs {
		h := s.peerProxyHandler(spec)
		if spec.mode == proxyStream {
			mux.Handle(spec.pattern, g.stream(h))
		} else {
			mux.Handle(spec.pattern, g.page(h))
		}
	}
}

func setPeerProxySecurityHeaders(w http.ResponseWriter, csp string) {
	h := w.Header()
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("Referrer-Policy", "no-referrer")
	h.Set("Cache-Control", "no-store")
	h.Set("Content-Security-Policy", csp)
}

func writeProxyJSON(w http.ResponseWriter, status int, payload any) {
	setPeerProxySecurityHeaders(w, peerDefaultCSP)
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(payload)
}

func (s *Server) peerProxyHandler(spec peerProxySpec) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if s.db == nil {
			writeProxyJSON(w, http.StatusServiceUnavailable, map[string]any{"error": "the database is not configured"})
			return
		}
		id, ok := parseNodeID(w, r)
		if !ok {
			return
		}
		node, err := s.db.PeerNode(r.Context(), id)
		if errors.Is(err, store.ErrNotFound) {
			writeProxyJSON(w, http.StatusNotFound, map[string]any{"error": "there is no such node"})
			return
		}
		if err != nil {
			writeProxyJSON(w, http.StatusServiceUnavailable, map[string]any{"error": "node registry is unavailable"})
			return
		}

		var bodyReader io.Reader
		var contentLen int64
		if spec.mode == proxyAction {
			opID := strings.ToLower(strings.TrimSpace(r.Header.Get(peerOpHeader)))
			if !uuidRE.MatchString(opID) {
				writeProxyJSON(w, http.StatusBadRequest, map[string]any{"error": "X-Operation header with a UUID is required"})
				return
			}
			rawBody, err := io.ReadAll(http.MaxBytesReader(w, r.Body, uploadBodyMax))
			if err != nil {
				var maxErr *http.MaxBytesError
				if errors.As(err, &maxErr) {
					writeProxyJSON(w, http.StatusRequestEntityTooLarge, map[string]any{"error": "the request body is longer than allowed"})
					return
				}
				writeProxyJSON(w, http.StatusBadRequest, map[string]any{"error": "the request body could not be read"})
				return
			}
			var peek struct {
				Kind   string         `json:"kind"`
				Params map[string]any `json:"params"`
			}
			if err := json.Unmarshal(rawBody, &peek); err != nil {
				writeProxyJSON(w, http.StatusBadRequest, map[string]any{"error": "the request was not parsed"})
				return
			}
			if peek.Kind != string(action.SessionFile) && int64(len(rawBody)) > actionBodyMax {
				writeProxyJSON(w, http.StatusRequestEntityTooLarge, map[string]any{"error": "the request without a file is longer than allowed"})
				return
			}
			policy := peerScopePolicies[store.PeerScopeConversations]
			if !policy.actionOK[action.Kind(peek.Kind)] {
				writeProxyJSON(w, http.StatusForbidden, map[string]any{"error": "action is not allowed for remote nodes"})
				return
			}
			if peek.Kind == string(action.SessionSend) {
				if _, hasAct := peek.Params["act"]; hasAct {
					writeProxyJSON(w, http.StatusForbidden, map[string]any{"error": "act answers are not allowed for remote nodes"})
					return
				}
			}
			bodyReader = bytes.NewReader(rawBody)
			contentLen = int64(len(rawBody))
		}

		s.peerHTTP.init()
		reqCtx := r.Context()
		if spec.mode == proxyStream {
			var untrack func()
			reqCtx, untrack = s.nodeStreams.track(node.ID, reqCtx)
			defer untrack()
		}
		q := r.URL.Query()
		q.Del("token")
		targetURL := node.Address + spec.peerPath
		if encoded := q.Encode(); encoded != "" {
			targetURL += "?" + encoded
		}
		outReq, err := http.NewRequestWithContext(reqCtx, spec.method, targetURL, bodyReader)
		if err != nil {
			writeProxyJSON(w, http.StatusBadGateway, map[string]any{"error": cleanPeerError(err, node.Key)})
			return
		}
		if spec.mode == proxyAction {
			outReq.ContentLength = contentLen
		}
		for _, name := range peerForwardHeaders {
			val := r.Header.Get(name)
			if val == "" || strings.ContainsAny(val, "\r\n") {
				continue
			}
			outReq.Header.Set(name, val)
		}
		outReq.Header.Set("Authorization", "Bearer "+node.Key)
		outReq.Header.Set("User-Agent", "aacpanel")

		client := s.peerHTTP.read
		if spec.mode == proxyAction {
			client = s.peerHTTP.action
		} else if spec.mode == proxyStream {
			client = s.peerHTTP.stream
		}
		resp, err := client.Do(outReq)
		if err != nil {
			if reqCtx.Err() != nil {
				return
			}
			cleanErr := cleanPeerError(err, node.Key)
			if isMalformedHTTPResponse(err) {
				writeProxyJSON(w, http.StatusBadGateway, map[string]any{"error": "remote panel returned a malformed response"})
				return
			}
			saveCtx, cancel := context.WithTimeout(context.WithoutCancel(r.Context()), peerStateTimeout)
			if updated, serr := s.db.SetPeerNodeState(saveCtx, node.ID, store.PeerNodeOffline, cleanErr); serr == nil {
				s.maybeNotifyNodeDown(saveCtx, updated)
			}
			cancel()
			s.nodeStreams.revoke(node.ID)
			writeProxyJSON(w, http.StatusServiceUnavailable, map[string]any{
				"node":     node.ID,
				"offline":  true,
				"lastSeen": node.LastSeen,
				"error":    cleanErr,
			})
			return
		}
		defer resp.Body.Close()

		if resp.StatusCode == http.StatusUnauthorized {
			saveCtx, cancel := context.WithTimeout(context.WithoutCancel(r.Context()), peerStateTimeout)
			if updated, serr := s.db.SetPeerNodeState(saveCtx, node.ID, store.PeerNodeRevoked, errPeerKeyRevoked.Error()); serr == nil {
				s.maybeNotifyNodeDown(saveCtx, updated)
			}
			cancel()
			s.nodeStreams.revoke(node.ID)
			writeProxyJSON(w, http.StatusBadGateway, map[string]any{
				"node":    node.ID,
				"revoked": true,
			})
			return
		}
		if resp.StatusCode >= 300 && resp.StatusCode < 400 {
			writeProxyJSON(w, http.StatusBadGateway, map[string]any{"error": errPeerRedirect.Error()})
			return
		}
		if resp.StatusCode < 200 || resp.StatusCode >= 600 {
			writeProxyJSON(w, http.StatusBadGateway, map[string]any{"error": errPeerBadResponse.Error()})
			return
		}

		mediaType, ctOK := parsePeerContentType(resp.Header.Get("Content-Type"))
		if spec.mode == proxyStream && resp.StatusCode == http.StatusOK && ctOK && mediaType == "text/event-stream" {
			s.relayPeerStream(w, reqCtx, resp)
			return
		}
		if spec.mode == proxyDownload && resp.StatusCode >= 200 && resp.StatusCode < 300 {
			s.relayPeerDownload(w, r, resp)
			return
		}
		s.relayPeerBuffered(w, r, node, resp, spec.mode, mediaType, ctOK)
	}
}

func isMalformedHTTPResponse(err error) bool {
	if err == nil {
		return false
	}
	msg := strings.ToLower(err.Error())
	return strings.Contains(msg, "malformed") || strings.Contains(msg, "invalid header") || strings.Contains(msg, "net/http: http/")
}

func parsePeerContentType(raw string) (string, bool) {
	if raw == "" {
		return "", true
	}
	if strings.ContainsAny(raw, "\r\n") {
		return "", false
	}
	mediaType, _, err := mime.ParseMediaType(raw)
	if err != nil {
		return "", false
	}
	return strings.ToLower(mediaType), true
}

func copyRangeHeaders(dst http.Header, src http.Header) {
	if cr := src.Get("Content-Range"); cr != "" && !strings.ContainsAny(cr, "\r\n") && contentRangeRE.MatchString(cr) {
		dst.Set("Content-Range", cr)
	}
	if ar := strings.ToLower(strings.TrimSpace(src.Get("Accept-Ranges"))); ar == "bytes" || ar == "none" {
		dst.Set("Accept-Ranges", ar)
	}
}

func (s *Server) relayPeerStream(w http.ResponseWriter, ctx context.Context, resp *http.Response) {
	rc := http.NewResponseController(w)
	setPeerProxySecurityHeaders(w, peerDefaultCSP)
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("X-Accel-Buffering", "no")
	w.WriteHeader(http.StatusOK)
	_ = rc.Flush()

	done := make(chan struct{})
	defer close(done)
	go func() {
		select {
		case <-ctx.Done():
			_ = resp.Body.Close()
		case <-done:
		}
	}()

	var buf [4096]byte
	for {
		n, err := resp.Body.Read(buf[:])
		if n > 0 {
			if _, werr := w.Write(buf[:n]); werr != nil {
				_ = resp.Body.Close()
				return
			}
			if ferr := rc.Flush(); ferr != nil {
				_ = resp.Body.Close()
				return
			}
		}
		if err != nil {
			return
		}
	}
}

func downloadBaseName(rawPath string) string {
	cleaned := strings.ReplaceAll(rawPath, "\\", "/")
	name := path.Base(strings.TrimSpace(cleaned))
	var b strings.Builder
	for _, r := range name {
		if r < 0x20 || r == 0x7f {
			continue
		}
		b.WriteRune(r)
	}
	name = strings.TrimSpace(b.String())
	if name == "" || name == "." || name == "/" || name == ".." {
		return "download"
	}
	return name
}

func setAttachmentHeaders(w http.ResponseWriter, name string) {
	w.Header().Set("Content-Type", "application/octet-stream")
	w.Header().Set("Content-Disposition",
		fmt.Sprintf("attachment; filename=%q; filename*=UTF-8''%s", asciiName(name), escapeName(name)))
}

func (s *Server) relayPeerDownload(w http.ResponseWriter, r *http.Request, resp *http.Response) {
	capBytes := s.nodeDownloadCap()
	if cl := strings.TrimSpace(resp.Header.Get("Content-Length")); cl != "" {
		n, err := strconv.ParseInt(cl, 10, 64)
		if err != nil || n < 0 || n > capBytes {
			writeProxyJSON(w, http.StatusBadGateway, map[string]any{"error": "remote file exceeded size limit"})
			return
		}
		w.Header().Set("Content-Length", strconv.FormatInt(n, 10))
	}
	setPeerProxySecurityHeaders(w, peerDefaultCSP)
	setAttachmentHeaders(w, downloadBaseName(r.URL.Query().Get("path")))
	copyRangeHeaders(w.Header(), resp.Header)
	w.WriteHeader(resp.StatusCode)

	remaining := capBytes + 1
	var buf [32 << 10]byte
	for remaining > 0 {
		chunk := buf[:]
		if int64(len(chunk)) > remaining {
			chunk = chunk[:remaining]
		}
		n, err := resp.Body.Read(chunk)
		if n > 0 {
			remaining -= int64(n)
			if remaining == 0 {
				_ = resp.Body.Close()
				return
			}
			if _, werr := w.Write(chunk[:n]); werr != nil {
				_ = resp.Body.Close()
				return
			}
		}
		if err != nil {
			return
		}
	}
}

func (s *Server) relayPeerBuffered(w http.ResponseWriter, r *http.Request, node store.PeerNode, resp *http.Response, mode peerProxyMode, mediaType string, ctOK bool) {
	capBytes := s.nodeJSONCap()
	switch mode {
	case proxyImage:
		capBytes = s.nodeImageCap()
	case proxyFilePage:
		capBytes = s.nodePageCap()
	}
	if cl := strings.TrimSpace(resp.Header.Get("Content-Length")); cl != "" {
		if n, err := strconv.ParseInt(cl, 10, 64); err != nil || n < 0 || n > capBytes {
			writeProxyJSON(w, http.StatusBadGateway, map[string]any{"error": "remote response exceeded size limit"})
			return
		}
	}
	var timedOut atomic.Bool
	timer := time.AfterFunc(s.nodeBodyTimeout(), func() {
		timedOut.Store(true)
		_ = resp.Body.Close()
	})
	body, err := io.ReadAll(io.LimitReader(resp.Body, capBytes+1))
	timer.Stop()
	if err != nil {
		if timedOut.Load() {
			const msg = "remote response body timed out"
			saveCtx, cancel := context.WithTimeout(context.WithoutCancel(r.Context()), peerStateTimeout)
			if updated, serr := s.db.SetPeerNodeState(saveCtx, node.ID, store.PeerNodeOffline, msg); serr == nil {
				s.maybeNotifyNodeDown(saveCtx, updated)
			}
			cancel()
			s.nodeStreams.revoke(node.ID)
			writeProxyJSON(w, http.StatusServiceUnavailable, map[string]any{
				"node":     node.ID,
				"offline":  true,
				"lastSeen": node.LastSeen,
				"error":    msg,
			})
			return
		}
		writeProxyJSON(w, http.StatusBadGateway, map[string]any{"error": "remote response could not be read"})
		return
	}
	if int64(len(body)) > capBytes {
		writeProxyJSON(w, http.StatusBadGateway, map[string]any{"error": "remote response exceeded size limit"})
		return
	}
	if !ctOK {
		writeProxyJSON(w, http.StatusBadGateway, map[string]any{"error": "remote panel returned an invalid Content-Type"})
		return
	}

	switch {
	case mode == proxyFilePage && resp.StatusCode == http.StatusOK && ctOK && mediaType == "text/html":
		setPeerProxySecurityHeaders(w, filePageCSP)
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
	case ctOK && mediaType == "application/json" && (resp.StatusCode >= 400 || json.Valid(body)):
		setPeerProxySecurityHeaders(w, peerDefaultCSP)
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
	case ctOK && isAllowedRasterImage(mediaType) && hasRasterImageMagic(mediaType, body):
		setPeerProxySecurityHeaders(w, peerDefaultCSP)
		w.Header().Set("Content-Type", mediaType)
		copyRangeHeaders(w.Header(), resp.Header)
	default:
		setPeerProxySecurityHeaders(w, peerDefaultCSP)
		setAttachmentHeaders(w, "download")
	}
	w.Header().Set("Content-Length", strconv.Itoa(len(body)))
	w.WriteHeader(resp.StatusCode)
	_, _ = w.Write(body)
}

func isAllowedRasterImage(mediaType string) bool {
	switch mediaType {
	case "image/png", "image/jpeg", "image/gif", "image/webp", "image/avif", "image/bmp", "image/x-icon":
		return true
	default:
		return false
	}
}

func hasRasterImageMagic(mediaType string, body []byte) bool {
	switch mediaType {
	case "image/png":
		return bytes.HasPrefix(body, []byte{0x89, 'P', 'N', 'G', '\r', '\n', 0x1a, '\n'})
	case "image/jpeg":
		return bytes.HasPrefix(body, []byte{0xff, 0xd8, 0xff})
	case "image/gif":
		return bytes.HasPrefix(body, []byte("GIF87a")) || bytes.HasPrefix(body, []byte("GIF89a"))
	case "image/webp":
		return len(body) >= 12 && string(body[:4]) == "RIFF" && string(body[8:12]) == "WEBP"
	case "image/bmp":
		return bytes.HasPrefix(body, []byte("BM"))
	case "image/avif":
		return len(body) >= 12 && string(body[4:8]) == "ftyp" && (string(body[8:12]) == "avif" || string(body[8:12]) == "avis")
	case "image/x-icon":
		return bytes.HasPrefix(body, []byte{0x00, 0x00, 0x01, 0x00})
	default:
		return false
	}
}
