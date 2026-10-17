package deej

import (
	"errors"
	"fmt"
	"strconv"
	"strings"
)

// Parsing and checking of the controller settings (ADR-0012): the "!caps" answer of the firmware and the
// list of slider pins from config.yaml

const (

	// the version of the settings protocol this client speaks. A firmware reporting a higher one is still used
	// with the fields known here, ignoring the rest
	controllerProtocolVersion = 1

	// no controller supports more sliders than this, whatever "!caps" says. It is the limit config.yaml is
	// checked against before a controller has reported its own
	maxControllerSliders = 8
)

// controllerCaps is what a firmware with settings support reports on "?caps"
type controllerCaps struct {
	protocol int
	firmware string

	// pins that may be used for sliders
	pins []int

	// the most sliders the firmware can handle
	max int
}

// parseControllerCaps reads "!caps|<protocol>|fw=<version>|pins=<gpio,gpio,...>|max=<n>". Unknown fields
// are ignored so that later firmware versions can add some
func parseControllerCaps(message firmwareMessage) (controllerCaps, error) {
	var caps controllerCaps

	protocol, err := strconv.Atoi(message.code)
	if err != nil || protocol < 1 {
		return caps, fmt.Errorf("bad protocol version %q", message.code)
	}

	caps.protocol = protocol

	for _, field := range strings.Split(message.text, "|") {
		parts := strings.SplitN(field, "=", 2)
		if len(parts) != 2 {
			continue
		}

		switch strings.ToLower(parts[0]) {
		case "fw":
			caps.firmware = strings.TrimSpace(parts[1])

		case "pins":
			caps.pins, err = parseIntList(parts[1])
			if err != nil {
				return caps, fmt.Errorf("bad pins %q: %w", parts[1], err)
			}

		case "max":
			caps.max, err = strconv.Atoi(strings.TrimSpace(parts[1]))
			if err != nil {
				return caps, fmt.Errorf("bad max %q", parts[1])
			}
		}
	}

	if len(caps.pins) == 0 {
		return caps, errors.New("no pins reported")
	}

	if caps.max < 1 || caps.max > maxControllerSliders {
		return caps, fmt.Errorf("max %d is not between 1 and %d", caps.max, maxControllerSliders)
	}

	return caps, nil
}

// parseIntList reads "0,1,2" as non-negative whole numbers
func parseIntList(text string) ([]int, error) {
	var out []int

	for _, part := range strings.Split(text, ",") {
		value, err := strconv.Atoi(strings.TrimSpace(part))
		if err != nil || value < 0 {
			return nil, fmt.Errorf("%q is not a pin number", part)
		}

		out = append(out, value)
	}

	return out, nil
}

// parseControllerPins reads the value of controller.pins as viper delivers it. It must be a list of 1 to
// maxControllerSliders different, non-negative whole numbers
func parseControllerPins(raw interface{}) ([]int, error) {
	var items []interface{}

	switch list := raw.(type) {
	case []interface{}:
		items = list

	case []int:
		for _, item := range list {
			items = append(items, item)
		}

	default:
		return nil, errors.New("must be a list of GPIO numbers, like [0, 1, 2]")
	}

	pins := make([]int, 0, len(items))

	for _, item := range items {
		var value int

		switch number := item.(type) {
		case int:
			value = number
		case int64:
			value = int(number)
		case uint64:
			value = int(number)
		default:
			return nil, fmt.Errorf("%v is not a whole number", item)
		}

		pins = append(pins, value)
	}

	return pins, validatePinList(pins, nil, maxControllerSliders)
}

// validatePinList checks a pin list: 1..max entries, none negative, none twice and, if allowed isn't nil,
// every one of them allowed
func validatePinList(pins []int, allowed []int, max int) error {
	if len(pins) == 0 {
		return errors.New("the list is empty")
	}

	if len(pins) > max {
		return fmt.Errorf("%d pins are more than the %d sliders possible", len(pins), max)
	}

	seen := map[int]bool{}

	for _, pin := range pins {
		switch {
		case pin < 0:
			return fmt.Errorf("pin %d is negative", pin)

		case seen[pin]:
			return fmt.Errorf("pin %d is listed twice", pin)

		case allowed != nil && !containsInt(allowed, pin):
			return fmt.Errorf("pin %d can't be used, the controller offers %s", pin, formatInts(allowed))
		}

		seen[pin] = true
	}

	return nil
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

func copyInts(list []int) []int {
	if list == nil {
		return nil
	}

	return append([]int{}, list...)
}

// formatInts renders a list as "0,1,2", the way the protocol writes it
func formatInts(list []int) string {
	parts := make([]string, len(list))
	for i, value := range list {
		parts[i] = strconv.Itoa(value)
	}

	return strings.Join(parts, ",")
}
