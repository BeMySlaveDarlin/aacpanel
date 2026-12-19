package action

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
)

// AskPlugin asks the executor to manage plugins or call read-only plugin MCP
// operations without writing an entry to the action journal.
const AskPlugin = "plugin"

// Supported plugin operations dispatched through AskPlugin.
const (
	PluginOpInspect        = "inspect"
	PluginOpApprove        = "approve"
	PluginOpUninstall      = "uninstall"
	PluginOpSecretsList    = "secrets_list"
	PluginOpSecretPut      = "secret_put"
	PluginOpSecretDrop     = "secret_drop"
	PluginOpInstanceStop   = "instance_stop"
	PluginOpInstanceRemove = "instance_remove"
	PluginOpView           = "view"
	PluginOpResource       = "resource"
	PluginOpTools          = "tools"
	PluginOpDevList        = "dev_list"
)

// Structured plugin error codes carried across the executor socket.
const (
	PluginCodeUnavailable     = "unavailable"
	PluginCodeInvalidManifest = "invalid_manifest"
	PluginCodeNeedsSecret     = "needs_secret"
	PluginCodeNeedsUpdate     = "needs_update"
	PluginCodeStartFailed     = "start_failed"
	PluginCodeCrashed         = "crashed"
	PluginCodeTimeout         = "timeout"
	PluginCodeReconcileFailed = "reconcile_failed"
	PluginCodeToolError       = "tool_error"
	PluginCodeHashMismatch    = "hash_mismatch"
)

var (
	pluginIDPattern       = regexp.MustCompile(`^[a-z][a-z0-9_-]{0,63}$`)
	pluginInstancePattern = regexp.MustCompile(`^[a-z][a-z0-9_-]{0,95}$`)
	pluginHashPattern     = regexp.MustCompile(`^[a-f0-9]{64}$`)
	pluginToolPattern     = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_.-]{0,63}$`)
	pluginURIPattern      = regexp.MustCompile(`^ui://[a-z0-9][a-z0-9._-]*(/[A-Za-z0-9._-]+)+$`)
	validPluginOps        = []string{
		PluginOpInspect, PluginOpApprove, PluginOpUninstall,
		PluginOpSecretsList, PluginOpSecretPut, PluginOpSecretDrop,
		PluginOpInstanceStop, PluginOpInstanceRemove,
		PluginOpView, PluginOpResource, PluginOpTools, PluginOpDevList,
	}
)

// PluginIDValid reports whether s is a valid plugin or secret identifier.
func PluginIDValid(s string) bool { return pluginIDPattern.MatchString(s) }

// PluginInstanceIDValid reports whether s is a valid contour plugin instance id.
func PluginInstanceIDValid(s string) bool { return pluginInstancePattern.MatchString(s) }

// PluginHashValid reports whether s is a lowercase SHA-256 hex digest.
func PluginHashValid(s string) bool { return pluginHashPattern.MatchString(s) }

// PluginError preserves a machine-readable plugin failure code across the
// executor socket without forcing callers to parse error prose.
type PluginError struct {
	Code           string   `json:"code"`
	Message        string   `json:"message"`
	MissingSecrets []string `json:"missingSecrets,omitempty"`
}

func (e *PluginError) Error() string {
	if e == nil {
		return ""
	}
	return e.Message
}

// PluginContext is the contour context delivered to a plugin process in
// AACP_PLUGIN_CONTEXT_FILE.
type PluginContext struct {
	ContourID   int                 `json:"contourId"`
	ContourName string              `json:"contourName"`
	Projects    []PluginProjectInfo `json:"projects"`
	Sessions    []PluginSessionInfo `json:"sessions"`
}

// PluginProjectInfo describes one mapped project of the instance's contour.
type PluginProjectInfo struct {
	ID      int               `json:"id"`
	Name    string            `json:"name"`
	Path    string            `json:"path"`
	Remotes map[string]string `json:"remotes,omitempty"`
}

// PluginSessionInfo describes one live session running in the instance's contour.
type PluginSessionInfo struct {
	Name   string `json:"name"`
	CWD    string `json:"cwd"`
	Branch string `json:"branch,omitempty"`
	Agent  string `json:"agent,omitempty"`
}

// PluginSecretMeta describes one plugin secret stored on the host without its value.
type PluginSecretMeta struct {
	ID    string `json:"id"`
	Bytes int64  `json:"bytes"`
	At    string `json:"at"`
}

// PluginOpRequest carries parameters for one AskPlugin executor request.
type PluginOpRequest struct {
	Op                  string          `json:"op"`
	PluginID            string          `json:"pluginId,omitempty"`
	InstanceID          string          `json:"instanceId,omitempty"`
	Hash                string          `json:"hash,omitempty"`
	SourcePath          string          `json:"sourcePath,omitempty"`
	SecretID            string          `json:"secretId,omitempty"`
	SecretValue         string          `json:"secretValue,omitempty"`
	Tool                string          `json:"tool,omitempty"`
	Args                map[string]any  `json:"args,omitempty"`
	URI                 string          `json:"uri,omitempty"`
	Settings            json.RawMessage `json:"settings,omitempty"`
	Context             *PluginContext  `json:"context,omitempty"`
	AllowMissingSecrets bool            `json:"allowMissingSecrets,omitempty"`
}

// PluginDevInfo describes one live host-only plugin dev session.
type PluginDevInfo struct {
	InstanceID string            `json:"instanceId"`
	PluginID   string            `json:"pluginId"`
	Contour    string            `json:"contour"`
	SourcePath string            `json:"sourcePath"`
	Hash       string            `json:"hash"`
	Manifest   json.RawMessage   `json:"manifest"`
	Icons      map[string]string `json:"icons,omitempty"`
	StartedAt  string            `json:"startedAt"`
	ReloadedAt string            `json:"reloadedAt"`
}

// PluginOpResponse holds the typed result of an AskPlugin request.
type PluginOpResponse struct {
	SourcePath string             `json:"sourcePath,omitempty"`
	Hash       string             `json:"hash,omitempty"`
	Manifest   json.RawMessage    `json:"manifest,omitempty"`
	Icons      map[string]string  `json:"icons,omitempty"`
	Secrets    []PluginSecretMeta `json:"secrets,omitempty"`
	ToolResult json.RawMessage    `json:"toolResult,omitempty"`
	Resource   json.RawMessage    `json:"resource,omitempty"`
	Tools      json.RawMessage    `json:"tools,omitempty"`
	DevPlugins []PluginDevInfo    `json:"devPlugins,omitempty"`
	Error      *PluginError       `json:"error,omitempty"`
}

// PluginActionRequest describes one plugin.action execution routed through the
// panel confirmation gate and action journal.
type PluginActionRequest struct {
	PluginID string          `json:"pluginId"`
	Hash     string          `json:"hash"`
	Tool     string          `json:"tool"`
	Args     map[string]any  `json:"args,omitempty"`
	Settings json.RawMessage `json:"settings,omitempty"`
	Context  *PluginContext  `json:"context,omitempty"`
}

// PluginActionResult holds the MCP tools/call result returned for plugin.action.
type PluginActionResult struct {
	Content           json.RawMessage `json:"content"`
	StructuredContent json.RawMessage `json:"structuredContent,omitempty"`
	IsError           bool            `json:"isError,omitempty"`
}

// PluginAsker handles non-journaled plugin host queries and setup operations.
type PluginAsker interface {
	PluginOp(ctx context.Context, req PluginOpRequest) (*PluginOpResponse, error)
}

// PluginRunner executes a confirmed plugin.action and returns both a safe
// journal detail string and the structured MCP tool result.
type PluginRunner interface {
	RunPluginAction(ctx context.Context, req Request) (detail string, res *PluginActionResult, err error)
}

func validatePluginOp(r Request) error {
	if r.PluginOp == nil {
		return badRequest("question %q needs pluginOp parameters", r.Ask)
	}
	if r.Target != "" {
		return badRequest("question %q has no target", r.Ask)
	}
	op := r.PluginOp
	if !slices.Contains(validPluginOps, op.Op) {
		return badRequest("unknown plugin operation %q", op.Op)
	}
	if len(op.Settings) > 0 {
		var obj map[string]any
		if err := json.Unmarshal(op.Settings, &obj); err != nil || obj == nil {
			return badRequest("plugin settings must be a JSON object")
		}
	}
	switch op.Op {
	case PluginOpInspect:
		return validatePluginSourcePath(op.SourcePath)
	case PluginOpApprove:
		if !PluginIDValid(op.PluginID) {
			return badRequest("invalid plugin id")
		}
		if !PluginHashValid(op.Hash) {
			return badRequest("invalid plugin hash")
		}
		return validatePluginSourcePath(op.SourcePath)
	case PluginOpUninstall:
		if !PluginIDValid(op.PluginID) {
			return badRequest("invalid plugin id")
		}
		return nil
	case PluginOpSecretsList, PluginOpInstanceStop, PluginOpInstanceRemove:
		if !PluginInstanceIDValid(op.InstanceID) {
			return badRequest("invalid plugin instance id")
		}
		return nil
	case PluginOpSecretPut:
		if !PluginInstanceIDValid(op.InstanceID) || !PluginIDValid(op.SecretID) {
			return badRequest("invalid plugin instance or secret id")
		}
		if strings.TrimSpace(op.SecretValue) == "" {
			return badRequest("the secret value is empty")
		}
		if len(op.SecretValue) > SecretTextMax {
			return badRequest("the secret value exceeds %d bytes", SecretTextMax)
		}
		if strings.IndexByte(op.SecretValue, 0) >= 0 {
			return badRequest("the secret value must not contain NUL bytes")
		}
		return nil
	case PluginOpSecretDrop:
		if !PluginInstanceIDValid(op.InstanceID) || !PluginIDValid(op.SecretID) {
			return badRequest("invalid plugin instance or secret id")
		}
		return nil
	case PluginOpView:
		if !PluginInstanceIDValid(op.InstanceID) || !PluginIDValid(op.PluginID) || !PluginHashValid(op.Hash) {
			return badRequest("plugin view needs valid instance id, plugin id and hash")
		}
		if !pluginToolPattern.MatchString(op.Tool) {
			return badRequest("invalid plugin tool name %q", op.Tool)
		}
		return nil
	case PluginOpResource:
		if !PluginInstanceIDValid(op.InstanceID) || !PluginIDValid(op.PluginID) || !PluginHashValid(op.Hash) {
			return badRequest("plugin resource needs valid instance id, plugin id and hash")
		}
		if !pluginURIPattern.MatchString(op.URI) {
			return badRequest("invalid plugin resource URI %q", op.URI)
		}
		return nil
	case PluginOpTools:
		if !PluginInstanceIDValid(op.InstanceID) || !PluginIDValid(op.PluginID) || !PluginHashValid(op.Hash) {
			return badRequest("plugin tools needs valid instance id, plugin id and hash")
		}
		return nil
	case PluginOpDevList:
		return nil
	default:
		return badRequest("unsupported plugin operation %q", op.Op)
	}
}

func validatePluginAction(r Request) error {
	if !PluginInstanceIDValid(r.Target) {
		return badRequest("invalid plugin instance id %q", r.Target)
	}
	if r.Plugin == nil {
		return badRequest("action %s requires plugin parameters", r.Kind)
	}
	if !PluginIDValid(r.Plugin.PluginID) || !PluginHashValid(r.Plugin.Hash) {
		return badRequest("action %s requires valid plugin id and hash", r.Kind)
	}
	if !pluginToolPattern.MatchString(r.Plugin.Tool) {
		return badRequest("invalid plugin tool name %q", r.Plugin.Tool)
	}
	if len(r.Plugin.Settings) > 0 {
		var obj map[string]any
		if err := json.Unmarshal(r.Plugin.Settings, &obj); err != nil || obj == nil {
			return badRequest("plugin settings must be a JSON object")
		}
	}
	return nil
}

func validatePluginSourcePath(p string) error {
	if p == "" || !filepath.IsAbs(p) || filepath.Clean(p) != p || len(p) > pathMax {
		return badRequest("plugin source path must be a clean absolute path")
	}
	return safePath(p)
}

func pluginErrorCode(err error) string {
	var pe *PluginError
	if errors.As(err, &pe) && pe != nil {
		return pe.Code
	}
	return ""
}

func pluginErrorMissingSecrets(err error) []string {
	var pe *PluginError
	if errors.As(err, &pe) && pe != nil && len(pe.MissingSecrets) > 0 {
		return slices.Clone(pe.MissingSecrets)
	}
	return nil
}

func (e *PluginError) formatErr() error {
	if e == nil {
		return nil
	}
	return fmt.Errorf("%s", e.Message)
}
