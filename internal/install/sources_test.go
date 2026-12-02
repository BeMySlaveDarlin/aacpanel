package install

import (
	"go/ast"
	"go/parser"
	"go/token"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"

	"aacpanel/internal/hook"
	"aacpanel/internal/mcp"
	"aacpanel/internal/toolset"
)

// protocols are the tables of the installer that name events of an agent's
// protocol rather than of a hook: what codex reads no matcher of, what it
// limits the context of, what agy's group of the panel may hold — and the
// events the retired hooks stood under, which the executor no longer
// answers.
var protocols = []string{"codexUnmatched", "codexContextEvents", "agyHookEvents", "retiredHooks"}

// What a hook is — its events, its matcher, its timeout, whether its command
// names the state directory — and the tools of the panel are the executor's:
// the installer wires by internal/hook and internal/toolset and keeps no copy.
// A copy would drift from what the executor answers, silently: a hook wired
// on an event it does not serve exits 0 with nothing done.
func TestTheInstallerKeepsNoCopyOfHooksOrTools(t *testing.T) {
	words := map[string]string{}
	for _, name := range hook.Names() {
		spec, _ := hook.Of(name)
		for _, w := range append([]string{spec.Event, hook.AgyEvent(spec.Event), spec.Matcher, hook.AgyTool(spec.Matcher)}, spec.Also...) {
			if w != "" {
				words[w] = "the event or the matcher of the hook " + name
			}
		}
	}
	for _, tool := range append(toolset.CodexAllowed(), toolset.Restart) {
		words[tool] = "the tool " + tool
		words[mcp.Qualified(tool)] = "the rule of the tool " + tool
	}
	if len(words) < 10 {
		t.Fatalf("%d words to look for: the scan looks for nothing", len(words))
	}
	files, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatal(err)
	}
	checked := 0
	for _, name := range files {
		if strings.HasSuffix(name, "_test.go") {
			continue
		}
		fset := token.NewFileSet()
		f, err := parser.ParseFile(fset, name, nil, 0)
		if err != nil {
			t.Fatal(err)
		}
		checked++
		for _, d := range f.Decls {
			g, ok := d.(*ast.GenDecl)
			if !ok {
				ast.Inspect(d, func(n ast.Node) bool { return copied(t, fset, n, words, false) })
				continue
			}
			for _, s := range g.Specs {
				switch s := s.(type) {
				case *ast.TypeSpec:
					if s.Name.Name == "kitHook" {
						kitFields(t, fset, s)
					}
				case *ast.ValueSpec:
					protocol := slices.ContainsFunc(s.Names, func(n *ast.Ident) bool { return slices.Contains(protocols, n.Name) })
					ast.Inspect(s, func(n ast.Node) bool { return copied(t, fset, n, words, protocol) })
				}
			}
		}
	}
	if checked < 10 {
		t.Fatalf("%d files checked: the scan walks over nothing", checked)
	}
}

// copied reports a hook described or a tool named in the installer: a
// hook.Spec of its own outside a protocol's table, more than the event of a
// retired hook, and the words of the executor's table or of the panel's tools.
func copied(t *testing.T, fset *token.FileSet, n ast.Node, words map[string]string, protocol bool) bool {
	t.Helper()
	switch n := n.(type) {
	case *ast.CompositeLit:
		sel, ok := n.Type.(*ast.SelectorExpr)
		if !ok || sel.Sel.Name != "Spec" {
			return true
		}
		if x, ok := sel.X.(*ast.Ident); !ok || x.Name != "hook" {
			return true
		}
		for _, e := range n.Elts {
			kv, ok := e.(*ast.KeyValueExpr)
			if key, _ := kv.Key.(*ast.Ident); !ok || !protocol || key == nil || key.Name != "Event" {
				t.Errorf("%s: a hook described in the installer; its place is the table of internal/hook", fset.Position(e.Pos()))
			}
		}
		if !protocol {
			t.Errorf("%s: a hook.Spec of the installer's own; hook.Of gives it", fset.Position(n.Pos()))
		}
	case *ast.BasicLit:
		if n.Kind != token.STRING || protocol {
			return true
		}
		s, err := strconv.Unquote(n.Value)
		if err != nil {
			return true
		}
		if what, ok := words[s]; ok {
			t.Errorf("%s: %q, %s, written in the installer; take it from internal/hook or internal/toolset", fset.Position(n.Pos()), s, what)
		} else if rest, ok := strings.CutPrefix(s, mcp.Qualified("")); ok && rest != "" && rest != "*" {
			t.Errorf("%s: %q, a rule of a tool written in the installer; take it from internal/toolset", fset.Position(n.Pos()), s)
		}
	}
	return true
}

// kitFields reports a field of kitHook the executor's table holds: the kit
// adds only the part, the executor's hook and the script it migrates from.
func kitFields(t *testing.T, fset *token.FileSet, s *ast.TypeSpec) {
	t.Helper()
	st, ok := s.Type.(*ast.StructType)
	if !ok {
		t.Fatalf("%s: kitHook is no struct", fset.Position(s.Pos()))
	}
	embedded := false
	for _, f := range st.Fields.List {
		if len(f.Names) == 0 {
			if sel, ok := f.Type.(*ast.SelectorExpr); ok && sel.Sel.Name == "Spec" {
				embedded = true
				continue
			}
		}
		for _, n := range f.Names {
			if !slices.Contains([]string{"Part", "Hook", "Script"}, n.Name) {
				t.Errorf("%s: kitHook holds %s of its own; what a hook is comes from hook.Spec", fset.Position(n.Pos()), n.Name)
			}
		}
	}
	if !embedded {
		t.Errorf("%s: kitHook does not take hook.Spec", fset.Position(s.Pos()))
	}
}
