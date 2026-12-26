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
	"log/slog"
	"strings"
	"testing"
)

func TestValidRealtimeAudioMIME(t *testing.T) {
	exactMax := "audio/pcm;rate=16000;" + strings.Repeat("a", MaxRealtimeAudioMIMELen-len("audio/pcm;rate=16000;"))
	overMax := exactMax + "a"
	overMaxPadded := strings.Repeat(" ", MaxRealtimeAudioMIMELen-len("audio/pcm")+1) + "audio/pcm"

	tests := []struct {
		name string
		in   string
		want bool
	}{
		{name: "lowercase_with_rate", in: "audio/pcm;rate=16000", want: true},
		{name: "mixed_case_with_rate", in: "Audio/PCM;RaTe=24000", want: true},
		{name: "uppercase_with_rate", in: "AUDIO/PCM;RATE=48000", want: true},
		{name: "whitespace_padded", in: "  audio/pcm;rate=16000  ", want: true},
		{name: "whitespace_padded_mixed_case", in: "\tAUDIO/PCM;Rate=16000\n", want: true},
		{name: "parameterless", in: "audio/pcm", want: true},
		{name: "parameterless_uppercase", in: "AUDIO/PCM", want: true},
		{name: "parameterless_trailing_semicolon", in: "audio/pcm;", want: true},
		{name: "parameterless_trailing_semicolon_space", in: "audio/pcm; ", want: true},
		{name: "multi_param_rate_middle", in: "audio/pcm;channels=1;rate=16000;bits=16", want: true},
		{name: "multi_param_comma_delimiter", in: "audio/pcm;rate=24000,channels=1", want: true},
		{name: "multi_param_space_delimiter", in: "audio/pcm; rate=16000 channels=1", want: true},
		{name: "exact_max_length", in: exactMax, want: true},
		{name: "over_max_length", in: overMax, want: false},
		{name: "over_max_length_padded", in: overMaxPadded, want: false},
		{name: "empty", in: "", want: false},
		{name: "wrong_media_type", in: "audio/ogg;rate=16000", want: false},
		{name: "space_before_semicolon", in: "audio/pcm ;rate=16000", want: false},
		{name: "missing_rate_param", in: "audio/pcm;channels=1", want: false},
		{name: "empty_rate_value", in: "audio/pcm;rate=", want: false},
		{name: "space_after_equals", in: "audio/pcm;rate= 16000", want: false},
		{name: "zero_rate", in: "audio/pcm;rate=0", want: false},
		{name: "negative_rate", in: "audio/pcm;rate=-16000", want: false},
		{name: "non_numeric_rate", in: "audio/pcm;rate=abc", want: false},
		{name: "trailing_non_digits", in: "audio/pcm;rate=16000hz", want: false},
		{name: "overflow_rate", in: "audio/pcm;rate=999999999999999999999999", want: false},
		{name: "non_ascii_before_rate", in: "audio/pcm;tag=\u0130\u00e9;rate=16000", want: true},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := ValidRealtimeAudioMIME(tc.in); got != tc.want {
				t.Errorf("ValidRealtimeAudioMIME(%q) = %v, want %v", tc.in, got, tc.want)
			}
		})
	}
}

func TestParsePCMSampleRate(t *testing.T) {
	tests := []struct {
		name string
		in   string
		want int
	}{
		{name: "lowercase", in: "audio/pcm;rate=16000", want: 16000},
		{name: "mixed_case", in: "Audio/PCM;RaTe=24000", want: 24000},
		{name: "uppercase", in: "AUDIO/PCM;RATE=48000", want: 48000},
		{name: "whitespace_padded", in: "  audio/pcm;rate=16000  ", want: 16000},
		{name: "params_only", in: "rate=16000", want: 16000},
		{name: "multi_param_semicolon", in: "audio/pcm;channels=1;rate=24000;bits=16", want: 24000},
		{name: "multi_param_comma", in: "audio/pcm;rate=8000,channels=1", want: 8000},
		{name: "multi_param_space", in: "audio/pcm; rate=44100 extra", want: 44100},
		{name: "non_ascii_prefix_length_changing_case", in: "audio/pcm;\u0130\u0130\u0130;rate=16000", want: 16000},
		{name: "non_ascii_emoji_before_rate", in: "audio/pcm;\U0001f3b5;RATE=22050", want: 22050},
		{name: "parameterless", in: "audio/pcm", want: 0},
		{name: "empty", in: "", want: 0},
		{name: "short_input", in: "rate", want: 0},
		{name: "missing_rate", in: "audio/pcm;channels=1", want: 0},
		{name: "empty_rate", in: "audio/pcm;rate=", want: 0},
		{name: "empty_rate_before_semicolon", in: "audio/pcm;rate=;channels=1", want: 0},
		{name: "space_after_equals", in: "audio/pcm;rate= 16000", want: 0},
		{name: "zero_rate", in: "audio/pcm;rate=0", want: 0},
		{name: "negative_rate", in: "audio/pcm;rate=-16000", want: 0},
		{name: "non_numeric", in: "audio/pcm;rate=abc", want: 0},
		{name: "trailing_non_digits", in: "audio/pcm;rate=16000hz", want: 0},
		{name: "overflow", in: "audio/pcm;rate=999999999999999999999999", want: 0},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := ParsePCMSampleRate(tc.in); got != tc.want {
				t.Errorf("ParsePCMSampleRate(%q) = %d, want %d", tc.in, got, tc.want)
			}
		})
	}
}

func TestRealtimeAudioMIME_ZeroAllocs(t *testing.T) {
	inputs := []string{
		"audio/pcm;rate=16000",
		"Audio/PCM;RaTe=24000",
		"  AUDIO/PCM;channels=1;RATE=48000;bits=16  ",
		"audio/pcm",
		"audio/pcm;rate=0",
	}

	for _, in := range inputs {
		allocs := testing.AllocsPerRun(1000, func() {
			_ = ValidRealtimeAudioMIME(in)
		})
		if allocs > 0 {
			t.Errorf("ValidRealtimeAudioMIME(%q) allocated %.2f times/op, want 0", in, allocs)
		}

		allocs = testing.AllocsPerRun(1000, func() {
			_ = ParsePCMSampleRate(in)
		})
		if allocs > 0 {
			t.Errorf("ParsePCMSampleRate(%q) allocated %.2f times/op, want 0", in, allocs)
		}
	}
}

var (
	benchMIMEValid bool
	benchSampleHz  int
)

func BenchmarkValidRealtimeAudioMIME(b *testing.B) {
	cases := []struct {
		name string
		in   string
	}{
		{name: "lowercase", in: "audio/pcm;rate=16000"},
		{name: "mixed_case", in: "Audio/PCM;RaTe=24000"},
		{name: "parameterless", in: "audio/pcm"},
		{name: "multi_param", in: "audio/pcm;channels=1;rate=16000;bits=16"},
	}

	for _, tc := range cases {
		b.Run(tc.name, func(b *testing.B) {
			b.ReportAllocs()
			var ok bool
			for b.Loop() {
				ok = ValidRealtimeAudioMIME(tc.in)
			}
			benchMIMEValid = ok
		})
	}
}

func BenchmarkParsePCMSampleRate(b *testing.B) {
	cases := []struct {
		name string
		in   string
	}{
		{name: "lowercase", in: "audio/pcm;rate=16000"},
		{name: "mixed_case", in: "Audio/PCM;RaTe=24000"},
		{name: "multi_param", in: "audio/pcm;channels=1;rate=16000;bits=16"},
	}

	for _, tc := range cases {
		b.Run(tc.name, func(b *testing.B) {
			b.ReportAllocs()
			var rate int
			for b.Loop() {
				rate = ParsePCMSampleRate(tc.in)
			}
			benchSampleHz = rate
		})
	}
}

func TestTruncateRunes(t *testing.T) {
	tests := []struct {
		name string
		in   string
		max  int
		want string
	}{
		{name: "empty", in: "", max: 10, want: ""},
		{name: "zero_max", in: "hello", max: 0, want: ""},
		{name: "negative_max", in: "hello", max: -5, want: ""},
		{name: "short_ascii", in: "hello", max: 10, want: "hello"},
		{name: "exact_ascii", in: "hello", max: 5, want: "hello"},
		{name: "truncate_ascii", in: "hello world", max: 5, want: "hello"},
		{name: "multibyte_utf8", in: "héllo🎉world", max: 6, want: "héllo🎉"},
		{name: "huge_prefix_only", in: strings.Repeat("a", 1<<20), max: 12, want: strings.Repeat("a", 12)},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := TruncateRunes(tc.in, tc.max); got != tc.want {
				t.Errorf("TruncateRunes(%q, %d) = %q, want %q", TruncateRunes(tc.in, 20), tc.max, got, tc.want)
			}
		})
	}
}

func TestParseImageDataURL_TruncatesRejectedMIME(t *testing.T) {
	hugeMIME := "image/" + strings.Repeat("x", 65536)
	_, _, err := ParseImageDataURL("data:"+hugeMIME+";base64,AAAA", map[string]bool{"image/png": true})
	if err == nil {
		t.Fatal("ParseImageDataURL succeeded on disallowed MIME, want error")
	}
	if len(err.Error()) > MaxLoggedValueRunes+64 {
		t.Errorf("error message length = %d, want bounded near MaxLoggedValueRunes (%d)", len(err.Error()), MaxLoggedValueRunes)
	}
}

func TestResolveAllowed_TruncatesRejectedValue(t *testing.T) {
	var buf bytes.Buffer
	prev := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&buf, &slog.HandlerOptions{Level: slog.LevelWarn})))
	t.Cleanup(func() { slog.SetDefault(prev) })

	huge := strings.Repeat("z", 65536)
	got := ResolveAllowed("model", huge, DefaultModel, []string{DefaultModel})
	if got != DefaultModel {
		t.Fatalf("ResolveAllowed() = %q, want %q", got, DefaultModel)
	}
	if buf.Len() > MaxLoggedValueRunes+256 {
		t.Errorf("warning log length = %d bytes, want bounded near MaxLoggedValueRunes (%d)", buf.Len(), MaxLoggedValueRunes)
	}
}
