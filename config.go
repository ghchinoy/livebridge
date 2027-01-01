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
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strings"

	"google.golang.org/genai"
)

// Bool returns a pointer to v for populating optional SessionSpec flags.
func Bool(v bool) *bool { return &v }

// Float32 returns a pointer to v for populating optional SessionSpec sampling parameters.
func Float32(v float32) *float32 { return &v }

// Int32 returns a pointer to v for populating optional SessionSpec integer parameters.
func Int32(v int32) *int32 { return &v }

// SessionSpec describes the desired Gemini Live session configuration. It can
// be constructed statically in Go (FixedHandlerConfig) or unmarshaled from a
// browser's initial WebSocket setup frame and merged with server defaults
// (DynamicHandlerConfig).
type SessionSpec struct {
	Mode     Mode   `json:"mode,omitempty"`
	Model    string `json:"liveModel,omitempty"`
	Location string `json:"liveLocation,omitempty"`

	// AvatarType is "preset" or "custom" when Mode == ModeAvatar. When empty,
	// BuildConnectConfig infers "custom" if AvatarData starts with "data:",
	// otherwise "preset".
	AvatarType string `json:"avatarType,omitempty"`
	// AvatarData holds either a preset avatar identifier (e.g. "Kira") or a
	// base64 PNG/JPEG data URL ("data:image/jpeg;base64,...").
	AvatarData string `json:"avatarData,omitempty"`
	// ValidateAvatarDimensions defaults to true and verifies custom PNG/JPEG
	// dimensions (>=704x1280 portrait or >=1280x704 landscape, non-square)
	// before dialing the Live API. Set Bool(false) only in synthetic unit tests.
	ValidateAvatarDimensions *bool  `json:"-"`
	VideoBitrateBps          *int32 `json:"videoBitrateBps,omitempty"`
	AudioBitrateBps          *int32 `json:"audioBitrateBps,omitempty"`

	VoiceName       string                       `json:"voiceName,omitempty"`
	ReplicatedVoice *genai.ReplicatedVoiceConfig `json:"-"`
	LanguageCode    string                       `json:"languageCode,omitempty"`

	// WelcomeMessage, when non-empty and GreetingPrompt is empty, instructs the
	// model on SetupComplete to proactively speak this exact welcome line.
	WelcomeMessage    string   `json:"welcomeMessage,omitempty"`
	GreetingPrompt    string   `json:"-"`
	SystemInstruction string   `json:"systemInstruction,omitempty"`
	GroundingContext  string   `json:"groundingContext,omitempty"`
	AdaptationPhrases []string `json:"adaptationPhrases,omitempty"`

	SilenceDurationMs        int32  `json:"silenceDurationMs,omitempty"`
	PrefixPaddingMs          int32  `json:"prefixPaddingMs,omitempty"`
	StartOfSpeechSensitivity string `json:"startOfSpeechSensitivity,omitempty"`
	EndOfSpeechSensitivity   string `json:"endOfSpeechSensitivity,omitempty"`
	ActivityHandling         string `json:"activityHandling,omitempty"`
	// TurnCoverage controls which realtime input is included in the user's turn
	// (TURN_INCLUDES_ONLY_ACTIVITY, TURN_INCLUDES_ALL_INPUT, or
	// TURN_INCLUDES_AUDIO_ACTIVITY_AND_ALL_VIDEO on Gemini API v1beta only).
	TurnCoverage string `json:"turnCoverage,omitempty"`
	// MediaResolution sets the token sampling resolution for input image/video
	// frames (MEDIA_RESOLUTION_LOW, MEDIA_RESOLUTION_MEDIUM, or
	// MEDIA_RESOLUTION_HIGH; shorthand LOW/MEDIUM/HIGH also accepted). Kept
	// omitted by default because HIGH adds ~274 image tokens/frame.
	MediaResolution string `json:"mediaResolution,omitempty"`
	// Backend optionally records the upstream genai.Backend (populated
	// automatically by NewFixedHandler/NewDynamicHandler when Connector
	// implements BackendReporter) so BuildConnectConfig can guard backend-gated
	// fields such as TurnCoverage=TURN_INCLUDES_AUDIO_ACTIVITY_AND_ALL_VIDEO.
	Backend genai.Backend `json:"-"`

	Temperature     *float32 `json:"temperature,omitempty"`
	TopP            *float32 `json:"topP,omitempty"`
	TopK            *float32 `json:"topK,omitempty"`
	MaxOutputTokens int32    `json:"maxOutputTokens,omitempty"`

	EnableGoogleSearch       *bool `json:"enableGoogleSearch,omitempty"`
	EnableToolCalling        *bool `json:"enableToolCalling,omitempty"`
	ProactiveAudio           *bool `json:"proactiveAudio,omitempty"`
	ContextWindowCompression *bool `json:"contextWindowCompression,omitempty"`
	CompressionTriggerTokens int64 `json:"compressionTriggerTokens,omitempty"`

	// ThinkingBudget sets the thinking token budget (mutually exclusive with
	// ThinkingLevel). Negative values are rejected pre-dial.
	ThinkingBudget *int32 `json:"thinkingBudget,omitempty"`
	// ThinkingLevel selects a discrete thinking effort ("MINIMAL", "LOW",
	// "MEDIUM", or "HIGH", case-insensitive; mutually exclusive with
	// ThinkingBudget).
	ThinkingLevel string `json:"thinkingLevel,omitempty"`
	// IncludeThoughts controls whether thought summaries are emitted by models
	// that support thinking.
	IncludeThoughts *bool `json:"includeThoughts,omitempty"`

	// SessionResumption enables Gemini Live session resumption updates.
	SessionResumption *bool `json:"sessionResumption,omitempty"`
	// ResumptionHandle supplies a previously issued session resumption handle
	// to restore session state on reconnect.
	ResumptionHandle string `json:"resumptionHandle,omitempty"`
	// ResumptionTransparent requests lastConsumedClientMessageIndex in
	// session resumption updates for lossless reconnects.
	ResumptionTransparent *bool `json:"resumptionTransparent,omitempty"`

	// PageTools carries browser-advertised (e.g. WebMCP) tool definitions from
	// the initial setup JSON frame.
	PageTools []PageTool `json:"tools,omitempty"`

	// ServerDeclarations supplies server-registered FunctionDeclarations (such
	// as FuncRegistry.Declarations()).
	ServerDeclarations []*genai.FunctionDeclaration `json:"-"`
	// PageDeclarations supplies validated FunctionDeclarations converted via
	// DeclarationsFromPageTools.
	PageDeclarations []*genai.FunctionDeclaration `json:"-"`
}

// EffectiveGreetingPrompt returns GreetingPrompt if set, else wraps
// WelcomeMessage in a proactive introduction prompt, or "" if neither is set.
func (s SessionSpec) EffectiveGreetingPrompt() string {
	if p := strings.TrimSpace(s.GreetingPrompt); p != "" {
		return p
	}
	if w := strings.TrimSpace(s.WelcomeMessage); w != "" {
		return "Proactively introduce yourself now. Say exactly this: " + w
	}
	return ""
}

// ClientOverridePolicy controls which SessionSpec fields an untrusted client's
// initial WebSocket setup frame may override on top of DynamicHandlerConfig.Defaults.
//
// The zero value denies all policy-sensitive overrides (safe by default) while
// still enforcing AllowedModels and AllowedLocations via ResolveAllowed and
// page-tool filtering via DynamicHandlerConfig.AllowPageTools and PageToolPolicy.
type ClientOverridePolicy struct {
	// AllowMode permits the client to switch Mode between ModeAudio and ModeAvatar.
	AllowMode bool
	// AllowAvatar permits the client to override AvatarType and AvatarData.
	AllowAvatar bool
	// AllowVoiceAndLanguage permits the client to override VoiceName,
	// LanguageCode, and AdaptationPhrases.
	AllowVoiceAndLanguage bool
	// AllowSystemInstruction permits the client to override SystemInstruction.
	AllowSystemInstruction bool
	// AllowGroundingContext permits the client to override GroundingContext.
	AllowGroundingContext bool
	// AllowWelcomeMessage permits the client to override WelcomeMessage (which
	// also clears any server-configured GreetingPrompt).
	AllowWelcomeMessage bool
	// AllowGoogleSearch permits the client to toggle EnableGoogleSearch.
	AllowGoogleSearch bool
	// AllowToolCalling permits the client to toggle EnableToolCalling.
	AllowToolCalling bool
	// AllowSamplingAndLimits permits the client to override Temperature, TopP,
	// TopK, MaxOutputTokens, ContextWindowCompression, CompressionTriggerTokens,
	// VideoBitrateBps, and AudioBitrateBps.
	AllowSamplingAndLimits bool
	// AllowVAD permits the client to override SilenceDurationMs, PrefixPaddingMs,
	// StartOfSpeechSensitivity, EndOfSpeechSensitivity, ActivityHandling, and
	// TurnCoverage.
	AllowVAD bool
	// AllowMediaResolution permits the client to override MediaResolution
	// (opt-in cost knob: MEDIA_RESOLUTION_HIGH adds ~274 image tokens/frame).
	AllowMediaResolution bool
	// AllowProactiveAudio permits the client to toggle ProactiveAudio.
	AllowProactiveAudio bool
	// AllowThinking permits the client to override ThinkingBudget,
	// ThinkingLevel, and IncludeThoughts.
	AllowThinking bool
	// AllowSessionResumption permits the client to override SessionResumption,
	// ResumptionHandle, and ResumptionTransparent.
	AllowSessionResumption bool
	// RejectDisallowed, when true, causes NewDynamicHandler to close the
	// WebSocket pre-dial with 1007 (CloseInvalidFramePayloadData) if the client
	// attempts to override any disallowed field, instead of ignoring the field
	// and logging a structured warning.
	RejectDisallowed bool
}

// MergeSessionSpec overlays client onto base using the safe-by-default
// zero-value ClientOverridePolicy (denying all policy-sensitive overrides while
// enforcing Model and Location allowlists via ResolveAllowed and preserving
// PageTools for server-side PageToolPolicy filtering).
//
// Use MergeSessionSpecWithPolicy to opt in to specific client override groups.
func MergeSessionSpec(base, client SessionSpec, allowedModels, allowedLocations []string) SessionSpec {
	spec, rejected := MergeSessionSpecWithPolicy(base, client, allowedModels, allowedLocations, ClientOverridePolicy{})
	if len(rejected) > 0 {
		slog.Warn("ignored disallowed client SessionSpec overrides", "fields", rejected)
	}
	return spec
}

// MergeSessionSpecWithPolicy overlays permitted non-zero fields from client
// onto base according to policy while restricting Model and Location to server
// allowlists via ResolveAllowed. Any disallowed field that client attempted to
// change is returned in rejected (as JSON field names) without mutating out.
func MergeSessionSpecWithPolicy(base, client SessionSpec, allowedModels, allowedLocations []string, policy ClientOverridePolicy) (spec SessionSpec, rejected []string) {
	out := base
	defModel := out.Model
	if defModel == "" {
		defModel = DefaultModelFromEnvForBackend(out.Backend)
	}
	defLoc := out.Location
	if defLoc == "" {
		defLoc = DefaultLocation
	}
	out.Model = ResolveAllowed("live model", client.Model, defModel, allowedModels)
	out.Location = ResolveAllowed("location", client.Location, defLoc, allowedLocations)

	effectiveMode := out.Mode
	if effectiveMode == "" {
		effectiveMode = ModeAudio
	}
	if client.Mode != "" {
		if policy.AllowMode {
			if client.Mode == ModeAudio || client.Mode == ModeAvatar {
				out.Mode = client.Mode
			}
		} else if client.Mode != effectiveMode {
			rejected = append(rejected, "mode")
		}
	}
	if out.Mode == "" {
		out.Mode = ModeAudio
	}

	if client.AvatarData != "" {
		if policy.AllowAvatar {
			out.AvatarData = client.AvatarData
			if client.AvatarType == "" {
				out.AvatarType = inferAvatarType(client.AvatarData)
			}
		} else if client.AvatarData != out.AvatarData {
			rejected = append(rejected, "avatarData")
		}
	}
	if client.AvatarType != "" {
		if policy.AllowAvatar {
			out.AvatarType = client.AvatarType
		} else {
			effectiveAvatarType := out.AvatarType
			if effectiveAvatarType == "" && out.AvatarData != "" {
				effectiveAvatarType = inferAvatarType(out.AvatarData)
			}
			if client.AvatarType != effectiveAvatarType {
				rejected = append(rejected, "avatarType")
			}
		}
	}

	if client.VideoBitrateBps != nil {
		if policy.AllowSamplingAndLimits {
			out.VideoBitrateBps = client.VideoBitrateBps
		} else if out.VideoBitrateBps == nil || *out.VideoBitrateBps != *client.VideoBitrateBps {
			rejected = append(rejected, "videoBitrateBps")
		}
	}
	if client.AudioBitrateBps != nil {
		if policy.AllowSamplingAndLimits {
			out.AudioBitrateBps = client.AudioBitrateBps
		} else if out.AudioBitrateBps == nil || *out.AudioBitrateBps != *client.AudioBitrateBps {
			rejected = append(rejected, "audioBitrateBps")
		}
	}

	if client.VoiceName != "" {
		if policy.AllowVoiceAndLanguage {
			out.VoiceName = client.VoiceName
		} else if client.VoiceName != out.VoiceName {
			rejected = append(rejected, "voiceName")
		}
	}
	if client.LanguageCode != "" {
		if policy.AllowVoiceAndLanguage {
			out.LanguageCode = client.LanguageCode
		} else if client.LanguageCode != out.LanguageCode {
			rejected = append(rejected, "languageCode")
		}
	}
	if len(client.AdaptationPhrases) > 0 {
		if policy.AllowVoiceAndLanguage {
			out.AdaptationPhrases = client.AdaptationPhrases
		} else if !slices.Equal(client.AdaptationPhrases, out.AdaptationPhrases) {
			rejected = append(rejected, "adaptationPhrases")
		}
	}

	if client.WelcomeMessage != "" {
		if policy.AllowWelcomeMessage {
			out.WelcomeMessage = client.WelcomeMessage
			out.GreetingPrompt = ""
		} else if client.WelcomeMessage != out.WelcomeMessage || out.GreetingPrompt != "" {
			rejected = append(rejected, "welcomeMessage")
		}
	}
	if client.SystemInstruction != "" {
		if policy.AllowSystemInstruction {
			out.SystemInstruction = client.SystemInstruction
		} else if client.SystemInstruction != out.SystemInstruction {
			rejected = append(rejected, "systemInstruction")
		}
	}
	if client.GroundingContext != "" {
		if policy.AllowGroundingContext {
			out.GroundingContext = client.GroundingContext
		} else if client.GroundingContext != out.GroundingContext {
			rejected = append(rejected, "groundingContext")
		}
	}

	if client.SilenceDurationMs > 0 {
		if policy.AllowVAD {
			out.SilenceDurationMs = client.SilenceDurationMs
		} else if client.SilenceDurationMs != out.SilenceDurationMs {
			rejected = append(rejected, "silenceDurationMs")
		}
	}
	if client.PrefixPaddingMs > 0 {
		if policy.AllowVAD {
			out.PrefixPaddingMs = client.PrefixPaddingMs
		} else if client.PrefixPaddingMs != out.PrefixPaddingMs {
			rejected = append(rejected, "prefixPaddingMs")
		}
	}
	if client.StartOfSpeechSensitivity != "" {
		if policy.AllowVAD {
			out.StartOfSpeechSensitivity = client.StartOfSpeechSensitivity
		} else if client.StartOfSpeechSensitivity != out.StartOfSpeechSensitivity {
			rejected = append(rejected, "startOfSpeechSensitivity")
		}
	}
	if client.EndOfSpeechSensitivity != "" {
		if policy.AllowVAD {
			out.EndOfSpeechSensitivity = client.EndOfSpeechSensitivity
		} else if client.EndOfSpeechSensitivity != out.EndOfSpeechSensitivity {
			rejected = append(rejected, "endOfSpeechSensitivity")
		}
	}
	if client.ActivityHandling != "" {
		if policy.AllowVAD {
			out.ActivityHandling = client.ActivityHandling
		} else if client.ActivityHandling != out.ActivityHandling {
			rejected = append(rejected, "activityHandling")
		}
	}
	if strings.TrimSpace(client.TurnCoverage) != "" {
		if policy.AllowVAD {
			out.TurnCoverage = strings.TrimSpace(client.TurnCoverage)
		} else if !strings.EqualFold(strings.TrimSpace(client.TurnCoverage), strings.TrimSpace(out.TurnCoverage)) {
			rejected = append(rejected, "turnCoverage")
		}
	}
	if strings.TrimSpace(client.MediaResolution) != "" {
		if policy.AllowMediaResolution {
			out.MediaResolution = strings.TrimSpace(client.MediaResolution)
		} else if !strings.EqualFold(strings.TrimSpace(client.MediaResolution), strings.TrimSpace(out.MediaResolution)) {
			rejected = append(rejected, "mediaResolution")
		}
	}

	if client.Temperature != nil {
		if policy.AllowSamplingAndLimits {
			out.Temperature = client.Temperature
		} else if out.Temperature == nil || *out.Temperature != *client.Temperature {
			rejected = append(rejected, "temperature")
		}
	}
	if client.TopP != nil {
		if policy.AllowSamplingAndLimits {
			out.TopP = client.TopP
		} else if out.TopP == nil || *out.TopP != *client.TopP {
			rejected = append(rejected, "topP")
		}
	}
	if client.TopK != nil {
		if policy.AllowSamplingAndLimits {
			out.TopK = client.TopK
		} else if out.TopK == nil || *out.TopK != *client.TopK {
			rejected = append(rejected, "topK")
		}
	}
	if client.MaxOutputTokens > 0 {
		if policy.AllowSamplingAndLimits {
			out.MaxOutputTokens = client.MaxOutputTokens
		} else if client.MaxOutputTokens != out.MaxOutputTokens {
			rejected = append(rejected, "maxOutputTokens")
		}
	}

	if client.EnableGoogleSearch != nil {
		if policy.AllowGoogleSearch {
			out.EnableGoogleSearch = client.EnableGoogleSearch
		} else if out.EnableGoogleSearch == nil || *out.EnableGoogleSearch != *client.EnableGoogleSearch {
			rejected = append(rejected, "enableGoogleSearch")
		}
	}
	if client.EnableToolCalling != nil {
		if policy.AllowToolCalling {
			out.EnableToolCalling = client.EnableToolCalling
		} else if out.EnableToolCalling == nil || *out.EnableToolCalling != *client.EnableToolCalling {
			rejected = append(rejected, "enableToolCalling")
		}
	}
	if client.ProactiveAudio != nil {
		if policy.AllowProactiveAudio {
			out.ProactiveAudio = client.ProactiveAudio
		} else if out.ProactiveAudio == nil || *out.ProactiveAudio != *client.ProactiveAudio {
			rejected = append(rejected, "proactiveAudio")
		}
	}
	if client.ContextWindowCompression != nil {
		if policy.AllowSamplingAndLimits {
			out.ContextWindowCompression = client.ContextWindowCompression
		} else if out.ContextWindowCompression == nil || *out.ContextWindowCompression != *client.ContextWindowCompression {
			rejected = append(rejected, "contextWindowCompression")
		}
	}
	if client.CompressionTriggerTokens > 0 {
		if policy.AllowSamplingAndLimits {
			out.CompressionTriggerTokens = client.CompressionTriggerTokens
		} else if client.CompressionTriggerTokens != out.CompressionTriggerTokens {
			rejected = append(rejected, "compressionTriggerTokens")
		}
	}

	rejected = mergeThinkingOverrides(&out, client, policy.AllowThinking, rejected)
	rejected = mergeSessionResumptionOverrides(&out, client, policy.AllowSessionResumption, rejected)

	if len(client.PageTools) > 0 {
		if len(client.PageTools) > defaultMaxPageToolScan {
			out.PageTools = slices.Clone(client.PageTools[:defaultMaxPageToolScan])
		} else {
			out.PageTools = client.PageTools
		}
	}
	return out, rejected
}

func mergeThinkingOverrides(out *SessionSpec, client SessionSpec, allow bool, rejected []string) []string {
	if client.ThinkingBudget != nil {
		if allow {
			budget := *client.ThinkingBudget
			out.ThinkingBudget = &budget
			if strings.TrimSpace(client.ThinkingLevel) == "" {
				out.ThinkingLevel = ""
			}
		} else if out.ThinkingBudget == nil || *out.ThinkingBudget != *client.ThinkingBudget {
			rejected = append(rejected, "thinkingBudget")
		}
	}
	if strings.TrimSpace(client.ThinkingLevel) != "" {
		if allow {
			out.ThinkingLevel = client.ThinkingLevel
			if client.ThinkingBudget == nil {
				out.ThinkingBudget = nil
			}
		} else if !strings.EqualFold(strings.TrimSpace(client.ThinkingLevel), strings.TrimSpace(out.ThinkingLevel)) {
			rejected = append(rejected, "thinkingLevel")
		}
	}
	if client.IncludeThoughts != nil {
		if allow {
			include := *client.IncludeThoughts
			out.IncludeThoughts = &include
		} else if out.IncludeThoughts == nil || *out.IncludeThoughts != *client.IncludeThoughts {
			rejected = append(rejected, "includeThoughts")
		}
	}
	return rejected
}

func mergeSessionResumptionOverrides(out *SessionSpec, client SessionSpec, allow bool, rejected []string) []string {
	if client.SessionResumption != nil {
		if allow {
			enabled := *client.SessionResumption
			out.SessionResumption = &enabled
		} else if out.SessionResumption == nil || *out.SessionResumption != *client.SessionResumption {
			rejected = append(rejected, "sessionResumption")
		}
	}
	if strings.TrimSpace(client.ResumptionHandle) != "" {
		if allow {
			out.ResumptionHandle = strings.TrimSpace(client.ResumptionHandle)
		} else if strings.TrimSpace(client.ResumptionHandle) != strings.TrimSpace(out.ResumptionHandle) {
			rejected = append(rejected, "resumptionHandle")
		}
	}
	if client.ResumptionTransparent != nil {
		if allow {
			transparent := *client.ResumptionTransparent
			out.ResumptionTransparent = &transparent
		} else if out.ResumptionTransparent == nil || *out.ResumptionTransparent != *client.ResumptionTransparent {
			rejected = append(rejected, "resumptionTransparent")
		}
	}
	return rejected
}

// IsDeepThinking reports whether spec enables multi-step thinking above MINIMAL
// (ThinkingLevel of LOW, MEDIUM, or HIGH, case-insensitive, on a model that
// supports ThinkingLevel, or a positive ThinkingBudget).
func IsDeepThinking(spec SessionSpec) bool {
	if spec.ThinkingBudget != nil && *spec.ThinkingBudget > 0 {
		return true
	}
	if (strings.TrimSpace(spec.Model) != "" || spec.Backend != genai.BackendUnspecified) &&
		!SupportsThinkingLevel(spec.Model, DefaultModelForBackend(spec.Backend)) {
		return false
	}
	switch strings.ToUpper(strings.TrimSpace(spec.ThinkingLevel)) {
	case string(genai.ThinkingLevelLow), string(genai.ThinkingLevelMedium), string(genai.ThinkingLevelHigh):
		return true
	default:
		return false
	}
}

// BuildConnectConfig translates spec into a validated *genai.LiveConnectConfig
// enforcing Gemini Live modality, avatar, voice, thinking, session-resumption,
// proactivity, VAD, and context-compression invariants.
//
// Invalid or missing avatar settings in ModeAvatar (including ModeAvatar with
// BackendGeminiAPI, which does not support avatars) and invalid ThinkingConfig
// settings (mutually exclusive ThinkingBudget and ThinkingLevel, negative
// ThinkingBudget, or unrecognized ThinkingLevel) return a hard error; other
// malformed optional values (language code, voice, sampling ranges, VAD enums)
// are logged and dropped so server defaults apply cleanly without emitting
// empty upstream config structs.
func BuildConnectConfig(spec SessionSpec) (*genai.LiveConnectConfig, error) {
	if isDuplexOnlyModel(spec.Model) {
		return nil, fmt.Errorf("model %q requires the Live Interactions WebRTC API (livebridge/interactions.NewWebRTCHandler) and does not support Bidi WebSocket", strings.TrimSpace(spec.Model))
	}

	mode := spec.Mode
	if mode == "" {
		mode = ModeAudio
	}

	var avatarCfg *genai.AvatarConfig
	modality := genai.ModalityAudio
	if mode == ModeAvatar {
		if spec.Backend == genai.BackendGeminiAPI {
			return nil, errors.New("avatar mode requires Vertex AI (GOOGLE_CLOUD_PROJECT); Gemini Developer API keys only support audio mode")
		}
		var err error
		avatarCfg, err = buildAvatarConfig(spec)
		if err != nil {
			return nil, err
		}
		// VIDEO must be requested alone; [AUDIO, VIDEO] fails upstream with 1007
		// because avatar audio is muxed inside the fMP4 stream.
		modality = genai.ModalityVideo
	}

	thinkingCfg, err := buildThinkingConfig(spec)
	if err != nil {
		return nil, err
	}

	languageCode := resolveLanguageCode(spec.LanguageCode)
	instruction := buildSystemInstruction(spec)
	voiceCfg, err := buildVoiceConfig(spec)
	if err != nil {
		return nil, err
	}

	cfg := &genai.LiveConnectConfig{
		ResponseModalities: []genai.Modality{modality},
		SystemInstruction: &genai.Content{
			Parts: []*genai.Part{{Text: instruction}},
		},
		AvatarConfig: avatarCfg,
		SpeechConfig: &genai.SpeechConfig{
			VoiceConfig:  voiceCfg,
			LanguageCode: languageCode,
		},
		ThinkingConfig:    thinkingCfg,
		SessionResumption: buildSessionResumptionConfig(spec),
		InputAudioTranscription: &genai.AudioTranscriptionConfig{
			LanguageCodes:     []string{languageCode},
			AdaptationPhrases: cleanAdaptationPhrases(spec.AdaptationPhrases),
		},
		OutputAudioTranscription: &genai.AudioTranscriptionConfig{
			LanguageCodes: []string{languageCode},
		},
		Tools:                    buildToolsConfig(spec),
		MediaResolution:          resolveMediaResolution(spec.MediaResolution),
		ContextWindowCompression: buildCompressionConfig(spec),
		RealtimeInputConfig:      buildRealtimeInputConfig(spec),
	}

	applySamplingConfig(cfg, spec)
	applyProactivityConfig(cfg, spec)
	return cfg, nil
}

func buildThinkingConfig(spec SessionSpec) (*genai.ThinkingConfig, error) {
	rawLevel := strings.TrimSpace(spec.ThinkingLevel)
	if spec.ThinkingBudget != nil && rawLevel != "" {
		return nil, errors.New("thinkingBudget and thinkingLevel are mutually exclusive")
	}
	if spec.ThinkingBudget != nil && *spec.ThinkingBudget < 0 {
		return nil, fmt.Errorf("thinkingBudget must be >= 0 (got %d)", *spec.ThinkingBudget)
	}

	var level genai.ThinkingLevel
	if rawLevel != "" {
		switch strings.ToUpper(rawLevel) {
		case string(genai.ThinkingLevelMinimal):
			level = genai.ThinkingLevelMinimal
		case string(genai.ThinkingLevelLow):
			level = genai.ThinkingLevelLow
		case string(genai.ThinkingLevelMedium):
			level = genai.ThinkingLevelMedium
		case string(genai.ThinkingLevelHigh):
			level = genai.ThinkingLevelHigh
		default:
			return nil, fmt.Errorf("invalid thinkingLevel %q (want MINIMAL, LOW, MEDIUM, or HIGH)", TruncateRunes(rawLevel, MaxLoggedValueRunes))
		}
	}

	if level != "" && (strings.TrimSpace(spec.Model) != "" || spec.Backend != genai.BackendUnspecified) &&
		!SupportsThinkingLevel(spec.Model, DefaultModelForBackend(spec.Backend)) {
		slog.Warn("ignoring thinkingLevel: unsupported on model",
			"model", spec.Model, "backend", spec.Backend, "thinkingLevel", level)
		level = ""
	}

	if spec.ThinkingBudget == nil && level == "" && spec.IncludeThoughts == nil {
		return nil, nil
	}

	cfg := &genai.ThinkingConfig{
		ThinkingLevel: level,
	}
	if spec.ThinkingBudget != nil {
		budget := *spec.ThinkingBudget
		cfg.ThinkingBudget = &budget
	}
	if spec.IncludeThoughts != nil {
		cfg.IncludeThoughts = *spec.IncludeThoughts
	}
	return cfg, nil
}

func buildSessionResumptionConfig(spec SessionSpec) *genai.SessionResumptionConfig {
	enabled := spec.SessionResumption != nil && *spec.SessionResumption
	handle := strings.TrimSpace(spec.ResumptionHandle)
	transparent := spec.ResumptionTransparent != nil && *spec.ResumptionTransparent
	if transparent && spec.Backend == genai.BackendGeminiAPI {
		slog.Warn("ignoring resumptionTransparent: unsupported on Gemini Developer API (requires Vertex AI / Gemini Enterprise Agent Platform)",
			"model", spec.Model, "backend", spec.Backend)
		transparent = false
		if spec.SessionResumption == nil {
			enabled = true
		}
	}
	if !enabled && handle == "" && !transparent {
		return nil
	}
	return &genai.SessionResumptionConfig{
		Handle:      handle,
		Transparent: transparent,
	}
}

func inferAvatarType(avatarData string) string {
	if strings.HasPrefix(strings.TrimSpace(avatarData), "data:") {
		return "custom"
	}
	return "preset"
}

func buildAvatarConfig(spec SessionSpec) (*genai.AvatarConfig, error) {
	avatarType := strings.ToLower(strings.TrimSpace(spec.AvatarType))
	data := strings.TrimSpace(spec.AvatarData)
	if avatarType == "" {
		avatarType = inferAvatarType(data)
	}

	var cfg *genai.AvatarConfig
	switch avatarType {
	case "preset":
		if !ValidPresetName(data) {
			return nil, fmt.Errorf("invalid preset avatar name %q", TruncateRunes(data, MaxLoggedValueRunes))
		}
		if IsPrebuiltVoice(data) && !IsPresetAvatar(data) {
			return nil, fmt.Errorf("preset avatar %q is a voiceName, not an avatar preset (use Kira, Jay, Ingrid, Paul, Vera, Sam, Ben, Kai, Leo, Carmen, or Piper)", data)
		}
		cfg = &genai.AvatarConfig{AvatarName: data}
	case "custom":
		mimeType, imgBytes, err := ParseImageDataURL(data, AvatarImageMIMETypes)
		if err != nil {
			return nil, fmt.Errorf("invalid custom avatar image: %w", err)
		}
		checkDims := spec.ValidateAvatarDimensions == nil || *spec.ValidateAvatarDimensions
		if checkDims {
			w, h, dimErr := ParseImageDimensions(imgBytes)
			if dimErr != nil {
				return nil, fmt.Errorf("invalid custom avatar image: %w", dimErr)
			}
			if err := ValidateCustomAvatarDimensions(w, h); err != nil {
				return nil, err
			}
		}
		cfg = &genai.AvatarConfig{
			CustomizedAvatar: &genai.CustomizedAvatar{
				ImageMIMEType: mimeType,
				ImageData:     imgBytes,
			},
		}
	default:
		return nil, fmt.Errorf("unknown avatarType %q (want \"preset\" or \"custom\")", TruncateRunes(spec.AvatarType, MaxLoggedValueRunes))
	}

	if spec.VideoBitrateBps != nil && *spec.VideoBitrateBps > 0 {
		cfg.VideoBitrateBps = spec.VideoBitrateBps
	}
	if spec.AudioBitrateBps != nil && *spec.AudioBitrateBps > 0 {
		cfg.AudioBitrateBps = spec.AudioBitrateBps
	}
	return cfg, nil
}

func buildVoiceConfig(spec SessionSpec) (*genai.VoiceConfig, error) {
	if spec.ReplicatedVoice != nil {
		return &genai.VoiceConfig{
			ReplicatedVoiceConfig: spec.ReplicatedVoice,
		}, nil
	}
	voice := strings.TrimSpace(spec.VoiceName)
	if voice != "" && IsPresetAvatar(voice) && !IsPrebuiltVoice(voice) {
		return nil, fmt.Errorf("voiceName %q is an avatar preset, not a prebuilt voice (use Puck, Kore, Charon, Aoede, Fenrir, Orus, Zephyr, etc.)", voice)
	}
	if voice != "" && !ValidPresetName(voice) {
		slog.Warn("ignoring invalid voiceName; using server default voice", "value", TruncateRunes(voice, MaxLoggedValueRunes))
		voice = ""
	}
	if voice == "" && spec.Mode == ModeAvatar {
		voice = DefaultVoiceForAvatar(spec.AvatarData)
	}
	return &genai.VoiceConfig{
		PrebuiltVoiceConfig: &genai.PrebuiltVoiceConfig{VoiceName: voice},
	}, nil
}

func resolveLanguageCode(requested string) string {
	code := strings.TrimSpace(requested)
	if code != "" && !ValidLanguageCode(code) {
		slog.Warn("ignoring invalid languageCode", "value", TruncateRunes(code, MaxLoggedValueRunes))
		code = ""
	}
	if code == "" {
		return "en-US"
	}
	return code
}

func cleanAdaptationPhrases(phrases []string) []string {
	var cleaned []string
	for _, phrase := range phrases {
		if len(cleaned) == MaxAdaptationPhrases {
			slog.Warn("ignoring extra adaptationPhrases", "max", MaxAdaptationPhrases)
			break
		}
		if trimmed := TruncateRunes(strings.TrimSpace(phrase), MaxAdaptationPhraseLen); trimmed != "" {
			cleaned = append(cleaned, trimmed)
		}
	}
	return cleaned
}

func buildSystemInstruction(spec SessionSpec) string {
	instruction := TruncateRunes(strings.TrimSpace(spec.SystemInstruction), MaxSystemInstructionChars)
	if instruction == "" {
		instruction = "You are a helpful AI assistant."
	}
	if grounding := strings.TrimSpace(spec.GroundingContext); grounding != "" {
		instruction += "\n\nUse the following reference material to answer questions when it's relevant:\n" +
			TruncateRunes(grounding, MaxGroundingContextChars)
	}
	return instruction
}

func dedupeFunctionDeclarations(groups ...[]*genai.FunctionDeclaration) []*genai.FunctionDeclaration {
	seen := make(map[string]struct{})
	var decls []*genai.FunctionDeclaration
	for _, group := range groups {
		for _, d := range group {
			if d == nil || d.Name == "" {
				continue
			}
			if _, dup := seen[d.Name]; dup {
				slog.Warn("ignoring duplicate tool declaration", "tool", TruncateRunes(d.Name, MaxLoggedValueRunes))
				continue
			}
			seen[d.Name] = struct{}{}
			decls = append(decls, d)
		}
	}
	return decls
}

func buildToolsConfig(spec SessionSpec) []*genai.Tool {
	includeSearch := spec.EnableGoogleSearch != nil && *spec.EnableGoogleSearch
	allowTools := spec.EnableToolCalling == nil || *spec.EnableToolCalling

	var decls []*genai.FunctionDeclaration
	if allowTools {
		decls = dedupeFunctionDeclarations(spec.ServerDeclarations, spec.PageDeclarations)
	}
	if !includeSearch && len(decls) == 0 {
		return nil
	}
	tool := &genai.Tool{}
	if includeSearch {
		tool.GoogleSearch = &genai.GoogleSearch{}
	}
	if len(decls) > 0 {
		tool.FunctionDeclarations = decls
	}
	return []*genai.Tool{tool}
}

func applySamplingConfig(cfg *genai.LiveConnectConfig, spec SessionSpec) {
	cfg.Temperature = clampFloatOption("temperature (want 0..2)", spec.Temperature, 0, 2)
	cfg.TopP = clampFloatOption("topP (want 0..1)", spec.TopP, 0, 1)
	cfg.TopK = clampFloatOption("topK (want 1..1000)", spec.TopK, 1, 1000)
	if spec.MaxOutputTokens > 0 {
		cfg.MaxOutputTokens = spec.MaxOutputTokens
	}
}

func clampFloatOption(label string, v *float32, lo, hi float32) *float32 {
	if v == nil {
		return nil
	}
	if InRange(v, lo, hi) {
		return v
	}
	slog.Warn("ignoring out-of-range "+label, "value", *v)
	return nil
}

func applyProactivityConfig(cfg *genai.LiveConnectConfig, spec SessionSpec) {
	if spec.ProactiveAudio == nil || !*spec.ProactiveAudio {
		return
	}
	if !SupportsProactiveAudio(spec.Model, DefaultModelForBackend(spec.Backend)) {
		slog.Warn("ignoring proactiveAudio: unsupported on model", "model", spec.Model)
		return
	}
	proactive := true
	cfg.Proactivity = &genai.ProactivityConfig{ProactiveAudio: &proactive}
}

func buildCompressionConfig(spec SessionSpec) *genai.ContextWindowCompressionConfig {
	if spec.ContextWindowCompression != nil && !*spec.ContextWindowCompression {
		return nil
	}
	if (spec.ContextWindowCompression == nil || !*spec.ContextWindowCompression) && spec.CompressionTriggerTokens <= 0 {
		return nil
	}
	compression := &genai.ContextWindowCompressionConfig{
		SlidingWindow: &genai.SlidingWindow{},
	}
	if spec.CompressionTriggerTokens > 0 {
		trigger := spec.CompressionTriggerTokens
		compression.TriggerTokens = &trigger
	}
	return compression
}

func buildRealtimeInputConfig(spec SessionSpec) *genai.RealtimeInputConfig {
	startSens := resolveStartSensitivity(spec.StartOfSpeechSensitivity)
	endSens := resolveEndSensitivity(spec.EndOfSpeechSensitivity)

	var detection *genai.AutomaticActivityDetection
	if spec.SilenceDurationMs > 0 || spec.PrefixPaddingMs > 0 || startSens != "" || endSens != "" {
		detection = &genai.AutomaticActivityDetection{
			StartOfSpeechSensitivity: startSens,
			EndOfSpeechSensitivity:   endSens,
		}
		if spec.SilenceDurationMs > 0 {
			silence := spec.SilenceDurationMs
			detection.SilenceDurationMs = &silence
		}
		if spec.PrefixPaddingMs > 0 {
			prefix := spec.PrefixPaddingMs
			detection.PrefixPaddingMs = &prefix
		}
	}

	activityHandling := resolveActivityHandling(spec.ActivityHandling)
	turnCoverage := resolveTurnCoverage(spec)
	if detection == nil && activityHandling == "" && turnCoverage == "" {
		return nil
	}
	return &genai.RealtimeInputConfig{
		AutomaticActivityDetection: detection,
		ActivityHandling:           activityHandling,
		TurnCoverage:               turnCoverage,
	}
}

func resolveTurnCoverage(spec SessionSpec) genai.TurnCoverage {
	normalized := strings.ToUpper(strings.TrimSpace(spec.TurnCoverage))
	if normalized == "" {
		return ""
	}
	if !ValidTurnCoverage[normalized] {
		slog.Warn("ignoring unknown turnCoverage", "value", TruncateRunes(spec.TurnCoverage, MaxLoggedValueRunes))
		return ""
	}
	tc := genai.TurnCoverage(normalized)
	if tc == genai.TurnCoverageTurnIncludesAudioActivityAndAllVideo {
		if spec.Backend == genai.BackendVertexAI || (spec.Backend == genai.BackendUnspecified && spec.Mode == ModeAvatar) {
			slog.Warn("ignoring turnCoverage=TURN_INCLUDES_AUDIO_ACTIVITY_AND_ALL_VIDEO: unsupported on Vertex AI v1beta1 (requires Gemini Developer API v1beta)",
				"model", spec.Model, "backend", spec.Backend)
			return ""
		}
	}
	return tc
}

func resolveMediaResolution(raw string) genai.MediaResolution {
	normalized := strings.ToUpper(strings.TrimSpace(raw))
	if normalized == "" {
		return ""
	}
	switch normalized {
	case "LOW":
		normalized = string(genai.MediaResolutionLow)
	case "MEDIUM":
		normalized = string(genai.MediaResolutionMedium)
	case "HIGH":
		normalized = string(genai.MediaResolutionHigh)
	}
	if ValidMediaResolution[normalized] {
		return genai.MediaResolution(normalized)
	}
	slog.Warn("ignoring unknown mediaResolution", "value", TruncateRunes(raw, MaxLoggedValueRunes))
	return ""
}

func resolveStartSensitivity(raw string) genai.StartSensitivity {
	normalized := strings.ToUpper(strings.TrimSpace(raw))
	if normalized == "" {
		return ""
	}
	if ValidStartSensitivity[normalized] {
		return genai.StartSensitivity(normalized)
	}
	slog.Warn("ignoring unknown startOfSpeechSensitivity", "value", TruncateRunes(raw, MaxLoggedValueRunes))
	return ""
}

func resolveEndSensitivity(raw string) genai.EndSensitivity {
	normalized := strings.ToUpper(strings.TrimSpace(raw))
	if normalized == "" {
		return ""
	}
	if ValidEndSensitivity[normalized] {
		return genai.EndSensitivity(normalized)
	}
	slog.Warn("ignoring unknown endOfSpeechSensitivity", "value", TruncateRunes(raw, MaxLoggedValueRunes))
	return ""
}

func resolveActivityHandling(raw string) genai.ActivityHandling {
	normalized := strings.ToUpper(strings.TrimSpace(raw))
	if normalized == "" {
		return ""
	}
	if ValidActivityHandling[normalized] {
		return genai.ActivityHandling(normalized)
	}
	slog.Warn("ignoring unknown activityHandling", "value", TruncateRunes(raw, MaxLoggedValueRunes))
	return ""
}
