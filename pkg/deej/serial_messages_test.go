package deej

import (
	"strings"
	"testing"
	"time"
)

func TestParseFirmwareMessage(t *testing.T) {
	cases := []struct {
		line string
		want firmwareMessage
		ok   bool
	}{
		{"!info|boot\r\n", firmwareMessage{kind: "info", code: "boot"}, true},
		{"!ERR|ADC_FAIL\r\n", firmwareMessage{kind: "err", code: "adc_fail"}, true},
		{"!err|brownout|supply too low\r\n", firmwareMessage{kind: "err", code: "brownout", text: "supply too low"}, true},
		{"!err|x|text|with|pipes\r\n", firmwareMessage{kind: "err", code: "x", text: "text|with|pipes"}, true},
		{"1023|512\r\n", firmwareMessage{}, false},
		{"Geht los...\r\n", firmwareMessage{}, false},
		{"!\r\n", firmwareMessage{}, false},
		{"!info\r\n", firmwareMessage{}, false},
		{"!|boot\r\n", firmwareMessage{}, false},
		{"!info|\r\n", firmwareMessage{}, false},
	}

	for _, c := range cases {
		got, ok := parseFirmwareMessage(c.line)
		if ok != c.ok || got != c.want {
			t.Errorf("%q: got %+v, %v; want %+v, %v", c.line, got, ok, c.want, c.ok)
		}
	}
}

func TestFirmwareErrorNotifiesOnlyOnce(t *testing.T) {
	conn := newFakeConn()
	sio, notifier, _ := newTestSerialIO(t, &portScript{results: []interface{}{conn}}, 0)

	if err := sio.Start(); err != nil {
		t.Fatalf("start: %v", err)
	}

	waitForState(t, sio, StateConnected)

	conn.send(t, "!err|adc_fail\r\n")
	conn.send(t, "!err|adc_fail\r\n")
	conn.send(t, "!err|adc_fail\r\n")
	conn.send(t, "!err|other\r\n")

	// the pipe is synchronous, but processing the last line may still be in flight
	deadline := time.Now().Add(time.Second)
	for notifier.count() < 2 && time.Now().Before(deadline) {
		time.Sleep(time.Millisecond)
	}

	time.Sleep(20 * time.Millisecond)

	if got := notifier.count(); got != 2 {
		t.Fatalf("expected one notification per distinct error code, got %d", got)
	}
}

func TestFaultySlidersAreAnnouncedSeparately(t *testing.T) {
	conn := newFakeConn()
	sio, notifier, _ := newTestSerialIO(t, &portScript{results: []interface{}{conn}}, 0)

	if err := sio.Start(); err != nil {
		t.Fatalf("start: %v", err)
	}

	waitForState(t, sio, StateConnected)

	conn.send(t, "!err|slider_fault|3\r\n")
	conn.send(t, "!err|slider_fault|3\r\n") // the firmware repeats itself, once is enough
	conn.send(t, "!err|slider_fault|1\r\n")
	conn.send(t, "!info|slider_ok|3\r\n")

	deadline := time.Now().Add(time.Second)
	for notifier.count() < 2 && time.Now().Before(deadline) {
		time.Sleep(time.Millisecond)
	}

	time.Sleep(20 * time.Millisecond)

	if got := notifier.count(); got != 2 {
		t.Fatalf("expected one notification per faulty slider, got %d", got)
	}
}

func TestDescribeSliderFault(t *testing.T) {
	text := describeFirmwareError(firmwareMessage{kind: "err", code: "slider_fault", text: "2"})

	if !strings.Contains(text, "Slider 2") {
		t.Fatalf("message should name the slider: %q", text)
	}
}

func TestControllerRestartResyncsSliders(t *testing.T) {
	conn := newFakeConn()
	sio, _, events := newTestSerialIO(t, &portScript{results: []interface{}{conn}}, 0)

	if err := sio.Start(); err != nil {
		t.Fatalf("start: %v", err)
	}

	waitForState(t, sio, StateConnected)

	conn.send(t, "512\r\n")
	waitForEvent(t, events)

	// an unchanged value produces no event...
	conn.send(t, "512\r\n")

	select {
	case event := <-events:
		t.Fatalf("unexpected event for an unchanged slider: %+v", event)
	case <-time.After(30 * time.Millisecond):
	}

	// ... until the controller announces that it restarted
	conn.send(t, "!info|boot\r\n")
	conn.send(t, "512\r\n")
	waitForEvent(t, events)
}
