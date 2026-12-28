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
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func repoRoot(t *testing.T) string {
	t.Helper()
	abs, err := filepath.Abs("../..")
	if err != nil {
		t.Fatalf("resolve repo root: %v", err)
	}
	return abs
}

func TestRunAllChecksOnRepo(t *testing.T) {
	if err := runAllChecks(repoRoot(t)); err != nil {
		t.Fatalf("runAllChecks failed on repository: %v", err)
	}
}

func TestVerifyTarballJSON_MissingSkillFiles(t *testing.T) {
	raw := `[{"files":[{"path":"dist/index.js"},{"path":"README.md"}]}]`
	err := verifyTarballJSON([]byte(raw))
	if err == nil {
		t.Fatal("expected error when skill files are missing from tarball")
	}
	if !strings.Contains(err.Error(), skillMDRel) {
		t.Fatalf("expected error to mention %s, got: %v", skillMDRel, err)
	}
}

func TestVerifyTarballJSON_Npm12ObjectFormat(t *testing.T) {
	raw := `{"@ghchinoy/livebridge":{"files":[` +
		`{"path":".agents/skills/livebridge/SKILL.md"},` +
		`{"path":".agents/skills/livebridge/references/api-cheatsheet.md"},` +
		`{"path":"dist/index.js"},` +
		`{"path":"dist/index.d.ts"},` +
		`{"path":"dist/lit/index.js"},` +
		`{"path":"dist/lit/index.d.ts"},` +
		`{"path":"browser/dist/livebridge.esm.js"},` +
		`{"path":"browser/dist/pcm-processor.js"}` +
		`]}}`
	if err := verifyTarballJSON([]byte(raw)); err != nil {
		t.Fatalf("expected npm 12 object format to pass, got: %v", err)
	}
}

func TestVerifyCheatsheetVersion_Mismatch(t *testing.T) {
	content := "# Cheatsheet\n\nEvery symbol is exported (`v0.3.1`).\n"
	err := verifyCheatsheetVersion("0.9.0", content)
	if err == nil {
		t.Fatal("expected error on version mismatch")
	}
	if !strings.Contains(err.Error(), "v0.3.1") || !strings.Contains(err.Error(), "v0.9.0") {
		t.Fatalf("expected mismatch details, got: %v", err)
	}
}

func TestCheckPortableLinks_RejectsEscapingLinks(t *testing.T) {
	dir := t.TempDir()
	mdPath := filepath.Join(dir, "SKILL.md")
	content := "See [deploy](../../../docs/deployment.md) and [ok](https://github.com/ghchinoy/livebridge).\n"
	if err := os.WriteFile(mdPath, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	err := checkPortableLinks(dir)
	if err == nil {
		t.Fatal("expected error for ../ link escaping skill directory")
	}
	if !strings.Contains(err.Error(), "../../../docs/deployment.md") {
		t.Fatalf("expected error to mention escaping link, got: %v", err)
	}
}

func TestCheckPortableLinks_IgnoresInlineCodeGenerics(t *testing.T) {
	dir := t.TempDir()
	mdPath := filepath.Join(dir, "cheatsheet.md")
	content := "Use `NewAlertBusOf[T](maxBacklog int)` for typed alerts.\n"
	if err := os.WriteFile(mdPath, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := checkPortableLinks(dir); err != nil {
		t.Fatalf("unexpected error for inline code generic syntax: %v", err)
	}
}

func TestCompileGoSnippets_RejectsInvalidGo(t *testing.T) {
	markdown := "```go\n_ = livebridge.DoesNotExistAtAll()\n```\n"
	err := compileGoSnippets(repoRoot(t), markdown)
	if err == nil {
		t.Fatal("expected compile error for invalid Go snippet")
	}
	if !strings.Contains(err.Error(), "DoesNotExistAtAll") {
		t.Fatalf("expected compiler error mentioning DoesNotExistAtAll, got: %v", err)
	}
}
