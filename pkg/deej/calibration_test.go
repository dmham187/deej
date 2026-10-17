package deej

import (
	"math"
	"strings"
	"testing"
)

func near(a float32, b float32) bool {
	return math.Abs(float64(a-b)) < 0.0001
}

func TestSliderCalibrationScalar(t *testing.T) {
	increasing := SliderCalibration{Raw0: 12, Raw50: 508, Raw100: 1010}
	decreasing := SliderCalibration{Raw0: 1012, Raw50: 530, Raw100: 9}
	skewed := SliderCalibration{Raw0: 100, Raw50: 200, Raw100: 900}

	tests := []struct {
		name string
		cal  SliderCalibration
		raw  int
		want float32
	}{
		{"increasing at 0%", increasing, 12, 0},
		{"increasing at 50%", increasing, 508, 0.5},
		{"increasing at 100%", increasing, 1010, 1},
		{"increasing below the bottom stop clamps", increasing, 0, 0},
		{"increasing above the top stop clamps", increasing, 1023, 1},
		{"increasing lower quarter", increasing, 260, 0.25},
		{"increasing upper quarter", increasing, 759, 0.75},
		{"increasing snaps just below the top", increasing, 1006, 1},
		{"increasing just above the snap zone", increasing, 900, 0.5 + 0.5*float32(900-508)/float32(1010-508)},

		{"decreasing at 0%", decreasing, 1012, 0},
		{"decreasing at 50%", decreasing, 530, 0.5},
		{"decreasing at 100%", decreasing, 9, 1},
		{"decreasing beyond the 0% stop clamps", decreasing, 1023, 0},
		{"decreasing beyond the 100% stop clamps", decreasing, 0, 1},
		{"decreasing lower quarter", decreasing, 771, 0.25},
		{"decreasing upper part", decreasing, 270, 0.5 + 0.5*float32(530-270)/float32(530-9)},

		{"skewed middle is not the arithmetic middle", skewed, 200, 0.5},
		{"skewed lower segment", skewed, 150, 0.25},
		{"skewed upper segment", skewed, 550, 0.75},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if err := tt.cal.Validate(); err != nil {
				t.Fatalf("test calibration is invalid: %v", err)
			}

			if got := tt.cal.Scalar(tt.raw); !near(got, tt.want) {
				t.Errorf("Scalar(%d) = %v, want %v", tt.raw, got, tt.want)
			}
		})
	}
}

func TestSliderCalibrationIsMonotonic(t *testing.T) {
	for _, cal := range []SliderCalibration{
		{Raw0: 12, Raw50: 508, Raw100: 1010},
		{Raw0: 1012, Raw50: 530, Raw100: 9},
	} {
		prev := cal.Scalar(0)
		increasing := cal.Raw0 < cal.Raw100

		for raw := 1; raw <= 1023; raw++ {
			got := cal.Scalar(raw)

			if increasing && got < prev || !increasing && got > prev {
				t.Fatalf("%+v: not monotonic at raw %d (%v after %v)", cal, raw, got, prev)
			}

			prev = got
		}
	}
}

func TestSliderCalibrationValidate(t *testing.T) {
	tests := []struct {
		name    string
		cal     SliderCalibration
		wantErr string // substring, empty means valid
	}{
		{"increasing", SliderCalibration{12, 508, 1010}, ""},
		{"decreasing", SliderCalibration{1012, 530, 9}, ""},
		{"full range", SliderCalibration{0, 511, 1023}, ""},
		{"exactly the minimum span", SliderCalibration{100, 140, 180}, ""},
		{"one below the minimum span, lower segment", SliderCalibration{100, 139, 300}, "too close"},
		{"one below the minimum span, upper segment", SliderCalibration{100, 300, 339}, "too close"},
		{"all equal", SliderCalibration{500, 500, 500}, "not strictly"},
		{"middle outside (peak)", SliderCalibration{100, 900, 300}, "not strictly"},
		{"middle outside (valley)", SliderCalibration{900, 100, 700}, "not strictly"},
		{"first two equal", SliderCalibration{300, 300, 900}, "not strictly"},
		{"negative", SliderCalibration{-1, 500, 900}, "outside"},
		{"above range", SliderCalibration{100, 500, 1024}, "outside"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := tt.cal.Validate()

			switch {
			case tt.wantErr == "" && err != nil:
				t.Errorf("unexpected error: %v", err)
			case tt.wantErr != "" && err == nil:
				t.Errorf("expected an error containing %q", tt.wantErr)
			case tt.wantErr != "" && !strings.Contains(err.Error(), tt.wantErr):
				t.Errorf("error %q does not contain %q", err, tt.wantErr)
			}
		})
	}
}

func TestCalibrationFallsBackToLinearWhenUncalibrated(t *testing.T) {
	partial := &Calibration{Sliders: map[int]SliderCalibration{1: {Raw0: 12, Raw50: 508, Raw100: 1010}}}

	for _, c := range []*Calibration{nil, {}, partial} {
		for _, raw := range []int{0, 1, 511, 512, 1000, 1023} {
			want := float32(raw) / 1023.0

			// slider 0 is never calibrated in these setups
			if got := c.Scalar(0, raw); got != want {
				t.Errorf("uncalibrated Scalar(0, %d) = %v, want exactly %v", raw, got, want)
			}
		}
	}

	if !partial.Calibrated(1) || partial.Calibrated(0) || (*Calibration)(nil).Calibrated(0) {
		t.Error("Calibrated() reports the wrong sliders")
	}

	if got := partial.Scalar(1, 508); !near(got, 0.5) {
		t.Errorf("calibrated slider Scalar(1, 508) = %v, want 0.5", got)
	}
}

func TestCalibrationValidateNamesTheBadSliders(t *testing.T) {
	c := &Calibration{Sliders: map[int]SliderCalibration{
		0: {12, 508, 1010},
		2: {500, 500, 500},
		4: {100, 110, 900},
	}}

	err := c.Validate()
	if err == nil {
		t.Fatal("expected an error")
	}

	// sliders are numbered from 1 in messages
	if !strings.Contains(err.Error(), "slider 3") || !strings.Contains(err.Error(), "slider 5") ||
		strings.Contains(err.Error(), "slider 1:") {
		t.Errorf("unexpected message: %v", err)
	}

	if err := (*Calibration)(nil).Validate(); err != nil {
		t.Errorf("nil calibration must be valid, got %v", err)
	}
}
