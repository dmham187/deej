package deej

import (
	"errors"
	"math"
	"runtime"
	"sort"
	"sync"

	"github.com/omriharel/deej/pkg/deej/gui"
	"github.com/omriharel/deej/pkg/deej/util"
)

// guiBackend lets the settings page (package gui, ADR-0009) see and drive deej. It is the only place that
// knows both sides. All callbacks into deej are registered once, when deej is created: the config reload
// consumer list isn't synchronised, and none of the callback lists can be unregistered. What happens
// afterwards depends on who listens, so a closed settings page costs nothing

type guiBackend struct {
	d *Deej

	lock     sync.Mutex
	nextID   int
	handlers map[int]func(gui.Event)

	// wizard state as reported by the calibration manager
	wizardRunning bool
	wizardStatus  string
	lastResult    *gui.CalibrationResult
}

func newGUIBackend(d *Deej) *guiBackend {
	b := &guiBackend{d: d, handlers: map[int]func(gui.Event){}}

	// config reloads. The channel is unbuffered and written to blocking, so it must always be read
	reloaded := d.config.SubscribeToChanges()

	go func() {
		for range reloaded {
			b.emit(gui.Event{Name: gui.EventConfig})
		}
	}()

	d.serial.OnConnectionStateChange(func(ConnectionState, error) {
		b.emit(gui.Event{Name: gui.EventConnection, Data: b.Connection()})
	})

	d.serial.OnControllerChange(func(ControllerInfo) {
		b.emit(gui.Event{Name: gui.EventController, Data: b.Controller()})
	})

	d.calibration.OnWizardStatus(func(running bool, status string) {
		b.lock.Lock()
		b.wizardRunning = running
		b.wizardStatus = status

		if running && status == "starting" {
			b.lastResult = nil
		}
		b.lock.Unlock()

		b.emit(gui.Event{Name: gui.EventCalibration, Data: b.Calibration()})
	})

	d.calibration.OnWizardResult(func(code string, detail string) {
		b.lock.Lock()
		b.lastResult = &gui.CalibrationResult{Code: code, Detail: detail}
		b.lock.Unlock()
	})

	d.calibration.OnChange(func() {
		b.emit(gui.Event{Name: gui.EventCalibration, Data: b.Calibration()})
	})

	return b
}

func (b *guiBackend) emit(event gui.Event) {
	b.lock.Lock()
	handlers := make([]func(gui.Event), 0, len(b.handlers))
	for _, handler := range b.handlers {
		handlers = append(handlers, handler)
	}
	b.lock.Unlock()

	for _, handler := range handlers {
		handler(event)
	}
}

// Subscribe implements gui.EventSource
func (b *guiBackend) Subscribe(handler func(gui.Event)) func() {
	b.lock.Lock()
	defer b.lock.Unlock()

	id := b.nextID
	b.nextID++
	b.handlers[id] = handler

	return func() {
		b.lock.Lock()
		defer b.lock.Unlock()

		delete(b.handlers, id)
	}
}

// Info implements gui.ConfigHost
func (b *guiBackend) Info() gui.Info {
	platform := gui.PlatformWindows
	if util.Linux() {
		platform = gui.PlatformLinux
	}

	return gui.Info{
		Platform:      platform,
		Version:       b.d.version,
		ConfigPath:    userConfigFilepath,
		DefaultUSBIDs: append([]string{}, defaultUSBIDs...),
	}
}

// NoteSelfWrite implements gui.ConfigHost
func (b *guiBackend) NoteSelfWrite(sum [32]byte) {
	b.d.config.NoteSelfWrite(sum)
}

// Targets implements gui.TargetSource
func (b *guiBackend) Targets() gui.Targets {
	targets := gui.Targets{
		Special:   []string{masterSessionName, inputSessionName},
		Processes: []string{},
		Devices:   []string{},
	}

	// "system" and the active window are Windows-only
	if runtime.GOOS == "windows" {
		targets.Special = append(targets.Special, systemSessionName, specialTargetTransformPrefix+specialTargetCurrentWindow)
	}

	targets.Special = append(targets.Special, specialTargetTransformPrefix+specialTargetAllUnmapped)

	for _, key := range b.d.sessions.keys() {
		switch {
		case key == masterSessionName || key == inputSessionName || key == systemSessionName:
			continue

		case deviceSessionKeyPattern.MatchString(key):
			targets.Devices = append(targets.Devices, key)

		default:
			targets.Processes = append(targets.Processes, key)
		}
	}

	return targets
}

// RefreshTargets implements gui.TargetSource. The session map throttles this itself
func (b *guiBackend) RefreshTargets() {
	b.d.sessions.refreshSessions(false)
}

// Ports implements gui.PortSource. This only lists the ports, it never opens one
func (b *guiBackend) Ports() ([]gui.Port, error) {
	ports, err := b.d.serial.listPorts()
	if err != nil {
		return nil, err
	}

	out := make([]gui.Port, 0, len(ports))
	for _, p := range ports {
		out = append(out, gui.Port{Name: p.Name, USB: p.IsUSB, VID: p.VID, PID: p.PID})
	}

	sort.SliceStable(out, func(i, j int) bool { return out[i].Name < out[j].Name })

	return out, nil
}

// Connection implements gui.ConnectionSource
func (b *guiBackend) Connection() gui.ConnectionInfo {
	state, lastErr, port, configured := b.d.serial.ConnectionDetails()

	info := gui.ConnectionInfo{State: state.String(), Port: port, ConfiguredPort: configured}
	if lastErr != nil {
		info.Error = lastErr.Error()
	}

	return info
}

// Controller implements gui.ControllerSource
func (b *guiBackend) Controller() gui.ControllerInfo {
	info := b.d.serial.ControllerInfo()

	return gui.ControllerInfo{
		State:       info.State,
		Supported:   info.Supported,
		Firmware:    info.Firmware,
		Protocol:    info.Protocol,
		AllowedPins: info.AllowedPins,
		MaxSliders:  info.Max,
		AppliedPins: info.AppliedPins,
		Error:       info.Error,
	}
}

// SubscribeSliders implements gui.SliderSource. It taps the raw value feed that the calibration uses, which
// never blocks the serial reader, and turns every sample into what deej applies
func (b *guiBackend) SubscribeSliders() (<-chan gui.SliderSample, func()) {
	raw, unsubscribeRaw := b.d.serial.SubscribeToRawValues()

	out := make(chan gui.SliderSample, 16)
	done := make(chan struct{})

	go func() {
		for {
			select {
			case sample := <-raw:
				converted := b.d.sliderSample(sample)

				// the page is slow? then it misses a sample
				select {
				case out <- converted:
				default:
				}

			case <-done:
				return
			}
		}
	}()

	var once sync.Once

	return out, func() {
		once.Do(func() {
			close(done)
			unsubscribeRaw()
		})
	}
}

// sliderSample converts raw values the way handleLine does, but without the noise gate
func (d *Deej) sliderSample(sample RawSample) gui.SliderSample {
	calibration := d.calibration.current()
	invert := d.config.InvertSliders

	percent := make([]float64, len(sample.Values))

	for i, raw := range sample.Values {
		percent[i] = math.Round(float64(volumeScalar(calibration, i, raw, invert))*1000) / 1000
	}

	return gui.SliderSample{Raw: sample.Values, Percent: percent}
}

// Autostart implements gui.AutostartControl
func (b *guiBackend) Autostart() (bool, error) {
	return autostartEnabled()
}

// SetAutostart implements gui.AutostartControl
func (b *guiBackend) SetAutostart(enabled bool) error {
	return setAutostart(enabled)
}

// the wizard status texts of the calibration manager, as codes for the page
func wizardStatusCode(status string) (code string, step int) {
	switch status {
	case promptText(100):
		return gui.WizardMove100, 1
	case promptText(50):
		return gui.WizardMove50, 2
	case promptText(0):
		return gui.WizardMove0, 3
	}

	return gui.WizardStarting, 0
}

// Calibration implements gui.CalibrationControl
func (b *guiBackend) Calibration() gui.CalibrationInfo {
	b.lock.Lock()
	running, status, result := b.wizardRunning, b.wizardStatus, b.lastResult
	b.lock.Unlock()

	info := gui.CalibrationInfo{
		Available:  true,
		Running:    running,
		Calibrated: b.d.calibration.calibratedSliders(),
		LastResult: result,
	}

	if running {
		info.Status, info.Step = wizardStatusCode(status)
		info.Steps = len(calibrationSteps)
	}

	return info
}

// StartCalibration implements gui.CalibrationControl
func (b *guiBackend) StartCalibration() error {
	if b.d.calibration.IsWizardRunning() {
		return gui.ErrBusy
	}

	if state, _ := b.d.serial.ConnectionStatus(); state != StateConnected {
		return gui.ErrNotConnected
	}

	if err := b.d.calibration.StartWizard(); err != nil {
		return errors.New(err.Error())
	}

	return nil
}

// CancelCalibration implements gui.CalibrationControl
func (b *guiBackend) CancelCalibration() {
	b.d.calibration.CancelWizard()
}

// ResetCalibration implements gui.CalibrationControl
func (b *guiBackend) ResetCalibration() error {
	if b.d.calibration.IsWizardRunning() {
		return gui.ErrBusy
	}

	return b.d.calibration.Reset()
}
