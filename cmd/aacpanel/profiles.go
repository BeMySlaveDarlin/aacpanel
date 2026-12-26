package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"path/filepath"
	"strconv"
	"strings"

	"aacpanel/internal/accounttoken"
	"aacpanel/internal/action"
	"aacpanel/internal/contourhome"
	"aacpanel/internal/contours"
	"aacpanel/internal/host"
	"aacpanel/internal/launcher"
	"aacpanel/internal/schema"
	"aacpanel/internal/store"
)

const profileBodyMax = 64 << 10

func (s *Server) apiProfiles(w http.ResponseWriter, r *http.Request) {
	if !s.profilesReady(w) {
		return
	}
	s.writeProfiles(w, r, nil)
}

// apiProfilesSchema answers what the launch parameters of the map are: the
// screens are drawn from it, and it needs no database — the schema is built
// into the service.
func (s *Server) apiProfilesSchema(w http.ResponseWriter, r *http.Request) {
	traits := map[string]host.ModelTrait{}
	if s.host != nil {
		traits = s.host.ModelTraits()
	}
	writeJSON(w, map[string]any{
		"params":  schema.Params(),
		"retired": schema.RetiredKeys(),
		"layers":  []string{schema.LayerClaude, schema.LayerPanel, schema.LayerAccount, schema.LayerContour, schema.LayerGroup, schema.LayerProject},
		// What each model takes: the efforts a screen offers for it and
		// whether it has auto. Empty until a session on the stream says it.
		"traits": traits,
	})
}

func (s *Server) apiCreateProfile(w http.ResponseWriter, r *http.Request) {
	if !s.profilesReady(w) {
		return
	}
	var body store.ProfileEdit
	if !decodeProfileBody(w, r, &body) {
		return
	}
	p, err := s.db.CreateProfile(r.Context(), body)
	if err != nil {
		profilesError(w, err)
		return
	}
	s.writeProfiles(w, r, map[string]any{"profile": p})
}

func (s *Server) apiUpdateProfile(w http.ResponseWriter, r *http.Request) {
	id, ok := s.profileID(w, r, "profile")
	if !ok {
		return
	}
	var body store.ProfileEdit
	if !decodeProfileBody(w, r, &body) {
		return
	}
	if body.Name != nil {
		if err := s.keepPersonalName(r.Context(), id, *body.Name); err != nil {
			profilesError(w, err)
			return
		}
	}
	if err := s.checkBindingHomes(r.Context(), store.BindContour, id, body.Bindings); err != nil {
		profilesError(w, err)
		return
	}
	p, err := s.db.UpdateProfile(r.Context(), id, body)
	if err != nil {
		profilesError(w, err)
		return
	}
	s.writeProfiles(w, r, map[string]any{"profile": p})
}

func (s *Server) apiDeleteProfile(w http.ResponseWriter, r *http.Request) {
	id, ok := s.profileID(w, r, "profile")
	if !ok {
		return
	}
	if err := s.db.DeleteProfile(r.Context(), id, cascadeAsked(r)); err != nil {
		profilesError(w, err)
		return
	}
	s.writeProfiles(w, r, nil)
}

func (s *Server) apiCreateGroup(w http.ResponseWriter, r *http.Request) {
	id, ok := s.profileID(w, r, "profile")
	if !ok {
		return
	}
	var body store.GroupEdit
	if !decodeProfileBody(w, r, &body) {
		return
	}
	g, err := s.db.CreateGroup(r.Context(), id, body)
	if err != nil {
		profilesError(w, err)
		return
	}
	s.writeProfiles(w, r, map[string]any{"group": g})
}

func (s *Server) apiUpdateGroup(w http.ResponseWriter, r *http.Request) {
	id, ok := s.profileID(w, r, "group")
	if !ok {
		return
	}
	var body store.GroupEdit
	if !decodeProfileBody(w, r, &body) {
		return
	}
	if err := s.checkBindingHomes(r.Context(), store.BindGroup, id, body.Bindings); err != nil {
		profilesError(w, err)
		return
	}
	g, err := s.db.UpdateGroup(r.Context(), id, body)
	if err != nil {
		profilesError(w, err)
		return
	}
	s.writeProfiles(w, r, map[string]any{"group": g})
}

func (s *Server) apiDeleteGroup(w http.ResponseWriter, r *http.Request) {
	id, ok := s.profileID(w, r, "group")
	if !ok {
		return
	}
	if err := s.db.DeleteGroup(r.Context(), id, cascadeAsked(r)); err != nil {
		profilesError(w, err)
		return
	}
	s.writeProfiles(w, r, nil)
}

func (s *Server) apiCreateProject(w http.ResponseWriter, r *http.Request) {
	id, ok := s.profileID(w, r, "group")
	if !ok {
		return
	}
	var body store.ProjectEdit
	if !decodeProfileBody(w, r, &body) {
		return
	}
	p, err := s.db.CreateProject(r.Context(), id, body)
	if err != nil {
		profilesError(w, err)
		return
	}
	if err := s.prepareProjectDir(r.Context(), p); err != nil {
		projectDirError(w, err)
		return
	}
	s.writeProfiles(w, r, map[string]any{"project": p})
}

func (s *Server) prepareProjectDir(ctx context.Context, p store.ProfileProject) error {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), execTimeout)
	defer cancel()

	err := s.makeProjectDir(ctx, p.Path)
	if err == nil {
		return nil
	}
	if _, drop := s.db.DeleteProject(ctx, p.ID); drop != nil {
		log.Printf("profile map: the directory for project %d was not created (%v), "+
			"and the entry was not rolled back either: %v", p.ID, err, drop)
		return fmt.Errorf("%w; and the map entry was not rolled back either (%v) — "+
			"delete project %d by hand, there is no directory behind it", err, drop, p.ID)
	}
	return fmt.Errorf("%w; the map entry was rolled back, nothing was added", err)
}

func (s *Server) makeProjectDir(ctx context.Context, path string) error {
	if s.exec == nil {
		return fmt.Errorf("%w: the directory %s has nobody to create it", action.ErrUnavailable, path)
	}
	resp, err := s.exec.Do(ctx, action.Request{
		ID:     requestID(0),
		Kind:   action.ProjectCreate,
		Target: path,
	})
	switch {
	case err != nil:
		return fmt.Errorf("the directory %s was not created: %w", path, err)
	case !resp.OK:
		return fmt.Errorf("the directory %s was not created: %s", path, resp.Error)
	}
	return nil
}

func projectDirError(w http.ResponseWriter, err error) {
	if errors.Is(err, action.ErrUnavailable) {
		http.Error(w, err.Error(), http.StatusServiceUnavailable)
		return
	}
	http.Error(w, err.Error(), http.StatusInternalServerError)
}

func (s *Server) apiUpdateProject(w http.ResponseWriter, r *http.Request) {
	id, ok := s.profileID(w, r, "project")
	if !ok {
		return
	}
	var body store.ProjectEdit
	if !decodeProfileBody(w, r, &body) {
		return
	}
	if err := s.checkBindingHomes(r.Context(), store.BindProject, id, body.Bindings); err != nil {
		profilesError(w, err)
		return
	}
	p, err := s.db.UpdateProject(r.Context(), id, body)
	if err != nil {
		profilesError(w, err)
		return
	}
	s.writeProfiles(w, r, map[string]any{"project": p})
}

func (s *Server) apiDeleteProject(w http.ResponseWriter, r *http.Request) {
	id, ok := s.profileID(w, r, "project")
	if !ok {
		return
	}
	entry, err := s.db.DeleteProject(r.Context(), id)
	if err != nil {
		profilesError(w, err)
		return
	}
	// The entry of the journal the deletion made: the screen offers to take
	// it back by it.
	s.writeProfiles(w, r, map[string]any{"undo": entry})
}

// apiProfilesJournal answers the latest changes of the map, the newest first.
func (s *Server) apiProfilesJournal(w http.ResponseWriter, r *http.Request) {
	if !s.profilesReady(w) {
		return
	}
	limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
	list, err := s.db.Journal(r.Context(), limit)
	if err != nil {
		profilesError(w, err)
		return
	}
	writeJSON(w, map[string]any{"journal": list})
}

// apiUndoJournal takes back the change a journal entry names: a deleted
// project comes back as it was.
func (s *Server) apiUndoJournal(w http.ResponseWriter, r *http.Request) {
	if !s.profilesReady(w) {
		return
	}
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil || id <= 0 {
		http.Error(w, "the journal entry is not a number", http.StatusBadRequest)
		return
	}
	p, err := s.db.UndoDelete(r.Context(), id)
	if err != nil {
		if errors.Is(err, store.ErrNotUndoable) {
			http.Error(w, err.Error(), http.StatusConflict)
			return
		}
		profilesError(w, err)
		return
	}
	s.writeProfiles(w, r, map[string]any{"project": p})
}

// mapActor names who changes the map, for its journal: the device of the
// request, as the actions journal names it.
func (s *Server) mapActor(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		next(w, r.WithContext(store.WithActor(r.Context(), s.deviceName(r))))
	}
}

func cascadeAsked(r *http.Request) bool {
	return r.URL.Query().Get("cascade") == "1"
}

type orderBody struct {
	IDs []int `json:"ids"`
}

func (s *Server) apiReorderProfiles(w http.ResponseWriter, r *http.Request) {
	if !s.profilesReady(w) {
		return
	}
	var body orderBody
	if !decodeProfileBody(w, r, &body) {
		return
	}
	if err := s.db.ReorderProfiles(r.Context(), body.IDs); err != nil {
		profilesError(w, err)
		return
	}
	s.writeProfiles(w, r, nil)
}

func (s *Server) apiReorderGroups(w http.ResponseWriter, r *http.Request) {
	id, ok := s.profileID(w, r, "profile")
	if !ok {
		return
	}
	var body orderBody
	if !decodeProfileBody(w, r, &body) {
		return
	}
	if err := s.db.ReorderGroups(r.Context(), id, body.IDs); err != nil {
		profilesError(w, err)
		return
	}
	s.writeProfiles(w, r, nil)
}

func (s *Server) apiReorderProjects(w http.ResponseWriter, r *http.Request) {
	id, ok := s.profileID(w, r, "group")
	if !ok {
		return
	}
	var body orderBody
	if !decodeProfileBody(w, r, &body) {
		return
	}
	if err := s.db.ReorderProjects(r.Context(), id, body.IDs); err != nil {
		profilesError(w, err)
		return
	}
	s.writeProfiles(w, r, nil)
}

type dirBody struct {
	Path string `json:"path"`
}

func (s *Server) apiHideDir(w http.ResponseWriter, r *http.Request) {
	if !s.profilesReady(w) {
		return
	}
	var body dirBody
	if !decodeProfileBody(w, r, &body) {
		return
	}
	if err := s.db.HideDir(r.Context(), body.Path); err != nil {
		profilesError(w, err)
		return
	}
	s.writeProfiles(w, r, nil)
}

func (s *Server) apiShowDir(w http.ResponseWriter, r *http.Request) {
	if !s.profilesReady(w) {
		return
	}
	var body dirBody
	if !decodeProfileBody(w, r, &body) {
		return
	}
	if err := s.db.ShowDir(r.Context(), body.Path); err != nil {
		profilesError(w, err)
		return
	}
	s.writeProfiles(w, r, nil)
}

func (s *Server) writeProfiles(w http.ResponseWriter, r *http.Request, extra map[string]any) {
	if r.Method != http.MethodGet {
		s.guardsChanged()
	}
	list, err := s.db.Profiles(r.Context())
	if err != nil {
		profilesError(w, err)
		return
	}
	s.fillMap(list)
	body := map[string]any{"profiles": list, "models": s.modelCatalog(), "disk": s.diskReport(r.Context(), list),
		"accounts": s.unmappedAccounts(list)}
	for k, v := range extra {
		body[k] = sameEntry(list, v)
	}
	writeJSON(w, body)
}

// fillMap puts on the map what the host says of each contour's account, the
// effective values of every entry and the command every project's next launch
// runs.
func (s *Server) fillMap(list []store.Profile) {
	states := s.contourStates()
	limits := s.accountLimits()
	signIns := s.accountSignIns()
	tokens := s.tokenSignIns()
	for i := range list {
		st := states.of(list[i])
		list[i].Auth, list[i].Hooks = st.Auth, st.Hooks
		list[i].Account = st.Account
		list[i].CodexHome = st.CodexHome
		if st.Routed {
			list[i].Route = &store.ProfileRoute{Prefix: st.Prefix}
		}
		for a := range list[i].Accounts {
			account := &list[i].Accounts[a]
			name := accountName{list[i].Name, account.Agent, account.Name}
			account.Limits = limits[name]
			if account.Auth == store.AuthToken {
				tokenSignedIn(account, tokens[name])
			} else if in, ok := signIns[name]; ok {
				account.SignedIn, account.Who = &in.SignedIn, in.Who
			}
		}
	}
	store.FillEffective(list)
	for i := range list {
		for g := range list[i].Groups {
			for p := range list[i].Groups[g].Projects {
				fillLine(list[i], list[i].Groups[g], &list[i].Groups[g].Projects[p])
			}
		}
	}
}

// hostAccount is an account of the host the map has no contour for yet.
type hostAccount struct {
	Name      string              `json:"name"`
	ConfigDir string              `json:"configDir"`
	CodexHome string              `json:"codexHome,omitempty"`
	AgyHome   string              `json:"agyHome,omitempty"`
	Auth      string              `json:"auth,omitempty"`
	Route     *store.ProfileRoute `json:"route,omitempty"`
}

// unmappedAccounts returns the accounts the collector found on the host that
// no contour of the map stands for: a new contour is taken from them, since an
// account is set up on the host — its directory, its token, the registry.
func (s *Server) unmappedAccounts(list []store.Profile) []hostAccount {
	out := []hostAccount{}
	if s.host == nil {
		return out
	}
	// A contour with no directory of its own stands for the account of its
	// name, as the map reads the host, and one whose home moved into the
	// panel's root for the home the host lists of it.
	mapped, named, byName := map[string]bool{}, map[string]bool{}, map[string]store.Profile{}
	for _, p := range list {
		if dir := cleanDir(p.ConfigDir); dir != "" {
			mapped[dir] = true
		} else {
			named[p.Name] = true
		}
		byName[p.Name] = p
	}
	for _, c := range s.host.Contours() {
		dir := cleanDir(c.ConfigDir)
		if dir == "" {
			if c.CodexHome == "" && c.AgyHome == "" {
				continue
			}
			if _, exists := byName[c.Name]; exists {
				continue
			}
		} else {
			if mapped[dir] || named[c.Name] {
				continue
			}
			if p, ok := byName[c.Name]; ok && movedHere(p, c) {
				continue
			}
		}
		a := hostAccount{Name: c.Name, ConfigDir: c.ConfigDir, CodexHome: c.CodexHome, AgyHome: c.AgyHome, Auth: c.Auth}
		if c.Routed {
			a.Route = &store.ProfileRoute{Prefix: c.Prefix}
		}
		out = append(out, a)
	}
	return out
}

// fillLine puts on a project the command its next launch runs, built by the
// launcher's own code and started by nobody, each word marked with the layer
// its parameter came from.
func fillLine(contour store.Profile, group store.ProfileGroup, project *store.ProfileProject) {
	launch, err := store.EffectiveLaunch(contour.Launch, group.Launch, project.Launch)
	if err != nil {
		return
	}
	line := launcher.Preview(sessionNameOf(*project), launch)
	layers := map[string]string{}
	for _, v := range project.Effective {
		layers[v.Key] = v.Layer
	}
	for _, words := range [][]schema.Word{line.Words, line.Then} {
		for w := range words {
			words[w].Layer = layers[words[w].Key]
		}
	}
	project.Line = &line
}

// apiPreviewProject answers what a project would launch with if a draft of
// its edit were saved: its effective values, the command and what the launch
// would refuse. Nothing is written: the screen asks as the draft changes, so
// the command it shows is built by the launcher's own code and not guessed.
func (s *Server) apiPreviewProject(w http.ResponseWriter, r *http.Request) {
	if !s.profilesReady(w) {
		return
	}
	id, ok := s.profileID(w, r, "project")
	if !ok {
		return
	}
	var body store.ProjectEdit
	if !decodeProfileBody(w, r, &body) {
		return
	}
	list, err := s.db.Profiles(r.Context())
	if err != nil {
		profilesError(w, err)
		return
	}
	s.fillMap(list)
	contour, group, project := findProject(list, id)
	if project == nil {
		http.Error(w, fmt.Sprintf("there is no project %d", id), http.StatusNotFound)
		return
	}
	if body.GroupID != nil {
		for g := range contour.Groups {
			if contour.Groups[g].ID == *body.GroupID {
				group = &contour.Groups[g]
				break
			}
		}
	}
	draft, problems, err := store.DraftLaunch(project.Launch, body.LaunchSet, body.LaunchUnset, schema.LevelProject)
	if err != nil {
		profilesError(w, err)
		return
	}
	project.Launch = draft
	if body.Session != nil {
		project.Session = *body.Session
	}
	if body.Path != nil {
		project.Path = *body.Path
	}
	project.Effective = store.EffectiveOf(*contour, contour.Launch, group.Launch, draft)
	fillLine(*contour, *group, project)
	if problems == nil {
		problems = []schema.Problem{}
	}
	writeJSON(w, map[string]any{"effective": project.Effective, "line": project.Line, "problems": problems})
}

// apiPreviewGroup answers what a group's projects would inherit if a draft of
// the group's edit were saved, and what the launch would refuse of it.
func (s *Server) apiPreviewGroup(w http.ResponseWriter, r *http.Request) {
	if !s.profilesReady(w) {
		return
	}
	id, ok := s.profileID(w, r, "group")
	if !ok {
		return
	}
	var body store.GroupEdit
	if !decodeProfileBody(w, r, &body) {
		return
	}
	list, err := s.db.Profiles(r.Context())
	if err != nil {
		profilesError(w, err)
		return
	}
	s.fillMap(list)
	contour, group := findGroup(list, id)
	if group == nil {
		http.Error(w, fmt.Sprintf("there is no group %d", id), http.StatusNotFound)
		return
	}
	if body.ProfileID != nil {
		for i := range list {
			if list[i].ID == *body.ProfileID {
				contour = &list[i]
				break
			}
		}
	}
	draft, problems, err := store.DraftLaunch(group.Launch, body.LaunchSet, body.LaunchUnset, schema.LevelGroup)
	if err != nil {
		profilesError(w, err)
		return
	}
	if problems == nil {
		problems = []schema.Problem{}
	}
	writeJSON(w, map[string]any{"effective": store.EffectiveOf(*contour, contour.Launch, draft, nil), "problems": problems})
}

// apiPreviewContour answers what the projects of a contour would start with
// where they say nothing, if a draft of the contour's edit were saved, and
// what the launch would refuse of it. Nothing is written.
func (s *Server) apiPreviewContour(w http.ResponseWriter, r *http.Request) {
	if !s.profilesReady(w) {
		return
	}
	id, ok := s.profileID(w, r, "profile")
	if !ok {
		return
	}
	var body store.ProfileEdit
	if !decodeProfileBody(w, r, &body) {
		return
	}
	list, err := s.db.Profiles(r.Context())
	if err != nil {
		profilesError(w, err)
		return
	}
	s.fillMap(list)
	var contour *store.Profile
	for i := range list {
		if list[i].ID == id {
			contour = &list[i]
		}
	}
	if contour == nil {
		http.Error(w, fmt.Sprintf("there is no contour %d", id), http.StatusNotFound)
		return
	}
	draft, problems, err := store.DraftLaunch(contour.Launch, body.LaunchSet, body.LaunchUnset, schema.LevelContour)
	if err != nil {
		profilesError(w, err)
		return
	}
	if problems == nil {
		problems = []schema.Problem{}
	}
	writeJSON(w, map[string]any{"effective": store.EffectiveOf(*contour, draft, nil, nil), "problems": problems})
}

type unpinBody struct {
	Key string `json:"key"`
}

// apiUnpin takes out of a contour's projects the copies of a value the
// contour itself now stores.
func (s *Server) apiUnpin(w http.ResponseWriter, r *http.Request) {
	id, ok := s.profileID(w, r, "profile")
	if !ok {
		return
	}
	var body unpinBody
	if !decodeProfileBody(w, r, &body) {
		return
	}
	n, err := s.db.Unpin(r.Context(), id, body.Key)
	if err != nil {
		profilesError(w, err)
		return
	}
	s.writeProfiles(w, r, map[string]any{"unpinned": n})
}

type shelfMoveBody struct {
	To int `json:"to"`
}

// apiMoveShelf moves every project of a group onto another of its contour.
func (s *Server) apiMoveShelf(w http.ResponseWriter, r *http.Request) {
	id, ok := s.profileID(w, r, "group")
	if !ok {
		return
	}
	var body shelfMoveBody
	if !decodeProfileBody(w, r, &body) {
		return
	}
	n, err := s.db.MoveShelf(r.Context(), id, body.To)
	if err != nil {
		profilesError(w, err)
		return
	}
	s.writeProfiles(w, r, map[string]any{"moved": n})
}

func findProject(list []store.Profile, id int) (*store.Profile, *store.ProfileGroup, *store.ProfileProject) {
	for i := range list {
		for g := range list[i].Groups {
			for p := range list[i].Groups[g].Projects {
				if list[i].Groups[g].Projects[p].ID == id {
					return &list[i], &list[i].Groups[g], &list[i].Groups[g].Projects[p]
				}
			}
		}
	}
	return nil, nil, nil
}

func findGroup(list []store.Profile, id int) (*store.Profile, *store.ProfileGroup) {
	for i := range list {
		for g := range list[i].Groups {
			if list[i].Groups[g].ID == id {
				return &list[i], &list[i].Groups[g]
			}
		}
	}
	return nil, nil
}

func (s *Server) checkBindingHomes(ctx context.Context, level string, id int, bindings map[string]*int) error {
	for agent, account := range bindings {
		if account == nil || *account <= 0 {
			continue
		}
		if err := s.homeKept(ctx, level, id, agent); err != nil {
			return err
		}
	}
	return nil
}

// sameEntry returns the entry of the map an answer names beside it, as the
// map has it — with the account state and the effective values filled — so
// the two never disagree. An entry the map no longer holds goes as it is.
func sameEntry(list []store.Profile, v any) any {
	for _, p := range list {
		if want, ok := v.(store.Profile); ok && p.ID == want.ID {
			return p
		}
		for _, g := range p.Groups {
			if want, ok := v.(store.ProfileGroup); ok && g.ID == want.ID {
				return g
			}
			for _, project := range g.Projects {
				if want, ok := v.(store.ProfileProject); ok && project.ID == want.ID {
					return project
				}
			}
		}
	}
	return v
}

func (s *Server) keepPersonalName(ctx context.Context, id int, name string) error {
	if strings.TrimSpace(name) == contours.Personal {
		return nil
	}
	list, err := s.db.Profiles(ctx)
	if err != nil {
		return err
	}
	for _, p := range list {
		if p.ID == id && p.Name == contours.Personal {
			return fmt.Errorf("profile %q is not renamed: this is a protocol name, and by it the panel, the "+
				"collector and the wizard find its config directory: %w",
				contours.Personal, store.ErrConflict)
		}
	}
	return nil
}

func (s *Server) contourPicks(ctx context.Context, ids []string) ([]string, error) {
	if len(ids) == 0 {
		return nil, nil
	}
	if s.db == nil {
		return nil, errors.New("the profile map is unavailable: the database does not answer")
	}
	list, err := s.db.Profiles(ctx)
	if err != nil {
		return nil, errors.New("the profile map is unavailable: the database does not answer")
	}
	byID := make(map[int]store.Profile, len(list))
	for _, p := range list {
		byID[p.ID] = p
	}
	out := make([]string, 0, len(ids))
	for _, raw := range ids {
		id, err := strconv.Atoi(strings.TrimSpace(raw))
		if err != nil {
			return nil, fmt.Errorf("profile %q is not a map entry id", raw)
		}
		p, ok := byID[id]
		if !ok {
			return nil, fmt.Errorf("there is no profile %d in the map: it was deleted, or the map changed", id)
		}
		out = append(out, archivePick(p))
	}
	return out, nil
}

// archivePick is what the collector's archive knows a contour by: its
// configuration directory, and the name of one with none — the collector
// walks the homes of a working contour's accounts and the codex homes under
// the contour's name. An empty pick would ask for the archive of every
// contour of the host.
func archivePick(p store.Profile) string {
	if dir := cleanDir(p.ConfigDir); dir != "" {
		return dir
	}
	return p.Name
}

type contourMap struct {
	byDir  map[string]host.ContourState
	byName map[string]host.ContourState
}

// of is the host's row of a contour of the map: the one that lists its
// directory, and the one of its name for a contour with none. A directory the
// host lists no more may be the old place of a home moved into the panel's
// root, while the host lists the home itself: see movedHere. That row is the
// contour's, marked moved — the home is in the panel's root, not the host's
// own.
func (c contourMap) of(p store.Profile) host.ContourState {
	dir := cleanDir(p.ConfigDir)
	if dir == "" || len(c.byDir) == 0 {
		return c.byName[p.Name]
	}
	if st, ok := c.byDir[dir]; ok {
		return st
	}
	if st, ok := c.byName[p.Name]; ok && movedHere(p, st) {
		st.Moved = true
		return st
	}
	return host.ContourState{}
}

// movedHere tells whether a row of the host is a contour of the map whose
// claude home moved into the panel's root: the host's registry names the home
// of one of the contour's claude accounts, and the collector names the row by
// the contour, while the map keeps the link the move left at the old place.
// The service reads none of the host's links, so the path of the home says it.
func movedHere(p store.Profile, row host.ContourState) bool {
	contour, agent, _, ok := contourhome.Parse(row.ConfigDir)
	return ok && agent == schema.AgentClaude && contour == p.Name && row.Name == p.Name
}

// codexOf is the codex home the host lists for a contour of the map: the one
// the host's row of the contour carries. A contour whose directory the host
// lists no more — its claude home moved into the panel's root and taken off
// host.env — has no row, and the codex home the host still lists for it
// stands alone, under a name the host pairs a codex home with that directory
// by: the directory's own, as its account is named, or the one the installer
// gives its contour on the map.
func (c contourMap) codexOf(p store.Profile) string {
	st := c.of(p)
	dir := cleanDir(p.ConfigDir)
	if st.CodexHome != "" || dir == "" {
		return st.CodexHome
	}
	if _, listed := c.byDir[dir]; listed {
		return ""
	}
	for _, name := range []string{strings.TrimLeft(filepath.Base(dir), "."), contours.SuggestedName(dir, "")} {
		if row, ok := c.byName[name]; ok && cleanDir(row.ConfigDir) == "" {
			return row.CodexHome
		}
	}
	return ""
}

func (s *Server) contourStates() contourMap {
	out := contourMap{byDir: map[string]host.ContourState{}, byName: map[string]host.ContourState{}}
	if s.host == nil {
		return out
	}
	for _, c := range s.host.Contours() {
		if dir := cleanDir(c.ConfigDir); dir != "" {
			out.byDir[dir] = c
		}
		if c.Name != "" {
			out.byName[c.Name] = c
		}
	}
	return out
}

func cleanDir(dir string) string {
	dir = strings.TrimSpace(dir)
	if dir == "" {
		return ""
	}
	return filepath.Clean(dir)
}

// accountName is an account as the host names its home: the contour, the
// agent and the account.
type accountName struct {
	contour, agent, account string
}

// accountLimits are the rows of the limits the collector read in the homes of
// accounts, by the names of each home and without its address on the host.
func (s *Server) accountLimits() map[accountName]json.RawMessage {
	if s.host == nil {
		return nil
	}
	payload, err := s.host.JSON()
	if err != nil {
		return nil
	}
	var snapshot struct {
		Limits struct {
			Accounts []map[string]json.RawMessage `json:"accounts"`
		} `json:"limits"`
	}
	if json.Unmarshal(payload, &snapshot) != nil {
		return nil
	}
	out := make(map[accountName]json.RawMessage, len(snapshot.Limits.Accounts))
	for _, row := range snapshot.Limits.Accounts {
		var name accountName
		if json.Unmarshal(row["profile"], &name.contour) != nil || json.Unmarshal(row["agent"], &name.agent) != nil ||
			json.Unmarshal(row["account"], &name.account) != nil {
			continue
		}
		delete(row, "configDir")
		delete(row, "codexHome")
		if raw, err := json.Marshal(row); err == nil {
			out[name] = raw
		}
	}
	return out
}

// signIn is what the collector read of the sign-in in the home of an account.
type signIn struct {
	Contour  string `json:"profile"`
	Agent    string `json:"agent"`
	Account  string `json:"account"`
	SignedIn bool   `json:"signedIn"`
	Who      string `json:"who"`
}

// accountSignIns are whether the homes of accounts are signed in, as the
// collector read them, by the names of each home.
func (s *Server) accountSignIns() map[accountName]signIn {
	if s.host == nil {
		return nil
	}
	payload, err := s.host.JSON()
	if err != nil {
		return nil
	}
	var snapshot struct {
		SignIns []signIn `json:"signIns"`
	}
	if json.Unmarshal(payload, &snapshot) != nil {
		return nil
	}
	out := make(map[accountName]signIn, len(snapshot.SignIns))
	for _, in := range snapshot.SignIns {
		out[accountName{in.Contour, in.Agent, in.Account}] = in
	}
	return out
}

// tokenSignIn is how the last probe of the limits went on the token of an
// account, as the collector read what the executor wrote: whether claude took
// the token, by the print of the token it was given.
type tokenSignIn struct {
	Contour  string `json:"profile"`
	Account  string `json:"account"`
	At       int64  `json:"at"`
	Print    string `json:"print"`
	SignedIn bool   `json:"signedIn"`
	Error    string `json:"error"`
}

// tokenSignIns are how the probes on the tokens of claude accounts went, by
// the names of each home.
func (s *Server) tokenSignIns() map[accountName]tokenSignIn {
	if s.host == nil {
		return nil
	}
	payload, err := s.host.JSON()
	if err != nil {
		return nil
	}
	var snapshot struct {
		Tokens []tokenSignIn `json:"tokenSignIns"`
	}
	if json.Unmarshal(payload, &snapshot) != nil {
		return nil
	}
	out := make(map[accountName]tokenSignIn, len(snapshot.Tokens))
	for _, in := range snapshot.Tokens {
		out[accountName{in.Contour, accounttoken.Agent, in.Account}] = in
	}
	return out
}

// tokenSignedIn says whether an account on its token is signed in: by its
// token alone, never by the sign-in of its home, whose e-mail names the home's
// sign-in and not the owner of the token — so nobody is named. An account with
// no token is signed out, and so is one whose probe since the token was put
// found no token on the host to try; one whose token no probe has tried yet,
// the one put last told by its print, is not read yet.
func tokenSignedIn(a *store.Account, probe tokenSignIn) {
	a.Who = ""
	if a.Token == nil {
		out := false
		a.SignedIn = &out
		return
	}
	lost := probe.Print == "" && probe.At >= a.Token.At && probe.Error != ""
	if !lost && (probe.Print == "" || probe.Print != a.Token.Print) {
		return
	}
	in := probe.SignedIn
	a.SignedIn = &in
	a.Probe = &store.TokenProbe{At: probe.At, Error: probe.Error}
}

func stripSignIn(row map[string]json.RawMessage) {
	for _, key := range []string{"codex", "gemini"} {
		var nested map[string]json.RawMessage
		if json.Unmarshal(row[key], &nested) == nil && nested != nil {
			delete(nested, "signIn")
			if raw, err := json.Marshal(nested); err == nil {
				row[key] = raw
			}
		}
	}
}

func limitsByContour(payload []byte, list []store.Profile) []byte {
	var snapshot map[string]json.RawMessage
	if err := json.Unmarshal(payload, &snapshot); err != nil {
		return payload
	}
	var head map[string]json.RawMessage
	if err := json.Unmarshal(snapshot["limits"], &head); err != nil {
		return payload
	}
	ids := contourIDsOf(list)
	var rows []map[string]json.RawMessage
	if err := json.Unmarshal(head["contours"], &rows); err == nil {
		for _, row := range rows {
			putContour(row, ids)
			stripSignIn(row)
		}
		if raw, err := json.Marshal(rows); err == nil {
			head["contours"] = raw
		}
	}
	// The row of an account's home is of its contour and names the account of
	// the map, as a session on the home does, and leaves the home's address on
	// the host behind, as a contour's row leaves its own.
	var accounts []map[string]json.RawMessage
	if err := json.Unmarshal(head["accounts"], &accounts); err == nil {
		for _, row := range accounts {
			putAccount(row, ids)
			putContour(row, ids)
			delete(row, "codexHome")
			delete(row, "signIn")
		}
		if raw, err := json.Marshal(accounts); err == nil {
			head["accounts"] = raw
		}
	}
	putContour(head, ids)
	stripSignIn(head)
	raw, err := json.Marshal(head)
	if err != nil {
		return payload
	}
	snapshot["limits"] = raw
	out, err := json.Marshal(snapshot)
	if err != nil {
		return payload
	}
	return out
}

func sessionsByContour(payload []byte, list []store.Profile) []byte {
	var snapshot map[string]json.RawMessage
	if err := json.Unmarshal(payload, &snapshot); err != nil {
		return payload
	}
	var rows []map[string]json.RawMessage
	if err := json.Unmarshal(snapshot["sessions"], &rows); err != nil {
		return payload
	}
	ids := contourIDsOf(list)
	for _, row := range rows {
		putAccount(row, ids)
		putContour(row, ids)
		var account map[string]json.RawMessage
		if json.Unmarshal(row["account"], &account) == nil && account != nil {
			putContour(account, ids)
			if raw, err := json.Marshal(account); err == nil {
				row["account"] = raw
			}
		}
	}
	raw, err := json.Marshal(rows)
	if err != nil {
		return payload
	}
	snapshot["sessions"] = raw
	out, err := json.Marshal(snapshot)
	if err != nil {
		return payload
	}
	return out
}

// contourIDs names the contour of the map a config directory is of: the
// contour's own directory, or the home of an account of a working contour,
// claude's or codex's. byAccount names the account of the map a home is of.
type contourIDs struct {
	byDir, byName map[string]int
	// homeless are the contours with no directory of their own, which a row
	// can name by nothing but their name. A contour that has a directory is
	// told by it alone: its name on the map need not be the host's.
	homeless  map[string]int
	byAccount map[accountName]int
}

func contourIDsOf(list []store.Profile) contourIDs {
	ids := contourIDs{byDir: make(map[string]int, len(list)), byName: make(map[string]int, len(list)),
		homeless: map[string]int{}, byAccount: map[accountName]int{}}
	for _, p := range list {
		if dir := cleanDir(p.ConfigDir); dir != "" {
			ids.byDir[dir] = p.ID
		} else {
			ids.homeless[p.Name] = p.ID
		}
		ids.byName[p.Name] = p.ID
		for _, a := range p.Accounts {
			ids.byAccount[accountName{p.Name, a.Agent, a.Name}] = a.ID
		}
	}
	return ids
}

func (ids contourIDs) of(dir string) int {
	dir = cleanDir(dir)
	if id := ids.byDir[dir]; id != 0 {
		return id
	}
	if contour, _, _, ok := contourhome.Parse(dir); ok {
		return ids.byName[contour]
	}
	return 0
}

// putAccount names the account of the map whose home a row is of — a session
// running on it, the limits read from it — by the names the home's path
// carries: the screens count the sessions of an account and find its limits
// by it, and the path itself leaves with the contour's.
func putAccount(row map[string]json.RawMessage, ids contourIDs) {
	var dir, agent string
	if json.Unmarshal(row["configDir"], &dir) != nil {
		return
	}
	_ = json.Unmarshal(row["agent"], &agent)
	if agent == "" {
		agent = schema.AgentClaude
	}
	if id := ids.accountOfFor(dir, agent); id != 0 {
		row["accountId"] = json.RawMessage(strconv.Itoa(id))
	}
}

// accountOf is the id of the account of the map whose home a config
// directory is, zero for any other directory.
func (ids contourIDs) accountOf(dir string) int {
	contour, agent, name, ok := contourhome.Parse(dir)
	if !ok {
		return 0
	}
	return ids.byAccount[accountName{contour, agent, name}]
}

// accountOfFor is accountOf restricted to one agent so a session whose
// fallback configDir names another agent's home is never billed to it.
func (ids contourIDs) accountOfFor(dir, agent string) int {
	contour, got, name, ok := contourhome.Parse(dir)
	if !ok || got != agent {
		return 0
	}
	return ids.byAccount[accountName{contour, got, name}]
}

func putContour(row map[string]json.RawMessage, ids contourIDs) {
	raw, ok := row["configDir"]
	delete(row, "configDir")
	var dir string
	if ok {
		if err := json.Unmarshal(raw, &dir); err != nil {
			return
		}
	}
	if dir != "" {
		if id := ids.of(dir); id != 0 {
			row["contour"] = json.RawMessage(strconv.Itoa(id))
		}
		return
	}
	var profile string
	if err := json.Unmarshal(row["profile"], &profile); err != nil || profile == "" {
		return
	}
	if id := ids.homeless[profile]; id != 0 {
		row["contour"] = json.RawMessage(strconv.Itoa(id))
	}
}

func (s *Server) modelCatalog() host.Catalog {
	if s.host == nil {
		return host.Catalog{State: host.CatalogUnknown}
	}
	return s.host.ModelCatalog()
}

func (s *Server) profilesReady(w http.ResponseWriter) bool {
	if s.db == nil {
		http.Error(w, "the profile map is unavailable: the database is not configured", http.StatusServiceUnavailable)
		return false
	}
	return true
}

func (s *Server) profileID(w http.ResponseWriter, r *http.Request, what string) (int, bool) {
	if !s.profilesReady(w) {
		return 0, false
	}
	id, err := strconv.Atoi(r.PathValue("id"))
	if err != nil || id <= 0 {
		http.Error(w, "a "+what+" id is required", http.StatusBadRequest)
		return 0, false
	}
	return id, true
}

func decodeProfileBody(w http.ResponseWriter, r *http.Request, into any) bool {
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, profileBodyMax))
	dec.DisallowUnknownFields()
	if err := dec.Decode(into); err != nil {
		http.Error(w, "the request was not parsed: "+err.Error(), http.StatusBadRequest)
		return false
	}
	return true
}

func profilesError(w http.ResponseWriter, err error) {
	var bad store.ErrBadRequest
	switch {
	case errors.As(err, &bad):
		http.Error(w, bad.Error(), http.StatusBadRequest)
	case errors.Is(err, store.ErrNotFound):
		http.Error(w, err.Error(), http.StatusNotFound)
	case errors.Is(err, store.ErrForbidden):
		http.Error(w, err.Error(), http.StatusForbidden)
	case errors.Is(err, store.ErrConflict), errors.Is(err, store.ErrNotEmpty):
		http.Error(w, err.Error(), http.StatusConflict)
	case errors.Is(err, store.ErrUnavailable), errors.Is(err, store.ErrClosed):
		http.Error(w, "the profile map is unavailable: the database does not answer", http.StatusServiceUnavailable)
	default:
		log.Printf("profile map: %v", err)
		http.Error(w, "the profile map is unavailable", http.StatusInternalServerError)
	}
}
