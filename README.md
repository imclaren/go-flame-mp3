# go-flame-mp3

go-flame-mp3 is a constant-bitrate MP3 encoder in pure Go, with a library and a command. It is a port of [Granule](https://github.com/djschilling/granule-mp3) 0.4.0, which is a Rust port of Marco Arment's [FLAME](https://github.com/marcoarment/flame), a version of the LAME encoder that is tuned for podcasts.

## Purpose

Podcasts often use MP3 at low constant bitrates, because every player supports the format and can seek in it. Conventional encoders lose quality at such rates. FLAME spends the available bits better: it plans the use of the bit reservoir 48 frames ahead and compares the rate and the distortion of many versions of each frequency band.

go-flame-mp3 makes this method available to Go programs without cgo, a C library or an external program.

## When to use it and when not to

Use it in these cases:

- A Go program must write MP3 files or streams, and cgo or a separate encoder process is not acceptable.
- The content is speech or mixed podcast audio at a constant bitrate.
- The output must be reproducible. The same input gives the same bytes in serial and parallel mode and for any division of the input into blocks.

Do not use it in these cases:

- Speed matters more than deployment. The Rust version is about 1.4 times as fast in parallel mode and twice as fast in serial mode. For many files at once, the original FLAME needs less than half of the processor time.
- The output must have a variable bitrate, or a sample rate below 44100 Hz. Neither is supported.
- The audio is live and needs a short delay. The encoder holds back more than one second of audio.
- A program must decode MP3. This module only encodes.

## Installation

Go 1.25 or later is required. Install the command with:

```sh
go install github.com/imclaren/go-flame-mp3/cmd/go-flame-mp3@latest
```

Add the library to a module with:

```sh
go get github.com/imclaren/go-flame-mp3@latest
```

The package name is `flame`.

### Faster build with experimental SIMD

go-flame-mp3 is even faster with Go's experimental SIMD support, which it can use on arm64, Intel and AMD processors. It must be built with Go 1.27 and this command:

```sh
GOEXPERIMENT=simd go install github.com/imclaren/go-flame-mp3/cmd/go-flame-mp3@latest
```

The SIMD version has been tested and measured on a Mac with Apple silicon (arm64) only. It has been compiled for Linux, Windows and Intel Macs, but not run on them.

On a Mac, these commands create a single file for Apple silicon and Intel:

```sh
git clone https://github.com/imclaren/go-flame-mp3.git
cd go-flame-mp3
GOEXPERIMENT=simd GOARCH=arm64 go build -o go-flame-mp3-arm64 ./cmd/go-flame-mp3
GOEXPERIMENT=simd GOARCH=amd64 go build -o go-flame-mp3-amd64 ./cmd/go-flame-mp3
lipo -create -output go-flame-mp3 go-flame-mp3-arm64 go-flame-mp3-amd64
```

## Usage

The command reads WAV files or raw PCM data:

```sh
go-flame-mp3 -b 96 input.wav output.mp3
go-flame-mp3 -b 64 --gapless --title "Episode 1" --artist "A Podcast" input.wav episode.mp3
go-flame-mp3 --raw --rate 48000 --channels 1 -b 64 - - < voice.pcm > voice.mp3
```

It never overwrites an existing file. Run `go-flame-mp3 --help` for all options.

The library writes to any `io.Writer`:

```go
config, err := flame.ConfigForInput(48000, flame.Stereo, 96)
if err != nil {
	return err
}
enc, err := flame.NewParallelEncoder(w, config)
if err != nil {
	return err
}
if err := enc.Write16(pcm); err != nil {
	enc.Close()
	return err
}
return enc.Close()
```

`Write16`, `Write24` and `WriteFloat` accept interleaved samples in blocks of any size. `Close` writes the frames that the encoder holds back, so a stream without it is incomplete. `NewEncoder` gives the same bytes without additional goroutines. Complete examples are in [example_test.go](example_test.go).

## Testing

| Task | Command |
|---|---|
| Run all tests | `go test ./...` |
| Run all tests with the `simd` package | `GOEXPERIMENT=simd go test ./...` |
| Run all tests with the race detector | `go test -race ./...` |
| Fuzz the encoder | `go test -run '^$' -fuzz '^FuzzEncoder$' -fuzztime 40s .` |
| Fuzz the stream inspection | `go test -run '^$' -fuzz '^FuzzInspect$' -fuzztime 40s .` |
| Fuzz the WAV reader | `go test -run '^$' -fuzz '^FuzzReadWAVHeader$' -fuzztime 20s ./cmd/go-flame-mp3` |
| Run the benchmarks | `go test -run '^$' -bench . .` |
| Update the golden file | `go test -run '^TestGolden$' . -update` |

The golden file `testdata/golden.txt` holds a hash of the output for each supported combination of input rate, channel count and bitrate. Update it only after a deliberate change of the output.

### Comparison with Granule

The port was compared with the Rust command on an Apple M2 Pro, with 10 test files of speech, synthetic music, noise, clicks, tones and silence at all supported bitrates. This gave 120 pairs of files.

- With Go's own mathematical functions, 75 pairs were identical. The other 45 pairs had equal sizes and different contents.
- With the mathematical functions of macOS, which the Rust version uses, all 120 pairs were identical. That version was a temporary copy with cgo and is not part of this module.

The differences therefore come from the last bit of functions such as the arctangent, and not from the algorithm.

### Speed

These figures are for a stereo file of 552.6 seconds at 44100 Hz and 96 kbit/s, on an Apple M2 Pro. Each figure is the median of five runs. A speed of 100 means that 100 seconds of audio take one second to encode.

Parallel mode, fastest first:

| Encoder | Language | Speed | Processor time |
|---|---|---|---|
| Granule 0.4.0 | Rust | 218 | 6.6 s |
| go-flame-mp3 with `GOEXPERIMENT=simd` | Go | 165 | 13.3 s |
| go-flame-mp3 | Go | 156 | 15.7 s |

Serial mode, fastest first:

| Encoder | Language | Speed | Processor time |
|---|---|---|---|
| FLAME (revision `1a4f065`) | C | 110 | 5.0 s |
| Granule 0.4.0 | Rust | 94 | 5.9 s |
| go-flame-mp3 with `GOEXPERIMENT=simd` | Go | 55 | 10.0 s |
| go-flame-mp3 | Go | 44 | 12.5 s |

FLAME has no parallel mode. The parallel mode of go-flame-mp3 finishes a file sooner than FLAME, but it uses about three times as much processor time.

## Limitations

- The output is not always identical to that of the Rust version, for the reason given above. A comparison of hashes between the two versions can therefore fail, although both streams are valid.
- The output was identical on arm64 and in a WebAssembly build. It has been compiled for amd64, 386, riscv64 and s390x, but not run on them. The builds for Linux, Windows, Android and iOS on arm64 have also been compiled but not run. Go uses different mathematical functions on some processors, so the golden test can fail there.
- A normal build uses no vector instructions, because the Go compiler does not create them from ordinary loops. On one core it is about half as fast as the Rust version. Without automatic vector instructions, the Rust version needs 7.9 seconds instead of 6.0 for the file above, and go-flame-mp3 needs 12.6 seconds. The rest of the difference comes from the larger number of instructions that the Go compiler produces for the same calculations.
- The version with vector instructions needs Go 1.27, an experimental setting, and an arm64 processor or an Intel or AMD processor with AVX2 and FMA. All others use the ordinary code, which is slower.
- The vector instructions for Intel and AMD have been compiled but not run, so their output and their speed are not confirmed. A fault there could produce wrong audio. A build without the experimental setting does not use them.
- The parallel mode uses between four and five processor cores. One goroutine must code the frames in order, so more cores do not make it faster. With fewer than five cores for each active encoder, the mode does without one of its goroutines and is slower.
- The output rate is 44100 or 48000 Hz, and the input rate must be at least 44100 Hz. Other input must be converted first.
- The bitrate is constant, from 32 to 160 kbit/s per channel and up to 320 kbit/s in total. Variable and average bitrates are not available.
- The encoder holds back at least 48 frames, which is 1.25 seconds at 44100 Hz. It is therefore not suitable for conversations in real time.
- The stream has no checksums, and it does not use mixed blocks or intensity stereo. Decoders do not need them.
- Sound quality was not measured with listening tests. The only evidence of quality is the agreement with the Rust version.

## Format

The output is MPEG-1 Audio Layer III, as defined in ISO/IEC 11172-3, with mono, left/right or mid/side coding. The optional metadata consists of an ID3v2.4 tag and an Info frame with the LAME fields for the encoder delay and the padding.

## Licence

go-flame-mp3 is licensed under the GNU Library General Public License, version 2 or any later version. See [COPYING](COPYING) for the licence and [NOTICE.md](NOTICE.md) for the authors, the changes and the original notices. Go links a library into the program statically, so a program that you distribute with this module must allow its users to rebuild it with a changed version of the module. The command `go-flame-mp3 --license` prints both texts.

Granule's own [licensing notes](https://github.com/djschilling/granule-mp3/blob/main/LICENSING.md) describe open questions about the history of the Fourier transform code. The same questions apply to this port.
