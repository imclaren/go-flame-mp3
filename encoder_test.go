// SPDX-License-Identifier: LGPL-2.0-or-later

package flame

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"flag"
	"fmt"
	"io"
	"math"
	"os"
	"strings"
	"testing"
)

var update = flag.Bool("update", false, "Replace the golden file with the current results.")

type constructor func(io.Writer, Config) (*Encoder, error)

func mustConfig(t testing.TB, inputRate int, channels Channels, kbps int) Config {
	t.Helper()
	c, err := ConfigForInput(inputRate, channels, kbps)
	if err != nil {
		t.Fatal(err)
	}
	return c
}

// encode passes the samples in blocks of the given size.
func encode(t testing.TB, create constructor, c Config, pcm []int16, block int) []byte {
	t.Helper()
	var out bytes.Buffer
	e, err := create(&out, c)
	if err != nil {
		t.Fatal(err)
	}
	for len(pcm) > 0 {
		n := min(block, len(pcm))
		if err := e.Write16(pcm[:n]); err != nil {
			t.Fatal(err)
		}
		pcm = pcm[n:]
	}
	if err := e.Close(); err != nil {
		t.Fatal(err)
	}
	return out.Bytes()
}

// TestGolden compares the output of every bitrate with stored hashes. The
// argument -update replaces them.
func TestGolden(t *testing.T) {
	const path = "testdata/golden.txt"
	var got strings.Builder
	for _, rate := range []int{44100, 48000, 96000} {
		for _, channels := range []Channels{Mono, Stereo} {
			pcm := testSignal(rate*4, int(channels))
			for _, kbps := range bitrates {
				if channels == Mono && kbps > 160 {
					continue
				}
				c := mustConfig(t, rate, channels, kbps)
				mp3 := encode(t, NewParallelEncoder, c, pcm, 1<<20)
				info, err := Inspect(c, mp3)
				if err != nil {
					t.Fatalf("%+v: %v", c, err)
				}
				samples := (len(pcm)/int(channels)*c.SampleRate() + rate - 1) / rate
				if want := (samples+SamplesPerFrame-1)/SamplesPerFrame + 1; info.Frames != want {
					t.Errorf("%+v: the stream has %d frames, want %d", c, info.Frames, want)
				}
				sum := sha256.Sum256(mp3)
				fmt.Fprintf(&got, "%d Hz, %d ch, %d kbit/s: %s\n", rate, channels, kbps, hex.EncodeToString(sum[:16]))
			}
		}
	}
	if *update {
		if err := os.MkdirAll("testdata", 0o777); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(got.String()), 0o666); err != nil {
			t.Fatal(err)
		}
	}
	want, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	a, b := strings.Split(got.String(), "\n"), strings.Split(string(want), "\n")
	if len(a) != len(b) {
		t.Fatalf("The golden file has %d lines, want %d.", len(b), len(a))
	}
	for i := range a {
		if a[i] != b[i] {
			t.Errorf("got  %s\nwant %s", a[i], b[i])
		}
	}
}

func TestParallelMatchesSerial(t *testing.T) {
	for _, channels := range []Channels{Mono, Stereo} {
		for _, kbps := range []int{32, 64, 96, 160} {
			// The lengths cover an empty queue, a full queue and more.
			for _, samples := range []int{0, 1, 1151, 1152, 1153, 44100, 60 * 1152, 300000} {
				c := mustConfig(t, 44100, channels, kbps)
				pcm := testSignal(samples, int(channels))
				serial := encode(t, NewEncoder, c, pcm, 4096)
				parallel := encode(t, NewParallelEncoder, c, pcm, 4096)
				if !bytes.Equal(serial, parallel) {
					t.Errorf("%+v with %d samples: the outputs differ", c, samples)
				}
				if _, err := Inspect(c, serial); err != nil {
					t.Errorf("%+v with %d samples: %v", c, samples, err)
				}
			}
		}
	}
}

// TestSimultaneousEncoders runs enough encoders to make them stop and start
// the use of their helpers.
func TestSimultaneousEncoders(t *testing.T) {
	c := mustConfig(t, 44100, Stereo, 96)
	pcm := testSignal(400000, 2)
	want := encode(t, NewEncoder, c, pcm, 4096)
	for i := range 8 {
		t.Run(fmt.Sprint(i), func(t *testing.T) {
			t.Parallel()
			if !bytes.Equal(encode(t, NewParallelEncoder, c, pcm[:len(pcm)-2*4096*i], 4096),
				encode(t, NewEncoder, c, pcm[:len(pcm)-2*4096*i], 4096)) {
				t.Error("The outputs differ.")
			}
		})
	}
	if !bytes.Equal(encode(t, NewParallelEncoder, c, pcm, 4096), want) {
		t.Error("The outputs differ.")
	}
}

func TestBlockSizesDoNotMatter(t *testing.T) {
	for _, rate := range []int{44100, 96000} {
		c := mustConfig(t, rate, Stereo, 96)
		pcm := testSignal(100000, 2)
		want := encode(t, NewEncoder, c, pcm, len(pcm))
		for _, block := range []int{2, 1000, 2304, 7778} {
			if !bytes.Equal(encode(t, NewEncoder, c, pcm, block), want) {
				t.Errorf("%d Hz: blocks of %d samples change the output", rate, block)
			}
		}
	}
}

func TestSampleFormatsAgree(t *testing.T) {
	c := mustConfig(t, 48000, Stereo, 128)
	pcm := testSignal(80000, 2)
	want := encode(t, NewEncoder, c, pcm, len(pcm))
	wide, float := make([]int32, len(pcm)), make([]float32, len(pcm))
	for i, x := range pcm {
		wide[i], float[i] = int32(x)<<8, float32(x)/32768
	}
	for name, write := range map[string]func(*Encoder) error{
		"Write24":    func(e *Encoder) error { return e.Write24(wide) },
		"WriteFloat": func(e *Encoder) error { return e.WriteFloat(float) },
	} {
		var out bytes.Buffer
		e, err := NewEncoder(&out, c)
		if err != nil {
			t.Fatal(err)
		}
		if err := errors.Join(write(e), e.Close()); err != nil {
			t.Fatal(err)
		}
		if !bytes.Equal(out.Bytes(), want) {
			t.Errorf("%s gives a different stream than Write16.", name)
		}
	}
}

func TestRejectedInputIsNotConsumed(t *testing.T) {
	c := mustConfig(t, 44100, Stereo, 96)
	pcm := testSignal(50000, 2)
	var out bytes.Buffer
	e, err := NewEncoder(&out, c)
	if err != nil {
		t.Fatal(err)
	}
	nan, inf := float32(math.NaN()), float32(math.Inf(-1))
	for i, test := range []struct{ got, want error }{
		{e.Write16(pcm[:3]), ErrIncompletePair},
		{e.Write24([]int32{0, 1 << 23}), ErrSample},
		{e.Write24([]int32{-1<<23 - 1, 0}), ErrSample},
		{e.WriteFloat([]float32{0, nan}), ErrSample},
		{e.WriteFloat([]float32{inf, 0}), ErrSample},
	} {
		if test.got != test.want {
			t.Errorf("Case %d returned %v, want %v.", i, test.got, test.want)
		}
	}
	if err := errors.Join(e.Write16(pcm), e.Close()); err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(out.Bytes(), encode(t, NewEncoder, c, pcm, len(pcm))) {
		t.Error("The rejected blocks changed the output.")
	}
	if err := e.Write16(pcm); err != ErrClosed {
		t.Errorf("Write16 after Close returned %v.", err)
	}
	if err := e.Close(); err != nil {
		t.Errorf("The second Close returned %v.", err)
	}
}

type failingWriter struct{ left int }

var errDisk = errors.New("the disk is full")

func (w *failingWriter) Write(p []byte) (int, error) {
	if w.left -= len(p); w.left < 0 {
		return 0, errDisk
	}
	return len(p), nil
}

func TestWriterErrorIsPermanent(t *testing.T) {
	c := mustConfig(t, 44100, Mono, 64)
	pcm := testSignal(500000, 1)
	for _, create := range []constructor{NewEncoder, NewParallelEncoder} {
		for _, left := range []int{0, 20000} {
			e, err := create(&failingWriter{left}, c)
			if err != nil {
				t.Fatal(err)
			}
			if err := e.Write16(pcm); !errors.Is(err, errDisk) {
				t.Errorf("Write16 returned %v.", err)
			}
			if err := e.Write16(pcm); !errors.Is(err, errDisk) {
				t.Errorf("The second Write16 returned %v.", err)
			}
			if err := e.Close(); !errors.Is(err, errDisk) {
				t.Errorf("Close returned %v.", err)
			}
		}
	}
}

func TestInvalidConfig(t *testing.T) {
	if _, err := NewEncoder(io.Discard, Config{}); err != ErrSampleRate {
		t.Errorf("The zero Config returned %v.", err)
	}
	for _, test := range []struct {
		rate     int
		channels Channels
		kbps     int
		want     error
	}{
		{32000, Mono, 64, ErrSampleRate}, {44100, 3, 64, ErrChannels}, {44100, 0, 64, ErrChannels},
		{44100, Mono, 192, ErrBitrate}, {44100, Stereo, 100, ErrBitrate}, {44100, Stereo, 0, ErrBitrate},
	} {
		if _, err := NewConfig(test.rate, test.channels, test.kbps); err != test.want {
			t.Errorf("NewConfig(%d, %d, %d) returned %v, want %v.", test.rate, test.channels, test.kbps, err, test.want)
		}
	}
	for rate, want := range map[int]int{44100: 44100, 47999: 44100, 48000: 48000, 88200: 44100, 96000: 48000, 192000: 48000} {
		if c := mustConfig(t, rate, Mono, 64); c.SampleRate() != want {
			t.Errorf("Input at %d Hz gives %d Hz, want %d Hz.", rate, c.SampleRate(), want)
		}
	}
}

// FuzzEncoder checks that arbitrary samples give a valid stream, and that
// both encoders agree.
func FuzzEncoder(f *testing.F) {
	f.Add(uint8(6), true, []byte{0, 128, 255, 127, 1, 0})
	f.Add(uint8(0), false, []byte("a repeated text gives a periodic signal"))
	f.Add(uint8(13), true, []byte{})
	f.Fuzz(func(t *testing.T, index uint8, stereo bool, data []byte) {
		channels, count := Mono, 10
		if stereo {
			channels, count = Stereo, 14
		}
		c := mustConfig(t, 44100+3900*int(index>>7), channels, bitrates[int(index)%count])
		// Repeat the data with a changing level to fill several frames.
		pcm := make([]int16, 12*1152*int(channels))
		if n := len(data) / 2; n > 0 {
			for i := range pcm {
				j := i % n
				x := int32(int16(uint16(data[2*j]) | uint16(data[2*j+1])<<8))
				pcm[i] = int16(x >> (i / n % 5 * 3))
			}
		}
		serial := encode(t, NewEncoder, c, pcm, len(pcm))
		if _, err := Inspect(c, serial); err != nil {
			t.Fatal(err)
		}
		if !bytes.Equal(serial, encode(t, NewParallelEncoder, c, pcm, 999*int(channels))) {
			t.Fatal("The serial and parallel outputs differ.")
		}
	})
}

func benchmarkEncoder(b *testing.B, create constructor, channels Channels, kbps int) {
	c := mustConfig(b, 44100, channels, kbps)
	pcm := testSignal(44100*10, int(channels))
	b.SetBytes(int64(2 * len(pcm)))
	b.ReportAllocs()
	for b.Loop() {
		e, err := create(io.Discard, c)
		if err != nil {
			b.Fatal(err)
		}
		if err := e.Write16(pcm); err != nil {
			b.Fatal(err)
		}
		if err := e.Close(); err != nil {
			b.Fatal(err)
		}
	}
	b.ReportMetric(10*float64(b.N)/b.Elapsed().Seconds(), "x-realtime")
}

func BenchmarkSerialStereo96(b *testing.B)   { benchmarkEncoder(b, NewEncoder, Stereo, 96) }
func BenchmarkSerialMono64(b *testing.B)     { benchmarkEncoder(b, NewEncoder, Mono, 64) }
func BenchmarkParallelStereo96(b *testing.B) { benchmarkEncoder(b, NewParallelEncoder, Stereo, 96) }
func BenchmarkParallelMono64(b *testing.B)   { benchmarkEncoder(b, NewParallelEncoder, Mono, 64) }

// testSignal returns a deterministic signal with tones, noise, transients
// and silence. It uses integer arithmetic only, so that it is the same on
// every platform.
func testSignal(n, channels int) []int16 {
	pcm := make([]int16, 0, n*channels)
	seed := uint32(42)
	var low int32
	for i := range n {
		seed = seed*1664525 + 1013904223
		noise := int32(seed) >> 18
		low += (noise - low) / 8
		second := i / 44100
		v := low * 2
		// Two triangle waves with slowly changing pitch.
		period := 150 + second%5*17 + i/9000%7
		v += triangle(i, period)*6000/1024 + triangle(i, period/3)*2500/1024
		switch {
		case second%4 == 3 && i%44100 < 15000:
			v = 0
		case i%22050 < 400:
			v += noise * 2
		}
		side := triangle(i, 97)*int32(second%3)*900/1024 + noise/16
		for ch := range channels {
			x := v + side
			if ch == 1 {
				x = v*3/4 - side
			}
			pcm = append(pcm, int16(min(max(x, -32768), 32767)))
		}
	}
	return pcm
}

// triangle returns a wave between -1024 and 1024.
func triangle(i, period int) int32 {
	x := int32(i % period * 4096 / period)
	if x < 2048 {
		return x - 1024
	}
	return 3072 - x
}
