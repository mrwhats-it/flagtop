// Package scan finds feature-flag references in a source tree, so flagtop can
// tell which flags are still used in code and which code uses missing flags.
package scan

import (
	"bufio"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
)

// Ref is one place in the code that mentions a flag.
type Ref struct {
	Flag string `json:"flag"`
	File string `json:"file"`
	Line int    `json:"line"`
	Text string `json:"text"`
}

// Result of scanning a tree.
type Result struct {
	Root     string         `json:"root"`
	Files    int            `json:"files_scanned"`
	Refs     []Ref          `json:"refs"`
	Counts   map[string]int `json:"counts"`  // known flag -> refs
	Unknown  []Ref          `json:"unknown"` // SDK calls naming flags that don't exist
}

var skipDirs = map[string]bool{
	".git": true, "node_modules": true, "vendor": true, "dist": true, "build": true,
	".next": true, "target": true, "__pycache__": true, ".venv": true, "venv": true, ".idea": true,
}

var codeExt = map[string]bool{
	".go": true, ".js": true, ".jsx": true, ".ts": true, ".tsx": true, ".mjs": true, ".cjs": true,
	".py": true, ".rb": true, ".java": true, ".kt": true, ".swift": true, ".dart": true, ".php": true,
	".cs": true, ".rs": true, ".vue": true, ".svelte": true, ".ex": true, ".exs": true, ".scala": true,
}

// quoted string literals that could be a flag name
var quoted = regexp.MustCompile("[\"'`]([A-Za-z0-9_.:\\-]{2,100})[\"'`]")

// Flagsmith SDK calls across languages, e.g. hasFeature("x"), is_feature_enabled("x").
var sdkCall = regexp.MustCompile("(?i)(hasFeature|isFeatureEnabled|is_feature_enabled|getValue|getFeatureValue|get_feature_value|IsFeatureEnabled|GetFeatureValue|getFlag|get_flag|useFlags)\\(\\s*\\[?\\s*[\"'`]([A-Za-z0-9_.:\\-]{2,100})[\"'`]")

const maxFile = 1 << 20 // skip files over 1 MiB (generated/minified)

// Scan walks root and records references to any of the known flag names.
func Scan(root string, known []string) (*Result, error) {
	set := make(map[string]bool, len(known))
	for _, k := range known {
		set[k] = true
	}
	res := &Result{Root: root, Counts: make(map[string]int, len(known))}
	for _, k := range known {
		res.Counts[k] = 0
	}
	seenUnknown := map[string]bool{}
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil // unreadable entries are skipped, not fatal
		}
		if d.IsDir() {
			if path != root && (skipDirs[d.Name()] || strings.HasPrefix(d.Name(), ".")) {
				return filepath.SkipDir
			}
			return nil
		}
		if !codeExt[strings.ToLower(filepath.Ext(path))] {
			return nil
		}
		if info, err := d.Info(); err != nil || info.Size() > maxFile {
			return nil
		}
		f, err := os.Open(path)
		if err != nil {
			return nil
		}
		defer f.Close()
		res.Files++
		rel, _ := filepath.Rel(root, path)
		sc := bufio.NewScanner(f)
		sc.Buffer(make([]byte, 64*1024), maxFile)
		n := 0
		for sc.Scan() {
			n++
			line := sc.Text()
			if !strings.ContainsAny(line, "\"'`") {
				continue
			}
			hit := map[string]bool{}
			for _, m := range quoted.FindAllStringSubmatch(line, -1) {
				name := m[1]
				if set[name] && !hit[name] {
					hit[name] = true
					res.Counts[name]++
					res.Refs = append(res.Refs, Ref{Flag: name, File: rel, Line: n, Text: clip(strings.TrimSpace(line), 160)})
				}
			}
			for _, m := range sdkCall.FindAllStringSubmatch(line, -1) {
				name := m[2]
				if !set[name] && !seenUnknown[name+"\x00"+rel] {
					seenUnknown[name+"\x00"+rel] = true
					res.Unknown = append(res.Unknown, Ref{Flag: name, File: rel, Line: n, Text: clip(strings.TrimSpace(line), 160)})
				}
			}
		}
		return nil
	})
	sort.SliceStable(res.Refs, func(i, j int) bool {
		if res.Refs[i].Flag != res.Refs[j].Flag {
			return res.Refs[i].Flag < res.Refs[j].Flag
		}
		if res.Refs[i].File != res.Refs[j].File {
			return res.Refs[i].File < res.Refs[j].File
		}
		return res.Refs[i].Line < res.Refs[j].Line
	})
	return res, err
}

// RefsFor returns the references to one flag.
func (r *Result) RefsFor(flag string) []Ref {
	var out []Ref
	for _, x := range r.Refs {
		if x.Flag == flag {
			out = append(out, x)
		}
	}
	return out
}

func clip(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n-1]) + "…"
}
