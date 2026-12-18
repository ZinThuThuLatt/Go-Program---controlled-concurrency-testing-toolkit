// Package scan is a small AST-based linter for common Go concurrency mistakes.
//
// It is purely syntactic (no type checking), so it uses name-based heuristics
// and can produce false positives and negatives. It complements the dynamic
// tools: cheap, fast, and able to flag code that no test has exercised yet.
//
// Rules:
//
//	GC001  sync.WaitGroup.Add called inside the goroutine it is counting
//	GC002  Lock/RLock with no matching Unlock/RUnlock in the same function
//	GC003  sync.Mutex/RWMutex/WaitGroup passed by value
package scan

import (
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"go/types"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

// Rule IDs.
const (
	RuleAddInGoroutine = "GC001"
	RuleLockNoUnlock   = "GC002"
	RuleCopyLock       = "GC003"
)

// Finding is one diagnostic.
type Finding struct {
	File string
	Line int
	Col  int
	Rule string
	Msg  string
}

func (f Finding) String() string {
	return fmt.Sprintf("%s:%d:%d: %s: %s", f.File, f.Line, f.Col, f.Rule, f.Msg)
}

var syncTypes = map[string]bool{"Mutex": true, "RWMutex": true, "WaitGroup": true}

// syncKind reports whether e denotes sync.Mutex, sync.RWMutex or
// sync.WaitGroup (or a pointer to one) and returns the type name.
func syncKind(e ast.Expr) (string, bool) {
	if star, ok := e.(*ast.StarExpr); ok {
		e = star.X
	}
	sel, ok := e.(*ast.SelectorExpr)
	if !ok {
		return "", false
	}
	pkg, ok := sel.X.(*ast.Ident)
	if !ok || pkg.Name != "sync" || !syncTypes[sel.Sel.Name] {
		return "", false
	}
	return sel.Sel.Name, true
}

// literalKind recognises sync.T{}, &sync.T{} and new(sync.T).
func literalKind(e ast.Expr) (string, bool) {
	if u, ok := e.(*ast.UnaryExpr); ok && u.Op == token.AND {
		e = u.X
	}
	switch e := e.(type) {
	case *ast.CompositeLit:
		return syncKind(e.Type)
	case *ast.CallExpr:
		if id, ok := e.Fun.(*ast.Ident); ok && id.Name == "new" && len(e.Args) == 1 {
			return syncKind(e.Args[0])
		}
	}
	return "", false
}

// recvName is the identifier a method is called on: `wg` for wg.Add and
// `mu` for s.mu.Lock.
func recvName(e ast.Expr) string {
	switch e := e.(type) {
	case *ast.Ident:
		return e.Name
	case *ast.SelectorExpr:
		return e.Sel.Name
	}
	return ""
}

// collectSyncNames maps identifier and field names to the sync type they were
// declared with. Names are not scoped, which is the main source of imprecision.
func collectSyncNames(f *ast.File) map[string]string {
	names := map[string]string{}
	ast.Inspect(f, func(n ast.Node) bool {
		switch n := n.(type) {
		case *ast.Field: // struct fields, parameters, results
			if k, ok := syncKind(n.Type); ok {
				for _, id := range n.Names {
					names[id.Name] = k
				}
			}
		case *ast.ValueSpec: // var mu sync.Mutex
			if n.Type != nil {
				if k, ok := syncKind(n.Type); ok {
					for _, id := range n.Names {
						names[id.Name] = k
					}
				}
			}
		case *ast.AssignStmt: // wg := &sync.WaitGroup{}
			if len(n.Lhs) == len(n.Rhs) {
				for i, rhs := range n.Rhs {
					if k, ok := literalKind(rhs); ok {
						if id, ok := n.Lhs[i].(*ast.Ident); ok {
							names[id.Name] = k
						}
					}
				}
			}
		}
		return true
	})
	return names
}

// Source analyses one Go source file.
func Source(filename string, src []byte) ([]Finding, error) {
	fset := token.NewFileSet()
	f, err := parser.ParseFile(fset, filename, src, 0)
	if err != nil {
		return nil, err
	}
	names := collectSyncNames(f)

	var out []Finding
	seen := map[Finding]bool{}
	add := func(pos token.Pos, rule, msg string) {
		p := fset.Position(pos)
		fd := Finding{File: filename, Line: p.Line, Col: p.Column, Rule: rule, Msg: msg}
		if !seen[fd] {
			seen[fd] = true
			out = append(out, fd)
		}
	}
	checkAddInGoroutine(f, names, add)
	checkLockUnlock(f, names, add)
	checkCopyLock(f, add)

	sort.Slice(out, func(i, j int) bool {
		if out[i].Line != out[j].Line {
			return out[i].Line < out[j].Line
		}
		return out[i].Col < out[j].Col
	})
	return out, nil
}

type adder func(pos token.Pos, rule, msg string)

// GC001: `go func() { wg.Add(1); ... }()` races with wg.Wait in the parent.
func checkAddInGoroutine(f *ast.File, names map[string]string, add adder) {
	ast.Inspect(f, func(n ast.Node) bool {
		g, ok := n.(*ast.GoStmt)
		if !ok {
			return true
		}
		lit, ok := g.Call.Fun.(*ast.FuncLit)
		if !ok {
			return true
		}
		ast.Inspect(lit.Body, func(m ast.Node) bool {
			call, ok := m.(*ast.CallExpr)
			if !ok {
				return true
			}
			if sel, ok := call.Fun.(*ast.SelectorExpr); ok && sel.Sel.Name == "Add" &&
				names[recvName(sel.X)] == "WaitGroup" {
				add(call.Pos(), RuleAddInGoroutine, fmt.Sprintf(
					"%s.Add is called inside the goroutine it counts; call Add before the go statement so Wait cannot return early",
					types.ExprString(sel.X)))
			}
			return true
		})
		return true
	})
}

// GC002: a function that locks a mutex but never unlocks it.
func checkLockUnlock(f *ast.File, names map[string]string, add adder) {
	type lockCall struct {
		pos  token.Pos
		recv string
		name string // Lock or RLock
	}
	for _, d := range f.Decls {
		fd, ok := d.(*ast.FuncDecl)
		if !ok || fd.Body == nil {
			continue
		}
		var locks []lockCall
		unlocked := map[string]bool{}
		ast.Inspect(fd.Body, func(n ast.Node) bool {
			call, ok := n.(*ast.CallExpr)
			if !ok {
				return true
			}
			sel, ok := call.Fun.(*ast.SelectorExpr)
			if !ok {
				return true
			}
			if k := names[recvName(sel.X)]; k != "Mutex" && k != "RWMutex" {
				return true
			}
			recv := types.ExprString(sel.X)
			switch sel.Sel.Name {
			case "Lock", "RLock":
				locks = append(locks, lockCall{call.Pos(), recv, sel.Sel.Name})
			case "Unlock":
				unlocked[recv+".Lock"] = true
			case "RUnlock":
				unlocked[recv+".RLock"] = true
			}
			return true
		})
		for _, l := range locks {
			if !unlocked[l.recv+"."+l.name] {
				unlock := strings.Replace(l.name, "Lock", "Unlock", 1)
				add(l.pos, RuleLockNoUnlock, fmt.Sprintf(
					"%s.%s() has no matching %s() in %s; use `defer %s.%s()` or unlock on every path",
					l.recv, l.name, unlock, fd.Name.Name, l.recv, unlock))
			}
		}
	}
}

// GC003: copying a lock copies its state, so the copy protects nothing.
func checkCopyLock(f *ast.File, add adder) {
	for _, d := range f.Decls {
		fd, ok := d.(*ast.FuncDecl)
		if !ok {
			continue
		}
		var fields []*ast.Field
		if fd.Recv != nil {
			fields = append(fields, fd.Recv.List...)
		}
		fields = append(fields, fd.Type.Params.List...)
		for _, fld := range fields {
			if _, isPtr := fld.Type.(*ast.StarExpr); isPtr {
				continue
			}
			if k, ok := syncKind(fld.Type); ok {
				add(fld.Pos(), RuleCopyLock, fmt.Sprintf(
					"sync.%s is passed by value to %s; pass a pointer instead", k, fd.Name.Name))
			}
		}
	}
}

// Dir analyses every .go file under root, skipping testdata, vendor and
// hidden directories.
func Dir(root string) ([]Finding, error) {
	var all []Finding
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			name := d.Name()
			if path != root && (name == "testdata" || name == "vendor" || strings.HasPrefix(name, ".")) {
				return filepath.SkipDir
			}
			return nil
		}
		if !strings.HasSuffix(path, ".go") {
			return nil
		}
		src, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		fs, err := Source(path, src)
		if err != nil {
			return fmt.Errorf("%s: %w", path, err)
		}
		all = append(all, fs...)
		return nil
	})
	return all, err
}
