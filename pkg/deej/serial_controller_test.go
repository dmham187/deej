package deej

import (
	"errors"
	"fmt"
	"io"
	"strings"
	"sync"
	"testing"
	"time"
)

// fakeController is a serial connection to a pretend controller: it records every line the client writes and
// answers them like the firmware does (or doesn't)
type fakeController struct {
	*fakeConn

	lock    sync.Mutex
	written []string
	queue   chan string

	// called in order for every written line, on its own goroutine, so it may send
	respond func(f *fakeController, line string)
	done    chan struct{}

	// writes block until this is closed (nil: they don't)
	stall    chan struct{}
	stallOne sync.Once

	staged []string
	pins   []string
}

func newFakeController(t *testing.T) *fakeController {
	f := &fakeController{fakeConn: newFakeConn(), queue: make(chan string, 64), done: make(chan struct{})}

	go func() {
		for {
			select {
			case <-f.done:
				return

			case line := <-f.queue:
				f.lock.Lock()
				respond := f.respond
				f.lock.Unlock()

				if respond != nil {
					respond(f, line)
				}
			}
		}
	}()

	t.Cleanup(func() { close(f.done) })

	return f
}

func (f *fakeController) Write(p []byte) (int, error) {
	if f.stall != nil {
		<-f.stall
	}

	for _, line := range strings.Split(strings.TrimRight(string(p), "\r\n"), "\r\n") {
		f.lock.Lock()
		f.written = append(f.written, line)
		f.lock.Unlock()

		select {
		case f.queue <- line:
		default:
		}
	}

	return len(p), nil
}

func (f *fakeController) writes() []string {
	f.lock.Lock()
	defer f.lock.Unlock()

	return append([]string{}, f.written...)
}

func (f *fakeController) say(line string) {
	// the reader is gone when the test is over
	f.fakeConn.w.Write([]byte(line + "\r\n"))
}

// firmware03 makes the fake behave like firmware 0.3.0 with the given allowed pins
func (f *fakeController) firmware03(allowed string) {
	f.lock.Lock()
	defer f.lock.Unlock()

	f.pins = []string{"0", "1", "2", "3", "4"}
	f.respond = func(f *fakeController, line string) {
		switch {
		case line == "?caps":
			f.say("!caps|1|fw=0.3.0|pins=" + allowed + "|max=8")

		case strings.HasPrefix(line, "!set|pins|"):
			f.staged = strings.Split(strings.TrimPrefix(line, "!set|pins|"), ",")
			f.say("!ok|set|pins")

		case line == "!apply":
			if f.staged != nil {

				// a line with the old pins is still on its way when the apply happens
				f.say("100|200|300|400|500")
				f.pins = f.staged
				f.staged = nil
			}

			f.say("!ok|apply")
			f.say(sliderLine(len(f.pins), 512))

		case line == "!defaults":
			f.pins = []string{"0", "1", "2", "3", "4"}
			f.say("!ok|defaults")
			f.say(sliderLine(5, 512))
		}
	}
}

func sliderLine(count int, value int) string {
	values := make([]string, count)
	for i := range values {
		values[i] = fmt.Sprint(value + i)
	}

	return strings.Join(values, "|")
}

// quick timings, so that the tests don't wait for seconds
func fastControllerTimings() controllerTimings {
	return controllerTimings{
		capsTimeout:  200 * time.Millisecond,
		capsRetry:    80 * time.Millisecond,
		applyTimeout: 150 * time.Millisecond,
		writeTimeout: 100 * time.Millisecond,
	}
}

func startControllerTest(t *testing.T, f io.ReadWriteCloser, pins []int) (*SerialIO, *recordingNotifier, chan SliderMoveEvent) {
	t.Helper()

	sio, notifier, events := newTestSerialIO(t, &portScript{results: []interface{}{f}}, 0)
	sio.deej.config.ControllerPins = pins
	sio.controller.timings = fastControllerTimings()

	if err := sio.Start(); err != nil {
		t.Fatalf("start: %v", err)
	}

	waitForState(t, sio, StateConnected)

	return sio, notifier, events
}

// reloadConfig simulates a config reload that changed controller.pins and waits until the serial side has
// read them, so that the next change doesn't overlap with this one
func reloadConfig(t *testing.T, sio *SerialIO, pins []int) {
	t.Helper()

	sio.controller.lock.RLock()
	before := sio.controller.wantedVersions
	sio.controller.lock.RUnlock()

	sio.deej.config.ControllerPins = pins
	sio.deej.config.onConfigReloaded()

	waitFor(t, "the reload to be read", func() bool {
		sio.controller.lock.RLock()
		defer sio.controller.lock.RUnlock()

		return sio.controller.wantedVersions > before
	})
}

func waitForController(t *testing.T, sio *SerialIO, state string) ControllerInfo {
	t.Helper()

	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if info := sio.ControllerInfo(); info.State == state {
			return info
		}

		time.Sleep(time.Millisecond)
	}

	t.Fatalf("controller state is %+v, wanted %s", sio.ControllerInfo(), state)

	return ControllerInfo{}
}

func waitFor(t *testing.T, what string, condition func() bool) {
	t.Helper()

	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if condition() {
			return
		}

		time.Sleep(time.Millisecond)
	}

	t.Fatalf("timed out waiting for %s", what)
}

func noEvent(t *testing.T, events chan SliderMoveEvent, within time.Duration) {
	t.Helper()

	select {
	case event := <-events:
		t.Fatalf("unexpected slider event %+v", event)
	case <-time.After(within):
	}
}

func equalStringLists(a, b []string) bool {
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

func TestLegacyFirmwareIsLeftAlone(t *testing.T) {
	f := newFakeController(t)
	sio, notifier, events := startControllerTest(t, f, []int{0, 1, 2})

	// a legacy firmware is silent, so the question is asked and repeated once, nothing else
	info := waitForController(t, sio, ControllerLegacy)
	time.Sleep(60 * time.Millisecond)

	if info.Supported || info.Firmware != "" {
		t.Fatalf("legacy controller reported as supported: %+v", info)
	}

	if got := f.writes(); !equalStringLists(got, []string{"?caps", "?caps"}) {
		t.Fatalf("a legacy firmware must only be asked for its capabilities, got %q", got)
	}

	// slider lines were never held back and still work, with the old volumes behaviour
	f.say("1023|0")

	first, second := waitForEvent(t, events), waitForEvent(t, events)
	if first.SliderID != 0 || first.PercentValue != 1 || second.SliderID != 1 || second.PercentValue != 0 {
		t.Fatalf("unexpected events: %+v %+v", first, second)
	}

	if notifier.count() != 0 {
		t.Fatalf("a legacy firmware must not cause a notification, got %v", notifier.titles)
	}
}

func TestSlidersWorkWhileWaitingForTheCapabilities(t *testing.T) {
	f := newFakeController(t)
	_, _, events := startControllerTest(t, f, nil)

	// the question is open for 200 ms in this test, but lines are handled all the time
	f.say("512")
	waitForEvent(t, events)
}

func TestPushesPinsAndIgnoresSlidersUntilConfirmed(t *testing.T) {
	f := newFakeController(t)
	f.firmware03("0,1,2,3,4")

	sio, notifier, events := startControllerTest(t, f, []int{0, 2, 4})
	info := waitForController(t, sio, ControllerReady)

	if got := f.writes(); !equalStringLists(got, []string{"?caps", "!set|pins|0,2,4", "!apply"}) {
		t.Fatalf("unexpected conversation %q", got)
	}

	if !info.Supported || info.Firmware != "0.3.0" || info.Protocol != 1 || info.Max != 8 ||
		!equalInts(info.AllowedPins, []int{0, 1, 2, 3, 4}) || !equalInts(info.AppliedPins, []int{0, 2, 4}) {
		t.Fatalf("unexpected info %+v", info)
	}

	// the five-slider line that arrived before "!ok|apply" made no events, the three-slider line after it did
	for i := 0; i < 3; i++ {
		event := waitForEvent(t, events)

		if event.SliderID != i {
			t.Fatalf("event %d is for slider %d", i, event.SliderID)
		}

		// 512+i of 1023, not 100/200/300 of the old line
		if event.PercentValue < 0.49 || event.PercentValue > 0.52 {
			t.Fatalf("event %d has value %v, this is not the line after the apply", i, event.PercentValue)
		}
	}

	noEvent(t, events, 30*time.Millisecond)

	// and later lines work as usual
	f.say(sliderLine(3, 100))

	for i := 0; i < 3; i++ {
		waitForEvent(t, events)
	}

	if notifier.count() != 0 {
		t.Fatalf("unexpected notifications %v", notifier.titles)
	}
}

func TestNoControllerSectionAsksForTheDefaults(t *testing.T) {
	f := newFakeController(t)
	f.firmware03("0,1,2,3,4")

	sio, _, events := startControllerTest(t, f, nil)
	info := waitForController(t, sio, ControllerReady)

	if got := f.writes(); !equalStringLists(got, []string{"?caps", "!defaults"}) {
		t.Fatalf("unexpected conversation %q", got)
	}

	if info.AppliedPins != nil {
		t.Fatalf("defaults have no pin list: %+v", info)
	}

	for i := 0; i < 5; i++ {
		waitForEvent(t, events)
	}
}

func TestInvalidPinsInTheConfigAreNotPushed(t *testing.T) {
	f := newFakeController(t)
	f.firmware03("0,1,2,3,4")

	sio, notifier, events := startControllerTest(t, f, []int{0, 7})
	info := waitForController(t, sio, ControllerError)

	if info.Error != controllerErrPinsInvalid {
		t.Fatalf("unexpected error %q", info.Error)
	}

	time.Sleep(50 * time.Millisecond)

	if got := f.writes(); !equalStringLists(got, []string{"?caps"}) {
		t.Fatalf("invalid pins must not be sent, got %q", got)
	}

	if notifier.count() != 1 {
		t.Fatalf("expected exactly one notification, got %v", notifier.titles)
	}

	// the sliders are not held back
	f.say("100|200")
	waitForEvent(t, events)

	// the same invalid list again (a reload) doesn't notify again
	reloadConfig(t, sio, []int{0, 7})
	time.Sleep(50 * time.Millisecond)

	if notifier.count() != 1 {
		t.Fatalf("expected still one notification, got %v", notifier.titles)
	}
}

func TestUnusableControllerPinsLeaveTheControllerAlone(t *testing.T) {
	f := newFakeController(t)
	f.firmware03("0,1,2,3,4")

	sio, notifier, events := newTestSerialIO(t, &portScript{results: []interface{}{f}}, 0)

	// controller.pins is there, but a typo made it unusable: the config reports nil pins and the invalid flag
	sio.deej.config.ControllerPins = nil
	sio.deej.config.ControllerPinsInvalid = true
	sio.controller.timings = fastControllerTimings()

	if err := sio.Start(); err != nil {
		t.Fatalf("start: %v", err)
	}

	waitForState(t, sio, StateConnected)

	info := waitForController(t, sio, ControllerError)
	if info.Error != controllerErrPinsInvalid {
		t.Fatalf("unexpected error %q", info.Error)
	}

	time.Sleep(50 * time.Millisecond)

	// nothing but the question: in particular no "!defaults", which would reset the controller's pins
	if got := f.writes(); !equalStringLists(got, []string{"?caps"}) {
		t.Fatalf("an unusable section must not change the controller, got %q", got)
	}

	if notifier.count() != 1 {
		t.Fatalf("expected exactly one notification, got %v", notifier.titles)
	}

	// the sliders are not held back
	f.say("100|200")
	waitForEvent(t, events)
}

func TestMissingApplyConfirmationTimesOut(t *testing.T) {
	f := newFakeController(t)

	f.lock.Lock()
	f.respond = func(f *fakeController, line string) {
		switch {
		case line == "?caps":
			f.say("!caps|1|fw=0.3.0|pins=0,1,2,3,4|max=8")

		case line == "!apply":
			// no confirmation
			f.say("11|22|33")
		}
	}
	f.lock.Unlock()

	sio, notifier, events := startControllerTest(t, f, []int{0, 1, 2})
	info := waitForController(t, sio, ControllerError)

	if info.Error != controllerErrApplyTimeout {
		t.Fatalf("unexpected error %q", info.Error)
	}

	// until the timeout, lines were ignored; afterwards they work
	noEvent(t, events, 20*time.Millisecond)
	f.say("11|22|33")

	for i := 0; i < 3; i++ {
		waitForEvent(t, events)
	}

	if notifier.count() != 1 {
		t.Fatalf("expected exactly one notification, got %v", notifier.titles)
	}

	// a late confirmation still completes the push
	f.say("!ok|apply")
	waitForController(t, sio, ControllerReady)
}

func TestFirmwareRejectingTheSettingIsShownOnce(t *testing.T) {
	f := newFakeController(t)

	f.lock.Lock()
	f.respond = func(f *fakeController, line string) {
		switch {
		case line == "?caps":
			f.say("!caps|1|fw=0.3.0|pins=0,1,2,3,4|max=8")

		case strings.HasPrefix(line, "!set|"):
			f.say("!err|set_invalid|pins")

		case line == "!apply":
			f.say("!ok|apply")
		}
	}
	f.lock.Unlock()

	sio, notifier, _ := startControllerTest(t, f, []int{0, 1})
	info := waitForController(t, sio, ControllerError)

	if info.Error != controllerErrSetInvalid {
		t.Fatalf("unexpected error %q", info.Error)
	}

	if notifier.count() != 1 {
		t.Fatalf("expected exactly one notification, got %v", notifier.titles)
	}
}

func TestMalformedCapabilitiesAreNotUsed(t *testing.T) {
	f := newFakeController(t)

	f.lock.Lock()
	f.respond = func(f *fakeController, line string) {
		if line == "?caps" {
			f.say("!caps|1|fw=0.3.0|pins=a,b|max=8")
		}
	}
	f.lock.Unlock()

	sio, _, events := startControllerTest(t, f, []int{0, 1})
	info := waitForController(t, sio, ControllerError)

	if info.Error != controllerErrCaps || info.Supported {
		t.Fatalf("unexpected info %+v", info)
	}

	time.Sleep(50 * time.Millisecond)

	if got := f.writes(); len(got) == 0 || got[len(got)-1] != "?caps" || len(got) > 2 {
		t.Fatalf("nothing but the question should have been sent, got %q", got)
	}

	f.say("100|200")
	waitForEvent(t, events)
}

func TestConfigReloadPushesTheNewPins(t *testing.T) {
	f := newFakeController(t)
	f.firmware03("0,1,2,3,4")

	sio, _, events := startControllerTest(t, f, []int{0, 1, 2})
	waitForController(t, sio, ControllerReady)

	for i := 0; i < 3; i++ {
		waitForEvent(t, events)
	}

	// a reload that doesn't change the pins sends nothing
	reloadConfig(t, sio, []int{0, 1, 2})
	time.Sleep(50 * time.Millisecond)

	if got := f.writes(); len(got) != 3 {
		t.Fatalf("an unchanged reload must not send anything, got %q", got)
	}

	reloadConfig(t, sio, []int{3, 4})

	waitFor(t, "the second push", func() bool { return len(f.writes()) == 5 })

	if got := f.writes()[3:]; !equalStringLists(got, []string{"!set|pins|3,4", "!apply"}) {
		t.Fatalf("unexpected second push %q", got)
	}

	info := waitForController(t, sio, ControllerReady)
	waitFor(t, "applied pins", func() bool { return equalInts(sio.ControllerInfo().AppliedPins, []int{3, 4}) })

	_ = info

	// two sliders now: the new line moves both
	for i := 0; i < 2; i++ {
		waitForEvent(t, events)
	}

	// back to "no section": the defaults
	reloadConfig(t, sio, nil)

	waitFor(t, "the defaults", func() bool { return len(f.writes()) == 6 })

	if got := f.writes()[5]; got != "!defaults" {
		t.Fatalf("expected !defaults, got %q", got)
	}

	waitFor(t, "ready after defaults", func() bool {
		info := sio.ControllerInfo()
		return info.State == ControllerReady && info.AppliedPins == nil
	})
}

func TestBootMessageSendsTheSettingsAgain(t *testing.T) {
	f := newFakeController(t)
	f.firmware03("0,1,2,3,4")

	sio, _, _ := startControllerTest(t, f, []int{1, 2})
	waitForController(t, sio, ControllerReady)

	f.say("!info|boot|fw=0.3.0 sliders=5 reset=task_wdt")

	waitFor(t, "the second push", func() bool { return len(f.writes()) == 5 })

	if got := f.writes()[3:]; !equalStringLists(got, []string{"!set|pins|1,2", "!apply"}) {
		t.Fatalf("unexpected push after a restart %q", got)
	}

	waitForController(t, sio, ControllerReady)
}

func TestBootMessageOfALegacyFirmwareAsksAgain(t *testing.T) {
	f := newFakeController(t)
	sio, _, _ := startControllerTest(t, f, nil)
	waitForController(t, sio, ControllerLegacy)

	// the controller was flashed with the new firmware and restarted
	f.firmware03("0,1,2,3,4")
	f.say("!info|boot|fw=0.3.0 sliders=5 reset=power_on")

	waitForController(t, sio, ControllerReady)
}

func TestReplayedProbeMessagesReachTheSession(t *testing.T) {
	f := newFakeController(t)

	conn := &bufferedConn{ReadWriteCloser: f, reader: nil, statusLines: []string{
		"!info|boot|fw=0.2.0 sliders=5 reset=power_on\r\n",
		"!info|hello|fw=0.2.0 sliders=5 reset=power_on\r\n",
	}}

	sio, _, _ := newTestSerialIO(t, &portScript{}, 0)

	// the replay goes through the same handler as live lines: boot and hello both ask for a resync
	sio.replayProbeMessages(sio.logger, conn)

	if len(conn.statusLines) != 0 {
		t.Fatalf("replayed lines must be consumed, %d left", len(conn.statusLines))
	}

	if sio.resyncRequested != 1 {
		t.Fatal("the replayed boot/hello lines were not handled")
	}
}

func TestStalledWriteNeverBlocksReadingAndDropsTheConnection(t *testing.T) {
	stalled := newFakeController(t)
	stalled.stall = make(chan struct{})
	healthy := newFakeController(t)

	script := &portScript{results: []interface{}{stalled, healthy}}
	sio, _, events := newTestSerialIO(t, script, 0)
	sio.controller.timings = fastControllerTimings()

	if err := sio.Start(); err != nil {
		t.Fatalf("start: %v", err)
	}

	waitForState(t, sio, StateConnected)

	// the port doesn't take the "?caps", but everything it sends is still read right away
	start := time.Now()
	stalled.say("256")
	event := waitForEvent(t, events)

	if event.SliderID != 0 || time.Since(start) > 50*time.Millisecond {
		t.Fatalf("reading was held up by the stalled write (%v)", time.Since(start))
	}

	// after the write timeout the connection is renewed through the normal reconnect path
	waitFor(t, "a second connection", func() bool { return script.openCount() >= 2 })
	waitForState(t, sio, StateConnected)

	healthy.say("512")
	waitForEvent(t, events)

	close(stalled.stall)
}

func TestWriterReportsWriteErrors(t *testing.T) {
	stop := make(chan struct{})
	defer close(stop)

	writer := newSerialWriter(failingWriter{}, time.Second, stop)

	if !writer.send("?caps") {
		t.Fatal("the queue should have room")
	}

	select {
	case err := <-writer.failed:
		if err == nil {
			t.Fatal("expected an error")
		}
	case <-time.After(time.Second):
		t.Fatal("the write error was not reported")
	}
}

func TestWriterQueueIsBounded(t *testing.T) {
	stop := make(chan struct{})
	defer close(stop)

	block := make(chan struct{})
	defer close(block)

	writer := newSerialWriter(blockingWriter{block}, time.Hour, stop)

	accepted := 0
	for i := 0; i < 100; i++ {
		if writer.send("x") {
			accepted++
		}
	}

	if accepted > serialWriteQueueSize+1 {
		t.Fatalf("the queue took %d lines, it must be bounded to about %d", accepted, serialWriteQueueSize)
	}
}

type failingWriter struct{}

func (failingWriter) Write([]byte) (int, error) { return 0, errors.New("device gone") }

type blockingWriter struct{ release chan struct{} }

func (b blockingWriter) Write(p []byte) (int, error) {
	<-b.release
	return len(p), nil
}

func TestParseControllerCaps(t *testing.T) {
	good, ok := parseFirmwareMessage("!caps|1|fw=0.3.0|pins=0,1,2,3,4|max=8\r\n")
	if !ok {
		t.Fatal("the caps line is not recognised as a firmware message")
	}

	caps, err := parseControllerCaps(good)
	if err != nil || caps.protocol != 1 || caps.firmware != "0.3.0" || caps.max != 8 || !equalInts(caps.pins, []int{0, 1, 2, 3, 4}) {
		t.Fatalf("unexpected caps %+v, %v", caps, err)
	}

	// later versions may add fields
	future, _ := parseFirmwareMessage("!caps|2|fw=0.9.0|display=128x64|pins=0,1|max=2|extra\r\n")
	if caps, err := parseControllerCaps(future); err != nil || caps.protocol != 2 || caps.max != 2 {
		t.Fatalf("unknown fields must be ignored: %+v, %v", caps, err)
	}

	for _, line := range []string{
		"!caps|x|fw=1|pins=0|max=1\r\n",
		"!caps|1|fw=1|max=4\r\n",
		"!caps|1|fw=1|pins=0,,1|max=4\r\n",
		"!caps|1|fw=1|pins=-1|max=4\r\n",
		"!caps|1|fw=1|pins=0\r\n",
		"!caps|1|fw=1|pins=0|max=0\r\n",
		"!caps|1|fw=1|pins=0|max=99\r\n",
	} {
		message, _ := parseFirmwareMessage(line)

		if _, err := parseControllerCaps(message); err == nil {
			t.Errorf("%q should not be accepted", line)
		}
	}
}

func TestParseControllerPins(t *testing.T) {
	good := [][]interface{}{{0}, {0, 1, 2, 3, 4}, {4, 0}, {1, 2, 3, 4, 5, 6, 7, 8}}

	for _, list := range good {
		if _, err := parseControllerPins(list); err != nil {
			t.Errorf("%v should be valid: %v", list, err)
		}
	}

	bad := []interface{}{
		[]interface{}{},
		[]interface{}{1, 1},
		[]interface{}{-1},
		[]interface{}{1, 2, 3, 4, 5, 6, 7, 8, 9},
		[]interface{}{"a"},
		[]interface{}{1.5},
		[]interface{}{nil},
		"0,1",
		3,
		nil,
	}

	for _, raw := range bad {
		if _, err := parseControllerPins(raw); err == nil {
			t.Errorf("%#v should be rejected", raw)
		}
	}
}

func TestValidatePinListAgainstTheController(t *testing.T) {
	allowed := []int{0, 1, 2, 3, 4}

	if err := validatePinList([]int{4, 0}, allowed, 8); err != nil {
		t.Errorf("valid list rejected: %v", err)
	}

	for _, pins := range [][]int{{5}, {0, 0}, {-1}, {}, {0, 1, 2, 3, 4, 0}} {
		if err := validatePinList(pins, allowed, 8); err == nil {
			t.Errorf("%v should be rejected", pins)
		}
	}

	if err := validatePinList([]int{0, 1, 2}, allowed, 2); err == nil {
		t.Error("more pins than the firmware's maximum should be rejected")
	}
}

func TestProbeKeepsTheStatusLinesItConsumed(t *testing.T) {
	conn := newFakeConn()

	go func() {
		for _, line := range []string{
			"!info|boot|fw=0.3.0 sliders=5 reset=power_on\r\n", "10|20\r\n",
			"!info|hello|fw=0.3.0 sliders=5 reset=power_on\r\n", "11|21\r\n", "12|22\r\n", "13|23\r\n",
		} {
			conn.w.Write([]byte(line))
		}
	}()

	verified, ok := probe(conn, 3, time.Second)
	if !ok {
		t.Fatal("expected the stream to be accepted")
	}

	buffered, isBuffered := verified.(*bufferedConn)
	if !isBuffered {
		t.Fatalf("unexpected connection type %T", verified)
	}

	if len(buffered.statusLines) != 2 || !strings.HasPrefix(buffered.statusLines[0], "!info|boot|") ||
		!strings.HasPrefix(buffered.statusLines[1], "!info|hello|") {
		t.Fatalf("the status lines read while probing were lost: %q", buffered.statusLines)
	}
}
