package gui

import (
	"io/ioutil"
	"sync"
	"time"
)

// FakeBackend is an in-memory Backend for tests and the demo program (pkg/deej/gui/demo). It has no
// audio, no serial port and no registry: everything is plain state that the owner can change
type FakeBackend struct {
	lock sync.Mutex

	info          Info
	targets       Targets
	ports         []Port
	portsErr      error
	conn          ConnectionInfo
	autostart     bool
	autostartErr  error
	cal           CalibrationInfo
	controller    ControllerInfo
	sliderBuffer  int
	handlers      map[int]func(Event)
	sliderSubs    map[int]chan SliderSample
	nextID        int
	selfWrites    [][32]byte
	refreshes     int
	wizardCancel  chan struct{}
	wizardStepGap time.Duration

	// the simulated controller (see SimulateController), nil if the test sets ControllerInfo by hand
	sim *controllerSim
}

// controllerSim makes the fake behave like a controller with settings support: whenever the connection comes
// up or config.yaml is reloaded, it "applies" controller.pins after a short delay
type controllerSim struct {
	legacy       bool
	firmware     string
	allowed      []int
	max          int
	applyDelay   time.Duration
	appliedCount int
}

// NewFakeBackend creates a fake that reports the given config file path
func NewFakeBackend(configPath string) *FakeBackend {
	return &FakeBackend{
		info: Info{
			Platform:      PlatformWindows,
			Version:       "fake",
			ConfigPath:    configPath,
			DefaultUSBIDs: []string{"303A:*", "10C4:EA60"},
		},
		targets: Targets{
			Special:   []string{"master", "mic", "system", "deej.current", "deej.unmapped"},
			Processes: []string{"chrome.exe", "spotify.exe", "discord.exe"},
			Devices:   []string{},
		},
		ports: []Port{},
		conn:  ConnectionInfo{State: StateDisconnected, ConfiguredPort: "auto"},
		cal: CalibrationInfo{
			Available:  true,
			Calibrated: []int{},
		},
		controller:    ControllerInfo{State: ControllerUnknown, AllowedPins: []int{}, AppliedPins: []int{}},
		sliderBuffer:  256,
		handlers:      map[int]func(Event){},
		sliderSubs:    map[int]chan SliderSample{},
		wizardStepGap: 2 * time.Second,
	}
}

// ---- state setters for tests and the demo ----

// SetInfo replaces the reported Info
func (f *FakeBackend) SetInfo(info Info) {
	f.lock.Lock()
	defer f.lock.Unlock()

	f.info = info
}

// SetTargets replaces the mappable targets
func (f *FakeBackend) SetTargets(t Targets) {
	f.lock.Lock()
	defer f.lock.Unlock()

	f.targets = t
}

// SetPorts replaces the serial port list (and the error returned with it)
func (f *FakeBackend) SetPorts(ports []Port, err error) {
	f.lock.Lock()
	defer f.lock.Unlock()

	f.ports = ports
	f.portsErr = err
}

// SetConnection changes the connection state and notifies listeners
func (f *FakeBackend) SetConnection(c ConnectionInfo) {
	f.lock.Lock()
	f.conn = c
	f.lock.Unlock()

	f.emit(Event{Name: EventConnection, Data: c})
	f.simulateApply()
}

// SetAutostartError makes the autostart calls fail with err
func (f *FakeBackend) SetAutostartError(err error) {
	f.lock.Lock()
	defer f.lock.Unlock()

	f.autostartErr = err
}

// SetCalibration changes the calibration state and notifies listeners
func (f *FakeBackend) SetCalibration(c CalibrationInfo) {
	f.lock.Lock()
	f.cal = c
	f.lock.Unlock()

	f.emit(Event{Name: EventCalibration, Data: c})
}

// SetController changes what the fake reports about the controller's settings and notifies listeners
func (f *FakeBackend) SetController(c ControllerInfo) {
	f.lock.Lock()
	f.controller = c
	f.lock.Unlock()

	f.emit(Event{Name: EventController, Data: c})
}

// SimulateController turns the fake into a controller with settings support (or, with legacy, one without).
// The state follows the connection and the controller.pins of the config file, like the real thing
func (f *FakeBackend) SimulateController(legacy bool, firmware string, allowed []int, max int) {
	f.lock.Lock()
	f.sim = &controllerSim{legacy: legacy, firmware: firmware, allowed: allowed, max: max, applyDelay: 600 * time.Millisecond}
	f.lock.Unlock()

	f.simulateApply()
}

// SimulatedSliderCount is the number of sliders the simulated controller reports (0: not simulated or unknown)
func (f *FakeBackend) SimulatedSliderCount() int {
	f.lock.Lock()
	defer f.lock.Unlock()

	if f.sim == nil {
		return 0
	}

	return f.sim.appliedCount
}

// simulateApply runs the controller conversation of the simulation: the controller says what it can do, then
// takes the pins from the config file
func (f *FakeBackend) simulateApply() {
	f.lock.Lock()
	sim := f.sim
	connected := f.conn.State == StateConnected
	path := f.info.ConfigPath
	f.lock.Unlock()

	if sim == nil {
		return
	}

	if !connected {
		f.setController(ControllerInfo{State: ControllerUnknown, Supported: !sim.legacy, Firmware: sim.firmwareIf(), Protocol: sim.protocolIf(),
			AllowedPins: sim.allowedIf(), MaxSliders: sim.maxIf(), AppliedPins: []int{}})
		return
	}

	if sim.legacy {
		f.setController(ControllerInfo{State: ControllerLegacy, AllowedPins: []int{}, AppliedPins: []int{}})
		return
	}

	var pins []int

	if data, err := ioutil.ReadFile(path); err == nil {
		if doc, err := parseConfigDoc(data); err == nil {
			pins = doc.settings().Controller.Pins
		}
	}

	base := ControllerInfo{Supported: true, Firmware: sim.firmware, Protocol: 1, AllowedPins: sim.allowed, MaxSliders: sim.max}

	applying := base
	applying.State = ControllerApplying
	applying.AppliedPins = []int{}
	f.setController(applying)

	time.AfterFunc(sim.applyDelay, func() {
		done := base

		if len(validatePins(pins, ControllerInfo{Supported: true, AllowedPins: sim.allowed, MaxSliders: sim.max})) > 0 {
			done.State = ControllerError
			done.Error = "pins_invalid"
			done.AppliedPins = []int{}
		} else {
			done.State = ControllerReady
			done.AppliedPins = append([]int{}, pins...)
		}

		f.lock.Lock()
		sim.appliedCount = len(done.AppliedPins)
		f.lock.Unlock()

		f.setController(done)
	})
}

func (s *controllerSim) firmwareIf() string {
	if s.legacy {
		return ""
	}

	return s.firmware
}

func (s *controllerSim) protocolIf() int {
	if s.legacy {
		return 0
	}

	return 1
}

func (s *controllerSim) allowedIf() []int {
	if s.legacy {
		return []int{}
	}

	return s.allowed
}

func (s *controllerSim) maxIf() int {
	if s.legacy {
		return 0
	}

	return s.max
}

func (f *FakeBackend) setController(c ControllerInfo) {
	if c.AllowedPins == nil {
		c.AllowedPins = []int{}
	}

	if c.AppliedPins == nil {
		c.AppliedPins = []int{}
	}

	f.SetController(c)
}

// SetWizardStepGap sets how long the simulated wizard waits per step
func (f *FakeBackend) SetWizardStepGap(d time.Duration) {
	f.lock.Lock()
	defer f.lock.Unlock()

	f.wizardStepGap = d
}

// EmitConfigReloaded simulates deej having reloaded config.yaml
func (f *FakeBackend) EmitConfigReloaded() {
	f.emit(Event{Name: EventConfig})
	f.simulateApply()
}

// PublishSliders delivers a sample to all slider subscribers without ever blocking: a subscriber with a
// full buffer misses it, just like the real thing
func (f *FakeBackend) PublishSliders(s SliderSample) {
	f.lock.Lock()
	defer f.lock.Unlock()

	for _, ch := range f.sliderSubs {
		select {
		case ch <- s:
		default:
		}
	}
}

// SliderSubscribers is the number of active slider subscriptions
func (f *FakeBackend) SliderSubscribers() int {
	f.lock.Lock()
	defer f.lock.Unlock()

	return len(f.sliderSubs)
}

// EventSubscribers is the number of registered event handlers
func (f *FakeBackend) EventSubscribers() int {
	f.lock.Lock()
	defer f.lock.Unlock()

	return len(f.handlers)
}

// SelfWrites returns the hashes announced through NoteSelfWrite
func (f *FakeBackend) SelfWrites() [][32]byte {
	f.lock.Lock()
	defer f.lock.Unlock()

	return append([][32]byte{}, f.selfWrites...)
}

// Refreshes counts RefreshTargets calls
func (f *FakeBackend) Refreshes() int {
	f.lock.Lock()
	defer f.lock.Unlock()

	return f.refreshes
}

func (f *FakeBackend) emit(e Event) {
	f.lock.Lock()
	handlers := make([]func(Event), 0, len(f.handlers))
	for _, h := range f.handlers {
		handlers = append(handlers, h)
	}
	f.lock.Unlock()

	for _, h := range handlers {
		h(e)
	}
}

// ---- Backend ----

// Info implements ConfigHost
func (f *FakeBackend) Info() Info {
	f.lock.Lock()
	defer f.lock.Unlock()

	return f.info
}

// NoteSelfWrite implements ConfigHost
func (f *FakeBackend) NoteSelfWrite(sum [32]byte) {
	f.lock.Lock()
	defer f.lock.Unlock()

	f.selfWrites = append(f.selfWrites, sum)
}

// Targets implements TargetSource
func (f *FakeBackend) Targets() Targets {
	f.lock.Lock()
	defer f.lock.Unlock()

	return f.targets
}

// RefreshTargets implements TargetSource
func (f *FakeBackend) RefreshTargets() {
	f.lock.Lock()
	defer f.lock.Unlock()

	f.refreshes++
}

// Ports implements PortSource
func (f *FakeBackend) Ports() ([]Port, error) {
	f.lock.Lock()
	defer f.lock.Unlock()

	return append([]Port{}, f.ports...), f.portsErr
}

// Connection implements ConnectionSource
func (f *FakeBackend) Connection() ConnectionInfo {
	f.lock.Lock()
	defer f.lock.Unlock()

	return f.conn
}

// SubscribeSliders implements SliderSource
func (f *FakeBackend) SubscribeSliders() (<-chan SliderSample, func()) {
	f.lock.Lock()
	defer f.lock.Unlock()

	id := f.nextID
	f.nextID++

	ch := make(chan SliderSample, f.sliderBuffer)
	f.sliderSubs[id] = ch

	return ch, func() {
		f.lock.Lock()
		defer f.lock.Unlock()

		delete(f.sliderSubs, id)
	}
}

// Controller implements ControllerSource
func (f *FakeBackend) Controller() ControllerInfo {
	f.lock.Lock()
	defer f.lock.Unlock()

	return f.controller
}

// Autostart implements AutostartControl
func (f *FakeBackend) Autostart() (bool, error) {
	f.lock.Lock()
	defer f.lock.Unlock()

	return f.autostart, f.autostartErr
}

// SetAutostart implements AutostartControl
func (f *FakeBackend) SetAutostart(enabled bool) error {
	f.lock.Lock()
	defer f.lock.Unlock()

	if f.autostartErr != nil {
		return f.autostartErr
	}

	f.autostart = enabled

	return nil
}

// Calibration implements CalibrationControl
func (f *FakeBackend) Calibration() CalibrationInfo {
	f.lock.Lock()
	defer f.lock.Unlock()

	return f.cal
}

// StartCalibration implements CalibrationControl. The fake walks through the three steps on a timer and
// calibrates sliders 0..3 at the end
func (f *FakeBackend) StartCalibration() error {
	f.lock.Lock()

	if f.cal.Running {
		f.lock.Unlock()
		return ErrBusy
	}

	if f.conn.State != StateConnected {
		f.lock.Unlock()
		return ErrNotConnected
	}

	cancel := make(chan struct{})
	f.wizardCancel = cancel
	gap := f.wizardStepGap
	f.lock.Unlock()

	f.setWizard(WizardStarting, 0, nil)

	go func() {
		steps := []string{WizardMove100, WizardMove50, WizardMove0}

		for i, status := range steps {
			select {
			case <-cancel:
				f.finishWizard(&CalibrationResult{Code: ResultCancelled}, nil)
				return
			case <-time.After(gap):
			}

			f.setWizard(status, i+1, nil)
		}

		select {
		case <-cancel:
			f.finishWizard(&CalibrationResult{Code: ResultCancelled}, nil)
		case <-time.After(gap):
			f.finishWizard(&CalibrationResult{Code: ResultSaved, Detail: "4"}, []int{0, 1, 2, 3})
		}
	}()

	return nil
}

func (f *FakeBackend) setWizard(status string, step int, result *CalibrationResult) {
	f.lock.Lock()
	f.cal.Running = true
	f.cal.Status = status
	f.cal.Step = step
	f.cal.Steps = 3
	f.cal.LastResult = result
	info := f.cal
	f.lock.Unlock()

	f.emit(Event{Name: EventCalibration, Data: info})
}

func (f *FakeBackend) finishWizard(result *CalibrationResult, calibrated []int) {
	f.lock.Lock()
	f.cal.Running = false
	f.cal.Status = ""
	f.cal.Step = 0
	f.cal.Steps = 0
	f.cal.LastResult = result

	if calibrated != nil {
		f.cal.Calibrated = calibrated
	}

	f.wizardCancel = nil
	info := f.cal
	f.lock.Unlock()

	f.emit(Event{Name: EventCalibration, Data: info})
}

// CancelCalibration implements CalibrationControl
func (f *FakeBackend) CancelCalibration() {
	f.lock.Lock()
	cancel := f.wizardCancel
	f.wizardCancel = nil
	f.lock.Unlock()

	if cancel != nil {
		close(cancel)
	}
}

// ResetCalibration implements CalibrationControl
func (f *FakeBackend) ResetCalibration() error {
	f.lock.Lock()

	if f.cal.Running {
		f.lock.Unlock()
		return ErrBusy
	}

	f.cal.Calibrated = []int{}
	f.cal.LastResult = nil
	info := f.cal
	f.lock.Unlock()

	f.emit(Event{Name: EventCalibration, Data: info})

	return nil
}

// Subscribe implements EventSource
func (f *FakeBackend) Subscribe(handler func(Event)) func() {
	f.lock.Lock()
	defer f.lock.Unlock()

	id := f.nextID
	f.nextID++
	f.handlers[id] = handler

	return func() {
		f.lock.Lock()
		defer f.lock.Unlock()

		delete(f.handlers, id)
	}
}
