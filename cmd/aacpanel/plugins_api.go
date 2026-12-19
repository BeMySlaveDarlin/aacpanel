package main

import (
	"encoding/json"
	"net/http"

	"aacpanel/internal/plugin"
)

// Plugin API error codes returned in PluginErrorResponse.Code and
// PluginInstanceStatus.Code.
const (
	pluginErrUnavailable     = "unavailable"
	pluginErrNotFound        = "not_found"
	pluginErrConflict        = "conflict"
	pluginErrInvalidManifest = "invalid_manifest"
	pluginErrInvalidSettings = "invalid_settings"
	pluginErrInvalidResponse = "invalid_response"
	pluginErrConfirmRequired = "confirm_required"
	pluginErrNeedsSecret     = "needs_secret"
	pluginErrNeedsUpdate     = "needs_update"
	pluginErrStartFailed     = "start_failed"
	pluginErrCrashed         = "crashed"
	pluginErrTimeout         = "timeout"
	pluginErrReconcileFailed = "reconcile_failed"
	pluginErrToolError       = "tool_error"
	pluginErrHashMismatch    = "hash_mismatch"
	pluginErrBadRequest      = "bad_request"
)

// Plugin instance status states reported on chips, views and instance records.
const (
	pluginStateOK          = "ok"
	pluginStateIdle        = "idle"
	pluginStateError       = "error"
	pluginStateNeedsSecret = "needs_secret"
	pluginStateNeedsUpdate = "needs_update"
)

// Per-tool agent exposure policies stored on a plugin instance.
const (
	pluginPolicyAllow = "allow"
	pluginPolicyAsk   = "ask"
	pluginPolicyOff   = "off"
)

// PluginErrorResponse is the structured error body returned by plugin HTTP
// routes and plugin action refusals.
type PluginErrorResponse struct {
	Error          string                `json:"error"`
	Code           string                `json:"code"`
	Fields         []plugin.FieldError   `json:"fields,omitempty"`
	MissingSecrets []string              `json:"missingSecrets,omitempty"`
	Status         *PluginInstanceStatus `json:"status,omitempty"`
}

// PluginInstallRequest asks the host to inspect a plugin directory without
// executing plugin code. Supply either Path (first install or a new location)
// or PluginID (re-inspect the stored source path for an update).
type PluginInstallRequest struct {
	Path     string `json:"path"`
	PluginID string `json:"pluginId"`
}

// PluginVersionSummary summarizes one installed plugin version row.
type PluginVersionSummary struct {
	ID           int    `json:"id"`
	PluginID     string `json:"pluginId"`
	Version      string `json:"version"`
	APIVersion   int    `json:"apiVersion"`
	APISupported bool   `json:"apiSupported"`
	Hash         string `json:"hash"`
	SourcePath   string `json:"sourcePath"`
	Status       string `json:"status"`
	CreatedAt    string `json:"createdAt"`
	DecidedAt    string `json:"decidedAt,omitempty"`
	DecidedBy    string `json:"decidedBy,omitempty"`
}

// PluginVersionDetail carries the full manifest and icon URLs for review.
type PluginVersionDetail struct {
	ID           int               `json:"id"`
	PluginID     string            `json:"pluginId"`
	Version      string            `json:"version"`
	APIVersion   int               `json:"apiVersion"`
	APISupported bool              `json:"apiSupported"`
	Hash         string            `json:"hash"`
	SourcePath   string            `json:"sourcePath"`
	Status       string            `json:"status"`
	CreatedAt    string            `json:"createdAt"`
	DecidedAt    string            `json:"decidedAt,omitempty"`
	DecidedBy    string            `json:"decidedBy,omitempty"`
	IconURL      string            `json:"iconUrl"`
	Icons        map[string]string `json:"icons"`
	Manifest     plugin.Manifest   `json:"manifest"`
}

// PluginSummary is one plugin entry returned by GET /api/plugins.
type PluginSummary struct {
	ID              string                 `json:"id"`
	Name            string                 `json:"name"`
	SourcePath      string                 `json:"sourcePath"`
	ApprovedVersion *PluginVersionSummary  `json:"approvedVersion"`
	PendingVersion  *PluginVersionSummary  `json:"pendingVersion"`
	Versions        []PluginVersionSummary `json:"versions"`
	InstanceCount   int                    `json:"instanceCount"`
	CreatedAt       string                 `json:"createdAt"`
	UpdatedAt       string                 `json:"updatedAt"`
}

// PluginListResponse is returned by GET /api/plugins.
type PluginListResponse struct {
	Plugins []PluginSummary `json:"plugins"`
}

// PluginReviewAction describes a mutating or non-view action during review.
type PluginReviewAction struct {
	Tool               string `json:"tool"`
	Title              string `json:"title"`
	Changes            bool   `json:"changes"`
	Danger             bool   `json:"danger"`
	DefaultAgentPolicy string `json:"defaultAgentPolicy"`
}

// PluginReviewAgentTool describes one MCP tool agents in the contour receive
// when exposure is enabled, along with its default policy.
type PluginReviewAgentTool struct {
	Tool          string `json:"tool"`
	Kind          string `json:"kind"`
	Title         string `json:"title"`
	Changes       bool   `json:"changes"`
	Danger        bool   `json:"danger"`
	DefaultPolicy string `json:"defaultPolicy"`
}

// PluginDiffItem is one added, removed or changed entry in a manifest diff.
type PluginDiffItem struct {
	Key     string `json:"key"`
	Summary string `json:"summary"`
	Before  any    `json:"before,omitempty"`
	After   any    `json:"after,omitempty"`
}

// PluginDiffBucket groups added, removed and changed items of one manifest section.
type PluginDiffBucket struct {
	Added   []PluginDiffItem `json:"added"`
	Removed []PluginDiffItem `json:"removed"`
	Changed []PluginDiffItem `json:"changed"`
}

// PluginListDiff tracks added and removed string entries such as network hosts.
type PluginListDiff struct {
	Added   []string `json:"added"`
	Removed []string `json:"removed"`
}

// PluginManifestDiff compares a pending version against the currently approved version.
type PluginManifestDiff struct {
	VersionFrom          string           `json:"versionFrom"`
	VersionTo            string           `json:"versionTo"`
	HashFrom             string           `json:"hashFrom"`
	HashTo               string           `json:"hashTo"`
	APIVersionFrom       int              `json:"apiVersionFrom"`
	APIVersionTo         int              `json:"apiVersionTo"`
	Views                PluginDiffBucket `json:"views"`
	Pages                PluginDiffBucket `json:"pages"`
	Actions              PluginDiffBucket `json:"actions"`
	Events               PluginDiffBucket `json:"events"`
	Secrets              PluginDiffBucket `json:"secrets"`
	AgentTools           PluginDiffBucket `json:"agentTools"`
	Network              PluginListDiff   `json:"network"`
	SettingsChanged      bool             `json:"settingsChanged"`
	ServerCommandChanged bool             `json:"serverCommandChanged"`
	CodeChangedOnly      bool             `json:"codeChangedOnly"`
}

// PluginReview summarizes everything a person inspects before approving a plugin version.
type PluginReview struct {
	Views           []plugin.ViewSpec       `json:"views"`
	Pages           []plugin.PageSpec       `json:"pages"`
	Actions         []PluginReviewAction    `json:"actions"`
	Events          []plugin.EventSpec      `json:"events"`
	Network         []string                `json:"network"`
	Secrets         []plugin.SecretSpec     `json:"secrets"`
	AgentTools      []PluginReviewAgentTool `json:"agentTools"`
	IsUpdate        bool                    `json:"isUpdate"`
	ApprovedVersion *PluginVersionSummary   `json:"approvedVersion"`
	Diff            *PluginManifestDiff     `json:"diff"`
}

// PluginReviewResponse is returned by POST /api/plugins/install and
// GET /api/plugins/versions/{id}.
type PluginReviewResponse struct {
	Version PluginVersionDetail `json:"version"`
	Review  PluginReview        `json:"review"`
}

// PluginApproveResponse is returned by POST /api/plugins/versions/{id}/approve.
type PluginApproveResponse struct {
	Version          PluginVersionDetail `json:"version"`
	UpdatedInstances []string            `json:"updatedInstances"`
}

// PluginRejectResponse is returned by POST /api/plugins/versions/{id}/reject.
type PluginRejectResponse struct {
	Version PluginVersionDetail `json:"version"`
}

// PluginCreateInstanceRequest attaches an approved plugin to one contour.
type PluginCreateInstanceRequest struct {
	PluginID       string         `json:"pluginId"`
	ProfileID      int            `json:"profileId"`
	Settings       map[string]any `json:"settings"`
	ExposeToAgents *bool          `json:"exposeToAgents"`
}

// PluginUpdateInstanceRequest patches instance settings, agent exposure, tool
// policy or event push preferences. Only non-nil fields are updated.
type PluginUpdateInstanceRequest struct {
	Settings       *map[string]any    `json:"settings"`
	ExposeToAgents *bool              `json:"exposeToAgents"`
	ToolPolicy     *map[string]string `json:"toolPolicy"`
	PushPrefs      *map[string]bool   `json:"pushPrefs"`
}

// PluginSecretPutRequest carries a secret value stored only by the host executor.
// The value is never stored in the database or returned in any response.
type PluginSecretPutRequest struct {
	Value string `json:"value"`
}

// PluginSecretStatus reports whether a declared secret is set on the host.
type PluginSecretStatus struct {
	ID        string `json:"id"`
	Title     string `json:"title"`
	Hint      string `json:"hint"`
	Required  bool   `json:"required"`
	Set       bool   `json:"set"`
	UpdatedAt string `json:"updatedAt,omitempty"`
}

// PluginInstanceStatus reports the health or action required for one instance.
type PluginInstanceStatus struct {
	State          string   `json:"state"`
	Code           string   `json:"code"`
	Message        string   `json:"message"`
	MissingSecrets []string `json:"missingSecrets"`
	CheckedAt      string   `json:"checkedAt"`
}

// PluginChipSegment is one compact counter segment rendered on a contour chip.
type PluginChipSegment struct {
	Icon  string `json:"icon"`
	Value string `json:"value"`
	Tone  string `json:"tone"`
	View  string `json:"view"`
}

// PluginChipData is the cached chip payload for one contour instance.
type PluginChipData struct {
	Tone      string              `json:"tone"`
	Segments  []PluginChipSegment `json:"segments"`
	UpdatedAt string              `json:"updatedAt"`
}

// PluginInstance describes one plugin attached to one contour.
type PluginInstance struct {
	ID             string                `json:"id"`
	PluginID       string                `json:"pluginId"`
	PluginName     string                `json:"pluginName"`
	Description    string                `json:"description"`
	VersionID      int                   `json:"versionId"`
	Version        string                `json:"version"`
	Hash           string                `json:"hash"`
	APIVersion     int                   `json:"apiVersion"`
	ProfileID      int                   `json:"profileId"`
	ContourName    string                `json:"contourName"`
	HasIcon        bool                  `json:"hasIcon"`
	IconURL        string                `json:"iconUrl"`
	Icons          map[string]string     `json:"icons"`
	HasChip        bool                  `json:"hasChip"`
	ChipRefreshMin int                   `json:"chipRefreshMin"`
	Views          []plugin.ViewSpec     `json:"views"`
	Pages          []plugin.PageSpec     `json:"pages"`
	Actions        []plugin.ActionSpec   `json:"actions"`
	Events         []plugin.EventSpec    `json:"events"`
	Secrets        []PluginSecretStatus  `json:"secrets"`
	SettingsSchema map[string]any        `json:"settingsSchema"`
	Settings       map[string]any        `json:"settings"`
	ExposeToAgents bool                  `json:"exposeToAgents"`
	ToolPolicy     map[string]string     `json:"toolPolicy"`
	PushPrefs      map[string]bool       `json:"pushPrefs"`
	Status         PluginInstanceStatus  `json:"status"`
	Chip           *PluginChipData       `json:"chip"`
	PendingUpdate  *PluginVersionSummary `json:"pendingUpdate"`
	CreatedAt      string                `json:"createdAt"`
	UpdatedAt      string                `json:"updatedAt"`
}

// PluginInstancesResponse is returned by GET /api/plugins/instances.
type PluginInstancesResponse struct {
	Instances []PluginInstance `json:"instances"`
}

// PluginInstanceResponse is returned by create, get and update instance routes.
type PluginInstanceResponse struct {
	Instance PluginInstance `json:"instance"`
}

// PluginSecretResponse is returned by PUT and DELETE secret routes.
type PluginSecretResponse struct {
	Secret PluginSecretStatus   `json:"secret"`
	Status PluginInstanceStatus `json:"status"`
}

// PluginViewRequest supplies arguments for POST /api/plugins/instances/{id}/views/{viewId}.
type PluginViewRequest struct {
	Args map[string]any `json:"args"`
}

// PluginViewResponse returns schema-validated structuredContent for one view call
// together with inputSchemas for declared actions so the UI can render forms.
type PluginViewResponse struct {
	ViewID        string                    `json:"viewId"`
	Kind          string                    `json:"kind"`
	Data          json.RawMessage           `json:"data"`
	ActionSchemas map[string]map[string]any `json:"actionSchemas"`
	Status        PluginInstanceStatus      `json:"status"`
	FetchedAt     string                    `json:"fetchedAt"`
}

// PluginChipResponse is returned by GET and POST /api/plugins/instances/{id}/chip.
type PluginChipResponse struct {
	Chip   *PluginChipData      `json:"chip"`
	Status PluginInstanceStatus `json:"status"`
}

// PluginToolsResponse is returned by GET /api/plugins/instances/{id}/tools.
type PluginToolsResponse struct {
	Tools  []plugin.MCPTool     `json:"tools"`
	Status PluginInstanceStatus `json:"status"`
}

// PluginActionResult is returned under the "result" field of POST /api/actions
// when kind is "plugin.action".
type PluginActionResult struct {
	Content           []plugin.ToolContentBlock `json:"content"`
	StructuredContent json.RawMessage           `json:"structuredContent,omitempty"`
	IsError           bool                      `json:"isError,omitempty"`
}

func pluginNotImplemented(w http.ResponseWriter) {
	writeStatusJSON(w, http.StatusNotImplemented, PluginErrorResponse{
		Error: "plugin host endpoint is not implemented yet",
		Code:  pluginErrUnavailable,
	})
}

func (s *Server) apiPlugins(w http.ResponseWriter, _ *http.Request) {
	pluginNotImplemented(w)
}

func (s *Server) apiPluginInstall(w http.ResponseWriter, _ *http.Request) {
	pluginNotImplemented(w)
}

func (s *Server) apiPluginVersion(w http.ResponseWriter, _ *http.Request) {
	pluginNotImplemented(w)
}

func (s *Server) apiPluginApprove(w http.ResponseWriter, _ *http.Request) {
	pluginNotImplemented(w)
}

func (s *Server) apiPluginReject(w http.ResponseWriter, _ *http.Request) {
	pluginNotImplemented(w)
}

func (s *Server) apiPluginDelete(w http.ResponseWriter, _ *http.Request) {
	pluginNotImplemented(w)
}

func (s *Server) apiPluginIcon(w http.ResponseWriter, _ *http.Request) {
	pluginNotImplemented(w)
}

func (s *Server) apiPluginNamedIcon(w http.ResponseWriter, _ *http.Request) {
	pluginNotImplemented(w)
}

func (s *Server) apiPluginInstances(w http.ResponseWriter, _ *http.Request) {
	pluginNotImplemented(w)
}

func (s *Server) apiPluginInstanceCreate(w http.ResponseWriter, _ *http.Request) {
	pluginNotImplemented(w)
}

func (s *Server) apiPluginInstance(w http.ResponseWriter, _ *http.Request) {
	pluginNotImplemented(w)
}

func (s *Server) apiPluginInstanceUpdate(w http.ResponseWriter, _ *http.Request) {
	pluginNotImplemented(w)
}

func (s *Server) apiPluginInstanceDelete(w http.ResponseWriter, _ *http.Request) {
	pluginNotImplemented(w)
}

func (s *Server) apiPluginSecretPut(w http.ResponseWriter, _ *http.Request) {
	pluginNotImplemented(w)
}

func (s *Server) apiPluginSecretDelete(w http.ResponseWriter, _ *http.Request) {
	pluginNotImplemented(w)
}

func (s *Server) apiPluginChip(w http.ResponseWriter, _ *http.Request) {
	pluginNotImplemented(w)
}

func (s *Server) apiPluginChipRefresh(w http.ResponseWriter, _ *http.Request) {
	pluginNotImplemented(w)
}

func (s *Server) apiPluginView(w http.ResponseWriter, _ *http.Request) {
	pluginNotImplemented(w)
}

func (s *Server) apiPluginTools(w http.ResponseWriter, _ *http.Request) {
	pluginNotImplemented(w)
}

func (s *Server) apiPluginPage(w http.ResponseWriter, _ *http.Request) {
	pluginNotImplemented(w)
}
