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

// Command code-assistant demonstrates a sandboxed codebase explorer and
// diagram generator built on github.com/ghchinoy/livebridge and livebridge/browser.
package main

import (
	"context"
	_ "embed"
	"io"
	"log"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"regexp"
	"strconv"
	"syscall"

	"github.com/ghchinoy/livebridge"
	"github.com/ghchinoy/livebridge/auth"
	"github.com/ghchinoy/livebridge/browser"
)

//go:embed index.html
var indexHTML []byte

const (
	defaultMaxSessions = 16
	persona            = `You are an expert Software Development Assistant and codebase explorer. You have access to workspace tools (list_directory, read_file, generate_diagram) and Google Search. Answer concisely in natural spoken prose; summarize code rather than reading raw syntax aloud.`
)

var allowedModels = []string{
	livebridge.ModelGemini38Live,
	livebridge.ModelGeminiLive1,
	livebridge.ModelGemini4Live,
}

func main() {
	clients, err := livebridge.NewClientPoolFromEnv()
	if err != nil {
		log.Fatal(err)
	}
	guard, err := auth.NewServerGuardFromEnv(auth.ServerGuardConfig{
		MaxConcurrentSessions: defaultMaxSessions,
		EnableAuthConfig:      true,
	})
	if err != nil {
		log.Fatal(err)
	}
	rootDir := envOr("WORKSPACE_ROOT", ".")
	diagramsDir, err := os.MkdirTemp("", "livebridge-code-assistant-diagrams-*")
	if err != nil {
		log.Fatal(err)
	}
	defer func() { _ = os.RemoveAll(diagramsDir) }()

	model := livebridge.DefaultModelFromEnvForBackend(clients.Backend())
	addr, err := guard.ResolveBindAddr(envOr("PORT", "8083"))
	if err != nil {
		log.Fatal(err)
	}

	handler, err := newAppHandler(clients, rootDir, diagramsDir, model, guard)
	if err != nil {
		log.Fatal(err)
	}
	guard.PrintStartupNotice(os.Stderr, "Code Assistant", addr)
	slog.Info("Code Assistant listening", "url", auth.LocalBaseURL(addr), "auth", guard.Mode(), "root", rootDir)
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err := livebridge.RunHTTPServer(ctx, livebridge.NewHTTPServer(addr, handler)); err != nil {
		log.Fatal(err)
	}
}

var validDiagramFilename = regexp.MustCompile(`^[a-zA-Z0-9_-]+\.png$`)

func newAppHandler(connector livebridge.Connector, rootDir, diagramsDir, defaultModel string, guard *auth.ServerGuard) (http.Handler, error) {
	absDiagramsDir, err := filepath.Abs(diagramsDir)
	if err != nil {
		return nil, err
	}
	reg, err := buildCodebaseRegistry(rootDir, absDiagramsDir)
	if err != nil {
		return nil, err
	}
	if guard == nil {
		guard = auth.NewServerGuard(auth.ServerGuardConfig{
			MaxConcurrentSessions: defaultMaxSessions,
			EnableAuthConfig:      true,
		})
	}

	mux := http.NewServeMux()
	guard.MountAuthRoutes(mux)
	mux.Handle("GET /{$}", guard.ProtectHTTP(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = w.Write(indexHTML)
	})))
	mux.Handle("GET /livebridge.js", guard.ProtectHTTP(browser.Handler()))
	mux.Handle("GET /diagrams/{name}", guard.ProtectHTTP(newDiagramHandler(absDiagramsDir)))

	wsHandler := livebridge.NewFixedHandler(livebridge.FixedHandlerConfig{
		Connector: connector,
		Registry:  reg,
		Spec: livebridge.SessionSpec{
			Mode:                     livebridge.ModeAudio,
			Model:                    defaultModel,
			VoiceName:                "Puck",
			WelcomeMessage:           "Hello! I am your codebase explorer. Ask me about any file or architecture diagram.",
			SystemInstruction:        persona,
			EnableGoogleSearch:       livebridge.Bool(true),
			ProactiveAudio:           livebridge.Bool(true),
			ContextWindowCompression: livebridge.Bool(true),
		},
		SpecFromRequest: func(r *http.Request, base livebridge.SessionSpec) (livebridge.SessionSpec, error) {
			base.Model = livebridge.ResolveAllowed("live model", r.URL.Query().Get("model"), base.Model, allowedModels)
			if avatar := r.URL.Query().Get("avatar"); avatar != "" {
				base.Mode = livebridge.ModeAvatar
				base.AvatarType = "preset"
				base.AvatarData = avatar
			}
			return base, nil
		},
	})
	mux.Handle("GET /ws", guard.ProtectWS(wsHandler))

	return guard.GuardMux(mux), nil
}

func newDiagramHandler(absDiagramsDir string) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		name := r.PathValue("name")
		if !validDiagramFilename.MatchString(name) {
			http.Error(w, "invalid diagram name", http.StatusBadRequest)
			return
		}
		root, err := os.OpenRoot(diagramOwnerDir(absDiagramsDir, r.Context()))
		if err != nil {
			http.NotFound(w, r)
			return
		}
		defer func() { _ = root.Close() }()

		f, err := root.Open(name)
		if err != nil {
			http.NotFound(w, r)
			return
		}
		defer func() { _ = f.Close() }()

		info, err := f.Stat()
		if err != nil || info.IsDir() {
			http.NotFound(w, r)
			return
		}

		w.Header().Set("Content-Type", "image/png")
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("Content-Length", strconv.FormatInt(info.Size(), 10))
		_, _ = io.Copy(w, f)
	})
}

func envOr(key, fallback string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return fallback
}
