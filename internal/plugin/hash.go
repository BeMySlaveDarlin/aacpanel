package plugin

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strconv"
)

type hashEntry struct {
	rel  string
	abs  string
	link bool
	mode os.FileMode
	size int64
}

// HashDir computes a deterministic SHA-256 hex digest of a plugin directory's
// contents, normalized modes (executable vs non-executable), and internal
// symlinks. Any .git file or directory is excluded, and symlinks pointing
// outside the directory are rejected.
func HashDir(dir string) (string, error) {
	absDir, err := canonicalDir(dir)
	if err != nil {
		return "", err
	}
	var entries []hashEntry
	err = filepath.WalkDir(absDir, func(path string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if path == absDir {
			return nil
		}
		if d.Name() == ".git" {
			if d.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		rel, err := filepath.Rel(absDir, path)
		if err != nil {
			return err
		}
		rel = filepath.ToSlash(rel)
		typ := d.Type()
		switch {
		case d.IsDir():
			return nil
		case typ&os.ModeSymlink != 0:
			if err := checkSymlinkContained(absDir, path); err != nil {
				return fmt.Errorf("symlink %q: %w", rel, err)
			}
			entries = append(entries, hashEntry{rel: rel, abs: path, link: true})
		case typ.IsRegular():
			info, err := d.Info()
			if err != nil {
				return err
			}
			entries = append(entries, hashEntry{rel: rel, abs: path, mode: info.Mode(), size: info.Size()})
		default:
			return fmt.Errorf("unsupported file type at %q", rel)
		}
		return nil
	})
	if err != nil {
		return "", err
	}
	slices.SortFunc(entries, func(a, b hashEntry) int {
		if a.rel < b.rel {
			return -1
		}
		if a.rel > b.rel {
			return 1
		}
		return 0
	})

	h := sha256.New()
	for _, e := range entries {
		if e.link {
			target, err := os.Readlink(e.abs)
			if err != nil {
				return "", fmt.Errorf("readlink %q: %w", e.rel, err)
			}
			_, _ = io.WriteString(h, "link\x00"+e.rel+"\x00"+strconv.Itoa(len(target))+"\x00"+target+"\x00")
			continue
		}
		mode := "100644"
		if e.mode&0o111 != 0 {
			mode = "100755"
		}
		_, _ = io.WriteString(h, "file\x00"+e.rel+"\x00"+mode+"\x00"+strconv.FormatInt(e.size, 10)+"\x00")
		f, err := os.Open(e.abs)
		if err != nil {
			return "", fmt.Errorf("open %q: %w", e.rel, err)
		}
		if _, err := io.Copy(h, f); err != nil {
			_ = f.Close()
			return "", fmt.Errorf("read %q: %w", e.rel, err)
		}
		if err := f.Close(); err != nil {
			return "", fmt.Errorf("close %q: %w", e.rel, err)
		}
		_, _ = io.WriteString(h, "\x00")
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

func checkSymlinkContained(absDir, linkPath string) error {
	target, err := os.Readlink(linkPath)
	if err != nil {
		return err
	}
	joined := target
	if !filepath.IsAbs(target) {
		joined = filepath.Join(filepath.Dir(linkPath), target)
	}
	joined = filepath.Clean(joined)
	if !isWithin(absDir, joined) {
		return fmt.Errorf("target %q escapes the plugin directory", target)
	}
	if resolved, err := filepath.EvalSymlinks(linkPath); err == nil {
		if !isWithin(absDir, resolved) {
			return fmt.Errorf("target %q resolves outside the plugin directory", target)
		}
	} else if !os.IsNotExist(err) {
		return err
	} else if resolvedParent, perr := filepath.EvalSymlinks(filepath.Dir(joined)); perr == nil {
		if !isWithin(absDir, resolvedParent) {
			return fmt.Errorf("target %q resolves outside the plugin directory", target)
		}
	}
	return nil
}
