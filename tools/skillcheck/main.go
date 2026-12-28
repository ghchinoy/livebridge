// Copyright 2026 Google LLC
//
// Licensed under the Apache License, Version 2.0 (the "License");
// you may not use this file except in compliance with the License.
// You may obtain a copy of the License at
//
//     http://www.apache.org/licenses/LICENSE-2.0
//
// Unless required by applicable law or agreed to in writing, software
// distributed under the License is distributed on an "AS IS" BASIS,
// WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
// See the License for the specific language governing permissions and
// limitations under the License.

// Command skillcheck verifies that the bundled livebridge agent skill
// (.agents/skills/livebridge/) is packaged in npm tarballs, stays in version
// lockstep with package.json, uses portable links, and contains Go recipes
// that compile cleanly against the root livebridge Go module.
package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
)

const (
	skillRelDir    = ".agents/skills/livebridge"
	skillMDRel     = ".agents/skills/livebridge/SKILL.md"
	cheatsheetRel  = ".agents/skills/livebridge/references/api-cheatsheet.md"
	rootModulePath = "github.com/ghchinoy/livebridge"
)

var (
	cheatsheetVersionRe = regexp.MustCompile("`v([0-9]+\\.[0-9]+\\.[0-9]+(?:-[0-9A-Za-z.-]+)?)`")
	inlineCodeRe        = regexp.MustCompile("`[^`]*`")
	markdownLinkRe      = regexp.MustCompile(`!?\[[^\]]*\]\(([^)]+)\)`)
)

// knownImports maps package identifiers used in SKILL.md Go recipes to their
// canonical import paths.
var knownImports = map[string]string{
	"context":      "context",
	"fmt":          "fmt",
	"io":           "io",
	"log":          "log",
	"http":         "net/http",
	"os":           "os",
	"time":         "time",
	"livebridge":   "github.com/ghchinoy/livebridge",
	"auth":         "github.com/ghchinoy/livebridge/auth",
	"browser":      "github.com/ghchinoy/livebridge/browser",
	"interactions": "github.com/ghchinoy/livebridge/interactions",
	"managedagent": "github.com/ghchinoy/livebridge/managedagent",
	"genai":        "google.golang.org/genai",
}

func main() {
	repoRoot := "."
	if len(os.Args) > 1 {
		repoRoot = os.Args[1]
	}

	absRoot, err := filepath.Abs(repoRoot)
	if err != nil {
		fmt.Fprintf(os.Stderr, "skillcheck: resolve path %q: %v\n", repoRoot, err)
		os.Exit(1)
	}

	if err := runAllChecks(absRoot); err != nil {
		fmt.Fprintf(os.Stderr, "skillcheck: %v\n", err)
		os.Exit(1)
	}
	fmt.Println("Skill checks verified: npm tarball, version lockstep, portable links, and Go snippet compilation.")
}

func runAllChecks(repoRoot string) error {
	if err := checkTarball(repoRoot); err != nil {
		return err
	}
	if err := checkVersionLockstep(repoRoot); err != nil {
		return err
	}
	if err := checkPortableLinks(filepath.Join(repoRoot, skillRelDir)); err != nil {
		return err
	}
	if err := checkGoSnippets(repoRoot, filepath.Join(repoRoot, skillMDRel)); err != nil {
		return err
	}
	return nil
}

type npmPackEntry struct {
	Files []struct {
		Path string `json:"path"`
	} `json:"files"`
}

func checkTarball(repoRoot string) error {
	cacheDir, err := os.MkdirTemp("", "livebridge-npm-cache-*")
	if err != nil {
		return fmt.Errorf("create temp npm cache dir: %w", err)
	}
	defer func() { _ = os.RemoveAll(cacheDir) }()

	cmd := exec.Command("npm", "pack", "--dry-run", "--json")
	cmd.Dir = repoRoot
	cmd.Env = append(os.Environ(), "npm_config_cache="+cacheDir)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		return fmt.Errorf("npm pack --dry-run --json failed: %v\n%s", err, strings.TrimSpace(stderr.String()))
	}
	return verifyTarballJSON(out)
}

func parseTarballEntries(raw []byte) ([]npmPackEntry, error) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 {
		return nil, fmt.Errorf("npm pack --dry-run --json returned empty output")
	}
	// If prepack lifecycle scripts wrote non-JSON lines to stdout before the
	// JSON payload, advance to the start of the JSON array/object.
	if trimmed[0] != '[' && trimmed[0] != '{' {
		for _, marker := range [][]byte{[]byte("\n["), []byte("\n{")} {
			if idx := bytes.Index(trimmed, marker); idx >= 0 {
				trimmed = bytes.TrimSpace(trimmed[idx+1:])
				break
			}
		}
	}
	// npm <= 11 emits a JSON array of package entries: [{"files":[...]}].
	if trimmed[0] == '[' {
		var entries []npmPackEntry
		if err := json.Unmarshal(trimmed, &entries); err != nil {
			return nil, fmt.Errorf("parse npm pack JSON output: %w", err)
		}
		return entries, nil
	}
	// npm 12+ emits a JSON object keyed by package name: {"@scope/pkg":{"files":[...]}}.
	var byName map[string]npmPackEntry
	if err := json.Unmarshal(trimmed, &byName); err != nil {
		return nil, fmt.Errorf("parse npm pack JSON output: %w", err)
	}
	names := make([]string, 0, len(byName))
	for k := range byName {
		names = append(names, k)
	}
	sort.Strings(names)
	entries := make([]npmPackEntry, 0, len(names))
	for _, name := range names {
		if len(byName[name].Files) > 0 {
			entries = append(entries, byName[name])
		}
	}
	if len(entries) == 0 {
		var single npmPackEntry
		if err := json.Unmarshal(trimmed, &single); err == nil && len(single.Files) > 0 {
			entries = append(entries, single)
		}
	}
	return entries, nil
}

func verifyTarballJSON(raw []byte) error {
	entries, err := parseTarballEntries(raw)
	if err != nil {
		return err
	}
	if len(entries) == 0 {
		return fmt.Errorf("npm pack --dry-run --json returned no package entries")
	}

	packaged := make(map[string]bool, len(entries[0].Files))
	for _, f := range entries[0].Files {
		packaged[filepath.ToSlash(f.Path)] = true
	}

	required := []string{
		skillMDRel,
		cheatsheetRel,
		"dist/index.js",
		"dist/index.d.ts",
		"dist/lit/index.js",
		"dist/lit/index.d.ts",
		"browser/dist/livebridge.esm.js",
		"browser/dist/pcm-processor.js",
	}
	var missing []string
	for _, req := range required {
		if !packaged[req] {
			missing = append(missing, req)
		}
	}
	if len(missing) > 0 {
		return fmt.Errorf("npm tarball is missing required files: %s (check package.json files and prepack build)", strings.Join(missing, ", "))
	}
	return nil
}

func checkVersionLockstep(repoRoot string) error {
	pkgRaw, err := os.ReadFile(filepath.Join(repoRoot, "package.json"))
	if err != nil {
		return fmt.Errorf("read package.json: %w", err)
	}
	var pkg struct {
		Version string `json:"version"`
	}
	if err := json.Unmarshal(pkgRaw, &pkg); err != nil {
		return fmt.Errorf("parse package.json: %w", err)
	}
	if pkg.Version == "" {
		return fmt.Errorf("package.json has empty version")
	}

	cheatRaw, err := os.ReadFile(filepath.Join(repoRoot, cheatsheetRel))
	if err != nil {
		return fmt.Errorf("read %s: %w", cheatsheetRel, err)
	}
	return verifyCheatsheetVersion(pkg.Version, string(cheatRaw))
}

func verifyCheatsheetVersion(pkgVersion, cheatsheetContent string) error {
	lines := strings.Split(cheatsheetContent, "\n")
	limit := min(len(lines), 10)
	header := strings.Join(lines[:limit], "\n")

	matches := cheatsheetVersionRe.FindStringSubmatch(header)
	if len(matches) < 2 {
		return fmt.Errorf("%s header does not declare a `vX.Y.Z` version matching package.json (%s)", cheatsheetRel, pkgVersion)
	}
	found := matches[1]
	if found != pkgVersion {
		return fmt.Errorf("%s declares v%s, expected v%s (from package.json)", cheatsheetRel, found, pkgVersion)
	}
	return nil
}

func checkPortableLinks(skillDir string) error {
	var violations []string
	err := filepath.WalkDir(skillDir, func(path string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if d.IsDir() || !strings.HasSuffix(d.Name(), ".md") {
			return nil
		}
		raw, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(skillDir, path)
		fileViolations := findNonPortableLinks(skillDir, path, rel, string(raw))
		violations = append(violations, fileViolations...)
		return nil
	})
	if err != nil {
		return fmt.Errorf("walk %s: %w", skillDir, err)
	}
	if len(violations) > 0 {
		return fmt.Errorf("non-portable links in %s:\n  %s", skillRelDir, strings.Join(violations, "\n  "))
	}
	return nil
}

func findNonPortableLinks(skillDir, filePath, displayPath, content string) []string {
	var violations []string
	inFence := false
	absSkillDir, _ := filepath.Abs(skillDir)

	for i, line := range strings.Split(content, "\n") {
		trimmed := strings.TrimSpace(line)
		if strings.HasPrefix(trimmed, "```") {
			inFence = !inFence
			continue
		}
		if inFence {
			continue
		}
		prose := inlineCodeRe.ReplaceAllString(line, "")
		for _, m := range markdownLinkRe.FindAllStringSubmatch(prose, -1) {
			target := strings.TrimSpace(m[1])
			// Strip optional title: (url "title")
			if fields := strings.Fields(target); len(fields) > 0 {
				target = fields[0]
			}
			target = strings.Trim(target, "<>")
			if target == "" ||
				strings.HasPrefix(target, "http://") ||
				strings.HasPrefix(target, "https://") ||
				strings.HasPrefix(target, "mailto:") ||
				strings.HasPrefix(target, "#") {
				continue
			}

			// Strip query/fragment for filesystem validation.
			cleanTarget := target
			if idx := strings.IndexAny(cleanTarget, "?#"); idx >= 0 {
				cleanTarget = cleanTarget[:idx]
			}
			if cleanTarget == "" {
				continue
			}

			if strings.HasPrefix(cleanTarget, "/") || strings.Contains(cleanTarget, "..") {
				violations = append(violations, fmt.Sprintf("%s:%d: link %q escapes skill directory", displayPath, i+1, target))
				continue
			}

			resolved := filepath.Clean(filepath.Join(filepath.Dir(filePath), cleanTarget))
			absResolved, _ := filepath.Abs(resolved)
			if !strings.HasPrefix(absResolved, absSkillDir+string(filepath.Separator)) && absResolved != absSkillDir {
				violations = append(violations, fmt.Sprintf("%s:%d: link %q resolves outside skill directory", displayPath, i+1, target))
				continue
			}
			if _, err := os.Stat(absResolved); err != nil {
				violations = append(violations, fmt.Sprintf("%s:%d: link %q does not exist inside skill directory", displayPath, i+1, target))
			}
		}
	}
	return violations
}

type goSnippet struct {
	startLine int
	code      string
}

func extractGoSnippets(content string) []goSnippet {
	var snippets []goSnippet
	lines := strings.Split(content, "\n")
	inGo := false
	startLine := 0
	var buf []string

	for i, line := range lines {
		trimmed := strings.TrimSpace(line)
		if !inGo {
			if trimmed == "```go" {
				inGo = true
				startLine = i + 2 // 1-based first line inside fence
				buf = nil
			}
			continue
		}
		if strings.HasPrefix(trimmed, "```") {
			snippets = append(snippets, goSnippet{
				startLine: startLine,
				code:      strings.Join(buf, "\n"),
			})
			inGo = false
			continue
		}
		buf = append(buf, line)
	}
	return snippets
}

func isTopLevelBlock(code string) bool {
	for _, line := range strings.Split(code, "\n") {
		trimmed := strings.TrimSpace(line)
		if trimmed == "" || strings.HasPrefix(trimmed, "//") || strings.HasPrefix(trimmed, "/*") {
			continue
		}
		for _, kw := range []string{"package ", "type ", "func ", "var ", "const ", "import "} {
			if strings.HasPrefix(trimmed, kw) {
				return true
			}
		}
		return false
	}
	return false
}

func checkGoSnippets(repoRoot, skillMDPath string) error {
	raw, err := os.ReadFile(skillMDPath)
	if err != nil {
		return fmt.Errorf("read %s: %w", skillMDPath, err)
	}
	return compileGoSnippets(repoRoot, string(raw))
}

func compileGoSnippets(repoRoot, markdown string) error {
	snippets := extractGoSnippets(markdown)
	if len(snippets) == 0 {
		return fmt.Errorf("no ```go code blocks found in %s", skillMDRel)
	}

	tmpDir, err := os.MkdirTemp("", "livebridge-skillcheck-*")
	if err != nil {
		return fmt.Errorf("create temp dir: %w", err)
	}
	defer func() { _ = os.RemoveAll(tmpDir) }()

	if err := writeHarnessGoMod(repoRoot, tmpDir); err != nil {
		return err
	}

	// Write shared stubs representing variables assumed in SKILL.md recipes.
	const stubsSrc = `package skillcheck

import (
	"context"
	"net/http"

	"github.com/ghchinoy/livebridge"
)

var (
	ctx       = context.Background()
	clients   *livebridge.ClientPool
	mux       = http.NewServeMux()
	wsHandler http.Handler
)

func buildPNG(context.Context, map[string]any) ([]byte, error) { return nil, nil }
`
	if err := os.WriteFile(filepath.Join(tmpDir, "stubs.go"), []byte(stubsSrc), 0o600); err != nil {
		return fmt.Errorf("write stubs.go: %w", err)
	}

	for idx, s := range snippets {
		src, err := buildSnippetSource(idx+1, s)
		if err != nil {
			return fmt.Errorf("%s:%d: %w", skillMDRel, s.startLine, err)
		}
		filename := filepath.Join(tmpDir, fmt.Sprintf("snippet_%02d.go", idx+1))
		if err := os.WriteFile(filename, []byte(src), 0o600); err != nil {
			return fmt.Errorf("write %s: %w", filename, err)
		}
	}

	cmd := exec.Command("go", "build", "./...")
	cmd.Dir = tmpDir
	cmd.Env = append(os.Environ(), "GOWORK=off")
	out, err := cmd.CombinedOutput()
	if err != nil {
		return fmt.Errorf("compile Go snippets in %s:\n%s", skillMDRel, strings.TrimSpace(string(out)))
	}
	return nil
}

func writeHarnessGoMod(repoRoot, tmpDir string) error {
	rootGoMod, err := os.ReadFile(filepath.Join(repoRoot, "go.mod"))
	if err != nil {
		return fmt.Errorf("read root go.mod: %w", err)
	}
	rootGoSum, err := os.ReadFile(filepath.Join(repoRoot, "go.sum"))
	if err != nil {
		return fmt.Errorf("read root go.sum: %w", err)
	}

	var b strings.Builder
	b.WriteString("module skillcheck\n\n")
	for _, line := range strings.Split(string(rootGoMod), "\n") {
		if strings.HasPrefix(strings.TrimSpace(line), "module ") {
			continue
		}
		b.WriteString(line)
		b.WriteByte('\n')
	}
	fmt.Fprintf(&b, "\nrequire %s v0.0.0\n", rootModulePath)
	fmt.Fprintf(&b, "replace %s => %s\n", rootModulePath, repoRoot)

	if err := os.WriteFile(filepath.Join(tmpDir, "go.mod"), []byte(b.String()), 0o600); err != nil {
		return fmt.Errorf("write harness go.mod: %w", err)
	}
	if err := os.WriteFile(filepath.Join(tmpDir, "go.sum"), rootGoSum, 0o600); err != nil {
		return fmt.Errorf("write harness go.sum: %w", err)
	}
	return nil
}

func buildSnippetSource(index int, s goSnippet) (string, error) {
	topLevel := isTopLevelBlock(s.code)
	var body string
	if topLevel {
		body = s.code
	} else {
		body = fmt.Sprintf("func snippet%02d() {\n%s\n}\n", index, s.code)
	}

	// Parse without imports first to discover referenced package selectors and
	// top-level short variable declarations that may be unused in isolated snippets.
	fset := token.NewFileSet()
	prelim := "package skillcheck\n\n" + body
	file, err := parser.ParseFile(fset, fmt.Sprintf("snippet_%02d.go", index), prelim, 0)
	if err != nil {
		return "", fmt.Errorf("parse Go snippet: %w", err)
	}

	usedPkgs := make(map[string]bool)
	ast.Inspect(file, func(n ast.Node) bool {
		sel, ok := n.(*ast.SelectorExpr)
		if !ok {
			return true
		}
		if id, ok := sel.X.(*ast.Ident); ok {
			if _, known := knownImports[id.Name]; known {
				usedPkgs[id.Name] = true
			}
		}
		return true
	})

	if !topLevel {
		var assigned []string
		seen := make(map[string]bool)
		for _, decl := range file.Decls {
			fn, ok := decl.(*ast.FuncDecl)
			if !ok || fn.Body == nil {
				continue
			}
			for _, stmt := range fn.Body.List {
				assign, ok := stmt.(*ast.AssignStmt)
				if !ok || assign.Tok != token.DEFINE {
					continue
				}
				for _, lhs := range assign.Lhs {
					id, ok := lhs.(*ast.Ident)
					if !ok || id.Name == "_" || id.Name == "err" || seen[id.Name] {
						continue
					}
					seen[id.Name] = true
					assigned = append(assigned, id.Name)
				}
			}
		}
		if len(assigned) > 0 {
			var discards strings.Builder
			for _, name := range assigned {
				fmt.Fprintf(&discards, "\t_ = %s\n", name)
			}
			body = fmt.Sprintf("func snippet%02d() {\n%s\n%s}\n", index, s.code, discards.String())
		}
	}

	var importPaths []string
	for pkg := range usedPkgs {
		importPaths = append(importPaths, knownImports[pkg])
	}
	sort.Strings(importPaths)

	var out strings.Builder
	out.WriteString("package skillcheck\n\n")
	if len(importPaths) > 0 {
		out.WriteString("import (\n")
		for _, p := range importPaths {
			fmt.Fprintf(&out, "\t%q\n", p)
		}
		out.WriteString(")\n\n")
	}
	out.WriteString(body)
	return out.String(), nil
}
