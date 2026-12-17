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
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync/atomic"
	"time"

	"google.golang.org/genai"

	"github.com/ghchinoy/livebridge"
)

const (
	maxReadBytes    = 10000
	maxDiagramFiles = 50
)

var (
	diagramNameSanitizer   = regexp.MustCompile(`[^a-zA-Z0-9_\-]+`)
	disallowedDOTAttrRe    = regexp.MustCompile(`(?i)\b(?:image|shapefile|imagepath)"?\s*=`)
	disallowedDOTHTMLImgRe = regexp.MustCompile(`(?i)<\s*img\b`)
	lastDiagramVersion     atomic.Int64
)

// buildCodebaseRegistry registers list_directory, read_file (confined to
// rootDir), and generate_diagram directly onto a livebridge.FuncRegistry.
func buildCodebaseRegistry(rootDir, diagramsDir string) (*livebridge.FuncRegistry, error) {
	absRoot, err := filepath.Abs(rootDir)
	if err != nil {
		return nil, err
	}
	reg := livebridge.NewFuncRegistry()

	reg.Register(&genai.FunctionDeclaration{
		Name:        "list_directory",
		Description: "List files and folders in a workspace directory relative to the project root.",
		Parameters: &genai.Schema{
			Type: genai.TypeObject,
			Properties: map[string]*genai.Schema{
				"path": {Type: genai.TypeString, Description: "Relative path inside the workspace (default '.')."},
			},
		},
	}, func(_ context.Context, args map[string]any) (map[string]any, error) {
		rel, _ := args["path"].(string)
		if strings.TrimSpace(rel) == "" {
			rel = "."
		}
		cleanRel, err := cleanRelativePath(rel)
		if err != nil {
			return nil, err
		}
		root, err := os.OpenRoot(absRoot)
		if err != nil {
			return nil, fmt.Errorf("opening workspace root: %w", err)
		}
		defer func() { _ = root.Close() }()

		dir, err := root.Open(cleanRel)
		if err != nil {
			return nil, fmt.Errorf("reading directory %q: %w", rel, err)
		}
		defer func() { _ = dir.Close() }()

		entries, err := dir.ReadDir(-1)
		if err != nil {
			return nil, fmt.Errorf("reading directory %q: %w", rel, err)
		}
		slices.SortFunc(entries, func(a, b os.DirEntry) int {
			return strings.Compare(a.Name(), b.Name())
		})
		names := make([]string, 0, len(entries))
		for _, e := range entries {
			name := e.Name()
			if e.IsDir() {
				name += "/"
			}
			names = append(names, name)
		}
		return map[string]any{
			"title":   "Directory: " + rel,
			"summary": fmt.Sprintf("%d entries", len(names)),
			"path":    rel,
			"entries": names,
		}, nil
	})

	reg.Register(&genai.FunctionDeclaration{
		Name:        "read_file",
		Description: "Read a UTF-8 file inside the workspace (capped at 10 KB).",
		Parameters: &genai.Schema{
			Type: genai.TypeObject,
			Properties: map[string]*genai.Schema{
				"path": {Type: genai.TypeString, Description: "Relative path of the file to read."},
			},
			Required: []string{"path"},
		},
	}, func(_ context.Context, args map[string]any) (map[string]any, error) {
		rel, _ := args["path"].(string)
		if strings.TrimSpace(rel) == "" {
			return nil, errors.New("path is required")
		}
		cleanRel, err := cleanRelativePath(rel)
		if err != nil {
			return nil, err
		}
		root, err := os.OpenRoot(absRoot)
		if err != nil {
			return nil, fmt.Errorf("opening workspace root: %w", err)
		}
		defer func() { _ = root.Close() }()

		f, err := root.Open(cleanRel)
		if err != nil {
			return nil, fmt.Errorf("reading file %q: %w", rel, err)
		}
		defer func() { _ = f.Close() }()

		data, err := io.ReadAll(io.LimitReader(f, maxReadBytes+1))
		if err != nil {
			return nil, fmt.Errorf("reading file %q: %w", rel, err)
		}
		content := string(data)
		truncated := false
		if len(data) > maxReadBytes {
			content = livebridge.TruncateRunes(content, maxReadBytes) + "\n...[truncated]"
			truncated = true
		}
		return map[string]any{
			"title":     "Read: " + rel,
			"summary":   fmt.Sprintf("%d bytes", len(data)),
			"path":      rel,
			"content":   content,
			"truncated": truncated,
		}, nil
	})

	reg.Register(&genai.FunctionDeclaration{
		Name:        "generate_diagram",
		Description: "Render a Graphviz DOT architecture or sequence diagram to PNG.",
		Parameters: &genai.Schema{
			Type: genai.TypeObject,
			Properties: map[string]*genai.Schema{
				"dot_code": {Type: genai.TypeString, Description: "Valid Graphviz DOT syntax."},
				"title":    {Type: genai.TypeString, Description: "Diagram caption."},
				"filename": {Type: genai.TypeString, Description: "Optional base filename."},
			},
			Required: []string{"dot_code"},
		},
	}, func(ctx context.Context, args map[string]any) (map[string]any, error) {
		dotCode, _ := args["dot_code"].(string)
		if strings.TrimSpace(dotCode) == "" {
			return nil, errors.New("dot_code is required")
		}
		if err := validateDOTCode(dotCode); err != nil {
			return nil, err
		}
		title, _ := args["title"].(string)
		if title == "" {
			title = "Architecture Diagram"
		}
		rawName, _ := args["filename"].(string)
		clean := strings.Trim(diagramNameSanitizer.ReplaceAllString(rawName, "_"), "_")
		if clean == "" {
			clean = fmt.Sprintf("diagram_%d", time.Now().UnixNano())
		}
		absDiagramsDir, err := filepath.Abs(diagramsDir)
		if err != nil {
			return nil, err
		}
		if err := os.MkdirAll(absDiagramsDir, 0o755); err != nil {
			return nil, err
		}
		dotPath := filepath.Join(absDiagramsDir, clean+".dot")
		pngPath := filepath.Join(absDiagramsDir, clean+".png")
		if err := os.WriteFile(dotPath, []byte(dotCode), 0o644); err != nil {
			return nil, err
		}
		dotBin, err := exec.LookPath("dot")
		if err != nil {
			return map[string]any{
				"title":    title,
				"summary":  "Saved DOT source (install graphviz for PNG rendering)",
				"dot_code": dotCode,
			}, nil
		}
		sandboxDir, err := os.MkdirTemp("", "livebridge-gv-sandbox-*")
		if err != nil {
			return nil, fmt.Errorf("creating graphviz sandbox directory: %w", err)
		}
		defer func() { _ = os.RemoveAll(sandboxDir) }()
		if resolved, err := filepath.EvalSymlinks(sandboxDir); err == nil {
			sandboxDir = resolved
		}

		out, err := newDotCommand(ctx, dotBin, dotPath, pngPath, sandboxDir).CombinedOutput()
		if err != nil {
			return map[string]any{
				"error":    fmt.Sprintf("graphviz failed: %s", strings.TrimSpace(string(out))),
				"dot_code": dotCode,
			}, nil
		}
		pruneDiagramsDir(absDiagramsDir, maxDiagramFiles)
		return map[string]any{
			"title":     title,
			"summary":   "Rendered Graphviz PNG",
			"dot_code":  dotCode,
			"image_url": fmt.Sprintf("/diagrams/%s.png?v=%d", clean, nextDiagramVersion()),
		}, nil
	})

	return reg, nil
}

func validateDOTCode(dotCode string) error {
	if disallowedDOTAttrRe.MatchString(dotCode) || disallowedDOTHTMLImgRe.MatchString(dotCode) {
		return errors.New("dot_code must not contain Graphviz external file-loading directives (image, shapefile, imagepath, or <img>)")
	}
	return nil
}

func newDotCommand(ctx context.Context, dotBin, dotPath, pngPath, sandboxDir string) *exec.Cmd {
	cmd := exec.CommandContext(ctx, dotBin, "-Tpng", dotPath, "-o", pngPath)
	cmd.Dir = sandboxDir
	// Modern Graphviz (>= 10) aborts whenever GV_FILE_PATH is set in the
	// environment; strip it while isolating relative paths to empty sandboxDir.
	cmd.Env = withoutEnvVar(os.Environ(), "GV_FILE_PATH")
	return cmd
}

func withoutEnvVar(env []string, key string) []string {
	out := make([]string, 0, len(env))
	for _, entry := range env {
		if k, _, ok := strings.Cut(entry, "="); ok && strings.EqualFold(k, key) {
			continue
		}
		out = append(out, entry)
	}
	return out
}

func nextDiagramVersion() int64 {
	for {
		now := time.Now().UnixNano()
		prev := lastDiagramVersion.Load()
		next := now
		if next <= prev {
			next = prev + 1
		}
		if lastDiagramVersion.CompareAndSwap(prev, next) {
			return next
		}
	}
}

func pruneDiagramsDir(diagramsDir string, maxKeep int) {
	if maxKeep <= 0 {
		return
	}
	entries, err := os.ReadDir(diagramsDir)
	if err != nil {
		return
	}
	type diagramFile struct {
		base    string
		modTime time.Time
	}
	var pngs []diagramFile
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".png") {
			continue
		}
		info, err := e.Info()
		if err != nil {
			continue
		}
		pngs = append(pngs, diagramFile{
			base:    strings.TrimSuffix(e.Name(), ".png"),
			modTime: info.ModTime(),
		})
	}
	if len(pngs) <= maxKeep {
		return
	}
	slices.SortFunc(pngs, func(a, b diagramFile) int {
		if a.modTime.Before(b.modTime) {
			return -1
		}
		if a.modTime.After(b.modTime) {
			return 1
		}
		return strings.Compare(a.base, b.base)
	})
	for _, old := range pngs[:len(pngs)-maxKeep] {
		_ = os.Remove(filepath.Join(diagramsDir, old.base+".png"))
		_ = os.Remove(filepath.Join(diagramsDir, old.base+".dot"))
	}
}

func cleanRelativePath(requested string) (string, error) {
	if requested == "" {
		return "", fmt.Errorf("path %q escapes workspace root", requested)
	}
	if filepath.IsAbs(requested) ||
		strings.HasPrefix(requested, "/") ||
		strings.HasPrefix(requested, `\`) ||
		filepath.VolumeName(requested) != "" ||
		hasWindowsVolumePrefix(requested) {
		return "", fmt.Errorf("path %q escapes workspace root", requested)
	}
	clean := filepath.Clean(requested)
	if !filepath.IsLocal(clean) {
		return "", fmt.Errorf("path %q escapes workspace root", requested)
	}
	return clean, nil
}

func hasWindowsVolumePrefix(p string) bool {
	if len(p) < 2 || p[1] != ':' {
		return false
	}
	c := p[0]
	return (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z')
}
