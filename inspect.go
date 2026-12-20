// SPDX-License-Identifier: LGPL-2.0-or-later
// Go port of Granule, FLAME and LAME, modified 2026-12-20. See NOTICE.md.

package flame

import (
	"encoding/binary"
	"fmt"
)

// StreamInfo summarizes a recording that Inspect has checked.
type StreamInfo struct {
	// Frames is the number of MP3 frames, with delay and padding included.
	Frames int
	// PaddedFrames is the number of frames with an extra byte.
	PaddedFrames int
	// MaxMainDataBegin is the largest reference into the bit reservoir, in
	// bytes.
	MaxMainDataBegin int
}

// FrameError describes the first structural problem in a recording.
type FrameError struct {
	// Offset is the position of the invalid frame in bytes.
	Offset int
	// Reason describes the failed check.
	Reason string
}

func (e *FrameError) Error() string {
	return fmt.Sprintf("flame: the MP3 stream is invalid at byte %d: %s", e.Offset, e.Reason)
}

// Inspect checks the frame boundaries, the headers and the reservoir offsets
// of a complete constant-bitrate stream without tags. It does not decode the
// audio. Any error has the type *FrameError.
func Inspect(c Config, data []byte) (StreamInfo, error) {
	var info StreamInfo
	if _, err := NewConfig(c.sampleRate, c.channels, c.kbps); err != nil {
		return info, &FrameError{0, "the configuration is not valid"}
	}
	if len(data) == 0 {
		return info, &FrameError{0, "the stream is empty"}
	}
	history := 0
	for offset := 0; offset < len(data); {
		fail := func(reason string) (StreamInfo, error) { return StreamInfo{}, &FrameError{offset, reason} }
		h := data[offset:]
		if len(h) < 4 {
			return fail("the header is incomplete")
		}
		if h[0] != 0xff || h[1]&0xfe != 0xfa {
			return fail("no MPEG-1 Layer III header was found")
		}
		if int(h[2]>>4) != bitrateIndex(c.kbps) {
			return fail("the bitrate does not match")
		}
		if [4]int{44100, 48000, 32000, 0}[h[2]>>2&3] != c.sampleRate {
			return fail("the sample rate does not match")
		}
		mono := h[3]>>6 == 3
		if mono != (c.channels == Mono) {
			return fail("the channel count does not match")
		}
		pad := int(h[2] >> 1 & 1)
		size := c.FrameBytes() + pad
		if len(h) < size {
			return fail("the frame is incomplete")
		}
		side := 4
		if h[1]&1 == 0 {
			side = 6 // A checksum follows the header.
		}
		back := int(binary.BigEndian.Uint16(h[side:]) >> 7)
		if back > history {
			return fail("the bit reservoir begins before the stream")
		}
		sideInfo := 32
		if mono {
			sideInfo = 17
		}
		history = min(back+size-side-sideInfo, maxReservoir)
		info.Frames++
		info.PaddedFrames += pad
		info.MaxMainDataBegin = max(info.MaxMainDataBegin, back)
		offset += size
	}
	return info, nil
}
