package deej

import (
	"io/ioutil"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"go.uber.org/zap"
)

// fakeHost stands in for the serial layer
type fakeHost struct {
	mu        sync.Mutex
	state     ConnectionState
	samples   chan RawSample
	suspends  []bool
	resyncs   int
	subscribe int
}

func newFakeHost() *fakeHost {
	return &fakeHost{state: StateConnected, samples: make(chan RawSample, 10000)}
}

func (h *fakeHost) SubscribeToRawValues() (<-chan RawSample, func()) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.subscribe++

	return h.samples, func() {}
}

func (h *fakeHost) SetMoveEventsSuspended(suspended bool) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.suspends = append(h.suspends, suspended)
}

func (h *fakeHost) RequestResync() {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.resyncs++
}

func (h *fakeHost) ConnectionStatus() (ConnectionState, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.state, nil
}

func (h *fakeHost) suspendCalls() []bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	return append([]bool{}, h.suspends...)
}

func (h *fakeHost) resyncCount() int {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.resyncs
}

// feed pretends the sliders sit at the given values for the given duration
func (h *fakeHost) feed(values []int, d time.Duration) {
	end := time.Now().Add(d)

	for time.Now().Before(end) {
		h.samples <- RawSample{At: time.Now(), Values: values}
		time.Sleep(5 * time.Millisecond)
	}
}

func (n *recordingNotifier) has(title string) bool {
	n.mu.Lock()
	defer n.mu.Unlock()

	for _, t := range n.titles {
		if strings.Contains(t, title) {
			return true
		}
	}

	return false
}

func newTestManager(t *testing.T) (*calibrationManager, *fakeHost, *recordingNotifier) {
	t.Helper()

	host := newFakeHost()
	notifier := &recordingNotifier{}

	m := newCalibrationManager(zap.NewNop().Sugar(), notifier, tempCalibrationPath(t), host, func() bool { return false })

	// real time, but quick
	m.captureConf = func(invert bool) captureConfig {
		return captureConfig{StableFor: 50 * time.Millisecond, Tolerance: 8, StepTimeout: 5 * time.Second, Invert: invert}
	}

	t.Cleanup(m.stop)

	return m, host, notifier
}

func waitUntil(t *testing.T, what string, condition func() bool) {
	t.Helper()

	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if condition() {
			return
		}

		time.Sleep(2 * time.Millisecond)
	}

	t.Fatalf("timed out waiting for: %s", what)
}

func TestWizardCalibratesAndSaves(t *testing.T) {
	m, host, notifier := newTestManager(t)

	var statuses []string
	var statusLock sync.Mutex

	m.OnWizardStatus(func(running bool, status string) {
		statusLock.Lock()
		defer statusLock.Unlock()
		statuses = append(statuses, status)
	})

	if err := m.StartWizard(); err != nil {
		t.Fatal(err)
	}

	if !m.IsWizardRunning() {
		t.Error("the wizard should be running")
	}

	if err := m.StartWizard(); err == nil {
		t.Error("a second wizard must not start")
	}

	host.feed([]int{1010, 1000}, 300*time.Millisecond)
	host.feed([]int{508, 520}, 300*time.Millisecond)
	host.feed([]int{12, 14}, 300*time.Millisecond)

	waitUntil(t, "the wizard to finish", func() bool { return !m.IsWizardRunning() })

	cal := m.current()
	if cal == nil || cal.Sliders[0] != (SliderCalibration{Raw0: 12, Raw50: 508, Raw100: 1010}) ||
		cal.Sliders[1] != (SliderCalibration{Raw0: 14, Raw50: 520, Raw100: 1000}) {
		t.Fatalf("active calibration = %+v", cal)
	}

	saved, skipped, err := loadCalibrationFile(m.path)
	if err != nil || len(skipped) != 0 || saved.Len() != 2 {
		t.Errorf("saved file: %+v, %v, %v", saved, skipped, err)
	}

	// movement was suspended during the run and resumed (with a resync) afterwards
	if calls := host.suspendCalls(); len(calls) != 2 || !calls[0] || calls[1] {
		t.Errorf("suspend calls = %v", calls)
	}

	if host.resyncCount() == 0 {
		t.Error("expected a resync request")
	}

	if !notifier.has("Calibration: 100%") || !notifier.has("Calibration: 50%") || !notifier.has("Calibration: 0%") ||
		!notifier.has("Calibration saved") {
		t.Errorf("notifications = %v", notifier.titles)
	}

	statusLock.Lock()
	defer statusLock.Unlock()

	if len(statuses) == 0 || statuses[len(statuses)-1] != "" {
		t.Errorf("status updates = %q", statuses)
	}
}

func TestWizardCanBeCancelled(t *testing.T) {
	m, host, notifier := newTestManager(t)

	if err := m.StartWizard(); err != nil {
		t.Fatal(err)
	}

	host.feed([]int{1010}, 120*time.Millisecond)
	m.CancelWizard()

	waitUntil(t, "the wizard to stop", func() bool { return !m.IsWizardRunning() })

	if m.current() != nil {
		t.Error("a cancelled wizard must not change the calibration")
	}

	if _, err := os.Stat(m.path); !os.IsNotExist(err) {
		t.Error("a cancelled wizard must not write a file")
	}

	if calls := host.suspendCalls(); len(calls) != 2 || calls[1] {
		t.Errorf("movement must be resumed after cancelling, calls = %v", calls)
	}

	if !notifier.has("cancelled") {
		t.Errorf("notifications = %v", notifier.titles)
	}
}

func TestWizardTimesOut(t *testing.T) {
	m, host, notifier := newTestManager(t)

	m.captureConf = func(invert bool) captureConfig {
		return captureConfig{StableFor: 50 * time.Millisecond, Tolerance: 8, StepTimeout: 150 * time.Millisecond}
	}

	if err := m.StartWizard(); err != nil {
		t.Fatal(err)
	}

	waitUntil(t, "the wizard to time out", func() bool { return !m.IsWizardRunning() })

	if !notifier.has("Calibration failed") || m.current() != nil {
		t.Errorf("notifications = %v", notifier.titles)
	}

	if calls := host.suspendCalls(); len(calls) != 2 || calls[1] {
		t.Errorf("suspend calls = %v", calls)
	}
}

func TestWizardKeepsTheOldCalibrationWhenTheResultIsInvalid(t *testing.T) {
	m, host, notifier := newTestManager(t)

	old := &Calibration{SliderCount: 1, Sliders: map[int]SliderCalibration{0: {12, 508, 1010}}}
	if err := saveCalibrationFile(m.path, old); err != nil {
		t.Fatal(err)
	}

	m.reload()

	if err := m.StartWizard(); err != nil {
		t.Fatal(err)
	}

	// 900, 100, 500 isn't monotonic
	host.feed([]int{900}, 300*time.Millisecond)
	host.feed([]int{100}, 300*time.Millisecond)
	host.feed([]int{500}, 300*time.Millisecond)

	waitUntil(t, "the wizard to finish", func() bool { return !m.IsWizardRunning() })

	if got := m.current(); got == nil || got.Sliders[0] != old.Sliders[0] {
		t.Errorf("active calibration changed to %+v", got)
	}

	if !notifier.has("Calibration failed") {
		t.Errorf("notifications = %v", notifier.titles)
	}
}

func TestWizardNeedsAConnectedController(t *testing.T) {
	m, host, notifier := newTestManager(t)
	host.state = StateDisconnected

	if err := m.StartWizard(); err == nil || m.IsWizardRunning() {
		t.Error("the wizard must not start without a controller")
	}

	if len(host.suspendCalls()) != 0 || !notifier.has("Can't calibrate") {
		t.Errorf("suspend calls = %v, notifications = %v", host.suspendCalls(), notifier.titles)
	}
}

func TestResetMovesTheFileAway(t *testing.T) {
	m, host, _ := newTestManager(t)

	cal := &Calibration{SliderCount: 1, Sliders: map[int]SliderCalibration{0: {12, 508, 1010}}}
	if err := saveCalibrationFile(m.path, cal); err != nil {
		t.Fatal(err)
	}

	m.reload()

	if m.current() == nil {
		t.Fatal("calibration should be active")
	}

	resyncs := host.resyncCount()

	if err := m.Reset(); err != nil {
		t.Fatal(err)
	}

	if m.current() != nil || host.resyncCount() == resyncs {
		t.Error("reset should clear the calibration and resync")
	}

	if _, err := os.Stat(m.path + ".bak"); err != nil {
		t.Errorf("expected a backup: %v", err)
	}

	// resetting without a file is harmless
	if err := m.Reset(); err != nil {
		t.Errorf("second reset: %v", err)
	}
}

func TestMissingOrBrokenFileNeverBlocksStartup(t *testing.T) {
	m, _, notifier := newTestManager(t)

	m.start()

	if m.current() != nil || len(notifier.titles) != 0 {
		t.Errorf("a missing file must silently mean uncalibrated, notifications = %v", notifier.titles)
	}

	// a broken file at startup: uncalibrated, with a notification
	m2, _, notifier2 := newTestManager(t)
	ioutil.WriteFile(m2.path, []byte("sliders: [unclosed\n  - : :"), 0644)

	m2.start()

	if m2.current() != nil || !notifier2.has("Invalid slider calibration") {
		t.Errorf("current = %+v, notifications = %v", m2.current(), notifier2.titles)
	}
}

func TestHandEditedFileIsPickedUpAndABrokenEditKeepsTheLastGoodOne(t *testing.T) {
	m, host, _ := newTestManager(t)
	m.start()

	good := "sliders:\n  0: {raw_0: 12, raw_50: 508, raw_100: 1010}\n"
	if err := ioutil.WriteFile(m.path, []byte(good), 0644); err != nil {
		t.Fatal(err)
	}

	waitUntil(t, "the edit to be picked up", func() bool { return m.current().Calibrated(0) })

	if host.resyncCount() == 0 {
		t.Error("expected a resync request")
	}

	ioutil.WriteFile(m.path, []byte("sliders: [unclosed"), 0644)
	time.Sleep(400 * time.Millisecond)

	if !m.current().Calibrated(0) {
		t.Error("a broken edit must keep the last valid calibration")
	}

	os.Remove(m.path)
	waitUntil(t, "removal to clear the calibration", func() bool { return m.current() == nil })
}
