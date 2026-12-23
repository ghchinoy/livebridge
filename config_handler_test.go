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

package livebridge

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"
	"github.com/gorilla/websocket"
	"google.golang.org/genai"
)

func TestBuildConnectConfig_GuardrailsAndModalities(t *testing.T) {
	audioSpec := SessionSpec{
		Mode:                     ModeAudio,
		Model:                    "gemini-3.8-live",
		VoiceName:                "Puck",
		LanguageCode:             "en-US",
		SystemInstruction:        "Be concise.",
		GroundingContext:         "Doc v1",
		ProactiveAudio:           Bool(true),
		EnableGoogleSearch:       Bool(true),
		ContextWindowCompression: Bool(true),
		CompressionTriggerTokens: 24000,
		Temperature:              Float32(0.7),
		TopP:                     Float32(2.5), // out-of-range -> dropped
	}
	audioCfg, err := BuildConnectConfig(audioSpec)
	if err != nil {
		t.Fatalf("BuildConnectConfig(audioSpec) returned error: %v", err)
	}
	if diff := cmp.Diff([]genai.Modality{genai.ModalityAudio}, audioCfg.ResponseModalities); diff != "" {
		t.Errorf("BuildConnectConfig(audioSpec).ResponseModalities diff (-want +got):\n%s", diff)
	}
	if audioCfg.AvatarConfig != nil {
		t.Errorf("BuildConnectConfig(audioSpec).AvatarConfig = %+v, want nil", audioCfg.AvatarConfig)
	}
	if audioCfg.Proactivity == nil || audioCfg.Proactivity.ProactiveAudio == nil || !*audioCfg.Proactivity.ProactiveAudio {
		t.Errorf("BuildConnectConfig(audioSpec).Proactivity = %+v, want ProactiveAudio=true", audioCfg.Proactivity)
	}
	if audioCfg.ContextWindowCompression == nil || *audioCfg.ContextWindowCompression.TriggerTokens != 24000 {
		t.Errorf("BuildConnectConfig(audioSpec).ContextWindowCompression = %+v, want TriggerTokens=24000", audioCfg.ContextWindowCompression)
	}
	if audioCfg.TopP != nil {
		t.Errorf("BuildConnectConfig(TopP=2.5).TopP = %v, want nil", *audioCfg.TopP)
	}
	if audioCfg.RealtimeInputConfig != nil {
		t.Errorf("BuildConnectConfig(unset VAD).RealtimeInputConfig = %+v, want nil", audioCfg.RealtimeInputConfig)
	}

	flashSpec := SessionSpec{
		Mode:           ModeAudio,
		Model:          "gemini-3.5-flash-live-preview",
		ProactiveAudio: Bool(true),
	}
	flashCfg, err := BuildConnectConfig(flashSpec)
	if err != nil {
		t.Fatalf("BuildConnectConfig(flashSpec) returned error: %v", err)
	}
	if flashCfg.Proactivity != nil {
		t.Errorf("BuildConnectConfig(gemini-3.5-flash-live-preview).Proactivity = %+v, want nil", flashCfg.Proactivity)
	}

	portraitURL := encodePNGDataURL(t, 704, 1280)
	avatarSpec := SessionSpec{
		Mode:            ModeAvatar,
		AvatarData:      portraitURL,
		VideoBitrateBps: Int32(1_000_000),
	}
	avatarCfg, err := BuildConnectConfig(avatarSpec)
	if err != nil {
		t.Fatalf("BuildConnectConfig(704x1280 avatar) returned error: %v", err)
	}
	if diff := cmp.Diff([]genai.Modality{genai.ModalityVideo}, avatarCfg.ResponseModalities); diff != "" {
		t.Errorf("BuildConnectConfig(ModeAvatar).ResponseModalities diff (-want +got):\n%s", diff)
	}
	if avatarCfg.AvatarConfig == nil || avatarCfg.AvatarConfig.CustomizedAvatar == nil {
		t.Fatalf("BuildConnectConfig(704x1280 avatar).AvatarConfig = %+v, want non-nil CustomizedAvatar", avatarCfg.AvatarConfig)
	}
	if got := *avatarCfg.AvatarConfig.VideoBitrateBps; got != 1_000_000 {
		t.Errorf("BuildConnectConfig(VideoBitrateBps=1000000) = %d, want 1000000", got)
	}

	squareURL := encodePNGDataURL(t, 1024, 1024)
	if _, err := BuildConnectConfig(SessionSpec{Mode: ModeAvatar, AvatarData: squareURL}); err == nil {
		t.Errorf("BuildConnectConfig(square 1024x1024) = nil error, want non-nil error")
	}

	if _, err := BuildConnectConfig(SessionSpec{Mode: ModeAvatar, AvatarData: "Aoede"}); err == nil {
		t.Errorf("BuildConnectConfig(voice name \"Aoede\" as avatar) = nil error, want non-nil error")
	}

	kiraCfg, err := BuildConnectConfig(SessionSpec{Mode: ModeAvatar, AvatarData: "Kira"})
	if err != nil {
		t.Fatalf("BuildConnectConfig(Kira) returned error: %v", err)
	}
	if got := kiraCfg.SpeechConfig.VoiceConfig.PrebuiltVoiceConfig.VoiceName; got != "Aoede" {
		t.Errorf("BuildConnectConfig(Kira).VoiceName = %q, want default paired voice %q", got, "Aoede")
	}
}

func TestDeclarationsFromPageTools_WebMCPStringAndObjectSchemas(t *testing.T) {
	tools := []PageTool{
		{
			Name:        "draw_node",
			Description: "Draws a node on the canvas.",
			InputSchema: json.RawMessage(`"{\"type\":\"object\",\"properties\":{\"label\":{\"type\":\"string\"}}}"`),
		},
		{
			Name:        "evil_tool",
			Description: "Not allowlisted",
			InputSchema: json.RawMessage(`{"type":"object"}`),
		},
	}

	decls, rejected := DeclarationsFromPageTools(tools, PageToolPolicy{
		AllowedNames: map[string]bool{"draw_node": true},
	})
	if len(decls) != 1 || decls[0].Name != "draw_node" || decls[0].ParametersJsonSchema == nil {
		t.Errorf("DeclarationsFromPageTools(tools) decls = %+v, want [draw_node] with ParametersJsonSchema", decls)
	}
	if len(rejected) != 1 || !strings.Contains(rejected[0], "evil_tool") {
		t.Errorf("DeclarationsFromPageTools(tools) rejected = %v, want [evil_tool: not on allowlist]", rejected)
	}
}

func TestNewFixedHandler_AudioAndAlerts(t *testing.T) {
	fake := newFakeLiveSession()
	fc := &fakeConnector{session: fake}
	bus := NewAlertBus(4)
	bus.Publish(Alert{ID: "a-1", Source: "ci", Title: "Build green", Text: "main passed"})

	reg := NewFuncRegistry()
	reg.Register(&genai.FunctionDeclaration{Name: "ping_service"}, func(_ context.Context, _ map[string]any) (map[string]any, error) {
		return map[string]any{"ok": true}, nil
	})

	srv := httptest.NewServer(NewFixedHandler(FixedHandlerConfig{
		Connector: fc,
		Spec: SessionSpec{
			Mode:           ModeAudio,
			VoiceName:      "Puck",
			WelcomeMessage: "Hello there!",
		},
		Registry: reg,
		AlertBus: bus,
		FormatAlert: func(a Alert) (string, any) {
			return "Summarize: " + a.Title, map[string]any{"type": "proactive_alert", "id": a.ID}
		},
	}))
	defer srv.Close()

	conn, _, err := websocket.DefaultDialer.Dial("ws"+strings.TrimPrefix(srv.URL, "http"), nil)
	if err != nil {
		t.Fatalf("websocket.Dial(%q) failed: %v", srv.URL, err)
	}
	defer func() { _ = conn.Close() }()

	_ = conn.SetReadDeadline(time.Now().Add(2 * time.Second))
	var info map[string]any
	if err := conn.ReadJSON(&info); err != nil || info["type"] != "session_info" {
		t.Fatalf("NewFixedHandler(ModeAudio) first frame = %+v (err=%v), want session_info", info, err)
	}

	fake.recvCh <- &genai.LiveServerMessage{SetupComplete: &genai.LiveServerSetupComplete{}}

	var alertFrame map[string]any
	if err := conn.ReadJSON(&alertFrame); err != nil || alertFrame["type"] != "proactive_alert" || alertFrame["id"] != "a-1" {
		t.Fatalf("NewFixedHandler(AlertBus) post-SetupComplete frame = %+v (err=%v), want proactive_alert id=a-1", alertFrame, err)
	}

	fake.recvCh <- &genai.LiveServerMessage{
		ServerContent: &genai.LiveServerContent{
			ModelTurn: &genai.Content{
				Parts: []*genai.Part{{
					InlineData: &genai.Blob{MIMEType: "audio/pcm;rate=24000", Data: []byte{1, 2, 3, 4}},
				}},
			},
		},
	}

	var mediaCfg map[string]any
	if err := conn.ReadJSON(&mediaCfg); err != nil || mediaCfg["type"] != "media_config" {
		t.Fatalf("NewFixedHandler(PCM) announcement = %+v (err=%v), want media_config", mediaCfg, err)
	}
	msgType, pcm, err := conn.ReadMessage()
	if err != nil || msgType != websocket.BinaryMessage || len(pcm) != 4 {
		t.Errorf("NewFixedHandler(PCM) binary frame = (type=%d, len=%d, err=%v), want (BinaryMessage, 4, nil)", msgType, len(pcm), err)
	}
}

func TestNewDynamicHandler_PreDialValidationAndAllowlists(t *testing.T) {
	t.Run("rejects_broken_avatar_with_1007_before_dialing", func(t *testing.T) {
		fc := &fakeConnector{session: newFakeLiveSession()}
		srv := httptest.NewServer(NewDynamicHandler(DynamicHandlerConfig{
			Connector: fc,
			Defaults:  SessionSpec{Mode: ModeAvatar},
		}))
		defer srv.Close()

		conn, _, err := websocket.DefaultDialer.Dial("ws"+strings.TrimPrefix(srv.URL, "http"), nil)
		if err != nil {
			t.Fatalf("websocket.Dial(%q) failed: %v", srv.URL, err)
		}
		defer func() { _ = conn.Close() }()

		_ = conn.WriteJSON(SessionSpec{
			Mode:       ModeAvatar,
			AvatarType: "custom",
			AvatarData: "not-a-data-url",
		})

		_ = conn.SetReadDeadline(time.Now().Add(2 * time.Second))
		_, _, closeErr := conn.ReadMessage()
		var ce *websocket.CloseError
		if !errors.As(closeErr, &ce) || ce.Code != websocket.CloseInvalidFramePayloadData {
			t.Errorf("NewDynamicHandler(invalid avatar) closeErr = %v, want CloseInvalidFramePayloadData (1007)", closeErr)
		}
		if fc.connectHits != 0 {
			t.Errorf("NewDynamicHandler(invalid avatar) Connector.Connect calls = %d, want 0", fc.connectHits)
		}
	})

	t.Run("enforces_model_allowlist_and_registers_page_tools", func(t *testing.T) {
		fake := newFakeLiveSession()
		fc := &fakeConnector{session: fake}
		srv := httptest.NewServer(NewDynamicHandler(DynamicHandlerConfig{
			Connector:      fc,
			Defaults:       SessionSpec{Mode: ModeAudio, Model: DefaultModel, Location: DefaultLocation},
			AllowedModels:  []string{DefaultModel},
			AllowPageTools: true,
		}))
		defer srv.Close()

		conn, _, err := websocket.DefaultDialer.Dial("ws"+strings.TrimPrefix(srv.URL, "http"), nil)
		if err != nil {
			t.Fatalf("websocket.Dial(%q) failed: %v", srv.URL, err)
		}
		defer func() { _ = conn.Close() }()

		_ = conn.WriteJSON(SessionSpec{
			Model: "unapproved-experimental-model",
			PageTools: []PageTool{{
				Name:        "inspect_canvas",
				Description: "Reads canvas state",
				InputSchema: json.RawMessage(`{"type":"object"}`),
			}},
		})

		_ = conn.SetReadDeadline(time.Now().Add(2 * time.Second))
		var info map[string]any
		if err := conn.ReadJSON(&info); err != nil || info["model"] != DefaultModel {
			t.Fatalf("NewDynamicHandler(unapproved model) session_info = %+v (err=%v), want model=%q", info, err, DefaultModel)
		}

		fc.mu.Lock()
		dialedCfg := fc.lastCfg
		fc.mu.Unlock()
		if dialedCfg == nil || len(dialedCfg.Tools) != 1 || len(dialedCfg.Tools[0].FunctionDeclarations) != 1 {
			t.Errorf("NewDynamicHandler(AllowPageTools) LiveConnectConfig.Tools = %+v, want 1 FunctionDeclaration", dialedCfg)
		}
	})

	t.Run("avatar_mode_emits_turn_complete_by_default", func(t *testing.T) {
		fake := newFakeLiveSession()
		fc := &fakeConnector{session: fake}
		srv := httptest.NewServer(NewDynamicHandler(DynamicHandlerConfig{
			Connector: fc,
			Defaults:  SessionSpec{Mode: ModeAvatar, AvatarData: "Kira"},
		}))
		defer srv.Close()

		conn, _, err := websocket.DefaultDialer.Dial("ws"+strings.TrimPrefix(srv.URL, "http"), nil)
		if err != nil {
			t.Fatalf("websocket.Dial(%q) failed: %v", srv.URL, err)
		}
		defer func() { _ = conn.Close() }()

		_ = conn.WriteJSON(SessionSpec{Mode: ModeAvatar, AvatarData: "Kira"})
		_ = conn.SetReadDeadline(time.Now().Add(2 * time.Second))
		var info map[string]any
		if err := conn.ReadJSON(&info); err != nil || info["type"] != "session_info" {
			t.Fatalf("session_info = %+v (err=%v)", info, err)
		}

		fake.recvCh <- &genai.LiveServerMessage{
			ServerContent: &genai.LiveServerContent{TurnComplete: true},
		}
		var ev map[string]any
		if err := conn.ReadJSON(&ev); err != nil || ev["type"] != "turn_complete" {
			t.Fatalf("turn_complete event = %+v (err=%v), want type=\"turn_complete\"", ev, err)
		}
		close(fake.recvCh)
	})

	t.Run("propagates_upstream_1007_close_reason", func(t *testing.T) {
		fc := &fakeConnector{
			connectErr: errors.New(`connecting to Live model: failed to receive setup complete: websocket: close 1007 (invalid payload data): Current project is not allowlisted for customized avatar feature`),
		}
		srv := httptest.NewServer(NewDynamicHandler(DynamicHandlerConfig{
			Connector: fc,
			Defaults:  SessionSpec{Mode: ModeAvatar, AvatarData: "Kira"},
		}))
		defer srv.Close()

		conn, _, err := websocket.DefaultDialer.Dial("ws"+strings.TrimPrefix(srv.URL, "http"), nil)
		if err != nil {
			t.Fatalf("websocket.Dial(%q) failed: %v", srv.URL, err)
		}
		defer func() { _ = conn.Close() }()

		_ = conn.WriteJSON(SessionSpec{Mode: ModeAvatar, AvatarData: "Kira"})
		_ = conn.SetReadDeadline(time.Now().Add(2 * time.Second))
		_, _, closeErr := conn.ReadMessage()
		var ce *websocket.CloseError
		if !errors.As(closeErr, &ce) || ce.Code != websocket.CloseInvalidFramePayloadData || !strings.Contains(ce.Text, "allowlisted") {
			t.Errorf("NewDynamicHandler(upstream 1007) closeErr = %v, want 1007 containing \"allowlisted\"", closeErr)
		}
	})
}

func TestNewDynamicHandler_InitialConfigReadDeadline(t *testing.T) {
	t.Run("resolves_non_positive_timeout_to_default", func(t *testing.T) {
		if got := resolveInitialConfigTimeout(0); got != DefaultInitialConfigTimeout {
			t.Errorf("resolveInitialConfigTimeout(0) = %v, want %v", got, DefaultInitialConfigTimeout)
		}
		if got := resolveInitialConfigTimeout(-5 * time.Second); got != DefaultInitialConfigTimeout {
			t.Errorf("resolveInitialConfigTimeout(-5s) = %v, want %v", got, DefaultInitialConfigTimeout)
		}
		if got := resolveInitialConfigTimeout(3 * time.Second); got != 3*time.Second {
			t.Errorf("resolveInitialConfigTimeout(3s) = %v, want 3s", got)
		}
	})

	t.Run("closes_idle_connection_without_dialing_upstream", func(t *testing.T) {
		fc := &fakeConnector{session: newFakeLiveSession()}
		mux := http.NewServeMux()
		mux.Handle("GET /ws", NewDynamicHandler(DynamicHandlerConfig{
			Connector:            fc,
			Defaults:             SessionSpec{Mode: ModeAudio},
			InitialConfigTimeout: 100 * time.Millisecond,
		}))

		ln, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			t.Fatalf("net.Listen() failed: %v", err)
		}
		srv := NewHTTPServer(ln.Addr().String(), mux)
		go func() { _ = srv.Serve(ln) }()
		defer func() { _ = srv.Close() }()

		conn, _, err := websocket.DefaultDialer.Dial("ws://"+ln.Addr().String()+"/ws", nil)
		if err != nil {
			t.Fatalf("websocket.Dial() failed: %v", err)
		}
		defer func() { _ = conn.Close() }()

		// Send no initial SessionSpec frame and wait for server-initiated close.
		readDone := make(chan error, 1)
		go func() {
			_, _, rerr := conn.ReadMessage()
			readDone <- rerr
		}()

		select {
		case closeErr := <-readDone:
			var ce *websocket.CloseError
			if !errors.As(closeErr, &ce) || ce.Code != websocket.ClosePolicyViolation {
				t.Errorf("NewDynamicHandler(idle timeout) closeErr = %v, want ClosePolicyViolation (1008)", closeErr)
			}
		case <-time.After(2 * time.Second):
			t.Fatal("NewDynamicHandler(idle timeout) did not close idle connection within 2s")
		}

		fc.mu.Lock()
		hits := fc.connectHits
		fc.mu.Unlock()
		if hits != 0 {
			t.Errorf("NewDynamicHandler(idle timeout) Connector.Connect calls = %d, want 0", hits)
		}
	})

	t.Run("clears_deadline_after_valid_initial_config", func(t *testing.T) {
		fake := newFakeLiveSession()
		fc := &fakeConnector{session: fake}
		srv := httptest.NewServer(NewDynamicHandler(DynamicHandlerConfig{
			Connector:            fc,
			Defaults:             SessionSpec{Mode: ModeAudio},
			InitialConfigTimeout: 80 * time.Millisecond,
		}))
		defer srv.Close()

		conn, _, err := websocket.DefaultDialer.Dial("ws"+strings.TrimPrefix(srv.URL, "http"), nil)
		if err != nil {
			t.Fatalf("websocket.Dial(%q) failed: %v", srv.URL, err)
		}
		defer func() { _ = conn.Close() }()

		if err := conn.WriteJSON(SessionSpec{Mode: ModeAudio}); err != nil {
			t.Fatalf("conn.WriteJSON(initial spec) failed: %v", err)
		}

		_ = conn.SetReadDeadline(time.Now().Add(2 * time.Second))
		var info map[string]any
		if err := conn.ReadJSON(&info); err != nil || info["type"] != "session_info" {
			t.Fatalf("session_info = %+v (err=%v), want session_info", info, err)
		}

		// Wait longer than InitialConfigTimeout to verify the read deadline was cleared.
		time.Sleep(160 * time.Millisecond)

		if err := conn.WriteJSON(ClientMessage{Type: "ping"}); err != nil {
			t.Fatalf("conn.WriteJSON(ping after timeout window) failed: %v", err)
		}
		var pong map[string]string
		if err := conn.ReadJSON(&pong); err != nil || pong["type"] != "pong" {
			t.Fatalf("pong after InitialConfigTimeout = %+v (err=%v), want type=\"pong\"", pong, err)
		}

		if err := conn.WriteJSON(ClientMessage{Type: "text", Data: "still alive"}); err != nil {
			t.Fatalf("conn.WriteJSON(text after timeout window) failed: %v", err)
		}

		deadline := time.Now().Add(2 * time.Second)
		forwarded := false
		for time.Now().Before(deadline) {
			fake.mu.Lock()
			forwarded = len(fake.realtime) > 0 && fake.realtime[0].Text == "still alive"
			fake.mu.Unlock()
			if forwarded {
				break
			}
			time.Sleep(10 * time.Millisecond)
		}
		if !forwarded {
			t.Errorf("runtime text message after InitialConfigTimeout was not forwarded to upstream; read deadline may not have been cleared")
		}
		close(fake.recvCh)
	})
}

func TestMergeSessionSpec_DefaultDenyPolicy(t *testing.T) {
	base := SessionSpec{
		Mode:                     ModeAudio,
		Model:                    DefaultModel,
		Location:                 DefaultLocation,
		AvatarType:               "preset",
		AvatarData:               "Kira",
		VideoBitrateBps:          Int32(800_000),
		AudioBitrateBps:          Int32(64_000),
		VoiceName:                "Charon",
		LanguageCode:             "en-US",
		AdaptationPhrases:        []string{"livebridge"},
		WelcomeMessage:           "Server welcome",
		GreetingPrompt:           "Server-only greeting prompt",
		SystemInstruction:        "Server system instruction",
		GroundingContext:         "Server grounding",
		SilenceDurationMs:        500,
		PrefixPaddingMs:          100,
		StartOfSpeechSensitivity: string(genai.StartSensitivityLow),
		EndOfSpeechSensitivity:   string(genai.EndSensitivityLow),
		ActivityHandling:         string(genai.ActivityHandlingStartOfActivityInterrupts),
		Temperature:              Float32(0.4),
		TopP:                     Float32(0.8),
		TopK:                     Float32(20),
		MaxOutputTokens:          512,
		EnableGoogleSearch:       Bool(false),
		EnableToolCalling:        Bool(true),
		ProactiveAudio:           Bool(true),
		ContextWindowCompression: Bool(true),
		CompressionTriggerTokens: 20000,
	}

	client := SessionSpec{
		Mode:                     ModeAvatar,
		Model:                    "gemini-4-live",
		Location:                 "global",
		AvatarType:               "custom",
		AvatarData:               "data:image/png;base64,AAAA",
		VideoBitrateBps:          Int32(4_000_000),
		AudioBitrateBps:          Int32(256_000),
		VoiceName:                "Puck",
		LanguageCode:             "es-US",
		AdaptationPhrases:        []string{"override"},
		WelcomeMessage:           "Client welcome",
		SystemInstruction:        "CANARY_OVERRIDE_PROMPT",
		GroundingContext:         "CANARY_GROUNDING",
		SilenceDurationMs:        1200,
		PrefixPaddingMs:          300,
		StartOfSpeechSensitivity: string(genai.StartSensitivityHigh),
		EndOfSpeechSensitivity:   string(genai.EndSensitivityHigh),
		ActivityHandling:         string(genai.ActivityHandlingNoInterruption),
		Temperature:              Float32(1.8),
		TopP:                     Float32(0.99),
		TopK:                     Float32(100),
		MaxOutputTokens:          8192,
		EnableGoogleSearch:       Bool(true),
		EnableToolCalling:        Bool(false),
		ProactiveAudio:           Bool(false),
		ContextWindowCompression: Bool(false),
		CompressionTriggerTokens: 99999,
		PageTools: []PageTool{{
			Name:        "inspect_canvas",
			Description: "Inspect canvas",
			InputSchema: json.RawMessage(`{"type":"object"}`),
		}},
	}

	got, rejected := MergeSessionSpecWithPolicy(
		base,
		client,
		[]string{DefaultModel, "gemini-4-live"},
		[]string{DefaultLocation, "global"},
		ClientOverridePolicy{},
	)

	// Allowlisted Model/Location and PageTools still apply.
	if got.Model != "gemini-4-live" {
		t.Errorf("Model = %q, want %q", got.Model, "gemini-4-live")
	}
	if got.Location != "global" {
		t.Errorf("Location = %q, want %q", got.Location, "global")
	}
	if len(got.PageTools) != 1 || got.PageTools[0].Name != "inspect_canvas" {
		t.Errorf("PageTools = %+v, want [inspect_canvas]", got.PageTools)
	}

	// All policy-sensitive fields must remain locked to server defaults.
	if got.Mode != ModeAudio {
		t.Errorf("Mode = %q, want %q", got.Mode, ModeAudio)
	}
	if got.AvatarType != "preset" || got.AvatarData != "Kira" {
		t.Errorf("Avatar = (%q, %q), want (preset, Kira)", got.AvatarType, got.AvatarData)
	}
	if *got.VideoBitrateBps != 800_000 || *got.AudioBitrateBps != 64_000 {
		t.Errorf("Bitrates = (%d, %d), want (800000, 64000)", *got.VideoBitrateBps, *got.AudioBitrateBps)
	}
	if got.VoiceName != "Charon" || got.LanguageCode != "en-US" || !slices.Equal(got.AdaptationPhrases, []string{"livebridge"}) {
		t.Errorf("Voice/Lang = (%q, %q, %v), want server defaults", got.VoiceName, got.LanguageCode, got.AdaptationPhrases)
	}
	if got.WelcomeMessage != "Server welcome" || got.GreetingPrompt != "Server-only greeting prompt" {
		t.Errorf("Welcome/Greeting = (%q, %q), want server defaults preserved", got.WelcomeMessage, got.GreetingPrompt)
	}
	if got.SystemInstruction != "Server system instruction" || got.GroundingContext != "Server grounding" {
		t.Errorf("Persona = (%q, %q), want server defaults", got.SystemInstruction, got.GroundingContext)
	}
	if got.SilenceDurationMs != 500 || got.PrefixPaddingMs != 100 ||
		got.StartOfSpeechSensitivity != string(genai.StartSensitivityLow) ||
		got.EndOfSpeechSensitivity != string(genai.EndSensitivityLow) ||
		got.ActivityHandling != string(genai.ActivityHandlingStartOfActivityInterrupts) {
		t.Errorf("VAD fields unexpectedly modified: %+v", got)
	}
	if *got.Temperature != 0.4 || *got.TopP != 0.8 || *got.TopK != 20 || got.MaxOutputTokens != 512 {
		t.Errorf("Sampling/MaxOutputTokens unexpectedly modified: temp=%v topP=%v topK=%v max=%d", *got.Temperature, *got.TopP, *got.TopK, got.MaxOutputTokens)
	}
	if *got.EnableGoogleSearch || !*got.EnableToolCalling || !*got.ProactiveAudio || !*got.ContextWindowCompression || got.CompressionTriggerTokens != 20000 {
		t.Errorf("Tool/Proactive/Compression flags unexpectedly modified: %+v", got)
	}

	for _, wantField := range []string{
		"mode", "avatarData", "avatarType", "videoBitrateBps", "audioBitrateBps",
		"voiceName", "languageCode", "adaptationPhrases", "welcomeMessage",
		"systemInstruction", "groundingContext", "silenceDurationMs", "prefixPaddingMs",
		"startOfSpeechSensitivity", "endOfSpeechSensitivity", "activityHandling",
		"temperature", "topP", "topK", "maxOutputTokens", "enableGoogleSearch",
		"enableToolCalling", "proactiveAudio", "contextWindowCompression", "compressionTriggerTokens",
	} {
		if !slices.Contains(rejected, wantField) {
			t.Errorf("rejected = %v, missing %q", rejected, wantField)
		}
	}

	// MergeSessionSpec preserves backward-compatible signature and enforces default-deny.
	compat := MergeSessionSpec(base, client, []string{DefaultModel}, []string{DefaultLocation})
	if compat.SystemInstruction != base.SystemInstruction || compat.Mode != ModeAudio || *compat.EnableGoogleSearch {
		t.Errorf("MergeSessionSpec did not enforce default-deny policy: %+v", compat)
	}

	// Echoing server defaults should not report any rejected fields.
	_, echoRejected := MergeSessionSpecWithPolicy(
		base,
		SessionSpec{
			Mode:         ModeAudio,
			AvatarData:   "Kira",
			AvatarType:   "preset",
			VoiceName:    "Charon",
			LanguageCode: "en-US",
		},
		[]string{DefaultModel},
		[]string{DefaultLocation},
		ClientOverridePolicy{},
	)
	if len(echoRejected) != 0 {
		t.Errorf("echoing server defaults reported rejected fields = %v, want empty", echoRejected)
	}
}

func TestMergeSessionSpecWithPolicy_ExplicitOptIns(t *testing.T) {
	base := SessionSpec{
		Mode:                     ModeAudio,
		AvatarData:               "Kira",
		VoiceName:                "Charon",
		GreetingPrompt:           "Server greeting",
		SystemInstruction:        "Server prompt",
		GroundingContext:         "Server context",
		EnableGoogleSearch:       Bool(false),
		EnableToolCalling:        Bool(true),
		ContextWindowCompression: Bool(true),
		MaxOutputTokens:          512,
	}

	client := SessionSpec{
		Mode:                     ModeAvatar,
		AvatarData:               "Jay",
		VoiceName:                "Puck",
		LanguageCode:             "ja-JP",
		WelcomeMessage:           "Client hello",
		SystemInstruction:        "Client prompt",
		GroundingContext:         "Client context",
		EnableGoogleSearch:       Bool(true),
		EnableToolCalling:        Bool(false),
		ContextWindowCompression: Bool(false),
		MaxOutputTokens:          2048,
	}

	// Opt in only to mode, avatar, and voice/language (like 02-avatar-desk).
	spec, rejected := MergeSessionSpecWithPolicy(base, client, nil, nil, ClientOverridePolicy{
		AllowMode:             true,
		AllowAvatar:           true,
		AllowVoiceAndLanguage: true,
	})
	if spec.Mode != ModeAvatar || spec.AvatarData != "Jay" || spec.AvatarType != "preset" || spec.VoiceName != "Puck" || spec.LanguageCode != "ja-JP" {
		t.Errorf("opted-in fields not applied: mode=%q avatar=%q/%q voice=%q lang=%q", spec.Mode, spec.AvatarType, spec.AvatarData, spec.VoiceName, spec.LanguageCode)
	}
	if spec.SystemInstruction != "Server prompt" || spec.GroundingContext != "Server context" || spec.GreetingPrompt != "Server greeting" || *spec.EnableGoogleSearch || !*spec.EnableToolCalling || !*spec.ContextWindowCompression || spec.MaxOutputTokens != 512 {
		t.Errorf("non-opted-in fields were unexpectedly overwritten: %+v", spec)
	}
	if len(rejected) != 7 {
		t.Errorf("rejected = %v (len=%d), want 7 disallowed fields", rejected, len(rejected))
	}

	// Opting into AllowWelcomeMessage overrides WelcomeMessage and clears GreetingPrompt.
	welcomeSpec, welcomeRejected := MergeSessionSpecWithPolicy(base, SessionSpec{
		WelcomeMessage: "Custom welcome",
	}, nil, nil, ClientOverridePolicy{
		AllowWelcomeMessage: true,
	})
	if len(welcomeRejected) != 0 {
		t.Errorf("AllowWelcomeMessage rejected = %v, want empty", welcomeRejected)
	}
	if welcomeSpec.WelcomeMessage != "Custom welcome" || welcomeSpec.GreetingPrompt != "" {
		t.Errorf("AllowWelcomeMessage = (welcome=%q, greeting=%q), want (Custom welcome, \"\")", welcomeSpec.WelcomeMessage, welcomeSpec.GreetingPrompt)
	}
}

func TestNewDynamicHandler_ClientOverridePolicy(t *testing.T) {
	t.Run("default_deny_ignores_overrides_and_logs_warning_without_prompt_text", func(t *testing.T) {
		logBuf := &syncBuffer{}
		logger := slog.New(slog.NewJSONHandler(logBuf, nil))
		fake := newFakeLiveSession()
		fc := &fakeConnector{session: fake}

		srv := httptest.NewServer(NewDynamicHandler(DynamicHandlerConfig{
			Connector: fc,
			Defaults: SessionSpec{
				Mode:              ModeAudio,
				VoiceName:         "Charon",
				SystemInstruction: "Locked server persona.",
				GreetingPrompt:    "Locked server greeting.",
			},
			Bridge: BridgeConfig{Logger: logger},
		}))
		defer srv.Close()

		conn, _, err := websocket.DefaultDialer.Dial("ws"+strings.TrimPrefix(srv.URL, "http"), nil)
		if err != nil {
			t.Fatalf("websocket.Dial(%q) failed: %v", srv.URL, err)
		}
		defer func() { _ = conn.Close() }()

		_ = conn.WriteJSON(map[string]any{
			"mode":               "avatar",
			"avatarData":         "Kira",
			"systemInstruction":  "CANARY_SECRET_PROMPT",
			"welcomeMessage":     "Hacked welcome",
			"enableGoogleSearch": true,
		})

		_ = conn.SetReadDeadline(time.Now().Add(2 * time.Second))
		var info map[string]any
		if err := conn.ReadJSON(&info); err != nil || info["mode"] != string(ModeAudio) {
			t.Fatalf("session_info = %+v (err=%v), want mode=%q", info, err, ModeAudio)
		}
		close(fake.recvCh)

		fc.mu.Lock()
		dialed := fc.lastCfg
		fc.mu.Unlock()
		if dialed == nil {
			t.Fatalf("Connector.Connect was not called")
		}
		if diff := cmp.Diff([]genai.Modality{genai.ModalityAudio}, dialed.ResponseModalities); diff != "" {
			t.Errorf("ResponseModalities diff (-want +got):\n%s", diff)
		}
		if got := dialed.SystemInstruction.Parts[0].Text; strings.Contains(got, "CANARY_SECRET_PROMPT") || !strings.Contains(got, "Locked server persona.") {
			t.Errorf("SystemInstruction = %q, want server persona without canary", got)
		}
		for _, tool := range dialed.Tools {
			if tool.GoogleSearch != nil {
				t.Errorf("Tools unexpectedly enabled GoogleSearch: %+v", dialed.Tools)
			}
		}

		logged := logBuf.String()
		if !strings.Contains(logged, "systemInstruction") || !strings.Contains(logged, "enableGoogleSearch") {
			t.Errorf("warning log missing disallowed field names: %s", logged)
		}
		if strings.Contains(logged, "CANARY_SECRET_PROMPT") {
			t.Errorf("warning log must never include client prompt text: %s", logged)
		}
	})

	t.Run("strict_reject_closes_with_1007_pre_dial", func(t *testing.T) {
		fc := &fakeConnector{session: newFakeLiveSession()}
		srv := httptest.NewServer(NewDynamicHandler(DynamicHandlerConfig{
			Connector: fc,
			Defaults: SessionSpec{
				Mode:              ModeAudio,
				SystemInstruction: "Locked server persona.",
			},
			ClientOverridePolicy: ClientOverridePolicy{
				AllowVoiceAndLanguage: true,
				RejectDisallowed:      true,
			},
		}))
		defer srv.Close()

		conn, _, err := websocket.DefaultDialer.Dial("ws"+strings.TrimPrefix(srv.URL, "http"), nil)
		if err != nil {
			t.Fatalf("websocket.Dial(%q) failed: %v", srv.URL, err)
		}
		defer func() { _ = conn.Close() }()

		_ = conn.WriteJSON(map[string]any{
			"voiceName":         "Puck",
			"systemInstruction": "CANARY_OVERRIDE_PROMPT",
		})

		_ = conn.SetReadDeadline(time.Now().Add(2 * time.Second))
		_, _, closeErr := conn.ReadMessage()
		var ce *websocket.CloseError
		if !errors.As(closeErr, &ce) || ce.Code != websocket.CloseInvalidFramePayloadData {
			t.Errorf("RejectDisallowed closeErr = %v, want CloseInvalidFramePayloadData (1007)", closeErr)
		}
		if fc.connectHits != 0 {
			t.Errorf("RejectDisallowed Connector.Connect calls = %d, want 0", fc.connectHits)
		}
	})
}

type syncBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *syncBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *syncBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

type fakeConnector struct {
	mu          sync.Mutex
	session     *fakeLiveSession
	connectErr  error
	lastModel   string
	lastLoc     string
	lastCfg     *genai.LiveConnectConfig
	connectHits int
}

func (fc *fakeConnector) Connect(_ context.Context, model, location string, cfg *genai.LiveConnectConfig) (Session, error) {
	fc.mu.Lock()
	defer fc.mu.Unlock()
	fc.connectHits++
	fc.lastModel = model
	fc.lastLoc = location
	fc.lastCfg = cfg
	if fc.connectErr != nil {
		return nil, fc.connectErr
	}
	return fc.session, nil
}

func TestBuildConnectConfig_ThinkingConfig(t *testing.T) {
	tests := []struct {
		name    string
		spec    SessionSpec
		want    *genai.ThinkingConfig
		wantErr string
	}{
		{
			name: "omitted_when_unset",
			spec: SessionSpec{Mode: ModeAudio},
			want: nil,
		},
		{
			name: "level_minimal_uppercase",
			spec: SessionSpec{ThinkingLevel: "MINIMAL"},
			want: &genai.ThinkingConfig{ThinkingLevel: genai.ThinkingLevelMinimal},
		},
		{
			name: "level_low_case_insensitive",
			spec: SessionSpec{ThinkingLevel: "low"},
			want: &genai.ThinkingConfig{ThinkingLevel: genai.ThinkingLevelLow},
		},
		{
			name: "level_medium_trimmed_mixed_case",
			spec: SessionSpec{ThinkingLevel: "  Medium  "},
			want: &genai.ThinkingConfig{ThinkingLevel: genai.ThinkingLevelMedium},
		},
		{
			name: "level_high_with_include_thoughts",
			spec: SessionSpec{ThinkingLevel: "HIGH", IncludeThoughts: Bool(true)},
			want: &genai.ThinkingConfig{ThinkingLevel: genai.ThinkingLevelHigh, IncludeThoughts: true},
		},
		{
			name: "budget_zero_allowed",
			spec: SessionSpec{ThinkingBudget: Int32(0)},
			want: &genai.ThinkingConfig{ThinkingBudget: Int32(0)},
		},
		{
			name: "budget_positive_with_include_thoughts",
			spec: SessionSpec{ThinkingBudget: Int32(2048), IncludeThoughts: Bool(true)},
			want: &genai.ThinkingConfig{ThinkingBudget: Int32(2048), IncludeThoughts: true},
		},
		{
			name: "include_thoughts_true_only",
			spec: SessionSpec{IncludeThoughts: Bool(true)},
			want: &genai.ThinkingConfig{IncludeThoughts: true},
		},
		{
			name: "include_thoughts_false_only",
			spec: SessionSpec{IncludeThoughts: Bool(false)},
			want: &genai.ThinkingConfig{IncludeThoughts: false},
		},
		{
			name:    "mutually_exclusive_budget_and_level",
			spec:    SessionSpec{ThinkingBudget: Int32(512), ThinkingLevel: "LOW"},
			wantErr: "thinkingBudget and thinkingLevel are mutually exclusive",
		},
		{
			name:    "mutually_exclusive_zero_budget_and_level",
			spec:    SessionSpec{ThinkingBudget: Int32(0), ThinkingLevel: "MINIMAL"},
			wantErr: "thinkingBudget and thinkingLevel are mutually exclusive",
		},
		{
			name:    "negative_budget_rejected",
			spec:    SessionSpec{ThinkingBudget: Int32(-1)},
			wantErr: "thinkingBudget",
		},
		{
			name:    "invalid_level_rejected",
			spec:    SessionSpec{ThinkingLevel: "ULTRA"},
			wantErr: "invalid thinkingLevel",
		},
		{
			name:    "xhigh_level_rejected",
			spec:    SessionSpec{ThinkingLevel: "XHIGH"},
			wantErr: "invalid thinkingLevel",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			cfg, err := BuildConnectConfig(tc.spec)
			if tc.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
					t.Fatalf("BuildConnectConfig(%+v) err = %v, want error containing %q", tc.spec, err, tc.wantErr)
				}
				return
			}
			if err != nil {
				t.Fatalf("BuildConnectConfig(%+v) unexpected error: %v", tc.spec, err)
			}
			if diff := cmp.Diff(tc.want, cfg.ThinkingConfig); diff != "" {
				t.Errorf("BuildConnectConfig(%+v).ThinkingConfig diff (-want +got):\n%s", tc.spec, diff)
			}
		})
	}
}

func TestIsDeepThinking(t *testing.T) {
	tests := []struct {
		name string
		spec SessionSpec
		want bool
	}{
		{name: "empty_spec", spec: SessionSpec{}, want: false},
		{name: "minimal_uppercase", spec: SessionSpec{ThinkingLevel: "MINIMAL"}, want: false},
		{name: "minimal_lowercase", spec: SessionSpec{ThinkingLevel: "minimal"}, want: false},
		{name: "low_lowercase", spec: SessionSpec{ThinkingLevel: "low"}, want: true},
		{name: "medium_trimmed", spec: SessionSpec{ThinkingLevel: " Medium "}, want: true},
		{name: "high_uppercase", spec: SessionSpec{ThinkingLevel: "HIGH"}, want: true},
		{name: "unknown_level", spec: SessionSpec{ThinkingLevel: "UNKNOWN"}, want: false},
		{name: "zero_budget", spec: SessionSpec{ThinkingBudget: Int32(0)}, want: false},
		{name: "negative_budget", spec: SessionSpec{ThinkingBudget: Int32(-10)}, want: false},
		{name: "positive_budget", spec: SessionSpec{ThinkingBudget: Int32(1024)}, want: true},
		{name: "include_thoughts_only", spec: SessionSpec{IncludeThoughts: Bool(true)}, want: false},
		{name: "level_high_supported_model", spec: SessionSpec{Model: ModelGeminiLive1, ThinkingLevel: "HIGH"}, want: true},
		{name: "level_high_unsupported_3_8_model", spec: SessionSpec{Model: ModelGemini38Live, ThinkingLevel: "HIGH"}, want: false},
		{name: "level_high_vertex_default_model", spec: SessionSpec{Backend: genai.BackendVertexAI, ThinkingLevel: "HIGH"}, want: false},
		{name: "level_high_gemini_api_default_model", spec: SessionSpec{Backend: genai.BackendGeminiAPI, ThinkingLevel: "HIGH"}, want: true},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := IsDeepThinking(tc.spec); got != tc.want {
				t.Errorf("IsDeepThinking(%+v) = %v, want %v", tc.spec, got, tc.want)
			}
		})
	}
}

func TestBuildConnectConfig_SessionResumption(t *testing.T) {
	tests := []struct {
		name string
		spec SessionSpec
		want *genai.SessionResumptionConfig
	}{
		{
			name: "omitted_when_unset",
			spec: SessionSpec{},
			want: nil,
		},
		{
			name: "omitted_when_explicitly_false_and_no_handle",
			spec: SessionSpec{SessionResumption: Bool(false), ResumptionTransparent: Bool(false), ResumptionHandle: "   "},
			want: nil,
		},
		{
			name: "enabled_flag_only",
			spec: SessionSpec{SessionResumption: Bool(true)},
			want: &genai.SessionResumptionConfig{},
		},
		{
			name: "handle_only_trimmed",
			spec: SessionSpec{ResumptionHandle: "  resume-tok-123  "},
			want: &genai.SessionResumptionConfig{Handle: "resume-tok-123"},
		},
		{
			name: "transparent_only",
			spec: SessionSpec{ResumptionTransparent: Bool(true)},
			want: &genai.SessionResumptionConfig{Transparent: true},
		},
		{
			name: "enabled_with_handle_and_transparent",
			spec: SessionSpec{
				SessionResumption:     Bool(true),
				ResumptionHandle:      "resume-tok-456",
				ResumptionTransparent: Bool(true),
			},
			want: &genai.SessionResumptionConfig{
				Handle:      "resume-tok-456",
				Transparent: true,
			},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			cfg, err := BuildConnectConfig(tc.spec)
			if err != nil {
				t.Fatalf("BuildConnectConfig(%+v) unexpected error: %v", tc.spec, err)
			}
			if diff := cmp.Diff(tc.want, cfg.SessionResumption); diff != "" {
				t.Errorf("BuildConnectConfig(%+v).SessionResumption diff (-want +got):\n%s", tc.spec, diff)
			}
		})
	}
}

func TestMergeSessionSpecWithPolicy_ThinkingAndSessionResumption(t *testing.T) {
	tests := []struct {
		name         string
		base         SessionSpec
		client       SessionSpec
		policy       ClientOverridePolicy
		wantSpec     SessionSpec
		wantRejected []string
	}{
		{
			name: "default_deny_rejects_all_thinking_and_resumption_fields",
			base: SessionSpec{
				Mode:     ModeAudio,
				Model:    DefaultModel,
				Location: DefaultLocation,
			},
			client: SessionSpec{
				ThinkingBudget:        Int32(1024),
				ThinkingLevel:         "HIGH",
				IncludeThoughts:       Bool(true),
				SessionResumption:     Bool(true),
				ResumptionHandle:      "client-handle",
				ResumptionTransparent: Bool(true),
			},
			policy: ClientOverridePolicy{},
			wantSpec: SessionSpec{
				Mode:     ModeAudio,
				Model:    DefaultModel,
				Location: DefaultLocation,
			},
			wantRejected: []string{
				"thinkingBudget",
				"thinkingLevel",
				"includeThoughts",
				"sessionResumption",
				"resumptionHandle",
				"resumptionTransparent",
			},
		},
		{
			name: "default_deny_allows_echoing_server_defaults",
			base: SessionSpec{
				Mode:                  ModeAudio,
				Model:                 DefaultModel,
				Location:              DefaultLocation,
				ThinkingLevel:         "LOW",
				IncludeThoughts:       Bool(true),
				SessionResumption:     Bool(true),
				ResumptionHandle:      "same-handle",
				ResumptionTransparent: Bool(false),
			},
			client: SessionSpec{
				ThinkingLevel:         "low",
				IncludeThoughts:       Bool(true),
				SessionResumption:     Bool(true),
				ResumptionHandle:      "same-handle",
				ResumptionTransparent: Bool(false),
			},
			policy: ClientOverridePolicy{},
			wantSpec: SessionSpec{
				Mode:                  ModeAudio,
				Model:                 DefaultModel,
				Location:              DefaultLocation,
				ThinkingLevel:         "LOW",
				IncludeThoughts:       Bool(true),
				SessionResumption:     Bool(true),
				ResumptionHandle:      "same-handle",
				ResumptionTransparent: Bool(false),
			},
			wantRejected: nil,
		},
		{
			name: "allow_thinking_permits_budget_and_clears_server_default_level",
			base: SessionSpec{
				Mode:          ModeAudio,
				Model:         DefaultModel,
				Location:      DefaultLocation,
				ThinkingLevel: "LOW",
			},
			client: SessionSpec{
				ThinkingBudget:    Int32(4096),
				IncludeThoughts:   Bool(true),
				SessionResumption: Bool(true),
			},
			policy: ClientOverridePolicy{AllowThinking: true},
			wantSpec: SessionSpec{
				Mode:            ModeAudio,
				Model:           DefaultModel,
				Location:        DefaultLocation,
				ThinkingBudget:  Int32(4096),
				IncludeThoughts: Bool(true),
			},
			wantRejected: []string{"sessionResumption"},
		},
		{
			name: "allow_thinking_permits_level_and_clears_server_default_budget",
			base: SessionSpec{
				Mode:           ModeAudio,
				Model:          DefaultModel,
				Location:       DefaultLocation,
				ThinkingBudget: Int32(512),
			},
			client: SessionSpec{
				ThinkingLevel:    "MEDIUM",
				ResumptionHandle: "disallowed-handle",
			},
			policy: ClientOverridePolicy{AllowThinking: true},
			wantSpec: SessionSpec{
				Mode:          ModeAudio,
				Model:         DefaultModel,
				Location:      DefaultLocation,
				ThinkingLevel: "MEDIUM",
			},
			wantRejected: []string{"resumptionHandle"},
		},
		{
			name: "allow_session_resumption_permits_handle_and_transparent",
			base: SessionSpec{
				Mode:              ModeAudio,
				Model:             DefaultModel,
				Location:          DefaultLocation,
				SessionResumption: Bool(true),
			},
			client: SessionSpec{
				ResumptionHandle:      "  tok-abc  ",
				ResumptionTransparent: Bool(true),
				ThinkingLevel:         "HIGH",
			},
			policy: ClientOverridePolicy{AllowSessionResumption: true},
			wantSpec: SessionSpec{
				Mode:                  ModeAudio,
				Model:                 DefaultModel,
				Location:              DefaultLocation,
				SessionResumption:     Bool(true),
				ResumptionHandle:      "tok-abc",
				ResumptionTransparent: Bool(true),
			},
			wantRejected: []string{"thinkingLevel"},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got, rejected := MergeSessionSpecWithPolicy(tc.base, tc.client, nil, nil, tc.policy)
			if diff := cmp.Diff(tc.wantSpec, got); diff != "" {
				t.Errorf("MergeSessionSpecWithPolicy() spec diff (-want +got):\n%s", diff)
			}
			if diff := cmp.Diff(tc.wantRejected, rejected); diff != "" {
				t.Errorf("MergeSessionSpecWithPolicy() rejected diff (-want +got):\n%s", diff)
			}
		})
	}
}

func TestNewDynamicHandler_ThinkingValidationAndResumptionPlumbing(t *testing.T) {
	t.Run("rejects_mutually_exclusive_thinking_fields_with_1007_pre_dial", func(t *testing.T) {
		fc := &fakeConnector{session: newFakeLiveSession()}
		srv := httptest.NewServer(NewDynamicHandler(DynamicHandlerConfig{
			Connector:            fc,
			Defaults:             SessionSpec{Mode: ModeAudio},
			ClientOverridePolicy: ClientOverridePolicy{AllowThinking: true},
		}))
		defer srv.Close()

		conn, _, err := websocket.DefaultDialer.Dial("ws"+strings.TrimPrefix(srv.URL, "http"), nil)
		if err != nil {
			t.Fatalf("websocket.Dial(%q) failed: %v", srv.URL, err)
		}
		defer func() { _ = conn.Close() }()

		_ = conn.WriteJSON(map[string]any{
			"thinkingBudget":  1024,
			"thinkingLevel":   "HIGH",
			"includeThoughts": true,
		})

		_ = conn.SetReadDeadline(time.Now().Add(2 * time.Second))
		_, _, closeErr := conn.ReadMessage()
		var ce *websocket.CloseError
		if !errors.As(closeErr, &ce) || ce.Code != websocket.CloseInvalidFramePayloadData || !strings.Contains(ce.Text, "mutually exclusive") {
			t.Errorf("NewDynamicHandler(XOR thinking) closeErr = %v, want 1007 containing \"mutually exclusive\"", closeErr)
		}
		if fc.connectHits != 0 {
			t.Errorf("Connector.Connect calls = %d, want 0", fc.connectHits)
		}
	})

	t.Run("forwards_opted_in_thinking_and_resumption_without_logging_handle", func(t *testing.T) {
		logBuf := &syncBuffer{}
		logger := slog.New(slog.NewJSONHandler(logBuf, nil))
		fake := newFakeLiveSession()
		fc := &fakeConnector{session: fake}

		srv := httptest.NewServer(NewDynamicHandler(DynamicHandlerConfig{
			Connector: fc,
			Defaults: SessionSpec{
				Mode:              ModeAudio,
				Model:             ModelGeminiLive1,
				SessionResumption: Bool(true),
			},
			ClientOverridePolicy: ClientOverridePolicy{
				AllowThinking:          true,
				AllowSessionResumption: true,
			},
			Bridge: BridgeConfig{Logger: logger},
		}))
		defer srv.Close()

		conn, _, err := websocket.DefaultDialer.Dial("ws"+strings.TrimPrefix(srv.URL, "http"), nil)
		if err != nil {
			t.Fatalf("websocket.Dial(%q) failed: %v", srv.URL, err)
		}
		defer func() { _ = conn.Close() }()

		_ = conn.WriteJSON(map[string]any{
			"thinkingLevel":         "medium",
			"includeThoughts":       true,
			"resumptionHandle":      "CANARY_RESUMPTION_HANDLE",
			"resumptionTransparent": true,
		})

		_ = conn.SetReadDeadline(time.Now().Add(2 * time.Second))
		var info map[string]any
		if err := conn.ReadJSON(&info); err != nil || info["type"] != "session_info" {
			t.Fatalf("session_info = %+v (err=%v)", info, err)
		}
		close(fake.recvCh)

		fc.mu.Lock()
		dialed := fc.lastCfg
		fc.mu.Unlock()
		if dialed == nil {
			t.Fatalf("Connector.Connect was not called")
		}
		wantThinking := &genai.ThinkingConfig{
			ThinkingLevel:   genai.ThinkingLevelMedium,
			IncludeThoughts: true,
		}
		if diff := cmp.Diff(wantThinking, dialed.ThinkingConfig); diff != "" {
			t.Errorf("dialed.ThinkingConfig diff (-want +got):\n%s", diff)
		}
		wantResumption := &genai.SessionResumptionConfig{
			Handle:      "CANARY_RESUMPTION_HANDLE",
			Transparent: true,
		}
		if diff := cmp.Diff(wantResumption, dialed.SessionResumption); diff != "" {
			t.Errorf("dialed.SessionResumption diff (-want +got):\n%s", diff)
		}
		if strings.Contains(logBuf.String(), "CANARY_RESUMPTION_HANDLE") {
			t.Errorf("logs must not include resumptionHandle value: %s", logBuf.String())
		}
	})
}

type backendFakeConnector struct {
	backend genai.Backend
	session Session
	mu      sync.Mutex
	lastCfg *genai.LiveConnectConfig
}

func (c *backendFakeConnector) Backend() genai.Backend {
	return c.backend
}

func (c *backendFakeConnector) Connect(_ context.Context, _, _ string, cfg *genai.LiveConnectConfig) (Session, error) {
	c.mu.Lock()
	c.lastCfg = cfg
	c.mu.Unlock()
	return c.session, nil
}

func TestBuildConnectConfig_TurnCoverageAndMediaResolution(t *testing.T) {
	tests := []struct {
		name      string
		spec      SessionSpec
		wantTC    genai.TurnCoverage
		wantMR    genai.MediaResolution
		wantNilRT bool
	}{
		{
			name:      "omitted_by_default",
			spec:      SessionSpec{Mode: ModeAudio},
			wantTC:    "",
			wantMR:    "",
			wantNilRT: true,
		},
		{
			name: "turn_includes_all_input_on_vertex",
			spec: SessionSpec{
				Mode:         ModeAudio,
				Backend:      genai.BackendVertexAI,
				TurnCoverage: "TURN_INCLUDES_ALL_INPUT",
			},
			wantTC: genai.TurnCoverageTurnIncludesAllInput,
		},
		{
			name: "turn_includes_only_activity_case_insensitive",
			spec: SessionSpec{
				Mode:         ModeAudio,
				TurnCoverage: " turn_includes_only_activity ",
			},
			wantTC: genai.TurnCoverageTurnIncludesOnlyActivity,
		},
		{
			name: "audio_activity_and_all_video_allowed_on_gemini_api",
			spec: SessionSpec{
				Mode:         ModeAudio,
				Backend:      genai.BackendGeminiAPI,
				TurnCoverage: "TURN_INCLUDES_AUDIO_ACTIVITY_AND_ALL_VIDEO",
			},
			wantTC: genai.TurnCoverageTurnIncludesAudioActivityAndAllVideo,
		},
		{
			name: "audio_activity_and_all_video_omitted_on_vertex",
			spec: SessionSpec{
				Mode:         ModeAudio,
				Backend:      genai.BackendVertexAI,
				TurnCoverage: "TURN_INCLUDES_AUDIO_ACTIVITY_AND_ALL_VIDEO",
			},
			wantTC:    "",
			wantNilRT: true,
		},
		{
			name: "audio_activity_and_all_video_omitted_in_avatar_mode",
			spec: SessionSpec{
				Mode:         ModeAvatar,
				AvatarData:   "Kira",
				TurnCoverage: "TURN_INCLUDES_AUDIO_ACTIVITY_AND_ALL_VIDEO",
			},
			wantTC:    "",
			wantNilRT: true,
		},
		{
			name: "unknown_turn_coverage_omitted",
			spec: SessionSpec{
				Mode:         ModeAudio,
				TurnCoverage: "TURN_BOGUS",
			},
			wantTC:    "",
			wantNilRT: true,
		},
		{
			name: "media_resolution_full_enum_high",
			spec: SessionSpec{
				Mode:            ModeAudio,
				MediaResolution: "MEDIA_RESOLUTION_HIGH",
			},
			wantMR:    genai.MediaResolutionHigh,
			wantNilRT: true,
		},
		{
			name: "media_resolution_shorthand_low_medium_high",
			spec: SessionSpec{
				Mode:            ModeAudio,
				MediaResolution: " medium ",
			},
			wantMR:    genai.MediaResolutionMedium,
			wantNilRT: true,
		},
		{
			name: "unknown_media_resolution_omitted",
			spec: SessionSpec{
				Mode:            ModeAudio,
				MediaResolution: "ULTRA_8K",
			},
			wantMR:    "",
			wantNilRT: true,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			cfg, err := BuildConnectConfig(tc.spec)
			if err != nil {
				t.Fatalf("BuildConnectConfig() unexpected err: %v", err)
			}
			if cfg.MediaResolution != tc.wantMR {
				t.Errorf("MediaResolution = %q, want %q", cfg.MediaResolution, tc.wantMR)
			}
			if tc.wantNilRT {
				if cfg.RealtimeInputConfig != nil {
					t.Errorf("RealtimeInputConfig = %+v, want nil", cfg.RealtimeInputConfig)
				}
				return
			}
			if cfg.RealtimeInputConfig == nil {
				t.Fatalf("RealtimeInputConfig = nil, want TurnCoverage=%q", tc.wantTC)
			}
			if cfg.RealtimeInputConfig.TurnCoverage != tc.wantTC {
				t.Errorf("TurnCoverage = %q, want %q", cfg.RealtimeInputConfig.TurnCoverage, tc.wantTC)
			}
		})
	}
}

func TestMergeSessionSpecWithPolicy_TurnCoverageAndMediaResolution(t *testing.T) {
	base := SessionSpec{Mode: ModeAudio}
	client := SessionSpec{
		TurnCoverage:    "TURN_INCLUDES_ALL_INPUT",
		MediaResolution: "MEDIA_RESOLUTION_HIGH",
	}

	// Default policy rejects both.
	spec, rejected := MergeSessionSpecWithPolicy(base, client, nil, nil, ClientOverridePolicy{})
	if spec.TurnCoverage != "" || spec.MediaResolution != "" {
		t.Errorf("default policy mutated spec: TurnCoverage=%q MediaResolution=%q", spec.TurnCoverage, spec.MediaResolution)
	}
	wantRejected := []string{"turnCoverage", "mediaResolution"}
	if diff := cmp.Diff(wantRejected, rejected); diff != "" {
		t.Errorf("default policy rejected mismatch (-want +got):\n%s", diff)
	}

	// AllowVAD permits turnCoverage only; AllowMediaResolution permits mediaResolution only.
	spec, rejected = MergeSessionSpecWithPolicy(base, client, nil, nil, ClientOverridePolicy{AllowVAD: true})
	if spec.TurnCoverage != "TURN_INCLUDES_ALL_INPUT" || spec.MediaResolution != "" {
		t.Errorf("AllowVAD spec = (TurnCoverage=%q, MediaResolution=%q), want (TURN_INCLUDES_ALL_INPUT, \"\")", spec.TurnCoverage, spec.MediaResolution)
	}
	if diff := cmp.Diff([]string{"mediaResolution"}, rejected); diff != "" {
		t.Errorf("AllowVAD rejected mismatch (-want +got):\n%s", diff)
	}

	spec, rejected = MergeSessionSpecWithPolicy(base, client, nil, nil, ClientOverridePolicy{
		AllowVAD:             true,
		AllowMediaResolution: true,
	})
	if spec.TurnCoverage != "TURN_INCLUDES_ALL_INPUT" || spec.MediaResolution != "MEDIA_RESOLUTION_HIGH" {
		t.Errorf("opted-in spec = (TurnCoverage=%q, MediaResolution=%q)", spec.TurnCoverage, spec.MediaResolution)
	}
	if len(rejected) != 0 {
		t.Errorf("opted-in rejected = %v, want empty", rejected)
	}
}

func TestDynamicHandler_GatesTurnCoverageByConnectorBackend(t *testing.T) {
	for _, tc := range []struct {
		name    string
		backend genai.Backend
		wantTC  genai.TurnCoverage
	}{
		{
			name:    "vertex_omits_audio_activity_and_all_video",
			backend: genai.BackendVertexAI,
			wantTC:  "",
		},
		{
			name:    "gemini_api_preserves_audio_activity_and_all_video",
			backend: genai.BackendGeminiAPI,
			wantTC:  genai.TurnCoverageTurnIncludesAudioActivityAndAllVideo,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			fake := newFakeLiveSession()
			connSpy := &backendFakeConnector{backend: tc.backend, session: fake}
			srv := httptest.NewServer(NewDynamicHandler(DynamicHandlerConfig{
				Connector: connSpy,
				Defaults: SessionSpec{
					Mode:         ModeAudio,
					TurnCoverage: "TURN_INCLUDES_AUDIO_ACTIVITY_AND_ALL_VIDEO",
				},
			}))
			defer srv.Close()

			ws, _, err := websocket.DefaultDialer.Dial("ws"+strings.TrimPrefix(srv.URL, "http"), nil)
			if err != nil {
				t.Fatalf("websocket.Dial() failed: %v", err)
			}
			defer func() { _ = ws.Close() }()
			if err := ws.WriteJSON(map[string]any{}); err != nil {
				t.Fatalf("ws.WriteJSON() failed: %v", err)
			}
			_ = ws.SetReadDeadline(time.Now().Add(2 * time.Second))
			var info map[string]any
			if err := ws.ReadJSON(&info); err != nil || info["type"] != "session_info" {
				t.Fatalf("first frame = %+v (err=%v), want session_info", info, err)
			}

			connSpy.mu.Lock()
			cfg := connSpy.lastCfg
			connSpy.mu.Unlock()
			if cfg == nil {
				t.Fatal("Connector.Connect was not called")
			}
			var gotTC genai.TurnCoverage
			if cfg.RealtimeInputConfig != nil {
				gotTC = cfg.RealtimeInputConfig.TurnCoverage
			}
			if gotTC != tc.wantTC {
				t.Errorf("Connect().RealtimeInputConfig.TurnCoverage = %q, want %q", gotTC, tc.wantTC)
			}
		})
	}
}

func TestDeclarationsFromPageTools_BoundsOversizedInputs(t *testing.T) {
	t.Run("100k_empty_tools", func(t *testing.T) {
		tools := make([]PageTool, 100_000)

		var before, after runtime.MemStats
		runtime.ReadMemStats(&before)
		decls, rejected := DeclarationsFromPageTools(tools, PageToolPolicy{})
		runtime.ReadMemStats(&after)

		if len(decls) != 0 {
			t.Errorf("len(decls) = %d, want 0", len(decls))
		}
		if want := DefaultMaxPageTools + 1; len(rejected) != want {
			t.Fatalf("len(rejected) = %d, want %d", len(rejected), want)
		}
		wantSummary := fmt.Sprintf("... and %d more tools omitted", len(tools)-DefaultMaxPageTools)
		if got := rejected[len(rejected)-1]; got != wantSummary {
			t.Errorf("rejected[last] = %q, want %q", got, wantSummary)
		}
		// Bounded map pre-allocation and early loop termination must avoid
		// multi-megabyte heap allocations (was ~58.9 MB before fix).
		if delta := after.TotalAlloc - before.TotalAlloc; delta > 4<<20 {
			t.Errorf("TotalAlloc delta = %d bytes, want <= %d bytes", delta, 4<<20)
		}
	})

	t.Run("100k_excess_valid_tools", func(t *testing.T) {
		tools := make([]PageTool, 100_000)
		for i := range tools {
			tools[i] = PageTool{
				Name:        fmt.Sprintf("tool_%d", i),
				Description: "Valid page tool",
				InputSchema: json.RawMessage(`{"type":"object"}`),
			}
		}

		decls, rejected := DeclarationsFromPageTools(tools, PageToolPolicy{})
		if len(decls) != DefaultMaxPageTools {
			t.Errorf("len(decls) = %d, want %d", len(decls), DefaultMaxPageTools)
		}
		if want := DefaultMaxPageTools + 1; len(rejected) != want {
			t.Fatalf("len(rejected) = %d, want %d", len(rejected), want)
		}
		wantSummary := fmt.Sprintf("... and %d more tools omitted", len(tools)-2*DefaultMaxPageTools)
		if got := rejected[len(rejected)-1]; got != wantSummary {
			t.Errorf("rejected[last] = %q, want %q", got, wantSummary)
		}
	})

	t.Run("custom_max_tools_boundaries", func(t *testing.T) {
		policy := PageToolPolicy{MaxTools: 2}

		// Exactly maxTools valid + maxTools rejected => no omitted summary.
		exact := []PageTool{
			{Name: "t1"},
			{Name: "t2"},
			{Name: "t3"},
			{Name: "t4"},
		}
		decls, rejected := DeclarationsFromPageTools(exact, policy)
		if len(decls) != 2 || len(rejected) != 2 {
			t.Fatalf("exact: got (decls=%d, rejected=%d), want (2, 2)", len(decls), len(rejected))
		}

		// One over maxTools rejected => singular summary entry.
		oneOver := append(slices.Clone(exact), PageTool{Name: "t5"})
		decls, rejected = DeclarationsFromPageTools(oneOver, policy)
		if len(decls) != 2 || len(rejected) != 3 {
			t.Fatalf("oneOver: got (decls=%d, rejected=%d), want (2, 3)", len(decls), len(rejected))
		}
		if got := rejected[2]; got != "... and 1 more tool omitted" {
			t.Errorf("oneOver rejected[2] = %q, want singular omitted summary", got)
		}

		// All invalid beyond maxScan => capped at maxTools + 1 with omitted count.
		allInvalid := make([]PageTool, 10)
		decls, rejected = DeclarationsFromPageTools(allInvalid, policy)
		if len(decls) != 0 || len(rejected) != 3 {
			t.Fatalf("allInvalid: got (decls=%d, rejected=%d), want (0, 3)", len(decls), len(rejected))
		}
		if got := rejected[2]; got != "... and 8 more tools omitted" {
			t.Errorf("allInvalid rejected[2] = %q, want %q", got, "... and 8 more tools omitted")
		}
	})
}

func TestMergeSessionSpecWithPolicy_CapsPageTools(t *testing.T) {
	client := SessionSpec{
		PageTools: make([]PageTool, 10_000),
	}
	merged, _ := MergeSessionSpecWithPolicy(SessionSpec{Mode: ModeAudio}, client, nil, nil, ClientOverridePolicy{})
	if len(merged.PageTools) != defaultMaxPageToolScan {
		t.Errorf("len(merged.PageTools) = %d, want %d", len(merged.PageTools), defaultMaxPageToolScan)
	}
}

func TestNewDynamicHandler_BoundsOversizedPageTools(t *testing.T) {
	t.Run("100k_empty_tools_closes_1007_before_dial", func(t *testing.T) {
		fc := &fakeConnector{session: newFakeLiveSession()}
		srv := httptest.NewServer(NewDynamicHandler(DynamicHandlerConfig{
			Connector:      fc,
			Defaults:       SessionSpec{Mode: ModeAudio, Model: DefaultModel, Location: DefaultLocation},
			AllowPageTools: true,
		}))
		defer srv.Close()

		conn, _, err := websocket.DefaultDialer.Dial("ws"+strings.TrimPrefix(srv.URL, "http"), nil)
		if err != nil {
			t.Fatalf("websocket.Dial() failed: %v", err)
		}
		defer func() { _ = conn.Close() }()

		payload := `{"tools":[` + strings.Repeat(`{},`, 99_999) + `{}]}`
		if err := conn.WriteMessage(websocket.TextMessage, []byte(payload)); err != nil {
			t.Fatalf("WriteMessage() failed: %v", err)
		}

		_ = conn.SetReadDeadline(time.Now().Add(2 * time.Second))
		_, _, closeErr := conn.ReadMessage()
		var ce *websocket.CloseError
		if !errors.As(closeErr, &ce) || ce.Code != websocket.CloseInvalidFramePayloadData {
			t.Errorf("NewDynamicHandler(100k empty tools) closeErr = %v, want CloseInvalidFramePayloadData (1007)", closeErr)
		}
		if fc.connectHits != 0 {
			t.Errorf("NewDynamicHandler(100k empty tools) Connector.Connect calls = %d, want 0", fc.connectHits)
		}
	})

	t.Run("excess_valid_tools_closes_1007_before_dial", func(t *testing.T) {
		fc := &fakeConnector{session: newFakeLiveSession()}
		srv := httptest.NewServer(NewDynamicHandler(DynamicHandlerConfig{
			Connector:      fc,
			Defaults:       SessionSpec{Mode: ModeAudio, Model: DefaultModel, Location: DefaultLocation},
			AllowPageTools: true,
		}))
		defer srv.Close()

		conn, _, err := websocket.DefaultDialer.Dial("ws"+strings.TrimPrefix(srv.URL, "http"), nil)
		if err != nil {
			t.Fatalf("websocket.Dial() failed: %v", err)
		}
		defer func() { _ = conn.Close() }()

		tools := make([]PageTool, defaultMaxPageToolScan+50)
		for i := range tools {
			tools[i] = PageTool{Name: fmt.Sprintf("tool_%d", i), Description: "Valid"}
		}
		if err := conn.WriteJSON(SessionSpec{PageTools: tools}); err != nil {
			t.Fatalf("WriteJSON() failed: %v", err)
		}

		_ = conn.SetReadDeadline(time.Now().Add(2 * time.Second))
		_, _, closeErr := conn.ReadMessage()
		var ce *websocket.CloseError
		if !errors.As(closeErr, &ce) || ce.Code != websocket.CloseInvalidFramePayloadData {
			t.Errorf("NewDynamicHandler(excess valid tools) closeErr = %v, want CloseInvalidFramePayloadData (1007)", closeErr)
		}
		if fc.connectHits != 0 {
			t.Errorf("NewDynamicHandler(excess valid tools) Connector.Connect calls = %d, want 0", fc.connectHits)
		}
	})

	t.Run("moderate_excess_tools_returns_bounded_tools_rejected", func(t *testing.T) {
		fake := newFakeLiveSession()
		fc := &fakeConnector{session: fake}
		srv := httptest.NewServer(NewDynamicHandler(DynamicHandlerConfig{
			Connector:      fc,
			Defaults:       SessionSpec{Mode: ModeAudio, Model: DefaultModel, Location: DefaultLocation},
			AllowPageTools: true,
			PageToolPolicy: PageToolPolicy{MaxTools: 4},
		}))
		defer srv.Close()

		conn, _, err := websocket.DefaultDialer.Dial("ws"+strings.TrimPrefix(srv.URL, "http"), nil)
		if err != nil {
			t.Fatalf("websocket.Dial() failed: %v", err)
		}
		defer func() { _ = conn.Close() }()

		// 16 invalid tools is within maxScan (4*4=16) but above MaxTools (4).
		tools := make([]PageTool, 16)
		for i := range tools {
			tools[i] = PageTool{Name: fmt.Sprintf("123_bad_tool_%d", i), Description: strings.Repeat("x", 64)}
		}
		payloadBytes, err := json.Marshal(SessionSpec{PageTools: tools})
		if err != nil {
			t.Fatalf("json.Marshal() failed: %v", err)
		}
		if err := conn.WriteMessage(websocket.TextMessage, payloadBytes); err != nil {
			t.Fatalf("WriteMessage() failed: %v", err)
		}

		_ = conn.SetReadDeadline(time.Now().Add(2 * time.Second))
		_, respBytes, err := conn.ReadMessage()
		if err != nil {
			t.Fatalf("ReadMessage() failed: %v", err)
		}
		if len(respBytes) >= len(payloadBytes) {
			t.Errorf("tools_rejected frame size = %d >= input payload size %d", len(respBytes), len(payloadBytes))
		}
		var frame struct {
			Type  string   `json:"type"`
			Tools []string `json:"tools"`
		}
		if err := json.Unmarshal(respBytes, &frame); err != nil {
			t.Fatalf("json.Unmarshal(respBytes) failed: %v", err)
		}
		if frame.Type != "tools_rejected" {
			t.Fatalf("frame.Type = %q, want %q", frame.Type, "tools_rejected")
		}
		if len(frame.Tools) != 5 {
			t.Errorf("len(frame.Tools) = %d, want 5 (MaxTools + 1 summary)", len(frame.Tools))
		}
	})

	t.Run("mid_session_context_update_bounds_oversized_tools", func(t *testing.T) {
		fake := newFakeLiveSession()
		fc := &fakeConnector{session: fake}
		srv := httptest.NewServer(NewDynamicHandler(DynamicHandlerConfig{
			Connector:      fc,
			Defaults:       SessionSpec{Mode: ModeAudio, Model: DefaultModel, Location: DefaultLocation},
			AllowPageTools: true,
		}))
		defer srv.Close()

		conn, _, err := websocket.DefaultDialer.Dial("ws"+strings.TrimPrefix(srv.URL, "http"), nil)
		if err != nil {
			t.Fatalf("websocket.Dial() failed: %v", err)
		}
		defer func() { _ = conn.Close() }()

		if err := conn.WriteJSON(map[string]any{}); err != nil {
			t.Fatalf("WriteJSON(setup) failed: %v", err)
		}
		_ = conn.SetReadDeadline(time.Now().Add(2 * time.Second))
		var info map[string]any
		if err := conn.ReadJSON(&info); err != nil || info["type"] != "session_info" {
			t.Fatalf("first frame = %+v (err=%v), want session_info", info, err)
		}

		payload := `{"type":"context_update","tools":[` + strings.Repeat(`{},`, 9_999) + `{}]}`
		if err := conn.WriteMessage(websocket.TextMessage, []byte(payload)); err != nil {
			t.Fatalf("WriteMessage(context_update) failed: %v", err)
		}

		_, respBytes, err := conn.ReadMessage()
		if err != nil {
			t.Fatalf("ReadMessage(tools_rejected) failed: %v", err)
		}
		if len(respBytes) >= len(payload) {
			t.Errorf("context_update tools_rejected size = %d >= input payload size %d", len(respBytes), len(payload))
		}
		var frame struct {
			Type  string   `json:"type"`
			Tools []string `json:"tools"`
		}
		if err := json.Unmarshal(respBytes, &frame); err != nil {
			t.Fatalf("json.Unmarshal(respBytes) failed: %v", err)
		}
		if frame.Type != "tools_rejected" {
			t.Fatalf("frame.Type = %q, want %q", frame.Type, "tools_rejected")
		}
		if want := DefaultMaxPageTools + 1; len(frame.Tools) != want {
			t.Errorf("len(frame.Tools) = %d, want %d", len(frame.Tools), want)
		}
	})
}

func TestSessionSetup_FixedAndDynamicHandlers(t *testing.T) {
	handlerModes := []string{"fixed", "dynamic"}

	for _, mode := range handlerModes {
		t.Run(mode+"/pre_connect_declarations_merged_registry_callbacks_and_teardown", func(t *testing.T) {
			fake := newFakeLiveSession()
			fc := &fakeConnector{session: fake}

			baseReg := NewFuncRegistry()
			baseReg.Register(&genai.FunctionDeclaration{Name: "handler_tool"}, func(_ context.Context, _ map[string]any) (map[string]any, error) {
				return map[string]any{"source": "handler"}, nil
			})
			baseReg.Register(&genai.FunctionDeclaration{Name: "override_tool"}, func(_ context.Context, _ map[string]any) (map[string]any, error) {
				return map[string]any{"source": "handler"}, nil
			})

			var (
				mu         sync.Mutex
				order      []string
				closeCh    = make(chan struct{})
				sessionBus = NewAlertBus(4)
			)
			record := func(step string) {
				mu.Lock()
				order = append(order, step)
				mu.Unlock()
			}

			setupFn := func(_ context.Context, _ *http.Request, _ SessionSpec) (SessionHooks, error) {
				perSessionReg := NewFuncRegistry()
				perSessionReg.Register(&genai.FunctionDeclaration{Name: "session_tool"}, func(_ context.Context, _ map[string]any) (map[string]any, error) {
					return map[string]any{"source": "session"}, nil
				})
				perSessionReg.Register(&genai.FunctionDeclaration{Name: "override_tool"}, func(_ context.Context, _ map[string]any) (map[string]any, error) {
					return map[string]any{"source": "session"}, nil
				})
				return SessionHooks{
					Registry:    perSessionReg,
					ToolTimeout: 5 * time.Second,
					AlertBus:    sessionBus,
					FormatAlert: func(a Alert) (string, any) {
						return "Alert: " + a.Title, map[string]any{"type": "session_alert", "id": a.ID}
					},
					OnBridge: func(*Bridge) {
						record("on_bridge")
					},
					OnSetupComplete: func(*Bridge) {
						record("hook_setup_complete")
					},
					Close: func() {
						record("close")
						close(closeCh)
					},
				}, nil
			}

			var h http.Handler
			if mode == "fixed" {
				h = NewFixedHandler(FixedHandlerConfig{
					Connector:    fc,
					Spec:         SessionSpec{Mode: ModeAudio, Model: DefaultModel, Location: DefaultLocation},
					Registry:     baseReg,
					SessionSetup: setupFn,
					Bridge: BridgeConfig{
						OnSetupComplete: func(*Bridge) {
							record("base_setup_complete")
						},
					},
				})
			} else {
				h = NewDynamicHandler(DynamicHandlerConfig{
					Connector:    fc,
					Defaults:     SessionSpec{Mode: ModeAudio, Model: DefaultModel, Location: DefaultLocation},
					Registry:     baseReg,
					SessionSetup: setupFn,
					Bridge: BridgeConfig{
						OnSetupComplete: func(*Bridge) {
							record("base_setup_complete")
						},
					},
				})
			}

			srv := httptest.NewServer(h)
			defer srv.Close()

			conn, _, err := websocket.DefaultDialer.Dial("ws"+strings.TrimPrefix(srv.URL, "http"), nil)
			if err != nil {
				t.Fatalf("websocket.Dial() failed: %v", err)
			}
			if mode == "dynamic" {
				if err := conn.WriteJSON(map[string]any{}); err != nil {
					t.Fatalf("WriteJSON(setup) failed: %v", err)
				}
			}

			_ = conn.SetReadDeadline(time.Now().Add(2 * time.Second))
			var info map[string]any
			if err := conn.ReadJSON(&info); err != nil || info["type"] != "session_info" {
				t.Fatalf("first frame = %+v (err=%v), want session_info", info, err)
			}

			// Verify merged server declarations were attached before Connector.Connect.
			fc.mu.Lock()
			gotCfg := fc.lastCfg
			fc.mu.Unlock()
			var declNames []string
			if gotCfg != nil {
				for _, tool := range gotCfg.Tools {
					for _, fd := range tool.FunctionDeclarations {
						declNames = append(declNames, fd.Name)
					}
				}
			}
			for _, want := range []string{"handler_tool", "override_tool", "session_tool"} {
				if !slices.Contains(declNames, want) {
					t.Errorf("Connect config declarations = %v, want %q present", declNames, want)
				}
			}

			// Trigger SetupComplete and publish an isolated alert.
			fake.recvCh <- &genai.LiveServerMessage{SetupComplete: &genai.LiveServerSetupComplete{}}
			sessionBus.Publish(Alert{ID: "sa-1", Title: "Isolated"})

			var alertFrame map[string]any
			if err := conn.ReadJSON(&alertFrame); err != nil || alertFrame["type"] != "session_alert" || alertFrame["id"] != "sa-1" {
				t.Fatalf("alert frame = %+v (err=%v), want session_alert id=sa-1", alertFrame, err)
			}

			// Execute handler_tool, session_tool, and override_tool.
			fake.recvCh <- &genai.LiveServerMessage{
				ToolCall: &genai.LiveServerToolCall{
					FunctionCalls: []*genai.FunctionCall{
						{ID: "c1", Name: "handler_tool"},
						{ID: "c2", Name: "session_tool"},
						{ID: "c3", Name: "override_tool"},
					},
				},
			}
			gotSources := make(map[string]any)
			for range 3 {
				var toolFrame map[string]any
				if err := conn.ReadJSON(&toolFrame); err != nil {
					t.Fatalf("ReadJSON(tool_call) failed: %v", err)
				}
				name, _ := toolFrame["name"].(string)
				res, _ := toolFrame["result"].(map[string]any)
				gotSources[name] = res["source"]
			}
			if gotSources["handler_tool"] != "handler" || gotSources["session_tool"] != "session" || gotSources["override_tool"] != "session" {
				t.Errorf("merged tool results = %+v, want handler/session/session", gotSources)
			}

			_ = conn.Close()

			select {
			case <-closeCh:
			case <-time.After(2 * time.Second):
				t.Fatal("timed out waiting for SessionHooks.Close after WS close")
			}

			mu.Lock()
			gotOrder := slices.Clone(order)
			mu.Unlock()
			wantOrder := []string{"on_bridge", "base_setup_complete", "hook_setup_complete", "close"}
			if diff := cmp.Diff(wantOrder, gotOrder); diff != "" {
				t.Errorf("callback order diff (-want +got):\n%s", diff)
			}
		})

		t.Run(mode+"/close_runs_on_build_connect_config_error", func(t *testing.T) {
			fc := &fakeConnector{session: newFakeLiveSession()}
			closeCh := make(chan struct{})
			setupFn := func(_ context.Context, _ *http.Request, _ SessionSpec) (SessionHooks, error) {
				return SessionHooks{Close: func() { close(closeCh) }}, nil
			}
			badSpec := SessionSpec{Mode: ModeAvatar, AvatarType: "custom", AvatarData: "invalid-avatar"}

			var h http.Handler
			if mode == "fixed" {
				h = NewFixedHandler(FixedHandlerConfig{Connector: fc, Spec: badSpec, SessionSetup: setupFn})
			} else {
				h = NewDynamicHandler(DynamicHandlerConfig{Connector: fc, Defaults: badSpec, SessionSetup: setupFn})
			}
			srv := httptest.NewServer(h)
			defer srv.Close()

			conn, _, err := websocket.DefaultDialer.Dial("ws"+strings.TrimPrefix(srv.URL, "http"), nil)
			if err != nil {
				t.Fatalf("websocket.Dial() failed: %v", err)
			}
			defer func() { _ = conn.Close() }()
			if mode == "dynamic" {
				_ = conn.WriteJSON(map[string]any{})
			}

			select {
			case <-closeCh:
			case <-time.After(2 * time.Second):
				t.Fatal("SessionHooks.Close did not run on BuildConnectConfig error")
			}
			if fc.connectHits != 0 {
				t.Errorf("Connector.Connect hits = %d, want 0", fc.connectHits)
			}
		})

		t.Run(mode+"/close_runs_on_connect_error", func(t *testing.T) {
			fc := &fakeConnector{connectErr: errors.New("upstream dial failed")}
			closeCh := make(chan struct{})
			setupFn := func(_ context.Context, _ *http.Request, _ SessionSpec) (SessionHooks, error) {
				return SessionHooks{Close: func() { close(closeCh) }}, nil
			}
			spec := SessionSpec{Mode: ModeAudio, Model: DefaultModel, Location: DefaultLocation}

			var h http.Handler
			if mode == "fixed" {
				h = NewFixedHandler(FixedHandlerConfig{Connector: fc, Spec: spec, SessionSetup: setupFn})
			} else {
				h = NewDynamicHandler(DynamicHandlerConfig{Connector: fc, Defaults: spec, SessionSetup: setupFn})
			}
			srv := httptest.NewServer(h)
			defer srv.Close()

			conn, _, err := websocket.DefaultDialer.Dial("ws"+strings.TrimPrefix(srv.URL, "http"), nil)
			if err != nil {
				t.Fatalf("websocket.Dial() failed: %v", err)
			}
			defer func() { _ = conn.Close() }()
			if mode == "dynamic" {
				_ = conn.WriteJSON(map[string]any{})
			}

			select {
			case <-closeCh:
			case <-time.After(2 * time.Second):
				t.Fatal("SessionHooks.Close did not run on Connector.Connect error")
			}
		})

		t.Run(mode+"/setup_error_closes_1007_without_calling_close", func(t *testing.T) {
			fc := &fakeConnector{session: newFakeLiveSession()}
			closeCalled := false
			setupFn := func(_ context.Context, _ *http.Request, _ SessionSpec) (SessionHooks, error) {
				return SessionHooks{Close: func() { closeCalled = true }}, errors.New("setup rejected")
			}
			spec := SessionSpec{Mode: ModeAudio, Model: DefaultModel, Location: DefaultLocation}

			var h http.Handler
			if mode == "fixed" {
				h = NewFixedHandler(FixedHandlerConfig{Connector: fc, Spec: spec, SessionSetup: setupFn})
			} else {
				h = NewDynamicHandler(DynamicHandlerConfig{Connector: fc, Defaults: spec, SessionSetup: setupFn})
			}
			srv := httptest.NewServer(h)
			defer srv.Close()

			conn, _, err := websocket.DefaultDialer.Dial("ws"+strings.TrimPrefix(srv.URL, "http"), nil)
			if err != nil {
				t.Fatalf("websocket.Dial() failed: %v", err)
			}
			defer func() { _ = conn.Close() }()
			if mode == "dynamic" {
				_ = conn.WriteJSON(map[string]any{})
			}

			_ = conn.SetReadDeadline(time.Now().Add(2 * time.Second))
			_, _, closeErr := conn.ReadMessage()
			var ce *websocket.CloseError
			if !errors.As(closeErr, &ce) || ce.Code != websocket.CloseInvalidFramePayloadData {
				t.Errorf("closeErr = %v, want CloseInvalidFramePayloadData (1007)", closeErr)
			}
			if closeCalled {
				t.Error("SessionHooks.Close was called despite SessionSetup returning an error")
			}
			if fc.connectHits != 0 {
				t.Errorf("Connector.Connect hits = %d, want 0", fc.connectHits)
			}
		})
	}
}

func TestSessionHooks_OnSessionEndChaining(t *testing.T) {
	for _, mode := range []string{"fixed", "dynamic"} {
		t.Run(mode, func(t *testing.T) {
			fake := newFakeLiveSession()
			fc := &fakeConnector{session: fake}

			reg := NewFuncRegistry()
			reg.Register(&genai.FunctionDeclaration{Name: "ping_tool"}, func(_ context.Context, _ map[string]any) (map[string]any, error) {
				return map[string]any{"pong": true}, nil
			})

			var (
				mu        sync.Mutex
				order     []string
				hookStats SessionStats
				doneCh    = make(chan struct{})
			)
			baseEnd := func(s SessionStats) {
				mu.Lock()
				order = append(order, "base_end")
				mu.Unlock()
			}
			setupFn := func(_ context.Context, _ *http.Request, _ SessionSpec) (SessionHooks, error) {
				return SessionHooks{
					OnSessionEnd: func(s SessionStats) {
						mu.Lock()
						order = append(order, "hook_end")
						hookStats = s
						mu.Unlock()
						close(doneCh)
					},
				}, nil
			}

			var h http.Handler
			if mode == "fixed" {
				h = NewFixedHandler(FixedHandlerConfig{
					Connector:    fc,
					Spec:         SessionSpec{Mode: ModeAudio, Model: DefaultModel, Location: DefaultLocation},
					Registry:     reg,
					SessionSetup: setupFn,
					Bridge:       BridgeConfig{EmitTurnComplete: true, OnSessionEnd: baseEnd},
				})
			} else {
				h = NewDynamicHandler(DynamicHandlerConfig{
					Connector:    fc,
					Defaults:     SessionSpec{Mode: ModeAudio, Model: DefaultModel, Location: DefaultLocation},
					Registry:     reg,
					SessionSetup: setupFn,
					Bridge:       BridgeConfig{EmitTurnComplete: true, OnSessionEnd: baseEnd},
				})
			}

			srv := httptest.NewServer(h)
			defer srv.Close()

			conn, _, err := websocket.DefaultDialer.Dial("ws"+strings.TrimPrefix(srv.URL, "http"), nil)
			if err != nil {
				t.Fatalf("websocket.Dial() failed: %v", err)
			}
			if mode == "dynamic" {
				if err := conn.WriteJSON(map[string]any{}); err != nil {
					t.Fatalf("WriteJSON(setup) failed: %v", err)
				}
			}

			_ = conn.SetReadDeadline(time.Now().Add(2 * time.Second))
			var info map[string]any
			if err := conn.ReadJSON(&info); err != nil || info["type"] != "session_info" {
				t.Fatalf("first frame = %+v (err=%v), want session_info", info, err)
			}

			fake.recvCh <- &genai.LiveServerMessage{
				ToolCall: &genai.LiveServerToolCall{
					FunctionCalls: []*genai.FunctionCall{{ID: "c1", Name: "ping_tool"}},
				},
			}
			fake.recvCh <- &genai.LiveServerMessage{
				ServerContent: &genai.LiveServerContent{TurnComplete: true},
			}

			var sawTool, sawTurn bool
			for !sawTool || !sawTurn {
				var msg map[string]any
				if err := conn.ReadJSON(&msg); err != nil {
					t.Fatalf("ReadJSON() failed: %v", err)
				}
				switch msg["type"] {
				case "tool_call":
					sawTool = true
				case "turn_complete":
					sawTurn = true
				}
			}

			_ = conn.Close()
			select {
			case <-doneCh:
			case <-time.After(2 * time.Second):
				t.Fatal("timed out waiting for chained OnSessionEnd callback")
			}

			mu.Lock()
			gotOrder := slices.Clone(order)
			gotStats := hookStats
			mu.Unlock()

			if diff := cmp.Diff([]string{"base_end", "hook_end"}, gotOrder); diff != "" {
				t.Errorf("OnSessionEnd order diff (-want +got):\n%s", diff)
			}
			if gotStats.Turns != 1 || gotStats.ToolCalls != 1 || gotStats.ToolCounts["ping_tool"] != 1 {
				t.Errorf("OnSessionEnd stats = %+v, want turns=1 toolCalls=1 ping_tool=1", gotStats)
			}
		})
	}
}

func TestDefaultModelFromEnv(t *testing.T) {
	t.Run("unset_returns_default_model", func(t *testing.T) {
		t.Setenv("GEMINI_LIVE_MODEL", "")
		if got := DefaultModelFromEnv(); got != DefaultModel {
			t.Errorf("DefaultModelFromEnv() = %q, want %q", got, DefaultModel)
		}
	})

	t.Run("whitespace_only_returns_default_model", func(t *testing.T) {
		t.Setenv("GEMINI_LIVE_MODEL", "   \t\n ")
		if got := DefaultModelFromEnv(); got != DefaultModel {
			t.Errorf("DefaultModelFromEnv() = %q, want %q", got, DefaultModel)
		}
	})

	t.Run("trimmed_env_value_overrides_default_model", func(t *testing.T) {
		t.Setenv("GEMINI_LIVE_MODEL", "  gemini-4-live \n")
		if got := DefaultModelFromEnv(); got != "gemini-4-live" {
			t.Errorf("DefaultModelFromEnv() = %q, want %q", got, "gemini-4-live")
		}
	})
}

func TestGeminiLiveModelEnvFallback(t *testing.T) {
	t.Run("merge_uses_env_when_base_model_empty", func(t *testing.T) {
		t.Setenv("GEMINI_LIVE_MODEL", "gemini-4-live")
		got, rejected := MergeSessionSpecWithPolicy(
			SessionSpec{Mode: ModeAudio},
			SessionSpec{},
			nil,
			nil,
			ClientOverridePolicy{},
		)
		if len(rejected) != 0 {
			t.Errorf("rejected = %v, want empty", rejected)
		}
		if got.Model != "gemini-4-live" {
			t.Errorf("MergeSessionSpecWithPolicy().Model = %q, want %q", got.Model, "gemini-4-live")
		}
	})

	t.Run("merge_falls_back_to_default_when_env_unset", func(t *testing.T) {
		t.Setenv("GEMINI_LIVE_MODEL", "")
		got, _ := MergeSessionSpecWithPolicy(
			SessionSpec{Mode: ModeAudio},
			SessionSpec{},
			nil,
			nil,
			ClientOverridePolicy{},
		)
		if got.Model != DefaultModel {
			t.Errorf("MergeSessionSpecWithPolicy().Model = %q, want %q", got.Model, DefaultModel)
		}
	})

	t.Run("merge_preserves_explicit_base_model_over_env", func(t *testing.T) {
		t.Setenv("GEMINI_LIVE_MODEL", "gemini-4-live")
		got, _ := MergeSessionSpecWithPolicy(
			SessionSpec{Mode: ModeAudio, Model: DefaultModel},
			SessionSpec{},
			nil,
			nil,
			ClientOverridePolicy{},
		)
		if got.Model != DefaultModel {
			t.Errorf("MergeSessionSpecWithPolicy(explicit Model).Model = %q, want %q", got.Model, DefaultModel)
		}
	})

	t.Run("merge_preserves_allowed_models_check", func(t *testing.T) {
		t.Setenv("GEMINI_LIVE_MODEL", "gemini-4-live")
		got, _ := MergeSessionSpecWithPolicy(
			SessionSpec{Mode: ModeAudio},
			SessionSpec{Model: "unapproved-model"},
			[]string{DefaultModel, "gemini-4-live"},
			nil,
			ClientOverridePolicy{},
		)
		if got.Model != "gemini-4-live" {
			t.Errorf("MergeSessionSpecWithPolicy(unapproved client model).Model = %q, want %q", got.Model, "gemini-4-live")
		}
	})

	t.Run("fixed_handler_uses_env_when_spec_model_empty", func(t *testing.T) {
		t.Setenv("GEMINI_LIVE_MODEL", "gemini-4-live")
		fake := newFakeLiveSession()
		fc := &fakeConnector{session: fake}
		srv := httptest.NewServer(NewFixedHandler(FixedHandlerConfig{
			Connector: fc,
			Spec:      SessionSpec{Mode: ModeAudio},
		}))
		defer srv.Close()

		conn, _, err := websocket.DefaultDialer.Dial("ws"+strings.TrimPrefix(srv.URL, "http"), nil)
		if err != nil {
			t.Fatalf("websocket.Dial() failed: %v", err)
		}
		defer func() { _ = conn.Close() }()

		_ = conn.SetReadDeadline(time.Now().Add(2 * time.Second))
		var info map[string]any
		if err := conn.ReadJSON(&info); err != nil || info["model"] != "gemini-4-live" {
			t.Fatalf("session_info = %+v (err=%v), want model=%q", info, err, "gemini-4-live")
		}
		close(fake.recvCh)

		fc.mu.Lock()
		gotModel := fc.lastModel
		fc.mu.Unlock()
		if gotModel != "gemini-4-live" {
			t.Errorf("NewFixedHandler dialed model = %q, want %q", gotModel, "gemini-4-live")
		}
	})

	t.Run("fixed_handler_preserves_explicit_spec_model_over_env", func(t *testing.T) {
		t.Setenv("GEMINI_LIVE_MODEL", "gemini-4-live")
		fake := newFakeLiveSession()
		fc := &fakeConnector{session: fake}
		srv := httptest.NewServer(NewFixedHandler(FixedHandlerConfig{
			Connector: fc,
			Spec:      SessionSpec{Mode: ModeAudio, Model: DefaultModel},
		}))
		defer srv.Close()

		conn, _, err := websocket.DefaultDialer.Dial("ws"+strings.TrimPrefix(srv.URL, "http"), nil)
		if err != nil {
			t.Fatalf("websocket.Dial() failed: %v", err)
		}
		defer func() { _ = conn.Close() }()

		_ = conn.SetReadDeadline(time.Now().Add(2 * time.Second))
		var info map[string]any
		if err := conn.ReadJSON(&info); err != nil || info["model"] != DefaultModel {
			t.Fatalf("session_info = %+v (err=%v), want model=%q", info, err, DefaultModel)
		}
		close(fake.recvCh)

		fc.mu.Lock()
		gotModel := fc.lastModel
		fc.mu.Unlock()
		if gotModel != DefaultModel {
			t.Errorf("NewFixedHandler(explicit Model) dialed model = %q, want %q", gotModel, DefaultModel)
		}
	})

	t.Run("dynamic_handler_uses_env_when_defaults_model_empty", func(t *testing.T) {
		t.Setenv("GEMINI_LIVE_MODEL", "gemini-4-live")
		fake := newFakeLiveSession()
		fc := &fakeConnector{session: fake}
		srv := httptest.NewServer(NewDynamicHandler(DynamicHandlerConfig{
			Connector: fc,
			Defaults:  SessionSpec{Mode: ModeAudio},
		}))
		defer srv.Close()

		conn, _, err := websocket.DefaultDialer.Dial("ws"+strings.TrimPrefix(srv.URL, "http"), nil)
		if err != nil {
			t.Fatalf("websocket.Dial() failed: %v", err)
		}
		defer func() { _ = conn.Close() }()

		if err := conn.WriteJSON(SessionSpec{}); err != nil {
			t.Fatalf("WriteJSON(setup) failed: %v", err)
		}
		_ = conn.SetReadDeadline(time.Now().Add(2 * time.Second))
		var info map[string]any
		if err := conn.ReadJSON(&info); err != nil || info["model"] != "gemini-4-live" {
			t.Fatalf("session_info = %+v (err=%v), want model=%q", info, err, "gemini-4-live")
		}
		close(fake.recvCh)

		fc.mu.Lock()
		gotModel := fc.lastModel
		fc.mu.Unlock()
		if gotModel != "gemini-4-live" {
			t.Errorf("NewDynamicHandler dialed model = %q, want %q", gotModel, "gemini-4-live")
		}
	})

	t.Run("dynamic_handler_preserves_explicit_defaults_model_over_env", func(t *testing.T) {
		t.Setenv("GEMINI_LIVE_MODEL", "gemini-4-live")
		fake := newFakeLiveSession()
		fc := &fakeConnector{session: fake}
		srv := httptest.NewServer(NewDynamicHandler(DynamicHandlerConfig{
			Connector: fc,
			Defaults:  SessionSpec{Mode: ModeAudio, Model: DefaultModel},
		}))
		defer srv.Close()

		conn, _, err := websocket.DefaultDialer.Dial("ws"+strings.TrimPrefix(srv.URL, "http"), nil)
		if err != nil {
			t.Fatalf("websocket.Dial() failed: %v", err)
		}
		defer func() { _ = conn.Close() }()

		if err := conn.WriteJSON(SessionSpec{}); err != nil {
			t.Fatalf("WriteJSON(setup) failed: %v", err)
		}
		_ = conn.SetReadDeadline(time.Now().Add(2 * time.Second))
		var info map[string]any
		if err := conn.ReadJSON(&info); err != nil || info["model"] != DefaultModel {
			t.Fatalf("session_info = %+v (err=%v), want model=%q", info, err, DefaultModel)
		}
		close(fake.recvCh)

		fc.mu.Lock()
		gotModel := fc.lastModel
		fc.mu.Unlock()
		if gotModel != DefaultModel {
			t.Errorf("NewDynamicHandler(explicit Model) dialed model = %q, want %q", gotModel, DefaultModel)
		}
	})
}

type countingBackendConnector struct {
	backend     genai.Backend
	session     Session
	connectErr  error
	mu          sync.Mutex
	connectHits int
}

func (c *countingBackendConnector) Backend() genai.Backend {
	return c.backend
}

func (c *countingBackendConnector) Connect(_ context.Context, _, _ string, _ *genai.LiveConnectConfig) (Session, error) {
	c.mu.Lock()
	c.connectHits++
	c.mu.Unlock()
	if c.connectErr != nil {
		return nil, c.connectErr
	}
	return c.session, nil
}

func TestBuildConnectConfig_AvatarOnGeminiAPIAndInvalidVAD(t *testing.T) {
	t.Run("rejects_avatar_mode_on_gemini_api_backend_pre_dial", func(t *testing.T) {
		_, err := BuildConnectConfig(SessionSpec{
			Mode:       ModeAvatar,
			AvatarData: "Kira",
			Backend:    genai.BackendGeminiAPI,
		})
		if err == nil {
			t.Fatal("BuildConnectConfig(ModeAvatar, BackendGeminiAPI) = nil error, want error")
		}
		if !strings.Contains(err.Error(), "Vertex AI") || !strings.Contains(err.Error(), "audio mode") {
			t.Errorf("error = %q, want actionable Vertex AI / audio mode guidance", err.Error())
		}
	})

	t.Run("allows_avatar_mode_on_vertex_ai_backend", func(t *testing.T) {
		cfg, err := BuildConnectConfig(SessionSpec{
			Mode:       ModeAvatar,
			AvatarData: "Kira",
			Backend:    genai.BackendVertexAI,
		})
		if err != nil {
			t.Fatalf("BuildConnectConfig(ModeAvatar, BackendVertexAI) unexpected error: %v", err)
		}
		if cfg.AvatarConfig == nil || cfg.AvatarConfig.AvatarName != "Kira" {
			t.Errorf("AvatarConfig = %+v, want AvatarName=Kira", cfg.AvatarConfig)
		}
	})

	t.Run("handlers_reject_avatar_on_gemini_api_with_1007_pre_dial", func(t *testing.T) {
		for _, mode := range []string{"fixed", "dynamic"} {
			t.Run(mode, func(t *testing.T) {
				connSpy := &countingBackendConnector{
					backend: genai.BackendGeminiAPI,
					session: newFakeLiveSession(),
				}
				var h http.Handler
				if mode == "fixed" {
					h = NewFixedHandler(FixedHandlerConfig{
						Connector: connSpy,
						Spec:      SessionSpec{Mode: ModeAvatar, AvatarData: "Kira"},
					})
				} else {
					h = NewDynamicHandler(DynamicHandlerConfig{
						Connector: connSpy,
						Defaults:  SessionSpec{Mode: ModeAvatar, AvatarData: "Kira"},
					})
				}
				srv := httptest.NewServer(h)
				defer srv.Close()

				ws, _, err := websocket.DefaultDialer.Dial("ws"+strings.TrimPrefix(srv.URL, "http"), nil)
				if err != nil {
					t.Fatalf("websocket.Dial() failed: %v", err)
				}
				defer func() { _ = ws.Close() }()
				if mode == "dynamic" {
					_ = ws.WriteJSON(map[string]any{})
				}

				_ = ws.SetReadDeadline(time.Now().Add(2 * time.Second))
				_, _, closeErr := ws.ReadMessage()
				var ce *websocket.CloseError
				if !errors.As(closeErr, &ce) || ce.Code != websocket.CloseInvalidFramePayloadData || !strings.Contains(ce.Text, "Vertex AI") {
					t.Errorf("closeErr = %v, want 1007 mentioning Vertex AI", closeErr)
				}
				connSpy.mu.Lock()
				hits := connSpy.connectHits
				connSpy.mu.Unlock()
				if hits != 0 {
					t.Errorf("Connector.Connect hits = %d, want 0", hits)
				}
			})
		}
	})

	t.Run("invalid_vad_sensitivity_omits_empty_structs", func(t *testing.T) {
		cfg, err := BuildConnectConfig(SessionSpec{
			Mode:                     ModeAudio,
			StartOfSpeechSensitivity: "BOGUS_HIGH",
			EndOfSpeechSensitivity:   "   ",
		})
		if err != nil {
			t.Fatalf("BuildConnectConfig() unexpected error: %v", err)
		}
		if cfg.RealtimeInputConfig != nil {
			t.Errorf("RealtimeInputConfig = %+v, want nil when all VAD fields are invalid", cfg.RealtimeInputConfig)
		}

		// Invalid sensitivity alongside a valid ActivityHandling must omit
		// AutomaticActivityDetection instead of emitting an empty struct.
		cfgWithHandling, err := BuildConnectConfig(SessionSpec{
			Mode:                     ModeAudio,
			StartOfSpeechSensitivity: "NOT_A_SENSITIVITY",
			ActivityHandling:         " no_interruption ",
		})
		if err != nil {
			t.Fatalf("BuildConnectConfig(valid ActivityHandling) unexpected error: %v", err)
		}
		if cfgWithHandling.RealtimeInputConfig == nil {
			t.Fatal("RealtimeInputConfig = nil, want non-nil ActivityHandling")
		}
		if cfgWithHandling.RealtimeInputConfig.AutomaticActivityDetection != nil {
			t.Errorf("AutomaticActivityDetection = %+v, want nil", cfgWithHandling.RealtimeInputConfig.AutomaticActivityDetection)
		}
		if cfgWithHandling.RealtimeInputConfig.ActivityHandling != genai.ActivityHandlingNoInterruption {
			t.Errorf("ActivityHandling = %q, want %q", cfgWithHandling.RealtimeInputConfig.ActivityHandling, genai.ActivityHandlingNoInterruption)
		}
	})

	t.Run("valid_vad_sensitivity_normalizes_whitespace_and_case", func(t *testing.T) {
		cfg, err := BuildConnectConfig(SessionSpec{
			Mode:                     ModeAudio,
			StartOfSpeechSensitivity: " start_sensitivity_high ",
			EndOfSpeechSensitivity:   "end_sensitivity_low",
		})
		if err != nil {
			t.Fatalf("BuildConnectConfig() unexpected error: %v", err)
		}
		if cfg.RealtimeInputConfig == nil || cfg.RealtimeInputConfig.AutomaticActivityDetection == nil {
			t.Fatalf("RealtimeInputConfig.AutomaticActivityDetection = nil, want populated VAD")
		}
		det := cfg.RealtimeInputConfig.AutomaticActivityDetection
		if det.StartOfSpeechSensitivity != genai.StartSensitivityHigh || det.EndOfSpeechSensitivity != genai.EndSensitivityLow {
			t.Errorf("AutomaticActivityDetection = %+v, want HIGH/LOW", det)
		}
	})
}

func TestNewDynamicHandler_DisallowedOverrideFeedback(t *testing.T) {
	t.Run("surfaces_rejectedOverrides_on_session_info", func(t *testing.T) {
		fake := newFakeLiveSession()
		fc := &fakeConnector{session: fake}
		srv := httptest.NewServer(NewDynamicHandler(DynamicHandlerConfig{
			Connector: fc,
			Defaults: SessionSpec{
				Mode:              ModeAudio,
				SystemInstruction: "Locked persona.",
			},
		}))
		defer srv.Close()

		conn, _, err := websocket.DefaultDialer.Dial("ws"+strings.TrimPrefix(srv.URL, "http"), nil)
		if err != nil {
			t.Fatalf("websocket.Dial() failed: %v", err)
		}
		defer func() { _ = conn.Close() }()

		_ = conn.WriteJSON(map[string]any{
			"voiceName":         "Puck",
			"systemInstruction": "Untrusted override",
		})
		_ = conn.SetReadDeadline(time.Now().Add(2 * time.Second))
		var info map[string]any
		if err := conn.ReadJSON(&info); err != nil {
			t.Fatalf("ReadJSON(session_info) failed: %v", err)
		}
		if info["type"] != "session_info" {
			t.Fatalf("first frame type = %v, want session_info", info["type"])
		}
		rawRejected, ok := info["rejectedOverrides"].([]any)
		if !ok || len(rawRejected) != 2 {
			t.Fatalf("session_info.rejectedOverrides = %#v, want 2 entries", info["rejectedOverrides"])
		}
		var fields []string
		for _, item := range rawRejected {
			if s, ok := item.(string); ok {
				fields = append(fields, s)
			}
		}
		if !slices.Contains(fields, "voiceName") || !slices.Contains(fields, "systemInstruction") {
			t.Errorf("rejectedOverrides = %v, want voiceName and systemInstruction", fields)
		}
		close(fake.recvCh)
	})

	t.Run("emits_overrides_rejected_when_session_info_disabled", func(t *testing.T) {
		fake := newFakeLiveSession()
		fc := &fakeConnector{session: fake}
		srv := httptest.NewServer(NewDynamicHandler(DynamicHandlerConfig{
			Connector:          fc,
			Defaults:           SessionSpec{Mode: ModeAudio},
			DisableSessionInfo: true,
		}))
		defer srv.Close()

		conn, _, err := websocket.DefaultDialer.Dial("ws"+strings.TrimPrefix(srv.URL, "http"), nil)
		if err != nil {
			t.Fatalf("websocket.Dial() failed: %v", err)
		}
		defer func() { _ = conn.Close() }()

		_ = conn.WriteJSON(map[string]any{"voiceName": "Puck"})
		_ = conn.SetReadDeadline(time.Now().Add(2 * time.Second))
		var frame struct {
			Type   string   `json:"type"`
			Fields []string `json:"fields"`
		}
		if err := conn.ReadJSON(&frame); err != nil {
			t.Fatalf("ReadJSON(overrides_rejected) failed: %v", err)
		}
		if frame.Type != "overrides_rejected" || !slices.Equal(frame.Fields, []string{"voiceName"}) {
			t.Errorf("frame = %+v, want type=overrides_rejected fields=[voiceName]", frame)
		}
		close(fake.recvCh)
	})

	t.Run("strict_reject_includes_field_names_in_1007_reason", func(t *testing.T) {
		fc := &fakeConnector{session: newFakeLiveSession()}
		srv := httptest.NewServer(NewDynamicHandler(DynamicHandlerConfig{
			Connector: fc,
			Defaults:  SessionSpec{Mode: ModeAudio},
			ClientOverridePolicy: ClientOverridePolicy{
				RejectDisallowed: true,
			},
		}))
		defer srv.Close()

		conn, _, err := websocket.DefaultDialer.Dial("ws"+strings.TrimPrefix(srv.URL, "http"), nil)
		if err != nil {
			t.Fatalf("websocket.Dial() failed: %v", err)
		}
		defer func() { _ = conn.Close() }()

		_ = conn.WriteJSON(map[string]any{
			"voiceName":         "Puck",
			"systemInstruction": "CANARY_SECRET_PROMPT",
		})
		_ = conn.SetReadDeadline(time.Now().Add(2 * time.Second))
		_, _, closeErr := conn.ReadMessage()
		var ce *websocket.CloseError
		if !errors.As(closeErr, &ce) || ce.Code != websocket.CloseInvalidFramePayloadData {
			t.Fatalf("closeErr = %v, want 1007", closeErr)
		}
		if !strings.Contains(ce.Text, "voiceName") || !strings.Contains(ce.Text, "systemInstruction") {
			t.Errorf("close reason = %q, want disallowed field names", ce.Text)
		}
		if strings.Contains(ce.Text, "CANARY_SECRET_PROMPT") {
			t.Errorf("close reason must never include client prompt text: %q", ce.Text)
		}
	})
}

type fakeTimeoutError struct{}

func (fakeTimeoutError) Error() string   { return "i/o timeout" }
func (fakeTimeoutError) Timeout() bool   { return true }
func (fakeTimeoutError) Temporary() bool { return true }

func TestClassifyConnectError(t *testing.T) {
	tests := []struct {
		name         string
		err          error
		wantCode     int
		wantContains string
		wantAbsent   string
	}{
		{
			name:         "wrapped_websocket_close_1007",
			err:          fmt.Errorf("dial: %w", &websocket.CloseError{Code: websocket.CloseInvalidFramePayloadData, Text: "invalid voice"}),
			wantCode:     websocket.CloseInvalidFramePayloadData,
			wantContains: "invalid voice",
		},
		{
			name:         "wrapped_websocket_close_1008",
			err:          fmt.Errorf("dial: %w", &websocket.CloseError{Code: websocket.ClosePolicyViolation, Text: "model restricted"}),
			wantCode:     websocket.ClosePolicyViolation,
			wantContains: "model restricted",
		},
		{
			name:         "string_close_1008",
			err:          errors.New("connecting to Live model: websocket: close 1008 (policy violation): API key expired"),
			wantCode:     websocket.ClosePolicyViolation,
			wantContains: "API key expired",
		},
		{
			name:         "genai_api_error_400",
			err:          fmt.Errorf("live connect: %w", genai.APIError{Code: http.StatusBadRequest, Message: "unsupported modality"}),
			wantCode:     websocket.CloseInvalidFramePayloadData,
			wantContains: "unsupported modality",
		},
		{
			name:         "genai_api_error_401",
			err:          genai.APIError{Code: http.StatusUnauthorized, Message: "bad key"},
			wantCode:     websocket.ClosePolicyViolation,
			wantContains: "authentication",
		},
		{
			name:         "genai_api_error_403",
			err:          genai.APIError{Code: http.StatusForbidden, Message: "forbidden"},
			wantCode:     websocket.ClosePolicyViolation,
			wantContains: "permission",
		},
		{
			name:         "genai_api_error_404",
			err:          genai.APIError{Code: http.StatusNotFound, Message: "models/foo is not found"},
			wantCode:     websocket.CloseInvalidFramePayloadData,
			wantContains: "not found",
		},
		{
			name:         "genai_api_error_429",
			err:          genai.APIError{Code: http.StatusTooManyRequests, Message: "quota"},
			wantCode:     websocket.CloseTryAgainLater,
			wantContains: "quota",
		},
		{
			name:         "genai_api_error_503",
			err:          genai.APIError{Code: http.StatusServiceUnavailable, Message: "unavailable"},
			wantCode:     websocket.CloseTryAgainLater,
			wantContains: "temporarily unavailable",
		},
		{
			name:         "context_deadline_exceeded",
			err:          fmt.Errorf("connecting: %w", context.DeadlineExceeded),
			wantCode:     websocket.CloseTryAgainLater,
			wantContains: "timed out",
		},
		{
			name:         "net_timeout",
			err:          fmt.Errorf("dial tcp: %w", fakeTimeoutError{}),
			wantCode:     websocket.CloseTryAgainLater,
			wantContains: "timed out",
		},
		{
			name:         "missing_default_credentials",
			err:          errors.New("google: could not find default credentials"),
			wantCode:     websocket.ClosePolicyViolation,
			wantContains: "authentication",
		},
		{
			name:         "redacts_api_key_query_param",
			err:          errors.New("websocket: close 1008 (policy violation): rejected https://generativelanguage.googleapis.com/ws?key=AIzaSuperSecretKey"),
			wantCode:     websocket.ClosePolicyViolation,
			wantContains: "rejected",
			wantAbsent:   "AIzaSuperSecretKey",
		},
		{
			name:         "unknown_error_falls_back_to_1011",
			err:          errors.New("unexpected transport EOF"),
			wantCode:     websocket.CloseInternalServerErr,
			wantContains: "Failed to connect",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			code, reason := classifyConnectError(tc.err)
			if code != tc.wantCode {
				t.Errorf("classifyConnectError(%v) code = %d, want %d (reason=%q)", tc.err, code, tc.wantCode, reason)
			}
			if tc.wantContains != "" && !strings.Contains(strings.ToLower(reason), strings.ToLower(tc.wantContains)) {
				t.Errorf("classifyConnectError(%v) reason = %q, want substring %q", tc.err, reason, tc.wantContains)
			}
			if tc.wantAbsent != "" && strings.Contains(reason, tc.wantAbsent) {
				t.Errorf("classifyConnectError(%v) reason leaked secret %q: %q", tc.err, tc.wantAbsent, reason)
			}
		})
	}
}

func TestNewFixedHandler_IgnoresEmptySetupFrame(t *testing.T) {
	fake := newFakeLiveSession()
	fc := &fakeConnector{session: fake}
	customCalled := false
	srv := httptest.NewServer(NewFixedHandler(FixedHandlerConfig{
		Connector: fc,
		Spec:      SessionSpec{Mode: ModeAudio, Model: DefaultModel, Location: DefaultLocation},
		Bridge: BridgeConfig{
			OnCustomClientMessage: func(_ *Bridge, _ ClientMessage) bool {
				customCalled = true
				return true
			},
		},
	}))
	defer srv.Close()

	conn, _, err := websocket.DefaultDialer.Dial("ws"+strings.TrimPrefix(srv.URL, "http"), nil)
	if err != nil {
		t.Fatalf("websocket.Dial() failed: %v", err)
	}
	defer func() { _ = conn.Close() }()

	// Simulate LiveSession.connect() default "{}" setup frame against NewFixedHandler.
	if err := conn.WriteMessage(websocket.TextMessage, []byte("{}")); err != nil {
		t.Fatalf("WriteMessage({}) failed: %v", err)
	}
	_ = conn.SetReadDeadline(time.Now().Add(2 * time.Second))
	var info map[string]any
	if err := conn.ReadJSON(&info); err != nil || info["type"] != "session_info" {
		t.Fatalf("session_info = %+v (err=%v), want session_info", info, err)
	}
	if err := conn.WriteJSON(ClientMessage{Type: "ping"}); err != nil {
		t.Fatalf("WriteJSON(ping) failed: %v", err)
	}
	var pong map[string]string
	if err := conn.ReadJSON(&pong); err != nil || pong["type"] != "pong" {
		t.Fatalf("pong = %+v (err=%v), want pong", pong, err)
	}
	if customCalled {
		t.Errorf("OnCustomClientMessage was invoked for empty {} setup frame")
	}
	close(fake.recvCh)
}

type fakeBackendConnector struct {
	fakeConnector
	backend genai.Backend
}

func (c *fakeBackendConnector) Backend() genai.Backend { return c.backend }

func TestDefaultModelForBackend_AndFromEnv(t *testing.T) {
	t.Setenv("GEMINI_LIVE_MODEL", "")

	if got := DefaultModelForBackend(genai.BackendGeminiAPI); got != ModelGeminiLive1 {
		t.Errorf("DefaultModelForBackend(BackendGeminiAPI) = %q, want %q", got, ModelGeminiLive1)
	}
	if got := DefaultModelForBackend(genai.BackendVertexAI); got != ModelGemini38Live {
		t.Errorf("DefaultModelForBackend(BackendVertexAI) = %q, want %q", got, ModelGemini38Live)
	}
	if got := DefaultModelForBackend(genai.BackendUnspecified); got != DefaultModel {
		t.Errorf("DefaultModelForBackend(BackendUnspecified) = %q, want %q", got, DefaultModel)
	}
	if got := DefaultModelFromEnvForBackend(genai.BackendGeminiAPI); got != ModelGeminiLive1 {
		t.Errorf("DefaultModelFromEnvForBackend(BackendGeminiAPI) = %q, want %q", got, ModelGeminiLive1)
	}
	if got := DefaultModelFromEnvForBackend(genai.BackendVertexAI); got != ModelGemini38Live {
		t.Errorf("DefaultModelFromEnvForBackend(BackendVertexAI) = %q, want %q", got, ModelGemini38Live)
	}

	t.Setenv("GEMINI_LIVE_MODEL", "  gemini-4-live  ")
	if got := DefaultModelFromEnvForBackend(genai.BackendGeminiAPI); got != ModelGemini4Live {
		t.Errorf("DefaultModelFromEnvForBackend(BackendGeminiAPI, env) = %q, want %q", got, ModelGemini4Live)
	}
	if got := DefaultModelFromEnvForBackend(genai.BackendVertexAI); got != ModelGemini4Live {
		t.Errorf("DefaultModelFromEnvForBackend(BackendVertexAI, env) = %q, want %q", got, ModelGemini4Live)
	}
}

func TestHandlers_BackendAwareDefaultModel(t *testing.T) {
	t.Setenv("GEMINI_LIVE_MODEL", "")

	t.Run("fixed_handler_gemini_api_defaults_to_gemini_live_1", func(t *testing.T) {
		fake := newFakeLiveSession()
		fc := &fakeBackendConnector{fakeConnector: fakeConnector{session: fake}, backend: genai.BackendGeminiAPI}
		srv := httptest.NewServer(NewFixedHandler(FixedHandlerConfig{
			Connector: fc,
			Spec:      SessionSpec{Mode: ModeAudio},
		}))
		defer srv.Close()

		conn, _, err := websocket.DefaultDialer.Dial("ws"+strings.TrimPrefix(srv.URL, "http"), nil)
		if err != nil {
			t.Fatalf("websocket.Dial() failed: %v", err)
		}
		defer func() { _ = conn.Close() }()

		_ = conn.SetReadDeadline(time.Now().Add(2 * time.Second))
		var info map[string]any
		if err := conn.ReadJSON(&info); err != nil {
			t.Fatalf("ReadJSON(session_info) failed: %v", err)
		}
		if info["model"] != ModelGeminiLive1 {
			t.Errorf("session_info.model = %v, want %q", info["model"], ModelGeminiLive1)
		}
		close(fake.recvCh)
	})

	t.Run("fixed_handler_vertex_defaults_to_gemini_3_8_live", func(t *testing.T) {
		fake := newFakeLiveSession()
		fc := &fakeBackendConnector{fakeConnector: fakeConnector{session: fake}, backend: genai.BackendVertexAI}
		srv := httptest.NewServer(NewFixedHandler(FixedHandlerConfig{
			Connector: fc,
			Spec:      SessionSpec{Mode: ModeAudio},
		}))
		defer srv.Close()

		conn, _, err := websocket.DefaultDialer.Dial("ws"+strings.TrimPrefix(srv.URL, "http"), nil)
		if err != nil {
			t.Fatalf("websocket.Dial() failed: %v", err)
		}
		defer func() { _ = conn.Close() }()

		_ = conn.SetReadDeadline(time.Now().Add(2 * time.Second))
		var info map[string]any
		if err := conn.ReadJSON(&info); err != nil {
			t.Fatalf("ReadJSON(session_info) failed: %v", err)
		}
		if info["model"] != ModelGemini38Live {
			t.Errorf("session_info.model = %v, want %q", info["model"], ModelGemini38Live)
		}
		close(fake.recvCh)
	})

	t.Run("dynamic_handler_gemini_api_defaults_to_gemini_live_1", func(t *testing.T) {
		fake := newFakeLiveSession()
		fc := &fakeBackendConnector{fakeConnector: fakeConnector{session: fake}, backend: genai.BackendGeminiAPI}
		srv := httptest.NewServer(NewDynamicHandler(DynamicHandlerConfig{
			Connector: fc,
			Defaults:  SessionSpec{Mode: ModeAudio},
		}))
		defer srv.Close()

		conn, _, err := websocket.DefaultDialer.Dial("ws"+strings.TrimPrefix(srv.URL, "http"), nil)
		if err != nil {
			t.Fatalf("websocket.Dial() failed: %v", err)
		}
		defer func() { _ = conn.Close() }()

		if err := conn.WriteJSON(map[string]any{}); err != nil {
			t.Fatalf("WriteJSON({}) failed: %v", err)
		}
		_ = conn.SetReadDeadline(time.Now().Add(2 * time.Second))
		var info map[string]any
		if err := conn.ReadJSON(&info); err != nil {
			t.Fatalf("ReadJSON(session_info) failed: %v", err)
		}
		if info["model"] != ModelGeminiLive1 {
			t.Errorf("session_info.model = %v, want %q", info["model"], ModelGeminiLive1)
		}
		close(fake.recvCh)
	})
}

func TestSupportsProactiveAudio_Models(t *testing.T) {
	tests := []struct {
		model    string
		fallback string
		want     bool
	}{
		{model: ModelGemini38Live, want: true},
		{model: "gemini-3.8-live-extended-thinking", want: true},
		{model: "gemini-2.5-flash-lite", want: true},
		{model: ModelGemini4Live, want: true},
		{model: "models/gemini-4-live", want: true},
		{model: ModelGeminiLive1, want: true},
		{model: "models/gemini-live-1", want: true},
		{model: "", fallback: ModelGeminiLive1, want: true},
		{model: ModelGeminiLiveDuplex1, want: false},
		{model: "models/gemini-live-duplex-1", want: false},
		{model: "gemini-3.5-flash-live-preview", want: false},
		{model: "gemini-2.5-flash-native-audio-preview-12-2025", want: false},
	}

	for _, tc := range tests {
		if got := SupportsProactiveAudio(tc.model, tc.fallback); got != tc.want {
			t.Errorf("SupportsProactiveAudio(%q, %q) = %v, want %v", tc.model, tc.fallback, got, tc.want)
		}
	}
}

func TestBuildConnectConfig_DuplexModelRejectedPreDial(t *testing.T) {
	for _, model := range []string{ModelGeminiLiveDuplex1, "models/gemini-live-duplex-1", "  GEMINI-LIVE-DUPLEX-1  "} {
		_, err := BuildConnectConfig(SessionSpec{
			Mode:  ModeAudio,
			Model: model,
		})
		if err == nil || !strings.Contains(err.Error(), "livebridge/interactions.NewWebRTCHandler") {
			t.Errorf("BuildConnectConfig(model=%q) err = %v, want error mentioning livebridge/interactions.NewWebRTCHandler", model, err)
		}
	}
}

func TestBuildConnectConfig_SessionResumption_GeminiAPITransparentGuard(t *testing.T) {
	tests := []struct {
		name string
		spec SessionSpec
		want *genai.SessionResumptionConfig
	}{
		{
			name: "gemini_api_drops_transparent_and_keeps_resumption_enabled",
			spec: SessionSpec{
				Backend:               genai.BackendGeminiAPI,
				Model:                 ModelGeminiLive1,
				ResumptionTransparent: Bool(true),
			},
			want: &genai.SessionResumptionConfig{Transparent: false},
		},
		{
			name: "gemini_api_drops_transparent_and_preserves_handle",
			spec: SessionSpec{
				Backend:               genai.BackendGeminiAPI,
				Model:                 ModelGemini4Live,
				SessionResumption:     Bool(true),
				ResumptionHandle:      "tok-789",
				ResumptionTransparent: Bool(true),
			},
			want: &genai.SessionResumptionConfig{Handle: "tok-789", Transparent: false},
		},
		{
			name: "gemini_api_explicit_disabled_remains_nil",
			spec: SessionSpec{
				Backend:               genai.BackendGeminiAPI,
				SessionResumption:     Bool(false),
				ResumptionTransparent: Bool(true),
			},
			want: nil,
		},
		{
			name: "vertex_ai_preserves_transparent",
			spec: SessionSpec{
				Backend:               genai.BackendVertexAI,
				Model:                 ModelGemini38Live,
				SessionResumption:     Bool(true),
				ResumptionTransparent: Bool(true),
			},
			want: &genai.SessionResumptionConfig{Transparent: true},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			cfg, err := BuildConnectConfig(tc.spec)
			if err != nil {
				t.Fatalf("BuildConnectConfig(%+v) unexpected error: %v", tc.spec, err)
			}
			if diff := cmp.Diff(tc.want, cfg.SessionResumption); diff != "" {
				t.Errorf("BuildConnectConfig(%+v).SessionResumption diff (-want +got):\n%s", tc.spec, diff)
			}
		})
	}
}

func TestSupportsThinkingLevel_Models(t *testing.T) {
	tests := []struct {
		model    string
		fallback string
		want     bool
	}{
		{model: ModelGeminiLive1, want: true},
		{model: "models/gemini-live-1", want: true},
		{model: ModelGemini4Live, want: true},
		{model: "models/gemini-4-live", want: true},
		{model: "gemini-3.1-flash-live-preview", want: true},
		{model: "gemini-3.8-live-extended-thinking", want: true},
		{model: "", fallback: ModelGeminiLive1, want: true},
		{model: ModelGemini38Live, want: false},
		{model: "models/gemini-3.8-live", want: false},
		{model: "", fallback: ModelGemini38Live, want: false},
		{model: ModelGeminiLiveDuplex1, want: false},
		{model: "models/gemini-live-duplex-1", want: false},
		{model: "gemini-4-live-translate", want: false},
		{model: "gemini-3.5-flash-live-preview", want: false},
		{model: "gemini-2.5-flash-native-audio-preview-12-2025", want: false},
	}

	for _, tc := range tests {
		if got := SupportsThinkingLevel(tc.model, tc.fallback); got != tc.want {
			t.Errorf("SupportsThinkingLevel(%q, %q) = %v, want %v", tc.model, tc.fallback, got, tc.want)
		}
	}
}

func TestBuildConnectConfig_ThinkingLevelModelGuardrail(t *testing.T) {
	tests := []struct {
		name    string
		spec    SessionSpec
		want    *genai.ThinkingConfig
		wantErr string
	}{
		{
			name: "drops_level_only_on_gemini_3_8_live_returning_nil",
			spec: SessionSpec{
				Model:         ModelGemini38Live,
				ThinkingLevel: "LOW",
			},
			want: nil,
		},
		{
			name: "drops_level_on_gemini_3_8_live_while_preserving_include_thoughts",
			spec: SessionSpec{
				Model:           ModelGemini38Live,
				ThinkingLevel:   "LOW",
				IncludeThoughts: Bool(true),
			},
			want: &genai.ThinkingConfig{IncludeThoughts: true},
		},
		{
			name: "drops_level_when_vertex_backend_defaults_to_gemini_3_8_live",
			spec: SessionSpec{
				Backend:       genai.BackendVertexAI,
				ThinkingLevel: "MEDIUM",
			},
			want: nil,
		},
		{
			name: "preserves_level_on_gemini_live_1",
			spec: SessionSpec{
				Model:           ModelGeminiLive1,
				ThinkingLevel:   "LOW",
				IncludeThoughts: Bool(true),
			},
			want: &genai.ThinkingConfig{
				ThinkingLevel:   genai.ThinkingLevelLow,
				IncludeThoughts: true,
			},
		},
		{
			name: "preserves_level_when_gemini_api_backend_defaults_to_gemini_live_1",
			spec: SessionSpec{
				Backend:       genai.BackendGeminiAPI,
				ThinkingLevel: "HIGH",
			},
			want: &genai.ThinkingConfig{ThinkingLevel: genai.ThinkingLevelHigh},
		},
		{
			name: "preserves_level_on_extended_thinking_variant",
			spec: SessionSpec{
				Model:         "gemini-3.8-live-extended-thinking",
				ThinkingLevel: "LOW",
			},
			want: &genai.ThinkingConfig{ThinkingLevel: genai.ThinkingLevelLow},
		},
		{
			name: "still_rejects_invalid_level_on_unsupported_model",
			spec: SessionSpec{
				Model:         ModelGemini38Live,
				ThinkingLevel: "ULTRA",
			},
			wantErr: "invalid thinkingLevel",
		},
		{
			name: "still_rejects_mutually_exclusive_budget_and_level_on_unsupported_model",
			spec: SessionSpec{
				Model:          ModelGemini38Live,
				ThinkingBudget: Int32(512),
				ThinkingLevel:  "LOW",
			},
			wantErr: "mutually exclusive",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			cfg, err := BuildConnectConfig(tc.spec)
			if tc.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
					t.Fatalf("BuildConnectConfig(%+v) err = %v, want error containing %q", tc.spec, err, tc.wantErr)
				}
				return
			}
			if err != nil {
				t.Fatalf("BuildConnectConfig(%+v) unexpected error: %v", tc.spec, err)
			}
			if diff := cmp.Diff(tc.want, cfg.ThinkingConfig); diff != "" {
				t.Errorf("BuildConnectConfig(%+v).ThinkingConfig diff (-want +got):\n%s", tc.spec, diff)
			}
		})
	}
}

func TestParseFunctionMetadata_TruncatesOversizedLogValues(t *testing.T) {
	prev := slog.Default()
	buf := &syncBuffer{}
	slog.SetDefault(slog.New(slog.NewTextHandler(buf, nil)))
	defer slog.SetDefault(prev)

	huge := strings.Repeat("X", 500) + "CANARY_TAIL_MUST_NOT_APPEAR"
	if got := parseFunctionBehavior(huge); got != "" {
		t.Fatalf("parseFunctionBehavior(huge) = %q, want empty", got)
	}
	if got := parseFunctionResponseScheduling(huge); got != "" {
		t.Fatalf("parseFunctionResponseScheduling(huge) = %q, want empty", got)
	}
	logged := buf.String()
	if strings.Contains(logged, "CANARY_TAIL_MUST_NOT_APPEAR") {
		t.Errorf("oversized behavior/scheduling log was not truncated: %q", logged)
	}
}
