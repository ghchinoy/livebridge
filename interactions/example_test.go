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

package interactions_test

import (
	"fmt"
	"strings"

	"github.com/ghchinoy/livebridge"
	"github.com/ghchinoy/livebridge/interactions"
)

func ExampleBuildInteractionRequest() {
	req, err := interactions.BuildInteractionRequest(
		livebridge.SessionSpec{
			Model:             interactions.ModelDuplex,
			VoiceName:         "Puck",
			SystemInstruction: "You are a concise full-duplex voice assistant.",
		},
		interactions.DuplexOptions{
			BackchannelLevel:  interactions.LevelLow,
			InterruptionLevel: interactions.LevelHigh,
		},
	)
	if err != nil {
		panic(err)
	}

	fmt.Println("model:", req.Model)
	fmt.Println("store:", req.Store)
	fmt.Println("has steering:", strings.Contains(req.SystemInstruction, "backchannel"))
	// Output:
	// model: gemini-live-duplex-1
	// store: false
	// has steering: true
}

func ExamplePresetResponsiveAssistant() {
	opts := interactions.PresetResponsiveAssistant()
	fmt.Println("backchannel:", opts.BackchannelLevel, "interruption:", opts.InterruptionLevel)

	story := interactions.PresetStoryteller()
	fmt.Println("storyteller:", story.BackchannelLevel, story.InterruptionLevel)
	// Output:
	// backchannel: LOW interruption: HIGH
	// storyteller: HIGH LOW
}
