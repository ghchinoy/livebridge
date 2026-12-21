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

// Command docsloc deterministically counts application files, total lines, and
// non-empty lines for the raw genai.Live.Connect baseline and key livebridge
// examples, and verifies that README.md and examples/03-code-assistant/README.md
// match the repository with zero stale boilerplate claims.
package main

import (
	"bytes"
	"fmt"
	"io"
	"math"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
)

type targetSpec struct {
	Name  string
	Dir   string
	Files []string
}

var targets = []targetSpec{
	{
		Name:  "benchmarks/raw-minimal-voice",
		Dir:   "benchmarks/raw-minimal-voice",
		Files: []string{"main.go", "index.html"},
	},
	{
		Name:  "examples/01-minimal-voice",
		Dir:   "examples/01-minimal-voice",
		Files: []string{"main.go", "index.html"},
	},
	{
		Name:  "examples/03-code-assistant",
		Dir:   "examples/03-code-assistant",
		Files: []string{"main.go", "tools.go", "index.html"},
	},
	{
		Name:  "benchmarks/raw-duplex-webrtc",
		Dir:   "benchmarks/raw-duplex-webrtc",
		Files: []string{"main.go", "index.html"},
	},
	{
		Name:  "examples/05-duplex-webrtc",
		Dir:   "examples/05-duplex-webrtc",
		Files: []string{"main.go", "index.html"},
	},
}

type fileCounts struct {
	Path     string
	Total    int
	NonEmpty int
}

type targetCounts struct {
	Name     string
	Files    []fileCounts
	Total    int
	NonEmpty int
}

var forbiddenDocsSubstrings = []string{
	"gemini-live-avatar/examples/local-code-assistant",
	"local-code-assistant",
	"~360",
	"~3,100+",
}

func main() {
	repoRoot := "."
	if len(os.Args) > 1 {
		repoRoot = os.Args[1]
	}
	absRoot, err := filepath.Abs(repoRoot)
	if err != nil {
		fmt.Fprintf(os.Stderr, "docsloc: resolve path %q: %v\n", repoRoot, err)
		os.Exit(1)
	}
	if err := run(absRoot, os.Stdout); err != nil {
		fmt.Fprintf(os.Stderr, "docsloc: %v\n", err)
		os.Exit(1)
	}
}

func run(repoRoot string, out io.Writer) error {
	measured := make(map[string]targetCounts, len(targets))
	ordered := make([]targetCounts, 0, len(targets))

	for _, spec := range targets {
		tc, err := measureTarget(repoRoot, spec)
		if err != nil {
			return err
		}
		measured[spec.Name] = tc
		ordered = append(ordered, tc)
	}

	printReport(out, ordered, measured)

	var errs []string
	errs = append(errs, checkForbiddenStrings(repoRoot, []string{
		"README.md",
		"examples/03-code-assistant/README.md",
		"examples/03-code-assistant/main.go",
	})...)
	errs = append(errs, verifyRootREADME(repoRoot, measured)...)
	errs = append(errs, verifyCodeAssistantREADME(repoRoot, measured["examples/03-code-assistant"])...)

	if len(errs) > 0 {
		return fmt.Errorf("documentation LOC check failed:\n  - %s", strings.Join(errs, "\n  - "))
	}
	_, _ = fmt.Fprintln(out, "Documentation LOC check passed.")
	return nil
}

func measureTarget(repoRoot string, spec targetSpec) (targetCounts, error) {
	tc := targetCounts{Name: spec.Name}
	for _, rel := range spec.Files {
		full := filepath.Join(repoRoot, spec.Dir, rel)
		total, nonEmpty, err := countFileLines(full)
		if err != nil {
			return targetCounts{}, fmt.Errorf("count %s/%s: %w", spec.Dir, rel, err)
		}
		tc.Files = append(tc.Files, fileCounts{
			Path:     rel,
			Total:    total,
			NonEmpty: nonEmpty,
		})
		tc.Total += total
		tc.NonEmpty += nonEmpty
	}
	return tc, nil
}

func countFileLines(path string) (total, nonEmpty int, err error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return 0, 0, err
	}
	if len(data) == 0 {
		return 0, 0, nil
	}
	lines := bytes.Split(data, []byte("\n"))
	if len(data) > 0 && data[len(data)-1] == '\n' {
		lines = lines[:len(lines)-1]
	}
	total = len(lines)
	for _, line := range lines {
		if len(bytes.TrimSpace(line)) > 0 {
			nonEmpty++
		}
	}
	return total, nonEmpty, nil
}

func reductionPct(rawTotal, lbTotal int) int {
	if rawTotal <= 0 {
		return 0
	}
	return int(math.Round(float64(rawTotal-lbTotal) * 100.0 / float64(rawTotal)))
}

func printReport(out io.Writer, ordered []targetCounts, measured map[string]targetCounts) {
	_, _ = fmt.Fprintln(out, "Application LOC Summary (excluding tests and READMEs):")
	for _, tc := range ordered {
		_, _ = fmt.Fprintf(out, "  %-30s %d files | %4d total lines | %4d non-empty lines\n",
			tc.Name, len(tc.Files), tc.Total, tc.NonEmpty)
		for _, fc := range tc.Files {
			_, _ = fmt.Fprintf(out, "    - %-26s %4d total lines | %4d non-empty lines\n",
				fc.Path, fc.Total, fc.NonEmpty)
		}
	}
	raw := measured["benchmarks/raw-minimal-voice"]
	min := measured["examples/01-minimal-voice"]
	_, _ = fmt.Fprintf(out, "  Minimal voice reduction: %d -> %d total lines (%d%% fewer lines)\n",
		raw.Total, min.Total, reductionPct(raw.Total, min.Total))
	rawDuplex := measured["benchmarks/raw-duplex-webrtc"]
	exDuplex := measured["examples/05-duplex-webrtc"]
	_, _ = fmt.Fprintf(out, "  Duplex WebRTC reduction: %d -> %d total lines (%d%% fewer lines)\n",
		rawDuplex.Total, exDuplex.Total, reductionPct(rawDuplex.Total, exDuplex.Total))
}

func checkForbiddenStrings(repoRoot string, relPaths []string) []string {
	var errs []string
	for _, rel := range relPaths {
		data, err := os.ReadFile(filepath.Join(repoRoot, rel))
		if err != nil {
			errs = append(errs, fmt.Sprintf("read %s: %v", rel, err))
			continue
		}
		text := string(data)
		for _, bad := range forbiddenDocsSubstrings {
			if strings.Contains(text, bad) {
				errs = append(errs, fmt.Sprintf("%s contains forbidden stale reference %q", rel, bad))
			}
		}
	}
	return errs
}

var (
	// Matches table rows like:
	// | [`benchmarks/raw-minimal-voice`](benchmarks/raw-minimal-voice/) | 2 files | 753 | 690 | ...
	readmeRowRe = regexp.MustCompile(`^\|\s*\[\x60([^\x60]+)\x60\]\([^)]+\)\s*\|\s*(\d+)\s+files?\s*\|\s*(\d+)\s*\|\s*(\d+)\s*\|`)
	// Matches reduction summary in README.md like:
	// reduces minimal voice application code from **753 lines** to **235 lines** (**69% fewer lines**)
	readmeReductionRe = regexp.MustCompile(`from\s+\*\*(\d+)\s+lines\*\*\s+to\s+\*\*(\d+)\s+lines\*\*\s+\(\*\*(\d+)%\s+fewer\s+lines\*\*\)`)

	// Matches per-file rows in examples/03-code-assistant/README.md like:
	// | `main.go` | 200 | 183 | ...
	codeAssistFileRowRe = regexp.MustCompile(`^\|\s*\x60([^` + "`" + `]+)\x60\s*\|\s*(\d+)\s*\|\s*(\d+)\s*\|`)
	// Matches total row in examples/03-code-assistant/README.md like:
	// | **Total (3 files)** | **741** | **682** | ...
	codeAssistTotalRowRe = regexp.MustCompile(`^\|\s*\*\*Total\s+\((\d+)\s+files?\)\*\*\s*\|\s*\*\*(\d+)\*\*\s*\|\s*\*\*(\d+)\*\*\s*\|`)
)

func verifyRootREADME(repoRoot string, measured map[string]targetCounts) []string {
	const rel = "README.md"
	data, err := os.ReadFile(filepath.Join(repoRoot, rel))
	if err != nil {
		return []string{fmt.Sprintf("read %s: %v", rel, err)}
	}
	text := string(data)
	var errs []string

	if !strings.Contains(text, "make check-docs-loc") {
		errs = append(errs, fmt.Sprintf("%s must reference `make check-docs-loc`", rel))
	}

	foundRows := map[string]bool{}
	for _, line := range strings.Split(text, "\n") {
		m := readmeRowRe.FindStringSubmatch(strings.TrimSpace(line))
		if m == nil {
			continue
		}
		name := m[1]
		tc, ok := measured[name]
		if !ok {
			continue
		}
		foundRows[name] = true
		docFiles, _ := strconv.Atoi(m[2])
		docTotal, _ := strconv.Atoi(m[3])
		docNonEmpty, _ := strconv.Atoi(m[4])
		if docFiles != len(tc.Files) {
			errs = append(errs, fmt.Sprintf("%s: %s file count mismatch: documented %d, actual %d", rel, name, docFiles, len(tc.Files)))
		}
		if docTotal != tc.Total {
			errs = append(errs, fmt.Sprintf("%s: %s total lines mismatch: documented %d, actual %d", rel, name, docTotal, tc.Total))
		}
		if docNonEmpty != tc.NonEmpty {
			errs = append(errs, fmt.Sprintf("%s: %s non-empty lines mismatch: documented %d, actual %d", rel, name, docNonEmpty, tc.NonEmpty))
		}
	}

	for _, spec := range targets {
		if !foundRows[spec.Name] {
			errs = append(errs, fmt.Sprintf("%s: missing LOC table row for %s", rel, spec.Name))
		}
	}

	raw := measured["benchmarks/raw-minimal-voice"]
	min := measured["examples/01-minimal-voice"]
	wantPct := reductionPct(raw.Total, min.Total)

	matches := readmeReductionRe.FindAllStringSubmatch(text, -1)
	if len(matches) < 2 {
		errs = append(errs, fmt.Sprintf("%s: expected 2 verified reduction summaries (minimal voice + duplex WebRTC) matching `from **<raw> lines** to **<lb> lines** (**<pct>%% fewer lines**)`", rel))
	} else {
		checkPair := func(label string, m []string, rawTotal, lbTotal int) {
			docRaw, _ := strconv.Atoi(m[1])
			docLB, _ := strconv.Atoi(m[2])
			docPct, _ := strconv.Atoi(m[3])
			pct := reductionPct(rawTotal, lbTotal)
			if docRaw != rawTotal {
				errs = append(errs, fmt.Sprintf("%s: %s reduction summary raw lines mismatch: documented %d, actual %d", rel, label, docRaw, rawTotal))
			}
			if docLB != lbTotal {
				errs = append(errs, fmt.Sprintf("%s: %s reduction summary livebridge lines mismatch: documented %d, actual %d", rel, label, docLB, lbTotal))
			}
			if docPct != pct {
				errs = append(errs, fmt.Sprintf("%s: %s reduction summary percentage mismatch: documented %d%%, actual %d%%", rel, label, docPct, pct))
			}
		}
		_ = wantPct
		checkPair("minimal-voice", matches[0], raw.Total, min.Total)
		rawDuplex := measured["benchmarks/raw-duplex-webrtc"]
		exDuplex := measured["examples/05-duplex-webrtc"]
		checkPair("duplex-webrtc", matches[1], rawDuplex.Total, exDuplex.Total)
	}

	return errs
}

func verifyCodeAssistantREADME(repoRoot string, tc targetCounts) []string {
	const rel = "examples/03-code-assistant/README.md"
	data, err := os.ReadFile(filepath.Join(repoRoot, rel))
	if err != nil {
		return []string{fmt.Sprintf("read %s: %v", rel, err)}
	}
	text := string(data)
	var errs []string

	if !strings.Contains(text, "make check-docs-loc") {
		errs = append(errs, fmt.Sprintf("%s must reference `make check-docs-loc`", rel))
	}

	actualFiles := make(map[string]fileCounts, len(tc.Files))
	for _, fc := range tc.Files {
		actualFiles[fc.Path] = fc
	}

	foundFiles := map[string]bool{}
	foundTotal := false
	for _, line := range strings.Split(text, "\n") {
		trimmed := strings.TrimSpace(line)
		if m := codeAssistFileRowRe.FindStringSubmatch(trimmed); m != nil {
			name := m[1]
			fc, ok := actualFiles[name]
			if !ok {
				continue
			}
			foundFiles[name] = true
			docTotal, _ := strconv.Atoi(m[2])
			docNonEmpty, _ := strconv.Atoi(m[3])
			if docTotal != fc.Total {
				errs = append(errs, fmt.Sprintf("%s: %s total lines mismatch: documented %d, actual %d", rel, name, docTotal, fc.Total))
			}
			if docNonEmpty != fc.NonEmpty {
				errs = append(errs, fmt.Sprintf("%s: %s non-empty lines mismatch: documented %d, actual %d", rel, name, docNonEmpty, fc.NonEmpty))
			}
			continue
		}
		if m := codeAssistTotalRowRe.FindStringSubmatch(trimmed); m != nil {
			foundTotal = true
			docFiles, _ := strconv.Atoi(m[1])
			docTotal, _ := strconv.Atoi(m[2])
			docNonEmpty, _ := strconv.Atoi(m[3])
			if docFiles != len(tc.Files) {
				errs = append(errs, fmt.Sprintf("%s: total file count mismatch: documented %d, actual %d", rel, docFiles, len(tc.Files)))
			}
			if docTotal != tc.Total {
				errs = append(errs, fmt.Sprintf("%s: total lines mismatch: documented %d, actual %d", rel, docTotal, tc.Total))
			}
			if docNonEmpty != tc.NonEmpty {
				errs = append(errs, fmt.Sprintf("%s: total non-empty lines mismatch: documented %d, actual %d", rel, docNonEmpty, tc.NonEmpty))
			}
		}
	}

	for _, fc := range tc.Files {
		if !foundFiles[fc.Path] {
			errs = append(errs, fmt.Sprintf("%s: missing LOC table row for `%s`", rel, fc.Path))
		}
	}
	if !foundTotal {
		errs = append(errs, fmt.Sprintf("%s: missing LOC table total row (`**Total (<N> files)**`)", rel))
	}

	return errs
}
