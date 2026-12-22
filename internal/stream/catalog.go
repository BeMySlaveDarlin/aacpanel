package stream

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"path/filepath"
	"strings"
	"time"
)

// Catalog is the menu of models claude gave an account at the handshake of
// its last session on the stream: what /model and --model take, the model
// each stands for now, and how claude names and describes it. The panel asks
// no one else which models an account has — claude alone talks to Anthropic,
// and an account may reach it through an address of its own.
type Catalog struct {
	At     int64          `json:"at"`
	Models []CatalogModel `json:"models"`
}

// CatalogModel is a line of the menu. Value is what claude takes — an alias
// or a version — and ID the model it resolves to now.
type CatalogModel struct {
	Value       string `json:"value"`
	ID          string `json:"id"`
	Name        string `json:"name,omitempty"`
	Description string `json:"description,omitempty"`
}

// CatalogPath keeps the menu of the account of a config directory. The file
// is named by a hash of the directory with its links resolved: a home reached
// by two paths is one account, and the name says nothing of where it lies.
// The collector names it the same way (agent/models.py, path_of).
func CatalogPath(configDir string) string {
	dir := filepath.Clean(configDir)
	if real, err := filepath.EvalSymlinks(dir); err == nil {
		dir = real
	}
	sum := sha256.Sum256([]byte(dir))
	return filepath.Join(keptDir(), "catalogs", hex.EncodeToString(sum[:16])+".json")
}

// keepCatalog writes the menu a handshake gave in place of the account's
// last one: the menu is the account's list as it stands, so a model it no
// longer offers leaves with the next handshake. A handshake that named no
// models says nothing of the menu, and a session whose account is not known
// keeps nothing.
func keepCatalog(configDir string, init json.RawMessage, now time.Time) error {
	if configDir == "" {
		return nil
	}
	var body struct {
		Models []struct {
			Value       string `json:"value"`
			Resolved    string `json:"resolvedModel"`
			Name        string `json:"displayName"`
			Description string `json:"description"`
		} `json:"models"`
	}
	if len(init) == 0 || json.Unmarshal(init, &body) != nil {
		return nil
	}
	menu := Catalog{At: now.Unix()}
	for _, m := range body.Models {
		if m.Value == "" {
			continue
		}
		id := m.Resolved
		if id == "" {
			id = m.Value
		}
		menu.Models = append(menu.Models, CatalogModel{Value: m.Value, ID: id, Name: m.Name, Description: m.Description})
	}
	if len(menu.Models) == 0 {
		return nil
	}
	out, err := json.Marshal(menu)
	if err != nil {
		return err
	}
	// Two sessions of one account starting at once each write a file of
	// their own and rename it over the menu: the last one stands, whole.
	return writePrivateAtomic(CatalogPath(configDir), out)
}

// configDirOf is the config directory claude runs on in an environment: the
// one CLAUDE_CONFIG_DIR names, or the default under its HOME. A relative one
// names no home the collector could find, and counts as none.
func configDirOf(env []string) string {
	var dir, home string
	for _, kv := range env {
		if v, ok := strings.CutPrefix(kv, "CLAUDE_CONFIG_DIR="); ok {
			dir = v
		} else if v, ok := strings.CutPrefix(kv, "HOME="); ok {
			home = v
		}
	}
	if dir == "" && home != "" {
		dir = filepath.Join(home, ".claude")
	}
	if !filepath.IsAbs(dir) {
		return ""
	}
	return dir
}
