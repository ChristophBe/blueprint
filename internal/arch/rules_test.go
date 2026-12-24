package arch

import (
	"fmt"
	"go/ast"
	"go/types"
	"sort"
	"strconv"
	"strings"
)

// allowedImports lists, per package, the module packages it may import.
// Dependencies point inward: cmd -> app/ui/mcp -> engine -> workflow/store.
// A package missing here fails the layering test, so new packages must be
// placed on purpose.
var allowedImports = map[string][]string{
	"cmd/dev-flow":      {"internal/app", "internal/engine", "internal/mcp", "internal/store", "internal/ui"},
	"internal/app":      {"internal/engine", "internal/executor", "internal/store", "internal/workflow"},
	"internal/mcp":      {"internal/app", "internal/store", "internal/workflow"},
	"internal/ui":       {"internal/app", "internal/store", "internal/workflow"},
	"internal/engine":   {"internal/store", "internal/workflow"},
	"internal/executor": {},
	"internal/store":    {},
	"internal/workflow": {"internal/store"},
	"internal/arch":     {},
}

func checkLayering(p *pkgInfo) []string {
	allowed, ok := allowedImports[p.rel()]
	if !ok {
		return []string{p.rel() + ": package is not in allowedImports; place it in the layering table"}
	}
	var out []string
	for _, f := range p.files {
		for _, im := range f.Imports {
			path, _ := strconv.Unquote(im.Path.Value)
			if !strings.HasPrefix(path, modulePath+"/") {
				continue
			}
			dep := strings.TrimPrefix(path, modulePath+"/")
			if !contains(allowed, dep) {
				out = append(out, fmt.Sprintf("%s: %s must not import %s", p.pos(im), p.rel(), dep))
			}
		}
	}
	return out
}

func contains(s []string, v string) bool {
	for _, x := range s {
		if x == v {
			return true
		}
	}
	return false
}

// concreteOnly are stdlib types an API must not demand: take the io interface
// (io.Reader, io.Writer, ...) instead, so callers and tests can pass fakes.
var concreteOnly = map[string]bool{
	"os.File": true, "os/exec.Cmd": true, "net/http.Client": true, "database/sql.DB": true,
}

// funcs yields every exported function and method of an exported (or
// exported-through-embedding-free) receiver, i.e. the package's public API.
func exportedFuncs(p *pkgInfo) []*ast.FuncDecl {
	var out []*ast.FuncDecl
	for _, f := range p.files {
		for _, d := range f.Decls {
			fd, ok := d.(*ast.FuncDecl)
			if !ok || !fd.Name.IsExported() {
				continue
			}
			if fd.Recv != nil && !recvExported(fd.Recv.List[0].Type) {
				continue
			}
			out = append(out, fd)
		}
	}
	return out
}

func recvExported(e ast.Expr) bool {
	switch t := e.(type) {
	case *ast.StarExpr:
		return recvExported(t.X)
	case *ast.IndexExpr:
		return recvExported(t.X)
	case *ast.Ident:
		return t.IsExported()
	}
	return false
}

// checkAcceptInterfaces flags exported parameters that demand a concrete
// stdlib type where an interface exists.
func checkAcceptInterfaces(p *pkgInfo) []string {
	var out []string
	for _, fd := range exportedFuncs(p) {
		for _, field := range fd.Type.Params.List {
			t := p.info.TypeOf(field.Type)
			if t == nil {
				continue
			}
			if ptr, ok := t.(*types.Pointer); ok {
				t = ptr.Elem()
			}
			if n, ok := t.(*types.Named); ok && n.Obj().Pkg() != nil {
				if concreteOnly[n.Obj().Pkg().Path()+"."+n.Obj().Name()] {
					out = append(out, fmt.Sprintf("%s: %s accepts %s; accept an interface (io.Reader/io.Writer/...)",
						p.pos(field), fd.Name.Name, types.TypeString(p.info.TypeOf(field.Type), nil)))
				}
			}
		}
	}
	return out
}

// returnAllowlist holds "pkg.Func" entries that may return an interface, each
// with a reason. It should only shrink.
var returnAllowlist = map[string]string{}

// checkReturnStructs flags exported functions and methods that return an
// interface declared in this module. error, any and stdlib interfaces
// (io.Reader, fmt.Stringer, ...) are fine; the rule is about handing callers
// an abstraction of our own type instead of the concrete struct.
func checkReturnStructs(p *pkgInfo) []string {
	var out []string
	for _, fd := range exportedFuncs(p) {
		if fd.Type.Results == nil {
			continue
		}
		name := p.rel() + "." + fd.Name.Name
		if _, ok := returnAllowlist[name]; ok {
			continue
		}
		for _, r := range fd.Type.Results.List {
			if isModuleInterface(p.info.TypeOf(r.Type)) {
				out = append(out, fmt.Sprintf("%s: %s returns interface %s; return the concrete struct",
					p.pos(r), fd.Name.Name, types.TypeString(p.info.TypeOf(r.Type), nil)))
			}
		}
	}
	return out
}

func isModuleInterface(t types.Type) bool {
	if t == nil {
		return false
	}
	if ptr, ok := t.(*types.Pointer); ok {
		t = ptr.Elem() // pointer to interface is just as wrong, and rare
	}
	n, ok := t.(*types.Named)
	if !ok || n.Obj().Pkg() == nil {
		return false
	}
	if _, isIface := n.Underlying().(*types.Interface); !isIface {
		return false
	}
	return strings.HasPrefix(n.Obj().Pkg().Path(), modulePath)
}

// maxInterfaceMethods is "small interfaces", measured on the method set.
const maxInterfaceMethods = 5

// noInterfaces are packages that implement behaviour for others and so must
// not declare interfaces: the consumer declares what it needs.
var noInterfaces = map[string]bool{
	"internal/executor": true, "internal/store": true, "internal/workflow": true, "internal/app": true,
}

// checkInterfaces enforces that interfaces are small, declared by consumers,
// and used where they are declared.
func checkInterfaces(p *pkgInfo) []string {
	var out []string
	used := map[types.Object]bool{}
	for _, o := range p.info.Uses {
		used[o] = true
	}
	for _, f := range p.files {
		for _, d := range f.Decls {
			gd, ok := d.(*ast.GenDecl)
			if !ok {
				continue
			}
			for _, s := range gd.Specs {
				ts, ok := s.(*ast.TypeSpec)
				if !ok {
					continue
				}
				if _, ok := ts.Type.(*ast.InterfaceType); !ok {
					continue
				}
				obj := p.info.Defs[ts.Name]
				iface, _ := obj.Type().Underlying().(*types.Interface)
				switch {
				case noInterfaces[p.rel()]:
					out = append(out, fmt.Sprintf("%s: %s must not declare interface %s; declare it in the consuming package", p.pos(ts), p.rel(), ts.Name.Name))
				case iface != nil && iface.NumMethods() > maxInterfaceMethods:
					out = append(out, fmt.Sprintf("%s: interface %s has %d methods (max %d)", p.pos(ts), ts.Name.Name, iface.NumMethods(), maxInterfaceMethods))
				case !used[obj] && !ts.Name.IsExported():
					out = append(out, fmt.Sprintf("%s: interface %s is never used (speculative abstraction)", p.pos(ts), ts.Name.Name))
				}
			}
		}
	}
	return out
}

// checkNoPanic enforces "return errors, don't panic" outside tests.
func checkNoPanic(p *pkgInfo) []string {
	var out []string
	for _, f := range p.files {
		ast.Inspect(f, func(n ast.Node) bool {
			if c, ok := n.(*ast.CallExpr); ok {
				if id, ok := c.Fun.(*ast.Ident); ok && id.Name == "panic" && p.info.Uses[id] == types.Universe.Lookup("panic") {
					out = append(out, fmt.Sprintf("%s: panic; return an error instead", p.pos(c)))
				}
			}
			return true
		})
	}
	return out
}

func sorted(s []string) []string { sort.Strings(s); return s }
