package executor

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"unicode/utf8"

	"aacpanel/internal/action"
	"aacpanel/internal/hostpaths"
	"aacpanel/internal/plugin"
)

const (
	pluginIconMaxBytes = 64 << 10
	pluginDirMode      = 0o700
	pluginRODirMode    = 0o555
	pluginROFileMode   = 0o444
	pluginROExecMode   = 0o555
)

func pluginsRootDir() string {
	return hostpaths.Plugins()
}

func pluginCopyDir(pluginID, hash string) string {
	return filepath.Join(pluginsRootDir(), pluginID, hash)
}

func pluginStateDir(instanceID string) string {
	return filepath.Join(hostpaths.PluginState(), instanceID)
}

func pluginContextDir(instanceID string) string {
	return filepath.Join(hostpaths.PluginContext(), instanceID)
}

func pluginSecretsDir(instanceID string) string {
	return filepath.Join(SecretsDir(), "plugins", instanceID)
}

func inspectPluginDir(sourcePath string) (*action.PluginOpResponse, error) {
	resolved, err := canonicalPluginDir(sourcePath)
	if err != nil {
		return nil, &action.PluginError{Code: action.PluginCodeInvalidManifest, Message: err.Error()}
	}
	m, err := plugin.LoadManifest(resolved)
	if err != nil {
		code := action.PluginCodeInvalidManifest
		if errors.Is(err, plugin.ErrUnsupportedAPIVersion) {
			code = action.PluginCodeNeedsUpdate
		}
		return nil, &action.PluginError{Code: code, Message: err.Error()}
	}
	hash, err := plugin.HashDir(resolved)
	if err != nil {
		return nil, &action.PluginError{Code: action.PluginCodeInvalidManifest, Message: err.Error()}
	}
	manifestRaw, err := os.ReadFile(filepath.Join(resolved, plugin.ManifestFile))
	if err != nil {
		return nil, &action.PluginError{Code: action.PluginCodeInvalidManifest, Message: err.Error()}
	}
	icons := map[string]string{}
	if m.Icon != "" {
		svg, err := readBoundedIcon(resolved, m.Icon)
		if err != nil {
			return nil, &action.PluginError{Code: action.PluginCodeInvalidManifest, Message: err.Error()}
		}
		icons[""] = svg
	}
	keys := make([]string, 0, len(m.Icons))
	for k := range m.Icons {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	for _, k := range keys {
		svg, err := readBoundedIcon(resolved, m.Icons[k])
		if err != nil {
			return nil, &action.PluginError{Code: action.PluginCodeInvalidManifest, Message: err.Error()}
		}
		icons[k] = svg
	}
	return &action.PluginOpResponse{
		SourcePath: resolved,
		Hash:       hash,
		Manifest:   manifestRaw,
		Icons:      icons,
	}, nil
}

func canonicalPluginDir(dir string) (string, error) {
	if dir == "" {
		return "", errors.New("plugin directory path is empty")
	}
	abs, err := filepath.Abs(dir)
	if err != nil {
		return "", err
	}
	resolved, err := filepath.EvalSymlinks(abs)
	if err != nil {
		return "", err
	}
	info, err := os.Stat(resolved)
	if err != nil {
		return "", err
	}
	if !info.IsDir() {
		return "", fmt.Errorf("plugin path %q is not a directory", dir)
	}
	return resolved, nil
}

func readBoundedIcon(root, relSlash string) (string, error) {
	joined := filepath.Join(root, filepath.FromSlash(relSlash))
	resolved, err := filepath.EvalSymlinks(joined)
	if err != nil {
		return "", fmt.Errorf("icon %q: %w", relSlash, err)
	}
	rel, err := filepath.Rel(root, resolved)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return "", fmt.Errorf("icon %q escapes the plugin directory", relSlash)
	}
	f, err := os.Open(resolved)
	if err != nil {
		return "", fmt.Errorf("icon %q: %w", relSlash, err)
	}
	defer f.Close()
	raw, err := io.ReadAll(io.LimitReader(f, pluginIconMaxBytes+1))
	if err != nil {
		return "", fmt.Errorf("icon %q: %w", relSlash, err)
	}
	if len(raw) > pluginIconMaxBytes {
		return "", fmt.Errorf("icon %q exceeds %d bytes", relSlash, pluginIconMaxBytes)
	}
	if !utf8.Valid(raw) {
		return "", fmt.Errorf("icon %q is not valid UTF-8", relSlash)
	}
	return string(raw), nil
}

// approvePluginCopy copies sourcePath into <Plugins()>/<pluginID>/<expectedHash>,
// verifies the copied directory hash against expectedHash, and freezes the copy
// read-only so later edits to sourcePath never reach running plugin instances.
func approvePluginCopy(pluginID, sourcePath, expectedHash string) (string, error) {
	resolved, err := canonicalPluginDir(sourcePath)
	if err != nil {
		return "", &action.PluginError{Code: action.PluginCodeStartFailed, Message: err.Error()}
	}
	m, err := plugin.LoadManifest(resolved)
	if err != nil {
		code := action.PluginCodeInvalidManifest
		if errors.Is(err, plugin.ErrUnsupportedAPIVersion) {
			code = action.PluginCodeNeedsUpdate
		}
		return "", &action.PluginError{Code: code, Message: err.Error()}
	}
	if m.ID != pluginID {
		return "", &action.PluginError{
			Code:    action.PluginCodeHashMismatch,
			Message: fmt.Sprintf("plugin manifest id %q does not match requested %q", m.ID, pluginID),
		}
	}

	parent := filepath.Join(pluginsRootDir(), pluginID)
	if err := os.MkdirAll(parent, pluginDirMode); err != nil {
		return "", err
	}
	dest := filepath.Join(parent, expectedHash)
	if info, err := os.Stat(dest); err == nil && info.IsDir() {
		got, hErr := plugin.HashDir(dest)
		if hErr == nil && got == expectedHash {
			return dest, nil
		}
		return "", &action.PluginError{
			Code:    action.PluginCodeHashMismatch,
			Message: "existing approved copy does not match expected hash",
		}
	}

	var nonce [6]byte
	_, _ = rand.Read(nonce[:])
	tmp := filepath.Join(parent, ".tmp-"+expectedHash[:12]+"-"+hex.EncodeToString(nonce[:]))
	if err := os.Mkdir(tmp, pluginDirMode); err != nil {
		return "", err
	}
	cleanupTmp := true
	defer func() {
		if cleanupTmp {
			_ = removeReadOnlyTree(tmp)
		}
	}()

	if err := copyPluginTree(resolved, tmp); err != nil {
		return "", err
	}
	gotHash, err := plugin.HashDir(tmp)
	if err != nil {
		return "", err
	}
	if gotHash != expectedHash {
		return "", &action.PluginError{
			Code:    action.PluginCodeHashMismatch,
			Message: fmt.Sprintf("source directory changed since inspection (expected %s, got %s)", expectedHash[:12], gotHash[:12]),
		}
	}
	if err := freezeReadOnlyTree(tmp); err != nil {
		return "", err
	}
	if err := os.Rename(tmp, dest); err != nil {
		// Another concurrent approval may have published the identical copy first.
		if got, hErr := plugin.HashDir(dest); hErr == nil && got == expectedHash {
			return dest, nil
		}
		return "", err
	}
	cleanupTmp = false
	return dest, nil
}

func copyPluginTree(src, dst string) error {
	return filepath.WalkDir(src, func(path string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if path == src {
			return nil
		}
		if d.Name() == ".git" {
			if d.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		rel, err := filepath.Rel(src, path)
		if err != nil {
			return err
		}
		target := filepath.Join(dst, rel)
		typ := d.Type()
		switch {
		case d.IsDir():
			return os.MkdirAll(target, pluginDirMode)
		case typ&os.ModeSymlink != 0:
			linkTarget, err := os.Readlink(path)
			if err != nil {
				return err
			}
			resolvedTarget := linkTarget
			if !filepath.IsAbs(linkTarget) {
				resolvedTarget = filepath.Join(filepath.Dir(path), linkTarget)
			}
			clean := filepath.Clean(resolvedTarget)
			checkRel, err := filepath.Rel(src, clean)
			if err != nil || checkRel == ".." || strings.HasPrefix(checkRel, ".."+string(filepath.Separator)) {
				return fmt.Errorf("symlink %q escapes the plugin directory", rel)
			}
			if filepath.IsAbs(linkTarget) {
				relLink, err := filepath.Rel(filepath.Dir(path), clean)
				if err != nil {
					return err
				}
				linkTarget = relLink
			}
			return os.Symlink(linkTarget, target)
		case typ.IsRegular():
			info, err := d.Info()
			if err != nil {
				return err
			}
			mode := os.FileMode(0o644)
			if info.Mode()&0o111 != 0 {
				mode = 0o755
			}
			return copyRegularFile(path, target, mode)
		default:
			return fmt.Errorf("unsupported file type at %q", rel)
		}
	})
}

func copyRegularFile(src, dst string, mode os.FileMode) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.OpenFile(dst, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, mode)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		_ = out.Close()
		return err
	}
	return out.Close()
}

func freezeReadOnlyTree(root string) error {
	var dirs []string
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		typ := d.Type()
		if typ&os.ModeSymlink != 0 {
			return nil
		}
		if d.IsDir() {
			dirs = append(dirs, path)
			return nil
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		mode := os.FileMode(pluginROFileMode)
		if info.Mode()&0o111 != 0 {
			mode = pluginROExecMode
		}
		return os.Chmod(path, mode)
	})
	if err != nil {
		return err
	}
	// Make directories read-only bottom-up so child chmod calls succeed first.
	for i := len(dirs) - 1; i >= 0; i-- {
		if err := os.Chmod(dirs[i], pluginRODirMode); err != nil {
			return err
		}
	}
	return nil
}

func removeReadOnlyTree(root string) error {
	if _, err := os.Lstat(root); errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	_ = filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.Type()&os.ModeSymlink != 0 {
			return nil
		}
		if d.IsDir() {
			_ = os.Chmod(path, 0o700)
		} else {
			_ = os.Chmod(path, 0o600)
		}
		return nil
	})
	return os.RemoveAll(root)
}

func removePluginCopies(pluginID string) error {
	return removeReadOnlyTree(filepath.Join(pluginsRootDir(), pluginID))
}

func ensurePluginInstanceDirs(instanceID string) (stateDir, secretsDir, contextDir string, err error) {
	if _, err := secretsHome(); err != nil {
		return "", "", "", err
	}
	stateDir = pluginStateDir(instanceID)
	secretsDir = pluginSecretsDir(instanceID)
	contextDir = pluginContextDir(instanceID)
	for _, dir := range []string{stateDir, filepath.Join(stateDir, "tmp"), secretsDir, contextDir} {
		if err := os.MkdirAll(dir, pluginDirMode); err != nil {
			return "", "", "", err
		}
		if err := os.Chmod(dir, pluginDirMode); err != nil {
			return "", "", "", err
		}
	}
	return stateDir, secretsDir, contextDir, nil
}

func pluginSecretsList(instanceID string) ([]action.PluginSecretMeta, error) {
	dir := pluginSecretsDir(instanceID)
	out := []action.PluginSecretMeta{}
	entries, err := os.ReadDir(dir)
	if errors.Is(err, fs.ErrNotExist) {
		return out, nil
	}
	if err != nil {
		return nil, fmt.Errorf("reading plugin secrets directory: %w", err)
	}
	for _, entry := range entries {
		if !action.PluginIDValid(entry.Name()) || !entry.Type().IsRegular() {
			continue
		}
		info, err := entry.Info()
		if err != nil || info.Size() == 0 {
			continue
		}
		out = append(out, action.PluginSecretMeta{
			ID:    entry.Name(),
			Bytes: info.Size(),
			At:    info.ModTime().UTC().Format("2006-01-02T15:04:05.000Z07:00"),
		})
	}
	slices.SortFunc(out, func(a, b action.PluginSecretMeta) int { return strings.Compare(a.ID, b.ID) })
	return out, nil
}

func pluginSecretPut(instanceID, secretID, value string) ([]action.PluginSecretMeta, error) {
	if !action.PluginInstanceIDValid(instanceID) || !action.PluginIDValid(secretID) {
		return nil, errors.New("invalid plugin instance or secret id")
	}
	if _, err := secretsHome(); err != nil {
		return nil, err
	}
	dir := pluginSecretsDir(instanceID)
	if err := os.MkdirAll(dir, secretsDirMode); err != nil {
		return nil, fmt.Errorf("plugin secrets directory was not created: %w", err)
	}
	if err := os.Chmod(dir, secretsDirMode); err != nil {
		return nil, fmt.Errorf("plugin secrets directory permissions: %w", err)
	}
	if _, err := writeSecretIn(dir, secretID, value); err != nil {
		return nil, err
	}
	return pluginSecretsList(instanceID)
}

func pluginSecretDrop(instanceID, secretID string) ([]action.PluginSecretMeta, error) {
	if !action.PluginInstanceIDValid(instanceID) || !action.PluginIDValid(secretID) {
		return nil, errors.New("invalid plugin instance or secret id")
	}
	path := filepath.Join(pluginSecretsDir(instanceID), secretID)
	info, err := os.Lstat(path)
	if err == nil && info.Mode().IsRegular() {
		if err := os.Remove(path); err != nil {
			return nil, fmt.Errorf("plugin secret was not removed: %w", err)
		}
	} else if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return nil, err
	}
	return pluginSecretsList(instanceID)
}

// pluginSecretValues reads secret contents solely to scrub accidental echoes
// from plugin stderr and error strings. Callers must never return or log them.
func pluginSecretValues(instanceID string) []string {
	dir := pluginSecretsDir(instanceID)
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil
	}
	var vals []string
	for _, entry := range entries {
		if !action.PluginIDValid(entry.Name()) || !entry.Type().IsRegular() {
			continue
		}
		raw, err := os.ReadFile(filepath.Join(dir, entry.Name()))
		if err != nil {
			continue
		}
		v := strings.TrimSpace(string(raw))
		if len(v) >= 4 {
			vals = append(vals, v)
		}
	}
	slices.SortFunc(vals, func(a, b string) int { return len(b) - len(a) })
	return vals
}

func pluginSecretsFingerprint(instanceID string) string {
	dir := pluginSecretsDir(instanceID)
	entries, err := os.ReadDir(dir)
	if err != nil {
		return ""
	}
	var names []string
	for _, entry := range entries {
		if action.PluginIDValid(entry.Name()) && entry.Type().IsRegular() {
			names = append(names, entry.Name())
		}
	}
	slices.Sort(names)
	h := sha256.New()
	for _, name := range names {
		raw, err := os.ReadFile(filepath.Join(dir, name))
		if err != nil {
			continue
		}
		_, _ = io.WriteString(h, name+"\x00")
		sum := sha256.Sum256(raw)
		h.Write(sum[:])
	}
	return hex.EncodeToString(h.Sum(nil))
}

func scrubSecrets(text string, secrets []string) string {
	if text == "" || len(secrets) == 0 {
		return text
	}
	for _, s := range secrets {
		if s != "" {
			text = strings.ReplaceAll(text, s, "[redacted]")
		}
	}
	return text
}

func pluginInstanceCleanup(instanceID string) error {
	var errs []error
	for _, dir := range []string{pluginStateDir(instanceID), pluginContextDir(instanceID), pluginSecretsDir(instanceID)} {
		if err := os.RemoveAll(dir); err != nil {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}
