package arch

import (
	"fmt"
	"go/ast"
	"go/importer"
	"go/parser"
	"go/token"
	"go/types"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"
)

const modulePath = "github.com/ChristophBe/blueprint"

// pkgInfo is one parsed and type-checked non-test package.
type pkgInfo struct {
	path  string // import path
	fset  *token.FileSet
	files []*ast.File
	pkg   *types.Package
	info  *types.Info
}

// rel is the import path without the module prefix ("internal/engine").
func (p *pkgInfo) rel() string { return strings.TrimPrefix(p.path, modulePath+"/") }

// pos formats a position as repo-relative file:line.
func (p *pkgInfo) pos(n ast.Node) string {
	pp := p.fset.Position(n.Pos())
	if i := strings.Index(pp.Filename, p.rel()); i >= 0 {
		pp.Filename = pp.Filename[i:]
	}
	return fmt.Sprintf("%s:%d", pp.Filename, pp.Line)
}

// loader type-checks module packages from source and everything else through
// the stdlib source importer.
type loader struct {
	root  string
	fset  *token.FileSet
	std   types.Importer
	pkgs  map[string]*pkgInfo
	stack map[string]bool
}

func (l *loader) Import(path string) (*types.Package, error) {
	if !strings.HasPrefix(path, modulePath+"/") {
		return l.std.Import(path)
	}
	p, err := l.load(path)
	if err != nil {
		return nil, err
	}
	return p.pkg, nil
}

func (l *loader) load(path string) (*pkgInfo, error) {
	if p, ok := l.pkgs[path]; ok {
		return p, nil
	}
	if l.stack[path] {
		return nil, fmt.Errorf("import cycle through %s", path)
	}
	l.stack[path] = true
	defer delete(l.stack, path)

	dir := filepath.Join(l.root, strings.TrimPrefix(path, modulePath+"/"))
	files, err := parseDir(l.fset, dir)
	if err != nil {
		return nil, err
	}
	p := &pkgInfo{path: path, fset: l.fset, files: files}
	if err := p.check(l); err != nil {
		return nil, err
	}
	l.pkgs[path] = p
	return p, nil
}

func parseDir(fset *token.FileSet, dir string) ([]*ast.File, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, err
	}
	var files []*ast.File
	for _, e := range entries {
		n := e.Name()
		if e.IsDir() || !strings.HasSuffix(n, ".go") || strings.HasSuffix(n, "_test.go") {
			continue
		}
		f, err := parser.ParseFile(fset, filepath.Join(dir, n), nil, parser.ParseComments)
		if err != nil {
			return nil, err
		}
		files = append(files, f)
	}
	return files, nil
}

func (p *pkgInfo) check(imp types.Importer) error {
	p.info = &types.Info{
		Types: map[ast.Expr]types.TypeAndValue{},
		Defs:  map[*ast.Ident]types.Object{},
		Uses:  map[*ast.Ident]types.Object{},
	}
	conf := types.Config{Importer: imp}
	pkg, err := conf.Check(p.path, p.fset, p.files, p.info)
	if err != nil {
		return err
	}
	p.pkg = pkg
	return nil
}

var cached []*pkgInfo

// modulePackages returns every non-test package of the module, sorted by path.
func modulePackages(t *testing.T) []*pkgInfo {
	t.Helper()
	if cached != nil {
		return cached
	}
	root, err := filepath.Abs("../..")
	if err != nil {
		t.Fatal(err)
	}
	fset := token.NewFileSet()
	l := &loader{
		root: root, fset: fset, pkgs: map[string]*pkgInfo{}, stack: map[string]bool{},
		std: importer.ForCompiler(fset, "source", nil),
	}
	var paths []string
	for _, top := range []string{"cmd", "internal"} {
		err := filepath.WalkDir(filepath.Join(root, top), func(p string, d os.DirEntry, err error) error {
			if err != nil || !d.IsDir() {
				return err
			}
			if fs, _ := parseDir(token.NewFileSet(), p); len(fs) > 0 {
				r, _ := filepath.Rel(root, p)
				paths = append(paths, modulePath+"/"+filepath.ToSlash(r))
			}
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	sort.Strings(paths)
	for _, p := range paths {
		pi, err := l.load(p)
		if err != nil {
			t.Fatalf("load %s: %v", p, err)
		}
		cached = append(cached, pi)
	}
	return cached
}

// checkSource type-checks one in-memory file (stdlib imports only), for the
// self-tests that prove each rule really flags what it should.
func checkSource(t *testing.T, path, src string) *pkgInfo {
	t.Helper()
	fset := token.NewFileSet()
	f, err := parser.ParseFile(fset, "x.go", src, 0)
	if err != nil {
		t.Fatal(err)
	}
	p := &pkgInfo{path: modulePath + "/" + path, fset: fset, files: []*ast.File{f}}
	if err := p.check(importer.ForCompiler(fset, "source", nil)); err != nil {
		t.Fatal(err)
	}
	return p
}

// parseOnly parses without type-checking, for import-only rules whose
// snippets import module packages that checkSource cannot resolve.
func parseOnly(t *testing.T, path, src string) *pkgInfo {
	t.Helper()
	fset := token.NewFileSet()
	f, err := parser.ParseFile(fset, "x.go", src, 0)
	if err != nil {
		t.Fatal(err)
	}
	return &pkgInfo{path: modulePath + "/" + path, fset: fset, files: []*ast.File{f}}
}
