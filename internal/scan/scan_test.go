package scan

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func write(t *testing.T, dir, name, body string) {
	t.Helper()
	p := filepath.Join(dir, name)
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestScan(t *testing.T) {
	d := t.TempDir()
	write(t, d, "web/checkout.ts", "if (flagsmith.hasFeature('new_checkout')) {\n  show()\n}\nconst x = flagsmith.getValue(\"ghost_flag\")\n")
	write(t, d, "api/app.py", "if flags.is_feature_enabled(\"dark_mode\"):\n    pass\n# new_checkout mentioned without quotes\n")
	write(t, d, "node_modules/lib/x.js", "hasFeature('dark_mode')\n")
	write(t, d, "README.md", "'new_checkout'\n")
	write(t, d, ".hidden/x.go", `"dark_mode"`)
	write(t, d, "big.js", strings.Repeat("a", 2<<20))

	res, err := Scan(d, []string{"new_checkout", "dark_mode", "unused_flag"})
	if err != nil {
		t.Fatal(err)
	}
	if res.Counts["new_checkout"] != 1 || res.Counts["dark_mode"] != 1 || res.Counts["unused_flag"] != 0 {
		t.Fatalf("counts: %v", res.Counts)
	}
	if len(res.Unknown) != 1 || res.Unknown[0].Flag != "ghost_flag" || res.Unknown[0].Line != 4 {
		t.Fatalf("unknown: %+v", res.Unknown)
	}
	if r := res.RefsFor("new_checkout"); len(r) != 1 || r[0].File != filepath.Join("web", "checkout.ts") || r[0].Line != 1 {
		t.Fatalf("refs: %+v", r)
	}
	if res.Files != 2 {
		t.Errorf("should skip node_modules, hidden dirs, non-code and huge files; scanned %d", res.Files)
	}
}

func TestScanMissingDir(t *testing.T) {
	res, err := Scan(filepath.Join(t.TempDir(), "nope"), []string{"a"})
	if err != nil || res.Files != 0 {
		t.Fatalf("missing dir should be empty, not fatal: %v %d", err, res.Files)
	}
}
