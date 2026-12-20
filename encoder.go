// SPDX-License-Identifier: LGPL-2.0-or-later
// Go port of Granule, FLAME and LAME, modified 2026-12-20. See NOTICE.md.
// Adapted from FLAME flame_cbr_frame.

package flame

import (
	"errors"
	"fmt"
	"io"
	"math"
)

var (
	// ErrIncompletePair reports stereo input that ends after a left sample.
	ErrIncompletePair = errors.New("flame: the stereo input ends with an incomplete pair")
	// ErrSample reports a 24-bit integer that is out of range, or a
	// floating-point sample that is not finite.
	ErrSample = errors.New("flame: expected signed 24-bit integers or finite floating-point samples")
	// ErrClosed reports the use of an encoder after Close.
	ErrClosed = errors.New("flame: the encoder is closed")
)

// Encoder converts interleaved PCM samples to a constant-bitrate MP3 stream.
// Call Close at the end of the recording, because the encoder holds back at
// least 48 frames of output. Use a separate encoder for each recording. An
// encoder is not safe for concurrent use.
//
// The sizes of the blocks passed to the Write methods do not affect the
// output. A block that is rejected with ErrIncompletePair or ErrSample is
// not consumed, and the encoder remains usable. Any other error is permanent.
type Encoder struct {
	w       io.Writer
	config  Config
	model   *model
	stereo  *stereoProcessor
	writer  frameWriter
	serial  *pipeline
	workers *workers
	scaled  []float32
	out     []byte
	err     error
}

// NewEncoder returns an encoder that does all its work in the Write methods
// and in Close.
func NewEncoder(w io.Writer, c Config) (*Encoder, error) {
	e, err := newEncoder(w, c)
	if err == nil {
		e.serial = newPipeline(newTablePool(), c)
	}
	return e, err
}

// NewParallelEncoder returns an encoder that spreads the work over three
// goroutines and the caller. Its output is identical to that of NewEncoder.
// The goroutines run until Close, so call Close after an error as well.
func NewParallelEncoder(w io.Writer, c Config) (*Encoder, error) {
	e, err := newEncoder(w, c)
	if err == nil {
		e.workers = startWorkers(c)
	}
	return e, err
}

func newEncoder(w io.Writer, c Config) (*Encoder, error) {
	// The zero value of Config fails this check.
	if _, err := NewConfig(c.sampleRate, c.channels, c.kbps); err != nil {
		return nil, err
	}
	initTables.Do(buildTables)
	return &Encoder{
		w: w, config: c, model: newModel(c), stereo: newStereoProcessor(c),
		writer: frameWriter{config: c}, scaled: make([]float32, SamplesPerFrame*int(c.channels)),
	}, nil
}

// Write16 encodes signed 16-bit samples. Stereo samples alternate between
// left and right.
func (e *Encoder) Write16(pcm []int16) error {
	return e.write(len(pcm), nil, func(dst []float32, start int) {
		for i, x := range pcm[start:][:len(dst)] {
			dst[i] = float32(x)
		}
	})
}

// Write24 encodes signed 24-bit samples, stored as ordinary int32 values
// from -8388608 to 8388607.
func (e *Encoder) Write24(pcm []int32) error {
	valid := func() bool {
		for _, x := range pcm {
			if x < -1<<23 || x >= 1<<23 {
				return false
			}
		}
		return true
	}
	return e.write(len(pcm), valid, func(dst []float32, start int) {
		for i, x := range pcm[start:][:len(dst)] {
			dst[i] = float32(x) / 256
		}
	})
}

// WriteFloat encodes samples with a full scale of -1 to 1. It clips finite
// values outside that range.
func (e *Encoder) WriteFloat(pcm []float32) error {
	valid := func() bool {
		for _, x := range pcm {
			if !(abs32(x) <= math.MaxFloat32) {
				return false
			}
		}
		return true
	}
	return e.write(len(pcm), valid, func(dst []float32, start int) {
		for i, x := range pcm[start:][:len(dst)] {
			dst[i] = float32(clamp32(x, -1, 1) * 32768)
		}
	})
}

// write encodes n samples. The scale function converts the samples from an
// index onwards to signed 16-bit units, which keeps the low bits of 24-bit
// samples.
func (e *Encoder) write(n int, valid func() bool, scale func(dst []float32, start int)) error {
	if e.err != nil {
		return e.err
	}
	if n%int(e.config.channels) != 0 {
		return ErrIncompletePair
	}
	if valid != nil && !valid() {
		return ErrSample
	}
	for start := 0; start < n; {
		block := e.scaled[:min(n-start, len(e.scaled))]
		scale(block, start)
		start += len(block)
		if err := e.model.push(block, e.process); err != nil {
			return e.fail(err)
		}
	}
	return nil
}

func (e *Encoder) fail(err error) error {
	e.err = err
	return err
}

// process accepts one analysed frame in either mode.
func (e *Encoder) process(a *analysisFrame) error {
	prepared := e.stereo.prepare(a)
	if e.workers != nil {
		return e.workers.submit(prepared, e.emit)
	}
	p := e.serial
	frame, err := p.build(prepared)
	if err != nil {
		return err
	}
	p.enqueue(prepared, frame)
	if len(p.queue) <= lookahead {
		return nil
	}
	return e.emitNext()
}

func (e *Encoder) emitNext() error {
	d, err := e.serial.next()
	if err != nil {
		return err
	}
	return e.emit(d)
}

// emit packs a finished frame and writes the completed bytes.
func (e *Encoder) emit(d *doneFrame) error {
	out, err := e.writer.write(d, e.out[:0])
	e.out = out
	if err != nil || len(out) == 0 {
		return err
	}
	return e.flush()
}

func (e *Encoder) flush() error {
	n, err := e.w.Write(e.out)
	if err == nil && n != len(e.out) {
		err = io.ErrShortWrite
	}
	if err != nil {
		return fmt.Errorf("flame: could not write the MP3 data: %w", err)
	}
	return nil
}

// Close encodes the remaining samples and writes the end of the stream. It
// does not close the underlying writer. After an earlier permanent error it
// returns that error.
func (e *Encoder) Close() error {
	if e.err != nil {
		if e.workers != nil {
			e.workers.stop()
		}
		if e.err == ErrClosed {
			return nil
		}
		return e.err
	}
	err := e.finish()
	if e.workers != nil {
		e.workers.stop()
	}
	if err != nil {
		return e.fail(err)
	}
	e.err = ErrClosed
	return nil
}

func (e *Encoder) finish() error {
	if err := e.model.finish(e.process); err != nil {
		return err
	}
	if e.workers != nil {
		if err := e.workers.drain(e.emit); err != nil {
			return err
		}
	} else {
		for len(e.serial.queue) > 0 {
			if err := e.emitNext(); err != nil {
				return err
			}
		}
	}
	e.out = e.writer.finish(e.out[:0])
	return e.flush()
}

type pendingFrame struct {
	mode   stereoMode
	steady [4]uint32
	frame  *quantFrame
}

// doneFrame is a quantized frame and its place in the stream.
type doneFrame struct {
	mode       stereoMode
	frame      *quantizedFrame
	budget     frameBudget
	settlement settlement
}

// pipeline owns the state that must advance in the order of the frames.
type pipeline struct {
	pool    tablePool
	config  Config
	profile quantProfile
	// preview only advances the padding clock. output also charges the bits
	// that each frame uses.
	preview, output reservoir
	silence         rateCurve
	queue           []pendingFrame
	count           uint64
	calibration     calibration
	solver          solver
	lastPrice       float64
	feedback        feedback
	// The serial encoder has no helper. The parallel encoder sets built to
	// the channel that delivers the next frame.
	helper *helper
	built  <-chan *builtFrame
	ahead  aheadPlan
}

func newPipeline(pool tablePool, c Config) *pipeline {
	return &pipeline{
		pool:        pool,
		config:      c,
		profile:     newQuantProfile(c),
		preview:     newReservoir(c),
		output:      newReservoir(c),
		silence:     rateCurve{{0, 0}},
		calibration: newCalibration(),
		solver:      newSolver(),
	}
}

func (p *pipeline) build(f *preparedFrame) (*quantFrame, error) {
	tables, err := buildFrameTables(p.pool, p.config, p.count, f.units[:2*p.config.channels], &p.profile)
	if err != nil {
		return nil, err
	}
	tables.extendTables(p.calibration.center-3, &p.profile)
	frame := &quantFrame{index: p.count, config: p.config, tables: tables}
	return frame, frame.sample(p.preview.frame(), p.calibration, &p.profile, nil)
}

func (p *pipeline) enqueue(f *preparedFrame, frame *quantFrame) {
	p.calibration.center = frame.center
	p.preview.slots.advance()
	p.count++
	p.queue = append(p.queue, pendingFrame{f.mode, f.steady, frame})
}

// aheadPlan is the forecast for the next frame. The helper calculates it
// while the solver polishes the current frame, whose price is then final.
type aheadPlan struct {
	// next is the frame that the forecast received. It is nil at the end.
	received bool
	next     *builtFrame
	price    float64
	future   []float32
}

func (p *pipeline) planAhead(price float64) {
	clock := p.output
	clock.slots.advance()
	capacity := clock.frame().capacity
	p.helper.start(func() {
		a := &p.ahead
		a.future = nil
		if !a.received {
			a.next, _ = pollReceive(p.built)
			a.received = true
		}
		if a.next == nil || !a.next.sampled || a.next.err != nil {
			return
		}
		future, err := forecast(clock.slots, capacity, func(i int) rateCurve {
			if i+1 < len(p.queue) {
				return p.queue[i+1].frame.curve
			}
			return a.next.frame.curve
		}, price)
		if err == nil {
			a.future, a.price = future, price
		}
	})
}

// receive returns the next frame from a builder, or false after the end.
func (p *pipeline) receive(built <-chan *builtFrame) (*builtFrame, bool) {
	if p.ahead.received {
		b := p.ahead.next
		p.ahead.received, p.ahead.next = false, nil
		return b, b != nil
	}
	b, ok := <-built
	return b, ok
}

// next quantizes the oldest frame in the queue. After the end of the input
// the planner sees silence.
func (p *pipeline) next() (*doneFrame, error) {
	budget := p.output.frame()
	future := p.ahead.future
	p.ahead.future = nil
	var err error
	if future == nil || p.ahead.price != p.lastPrice {
		future, err = forecast(p.output.slots, budget.capacity, func(i int) rateCurve {
			if i < len(p.queue) {
				return p.queue[i].frame.curve
			}
			return p.silence
		}, p.lastPrice)
		if err != nil {
			return nil, err
		}
	}
	oldest := p.queue[0]
	plan := budget.plan(oldest.frame.curve, future)
	oldest.frame.helper = p.helper
	if p.helper != nil && p.built != nil && !crowded() {
		oldest.frame.priced = p.planAhead
	}
	p.feedback.apply(oldest.frame, oldest.steady)
	d := &doneFrame{mode: oldest.mode, budget: budget}
	d.frame, err = p.solver.quantize(oldest.frame, oldest.mode, plan, budget.available)
	p.helper.wait()
	if err != nil {
		return nil, err
	}
	if d.settlement, err = p.output.commit(d.frame.bits); err != nil {
		return nil, err
	}
	p.calibration.observe(oldest.frame, d.frame)
	p.feedback.observe(oldest.frame, d.frame)
	p.lastPrice = d.frame.price
	p.queue[0] = pendingFrame{}
	p.queue = p.queue[1:]
	p.pool.put(oldest.frame.tables)
	return d, nil
}
