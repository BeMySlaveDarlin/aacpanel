package main

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"path"
	"strings"
	"time"

	"aacpanel/internal/act"
	"aacpanel/internal/host"
	"aacpanel/internal/notify"
	personrequest "aacpanel/internal/request"
	"aacpanel/internal/store"
)

func (s *Server) apiAct(w http.ResponseWriter, r *http.Request) {
	if s.db == nil || s.host == nil {
		http.Error(w, "acts need the database and the host snapshot", http.StatusServiceUnavailable)
		return
	}
	var body struct {
		Conversation string `json:"conversation"`
		act.Input
	}
	d := json.NewDecoder(http.MaxBytesReader(w, r.Body, 65536))
	d.DisallowUnknownFields()
	if err := d.Decode(&body); err != nil {
		http.Error(w, "the act was not parsed", http.StatusBadRequest)
		return
	}
	body.Input.Clean()
	if err := body.Validate(); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	if body.ID == "" && body.Kind != "do" && body.Kind != "secret" {
		http.Error(w, "only do and secret acts can be created here", http.StatusBadRequest)
		return
	}
	if body.Kind == "do" && body.Body.Chain == nil {
		http.Error(w, "steps must be a chain", http.StatusBadRequest)
		return
	}
	s.createAct(w, r, body.Conversation, body.Input)
}

// The caller supplies a conversation, never a target session chosen by the model.
func (s *Server) createAct(w http.ResponseWriter, r *http.Request, conversation string, input act.Input) {
	if s.db == nil || s.host == nil {
		http.Error(w, "acts need the database and the host snapshot", http.StatusServiceUnavailable)
		return
	}
	live, ok := s.host.LiveSessionOf(conversation)
	if !ok || live.Outside || live.Name == "" {
		http.Error(w, "the caller has no live session the panel can answer", http.StatusConflict)
		return
	}
	if input.ID != "" {
		s.operateChain(w, r, live, input)
		return
	}
	row, err := s.putAct(r.Context(), live, input)
	if err != nil {
		actError(w, err)
		return
	}
	writeJSON(w, map[string]string{"id": row.ID})
}

func (s *Server) putAct(ctx context.Context, live host.LiveSession, input act.Input) (act.Record, error) {
	row, err := s.db.CreateAct(ctx, live.SessionID, live.Name, input)
	if err != nil {
		return row, err
	}
	// secret_ask calls the phone after it has a durable act.
	from, _ := row.CommandWindow()
	if row.Kind == "do" && s.push != nil && from == "" {
		s.push.Send(notify.Requested(notify.Session{ID: live.SessionID, Name: live.Name, CWD: live.CWD}, row.ID, row.Title))
	}
	return row, nil
}

func actError(w http.ResponseWriter, err error) {
	code := http.StatusServiceUnavailable
	if errors.Is(err, store.ErrActClosed) {
		code = http.StatusConflict
	}
	http.Error(w, err.Error(), code)
}
func (s *Server) apiActs(w http.ResponseWriter, r *http.Request) {
	if s.db == nil {
		http.Error(w, "acts need the database", http.StatusServiceUnavailable)
		return
	}
	id := r.URL.Query().Get("session")
	if !uuidRE.MatchString(id) {
		http.Error(w, "the conversation id does not look like an id", http.StatusBadRequest)
		return
	}
	rows, err := s.db.ActsOf(r.Context(), id)
	if err != nil {
		actError(w, err)
		return
	}
	if rows == nil {
		rows = []act.Record{}
	}
	writeJSON(w, map[string]any{"acts": rows})
}

// apiActGet returns one stored act by its id regardless of which conversation
// created it, so a waiting card from an earlier conversation can open directly.
func (s *Server) apiActGet(w http.ResponseWriter, r *http.Request) {
	if s.db == nil {
		http.Error(w, "acts need the database", http.StatusServiceUnavailable)
		return
	}
	id := r.PathValue("id")
	if !personrequest.ValidID(id) {
		http.Error(w, "the act id is not valid", http.StatusBadRequest)
		return
	}
	row, ok, err := s.db.ActByID(r.Context(), id)
	if err != nil {
		actError(w, err)
		return
	}
	if !ok {
		http.Error(w, "the act was not found", http.StatusNotFound)
		return
	}
	writeJSON(w, map[string]any{"act": row})
}

type actReply struct {
	lease        *store.ActAnswer
	answer, note string
	ctx          context.Context
	cancel       context.CancelFunc
}

func (a *actReply) close() { a.lease.Close(a.ctx); a.cancel() }

// prepareActAnswer locks any open act so a person can answer, decline or cancel
// it regardless of which conversation created it or whether its session is live.
func (s *Server) prepareActAnswer(r *http.Request, params map[string]any) (*actReply, error) {
	id, _ := params["act"].(string)
	if !personrequest.ValidID(id) {
		return nil, errors.New("the act id is not valid")
	}
	if s.db == nil {
		return nil, errors.New("acts need the database")
	}
	// Closing a page must not unlock a row while the executor still takes it.
	ctx, cancel := context.WithTimeout(context.WithoutCancel(r.Context()), execTimeout+5*time.Second)
	lease, err := s.db.LockAct(ctx, id)
	if err != nil {
		cancel()
		return nil, err
	}
	if lease.Record.Kind == "ask" {
		lease.Close(ctx)
		cancel()
		return nil, store.ErrActClosed
	}
	answer, _ := params["answer"].(string)
	note, _ := params["note"].(string)
	return &actReply{lease: lease, answer: answer, note: note, ctx: ctx, cancel: cancel}, nil
}

// projectIdentity identifies a map project or, outside the map, a canonical
// working directory so a session can operate on acts from its earlier
// conversations in the same project without crossing into another project.
type projectIdentity struct {
	projectID int
	dir       string
}

func (p projectIdentity) known() bool { return p.projectID > 0 || p.dir != "" }

func (p projectIdentity) same(other projectIdentity) bool {
	if !p.known() || !other.known() {
		return false
	}
	if p.projectID > 0 || other.projectID > 0 {
		return p.projectID > 0 && p.projectID == other.projectID
	}
	return p.dir != "" && p.dir == other.dir
}

type projectResolver struct {
	profiles  []store.Profile
	worktrees map[string]string
	roots     []string
}

func (s *Server) newProjectResolver(ctx context.Context) (projectResolver, error) {
	profiles, err := s.db.Profiles(ctx)
	if err != nil {
		return projectResolver{}, err
	}
	return projectResolver{
		profiles:  profiles,
		worktrees: s.worktrees(),
		roots:     s.db.ProjectRoots(),
	}, nil
}

func (r projectResolver) of(projectID int, cwd string) projectIdentity {
	if cwd != "" {
		if found, ok := projectAt(r.profiles, cwd, r.worktrees, r.roots); ok {
			return projectIdentity{projectID: found.project.ID}
		}
	}
	if projectID > 0 {
		return projectIdentity{projectID: projectID}
	}
	dir := strings.TrimRight(strings.TrimSpace(cwd), "/")
	if dir == "" {
		return projectIdentity{}
	}
	clean := path.Clean(dir)
	if base, ok := r.worktrees[clean]; ok && base != "" {
		clean = path.Clean(base)
	}
	return projectIdentity{dir: clean}
}

func (s *Server) conversationProjectWith(ctx context.Context, res projectResolver, conversation string) (projectIdentity, error) {
	if conversation == "" {
		return projectIdentity{}, nil
	}
	if s.host != nil {
		if live, ok := s.host.LiveSessionOf(conversation); ok {
			return res.of(0, live.CWD), nil
		}
	}
	origin, err := s.lookupConversation(ctx, "", conversation, nil)
	if err != nil {
		return projectIdentity{}, err
	}
	return res.of(origin.project, origin.cwd), nil
}

func (s *Server) sameConversationProject(ctx context.Context, actConv string, caller host.LiveSession) (bool, error) {
	if actConv == "" {
		return false, nil
	}
	if actConv == caller.SessionID {
		return true, nil
	}
	res, err := s.newProjectResolver(ctx)
	if err != nil {
		return false, err
	}
	callerProj := res.of(0, caller.CWD)
	if !callerProj.known() {
		return false, nil
	}
	actProj, err := s.conversationProjectWith(ctx, res, actConv)
	if err != nil {
		return false, err
	}
	return callerProj.same(actProj), nil
}

// actOwnedByCaller admits the act's conversation and any live conversation of
// the same session name in the same project (across restarts, conversions and
// resets), while refusing other session names and other projects.
func (s *Server) actOwnedByCaller(ctx context.Context, row act.Record, caller host.LiveSession) (bool, error) {
	if row.Conversation == caller.SessionID {
		return true, nil
	}
	if row.Session == "" || !caller.MatchesName(row.Session) {
		return false, nil
	}
	return s.sameConversationProject(ctx, row.Conversation, caller)
}

// actLiveSession finds the live reachable session that should receive an act's
// outcome: first the session running the act's conversation, then a live
// session of the same name (scoped to the act's project when known).
func (s *Server) actLiveSession(ctx context.Context, row act.Record) (host.LiveSession, bool) {
	if s.host == nil {
		return host.LiveSession{}, false
	}
	reachable := func(live host.LiveSession) bool {
		return !live.Outside && live.Transport != "bg" && live.Name != ""
	}
	if live, ok := s.host.LiveSessionOf(row.Conversation); ok && reachable(live) {
		return live, true
	}
	if row.Session == "" {
		return host.LiveSession{}, false
	}
	var candidates []host.LiveSession
	for _, live := range s.host.SessionsNamed(row.Session) {
		if reachable(live) {
			candidates = append(candidates, live)
		}
	}
	if len(candidates) == 0 {
		return host.LiveSession{}, false
	}
	if s.db != nil {
		if res, err := s.newProjectResolver(ctx); err == nil {
			if actProj, err := s.conversationProjectWith(ctx, res, row.Conversation); err == nil && actProj.known() {
				var matched []host.LiveSession
				for _, live := range candidates {
					if res.of(0, live.CWD).same(actProj) {
						matched = append(matched, live)
					}
				}
				if len(matched) == 1 {
					return matched[0], true
				}
				return host.LiveSession{}, false
			}
		}
	}
	if len(candidates) == 1 {
		return candidates[0], true
	}
	return host.LiveSession{}, false
}
