// SPDX-License-Identifier: LGPL-2.0-or-later
// Go port of the Granule command, modified 2026-12-20. See NOTICE.md.

// The go-flame-mp3 command encodes WAV files and raw PCM data to MP3.
package main

import (
	"bufio"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"strconv"
	"strings"
	"time"

	flame "github.com/imclaren/go-flame-mp3"
)

const version = "0.3.0"

const help = `go-flame-mp3 encodes WAV or raw PCM data to constant-bitrate MP3.

Usage: go-flame-mp3 [OPTIONS] INPUT OUTPUT

Use - for standard input or output. Existing files are never overwritten.
WAV input must have 16-bit or 24-bit integers or 32-bit floating-point
samples, one or two channels, and a rate of at least 44100 Hz. Higher rates
are converted to 44100 or 48000 Hz.

Options:
  -b, --bitrate KBPS   Set the total bitrate in kbit/s. The default is 96.
      --serial         Use one goroutine for the encoder instead of four.
      --raw            Read raw interleaved little-endian PCM data.
      --format FORMAT  Set the raw format to s16le (default), s24le or f32le.
      --rate HZ        Set the raw input sample rate.
      --channels N     Set the raw input channel count to 1 or 2.
      --progress       Show the progress on standard error.
      --stats          Show the duration, size and speed on standard error.
      --gapless        Add an Info frame with the encoder delay and padding.
                       Raw input of unknown length requires a file as output.
      --title TEXT     Set the ID3v2.4 title.
      --artist TEXT    Set the artist.
      --album TEXT     Set the album.
      --track TEXT     Set the track number.
      --year YYYY      Set the recording year.
      --genre TEXT     Set the genre.
  -h, --help           Show this help.
  -V, --version        Show the version.
      --license        Show the licence and the upstream notices.

Examples:
  go-flame-mp3 -b 128 input.wav output.mp3
  go-flame-mp3 --raw --rate 48000 --channels 1 -b 64 - - < voice.pcm > voice.mp3

This program is licensed under LGPL-2.0-or-later and has no warranty. It
includes code adapted from Granule, FLAME and LAME.
`

type options struct {
	input, output            string
	raw                      *source
	bitrate                  int
	serial                   bool
	progress, stats, gapless bool
	id3                      []byte
}

// parse returns nil when an option such as --help needs no encoding.
func parse(args []string, stdout io.Writer) (*options, error) {
	o := &options{bitrate: 96}
	var paths []string
	var tags flame.Tags
	raw, hasFormat := false, false
	s := source{size: -1}
	fields := map[string]*string{
		"--title": &tags.Title, "--artist": &tags.Artist, "--album": &tags.Album,
		"--track": &tags.Track, "--year": &tags.Year, "--genre": &tags.Genre,
	}
	for len(args) > 0 {
		arg := args[0]
		args = args[1:]
		value := func() (string, error) {
			if len(args) == 0 || args[0] == "" {
				return "", fmt.Errorf("expected a value after %s", arg)
			}
			v := args[0]
			args = args[1:]
			return v, nil
		}
		number := func(dst *int) error {
			v, err := value()
			if err != nil {
				return err
			}
			n, err := strconv.ParseUint(v, 10, 31)
			if err != nil || n == 0 {
				return fmt.Errorf("expected a positive number after %s", arg)
			}
			*dst = int(n)
			return nil
		}
		var err error
		switch arg {
		case "-h", "--help":
			_, err = io.WriteString(stdout, help)
			return nil, err
		case "-V", "--version":
			_, err = fmt.Fprintln(stdout, "go-flame-mp3", version)
			return nil, err
		case "--license":
			_, err = io.WriteString(stdout, flame.License())
			return nil, err
		case "--":
			paths = append(paths, args...)
			args = nil
		case "--serial":
			o.serial = true
		case "--raw":
			raw = true
		case "--progress":
			o.progress = true
		case "--stats":
			o.stats = true
		case "--gapless":
			o.gapless = true
		case "-b", "--bitrate":
			err = number(&o.bitrate)
		case "--rate":
			err = number(&s.rate)
		case "--channels":
			err = number((*int)(&s.channels))
			if err == nil && s.channels > 2 {
				err = errors.New("expected one or two channels after --channels")
			}
		case "--format":
			hasFormat = true
			var v string
			v, err = value()
			switch v {
			case "s16le":
				s.format = formatS16
			case "s24le":
				s.format = formatS24
			case "f32le":
				s.format = formatF32
			default:
				err = errors.New("expected s16le, s24le or f32le after --format")
			}
		default:
			if field := fields[arg]; field != nil {
				*field, err = value()
			} else if len(arg) > 1 && strings.HasPrefix(arg, "-") {
				err = fmt.Errorf("the option %s is unknown", arg)
			} else {
				paths = append(paths, arg)
			}
		}
		if err != nil {
			return nil, err
		}
	}
	if len(paths) != 2 {
		return nil, errors.New("expected INPUT and OUTPUT; see --help")
	}
	o.input, o.output = paths[0], paths[1]
	if raw {
		if s.rate == 0 || s.channels == 0 {
			return nil, errors.New("--raw requires --rate and --channels")
		}
		o.raw = &s
	} else if s.rate != 0 || s.channels != 0 || hasFormat {
		return nil, errors.New("--rate, --channels and --format require --raw")
	}
	var err error
	o.id3, err = tags.ID3v2()
	return o, err
}

func main() {
	o, err := parse(os.Args[1:], os.Stdout)
	if err == nil && o != nil {
		err = run(o)
	}
	if err != nil {
		message := strings.TrimPrefix(err.Error(), "flame: ")
		fmt.Fprintf(os.Stderr, "go-flame-mp3: %s.\n", strings.TrimSuffix(message, "."))
		os.Exit(1)
	}
}

func run(o *options) error {
	file := os.Stdin
	src := source{size: -1}
	if o.input != "-" {
		f, err := os.Open(o.input)
		if err != nil {
			return err
		}
		defer f.Close()
		file = f
	}
	input := bufio.NewReaderSize(file, 1<<16)
	if o.raw != nil {
		src = *o.raw
		if o.input != "-" {
			info, err := file.Stat()
			if err != nil {
				return err
			}
			if info.Mode().IsRegular() {
				src.size = info.Size()
			}
		}
		if src.size > 0 && src.size%int64(src.stride()) != 0 {
			return errors.New("the PCM data ends with an incomplete sample or channel pair")
		}
		if _, err := input.Peek(1); err == io.EOF {
			return errors.New("the PCM input is empty")
		} else if err != nil {
			return err
		}
	} else {
		var err error
		if src, err = readWAVHeader(input); err != nil {
			return err
		}
	}
	config, err := flame.ConfigForInput(src.rate, src.channels, o.bitrate)
	if err != nil {
		return err
	}
	prefix := o.id3
	if o.gapless {
		samples := uint64(1)
		if src.size > 0 {
			samples = uint64(src.size) / uint64(src.stride())
		} else if o.output == "-" {
			return errors.New("--gapless requires a file as output when the length of the raw input is unknown")
		}
		info, err := flame.GaplessFrame(config, samples)
		if err != nil {
			return err
		}
		prefix = append(prefix[:len(prefix):len(prefix)], info...)
	}

	out := os.Stdout
	if o.output != "-" {
		if out, err = os.OpenFile(o.output, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o666); err != nil {
			return err
		}
	}
	start := time.Now()
	samples, size, err := encode(o, config, &src, input, out, prefix)
	if err == nil && o.gapless && src.size < 0 {
		// Replace the provisional frame, now that the length is known.
		var info []byte
		if info, err = flame.GaplessFrame(config, samples); err == nil {
			_, err = out.WriteAt(info, int64(len(o.id3)))
		}
	}
	if o.output != "-" {
		if closeErr := out.Close(); err == nil {
			err = closeErr
		}
		if err != nil {
			// This run created the file, so it holds only a partial result.
			os.Remove(o.output)
		}
	}
	if err != nil {
		return err
	}
	seconds := float64(samples) / float64(src.rate)
	if o.progress {
		fmt.Fprintf(os.Stderr, "\rEncoded 100%% (%.2f s)     \n", seconds)
	}
	if o.stats {
		elapsed := max(time.Since(start).Seconds(), 1e-9)
		mode := "parallel"
		if o.serial {
			mode = "serial"
		}
		fmt.Fprintf(os.Stderr, "%s, %d samples/channel, %.3f s, %d -> %d Hz, %d ch, %d kbit/s, %d bytes, %.3f s elapsed, %.2fx realtime\n",
			mode, samples, seconds, src.rate, config.SampleRate(), int(src.channels), config.Kbps(),
			size, elapsed, seconds/elapsed)
	}
	return nil
}

type countingWriter struct {
	w io.Writer
	n int64
}

func (c *countingWriter) Write(p []byte) (int, error) {
	n, err := c.w.Write(p)
	c.n += int64(n)
	return n, err
}

// encode returns the number of samples per channel and the bytes written.
func encode(o *options, config flame.Config, src *source, in io.Reader, w io.Writer, prefix []byte) (samples uint64, size int64, err error) {
	buffered := bufio.NewWriterSize(w, 1<<16)
	out := &countingWriter{w: buffered}
	if _, err := out.Write(prefix); err != nil {
		return 0, 0, err
	}
	create := flame.NewParallelEncoder
	if o.serial {
		create = flame.NewEncoder
	}
	enc, err := create(out, config)
	if err != nil {
		return 0, 0, err
	}
	if src.size >= 0 {
		in = io.LimitReader(in, src.size)
	}
	stride := src.stride()
	buf := make([]byte, 1<<14/stride*stride)
	last := time.Now()
	for done := false; !done; {
		n, err := io.ReadFull(in, buf)
		if err == io.EOF || err == io.ErrUnexpectedEOF {
			done = true
		} else if err != nil {
			return 0, 0, err
		}
		if n%stride != 0 {
			return 0, 0, errors.New("the PCM data ends with an incomplete sample or channel pair")
		}
		if err := push(enc, src.format, buf[:n]); err != nil {
			return 0, 0, err
		}
		samples += uint64(n / stride)
		if o.progress && time.Since(last) >= 200*time.Millisecond {
			last = time.Now()
			showProgress(samples, src)
		}
	}
	if src.size >= 0 && samples*uint64(stride) != uint64(src.size) {
		return 0, 0, errors.New("the audio data is truncated")
	}
	if err := enc.Close(); err != nil {
		return 0, 0, err
	}
	return samples, out.n, buffered.Flush()
}

func showProgress(samples uint64, src *source) {
	seconds := float64(samples) / float64(src.rate)
	if src.size < 0 {
		fmt.Fprintf(os.Stderr, "\rEncoding %.1f s", seconds)
		return
	}
	percent := 100 * float64(samples) * float64(src.stride()) / float64(src.size)
	fmt.Fprintf(os.Stderr, "\rEncoding %3.0f%% (%.1f s)", min(percent, 99), seconds)
}

func push(enc *flame.Encoder, format sampleFormat, data []byte) error {
	n := len(data) / format.bytes()
	switch format {
	case formatS16:
		pcm := make([]int16, n)
		for i := range pcm {
			pcm[i] = int16(binary.LittleEndian.Uint16(data[2*i:]))
		}
		return enc.Write16(pcm)
	case formatF32:
		pcm := make([]float32, n)
		for i := range pcm {
			pcm[i] = math.Float32frombits(binary.LittleEndian.Uint32(data[4*i:]))
		}
		return enc.WriteFloat(pcm)
	default:
		pcm := make([]int32, n)
		size := format.bytes()
		for i := range pcm {
			b := data[size*(i+1)-3:]
			pcm[i] = int32(uint32(b[0])<<8|uint32(b[1])<<16|uint32(b[2])<<24) >> 8
		}
		return enc.Write24(pcm)
	}
}
