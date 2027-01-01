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

package interactions

import (
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strings"

	"github.com/ghchinoy/livebridge"
	"google.golang.org/genai"
)

// Public Live Interactions model identifiers.
const (
	ModelDuplex = livebridge.ModelGeminiLiveDuplex1
	ModelLive   = livebridge.ModelGeminiLive1
)

// DefaultAllowedModels is the default model allowlist of NewWebRTCHandler.
func DefaultAllowedModels() []string { return []string{ModelDuplex, ModelLive} }

// Steering levels accepted for DuplexOptions.BackchannelLevel and
// DuplexOptions.InterruptionLevel.
//
// Empirical 2x2 steering tradeoffs observed on gemini-live-duplex-1:
//
//   - BC=LOW,  INT=HIGH ([PresetResponsiveAssistant]): Fastest barge-in stop
//     latency (~752-973 ms across polite, rapid double, and whispered barge-in)
//     with zero false interrupts and no mid-prompt "Okay." chatter. Recommended
//     default for interactive voice assistants.
//   - BC=HIGH, INT=LOW  ([PresetStoryteller]): Strongest sustained narration
//     continuity with warm verbal backchannels while passively memorizing
//     overlapping user facts. Recommended for storytellers, tutors, and coaches.
//   - BC=LOW,  INT=LOW  ([PresetQuietListener]): Strict turn-taking silence
//     while the user speaks; waits for turn completion before replying.
//   - BC=HIGH, INT=HIGH ([PresetCollaborativePair]): Active verbal backchannels
//     and proactive mid-sentence collaboration; trades higher barge-in latency
//     (~1480 ms) compared to [PresetResponsiveAssistant].
const (
	LevelLow  = "LOW"
	LevelHigh = "HIGH"
)

// PresetResponsiveAssistant returns a [DuplexOptions] configured with
// BC=LOW, INT=HIGH — empirically the fastest barge-in latency (~752-973 ms)
// with zero false interrupts and no mid-prompt backchannel chatter.
func PresetResponsiveAssistant() DuplexOptions {
	return DuplexOptions{
		BackchannelLevel:  LevelLow,
		InterruptionLevel: LevelHigh,
	}
}

// PresetStoryteller returns a [DuplexOptions] configured with BC=HIGH, INT=LOW
// — optimized for sustained narration continuity, warm backchannels, and
// passive recall of overlapping user remarks without prematurely yielding.
func PresetStoryteller() DuplexOptions {
	return DuplexOptions{
		BackchannelLevel:  LevelHigh,
		InterruptionLevel: LevelLow,
	}
}

// PresetQuietListener returns a [DuplexOptions] configured with BC=LOW, INT=LOW
// — silent while the user speaks and waits until the user finishes their turn.
func PresetQuietListener() DuplexOptions {
	return DuplexOptions{
		BackchannelLevel:  LevelLow,
		InterruptionLevel: LevelLow,
	}
}

// PresetCollaborativePair returns a [DuplexOptions] configured with
// BC=HIGH, INT=HIGH — active verbal backchannels and proactive mid-sentence
// intervention (trades higher barge-in latency vs [PresetResponsiveAssistant]).
func PresetCollaborativePair() DuplexOptions {
	return DuplexOptions{
		BackchannelLevel:  LevelHigh,
		InterruptionLevel: LevelHigh,
	}
}

// Verbatim steering blocks. Do not edit: the model is steered by this exact
// wording. SteeringBlock composes them BC first, a blank line, then INT.
const (
	bcLowBlock = "Model backchannel frequency: LOW.\n" +
		`- Do not emit mid-turn backchannels (e.g., "mm-hmm", "yeah", "right") while the user is speaking; remain completely silent until the user finishes their turn (unless explicitly asked to echo or confirm).`
	bcHighBlock = "Model backchannel frequency: HIGH.\n" +
		`- Actively emit ultra-brief (1-3 words, <= 800ms), context-relevant verbal backchannels (e.g., "mm-hmm", "yeah", "got it", "oh nice") at natural clause boundaries while the user is speaking without spilling over into multi-word sentences or hijacking the floor.`
	intLowBlock = "Model interruption frequency: LOW.\n" +
		`- Never interrupt the user mid-turn, finish their sentences, or chime in during pauses or stalls—even if they state a factual error, planning contradiction, or safety hazard. Always wait until the user completely finishes their turn before responding (unless the user explicitly instructs you to interrupt or count down together).`
	intHighBlock = "Model interruption frequency: HIGH.\n" +
		`- Engage as an active, collaborative partner while the user is speaking: proactively chime in to flag factual, math, scheduling, or safety issues early, help finish a stalled word, offer brief encouragement, or join countdowns and unison phrases.`
)

const (
	defaultInstruction = "You are a helpful AI assistant."
	visualHUDNote      = `A non-verbal visual cue channel (stream_id "hud") may deliver brief on-screen cards. Treat them as silent context, not as speech from the user.`
)

var modelPattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,63}$`)

// DuplexOptions carries Live Interactions options that have no SessionSpec
// equivalent.
type DuplexOptions struct {
	// BackchannelLevel is "", "LOW", or "HIGH" (case-insensitive).
	BackchannelLevel string `json:"backchannel,omitempty"`
	// InterruptionLevel is "", "LOW", or "HIGH" (case-insensitive).
	InterruptionLevel string `json:"interruption,omitempty"`
	// SilentSeedInput seeds conversation context at create time as a plain
	// string with input_mode "silent" (the model does not respond to it).
	SilentSeedInput string `json:"silentSeedInput,omitempty"`
	// EnableVisualHUD tells the model about the stream_id "hud" cue channel.
	EnableVisualHUD bool `json:"enableVisualHud,omitempty"`
	// GreetFirst makes non-duplex Live Interactions models (e.g. gemini-live-1)
	// speak first using SessionSpec's greeting prompt (WelcomeMessage /
	// GreetingPrompt). Ignored with a warning on gemini-live-duplex-* (which
	// requires input_mode "silent" for any create-time input) and when
	// SilentSeedInput is set.
	GreetFirst bool `json:"greetFirst,omitempty"`
	// StandbyIdleTimeoutSeconds, when positive, is sent as
	// standby_idle_timeout_seconds.
	StandbyIdleTimeoutSeconds int `json:"standbyIdleTimeoutSeconds,omitempty"`
}

// SpeechConfig is one element of generation_config.speech_config.
type SpeechConfig struct {
	Voice    string `json:"voice,omitempty"`
	Language string `json:"language,omitempty"`
}

// GenerationConfig is the generation_config object of a CreateRequest.
type GenerationConfig struct {
	Temperature     *float32 `json:"temperature,omitempty"`
	TopP            *float32 `json:"top_p,omitempty"`
	MaxOutputTokens int32    `json:"max_output_tokens,omitempty"`
	ThinkingLevel   string   `json:"thinking_level,omitempty"`
	// SpeechConfig is serialized as a 1-element array; the raw REST API
	// rejects a flat object with HTTP 400.
	SpeechConfig []SpeechConfig `json:"speech_config,omitempty"`
}

// CreateRequest is the body of POST /v1beta/interactions.
type CreateRequest struct {
	Model             string            `json:"model"`
	SystemInstruction string            `json:"system_instruction,omitempty"`
	Input             string            `json:"input,omitempty"`
	InputMode         string            `json:"input_mode,omitempty"`
	Tools             []map[string]any  `json:"tools,omitempty"`
	GenerationConfig  *GenerationConfig `json:"generation_config,omitempty"`
	// Store is always false and always serialized.
	Store                     bool `json:"store"`
	StandbyIdleTimeoutSeconds int  `json:"standby_idle_timeout_seconds,omitempty"`

	// Warnings lists SessionSpec fields that were ignored or adjusted because
	// they do not apply to Live Interactions. It is not sent upstream.
	Warnings []string `json:"-"`
}

// IsDuplexModel reports whether model is a full-duplex Live Interactions model.
func IsDuplexModel(model string) bool {
	return strings.HasPrefix(strings.TrimSpace(model), "gemini-live-duplex")
}

// NormalizeLevel validates a steering level, returning "", LevelLow or LevelHigh.
func NormalizeLevel(name, v string) (string, error) {
	switch l := strings.ToUpper(strings.TrimSpace(v)); l {
	case "", LevelLow, LevelHigh:
		return l, nil
	default:
		return "", fmt.Errorf("invalid %s level (want LOW or HIGH)", name)
	}
}

// SteeringBlock composes the backchannel (BC) and interruption (INT) steering
// blocks, BC first, separated by one blank line. Either level may be empty;
// when both are empty it returns "".
func SteeringBlock(backchannel, interruption string) (string, error) {
	bc, err := NormalizeLevel("backchannel", backchannel)
	if err != nil {
		return "", err
	}
	in, err := NormalizeLevel("interruption", interruption)
	if err != nil {
		return "", err
	}
	var parts []string
	switch bc {
	case LevelLow:
		parts = append(parts, bcLowBlock)
	case LevelHigh:
		parts = append(parts, bcHighBlock)
	}
	switch in {
	case LevelLow:
		parts = append(parts, intLowBlock)
	case LevelHigh:
		parts = append(parts, intHighBlock)
	}
	return strings.Join(parts, "\n\n"), nil
}

// BuildInteractionRequest translates spec and opts into a CreateRequest.
//
// It enforces store:false, drops thinking_level "minimal" on duplex models
// (rejected upstream with HTTP 400), serializes speech_config as a 1-element
// array, seeds silent context as a plain string, composes verbatim steering
// blocks into the system instruction, and converts server/page function
// declarations plus Google Search into Live Interactions tools. Allowlists and
// client-override policy are the caller's responsibility (see
// NewWebRTCHandler); fields that only apply to BidiGenerateContent are
// reported in CreateRequest.Warnings. ModeAvatar is rejected.
func BuildInteractionRequest(spec livebridge.SessionSpec, opts DuplexOptions) (*CreateRequest, error) {
	if spec.Mode == livebridge.ModeAvatar {
		return nil, errors.New("avatar mode is not supported by Live Interactions")
	}
	model := strings.TrimSpace(spec.Model)
	if model == "" {
		model = ModelDuplex
	}
	if !modelPattern.MatchString(model) {
		return nil, errors.New("invalid live model name")
	}

	req := &CreateRequest{Model: model, Store: false}
	warn := func(field string) { req.Warnings = append(req.Warnings, field) }

	gen := &GenerationConfig{}
	if err := applyThinking(gen, spec, model, warn); err != nil {
		return nil, err
	}
	if spec.Temperature != nil {
		if livebridge.InRange(spec.Temperature, 0, 2) {
			v := *spec.Temperature
			gen.Temperature = &v
		} else {
			warn("temperature")
		}
	}
	if spec.TopP != nil {
		if livebridge.InRange(spec.TopP, 0, 1) {
			v := *spec.TopP
			gen.TopP = &v
		} else {
			warn("topP")
		}
	}
	if spec.MaxOutputTokens > 0 {
		gen.MaxOutputTokens = spec.MaxOutputTokens
	}

	voice := strings.TrimSpace(spec.VoiceName)
	if voice != "" && livebridge.IsPresetAvatar(voice) && !livebridge.IsPrebuiltVoice(voice) {
		return nil, fmt.Errorf("voiceName %q is an avatar preset, not a prebuilt voice (use Puck, Kore, Charon, Aoede, Fenrir, Orus, Zephyr, etc.)", voice)
	}
	if voice != "" && !livebridge.ValidPresetName(voice) {
		warn("voiceName")
		voice = ""
	}
	lang := strings.TrimSpace(spec.LanguageCode)
	if lang != "" && !livebridge.ValidLanguageCode(lang) {
		warn("languageCode")
		lang = ""
	}
	if voice != "" || lang != "" {
		gen.SpeechConfig = []SpeechConfig{{Voice: voice, Language: lang}}
	}
	if gen.Temperature != nil || gen.TopP != nil || gen.MaxOutputTokens > 0 || gen.ThinkingLevel != "" || len(gen.SpeechConfig) > 0 {
		req.GenerationConfig = gen
	}

	instruction, err := composeInstruction(spec, opts)
	if err != nil {
		return nil, err
	}
	req.SystemInstruction = instruction
	req.Tools = BuildTools(spec)

	switch seed := opts.SilentSeedInput; {
	case strings.TrimSpace(seed) != "":
		req.Input = seed
		req.InputMode = "silent"
		if opts.GreetFirst {
			warn("greetFirst")
		}
	case opts.GreetFirst:
		if IsDuplexModel(model) {
			// gemini-live-duplex-* rejects create-time input unless input_mode is "silent".
			warn("greetFirst")
		} else {
			req.Input = spec.EffectiveGreetingPrompt()
		}
	}
	if opts.StandbyIdleTimeoutSeconds > 0 {
		req.StandbyIdleTimeoutSeconds = opts.StandbyIdleTimeoutSeconds
	}

	for _, f := range bidiOnlyFields(spec) {
		warn(f)
	}
	return req, nil
}

func applyThinking(gen *GenerationConfig, spec livebridge.SessionSpec, model string, warn func(string)) error {
	level := strings.ToLower(strings.TrimSpace(spec.ThinkingLevel))
	if spec.ThinkingBudget != nil {
		if level != "" {
			return errors.New("thinkingBudget and thinkingLevel are mutually exclusive")
		}
		warn("thinkingBudget")
	}
	switch level {
	case "":
	case "minimal":
		if IsDuplexModel(model) {
			warn("thinkingLevel")
		} else {
			gen.ThinkingLevel = level
		}
	case "low", "medium", "high":
		gen.ThinkingLevel = level
	default:
		return fmt.Errorf("invalid thinkingLevel %q (want MINIMAL, LOW, MEDIUM, or HIGH)", livebridge.TruncateRunes(spec.ThinkingLevel, livebridge.MaxLoggedValueRunes))
	}
	return nil
}

func composeInstruction(spec livebridge.SessionSpec, opts DuplexOptions) (string, error) {
	instruction := livebridge.TruncateRunes(strings.TrimSpace(spec.SystemInstruction), livebridge.MaxSystemInstructionChars)
	if instruction == "" {
		instruction = defaultInstruction
	}
	if g := strings.TrimSpace(spec.GroundingContext); g != "" {
		instruction += "\n\nUse the following reference material to answer questions when it's relevant:\n" +
			livebridge.TruncateRunes(g, livebridge.MaxGroundingContextChars)
	}
	steering, err := SteeringBlock(opts.BackchannelLevel, opts.InterruptionLevel)
	if err != nil {
		return "", err
	}
	if steering != "" {
		instruction += "\n\n" + steering
	}
	if opts.EnableVisualHUD {
		instruction += "\n\n" + visualHUDNote
	}
	return instruction, nil
}

// bidiOnlyFields lists set SessionSpec fields with no Live Interactions
// equivalent (JSON field names).
func bidiOnlyFields(s livebridge.SessionSpec) []string {
	var out []string
	add := func(cond bool, name string) {
		if cond {
			out = append(out, name)
		}
	}
	add(s.SilenceDurationMs > 0, "silenceDurationMs")
	add(s.PrefixPaddingMs > 0, "prefixPaddingMs")
	add(s.StartOfSpeechSensitivity != "", "startOfSpeechSensitivity")
	add(s.EndOfSpeechSensitivity != "", "endOfSpeechSensitivity")
	add(s.ActivityHandling != "", "activityHandling")
	add(s.TurnCoverage != "", "turnCoverage")
	add(s.MediaResolution != "", "mediaResolution")
	add(s.TopK != nil, "topK")
	add(s.ProactiveAudio != nil, "proactiveAudio")
	add(s.ContextWindowCompression != nil, "contextWindowCompression")
	add(s.SessionResumption != nil || s.ResumptionHandle != "" || s.ResumptionTransparent != nil, "sessionResumption")
	add(len(s.AdaptationPhrases) > 0, "adaptationPhrases")
	add(s.IncludeThoughts != nil, "includeThoughts")
	add(s.VideoBitrateBps != nil || s.AudioBitrateBps != nil, "avatarBitrate")
	return out
}

// BuildTools converts spec's server and page function declarations (unless
// EnableToolCalling is false) and Google Search (when EnableGoogleSearch is
// true) into Live Interactions tool objects.
func BuildTools(spec livebridge.SessionSpec) []map[string]any {
	var tools []map[string]any
	if spec.EnableGoogleSearch != nil && *spec.EnableGoogleSearch {
		tools = append(tools, map[string]any{"type": "google_search"})
	}
	if spec.EnableToolCalling == nil || *spec.EnableToolCalling {
		tools = append(tools, FunctionTools(spec.ServerDeclarations, spec.PageDeclarations)...)
	}
	return tools
}

// FunctionTools converts function declarations into
// {"type":"function","name":...,"description":...,"parameters":...} tools,
// deduplicating colliding tool names (first group wins).
func FunctionTools(groups ...[]*genai.FunctionDeclaration) []map[string]any {
	seen := make(map[string]struct{})
	var tools []map[string]any
	for _, group := range groups {
		for _, d := range group {
			if d == nil || d.Name == "" {
				continue
			}
			if _, dup := seen[d.Name]; dup {
				continue
			}
			seen[d.Name] = struct{}{}
			t := map[string]any{"type": "function", "name": d.Name}
			if d.Description != "" {
				t["description"] = d.Description
			}
			if params := declParameters(d); params != nil {
				t["parameters"] = params
			}
			tools = append(tools, t)
		}
	}
	return tools
}

func declParameters(d *genai.FunctionDeclaration) any {
	if d.ParametersJsonSchema != nil {
		return d.ParametersJsonSchema
	}
	if d.Parameters != nil {
		b, err := json.Marshal(d.Parameters)
		if err != nil {
			return nil
		}
		var v any
		if json.Unmarshal(b, &v) == nil {
			normalizeSchemaTypes(v)
			return v
		}
	}
	return nil
}

// normalizeSchemaTypes converts uppercase google.golang.org/genai Schema.Type
// enum values (e.g. "OBJECT", "STRING") into standard lowercase JSON Schema
// types expected by the Live Interactions REST API.
func normalizeSchemaTypes(v any) {
	switch node := v.(type) {
	case map[string]any:
		if typ, ok := node["type"].(string); ok {
			switch typ {
			case "OBJECT", "STRING", "NUMBER", "INTEGER", "BOOLEAN", "ARRAY", "NULL":
				node["type"] = strings.ToLower(typ)
			}
		}
		for _, child := range node {
			normalizeSchemaTypes(child)
		}
	case []any:
		for _, elem := range node {
			normalizeSchemaTypes(elem)
		}
	}
}
