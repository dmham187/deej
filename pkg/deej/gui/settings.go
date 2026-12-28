package gui

import (
	"encoding/json"
	"fmt"
	"regexp"
	"sort"
	"strconv"
	"strings"
)

// Settings is the part of config.yaml the GUI edits. SliderMapping is keyed by the slider index as a string,
// like in the file
type Settings struct {
	SliderMapping               map[string][]string `json:"slider_mapping"`
	InvertSliders               bool                `json:"invert_sliders"`
	COMPort                     string              `json:"com_port"`
	BaudRate                    int                 `json:"baud_rate"`
	NoiseReduction              string              `json:"noise_reduction"`
	USBIDs                      []string            `json:"usb_ids"`
	ReconnectMaxIntervalSeconds int                 `json:"reconnect_max_interval_seconds"`
	ConnectionTimeoutSeconds    int                 `json:"connection_timeout_seconds"`
	Controller                  ControllerSettings  `json:"controller"`

	// the volume curve (ADR-0014): "linear" or "log", how steep "log" is in dB, and a different curve for single
	// sliders (keyed by the slider index as a string, like SliderMapping). A slider without an entry uses VolumeCurve
	VolumeCurve        string            `json:"volume_curve"`
	VolumeCurveRangeDB float64           `json:"volume_curve_range_db"`
	SliderCurves       map[string]string `json:"slider_curves"`
}

// UnmarshalJSON lets a request that doesn't know the volume curve settings (no such fields) mean the defaults,
// like a request without the controller section means the firmware defaults
func (s *Settings) UnmarshalJSON(data []byte) error {
	type plain Settings

	p := plain(*s)

	if p.VolumeCurve == "" {
		p.VolumeCurve = curveLinear
	}

	if p.VolumeCurveRangeDB == 0 {
		p.VolumeCurveRangeDB = defaultCurveRangeDB
	}

	if err := json.Unmarshal(data, &p); err != nil {
		return err
	}

	*s = Settings(p)

	return nil
}

// ControllerSettings is the controller: section of config.yaml (ADR-0012)
type ControllerSettings struct {

	// Pins are the GPIO numbers of the sliders, slider 0 first. Empty means the firmware's own defaults, and
	// no controller: section in the file
	Pins []int `json:"pins"`
}

// config.yaml keys. They match the ones in pkg/deej/config.go
const (
	keySliderMapping = "slider_mapping"
	keyInvert        = "invert_sliders"
	keyCOMPort       = "com_port"
	keyBaudRate      = "baud_rate"
	keyNoise         = "noise_reduction"
	keyUSBIDs        = "usb_ids"
	keyReconnect     = "reconnect_max_interval_seconds"
	keyTimeout       = "connection_timeout_seconds"
	keyController    = "controller"
	keyPins          = "pins"

	keyVolumeCurve      = "volume_curve"
	keyVolumeCurveRange = "volume_curve_range_db"
	keySliderCurves     = "slider_curves"
)

// the defaults deej uses for keys that are missing from the file
const (
	defaultCOMPort        = "auto"
	defaultBaudRate       = 9600
	defaultNoiseReduction = "default"
	defaultReconnect      = 10
	defaultTimeout        = 5

	// the same as in pkg/deej/volume_curve.go
	curveLinear         = "linear"
	curveLog            = "log"
	defaultCurveRangeDB = 20.0
	minCurveRangeDB     = 10.0
	maxCurveRangeDB     = 80.0

	maxSliderIndex = 255
	maxTargetLen   = 200

	// the most sliders any controller supports (pkg/deej/serial_caps.go). The controller itself may say less
	maxControllerSliders = 8
)

// DefaultSettings returns what deej uses when config.yaml is empty or missing
func DefaultSettings() Settings {
	return Settings{
		SliderMapping:               map[string][]string{"0": {"master"}},
		COMPort:                     defaultCOMPort,
		BaudRate:                    defaultBaudRate,
		NoiseReduction:              defaultNoiseReduction,
		USBIDs:                      []string{},
		ReconnectMaxIntervalSeconds: defaultReconnect,
		ConnectionTimeoutSeconds:    defaultTimeout,
		Controller:                  ControllerSettings{Pins: []int{}},
		VolumeCurve:                 curveLinear,
		VolumeCurveRangeDB:          defaultCurveRangeDB,
		SliderCurves:                map[string]string{},
	}
}

// FieldError is a validation problem with one field
type FieldError struct {

	// Field is the path of the offending value: "baud_rate", "slider_mapping.2", "usb_ids.1"
	Field string `json:"field"`

	// Code is stable and has a translation under errors.<code>
	Code string `json:"code"`

	// Message is English text, also the fallback if the page has no translation
	Message string `json:"message"`

	Params map[string]interface{} `json:"params,omitempty"`
}

// Validation error codes (also the keys errors.<code> of the locale files)
const (
	CodeBaudRateInvalid      = "baud_rate_invalid"
	CodeReconnectInvalid     = "reconnect_interval_invalid"
	CodeTimeoutInvalid       = "connection_timeout_invalid"
	CodeNoiseInvalid         = "noise_reduction_invalid"
	CodeUSBIDInvalid         = "usb_id_invalid"
	CodeCOMPortEmpty         = "com_port_empty"
	CodeCOMPortInvalid       = "com_port_invalid"
	CodeSliderIndexInvalid   = "slider_index_invalid"
	CodeSliderIndexDuplicate = "slider_index_duplicate"
	CodeTargetEmpty          = "target_empty"
	CodeTargetInvalid        = "target_invalid"
	CodeTargetTooLong        = "target_too_long"
	CodeValidationFailed     = "validation_failed"
	CodeConfigChanged        = "config_changed"
	CodeConfigUnreadable     = "config_unreadable"
	CodeWriteFailed          = "write_failed"
	CodeBadRequest           = "bad_request"
	CodeNotConnected         = "not_connected"
	CodeBusy                 = "busy"
	CodeInternal             = "internal"
	CodeBadHost              = "bad_host"
	CodeBadToken             = "bad_token"
	CodeBadOrigin            = "bad_origin"
	CodeNotFound             = "not_found"
	CodeMethodNotAllowed     = "method_not_allowed"
	CodeCalibrationNA        = "calibration_unavailable"
	CodeAutostartFailed      = "autostart_failed"
	CodeUnsupportedMediaType = "unsupported_media_type"

	CodePinInvalid    = "controller_pin_invalid"
	CodePinDuplicate  = "controller_pin_duplicate"
	CodePinNotAllowed = "controller_pin_not_allowed"
	CodeTooManyPins   = "controller_too_many_pins"

	CodeCurveInvalid       = "volume_curve_invalid"
	CodeCurveRangeInvalid  = "volume_curve_range_invalid"
	CodeSliderCurveInvalid = "slider_curve_invalid"
)

// AllErrorCodes lists every error code the server can send, so that a test can check the locale has them
func AllErrorCodes() []string {
	return []string{
		CodeBaudRateInvalid, CodeReconnectInvalid, CodeTimeoutInvalid, CodeNoiseInvalid, CodeUSBIDInvalid,
		CodeCOMPortEmpty, CodeCOMPortInvalid, CodeSliderIndexInvalid, CodeSliderIndexDuplicate, CodeTargetEmpty, CodeTargetInvalid,
		CodeTargetTooLong, CodeValidationFailed, CodeConfigChanged, CodeConfigUnreadable, CodeWriteFailed,
		CodeBadRequest, CodeNotConnected, CodeBusy, CodeInternal, CodeBadHost, CodeBadToken, CodeBadOrigin,
		CodeNotFound, CodeMethodNotAllowed, CodeCalibrationNA, CodeAutostartFailed, CodeUnsupportedMediaType,
		CodePinInvalid, CodePinDuplicate, CodePinNotAllowed, CodeTooManyPins,
		CodeCurveInvalid, CodeCurveRangeInvalid, CodeSliderCurveInvalid,
	}
}

// up to 8 hex digits, like the parser in pkg/deej/serial_discovery.go, so the page never refuses what deej accepts
var usbIDPattern = regexp.MustCompile(`^[0-9A-Fa-f]{1,8}:([0-9A-Fa-f]{1,8}|\*)$`)

var noiseLevels = []string{"low", "default", "high"}

func validCurve(name string) bool {
	return name == curveLinear || name == curveLog
}

// Validate checks the settings with the rules of pkg/deej/config.go and returns normalised settings
// (trimmed names, "auto" in lower case, no duplicate targets, no empty sliders) plus all problems found.
// The slider pins are only checked against the limits every controller has, see ValidateFor
func (s Settings) Validate() (Settings, []FieldError) {
	return s.ValidateFor(ControllerInfo{})
}

// ValidateFor is Validate, and additionally checks controller.pins against what the connected controller
// reported (allowed pins, most sliders), if it did
func (s Settings) ValidateFor(controller ControllerInfo) (Settings, []FieldError) {
	var problems []FieldError

	out := s
	out.SliderMapping = map[string][]string{}
	out.Controller.Pins = []int{}

	problems = append(problems, validatePins(s.Controller.Pins, controller)...)

	if len(s.Controller.Pins) > 0 {
		out.Controller.Pins = append([]int{}, s.Controller.Pins...)
	}

	// baud rate and intervals
	if s.BaudRate <= 0 {
		problems = append(problems, FieldError{Field: keyBaudRate, Code: CodeBaudRateInvalid,
			Message: "The baud rate must be greater than 0."})
	}

	if s.ReconnectMaxIntervalSeconds < 1 {
		problems = append(problems, FieldError{Field: keyReconnect, Code: CodeReconnectInvalid,
			Message: "The reconnect interval must be at least 1 second."})
	}

	if s.ConnectionTimeoutSeconds < 0 {
		problems = append(problems, FieldError{Field: keyTimeout, Code: CodeTimeoutInvalid,
			Message: "The connection timeout must be 0 (off) or more seconds."})
	}

	// noise reduction
	out.NoiseReduction = strings.ToLower(strings.TrimSpace(s.NoiseReduction))
	if !containsString(noiseLevels, out.NoiseReduction) {
		problems = append(problems, FieldError{Field: keyNoise, Code: CodeNoiseInvalid,
			Message: "Noise reduction must be low, default or high."})
	}

	// port
	out.COMPort = strings.TrimSpace(s.COMPort)

	switch {
	case out.COMPort == "":
		problems = append(problems, FieldError{Field: keyCOMPort, Code: CodeCOMPortEmpty,
			Message: "Choose automatic detection or enter a port name."})

	case strings.ContainsAny(out.COMPort, "\r\n\t"):
		problems = append(problems, FieldError{Field: keyCOMPort, Code: CodeCOMPortInvalid,
			Message: "The port name contains invalid characters."})

	case strings.EqualFold(out.COMPort, defaultCOMPort):
		out.COMPort = defaultCOMPort
	}

	// usb ids
	out.USBIDs = []string{}

	for i, id := range s.USBIDs {
		id = strings.TrimSpace(id)

		if !usbIDPattern.MatchString(id) {
			problems = append(problems, FieldError{Field: fmt.Sprintf("%s.%d", keyUSBIDs, i), Code: CodeUSBIDInvalid,
				Message: fmt.Sprintf("%q is not a USB ID like 303A:1001 or 303A:*.", id),
				Params:  map[string]interface{}{"value": id}})

			continue
		}

		out.USBIDs = append(out.USBIDs, strings.ToUpper(id))
	}

	// slider mapping
	seen := map[int]bool{}

	for key, targets := range s.SliderMapping {
		index, err := strconv.Atoi(strings.TrimSpace(key))
		field := keySliderMapping + "." + key

		if err != nil || index < 0 || index > maxSliderIndex {
			problems = append(problems, FieldError{Field: field, Code: CodeSliderIndexInvalid,
				Message: fmt.Sprintf("%q is not a valid slider number (0..%d).", key, maxSliderIndex),
				Params:  map[string]interface{}{"value": key, "max": maxSliderIndex}})

			continue
		}

		field = keySliderMapping + "." + strconv.Itoa(index)

		// "1" and "01" are the same slider, and map order would decide which of them wins
		if seen[index] {
			problems = append(problems, FieldError{Field: field, Code: CodeSliderIndexDuplicate,
				Message: fmt.Sprintf("Slider %d is listed more than once.", index),
				Params:  map[string]interface{}{"index": index}})

			continue
		}

		seen[index] = true
		cleaned := []string{}

		for _, target := range targets {
			target = strings.TrimSpace(target)

			switch {
			case target == "":
				problems = append(problems, FieldError{Field: field, Code: CodeTargetEmpty,
					Message: fmt.Sprintf("Slider %d has an empty target.", index),
					Params:  map[string]interface{}{"index": index}})

			case strings.ContainsAny(target, "\r\n") || hasControlChars(target):
				problems = append(problems, FieldError{Field: field, Code: CodeTargetInvalid,
					Message: fmt.Sprintf("A target of slider %d contains invalid characters.", index),
					Params:  map[string]interface{}{"index": index}})

			case len([]rune(target)) > maxTargetLen:
				problems = append(problems, FieldError{Field: field, Code: CodeTargetTooLong,
					Message: fmt.Sprintf("A target of slider %d is longer than %d characters.", index, maxTargetLen),
					Params:  map[string]interface{}{"index": index, "max": maxTargetLen}})

			case !containsString(cleaned, target):
				cleaned = append(cleaned, target)
			}
		}

		// a slider without targets is simply not mapped
		if len(cleaned) > 0 {
			out.SliderMapping[strconv.Itoa(index)] = cleaned
		}
	}

	problems = append(problems, s.validateCurves(&out)...)

	sort.Slice(problems, func(i, j int) bool {
		if problems[i].Field != problems[j].Field {
			return problems[i].Field < problems[j].Field
		}

		return problems[i].Code < problems[j].Code
	})

	return out, problems
}

// validateCurves checks the volume curve settings with the rules of pkg/deej/volume_curve.go and puts the
// normalised values (trimmed, lower case names) into out. Unlike deej, which ignores bad values, the page
// refuses them, so that nothing wrong is ever written
func (s Settings) validateCurves(out *Settings) []FieldError {
	var problems []FieldError

	out.SliderCurves = map[string]string{}

	// an empty name is what deej treats as "not set"
	out.VolumeCurve = strings.ToLower(strings.TrimSpace(s.VolumeCurve))
	if out.VolumeCurve == "" {
		out.VolumeCurve = curveLinear
	}

	if !validCurve(out.VolumeCurve) {
		problems = append(problems, FieldError{Field: keyVolumeCurve, Code: CodeCurveInvalid,
			Message: "Choose the linear or the logarithmic volume curve."})
	}

	// NaN fails both comparisons
	if !(s.VolumeCurveRangeDB >= minCurveRangeDB && s.VolumeCurveRangeDB <= maxCurveRangeDB) {
		problems = append(problems, FieldError{Field: keyVolumeCurveRange, Code: CodeCurveRangeInvalid,
			Message: fmt.Sprintf("The range of the logarithmic curve must be between %g and %g dB.", minCurveRangeDB, maxCurveRangeDB),
			Params:  map[string]interface{}{"min": minCurveRangeDB, "max": maxCurveRangeDB}})
	}

	seen := map[int]bool{}

	for key, name := range s.SliderCurves {
		index, err := strconv.Atoi(strings.TrimSpace(key))
		field := keySliderCurves + "." + key

		if err != nil || index < 0 || index > maxSliderIndex {
			problems = append(problems, FieldError{Field: field, Code: CodeSliderIndexInvalid,
				Message: fmt.Sprintf("%q is not a valid slider number (0..%d).", key, maxSliderIndex),
				Params:  map[string]interface{}{"value": key, "max": maxSliderIndex}})

			continue
		}

		field = keySliderCurves + "." + strconv.Itoa(index)

		if seen[index] {
			problems = append(problems, FieldError{Field: field, Code: CodeSliderIndexDuplicate,
				Message: fmt.Sprintf("Slider %d is listed more than once.", index),
				Params:  map[string]interface{}{"index": index}})

			continue
		}

		seen[index] = true
		name = strings.ToLower(strings.TrimSpace(name))

		if !validCurve(name) {
			problems = append(problems, FieldError{Field: field, Code: CodeSliderCurveInvalid,
				Message: fmt.Sprintf("Choose the linear or the logarithmic curve for slider %d.", index),
				Params:  map[string]interface{}{"index": index}})

			continue
		}

		out.SliderCurves[strconv.Itoa(index)] = name
	}

	return problems
}

// validatePins applies the rules of the firmware and of pkg/deej/serial_caps.go: 1..max different, non-negative
// GPIO numbers, each of them among the controller's allowed pins if it reported any
func validatePins(pins []int, controller ControllerInfo) []FieldError {
	var problems []FieldError

	max := maxControllerSliders
	if controller.Supported && controller.MaxSliders > 0 && controller.MaxSliders < max {
		max = controller.MaxSliders
	}

	if len(pins) > max {
		problems = append(problems, FieldError{Field: keyController + "." + keyPins, Code: CodeTooManyPins,
			Message: fmt.Sprintf("The controller supports at most %d sliders.", max),
			Params:  map[string]interface{}{"max": max, "count": len(pins)}})
	}

	seen := map[int]int{}
	checkAllowed := controller.Supported && len(controller.AllowedPins) > 0

	for i, pin := range pins {
		field := fmt.Sprintf("%s.%s.%d", keyController, keyPins, i)
		_, duplicate := seen[pin]

		switch {
		case pin < 0:
			problems = append(problems, FieldError{Field: field, Code: CodePinInvalid,
				Message: fmt.Sprintf("%d is not a valid pin number.", pin),
				Params:  map[string]interface{}{"pin": pin, "n": i}})

		case duplicate:
			problems = append(problems, FieldError{Field: field, Code: CodePinDuplicate,
				Message: fmt.Sprintf("Pin %d is used by another slider already.", pin),
				Params:  map[string]interface{}{"pin": pin, "n": i}})

		case checkAllowed && !containsInt(controller.AllowedPins, pin):
			problems = append(problems, FieldError{Field: field, Code: CodePinNotAllowed,
				Message: fmt.Sprintf("Pin %d can't be used for a slider on this controller.", pin),
				Params:  map[string]interface{}{"pin": pin, "n": i}})
		}

		seen[pin] = i
	}

	return problems
}

func containsInt(list []int, value int) bool {
	for _, item := range list {
		if item == value {
			return true
		}
	}

	return false
}

func equalInts(a, b []int) bool {
	if len(a) != len(b) {
		return false
	}

	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}

	return true
}

func hasControlChars(s string) bool {
	for _, r := range s {
		if r < 0x20 || r == 0x7f {
			return true
		}
	}

	return false
}

func containsString(list []string, s string) bool {
	for _, item := range list {
		if item == s {
			return true
		}
	}

	return false
}

// sortedSliderKeys returns the slider indexes of a mapping in ascending numerical order
func sortedSliderKeys(m map[string][]string) []string {
	keys := make([]string, 0, len(m))
	for key := range m {
		keys = append(keys, key)
	}

	sort.Slice(keys, func(i, j int) bool {
		a, errA := strconv.Atoi(keys[i])
		b, errB := strconv.Atoi(keys[j])

		if errA == nil && errB == nil {
			return a < b
		}

		return keys[i] < keys[j]
	})

	return keys
}

// equalSettings compares two settings as the config file would see them
func equalSettings(a, b Settings) bool {
	if a.InvertSliders != b.InvertSliders || a.COMPort != b.COMPort || a.BaudRate != b.BaudRate ||
		a.NoiseReduction != b.NoiseReduction || a.ReconnectMaxIntervalSeconds != b.ReconnectMaxIntervalSeconds ||
		a.ConnectionTimeoutSeconds != b.ConnectionTimeoutSeconds || a.VolumeCurve != b.VolumeCurve ||
		a.VolumeCurveRangeDB != b.VolumeCurveRangeDB || !equalCurves(a.SliderCurves, b.SliderCurves) {
		return false
	}

	return equalStrings(a.USBIDs, b.USBIDs) && equalMappings(a.SliderMapping, b.SliderMapping) &&
		equalInts(a.Controller.Pins, b.Controller.Pins)
}

func equalStrings(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}

	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}

	return true
}

func equalMappings(a, b map[string][]string) bool {
	if len(a) != len(b) {
		return false
	}

	for key, targets := range a {
		other, ok := b[key]
		if !ok || !equalStrings(targets, other) {
			return false
		}
	}

	return true
}

func equalCurves(a, b map[string]string) bool {
	if len(a) != len(b) {
		return false
	}

	for key, name := range a {
		if other, ok := b[key]; !ok || other != name {
			return false
		}
	}

	return true
}
