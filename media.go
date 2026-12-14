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
	"encoding/binary"
	"fmt"
	"image"
	_ "image/jpeg" // Register JPEG header decoder for ParseImageDimensions.
	_ "image/png"  // Register PNG header decoder for ParseImageDimensions.
	"slices"
	"strings"
)

// DefaultVideoCodecs is the baseline H.264 + AAC codec string emitted by
// Gemini Live avatar fMP4 streams when avcC metadata is absent.
const DefaultVideoCodecs = "avc1.42C020, mp4a.40.2"

// Minimum custom avatar reference dimensions enforced by Gemini 3.8 Live.
const (
	MinAvatarShortSide = 704
	MinAvatarLongSide  = 1280
)

// SniffedMediaInfo holds container brand, codec strings, and coded dimensions
// parsed from an ISO BMFF fragmented MP4 chunk.
type SniffedMediaInfo struct {
	MajorBrand       string
	CompatibleBrands []string
	Codecs           []string
	SuggestedMime    string
	Width, Height    int
}

// SniffMP4 inspects raw fMP4 bytes (ftyp/moov/stsd/avc1/avcC) to extract codec
// strings and coded dimensions for browser MSE SourceBuffer initialization.
func SniffMP4(data []byte) SniffedMediaInfo {
	info := SniffedMediaInfo{}
	if len(data) < 8 {
		return info
	}

	for offset := 0; len(data)-offset >= 8; {
		rem := len(data) - offset
		boxSize := binary.BigEndian.Uint32(data[offset : offset+4])
		boxType := data[offset+4 : offset+8]

		payloadStart := offset + 8
		var nextOffset int

		if boxSize == 0 {
			nextOffset = len(data)
		} else if boxSize == 1 {
			if rem < 16 {
				break
			}
			extSize := binary.BigEndian.Uint64(data[offset+8 : offset+16])
			if extSize < 16 || extSize > uint64(rem) {
				break
			}
			payloadStart = offset + 16
			nextOffset = offset + int(extSize)
		} else {
			if boxSize < 8 || uint64(boxSize) > uint64(rem) {
				break
			}
			nextOffset = offset + int(boxSize)
		}

		switch string(boxType) {
		case "ftyp":
			parseFtyp(data[payloadStart:nextOffset], &info)
		case "moov", "trak", "mdia", "minf", "stbl", "stsd":
			parseRecursiveBoxes(data[payloadStart:nextOffset], &info)
		}

		offset = nextOffset
	}

	if len(info.Codecs) > 0 {
		info.SuggestedMime = fmt.Sprintf("video/mp4; codecs=%q", strings.Join(info.Codecs, ", "))
		return info
	}
	if info.MajorBrand != "" {
		info.SuggestedMime = "video/mp4"
	}
	return info
}

// ParseAvc1Dimensions extracts coded width and height from an ISO/IEC 14496-12
// avc1 VisualSampleEntry payload.
func ParseAvc1Dimensions(payload []byte) (width, height int, ok bool) {
	idx := bytes.Index(payload, []byte("avc1"))
	if idx == -1 {
		return 0, 0, false
	}
	widthOff := idx + 4 + 6 + 2 + 2 + 2 + 12
	if widthOff+4 > len(payload) {
		return 0, 0, false
	}
	w := binary.BigEndian.Uint16(payload[widthOff : widthOff+2])
	h := binary.BigEndian.Uint16(payload[widthOff+2 : widthOff+4])
	if w == 0 || h == 0 {
		return 0, 0, false
	}
	return int(w), int(h), true
}

// ParseImageDimensions decodes only the PNG or JPEG header from data to read
// its width and height without allocating pixel buffers.
func ParseImageDimensions(data []byte) (width, height int, err error) {
	cfg, _, err := image.DecodeConfig(bytes.NewReader(data))
	if err != nil {
		return 0, 0, fmt.Errorf("decoding image header: %w", err)
	}
	return cfg.Width, cfg.Height, nil
}

// ValidateCustomAvatarDimensions checks that width and height meet Gemini Live
// CustomizedAvatar portrait (704x1280+) or landscape (1280x704+) requirements
// and are non-square (square images such as 1024x1024 fail upstream with 1007).
func ValidateCustomAvatarDimensions(width, height int) error {
	if width <= 0 || height <= 0 {
		return fmt.Errorf("invalid image dimensions %dx%d", width, height)
	}
	if width == height {
		return fmt.Errorf("custom avatar image cannot be square (%dx%d); use portrait (>=704x1280) or landscape (>=1280x704)", width, height)
	}
	if height > width {
		if width < MinAvatarShortSide || height < MinAvatarLongSide {
			return fmt.Errorf("portrait custom avatar (%dx%d) is below minimum %dx%d", width, height, MinAvatarShortSide, MinAvatarLongSide)
		}
		return nil
	}
	if width < MinAvatarLongSide || height < MinAvatarShortSide {
		return fmt.Errorf("landscape custom avatar (%dx%d) is below minimum %dx%d", width, height, MinAvatarLongSide, MinAvatarShortSide)
	}
	return nil
}

func parseFtyp(payload []byte, info *SniffedMediaInfo) {
	if len(payload) < 8 {
		return
	}
	info.MajorBrand = string(payload[0:4])
	for i := 8; i+4 <= len(payload); i += 4 {
		info.CompatibleBrands = append(info.CompatibleBrands, string(payload[i:i+4]))
	}
}

func parseRecursiveBoxes(payload []byte, info *SniffedMediaInfo) {
	if bytes.Contains(payload, []byte("avc1")) {
		addCodec(info, parseAvc1Codec(payload))
		if w, h, ok := ParseAvc1Dimensions(payload); ok {
			info.Width, info.Height = w, h
		}
	}
	if bytes.Contains(payload, []byte("hvc1")) || bytes.Contains(payload, []byte("hev1")) {
		addCodec(info, "hvc1.1.6.L93.B0")
	}
	if bytes.Contains(payload, []byte("mp4a")) {
		addCodec(info, "mp4a.40.2")
	}
	if bytes.Contains(payload, []byte("Opus")) {
		addCodec(info, "opus")
	}
	if bytes.Contains(payload, []byte("vp09")) {
		addCodec(info, "vp09.00.41.08")
	}
}

func parseAvc1Codec(payload []byte) string {
	idx := bytes.Index(payload, []byte("avcC"))
	if idx != -1 && idx+7 < len(payload) {
		return fmt.Sprintf("avc1.%02X%02X%02X", payload[idx+5], payload[idx+6], payload[idx+7])
	}
	return "avc1.42C020"
}

func addCodec(info *SniffedMediaInfo, codec string) {
	if slices.Contains(info.Codecs, codec) {
		return
	}
	info.Codecs = append(info.Codecs, codec)
}
