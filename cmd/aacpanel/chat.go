package main

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"aacpanel/internal/chat"
	"aacpanel/internal/store"
)

var uuidRE = regexp.MustCompile(`^[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}$`)

var subagentRE = regexp.MustCompile(`^a[A-Za-z0-9-]{1,64}$`)

type chatTarget = chat.Target

func (s *Server) chatTarget(r *http.Request, name string) (chatTarget, error) {
	if name == "" {
		return chatTarget{}, errors.New("a session name is required")
	}
	if id := r.URL.Query().Get("id"); id != "" {
		sub := ""
		if at := strings.IndexByte(id, ':'); at >= 0 {
			id, sub = id[:at], id[at+1:]
			if !subagentRE.MatchString(sub) {
				return chatTarget{}, errors.New("the agent id does not look like an id")
			}
		}
		if !uuidRE.MatchString(id) {
			return chatTarget{}, errors.New("the conversation id does not look like an id")
		}
		parent := ""
		if sub == "" {
			if p := r.URL.Query().Get("parent"); p != "" {
				if !uuidRE.MatchString(p) {
					return chatTarget{}, errors.New("the parent conversation id does not look like an id")
				}
				if p != id {
					parent = p
				}
			} else if s.host != nil {
				if found := s.host.SessionsNamed(name); len(found) == 1 && found[0].SessionID != "" &&
					found[0].SessionID != id && uuidRE.MatchString(found[0].SessionID) {
					parent = found[0].SessionID
				} else if len(found) == 0 && uuidRE.MatchString(name) && name != id {
					parent = name
				}
			} else if uuidRE.MatchString(name) && name != id {
				parent = name
			}
		}
		return chatTarget{Session: id, Subagent: sub, Parent: parent}, nil
	}
	found := s.host.SessionsNamed(name)
	if len(found) > 1 {
		var names []string
		for _, live := range found {
			names = append(names, fmt.Sprintf("%s (%s)", live.Name, live.SessionID))
		}
		return chatTarget{}, fmt.Errorf("session %q is ambiguous: %s", name, strings.Join(names, "; "))
	}
	if len(found) == 1 {
		live := found[0]
		if live.SessionID != "" {
			return chatTarget{Session: live.SessionID}, nil
		}
		return chatTarget{}, fmt.Errorf("session %q has not said a word yet — it has no conversation so far", name)
	}
	return chatTarget{}, fmt.Errorf("there is no session %q right now — its conversation opens from the archive, by id", name)
}

func chatWindow(r *http.Request, target chatTarget) chat.Req {
	req := chat.Req{Session: target.Session, Subagent: target.Subagent, Parent: target.Parent,
		Limit: intParam(r, "limit", 40)}
	if v := r.URL.Query().Get("before"); v != "" {
		if n, err := strconv.ParseInt(v, 10, 64); err == nil {
			req.Before = &n
		}
	}
	if v := r.URL.Query().Get("after"); v != "" {
		if n, err := strconv.ParseInt(v, 10, 64); err == nil {
			req.After = &n
		}
	}
	req.State = req.Before == nil && req.Subagent == ""
	return req
}

func chatFail(w http.ResponseWriter, err error) {
	if errors.Is(err, chat.ErrUnavailable) {
		http.Error(w, "chat is unavailable: the session collector on the host does not answer. Is aacpanel-agent running?",
			http.StatusServiceUnavailable)
		return
	}
	if errors.Is(err, chat.ErrNoSubagents) || errors.Is(err, chat.ErrNoSearch) || errors.Is(err, chat.ErrNoText) {
		http.Error(w, err.Error(), http.StatusServiceUnavailable)
		return
	}
	http.Error(w, err.Error(), http.StatusNotFound)
}

func (s *Server) apiChat(w http.ResponseWriter, r *http.Request) {
	if !s.chat.Available() {
		http.Error(w, "chat is unavailable: the collector socket is not mounted", http.StatusServiceUnavailable)
		return
	}
	name := r.URL.Query().Get("session")
	target, err := s.chatTarget(r, name)
	if err != nil {
		http.Error(w, err.Error(), http.StatusNotFound)
		return
	}

	req := chatWindow(r, target)
	reply, err := s.chat.Feed(r.Context(), req)
	if err != nil {
		chatFail(w, err)
		return
	}
	body := map[string]any{
		"session":    name,
		"items":      reply.Items,
		"total":      reply.Total,
		"moreBefore": reply.MoreBefore,
		"first":      reply.First,
		"last":       reply.Last,
	}
	if reply.State != nil {
		body["state"] = reply.State
	}
	writeJSON(w, body)
}

// apiChatPrevious names the conversation the session ran before this one, so
// the feed can go on above its start: {} where the conversation began by
// itself. An agent has no such conversation, its feed is part of its parent's.
func (s *Server) apiChatPrevious(w http.ResponseWriter, r *http.Request) {
	target, err := s.chatTarget(r, r.URL.Query().Get("session"))
	if err != nil {
		http.Error(w, err.Error(), http.StatusNotFound)
		return
	}
	if target.Subagent != "" || s.db == nil {
		writeJSON(w, map[string]any{})
		return
	}
	host, err := s.db.HostID(r.Context(), s.hostName)
	if err != nil {
		http.Error(w, err.Error(), http.StatusServiceUnavailable)
		return
	}
	previous, err := s.db.Previous(r.Context(), host, target.Session)
	if err != nil {
		http.Error(w, err.Error(), http.StatusServiceUnavailable)
		return
	}
	if previous == nil {
		writeJSON(w, map[string]any{})
		return
	}
	writeJSON(w, map[string]any{"conversation": previous.Conversation, "at": previous.At, "reason": previous.Reason})
}

// apiChatSearch finds a question in the whole of a conversation. The search
// runs on the host, where the transcript lies: the screen holds only the
// window it has loaded, and the service has no parser of transcripts.
func (s *Server) apiChatSearch(w http.ResponseWriter, r *http.Request) {
	if !s.chat.Available() {
		http.Error(w, "chat is unavailable: the collector socket is not mounted", http.StatusServiceUnavailable)
		return
	}
	q := strings.TrimSpace(r.URL.Query().Get("q"))
	if n := utf8.RuneCountInString(q); n < chat.MinQuestion || n > chat.MaxQuestion {
		http.Error(w, fmt.Sprintf("the question is %d characters long, and %d to %d are searched for",
			n, chat.MinQuestion, chat.MaxQuestion), http.StatusBadRequest)
		return
	}
	target, err := s.chatTarget(r, r.URL.Query().Get("session"))
	if err != nil {
		http.Error(w, err.Error(), http.StatusNotFound)
		return
	}
	found, err := s.chat.Search(r.Context(), target, q)
	if err != nil {
		chatFail(w, err)
		return
	}
	writeJSON(w, found)
}

func (s *Server) apiChatImage(w http.ResponseWriter, r *http.Request) {
	if !s.chat.Available() {
		http.Error(w, "chat is unavailable: the collector socket is not mounted", http.StatusServiceUnavailable)
		return
	}
	target, err := s.chatTarget(r, r.URL.Query().Get("session"))
	if err != nil {
		http.Error(w, err.Error(), http.StatusNotFound)
		return
	}
	ref, err := imageRef(r.URL.Query())
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}

	media, body, err := s.chat.Image(r.Context(), target, ref)
	if err != nil {
		chatFail(w, err)
		return
	}
	w.Header().Set("Content-Type", media)
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Cache-Control", "private, max-age=31536000, immutable")
	w.Header().Set("Content-Length", strconv.Itoa(len(body)))
	_, _ = w.Write(body)
}

// imageRef reads which picture is asked for. A file the panel sent goes by its
// name alone: it is not in the transcript, and the collector serves it only
// from the directory the executor keeps such files in. Any other picture goes
// by where it lies in the transcript — the record, the block and, for one a
// call returned, its place in the result.
func imageRef(q url.Values) (chat.ImageRef, error) {
	if name := q.Get("upload"); name != "" {
		return chat.ImageRef{Upload: name}, nil
	}
	pos, err := strconv.ParseInt(q.Get("pos"), 10, 64)
	if err != nil || pos < 0 {
		return chat.ImageRef{}, errors.New("an attachment position is required")
	}
	index, err := strconv.Atoi(q.Get("i"))
	if err != nil || index < 0 {
		return chat.ImageRef{}, errors.New("an attachment number is required")
	}
	ref := chat.ImageRef{Pos: pos, Index: index}
	if v := q.Get("part"); v != "" {
		part, err := strconv.Atoi(v)
		if err != nil || part < 0 {
			return chat.ImageRef{}, errors.New("the place of a picture in the result of a call is a number")
		}
		ref.Part = &part
	}
	return ref, nil
}

func (s *Server) apiChatCall(w http.ResponseWriter, r *http.Request) {
	if !s.chat.Available() {
		http.Error(w, "chat is unavailable: the collector socket is not mounted", http.StatusServiceUnavailable)
		return
	}
	target, err := s.chatTarget(r, r.URL.Query().Get("session"))
	if err != nil {
		http.Error(w, err.Error(), http.StatusNotFound)
		return
	}
	pos, err := strconv.ParseInt(r.URL.Query().Get("pos"), 10, 64)
	if err != nil || pos < 0 {
		http.Error(w, "a call position is required", http.StatusBadRequest)
		return
	}
	index, err := strconv.Atoi(r.URL.Query().Get("i"))
	if err != nil || index < 0 {
		http.Error(w, "a call number is required", http.StatusBadRequest)
		return
	}

	call, err := s.chat.CallOf(r.Context(), target, pos, index)
	if err != nil {
		chatFail(w, err)
		return
	}
	if !call.Pending {
		w.Header().Set("Cache-Control", "private, max-age=31536000, immutable")
	}
	writeJSON(w, call)
}

func (s *Server) apiChatText(w http.ResponseWriter, r *http.Request) {
	if !s.chat.Available() {
		http.Error(w, "chat is unavailable: the collector socket is not mounted", http.StatusServiceUnavailable)
		return
	}
	target, err := s.chatTarget(r, r.URL.Query().Get("session"))
	if err != nil {
		http.Error(w, err.Error(), http.StatusNotFound)
		return
	}
	ref, err := textRef(r.URL.Query())
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	got, err := s.chat.TextOf(r.Context(), target, ref)
	if err != nil {
		chatFail(w, err)
		return
	}
	writeJSON(w, got)
}

func textRef(q url.Values) (chat.TextRef, error) {
	pos, err := strconv.ParseInt(q.Get("pos"), 10, 64)
	if err != nil || pos < 0 {
		return chat.TextRef{}, errors.New("a message position is required")
	}
	role := q.Get("role")
	if role != "me" && role != "ai" && role != "mind" && role != "plan" {
		return chat.TextRef{}, errors.New("a message role is required")
	}
	nth := 0
	if v := q.Get("nth"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n < 0 {
			return chat.TextRef{}, errors.New("the row number must be a non-negative integer")
		}
		nth = n
	}
	head := q.Get("head")
	if head == "" {
		return chat.TextRef{}, errors.New("the beginning of the text is required")
	}
	if len(head) > chat.MaxTextHead {
		return chat.TextRef{}, errors.New("the text prefix is too long")
	}
	at := q.Get("at")
	if len(at) > 128 {
		return chat.TextRef{}, errors.New("the timestamp is too long")
	}
	return chat.TextRef{Pos: pos, Role: role, Nth: nth, Head: head, At: at}, nil
}

func (s *Server) apiChatTask(w http.ResponseWriter, r *http.Request) {
	if !s.chat.Available() {
		http.Error(w, "chat is unavailable: the collector socket is not mounted", http.StatusServiceUnavailable)
		return
	}
	target, err := s.chatTarget(r, r.URL.Query().Get("session"))
	if err != nil {
		http.Error(w, err.Error(), http.StatusNotFound)
		return
	}
	task := r.URL.Query().Get("task")
	if task == "" {
		http.Error(w, "a task id is required", http.StatusBadRequest)
		return
	}
	reply, err := s.chat.TaskOutput(r.Context(), target, task)
	if err != nil {
		chatFail(w, err)
		return
	}
	writeJSON(w, map[string]any{"text": reply.Text, "cut": reply.Cut, "size": reply.Size})
}

// apiChatObserver reads the end of the log of an observer the conversation
// started, as a background task's output is read: the collector reads it from
// the directory the executor keeps the observer in, for that conversation
// alone.
func (s *Server) apiChatObserver(w http.ResponseWriter, r *http.Request) {
	if !s.chat.Available() {
		http.Error(w, "chat is unavailable: the collector socket is not mounted", http.StatusServiceUnavailable)
		return
	}
	target, err := s.chatTarget(r, r.URL.Query().Get("session"))
	if err != nil {
		http.Error(w, err.Error(), http.StatusNotFound)
		return
	}
	id := r.URL.Query().Get("observer")
	if id == "" {
		http.Error(w, "an observer id is required", http.StatusBadRequest)
		return
	}
	reply, err := s.chat.ObserverLog(r.Context(), target, id)
	if err != nil {
		chatFail(w, err)
		return
	}
	writeJSON(w, map[string]any{"text": reply.Text, "cut": reply.Cut, "size": reply.Size})
}

func (s *Server) apiChatAgent(w http.ResponseWriter, r *http.Request) {
	if !s.chat.Available() {
		http.Error(w, "chat is unavailable: the collector socket is not mounted", http.StatusServiceUnavailable)
		return
	}
	target, err := s.chatTarget(r, r.URL.Query().Get("session"))
	if err != nil {
		http.Error(w, err.Error(), http.StatusNotFound)
		return
	}
	name := r.URL.Query().Get("name")
	if name == "" {
		http.Error(w, "an agent name is required", http.StatusBadRequest)
		return
	}
	letters, err := s.chat.AgentMail(r.Context(), target.Session, name)
	if err != nil {
		chatFail(w, err)
		return
	}
	writeJSON(w, map[string]any{"letters": letters})
}

func (s *Server) apiChatFile(w http.ResponseWriter, r *http.Request) {
	if !s.chat.Available() {
		http.Error(w, "chat is unavailable: the collector socket is not mounted", http.StatusServiceUnavailable)
		return
	}
	target, err := s.chatTarget(r, r.URL.Query().Get("session"))
	if err != nil {
		http.Error(w, err.Error(), http.StatusNotFound)
		return
	}
	path := r.URL.Query().Get("path")
	if path == "" {
		http.Error(w, "a file path is required", http.StatusBadRequest)
		return
	}
	offset, _ := strconv.ParseInt(r.URL.Query().Get("offset"), 10, 64)
	size, _ := strconv.Atoi(r.URL.Query().Get("bytes"))
	reply, err := s.chat.FileOf(r.Context(), target, path, offset, size)
	if err != nil {
		chatFail(w, err)
		return
	}
	writeJSON(w, map[string]any{"text": reply.Text, "cut": reply.Cut,
		"size": reply.Size, "name": reply.Name, "binary": reply.Binary,
		"kind": reply.Kind, "offset": reply.Offset, "next": reply.Next,
		"tooBig": reply.TooBig, "media": reply.Media, "data": reply.Data,
		"mode": reply.Mode})
}

// downloadChunk is how much of a file the panel asks for at a time: a range
// travels base64-encoded, and one this size is held in memory while it is
// written out. The file never is.
const downloadChunk = 1024 * 1024

// downloadCap is the largest file the panel hands over whole: saved, or shown
// in place as a PDF or a picture. A file crosses the socket range by range,
// and the collector on the other end is carrying the feeds of every session at
// the same time: past this size the saving stops being a download and becomes
// a wait. A file over the cap is refused by its size — half a file handed over
// as the whole of it is worse than a refusal.
//
// A sound or a clip played in place is not held to it. The player asks for
// the ranges it plays, and the collector is asked for the next range only once
// the one before it has gone out, so what crosses the socket follows the
// playing, not the size of the file: a film plays as a song does.
const downloadCap = 128 << 20

func (s *Server) apiChatDownload(w http.ResponseWriter, r *http.Request) {
	if !s.chat.Available() {
		http.Error(w, "chat is unavailable: the collector socket is not mounted", http.StatusServiceUnavailable)
		return
	}
	target, err := s.chatTarget(r, r.URL.Query().Get("session"))
	if err != nil {
		http.Error(w, err.Error(), http.StatusNotFound)
		return
	}
	want := r.URL.Query().Get("path")
	if want == "" {
		http.Error(w, "a file path is required", http.StatusBadRequest)
		return
	}
	// The path is checked by the one that reads it — the same check the viewer
	// goes through. The panel itself never opens a file: a second way to the
	// disk would be a way around that check.
	first, err := s.chat.RawFile(r.Context(), target, want, 0, downloadChunk)
	if err != nil {
		chatFail(w, err)
		return
	}
	if first.Kind != "raw" {
		http.Error(w, "the collector on this host does not hand over files by ranges: "+
			"it is older than the panel and has to be restarted", http.StatusBadGateway)
		return
	}

	// The viewer may ask for the file to be shown in place instead of saved,
	// and it gets that only for a file the browser shows without running
	// anything in it. Everything else is saved whatever was asked.
	inline := r.URL.Query().Get("inline") == "1" && shownInPlace(first.Media)
	played := inline && playedInPlace(first.Media)
	if first.Size > downloadCap && !played {
		http.Error(w, fmt.Sprintf("the file is too large to hand over: %d bytes against the %d "+
			"the panel carries", first.Size, downloadCap), http.StatusRequestEntityTooLarge)
		return
	}
	head, err := base64.StdEncoding.DecodeString(first.Data)
	if err != nil {
		http.Error(w, "the collector sent the file in a form that does not decode: "+err.Error(),
			http.StatusBadGateway)
		return
	}

	fileHead(w, versionedName(first.Name, first.Mtime), first.Media, inline)
	if played {
		// A proxy in front reads an answer ahead of its reader unless told not
		// to, and the range a player opens runs to the end of the file: the
		// whole film would cross the collector at the speed of the proxy's disk.
		w.Header().Set("X-Accel-Buffering", "no")
	}
	// A player asks by Range for where it seeks to, and a save cut off halfway
	// asks for the rest. A save resumes against the time of the last change: a
	// file changed since gets the whole new file, not its tail glued to the old
	// head.
	changed, _ := time.Parse(time.RFC3339, first.Mtime)
	http.ServeContent(w, r, "", changed, &fileRanges{ctx: r.Context(), chat: s.chat,
		target: target, path: want, size: first.Size, at: first.Offset, raw: head})
}

// fileRanges is a file of a conversation as a stream that seeks, read the way
// the panel reads one — by the collector's ranges, one held at a time — for
// http.ServeContent to cut the ranges of an answer from. A range that never
// arrives leaves the answer shorter than the length declared in the header:
// the browser calls such a download broken, which is what it is — the
// alternative is a file that looks whole and is not.
type fileRanges struct {
	ctx    context.Context
	chat   *chat.Client
	target chatTarget
	path   string
	size   int64
	pos    int64

	// at and raw are the range in hand: where it starts and its bytes.
	at  int64
	raw []byte
}

func (f *fileRanges) Read(p []byte) (int, error) {
	if f.pos >= f.size {
		return 0, io.EOF
	}
	if f.pos < f.at || f.pos >= f.at+int64(len(f.raw)) {
		if err := f.fetch(); err != nil {
			return 0, err
		}
	}
	n := copy(p, f.raw[f.pos-f.at:])
	f.pos += int64(n)
	return n, nil
}

// fetch asks the collector for the range that starts at the position.
func (f *fileRanges) fetch() error {
	found, err := f.chat.RawFile(f.ctx, f.target, f.path, f.pos, downloadChunk)
	if err != nil {
		log.Printf("file download: %s broke off at %d bytes: %v", f.path, f.pos, err)
		return err
	}
	raw, err := base64.StdEncoding.DecodeString(found.Data)
	if err != nil {
		log.Printf("file download: %s did not decode at %d bytes: %v", f.path, f.pos, err)
		return err
	}
	if found.Offset != f.pos || len(raw) == 0 {
		log.Printf("file download: the collector stopped at %d bytes of %d of %s", f.pos, f.size, f.path)
		return io.ErrUnexpectedEOF
	}
	f.at, f.raw = f.pos, raw
	return nil
}

func (f *fileRanges) Seek(offset int64, whence int) (int64, error) {
	switch whence {
	case io.SeekCurrent:
		offset += f.pos
	case io.SeekEnd:
		offset += f.size
	}
	if offset < 0 {
		return 0, errors.New("a seek before the start of the file")
	}
	f.pos = offset
	return offset, nil
}

// shownInPlace reports whether the browser may show the file in place, as a
// document of the panel's own origin: a PDF, a picture other than SVG, a
// sound and a clip. A page from a project directory shown that way would run
// its script with the panel's cookies, and a picture in SVG is a page too. A
// PDF renders without running anything of the sort, and a phone has a viewer
// of its own for it; any other picture, a sound and a clip are decoded and run
// nothing at all.
func shownInPlace(media string) bool {
	switch {
	case media == "application/pdf", playedInPlace(media):
		return true
	case strings.HasPrefix(media, "image/"):
		return media != "image/svg+xml"
	}
	return false
}

// playedInPlace reports whether the file is one the viewer plays from its
// address: a sound or a clip, the whole of either type.
func playedInPlace(media string) bool {
	return strings.HasPrefix(media, "audio/") || strings.HasPrefix(media, "video/")
}

// fileHead tells the browser what the answer is and whether to save it or to
// show it in place. The quoted name keeps ASCII alone — a quote or a letter
// outside it parts a browser from the whole name — and the real one goes
// beside it, encoded.
func fileHead(w http.ResponseWriter, name, media string, inline bool) {
	if name == "" {
		name = "file"
	}
	if media == "" {
		media = "application/octet-stream"
	}
	way := "attachment"
	if inline {
		way = "inline"
	}
	w.Header().Set("Content-Type", media)
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Content-Disposition",
		fmt.Sprintf("%s; filename=%q; filename*=UTF-8''%s", way, asciiName(name), escapeName(name)))
}

// versionedName is the name a file is handed over under: the name it has on
// disk with the minute of its last change before the extension. A phone keeps
// its downloads by name, and a file under a name that is already there is not
// fetched again — the copy on the phone is opened instead, however old. The
// stamp goes on the saved file as well as on the one shown in place: a copy
// saved under the bare name would be the one the next "open" stumbles on.
// Without the time, which an older collector does not send, the name stays
// as it is.
func versionedName(name, mtime string) string {
	if name == "" || mtime == "" {
		return name
	}
	at, err := time.Parse(time.RFC3339, mtime)
	if err != nil {
		return name
	}
	// A leading dot is not an extension: ".env" is a name with none.
	ext := ""
	if dot := strings.LastIndexByte(name, '.'); dot > 0 {
		ext = name[dot:]
	}
	return strings.TrimSuffix(name, ext) + " " + at.Format("2006-01-02 15-04") + ext
}

// asciiName is the name for browsers that read the quoted one only.
func asciiName(name string) string {
	out := make([]byte, 0, len(name))
	for i := 0; i < len(name); i++ {
		if c := name[i]; c >= 0x20 && c < 0x7f && c != '"' && c != '\\' {
			out = append(out, c)
			continue
		}
		out = append(out, '_')
	}
	return string(out)
}

// escapeName is the name as RFC 5987 asks for it.
func escapeName(name string) string {
	const safe = "!#$&+-.^_`|~"
	var out strings.Builder
	for i := 0; i < len(name); i++ {
		c := name[i]
		switch {
		case c >= 'a' && c <= 'z', c >= 'A' && c <= 'Z', c >= '0' && c <= '9',
			strings.IndexByte(safe, c) >= 0:
			out.WriteByte(c)
		default:
			fmt.Fprintf(&out, "%%%02X", c)
		}
	}
	return out.String()
}

func (s *Server) apiSessionsArchive(w http.ResponseWriter, r *http.Request) {
	if !s.chat.Available() {
		http.Error(w, "the archive is unavailable: the collector socket is not mounted", http.StatusServiceUnavailable)
		return
	}
	q := r.URL.Query()
	limit, _ := strconv.Atoi(q.Get("limit"))
	offset, _ := strconv.Atoi(q.Get("offset"))
	var skip []string
	if raw := q.Get("skip"); raw != "" {
		skip = strings.Split(raw, ",")
	}
	var ids []string
	for _, raw := range q["id"] {
		for _, part := range strings.Split(raw, ",") {
			id := strings.TrimSpace(part)
			if id == "" {
				continue
			}
			if !uuidRE.MatchString(id) {
				http.Error(w, "the conversation id does not look like an id", http.StatusBadRequest)
				return
			}
			ids = append(ids, id)
		}
	}
	if len(ids) > 2000 {
		http.Error(w, "the archive accepts at most 2000 conversation ids", http.StatusBadRequest)
		return
	}

	req := chat.ArchiveReq{
		Limit:         limit,
		Offset:        offset,
		Skip:          skip,
		Q:             strings.TrimSpace(q.Get("q")),
		Conversations: ids,
	}
	var picks []string
	for _, name := range q["profile"] {
		if name = strings.TrimSpace(name); name != "" {
			picks = append(picks, name)
		}
	}
	byID, err := s.contourPicks(r.Context(), q["contour"])
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	picks = append(picks, byID...)
	if raw := q.Get("project"); raw != "" {
		if err := s.projectArchive(r.Context(), raw, &req); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
	}
	if len(picks) == 1 {
		req.Profile = picks[0]
	} else if len(picks) > 1 {
		req.Profiles = picks
	}

	page, err := s.chat.Archive(r.Context(), req)
	if err != nil {
		chatFail(w, err)
		return
	}
	s.placeArchive(r.Context(), page.Rows)
	s.lastOfArchive(r.Context(), page.Rows)
	s.parentOfArchive(r.Context(), page.Rows)
	writeJSON(w, page)
}

const sessionNamesTTL = time.Minute

type sessionNamesCache struct {
	mu      sync.Mutex
	entries map[int]cachedSessionNames
}

type cachedSessionNames struct {
	names   []chat.SessionName
	expires time.Time
}

func (s *Server) apiSessionsNames(w http.ResponseWriter, r *http.Request) {
	if !s.chat.Available() {
		http.Error(w, "session names are unavailable: the collector socket is not mounted", http.StatusServiceUnavailable)
		return
	}
	days := 7
	if raw := strings.TrimSpace(r.URL.Query().Get("days")); raw != "" {
		n, err := strconv.Atoi(raw)
		if err != nil || n < 1 || n > 30 {
			http.Error(w, "days must be between 1 and 30", http.StatusBadRequest)
			return
		}
		days = n
	}
	now := time.Now()
	s.sessionNames.mu.Lock()
	if hit, ok := s.sessionNames.entries[days]; ok && now.Before(hit.expires) {
		names := hit.names
		s.sessionNames.mu.Unlock()
		writeJSON(w, map[string]any{"names": names})
		return
	}
	s.sessionNames.mu.Unlock()

	names, err := s.chat.SessionNames(r.Context(), days)
	if err != nil {
		chatFail(w, err)
		return
	}
	s.sessionNames.mu.Lock()
	if s.sessionNames.entries == nil {
		s.sessionNames.entries = make(map[int]cachedSessionNames)
	}
	s.sessionNames.entries[days] = cachedSessionNames{names: names, expires: now.Add(sessionNamesTTL)}
	s.sessionNames.mu.Unlock()
	writeJSON(w, map[string]any{"names": names})
}

// projectArchive sends ownership before pagination, so worktrees count in the
// total even after their directories are gone.
func (s *Server) projectArchive(ctx context.Context, raw string, req *chat.ArchiveReq) error {
	id, err := strconv.Atoi(raw)
	if err != nil || id <= 0 {
		return fmt.Errorf("project %q is not an id of the map", raw)
	}
	if s.db == nil {
		return errors.New("the archive of a project needs the map, and the database is not configured")
	}
	list, err := s.db.Profiles(ctx)
	if err != nil {
		return fmt.Errorf("the map is unavailable: %w", err)
	}
	found, ok := projectByID(list, id)
	if !ok {
		return fmt.Errorf("there is no project %d in the map — refresh the page", id)
	}
	req.Under = found.project.Path
	req.UnderPaths = append([]string{found.project.Path}, found.project.PreviousPaths...)
	req.PathRoots = s.db.ProjectRoots()
	req.Project = &chat.ArchiveProjectFilter{ID: id, Worktrees: s.worktrees()}
	for _, profile := range list {
		for _, group := range profile.Groups {
			for _, p := range group.Projects {
				req.Project.Paths = append(req.Project.Paths, chat.ArchiveProjectPath{
					ID: p.ID, Path: p.Path, PreviousPaths: p.PreviousPaths,
				})
				if p.ID != id {
					req.ExcludePaths = append(req.ExcludePaths, p.Path)
				}
			}
		}
	}
	hostID, err := s.db.HostID(ctx, s.hostName)
	if err != nil {
		return fmt.Errorf("the host of the saved projects is unavailable: %w", err)
	}
	req.Project.Saved, err = s.db.LivingConversationsOf(ctx, hostID, id)
	if err != nil {
		return fmt.Errorf("the saved projects are unavailable: %w", err)
	}
	return nil
}

func (s *Server) placeArchive(ctx context.Context, rows []chat.ArchiveRow) {
	if s.db == nil || len(rows) == 0 {
		return
	}
	list, err := s.db.Profiles(ctx)
	if err != nil {
		log.Printf("session archive: the profile map is unavailable, the rows go without a project: %v", err)
		return
	}
	placeRows(rows, list, s.worktrees(), s.db.ProjectRoots())
	var conversations []string
	for _, row := range rows {
		if row.Project == nil && row.SessionID != "" {
			conversations = append(conversations, row.SessionID)
		}
	}
	if len(conversations) == 0 {
		return
	}
	hostID, err := s.db.HostID(ctx, s.hostName)
	if err != nil {
		log.Printf("session archive: the host of the saved projects is unavailable: %v", err)
		return
	}
	projects, err := s.db.LivingProjects(ctx, hostID, conversations)
	if err != nil {
		log.Printf("session archive: the saved projects are unavailable: %v", err)
		return
	}
	// A removed worktree leaves no directory to resolve. Its saved project is
	// only a fallback: current ownership and transcript slugs still win.
	for i := range rows {
		if rows[i].Project != nil {
			continue
		}
		if found, ok := projectByID(list, projects[rows[i].SessionID]); ok {
			rows[i].Project = found.ref()
		}
	}
}

func (s *Server) parentOfArchive(ctx context.Context, rows []chat.ArchiveRow) {
	if s.db == nil || len(rows) == 0 {
		return
	}
	var conversations []string
	for _, row := range rows {
		if row.SessionID != "" {
			conversations = append(conversations, row.SessionID)
		}
	}
	if len(conversations) == 0 {
		return
	}
	hostID, err := s.db.HostID(ctx, s.hostName)
	if err != nil {
		log.Printf("session archive: the host of parent links is unavailable: %v", err)
		return
	}
	parents, err := s.db.LivingParents(ctx, hostID, conversations)
	if err != nil {
		log.Printf("session archive: parent links are unavailable: %v", err)
		return
	}
	for i := range rows {
		lp, ok := parents[rows[i].SessionID]
		if !ok || lp.Parent == "" || lp.Outside {
			continue
		}
		rows[i].Parent = &chat.ArchiveParent{Session: lp.Parent, SessionID: lp.ParentConversation}
	}
}

// placeRows gives every archived conversation the project it ran in, found
// by its directory the way a resume of it finds it — a worktree kept beside
// its repository included — and failing that by the directory claude keeps
// its transcript under.
func placeRows(rows []chat.ArchiveRow, list []store.Profile, worktreeOf map[string]string, roots []string) {
	bySlug := make(map[string]*chat.ArchiveProject)
	for _, profile := range list {
		for _, group := range profile.Groups {
			for _, p := range group.Projects {
				slug := archiveSlug(strings.TrimRight(p.Path, "/"))
				if _, taken := bySlug[slug]; slug == "" || taken {
					continue
				}
				bySlug[slug] = mapProject{profile: profile, group: group.Name, project: p}.ref()
			}
		}
	}

	for i := range rows {
		if found, ok := projectAt(list, rows[i].CWD, worktreeOf, roots); ok {
			rows[i].Project = found.ref()
			continue
		}
		if found, ok := bySlug[rows[i].Slug]; ok && rows[i].Slug != "" {
			rows[i].Project = found
		}
	}
}

var archiveSlugRep = strings.NewReplacer("/", "-", "_", "-", ".", "-")

func archiveSlug(dir string) string {
	return archiveSlugRep.Replace(strings.TrimRight(dir, "/"))
}

const chatPoll = 1500 * time.Millisecond

func (s *Server) apiChatStream(w http.ResponseWriter, r *http.Request) {
	if !s.chat.Available() {
		http.Error(w, "chat is unavailable: the collector socket is not mounted", http.StatusServiceUnavailable)
		return
	}
	name := r.URL.Query().Get("session")
	target, err := s.chatTarget(r, name)
	if err != nil {
		http.Error(w, err.Error(), http.StatusNotFound)
		return
	}

	rc := http.NewResponseController(w)
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("X-Accel-Buffering", "no")
	w.WriteHeader(http.StatusOK)
	rc.Flush()

	send := func(event string, payload any) bool {
		body, err := json.Marshal(payload)
		if err != nil {
			return false
		}
		if _, err := fmt.Fprintf(w, "event: %s\ndata: %s\n\n", event, body); err != nil {
			return false
		}
		return rc.Flush() == nil
	}

	after := int64(-1)
	if v := r.URL.Query().Get("after"); v != "" {
		if n, err := strconv.ParseInt(v, 10, 64); err == nil {
			after = n
		}
	}

	ticker := time.NewTicker(chatPoll)
	defer ticker.Stop()
	lastState := ""
	for {
		select {
		case <-r.Context().Done():
			return
		case <-ticker.C:
		}

		req := chat.Req{Session: target.Session, Subagent: target.Subagent, Parent: target.Parent, Limit: 40,
			State: target.Subagent == ""}
		if after >= 0 {
			pos := after
			req.After = &pos
		}
		reply, err := s.chat.Feed(r.Context(), req)
		if err != nil {
			if r.Context().Err() != nil {
				return
			}
			if !send("trouble", map[string]string{"error": err.Error()}) {
				return
			}
			continue
		}
		if reply.State != nil {
			if body, err := json.Marshal(reply.State); err == nil && string(body) != lastState {
				lastState = string(body)
				if !send("state", reply.State) {
					return
				}
			}
		}
		if len(reply.Items) == 0 {
			continue
		}
		if reply.Last != nil {
			after = *reply.Last
		}
		if !send("chat", map[string]any{"items": reply.Items, "total": reply.Total}) {
			return
		}
	}
}
