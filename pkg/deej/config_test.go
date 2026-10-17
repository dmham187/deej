package deej

import (
	"strings"
	"testing"

	"github.com/spf13/viper"
	"go.uber.org/zap"
	"go.uber.org/zap/zaptest/observer"
)

// configFromYAML parses a config file the way Load does, without touching the disk, and returns the log too
func configFromYAML(t *testing.T, yaml string) (*CanonicalConfig, *observer.ObservedLogs) {
	t.Helper()

	core, logs := observer.New(zap.WarnLevel)

	user := viper.New()
	user.SetConfigType(configType)
	user.SetDefault(configKeySliderMapping, map[string][]string{})
	user.SetDefault(configKeyBaudRate, defaultBaudRate)
	user.SetDefault(configKeyReconnectMaxSeconds, defaultReconnectMaxSeconds)
	user.SetDefault(configKeyConnectionTimeout, defaultConnectionTimeout)

	if err := user.ReadConfig(strings.NewReader(yaml)); err != nil {
		t.Fatalf("read config: %v", err)
	}

	cc := &CanonicalConfig{logger: zap.New(core).Sugar(), userConfig: user, internalConfig: viper.New()}

	if err := cc.populateFromVipers(); err != nil {
		t.Fatalf("populate: %v", err)
	}

	return cc, logs
}

func TestControllerPinsFromConfig(t *testing.T) {
	cases := []struct {
		name string
		yaml string
		want []int
		warn bool
	}{
		{"absent", "com_port: auto\n", nil, false},
		{"section without pins", "controller:\n  other: 1\n", nil, false},
		{"flow list", "controller:\n  pins: [0, 1, 2, 3, 4]\n", []int{0, 1, 2, 3, 4}, false},
		{"block list", "controller:\n  pins:\n    - 4\n    - 0\n", []int{4, 0}, false},
		{"single pin", "controller:\n  pins: [3]\n", []int{3}, false},
		{"upper case keys", "Controller:\n  Pins: [1, 2]\n", []int{1, 2}, false},
		{"flow mapping", "controller: {pins: [2, 1]}\n", []int{2, 1}, false},
		{"eight sliders", "controller:\n  pins: [0, 1, 2, 3, 4, 5, 6, 7]\n", []int{0, 1, 2, 3, 4, 5, 6, 7}, false},

		{"empty list", "controller:\n  pins: []\n", nil, true},
		{"too many", "controller:\n  pins: [0, 1, 2, 3, 4, 5, 6, 7, 8]\n", nil, true},
		{"duplicate", "controller:\n  pins: [1, 1]\n", nil, true},
		{"negative", "controller:\n  pins: [-1, 2]\n", nil, true},
		{"not a number", "controller:\n  pins: [a, 1]\n", nil, true},
		{"fraction", "controller:\n  pins: [1.5]\n", nil, true},
		{"scalar", "controller:\n  pins: 3\n", nil, true},
		{"text", "controller:\n  pins: \"0,1\"\n", nil, true},
		{"null entry", "controller:\n  pins: [~, 1]\n", nil, true},
		{"controller is not a mapping", "controller: yes\n", nil, false},
	}

	for _, c := range cases {
		c := c

		t.Run(c.name, func(t *testing.T) {
			cc, logs := configFromYAML(t, c.yaml)

			if !equalInts(cc.ControllerPins, c.want) || (cc.ControllerPins == nil) != (c.want == nil) {
				t.Errorf("pins = %v, want %v", cc.ControllerPins, c.want)
			}

			if cc.ControllerPinsInvalid != c.warn {
				t.Errorf("ControllerPinsInvalid = %v, want %v", cc.ControllerPinsInvalid, c.warn)
			}

			if warned := logs.Len() > 0; warned != c.warn {
				t.Errorf("warned = %v (%v), want %v", warned, logs.All(), c.warn)
			}
		})
	}
}
