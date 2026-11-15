package deej

import (
	"fmt"
	"runtime/debug"
)

// Callbacks into other parts of deej (the tray, the settings page, notifications) must not be able to stall
// or kill the connection supervisor. After the PC woke up from standby the supervisor logged "Serial connection
// lost" and then nothing more: it is the code that runs right after that line (tray update, toast) that has to
// be kept away from it. Listeners are called from their own goroutine, notifications don't make the caller
// wait, and a panic in any of them is logged instead of ending the process

// how many state changes may wait for the listeners before new ones are dropped
const stateEventQueueSize = 32

type stateEvent struct {
	state     ConnectionState
	err       error
	consumers []func(ConnectionState, error)
}

// callSafely runs fn. A panic is logged with its stack (the log file is the only place a GUI build can say
// anything) and swallowed
func (sio *SerialIO) callSafely(what string, fn func()) {
	defer func() {
		if r := recover(); r != nil {
			sio.logger.Errorw("Recovered from a panic",
				"in", what,
				"panic", fmt.Sprint(r),
				"stack", string(debug.Stack()))
		}
	}()

	fn()
}

// notify shows a notification without making the caller wait for it
func (sio *SerialIO) notify(title string, text string) {
	go sio.callSafely("notification", func() {
		sio.deej.notifier.Notify(title, text)
	})
}

// queueStateEvent hands a state change to the goroutine that calls the listeners. It never blocks
func (sio *SerialIO) queueStateEvent(event stateEvent) {
	select {
	case sio.stateEvents <- event:
	default:
		sio.logger.Warnw("The connection state listeners are not keeping up, dropping a state change",
			"state", event.state)
	}
}

// runStateListeners calls the listeners of the state changes, one after the other, until Stop
func (sio *SerialIO) runStateListeners() {
	for {
		select {
		case <-sio.stopChannel:
			return

		case event := <-sio.stateEvents:
			for _, consumer := range event.consumers {
				consumer := consumer

				sio.callSafely("connection state listener", func() {
					consumer(event.state, event.err)
				})
			}
		}
	}
}

// RenewConnection makes the supervisor close the current connection and open a new one right away. It is
// used after the PC woke up from standby, when the old port handle can't be trusted anymore
func (sio *SerialIO) RenewConnection() {
	select {
	case sio.renewChannel <- struct{}{}:
	default:
	}
}
