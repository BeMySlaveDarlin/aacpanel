package hostproc

import (
	"go/ast"
	"go/parser"
	"go/token"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
)

// guarded are the entries of /proc/<pid> the kernel shows only to a reader it
// would let trace the process.
var guarded = []string{"environ", "cwd", "exe", "fd", "fdinfo", "root", "maps", "smaps", "mem", "auxv",
	"stack", "syscall", "io", "ns", "map_files", "pagemap"}

// procPath is a path into /proc/<pid> written out whole, as a format or a
// constant; /proc/self is the reader itself, which it may always read.
var procPath = regexp.MustCompile(`/proc/[^/]+/([a-z_]+)`)

// Every read of what the kernel shows of a process only to a reader it would
// let trace it goes through this package. Read anywhere else, it is refused
// to the executor in the user namespace of its unit, silently, while every
// test that lays out a /proc of its own reads it well.
func TestOnlyHostprocReadsWhatTheKernelGuards(t *testing.T) {
	root := filepath.Join("..", "..")
	out, err := exec.Command("git", "-C", root, "ls-files", "-z", "--", "*.go").Output()
	if err != nil {
		t.Skipf("git does not answer, the list of the repository files is out of reach: %v", err)
	}
	files := strings.Split(strings.TrimRight(string(out), "\x00"), "\x00")
	if len(files) < 100 {
		t.Fatalf("the repository listed %d Go files: the walk is checking emptiness", len(files))
	}
	seen := 0
	for _, rel := range files {
		if strings.HasSuffix(rel, "_test.go") || strings.HasPrefix(rel, "internal/hostproc/") {
			continue
		}
		fset := token.NewFileSet()
		file, err := parser.ParseFile(fset, filepath.Join(root, rel), nil, parser.SkipObjectResolution)
		if err != nil {
			t.Fatalf("%s: %v", rel, err)
		}
		seen++
		for _, at := range guardedReads(file) {
			t.Errorf("%s:%d reads %s of a process past internal/hostproc: the executor, in a user namespace "+
				"of its own, is refused it, and a test with a /proc of its own does not see that",
				rel, fset.Position(at.Pos()).Line, at.Value)
		}
	}
	if seen < 100 {
		t.Fatalf("only %d Go files were read: the walk is checking emptiness", seen)
	}
}

// guardedReads are the literals of a file that name a guarded entry of a
// process: an element of a joined path, or a path into /proc written out.
func guardedReads(file *ast.File) []*ast.BasicLit {
	var out []*ast.BasicLit
	ast.Inspect(file, func(n ast.Node) bool {
		switch n := n.(type) {
		case *ast.CallExpr:
			if sel, ok := n.Fun.(*ast.SelectorExpr); !ok || sel.Sel.Name != "Join" {
				return true
			}
			for _, arg := range n.Args {
				if lit, ok := arg.(*ast.BasicLit); ok && lit.Kind == token.STRING {
					if v, err := strconv.Unquote(lit.Value); err == nil && slices.Contains(guarded, v) {
						out = append(out, lit)
					}
				}
			}
		case *ast.BasicLit:
			if n.Kind != token.STRING {
				return true
			}
			v, err := strconv.Unquote(n.Value)
			if err != nil {
				return true
			}
			for _, m := range procPath.FindAllStringSubmatch(v, -1) {
				if !strings.HasPrefix(m[0], "/proc/self/") && slices.Contains(guarded, m[1]) {
					out = append(out, n)
					break
				}
			}
		}
		return true
	})
	return out
}
