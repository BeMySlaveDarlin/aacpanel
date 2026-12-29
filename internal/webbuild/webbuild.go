// Package webbuild builds the frontend.
package webbuild

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strconv"
	"strings"

	"github.com/evanw/esbuild/pkg/api"
)

// SrcDir and the paths next to it are the locations inside the repository.
const (
	SrcDir    = "web/src"
	VendorDir = "web/vendor"
	DistDir   = "web/dist"
	IconsDir  = "web/static/icons"
	FontsDir  = "web/static/fonts"

	appEntry      = "main.js"
	appBundle     = "bundle"
	termEntry     = "term.js"
	termBundle    = "term"
	diagramBundle = "mermaid"
	shareEntry    = "sharepage.js"
	shareBundle   = "share"
	swEntry       = "sw.js"
	swBundle      = "sw"

	// VersionFile holds the build version under DistDir, for the page to read
	// off the server.
	VersionFile = "version"
)

var shellFiles = []string{"web/app.html", "web/share.html", "web/manifest.webmanifest"}

var vendorAlias = map[string]string{
	"preact":       "preact.mjs",
	"preact/hooks": "preact-hooks.mjs",
	"htm":          "htm.mjs",
	"uplot":        "uplot.mjs",
	"xterm":        "xterm.mjs",
	"xterm-fit":    "xterm-fit.mjs",
}

// Aliases is the import map of the vendored libraries for esbuild.
func Aliases(root string) (map[string]string, error) {
	alias := make(map[string]string, len(vendorAlias))
	for imp, file := range vendorAlias {
		path := filepath.Join(root, VendorDir, file)
		if _, err := os.Stat(path); err != nil {
			return nil, fmt.Errorf("vendored library %q: %w — put the file into %s or drop the import", imp, err, VendorDir)
		}
		alias[imp] = path
	}
	return alias, nil
}

// Options says what to build and how.
type Options struct {
	Root string
	Dev  bool
}

// Build compiles the frontend sources and returns the paths of the written files.
func Build(o Options) ([]string, error) {
	if o.Root == "" {
		return nil, errors.New("the repository root is not set: the build looks for web/src, web/vendor and web/dist inside it")
	}
	root, err := filepath.Abs(o.Root)
	if err != nil {
		return nil, fmt.Errorf("repository root: %w", err)
	}

	alias, err := Aliases(root)
	if err != nil {
		return nil, err
	}

	dist := filepath.Join(root, DistDir)
	if err := os.MkdirAll(dist, 0o755); err != nil {
		return nil, fmt.Errorf("directory %s: %w", DistDir, err)
	}
	if err := clean(dist); err != nil {
		return nil, err
	}

	credits, err := banner(filepath.Join(root, VendorDir))
	if err != nil {
		return nil, err
	}

	written, err := run(o, root, alias, api.BuildOptions{
		EntryPoints: []string{filepath.Join(root, SrcDir, appEntry)},
		Outfile:     filepath.Join(dist, appBundle+".js"),
		Format:      api.FormatESModule,
		Banner:      map[string]string{"js": credits, "css": credits},
		Define:      map[string]string{"__BUILD__": strconv.Quote(buildMark)},
	})
	if err != nil {
		return nil, err
	}

	term, err := run(o, root, alias, api.BuildOptions{
		EntryPoints: []string{filepath.Join(root, SrcDir, termEntry)},
		Outfile:     filepath.Join(dist, termBundle+".js"),
		Format:      api.FormatESModule,
		Banner:      map[string]string{"js": credits},
	})
	if err != nil {
		return nil, err
	}
	written = append(written, term...)

	share, err := run(o, root, alias, api.BuildOptions{
		EntryPoints: []string{filepath.Join(root, SrcDir, shareEntry)},
		Outfile:     filepath.Join(dist, shareBundle+".js"),
		Format:      api.FormatESModule,
	})
	if err != nil {
		return nil, err
	}
	written = append(written, share...)

	// The diagram engine is fetched on demand, but changing it still changes
	// the release so the worker cannot keep an older engine with a newer shell.
	diagrams, err := os.ReadFile(filepath.Join(root, VendorDir, diagramBundle+".min.js"))
	if err != nil {
		return nil, fmt.Errorf("diagram engine: %w", err)
	}
	diagramPath := filepath.Join(dist, diagramBundle+".js")
	if err := os.WriteFile(diagramPath, diagrams, 0o644); err != nil {
		return nil, fmt.Errorf("writing diagram engine: %w", err)
	}
	written = append(written, diagramPath)

	assets, err := shellAssets(root)
	if err != nil {
		return nil, err
	}
	version, err := buildVersion(root, written, assets)
	if err != nil {
		return nil, err
	}
	if err := stampBuild(filepath.Join(dist, appBundle+".js"), version); err != nil {
		return nil, err
	}
	list, err := json.Marshal(assets)
	if err != nil {
		return nil, fmt.Errorf("app shell list: %w", err)
	}

	// The version as a file of its own. The worker carries it too, but what
	// the worker carries is minified into a name nobody can grep for, and the
	// page needs to ask the server which version it is serving without going
	// through the worker that may be the very thing stuck.
	if err := os.WriteFile(filepath.Join(dist, VersionFile), []byte(version+"\n"), 0o644); err != nil {
		return nil, fmt.Errorf("writing the version: %w", err)
	}

	sw, err := run(o, root, alias, api.BuildOptions{
		EntryPoints: []string{filepath.Join(root, SrcDir, swEntry)},
		Outfile:     filepath.Join(dist, swBundle+".js"),
		Format:      api.FormatIIFE,
		Define: map[string]string{
			"__VERSION__": strconv.Quote(version),
			"__ASSETS__":  string(list),
		},
	})
	if err != nil {
		return nil, err
	}

	return append(written, sw...), nil
}

// buildMark stands in the app bundle for the version of the build while that
// version is counted: it is a hash of the bundle among the rest, and a bundle
// cannot hold its own hash. It is as long as a version, so the source map of a
// development build stays true.
const buildMark = "@@version@@@"

// stampBuild puts the version in place of buildMark, so the page knows which
// build it is without asking the worker, which may be of another one.
func stampBuild(bundle, version string) error {
	raw, err := os.ReadFile(bundle)
	if err != nil {
		return fmt.Errorf("stamping the version: %w", err)
	}
	if !bytes.Contains(raw, []byte(buildMark)) {
		return fmt.Errorf("stamping the version: %s holds no mark for it", filepath.Base(bundle))
	}
	raw = bytes.ReplaceAll(raw, []byte(buildMark), []byte(version))
	if err := os.WriteFile(bundle, raw, 0o644); err != nil {
		return fmt.Errorf("stamping the version: %w", err)
	}
	return nil
}

func run(o Options, root string, alias map[string]string, opts api.BuildOptions) ([]string, error) {
	entry := opts.EntryPoints[0]
	if _, err := os.Stat(entry); err != nil {
		return nil, fmt.Errorf("entry point: %w", err)
	}

	opts.AbsWorkingDir = root
	opts.Bundle = true
	opts.Write = true
	opts.Platform = api.PlatformBrowser
	opts.Target = api.ES2022
	opts.Alias = alias
	opts.ResolveExtensions = []string{".js", ".mjs", ".css"}
	opts.Loader = map[string]api.Loader{
		".css": api.LoaderCSS,
		".svg": api.LoaderDataURL,
	}
	opts.External = append(opts.External, "/static/*")
	opts.External = append(opts.External, "/dist/*")
	if o.Dev {
		opts.Sourcemap = api.SourceMapLinked
	}
	opts.MinifyWhitespace = !o.Dev
	opts.MinifyIdentifiers = !o.Dev
	opts.MinifySyntax = !o.Dev
	opts.LegalComments = api.LegalCommentsEndOfFile
	opts.LogLevel = api.LogLevelSilent

	result := api.Build(opts)

	for _, line := range api.FormatMessages(result.Warnings, api.FormatMessagesOptions{Kind: api.WarningMessage}) {
		fmt.Fprint(os.Stderr, line)
	}
	if len(result.Errors) > 0 {
		lines := api.FormatMessages(result.Errors, api.FormatMessagesOptions{Kind: api.ErrorMessage})
		return nil, fmt.Errorf("esbuild:\n%s", strings.TrimRight(strings.Join(lines, ""), "\n"))
	}

	written := make([]string, 0, len(result.OutputFiles))
	for _, f := range result.OutputFiles {
		written = append(written, f.Path)
	}
	return written, nil
}

func shellAssets(root string) ([]string, error) {
	assets := []string{
		"/dist/" + appBundle + ".js",
		"/dist/" + appBundle + ".css",
		"/manifest.webmanifest",
	}

	entries, err := os.ReadDir(filepath.Join(root, IconsDir))
	if err != nil {
		return nil, fmt.Errorf("icons: %w", err)
	}
	for _, e := range entries {
		if e.IsDir() {
			continue
		}
		switch strings.ToLower(filepath.Ext(e.Name())) {
		case ".png", ".svg":
			assets = append(assets, path.Join("/static/icons", e.Name()))
		}
	}

	fonts, err := os.ReadDir(filepath.Join(root, FontsDir))
	if err != nil {
		return nil, fmt.Errorf("fonts: %w", err)
	}
	for _, e := range fonts {
		if !e.IsDir() && strings.EqualFold(filepath.Ext(e.Name()), ".woff2") {
			assets = append(assets, path.Join("/static/fonts", e.Name()))
		}
	}
	sort.Strings(assets)
	return assets, nil
}

func buildVersion(root string, built, assets []string) (string, error) {
	sum := sha256.New()

	files := append([]string{}, built...)
	for _, rel := range shellFiles {
		files = append(files, filepath.Join(root, filepath.FromSlash(rel)))
	}
	sort.Strings(files)

	for _, f := range files {
		raw, err := os.ReadFile(f)
		if err != nil {
			return "", fmt.Errorf("build version: %w", err)
		}
		fmt.Fprintf(sum, "%s\n", filepath.Base(f))
		sum.Write(raw)
	}
	for _, a := range assets {
		fmt.Fprintf(sum, "%s\n", a)
	}

	return hex.EncodeToString(sum.Sum(nil))[:12], nil
}

func banner(vendor string) (string, error) {
	entries, err := os.ReadDir(vendor)
	if err != nil {
		return "", fmt.Errorf("reading %s: %w", VendorDir, err)
	}

	var libs []string
	seen := map[string]bool{}
	for _, e := range entries {
		if e.IsDir() {
			continue
		}
		raw, err := os.ReadFile(filepath.Join(vendor, e.Name()))
		if err != nil {
			return "", fmt.Errorf("reading %s/%s: %w", VendorDir, e.Name(), err)
		}
		first, _, _ := strings.Cut(string(raw), "\n")
		first = strings.TrimSpace(strings.TrimLeft(strings.TrimSpace(first), "/*"))
		if first == "" || seen[first] {
			continue
		}
		seen[first] = true
		libs = append(libs, first)
	}
	if len(libs) == 0 {
		return "", fmt.Errorf("no vendored libraries in %s: the bundle needs them, fetch them before building", VendorDir)
	}

	var b strings.Builder
	b.WriteString("/*! Bundled by esbuild from the vendored libraries:\n")
	for _, lib := range libs {
		b.WriteString(" * " + lib + "\n")
	}
	b.WriteString(" * Sources, origins and sha256 are in " + VendorDir + "/.\n */")
	return b.String(), nil
}

func clean(dist string) error {
	entries, err := os.ReadDir(dist)
	if err != nil {
		return fmt.Errorf("reading %s: %w", DistDir, err)
	}
	for _, e := range entries {
		if e.IsDir() {
			continue
		}
		if !strings.HasPrefix(e.Name(), appBundle+".") && !strings.HasPrefix(e.Name(), shareBundle+".") && !strings.HasPrefix(e.Name(), swBundle+".") && !strings.HasPrefix(e.Name(), diagramBundle+".") {
			continue
		}
		if err := os.Remove(filepath.Join(dist, e.Name())); err != nil {
			return fmt.Errorf("cleaning %s: %w", DistDir, err)
		}
	}
	return nil
}

// FindRoot looks for the repository root, the directory with go.mod, upwards from start.
func FindRoot(start string) (string, error) {
	dir, err := filepath.Abs(start)
	if err != nil {
		return "", err
	}
	for {
		if _, err := os.Stat(filepath.Join(dir, "go.mod")); err == nil {
			return dir, nil
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return "", fmt.Errorf("no go.mod above %s — run the build from inside the repository", start)
		}
		dir = parent
	}
}
