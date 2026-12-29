package arch

import (
	"strings"
	"testing"
)

// run applies a rule to every module package and fails with all violations.
func run(t *testing.T, rule func(*pkgInfo) []string) {
	t.Helper()
	var all []string
	for _, p := range modulePackages(t) {
		all = append(all, rule(p)...)
	}
	if len(all) > 0 {
		t.Errorf("%d architecture violation(s):\n  %s", len(all), strings.Join(sorted(all), "\n  "))
	}
}

func TestLayering(t *testing.T)                   { run(t, checkLayering) }
func TestAcceptInterfaces(t *testing.T)           { run(t, checkAcceptInterfaces) }
func TestReturnStructs(t *testing.T)              { run(t, checkReturnStructs) }
func TestInterfacesAreSmallAndLocal(t *testing.T) { run(t, checkInterfaces) }
func TestNoPanic(t *testing.T)                    { run(t, checkNoPanic) }

// TestRulesFlagViolations proves each rule fires on a violating snippet, so a
// broken checker cannot silently pass the real code.
func TestRulesFlagViolations(t *testing.T) {
	tests := []struct {
		name  string
		rule  func(*pkgInfo) []string
		path  string
		src   string
		match string
	}{
		{"accepts concrete file", checkAcceptInterfaces, "internal/x",
			"package x\nimport \"os\"\nfunc Dump(f *os.File) {}", "accepts *os.File"},
		{"returns module interface", checkReturnStructs, "internal/x",
			"package x\ntype I interface{ M() }\ntype S struct{}\nfunc (S) M() {}\nfunc New() I { return S{} }", "returns interface"},
		{"method returns module interface", checkReturnStructs, "internal/x",
			"package x\ntype I interface{ M() }\ntype S struct{}\nfunc (S) M() {}\nfunc (s *S) Get() I { return s }", "returns interface"},
		{"large interface", checkInterfaces, "internal/x",
			"package x\ntype I interface{ A(); B(); C(); D(); E(); F() }\nvar _ I", "6 methods"},
		{"unused interface", checkInterfaces, "internal/x",
			"package x\ntype i interface{ A() }", "never used"},
		{"provider declares interface", checkInterfaces, "internal/executor",
			"package x\ntype I interface{ A() }\nvar _ I", "must not declare interface"},
		{"panic", checkNoPanic, "internal/x",
			"package x\nfunc F() { panic(\"no\") }", "panic"},
		{"unknown package", checkLayering, "internal/new",
			"package x", "not in allowedImports"},
		{"forbidden import", checkLayering, "internal/engine",
			"package x\nimport _ \"github.com/ChristophBe/blueprint/internal/ui\"", "must not import internal/ui"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var p *pkgInfo
			if strings.Contains(tt.src, modulePath) {
				p = parseOnly(t, tt.path, tt.src)
			} else {
				p = checkSource(t, tt.path, tt.src)
			}
			got := strings.Join(tt.rule(p), "\n")
			if !strings.Contains(got, tt.match) {
				t.Errorf("want violation containing %q, got %q", tt.match, got)
			}
		})
	}
}

// TestRulesAcceptCompliantCode guards against false positives.
func TestRulesAcceptCompliantCode(t *testing.T) {
	p := checkSource(t, "internal/x", `package x
import ("io"; "fmt")
type S struct{}
func New(w io.Writer) (*S, error) { fmt.Fprint(w, ""); return &S{}, nil }
func (s *S) Reader() io.Reader { return nil }
type w interface{ Write() }
func use(x w) {}
`)
	for name, rule := range map[string]func(*pkgInfo) []string{
		"accept": checkAcceptInterfaces, "return": checkReturnStructs, "iface": checkInterfaces, "panic": checkNoPanic,
	} {
		if v := rule(p); len(v) > 0 {
			t.Errorf("%s: unexpected violations %v", name, v)
		}
	}
}

// TestLoadsEveryPackage guards the loader: an empty package list would make
// every rule pass vacuously.
func TestLoadsEveryPackage(t *testing.T) {
	if n := len(modulePackages(t)); n < len(allowedImports)-1 {
		t.Errorf("loaded %d packages, expected at least %d", n, len(allowedImports)-1)
	}
}
