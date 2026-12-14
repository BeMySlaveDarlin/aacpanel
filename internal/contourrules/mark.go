package contourrules

import (
	"crypto/sha256"
	"encoding/hex"
	"os"
	"path/filepath"
	"strings"
)

// CodexMCPPath returns the path of the short-lived marker recording which
// contour rules hash an MCP server handshake delivered to a Codex thread's
// working directory.
func CodexMCPPath(stateDir, codexHome, cwd string) string {
	if stateDir == "" || (codexHome == "" && cwd == "") {
		return ""
	}
	h := sha256.New()
	_, _ = h.Write([]byte(filepath.Clean(codexHome)))
	_, _ = h.Write([]byte{0})
	_, _ = h.Write([]byte(filepath.Clean(cwd)))
	sum := h.Sum(nil)
	return filepath.Join(stateDir, "contour-rules-mcp-"+hex.EncodeToString(sum[:8])+".state")
}

// RecordCodexMCPDelivery stores the rule set hash delivered during a Codex MCP
// initialize handshake so the thread's first prompt does not repeat the block.
func RecordCodexMCPDelivery(stateDir, codexHome, cwd, hash string) error {
	path := CodexMCPPath(stateDir, codexHome, cwd)
	if path == "" {
		return nil
	}
	if hash == "" {
		if err := os.Remove(path); err != nil && !os.IsNotExist(err) {
			return err
		}
		return nil
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, []byte(strings.TrimSpace(hash)), 0o666); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}
