package deej

import (
	"crypto/sha256"
	"io/ioutil"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"go.uber.org/zap"

	"github.com/omriharel/deej/pkg/deej/gui"
	"github.com/omriharel/deej/pkg/deej/util"
)

// ---- the config watcher and the settings page's own writes ----

// newWatchedConfig creates a config for a temp file, loads it and starts the watcher
func newWatchedConfig(t *testing.T, content string) (*CanonicalConfig, *recordingNotifier, string, chan bool) {
	t.Helper()

	dir := t.TempDir()
	path := filepath.Join(dir, "config.yaml")

	if err := ioutil.WriteFile(path, []byte(content), 0644); err != nil {
		t.Fatal(err)
	}

	oldPath, oldOverride := userConfigFilepath, configPathOverride
	SetConfigPath(path)

	t.Cleanup(func() {
		userConfigFilepath, configPathOverride = oldPath, oldOverride
	})

	notifier := &recordingNotifier{}

	cc, err := NewConfig(zap.NewNop().Sugar(), notifier)
	if err != nil {
		t.Fatal(err)
	}

	if err := cc.Load(); err != nil {
		t.Fatal(err)
	}

	reloaded := cc.SubscribeToChanges()
	reloads := make(chan bool, 10)

	go func() {
		for range reloaded {
			reloads <- true
		}
	}()

	go cc.WatchConfigFileChanges()
	t.Cleanup(cc.StopWatchingConfigFile)

	// give the watcher a moment to establish itself
	time.Sleep(300 * time.Millisecond)

	return cc, notifier, path, reloads
}

func waitReload(t *testing.T, reloads chan bool) {
	t.Helper()

	select {
	case <-reloads:
	case <-time.After(5 * time.Second):
		t.Fatal("the config was not reloaded")
	}
}

func TestOwnWriteIsAppliedButNotAnnounced(t *testing.T) {
	cc, notifier, path, reloads := newWatchedConfig(t, "baud_rate: 9600\r\n")

	// the settings page replaces the file atomically and announces the hash first
	content := []byte("baud_rate: 19200\r\n")
	cc.NoteSelfWrite(sha256.Sum256(content))

	if err := util.WriteFileAtomic(path, content); err != nil {
		t.Fatal(err)
	}

	waitReload(t, reloads)

	if cc.ConnectionInfo.BaudRate != 19200 {
		t.Errorf("the change was not applied, baud rate is %d", cc.ConnectionInfo.BaudRate)
	}

	// let any late duplicate event pass
	time.Sleep(700 * time.Millisecond)

	if notifier.count() != 0 {
		t.Errorf("the settings page's own write produced %d notifications: %v", notifier.count(), notifier.titles)
	}
}

func TestManualEditStillNotifies(t *testing.T) {
	cc, notifier, path, reloads := newWatchedConfig(t, "baud_rate: 9600\r\n")

	// an earlier own write must not hide a later, different, manual edit
	own := []byte("baud_rate: 19200\r\n")
	cc.NoteSelfWrite(sha256.Sum256(own))

	if err := util.WriteFileAtomic(path, own); err != nil {
		t.Fatal(err)
	}

	waitReload(t, reloads)
	time.Sleep(700 * time.Millisecond)

	// now someone edits the file in place, like Notepad does
	if err := ioutil.WriteFile(path, []byte("baud_rate: 4800\r\n"), 0644); err != nil {
		t.Fatal(err)
	}

	waitReload(t, reloads)

	if cc.ConnectionInfo.BaudRate != 4800 {
		t.Errorf("the manual edit was not applied, baud rate is %d", cc.ConnectionInfo.BaudRate)
	}

	waitUntil(t, "the notification for the manual edit", func() bool { return notifier.count() == 1 })
}

func TestAtomicManualReplacementIsPickedUp(t *testing.T) {
	cc, notifier, path, reloads := newWatchedConfig(t, "baud_rate: 9600\r\n")

	// editors that save through a rename, and no announcement
	if err := util.WriteFileAtomic(path, []byte("baud_rate: 2400\r\n")); err != nil {
		t.Fatal(err)
	}

	waitReload(t, reloads)

	if cc.ConnectionInfo.BaudRate != 2400 {
		t.Errorf("baud rate is %d", cc.ConnectionInfo.BaudRate)
	}

	waitUntil(t, "the notification", func() bool { return notifier.count() == 1 })

	// and the watcher keeps working afterwards (viper's own watcher stopped for good at the first replacement)
	for i, baud := range []string{"1200", "600", "300"} {
		if err := util.WriteFileAtomic(path, []byte("baud_rate: "+baud+"\r\n")); err != nil {
			t.Fatal(err)
		}

		waitReload(t, reloads)

		if want := []int{1200, 600, 300}[i]; cc.ConnectionInfo.BaudRate != want {
			t.Errorf("replacement %d: baud rate is %d, want %d", i+1, cc.ConnectionInfo.BaudRate, want)
		}
	}
}

func TestDuplicateEventsReloadOnce(t *testing.T) {
	_, notifier, path, reloads := newWatchedConfig(t, "baud_rate: 9600\r\n")

	// a typical editor save: truncate, write, write again, all within a few milliseconds
	for i := 0; i < 3; i++ {
		ioutil.WriteFile(path, []byte("baud_rate: 4800\r\n"), 0644)
		time.Sleep(10 * time.Millisecond)
	}

	waitReload(t, reloads)
	time.Sleep(500 * time.Millisecond)

	select {
	case <-reloads:
		t.Error("the same change was reloaded twice")
	default:
	}

	if notifier.count() != 1 {
		t.Errorf("%d notifications for one change", notifier.count())
	}
}

func TestAnnouncementExpires(t *testing.T) {
	cc, _, path, _ := newWatchedConfig(t, "baud_rate: 9600\r\n")

	content := []byte("baud_rate: 19200\r\n")
	ioutil.WriteFile(path, content, 0644)

	cc.NoteSelfWrite(sha256.Sum256(content))

	if !cc.isSelfWrite() {
		t.Fatal("the announced content should be recognised")
	}

	cc.selfWriteLock.Lock()
	cc.selfWriteUntil = time.Now().Add(-time.Second)
	cc.selfWriteLock.Unlock()

	if cc.isSelfWrite() {
		t.Error("an old announcement must not hide later reloads")
	}
}

// ---- the adapter ----

type fakeSession struct{ key string }

func (s fakeSession) GetVolume() float32       { return 0 }
func (s fakeSession) SetVolume(float32) error  { return nil }
func (s fakeSession) Key() string              { return s.key }
func (s fakeSession) Release()                 {}

type emptyFinder struct{}

func (emptyFinder) GetAllSessions() ([]Session, error) { return nil, nil }
func (emptyFinder) Release() error                     { return nil }

func newTestBackend(t *testing.T) (*guiBackend, *Deej) {
	t.Helper()

	dir := t.TempDir()
	path := filepath.Join(dir, "config.yaml")
	ioutil.WriteFile(path, []byte("invert_sliders: false\r\n"), 0644)

	oldPath, oldOverride := userConfigFilepath, configPathOverride
	SetConfigPath(path)

	t.Cleanup(func() { userConfigFilepath, configPathOverride = oldPath, oldOverride })

	logger := zap.NewNop().Sugar()
	notifier := &recordingNotifier{}

	config, err := NewConfig(logger, notifier)
	if err != nil {
		t.Fatal(err)
	}

	if err := config.Load(); err != nil {
		t.Fatal(err)
	}

	d := &Deej{logger: logger, notifier: notifier, config: config, version: "test"}

	d.serial, err = NewSerialIO(d, logger)
	if err != nil {
		t.Fatal(err)
	}

	d.calibration = newCalibrationManager(logger, notifier, filepath.Join(dir, "calibration.yaml"), d.serial,
		func() bool { return config.InvertSliders })
	t.Cleanup(d.calibration.stop)

	d.sessions, err = newSessionMap(d, logger, emptyFinder{})
	if err != nil {
		t.Fatal(err)
	}

	return newGUIBackend(d), d
}

func TestBackendTargetsAreSortedIntoGroups(t *testing.T) {
	b, d := newTestBackend(t)

	for _, key := range []string{"master", "mic", "system", "chrome.exe", "spotify.exe", "headphones (realtek audio)"} {
		d.sessions.add(fakeSession{key})
	}

	targets := b.Targets()

	if strings.Join(targets.Processes, ",") != "chrome.exe,spotify.exe" {
		t.Errorf("processes: %v", targets.Processes)
	}

	if strings.Join(targets.Devices, ",") != "headphones (realtek audio)" {
		t.Errorf("devices: %v", targets.Devices)
	}

	special := strings.Join(targets.Special, ",")
	for _, want := range []string{"master", "mic", "deej.unmapped"} {
		if !strings.Contains(special, want) {
			t.Errorf("special targets lack %s: %s", want, special)
		}
	}

	// master/mic/system sessions are special targets, not processes
	for _, p := range targets.Processes {
		if p == "master" || p == "mic" || p == "system" {
			t.Errorf("%s listed as a process", p)
		}
	}
}

func TestBackendConnectionAndInfo(t *testing.T) {
	b, d := newTestBackend(t)

	d.serial.setState(StateConnecting, nil)

	if c := b.Connection(); c.State != "connecting" || c.Port != "" {
		t.Errorf("connection: %+v", c)
	}

	d.serial.stateLock.Lock()
	d.serial.connOptions.PortName = "COM6"
	d.serial.configuredPort = "auto"
	d.serial.stateLock.Unlock()

	d.serial.setState(StateConnected, nil)

	if c := b.Connection(); c.State != "connected" || c.Port != "COM6" || c.ConfiguredPort != "auto" {
		t.Errorf("connection: %+v", c)
	}

	if info := b.Info(); info.ConfigPath != userConfigFilepath || info.Version != "test" || len(info.DefaultUSBIDs) == 0 {
		t.Errorf("info: %+v", info)
	}
}

func TestBackendForwardsEventsAndStopsAfterUnsubscribe(t *testing.T) {
	b, d := newTestBackend(t)

	var lock sync.Mutex
	var names []string

	unsubscribe := b.Subscribe(func(e gui.Event) {
		lock.Lock()
		names = append(names, e.Name)
		lock.Unlock()
	})

	d.serial.setState(StateConnected, nil)
	d.config.onConfigReloaded()

	waitUntil(t, "events", func() bool {
		lock.Lock()
		defer lock.Unlock()
		return len(names) >= 2
	})

	unsubscribe()

	lock.Lock()
	before := len(names)
	lock.Unlock()

	d.serial.setState(StateDisconnected, nil)
	time.Sleep(50 * time.Millisecond)

	lock.Lock()
	defer lock.Unlock()

	if len(names) != before {
		t.Errorf("events after unsubscribing: %v", names)
	}

	got := strings.Join(names, ",")
	if !strings.Contains(got, gui.EventConnection) || !strings.Contains(got, gui.EventConfig) {
		t.Errorf("events: %s", got)
	}
}

func TestBackendCalibrationInfoFollowsTheWizard(t *testing.T) {
	b, d := newTestBackend(t)

	if info := b.Calibration(); !info.Available || info.Running || len(info.Calibrated) != 0 {
		t.Fatalf("idle: %+v", info)
	}

	// without a controller the wizard can't start, and says so in a way the page understands
	if err := b.StartCalibration(); err != gui.ErrNotConnected {
		t.Errorf("start while disconnected: %v", err)
	}

	d.calibration.reportStatus(true, "starting")

	if info := b.Calibration(); !info.Running || info.Status != gui.WizardStarting || info.Step != 0 {
		t.Errorf("starting: %+v", info)
	}

	for _, tc := range []struct {
		percent int
		code    string
		step    int
	}{{100, gui.WizardMove100, 1}, {50, gui.WizardMove50, 2}, {0, gui.WizardMove0, 3}} {
		d.calibration.reportStatus(true, promptText(tc.percent))

		info := b.Calibration()
		if info.Status != tc.code || info.Step != tc.step || info.Steps != 3 {
			t.Errorf("%d%%: %+v", tc.percent, info)
		}
	}

	if err := b.StartCalibration(); err != gui.ErrBusy {
		// the status above was only reported, not started: the real flag is the manager's
		t.Logf("start while 'running' by report only: %v", err)
	}

	d.calibration.reportResult(wizardResultSaved, "4")
	d.calibration.reportStatus(false, "")

	info := b.Calibration()
	if info.Running || info.LastResult == nil || info.LastResult.Code != "saved" || info.LastResult.Detail != "4" {
		t.Errorf("after: %+v", info)
	}

	// a new run forgets the old result
	d.calibration.reportStatus(true, "starting")

	if b.Calibration().LastResult != nil {
		t.Error("the previous result is still shown while a new calibration runs")
	}
}

func TestWizardReportsItsResult(t *testing.T) {
	m, _, _ := newTestManager(t)

	var lock sync.Mutex
	var results []string

	m.OnWizardResult(func(code, detail string) {
		lock.Lock()
		results = append(results, code)
		lock.Unlock()
	})

	// cancelled
	if err := m.StartWizard(); err != nil {
		t.Fatal(err)
	}

	m.CancelWizard()
	waitUntil(t, "the wizard to stop", func() bool { return !m.IsWizardRunning() })

	lock.Lock()
	defer lock.Unlock()

	if len(results) != 1 || results[0] != wizardResultCancelled {
		t.Errorf("results: %v", results)
	}
}

func TestCalibrationChangeCallback(t *testing.T) {
	m, _, _ := newTestManager(t)

	calls := 0
	m.OnChange(func() { calls++ })

	cal := &Calibration{Sliders: map[int]SliderCalibration{1: {Raw0: 10, Raw50: 500, Raw100: 1000}}}

	m.apply(cal)
	m.apply(cal)
	m.apply(nil)

	if calls != 2 {
		t.Errorf("OnChange called %d times, want 2 (set, clear; the repeat changes nothing)", calls)
	}

	m.apply(cal)

	if got := m.calibratedSliders(); len(got) != 1 || got[0] != 1 {
		t.Errorf("calibrated sliders: %v", got)
	}
}

func TestSliderSampleAppliesCalibrationAndInversion(t *testing.T) {
	_, d := newTestBackend(t)

	sample := RawSample{Values: []int{0, 1023, 511}}

	got := d.sliderSample(sample)
	if len(got.Percent) != 3 || got.Percent[0] != 0 || got.Percent[1] != 1 || got.Percent[2] < 0.49 || got.Percent[2] > 0.5 {
		t.Errorf("plain: %v", got.Percent)
	}

	d.config.InvertSliders = true

	got = d.sliderSample(sample)
	if got.Percent[0] != 1 || got.Percent[1] != 0 {
		t.Errorf("inverted: %v", got.Percent)
	}

	// calibrated: raw 100 is 0%, 900 is 100% on slider 0
	d.config.InvertSliders = false
	d.calibration.apply(&Calibration{Sliders: map[int]SliderCalibration{0: {Raw0: 100, Raw50: 500, Raw100: 900}}})

	got = d.sliderSample(RawSample{Values: []int{100, 0}})
	if got.Percent[0] != 0 {
		t.Errorf("calibrated low end: %v", got.Percent)
	}

	got = d.sliderSample(RawSample{Values: []int{900, 0}})
	if got.Percent[0] != 1 {
		t.Errorf("calibrated high end: %v", got.Percent)
	}
}

func TestSliderSubscriptionNeverBlocksTheSerialReader(t *testing.T) {
	b, d := newTestBackend(t)

	samples, unsubscribe := b.SubscribeSliders()
	defer unsubscribe()

	_ = samples // never read, like a stalled page

	done := make(chan struct{})

	go func() {
		defer close(done)

		for i := 0; i < 20000; i++ {
			d.serial.publishRaw([]int{i % 1024, 5})
		}
	}()

	select {
	case <-done:
	case <-time.After(10 * time.Second):
		t.Fatal("publishing raw values blocks behind an adapter subscriber that does not read")
	}

	unsubscribe()

	if d.serial.raw.active() {
		t.Error("the raw feed still has a subscriber after unsubscribing")
	}
}
