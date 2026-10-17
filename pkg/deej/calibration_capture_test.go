package deej

import (
	"context"
	"errors"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"
)

// fakeClock only moves when told to. Timers fire when fire() is called
type fakeClock struct {
	mu     sync.Mutex
	now    time.Time
	timers []chan time.Time
}

func newFakeClock() *fakeClock { return &fakeClock{now: time.Unix(1000, 0)} }

func (c *fakeClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.now
}

func (c *fakeClock) After(time.Duration) <-chan time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()

	ch := make(chan time.Time, 1)
	c.timers = append(c.timers, ch)

	return ch
}

// waitForTimers blocks until n timers have been requested
func (c *fakeClock) waitForTimers(t *testing.T, n int) {
	t.Helper()

	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		c.mu.Lock()
		have := len(c.timers)
		c.mu.Unlock()

		if have >= n {
			return
		}

		time.Sleep(time.Millisecond)
	}

	t.Fatalf("timed out waiting for timer #%d", n)
}

// fire makes the nth timer (1-based) go off
func (c *fakeClock) fire(n int) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.timers[n-1] <- c.now
}

// captureRun runs captureCalibration in the background and feeds it samples
type captureRun struct {
	t       *testing.T
	clock   *fakeClock
	samples chan RawSample
	events  chan calibrationEvent
	cancel  context.CancelFunc
	done    chan struct{}

	cal *Calibration
	err error

	// the timestamp of the next sample, starting after the arm delay
	at time.Time
}

func startCapture(t *testing.T, invert bool) *captureRun {
	t.Helper()

	ctx, cancel := context.WithCancel(context.Background())

	r := &captureRun{
		t:       t,
		clock:   newFakeClock(),
		samples: make(chan RawSample),
		events:  make(chan calibrationEvent, 100),
		cancel:  cancel,
		done:    make(chan struct{}),
	}

	r.at = r.clock.Now().Add(calibrationArmDelay + time.Second)

	go func() {
		defer close(r.done)
		r.cal, r.err = captureCalibration(ctx, r.samples, r.clock, defaultCaptureConfig(invert),
			func(e calibrationEvent) { r.events <- e })
	}()

	t.Cleanup(cancel)

	return r
}

// send delivers one sample, giving up if the capture has already finished
func (r *captureRun) send(values []int, at time.Time) bool {
	select {
	case r.samples <- RawSample{At: at, Values: values}:
		return true
	case <-r.done:
		return false
	case <-time.After(2 * time.Second):
		r.t.Fatal("capture does not consume samples")
		return false
	}
}

// hold keeps the sliders at the given values (with +-2 of jitter) for the given duration
func (r *captureRun) hold(values []int, d time.Duration) {
	end := r.at.Add(d)

	for i := 0; r.at.Before(end); i++ {
		jittered := make([]int, len(values))
		for idx, v := range values {
			jittered[idx] = v + (i%3 - 1)
		}

		if !r.send(jittered, r.at) {
			return
		}

		r.at = r.at.Add(10 * time.Millisecond)
	}
}

func (r *captureRun) wait() {
	r.t.Helper()

	select {
	case <-r.done:
	case <-time.After(2 * time.Second):
		r.t.Fatal("capture did not finish")
	}
}

func (r *captureRun) drainEvents() []calibrationEvent {
	var all []calibrationEvent

	for {
		select {
		case e := <-r.events:
			all = append(all, e)
		default:
			return all
		}
	}
}

func TestCaptureHappyPath(t *testing.T) {
	r := startCapture(t, false)

	// samples before the arm delay (the user is still reading the notification) must be ignored
	r.send([]int{500, 500}, r.clock.Now().Add(time.Second))
	r.send([]int{500, 500}, r.clock.Now().Add(2*time.Second))

	r.hold([]int{1010, 1000}, 1100*time.Millisecond) // 100%
	r.hold([]int{300, 700}, 50*time.Millisecond)     // still travelling to 50%, not calm for long enough
	r.hold([]int{900, 100}, 50*time.Millisecond)
	r.hold([]int{508, 520}, 1100*time.Millisecond) // 50%
	r.hold([]int{12, 14}, 1100*time.Millisecond)   // 0%
	r.wait()

	if r.err != nil {
		t.Fatalf("unexpected error: %v", r.err)
	}

	want := map[int]SliderCalibration{
		0: {Raw0: 12, Raw50: 508, Raw100: 1010},
		1: {Raw0: 14, Raw50: 520, Raw100: 1000},
	}

	if !reflect.DeepEqual(r.cal.Sliders, want) || r.cal.SliderCount != 2 {
		t.Errorf("calibration = %+v, want %+v", r.cal, want)
	}

	var kinds []calibrationEventKind
	var percents []int

	for _, e := range r.drainEvents() {
		kinds = append(kinds, e.Kind)
		percents = append(percents, e.Percent)
	}

	wantKinds := []calibrationEventKind{
		calibrationEventPrompt, calibrationEventCaptured,
		calibrationEventPrompt, calibrationEventCaptured,
		calibrationEventPrompt, calibrationEventCaptured,
	}

	if !reflect.DeepEqual(kinds, wantKinds) || !reflect.DeepEqual(percents, []int{100, 100, 50, 50, 0, 0}) {
		t.Errorf("events = %v / %v", kinds, percents)
	}
}

func TestCaptureReversedDirection(t *testing.T) {
	r := startCapture(t, false)

	r.hold([]int{9}, 1100*time.Millisecond)
	r.hold([]int{530}, 1100*time.Millisecond)
	r.hold([]int{1012}, 1100*time.Millisecond)
	r.wait()

	if r.err != nil {
		t.Fatalf("unexpected error: %v", r.err)
	}

	if got := r.cal.Sliders[0]; got != (SliderCalibration{Raw0: 1012, Raw50: 530, Raw100: 9}) {
		t.Errorf("calibration = %+v", got)
	}
}

func TestCaptureStoresHardwareTermsWhenInverted(t *testing.T) {
	r := startCapture(t, true)

	// with invert_sliders the 100% *volume* position reads low
	r.hold([]int{9}, 1100*time.Millisecond)
	r.hold([]int{530}, 1100*time.Millisecond)
	r.hold([]int{1012}, 1100*time.Millisecond)
	r.wait()

	if r.err != nil {
		t.Fatalf("unexpected error: %v", r.err)
	}

	// raw 9 is hardware position 0, and so the volume mapping after inversion gives 100% there
	got := r.cal.Sliders[0]
	if got != (SliderCalibration{Raw0: 9, Raw50: 530, Raw100: 1012}) {
		t.Errorf("calibration = %+v", got)
	}

	if inverted := 1 - got.Scalar(9); inverted != 1 {
		t.Errorf("volume at the first position = %v, want 1", inverted)
	}
}

func TestCaptureWaitsForSlidersThatDidNotMove(t *testing.T) {
	r := startCapture(t, false)

	r.hold([]int{1010, 1000}, 1100*time.Millisecond)
	r.clock.waitForTimers(t, 2)

	// slider 2 stays where it was
	r.hold([]int{508, 1000}, 1500*time.Millisecond)
	r.clock.fire(2)
	r.wait()

	if !errors.Is(r.err, errCalibrationTimeout) || !strings.Contains(r.err.Error(), "slider(s) 2 did not move") {
		t.Errorf("error = %v", r.err)
	}

	var notMoved []calibrationEvent

	for _, e := range r.drainEvents() {
		if e.Kind == calibrationEventNotMoved {
			notMoved = append(notMoved, e)
		}
	}

	if len(notMoved) != 1 || !reflect.DeepEqual(notMoved[0].Sliders, []int{1}) || notMoved[0].Percent != 50 {
		t.Errorf("not-moved events = %+v", notMoved)
	}
}

func TestCaptureTimesOutWhenSlidersNeverHoldStill(t *testing.T) {
	r := startCapture(t, false)

	// a spread far above the tolerance, forever
	for i := 0; i < 300; i++ {
		v := 400
		if i%2 == 0 {
			v = 600
		}

		if !r.send([]int{v}, r.at) {
			break
		}

		r.at = r.at.Add(10 * time.Millisecond)
	}

	r.clock.fire(1)
	r.wait()

	if !errors.Is(r.err, errCalibrationTimeout) || !strings.Contains(r.err.Error(), "100%") {
		t.Errorf("error = %v", r.err)
	}

	if r.cal != nil {
		t.Errorf("no calibration may be returned on failure, got %+v", r.cal)
	}
}

func TestCaptureCanBeCancelled(t *testing.T) {
	r := startCapture(t, false)

	r.hold([]int{1010}, 300*time.Millisecond)
	r.cancel()
	r.wait()

	if !errors.Is(r.err, errCalibrationCancelled) || r.cal != nil {
		t.Errorf("cal = %+v, err = %v", r.cal, r.err)
	}
}

func TestCaptureRejectsInvalidResultNamingTheSlider(t *testing.T) {
	r := startCapture(t, false)

	// slider 2 reads 900, 100, 500: not monotonic
	r.hold([]int{1010, 900}, 1100*time.Millisecond)
	r.hold([]int{508, 100}, 1100*time.Millisecond)
	r.hold([]int{12, 500}, 1100*time.Millisecond)
	r.wait()

	if r.err == nil || r.cal != nil || !strings.Contains(r.err.Error(), "slider 2") ||
		strings.Contains(r.err.Error(), "slider 1:") {
		t.Errorf("cal = %+v, err = %v", r.cal, r.err)
	}
}

func TestCaptureFailsWhenSliderCountChanges(t *testing.T) {
	r := startCapture(t, false)

	r.hold([]int{1010, 1000}, 1100*time.Millisecond)
	r.hold([]int{508}, 100*time.Millisecond)
	r.wait()

	if r.err == nil || !strings.Contains(r.err.Error(), "number of sliders changed") {
		t.Errorf("err = %v", r.err)
	}
}

func TestMedianValues(t *testing.T) {
	run := []RawSample{
		{Values: []int{10, 5}}, {Values: []int{12, 5}}, {Values: []int{11, 9}}, {Values: []int{300, 9}},
	}

	// the outlier doesn't pull the result, even counts round the middle pair up
	if got := medianValues(run); !reflect.DeepEqual(got, []int{12, 7}) {
		t.Errorf("median = %v", got)
	}
}
