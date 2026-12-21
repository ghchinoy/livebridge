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
	_ "embed"
	"fmt"
	"io"
	"log"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"

	"github.com/ghchinoy/livebridge"
	"github.com/ghchinoy/livebridge/auth"
	"github.com/ghchinoy/livebridge/browser"
)

//go:embed index.html
var indexHTML []byte

const persona = `You are an expert Software Development Assistant and codebase explorer. You have access to workspace tools (list_directory, read_file, generate_diagram) and Google Search. Answer concisely in natural spoken prose; summarize code rather than reading raw syntax aloud.`

var allowedModels = []string{
	livebridge.DefaultModel,
	"gemini-3.5-flash-lite-live-preview",
}

const defaultMaxSessions = 16

type appOptions struct {
	hostGuard  *auth.HostGuard
	sessionCap *auth.SessionCap
	bootstrap  *auth.LoopbackBootstrap
}

func listenAddr(port string) string {
	return auth.LoopbackAddr(port)
}

func main() {
	clients, err := livebridge.NewClientPoolFromEnv()
	if err != nil {
		log.Fatal(err)
	}
	rootDir := envOr("WORKSPACE_ROOT", ".")
	diagramsDir := filepath.Join(os.TempDir(), "livebridge-code-assistant-diagrams")
	port := envOr("PORT", "8083")
	model := envOr("GEMINI_LIVE_MODEL", livebridge.DefaultModel)
	addr := listenAddr(port)

	var opts appOptions
	if envBool("LOOPBACK_BOOTSTRAP") {
		opts.bootstrap = auth.NewLoopbackBootstrap(auth.LoopbackBootstrapConfig{})
		// Print the single-use URL directly to stderr; never log bootstrap tokens.
		fmt.Fprintf(os.Stderr, "Open Code Assistant (one-time bootstrap URL): %s\n", opts.bootstrap.BootstrapURL("http://"+addr))
	}

	handler, err := newAppHandler(clients, rootDir, diagramsDir, model, opts)
	if err != nil {
		log.Fatal(err)
	}
	slog.Info("Code Assistant listening", "url", "http://"+addr, "root", rootDir)
	log.Fatal(livebridge.NewHTTPServer(addr, handler).ListenAndServe())
}

var validDiagramFilename = regexp.MustCompile(`^[a-zA-Z0-9_-]+\.png$`)

func newAppMux(connector livebridge.Connector, rootDir, diagramsDir, defaultModel string) (http.Handler, error) {
	return newAppHandler(connector, rootDir, diagramsDir, defaultModel, appOptions{})
}

func newAppHandler(connector livebridge.Connector, rootDir, diagramsDir, defaultModel string, opts appOptions) (http.Handler, error) {
	absDiagramsDir, err := filepath.Abs(diagramsDir)
	if err != nil {
		return nil, err
	}
	reg, err := buildCodebaseRegistry(rootDir, absDiagramsDir)
	if err != nil {
		return nil, err
	}

	hostGuard := opts.hostGuard
	if hostGuard == nil {
		hostGuard = auth.NewHostGuardFromEnv()
	}
	sessionCap := opts.sessionCap
	if sessionCap == nil {
		sessionCap = auth.NewSessionCap(defaultMaxSessions)
	}

	mux := http.NewServeMux()
	mux.HandleFunc("GET /{$}", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = w.Write(indexHTML)
	})
	mux.Handle("GET /livebridge.js", browser.Handler())
	mux.Handle("GET /diagrams/{name}", newDiagramHandler(absDiagramsDir))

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
	// Scope SessionCap to the WebSocket route only so static asset loads never consume session slots.
	mux.Handle("GET /ws", sessionCap.Middleware(wsHandler))

	var handler http.Handler = mux
	if opts.bootstrap != nil {
		handler = opts.bootstrap.Middleware(handler)
	}
	return hostGuard.Middleware(handler), nil
}

func newDiagramHandler(absDiagramsDir string) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		name := r.PathValue("name")
		if !validDiagramFilename.MatchString(name) {
			http.Error(w, "invalid diagram name", http.StatusBadRequest)
			return
		}
		root, err := os.OpenRoot(absDiagramsDir)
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

func envBool(key string) bool {
	switch strings.ToLower(strings.TrimSpace(os.Getenv(key))) {
	case "1", "true", "yes", "on":
		return true
	default:
		return false
	}
}
