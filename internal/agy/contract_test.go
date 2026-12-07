package agy

import (
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"slices"
	"strconv"
	"strings"
	"testing"

	"aacpanel/internal/agy/contract"
)

// The contract checks a new release of agy only for what uses.txt names, so
// uses.txt must name every ACP JSON-RPC method that internal/agy calls,
// notifies, hears or answers: a method added to the client and omitted from
// uses.txt could break on an agy upgrade unnoticed.
func TestTheContractNamesEveryMethodOfTheClient(t *testing.T) {
	c, err := contract.Panel()
	if err != nil {
		t.Fatal(err)
	}
	calls, tells, hears, answers := methodsOfTheSource(t)
	same := func(what string, code, written []string) {
		t.Helper()
		code = slices.Compact(slices.Sorted(slices.Values(code)))
		written = slices.Compact(slices.Sorted(slices.Values(written)))
		for _, m := range code {
			if !slices.Contains(written, m) {
				t.Errorf("the client uses %s %s, and uses.txt of the contract does not name it", what, m)
			}
		}
		for _, m := range written {
			if !slices.Contains(code, m) {
				t.Errorf("uses.txt names %s %s, and the client does not use it", what, m)
			}
		}
	}
	same("the request", calls, c.Methods(contract.ClientRequest))
	same("the notification it sends", tells, c.Methods(contract.ClientNotification))
	same("the notification it reads", hears, c.Methods(contract.ServerNotification))
	same("the request it answers", answers, c.Methods(contract.ServerRequest))
}

func methodsOfTheSource(t *testing.T) (calls, tells, hears, answers []string) {
	t.Helper()
	entries, err := os.ReadDir(".")
	if err != nil {
		t.Fatal(err)
	}
	fset := token.NewFileSet()
	for _, e := range entries {
		name := e.Name()
		if e.IsDir() || !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") {
			continue
		}
		file, err := parser.ParseFile(fset, name, nil, 0)
		if err != nil {
			t.Fatal(err)
		}
		ast.Inspect(file, func(n ast.Node) bool {
			switch x := n.(type) {
			case *ast.CallExpr:
				sel, ok := x.Fun.(*ast.SelectorExpr)
				if !ok {
					return true
				}
				var arg ast.Expr
				switch sel.Sel.Name {
				case "Call":
					if len(x.Args) > 1 {
						arg = x.Args[1]
					}
				case "StartCall", "Notify":
					if len(x.Args) > 0 {
						arg = x.Args[0]
					}
				}
				if arg == nil {
					return true
				}
				lit, ok := arg.(*ast.BasicLit)
				if !ok {
					if id, ok := arg.(*ast.Ident); ok && id.Name == "method" {
						return true
					}
					t.Errorf("%s: a method the test cannot read — call it with a literal", fset.Position(arg.Pos()))
					return true
				}
				m, _ := strconv.Unquote(lit.Value)
				if sel.Sel.Name == "Notify" {
					tells = append(tells, m)
				} else {
					calls = append(calls, m)
				}
			case *ast.FuncDecl:
				if x.Name == nil {
					return true
				}
				switch x.Name.Name {
				case "onNotify":
					ast.Inspect(x.Body, func(inner ast.Node) bool {
						if bin, ok := inner.(*ast.BinaryExpr); ok && (bin.Op == token.EQL || bin.Op == token.NEQ) {
							if id, ok := bin.X.(*ast.Ident); ok && id.Name == "method" {
								if lit, ok := bin.Y.(*ast.BasicLit); ok {
									m, _ := strconv.Unquote(lit.Value)
									hears = append(hears, m)
								}
							}
						}
						return true
					})
				case "onServerRequest":
					ast.Inspect(x.Body, func(inner ast.Node) bool {
						switch y := inner.(type) {
						case *ast.BinaryExpr:
							if y.Op == token.EQL || y.Op == token.NEQ {
								if sel, ok := y.X.(*ast.SelectorExpr); ok && sel.Sel.Name == "Method" {
									if lit, ok := y.Y.(*ast.BasicLit); ok {
										m, _ := strconv.Unquote(lit.Value)
										answers = append(answers, m)
									}
								}
							}
						case *ast.CaseClause:
							for _, expr := range y.List {
								if lit, ok := expr.(*ast.BasicLit); ok {
									m, _ := strconv.Unquote(lit.Value)
									answers = append(answers, m)
								}
							}
						}
						return true
					})
				}
			}
			return true
		})
	}
	if len(calls) == 0 || len(hears) == 0 || len(answers) == 0 {
		t.Fatalf("incomplete method extraction: calls=%v tells=%v hears=%v answers=%v", calls, tells, hears, answers)
	}
	return calls, tells, hears, answers
}
