package engine

import (
	"context"
	"errors"
	"fmt"
	"image"
	"time"

	"github.com/nao1215/kago/internal/result"
	"github.com/nao1215/kago/internal/spec"
)

// recordedInput delivers a recorded input and measures it until its record
// completes: at the until condition, or through automatic settling without
// one. Completion must be observed after the input.
func (e *execution) recordedInput(ctx context.Context, s spec.Step, trace *result.Trace) (err error) {
	before, err := e.capture(ctx)
	if err != nil {
		return err
	}
	file, err := e.recordFile(ctx, s.Record.Until)
	if err != nil {
		return err
	}
	if file != nil {
		defer func() { err = errors.Join(err, file.close()) }()
	}
	start, err := e.deliver(ctx, s, trace)
	if err != nil {
		return err
	}
	waitStart := time.Now()
	last, err := e.recordEnd(ctx, s, before, start, file)
	trace.WaitDuration = time.Since(waitStart)
	trace.Reason = "recorded through settling after input"
	if until := s.Record.Until; until != nil {
		trace.Reason = "recorded until " + reason(spec.Wait(*until).Condition())
	}
	name := spec.MetricName(e.scenario.Name, s.Record.Name)
	if err == nil && !last.After(start) {
		err = fmt.Errorf("no visible change after input")
	}
	if err != nil {
		return executionError(fmt.Errorf("record %q: %w", name, err))
	}
	rss, err := e.device.Memory(ctx)
	if err != nil {
		return err
	}
	if e.samples == nil {
		e.samples = map[string]int{}
	}
	e.samples[name]++
	trace.Measurement = &result.Measurement{Sample: e.samples[name], Name: name, Duration: last.Sub(start), RSS: rss}
	return nil
}

func checkGrowth(scenario spec.Scenario, traces []result.Trace) error {
	if scenario.Assert == nil || scenario.Assert.RSSGrowth == nil {
		return nil
	}
	g := scenario.Assert.RSSGrowth
	name := spec.MetricName(scenario.Name, g.Record.Name)
	var samples []uint64
	for _, trace := range traces {
		if m := trace.Measurement; m != nil && m.Name == name {
			samples = append(samples, m.RSS)
		}
	}
	if len(samples) < 2 {
		return fmt.Errorf("rss_growth has fewer than two completed samples")
	}
	first, last := samples[0], samples[len(samples)-1]
	if float64(last) > float64(first)*g.Lte {
		return assertion{message: fmt.Sprintf("rss_growth %s: %d bytes exceeds %.6g times %d bytes", g.Record.Name, last, g.Lte, first)}
	}
	return nil
}

// recordEnd waits for the record's until condition, or for settling after
// the input without one, and returns when completion was observed.
func (e *execution) recordEnd(ctx context.Context, s spec.Step, before *image.RGBA, start time.Time, file *fileWait) (time.Time, error) {
	stability := e.settling.Of(s)
	if s.Record.Until != nil {
		until := spec.Wait(*s.Record.Until)
		switch until.Condition() {
		case spec.ConditionFile:
			return file.wait(ctx)
		case spec.ConditionScreen:
			rule, ok := e.approvalSettle(until)
			if !ok {
				return e.awaitScreen(ctx, until, before)
			}
			stability = rule
		default:
			stability = until.Settle(e.settling)
		}
	}
	return settle(ctx, e.device.Changes(), e.capture, e.frames.sampled, e.scale.Rectangles(stability.Masks), stability.Quiet, stability.Timeout, before, start)
}

// recordFile starts watching the file of a file until before the recorded
// input is delivered, so no write after the input is missed.
func (e *execution) recordFile(ctx context.Context, until *spec.Until) (*fileWait, error) {
	if until == nil || spec.Wait(*until).Condition() != spec.ConditionFile {
		return nil, nil
	}
	p := spec.Wait(*until).Probe()
	p.Scope = "record.until"
	p, err := e.resolveProbe(p)
	if err != nil {
		return nil, err
	}
	return openFileWait(ctx, e.work, p, true)
}
