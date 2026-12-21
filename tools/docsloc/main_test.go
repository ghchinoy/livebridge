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

package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestCountFileLines(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "sample.go")
	if err := os.WriteFile(path, []byte("package main\n\nfunc main() {}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	total, nonEmpty, err := countFileLines(path)
	if err != nil {
		t.Fatalf("countFileLines failed: %v", err)
	}
	if total != 3 || nonEmpty != 2 {
		t.Fatalf("countFileLines = (%d, %d), want (3, 2)", total, nonEmpty)
	}
}

func TestRun_DetectsDriftAndForbiddenClaims(t *testing.T) {
	root := t.TempDir()
	writeFixture(t, root, "benchmarks/raw-minimal-voice/main.go", "a\n\nb\nc\n")
	writeFixture(t, root, "benchmarks/raw-minimal-voice/index.html", "a\nb\n")
	writeFixture(t, root, "examples/01-minimal-voice/main.go", "a\nb\n")
	writeFixture(t, root, "examples/01-minimal-voice/index.html", "a\n")
	writeFixture(t, root, "examples/03-code-assistant/main.go", "a\nb\n")
	writeFixture(t, root, "examples/03-code-assistant/tools.go", "a\n\nb\n")
	writeFixture(t, root, "examples/03-code-assistant/index.html", "a\n")
	writeFixture(t, root, "benchmarks/raw-duplex-webrtc/main.go", "a\nb\nc\nd\n")
	writeFixture(t, root, "benchmarks/raw-duplex-webrtc/index.html", "a\nb\nc\nd\n")
	writeFixture(t, root, "examples/05-duplex-webrtc/main.go", "a\nb\n")
	writeFixture(t, root, "examples/05-duplex-webrtc/index.html", "a\nb\n")

	validRootREADME := `# Demo
Using livebridge reduces minimal voice application code from **6 lines** to **3 lines** (**50% fewer lines**), and reduces full-duplex WebRTC code from **8 lines** to **4 lines** (**50% fewer lines**).
Run ` + "`make check-docs-loc`" + `.

| App | Files | Total Lines | Non-Empty Lines |
| :--- | :--- | ---: | ---: |
| [` + "`benchmarks/raw-minimal-voice`" + `](benchmarks/raw-minimal-voice/) | 2 files | 6 | 5 |
| [` + "`examples/01-minimal-voice`" + `](examples/01-minimal-voice/) | 2 files | 3 | 3 |
| [` + "`examples/03-code-assistant`" + `](examples/03-code-assistant/) | 3 files | 6 | 5 |
| [` + "`benchmarks/raw-duplex-webrtc`" + `](benchmarks/raw-duplex-webrtc/) | 2 files | 8 | 8 |
| [` + "`examples/05-duplex-webrtc`" + `](examples/05-duplex-webrtc/) | 2 files | 4 | 4 |
`
	validCodeAssistREADME := `# 03 · Code Assistant
Run ` + "`make check-docs-loc`" + `.

| File | Total Lines | Non-Empty Lines |
| :--- | ---: | ---: |
| ` + "`main.go`" + ` | 2 | 2 |
| ` + "`tools.go`" + ` | 3 | 2 |
| ` + "`index.html`" + ` | 1 | 1 |
| **Total (3 files)** | **6** | **5** |
`
	writeFixture(t, root, "README.md", validRootREADME)
	writeFixture(t, root, "examples/03-code-assistant/README.md", validCodeAssistREADME)

	var out bytes.Buffer
	if err := run(root, &out); err != nil {
		t.Fatalf("expected valid fixture to pass, got error: %v", err)
	}

	// Drift in README.md must fail with a clear mismatch message.
	writeFixture(t, root, "README.md", strings.Replace(validRootREADME, "| 2 files | 3 | 3 |", "| 2 files | 99 | 3 |", 1))
	out.Reset()
	err := run(root, &out)
	if err == nil || !strings.Contains(err.Error(), "documented 99, actual 3") {
		t.Fatalf("expected README.md drift mismatch error, got: %v", err)
	}
	writeFixture(t, root, "README.md", validRootREADME)

	// Drift in examples/03-code-assistant/README.md must fail with a clear mismatch message.
	writeFixture(t, root, "examples/03-code-assistant/README.md", strings.Replace(validCodeAssistREADME, "| **Total (3 files)** | **6** | **5** |", "| **Total (3 files)** | **360** | **5** |", 1))
	out.Reset()
	err = run(root, &out)
	if err == nil || !strings.Contains(err.Error(), "documented 360, actual 6") {
		t.Fatalf("expected 03-code-assistant README drift mismatch error, got: %v", err)
	}

	// Forbidden stale reference must fail.
	writeFixture(t, root, "examples/03-code-assistant/README.md", validCodeAssistREADME+"\ngemini-live-avatar/examples/local-code-assistant\n")
	out.Reset()
	err = run(root, &out)
	if err == nil || !strings.Contains(err.Error(), "forbidden stale reference") {
		t.Fatalf("expected forbidden reference error, got: %v", err)
	}
}

func TestRun_ActualRepo(t *testing.T) {
	repoRoot, err := filepath.Abs(filepath.Join("..", ".."))
	if err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	if err := run(repoRoot, &out); err != nil {
		t.Fatalf("actual repo docsloc check failed: %v\noutput:\n%s", err, out.String())
	}
}

func writeFixture(t *testing.T, root, rel, content string) {
	t.Helper()
	full := filepath.Join(root, rel)
	if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(full, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}
