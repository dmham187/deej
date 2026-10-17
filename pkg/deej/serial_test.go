package deej

import (
	"errors"
	"io"
	"os"
	"sync"
	"testing"
	"time"

	"github.com/jacobsa/go-serial/serial"
	"go.uber.org/zap"
)

// fakeConn is an in-memory serial connection: whatever is written to w can be read from the conn
type fakeConn struct {
	r *io.PipeReader
	w *io.PipeWriter
}

func newFakeConn() *fakeConn {
	r, w := io.Pipe()
	return &fakeConn{r: r, w: w}
}

func (f *fakeConn) Read(p []byte) (int, error)  { return f.r.Read(p) }
func (f *fakeConn) Write(p []byte) (int, error) { return len(p), nil }
func (f *fakeConn) Close() error {
	f.r.Close()
	return f.w.Close()
}

// send makes the "controller" emit a line
func (f *fakeConn) send(t *testing.T, line string) {
	t.Helper()

	if _, err := f.w.Write([]byte(line)); err != nil {
		t.Fatalf("write to fake conn: %v", err)
	}
}

// unplug simulates yanking the cable
func (f *fakeConn) unplug() {
	f.w.CloseWithError(errors.New("device removed"))
}

type recordingNotifier struct {
	mu     sync.Mutex
	titles []string
}

func (n *recordingNotifier) Notify(title string, message string) {
	n.mu.Lock()
	defer n.mu.Unlock()
	n.titles = append(n.titles, title)
}

func (n *recordingNotifier) count() int {
	n.mu.Lock()
	defer n.mu.Unlock()
	return len(n.titles)
}

// portScript hands out the scripted results of successive open attempts
type portScript struct {
	mu      sync.Mutex
	results []interface{} // error or *fakeConn
	opens   int
}

func (p *portScript) open(serial.OpenOptions) (io.ReadWriteCloser, error) {
	p.mu.Lock()
	defer p.mu.Unlock()

	p.opens++

	if len(p.results) == 0 {
		return nil, os.ErrNotExist
	}

	next := p.results[0]
	p.results = p.results[1:]

	if err, isErr := next.(error); isErr {
		return nil, err
	}

	return next.(io.ReadWriteCloser), nil
}

func (p *portScript) openCount() int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.opens
}

func newTestSerialIO(t *testing.T, script *portScript, silence time.Duration) (*SerialIO, *recordingNotifier, chan SliderMoveEvent) {
	t.Helper()

	notifier := &recordingNotifier{}
	logger := zap.NewNop().Sugar()

	config := &CanonicalConfig{
		logger:               logger,
		NoiseReductionLevel:  "default",
		ReconnectMaxInterval: 20 * time.Millisecond,
		ConnectionTimeout:    silence,
	}
	config.ConnectionInfo.COMPort = "COM_TEST"
	config.ConnectionInfo.BaudRate = 9600

	d := &Deej{logger: logger, notifier: notifier, config: config}

	sio, err := NewSerialIO(d, logger)
	if err != nil {
		t.Fatalf("create serial io: %v", err)
	}

	sio.openPort = script.open
	sio.backoffInitial = 2 * time.Millisecond
	sio.backoffMax = 20 * time.Millisecond
	sio.silenceTimeout = silence
	d.serial = sio

	// drain slider events into a buffered channel so the reader never blocks
	events := make(chan SliderMoveEvent, 100)
	consumer := sio.SubscribeToSliderMoveEvents()

	go func() {
		for event := range consumer {
			events <- event
		}
	}()

	t.Cleanup(sio.Stop)

	return sio, notifier, events
}

func waitForState(t *testing.T, sio *SerialIO, want ConnectionState) {
	t.Helper()

	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if state, _ := sio.ConnectionStatus(); state == want {
			return
		}

		time.Sleep(time.Millisecond)
	}

	state, _ := sio.ConnectionStatus()
	t.Fatalf("timed out waiting for state %s, still %s", want, state)
}

func waitForEvent(t *testing.T, events chan SliderMoveEvent) SliderMoveEvent {
	t.Helper()

	select {
	case event := <-events:
		return event
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for slider move event")
		return SliderMoveEvent{}
	}
}

func TestConnectsAndReadsSliders(t *testing.T) {
	conn := newFakeConn()
	sio, _, events := newTestSerialIO(t, &portScript{results: []interface{}{conn}}, 0)

	if err := sio.Start(); err != nil {
		t.Fatalf("start: %v", err)
	}

	waitForState(t, sio, StateConnected)
	conn.send(t, "1023|0\r\n")

	first := waitForEvent(t, events)
	second := waitForEvent(t, events)

	if first.SliderID != 0 || first.PercentValue != 1 || second.SliderID != 1 || second.PercentValue != 0 {
		t.Fatalf("unexpected events: %+v %+v", first, second)
	}
}

func TestReconnectsAfterConnectionLoss(t *testing.T) {
	first, second := newFakeConn(), newFakeConn()
	script := &portScript{results: []interface{}{first, os.ErrNotExist, os.ErrNotExist, second}}
	sio, notifier, events := newTestSerialIO(t, script, 0)

	if err := sio.Start(); err != nil {
		t.Fatalf("start: %v", err)
	}

	waitForState(t, sio, StateConnected)
	first.send(t, "512\r\n")
	waitForEvent(t, events)

	first.unplug()
	waitForState(t, sio, StateDisconnected)
	waitForState(t, sio, StateConnected)

	// same value as before: only a resync after reconnecting makes it show up again
	second.send(t, "512\r\n")
	event := waitForEvent(t, events)

	if event.SliderID != 0 {
		t.Fatalf("unexpected event after reconnect: %+v", event)
	}

	// exactly one "lost" and one "reconnected" notification, despite two failed attempts in between
	deadline := time.Now().Add(time.Second)
	for notifier.count() < 2 && time.Now().Before(deadline) {
		time.Sleep(time.Millisecond)
	}

	time.Sleep(20 * time.Millisecond)

	if got := notifier.count(); got != 2 {
		t.Fatalf("expected 2 notifications, got %d (%v)", got, notifier.titles)
	}
}

func TestKeepsRetryingWhenControllerIsMissingAtStart(t *testing.T) {
	conn := newFakeConn()
	script := &portScript{results: []interface{}{os.ErrNotExist, os.ErrPermission, os.ErrNotExist, conn}}
	sio, notifier, events := newTestSerialIO(t, script, 0)

	if err := sio.Start(); err != nil {
		t.Fatalf("start: %v", err)
	}

	waitForState(t, sio, StateConnected)
	conn.send(t, "100\r\n")
	waitForEvent(t, events)

	if got := notifier.count(); got != 1 {
		t.Fatalf("expected a single notification for the initial outage, got %d", got)
	}
}

func TestSilentConnectionIsRenewed(t *testing.T) {
	silent, healthy := newFakeConn(), newFakeConn()
	script := &portScript{results: []interface{}{silent, healthy}}
	sio, _, events := newTestSerialIO(t, script, 50*time.Millisecond)

	if err := sio.Start(); err != nil {
		t.Fatalf("start: %v", err)
	}

	deadline := time.Now().Add(2 * time.Second)
	for script.openCount() < 2 && time.Now().Before(deadline) {
		time.Sleep(time.Millisecond)
	}

	if script.openCount() < 2 {
		t.Fatal("silent connection was never renewed")
	}

	waitForState(t, sio, StateConnected)
	healthy.send(t, "300\r\n")
	waitForEvent(t, events)
}

func TestStopReturnsPromptlyInEveryState(t *testing.T) {
	cases := map[string][]interface{}{
		"connected":    {newFakeConn()},
		"disconnected": {os.ErrNotExist, os.ErrNotExist, os.ErrNotExist, os.ErrNotExist},
	}

	for name, results := range cases {
		results := results

		t.Run(name, func(t *testing.T) {
			sio, _, _ := newTestSerialIO(t, &portScript{results: results}, 0)

			if err := sio.Start(); err != nil {
				t.Fatalf("start: %v", err)
			}

			time.Sleep(10 * time.Millisecond)

			stopped := make(chan struct{})
			go func() {
				sio.Stop()
				close(stopped)
			}()

			select {
			case <-stopped:
			case <-time.After(time.Second):
				t.Fatal("Stop did not return")
			}
		})
	}
}

func TestStartTwiceFails(t *testing.T) {
	sio, _, _ := newTestSerialIO(t, &portScript{}, 0)

	if err := sio.Start(); err != nil {
		t.Fatalf("first start: %v", err)
	}

	if err := sio.Start(); err == nil {
		t.Fatal("expected an error on second start")
	}
}

func TestNextBackoff(t *testing.T) {
	max := 10 * time.Second

	want := []time.Duration{2 * time.Second, 4 * time.Second, 8 * time.Second, 10 * time.Second, 10 * time.Second}
	current := time.Second

	for i, expected := range want {
		current = nextBackoff(current, max)
		if current != expected {
			t.Fatalf("step %d: got %s, want %s", i, current, expected)
		}
	}
}
