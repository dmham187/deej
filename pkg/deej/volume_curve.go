package deej

import (
	"math"
	"sort"
	"strconv"
	"strings"
)

// Volume curves (ADR-0014). Windows takes a volume between 0 and 1 and, for apps, treats it as a plain
// amplitude: 0.5 is about -6 dB and 0.1 about -20 dB. The ear hears loudness logarithmically, so with a linear
// slider almost everything audible happens in the lower third. A mixing console fader is not linear either.
// The curve sits between the slider and Windows. It changes what is applied, not what the slider reports:
// the live bars on the settings page and the calibration still show the position of the slider

const (

	// the slider position is applied as it is (what deej always did)
	curveLinear = "linear"

	// the slider position is a level in dB, like on a mixing console: the top is 0 dB, the bottom is silent
	curveLog = "log"

	defaultCurveRangeDB = 40.0
	minCurveRangeDB     = 10.0
	maxCurveRangeDB     = 80.0
)

// applyVolumeCurve turns a slider position between 0 and 1 into the volume to apply. 0 stays 0 and 1 stays 1
func applyVolumeCurve(curve string, rangeDB float64, position float32) float32 {
	if position <= 0 {
		return 0
	}

	if position >= 1 {
		return 1
	}

	if curve != curveLog {
		return position
	}

	// the level falls by rangeDB from the top to the bottom. The bottom would still be audible
	// (-rangeDB), so the whole curve is moved down by that floor, to make the lowest position silent
	floor := math.Pow(10, -rangeDB/20)
	gain := math.Pow(10, (float64(position)-1)*rangeDB/20)

	return float32((gain - floor) / (1 - floor))
}

func validCurve(name string) bool {
	return name == curveLinear || name == curveLog
}

// volumeFor is the volume to apply for a slider position, with the curve that is set for this slider
func (cc *CanonicalConfig) volumeFor(sliderIdx int, position float32) float32 {
	curve := cc.VolumeCurve

	if override, ok := cc.SliderCurves[sliderIdx]; ok {
		curve = override
	}

	return applyVolumeCurve(curve, cc.VolumeCurveRangeDB, position)
}

// loadVolumeCurves reads volume_curve, volume_curve_range_db and slider_curves. Anything invalid is reported
// and replaced by the default, so a typo never stops deej
func (cc *CanonicalConfig) loadVolumeCurves() {
	cc.VolumeCurve = curveLinear
	cc.VolumeCurveRangeDB = defaultCurveRangeDB
	cc.SliderCurves = map[int]string{}

	if name := strings.ToLower(strings.TrimSpace(cc.userConfig.GetString(configKeyVolumeCurve))); name != "" {
		if validCurve(name) {
			cc.VolumeCurve = name
		} else {
			cc.logger.Warnw("Unknown volume curve specified, using linear",
				"key", configKeyVolumeCurve, "value", name)
		}
	}

	if cc.userConfig.IsSet(configKeyVolumeCurveRange) {
		rangeDB := cc.userConfig.GetFloat64(configKeyVolumeCurveRange)

		if rangeDB >= minCurveRangeDB && rangeDB <= maxCurveRangeDB {
			cc.VolumeCurveRangeDB = rangeDB
		} else {
			cc.logger.Warnw("Volume curve range out of bounds, using the default",
				"key", configKeyVolumeCurveRange, "value", rangeDB, "min", minCurveRangeDB, "max", maxCurveRangeDB,
				"default", defaultCurveRangeDB)
		}
	}

	overrides := cc.userConfig.GetStringMapString(configKeySliderCurves)

	keys := make([]string, 0, len(overrides))
	for key := range overrides {
		keys = append(keys, key)
	}

	sort.Strings(keys)

	for _, key := range keys {
		index, err := strconv.Atoi(strings.TrimSpace(key))
		name := strings.ToLower(strings.TrimSpace(overrides[key]))

		if err != nil || index < 0 || !validCurve(name) {
			cc.logger.Warnw("Ignoring an invalid entry in slider_curves",
				"key", configKeySliderCurves, "slider", key, "curve", name)

			continue
		}

		cc.SliderCurves[index] = name
	}
}
