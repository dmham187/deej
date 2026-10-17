package deej

import (
	"fmt"
	"strings"
	"sync/atomic"
	"time"

	"go.uber.org/zap"
)

// notifying about the same firmware error again is pointless noise, so each code is announced at most this often
const firmwareErrorNotifyInterval = 10 * time.Minute

// firmwareMessage is a status line sent by the controller. Such lines start with "!" and look like
// "!<kind>|<code>[|<text>]", e.g. "!info|boot" or "!err|adc_fail". The original deej client ignores them
type firmwareMessage struct {
	kind string
	code string
	text string
}

// parseFirmwareMessage recognizes controller status lines. It returns false for anything else (slider lines, garbage)
func parseFirmwareMessage(line string) (firmwareMessage, bool) {
	if !strings.HasPrefix(line, "!") {
		return firmwareMessage{}, false
	}

	parts := strings.SplitN(strings.TrimRight(line[1:], "\r\n"), "|", 3)
	if len(parts) < 2 || parts[0] == "" || parts[1] == "" {
		return firmwareMessage{}, false
	}

	message := firmwareMessage{kind: strings.ToLower(parts[0]), code: strings.ToLower(parts[1])}
	if len(parts) == 3 {
		message.text = parts[2]
	}

	return message, true
}

// handleFirmwareMessage processes a controller status line and reports whether the line was one
func (sio *SerialIO) handleFirmwareMessage(logger *zap.SugaredLogger, line string) bool {
	message, ok := parseFirmwareMessage(line)
	if !ok {
		return false
	}

	// the answers of the settings conversation (ADR-0012) are no news for the log
	if sio.controllerObserve(message) {
		return true
	}

	switch message.kind {
	case "info":
		logger.Infow("Controller says", "code", message.code, "text", message.text)

		// after a (re)start or a freshly opened port the controller's sliders may have moved on,
		// so make the next slider line re-send every volume
		if message.code == "boot" || message.code == "hello" {
			atomic.StoreInt32(&sio.resyncRequested, 1)
		}

	case "err":
		logger.Warnw("Controller reported an error", "code", message.code, "text", message.text)
		sio.notifyFirmwareError(message)

	default:
		logger.Debugw("Ignoring unknown controller message", "kind", message.kind, "code", message.code)
	}

	return true
}

func (sio *SerialIO) notifyFirmwareError(message firmwareMessage) {
	now := time.Now()

	// the text is part of the key, so two different faulty sliders are both announced
	key := message.code + "|" + message.text

	if last, seen := sio.firmwareErrorNotified[key]; seen && now.Sub(last) < firmwareErrorNotifyInterval {
		return
	}

	if sio.firmwareErrorNotified == nil {
		sio.firmwareErrorNotified = map[string]time.Time{}
	}

	sio.firmwareErrorNotified[key] = now

	sio.deej.notifier.Notify("Controller reported a problem", describeFirmwareError(message))
}

func describeFirmwareError(message firmwareMessage) string {
	switch message.code {
	case "adc_fail":
		return "The controller couldn't read one of its sliders."

	case "slider_fault":
		return fmt.Sprintf("Slider %s (counted from 0, like in config.yaml) reads erratically. Check its wiring. "+
			"deej keeps its last good value until it calms down.", message.text)
	}

	if message.text != "" {
		return fmt.Sprintf("Error %s: %s", message.code, message.text)
	}

	return fmt.Sprintf("Error code: %s", message.code)
}
