# go-flame

go-flame is a constant-bitrate MP3 encoder in pure Go, with a library and a command. It is a port of [Granule](https://github.com/djschilling/granule-mp3) 0.4.0, which is a Rust port of Marco Arment's [FLAME](https://github.com/marcoarment/flame), a version of the LAME encoder that is tuned for podcasts.

## Purpose

Podcasts often use MP3 at low constant bitrates, because every player supports the format and can seek in it. Conventional encoders lose quality at such rates. FLAME spends the available bits better: it plans the use of the bit reservoir 48 frames ahead and compares the rate and the distortion of many versions of each frequency band.

go-flame makes this method available to Go programs without cgo, a C library or an external program.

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
go install github.com/imclaren/go-flame/cmd/go-flame@latest
```

Add the library to a module with:

```sh
go get github.com/imclaren/go-flame@latest
```

The package name is `flame`.

### Optional vector instructions

Vector instructions process several numbers at once. Go 1.27 has an experimental `simd` package that makes them available without assembly. This module uses the package on arm64 processors, such as those in Apple silicon Macs, when the `GOEXPERIMENT` setting is present:

```sh
GOEXPERIMENT=simd go install github.com/imclaren/go-flame/cmd/go-flame@latest
```

The output has the same bytes with and without the setting. The setting applies to the whole program, so a program that uses the library must be built with it as well.

The setting also works when one computer builds for another, and it needs no additional tools. For example, a Mac can build the command for Linux on arm64 from a copy of this repository:

```sh
GOEXPERIMENT=simd GOOS=linux GOARCH=arm64 go build -o go-flame-linux-arm64 ./cmd/go-flame
```

The effect depends on the target and not on the computer that runs the build:

| Target | Effect of the setting with Go 1.27 |
|---|---|
| macOS, Linux, Windows, Android and iOS on arm64 | The build uses vector instructions. |
| Any system on amd64 (Intel and AMD), 386, riscv64 or WebAssembly | The build succeeds and uses the ordinary code. |

The same setting is therefore safe for all targets. On a Mac, these commands create one file for both Apple silicon and Intel, in which only the part for Apple silicon uses vector instructions:

```sh
GOEXPERIMENT=simd GOOS=darwin GOARCH=arm64 go build -o go-flame-arm64 ./cmd/go-flame
GOEXPERIMENT=simd GOOS=darwin GOARCH=amd64 go build -o go-flame-amd64 ./cmd/go-flame
lipo -create -output go-flame-universal go-flame-arm64 go-flame-amd64
```

To find out whether a file was built with the setting, run `go version -m` with the name of the file. The output then contains `GOEXPERIMENT=simd`.

The version of Go matters as well. Go 1.25 rejects the setting with an error. Go 1.26 accepts it and uses the ordinary code. Versions after 1.27 also use the ordinary code until this module has been tested with them, because the package is experimental and can change.

## Usage

The command reads WAV files or raw PCM data:

```sh
go-flame -b 96 input.wav output.mp3
go-flame -b 64 --gapless --title "Episode 1" --artist "A Podcast" input.wav episode.mp3
go-flame --raw --rate 48000 --channels 1 -b 64 - - < voice.pcm > voice.mp3
```

It never overwrites an existing file. Run `go-flame --help` for all options.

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
| Fuzz the WAV reader | `go test -run '^$' -fuzz '^FuzzReadWAVHeader$' -fuzztime 20s ./cmd/go-flame` |
| Run the benchmarks | `go test -run '^$' -bench . .` |
| Update the golden file | `go test -run '^TestGolden$' . -update` |

The golden file `testdata/golden.txt` holds a hash of the output for each supported combination of input rate, channel count and bitrate. Update it only after a deliberate change of the output.

### Comparison with Granule

The port was compared with the Rust command on an Apple M2 Pro, with 10 test files of speech, synthetic music, noise, clicks, tones and silence at all supported bitrates. This gave 120 pairs of files.

- With Go's own mathematical functions, 75 pairs were identical. The other 45 pairs had equal sizes and different contents.
- With the mathematical functions of macOS, which the Rust version uses, all 120 pairs were identical. That version was a temporary copy with cgo and is not part of this module.

The differences therefore come from the last bit of functions such as the arctangent, and not from the algorithm.

### Speed

These figures are for a stereo file of 552.6 seconds at 44100 Hz and 96 kbit/s, on an Apple M2 Pro. Each figure is the median of five runs. The table starts with the fastest encoder. A speed of 100 means that 100 seconds of audio take one second to encode.

| Encoder | Language | Mode | Speed | Processor time |
|---|---|---|---|---|
| Granule 0.4.0 | Rust | Parallel | 218 | 6.6 s |
| go-flame with `GOEXPERIMENT=simd` | Go | Parallel | 165 | 13.3 s |
| go-flame | Go | Parallel | 156 | 15.7 s |
| FLAME (revision `1a4f065`) | C | Serial | 110 | 5.0 s |
| Granule 0.4.0 | Rust | Serial | 94 | 5.9 s |
| go-flame with `GOEXPERIMENT=simd` | Go | Serial | 55 | 10.0 s |
| go-flame | Go | Serial | 44 | 12.5 s |

FLAME has no parallel mode. The parallel mode of go-flame finishes a file sooner than FLAME, but it uses about three times as much processor time.

## Limitations

- The output is not always identical to that of the Rust version, for the reason given above. A comparison of hashes between the two versions can therefore fail, although both streams are valid.
- The output was identical on arm64 and in a WebAssembly build. It has been compiled for amd64, 386, riscv64 and s390x, but not run on them. The builds for Linux, Windows, Android and iOS on arm64 have also been compiled but not run. Go uses different mathematical functions on some processors, so the golden test can fail there.
- A normal build uses no vector instructions, because the Go compiler does not create them from ordinary loops. On one core it is about half as fast as the Rust version. Without automatic vector instructions, the Rust version needs 7.9 seconds instead of 6.0 for the file above, and go-flame needs 12.6 seconds. The rest of the difference comes from the larger number of instructions that the Go compiler produces for the same calculations.
- The version with vector instructions needs Go 1.27, an arm64 processor and an experimental setting. All other builds use the ordinary code, which gives the same output and is slower.
- The parallel mode uses between four and five processor cores. One goroutine must code the frames in order, so more cores do not make it faster. With fewer than five cores for each active encoder, the mode does without one of its goroutines and is slower.
- The output rate is 44100 or 48000 Hz, and the input rate must be at least 44100 Hz. Other input must be converted first.
- The bitrate is constant, from 32 to 160 kbit/s per channel and up to 320 kbit/s in total. Variable and average bitrates are not available.
- The encoder holds back at least 48 frames, which is 1.25 seconds at 44100 Hz. It is therefore not suitable for conversations in real time.
- The stream has no checksums, and it does not use mixed blocks or intensity stereo. Decoders do not need them.
- Sound quality was not measured with listening tests. The only evidence of quality is the agreement with the Rust version.

## Format

The output is MPEG-1 Audio Layer III, as defined in ISO/IEC 11172-3, with mono, left/right or mid/side coding. The optional metadata consists of an ID3v2.4 tag and an Info frame with the LAME fields for the encoder delay and the padding.

## Licence

go-flame is licensed under the GNU Library General Public License, version 2 or any later version. See [COPYING](COPYING) for the licence and [NOTICE.md](NOTICE.md) for the authors, the changes and the original notices. Go links a library into the program statically, so a program that you distribute with this module must allow its users to rebuild it with a changed version of the module. The command `go-flame --license` prints both texts.

Granule's own [licensing notes](https://github.com/djschilling/granule-mp3/blob/main/LICENSING.md) describe open questions about the history of the Fourier transform code. The same questions apply to this port.
