// SPDX-License-Identifier: LGPL-2.0-or-later

package main

import (
	"bytes"
	"encoding/binary"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	flame "github.com/imclaren/go-flame-mp3"
)

// wav returns a file with one format chunk, one extra chunk and the data.
func wav(encoding, channels, rate, bits, valid int, data []byte) []byte {
	le := binary.LittleEndian
	var f []byte
	stride := channels * bits / 8
	tag := encoding
	if valid != bits {
		tag = 0xfffe
	}
	f = le.AppendUint16(f, uint16(tag))
	f = le.AppendUint16(f, uint16(channels))
	f = le.AppendUint32(f, uint32(rate))
	f = le.AppendUint32(f, uint32(rate*stride))
	f = le.AppendUint16(f, uint16(stride))
	f = le.AppendUint16(f, uint16(bits))
	if valid != bits {
		f = le.AppendUint16(f, 22)
		f = le.AppendUint16(f, uint16(valid))
		f = le.AppendUint32(f, 0)
		f = le.AppendUint16(f, uint16(encoding))
		f = append(f, subtypeSuffix[:]...)
	}
	chunk := func(id string, body []byte) []byte {
		c := le.AppendUint32([]byte(id), uint32(len(body)))
		c = append(c, body...)
		if len(body)%2 != 0 {
			c = append(c, 0)
		}
		return c
	}
	body := append([]byte("WAVE"), chunk("LIST", []byte("odd"))...)
	body = append(body, chunk("fmt ", f)...)
	body = append(body, chunk("data", data)...)
	return append(le.AppendUint32([]byte("RIFF"), uint32(len(body))), body...)
}

func TestReadWAVHeader(t *testing.T) {
	data := make([]byte, 48)
	for _, test := range []struct {
		encoding, channels, bits, valid int
		want                            sampleFormat
	}{
		{1, 1, 16, 16, formatS16}, {1, 2, 24, 24, formatS24}, {1, 2, 32, 24, formatS24In32}, {3, 2, 32, 32, formatF32},
	} {
		r := bytes.NewReader(wav(test.encoding, test.channels, 48000, test.bits, test.valid, data))
		got, err := readWAVHeader(r)
		want := source{48000, flame.Channels(test.channels), test.want, 48}
		if err != nil || got != want {
			t.Errorf("got %+v and %v, want %+v", got, err, want)
		}
		if rest, _ := io.ReadAll(r); len(rest) != len(data) {
			t.Errorf("The header reader left %d bytes, want %d.", len(rest), len(data))
		}
	}
	valid := wav(1, 2, 44100, 16, 16, data)
	for n := range len(valid) - len(data) {
		if _, err := readWAVHeader(bytes.NewReader(valid[:n])); err == nil {
			t.Errorf("A header of %d bytes was accepted.", n)
		}
	}
	for _, f := range [][]byte{
		wav(1, 3, 44100, 16, 16, data), wav(1, 1, 44100, 8, 8, data), wav(3, 1, 44100, 64, 64, data),
		wav(1, 2, 44100, 16, 16, nil), wav(1, 2, 44100, 16, 16, data[:6]),
	} {
		if _, err := readWAVHeader(bytes.NewReader(f)); err == nil {
			t.Error("An unsupported file was accepted.")
		}
	}
}

func FuzzReadWAVHeader(f *testing.F) {
	f.Add(wav(1, 2, 44100, 16, 16, make([]byte, 8)))
	f.Add(wav(1, 2, 44100, 32, 24, make([]byte, 8)))
	f.Fuzz(func(t *testing.T, data []byte) {
		s, err := readWAVHeader(bytes.NewReader(data))
		if err == nil && (s.size <= 0 || s.size%int64(s.stride()) != 0) {
			t.Fatalf("The header reader returned %+v.", s)
		}
	})
}

func runArgs(t *testing.T, args ...string) error {
	t.Helper()
	o, err := parse(args, io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	return run(o)
}

func TestRun(t *testing.T) {
	dir := t.TempDir()
	in, raw := filepath.Join(dir, "in.wav"), filepath.Join(dir, "in.pcm")
	pcm := make([]byte, 4*50000)
	for i := range pcm {
		pcm[i] = byte(i * i >> 9)
	}
	for path, data := range map[string][]byte{in: wav(1, 2, 44100, 16, 16, pcm), raw: pcm} {
		if err := os.WriteFile(path, data, 0o666); err != nil {
			t.Fatal(err)
		}
	}
	a, b := filepath.Join(dir, "a.mp3"), filepath.Join(dir, "b.mp3")
	if err := runArgs(t, "-b", "64", "--gapless", "--title", "Test", in, a); err != nil {
		t.Fatal(err)
	}
	if err := runArgs(t, "--serial", "-b", "64", "--gapless", "--title", "Test",
		"--raw", "--rate", "44100", "--channels", "2", raw, b); err != nil {
		t.Fatal(err)
	}
	first, _ := os.ReadFile(a)
	second, _ := os.ReadFile(b)
	if len(first) == 0 || !bytes.Equal(first, second) {
		t.Error("The WAV input and the raw input give different files.")
	}
	if err := runArgs(t, in, a); err == nil {
		t.Error("An existing file was overwritten.")
	}
	if now, _ := os.ReadFile(a); !bytes.Equal(now, first) {
		t.Error("A failed run changed an existing file.")
	}
	// A truncated input must not leave a partial file.
	if err := os.WriteFile(in, wav(1, 2, 44100, 16, 16, pcm)[:100000], 0o666); err != nil {
		t.Fatal(err)
	}
	c := filepath.Join(dir, "c.mp3")
	if err := runArgs(t, in, c); err == nil || !strings.Contains(err.Error(), "truncated") {
		t.Errorf("A truncated file returned %v.", err)
	}
	if _, err := os.Stat(c); !os.IsNotExist(err) {
		t.Error("A partial file remains.")
	}
}

func TestParseRejects(t *testing.T) {
	for _, args := range []string{
		"", "a", "a b c", "--unknown a b", "-b x a b", "-b", "--raw a b", "--rate 44100 a b",
		"--raw --rate 44100 --channels 3 a b", "--format s8 a b", "--year 26 a b",
	} {
		if _, err := parse(strings.Fields(args), io.Discard); err == nil {
			t.Errorf("The arguments %q were accepted.", args)
		}
	}
}
