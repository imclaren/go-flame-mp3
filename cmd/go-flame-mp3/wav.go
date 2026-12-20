// SPDX-License-Identifier: LGPL-2.0-or-later
// Go port of the Granule command, modified 2026-12-20. See NOTICE.md.

package main

import (
	"encoding/binary"
	"errors"
	"io"

	flame "github.com/imclaren/go-flame-mp3"
)

// sampleFormat is the encoding of one little-endian sample.
type sampleFormat int

const (
	formatS16 sampleFormat = iota
	formatS24
	// formatS24In32 holds 24 bits at the top of a 32-bit container.
	formatS24In32
	formatF32
)

func (f sampleFormat) bytes() int { return [...]int{2, 3, 4, 4}[f] }

// source describes the PCM data that follows in the input.
type source struct {
	rate     int
	channels flame.Channels
	format   sampleFormat
	// size is the number of bytes, or -1 when it is unknown.
	size int64
}

func (s *source) stride() int { return int(s.channels) * s.format.bytes() }

var subtypeSuffix = [14]byte{0, 0, 0, 0, 0x10, 0, 0x80, 0, 0, 0xaa, 0, 0x38, 0x9b, 0x71}

func readExact(r io.Reader, p []byte) error {
	_, err := io.ReadFull(r, p)
	if err == io.EOF || err == io.ErrUnexpectedEOF {
		return errors.New("the WAV header is truncated")
	}
	return err
}

func skip(r io.Reader, n int64) error {
	_, err := io.CopyN(io.Discard, r, n)
	if err == io.EOF {
		return errors.New("a WAV chunk is truncated")
	}
	return err
}

// readWAVHeader reads up to the start of the audio data without seeking.
func readWAVHeader(r io.Reader) (source, error) {
	var none source
	var riff [12]byte
	if err := readExact(r, riff[:]); err != nil {
		return none, err
	}
	if string(riff[:4]) != "RIFF" || string(riff[8:]) != "WAVE" {
		return none, errors.New("expected a RIFF/WAVE file; use --raw for PCM data")
	}
	remaining := max(int64(binary.LittleEndian.Uint32(riff[4:]))-4, 0)
	var format *source
	for remaining >= 8 {
		var h [8]byte
		if err := readExact(r, h[:]); err != nil {
			return none, err
		}
		id, size := string(h[:4]), int64(binary.LittleEndian.Uint32(h[4:]))
		// Some writers omit the last padding byte after 24-bit mono data.
		padded := size + size%2
		if id == "data" && remaining == size+8 {
			padded = size
		}
		remaining -= 8 + padded
		if remaining < 0 {
			return none, errors.New("a WAV chunk size is invalid; use --raw for PCM data of unknown length")
		}
		switch id {
		case "fmt ":
			if format != nil || size < 16 {
				return none, errors.New("the WAV format chunk is invalid")
			}
			s, used, err := readFormat(r, size)
			if err != nil {
				return none, err
			}
			format = &s
			if err := skip(r, padded-used); err != nil {
				return none, err
			}
		case "data":
			if format == nil {
				return none, errors.New("the WAV format must precede the audio data")
			}
			if size == 0 || size%int64(format.stride()) != 0 {
				return none, errors.New("the WAV audio data is empty or incomplete")
			}
			format.size = size
			return *format, nil
		default:
			if err := skip(r, padded); err != nil {
				return none, err
			}
		}
	}
	return none, errors.New("the WAV file has no audio data")
}

func readFormat(r io.Reader, size int64) (s source, used int64, err error) {
	var f [40]byte
	if err := readExact(r, f[:16]); err != nil {
		return s, 0, err
	}
	used = 16
	u16 := func(i int) int { return int(binary.LittleEndian.Uint16(f[i:])) }
	encoding, count, alignment, bits := u16(0), u16(2), u16(12), u16(14)
	rate, perSecond := binary.LittleEndian.Uint32(f[4:]), binary.LittleEndian.Uint32(f[8:])
	valid := bits
	if encoding == 0xfffe {
		if size < 40 {
			return s, 0, errors.New("the extensible WAV format is truncated")
		}
		if err := readExact(r, f[16:]); err != nil {
			return s, 0, err
		}
		used = 40
		extra := u16(16)
		if extra < 22 || 18+int64(extra) > size || [14]byte(f[26:]) != subtypeSuffix {
			return s, 0, errors.New("the extensible WAV subtype is invalid")
		}
		valid, encoding = u16(18), u16(24)
	}
	switch [3]int{encoding, bits, valid} {
	case [3]int{1, 16, 16}:
		s.format = formatS16
	case [3]int{1, 24, 24}:
		s.format = formatS24
	case [3]int{1, 32, 24}:
		s.format = formatS24In32
	case [3]int{3, 32, 32}:
		s.format = formatF32
	default:
		return s, 0, errors.New("expected WAV data with 16-bit or 24-bit integers or 32-bit floating-point samples")
	}
	if count != 1 && count != 2 {
		return s, 0, errors.New("expected a WAV file with one or two channels")
	}
	s.rate, s.channels = int(rate), flame.Channels(count)
	if alignment != s.stride() || uint64(rate)*uint64(alignment) != uint64(perSecond) {
		return s, 0, errors.New("the WAV sample layout is inconsistent")
	}
	return s, used, nil
}
