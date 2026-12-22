package deadcode

import (
	"reflect"
	"testing"
)

func TestParseOutputGroupsAndSorts(t *testing.T) {
	raw := `
internal/archmap/anomalies.go:402:6: unreachable func: CosineSimilarity
internal/decisions/client.go:162:18: unreachable func: Client.Model
internal/decisions/client.go:165:18: unreachable func: (*Client).Backend
cmd/go-hygiene/main.go:10:2: unreachable func: unusedHelper
`
	res := ParseOutput(raw, "", nil)
	if res.TotalUnreachable != 4 {
		t.Fatalf("TotalUnreachable = %d, want 4", res.TotalUnreachable)
	}
	if len(res.Packages) != 3 {
		t.Fatalf("len(Packages) = %d, want 3", len(res.Packages))
	}

	wantPkgs := []string{"cmd/go-hygiene", "internal/archmap", "internal/decisions"}
	var gotPkgs []string
	for _, g := range res.Packages {
		gotPkgs = append(gotPkgs, g.Package)
	}
	if !reflect.DeepEqual(gotPkgs, wantPkgs) {
		t.Errorf("Packages = %v, want %v", gotPkgs, wantPkgs)
	}

	// Check internal/decisions funcs
	decGroup := res.Packages[2]
	if len(decGroup.Funcs) != 2 {
		t.Fatalf("len(decGroup.Funcs) = %d, want 2", len(decGroup.Funcs))
	}
	if decGroup.Funcs[0].Name != "Client.Model" || decGroup.Funcs[0].Line != 162 || decGroup.Funcs[0].Col != 18 {
		t.Errorf("unexpected func 0: %#v", decGroup.Funcs[0])
	}
	if decGroup.Funcs[1].Name != "(*Client).Backend" || decGroup.Funcs[1].Line != 165 || decGroup.Funcs[1].Col != 18 {
		t.Errorf("unexpected func 1: %#v", decGroup.Funcs[1])
	}
}

func TestParseOutputWithAllowPrefixFiltering(t *testing.T) {
	raw := `
internal/archmap/anomalies.go:402:6: unreachable func: CosineSimilarity
internal/decisions/client.go:162:18: unreachable func: Client.Model
internal/jev/client.go:50:6: unreachable func: JevHelper
`
	res := ParseOutput(raw, "", []string{"internal/jev", "internal/archmap"})
	if res.TotalUnreachable != 1 {
		t.Fatalf("TotalUnreachable = %d, want 1", res.TotalUnreachable)
	}
	if res.FilteredOut != 2 {
		t.Fatalf("FilteredOut = %d, want 2", res.FilteredOut)
	}
	if len(res.Packages) != 1 {
		t.Fatalf("len(Packages) = %d, want 1", len(res.Packages))
	}
	if res.Packages[0].Package != "internal/decisions" {
		t.Errorf("remaining package = %q, want internal/decisions", res.Packages[0].Package)
	}
	if res.Unreachable[0].Name != "Client.Model" {
		t.Errorf("remaining func = %q, want Client.Model", res.Unreachable[0].Name)
	}
}

func TestParseOutputHandlesAbsolutePathsRelativeToRepo(t *testing.T) {
	raw := `
/Users/brian/code/myrepo/internal/pkg/foo.go:20:5: unreachable func: FooHelper
`
	res := ParseOutput(raw, "/Users/brian/code/myrepo", nil)
	if res.TotalUnreachable != 1 {
		t.Fatalf("TotalUnreachable = %d, want 1", res.TotalUnreachable)
	}
	if res.Unreachable[0].Path != "internal/pkg/foo.go" {
		t.Errorf("Path = %q, want internal/pkg/foo.go", res.Unreachable[0].Path)
	}
	if res.Unreachable[0].Package != "internal/pkg" {
		t.Errorf("Package = %q, want internal/pkg", res.Unreachable[0].Package)
	}
}
