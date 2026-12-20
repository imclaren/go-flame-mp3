// SPDX-License-Identifier: LGPL-2.0-or-later
// Go port of Granule, FLAME and LAME, modified 2026-12-20. See NOTICE.md.

package flame

import "errors"

// SamplesPerFrame is the number of samples per channel in one MP3 frame.
const SamplesPerFrame = 1152

var bitrates = [14]int{32, 40, 48, 56, 64, 80, 96, 112, 128, 160, 192, 224, 256, 320}

// Channels is the channel layout of both the input and the MP3 stream. Its
// value is the number of interleaved samples per sample time.
type Channels int

const (
	// Mono has one sample per sample time.
	Mono Channels = 1
	// Stereo has interleaved left and right samples, with left first.
	Stereo Channels = 2
)

var (
	// ErrSampleRate reports an unsupported input or output sample rate.
	ErrSampleRate = errors.New("flame: expected 44100 or 48000 Hz output and at least 44100 Hz input")
	// ErrChannels reports a channel count other than one or two.
	ErrChannels = errors.New("flame: expected one or two channels")
	// ErrBitrate reports a bitrate that is unavailable for the channel count.
	ErrBitrate = errors.New("flame: expected an MPEG-1 Layer III bitrate up to 160 kbit/s per channel")
)

// Config holds the settings of one constant-bitrate stream. Create it with
// NewConfig or ConfigForInput, because the zero value is not valid.
type Config struct {
	sampleRate int
	inputRate  int
	channels   Channels
	kbps       int
}

// NewConfig selects an output rate of 44100 or 48000 Hz and a total bitrate
// in kbit/s. The input must have the same sample rate. Mono accepts 32, 40,
// 48, 56, 64, 80, 96, 112, 128 and 160 kbit/s. Stereo also accepts 192, 224,
// 256 and 320 kbit/s.
func NewConfig(sampleRate int, channels Channels, kbps int) (Config, error) {
	if sampleRate != 44100 && sampleRate != 48000 {
		return Config{}, ErrSampleRate
	}
	if channels != Mono && channels != Stereo {
		return Config{}, ErrChannels
	}
	if bitrateIndex(kbps) == 0 || (channels == Mono && kbps > 160) {
		return Config{}, ErrBitrate
	}
	return Config{sampleRate, sampleRate, channels, kbps}, nil
}

// ConfigForInput selects the output rate for input at 44100 Hz or above.
// Multiples of 44100 Hz and rates below 48000 Hz give 44100 Hz. All other
// rates give 48000 Hz. The encoder converts the sample rate by itself.
func ConfigForInput(inputRate int, channels Channels, kbps int) (Config, error) {
	if inputRate < 44100 || inputRate > 1<<31-1 {
		return Config{}, ErrSampleRate
	}
	rate := 48000
	if inputRate < 48000 || inputRate%44100 == 0 {
		rate = 44100
	}
	c, err := NewConfig(rate, channels, kbps)
	if err == nil {
		c.inputRate = inputRate
	}
	return c, err
}

// InputSampleRate returns the sample rate of the input in Hz.
func (c Config) InputSampleRate() int { return c.inputRate }

// SampleRate returns the sample rate of the MP3 stream in Hz.
func (c Config) SampleRate() int { return c.sampleRate }

// Channels returns the channel layout.
func (c Config) Channels() Channels { return c.channels }

// Kbps returns the total bitrate in kbit/s across all channels.
func (c Config) Kbps() int { return c.kbps }

// FrameBytes returns the size of a frame without the optional padding byte.
func (c Config) FrameBytes() int { return 144000 * c.kbps / c.sampleRate }

func (c Config) perChannel() int { return c.kbps / int(c.channels) }

func (c Config) highProfile() bool {
	return c.channels == Stereo && (c.kbps == 64 || c.kbps == 80)
}

// bitrateIndex returns the index used in the frame header, or 0.
func bitrateIndex(kbps int) int {
	for i, b := range bitrates {
		if b == kbps {
			return i + 1
		}
	}
	return 0
}

type blockType uint8

const (
	blockLong blockType = iota
	blockStart
	blockShort
	blockStop
)

const (
	linesPerGranule = 576
	maxBands        = 39
)

var (
	long44  = []int{0, 4, 8, 12, 16, 20, 24, 30, 36, 44, 52, 62, 74, 90, 110, 134, 162, 196, 238, 288, 342, 418, 576}
	short44 = []int{0, 4, 8, 12, 16, 22, 30, 40, 52, 66, 84, 106, 136, 192}
	long48  = []int{0, 4, 8, 12, 16, 20, 24, 30, 36, 42, 50, 60, 72, 88, 106, 128, 156, 190, 230, 276, 330, 384, 576}
	short48 = []int{0, 4, 8, 12, 16, 22, 28, 38, 50, 64, 80, 100, 126, 192}
)

// bandEdges returns the scalefactor band boundaries of one long window, or
// of one of the three short windows.
func (c Config) bandEdges(short bool) []int {
	switch {
	case c.sampleRate == 44100 && short:
		return short44
	case c.sampleRate == 44100:
		return long44
	case short:
		return short48
	default:
		return long48
	}
}
