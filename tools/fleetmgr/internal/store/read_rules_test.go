package store

import (
	"go/ast"
	"go/parser"
	"go/token"
	"reflect"
	"strconv"
	"strings"
	"testing"
)

// The read path's three rules (read.go, decision D10), checked on its
// source so that a change that breaks one fails here.
func TestReadPathRules(t *testing.T) {
	fset := token.NewFileSet()
	f, err := parser.ParseFile(fset, "read.go", nil, 0)
	if err != nil {
		t.Fatal(err)
	}

	// The standard library only, and nothing that reaches the system
	// below os.
	for _, imp := range f.Imports {
		p, _ := strconv.Unquote(imp.Path.Value)
		if strings.Contains(strings.Split(p, "/")[0], ".") {
			t.Errorf("read.go imports %s, which is not the standard library", p)
		}
		if p == "syscall" || p == "unsafe" || strings.HasPrefix(p, "golang.org/") || p == "os/exec" {
			t.Errorf("read.go imports %s", p)
		}
	}

	// No write code: no call or constant that creates, changes or removes
	// a file, and no reference to the write side's types or functions.
	forbidden := map[string]bool{
		"Create": true, "CreateTemp": true, "OpenFile": true, "WriteFile": true, "Mkdir": true,
		"MkdirAll": true, "MkdirTemp": true, "Remove": true, "RemoveAll": true, "Rename": true,
		"Link": true, "Symlink": true, "Chmod": true, "Chown": true, "Lchown": true, "Chtimes": true,
		"Truncate": true, "Sync": true, "O_WRONLY": true, "O_RDWR": true, "O_CREATE": true,
		"O_APPEND": true, "O_TRUNC": true, "O_EXCL": true,
	}
	writeSide := map[string]bool{
		"writer": true, "commit": true, "receive": true, "writeNew": true, "setRetired": true,
		"lockID": true, "scanID": true, "Prune": true, "pruneID": true, "meta": true,
	}
	ast.Inspect(f, func(n ast.Node) bool {
		switch x := n.(type) {
		case *ast.SelectorExpr:
			if forbidden[x.Sel.Name] {
				t.Errorf("read.go:%d uses %s", fset.Position(x.Pos()).Line, x.Sel.Name)
			}
		case *ast.Ident:
			if writeSide[x.Name] {
				t.Errorf("read.go:%d refers to %s", fset.Position(x.Pos()).Line, x.Name)
			}
		}
		return true
	})

	// No shared mutable state: the handler holds the directory's name and
	// nothing else, and read.go declares no variable but its patterns.
	rt := reflect.TypeOf(reader{})
	if rt.NumField() != 1 || rt.Field(0).Type.Kind() != reflect.String {
		t.Errorf("reader has fields beyond the directory: %v", rt)
	}
	for _, d := range f.Decls {
		g, ok := d.(*ast.GenDecl)
		if !ok || g.Tok != token.VAR {
			continue
		}
		for _, s := range g.Specs {
			for _, name := range s.(*ast.ValueSpec).Names {
				if name.Name != "readID" && name.Name != "readVersion" {
					t.Errorf("read.go declares the variable %s", name.Name)
				}
			}
		}
	}
}
