package main

import (
	"net/http"
	"strings"

	"aacpanel/internal/auth"
	"aacpanel/internal/store"
)

type gate struct {
	page   func(http.HandlerFunc) http.Handler
	stream func(http.HandlerFunc) http.Handler
	local  bool
	kind   string
	term   bool
}

func (s *Server) publicGate() gate {
	return gate{page: s.protect, stream: s.protectStream, term: s.termPublic, kind: kindPublic}
}

func (s *Server) localGate() gate {
	plain := func(h http.HandlerFunc) http.Handler { return h }
	return gate{page: plain, stream: plain, local: true, term: true, kind: kindLocal}
}

func (s *Server) handler(g gate) http.Handler {
	main := s.cors(s.noteScheme(s.routes(g)))
	if g.local {
		return s.own(main)
	}
	// Peer routes live outside routes() and cors() so new panel routes never
	// appear there automatically and browser Origin headers have no effect.
	peer := s.peerPanelHandler()
	return s.own(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/peer/v1" || strings.HasPrefix(r.URL.Path, "/peer/v1/") {
			peer.ServeHTTP(w, r)
			return
		}
		main.ServeHTTP(w, r)
	}))
}

func (s *Server) noteScheme(next http.Handler) http.Handler {
	if s.secure {
		return next
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.TLS != nil || strings.EqualFold(r.Header.Get("X-Forwarded-Proto"), "https") {
			s.insecureSeen.Store(true)
		}
		next.ServeHTTP(w, r)
	})
}

func (s *Server) routes(g gate) *http.ServeMux {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte("ok\n"))
	})
	mux.HandleFunc("GET /login", s.loginPage)
	mux.HandleFunc("POST /logout", s.logout)
	mux.HandleFunc("GET /probe", s.probe(g.kind))
	mux.HandleFunc("OPTIONS /probe", s.probe(g.kind))
	mux.Handle("GET /api/endpoints", g.page(s.apiEndpoints(g.kind)))
	mux.Handle("GET /api/session/token", g.page(s.apiSessionToken))
	mux.Handle("GET /static/", assets("static", "/static/"))
	mux.Handle("GET /dist/", assets("dist", "/dist/"))
	mux.Handle("GET /manifest.webmanifest", s.manifestFile())
	mux.Handle("GET /sw.js", embedFile("dist/sw.js", "text/javascript; charset=utf-8"))
	mux.Handle("GET /share", sharePage())
	mux.HandleFunc("POST /share", s.shareFallback)
	mux.Handle("GET /version", g.page(versionFile().ServeHTTP))
	mux.Handle("GET /{$}", http.RedirectHandler("/app", http.StatusSeeOther))
	mux.Handle("GET /app", g.page(s.app))
	mux.Handle("GET /api/tree", g.page(s.apiTree))
	mux.Handle("GET /api/stream", g.stream(s.apiStream))
	mux.Handle("GET /api/logs", g.stream(s.apiLogs))
	mux.Handle("GET /api/host", g.page(s.apiHost))
	mux.Handle("GET /api/shutdown", g.page(s.apiShutdown))
	mux.Handle("GET /api/procs", g.page(s.apiProcs))
	mux.Handle("GET /api/history", g.page(s.apiHistory))
	mux.Handle("GET /api/history/top", g.page(s.apiHistoryTop))
	mux.Handle("GET /api/history/sessions", g.page(s.apiHistorySessions))
	mux.Handle("GET /api/history/net", g.page(s.apiHistoryNet))
	mux.Handle("GET /api/alerts", g.page(s.apiAlerts))
	mux.Handle("POST /api/alerts/{id}/ack", g.page(s.apiAlertAck))
	mux.Handle("POST /api/service-alerts/{id}/ack", g.page(s.apiServiceAlertAck))
	mux.Handle("GET /api/chat", g.page(s.apiChat))
	mux.Handle("GET /api/chat/stream", g.stream(s.apiChatStream))
	mux.Handle("GET /api/chat/previous", g.page(s.apiChatPrevious))
	mux.Handle("GET /api/chat/search", g.page(s.apiChatSearch))
	mux.Handle("GET /api/chat/image", g.page(s.apiChatImage))
	mux.Handle("GET /api/chat/call", g.page(s.apiChatCall))
	mux.Handle("GET /api/chat/text", g.page(s.apiChatText))
	mux.Handle("GET /api/chat/task", g.page(s.apiChatTask))
	mux.Handle("GET /api/chat/observer", g.page(s.apiChatObserver))
	mux.Handle("GET /api/chat/agent", g.page(s.apiChatAgent))
	mux.Handle("GET /api/chat/file", g.page(s.apiChatFile))
	mux.Handle("GET /api/chat/file/download", g.page(s.apiChatDownload))
	mux.Handle("GET /api/chat/file/page", g.page(s.apiChatFilePage))
	mux.Handle("GET /api/sessions/archive", g.page(s.apiSessionsArchive))
	mux.Handle("GET /api/sessions/names", g.page(s.apiSessionsNames))
	// The viewer: everything about a repository comes through the agent, and
	// the diff is cut and coloured here before it goes on the wire.
	mux.Handle("GET /api/repo/refs", g.page(s.apiRepoRefs))
	mux.Handle("GET /api/repo/changes", g.page(s.apiRepoChanges))
	mux.Handle("GET /api/repo/tree", g.page(s.apiRepoTree))
	mux.Handle("GET /api/repo/find", g.page(s.apiRepoFind))
	mux.Handle("GET /api/repo/search", g.page(s.apiRepoSearch))

	mux.Handle("GET /api/reviews", g.page(s.apiReviews))
	mux.Handle("POST /api/reviews", g.page(s.apiReviewNew))
	mux.Handle("GET /api/reviews/{id}", g.page(s.apiReview))
	mux.Handle("PUT /api/reviews/{id}", g.page(s.apiReviewDraft))
	mux.Handle("POST /api/reviews/{id}/file", g.page(s.apiReviewFile))
	mux.Handle("POST /api/reviews/{id}/sent", g.page(s.apiReviewSent))
	mux.Handle("DELETE /api/reviews/{id}", g.page(s.apiReviewDrop))
	mux.Handle("GET /api/repo/file", g.page(s.apiRepoFile))
	mux.Handle("GET /api/repo/diff", g.page(s.apiRepoDiff))
	mux.Handle("GET /api/repo/commit", g.page(s.apiRepoCommit))
	mux.Handle("GET /api/repo/blame", g.page(s.apiRepoBlame))

	if g.local {
		mux.HandleFunc("POST /api/acts", s.apiAct)
		mux.HandleFunc("POST /api/turn", s.apiTurn)
		mux.HandleFunc("POST /api/checklist/idle", s.apiChecklistIdle)
	}
	mux.Handle("GET /api/acts", g.page(s.apiActs))
	mux.Handle("GET /api/acts/{id}", g.page(s.apiActGet))
	mux.Handle("GET /api/briefs", g.page(s.apiBriefs))
	mux.Handle("GET /api/briefs/{id}", g.page(s.apiBrief))
	mux.Handle("PUT /api/briefs/{id}", g.page(s.apiBriefDraft))
	mux.Handle("POST /api/briefs/{id}/send", g.page(s.apiBriefSend))
	mux.Handle("POST /api/briefs/{id}/dismiss", g.page(s.apiBriefDismiss))
	mux.Handle("DELETE /api/briefs/{id}", g.page(s.apiBriefDrop))
	mux.Handle("GET /api/secrets", g.page(s.apiSecrets))
	mux.Handle("GET /api/artifacts", g.page(s.apiPages))
	mux.Handle("GET /api/artifacts/{id}", g.page(s.apiPageCard))
	mux.Handle("GET /api/artifacts/{id}/page", g.page(s.apiPage))

	mux.Handle("GET /api/plugins", g.page(s.apiPlugins))
	mux.Handle("POST /api/plugins/install", g.page(s.apiPluginInstall))
	mux.Handle("GET /api/plugins/versions/{id}", g.page(s.apiPluginVersion))
	mux.Handle("POST /api/plugins/versions/{id}/approve", g.page(s.apiPluginApprove))
	mux.Handle("POST /api/plugins/versions/{id}/reject", g.page(s.apiPluginReject))
	mux.Handle("GET /api/plugins/instances", g.page(s.apiPluginInstances))
	mux.Handle("POST /api/plugins/instances", g.page(s.apiPluginInstanceCreate))
	mux.Handle("GET /api/plugins/instances/{id}", g.page(s.apiPluginInstance))
	mux.Handle("PATCH /api/plugins/instances/{id}", g.page(s.apiPluginInstanceUpdate))
	mux.Handle("DELETE /api/plugins/instances/{id}", g.page(s.apiPluginInstanceDelete))
	mux.Handle("PUT /api/plugins/instances/{id}/secrets/{secretId}", g.page(s.apiPluginSecretPut))
	mux.Handle("DELETE /api/plugins/instances/{id}/secrets/{secretId}", g.page(s.apiPluginSecretDelete))
	mux.Handle("GET /api/plugins/instances/{id}/chip", g.page(s.apiPluginChip))
	mux.Handle("POST /api/plugins/instances/{id}/chip", g.page(s.apiPluginChipRefresh))
	mux.Handle("GET /api/plugins/instances/{id}/views/{viewId}", g.page(s.apiPluginView))
	mux.Handle("POST /api/plugins/instances/{id}/views/{viewId}", g.page(s.apiPluginView))
	mux.Handle("GET /api/plugins/instances/{id}/views/{viewId}/filter-values", g.page(s.apiPluginFilterValues))
	mux.Handle("GET /api/plugins/instances/{id}/settings/{field}/options", g.page(s.apiPluginSettingOptions))
	mux.Handle("GET /api/plugins/instances/{id}/tools", g.page(s.apiPluginTools))
	mux.Handle("GET /api/plugins/instances/{id}/pages/{pageId}", g.page(s.apiPluginPage))
	mux.Handle("DELETE /api/plugins/{id}", g.page(s.apiPluginDelete))
	mux.Handle("GET /api/plugins/icons/{id}", g.page(s.apiPluginIcon))
	mux.Handle("GET /api/plugins/icons/{id}/{key}", g.page(s.apiPluginNamedIcon))

	mux.Handle("GET /api/usage/summary", g.page(s.apiUsageSummary))
	mux.Handle("GET /api/usage/series", g.page(s.apiUsageSeries))
	mux.Handle("GET /api/usage/breakdown", g.page(s.apiUsageBreakdown))
	mux.Handle("GET /api/usage/models", g.page(s.apiUsageModels))
	mux.Handle("GET /api/usage/tools", g.page(s.apiUsageTools))
	mux.Handle("GET /api/usage/contours", g.page(s.apiUsageContours))
	mux.Handle("GET /api/usage/scan", g.page(s.apiUsageScan))
	mux.Handle("POST /api/usage/scan", g.page(s.apiUsageScanStart))

	mux.Handle("GET /api/profiles", g.page(s.apiProfiles))
	mux.Handle("GET /api/tasks", g.page(s.apiTasks))
	mux.Handle("GET /api/tasks/board", g.page(s.apiTaskBoard))
	mux.Handle("GET /api/tasks/numbers", g.page(s.apiTaskNumbers))
	mux.Handle("GET /api/tasks/period", g.page(s.apiTaskPeriod))
	mux.Handle("GET /api/tasks/summary", g.page(s.apiTaskSummary))
	mux.Handle("POST /api/tasks/summary", g.page(s.apiTaskSummary))
	mux.Handle("PATCH /api/tasks/summary/items/{id}", g.page(s.apiTaskSummaryItemVoiced))
	mux.Handle("POST /api/tasks/summary/{id}/voiced", g.page(s.apiTaskSummaryAllVoiced))
	mux.Handle("GET /api/projects/{id}/tasks/{number}", g.page(s.apiTask))
	if g.local {
		mux.HandleFunc("POST /api/service-alerts", s.apiServiceAlertCreate)
		mux.HandleFunc("POST /api/tasks/import", s.apiTaskImport)
		mux.HandleFunc("POST /api/tasks/registry", s.apiTaskRegistry)
		mux.HandleFunc("POST /api/tasks/writer", s.apiTaskWriter)
		mux.HandleFunc("POST /api/contour-rules/session", s.apiContourRulesSession)
		mux.HandleFunc("POST /api/contour-rules/tool", s.apiContourRulesTool)
		mux.HandleFunc("POST /api/plugins/agent/tools", s.apiPluginAgentTools)
		mux.HandleFunc("POST /api/plugins/agent/call", s.apiPluginAgentCall)
	}
	mux.Handle("GET /api/profiles/schema", g.page(s.apiProfilesSchema))
	mux.Handle("GET /api/profiles/journal", g.page(s.apiProfilesJournal))
	mux.Handle("POST /api/profiles/journal/{id}/undo", g.page(s.mapActor(s.apiUndoJournal)))
	mux.Handle("POST /api/profiles", g.page(s.mapActor(s.apiCreateProfile)))
	mux.Handle("PATCH /api/profiles/{id}", g.page(s.mapActor(s.apiUpdateProfile)))
	mux.Handle("DELETE /api/profiles/{id}", g.page(s.mapActor(s.apiDeleteProfile)))
	mux.Handle("POST /api/profiles/{id}/preview", g.page(s.apiPreviewContour))
	mux.Handle("POST /api/profiles/{id}/unpin", g.page(s.mapActor(s.apiUnpin)))
	mux.Handle("POST /api/profiles/{id}/rules", g.page(s.mapActor(s.apiCreateContourRule)))
	mux.Handle("PATCH /api/contour-rules/{id}", g.page(s.mapActor(s.apiUpdateContourRule)))
	mux.Handle("DELETE /api/contour-rules/{id}", g.page(s.mapActor(s.apiDeleteContourRule)))
	mux.Handle("PUT /api/profiles/{id}/rules/order", g.page(s.mapActor(s.apiReorderContourRules)))
	mux.Handle("PUT /api/profiles/order", g.page(s.apiReorderProfiles))
	mux.Handle("POST /api/profiles/{id}/groups", g.page(s.mapActor(s.apiCreateGroup)))
	mux.Handle("PUT /api/profiles/{id}/groups/order", g.page(s.apiReorderGroups))
	mux.Handle("PATCH /api/groups/{id}", g.page(s.mapActor(s.apiUpdateGroup)))
	mux.Handle("POST /api/groups/{id}/preview", g.page(s.apiPreviewGroup))
	mux.Handle("DELETE /api/groups/{id}", g.page(s.mapActor(s.apiDeleteGroup)))
	mux.Handle("POST /api/groups/{id}/move", g.page(s.mapActor(s.apiMoveShelf)))
	mux.Handle("POST /api/groups/{id}/projects", g.page(s.mapActor(s.apiCreateProject)))
	mux.Handle("PUT /api/groups/{id}/projects/order", g.page(s.apiReorderProjects))
	mux.Handle("PATCH /api/projects/{id}", g.page(s.mapActor(s.apiUpdateProject)))
	mux.Handle("POST /api/projects/{id}/preview", g.page(s.apiPreviewProject))
	mux.Handle("DELETE /api/projects/{id}", g.page(s.mapActor(s.apiDeleteProject)))
	mux.Handle("POST /api/profiles/{id}/accounts", g.page(s.mapActor(s.apiCreateAccount)))
	mux.Handle("PATCH /api/accounts/{id}", g.page(s.mapActor(s.apiUpdateAccount)))
	mux.Handle("DELETE /api/accounts/{id}", g.page(s.mapActor(s.apiDeleteAccount)))
	mux.Handle("POST /api/accounts/{id}/login", g.page(s.mapActor(s.apiLoginAccount)))
	mux.Handle("PUT /api/accounts/{id}/token", g.page(s.mapActor(s.apiPutAccountToken)))
	mux.Handle("DELETE /api/accounts/{id}/token", g.page(s.mapActor(s.apiDropAccountToken)))
	mux.Handle("PUT /api/profiles/{id}/bindings/{agent}", g.page(s.mapActor(s.apiBind(store.BindContour))))
	mux.Handle("DELETE /api/profiles/{id}/bindings/{agent}", g.page(s.mapActor(s.apiUnbind(store.BindContour))))
	mux.Handle("PUT /api/groups/{id}/bindings/{agent}", g.page(s.mapActor(s.apiBind(store.BindGroup))))
	mux.Handle("DELETE /api/groups/{id}/bindings/{agent}", g.page(s.mapActor(s.apiUnbind(store.BindGroup))))
	mux.Handle("PUT /api/projects/{id}/bindings/{agent}", g.page(s.mapActor(s.apiBind(store.BindProject))))
	mux.Handle("DELETE /api/projects/{id}/bindings/{agent}", g.page(s.mapActor(s.apiUnbind(store.BindProject))))
	mux.Handle("POST /api/disk/hidden", g.page(s.apiHideDir))
	mux.Handle("DELETE /api/disk/hidden", g.page(s.apiShowDir))
	mux.Handle("GET /api/probes", g.page(s.apiProbes))
	mux.Handle("GET /api/settings", g.page(s.apiSettings))
	mux.Handle("GET /api/settings/sessions", g.page(s.apiSessionPrefs))
	mux.Handle("PUT /api/settings/sessions", g.page(s.apiSessionPrefsSave))
	mux.Handle("GET /api/settings/brief-guide", g.page(s.apiBriefGuide))
	mux.Handle("PUT /api/settings/brief-guide", g.page(s.apiBriefGuideSave))
	mux.Handle("GET /api/degradations", g.page(s.apiDegradations))
	mux.Handle("GET /api/actions", g.page(s.apiActions))
	mux.Handle("POST /api/actions", g.page(s.apiRunAction(g.term)))
	mux.Handle("GET /api/exec", g.page(s.apiExecStatus))
	mux.Handle("GET /api/session/permission", g.page(s.apiSessionPermission))
	mux.Handle("GET /api/session/window", g.page(s.apiSessionWindow))
	mux.Handle("GET /api/session/switch", g.page(s.apiSessionSwitch))
	mux.Handle("GET /api/session/models", g.page(s.apiSessionModels))
	mux.Handle("GET /api/codex/models", g.page(s.apiCodexModels))
	mux.Handle("GET /api/agy/models", g.page(s.apiAgyModels))
	mux.Handle("GET /api/session/mcp", g.page(s.apiSessionMcp))
	mux.Handle("GET /api/session/processes", g.page(s.apiSessionProcesses))
	mux.Handle("GET /api/session/intent", g.page(s.apiSessionIntent))
	mux.Handle("GET /api/session/status", g.page(s.apiSessionStatus))
	mux.Handle("GET /api/session/task", g.page(s.apiSessionTask))
	mux.Handle("GET /api/session/restart-policy", g.page(s.apiRestartPolicy))
	mux.Handle("GET /api/session/setup", g.page(s.apiSessionSetup))
	mux.Handle("GET /api/session/commands", g.page(s.apiSessionCommands))
	mux.Handle("POST /api/session/btw", g.page(s.apiSessionSide))
	mux.Handle("GET /api/faults", g.page(s.apiFaults))

	mux.HandleFunc("POST /auth/passkey/login/begin", s.passkey.BeginLogin)
	mux.HandleFunc("POST /auth/passkey/login/finish", s.passkey.FinishLogin)
	mux.HandleFunc("POST /auth/token", s.tokens.Login)
	mux.HandleFunc("GET /auth/methods", auth.Methods(s.passkey, s.tokens, s.loginHome(g)))
	mux.HandleFunc("POST /auth/passkey/register/begin", s.passkey.BeginRegister)
	mux.HandleFunc("POST /auth/passkey/register/finish", s.passkey.FinishRegister)
	mux.Handle("GET /api/devices", g.page(s.passkey.ListDevices))
	mux.Handle("PATCH /api/devices/{id}", g.page(s.passkey.RenameDevice))
	mux.Handle("DELETE /api/devices/{id}", g.page(s.passkey.RevokeDevice))
	mux.Handle("GET /api/peer-keys", g.page(s.apiPeerKeys))
	mux.Handle("POST /api/peer-keys", g.page(s.apiPeerKeyCreate))
	mux.Handle("DELETE /api/peer-keys/{id}", g.page(s.apiPeerKeyRevoke))
	mux.Handle("GET /api/nodes", g.page(s.apiNodesList))
	mux.Handle("POST /api/nodes", g.page(s.apiNodesCreate))
	mux.Handle("PATCH /api/nodes/{id}", g.page(s.apiNodesUpdate))
	mux.Handle("DELETE /api/nodes/{id}", g.page(s.apiNodesDelete))
	mux.Handle("POST /api/nodes/{id}/check", g.page(s.apiNodesCheck))
	s.registerNodeRoutes(mux, g)
	mux.Handle("POST /api/enroll/code", g.page(s.passkey.IssueCode))
	mux.Handle("GET /api/push/key", g.page(s.apiPushKey))
	mux.Handle("GET /api/push/subscription", g.page(s.passkey.Subscription))
	mux.Handle("POST /api/push/subscription", g.page(s.passkey.Subscribe))
	mux.Handle("DELETE /api/push/subscription", g.page(s.passkey.Unsubscribe))
	mux.Handle("POST /api/push/test", g.page(s.apiPushTest))
	mux.Handle("GET /api/push/prefs", g.page(s.apiPushPrefs))
	mux.Handle("PUT /api/push/prefs", g.page(s.apiPushPrefsSave))
	mux.Handle("POST /api/push/quiet", g.page(s.apiPushQuiet))

	if g.term {
		mux.Handle("GET /api/term", g.page(s.apiTermStatus))
		mux.Handle("GET /api/term/stream", g.stream(s.apiTermStream))
		mux.Handle("POST /api/term/input", g.page(s.apiTermInput))
		mux.Handle("POST /api/term/size", g.page(s.apiTermSize))
		mux.Handle("GET /api/terms", g.page(s.apiTerms))
	}

	return mux
}
