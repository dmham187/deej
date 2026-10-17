package deej

import (
	"errors"
	"fmt"
	"io"
	"time"
)

// Writing to the controller (ADR-0012). The client used to be read-only. A write on a serial port can block
// (a full buffer, a device that stopped listening) and an io.ReadWriteCloser has no deadlines, so writes never
// happen on the reading path or in the supervisor: a small goroutine per connection does them

const (

	// commands waiting to be written. A handful is all there ever is (a push is three lines)
	serialWriteQueueSize = 8

	// a write that takes longer than this means the port is stuck: the connection is dropped and re-established
	defaultSerialWriteTimeout = 3 * time.Second
)

var errSerialWriteTimeout = errors.New("the controller doesn't accept data")

// serialWriter writes lines to a connection in order, one at a time, with a limit for how long one write may take
type serialWriter struct {
	conn    io.Writer
	timeout time.Duration
	queue   chan []byte
	stop    <-chan struct{}

	// receives the error that made the writer give up (at most one). After it the writer does nothing anymore
	failed chan error
}

// newSerialWriter starts the writer. It stops when stop is closed
func newSerialWriter(conn io.Writer, timeout time.Duration, stop <-chan struct{}) *serialWriter {
	if timeout <= 0 {
		timeout = defaultSerialWriteTimeout
	}

	w := &serialWriter{
		conn:    conn,
		timeout: timeout,
		queue:   make(chan []byte, serialWriteQueueSize),
		stop:    stop,
		failed:  make(chan error, 1),
	}

	go w.run()

	return w
}

// send queues a line (without line ending, CRLF is added). It never blocks: false means the queue is full,
// which only happens when the writer is stuck
func (w *serialWriter) send(line string) bool {
	select {
	case w.queue <- []byte(line + "\r\n"):
		return true
	default:
		return false
	}
}

func (w *serialWriter) fail(err error) {
	select {
	case w.failed <- err:
	default:
	}
}

func (w *serialWriter) run() {
	for {
		select {
		case <-w.stop:
			return

		case data := <-w.queue:

			// the write itself may hang for good. It runs on its own goroutine so that this one can give up;
			// closing the connection (which the supervisor does once it hears about the failure) ends it
			result := make(chan error, 1)

			go func() {
				_, err := w.conn.Write(data)
				result <- err
			}()

			timer := time.NewTimer(w.timeout)

			select {
			case err := <-result:
				timer.Stop()

				if err != nil {
					w.fail(fmt.Errorf("write: %w", err))
					return
				}

			case <-timer.C:
				w.fail(errSerialWriteTimeout)
				return

			case <-w.stop:
				timer.Stop()
				return
			}
		}
	}
}
