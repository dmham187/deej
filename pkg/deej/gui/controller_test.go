package gui

import (
	"encoding/json"
	"io/ioutil"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/spf13/viper"
)

// ---- config file: reading and patching controller.pins (ADR-0012)

func viperPins(t *testing.T, content string) interface{} {
	t.Helper()

	v := viper.New()
	v.SetConfigType("yaml")

	if err := v.ReadConfig(strings.NewReader(content)); err != nil {
		t.Fatalf("viper can't read the patched file: %v\n%s", err, content)
	}

	return v.Get("controller.pins")
}

func setPins(pins ...int) func(*Settings) {
	return func(s *Settings) { s.Controller.Pins = append([]int{}, pins...) }
}

func TestControllerPinsAreReadFromTheFile(t *testing.T) {
	cases := []struct {
		name string
		yaml string
		want []int
	}{
		{"no section", "com_port: auto\n", []int{}},
		{"flow", "controller:\n  pins: [0, 1, 2]\n", []int{0, 1, 2}},
		{"block", "controller:\n  pins:\n    - 3\n    - 1\n", []int{3, 1}},
		{"upper case", "Controller:\n  PINS: [4]\n", []int{4}},
		{"flow mapping", "controller: {pins: [2, 0]}\n", []int{2, 0}},
		{"comment", "controller:  # my pins\n  pins: [1, 2]  # slider order\n", []int{1, 2}},
		{"other keys", "controller:\n  later: 1\n  pins: [1]\n", []int{1}},

		// what deej itself treats as absent
		{"empty", "controller:\n  pins: []\n", []int{}},
		{"duplicate", "controller:\n  pins: [1, 1]\n", []int{}},
		{"negative", "controller:\n  pins: [-1]\n", []int{}},
		{"too many", "controller:\n  pins: [0, 1, 2, 3, 4, 5, 6, 7, 8]\n", []int{}},
		{"text", "controller:\n  pins: [a]\n", []int{}},
		{"scalar", "controller:\n  pins: 3\n", []int{}},
		{"section is no mapping", "controller: 3\n", []int{}},
		{"null section", "controller:\n", []int{}},
	}

	for _, c := range cases {
		c := c

		t.Run(c.name, func(t *testing.T) {
			doc, err := parseConfigDoc([]byte(c.yaml))
			if err != nil {
				t.Fatal(err)
			}

			got := doc.settings().Controller.Pins
			if got == nil || !equalInts(got, c.want) {
				t.Errorf("pins = %#v, want %#v", got, c.want)
			}
		})
	}
}

func TestPatchAddsTheSectionAtTheEnd(t *testing.T) {
	in := readExample(t)

	out, changed := mustPatch(t, in, setPins(0, 1, 2))
	if !changed {
		t.Fatal("expected a change")
	}

	removed, added := diffLines(t, in, out)
	if len(removed) != 0 || strings.Join(added, "|") != "controller:|  pins: [0, 1, 2]|" && strings.Join(added, "|") != "controller:|  pins: [0, 1, 2]" {
		t.Errorf("unexpected diff: removed %q added %q", removed, added)
	}

	if !strings.HasPrefix(out, in) {
		t.Error("the existing part of the file must stay as it was")
	}

	if got := viperPins(t, out); !strings.Contains(strings.TrimSpace(toString(got)), "0 1 2") {
		t.Errorf("deej would read %v", got)
	}
}

func toString(v interface{}) string {
	list, _ := v.([]interface{})

	parts := make([]string, len(list))
	for i, item := range list {
		parts[i] = strings.TrimSpace(strings.Replace(strings.Replace(jsonOf(item), "\"", "", -1), ",", "", -1))
	}

	return strings.Join(parts, " ")
}

func jsonOf(v interface{}) string {
	raw, _ := json.Marshal(v)
	return string(raw)
}

func TestPatchAddsTheSectionToAFileWithoutTrailingNewline(t *testing.T) {
	in := "com_port: auto\nbaud_rate: 9600"

	out, _ := mustPatch(t, in, setPins(4, 3))

	if out != "com_port: auto\nbaud_rate: 9600\ncontroller:\n  pins: [4, 3]" {
		t.Errorf("unexpected result %q", out)
	}
}

func TestPatchChangesExistingPinsAndKeepsTheComment(t *testing.T) {
	in := "# my setup\ncontroller:  # the board\n  pins: [0, 1, 2, 3, 4]  # left to right\ncom_port: auto\n"

	out, _ := mustPatch(t, in, setPins(0, 1, 2))

	want := "# my setup\ncontroller:  # the board\n  pins: [0, 1, 2]  # left to right\ncom_port: auto\n"
	if out != want {
		t.Errorf("got  %q\nwant %q", out, want)
	}
}

func TestPatchTurnsABlockListIntoAFlowList(t *testing.T) {
	in := "controller:\n    pins:\n      - 0\n      - 1\nbaud_rate: 9600\n"

	out, _ := mustPatch(t, in, setPins(2, 1))

	if out != "controller:\n    pins: [2, 1]\nbaud_rate: 9600\n" {
		t.Errorf("unexpected result %q", out)
	}
}

func TestPatchAddsPinsToAnExistingSection(t *testing.T) {
	in := "controller:  # board settings\n  # more keys may follow one day\n  later: 1\n\n# the port\ncom_port: auto\n"

	out, _ := mustPatch(t, in, setPins(1, 2))

	want := "controller:  # board settings\n  # more keys may follow one day\n  later: 1\n  pins: [1, 2]\n\n# the port\ncom_port: auto\n"
	if out != want {
		t.Errorf("got  %q\nwant %q", out, want)
	}
}

func TestPatchFillsAnEmptySection(t *testing.T) {
	in := "controller:  # nothing yet\ncom_port: auto\n"

	out, _ := mustPatch(t, in, setPins(0))

	if out != "controller:  # nothing yet\n  pins: [0]\ncom_port: auto\n" {
		t.Errorf("unexpected result %q", out)
	}
}

func TestPatchRewritesAFlowMappingKeepingOtherKeys(t *testing.T) {
	out, _ := mustPatch(t, "controller: {pins: [0, 1]}\ncom_port: auto\n", setPins(3))
	if out != "controller:\n  pins: [3]\ncom_port: auto\n" {
		t.Errorf("unexpected result %q", out)
	}

	out, _ = mustPatch(t, "controller: {later: 7, pins: [0, 1]}\ncom_port: auto\n", setPins(3))
	if !strings.HasPrefix(out, "controller:\n  pins: [3]\n  later: 7\ncom_port: auto") {
		t.Errorf("the other key was lost: %q", out)
	}
}

func TestPatchRemovesTheWholeSectionForTheDefaults(t *testing.T) {
	in := "invert_sliders: false\n\n# the board\ncontroller:\n  pins: [0, 1, 2]\n\ncom_port: auto\n"

	out, changed := mustPatch(t, in, setPins())
	if !changed {
		t.Fatal("expected a change")
	}

	// the comment and blank lines around stay, the section is gone
	if out != "invert_sliders: false\n\n# the board\n\ncom_port: auto\n" {
		t.Errorf("unexpected result %q", out)
	}

	if got := viperPins(t, out); got != nil {
		t.Errorf("deej would still read pins: %v", got)
	}
}

func TestPatchRemovesOnlyThePinsIfTheSectionHasMore(t *testing.T) {
	in := "controller:\n  later: 1\n  pins: [0, 1]  # x\n  more: 2\ncom_port: auto\n"

	out, _ := mustPatch(t, in, setPins())

	if out != "controller:\n  later: 1\n  more: 2\ncom_port: auto\n" {
		t.Errorf("unexpected result %q", out)
	}
}

func TestPatchRemovesTheSectionAtTheEndOfTheFile(t *testing.T) {
	out, _ := mustPatch(t, "com_port: auto\ncontroller:\n  pins: [0]\n", setPins())

	if out != "com_port: auto\n" {
		t.Errorf("unexpected result %q", out)
	}
}

func TestUnchangedPinsWriteNothing(t *testing.T) {
	for _, in := range []string{
		"controller:\n  pins: [0, 1, 2]\n",
		"controller:\n  pins:\n    - 0\n    - 1\n    - 2\n",
		"com_port: auto\n",
	} {
		pins := []int{}
		if strings.Contains(in, "pins") {
			pins = []int{0, 1, 2}
		}

		out, changed := mustPatch(t, in, setPins(pins...))
		if changed || out != in {
			t.Errorf("%q: an unchanged save changed the file: %q", in, out)
		}
	}
}

func TestPatchPinsKeepsCRLF(t *testing.T) {
	in := "com_port: auto\r\ncontroller:\r\n  pins: [0, 1]  # a\r\nbaud_rate: 9600\r\n"

	out, _ := mustPatch(t, in, setPins(0, 1, 2))
	if out != "com_port: auto\r\ncontroller:\r\n  pins: [0, 1, 2]  # a\r\nbaud_rate: 9600\r\n" {
		t.Errorf("unexpected result %q", out)
	}

	// a new section in a CRLF file, and its removal
	added, _ := mustPatch(t, "com_port: auto\r\n", setPins(4))
	if added != "com_port: auto\r\ncontroller:\r\n  pins: [4]\r\n" {
		t.Errorf("unexpected result %q", added)
	}

	removed, _ := mustPatch(t, added, setPins())
	if removed != "com_port: auto\r\n" {
		t.Errorf("unexpected result %q", removed)
	}

	if strings.Contains(strings.Replace(out, "\r\n", "", -1), "\n") {
		t.Error("a bare LF slipped into a CRLF file")
	}
}

func TestPatchPinsOnlyTouchesTheSection(t *testing.T) {
	in := readExample(t)

	withPins, _ := mustPatch(t, in, setPins(0, 1, 2, 3, 4))
	changedPins, _ := mustPatch(t, withPins, setPins(4, 3))
	back, _ := mustPatch(t, changedPins, setPins())

	removed, added := diffLines(t, withPins, changedPins)
	if len(removed) != 1 || len(added) != 1 || added[0] != "  pins: [4, 3]" {
		t.Errorf("unexpected diff: removed %q added %q", removed, added)
	}

	// the example ends with a newline, so adding and removing the section is a round trip
	if back != in {
		t.Errorf("removing the section did not restore the file:\n%s", back)
	}
}

func TestPatchedPinsReadBackThroughViper(t *testing.T) {
	in := "controller:\n  pins: [0, 1]\n"

	out, _ := mustPatch(t, in, setPins(3, 1, 4))

	list, ok := viperPins(t, out).([]interface{})
	if !ok || len(list) != 3 || list[0] != 3 || list[1] != 1 || list[2] != 4 {
		t.Errorf("deej would read %#v", viperPins(t, out))
	}
}

func TestPatchNewFileWithPins(t *testing.T) {
	want := DefaultSettings()
	want.Controller.Pins = []int{2, 3}

	out, _, err := patchConfig(nil, want)
	if err != nil {
		t.Fatal(err)
	}

	if !strings.HasSuffix(string(out), "controller:\n  pins: [2, 3]\n") {
		t.Errorf("unexpected file:\n%s", out)
	}
}

// ---- validation

func TestPinValidation(t *testing.T) {
	controller := ControllerInfo{Supported: true, AllowedPins: []int{0, 1, 2, 3, 4}, MaxSliders: 5}

	cases := []struct {
		name       string
		pins       []int
		controller ControllerInfo
		wantCodes  map[string]string // field -> code
	}{
		{"valid", []int{4, 0, 2}, controller, nil},
		{"none is the default", nil, controller, nil},
		{"empty is the default", []int{}, controller, nil},
		{"not allowed", []int{0, 5}, controller, map[string]string{"controller.pins.1": CodePinNotAllowed}},
		{"duplicate", []int{1, 2, 1}, controller, map[string]string{"controller.pins.2": CodePinDuplicate}},
		{"negative", []int{-1}, controller, map[string]string{"controller.pins.0": CodePinInvalid}},
		{"more than the controller supports", []int{0, 1, 2, 3, 4, 5}, controller,
			map[string]string{"controller.pins": CodeTooManyPins, "controller.pins.5": CodePinNotAllowed}},

		// without a controller that reported anything, only the limits every controller has apply
		{"unknown controller, any pin", []int{12, 7}, ControllerInfo{}, nil},
		{"unknown controller, too many", []int{0, 1, 2, 3, 4, 5, 6, 7, 8}, ControllerInfo{},
			map[string]string{"controller.pins": CodeTooManyPins}},
		{"unknown controller, duplicate", []int{3, 3}, ControllerInfo{}, map[string]string{"controller.pins.1": CodePinDuplicate}},

		// a legacy controller reported nothing, even if the info has leftovers
		{"legacy", []int{9}, ControllerInfo{State: ControllerLegacy, AllowedPins: []int{0}}, nil},
	}

	for _, c := range cases {
		c := c

		t.Run(c.name, func(t *testing.T) {
			s := DefaultSettings()
			s.Controller.Pins = c.pins

			out, problems := s.ValidateFor(c.controller)

			got := map[string]string{}
			for _, p := range problems {
				got[p.Field] = p.Code
			}

			if len(got) != len(c.wantCodes) {
				t.Fatalf("problems %v, want %v", got, c.wantCodes)
			}

			for field, code := range c.wantCodes {
				if got[field] != code {
					t.Errorf("%s: %q, want %q (all: %v)", field, got[field], code, got)
				}
			}

			if out.Controller.Pins == nil {
				t.Error("the normalised pin list must never be nil")
			}

			if len(problems) == 0 && !equalInts(out.Controller.Pins, c.pins) {
				t.Errorf("normalised pins %v, want %v", out.Controller.Pins, c.pins)
			}
		})
	}
}

func TestPinErrorTextsFillTheirPlaceholders(t *testing.T) {
	en := loadLocale(t, "locales/en.json")
	placeholder := regexp.MustCompile(`\{(\w+)\}`)

	s := DefaultSettings()
	s.Controller.Pins = []int{-1, 5, 5, 1, 2, 3}

	_, problems := s.ValidateFor(ControllerInfo{Supported: true, AllowedPins: []int{1, 2, 3}, MaxSliders: 4})

	seen := map[string]bool{}

	for _, p := range problems {
		seen[p.Code] = true

		for _, m := range placeholder.FindAllStringSubmatch(en["errors."+p.Code], -1) {
			if _, ok := p.Params[m[1]]; !ok {
				t.Errorf("errors.%s uses {%s} but the server sends no such parameter (%v)", p.Code, m[1], p.Params)
			}
		}
	}

	for _, code := range []string{CodePinInvalid, CodePinDuplicate, CodePinNotAllowed, CodeTooManyPins} {
		if !seen[code] {
			t.Errorf("the test input did not produce %s", code)
		}
	}
}

func TestPinsAreComparedInSettings(t *testing.T) {
	a, b := DefaultSettings(), DefaultSettings()

	if !equalSettings(a, b) {
		t.Fatal("equal settings differ")
	}

	b.Controller.Pins = []int{1}
	if equalSettings(a, b) {
		t.Error("different pins compare equal")
	}

	a.Controller.Pins = nil
	b.Controller.Pins = []int{}

	if !equalSettings(a, b) {
		t.Error("nil and empty pins are both 'defaults'")
	}
}

// ---- API

func TestControllerEndpoint(t *testing.T) {
	env := newEnv(t, time.Hour)

	resp, body := env.do("GET", "/api/controller", reqOpts{})
	if resp.StatusCode != 200 {
		t.Fatalf("%d %s", resp.StatusCode, body)
	}

	// nothing known yet: a state, and lists that are lists
	var info map[string]interface{}
	json.Unmarshal(body, &info)

	if info["state"] != ControllerUnknown || info["supported"] != false ||
		!strings.Contains(string(body), `"allowed_pins":[]`) || !strings.Contains(string(body), `"applied_pins":[]`) {
		t.Errorf("unexpected initial answer %s", body)
	}

	env.fake.SetController(ControllerInfo{State: ControllerReady, Supported: true, Firmware: "0.3.0", Protocol: 1,
		AllowedPins: []int{0, 1, 2, 3, 4}, MaxSliders: 8, AppliedPins: []int{2, 1}})

	_, body = env.do("GET", "/api/controller", reqOpts{})

	var got ControllerInfo
	if err := json.Unmarshal(body, &got); err != nil {
		t.Fatal(err)
	}

	if got.State != ControllerReady || !got.Supported || got.Firmware != "0.3.0" || got.Protocol != 1 || got.MaxSliders != 8 ||
		!equalInts(got.AllowedPins, []int{0, 1, 2, 3, 4}) || !equalInts(got.AppliedPins, []int{2, 1}) {
		t.Errorf("unexpected answer %s", body)
	}

	// legacy
	env.fake.SetController(ControllerInfo{State: ControllerLegacy})

	_, body = env.do("GET", "/api/controller", reqOpts{})
	if !strings.Contains(string(body), `"state":"legacy"`) || !strings.Contains(string(body), `"supported":false`) ||
		!strings.Contains(string(body), `"allowed_pins":[]`) {
		t.Errorf("unexpected legacy answer %s", body)
	}

	// read-only, and behind the token like everything
	if resp, _ := env.do("POST", "/api/controller", reqOpts{body: map[string]string{}}); resp.StatusCode != 405 {
		t.Errorf("POST: %d", resp.StatusCode)
	}

	if resp, _ := env.do("GET", "/api/controller", reqOpts{token: "none"}); resp.StatusCode != 403 {
		t.Errorf("without token: %d", resp.StatusCode)
	}
}

func TestControllerEventsReachThePage(t *testing.T) {
	env := newEnv(t, time.Hour)
	sse := env.openSSE()

	data, ok := sse.next(EventController, 2*time.Second)
	if !ok || !strings.Contains(data, `"state":"unknown"`) {
		t.Fatalf("no initial controller event: %q", data)
	}

	env.fake.SetController(ControllerInfo{State: ControllerApplying, Supported: true, Firmware: "0.3.0"})

	data, ok = sse.next(EventController, 2*time.Second)
	if !ok || !strings.Contains(data, `"state":"applying"`) || !strings.Contains(data, `"allowed_pins":[]`) {
		t.Fatalf("controller event: %q %v", data, ok)
	}
}

func getSettings(t *testing.T, env *testEnv) settingsResponse {
	t.Helper()

	resp, data := env.do("GET", "/api/settings", reqOpts{})
	if resp.StatusCode != 200 {
		t.Fatalf("%d %s", resp.StatusCode, data)
	}

	var got settingsResponse
	if err := json.Unmarshal(data, &got); err != nil {
		t.Fatal(err)
	}

	return got
}

func TestSettingsRoundTripWithControllerPins(t *testing.T) {
	env := newEnv(t, time.Hour)
	original := env.readConfig()

	got := getSettings(t, env)
	if got.Settings.Controller.Pins == nil || len(got.Settings.Controller.Pins) != 0 {
		t.Fatalf("the example has no pins, expected an empty list: %#v", got.Settings.Controller.Pins)
	}

	if !strings.Contains(jsonOf(got.Settings), `"controller":{"pins":[]}`) {
		t.Errorf("unexpected JSON %s", jsonOf(got.Settings))
	}

	// set pins
	got.Settings.Controller.Pins = []int{0, 2, 3}

	resp, data := env.do("PUT", "/api/settings", reqOpts{body: map[string]interface{}{"settings": got.Settings, "base_revision": got.Revision}})
	if resp.StatusCode != 200 {
		t.Fatalf("%d %s", resp.StatusCode, data)
	}

	if !strings.HasSuffix(strings.ReplaceAll(env.readConfig(), "\r\n", "\n"), "controller:\n  pins: [0, 2, 3]\n") || !strings.HasPrefix(env.readConfig(), original) {
		t.Errorf("unexpected file:\n%s", env.readConfig())
	}

	again := getSettings(t, env)
	if !equalInts(again.Settings.Controller.Pins, []int{0, 2, 3}) {
		t.Errorf("pins after saving: %v", again.Settings.Controller.Pins)
	}

	// an unchanged save writes nothing
	writes := env.writes

	resp, data = env.do("PUT", "/api/settings", reqOpts{body: map[string]interface{}{"settings": again.Settings, "base_revision": again.Revision}})
	if resp.StatusCode != 200 || env.writes != writes {
		t.Fatalf("%d %s (%d writes)", resp.StatusCode, data, env.writes-writes)
	}

	// "use firmware defaults": the section goes away again
	again.Settings.Controller.Pins = []int{}

	resp, data = env.do("PUT", "/api/settings", reqOpts{body: map[string]interface{}{"settings": again.Settings, "base_revision": again.Revision}})
	if resp.StatusCode != 200 {
		t.Fatalf("%d %s", resp.StatusCode, data)
	}

	if env.readConfig() != original {
		t.Errorf("removing the pins did not restore the file:\n%s", env.readConfig())
	}

	// a client that doesn't know about the controller (no such field) means defaults as well
	resp, data = env.do("PUT", "/api/settings", reqOpts{body: `{"settings": {"slider_mapping": {"0": ["master"]}, "com_port": "auto", "baud_rate": 9600, "noise_reduction": "default", "reconnect_max_interval_seconds": 10, "connection_timeout_seconds": 5}}`})
	if resp.StatusCode != 200 {
		t.Fatalf("%d %s", resp.StatusCode, data)
	}
}

func TestSavingPinsChecksThemAgainstTheController(t *testing.T) {
	env := newEnv(t, time.Hour)
	original := env.readConfig()

	env.fake.SetController(ControllerInfo{State: ControllerReady, Supported: true, Firmware: "0.3.0", Protocol: 1,
		AllowedPins: []int{0, 1, 2, 3, 4}, MaxSliders: 8})

	got := getSettings(t, env)
	got.Settings.Controller.Pins = []int{0, 7, 0}

	resp, data := env.do("PUT", "/api/settings", reqOpts{body: map[string]interface{}{"settings": got.Settings, "base_revision": got.Revision}})
	if resp.StatusCode != 400 || errCode(t, data) != CodeValidationFailed {
		t.Fatalf("%d %s", resp.StatusCode, data)
	}

	var body errorBody
	json.Unmarshal(data, &body)

	codes := map[string]string{}
	for _, f := range body.Error.Fields {
		codes[f.Field] = f.Code
	}

	if codes["controller.pins.1"] != CodePinNotAllowed || codes["controller.pins.2"] != CodePinDuplicate {
		t.Errorf("unexpected fields %v", codes)
	}

	if env.readConfig() != original {
		t.Error("invalid pins changed the file")
	}

	// without a controller that told us its pins, the same value is accepted (the controller will have its say)
	env.fake.SetController(ControllerInfo{State: ControllerUnknown})

	got.Settings.Controller.Pins = []int{0, 7}

	resp, data = env.do("PUT", "/api/settings", reqOpts{body: map[string]interface{}{"settings": got.Settings, "base_revision": got.Revision}})
	if resp.StatusCode != 200 {
		t.Fatalf("%d %s", resp.StatusCode, data)
	}
}

// ---- the fake controller used by tests and the demo

func TestFakeControllerFollowsTheConfigFile(t *testing.T) {
	env := newEnv(t, time.Hour)

	env.fake.SimulateController(false, "0.3.0", []int{0, 1, 2, 3, 4}, 8)
	env.fake.sim.applyDelay = 5 * time.Millisecond

	// not connected: capabilities known, nothing applied
	if info := env.fake.Controller(); info.State != ControllerUnknown || !info.Supported {
		t.Fatalf("unexpected state %+v", info)
	}

	env.fake.SetConnection(ConnectionInfo{State: StateConnected, Port: "COM6"})

	waitFor(t, "ready", func() bool { return env.fake.Controller().State == ControllerReady })

	if info := env.fake.Controller(); info.Firmware != "0.3.0" || len(info.AppliedPins) != 0 || env.fake.SimulatedSliderCount() != 0 {
		t.Fatalf("unexpected state %+v", info)
	}

	// pins in the file are "applied" after the reload
	data, _ := ioutil.ReadFile(env.config)
	if err := ioutil.WriteFile(env.config, append(data, []byte("controller:\n  pins: [3, 1]\n")...), 0644); err != nil {
		t.Fatal(err)
	}

	env.fake.EmitConfigReloaded()

	waitFor(t, "the pins to be applied", func() bool { return equalInts(env.fake.Controller().AppliedPins, []int{3, 1}) })

	if env.fake.SimulatedSliderCount() != 2 {
		t.Errorf("the simulated controller should report 2 sliders, got %d", env.fake.SimulatedSliderCount())
	}

	// pins the controller doesn't offer are an error, like on the real thing
	if err := ioutil.WriteFile(env.config, append(data, []byte("controller:\n  pins: [3, 9]\n")...), 0644); err != nil {
		t.Fatal(err)
	}

	env.fake.EmitConfigReloaded()

	waitFor(t, "the error", func() bool { return env.fake.Controller().State == ControllerError })

	if env.fake.Controller().Error != "pins_invalid" {
		t.Errorf("unexpected error %+v", env.fake.Controller())
	}
}

func TestFakeLegacyController(t *testing.T) {
	env := newEnv(t, time.Hour)

	env.fake.SimulateController(true, "", nil, 0)
	env.fake.SetConnection(ConnectionInfo{State: StateConnected, Port: "COM6"})

	info := env.fake.Controller()
	if info.State != ControllerLegacy || info.Supported || info.Firmware != "" || len(info.AllowedPins) != 0 {
		t.Errorf("unexpected legacy state %+v", info)
	}
}
