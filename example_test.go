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

package livebridge_test

import (
	"context"
	"fmt"
	"strings"

	"github.com/ghchinoy/livebridge"
	"google.golang.org/genai"
)

func ExampleBuildConnectConfig() {
	cfg, err := livebridge.BuildConnectConfig(livebridge.SessionSpec{
		Mode:              livebridge.ModeAudio,
		VoiceName:         "Puck",
		SystemInstruction: "You are a concise voice assistant.",
		ProactiveAudio:    livebridge.Bool(true),
	})
	if err != nil {
		panic(err)
	}

	fmt.Println("modalities:", cfg.ResponseModalities)
	fmt.Println("voice:", cfg.SpeechConfig.VoiceConfig.PrebuiltVoiceConfig.VoiceName)
	fmt.Println("proactive:", cfg.Proactivity != nil && *cfg.Proactivity.ProactiveAudio)
	// Output:
	// modalities: [AUDIO]
	// voice: Puck
	// proactive: true
}

func ExampleFuncRegistry() {
	reg := livebridge.NewFuncRegistry()
	reg.Register(&genai.FunctionDeclaration{
		Name:        "get_status",
		Description: "Returns service health for a named component.",
	}, func(_ context.Context, args map[string]any) (map[string]any, error) {
		service, _ := args["service"].(string)
		return map[string]any{"service": service, "status": "ok"}, nil
	})

	result := reg.Execute(context.Background(), "get_status", map[string]any{
		"service": "billing",
	})
	fmt.Println("registered:", reg.Has("get_status"), "count:", len(reg.Declarations()))
	fmt.Println("result:", result["service"], result["status"])
	// Output:
	// registered: true count: 1
	// result: billing ok
}

func ExampleAlertBus() {
	bus := livebridge.NewAlertBus(4)
	bus.Publish(livebridge.Alert{
		ID:     "alert-1",
		Source: "watchtower",
		Type:   "incident",
		Title:  "Elevated 5xx rate",
		Text:   "checkout-api 5xx exceeded 2% for 3 minutes",
	})

	ch, unsubscribe := bus.Subscribe()
	defer unsubscribe()

	alert := <-ch
	prompt := livebridge.FormatUntrustedAlert(
		"Summarize this alert briefly for the operator.",
		map[string]string{"source": alert.Source, "title": alert.Title},
		alert.Text,
		500,
	)

	fmt.Println("received:", alert.ID, alert.Title)
	fmt.Println("has delimiter:", strings.Contains(prompt, "BEGIN UNTRUSTED PAYLOAD"))
	// Output:
	// received: alert-1 Elevated 5xx rate
	// has delimiter: true
}
