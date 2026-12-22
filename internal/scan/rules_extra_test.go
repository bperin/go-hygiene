package scan

import (
	"testing"

	"github.com/bperin/go-hygiene/internal/constants"
)

func TestScanCompiledRegexAndFailRegex(t *testing.T) {
	dir := t.TempDir()

	writeTempFile(t, dir, "internal/parse/parse.go", `package parse
import "regexp"
var pat = regexp.MustCompile("abc")
func Check(s string) bool {
	re, err := regexp.Compile(s)
	return err == nil && re != nil
}
`)
	writeTempFile(t, dir, "internal/parse/parse_test.go", `package parse
import "regexp"
var testPat = regexp.MustCompile("xyz")
`)

	res, err := Scan(dir, Options{})
	if err != nil {
		t.Fatalf("Scan: %v", err)
	}
	got := res.Counts[constants.RuleCompiledRegex]
	if got.Prod != 2 || got.Test != 1 {
		t.Errorf("compiled_regex: got (prod=%d, test=%d), want (prod=2, test=1); findings=%+v", got.Prod, got.Test, res.Findings)
	}
	if n := len(res.BlockingFindingsWithFlags(false, false, false)); n != 0 {
		t.Errorf("blocking (failRegex=false) = %d, want 0", n)
	}
	if n := len(res.BlockingFindingsWithFlags(false, false, true)); n != 2 {
		t.Errorf("blocking (failRegex=true) = %d, want 2", n)
	}
}

func TestScanInlineBinaryFixtureWarningOnly(t *testing.T) {
	dir := t.TempDir()

	writeTempFile(t, dir, "internal/pdf/pdf_test.go", `package pdf
func fixtures() ([]byte, []byte, string, string, string) {
	png := []byte{0x89, 0x50, 0x4e, 0x47, 0x0d, 0x0a}
	raw := []byte("\x89PNG\r\n\x1a\n")
	p1 := "1 0 obj\nendobj\n"
	p2 := "xref\n0 1\n"
	p3 := "startxref\n0\n%%EOF"
	return png, raw, p1, p2, p3
}
`)
	// Short []byte literal and production code must not trigger.
	writeTempFile(t, dir, "internal/pdf/clean_test.go", `package pdf
func short() []byte { return []byte{0x01, 0x02, 0x03} }
`)
	writeTempFile(t, dir, "internal/pdf/prod.go", `package pdf
func magic() []byte { return []byte{0x89, 0x50, 0x4e, 0x47} }
`)

	res, err := Scan(dir, Options{})
	if err != nil {
		t.Fatalf("Scan: %v", err)
	}
	got := res.Counts[constants.RuleInlineBinaryFixture]
	if got.Prod != 0 || got.Test != 5 {
		t.Errorf("inline_binary_fixture: got (prod=%d, test=%d), want (prod=0, test=5); findings=%+v", got.Prod, got.Test, res.Findings)
	}
	if n := len(res.BlockingFindingsWithFlags(true, true, true)); n != 0 {
		t.Errorf("inline_binary_fixture must stay warning-only, got blocking=%d", n)
	}
}
