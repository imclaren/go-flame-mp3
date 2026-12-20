// SPDX-License-Identifier: LGPL-2.0-or-later

package flame

import (
	"bytes"
	"encoding/binary"
	"errors"
	"math"
	"testing"
)

func TestID3v2(t *testing.T) {
	tag, err := Tags{Title: "Été", Year: "2026"}.ID3v2()
	if err != nil {
		t.Fatal(err)
	}
	want := "ID3\x04\x00\x00\x00\x00\x00\x1f" +
		"TIT2\x00\x00\x00\x06\x00\x00\x03Été" + "TDRC\x00\x00\x00\x05\x00\x00\x032026"
	if string(tag) != want {
		t.Errorf("got  %q\nwant %q", tag, want)
	}
	if tag, err := (Tags{}).ID3v2(); tag != nil || err != nil {
		t.Errorf("Empty tags returned %q and %v.", tag, err)
	}
	for _, tags := range []Tags{{Year: "26"}, {Year: "20x6"}, {Title: "a\x00b"}, {Artist: "\xff"}} {
		if _, err := tags.ID3v2(); err == nil {
			t.Errorf("%+v was accepted.", tags)
		}
	}
}

func TestGaplessFrameMatchesStream(t *testing.T) {
	for _, rate := range []int{44100, 48000, 96000} {
		for _, kbps := range []int{32, 64, 96, 320} {
			for _, samples := range []int{1, 576, 1152, 1153, 100000} {
				c := mustConfig(t, rate, Stereo, kbps)
				mp3 := encode(t, NewEncoder, c, testSignal(samples, 2), 1<<20)
				stream, err := Inspect(c, mp3)
				if err != nil {
					t.Fatal(err)
				}
				tag, err := GaplessFrame(c, uint64(samples))
				if err != nil {
					t.Fatal(err)
				}
				info := tag[36:]
				if string(info[:4]) != "Info" || string(info[120:124]) != "LAME" {
					t.Fatal("The markers are missing.")
				}
				if got := binary.BigEndian.Uint32(info[8:]); int(got) != stream.Frames {
					t.Errorf("%+v: the frame count is %d, want %d", c, got, stream.Frames)
				}
				if got := binary.BigEndian.Uint32(info[12:]); int(got) != len(tag)+len(mp3) {
					t.Errorf("%+v: the size is %d, want %d", c, got, len(tag)+len(mp3))
				}
				v := uint32(info[141])<<16 | uint32(info[142])<<8 | uint32(info[143])
				output := (samples*c.SampleRate() + rate - 1) / rate
				if got := stream.Frames*SamplesPerFrame - int(v>>12) - int(v&4095); got != output {
					t.Errorf("%+v: the gapless length is %d, want %d", c, got, output)
				}
			}
		}
	}
	c := mustConfig(t, 44100, Mono, 64)
	for _, samples := range []uint64{0, 1 << 41, math.MaxUint64} {
		if _, err := GaplessFrame(c, samples); err == nil {
			t.Errorf("%d samples were accepted.", samples)
		}
	}
	if _, err := GaplessFrame(Config{}, 1); err != ErrSampleRate {
		t.Errorf("The zero Config returned %v.", err)
	}
}

func TestInspectRejectsDamage(t *testing.T) {
	c := mustConfig(t, 44100, Stereo, 96)
	mp3 := encode(t, NewEncoder, c, testSignal(50000, 2), 1<<20)
	frame := c.FrameBytes()
	check := func(name string, data []byte, offset int) {
		t.Helper()
		_, err := Inspect(c, data)
		var e *FrameError
		if !errors.As(err, &e) || e.Offset != offset {
			t.Errorf("%s: got %v, want an error at byte %d", name, err, offset)
		}
	}
	check("empty", nil, 0)
	check("short header", mp3[:3], 0)
	check("short frame", mp3[:frame-1], 0)
	for name, edit := range map[string]func([]byte){
		"sync":      func(h []byte) { h[0] = 0 },
		"bitrate":   func(h []byte) { h[2] ^= 0x10 },
		"rate":      func(h []byte) { h[2] ^= 4 },
		"channels":  func(h []byte) { h[3] |= 0xc0 },
		"reservoir": func(h []byte) { h[4] = 0xff },
	} {
		data := bytes.Clone(mp3)
		edit(data[frame:]) // The first frame has no padding byte.
		if name == "reservoir" {
			data = data[frame:]
			check(name, data, 0)
			continue
		}
		check(name, data, frame)
	}
	if _, err := Inspect(Config{}, mp3); err == nil {
		t.Error("The zero Config was accepted.")
	}
}

func FuzzInspect(f *testing.F) {
	c := mustConfig(f, 44100, Mono, 32)
	f.Add(encode(f, NewEncoder, c, testSignal(3000, 1), 1<<20))
	f.Fuzz(func(t *testing.T, data []byte) {
		info, err := Inspect(c, data)
		if err == nil && info.Frames*c.FrameBytes()+info.PaddedFrames != len(data) {
			t.Fatal("The frames do not cover the stream.")
		}
	})
}
