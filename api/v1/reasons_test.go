package v1

import (
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"testing"
)

// reasonConstants parses reasons.go and returns every Reason* constant's value by name.
func reasonConstants(t *testing.T) map[string]string {
	t.Helper()
	f, err := parser.ParseFile(token.NewFileSet(), "reasons.go", nil, 0)
	if err != nil {
		t.Fatal(err)
	}
	out := map[string]string{}
	for _, d := range f.Decls {
		g, ok := d.(*ast.GenDecl)
		if !ok || g.Tok != token.CONST {
			continue
		}
		for _, s := range g.Specs {
			vs := s.(*ast.ValueSpec)
			for i, n := range vs.Names {
				lit, ok := vs.Values[i].(*ast.BasicLit)
				if !strings.HasPrefix(n.Name, "Reason") || !ok {
					continue
				}
				v, _ := strconv.Unquote(lit.Value)
				out[n.Name] = v
			}
		}
	}
	return out
}

func TestReasonsGoldenListNeverLosesAReason(t *testing.T) {
	raw, err := os.ReadFile("testdata/reasons.golden")
	if err != nil {
		t.Fatal(err)
	}
	values := map[string]bool{}
	for _, v := range reasonConstants(t) {
		values[v] = true
	}
	golden := map[string]bool{}
	for _, line := range strings.Split(strings.TrimSpace(string(raw)), "\n") {
		golden[line] = true
		if !values[line] {
			t.Errorf("reason %q is in testdata/reasons.golden but no longer a constant; reasons are API and are never renamed or removed", line)
		}
	}
	for v := range values {
		if !golden[v] {
			t.Errorf("reason %q is not in testdata/reasons.golden; append it there", v)
		}
	}
}

func TestEveryReasonHasMetadata(t *testing.T) {
	documented := map[string]int{}
	for i, r := range Reasons {
		documented[r.Reason]++
		if r.Meaning == "" || r.Fix == "" {
			t.Errorf("reason %q has no meaning or fix", r.Reason)
		}
		if i > 0 && Reasons[i-1].Reason >= r.Reason {
			t.Errorf("Reasons is not sorted at %q", r.Reason)
		}
	}
	consts := reasonConstants(t)
	for name, v := range consts {
		if documented[v] != 1 {
			t.Errorf("%s (%q) has %d entries in Reasons, want 1", name, v, documented[v])
		}
	}
	if len(Reasons) != len(consts) {
		t.Errorf("Reasons has %d entries for %d constants", len(Reasons), len(consts))
	}
}

// TestNoReasonLiteralsInInternal fails on a string literal in a reason position anywhere in internal/.
func TestNoReasonLiteralsInInternal(t *testing.T) {
	fset := token.NewFileSet()
	var files []*ast.File
	err := filepath.Walk("../../internal", func(p string, info os.FileInfo, err error) error {
		if err != nil || info.IsDir() || !strings.HasSuffix(p, ".go") || strings.HasSuffix(p, "_test.go") {
			return err
		}
		f, err := parser.ParseFile(fset, p, nil, 0)
		files = append(files, f)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	for _, pos := range reasonLiterals(files) {
		t.Errorf("%s: reason string literal; use a Reason constant from api/v1/reasons.go", fset.Position(pos))
	}
}

// reasonLiterals finds non-empty string literals passed as a reason argument, set as a reason, compared with one, or returned as one.
func reasonLiterals(files []*ast.File) []token.Pos {
	params := reasonParams(files)
	hits := map[token.Pos]bool{}
	add := func(e ast.Expr) {
		if lit, ok := e.(*ast.BasicLit); ok && lit.Kind == token.STRING && lit.Value != `""` {
			hits[lit.Pos()] = true
		}
	}
	for _, f := range files {
		ast.Inspect(f, func(n ast.Node) bool {
			switch x := n.(type) {
			case *ast.CallExpr:
				name := calleeName(x)
				if i, ok := params[name+"/"+strconv.Itoa(len(x.Args))]; ok {
					add(x.Args[i])
				}
				if strings.HasSuffix(name, "Reason") {
					for _, a := range x.Args {
						add(a)
					}
				}
			case *ast.KeyValueExpr:
				if k, ok := x.Key.(*ast.Ident); ok && strings.EqualFold(k.Name, "reason") {
					add(x.Value)
				}
			case *ast.CompositeLit:
				if id, ok := x.Type.(*ast.Ident); ok && id.Name == "blocked" && len(x.Elts) > 0 {
					add(x.Elts[0])
				}
			case *ast.AssignStmt:
				for i, l := range x.Lhs {
					if reasonExpr(l) && i < len(x.Rhs) {
						add(x.Rhs[i])
					}
				}
			case *ast.ValueSpec:
				for i, n := range x.Names {
					if reasonExpr(n) && i < len(x.Values) {
						add(x.Values[i])
					}
				}
			case *ast.BinaryExpr:
				if x.Op == token.EQL || x.Op == token.NEQ {
					if reasonExpr(x.X) {
						add(x.Y)
					}
					if reasonExpr(x.Y) {
						add(x.X)
					}
				}
			case *ast.SwitchStmt:
				if x.Tag != nil && reasonExpr(x.Tag) {
					for _, s := range x.Body.List {
						for _, e := range s.(*ast.CaseClause).List {
							add(e)
						}
					}
				}
			case *ast.FuncDecl:
				for _, e := range reasonReturns(x) {
					add(e)
				}
			}
			return true
		})
	}
	out := make([]token.Pos, 0, len(hits))
	for p := range hits {
		out = append(out, p)
	}
	sort.Slice(out, func(i, j int) bool { return out[i] < out[j] })
	return out
}

// reasonParams maps "name/arity" of every function with a parameter named reason to that parameter's index.
func reasonParams(files []*ast.File) map[string]int {
	out := map[string]int{"Event/4": 2}
	for n := 4; n < 16; n++ {
		out["Eventf/"+strconv.Itoa(n)] = 2
	}
	for _, f := range files {
		for _, d := range f.Decls {
			fd, ok := d.(*ast.FuncDecl)
			if !ok {
				continue
			}
			var names []string
			for _, fl := range fd.Type.Params.List {
				if len(fl.Names) == 0 {
					names = append(names, "")
				}
				for _, n := range fl.Names {
					names = append(names, n.Name)
				}
			}
			for i, n := range names {
				if strings.EqualFold(n, "reason") {
					out[fd.Name.Name+"/"+strconv.Itoa(len(names))] = i
				}
			}
		}
	}
	return out
}

// reasonReturns lists the results of fd's returns at positions where fd elsewhere returns a reason variable, or all for *Reason functions.
func reasonReturns(fd *ast.FuncDecl) []ast.Expr {
	if fd.Body == nil {
		return nil
	}
	all := strings.HasSuffix(fd.Name.Name, "Reason")
	var returns []*ast.ReturnStmt
	ast.Inspect(fd.Body, func(n ast.Node) bool {
		if _, ok := n.(*ast.FuncLit); ok {
			return false
		}
		if r, ok := n.(*ast.ReturnStmt); ok {
			returns = append(returns, r)
		}
		return true
	})
	at := map[int]bool{}
	for _, r := range returns {
		for i, e := range r.Results {
			if all || reasonExpr(e) {
				at[i] = true
			}
		}
	}
	var out []ast.Expr
	for _, r := range returns {
		for i, e := range r.Results {
			if at[i] {
				out = append(out, e)
			}
		}
	}
	return out
}

// reasonExpr is true for an identifier or field that holds a reason by its name.
func reasonExpr(e ast.Expr) bool {
	switch x := e.(type) {
	case *ast.Ident:
		return strings.EqualFold(x.Name, "reason") || strings.HasSuffix(x.Name, "Reason") || x.Name == "action"
	case *ast.SelectorExpr:
		return x.Sel.Name == "Reason" || x.Sel.Name == "reason"
	}
	return false
}

func calleeName(c *ast.CallExpr) string {
	switch fn := c.Fun.(type) {
	case *ast.Ident:
		return fn.Name
	case *ast.SelectorExpr:
		return fn.Sel.Name
	}
	return ""
}
