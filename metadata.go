// SPDX-License-Identifier: LGPL-2.0-or-later
// Go port of Granule, FLAME and LAME, modified 2026-12-20. See NOTICE.md.

package flame

import (
	"encoding/binary"
	"errors"
	"math"
	"math/bits"
	"strings"
	"unicode/utf8"
)

// Tags holds the text fields of an ID3v2.4 tag. Empty fields are omitted.
type Tags struct {
	Title  string
	Artist string
	Album  string
	// Track is a number, optionally followed by a slash and the total.
	Track string
	// Year has four digits.
	Year  string
	Genre string
}

func synchsafe(n int) []byte {
	return []byte{byte(n >> 21 & 127), byte(n >> 14 & 127), byte(n >> 7 & 127), byte(n & 127)}
}

// ID3v2 returns the encoded tag, or nil when all fields are empty. Write it
// before all other data. It rejects text that is not UTF-8 or that contains
// a null character, a year without four digits, and tags above 256 MiB.
func (t Tags) ID3v2() ([]byte, error) {
	if t.Year != "" && (len(t.Year) != 4 || strings.Trim(t.Year, "0123456789") != "") {
		return nil, errors.New("flame: the year must have four digits")
	}
	var body []byte
	for _, f := range [...]struct{ id, value string }{
		{"TIT2", t.Title}, {"TPE1", t.Artist}, {"TALB", t.Album},
		{"TRCK", t.Track}, {"TDRC", t.Year}, {"TCON", t.Genre},
	} {
		if f.value == "" {
			continue
		}
		if !utf8.ValidString(f.value) || strings.Contains(f.value, "\x00") {
			return nil, errors.New("flame: tag text must be UTF-8 without null characters")
		}
		if len(f.value) > 1<<28-1-11-len(body) {
			return nil, errors.New("flame: the tag is larger than ID3v2 allows")
		}
		body = append(body, f.id...)
		body = append(body, synchsafe(1+len(f.value))...)
		body = append(body, 0, 0, 3) // no flags, UTF-8
		body = append(body, f.value...)
	}
	if body == nil {
		return nil, nil
	}
	tag := append([]byte("ID3\x04\x00\x00"), synchsafe(len(body))...)
	return append(tag, body...), nil
}

// GaplessFrame returns an Info frame that tells players how many samples to
// remove at both ends. Write it once, after any ID3 tag and before the output
// of the encoder. The argument counts the input samples of one channel before
// any conversion of the sample rate. The size of the frame depends only on
// the configuration, so a caller that does not know the length yet can write
// a frame for one sample and replace it later. Inspect does not accept this
// frame.
func GaplessFrame(c Config, inputSamples uint64) ([]byte, error) {
	if _, err := NewConfig(c.sampleRate, c.channels, c.kbps); err != nil {
		return nil, err
	}
	if inputSamples == 0 {
		return nil, errors.New("flame: gapless metadata requires audio")
	}
	tooLong := errors.New("flame: the stream exceeds the 4 GiB limit of the Info frame")
	hz, in := uint64(c.sampleRate), uint64(c.inputRate)
	hi, lo := bits.Mul64(inputSamples, hz)
	if hi >= in {
		return nil, tooLong
	}
	samples, rest := bits.Div64(hi, lo, in)
	if samples > 1<<40 {
		return nil, tooLong
	}
	if rest != 0 {
		samples++
	}
	frames := (samples+SamplesPerFrame-1)/SamplesPerFrame + 1
	padding := frames*SamplesPerFrame - samples - 576

	// The fields do not fit in the smallest frames. A header of 192 bytes
	// could make a short 48 kHz stream look like an MPEG transport stream.
	rate := max(c.kbps, 80)
	size := 144000 * rate / c.sampleRate
	// The first audio frame has no padding byte, as in the reservoir.
	fraction := uint64(144000 * c.kbps % c.sampleRate)
	extra := ((frames-1)*fraction + hz - 1) / hz
	total := frames*uint64(c.FrameBytes()) + extra + uint64(size)
	if total > math.MaxUint32 {
		return nil, tooLong
	}
	tag := make([]byte, size)
	copy(tag, []byte{0xff, 0xfb, byte(bitrateIndex(rate) << 4), 0})
	if c.sampleRate == 48000 {
		tag[2] |= 4
	}
	if c.channels == Mono {
		tag[3] = 0xc0
	}
	offset := c.sideBytes()
	info := tag[offset:]
	copy(info, "Info")
	info[7] = 15 // frame count, stream size, seek table and quality
	binary.BigEndian.PutUint32(info[8:], uint32(frames))
	binary.BigEndian.PutUint32(info[12:], uint32(total))
	for i := range 100 {
		info[16+i] = byte(256 * i / 100)
	}
	// Players recognize the delay and the padding by the LAME prefix.
	ext := info[120:156]
	copy(ext, "LAMEGran.")
	ext[9] = 1 // constant bitrate
	ext[20] = byte(min(c.kbps, 255))
	delay := 576<<12 | uint32(padding)
	ext[21], ext[22], ext[23] = byte(delay>>16), byte(delay>>8), byte(delay)
	binary.BigEndian.PutUint32(ext[28:], uint32(total))
	binary.BigEndian.PutUint16(ext[34:], crc16(tag[:offset+154]))
	return tag, nil
}

func crc16(data []byte) uint16 {
	var crc uint16
	for _, b := range data {
		crc ^= uint16(b)
		for range 8 {
			low := crc & 1
			crc >>= 1
			if low != 0 {
				crc ^= 0xa001
			}
		}
	}
	return crc
}
