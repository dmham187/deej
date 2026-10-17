package deej

import (
	"fmt"
	"sort"
	"strings"
)

// the pure calibration core (ADR-0007): data types, validation and the raw -> scalar mapping.
// nothing in here does any i/o

const (

	// raw values as sent by the controller
	calibrationRawMax = 1023

	// the minimum distance in raw units between two neighbouring calibration points (about 4% of the range).
	// anything closer means a slider was almost certainly not moved, or is broken
	calibrationMinSpan = 40

	// results at or above this are snapped to 1.0. NormalizeScalar rounds down, so without this a raw value
	// jittering around the top stop would flip between 100% and 99%
	calibrationTopSnap = 0.99
)

// SliderCalibration holds the raw values a single slider reports at 0%, 50% and 100%. The values are in
// hardware terms: they don't depend on invert_sliders, which is applied after the mapping
type SliderCalibration struct {
	Raw0   int `yaml:"raw_0"`
	Raw50  int `yaml:"raw_50"`
	Raw100 int `yaml:"raw_100"`
}

// Calibration holds the calibration of any number of sliders, addressed by their index.
// A slider without an entry is uncalibrated. A nil *Calibration is valid and uncalibrated
type Calibration struct {

	// the number of sliders when the calibration was recorded (informational only)
	SliderCount int

	Sliders map[int]SliderCalibration
}

// Validate checks that the three points are in range, strictly monotonic in either direction
// and far enough apart
func (c SliderCalibration) Validate() error {
	for _, point := range []struct {
		name  string
		value int
	}{{"0%", c.Raw0}, {"50%", c.Raw50}, {"100%", c.Raw100}} {
		if point.value < 0 || point.value > calibrationRawMax {
			return fmt.Errorf("raw value %d at %s is outside 0..%d", point.value, point.name, calibrationRawMax)
		}
	}

	increasing := c.Raw0 < c.Raw50 && c.Raw50 < c.Raw100
	decreasing := c.Raw0 > c.Raw50 && c.Raw50 > c.Raw100

	if !increasing && !decreasing {
		return fmt.Errorf("raw values %d (0%%), %d (50%%), %d (100%%) are not strictly increasing or decreasing",
			c.Raw0, c.Raw50, c.Raw100)
	}

	if abs(c.Raw50-c.Raw0) < calibrationMinSpan || abs(c.Raw100-c.Raw50) < calibrationMinSpan {
		return fmt.Errorf("raw values %d (0%%), %d (50%%), %d (100%%) are too close together (need at least %d apart)",
			c.Raw0, c.Raw50, c.Raw100, calibrationMinSpan)
	}

	return nil
}

// Scalar maps a raw value to a position between 0.0 and 1.0 by piecewise-linear interpolation through
// (Raw0 -> 0.0), (Raw50 -> 0.5) and (Raw100 -> 1.0). Values beyond the outer points are clamped.
// The calibration must be valid
func (c SliderCalibration) Scalar(raw int) float32 {

	// work in an increasing direction: mirror the values around zero when the slider runs the other way
	sign := 1
	if c.Raw0 > c.Raw100 {
		sign = -1
	}

	x := float64(sign * raw)
	x0, x50, x100 := float64(sign*c.Raw0), float64(sign*c.Raw50), float64(sign*c.Raw100)

	var result float64

	switch {
	case x <= x0:
		result = 0
	case x >= x100:
		result = 1
	case x <= x50:
		result = 0.5 * (x - x0) / (x50 - x0)
	default:
		result = 0.5 + 0.5*(x-x50)/(x100-x50)
	}

	if result >= calibrationTopSnap {
		result = 1
	}

	return float32(result)
}

// Scalar returns the position of the given slider for a raw value. Sliders without a calibration
// (and a nil receiver) behave as they always did: a linear mapping over 0..1023
func (c *Calibration) Scalar(sliderIdx int, raw int) float32 {
	if c != nil {
		if sc, ok := c.Sliders[sliderIdx]; ok {
			return sc.Scalar(raw)
		}
	}

	return float32(raw) / 1023.0
}

// Calibrated tells whether the given slider has a calibration
func (c *Calibration) Calibrated(sliderIdx int) bool {
	if c == nil {
		return false
	}

	_, ok := c.Sliders[sliderIdx]
	return ok
}

// Len returns the number of calibrated sliders
func (c *Calibration) Len() int {
	if c == nil {
		return 0
	}

	return len(c.Sliders)
}

// Validate checks every slider and returns an error naming all of the invalid ones (1-based, as users count them)
func (c *Calibration) Validate() error {
	if c == nil {
		return nil
	}

	var problems []string

	for _, idx := range c.sortedIndices() {
		if idx < 0 {
			problems = append(problems, fmt.Sprintf("slider index %d is negative", idx))
			continue
		}

		if err := c.Sliders[idx].Validate(); err != nil {
			problems = append(problems, fmt.Sprintf("slider %d: %v", idx+1, err))
		}
	}

	if len(problems) > 0 {
		return fmt.Errorf("invalid calibration: %s", strings.Join(problems, "; "))
	}

	return nil
}

func (c *Calibration) sortedIndices() []int {
	indices := make([]int, 0, len(c.Sliders))
	for idx := range c.Sliders {
		indices = append(indices, idx)
	}

	sort.Ints(indices)

	return indices
}

func abs(v int) int {
	if v < 0 {
		return -v
	}

	return v
}
