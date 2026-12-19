package main

import (
	"go/parser"
	"go/token"
	"io/fs"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

const module = "github.com/nnishant776/fleet-manager/tools/fleetmgr"

// layers puts every package of this module in a layer. A package imports
// only from layers below its own: what it is built on lies lower down, and
// nothing low knows what is built on it. A new package goes in a layer here;
// this test fails until it does.
var layers = map[string]int{
	// Libraries that know nothing of the rest of the module.
	"internal/run":              0,
	"internal/report":           0,
	"internal/appdirs":          0,
	"internal/fsx":              0,
	"internal/agekey":           0,
	"internal/yamlx":            0,
	"internal/nixedit":          0,
	"internal/termsvg":          0,
	"internal/book":             0,
	"internal/delivery":         0,
	"internal/delivery/ocitest": 0,

	// The engine and the terminal UI share a layer, so neither imports the
	// other: a run speaks to a report.Frontend, and cli joins the two.
	"internal/ui":     1,
	"internal/engine": 1,

	// Libraries that know the hosts, and nothing of the engine.
	"internal/remote":     1,
	"internal/gitrepo":    1,
	"internal/enrollment": 1,
	"internal/forge":      1,
	"internal/inventory":  1,

	"internal/cli":          2,
	"internal/trust":        2,
	"internal/forge/github": 2,
	"internal/forge/gitea":  2,
	"internal/runbook":      2,

	"internal/fleetmgr": 3,
	"internal/secrets":  4,
	"flows":             5,
	".":                 6,
}

// The packages' own files, not their tests, keep to the layers: a test may
// use any package to set up what it checks.
func TestPackagesImportOnlyFromLowerLayers(t *testing.T) {
	unplaced := map[string]bool{}
	err := filepath.WalkDir(".", func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			if path != "." && (strings.HasPrefix(d.Name(), ".") || d.Name() == "testdata") {
				return filepath.SkipDir
			}
			return nil
		}
		if !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
			return nil
		}
		pkg := filepath.ToSlash(filepath.Dir(path))
		layer, ok := layers[pkg]
		if !ok {
			if !unplaced[pkg] {
				unplaced[pkg] = true
				t.Errorf("the package %s is in no layer: put it in one in layers_test.go", pkg)
			}
			return nil
		}
		f, err := parser.ParseFile(token.NewFileSet(), path, nil, parser.ImportsOnly)
		if err != nil {
			return err
		}
		for _, imp := range f.Imports {
			p, err := strconv.Unquote(imp.Path.Value)
			if err != nil {
				return err
			}
			rel, ours := strings.CutPrefix(p, module+"/")
			if !ours {
				continue
			}
			if l, ok := layers[rel]; !ok || l >= layer {
				t.Errorf("%s imports %s, which is not in a layer below %s's (%d)", path, rel, pkg, layer)
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}
