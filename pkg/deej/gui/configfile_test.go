package gui

import (
	"encoding/json"
	"io/ioutil"
	"math"
	"strings"
	"testing"

	"github.com/spf13/viper"
)

func readExample(t *testing.T) string {
	t.Helper()

	data, err := ioutil.ReadFile("../../../config.yaml.example")
	if err != nil {
		t.Fatalf("read config.yaml.example: %v", err)
	}

	return string(data)
}

func lines(s string) []string {
	return strings.Split(strings.ReplaceAll(s, "\r\n", "\n"), "\n")
}

// changedLines returns the lines of a that are not in b at the same position. Both must have equal length
func diffLines(t *testing.T, before, after string) (removed []string, added []string) {
	t.Helper()

	a, b := lines(before), lines(after)

	// walk both with a simple longest-common-prefix/suffix reduction
	prefix := 0
	for prefix < len(a) && prefix < len(b) && a[prefix] == b[prefix] {
		prefix++
	}

	suffix := 0
	for suffix < len(a)-prefix && suffix < len(b)-prefix && a[len(a)-1-suffix] == b[len(b)-1-suffix] {
		suffix++
	}

	return a[prefix : len(a)-suffix], b[prefix : len(b)-suffix]
}

func mustPatch(t *testing.T, in string, mutate func(*Settings)) (string, bool) {
	t.Helper()

	doc, err := parseConfigDoc([]byte(in))
	if err != nil {
		t.Fatalf("parse input: %v", err)
	}

	want := doc.settings()
	mutate(&want)

	normalized, problems := want.Validate()
	if len(problems) > 0 {
		t.Fatalf("test settings invalid: %+v", problems)
	}

	out, changed, err := patchConfig([]byte(in), normalized)
	if err != nil {
		t.Fatalf("patch: %v", err)
	}

	return string(out), changed
}

// viperSettings reads the file with viper, the way deej itself does
func viperSettings(t *testing.T, content string) map[string][]string {
	t.Helper()

	v := viper.New()
	v.SetConfigType("yaml")

	if err := v.ReadConfig(strings.NewReader(content)); err != nil {
		t.Fatalf("viper can't read the patched file: %v\n%s", err, content)
	}

	return v.GetStringMapStringSlice("slider_mapping")
}

func TestSettingsFromExample(t *testing.T) {
	doc, err := parseConfigDoc([]byte(readExample(t)))
	if err != nil {
		t.Fatal(err)
	}

	s := doc.settings()

	if s.COMPort != "auto" || s.BaudRate != 9600 || s.NoiseReduction != "default" || s.InvertSliders {
		t.Errorf("unexpected scalars: %+v", s)
	}

	if len(s.SliderMapping) != 5 || s.SliderMapping["1"][0] != "chrome.exe" || s.SliderMapping["4"][0] != "deej.unmapped" {
		t.Errorf("unexpected mapping: %+v", s.SliderMapping)
	}

	if len(s.USBIDs) != 0 {
		t.Errorf("usb_ids is commented out in the example, got %v", s.USBIDs)
	}
}

func TestPatchWithoutChangeLeavesFileAlone(t *testing.T) {
	in := readExample(t)

	out, changed := mustPatch(t, in, func(*Settings) {})
	if changed || out != in {
		t.Fatalf("an unchanged save must not touch the file (changed=%v)", changed)
	}
}

func TestPatchChangesOnlyTheChangedKeys(t *testing.T) {
	in := readExample(t)

	out, changed := mustPatch(t, in, func(s *Settings) {
		s.BaudRate = 115200
		s.NoiseReduction = "high"
		s.InvertSliders = true
	})

	if !changed {
		t.Fatal("expected a change")
	}

	removed, added := diffLines(t, in, out)

	// invert_sliders, baud_rate and noise_reduction are on different lines, with comments between them, so the
	// reduction above spans from the first to the last change. Check line by line instead
	inLines, outLines := lines(in), lines(out)
	if len(inLines) != len(outLines) {
		t.Fatalf("the line count changed: %d -> %d", len(inLines), len(outLines))
	}

	differing := 0

	for i := range inLines {
		if inLines[i] != outLines[i] {
			differing++
		}
	}

	if differing != 3 {
		t.Fatalf("expected exactly 3 changed lines, got %d\nremoved: %q\nadded: %q", differing, removed, added)
	}

	for _, want := range []string{"invert_sliders: true", "baud_rate: 115200", "noise_reduction: high"} {
		if !strings.Contains(strings.ReplaceAll(out, "\r\n", "\n"), want+"\n") {
			t.Errorf("output lacks %q:\n%s", want, out)
		}
	}
}

func TestPatchKeepsCRLFAndBOM(t *testing.T) {
	in := "\xef\xbb\xbf" + strings.ReplaceAll(strings.ReplaceAll(readExample(t), "\r\n", "\n"), "\n", "\r\n")

	out, _ := mustPatch(t, in, func(s *Settings) { s.BaudRate = 57600 })

	if !strings.HasPrefix(out, "\xef\xbb\xbf") {
		t.Error("BOM lost")
	}

	if strings.Contains(strings.ReplaceAll(out, "\r\n", ""), "\n") {
		t.Error("output has bare LF line endings in a CRLF file")
	}

	removed, added := diffLines(t, in, out)
	if len(removed) != 1 || len(added) != 1 || !strings.HasPrefix(added[0], "baud_rate: 57600") {
		t.Errorf("unexpected diff: %q -> %q", removed, added)
	}
}

func TestPatchKeepsInlineComments(t *testing.T) {
	in := "com_port: \"COM4\"   # my port\nbaud_rate: 9600 # standard\ninvert_sliders: false\n"

	out, _ := mustPatch(t, in, func(s *Settings) {
		s.COMPort = "auto"
		s.BaudRate = 19200
	})

	want := "com_port: auto   # my port\nbaud_rate: 19200 # standard\ninvert_sliders: false\n"
	if out != want {
		t.Errorf("got:\n%s\nwant:\n%s", out, want)
	}
}

func TestPatchSliderMapping(t *testing.T) {
	in := "# my sliders\nslider_mapping:\n  0: master\n  # note about one\n  1: chrome.exe\n  3:\n    - discord.exe\n    - spotify.exe\n\n# next\nbaud_rate: 9600\n"

	out, _ := mustPatch(t, in, func(s *Settings) {
		s.SliderMapping["1"] = []string{"firefox.exe", "chrome.exe"}
		s.SliderMapping["2"] = []string{"mic"}
		delete(s.SliderMapping, "3")
		s.SliderMapping["4"] = []string{"Speakers (Realtek)"}
	})

	want := "# my sliders\nslider_mapping:\n  0: master\n  # note about one\n  1:\n    - firefox.exe\n    - chrome.exe\n  2: mic\n  4: Speakers (Realtek)\n\n# next\nbaud_rate: 9600\n"
	if out != want {
		t.Errorf("got:\n%s\nwant:\n%s", out, want)
	}

	// viper (what deej uses) must agree
	got := viperSettings(t, out)
	if len(got["4"]) != 1 || got["4"][0] != "Speakers (Realtek)" {
		t.Errorf("viper reads slider 4 as %q", got["4"])
	}

	if len(got["1"]) != 2 || got["2"][0] != "mic" || len(got["3"]) != 0 {
		t.Errorf("viper reads %v", got)
	}
}

func TestPatchKeepsListStyleAndFlowStyle(t *testing.T) {
	in := "slider_mapping:\n  0: [master, mic]\n  1:\n    - chrome.exe\n"

	out, _ := mustPatch(t, in, func(s *Settings) {
		s.SliderMapping["0"] = []string{"master"}
		s.SliderMapping["1"] = []string{"firefox.exe"}
	})

	// a flow list stays a flow list, a block list stays a block list, even with a single entry
	want := "slider_mapping:\n  0: [master]\n  1:\n    - firefox.exe\n"
	if out != want {
		t.Errorf("got:\n%s\nwant:\n%s", out, want)
	}
}

func TestPatchFlowMappingAndEmptyMapping(t *testing.T) {
	for _, in := range []string{
		"slider_mapping: {0: master}  # comment\nbaud_rate: 9600\n",
		"slider_mapping:\nbaud_rate: 9600\n",
		"slider_mapping: {}\nbaud_rate: 9600\n",
	} {
		out, _ := mustPatch(t, in, func(s *Settings) { s.SliderMapping = map[string][]string{"0": {"chrome.exe"}, "1": {"mic"}} })

		got := viperSettings(t, out)
		if len(got) != 2 || got["0"][0] != "chrome.exe" || got["1"][0] != "mic" {
			t.Errorf("viper reads %v from:\n%s", got, out)
		}

		if !strings.HasSuffix(out, "baud_rate: 9600\n") {
			t.Errorf("the following key got lost:\n%s", out)
		}
	}
}

func TestPatchClearingTheWholeMapping(t *testing.T) {
	in := "slider_mapping:\n  0: master\n  1: chrome.exe\nbaud_rate: 9600\n"

	out, _ := mustPatch(t, in, func(s *Settings) { s.SliderMapping = map[string][]string{} })

	if out != "slider_mapping: {}\nbaud_rate: 9600\n" {
		t.Errorf("got:\n%s", out)
	}
}

func TestPatchUSBIDs(t *testing.T) {
	in := "com_port: auto\n# usb_ids:\n#   - \"303A:1001\"\n"

	// not present, set -> appended at the end, quoted
	out, _ := mustPatch(t, in, func(s *Settings) { s.USBIDs = []string{"303a:1001", "1234:5678"} })

	want := in + "usb_ids:\n  - \"303A:1001\"\n  - \"1234:5678\"\n"
	if out != want {
		t.Errorf("got:\n%s\nwant:\n%s", out, want)
	}

	// present, cleared -> []
	cleared, _ := mustPatch(t, out, func(s *Settings) { s.USBIDs = nil })
	if !strings.Contains(cleared, "usb_ids: []\n") || !strings.Contains(cleared, "# usb_ids:") {
		t.Errorf("got:\n%s", cleared)
	}

	// not present, empty -> nothing written
	same, changed := mustPatch(t, in, func(s *Settings) { s.USBIDs = nil })
	if changed || same != in {
		t.Errorf("an empty usb_ids must not add a key")
	}
}

func TestPatchAddsMissingKeysAtTheEnd(t *testing.T) {
	in := "slider_mapping:\n  0: master\n"

	out, _ := mustPatch(t, in, func(s *Settings) {
		s.InvertSliders = true
		s.NoiseReduction = "low"
		s.ConnectionTimeoutSeconds = 0
	})

	want := in + "invert_sliders: true\nnoise_reduction: low\nconnection_timeout_seconds: 0\n"
	if out != want {
		t.Errorf("got:\n%s\nwant:\n%s", out, want)
	}
}

func TestPatchNewFile(t *testing.T) {
	want := DefaultSettings()
	want.SliderMapping = map[string][]string{"0": {"master"}, "1": {"Spotify.exe"}}

	for _, in := range []string{"", "\n", "# only a comment\n"} {
		out, changed, err := patchConfig([]byte(in), want)
		if err != nil || !changed {
			t.Fatalf("patch %q: changed=%v err=%v", in, changed, err)
		}

		doc, err := parseConfigDoc(out)
		if err != nil {
			t.Fatalf("result doesn't parse: %v\n%s", err, out)
		}

		if !equalSettings(doc.settings(), want) {
			t.Errorf("round trip mismatch for %q:\n%s", in, out)
		}

		for _, key := range []string{"slider_mapping:", "invert_sliders:", "com_port:", "baud_rate:", "noise_reduction:",
			"reconnect_max_interval_seconds:", "connection_timeout_seconds:"} {
			if !strings.Contains(string(out), key) {
				t.Errorf("a new file must list %s:\n%s", key, out)
			}
		}
	}
}

func TestPatchInvalidYAMLIsAnError(t *testing.T) {
	if _, _, err := patchConfig([]byte("slider_mapping: [unclosed\n"), DefaultSettings()); err == nil {
		t.Fatal("expected an error for invalid YAML")
	}

	if _, _, err := patchConfig([]byte("- a\n- b\n"), DefaultSettings()); err == nil {
		t.Fatal("expected an error for a list at the top level")
	}
}

func TestPatchAwkwardTargetNames(t *testing.T) {
	names := []string{"true", "123", "#hash", "a: b", "- dash", "Quote\"d", "it's", "ünïcode.exe", "[x]", "null", "~", "@at", "50%"}

	for _, name := range names {
		in := "slider_mapping:\n  0: master\n"

		out, _ := mustPatch(t, in, func(s *Settings) { s.SliderMapping["1"] = []string{name} })

		got := viperSettings(t, out)
		if len(got["1"]) != 1 || got["1"][0] != name {
			t.Errorf("target %q comes back as %q from:\n%s", name, got["1"], out)
		}
	}
}

func TestSettingsReadLikeViper(t *testing.T) {
	// a scalar with spaces is one target for viper (a device name), a list keeps its elements
	in := "slider_mapping:\n  0: Speakers (Realtek)\n  1: [a b, c]\n  2:\n  3: master\n"

	doc, err := parseConfigDoc([]byte(in))
	if err != nil {
		t.Fatal(err)
	}

	mine := doc.settings().SliderMapping
	theirs := viperSettings(t, in)

	for _, key := range []string{"0", "1", "2", "3"} {
		if strings.Join(mine[key], "|") != strings.Join(theirs[key], "|") {
			t.Errorf("slider %s: gui reads %q, viper reads %q", key, mine[key], theirs[key])
		}
	}
}

func TestPatchDoesNotTouchUnknownContent(t *testing.T) {
	in := "# header\n\nfuture_option: 42\nslider_mapping:\n  0: master\n  extra: thing\n\n\nbaud_rate: 9600\n# footer\n"

	out, _ := mustPatch(t, in, func(s *Settings) { s.BaudRate = 4800; s.SliderMapping["1"] = []string{"mic"} })

	for _, keep := range []string{"# header\n\nfuture_option: 42\n", "  extra: thing\n\n\n", "# footer\n"} {
		if !strings.Contains(out, keep) {
			t.Errorf("lost %q:\n%s", keep, out)
		}
	}
}

// ---- volume curve (ADR-0014) ----

// viperCurves reads the curve keys with viper the way pkg/deej/volume_curve.go does
func viperCurves(t *testing.T, content string) (curve string, rangeDB float64, slidersCurves map[string]string) {
	t.Helper()

	v := viper.New()
	v.SetConfigType("yaml")

	if err := v.ReadConfig(strings.NewReader(content)); err != nil {
		t.Fatalf("viper can't read the patched file: %v\n%s", err, content)
	}

	return strings.ToLower(strings.TrimSpace(v.GetString("volume_curve"))), v.GetFloat64("volume_curve_range_db"),
		v.GetStringMapString("slider_curves")
}

func settingsOf(t *testing.T, content string) Settings {
	t.Helper()

	doc, err := parseConfigDoc([]byte(content))
	if err != nil {
		t.Fatal(err)
	}

	return doc.settings()
}

func TestCurveDefaultsFromExampleAndEmptyFile(t *testing.T) {
	for name, in := range map[string]string{"example": readExample(t), "empty": "", "only comments": "# nothing\n"} {
		s := settingsOf(t, in)

		if s.VolumeCurve != "linear" || s.VolumeCurveRangeDB != 20 || s.SliderCurves == nil || len(s.SliderCurves) != 0 {
			t.Errorf("%s: unexpected defaults: %q %v %v", name, s.VolumeCurve, s.VolumeCurveRangeDB, s.SliderCurves)
		}
	}
}

func TestPatchDefaultCurveWritesNothing(t *testing.T) {
	in := readExample(t)

	// the page sends the defaults for keys that are absent: nothing to write
	out, changed := mustPatch(t, in, func(s *Settings) {
		s.VolumeCurve = "linear"
		s.VolumeCurveRangeDB = 20
		s.SliderCurves = map[string]string{}
	})

	if changed || out != in {
		t.Errorf("default curve settings must not be written (changed=%v)", changed)
	}

	// not even into a new file
	data, changed, err := patchConfig(nil, DefaultSettings())
	if err != nil || !changed {
		t.Fatalf("new file: %v %v", changed, err)
	}

	if strings.Contains(string(data), "curve") {
		t.Errorf("a new file with the defaults must not mention the curve:\n%s", data)
	}
}

func TestPatchCurveAppendsAbsentKeys(t *testing.T) {
	in := "slider_mapping:\n  0: master\n\n# trailing comment\ninvert_sliders: false\n"

	out, changed := mustPatch(t, in, func(s *Settings) {
		s.VolumeCurve = "log"
		s.VolumeCurveRangeDB = 32.5
		s.SliderCurves = map[string]string{"1": "linear", "0": "log"}
	})

	if !changed {
		t.Fatal("expected a change")
	}

	want := in + "volume_curve: log\nvolume_curve_range_db: 32.5\nslider_curves:\n  0: log\n  1: linear\n"
	if out != want {
		t.Errorf("got:\n%s\nwant:\n%s", out, want)
	}

	curve, rangeDB, sliders := viperCurves(t, out)
	if curve != "log" || rangeDB != 32.5 || sliders["0"] != "log" || sliders["1"] != "linear" || len(sliders) != 2 {
		t.Errorf("viper reads %q %v %v", curve, rangeDB, sliders)
	}

	// only the curve, only a range, only one slider: each adds just its own key
	out, _ = mustPatch(t, in, func(s *Settings) { s.VolumeCurve = "log" })
	if out != in+"volume_curve: log\n" {
		t.Errorf("only the curve:\n%s", out)
	}

	out, _ = mustPatch(t, in, func(s *Settings) { s.VolumeCurveRangeDB = 40 })
	if out != in+"volume_curve_range_db: 40\n" {
		t.Errorf("only the range:\n%s", out)
	}

	out, _ = mustPatch(t, in, func(s *Settings) { s.SliderCurves = map[string]string{"2": "log"} })
	if out != in+"slider_curves:\n  2: log\n" {
		t.Errorf("only a slider:\n%s", out)
	}
}

func TestPatchCurveKeepsCommentsAndLineEndings(t *testing.T) {
	in := "# how it sounds\r\nvolume_curve: linear  # my choice\r\n\r\n# range\r\nvolume_curve_range_db: 20 # steep\r\ninvert_sliders: false"

	out, changed := mustPatch(t, in, func(s *Settings) {
		s.VolumeCurve = "log"
		s.VolumeCurveRangeDB = 24
	})

	want := "# how it sounds\r\nvolume_curve: log  # my choice\r\n\r\n# range\r\nvolume_curve_range_db: 24 # steep\r\ninvert_sliders: false"
	if !changed || out != want {
		t.Errorf("changed=%v got:\n%q\nwant:\n%q", changed, out, want)
	}

	// an appended key in a CRLF file without a final line ending
	out, _ = mustPatch(t, "invert_sliders: false", func(s *Settings) { s.VolumeCurve = "log" })
	if out != "invert_sliders: false\nvolume_curve: log" {
		t.Errorf("no final newline: %q", out)
	}

	out, _ = mustPatch(t, "invert_sliders: false\r\ncom_port: auto\r\n", func(s *Settings) {
		s.VolumeCurve = "log"
		s.SliderCurves = map[string]string{"0": "log"}
	})

	if out != "invert_sliders: false\r\ncom_port: auto\r\nvolume_curve: log\r\nslider_curves:\r\n  0: log\r\n" {
		t.Errorf("CRLF: %q", out)
	}
}

func TestPatchCurveBackToLinearAndFractionalRange(t *testing.T) {
	in := "volume_curve: log\nvolume_curve_range_db: 32.5\nbaud_rate: 9600\n"

	s := settingsOf(t, in)
	if s.VolumeCurve != "log" || s.VolumeCurveRangeDB != 32.5 {
		t.Fatalf("read %q %v", s.VolumeCurve, s.VolumeCurveRangeDB)
	}

	// unchanged save
	if out, changed := mustPatch(t, in, func(*Settings) {}); changed || out != in {
		t.Error("an unchanged save must not write")
	}

	// the key is there, so the default is written explicitly (the file would say something else otherwise)
	out, _ := mustPatch(t, in, func(s *Settings) {
		s.VolumeCurve = "linear"
		s.VolumeCurveRangeDB = 20
	})

	if out != "volume_curve: linear\nvolume_curve_range_db: 20\nbaud_rate: 9600\n" {
		t.Errorf("got:\n%s", out)
	}

	out, _ = mustPatch(t, in, func(s *Settings) { s.VolumeCurveRangeDB = 12.25 })
	if out != "volume_curve: log\nvolume_curve_range_db: 12.25\nbaud_rate: 9600\n" {
		t.Errorf("got:\n%s", out)
	}
}

func TestPatchSliderCurves(t *testing.T) {
	in := "slider_mapping:\n  0: master\ninvert_sliders: false\n" +
		"# per slider\nslider_curves:\n  0: log  # sonar\n  # the others are fine\n  3: Linear\n\nbaud_rate: 9600\n"

	s := settingsOf(t, in)
	if len(s.SliderCurves) != 2 || s.SliderCurves["0"] != "log" || s.SliderCurves["3"] != "linear" {
		t.Fatalf("read %v", s.SliderCurves)
	}

	if out, changed := mustPatch(t, in, func(*Settings) {}); changed || out != in {
		t.Error("an unchanged save must not write")
	}

	// change one in place (comment kept), add one in order, delete one
	out, _ := mustPatch(t, in, func(s *Settings) {
		s.SliderCurves["0"] = "linear"
		s.SliderCurves["1"] = "log"
	})

	want := strings.Replace(in, "  0: log  # sonar\n", "  0: linear  # sonar\n  1: log\n", 1)
	if out != want {
		t.Errorf("change+add:\n%s\nwant:\n%s", out, want)
	}

	out, _ = mustPatch(t, in, func(s *Settings) { delete(s.SliderCurves, "3") })
	if out != strings.Replace(in, "  3: Linear\n", "", 1) {
		t.Errorf("delete:\n%s", out)
	}

	// the last entry goes: the whole key goes
	out, _ = mustPatch(t, in, func(s *Settings) { s.SliderCurves = map[string]string{} })
	if out != strings.Replace(in, "slider_curves:\n  0: log  # sonar\n  # the others are fine\n  3: Linear\n", "", 1) {
		t.Errorf("remove all:\n%s", out)
	}

	if _, _, sliders := viperCurves(t, out); len(sliders) != 0 {
		t.Errorf("viper still reads %v", sliders)
	}

	// a slider card setting "use default" for the only entry
	single := "slider_curves:\n  2: log\n"
	out, _ = mustPatch(t, single, func(s *Settings) { s.SliderCurves = map[string]string{} })

	if out != "" {
		t.Errorf("the only entry: %q", out)
	}

	// an upper case value is read as log and left alone
	if out, changed := mustPatch(t, "slider_curves:\n  1: LOG\n", func(*Settings) {}); changed || out != "slider_curves:\n  1: LOG\n" {
		t.Errorf("upper case value: %q", out)
	}

	// ... but written lower case when the user changes that slider
	out, _ = mustPatch(t, "slider_curves:\n  1: LOG\n", func(s *Settings) { s.SliderCurves["1"] = "linear" })
	if out != "slider_curves:\n  1: linear\n" {
		t.Errorf("changing an upper case value: %q", out)
	}
}

func TestPatchSliderCurvesFlowAndEmptyStyles(t *testing.T) {
	out, _ := mustPatch(t, "slider_curves: {0: log, 2: linear}  # flow\nbaud_rate: 9600\n", func(s *Settings) {
		s.SliderCurves["1"] = "log"
	})

	if out != "slider_curves:  # flow\n  0: log\n  1: log\n  2: linear\nbaud_rate: 9600\n" {
		t.Errorf("flow mapping:\n%s", out)
	}

	out, _ = mustPatch(t, "slider_curves: {}\nbaud_rate: 9600\n", func(s *Settings) { s.SliderCurves["4"] = "log" })
	if out != "slider_curves:\n  4: log\nbaud_rate: 9600\n" {
		t.Errorf("empty flow mapping:\n%s", out)
	}

	out, _ = mustPatch(t, "slider_curves:\nbaud_rate: 9600\n", func(s *Settings) { s.SliderCurves["4"] = "log" })
	if out != "slider_curves:\n  4: log\nbaud_rate: 9600\n" {
		t.Errorf("null mapping:\n%s", out)
	}

	out, _ = mustPatch(t, "slider_curves: {0: log}\nbaud_rate: 9600\n", func(s *Settings) { s.SliderCurves = map[string]string{} })
	if out != "baud_rate: 9600\n" {
		t.Errorf("clearing a flow mapping:\n%s", out)
	}
}

func TestPatchInvalidCurveValuesInTheFile(t *testing.T) {
	in := "volume_curve: logarithmic\nvolume_curve_range_db: 500\nslider_curves:\n  0: sine\n  x: log\n  1: log\n  -2: log\n"

	s := settingsOf(t, in)
	if s.VolumeCurve != "linear" || s.VolumeCurveRangeDB != 20 || len(s.SliderCurves) != 1 || s.SliderCurves["1"] != "log" {
		t.Fatalf("invalid values must read as defaults and be ignored: %q %v %v", s.VolumeCurve, s.VolumeCurveRangeDB, s.SliderCurves)
	}

	// the page shows the defaults and the user doesn't touch them: the file stays as it is
	if out, changed := mustPatch(t, in, func(*Settings) {}); changed || out != in {
		t.Errorf("an unchanged save must not repair the file: %q", out)
	}

	// the user changes them: overwritten
	out, _ := mustPatch(t, in, func(s *Settings) {
		s.VolumeCurve = "log"
		s.VolumeCurveRangeDB = 30
		s.SliderCurves["0"] = "log"
	})

	if out != "volume_curve: log\nvolume_curve_range_db: 30\nslider_curves:\n  0: log\n  x: log\n  1: log\n  -2: log\n" {
		t.Errorf("got:\n%s", out)
	}

	curve, rangeDB, _ := viperCurves(t, out)
	if curve != "log" || rangeDB != 30 {
		t.Errorf("viper reads %q %v", curve, rangeDB)
	}

	// the range alone, as text or null
	for _, bad := range []string{"volume_curve_range_db: abc\n", "volume_curve_range_db:\n", "volume_curve_range_db: 9.9\n", "volume_curve_range_db: .nan\n"} {
		if got := settingsOf(t, bad).VolumeCurveRangeDB; got != 20 {
			t.Errorf("%q reads as %v", bad, got)
		}
	}

	for text, want := range map[string]float64{"volume_curve_range_db: 10\n": 10, "volume_curve_range_db: '45'\n": 45, "volume_curve_range_db: 80.0\n": 80} {
		if got := settingsOf(t, text).VolumeCurveRangeDB; got != want {
			t.Errorf("%q reads as %v, want %v", text, got, want)
		}
	}

	// a curve key without a value counts as absent
	if settingsOf(t, "volume_curve:\n").VolumeCurve != "linear" || settingsOf(t, "volume_curve: LOG\n").VolumeCurve != "log" {
		t.Error("curve name reading")
	}
}

func TestPatchCurveReadsLikeDeej(t *testing.T) {
	in := "volume_curve: Log\nvolume_curve_range_db: 35\nslider_curves:\n  1: log\n  \"3\": linear\n  02: LOG\n"

	s := settingsOf(t, in)
	curve, rangeDB, sliders := viperCurves(t, in)

	if curve != s.VolumeCurve || rangeDB != s.VolumeCurveRangeDB {
		t.Errorf("page %q %v, deej %q %v", s.VolumeCurve, s.VolumeCurveRangeDB, curve, rangeDB)
	}

	if len(s.SliderCurves) != 3 || s.SliderCurves["2"] != "log" || s.SliderCurves["3"] != "linear" || len(sliders) != 3 {
		t.Errorf("page %v, deej %v", s.SliderCurves, sliders)
	}
}

func TestValidateCurves(t *testing.T) {
	good := DefaultSettings()
	good.VolumeCurve = "  LOG "
	good.VolumeCurveRangeDB = 32.5
	good.SliderCurves = map[string]string{" 1": "Linear", "3": "LOG"}

	out, problems := good.Validate()
	if len(problems) != 0 || out.VolumeCurve != "log" || out.SliderCurves["1"] != "linear" || out.SliderCurves["3"] != "log" ||
		out.VolumeCurveRangeDB != 32.5 {

		t.Fatalf("good settings: %+v %+v", out, problems)
	}

	// an empty name counts as the default, like deej
	empty := DefaultSettings()
	empty.VolumeCurve = ""

	if out, problems := empty.Validate(); len(problems) != 0 || out.VolumeCurve != "linear" {
		t.Errorf("empty name: %+v %+v", out.VolumeCurve, problems)
	}

	bad := DefaultSettings()
	bad.VolumeCurve = "exp"
	bad.VolumeCurveRangeDB = 9
	bad.SliderCurves = map[string]string{"x": "log", "1": "sine", "02": "log", "2": "linear", "-1": "log"}

	_, problems = bad.Validate()

	got := map[string]string{}
	for _, p := range problems {
		got[p.Field+"|"+p.Code] = p.Message
	}

	for _, key := range []string{
		"volume_curve|volume_curve_invalid", "volume_curve_range_db|volume_curve_range_invalid",
		"slider_curves.x|slider_index_invalid", "slider_curves.-1|slider_index_invalid",
		"slider_curves.1|slider_curve_invalid", "slider_curves.2|slider_index_duplicate",
	} {
		if _, ok := got[key]; !ok {
			t.Errorf("missing problem %s in %v", key, got)
		}
	}

	for _, rangeDB := range []float64{0, 9.99, 80.01, math.NaN(), math.Inf(1)} {
		s := DefaultSettings()
		s.VolumeCurveRangeDB = rangeDB

		if _, problems := s.Validate(); len(problems) != 1 || problems[0].Code != CodeCurveRangeInvalid {
			t.Errorf("range %v: %+v", rangeDB, problems)
		}
	}

	for _, rangeDB := range []float64{10, 20, 80, 32.5} {
		s := DefaultSettings()
		s.VolumeCurveRangeDB = rangeDB

		if _, problems := s.Validate(); len(problems) != 0 {
			t.Errorf("range %v: %+v", rangeDB, problems)
		}
	}
}

func TestSettingsJSONWithoutCurveFieldsMeansDefaults(t *testing.T) {
	var s Settings

	if err := json.Unmarshal([]byte(`{"com_port": "auto"}`), &s); err != nil {
		t.Fatal(err)
	}

	if s.VolumeCurve != "linear" || s.VolumeCurveRangeDB != 20 {
		t.Errorf("got %q %v", s.VolumeCurve, s.VolumeCurveRangeDB)
	}

	if err := json.Unmarshal([]byte(`{"volume_curve": "log", "volume_curve_range_db": 0, "slider_curves": {"1": "log"}}`), &s); err != nil {
		t.Fatal(err)
	}

	if s.VolumeCurve != "log" || s.VolumeCurveRangeDB != 0 || s.SliderCurves["1"] != "log" {
		t.Errorf("explicit values must stay: %q %v %v", s.VolumeCurve, s.VolumeCurveRangeDB, s.SliderCurves)
	}
}
