package install

import (
	"encoding/json"
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"aacpanel/internal/hostpaths"
)

func layoutPaths(env map[string]string) hostpaths.Paths {
	return hostpaths.New(func(key string) string { return env[key] })
}

type refKey struct {
	Kind        refKind
	Target, Key string
}

func refsOf(l panelLayout) map[refKey]string {
	out := map[refKey]string{}
	for _, t := range l.Things {
		for _, r := range t.Refs {
			out[refKey{r.Kind, r.Target, r.Key}] = r.Value
		}
	}
	return out
}

func TestLayoutVersionsListTheSameThings(t *testing.T) {
	p := layoutPaths(map[string]string{"HOME": "/home/u"})
	a, b := layoutOf(0, p), layoutOf(1, p)
	if len(a.Things) != 3 || len(a.Things) != len(b.Things) {
		t.Fatalf("versions list %d and %d things", len(a.Things), len(b.Things))
	}
	for i := range a.Things {
		x, y := a.Things[i], b.Things[i]
		if x.Name != y.Name || x.Dir != y.Dir || x.Mode != y.Mode || len(x.Refs) != len(y.Refs) {
			t.Errorf("thing %d differs in kind: %+v against %+v", i, x, y)
		}
		for j := range x.Refs {
			if x.Refs[j].Kind != y.Refs[j].Kind || x.Refs[j].Target != y.Refs[j].Target || x.Refs[j].Key != y.Refs[j].Key {
				t.Errorf("%s: reference %d differs: %+v against %+v", x.Name, j, x.Refs[j], y.Refs[j])
			}
		}
	}
}

// The places of the layout are the resolver's for the same version, over the
// shared table of environments and its overrides.
func TestLayoutPlacesAreTheResolvers(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join("..", "hostpaths", "testdata", "layouts.json"))
	if err != nil {
		t.Fatal(err)
	}
	var cases []struct {
		Name   string
		Env    map[string]string
		Layout int
		Want   map[string]string
	}
	if err := json.Unmarshal(raw, &cases); err != nil {
		t.Fatal(err)
	}
	const home = "/home/u"
	for _, c := range cases {
		env := map[string]string{"HOME": home}
		for k, v := range c.Env {
			env[k] = strings.ReplaceAll(v, "${home}", home)
		}
		p := layoutPaths(env)
		for _, v := range []int{0, 1} {
			l, r := layoutOf(v, p), p.WithLayout(v)
			got := map[string]string{thingHost: l.thing(thingHost).Path, thingTLS: l.thing(thingTLS).Path, thingLego: l.thing(thingLego).Path}
			want := map[string]string{thingHost: r.HostEnv(), thingTLS: r.TLSAnswers(), thingLego: r.Lego()}
			if !reflect.DeepEqual(got, want) {
				t.Errorf("%s, version %d: %v, the resolver %v", c.Name, v, got, want)
			}
			if v == c.Layout {
				for name, key := range map[string]string{thingHost: "host_env", thingTLS: "tls_answers", thingLego: "lego"} {
					if want := strings.ReplaceAll(c.Want[key], "${home}", home); got[name] != want {
						t.Errorf("%s: %s at %s, the table says %s", c.Name, name, got[name], want)
					}
				}
			}
			if v == 1 && (l.Root != r.Root() || l.Marker != r.Marker()) {
				t.Errorf("%s: root %s and marker %s", c.Name, l.Root, l.Marker)
			}
		}
	}
}

func TestLayoutModesAndDirectories(t *testing.T) {
	p := layoutPaths(map[string]string{"HOME": "/home/u"})
	for _, v := range []int{0, 1} {
		l := layoutOf(v, p)
		for name, want := range map[string]struct {
			dir  bool
			mode fs.FileMode
		}{thingHost: {false, 0o644}, thingTLS: {false, 0o600}, thingLego: {true, 0o700}} {
			if got := l.thing(name); got.Dir != want.dir || got.Mode != want.mode {
				t.Errorf("version %d: %s is dir %v mode %o, want dir %v mode %o", v, name, got.Dir, got.Mode, want.dir, want.mode)
			}
		}
	}
	if l := layoutOf(0, p); l.Root != "" || l.Marker != "" || len(l.Dirs) != 0 {
		t.Errorf("version 0 has a root of its own: %+v", l)
	}
	want := []layoutDir{{"/home/u/.aacpanel", 0o700}, {"/home/u/.aacpanel/config", 0o700}, {"/home/u/.aacpanel/config/host", 0o700},
		{"/home/u/.aacpanel/config/tls", 0o700}, {"/home/u/.aacpanel/config/lego", 0o700}}
	if l := layoutOf(1, p); !reflect.DeepEqual(l.Dirs, want) || l.Marker != "/home/u/.aacpanel/layout" {
		t.Errorf("version 1 makes %v, marker %s", l.Dirs, l.Marker)
	}
}

func TestLayoutReferencesAreWhatTheInstallerWrites(t *testing.T) {
	p := layoutPaths(map[string]string{"HOME": "/home/u"})
	want := map[int]map[refKey]string{
		0: {
			{refDirective, "aacpanel-agent@.service", "EnvironmentFile"}: "-/var/lib/aacpanel/host.env",
			{refDirective, "aacpanel-exec.service", "EnvironmentFile"}:   "-/var/lib/aacpanel/host.env",
			{refEnvKey, ".env", "AACP_HOSTCFG_DIR"}:                      "",
			{refEnvKey, ".env", "AACP_TLS_DIR"}:                          "/home/u/.config/aacpanel/lego/certificates",
			{refArg, "aacpanel-lego.service", "--path"}:                  "/home/u/.config/aacpanel/lego",
			{refField, thingTLS, "state"}:                                "/home/u/.config/aacpanel/lego",
		},
		1: {
			{refDirective, "aacpanel-agent@.service", "EnvironmentFile"}: "-/home/u/.aacpanel/config/host/host.env",
			{refDirective, "aacpanel-exec.service", "EnvironmentFile"}:   "-/home/u/.aacpanel/config/host/host.env",
			{refEnvKey, ".env", "AACP_HOSTCFG_DIR"}:                      "/home/u/.aacpanel/config/host",
			{refEnvKey, ".env", "AACP_TLS_DIR"}:                          "/home/u/.aacpanel/config/lego/certificates",
			{refArg, "aacpanel-lego.service", "--path"}:                  "/home/u/.aacpanel/config/lego",
			{refField, thingTLS, "state"}:                                "/home/u/.aacpanel/config/lego",
		},
	}
	for v, w := range want {
		if got := refsOf(layoutOf(v, p)); !reflect.DeepEqual(got, w) {
			t.Errorf("version %d references %v, want %v", v, got, w)
		}
	}
}

func TestMovesBetweenLayouts(t *testing.T) {
	p := layoutPaths(map[string]string{"HOME": "/home/u"})
	zero, one := layoutOf(0, p), layoutOf(1, p)
	up := moves(zero, one)
	var things []string
	for _, m := range up {
		things = append(things, m.Thing)
		if m.From != zero.thing(m.Thing).Path || m.To != one.thing(m.Thing).Path {
			t.Errorf("%s moves %s → %s", m.Thing, m.From, m.To)
		}
	}
	if !reflect.DeepEqual(things, []string{thingHost, thingTLS, thingLego}) {
		t.Fatalf("0 → 1 moves %v", things)
	}
	if n := len(up[0].Refs) + len(up[1].Refs) + len(up[2].Refs); n != 6 || len(up[1].Refs) != 0 {
		t.Errorf("0 → 1 rewrites %d references: %+v", n, up)
	}

	// The move applied to the references of version 0 gives those of 1.
	refs := refsOf(zero)
	for _, m := range up {
		for _, c := range m.Refs {
			k := refKey{c.Kind, c.Target, c.Key}
			if refs[k] != c.From {
				t.Errorf("%v reads %q before the move, which expects %q", k, refs[k], c.From)
			}
			refs[k] = c.To
		}
	}
	if want := refsOf(one); !reflect.DeepEqual(refs, want) {
		t.Errorf("0 → 1 leaves references %v, want %v", refs, want)
	}

	down := moves(one, zero)
	if len(down) != len(up) {
		t.Fatalf("1 → 0 moves %d things", len(down))
	}
	for i, m := range down {
		u := up[i]
		if m.Thing != u.Thing || m.From != u.To || m.To != u.From || len(m.Refs) != len(u.Refs) {
			t.Errorf("1 → 0 is not 0 → 1 backwards: %+v against %+v", m, u)
			continue
		}
		for j, c := range m.Refs {
			if c.From != u.Refs[j].To || c.To != u.Refs[j].From {
				t.Errorf("%s: %+v is not %+v backwards", m.Thing, c, u.Refs[j])
			}
		}
	}
	for _, same := range [][2]panelLayout{{one, one}, {zero, zero}} {
		if got := moves(same[0], same[1]); len(got) != 0 {
			t.Errorf("a layout moves into itself: %+v", got)
		}
	}
}

// The installer decides about the configuration by the layout, not by the
// version: a comparison of the version outside the layout is a branch the
// layout does not know, and a move between versions would miss it.
func TestConfigurationIsDecidedByTheLayout(t *testing.T) {
	files, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatal(err)
	}
	isVersion := func(e ast.Expr) bool {
		if c, ok := e.(*ast.CallExpr); ok {
			e = c.Fun
		}
		s, ok := e.(*ast.SelectorExpr)
		return ok && s.Sel.Name == "Layout"
	}
	checked := 0
	for _, name := range files {
		if strings.HasSuffix(name, "_test.go") || name == "layout.go" {
			continue
		}
		fset := token.NewFileSet()
		f, err := parser.ParseFile(fset, name, nil, 0)
		if err != nil {
			t.Fatal(err)
		}
		checked++
		ast.Inspect(f, func(n ast.Node) bool {
			switch n := n.(type) {
			case *ast.BinaryExpr:
				if (n.Op == token.EQL || n.Op == token.NEQ) && (isVersion(n.X) || isVersion(n.Y)) {
					t.Errorf("%s: a branch on the layout's version outside layout.go", fset.Position(n.Pos()))
				}
			case *ast.SwitchStmt:
				if n.Tag != nil && isVersion(n.Tag) {
					t.Errorf("%s: a switch on the layout's version outside layout.go", fset.Position(n.Pos()))
				}
			}
			return true
		})
	}
	if checked < 10 {
		t.Fatalf("%d files checked: the scan walks over nothing", checked)
	}
}
