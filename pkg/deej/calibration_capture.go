package deej

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"time"
)

// the capture logic of the calibration wizard (ADR-0007). It knows nothing about the tray, the serial port
// or the notifier: it reads raw samples from a channel and reports progress through a callback, so the tray
// wizard and a future GUI can both drive it

const (

	// how long all sliders have to hold still for a step to count as captured
	calibrationStableFor = 1 * time.Second

	// the largest allowed spread (max - min) of a slider's raw value while it counts as holding still
	calibrationStableTolerance = 8

	// samples right after a prompt are ignored, giving the user time to read it and start moving
	calibrationArmDelay = 3 * time.Second

	// how long a single step may take in total
	calibrationStepTimeout = 60 * time.Second
)

// the positions the sliders are driven to, in order
var calibrationSteps = []int{100, 50, 0}

var (
	errCalibrationCancelled = errors.New("calibration cancelled")
	errCalibrationTimeout   = errors.New("calibration timed out")
)

// RawSample is one reading of all sliders as sent by the controller (0..1023 each)
type RawSample struct {
	At     time.Time
	Values []int
}

// calibrationClock abstracts time so that tests don't have to wait
type calibrationClock interface {
	Now() time.Time
	After(d time.Duration) <-chan time.Time
}

type systemClock struct{}

func (systemClock) Now() time.Time                         { return time.Now() }
func (systemClock) After(d time.Duration) <-chan time.Time { return time.After(d) }

// captureConfig holds the tunables of a capture run
type captureConfig struct {
	StableFor   time.Duration
	Tolerance   int
	ArmDelay    time.Duration
	StepTimeout time.Duration

	// whether invert_sliders is active. Users are asked for volume percentages, but calibrations are stored
	// in hardware terms, so with inverted sliders the 0% and 100% volume positions trade places
	Invert bool
}

func defaultCaptureConfig(invert bool) captureConfig {
	return captureConfig{
		StableFor:   calibrationStableFor,
		Tolerance:   calibrationStableTolerance,
		ArmDelay:    calibrationArmDelay,
		StepTimeout: calibrationStepTimeout,
		Invert:      invert,
	}
}

type calibrationEventKind int

const (

	// the user should move all sliders to Percent and hold still
	calibrationEventPrompt calibrationEventKind = iota

	// the sliders held still and their values for Percent were recorded
	calibrationEventCaptured

	// the sliders held still, but some haven't moved since the previous step (Sliders lists them)
	calibrationEventNotMoved
)

// calibrationEvent reports the progress of a capture run
type calibrationEvent struct {
	Kind    calibrationEventKind
	Percent int

	// for calibrationEventCaptured: the recorded raw values
	Values []int

	// for calibrationEventNotMoved: zero-based indices of the sliders that haven't moved
	Sliders []int
}

// captureCalibration drives the three-step capture: it asks for 100%, 50% and 0% and records the raw values of
// all sliders at once whenever they all hold still. It returns the calibration, which has been validated, or an
// error: errCalibrationCancelled (context cancelled), errCalibrationTimeout (a step took too long)
// or a validation error naming the offending sliders
func captureCalibration(ctx context.Context, samples <-chan RawSample, clock calibrationClock, cfg captureConfig,
	onEvent func(calibrationEvent)) (*Calibration, error) {

	if onEvent == nil {
		onEvent = func(calibrationEvent) {}
	}

	var captured [][]int

	for _, percent := range calibrationSteps {
		onEvent(calibrationEvent{Kind: calibrationEventPrompt, Percent: percent})

		var previous []int
		if len(captured) > 0 {
			previous = captured[len(captured)-1]
		}

		values, err := awaitStableValues(ctx, samples, clock, cfg, percent, previous, onEvent)
		if err != nil {
			return nil, err
		}

		captured = append(captured, values)
		onEvent(calibrationEvent{Kind: calibrationEventCaptured, Percent: percent, Values: values})
	}

	cal := &Calibration{SliderCount: len(captured[0]), Sliders: map[int]SliderCalibration{}}

	for idx := range captured[0] {
		at100, at50, at0 := captured[0][idx], captured[1][idx], captured[2][idx]

		if cfg.Invert {
			at100, at0 = at0, at100
		}

		cal.Sliders[idx] = SliderCalibration{Raw0: at0, Raw50: at50, Raw100: at100}
	}

	if err := cal.Validate(); err != nil {
		return nil, err
	}

	return cal, nil
}

// awaitStableValues waits until all sliders have held still for cfg.StableFor and returns the median raw value of
// each. If previous is set, every slider must also have moved away from it by at least calibrationMinSpan
func awaitStableValues(ctx context.Context, samples <-chan RawSample, clock calibrationClock, cfg captureConfig,
	percent int, previous []int, onEvent func(calibrationEvent)) ([]int, error) {

	armedAt := clock.Now().Add(cfg.ArmDelay)
	timeout := clock.After(cfg.StepTimeout)

	var run []RawSample
	var unmoved []int
	reportedUnmoved := false

	for {
		select {
		case <-ctx.Done():
			return nil, errCalibrationCancelled

		case <-timeout:
			if len(unmoved) > 0 {
				return nil, fmt.Errorf("%w at %d%%: slider(s) %s did not move", errCalibrationTimeout, percent, humanSliderList(unmoved))
			}

			return nil, fmt.Errorf("%w at %d%%: the sliders never held still", errCalibrationTimeout, percent)

		case sample := <-samples:
			if sample.At.Before(armedAt) || len(sample.Values) == 0 {
				continue
			}

			if previous != nil && len(sample.Values) != len(previous) {
				return nil, fmt.Errorf("the number of sliders changed during calibration (%d, then %d)",
					len(previous), len(sample.Values))
			}

			// extend the run of calm samples, or start over when the sliders moved
			if len(run) > 0 && !withinTolerance(run, sample, cfg.Tolerance) {
				run = run[:0]
				unmoved = nil
			}

			run = append(run, sample)

			if sample.At.Sub(run[0].At) < cfg.StableFor {
				continue
			}

			values := medianValues(run)
			unmoved = unmovedSliders(previous, values)

			if len(unmoved) == 0 {
				return values, nil
			}

			// all calm, but at least one slider is still where it was in the previous step: keep waiting
			if !reportedUnmoved {
				reportedUnmoved = true
				onEvent(calibrationEvent{Kind: calibrationEventNotMoved, Percent: percent, Sliders: unmoved})
			}

			run = run[:0]
		}
	}
}

// withinTolerance tells whether adding the sample keeps every slider's spread within the tolerance
func withinTolerance(run []RawSample, sample RawSample, tolerance int) bool {
	if len(sample.Values) != len(run[0].Values) {
		return false
	}

	for idx, value := range sample.Values {
		lo, hi := value, value

		for _, other := range run {
			if other.Values[idx] < lo {
				lo = other.Values[idx]
			}

			if other.Values[idx] > hi {
				hi = other.Values[idx]
			}
		}

		if hi-lo > tolerance {
			return false
		}
	}

	return true
}

func medianValues(run []RawSample) []int {
	result := make([]int, len(run[0].Values))
	column := make([]int, len(run))

	for idx := range result {
		for i, sample := range run {
			column[i] = sample.Values[idx]
		}

		sort.Ints(column)
		result[idx] = (column[(len(column)-1)/2] + column[len(column)/2] + 1) / 2
	}

	return result
}

func unmovedSliders(previous []int, values []int) []int {
	var unmoved []int

	if previous == nil {
		return nil
	}

	for idx, value := range values {
		if abs(value-previous[idx]) < calibrationMinSpan {
			unmoved = append(unmoved, idx)
		}
	}

	return unmoved
}

// humanSliderList formats zero-based indices the way users count: "1, 3"
func humanSliderList(indices []int) string {
	text := ""

	for i, idx := range indices {
		if i > 0 {
			text += ", "
		}

		text += fmt.Sprint(idx + 1)
	}

	return text
}
