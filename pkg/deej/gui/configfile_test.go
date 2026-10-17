package gui

import (
	"io/ioutil"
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
