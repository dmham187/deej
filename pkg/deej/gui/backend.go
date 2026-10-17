// Package gui implements deej's browser-based configuration interface (ADR-0004, ADR-0009).
//
// It knows nothing about the rest of deej: everything it needs comes through the small interfaces in this
// file, which *deej.Deej implements through an adapter (pkg/deej/gui_backend.go). Tests and the demo
// program use FakeBackend instead
package gui

// Platform names as reported by Info.Platform
const (
	PlatformWindows = "windows"
	PlatformLinux   = "linux"
)

// Info describes the running deej
type Info struct {
	Platform   string `json:"platform"`
	Version    string `json:"version"`
	ConfigPath string `json:"config_path"`

	// DefaultUSBIDs is what auto-detection considers when usb_ids is empty
	DefaultUSBIDs []string `json:"default_usb_ids"`
}

// ConfigHost gives access to the config file and the config reload machinery
type ConfigHost interface {
	Info() Info

	// NoteSelfWrite is called right before the GUI replaces config.yaml with data whose SHA-256 is sum,
	// so that the resulting reload doesn't announce itself as an external change
	NoteSelfWrite(sum [32]byte)
}

// Targets are the things a slider can be mapped to
type Targets struct {

	// Special targets that exist on this platform (master, mic, ...)
	Special []string `json:"special"`

	// Processes with an audio session right now
	Processes []string `json:"processes"`

	// Audio devices, addressable by name (Windows only)
	Devices []string `json:"devices"`
}

// TargetSource lists mappable targets
type TargetSource interface {
	Targets() Targets

	// RefreshTargets asks deej to re-scan the audio sessions. It may be throttled
	RefreshTargets()
}

// Port is a serial port known to the operating system
type Port struct {
	Name string `json:"name"`
	USB  bool   `json:"usb"`
	VID  string `json:"vid,omitempty"`
	PID  string `json:"pid,omitempty"`

	// Likely is filled in by the server: whether the USB IDs match usb_ids (or the defaults)
	Likely bool `json:"likely"`
}

// PortSource lists the serial ports
type PortSource interface {
	Ports() ([]Port, error)
}

// Connection states as sent to the page
const (
	StateDisconnected = "disconnected"
	StateConnecting   = "connecting"
	StateConnected    = "connected"
)

// ConnectionInfo describes the controller connection
type ConnectionInfo struct {
	State string `json:"state"`

	// Error is the reason for the last disconnect, in English, or empty
	Error string `json:"error,omitempty"`

	// Port is the port in use right now (while connected)
	Port string `json:"port,omitempty"`

	// ConfiguredPort is the com_port value deej is currently running with
	ConfiguredPort string `json:"configured_port,omitempty"`
}

// ConnectionSource reports the controller connection
type ConnectionSource interface {
	Connection() ConnectionInfo
}

// SliderSample is one reading of all sliders
type SliderSample struct {

	// Raw values as sent by the controller (0..1023)
	Raw []int `json:"raw"`

	// Percent is what deej applies: 0..1, after calibration and inversion
	Percent []float64 `json:"percent"`
}

// SliderSource provides live slider values. The subscription must never block the producer: a subscriber
// that doesn't read loses samples
type SliderSource interface {
	SubscribeSliders() (samples <-chan SliderSample, unsubscribe func())
}

// AutostartControl reads and changes the start-at-login setting
type AutostartControl interface {
	Autostart() (enabled bool, err error)
	SetAutostart(enabled bool) error
}

// Wizard status codes
const (
	WizardStarting = "starting"
	WizardMove100  = "move_100"
	WizardMove50   = "move_50"
	WizardMove0    = "move_0"
)

// Wizard results
const (
	ResultSaved     = "saved"
	ResultCancelled = "cancelled"
	ResultFailed    = "failed"
)

// CalibrationResult is how the last wizard run ended
type CalibrationResult struct {
	Code   string `json:"code"`
	Detail string `json:"detail,omitempty"`
}

// CalibrationInfo describes the slider calibration and the wizard
type CalibrationInfo struct {

	// Available is false if this deej can't calibrate
	Available bool `json:"available"`
	Running   bool `json:"running"`

	// Status is one of the Wizard* codes while Running
	Status string `json:"status,omitempty"`
	Step   int    `json:"step,omitempty"`
	Steps  int    `json:"steps,omitempty"`

	// Calibrated lists the indexes of calibrated sliders
	Calibrated []int `json:"calibrated"`

	LastResult *CalibrationResult `json:"last_result,omitempty"`
}

// Errors the calibration control returns for conditions the page explains in its own words
type calibrationError string

func (e calibrationError) Error() string { return string(e) }

const (

	// ErrNotConnected means the wizard needs a connected controller
	ErrNotConnected = calibrationError("controller is not connected")

	// ErrBusy means a wizard is already running (or running prevents the action)
	ErrBusy = calibrationError("a calibration is in progress")
)

// CalibrationControl drives the calibration manager (ADR-0007)
type CalibrationControl interface {
	Calibration() CalibrationInfo
	StartCalibration() error
	CancelCalibration()
	ResetCalibration() error
}

// Event names on the server-sent events stream
const (
	EventConnection  = "connection"
	EventCalibration = "calibration"
	EventConfig      = "config"
)

// Event is something that happened in deej the page wants to know about. Data is JSON-encoded
type Event struct {
	Name string
	Data interface{}
}

// EventSource delivers state changes. Handlers must not block and are called from arbitrary goroutines
type EventSource interface {
	Subscribe(handler func(Event)) (unsubscribe func())
}

// Backend is everything the GUI needs from deej
type Backend interface {
	ConfigHost
	TargetSource
	PortSource
	ConnectionSource
	SliderSource
	AutostartControl
	CalibrationControl
	EventSource
}
