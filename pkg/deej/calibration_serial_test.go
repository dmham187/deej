package deej

import (
	"testing"
	"time"
)

// calibratedSerialIO builds a serial io whose lines can be fed directly to handleLine
func calibratedSerialIO(t *testing.T, cal *Calibration, invert bool) (*SerialIO, chan SliderMoveEvent) {
	t.Helper()

	sio, _, events := newTestSerialIO(t, &portScript{}, 0)
	sio.deej.config.InvertSliders = invert

	manager := newCalibrationManager(sio.logger, sio.deej.notifier, tempCalibrationPath(t), sio, func() bool { return invert })
	manager.active = cal
	sio.deej.calibration = manager

	return sio, events
}

func expectEvents(t *testing.T, events chan SliderMoveEvent, want map[int]float32) {
	t.Helper()

	for remaining := len(want); remaining > 0; remaining-- {
		event := waitForEvent(t, events)

		expected, ok := want[event.SliderID]
		if !ok || !near(event.PercentValue, expected) {
			t.Fatalf("got event %+v, want values %v", event, want)
		}

		delete(want, event.SliderID)
	}
}

func expectNoEvent(t *testing.T, events chan SliderMoveEvent) {
	t.Helper()

	select {
	case event := <-events:
		t.Fatalf("unexpected event %+v", event)
	case <-time.After(100 * time.Millisecond):
	}
}

func TestHandleLineWithoutCalibrationIsUnchanged(t *testing.T) {
	sio, _, events := newTestSerialIO(t, &portScript{}, 0)

	sio.handleLine(sio.logger, "511|1023|0|1000\r\n")

	// the plain linear mapping, rounded down to two digits
	expectEvents(t, events, map[int]float32{0: 0.49, 1: 1, 2: 0, 3: 0.97})
}

func TestHandleLineAppliesCalibrationPerSlider(t *testing.T) {
	cal := &Calibration{Sliders: map[int]SliderCalibration{
		0: {Raw0: 12, Raw50: 508, Raw100: 1010},
		1: {Raw0: 1012, Raw50: 530, Raw100: 9},
	}}

	sio, events := calibratedSerialIO(t, cal, false)

	sio.handleLine(sio.logger, "508|530|511\r\n")
	expectEvents(t, events, map[int]float32{0: 0.5, 1: 0.5, 2: 0.49})

	// the stops are reached exactly, even though the raw values never are 0 / 1023
	sio.handleLine(sio.logger, "12|9|0\r\n")
	expectEvents(t, events, map[int]float32{0: 0, 1: 1, 2: 0})
}

func TestHandleLineInvertsAfterCalibration(t *testing.T) {
	cal := &Calibration{Sliders: map[int]SliderCalibration{0: {Raw0: 12, Raw50: 508, Raw100: 1010}}}
	sio, events := calibratedSerialIO(t, cal, true)

	sio.handleLine(sio.logger, "12|1010\r\n")

	// slider 0 is calibrated and reads 0 at its bottom stop, which inversion turns into 100%.
	// slider 1 is not calibrated: its raw 1010 is 0.98 linearly, 0.02 inverted
	expectEvents(t, events, map[int]float32{0: 1, 1: 0.02})
}

func TestNoiseGateStillAppliesToCalibratedValues(t *testing.T) {
	cal := &Calibration{Sliders: map[int]SliderCalibration{0: {Raw0: 12, Raw50: 508, Raw100: 1010}}}
	sio, events := calibratedSerialIO(t, cal, false)

	sio.handleLine(sio.logger, "508\r\n")
	expectEvents(t, events, map[int]float32{0: 0.5})

	// a jitter of a few raw units is below the gate
	sio.handleLine(sio.logger, "515\r\n")
	sio.handleLine(sio.logger, "502\r\n")
	expectNoEvent(t, events)

	sio.handleLine(sio.logger, "600\r\n")
	waitForEvent(t, events)
}

func TestSuspendedMoveEventsAreResyncedOnResume(t *testing.T) {
	sio, _, events := newTestSerialIO(t, &portScript{}, 0)

	samples, unsubscribe := sio.SubscribeToRawValues()
	defer unsubscribe()

	sio.handleLine(sio.logger, "100|200\r\n")
	expectEvents(t, events, map[int]float32{0: 0.09, 1: 0.19})

	sio.SetMoveEventsSuspended(true)
	sio.handleLine(sio.logger, "900|800\r\n")
	expectNoEvent(t, events)

	// the raw values keep flowing, with every line while suspended or not
	var got [][]int
	for i := 0; i < 2; i++ {
		select {
		case sample := <-samples:
			got = append(got, sample.Values)
		case <-time.After(time.Second):
			t.Fatal("no raw sample")
		}
	}

	if got[0][0] != 100 || got[1][0] != 900 || got[1][1] != 800 {
		t.Errorf("raw samples = %v", got)
	}

	// after resuming, even unchanged values are sent again
	sio.SetMoveEventsSuspended(false)
	sio.handleLine(sio.logger, "900|800\r\n")
	expectEvents(t, events, map[int]float32{0: 0.87, 1: 0.78})
}

func TestRawFeedNeverBlocksAndStopsAfterUnsubscribe(t *testing.T) {
	var feed rawFeed

	if feed.active() {
		t.Error("a new feed must be inactive")
	}

	slow, unsubscribeSlow := feed.subscribe()
	fast, unsubscribeFast := feed.subscribe()

	done := make(chan struct{})

	go func() {
		defer close(done)

		// far more than the buffer holds, with nobody reading from `slow`
		for i := 0; i < 5*rawSubscriberBuffer; i++ {
			feed.publish(RawSample{Values: []int{i}})

			select {
			case <-fast:
			default:
			}
		}
	}()

	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("publish blocked on a slow subscriber")
	}

	if len(slow) != rawSubscriberBuffer {
		t.Errorf("slow subscriber has %d samples buffered, want %d", len(slow), rawSubscriberBuffer)
	}

	unsubscribeSlow()
	unsubscribeFast()

	if feed.active() {
		t.Error("the feed must be inactive after the last unsubscribe")
	}

	feed.publish(RawSample{Values: []int{1}})
}
