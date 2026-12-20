// SPDX-License-Identifier: LGPL-2.0-or-later

package flame_test

import (
	"bytes"
	"fmt"
	"log"
	"math"

	flame "github.com/imclaren/go-flame-mp3"
)

// This example encodes one second of a tone at 64 kbit/s.
func Example() {
	config, err := flame.NewConfig(44100, flame.Mono, 64)
	if err != nil {
		log.Fatal(err)
	}
	var mp3 bytes.Buffer
	enc, err := flame.NewEncoder(&mp3, config)
	if err != nil {
		log.Fatal(err)
	}
	pcm := make([]int16, 44100)
	for i := range pcm {
		pcm[i] = int16(8000 * math.Sin(2*math.Pi*440*float64(i)/44100))
	}
	if err := enc.Write16(pcm); err != nil {
		log.Fatal(err)
	}
	if err := enc.Close(); err != nil {
		log.Fatal(err)
	}
	info, err := flame.Inspect(config, mp3.Bytes())
	if err != nil {
		log.Fatal(err)
	}
	fmt.Println(info.Frames, "frames,", mp3.Len(), "bytes")
	// Output: 40 frames, 8359 bytes
}

// This example writes tags and gapless metadata before the audio.
func ExampleGaplessFrame() {
	config, err := flame.ConfigForInput(96000, flame.Stereo, 96)
	if err != nil {
		log.Fatal(err)
	}
	pcm := make([]float32, 2*96000)
	tag, err := flame.Tags{Title: "Episode 1", Artist: "A Podcast"}.ID3v2()
	if err != nil {
		log.Fatal(err)
	}
	info, err := flame.GaplessFrame(config, uint64(len(pcm)/2))
	if err != nil {
		log.Fatal(err)
	}
	var mp3 bytes.Buffer
	mp3.Write(tag)
	mp3.Write(info)
	// The parallel encoder uses several processor cores.
	enc, err := flame.NewParallelEncoder(&mp3, config)
	if err != nil {
		log.Fatal(err)
	}
	if err := enc.WriteFloat(pcm); err != nil {
		log.Fatal(err)
	}
	if err := enc.Close(); err != nil {
		log.Fatal(err)
	}
	fmt.Println("The MP3 file uses", config.SampleRate(), "Hz.")
	// Output: The MP3 file uses 48000 Hz.
}
