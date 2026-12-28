package deej

import (
	"math"
	"testing"
)

func TestLinearCurveChangesNothing(t *testing.T) {
	for _, position := range []float32{0, 0.01, 0.25, 0.5, 0.99, 1} {
		if got := applyVolumeCurve(curveLinear, 40, position); got != position {
			t.Errorf("linear %v -> %v", position, got)
		}
	}

	// an unknown name behaves like linear too
	if got := applyVolumeCurve("nonsense", 40, 0.3); got != 0.3 {
		t.Errorf("unknown curve changed the value: %v", got)
	}
}

func TestLogCurveEndsAreFixed(t *testing.T) {
	for _, rangeDB := range []float64{10, 40, 80} {
		if got := applyVolumeCurve(curveLog, rangeDB, 0); got != 0 {
			t.Errorf("range %v: bottom is %v, want silence", rangeDB, got)
		}

		if got := applyVolumeCurve(curveLog, rangeDB, 1); got != 1 {
			t.Errorf("range %v: top is %v, want 1", rangeDB, got)
		}
	}
}

func TestLogCurveIsMonotonicAndBelowLinear(t *testing.T) {
	previous := float32(-1)

	for i := 0; i <= 100; i++ {
		position := float32(i) / 100
		got := applyVolumeCurve(curveLog, 40, position)

		if got < previous {
			t.Fatalf("not monotonic at %v: %v after %v", position, got, previous)
		}

		if position > 0 && position < 1 && got >= position {
			t.Fatalf("at %v the log curve should be quieter than linear, got %v", position, got)
		}

		previous = got
	}
}

func TestLogCurveHalfwayIsAboutMinusTwentyDB(t *testing.T) {
	got := float64(applyVolumeCurve(curveLog, 40, 0.5))
	db := 20 * math.Log10(got)

	// 40 dB range: the middle of the travel is 20 dB down, a little lower because of the floor that makes the bottom silent
	if db > -19.5 || db < -22 {
		t.Fatalf("halfway is %.2f dB, want about -20 dB", db)
	}
}

func TestSteeperRangeIsQuieterInTheMiddle(t *testing.T) {
	gentle := applyVolumeCurve(curveLog, 20, 0.5)
	steep := applyVolumeCurve(curveLog, 60, 0.5)

	if !(steep < gentle) {
		t.Fatalf("a bigger range must be quieter in the middle: %v vs %v", steep, gentle)
	}
}

func TestVolumeCurvesFromConfig(t *testing.T) {
	cases := []struct {
		name  string
		yaml  string
		curve string
		rng   float64
		slide map[int]string
		warn  bool
	}{
		{"nothing set", "com_port: auto\n", curveLinear, defaultCurveRangeDB, map[int]string{}, false},
		{"global log", "volume_curve: log\n", curveLog, defaultCurveRangeDB, map[int]string{}, false},
		{"upper case and spaces", "volume_curve: \" LOG \"\n", curveLog, defaultCurveRangeDB, map[int]string{}, false},
		{"range", "volume_curve: log\nvolume_curve_range_db: 55\n", curveLog, 55, map[int]string{}, false},
		{"fractional range", "volume_curve_range_db: 32.5\n", curveLinear, 32.5, map[int]string{}, false},
		{"per slider", "slider_curves:\n  0: log\n  2: linear\n", curveLinear, defaultCurveRangeDB, map[int]string{0: curveLog, 2: curveLinear}, false},
		{"per slider overrides", "volume_curve: log\nslider_curves:\n  1: linear\n", curveLog, defaultCurveRangeDB, map[int]string{1: curveLinear}, false},

		{"unknown curve", "volume_curve: loud\n", curveLinear, defaultCurveRangeDB, map[int]string{}, true},
		{"range too small", "volume_curve_range_db: 3\n", curveLinear, defaultCurveRangeDB, map[int]string{}, true},
		{"range too big", "volume_curve_range_db: 500\n", curveLinear, defaultCurveRangeDB, map[int]string{}, true},
		{"bad slider entry", "slider_curves:\n  x: log\n  1: loud\n  -2: log\n  3: log\n", curveLinear, defaultCurveRangeDB, map[int]string{3: curveLog}, true},
	}

	for _, c := range cases {
		c := c

		t.Run(c.name, func(t *testing.T) {
			cc, logs := configFromYAML(t, c.yaml)

			if cc.VolumeCurve != c.curve {
				t.Errorf("curve = %q, want %q", cc.VolumeCurve, c.curve)
			}

			if cc.VolumeCurveRangeDB != c.rng {
				t.Errorf("range = %v, want %v", cc.VolumeCurveRangeDB, c.rng)
			}

			if len(cc.SliderCurves) != len(c.slide) {
				t.Errorf("slider curves = %v, want %v", cc.SliderCurves, c.slide)
			}

			for index, want := range c.slide {
				if cc.SliderCurves[index] != want {
					t.Errorf("slider %d = %q, want %q", index, cc.SliderCurves[index], want)
				}
			}

			if warned := logs.Len() > 0; warned != c.warn {
				t.Errorf("warned = %v (%v), want %v", warned, logs.All(), c.warn)
			}
		})
	}
}

func TestVolumeForUsesTheCurveOfTheSlider(t *testing.T) {
	cc, _ := configFromYAML(t, "volume_curve: linear\nslider_curves:\n  1: log\n")

	if got := cc.volumeFor(0, 0.5); got != 0.5 {
		t.Errorf("slider 0 should stay linear, got %v", got)
	}

	if got := cc.volumeFor(1, 0.5); got >= 0.2 {
		t.Errorf("slider 1 should use the log curve, got %v", got)
	}
}
