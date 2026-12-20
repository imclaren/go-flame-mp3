// SPDX-License-Identifier: LGPL-2.0-or-later
// Go port of Granule, FLAME and LAME, modified 2026-12-20. See NOTICE.md.

package flame

import "errors"

const (
	tableWorkers = 2
	// aheadFrames is the number of frames in flight beyond the lookahead.
	aheadFrames = 4
	maxInFlight = lookahead + aheadFrames
	// estimateMargin is the distance of the estimated price of a table from
	// the last price.
	estimateMargin = 1
)

var errStopped = errors.New("flame: the encoding goroutine stopped early")

// sampling tells a worker the price around which to sample its next frame.
type sampling struct {
	budget      frameBudget
	calibration calibration
	// pending means that the calibration can still change.
	pending bool
}

type job struct {
	index    uint64
	prepared *preparedFrame
}

// builtFrame is a frame with the part of the work that was possible before
// its final calibration was known.
type builtFrame struct {
	job       job
	frame     *quantFrame
	sampled   bool
	preview   *batchTotals
	waveforms []waveform
	err       error
}

type frameResult struct {
	done *doneFrame
	err  error
}

// workers runs two goroutines that build tables and one that solves the
// frames in order. Frames alternate between the two builders. Each channel
// has room for everything in flight, so the goroutines end after stop even
// when nobody reads the results.
type workers struct {
	inputs      [tableWorkers]chan job
	results     chan frameResult
	ended       chan struct{}
	submitted   uint64
	outstanding int
	stopped     bool
}

func startWorkers(c Config) *workers {
	w := &workers{results: make(chan frameResult, maxInFlight), ended: make(chan struct{})}
	pool := newTablePool()
	var built [tableWorkers]chan *builtFrame
	var prices [tableWorkers]chan sampling
	for i := range tableWorkers {
		w.inputs[i] = make(chan job, aheadFrames+1)
		built[i] = make(chan *builtFrame, aheadFrames+1)
		prices[i] = make(chan sampling, 2)
		go buildWorker(pool, c, w.inputs[i], built[i], prices[i], w.ended)
	}
	go func() {
		defer close(w.ended)
		defer close(w.results)
		p := newPipeline(pool, c)
		p.helper = startHelper()
		defer p.helper.stop()
		solveWorker(p, built, prices, w.results)
	}()
	return w
}

// stop ends the input. The goroutines finish the submitted frames and exit.
func (w *workers) stop() {
	if !w.stopped {
		w.stopped = true
		for _, input := range w.inputs {
			close(input)
		}
	}
}

func (w *workers) submit(f *preparedFrame, emit func(*doneFrame) error) error {
	if w.outstanding == maxInFlight {
		if err := w.receive(emit); err != nil {
			return err
		}
	}
	select {
	case w.inputs[w.submitted%tableWorkers] <- job{w.submitted, f}:
		w.submitted++
		w.outstanding++
		return nil
	case <-w.ended:
		// The solver stops early only after an error.
		for {
			if err := w.receive(emit); err != nil {
				return err
			}
		}
	}
}

func (w *workers) receive(emit func(*doneFrame) error) error {
	r, ok := <-w.results
	if !ok {
		return errStopped
	}
	w.outstanding--
	if r.err != nil {
		return r.err
	}
	return emit(r.done)
}

func (w *workers) drain(emit func(*doneFrame) error) error {
	w.stop()
	for w.outstanding > 0 {
		if err := w.receive(emit); err != nil {
			return err
		}
	}
	return nil
}

func buildWorker(pool tablePool, c Config, input <-chan job, built chan<- *builtFrame, prices <-chan sampling, ended <-chan struct{}) {
	defer close(built)
	p := newQuantProfile(c)
	waveforms := make([]waveform, 2*int(c.channels)*maxBands)
	// The estimate for a table is below the last price of this worker. Zero
	// means that there was none.
	var estimate float32
	for j := range input {
		b, ok := buildAhead(pool, c, j, &p, waveforms, &estimate, prices, ended)
		if !ok {
			return
		}
		select {
		case built <- b:
		case <-ended:
			return
		}
	}
}

// buildAhead computes a prefix of every table until the price arrives. It
// reports false when the solver has stopped.
func buildAhead(pool tablePool, c Config, j job, p *quantProfile, waveforms []waveform,
	estimate *float32, prices <-chan sampling, ended <-chan struct{}) (*builtFrame, bool) {
	tables, err := buildFrameTables(pool, c, j.index, j.prepared.units[:2*c.channels], p)
	if err != nil {
		return &builtFrame{job: j, err: err}, true
	}
	b := &builtFrame{job: j, frame: &quantFrame{index: j.index, config: c, tables: tables}}
	// The solver sends no price for the first frames, because the queue
	// must fill before there is any output.
	startup := j.index < lookahead
	var s sampling
	known := false
	ahead := 0
	for i := range tables.all() {
		if !startup {
			select {
			case s = <-prices:
				known = true
			default:
			}
			if known {
				break
			}
		}
		bands := tables.units[i].bands()
		for k := range bands {
			// Without a hole penalty the price often rules out all steps.
			if t := &bands[k]; startup || *estimate != 0 || t.metric.penalty != 0 {
				t.precompute(*estimate, p, &waveforms[ahead])
			}
			ahead++
		}
	}
	if startup {
		b.waveforms = append(b.waveforms, waveforms[:ahead]...)
		return b, true
	}
	if !known {
		select {
		case s = <-prices:
		case <-ended:
			return nil, false
		}
	}
	*estimate = exp2f(s.calibration.center - 3 - estimateMargin)
	tables.applyPrice(waveforms[:ahead], s.calibration.center, p)
	if s.pending {
		b.preview = tables.estimateBatch(s.calibration.center, p.cap)
	} else {
		b.err = b.frame.sample(s.budget, s.calibration, p, nil)
		b.sampled = true
	}
	return b, true
}

// applyPrice brings every table to the depth that the serial encoder gives
// it. The waveforms belong to the tables with a precomputed prefix.
func (f *frameTables) applyPrice(waveforms []waveform, center float64, p *quantProfile) {
	price := exp2f(center - 3)
	n := 0
	for i := range f.all() {
		bands := f.units[i].bands()
		for k := range bands {
			if n < len(waveforms) {
				bands[k].selectDepth(price, &waveforms[n], p)
			} else {
				bands[k].extend(price, p)
			}
			n++
		}
	}
}

func solveWorker(p *pipeline, built [tableWorkers]chan *builtFrame, prices [tableWorkers]chan sampling, results chan<- frameResult) {
	next := func() bool {
		d, err := p.next()
		results <- frameResult{d, err}
		return err == nil
	}
	for {
		b, ok := p.receive(built[p.count%tableWorkers])
		if !ok {
			break
		}
		err := b.err
		if err == nil && !b.sampled {
			if b.waveforms != nil {
				b.frame.tables.applyPrice(b.waveforms, p.calibration.center, &p.profile)
			}
			err = b.frame.sample(p.preview.frame(), p.calibration, &p.profile, b.preview)
		}
		if err != nil {
			results <- frameResult{err: err}
			return
		}
		p.enqueue(b.job.prepared, b.frame)
		p.built = built[p.count%tableWorkers]
		ready := len(p.queue) > lookahead
		// Send the next price before solving the oldest frame.
		if p.count >= lookahead {
			prices[p.count%tableWorkers] <- sampling{
				p.preview.frame(), p.calibration, ready && p.queue[0].frame.mayUpdateCalibration(),
			}
		}
		if ready && !next() {
			return
		}
	}
	p.built = nil
	for len(p.queue) > 0 {
		if !next() {
			return
		}
	}
}
