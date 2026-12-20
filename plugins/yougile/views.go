package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"net/http"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"aacpanel/plugins/sdk"
)

type cachedTaskCard struct {
	task     *ygTask
	messages []ygChatMessage
	at       time.Time
}

type yougilePlugin struct {
	ctx         *sdk.ContourContext
	yg          *ygClient
	viewerCache *sdk.Cache
	metaCache   *sdk.Cache
	taskCache   *sdk.Cache

	mu               sync.Mutex
	filterMu         sync.Mutex
	memFilters       *filterStore
	stateLoaded      bool
	state            persistedState
	lastSourceTasks  map[string]*taskSnapshot
	lastColumns      []ygColumn
	lastColumnsBoard string
	lastColumnsAt    time.Time
	hasLastColumns   bool
	lastTaskCards    map[string]*cachedTaskCard
}

func newYouGilePlugin(contourCtx *sdk.ContourContext, client *ygClient, taskTTL time.Duration) *yougilePlugin {
	if taskTTL <= 0 {
		taskTTL = taskListCacheTTL
	}
	return &yougilePlugin{
		ctx:             contourCtx,
		yg:              client,
		viewerCache:     sdk.NewCache(viewerCacheTTL),
		metaCache:       sdk.NewCache(metaCacheTTL),
		taskCache:       sdk.NewCache(taskTTL),
		lastSourceTasks: make(map[string]*taskSnapshot),
		lastTaskCards:   make(map[string]*cachedTaskCard),
	}
}

func (p *yougilePlugin) now() time.Time {
	if p.yg != nil {
		return p.yg.clockNow()
	}
	return time.Now()
}

func (p *yougilePlugin) ensureStateLocked() {
	if p.stateLoaded {
		return
	}
	p.state = loadPersistedState()
	p.stateLoaded = true
}

func (p *yougilePlugin) saveBoardTitle(boardID, title string) {
	if boardID == "" || title == "" {
		return
	}
	p.mu.Lock()
	p.ensureStateLocked()
	p.state.BoardID = boardID
	p.state.BoardTitle = title
	st := p.state
	p.mu.Unlock()
	savePersistedState(st)
}

func (p *yougilePlugin) boardTitle(boardID string) string {
	if cached, ok := p.metaCache.Get("board_titles"); ok {
		if m, ok := cached.(map[string]string); ok {
			if title := strings.TrimSpace(m[boardID]); title != "" {
				return title
			}
		}
	}
	p.mu.Lock()
	p.ensureStateLocked()
	title := ""
	if p.state.BoardID == boardID {
		title = strings.TrimSpace(p.state.BoardTitle)
	}
	p.mu.Unlock()
	if title != "" {
		return title
	}
	return "YouGile Board"
}

func (p *yougilePlugin) invalidateTaskCache() {
	if p.taskCache != nil {
		p.taskCache.Clear()
	}
	if p.yg != nil && p.yg.etags != nil {
		p.yg.etags.InvalidateTag("tasks")
	}
}

func (p *yougilePlugin) currentKeyHash() string {
	key, err := readAPIKey()
	if err != nil {
		return ""
	}
	return hashAPIKey(key)
}

func (p *yougilePlugin) loadViewer(ctx context.Context) (*ygUser, error) {
	keyHash := p.currentKeyHash()
	if keyHash == "" {
		if _, err := readAPIKey(); err != nil {
			return nil, err
		}
	}
	cacheKey := "viewer:" + keyHash
	if cached, ok := p.viewerCache.Get(cacheKey); ok {
		return cached.(*ygUser), nil
	}
	p.mu.Lock()
	p.ensureStateLocked()
	persisted := p.state.Viewer
	persistedAt := p.state.ViewerAt
	sameKey := p.state.KeyHash != "" && p.state.KeyHash == keyHash
	p.mu.Unlock()

	if sameKey && persisted != nil && persisted.ID != "" && p.now().Sub(persistedAt) < viewerCacheTTL {
		p.viewerCache.Set(cacheKey, persisted, "meta")
		return persisted, nil
	}

	user, err := p.yg.Viewer(ctx)
	if err != nil {
		if _, rl := isRateLimited(err); rl && sameKey && persisted != nil && persisted.ID != "" {
			return persisted, nil
		}
		return nil, err
	}
	p.viewerCache.Set(cacheKey, user, "meta")
	p.mu.Lock()
	p.ensureStateLocked()
	if p.state.Viewer != nil && p.state.Viewer.ID != "" && p.state.Viewer.ID != user.ID {
		p.state.PollInit = false
		p.state.PollTasks = nil
		p.state.SelfMoves = nil
		p.state.Users = nil
		p.state.UsersAt = time.Time{}
	}
	if p.state.KeyHash != "" && p.state.KeyHash != keyHash {
		p.state.Users = nil
		p.state.UsersAt = time.Time{}
	}
	p.state.KeyHash = keyHash
	p.state.Viewer = user
	p.state.ViewerAt = p.now()
	st := p.state
	p.mu.Unlock()
	savePersistedState(st)
	return user, nil
}

func (p *yougilePlugin) cachedViewerOnly() *ygUser {
	keyHash := p.currentKeyHash()
	if keyHash != "" {
		if cached, ok := p.viewerCache.Get("viewer:" + keyHash); ok {
			return cached.(*ygUser)
		}
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	p.ensureStateLocked()
	if p.state.Viewer == nil || p.state.Viewer.ID == "" {
		return nil
	}
	if keyHash != "" && p.state.KeyHash != "" && p.state.KeyHash != keyHash {
		return nil
	}
	cp := *p.state.Viewer
	return &cp
}

func (p *yougilePlugin) loadColumns(ctx context.Context, boardID string, forceFresh bool) ([]ygColumn, bool, error) {
	cacheKey := "columns:" + boardID
	if !forceFresh {
		if cached, ok := p.metaCache.Get(cacheKey); ok {
			return cached.([]ygColumn), false, nil
		}
		p.mu.Lock()
		p.ensureStateLocked()
		sameBoard := p.state.BoardID == boardID && len(p.state.Columns) > 0
		cols := slices.Clone(p.state.Columns)
		colsAt := p.state.ColumnsAt
		p.mu.Unlock()
		if sameBoard && p.now().Sub(colsAt) < columnsCacheTTL {
			p.metaCache.Set(cacheKey, cols, "columns")
			p.mu.Lock()
			p.lastColumns = slices.Clone(cols)
			p.lastColumnsBoard = boardID
			p.lastColumnsAt = colsAt
			p.hasLastColumns = true
			p.mu.Unlock()
			return cols, false, nil
		}
	}

	cols, err := p.yg.ListColumns(ctx, boardID)
	if err != nil {
		if _, rl := isRateLimited(err); rl {
			if fallback := p.cachedColumnsOnly(boardID); len(fallback) > 0 {
				return fallback, true, nil
			}
		}
		return nil, false, err
	}
	fetchedAt := p.now()
	p.metaCache.Set(cacheKey, slices.Clone(cols), "columns")
	p.mu.Lock()
	p.ensureStateLocked()
	if p.state.BoardID != boardID {
		p.state.BoardTitle = ""
		p.state.Stickers = nil
		p.state.StickersAt = time.Time{}
	}
	p.state.BoardID = boardID
	p.state.Columns = slices.Clone(cols)
	p.state.ColumnsAt = fetchedAt
	p.lastColumns = slices.Clone(cols)
	p.lastColumnsBoard = boardID
	p.lastColumnsAt = fetchedAt
	p.hasLastColumns = true
	st := p.state
	p.mu.Unlock()
	savePersistedState(st)
	return cols, false, nil
}

func (p *yougilePlugin) cachedColumnsOnly(boardID string) []ygColumn {
	if cached, ok := p.metaCache.Get("columns:" + boardID); ok {
		return slices.Clone(cached.([]ygColumn))
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.hasLastColumns && p.lastColumnsBoard == boardID && len(p.lastColumns) > 0 {
		return slices.Clone(p.lastColumns)
	}
	p.ensureStateLocked()
	if p.state.BoardID == boardID && len(p.state.Columns) > 0 {
		return slices.Clone(p.state.Columns)
	}
	return nil
}

type taskSnapshot struct {
	tasks     []ygTask
	fetchedAt time.Time
}

func (p *yougilePlugin) loadTaskSource(ctx context.Context, cacheKey, fallbackKey string, forceFresh bool, fetch func() ([]ygTask, error)) ([]ygTask, time.Time, bool, error) {
	if !forceFresh {
		if cached, ok := p.taskCache.Get(cacheKey); ok {
			snap := cached.(*taskSnapshot)
			return snap.tasks, snap.fetchedAt, false, nil
		}
	}

	tasks, err := fetch()
	if err != nil {
		if _, rl := isRateLimited(err); rl {
			p.mu.Lock()
			prev, hasPrev := p.lastSourceTasks[fallbackKey]
			var prevTasks []ygTask
			var prevAt time.Time
			if hasPrev && prev != nil {
				prevTasks = slices.Clone(prev.tasks)
				prevAt = prev.fetchedAt
			}
			p.mu.Unlock()
			if hasPrev && prev != nil {
				// Do not repopulate taskCache on 429 so the next call after Retry-After refreshes from YouGile.
				return prevTasks, prevAt, true, nil
			}
		}
		return nil, time.Time{}, false, err
	}
	fetchedAt := p.now()
	snap := &taskSnapshot{tasks: slices.Clone(tasks), fetchedAt: fetchedAt}
	p.taskCache.Set(cacheKey, snap, "tasks")
	p.mu.Lock()
	p.lastSourceTasks[fallbackKey] = snap
	p.mu.Unlock()
	return snap.tasks, fetchedAt, false, nil
}

func (p *yougilePlugin) loadAssignedTasks(ctx context.Context, userID string, forceFresh bool) ([]ygTask, time.Time, bool, error) {
	return p.loadTaskSource(ctx, "tasks:assigned:"+userID, "assigned:"+userID, forceFresh, func() ([]ygTask, error) {
		return p.yg.ListAssignedTasks(ctx, userID)
	})
}

func (p *yougilePlugin) loadColumnTasks(ctx context.Context, columnID string, forceFresh bool) ([]ygTask, time.Time, bool, error) {
	return p.loadTaskSource(ctx, "tasks:column:"+columnID, "column:"+columnID, forceFresh, func() ([]ygTask, error) {
		return p.yg.ListColumnTasks(ctx, columnID)
	})
}

func (p *yougilePlugin) loadMyTasks(ctx context.Context, userID string, forceFresh bool) ([]ygTask, time.Time, bool, error) {
	return p.loadAssignedTasks(ctx, userID, forceFresh)
}

func (p *yougilePlugin) loadTasksForFilter(ctx context.Context, resolvedAssignees []string, visibleCols []ygColumn) ([]ygTask, time.Time, bool, error) {
	mergeUnique := func(dst []ygTask, seen map[string]bool, batch []ygTask) []ygTask {
		for _, t := range batch {
			if t.ID != "" {
				if seen[t.ID] {
					continue
				}
				seen[t.ID] = true
			}
			dst = append(dst, t)
		}
		return dst
	}
	earliest := func(cur, next time.Time) time.Time {
		if next.IsZero() {
			return cur
		}
		if cur.IsZero() || next.Before(cur) {
			return next
		}
		return cur
	}

	var merged []ygTask
	seen := make(map[string]bool)
	var fetchedAt time.Time
	stale := false

	if len(resolvedAssignees) > 0 {
		for _, uid := range resolvedAssignees {
			batch, at, st, err := p.loadAssignedTasks(ctx, uid, false)
			if err != nil {
				return nil, time.Time{}, false, err
			}
			stale = stale || st
			fetchedAt = earliest(fetchedAt, at)
			merged = mergeUnique(merged, seen, batch)
		}
		return merged, fetchedAt, stale, nil
	}

	for _, col := range visibleCols {
		batch, at, st, err := p.loadColumnTasks(ctx, col.ID, false)
		if err != nil {
			return nil, time.Time{}, false, err
		}
		stale = stale || st
		fetchedAt = earliest(fetchedAt, at)
		merged = mergeUnique(merged, seen, batch)
	}
	return merged, fetchedAt, stale, nil
}

func (p *yougilePlugin) cachedStickersOnly(boardID string) map[string]stickerMeta {
	if cached, ok := p.metaCache.Get("stickers:" + boardID); ok {
		return cached.(map[string]stickerMeta)
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	p.ensureStateLocked()
	if p.state.BoardID == boardID && len(p.state.Stickers) > 0 {
		return p.state.Stickers
	}
	return nil
}

func (p *yougilePlugin) ensureBoardStickers(ctx context.Context, boardID string) map[string]stickerMeta {
	if boardID == "" {
		return nil
	}
	cacheKey := "stickers:" + boardID
	if cached, ok := p.metaCache.Get(cacheKey); ok {
		return cached.(map[string]stickerMeta)
	}
	p.mu.Lock()
	p.ensureStateLocked()
	if p.state.BoardID == boardID && !p.state.StickersAt.IsZero() && p.now().Sub(p.state.StickersAt) < metaCacheTTL {
		catalog := p.state.Stickers
		if catalog == nil {
			catalog = map[string]stickerMeta{}
		}
		p.mu.Unlock()
		p.metaCache.Set(cacheKey, catalog, "meta")
		return catalog
	}
	fallback := p.state.Stickers
	sameBoard := p.state.BoardID == boardID
	p.mu.Unlock()

	catalog := make(map[string]stickerMeta)
	rateLimited := false
	fetchedAny := false
	if strStickers, err := p.yg.ListStringStickers(ctx, boardID); err == nil {
		fetchedAny = true
		for _, st := range strStickers {
			states := make(map[string]stickerStateMeta, len(st.States))
			for _, sv := range st.States {
				if sv.Deleted || sv.ID == "" {
					continue
				}
				states[sv.ID] = stickerStateMeta{Name: sv.Name, Color: sv.Color}
			}
			catalog[st.ID] = stickerMeta{Name: st.Name, States: states}
		}
	} else if _, rl := isRateLimited(err); rl {
		rateLimited = true
	}

	if !rateLimited {
		if sprintStickers, err := p.yg.ListSprintStickers(ctx, boardID); err == nil {
			fetchedAny = true
			for _, st := range sprintStickers {
				states := make(map[string]stickerStateMeta, len(st.States))
				for _, sv := range st.States {
					if sv.Deleted || sv.ID == "" {
						continue
					}
					states[sv.ID] = stickerStateMeta{Name: sv.Name}
				}
				catalog[st.ID] = stickerMeta{Name: st.Name, States: states}
			}
		} else if code, ok := httpStatusOf(err); ok && code == http.StatusNotFound {
			fetchedAny = true
		} else if _, rl := isRateLimited(err); rl {
			rateLimited = true
		}
	}

	if !rateLimited && fetchedAny {
		p.saveStickers(boardID, catalog)
		return catalog
	}
	if len(catalog) > 0 {
		return catalog
	}
	if sameBoard && len(fallback) > 0 {
		return fallback
	}
	return nil
}

func (p *yougilePlugin) loadStickers(ctx context.Context, boardID string, needed map[string]string) map[string]stickerMeta {
	if len(needed) == 0 {
		return p.cachedStickersOnly(boardID)
	}
	cacheKey := "stickers:" + boardID
	catalog := make(map[string]stickerMeta)
	hasFreshString := false
	if cached, ok := p.metaCache.Get(cacheKey); ok {
		for k, v := range cached.(map[string]stickerMeta) {
			catalog[k] = v
		}
		hasFreshString = true
	} else {
		p.mu.Lock()
		p.ensureStateLocked()
		if p.state.BoardID == boardID && len(p.state.Stickers) > 0 && p.now().Sub(p.state.StickersAt) < metaCacheTTL {
			for k, v := range p.state.Stickers {
				catalog[k] = v
			}
			hasFreshString = true
		}
		p.mu.Unlock()
	}

	if !hasFreshString {
		if strStickers, err := p.yg.ListStringStickers(ctx, boardID); err == nil {
			for _, st := range strStickers {
				states := make(map[string]stickerStateMeta, len(st.States))
				for _, sv := range st.States {
					if sv.Deleted || sv.ID == "" {
						continue
					}
					states[sv.ID] = stickerStateMeta{Name: sv.Name, Color: sv.Color}
				}
				catalog[st.ID] = stickerMeta{Name: st.Name, States: states}
			}
			p.saveStickers(boardID, catalog)
		}
	}

	if hasUnresolvedSticker(needed, catalog) {
		if sprintStickers, err := p.yg.ListSprintStickers(ctx, boardID); err == nil {
			updated := false
			for _, st := range sprintStickers {
				states := make(map[string]stickerStateMeta, len(st.States))
				for _, sv := range st.States {
					if sv.Deleted || sv.ID == "" {
						continue
					}
					states[sv.ID] = stickerStateMeta{Name: sv.Name}
				}
				catalog[st.ID] = stickerMeta{Name: st.Name, States: states}
				updated = true
			}
			if updated {
				p.saveStickers(boardID, catalog)
			}
		}
	}
	return catalog
}

func (p *yougilePlugin) saveStickers(boardID string, catalog map[string]stickerMeta) {
	if boardID == "" {
		return
	}
	p.metaCache.Set("stickers:"+boardID, catalog, "meta")
	p.mu.Lock()
	p.ensureStateLocked()
	p.state.BoardID = boardID
	p.state.Stickers = catalog
	p.state.StickersAt = p.now()
	st := p.state
	p.mu.Unlock()
	savePersistedState(st)
}

func hasUnresolvedSticker(stickers map[string]string, catalog map[string]stickerMeta) bool {
	for id, val := range stickers {
		val = strings.TrimSpace(val)
		if val == "" || val == "-" || val == "empty" {
			continue
		}
		meta, ok := catalog[id]
		if !ok {
			return true
		}
		if len(meta.States) > 0 {
			if _, ok := meta.States[val]; !ok && looksLikeOpaqueID(val) {
				return true
			}
		}
	}
	return false
}

func (p *yougilePlugin) cachedUsersOnly() map[string]ygUser {
	if cached, ok := p.metaCache.Get("users"); ok {
		out := make(map[string]ygUser)
		for k, v := range cached.(map[string]ygUser) {
			out[k] = v
		}
		return out
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	p.ensureStateLocked()
	if len(p.state.Users) == 0 {
		return nil
	}
	out := make(map[string]ygUser, len(p.state.Users))
	for k, v := range p.state.Users {
		out[k] = v
	}
	return out
}

func (p *yougilePlugin) saveUsers(fetched map[string]ygUser) {
	p.metaCache.Set("users", fetched, "meta")
	p.mu.Lock()
	p.ensureStateLocked()
	p.state.Users = fetched
	p.state.UsersAt = p.now()
	st := p.state
	p.mu.Unlock()
	savePersistedState(st)
}

func (p *yougilePlugin) ensureCompanyUsers(ctx context.Context, viewer *ygUser) map[string]ygUser {
	users := make(map[string]ygUser)
	if viewer != nil && viewer.ID != "" {
		users[viewer.ID] = *viewer
	}
	if cached, ok := p.metaCache.Get("users"); ok {
		for k, v := range cached.(map[string]ygUser) {
			users[k] = v
		}
		return users
	}
	p.mu.Lock()
	p.ensureStateLocked()
	persisted := p.state.Users
	persistedAt := p.state.UsersAt
	fresh := !persistedAt.IsZero() && p.now().Sub(persistedAt) < metaCacheTTL
	p.mu.Unlock()
	if len(persisted) > 0 {
		for k, v := range persisted {
			users[k] = v
		}
	}
	if fresh {
		copied := make(map[string]ygUser, len(persisted))
		for k, v := range persisted {
			copied[k] = v
		}
		p.metaCache.Set("users", copied, "meta")
		return users
	}

	list, err := p.yg.ListUsers(ctx)
	if err != nil {
		return users
	}
	fetched := make(map[string]ygUser, len(list))
	for _, u := range list {
		if u.ID != "" {
			fetched[u.ID] = u
			users[u.ID] = u
		}
	}
	p.saveUsers(fetched)
	return users
}

func (p *yougilePlugin) loadUsers(ctx context.Context, viewer *ygUser, wantedIDs []string) map[string]ygUser {
	users := make(map[string]ygUser)
	if viewer != nil && viewer.ID != "" {
		users[viewer.ID] = *viewer
	}
	if cached, ok := p.metaCache.Get("users"); ok {
		for k, v := range cached.(map[string]ygUser) {
			users[k] = v
		}
	} else {
		p.mu.Lock()
		p.ensureStateLocked()
		persisted := p.state.Users
		persistedAt := p.state.UsersAt
		fresh := !persistedAt.IsZero() && p.now().Sub(persistedAt) < metaCacheTTL
		p.mu.Unlock()
		if len(persisted) > 0 {
			for k, v := range persisted {
				users[k] = v
			}
			if fresh {
				copied := make(map[string]ygUser, len(persisted))
				for k, v := range persisted {
					copied[k] = v
				}
				p.metaCache.Set("users", copied, "meta")
			}
		}
	}
	needFetch := false
	for _, id := range wantedIDs {
		if id == "" {
			continue
		}
		if _, ok := users[id]; !ok {
			needFetch = true
			break
		}
	}
	if !needFetch {
		return users
	}
	list, err := p.yg.ListUsers(ctx)
	if err != nil {
		return users
	}
	fetched := make(map[string]ygUser, len(list))
	for _, u := range list {
		if u.ID != "" {
			fetched[u.ID] = u
			users[u.ID] = u
		}
	}
	p.saveUsers(fetched)
	return users
}

func (p *yougilePlugin) requireBoardID() (string, error) {
	boardID := sdk.StringSetting(p.ctx.Settings, "board")
	if boardID == "" {
		return "", errors.New("YouGile board is not configured; choose a board in plugin settings")
	}
	return boardID, nil
}

func columnTitle(col ygColumn) string {
	if t := strings.TrimSpace(col.Title); t != "" {
		return t
	}
	return col.ID
}

func taskTitle(t ygTask) string {
	if s := strings.TrimSpace(t.Title); s != "" {
		return s
	}
	if k := taskKey(t); k != "" {
		return k
	}
	return t.ID
}

func taskKey(t ygTask) string {
	if k := strings.TrimSpace(t.IDTaskProject); k != "" {
		return k
	}
	return strings.TrimSpace(t.IDTaskCommon)
}

func userDisplayName(u ygUser) string {
	if name := strings.TrimSpace(u.RealName); name != "" {
		return name
	}
	if email := strings.TrimSpace(u.Email); email != "" {
		if local, _, ok := strings.Cut(email, "@"); ok && local != "" {
			return local
		}
		return email
	}
	return shortID(u.ID)
}

func shortID(id string) string {
	if len(id) > 8 {
		return id[:8]
	}
	return id
}

func columnColorTone(color int) string {
	switch color {
	case 2, 10:
		return "bad"
	case 3, 4, 11, 12:
		return "warn"
	case 5, 6, 13, 14:
		return "ok"
	default:
		return "idle"
	}
}

func hexColorTone(raw string) string {
	hex := strings.TrimPrefix(strings.ToUpper(strings.TrimSpace(raw)), "#")
	if len(hex) != 6 {
		return "idle"
	}
	r, err1 := strconv.ParseInt(hex[0:2], 16, 64)
	g, err2 := strconv.ParseInt(hex[2:4], 16, 64)
	b, err3 := strconv.ParseInt(hex[4:6], 16, 64)
	if err1 != nil || err2 != nil || err3 != nil {
		return "idle"
	}
	switch {
	case r >= 180 && g <= 120 && b <= 120:
		return "bad"
	case r >= 190 && g >= 130 && b <= 120:
		return "warn"
	case g >= 150 && r <= 140:
		return "ok"
	default:
		return "idle"
	}
}

var opaqueHexIDPattern = regexp.MustCompile(`^[0-9a-fA-F]{10,}$`)
var opaqueUUIDPattern = regexp.MustCompile(`^[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}$`)

func looksLikeOpaqueID(val string) bool {
	return opaqueHexIDPattern.MatchString(val) || opaqueUUIDPattern.MatchString(val)
}

func isTaskOverdue(t ygTask, now time.Time) bool {
	if t.Completed || t.Deadline == nil || t.Deadline.Deadline <= 0 {
		return false
	}
	due := ygTimestamp(t.Deadline.Deadline)
	if due.IsZero() {
		return false
	}
	return due.Before(now)
}

func formatDeadline(dl *ygDeadline) string {
	if dl == nil || dl.Deadline <= 0 {
		return ""
	}
	due := ygTimestamp(dl.Deadline)
	if due.IsZero() {
		return ""
	}
	if dl.WithTime {
		return due.UTC().Format("2006-01-02 15:04 UTC")
	}
	return due.UTC().Format("2006-01-02")
}

func deadlineBadge(t ygTask, now time.Time) map[string]any {
	if t.Deadline == nil || t.Deadline.Deadline <= 0 {
		return nil
	}
	due := ygTimestamp(t.Deadline.Deadline)
	if due.IsZero() {
		return nil
	}
	dateStr := due.UTC().Format("2006-01-02")
	switch {
	case !t.Completed && due.Before(now):
		return sdk.MakeBadge("Overdue "+dateStr, "bad", "")
	case !t.Completed && due.Sub(now) <= 24*time.Hour:
		return sdk.MakeBadge("Due "+dateStr, "warn", "")
	default:
		return sdk.MakeBadge("Due "+dateStr, "idle", "")
	}
}

func stickerBadges(stickers map[string]string, catalog map[string]stickerMeta) []map[string]any {
	if len(stickers) == 0 {
		return nil
	}
	keys := make([]string, 0, len(stickers))
	for k := range stickers {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	var out []map[string]any
	for _, id := range keys {
		val := strings.TrimSpace(stickers[id])
		if val == "" || val == "-" || val == "empty" {
			continue
		}
		if meta, ok := catalog[id]; ok {
			if sv, ok := meta.States[val]; ok && strings.TrimSpace(sv.Name) != "" {
				out = append(out, sdk.MakeBadge(strings.TrimSpace(sv.Name), hexColorTone(sv.Color), ""))
				continue
			}
			if !looksLikeOpaqueID(val) {
				label := val
				if strings.TrimSpace(meta.Name) != "" {
					label = strings.TrimSpace(meta.Name) + ": " + val
				}
				out = append(out, sdk.MakeBadge(label, "idle", ""))
			}
			continue
		}
		if !looksLikeOpaqueID(val) {
			out = append(out, sdk.MakeBadge(val, "idle", ""))
		}
	}
	return out
}

func taskRelations(ctx *sdk.ContourContext, t ygTask) map[string]any {
	key := taskKey(t)
	title := taskTitle(t)
	prompt := "Work on YouGile task " + title
	if key != "" {
		prompt = fmt.Sprintf("Work on YouGile task %s: %s", key, title)
	}
	rel := map[string]any{
		"sessionPrompt": prompt,
	}
	if key != "" {
		rel["externalKey"] = key
		if branch := matchSessionBranchForKey(ctx, key); branch != "" {
			rel["branch"] = branch
		}
	}
	return rel
}

func matchSessionBranchForKey(ctx *sdk.ContourContext, key string) string {
	if ctx == nil || key == "" {
		return ""
	}
	upperKey := strings.ToUpper(key)
	for _, s := range ctx.Sessions {
		branch := strings.TrimSpace(s.Branch)
		if branch == "" {
			continue
		}
		if containsKeyToken(strings.ToUpper(branch), upperKey) {
			return branch
		}
	}
	return ""
}

func containsKeyToken(haystack, needle string) bool {
	isWord := func(b byte) bool {
		return (b >= 'A' && b <= 'Z') || (b >= '0' && b <= '9')
	}
	for start := 0; start < len(haystack); {
		idx := strings.Index(haystack[start:], needle)
		if idx < 0 {
			return false
		}
		pos := start + idx
		end := pos + len(needle)
		leftOK := pos == 0 || !isWord(haystack[pos-1])
		rightOK := end == len(haystack) || !isWord(haystack[end])
		if leftOK && rightOK {
			return true
		}
		start = pos + 1
	}
	return false
}

func taskAssigneeSummary(t ygTask, viewer *ygUser, users map[string]ygUser) string {
	assigned := normalizeStringList(t.Assigned)
	if len(assigned) == 0 {
		return ""
	}
	primaryID := assigned[0]
	if viewer != nil && viewer.ID != "" && slices.Contains(assigned, viewer.ID) {
		primaryID = viewer.ID
	}
	name := ""
	if viewer != nil && viewer.ID == primaryID {
		name = userDisplayName(*viewer)
	} else if u, ok := users[primaryID]; ok {
		name = userDisplayName(u)
	} else {
		name = shortID(primaryID)
	}
	if len(assigned) > 1 {
		return fmt.Sprintf("%s +%d", name, len(assigned)-1)
	}
	return name
}

func (p *yougilePlugin) viewBoard(ctx context.Context, rawArgs json.RawMessage) (*sdk.CallResult, error) {
	var args struct {
		Filter string `json:"filter"`
	}
	if len(rawArgs) > 0 {
		if err := json.Unmarshal(rawArgs, &args); err != nil {
			return nil, fmt.Errorf("invalid arguments: %w", err)
		}
	}
	boardID, err := p.requireBoardID()
	if err != nil {
		return nil, err
	}
	viewer, err := p.loadViewer(ctx)
	if err != nil {
		return nil, err
	}
	cols, colStale, err := p.loadColumns(ctx, boardID, false)
	if err != nil {
		return nil, err
	}
	active, store := p.resolveActiveFilter(args.Filter)
	visibleCols := resolveVisibleColumns(cols, active.Columns)
	resolvedAssignees := resolveAssignees(active.Assignees, viewer.ID)

	tasks, fetchedAt, taskStale, err := p.loadTasksForFilter(ctx, resolvedAssignees, visibleCols)
	if err != nil {
		return nil, err
	}
	stale := colStale || taskStale

	var stickers map[string]stickerMeta
	var users map[string]ygUser
	if stale {
		stickers = p.cachedStickersOnly(boardID)
		users = p.cachedUsersOnly()
		if users == nil {
			users = make(map[string]ygUser)
		}
		if viewer != nil && viewer.ID != "" {
			users[viewer.ID] = *viewer
		}
	} else {
		stickers = p.ensureBoardStickers(ctx, boardID)
		users = p.ensureCompanyUsers(ctx, viewer)
	}

	now := p.now()
	team := sdk.StringSetting(p.ctx.Settings, "team")
	stickerGroups := compileStickerGroups(active.Stickers, stickers, tasks)

	colIdx := make(map[string]int, len(visibleCols))
	boardCols := make([]map[string]any, len(visibleCols))
	cardsByCol := make([][]map[string]any, len(visibleCols))
	for i, col := range visibleCols {
		colIdx[col.ID] = i
		cardsByCol[i] = []map[string]any{}
	}

	taskCount := 0
	for _, t := range tasks {
		if !matchesBoardFilter(t, active, resolvedAssignees, stickerGroups, now) {
			continue
		}
		idx, ok := colIdx[t.ColumnID]
		if !ok {
			continue
		}
		key := taskKey(t)
		badges := make([]map[string]any, 0, 4)
		if b := deadlineBadge(t, now); b != nil {
			badges = append(badges, b)
		}
		if t.Completed {
			badges = append(badges, sdk.MakeBadge("completed", "ok", ""))
		}
		badges = append(badges, stickerBadges(t.Stickers, stickers)...)

		card := map[string]any{
			"id":        t.ID,
			"title":     taskTitle(t),
			"openArgs":  map[string]any{"taskId": t.ID},
			"relations": taskRelations(p.ctx, t),
		}
		if assignee := taskAssigneeSummary(t, viewer, users); assignee != "" {
			card["assignee"] = assignee
		}
		if key != "" {
			card["key"] = key
		}
		if len(badges) > 0 {
			card["badges"] = badges
		}
		if u := buildTaskURL(team, key); u != "" {
			card["url"] = u
		}
		cardsByCol[idx] = append(cardsByCol[idx], card)
		taskCount++
	}

	for i, col := range visibleCols {
		boardCols[i] = map[string]any{
			"id":    col.ID,
			"title": columnTitle(col),
			"tone":  columnColorTone(col.Color),
			"cards": cardsByCol[i],
		}
	}

	title := p.boardTitle(boardID)
	if stale {
		title += " (stale)"
	}
	payload := map[string]any{
		"title": title,
		"move": map[string]any{
			"tool":      "move_task",
			"cardArg":   "taskId",
			"columnArg": "columnId",
		},
		"filters": buildBoardFiltersPayload(active, store),
		"columns": boardCols,
	}
	if !fetchedAt.IsZero() {
		payload["updatedAt"] = fetchedAt.UTC().Format(time.RFC3339)
	}
	summary := fmt.Sprintf("%d tasks across %d columns", taskCount, len(boardCols))
	if stale {
		summary += " (stale; rate limited)"
	}
	return sdk.StructuredResult(summary, payload), nil
}

func (p *yougilePlugin) viewChip(ctx context.Context, _ json.RawMessage) (*sdk.CallResult, error) {
	boardID, err := p.requireBoardID()
	if err != nil {
		return nil, err
	}
	viewer, err := p.loadViewer(ctx)
	if err != nil {
		return nil, err
	}
	cols, colStale, err := p.loadColumns(ctx, boardID, false)
	if err != nil {
		return nil, err
	}
	tasks, _, taskStale, err := p.loadMyTasks(ctx, viewer.ID, false)
	if err != nil {
		return nil, err
	}
	stale := colStale || taskStale

	boardCols := make(map[string]ygColumn, len(cols))
	for _, col := range cols {
		boardCols[col.ID] = col
	}

	selectedCols := sdk.StringSliceSetting(p.ctx.Settings, "chipColumns")
	selectedIDs := make(map[string]bool, len(selectedCols))
	selectedTitles := make(map[string]bool, len(selectedCols))
	for _, sel := range selectedCols {
		selectedIDs[sel] = true
		selectedTitles[strings.ToLower(sel)] = true
	}

	now := p.now()
	total := 0
	overdue := 0
	for _, t := range tasks {
		if t.Deleted || t.Archived {
			continue
		}
		col, onBoard := boardCols[t.ColumnID]
		if !onBoard {
			continue
		}
		if len(selectedCols) > 0 {
			if !selectedIDs[col.ID] && !selectedTitles[strings.ToLower(strings.TrimSpace(col.Title))] {
				continue
			}
		} else if t.Completed {
			continue
		}
		total++
		if isTaskOverdue(t, now) {
			overdue++
		}
	}

	tone := "idle"
	if total > 0 {
		tone = "ok"
	}
	if overdue > 0 {
		tone = "bad"
	}
	data := map[string]any{
		"tone": tone,
		"segments": []map[string]any{
			{
				"icon":  "task",
				"value": sdk.CapChipValue(total),
				"tone":  tone,
				"view":  "board",
			},
		},
	}
	summary := fmt.Sprintf("%d tasks", total)
	if overdue > 0 {
		summary += fmt.Sprintf(" (%d overdue)", overdue)
	}
	if stale {
		summary += " (stale; rate limited)"
	}
	return sdk.StructuredResult(summary, data), nil
}

func (p *yougilePlugin) fallbackTaskCard(taskID string) (*cachedTaskCard, bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if cc, ok := p.lastTaskCards[taskID]; ok && cc.task != nil {
		return cc, true
	}
	for _, snap := range p.lastSourceTasks {
		if snap == nil {
			continue
		}
		for i := range snap.tasks {
			if snap.tasks[i].ID == taskID {
				copyTask := snap.tasks[i]
				return &cachedTaskCard{task: &copyTask, at: snap.fetchedAt}, true
			}
		}
	}
	return nil, false
}

func (p *yougilePlugin) viewTask(ctx context.Context, rawArgs json.RawMessage) (*sdk.CallResult, error) {
	var args struct {
		TaskID string `json:"taskId"`
	}
	if err := json.Unmarshal(rawArgs, &args); err != nil {
		return nil, fmt.Errorf("invalid arguments: %w", err)
	}
	taskID, err := validateID("taskId", args.TaskID)
	if err != nil {
		return nil, err
	}

	stale := false
	task, err := p.yg.GetTask(ctx, taskID)
	if err != nil {
		if _, rl := isRateLimited(err); rl {
			if fb, ok := p.fallbackTaskCard(taskID); ok {
				task = fb.task
				stale = true
			} else {
				return nil, err
			}
		} else {
			return nil, err
		}
	}

	messages, msgErr := p.yg.ListChatMessages(ctx, taskID, 100)
	if msgErr != nil {
		if code, ok := httpStatusOf(msgErr); ok && code == http.StatusNotFound {
			messages = nil
		} else if _, rl := isRateLimited(msgErr); rl {
			stale = true
			if fb, ok := p.fallbackTaskCard(taskID); ok {
				messages = fb.messages
			} else {
				messages = nil
			}
		} else {
			return nil, msgErr
		}
	}
	if !stale {
		p.mu.Lock()
		p.lastTaskCards[taskID] = &cachedTaskCard{
			task:     task,
			messages: slices.Clone(messages),
			at:       p.now(),
		}
		p.mu.Unlock()
	}

	boardID := sdk.StringSetting(p.ctx.Settings, "board")
	colName := ""
	if boardID != "" && task.ColumnID != "" {
		if cols, colStale, cerr := p.loadColumns(ctx, boardID, false); cerr == nil {
			if colStale {
				stale = true
			}
			for _, c := range cols {
				if c.ID == task.ColumnID {
					colName = columnTitle(c)
					break
				}
			}
		}
	}
	if colName == "" {
		colName = task.ColumnID
	}

	viewer, _ := p.loadViewer(ctx)
	wantedUsers := make([]string, 0, len(task.Assigned)+len(messages))
	wantedUsers = append(wantedUsers, task.Assigned...)
	for _, msg := range messages {
		if msg.FromUserID != "" {
			wantedUsers = append(wantedUsers, msg.FromUserID)
		}
	}
	users := p.loadUsers(ctx, viewer, wantedUsers)
	stickers := p.loadStickers(ctx, boardID, task.Stickers)

	now := p.now()
	key := taskKey(*task)
	badges := make([]map[string]any, 0, 6)
	tone := "idle"
	if task.Completed {
		badges = append(badges, sdk.MakeBadge("completed", "ok", ""))
		tone = "ok"
	} else if task.Archived {
		badges = append(badges, sdk.MakeBadge("archived", "idle", ""))
	}
	if b := deadlineBadge(*task, now); b != nil {
		badges = append(badges, b)
		if b["tone"] == "bad" {
			tone = "bad"
		}
	}
	sb := stickerBadges(task.Stickers, stickers)
	badges = append(badges, sb...)
	if stale {
		badges = append(badges, sdk.MakeBadge("stale", "warn", ""))
		tone = sdk.WorseTone(tone, "warn")
	}

	fields := make([]map[string]any, 0, 7)
	if colName != "" {
		fields = append(fields, map[string]any{"label": "Column", "value": colName})
	}
	statusVal := "Open"
	statusTone := "idle"
	if task.Completed {
		statusVal = "Completed"
		statusTone = "ok"
	} else if task.Archived {
		statusVal = "Archived"
	}
	fields = append(fields, map[string]any{"label": "Status", "value": statusVal, "tone": statusTone})

	if len(task.Assigned) > 0 {
		names := make([]string, 0, len(task.Assigned))
		for _, id := range task.Assigned {
			if u, ok := users[id]; ok {
				names = append(names, userDisplayName(u))
			} else {
				names = append(names, shortID(id))
			}
		}
		fields = append(fields, map[string]any{"label": "Assignees", "value": strings.Join(names, ", ")})
	}
	if dlStr := formatDeadline(task.Deadline); dlStr != "" {
		dlTone := ""
		if isTaskOverdue(*task, now) {
			dlTone = "bad"
		}
		entry := map[string]any{"label": "Deadline", "value": dlStr}
		if dlTone != "" {
			entry["tone"] = dlTone
		}
		fields = append(fields, entry)
	}
	if len(sb) > 0 {
		labels := make([]string, 0, len(sb))
		for _, b := range sb {
			if l, ok := b["label"].(string); ok && l != "" {
				labels = append(labels, l)
			}
		}
		if len(labels) > 0 {
			fields = append(fields, map[string]any{"label": "Stickers", "value": strings.Join(labels, ", ")})
		}
	}
	doneItems, totalItems := countChecklistProgress(task.Checklists)
	if totalItems > 0 {
		fields = append(fields, map[string]any{"label": "Checklists", "value": fmt.Sprintf("%d/%d completed", doneItems, totalItems)})
	}
	if len(task.Subtasks) > 0 {
		fields = append(fields, map[string]any{"label": "Subtasks", "value": strconv.Itoa(len(task.Subtasks))})
	}

	markdown := buildTaskMarkdown(task.Description, task.Checklists)
	team := sdk.StringSetting(p.ctx.Settings, "team")
	links := make([]map[string]any, 0, 1)
	if u := buildTaskURL(team, key); u != "" {
		links = append(links, map[string]any{"title": "Open in YouGile", "url": u})
	}

	threads := buildChatThreads(task.ID, messages, users)
	completeTitle := "Complete task"
	completeTone := "ok"
	if task.Completed {
		completeTitle = "Reopen task"
		completeTone = "warn"
	}
	actions := []map[string]any{
		{
			"tool":  "move_task",
			"title": "Move to column",
			"group": "lifecycle",
			"args":  map[string]any{"taskId": task.ID},
		},
		{
			"tool":    "complete_task",
			"title":   completeTitle,
			"primary": !task.Completed,
			"tone":    completeTone,
			"group":   "lifecycle",
			"args":    map[string]any{"taskId": task.ID, "completed": !task.Completed},
		},
		{
			"tool":  "comment_task",
			"title": "Comment",
			"group": "conversation",
			"args":  map[string]any{"taskId": task.ID},
		},
	}

	title := taskTitle(*task)
	if key != "" {
		title = key + " · " + title
	}
	subtitle := colName
	if stale {
		if subtitle != "" {
			subtitle += " · stale"
		} else {
			subtitle = "stale"
		}
	}
	card := map[string]any{
		"id":        task.ID,
		"title":     title,
		"subtitle":  subtitle,
		"tone":      tone,
		"badges":    badges,
		"fields":    fields,
		"markdown":  markdown,
		"links":     links,
		"relations": taskRelations(p.ctx, *task),
		"actions":   actions,
		"threads":   threads,
	}
	summary := title
	if stale {
		summary += " (stale; rate limited)"
	}
	return sdk.StructuredResult(summary, card), nil
}

func countChecklistProgress(lists []ygChecklist) (done, total int) {
	for _, cl := range lists {
		for _, item := range cl.Items {
			total++
			if item.IsCompleted {
				done++
			}
		}
	}
	return done, total
}

func buildTaskMarkdown(description string, lists []ygChecklist) string {
	var parts []string
	if md := htmlToMarkdown(description); md != "" {
		parts = append(parts, md)
	}
	for _, cl := range lists {
		if len(cl.Items) == 0 && strings.TrimSpace(cl.Title) == "" {
			continue
		}
		var b strings.Builder
		heading := strings.TrimSpace(cl.Title)
		if heading == "" {
			heading = "Checklist"
		}
		b.WriteString("### ")
		b.WriteString(heading)
		for _, item := range cl.Items {
			b.WriteString("\n- [")
			if item.IsCompleted {
				b.WriteByte('x')
			} else {
				b.WriteByte(' ')
			}
			b.WriteString("] ")
			b.WriteString(strings.TrimSpace(item.Title))
		}
		parts = append(parts, b.String())
	}
	return strings.Join(parts, "\n\n")
}

func buildChatThreads(taskID string, messages []ygChatMessage, users map[string]ygUser) []map[string]any {
	if len(messages) == 0 {
		return []map[string]any{}
	}
	sorted := slices.Clone(messages)
	slices.SortFunc(sorted, func(a, b ygChatMessage) int {
		if a.ID < b.ID {
			return -1
		}
		if a.ID > b.ID {
			return 1
		}
		return 0
	})

	authorName := func(userID string) string {
		if u, ok := users[userID]; ok {
			return userDisplayName(u)
		}
		if userID != "" {
			return shortID(userID)
		}
		return "user"
	}
	msgBody := func(m ygChatMessage) string {
		if txt := strings.TrimSpace(m.Text); txt != "" {
			return txt
		}
		return htmlToMarkdown(m.TextHTML)
	}
	msgTime := func(m ygChatMessage) string {
		if ts := ygTimestamp(m.ID); !ts.IsZero() {
			return ts.UTC().Format(time.RFC3339)
		}
		return time.Unix(0, 0).UTC().Format(time.RFC3339)
	}

	root := sorted[0]
	replies := make([]map[string]any, 0, len(sorted)-1)
	for _, m := range sorted[1:] {
		replies = append(replies, map[string]any{
			"id":     strconv.FormatInt(m.ID, 10),
			"author": authorName(m.FromUserID),
			"at":     msgTime(m),
			"body":   msgBody(m),
		})
	}
	return []map[string]any{
		{
			"id":      "chat-" + taskID,
			"author":  authorName(root.FromUserID),
			"at":      msgTime(root),
			"body":    msgBody(root),
			"replies": replies,
		},
	}
}

var (
	htmlCommentRe     = regexp.MustCompile(`(?s)<!--.*?-->`)
	htmlScriptStyleRe = regexp.MustCompile(`(?is)<(script|style)\b[^>]*>.*?</(script|style)>`)
	htmlLinkRe        = regexp.MustCompile(`(?is)<a\b[^>]*href=["']([^"']+)["'][^>]*>(.*?)</a>`)
	htmlHeadingRe     = regexp.MustCompile(`(?is)<h([1-6])\b[^>]*>(.*?)</h[1-6]>`)
	htmlPreRe         = regexp.MustCompile(`(?is)<pre\b[^>]*>(.*?)</pre>`)
	htmlCodeRe        = regexp.MustCompile(`(?is)<code\b[^>]*>(.*?)</code>`)
	htmlStrongRe      = regexp.MustCompile(`(?is)<(strong|b)\b[^>]*>(.*?)</(strong|b)>`)
	htmlEmRe          = regexp.MustCompile(`(?is)<(em|i)\b[^>]*>(.*?)</(em|i)>`)
	htmlBlockquoteRe  = regexp.MustCompile(`(?is)<blockquote\b[^>]*>(.*?)</blockquote>`)
	htmlListItemRe    = regexp.MustCompile(`(?is)<li\b[^>]*>(.*?)</li>`)
	htmlBrRe          = regexp.MustCompile(`(?i)<br\s*/?>`)
	htmlHrRe          = regexp.MustCompile(`(?i)<hr\s*/?>`)
	htmlBlockCloseRe  = regexp.MustCompile(`(?i)</?(p|div|ul|ol|table|tr)\b[^>]*>`)
	htmlAnyTagRe      = regexp.MustCompile(`<[^>]+>`)
	multiBlankRe      = regexp.MustCompile(`\n{3,}`)
)

func htmlToMarkdown(src string) string {
	s := strings.TrimSpace(src)
	if s == "" {
		return ""
	}
	s = htmlCommentRe.ReplaceAllString(s, "")
	s = htmlScriptStyleRe.ReplaceAllString(s, "")
	s = htmlPreRe.ReplaceAllStringFunc(s, func(m string) string {
		sub := htmlPreRe.FindStringSubmatch(m)
		inner := htmlAnyTagRe.ReplaceAllString(sub[1], "")
		return "\n```\n" + strings.TrimSpace(html.UnescapeString(inner)) + "\n```\n"
	})
	s = htmlCodeRe.ReplaceAllStringFunc(s, func(m string) string {
		sub := htmlCodeRe.FindStringSubmatch(m)
		return "`" + html.UnescapeString(sub[1]) + "`"
	})
	s = htmlLinkRe.ReplaceAllStringFunc(s, func(m string) string {
		sub := htmlLinkRe.FindStringSubmatch(m)
		href := strings.TrimSpace(html.UnescapeString(sub[1]))
		label := strings.TrimSpace(htmlAnyTagRe.ReplaceAllString(sub[2], ""))
		if label == "" {
			return href
		}
		return "[" + label + "](" + href + ")"
	})
	s = htmlHeadingRe.ReplaceAllStringFunc(s, func(m string) string {
		sub := htmlHeadingRe.FindStringSubmatch(m)
		level, _ := strconv.Atoi(sub[1])
		return "\n\n" + strings.Repeat("#", level) + " " + strings.TrimSpace(sub[2]) + "\n\n"
	})
	s = htmlStrongRe.ReplaceAllString(s, "**$2**")
	s = htmlEmRe.ReplaceAllString(s, "*$2*")
	s = htmlBlockquoteRe.ReplaceAllStringFunc(s, func(m string) string {
		sub := htmlBlockquoteRe.FindStringSubmatch(m)
		lines := strings.Split(strings.TrimSpace(sub[1]), "\n")
		for i, ln := range lines {
			lines[i] = "> " + strings.TrimSpace(ln)
		}
		return "\n\n" + strings.Join(lines, "\n") + "\n\n"
	})
	s = htmlListItemRe.ReplaceAllString(s, "\n- $1")
	s = htmlBrRe.ReplaceAllString(s, "\n")
	s = htmlHrRe.ReplaceAllString(s, "\n\n---\n\n")
	s = htmlBlockCloseRe.ReplaceAllString(s, "\n\n")
	s = htmlAnyTagRe.ReplaceAllString(s, "")
	s = html.UnescapeString(s)
	s = strings.ReplaceAll(s, "\r\n", "\n")
	lines := strings.Split(s, "\n")
	for i, ln := range lines {
		lines[i] = strings.TrimRight(ln, " \t")
	}
	s = strings.Join(lines, "\n")
	s = multiBlankRe.ReplaceAllString(s, "\n\n")
	return strings.TrimSpace(s)
}
