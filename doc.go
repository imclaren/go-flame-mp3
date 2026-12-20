// SPDX-License-Identifier: LGPL-2.0-or-later

// Package flame encodes PCM audio to constant-bitrate MP3 in pure Go. It is
// a port of Granule, the Rust version of the FLAME and LAME encoders, and is
// tuned for speech at low bitrates.
//
// Create a Config, then pass it to NewEncoder or NewParallelEncoder together
// with the writer that receives the MP3 data.
package flame
