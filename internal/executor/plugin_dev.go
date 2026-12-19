package executor

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"time"

	"aacpanel/internal/action"
	"aacpanel/internal/hostpaths"
	"aacpanel/internal/plugin"
)

const defaultDevPollInterval = 400 * time.Millisecond

type pluginDevRecord struct {
	InstanceID string `json:"instanceId"`
	PluginID   string `json:"pluginId"`
	Contour    string `json:"contour"`
	SourcePath string `json:"sourcePath"`
	Hash       string `json:"hash"`
	StartedAt  string `json:"startedAt"`
	ReloadedAt string `json:"reloadedAt"`
}

// PluginDevOptions configures a host-only `aacpanel-exec plugin dev` session.
type PluginDevOptions struct {
	Dir          string
	Contour      string
	Socket       string
	PollInterval time.Duration
	Out          io.Writer
	Err          io.Writer
	OnReady      func(instanceID, hash string)
	OnReload     func(instanceID, hash string)
}

func pluginDevDir() string {
	return hostpaths.PluginDev()
}

// DevInstanceID derives a valid instance id from pluginID and contour name.
// Non-ASCII contour names fall back to a short digest suffix so the id always
// satisfies action.PluginInstanceIDValid.
func DevInstanceID(pluginID, contour string) string {
	var b strings.Builder
	prevDash := false
	for _, r := range strings.ToLower(strings.TrimSpace(contour)) {
		switch {
		case (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9'):
			b.WriteRune(r)
			prevDash = false
		case !prevDash && b.Len() > 0:
			b.WriteByte('-')
			prevDash = true
		}
	}
	slug := strings.Trim(b.String(), "-")
	if slug == "" {
		sum := sha256.Sum256([]byte(strings.TrimSpace(contour)))
		slug = "dev_" + hex.EncodeToString(sum[:4])
	}
	const maxLen = 96
	prefix := pluginID + "_"
	maxSlug := maxLen - len(prefix)
	if len(slug) > maxSlug {
		slug = strings.TrimRight(slug[:maxSlug], "-")
	}
	return prefix + slug
}

func writePluginDevRecord(path string, rec pluginDevRecord) error {
	raw, err := json.Marshal(rec)
	if err != nil {
		return err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, raw, 0o600); err != nil {
		return err
	}
	if err := os.Rename(tmp, path); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	return nil
}

func stopDevInstance(socket, instanceID string) {
	if strings.TrimSpace(socket) == "" {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_, _ = action.NewClient(socket, 5*time.Second).PluginOp(ctx, action.PluginOpRequest{
		Op:         action.PluginOpInstanceStop,
		InstanceID: instanceID,
	})
}

func isDevLockHeld(lockPath string) (held bool, exists bool) {
	f, err := os.OpenFile(lockPath, os.O_RDWR, 0)
	if err != nil {
		return false, false
	}
	defer f.Close()
	err = syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB)
	if err == nil {
		_ = syscall.Flock(int(f.Fd()), syscall.LOCK_UN)
		return false, true
	}
	if errors.Is(err, syscall.EWOULDBLOCK) || errors.Is(err, syscall.EAGAIN) {
		return true, true
	}
	return false, true
}

func listActiveDevPlugins() ([]action.PluginDevInfo, error) {
	dir := pluginDevDir()
	entries, err := os.ReadDir(dir)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return []action.PluginDevInfo{}, nil
		}
		return nil, err
	}
	out := []action.PluginDevInfo{}
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".json") {
			continue
		}
		recPath := filepath.Join(dir, entry.Name())
		lockPath := strings.TrimSuffix(recPath, ".json") + ".lock"
		held, exists := isDevLockHeld(lockPath)
		if !held {
			_ = os.Remove(recPath)
			if exists {
				_ = os.Remove(lockPath)
			}
			continue
		}
		raw, err := os.ReadFile(recPath)
		if err != nil {
			continue
		}
		var rec pluginDevRecord
		if err := json.Unmarshal(raw, &rec); err != nil {
			continue
		}
		if !action.PluginInstanceIDValid(rec.InstanceID) || !action.PluginIDValid(rec.PluginID) {
			continue
		}
		insp, err := inspectPluginDir(rec.SourcePath)
		if err != nil {
			continue
		}
		m, err := plugin.ParseManifest(insp.Manifest)
		if err != nil || m.ID != rec.PluginID {
			continue
		}
		out = append(out, action.PluginDevInfo{
			InstanceID: rec.InstanceID,
			PluginID:   rec.PluginID,
			Contour:    rec.Contour,
			SourcePath: insp.SourcePath,
			Hash:       insp.Hash,
			Manifest:   insp.Manifest,
			Icons:      insp.Icons,
			StartedAt:  rec.StartedAt,
			ReloadedAt: rec.ReloadedAt,
		})
	}
	slices.SortFunc(out, func(a, b action.PluginDevInfo) int {
		return strings.Compare(a.InstanceID, b.InstanceID)
	})
	return out, nil
}

func lookupActiveDevPlugin(instanceID string) (pluginDevRecord, bool) {
	if !action.PluginInstanceIDValid(instanceID) {
		return pluginDevRecord{}, false
	}
	dir := pluginDevDir()
	recPath := filepath.Join(dir, instanceID+".json")
	lockPath := filepath.Join(dir, instanceID+".lock")
	held, exists := isDevLockHeld(lockPath)
	if !held {
		_ = os.Remove(recPath)
		if exists {
			_ = os.Remove(lockPath)
		}
		return pluginDevRecord{}, false
	}
	raw, err := os.ReadFile(recPath)
	if err != nil {
		return pluginDevRecord{}, false
	}
	var rec pluginDevRecord
	if err := json.Unmarshal(raw, &rec); err != nil {
		return pluginDevRecord{}, false
	}
	if rec.InstanceID != instanceID || !action.PluginIDValid(rec.PluginID) || rec.SourcePath == "" {
		return pluginDevRecord{}, false
	}
	return rec, true
}

// RunPluginDev exposes a local plugin directory to the live panel without approval
// for as long as ctx remains active, restarting the plugin process on file changes.
// Registration lives only in the host state directory behind an exclusive flock,
// so no panel API request can enable dev mode.
func RunPluginDev(ctx context.Context, opts PluginDevOptions) error {
	if strings.TrimSpace(opts.Contour) == "" {
		return errors.New("contour name is required")
	}
	if strings.TrimSpace(opts.Dir) == "" {
		return errors.New("plugin directory is required")
	}
	out := opts.Out
	if out == nil {
		out = io.Discard
	}
	errOut := opts.Err
	if errOut == nil {
		errOut = io.Discard
	}
	interval := opts.PollInterval
	if interval <= 0 {
		interval = defaultDevPollInterval
	}

	insp, err := inspectPluginDir(opts.Dir)
	if err != nil {
		return err
	}
	m, err := plugin.ParseManifest(insp.Manifest)
	if err != nil {
		return err
	}
	instanceID := DevInstanceID(m.ID, opts.Contour)

	dir := pluginDevDir()
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return fmt.Errorf("plugin dev directory: %w", err)
	}
	lockPath := filepath.Join(dir, instanceID+".lock")
	lockFile, err := os.OpenFile(lockPath, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return fmt.Errorf("plugin dev lock: %w", err)
	}
	if err := syscall.Flock(int(lockFile.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		_ = lockFile.Close()
		if errors.Is(err, syscall.EWOULDBLOCK) || errors.Is(err, syscall.EAGAIN) {
			return fmt.Errorf("dev plugin %s is already running", instanceID)
		}
		return fmt.Errorf("plugin dev lock: %w", err)
	}

	now := time.Now().UTC().Format(time.RFC3339)
	recPath := filepath.Join(dir, instanceID+".json")
	rec := pluginDevRecord{
		InstanceID: instanceID,
		PluginID:   m.ID,
		Contour:    strings.TrimSpace(opts.Contour),
		SourcePath: insp.SourcePath,
		Hash:       insp.Hash,
		StartedAt:  now,
		ReloadedAt: now,
	}
	if err := writePluginDevRecord(recPath, rec); err != nil {
		_ = syscall.Flock(int(lockFile.Fd()), syscall.LOCK_UN)
		_ = lockFile.Close()
		return fmt.Errorf("write plugin dev record: %w", err)
	}
	defer func() {
		_ = os.Remove(recPath)
		_ = syscall.Flock(int(lockFile.Fd()), syscall.LOCK_UN)
		_ = lockFile.Close()
		_ = os.Remove(lockPath)
		stopDevInstance(opts.Socket, instanceID)
	}()

	fmt.Fprintf(out, "dev plugin %s (%s) active on contour %s from %s (hash %s)\n", m.ID, instanceID, rec.Contour, rec.SourcePath, rec.Hash[:12])
	if opts.OnReady != nil {
		opts.OnReady(instanceID, rec.Hash)
	}

	lastHash := rec.Hash
	lastBadHash := ""
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return nil
		case <-ticker.C:
			nextHash, err := plugin.HashDir(rec.SourcePath)
			if err != nil {
				if err.Error() != lastBadHash {
					lastBadHash = err.Error()
					fmt.Fprintf(errOut, "plugin dev %s: hash error: %v\n", instanceID, err)
				}
				continue
			}
			if nextHash == lastHash {
				continue
			}
			nextInsp, err := inspectPluginDir(rec.SourcePath)
			if err != nil {
				if nextHash != lastBadHash {
					lastBadHash = nextHash
					fmt.Fprintf(errOut, "plugin dev %s: reload skipped: %v\n", instanceID, err)
				}
				continue
			}
			nextM, err := plugin.ParseManifest(nextInsp.Manifest)
			if err != nil {
				if nextHash != lastBadHash {
					lastBadHash = nextHash
					fmt.Fprintf(errOut, "plugin dev %s: invalid manifest: %v\n", instanceID, err)
				}
				continue
			}
			if nextM.ID != rec.PluginID {
				if nextHash != lastBadHash {
					lastBadHash = nextHash
					fmt.Fprintf(errOut, "plugin dev %s: plugin id changed from %q to %q, reload skipped\n", instanceID, rec.PluginID, nextM.ID)
				}
				continue
			}
			lastBadHash = ""
			lastHash = nextInsp.Hash
			rec.Hash = nextInsp.Hash
			rec.ReloadedAt = time.Now().UTC().Format(time.RFC3339)
			if err := writePluginDevRecord(recPath, rec); err != nil {
				fmt.Fprintf(errOut, "plugin dev %s: update record: %v\n", instanceID, err)
				continue
			}
			stopDevInstance(opts.Socket, instanceID)
			fmt.Fprintf(out, "reloaded %s (%s): hash %s\n", rec.PluginID, instanceID, rec.Hash[:12])
			if opts.OnReload != nil {
				opts.OnReload(instanceID, rec.Hash)
			}
		}
	}
}
