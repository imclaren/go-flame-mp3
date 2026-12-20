// SPDX-License-Identifier: LGPL-2.0-or-later
// Go port of Granule, FLAME and LAME, modified 2026-12-20. See NOTICE.md.
// Adapted from LAME bitstream.c.
// Copyright (c) 1999-2000 Mark Taylor.
// Copyright (c) 1999-2002 Takehiro Tominaga.

package flame

import (
	"encoding/binary"
	"errors"
	"math/bits"
)

var errLength = errors.New("flame: the packed size differs from the planned size")

// bitWriter packs values with the most significant bit first. It keeps up to
// 31 bits at the bottom of pending.
type bitWriter struct {
	bytes   []byte
	pending uint64
	len     int
}

// put appends the low bits of value. The width is at most 32.
func (b *bitWriter) put(value uint32, width int) {
	n := b.len&31 + width
	b.pending = b.pending<<uint(width) | uint64(value)
	b.len += width
	if n >= 32 {
		b.bytes = binary.BigEndian.AppendUint32(b.bytes, uint32(b.pending>>uint(n-32)))
	}
}

func (b *bitWriter) finish() []byte {
	if n := b.len % 32; n != 0 {
		var last [4]byte
		binary.BigEndian.PutUint32(last[:], uint32(b.pending)<<uint(32-n))
		b.bytes = append(b.bytes, last[:(n+7)/8]...)
	}
	return b.bytes
}

// signBits returns the sign bit of a value and the number of bits for it.
func signBits(v int16) (sign uint32, width int) {
	if v < 0 {
		return 1, 1
	}
	if v > 0 {
		return 0, 1
	}
	return 0, 0
}

func (b *bitWriter) pairs(table int, lines []int16) {
	if table == 0 {
		return
	}
	book := &huffBooks[table]
	for ; len(lines) >= 2; lines = lines[2:] {
		x, y := uint32(magnitude(lines[0])), uint32(magnitude(lines[1]))
		index := int(min(x, 15))*book.width + int(min(y, 15))
		code, length := uint32(book.codes[index]), int(book.lengths[index])
		sx, nx := signBits(lines[0])
		sy, ny := signBits(lines[1])
		if book.linbits == 0 || max(x, y) < 15 {
			b.put((code<<nx|sx)<<ny|sy, length)
			continue
		}
		// The escape bits of each value precede its sign.
		b.put(code, length-nx-ny)
		if x >= 15 {
			sx |= (x - 15) << 1
			nx += book.linbits
		}
		if y >= 15 {
			sy |= (y - 15) << 1
			ny += book.linbits
		}
		b.put(sx<<ny|sy, nx+ny)
	}
}

func (b *bitWriter) quads(table int, lines []int16) {
	book := &huffBooks[table]
	for ; len(lines) >= 4; lines = lines[4:] {
		index := 0
		var signs uint32
		count := 0
		for _, v := range lines[:4] {
			s, n := signBits(v)
			index = index<<1 | n
			signs = signs<<n | s
			count += n
		}
		b.put(uint32(book.codes[index])<<count|signs, int(book.lengths[index]))
	}
}

func (b *bitWriter) unit(u *quantizedUnit, l *huffLayout) error {
	start := b.len
	_, split := scaleLayout(u.block == blockShort)
	widths := scaleWidths[u.compress]
	for i, sf := range u.scalefactors[:u.scalefactorCount] {
		width := widths[0]
		if i >= split {
			width = widths[1]
		}
		if bits.Len8(sf) > width {
			return errLength
		}
		b.put(uint32(sf), width)
	}
	pos := 0
	for i, end := range l.ends {
		b.pairs(l.tables[i], u.lines[pos:end])
		pos = end
	}
	b.quads(32+l.count1Table, u.lines[pos:l.count1End])
	if u.bits > maxUnitBits || b.len-start != u.bits {
		return errLength
	}
	return nil
}

func flagBit(v bool) uint32 {
	if v {
		return 1
	}
	return 0
}

// header returns the frame header and the side information.
func (c Config) header(mode stereoMode, padded bool, back int, q *quantizedFrame) []byte {
	b := bitWriter{bytes: make([]byte, 0, c.FrameBytes()+1)}
	b.put(0xfffb, 16) // MPEG-1 Layer III without a checksum
	b.put(uint32(bitrateIndex(c.kbps)), 4)
	b.put(flagBit(c.sampleRate == 48000), 2)
	b.put(flagBit(padded), 1)
	b.put(0, 1)
	b.put([3]uint32{modeMono: 12, modeLeftRight: 4, modeMidSide: 6}[mode], 4)
	b.put(4, 4) // original, without copyright or emphasis
	b.put(uint32(back), 9)
	// The private bits and the scalefactor sharing flags are zero.
	if mode == modeMono {
		b.put(0, 5+4)
	} else {
		b.put(0, 3+8)
	}
	for i := range q.count {
		u, l := &q.units[i], &q.layouts[i]
		b.put(uint32(u.bits), 12)
		b.put(uint32(l.ends[2]/2), 9)
		b.put(uint32(u.globalGain), 8)
		b.put(uint32(u.compress), 4)
		b.put(flagBit(u.block != blockLong), 1)
		if u.block == blockLong {
			for _, table := range l.tables {
				b.put(uint32(table), 5)
			}
			b.put(uint32(l.regions[0]), 4)
			b.put(uint32(l.regions[1]), 3)
		} else {
			b.put(uint32(u.block), 2)
			b.put(0, 1) // no mixed blocks
			b.put(uint32(l.tables[0]), 5)
			b.put(uint32(l.tables[1]), 5)
			for _, gain := range u.subblockGain {
				b.put(uint32(gain), 3)
			}
		}
		b.put(flagBit(u.preflag), 1)
		b.put(flagBit(u.scale), 1)
		b.put(uint32(l.count1Table), 1)
	}
	return b.finish()
}

// frameSlot is a frame whose header is fixed. Later frames can still fill
// its remaining bytes.
type frameSlot struct {
	bytes     []byte
	remaining int
}

// frameWriter places the main data of each frame in the open slots.
type frameWriter struct {
	config    Config
	slots     []frameSlot
	ancillary bool
}

// write appends the frames that are complete to out.
func (w *frameWriter) write(d *doneFrame, out []byte) ([]byte, error) {
	q := d.frame
	payload := bitWriter{bytes: make([]byte, 0, q.bits/8+8)}
	for i := range q.count {
		if err := payload.unit(&q.units[i], &q.layouts[i]); err != nil {
			return out, err
		}
	}
	if payload.len != q.bits {
		return out, errLength
	}
	w.slots = append(w.slots, frameSlot{
		w.config.header(d.mode, d.budget.padded, d.settlement.mainDataBegin, q), d.budget.mainBits / 8,
	})
	var pre bitWriter
	w.stuff(&pre, d.settlement.drainPre)
	out = w.fill(pre.finish(), out)
	w.stuff(&payload, d.settlement.drainPost)
	return w.fill(payload.finish(), out), nil
}

// finish fills the remaining slots without a new frame.
func (w *frameWriter) finish(out []byte) []byte {
	free := 0
	for _, s := range w.slots {
		free += s.remaining
	}
	var tail bitWriter
	w.stuff(&tail, 8*free)
	return w.fill(tail.finish(), out)
}

func (w *frameWriter) fill(data, out []byte) []byte {
	for len(data) > 0 {
		s := &w.slots[0]
		take := min(s.remaining, len(data))
		s.bytes = append(s.bytes, data[:take]...)
		data = data[take:]
		if s.remaining -= take; s.remaining == 0 {
			out = append(out, s.bytes...)
			w.slots = w.slots[1:]
		}
	}
	return out
}

// stuff appends ancillary bits with alternating values, as LAME does.
func (w *frameWriter) stuff(b *bitWriter, count int) {
	pattern := uint32(0x55)
	if w.ancillary {
		pattern = 0xaa
	}
	for range count / 8 {
		b.put(pattern, 8)
	}
	for range count % 8 {
		b.put(flagBit(w.ancillary), 1)
		w.ancillary = !w.ancillary
	}
}
