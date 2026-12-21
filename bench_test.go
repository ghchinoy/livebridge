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
	"encoding/json"
	"image"
	"image/png"
	"testing"

	"google.golang.org/genai"
)

func BenchmarkMergeSessionSpecWithPolicy(b *testing.B) {
	base := SessionSpec{
		Mode:              ModeAudio,
		Model:             DefaultModel,
		Location:          DefaultLocation,
		VoiceName:         "Puck",
		LanguageCode:      "en-US",
		SystemInstruction: "You are a helpful assistant.",
	}
	client := SessionSpec{
		Mode:               ModeAvatar,
		Model:              "gemini-4-live",
		VoiceName:          "Kore",
		SystemInstruction:  "Untrusted override",
		EnableGoogleSearch: Bool(true),
		ThinkingLevel:      "LOW",
	}
	policy := ClientOverridePolicy{
		AllowVoiceAndLanguage: true,
		AllowThinking:         true,
	}
	allowedModels := []string{DefaultModel, "gemini-4-live"}
	allowedLocations := []string{DefaultLocation, "global"}

	b.ReportAllocs()
	for b.Loop() {
		spec, rejected := MergeSessionSpecWithPolicy(base, client, allowedModels, allowedLocations, policy)
		if spec.VoiceName != "Kore" || len(rejected) == 0 {
			b.Fatalf("unexpected merge result: spec=%+v rejected=%v", spec, rejected)
		}
	}
}

func BenchmarkBuildConnectConfig_Audio(b *testing.B) {
	spec := SessionSpec{
		Mode:                     ModeAudio,
		Model:                    "gemini-4-live",
		Backend:                  genai.BackendGeminiAPI,
		VoiceName:                "Puck",
		LanguageCode:             "en-US",
		SystemInstruction:        "You are a concise, natural real-time assistant.",
		ThinkingLevel:            "LOW",
		IncludeThoughts:          Bool(true),
		SessionResumption:        Bool(true),
		EnableGoogleSearch:       Bool(true),
		ContextWindowCompression: Bool(true),
		CompressionTriggerTokens: 24000,
		SilenceDurationMs:        500,
		StartOfSpeechSensitivity: string(genai.StartSensitivityHigh),
	}

	b.ReportAllocs()
	for b.Loop() {
		cfg, err := BuildConnectConfig(spec)
		if err != nil || cfg == nil {
			b.Fatalf("BuildConnectConfig() failed: %v", err)
		}
	}
}

func BenchmarkDeclarationsFromPageTools_Oversized100k(b *testing.B) {
	tools := make([]PageTool, 100_000)
	for i := range 8 {
		tools[i] = PageTool{
			Name:        "valid_tool_" + string(rune('a'+i)),
			Description: "Valid page tool",
			InputSchema: json.RawMessage(`{"type":"object","properties":{"id":{"type":"string"}}}`),
		}
	}
	policy := PageToolPolicy{}

	b.ReportAllocs()
	for b.Loop() {
		decls, rejected := DeclarationsFromPageTools(tools, policy)
		if len(decls) != 8 || len(rejected) != DefaultMaxPageTools+1 {
			b.Fatalf("unexpected result: decls=%d rejected=%d", len(decls), len(rejected))
		}
	}
}

func BenchmarkParseImageDimensions_PNG(b *testing.B) {
	var buf bytes.Buffer
	if err := png.Encode(&buf, image.NewRGBA(image.Rect(0, 0, 704, 1280))); err != nil {
		b.Fatal(err)
	}
	data := buf.Bytes()

	b.ReportAllocs()
	for b.Loop() {
		w, h, err := ParseImageDimensions(data)
		if err != nil || w != 704 || h != 1280 {
			b.Fatalf("ParseImageDimensions() = (%d, %d, %v)", w, h, err)
		}
	}
}
