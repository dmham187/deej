package deej

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"os"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/jacobsa/go-serial/serial"
	"go.uber.org/zap"

	"github.com/omriharel/deej/pkg/deej/util"
)

// ConnectionState describes where the serial connection currently stands
type ConnectionState int

const (

	// StateDisconnected means there is no connection and we are waiting to retry
	StateDisconnected ConnectionState = iota

	// StateConnecting means we are currently trying to open the serial port
	StateConnecting

	// StateConnected means the port is open and we are reading from it
	StateConnected
)

func (s ConnectionState) String() string {
	switch s {
	case StateConnecting:
		return "connecting"
	case StateConnected:
		return "connected"
	default:
		return "disconnected"
	}
}

const (
	initialReconnectInterval = 1 * time.Second
	stopTimeout              = 3 * time.Second
)

// SerialIO provides a deej-aware abstraction layer to managing serial I/O.
// It owns a single supervisor goroutine that opens the port, reads from it and
// transparently reconnects whenever the connection is lost (ADR-0003)
type SerialIO struct {
	deej   *Deej
	logger *zap.SugaredLogger

	// replaceable for tests
	openPort func(serial.OpenOptions) (io.ReadWriteCloser, error)
	listPorts func() ([]PortInfo, error)

	// auto-detection (see serial_discovery.go)
	probeTimeout time.Duration
	lastGoodPort string

	// when each firmware error code was last announced to the user (supervisor goroutine only)
	firmwareErrorNotified map[string]time.Time

	// the com_port value from the config that connOptions was derived from (e.g. "auto" or "COM4")
	configuredPort string

	// timing, derived from the config on Start unless already set (tests)
	backoffInitial time.Duration
	backoffMax     time.Duration
	silenceTimeout time.Duration

	stopChannel  chan struct{}
	stopOnce     sync.Once
	doneChannel  chan struct{}
	renewChannel chan struct{}
	started      int32

	// guards the fields below
	stateLock        sync.RWMutex
	state            ConnectionState
	lastError        error
	stateConsumers   []func(ConnectionState, error)
	stateEvents      chan stateEvent
	everConnected    bool
	notifiedLoss     bool
	notifiedStartErr bool

	// only touched by the supervisor goroutine
	connOptions         serial.OpenOptions
	lastKnownNumSliders int

	// set from other goroutines to make the next line re-emit all sliders
	resyncRequested int32

	// calibration support (see calibration_serial.go): raw value subscribers and the move event suspension
	raw           rawFeed
	moveSuspended int32

	// the controller's settings (ADR-0012), see serial_controller.go
	controller controllerLink

	currentSliderPercentValues []float32

	sliderMoveConsumers []chan SliderMoveEvent
}

// SliderMoveEvent represents a single slider move captured by deej
type SliderMoveEvent struct {
	SliderID     int
	PercentValue float32
}

var expectedLinePattern = regexp.MustCompile(`^\d{1,4}(\|\d{1,4})*\r\n$`)

// NewSerialIO creates a SerialIO instance that uses the provided deej
// instance's connection info to establish communications with the arduino chip
func NewSerialIO(deej *Deej, logger *zap.SugaredLogger) (*SerialIO, error) {
	logger = logger.Named("serial")

	sio := &SerialIO{
		deej:                deej,
		logger:              logger,
		openPort:            serial.Open,
		listPorts:           listSerialPorts,
		probeTimeout:        defaultProbeTimeout,
		stopChannel:         make(chan struct{}),
		doneChannel:         make(chan struct{}),
		renewChannel:        make(chan struct{}, 1),
		stateEvents:         make(chan stateEvent, stateEventQueueSize),
		state:               StateDisconnected,
		sliderMoveConsumers: []chan SliderMoveEvent{},
	}

	logger.Debug("Created serial i/o instance")

	// respond to config changes
	sio.setupOnConfigReload()

	// the tray and the settings page hear about state changes from this goroutine, never from the supervisor
	go sio.runStateListeners()

	return sio, nil
}

// Start launches the connection supervisor. It returns immediately: failing to
// connect is not an error, deej will keep retrying until it succeeds or is stopped
func (sio *SerialIO) Start() error {
	if !atomic.CompareAndSwapInt32(&sio.started, 0, 1) {
		sio.logger.Warn("Already started, can't start another supervisor")
		return errors.New("serial: already started")
	}

	cfg := sio.deej.config

	if sio.backoffInitial == 0 {
		sio.backoffInitial = initialReconnectInterval
	}

	if sio.backoffMax == 0 {
		sio.backoffMax = cfg.ReconnectMaxInterval
	}

	if sio.silenceTimeout == 0 {
		sio.silenceTimeout = cfg.ConnectionTimeout
	}

	sio.controller.setWanted(cfg.ControllerPins)
	sio.controller.setWantedInvalid(cfg.ControllerPinsInvalid)

	go sio.supervise()

	return nil
}

// Stop signals the supervisor to shut down, closing the connection if one is active
func (sio *SerialIO) Stop() {
	if atomic.LoadInt32(&sio.started) == 0 {
		sio.logger.Debug("Not started, nothing to stop")
		return
	}

	sio.logger.Debug("Shutting down serial connection")
	sio.stopOnce.Do(func() { close(sio.stopChannel) })

	select {
	case <-sio.doneChannel:
	case <-time.After(stopTimeout):
		sio.logger.Warn("Timed out waiting for the serial supervisor to stop")
	}
}

// SubscribeToSliderMoveEvents returns an unbuffered channel that receives
// a sliderMoveEvent struct every time a slider moves
func (sio *SerialIO) SubscribeToSliderMoveEvents() chan SliderMoveEvent {
	ch := make(chan SliderMoveEvent)
	sio.sliderMoveConsumers = append(sio.sliderMoveConsumers, ch)

	return ch
}

// ConnectionStatus returns the current connection state and the last error that
// caused a disconnect (nil if there was none)
func (sio *SerialIO) ConnectionStatus() (ConnectionState, error) {
	sio.stateLock.RLock()
	defer sio.stateLock.RUnlock()

	return sio.state, sio.lastError
}

// OnConnectionStateChange registers a callback that is invoked on every state
// change, and once right away with the current state. Callbacks must not block
func (sio *SerialIO) OnConnectionStateChange(callback func(ConnectionState, error)) {
	sio.stateLock.Lock()
	sio.stateConsumers = append(sio.stateConsumers, callback)
	state, err := sio.state, sio.lastError
	sio.stateLock.Unlock()

	callback(state, err)
}

func (sio *SerialIO) setupOnConfigReload() {
	configReloadedChannel := sio.deej.config.SubscribeToChanges()

	const resyncDelay = 50 * time.Millisecond

	go func() {
		for {
			select {
			case <-configReloadedChannel:

				// the slider pins may have changed (ADR-0012)
				sio.controllerConfigReloaded()

				// make any config reload re-send all slider values to ensure process volumes are being re-set
				// (the next read line will emit SliderMoveEvent instances for all sliders)
				// this needs to happen after a small delay, because the session map will also re-acquire sessions
				// whenever the config file is reloaded, and we don't want it to receive these move events while the map
				// is still cleared. this is kind of ugly, but shouldn't cause any issues
				go func() {
					<-time.After(resyncDelay)
					atomic.StoreInt32(&sio.resyncRequested, 1)
				}()

				// if connection params have changed, make the supervisor renew the connection
				if sio.connectionParamsChanged() {
					sio.logger.Info("Detected change in connection parameters, renewing connection")

					select {
					case sio.renewChannel <- struct{}{}:
					default:
					}
				}
			}
		}
	}()
}

func (sio *SerialIO) connectionParamsChanged() bool {
	sio.stateLock.RLock()
	defer sio.stateLock.RUnlock()

	// before the first attempt there is nothing to compare against
	if sio.configuredPort == "" {
		return false
	}

	return sio.deej.config.ConnectionInfo.COMPort != sio.configuredPort ||
		uint(sio.deej.config.ConnectionInfo.BaudRate) != sio.connOptions.BaudRate
}

// supervise owns the serial connection for its entire lifetime
func (sio *SerialIO) supervise() {
	defer close(sio.doneChannel)

	// a bug here must leave a crash log behind instead of making deej vanish without a trace
	defer sio.deej.recoverFromPanic()

	backoff := sio.backoffInitial

	for {
		select {
		case <-sio.stopChannel:
			return
		default:
		}

		sio.setState(StateConnecting, nil)

		conn, err := sio.open()
		if err != nil {
			sio.logger.Warnw("Failed to open serial connection", "error", err)
			sio.onConnectFailed(err)

			if !sio.wait(backoff) {
				return
			}

			backoff = nextBackoff(backoff, sio.backoffMax)
			continue
		}

		backoff = sio.backoffInitial
		sio.onConnected()

		reason := sio.session(conn)

		if closeErr := conn.Close(); closeErr != nil {
			sio.logger.Warnw("Failed to close serial connection", "error", closeErr)
		} else {
			sio.logger.Debug("Serial connection closed")
		}

		select {
		case <-sio.stopChannel:
			sio.setState(StateDisconnected, nil)
			return
		default:
		}

		if reason == nil {

			// connection was renewed on purpose (parameters changed), reconnect right away
			sio.setState(StateDisconnected, nil)
			continue
		}

		sio.logger.Warnw("Serial connection lost", "reason", reason)
		sio.onConnectionLost(reason)

		if !sio.wait(backoff) {
			return
		}

		backoff = nextBackoff(backoff, sio.backoffMax)
	}
}

// wait sleeps for the given duration. It returns false if we were told to
// stop, and returns early (true) if the connection should be renewed right away
func (sio *SerialIO) wait(d time.Duration) bool {
	timer := time.NewTimer(d)
	defer timer.Stop()

	select {
	case <-sio.stopChannel:
		return false
	case <-sio.renewChannel:
		return true
	case <-timer.C:
		return true
	}
}

func nextBackoff(current time.Duration, max time.Duration) time.Duration {
	next := current * 2
	if next > max {
		return max
	}

	return next
}

func (sio *SerialIO) open() (io.ReadWriteCloser, error) {

	// set minimum read size according to platform (0 for windows, 1 for linux)
	// this prevents a rare bug on windows where serial reads get congested,
	// resulting in significant lag
	minimumReadSize := 0
	if util.Linux() {
		minimumReadSize = 1
	}

	options := serial.OpenOptions{
		PortName:        sio.deej.config.ConnectionInfo.COMPort,
		BaudRate:        uint(sio.deej.config.ConnectionInfo.BaudRate),
		DataBits:        8,
		StopBits:        1,
		MinimumReadSize: uint(minimumReadSize),
	}

	sio.stateLock.Lock()
	sio.connOptions = options
	sio.configuredPort = options.PortName
	sio.stateLock.Unlock()

	sio.logger.Debugw("Attempting serial connection",
		"comPort", options.PortName,
		"baudRate", options.BaudRate,
		"minReadSize", minimumReadSize)

	var conn io.ReadWriteCloser
	var err error

	if isAutoPort(options.PortName) {
		var foundPort string

		conn, foundPort, err = sio.discover(options)
		if err == nil {
			options.PortName = foundPort

			sio.stateLock.Lock()
			sio.connOptions = options
			sio.stateLock.Unlock()
		}
	} else {
		conn, err = sio.openPort(options)
	}

	if err != nil {
		return nil, fmt.Errorf("open serial connection: %w", err)
	}

	sio.lastGoodPort = options.PortName

	return conn, nil
}

// session reads from an open connection until it breaks, goes silent, is
// renewed or is stopped. It returns nil for a renewal/stop, otherwise the reason
func (sio *SerialIO) session(conn io.ReadWriteCloser) error {
	logger := sio.logger.Named(strings.ToLower(sio.connOptions.PortName))
	logger.Infow("Connected", "conn", conn)

	// make the first line re-emit move events for all sliders, so volumes are re-synced
	sio.lastKnownNumSliders = 0

	lines := make(chan string)
	readErrors := make(chan error, 1)
	done := make(chan struct{})
	defer close(done)

	go sio.readLines(logger, conn, lines, readErrors, done)

	// the settings conversation with the controller (ADR-0012). It only starts talking now, after the
	// connection was verified. Status lines that discovery read on the way come first
	controller := sio.startController(logger, conn)
	defer controller.stop()

	sio.replayProbeMessages(logger, conn)

	// a nil channel never fires, which is what we want if the timeout is disabled
	var silence <-chan time.Time
	var silenceTimer *time.Timer

	if sio.silenceTimeout > 0 {
		silenceTimer = time.NewTimer(sio.silenceTimeout)
		defer silenceTimer.Stop()
		silence = silenceTimer.C
	}

	for {
		select {
		case <-sio.stopChannel:
			return nil

		case <-sio.renewChannel:
			return nil

		case err := <-readErrors:
			return fmt.Errorf("read from serial: %w", err)

		case err := <-controller.failed():
			return fmt.Errorf("write to serial: %w", err)

		case <-silence:
			return fmt.Errorf("no data received for %s", sio.silenceTimeout)

		case line := <-lines:
			if sio.handleFirmwareMessage(logger, line) {
				continue
			}

			if silenceTimer != nil && expectedLinePattern.MatchString(line) {
				if !silenceTimer.Stop() {
					select {
					case <-silenceTimer.C:
					default:
					}
				}

				silenceTimer.Reset(sio.silenceTimeout)
			}

			sio.handleLine(logger, line)
		}
	}
}

func (sio *SerialIO) readLines(logger *zap.SugaredLogger,
	conn io.Reader,
	lines chan<- string,
	readErrors chan<- error,
	done <-chan struct{}) {

	reader := bufio.NewReader(conn)

	for {
		line, err := reader.ReadString('\n')
		if err != nil {

			// some platforms return empty reads while idle, which bufio reports as "no progress".
			// that's not a broken connection - a really dead one is caught by the silence timeout
			if errors.Is(err, io.ErrNoProgress) {
				continue
			}

			if sio.deej.Verbose() {
				logger.Warnw("Failed to read line from serial", "error", err, "line", line)
			}

			select {
			case readErrors <- err:
			case <-done:
			}

			return
		}

		if sio.deej.Verbose() {
			logger.Debugw("Read new line", "line", line)
		}

		select {
		case lines <- line:
		case <-done:
			return
		}
	}
}

func (sio *SerialIO) setState(state ConnectionState, err error) {
	sio.stateLock.Lock()

	if sio.state == state && sio.lastError == err {
		sio.stateLock.Unlock()
		return
	}

	sio.state = state
	sio.lastError = err
	consumers := append([]func(ConnectionState, error){}, sio.stateConsumers...)
	sio.stateLock.Unlock()

	// info level on purpose: this is what explains a silent controller in a release build's log
	sio.logger.Infow("Connection state changed", "state", state, "error", err)

	if len(consumers) > 0 {
		sio.queueStateEvent(stateEvent{state: state, err: err, consumers: consumers})
	}
}

func (sio *SerialIO) onConnected() {
	sio.setState(StateConnected, nil)

	sio.stateLock.Lock()
	wasLost := sio.notifiedLoss
	sio.everConnected = true
	sio.notifiedLoss = false
	sio.notifiedStartErr = false
	sio.stateLock.Unlock()

	if wasLost {
		sio.notify("Controller reconnected", "deej is connected to your controller again.")
	}
}

// onConnectFailed is called for every failed attempt, but only notifies once per outage
func (sio *SerialIO) onConnectFailed(err error) {
	sio.setState(StateDisconnected, err)

	sio.stateLock.Lock()
	alreadyNotified := sio.notifiedLoss || sio.notifiedStartErr
	if !sio.everConnected {
		sio.notifiedStartErr = true
	}
	sio.stateLock.Unlock()

	if alreadyNotified {
		return
	}

	comPort := sio.deej.config.ConnectionInfo.COMPort

	switch {
	case errors.Is(err, errNoControllerFound):
		sio.notify("Can't find your controller!",
			"Make sure it is plugged in and not used by another program. deej will keep retrying.")

	case errors.Is(err, os.ErrPermission):
		sio.notify(fmt.Sprintf("Can't connect to %s!", comPort),
			"This serial port is busy, make sure to close any serial monitor or other deej instance. deej will keep retrying.")

	case errors.Is(err, os.ErrNotExist):
		sio.notify(fmt.Sprintf("Can't connect to %s!", comPort),
			"This serial port doesn't exist. Is the controller plugged in? deej will keep retrying.")

	default:
		sio.notify(fmt.Sprintf("Can't connect to %s!", comPort),
			"deej will keep retrying. Check deej's logs for more details.")
	}
}

// onConnectionLost is called once when an established connection breaks
func (sio *SerialIO) onConnectionLost(reason error) {
	sio.setState(StateDisconnected, reason)

	sio.stateLock.Lock()
	alreadyNotified := sio.notifiedLoss
	sio.notifiedLoss = true
	sio.stateLock.Unlock()

	if !alreadyNotified {
		sio.notify("Controller disconnected",
			"deej lost the connection to your controller and will reconnect automatically.")
	}
}

func (sio *SerialIO) handleLine(logger *zap.SugaredLogger, line string) {

	// this function receives an unsanitized line which is guaranteed to end with LF,
	// but most lines will end with CRLF. it may also have garbage instead of
	// deej-formatted values, so we must check for that! just ignore bad ones
	if !expectedLinePattern.MatchString(line) {
		return
	}

	// the controller is being reconfigured: these lines belong to the old pins (ADR-0012)
	if sio.controllerGateClosed() {
		return
	}

	// a config reload asked us to re-send every slider value
	if atomic.CompareAndSwapInt32(&sio.resyncRequested, 1, 0) {
		sio.lastKnownNumSliders = 0
	}

	// trim the suffix
	line = strings.TrimSuffix(line, "\r\n")

	// split on pipe (|), this gives a slice of numerical strings between "0" and "1023"
	splitLine := strings.Split(line, "|")
	numSliders := len(splitLine)

	// update our slider count, if needed - this will send slider move events for all
	if numSliders != sio.lastKnownNumSliders {
		logger.Infow("Detected sliders", "amount", numSliders)
		sio.lastKnownNumSliders = numSliders
		sio.currentSliderPercentValues = make([]float32, numSliders)

		// reset everything to be an impossible value to force the slider move event later
		for idx := range sio.currentSliderPercentValues {
			sio.currentSliderPercentValues[idx] = -1.0
		}
	}

	// the calibration wizard wants the raw values, but only collect them while it listens
	var rawValues []int
	if sio.raw.active() {
		rawValues = make([]int, 0, numSliders)
	}

	suspended := sio.moveEventsSuspended()
	calibration := sio.deej.calibration.current()

	// for each slider:
	moveEvents := []SliderMoveEvent{}
	for sliderIdx, stringValue := range splitLine {

		// convert string values to integers ("1023" -> 1023)
		number, _ := strconv.Atoi(stringValue)

		// turns out the first line could come out dirty sometimes (i.e. "4558|925|41|643|220")
		// so let's check the first number for correctness just in case
		if sliderIdx == 0 && number > 1023 {
			sio.logger.Debugw("Got malformed line from serial, ignoring", "line", line)
			return
		}

		if rawValues != nil {
			rawValues = append(rawValues, number)
		}

		// while calibrating, sliders must not change any volumes
		if suspended {
			continue
		}

		// map the raw value to a volume scalar between 0.0 and 1.0: calibration (ADR-0007), two points of
		// precision, and the complement of 1.0 if sliders are inverted
		normalizedScalar := volumeScalar(calibration, sliderIdx, number, sio.deej.config.InvertSliders)

		// check if it changes the desired state (could just be a jumpy raw slider value)
		if util.SignificantlyDifferent(sio.currentSliderPercentValues[sliderIdx], normalizedScalar, sio.deej.config.NoiseReductionLevel) {

			// if it does, update the saved value and create a move event
			sio.currentSliderPercentValues[sliderIdx] = normalizedScalar

			moveEvents = append(moveEvents, SliderMoveEvent{
				SliderID:     sliderIdx,
				PercentValue: normalizedScalar,
			})

			if sio.deej.Verbose() {
				logger.Debugw("Slider moved", "event", moveEvents[len(moveEvents)-1])
			}
		}
	}

	if rawValues != nil {
		sio.publishRaw(rawValues)
	}

	// deliver move events if there are any, towards all potential consumers
	if len(moveEvents) > 0 {
		for _, consumer := range sio.sliderMoveConsumers {
			for _, moveEvent := range moveEvents {
				consumer <- moveEvent
			}
		}
	}
}
