package tg

import (
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"strconv"
	"strings"
	"testing"
)

// The rest of the program must not depend on gotd: no exported function,
// method, type or field of this package may mention one of its types.
func TestExportedAPIHasNoGotdTypes(t *testing.T) {
	fset := token.NewFileSet()
	pkgs, err := parser.ParseDir(fset, ".", func(fi fs.FileInfo) bool {
		return !strings.HasSuffix(fi.Name(), "_test.go")
	}, 0)
	if err != nil {
		t.Fatal(err)
	}
	checked := 0
	for _, pkg := range pkgs {
		for name, file := range pkg.Files {
			// The local names under which this file imports gotd.
			gotd := map[string]bool{}
			for _, imp := range file.Imports {
				path, _ := strconv.Unquote(imp.Path.Value)
				if !strings.HasPrefix(path, "github.com/gotd/") {
					continue
				}
				local := path[strings.LastIndex(path, "/")+1:]
				if imp.Name != nil {
					local = imp.Name.Name
				}
				gotd[local] = true
			}
			leaks := func(what string, node ast.Node) {
				checked++
				ast.Inspect(node, func(n ast.Node) bool {
					if sel, ok := n.(*ast.SelectorExpr); ok {
						if x, ok := sel.X.(*ast.Ident); ok && gotd[x.Name] {
							t.Errorf("%s: exported %s mentions gotd type %s.%s", name, what, x.Name, sel.Sel.Name)
						}
					}
					return true
				})
			}
			for _, decl := range file.Decls {
				switch d := decl.(type) {
				case *ast.FuncDecl:
					if !d.Name.IsExported() || !exportedReceiver(d) {
						continue
					}
					leaks("func "+d.Name.Name, d.Type)
				case *ast.GenDecl:
					for _, spec := range d.Specs {
						switch s := spec.(type) {
						case *ast.TypeSpec:
							if s.Name.IsExported() {
								leaks("type "+s.Name.Name, exportedPart(s.Type))
							}
						case *ast.ValueSpec:
							for _, n := range s.Names {
								if n.IsExported() && s.Type != nil {
									leaks("value "+n.Name, s.Type)
								}
							}
						}
					}
				}
			}
		}
	}
	if checked < 60 {
		t.Fatalf("only %d exported declarations checked", checked)
	}
}

// exportedReceiver reports whether a function is callable from outside: a
// plain function, or a method of an exported type.
func exportedReceiver(d *ast.FuncDecl) bool {
	if d.Recv == nil || len(d.Recv.List) == 0 {
		return true
	}
	typ := d.Recv.List[0].Type
	if star, ok := typ.(*ast.StarExpr); ok {
		typ = star.X
	}
	id, ok := typ.(*ast.Ident)
	return ok && id.IsExported()
}

// exportedPart is a type with the unexported fields of a struct left out:
// those may hold gotd values, nobody outside can reach them.
func exportedPart(expr ast.Expr) ast.Node {
	st, ok := expr.(*ast.StructType)
	if !ok {
		return expr
	}
	out := &ast.FieldList{}
	for _, f := range st.Fields.List {
		if len(f.Names) == 0 {
			out.List = append(out.List, f) // embedded
			continue
		}
		for _, n := range f.Names {
			if n.IsExported() {
				out.List = append(out.List, f)
				break
			}
		}
	}
	return out
}
