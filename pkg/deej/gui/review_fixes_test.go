package gui

import "testing"

func TestPatchKeepsMixedLineEndingsAndMissingFinalNewline(t *testing.T) {
	data := []byte("slider_mapping:\r\n  0: master\nbaud_rate: 9600\r\ncom_port: auto")

	doc, err := parseConfigDoc(data)
	if err != nil {
		t.Fatalf("parse: %v", err)
	}

	want := doc.settings()
	want.BaudRate = 115200

	patched, changed, err := patchConfig(data, want)
	if err != nil || !changed {
		t.Fatalf("patch: changed=%v err=%v", changed, err)
	}

	expected := "slider_mapping:\r\n  0: master\nbaud_rate: 115200\r\ncom_port: auto"
	if string(patched) != expected {
		t.Fatalf("untouched lines must keep their endings and the missing final newline:\n got %q\nwant %q", patched, expected)
	}
}

func TestPatchAppendsAfterAFileWithoutFinalNewline(t *testing.T) {
	data := []byte("com_port: auto")

	doc, err := parseConfigDoc(data)
	if err != nil {
		t.Fatalf("parse: %v", err)
	}

	want := doc.settings()
	want.BaudRate = 115200

	patched, _, err := patchConfig(data, want)
	if err != nil {
		t.Fatalf("patch: %v", err)
	}

	if expected := "com_port: auto\nbaud_rate: 115200"; string(patched) != expected {
		t.Fatalf("got %q, want %q", patched, expected)
	}
}

func TestValidateRejectsTheSameSliderTwice(t *testing.T) {
	s := DefaultSettings()
	s.SliderMapping = map[string][]string{"1": {"chrome.exe"}, "01": {"spotify.exe"}}

	_, problems := s.Validate()

	duplicates := 0

	for _, problem := range problems {
		if problem.Code == CodeSliderIndexDuplicate {
			duplicates++
		}
	}

	if duplicates != 1 {
		t.Fatalf("expected exactly one duplicate problem, got %+v", problems)
	}
}

func TestValidateAcceptsLongUSBIDsLikeTheParserDoes(t *testing.T) {
	s := DefaultSettings()
	s.USBIDs = []string{"12345678:*", "303a:1001"}

	out, problems := s.Validate()
	if len(problems) != 0 {
		t.Fatalf("unexpected problems: %+v", problems)
	}

	if out.USBIDs[0] != "12345678:*" || out.USBIDs[1] != "303A:1001" {
		t.Fatalf("unexpected normalisation: %v", out.USBIDs)
	}

	s.USBIDs = []string{"123456789:1"}
	if _, problems := s.Validate(); len(problems) != 1 {
		t.Fatalf("nine digits must still be rejected, got %+v", problems)
	}
}
