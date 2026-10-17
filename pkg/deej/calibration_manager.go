package deej

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"sync"

	"go.uber.org/zap"
)

// calibrationHost is what the manager needs from the serial layer. SerialIO implements it, tests use a fake
type calibrationHost interface {
	SubscribeToRawValues() (<-chan RawSample, func())
	SetMoveEventsSuspended(suspended bool)
	RequestResync()
	ConnectionStatus() (ConnectionState, error)
}

// calibrationManager owns the active calibration: it loads, watches and saves calibration.yaml, hands the
// current calibration to the serial layer and runs the guided capture wizard (ADR-0007).
// The tray and, later, the GUI are just front-ends to its methods. A nil *calibrationManager is valid and
// means "no calibration"
type calibrationManager struct {
	logger   *zap.SugaredLogger
	notifier Notifier
	path     string
	host     calibrationHost

	// reports whether invert_sliders is active right now
	invert func() bool

	// replaceable for tests
	clock       calibrationClock
	captureConf func(invert bool) captureConfig

	lock   sync.RWMutex
	active *Calibration

	stopChannel chan struct{}
	stopOnce    sync.Once

	wizardLock     sync.Mutex
	wizardRunning  bool
	wizardCancel   context.CancelFunc
	wizardDone     chan struct{}
	statusConsumer []func(running bool, status string)
	resultConsumer []func(code string, detail string)

	changeLock      sync.Mutex
	changeConsumers []func()
}

func newCalibrationManager(logger *zap.SugaredLogger, notifier Notifier, path string,
	host calibrationHost, invert func() bool) *calibrationManager {

	return &calibrationManager{
		logger:      logger.Named("calibration"),
		notifier:    notifier,
		path:        path,
		host:        host,
		invert:      invert,
		clock:       systemClock{},
		captureConf: defaultCaptureConfig,
		stopChannel: make(chan struct{}),
	}
}

// current returns the active calibration, or nil if there is none. The result is never modified
func (m *calibrationManager) current() *Calibration {
	if m == nil {
		return nil
	}

	m.lock.RLock()
	defer m.lock.RUnlock()

	return m.active
}

// start loads the calibration file and watches it for changes. It never fails: a missing or
// broken file just means "uncalibrated"
func (m *calibrationManager) start() {
	m.reload()

	if err := watchCalibrationFile(m.path, m.stopChannel, func() { m.reload() }); err != nil {
		m.logger.Warnw("Can't watch the calibration file for changes", "error", err)
	}
}

// stop ends file watching and cancels a running wizard
func (m *calibrationManager) stop() {
	m.stopOnce.Do(func() { close(m.stopChannel) })

	m.CancelWizard()

	m.wizardLock.Lock()
	done := m.wizardDone
	m.wizardLock.Unlock()

	if done != nil {
		<-done
	}
}

// reload reads the calibration file and makes it the active calibration. At startup a bad file means
// uncalibrated. On later reloads a bad file keeps the last good calibration
func (m *calibrationManager) reload() {
	cal, skipped, err := loadCalibrationFile(m.path)

	if err != nil {
		m.logger.Warnw("Failed to load the calibration file, ignoring it", "path", m.path, "error", err)
		m.notifier.Notify("Invalid slider calibration", fmt.Sprintf("%s could not be read, see deej's logs. Sliders use the last valid calibration, or none.", calibrationFilepath))

		return
	}

	if len(skipped) > 0 {
		m.logger.Warnw("Ignored invalid slider calibrations", "path", m.path, "problems", skipped)
		m.notifier.Notify("Invalid slider calibration", fmt.Sprintf("Some entries in %s are invalid and were ignored, see deej's logs.", calibrationFilepath))
	}

	// an empty file is the same as no file
	if cal != nil && len(cal.Sliders) == 0 {
		cal = nil
	}

	m.apply(cal)
}

// apply makes cal the active calibration and has all slider volumes re-sent if anything changed
func (m *calibrationManager) apply(cal *Calibration) {
	m.lock.Lock()
	changed := !reflect.DeepEqual(m.active, cal)
	m.active = cal
	m.lock.Unlock()

	if !changed {
		return
	}

	if cal == nil {
		m.logger.Info("Slider calibration cleared, sliders use the default mapping")
	} else {
		m.logger.Infow("Loaded slider calibration", "calibratedSliders", cal.Len())
	}

	if m.host != nil {
		m.host.RequestResync()
	}

	m.changeLock.Lock()
	consumers := append([]func(){}, m.changeConsumers...)
	m.changeLock.Unlock()

	for _, consumer := range consumers {
		consumer()
	}
}

// OnChange registers a callback that is invoked whenever the active calibration changes (saved by the
// wizard, reset, or the file was edited). Callbacks must not block
func (m *calibrationManager) OnChange(callback func()) {
	m.changeLock.Lock()
	m.changeConsumers = append(m.changeConsumers, callback)
	m.changeLock.Unlock()
}

// calibratedSliders returns the indexes of the calibrated sliders in ascending order
func (m *calibrationManager) calibratedSliders() []int {
	cal := m.current()
	if cal == nil {
		return []int{}
	}

	return cal.sortedIndices()
}

// Reset removes the calibration: the file is kept as calibration.yaml.bak and all sliders use the default
// mapping again
func (m *calibrationManager) Reset() error {
	if m.IsWizardRunning() {
		return errors.New("a calibration is in progress, cancel it first")
	}

	if err := backupCalibrationFile(m.path); err != nil && err != errNoCalibrationFile {
		m.logger.Warnw("Failed to move the calibration file away", "error", err)
		m.notifier.Notify("Can't reset slider calibration", "The calibration file couldn't be moved, see deej's logs.")

		return err
	}

	m.apply(nil)
	m.notifier.Notify("Slider calibration reset", "All sliders use the default mapping again.")

	return nil
}

// OnWizardStatus registers a callback for the wizard's state: running or not, plus a short status line.
// Callbacks are invoked from the wizard's goroutine and must not block
func (m *calibrationManager) OnWizardStatus(callback func(running bool, status string)) {
	m.wizardLock.Lock()
	m.statusConsumer = append(m.statusConsumer, callback)
	m.wizardLock.Unlock()
}

func (m *calibrationManager) reportStatus(running bool, status string) {
	m.wizardLock.Lock()
	consumers := append([]func(bool, string){}, m.statusConsumer...)
	m.wizardLock.Unlock()

	for _, consumer := range consumers {
		consumer(running, status)
	}
}

// the outcomes of a wizard run, as passed to OnWizardResult callbacks
const (
	wizardResultSaved     = "saved"
	wizardResultCancelled = "cancelled"
	wizardResultFailed    = "failed"
)

// OnWizardResult registers a callback that is invoked when a wizard run ends: with "saved" (detail: the
// number of calibrated sliders), "cancelled" or "failed" (detail: the reason). It is called before the
// final OnWizardStatus(false, ""). Callbacks must not block
func (m *calibrationManager) OnWizardResult(callback func(code string, detail string)) {
	m.wizardLock.Lock()
	m.resultConsumer = append(m.resultConsumer, callback)
	m.wizardLock.Unlock()
}

func (m *calibrationManager) reportResult(code string, detail string) {
	m.wizardLock.Lock()
	consumers := append([]func(string, string){}, m.resultConsumer...)
	m.wizardLock.Unlock()

	for _, consumer := range consumers {
		consumer(code, detail)
	}
}

// IsWizardRunning tells whether a calibration is in progress
func (m *calibrationManager) IsWizardRunning() bool {
	m.wizardLock.Lock()
	defer m.wizardLock.Unlock()

	return m.wizardRunning
}

// CancelWizard aborts a running calibration. It does nothing if none is running
func (m *calibrationManager) CancelWizard() {
	m.wizardLock.Lock()
	cancel := m.wizardCancel
	m.wizardLock.Unlock()

	if cancel != nil {
		cancel()
	}
}

// StartWizard begins the guided calibration in the background and returns right away. Progress is reported
// through notifications and OnWizardStatus callbacks
func (m *calibrationManager) StartWizard() error {
	if m.host == nil {
		return errors.New("calibration is not available")
	}

	if state, _ := m.host.ConnectionStatus(); state != StateConnected {
		m.notifier.Notify("Can't calibrate sliders", "The controller isn't connected.")
		return errors.New("controller is not connected")
	}

	m.wizardLock.Lock()

	if m.wizardRunning {
		m.wizardLock.Unlock()
		return errors.New("a calibration is already in progress")
	}

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})

	m.wizardRunning = true
	m.wizardCancel = cancel
	m.wizardDone = done
	m.wizardLock.Unlock()

	go func() {
		defer close(done)
		defer cancel()

		m.runWizard(ctx)

		m.wizardLock.Lock()
		m.wizardRunning = false
		m.wizardCancel = nil
		m.wizardLock.Unlock()

		m.reportStatus(false, "")
	}()

	return nil
}

// runWizard is the body of the wizard goroutine: it suspends slider volumes, runs the capture,
// then validates and saves the outcome
func (m *calibrationManager) runWizard(ctx context.Context) {
	m.logger.Info("Slider calibration started")
	m.reportStatus(true, "starting")

	// sliders must not change any volumes while they are being driven to their extremes.
	// resuming also re-syncs the volumes
	m.host.SetMoveEventsSuspended(true)
	defer m.host.SetMoveEventsSuspended(false)

	samples, unsubscribe := m.host.SubscribeToRawValues()
	defer unsubscribe()

	cfg := m.captureConf(m.invert != nil && m.invert())

	cal, err := captureCalibration(ctx, samples, m.clock, cfg, m.onCaptureEvent)

	switch {
	case errors.Is(err, errCalibrationCancelled):
		m.logger.Info("Slider calibration cancelled")
		m.notifier.Notify("Calibration cancelled", "No changes were made.")
		m.reportResult(wizardResultCancelled, "")

	case err != nil:
		m.logger.Warnw("Slider calibration failed", "error", err)
		m.notifier.Notify("Calibration failed", fmt.Sprintf("%v. No changes were made.", err))
		m.reportResult(wizardResultFailed, fmt.Sprintf("%v", err))

	default:
		if err := saveCalibrationFile(m.path, cal); err != nil {
			m.logger.Warnw("Failed to save the slider calibration", "error", err)
			m.notifier.Notify("Calibration failed", "The result couldn't be saved, see deej's logs.")
			m.reportResult(wizardResultFailed, "The result couldn't be saved.")

			return
		}

		m.apply(cal)
		m.logger.Infow("Slider calibration saved", "calibration", cal.Sliders)
		m.notifier.Notify("Calibration saved", fmt.Sprintf("%d sliders calibrated.", cal.Len()))
		m.reportResult(wizardResultSaved, fmt.Sprintf("%d", cal.Len()))
	}
}

func (m *calibrationManager) onCaptureEvent(event calibrationEvent) {
	switch event.Kind {
	case calibrationEventPrompt:
		prompt := promptText(event.Percent)

		m.reportStatus(true, prompt)
		m.notifier.Notify(fmt.Sprintf("Calibration: %d%%", event.Percent), prompt+" and hold still.")

	case calibrationEventCaptured:
		m.logger.Infow("Captured slider positions", "percent", event.Percent, "raw", event.Values)

	case calibrationEventNotMoved:
		m.notifier.Notify(fmt.Sprintf("Slider %s didn't move", humanSliderList(event.Sliders)),
			fmt.Sprintf("Please move every slider to %d%%.", event.Percent))
	}
}

func promptText(percent int) string {
	switch percent {
	case 100:
		return "Move all sliders to 100% (full volume)"
	case 50:
		return "Move all sliders to 50% (the middle)"
	default:
		return "Move all sliders to 0% (silent)"
	}
}
