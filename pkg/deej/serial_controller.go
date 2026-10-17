package deej

import (
	"errors"
	"fmt"
	"io"
	"reflect"
	"sync"
	"sync/atomic"
	"time"

	"go.uber.org/zap"
)

// Controller settings (ADR-0012): after a connection is verified, the client asks the firmware what it can
// do ("?caps") and pushes the slider pins from config.yaml ("!set|pins|...", "!apply"). A firmware that
// doesn't answer is a "legacy" one and is left alone.
//
// Everything here runs outside of the reading path: the session loop only hands the firmware's answers over
// (controllerObserve) and checks a flag (controllerGateClosed). The conversation itself is a goroutine per
// connection, the writes happen in yet another one (serial_writer.go)

// states of the controller's settings, as shown on the settings page
const (

	// ControllerUnknown means nothing is known yet (no connection, or no answer so far)
	ControllerUnknown = "unknown"

	// ControllerLegacy means the firmware doesn't know the settings commands
	ControllerLegacy = "legacy"

	// ControllerApplying means settings were sent and are not confirmed yet
	ControllerApplying = "applying"

	// ControllerReady means the controller runs with the settings from config.yaml
	ControllerReady = "ready"

	// ControllerError means the settings could not be applied; ControllerInfo.Error says why
	ControllerError = "error"
)

// reasons for ControllerError
const (
	controllerErrPinsInvalid  = "pins_invalid"  // controller.pins doesn't fit the controller's capabilities
	controllerErrSetInvalid   = "set_invalid"   // the firmware rejected the values
	controllerErrApplyTimeout = "apply_timeout" // the firmware didn't confirm
	controllerErrCaps         = "caps_malformed"
)

// timing of the conversation, see controllerTimings
const (

	// no "!caps" within this long after "?caps": the firmware has no settings
	defaultControllerCapsTimeout = 1500 * time.Millisecond

	// "?caps" is sent a second time after this long if there is no answer yet. A command that arrives just
	// while the firmware is still setting up its USB port could get lost, and a wrong "legacy" would stick
	defaultControllerCapsRetry = 500 * time.Millisecond

	// no "!ok|apply" within this long: slider lines are accepted again, with a warning
	defaultControllerApplyTimeout = 1 * time.Second

	// the same message is shown at most this often
	controllerNotifyInterval = 10 * time.Minute

)

// controllerTimings can be changed by tests
type controllerTimings struct {
	capsTimeout  time.Duration
	capsRetry    time.Duration
	applyTimeout time.Duration
	writeTimeout time.Duration
}

func (t controllerTimings) withDefaults() controllerTimings {
	if t.capsTimeout <= 0 {
		t.capsTimeout = defaultControllerCapsTimeout
	}

	if t.capsRetry <= 0 {
		t.capsRetry = defaultControllerCapsRetry
	}

	if t.applyTimeout <= 0 {
		t.applyTimeout = defaultControllerApplyTimeout
	}

	if t.writeTimeout <= 0 {
		t.writeTimeout = defaultSerialWriteTimeout
	}

	return t
}

// ControllerInfo describes what is known about the settings of the connected controller
type ControllerInfo struct {

	// State is one of the Controller* constants
	State string

	// Supported is true if the firmware reported its capabilities. The capabilities stay known after a
	// disconnect (State is then ControllerUnknown) until another controller turns out to be a legacy one
	Supported bool

	Firmware string
	Protocol int

	// AllowedPins are the GPIOs the firmware accepts for sliders, Max the most sliders it supports
	AllowedPins []int
	Max         int

	// AppliedPins are the slider pins confirmed by the firmware. nil: its defaults, or not known
	AppliedPins []int

	// Error is a short code (controllerErr*) while State is ControllerError
	Error string
}

func (i ControllerInfo) clone() ControllerInfo {
	i.AllowedPins = copyInts(i.AllowedPins)
	i.AppliedPins = copyInts(i.AppliedPins)

	return i
}

// controllerLink is the part of SerialIO that outlives single connections
type controllerLink struct {
	lock sync.RWMutex

	info      ControllerInfo
	consumers []func(ControllerInfo)

	// controller.pins as of the last config load (nil: the firmware's defaults), and how often it was set
	wanted         []int
	wantedVersions int
	wantedInvalid  bool

	// the conversation of the current connection, nil between connections
	current *controllerSession

	// the pins confirmed last, to notice changes
	lastApplied     []int
	haveLastApplied bool

	notified map[string]time.Time

	// set by tests before Start
	timings controllerTimings
}

func (l *controllerLink) get() ControllerInfo {
	l.lock.RLock()
	defer l.lock.RUnlock()

	if l.info.State == "" {
		info := l.info.clone()
		info.State = ControllerUnknown

		return info
	}

	return l.info.clone()
}

// update changes the info and tells the listeners, if anything changed
func (l *controllerLink) update(change func(*ControllerInfo)) {
	l.lock.Lock()

	before := l.info.clone()
	if before.State == "" {
		before.State = ControllerUnknown
		l.info.State = ControllerUnknown
	}

	change(&l.info)

	after := l.info.clone()
	consumers := append([]func(ControllerInfo){}, l.consumers...)
	l.lock.Unlock()

	if reflect.DeepEqual(before, after) {
		return
	}

	for _, consumer := range consumers {
		consumer(after.clone())
	}
}

func (l *controllerLink) setWanted(pins []int) {
	l.lock.Lock()
	defer l.lock.Unlock()

	l.wanted = copyInts(pins)
	l.wantedVersions++
}

// setWantedInvalid records that controller.pins is set but unusable (see CanonicalConfig.ControllerPinsInvalid)
func (l *controllerLink) setWantedInvalid(invalid bool) {
	l.lock.Lock()
	defer l.lock.Unlock()

	l.wantedInvalid = invalid
}

func (l *controllerLink) wantedIsInvalid() bool {
	l.lock.RLock()
	defer l.lock.RUnlock()

	return l.wantedInvalid
}

func (l *controllerLink) wantedPins() []int {
	l.lock.RLock()
	defer l.lock.RUnlock()

	return copyInts(l.wanted)
}

func (l *controllerLink) session() *controllerSession {
	l.lock.RLock()
	defer l.lock.RUnlock()

	return l.current
}

// noteApplied remembers the confirmed pins and says whether they differ from the ones confirmed before
func (l *controllerLink) noteApplied(pins []int) (changed bool, previous []int) {
	l.lock.Lock()
	defer l.lock.Unlock()

	changed = l.haveLastApplied && !equalInts(l.lastApplied, pins)
	previous = l.lastApplied
	l.lastApplied = copyInts(pins)
	l.haveLastApplied = true

	return changed, previous
}

// ControllerInfo returns what is known about the settings of the connected controller
func (sio *SerialIO) ControllerInfo() ControllerInfo {
	return sio.controller.get()
}

// OnControllerChange registers a callback that is invoked whenever the controller info changes. Callbacks
// must not block
func (sio *SerialIO) OnControllerChange(callback func(ControllerInfo)) {
	sio.controller.lock.Lock()
	defer sio.controller.lock.Unlock()

	sio.controller.consumers = append(sio.controller.consumers, callback)
}

// controllerConfigReloaded is called after every config reload
func (sio *SerialIO) controllerConfigReloaded() {
	sio.controller.setWanted(sio.deej.config.ControllerPins)
	sio.controller.setWantedInvalid(sio.deej.config.ControllerPinsInvalid)

	if c := sio.controller.session(); c != nil {
		c.lock.Lock()
		c.onReconfigure()
		c.lock.Unlock()
	}
}

// controllerGateClosed tells whether slider lines have to be ignored right now: the controller is being
// reconfigured, so the lines still on their way belong to the old pins
func (sio *SerialIO) controllerGateClosed() bool {
	c := sio.controller.session()

	return c != nil && atomic.LoadInt32(&c.gate) == 1
}

// controllerObserve is called for every status line of the controller. It forwards what the conversation
// needs and reports whether the line was part of it (and needs no further handling)
func (sio *SerialIO) controllerObserve(message firmwareMessage) bool {
	c := sio.controller.session()
	if c == nil {
		return false
	}

	handled := message.kind == "caps" || message.kind == "ok" || (message.kind == "err" && message.code == "set_invalid")

	// handled right here, in order with the slider lines: when "!ok|apply" is processed, the gate is open
	// before the next line is looked at
	if handled || (message.kind == "info" && message.code == "boot") {
		c.lock.Lock()
		c.onMessage(message)
		c.lock.Unlock()
	}

	return handled
}

// controllerNotify shows a message to the user, but not the same one again within controllerNotifyInterval
func (sio *SerialIO) controllerNotify(key string, title string, text string) {
	l := &sio.controller
	now := time.Now()

	l.lock.Lock()

	if last, seen := l.notified[key]; seen && now.Sub(last) < controllerNotifyInterval {
		l.lock.Unlock()
		return
	}

	if l.notified == nil {
		l.notified = map[string]time.Time{}
	}

	l.notified[key] = now
	l.lock.Unlock()

	sio.deej.notifier.Notify(title, text)
}

type controllerPhase int

const (
	phaseCaps   controllerPhase = iota // "?caps" sent, waiting for the answer
	phaseLegacy                        // no answer: a firmware without settings
	phaseBroken                        // an answer we can't use
	phaseActive                        // capabilities known
)

// what the last push wanted: the pins, or the defaults if pins is nil
type controllerPush struct {
	pins []int
}

// controllerSession is the settings conversation of one connection. The session loop feeds it the controller's
// answers, a goroutine runs its timers; the lock serialises the two. Nothing in it blocks: writes only
// queue, listeners don't block
type controllerSession struct {
	sio     *SerialIO
	link    *controllerLink
	logger  *zap.SugaredLogger
	timings controllerTimings
	writer  *serialWriter

	stopCh      chan struct{}
	stopOnce    sync.Once

	// 1 while slider lines must be ignored (atomic)
	gate int32

	// guards everything below
	lock      sync.Mutex
	phase     controllerPhase
	caps      controllerCaps
	pushing   controllerPush
	pending   int  // pushes sent and not confirmed yet
	awaiting  bool // a push is not confirmed yet (possibly timed out)
	timedOut  bool
	setFailed bool

	lastWanted     []int
	lastInvalid    bool
	haveLastWanted bool

	capsRetryTimer controllerTimer
	capsTimer      controllerTimer
	applyTimer     controllerTimer
}

// startController begins the settings conversation for a verified connection
func (sio *SerialIO) startController(logger *zap.SugaredLogger, conn io.Writer) *controllerSession {
	timings := sio.controller.timings.withDefaults()
	stop := make(chan struct{})

	c := &controllerSession{
		sio:         sio,
		link:        &sio.controller,
		logger:      logger,
		timings:     timings,
		stopCh:      stop,
	}

	c.writer = newSerialWriter(conn, timings.writeTimeout, stop)

	c.link.lock.Lock()
	c.link.current = c
	c.link.lock.Unlock()

	c.link.update(func(i *ControllerInfo) {
		i.State = ControllerUnknown
		i.Error = ""
		i.AppliedPins = nil
	})

	c.lock.Lock()
	c.beginHandshake()
	c.lock.Unlock()

	return c
}

// failed delivers the error that made writing impossible
func (c *controllerSession) failed() <-chan error {
	return c.writer.failed
}

// stop ends the conversation when the connection ends. It does not wait for anything
func (c *controllerSession) stop() {
	c.stopOnce.Do(func() {
		close(c.stopCh)

		c.lock.Lock()
		c.capsRetryTimer.stop()
		c.capsTimer.stop()
		c.applyTimer.stop()
		c.lock.Unlock()

		c.link.lock.Lock()
		if c.link.current == c {
			c.link.current = nil
		}
		c.link.lock.Unlock()

		atomic.StoreInt32(&c.gate, 0)

		c.link.update(func(i *ControllerInfo) {
			i.State = ControllerUnknown
			i.Error = ""
			i.AppliedPins = nil
		})
	})
}

// controllerTimer is a one-shot timer whose callback runs under the session's lock and is skipped if the
// timer was stopped or replaced in the meantime
type controllerTimer struct {
	timer *time.Timer
	gen   int
}

func (t *controllerTimer) stop() {
	if t.timer != nil {
		t.timer.Stop()
		t.timer = nil
	}

	t.gen++
}

func (c *controllerSession) startTimer(t *controllerTimer, after time.Duration, fire func()) {
	t.stop()

	gen := t.gen

	t.timer = time.AfterFunc(after, func() {
		c.lock.Lock()
		defer c.lock.Unlock()

		select {
		case <-c.stopCh:
			return
		default:
		}

		if t.gen != gen {
			return
		}

		t.timer = nil
		fire()
	})
}

func (c *controllerSession) writeLine(line string) {
	if !c.writer.send(line) {
		c.logger.Warnw("Can't queue a command for the controller, the serial port doesn't take data", "command", line)
		c.writer.fail(errors.New("the write queue is full"))
	}
}

func (c *controllerSession) closeGate() {
	atomic.StoreInt32(&c.gate, 1)
}

func (c *controllerSession) openGate() {
	atomic.StoreInt32(&c.gate, 0)
}

// beginHandshake asks the firmware what it can do
func (c *controllerSession) beginHandshake() {
	c.phase = phaseCaps
	c.pending = 0
	c.awaiting = false
	c.timedOut = false
	c.openGate()

	c.applyTimer.stop()

	c.writeLine("?caps")

	c.startTimer(&c.capsRetryTimer, c.timings.capsRetry, func() { c.writeLine("?caps") })
	c.startTimer(&c.capsTimer, c.timings.capsTimeout, c.becomeLegacy)
}

func (c *controllerSession) onMessage(message firmwareMessage) {
	switch {
	case message.kind == "caps":
		c.onCaps(message)

	case message.kind == "ok":
		c.onOK(message)

	case message.kind == "err" && message.code == "set_invalid":
		c.onSetInvalid(message)

	case message.kind == "info" && message.code == "boot":
		c.onBoot()
	}
}

func (c *controllerSession) onCaps(message firmwareMessage) {

	// a second answer to the repeated question
	if c.phase == phaseActive {
		c.logger.Debugw("Ignoring a repeated capabilities answer")
		return
	}

	c.capsRetryTimer.stop()
	c.capsTimer.stop()

	caps, err := parseControllerCaps(message)
	if err != nil {
		c.logger.Warnw("The controller's capabilities can't be used, leaving its settings alone",
			"error", err, "line", message.text)

		c.phase = phaseBroken
		c.link.update(func(i *ControllerInfo) {
			i.State = ControllerError
			i.Error = controllerErrCaps
			i.Supported = false
		})

		return
	}

	c.caps = caps
	c.phase = phaseActive

	c.logger.Infow("Controller supports settings",
		"firmware", caps.firmware,
		"protocol", caps.protocol,
		"pins", caps.pins,
		"maxSliders", caps.max)

	c.link.update(func(i *ControllerInfo) {
		i.Supported = true
		i.Firmware = caps.firmware
		i.Protocol = caps.protocol
		i.AllowedPins = copyInts(caps.pins)
		i.Max = caps.max
	})

	c.push()
}

// becomeLegacy is the end of the wait for "!caps"
func (c *controllerSession) becomeLegacy() {
	c.capsRetryTimer.stop()

	c.phase = phaseLegacy
	c.openGate()

	if wanted := c.link.wantedPins(); wanted != nil {
		c.logger.Warnw("controller.pins is set, but this firmware has no settings support, ignoring it",
			"pins", wanted)
	} else {
		c.logger.Info("The controller doesn't know the settings commands (older firmware), leaving it alone")
	}

	c.link.update(func(i *ControllerInfo) {
		i.State = ControllerLegacy
		i.Error = ""
		i.Supported = false
		i.Firmware = ""
		i.Protocol = 0
		i.AllowedPins = nil
		i.Max = 0
		i.AppliedPins = nil
	})
}

// push sends the pins of the config (or asks for the defaults, if the config has none)
func (c *controllerSession) push() {
	wanted := c.link.wantedPins()
	invalid := c.link.wantedIsInvalid()

	c.lastWanted = wanted
	c.lastInvalid = invalid
	c.haveLastWanted = true
	c.setFailed = false

	// a section that is there but unusable (a typo) must not turn into "firmware defaults": the controller
	// keeps whatever it has until the config is fixed
	if invalid {
		c.logger.Warn("controller.pins in the config is not a usable list, leaving the controller's pins alone")

		c.sio.controllerNotify("pins:invalid", "Controller settings not applied",
			"controller.pins in config.yaml is not a usable list of GPIO numbers. The controller keeps its current pins.")

		c.link.update(func(i *ControllerInfo) {
			i.State = ControllerError
			i.Error = controllerErrPinsInvalid
		})

		if c.pending == 0 {
			c.openGate()
		}

		return
	}

	if wanted != nil {
		if err := validatePinList(wanted, c.caps.pins, c.caps.max); err != nil {
			c.logger.Warnw("controller.pins in the config can't be used with this controller, not sending it",
				"pins", wanted, "error", err)

			c.sio.controllerNotify("pins:"+formatInts(wanted), "Controller settings not applied",
				fmt.Sprintf("controller.pins in config.yaml can't be used: %v. The controller keeps its current pins.", err))

			c.link.update(func(i *ControllerInfo) {
				i.State = ControllerError
				i.Error = controllerErrPinsInvalid
			})

			if c.pending == 0 {
				c.openGate()
			}

			return
		}
	}

	// a reply that never came must not be counted
	if c.timedOut {
		c.pending = 0
		c.timedOut = false
	}

	c.pushing = controllerPush{pins: wanted}
	c.closeGate()

	if wanted == nil {
		c.logger.Info("Asking the controller for its default pins")
		c.writeLine("!defaults")
	} else {
		c.logger.Infow("Sending the slider pins to the controller", "pins", wanted)
		c.writeLine("!set|pins|" + formatInts(wanted))
		c.writeLine("!apply")
	}

	c.pending++
	c.awaiting = true

	c.startTimer(&c.applyTimer, c.timings.applyTimeout, c.applyTimedOut)

	c.link.update(func(i *ControllerInfo) {
		i.State = ControllerApplying
		i.Error = ""
	})
}

func (c *controllerSession) onOK(message firmwareMessage) {
	switch message.code {
	case "apply", "defaults":
		if c.pending > 0 {
			c.pending--
		}

		if c.pending == 0 && c.awaiting {
			c.finishPush()
		}

	default:
		c.logger.Debugw("Controller accepted a command", "code", message.code, "text", message.text)
	}
}

func (c *controllerSession) onSetInvalid(message firmwareMessage) {
	c.setFailed = true

	c.logger.Warnw("The controller rejected a setting", "setting", message.text)

	c.sio.controllerNotify("set_invalid:"+message.text, "Controller settings rejected",
		fmt.Sprintf("The controller did not accept the setting %q. Check controller.pins in config.yaml.", message.text))

	c.link.update(func(i *ControllerInfo) {
		i.Error = controllerErrSetInvalid
	})
}

// finishPush is the controller's confirmation of the last push
func (c *controllerSession) finishPush() {
	c.awaiting = false
	c.timedOut = false

	c.applyTimer.stop()
	c.openGate()

	if c.setFailed {
		c.link.update(func(i *ControllerInfo) {
			i.State = ControllerError
			i.Error = controllerErrSetInvalid
		})
	} else {
		applied := copyInts(c.pushing.pins)

		changed, previous := c.link.noteApplied(applied)
		if changed {
			c.logger.Infow("The slider pins changed, the calibration may not fit anymore. Calibrate again on the settings page",
				"from", previous, "to", applied)
		}

		c.logger.Infow("The controller confirmed its settings", "pins", applied)

		c.link.update(func(i *ControllerInfo) {
			i.State = ControllerReady
			i.Error = ""
			i.AppliedPins = applied
		})
	}

	// the sliders may be different now: make the next line set every volume again
	c.sio.RequestResync()
}

func (c *controllerSession) applyTimedOut() {
	c.logger.Warnw("The controller didn't confirm its settings in time, using whatever it sends",
		"after", c.timings.applyTimeout)

	c.timedOut = true
	c.pending = 0
	c.openGate()

	c.sio.controllerNotify("apply_timeout", "Controller settings not confirmed",
		"The controller didn't confirm its new settings. deej uses what it sends; check deej's logs for more details.")

	c.link.update(func(i *ControllerInfo) {
		i.State = ControllerError
		i.Error = controllerErrApplyTimeout
	})

	c.sio.RequestResync()
}

func (c *controllerSession) onBoot() {
	switch c.phase {
	case phaseCaps:

		// the settings are about to be sent anyway

	case phaseLegacy, phaseBroken:
		c.logger.Info("The controller restarted, asking for its capabilities again")
		c.beginHandshake()

	case phaseActive:
		c.logger.Info("The controller restarted, sending its settings again")

		c.pending = 0
		c.timedOut = false
		c.push()
	}
}

// onReconfigure reacts to a config reload
func (c *controllerSession) onReconfigure() {
	if c.phase != phaseActive {
		return
	}

	wanted := c.link.wantedPins()

	if c.haveLastWanted && equalInts(wanted, c.lastWanted) && (wanted == nil) == (c.lastWanted == nil) &&
		c.link.wantedIsInvalid() == c.lastInvalid {
		return
	}

	c.logger.Info("controller.pins changed in the config, sending the controller its settings again")
	c.push()
}
