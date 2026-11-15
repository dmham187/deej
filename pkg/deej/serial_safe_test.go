package deej

import (
	"os"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestCallSafelySwallowsAPanic(t *testing.T) {
	sio, _, _ := newTestSerialIO(t, &portScript{}, 0)

	done := false
	sio.callSafely("test", func() { panic("boom") })
	sio.callSafely("test", func() { done = true })

	if !done {
		t.Fatal("a panic must not stop later calls")
	}
}

func TestPanickingStateListenerDoesNotHarmTheConnection(t *testing.T) {
	conn := newFakeConn()
	sio, _, events := newTestSerialIO(t, &portScript{results: []interface{}{conn}}, 0)

	var calls int32

	// the first call is the immediate one at registration time, on this goroutine: let that one pass
	sio.OnConnectionStateChange(func(state ConnectionState, err error) {
		if atomic.AddInt32(&calls, 1) > 1 {
			panic("tray exploded")
		}
	})

	var seen int32
	sio.OnConnectionStateChange(func(state ConnectionState, err error) {
		if state == StateConnected {
			atomic.StoreInt32(&seen, 1)
		}
	})

	if err := sio.Start(); err != nil {
		t.Fatalf("start: %v", err)
	}

	waitForState(t, sio, StateConnected)

	waitFor(t, "the second listener to hear about the connection", func() bool { return atomic.LoadInt32(&seen) == 1 })

	conn.send(t, "100\r\n")
	waitForEvent(t, events)
}

func TestStuckStateListenerDoesNotStallReconnecting(t *testing.T) {
	first, second := newFakeConn(), newFakeConn()
	script := &portScript{results: []interface{}{first, os.ErrNotExist, second}}
	sio, _, events := newTestSerialIO(t, script, 0)

	release := make(chan struct{})
	defer close(release)

	var calls int32

	// like a tray whose window is gone: after the first (immediate) call it never returns
	sio.OnConnectionStateChange(func(state ConnectionState, err error) {
		if atomic.AddInt32(&calls, 1) > 1 {
			<-release
		}
	})

	if err := sio.Start(); err != nil {
		t.Fatalf("start: %v", err)
	}

	waitForState(t, sio, StateConnected)
	first.send(t, "100\r\n")
	waitForEvent(t, events)

	first.unplug()

	// the supervisor has to carry on although the listener never comes back
	waitForState(t, sio, StateDisconnected)
	waitForState(t, sio, StateConnected)

	second.send(t, "100\r\n")
	waitForEvent(t, events)
}

// blockingNotifier never returns from Notify, like a toast that hangs
type blockingNotifier struct {
	release chan struct{}
	mu      sync.Mutex
	calls   int
}

func (n *blockingNotifier) Notify(title string, message string) {
	n.mu.Lock()
	n.calls++
	n.mu.Unlock()

	<-n.release
}

func TestHangingNotificationDoesNotStallReconnecting(t *testing.T) {
	first, second := newFakeConn(), newFakeConn()
	script := &portScript{results: []interface{}{first, second}}
	sio, _, events := newTestSerialIO(t, script, 0)

	blocker := &blockingNotifier{release: make(chan struct{})}
	defer close(blocker.release)

	sio.deej.notifier = blocker

	if err := sio.Start(); err != nil {
		t.Fatalf("start: %v", err)
	}

	waitForState(t, sio, StateConnected)
	first.send(t, "100\r\n")
	waitForEvent(t, events)

	// losing the connection shows a notification, which hangs
	first.unplug()

	waitFor(t, "the notification to be attempted", func() bool {
		blocker.mu.Lock()
		defer blocker.mu.Unlock()

		return blocker.calls > 0
	})

	waitForState(t, sio, StateConnected)

	second.send(t, "100\r\n")
	waitForEvent(t, events)
}

func TestRenewConnectionReconnectsAtOnce(t *testing.T) {
	first, second := newFakeConn(), newFakeConn()
	script := &portScript{results: []interface{}{first, second}}
	sio, _, events := newTestSerialIO(t, script, 0)

	if err := sio.Start(); err != nil {
		t.Fatalf("start: %v", err)
	}

	waitForState(t, sio, StateConnected)
	first.send(t, "100\r\n")
	waitForEvent(t, events)

	sio.RenewConnection()

	waitFor(t, "the second connection to be opened", func() bool { return script.openCount() == 2 })

	second.send(t, "100\r\n")
	waitForEvent(t, events)
}

func TestWatchClockJumpsNoticesAStandby(t *testing.T) {
	var mu sync.Mutex

	base := time.Date(2026, 11, 15, 18, 0, 0, 0, time.UTC)
	offset := time.Duration(0)
	steps := 0

	clock := func() time.Time {
		mu.Lock()
		defer mu.Unlock()

		steps++
		now := base.Add(time.Duration(steps) * 10 * time.Millisecond).Add(offset)

		// after a few normal ticks the PC "sleeps for an hour", once
		if steps == 6 {
			offset += time.Hour
			now = now.Add(time.Hour)
		}

		return now
	}

	stop := make(chan struct{})
	jumps := make(chan time.Duration, 4)

	go watchClockJumps(stop, 10*time.Millisecond, 50*time.Millisecond, clock, func(extra time.Duration) {
		jumps <- extra
	}, func(r interface{}) { t.Errorf("unexpected panic %v", r) })

	select {
	case extra := <-jumps:
		if extra < 59*time.Minute {
			t.Fatalf("expected about an hour, got %s", extra)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("the clock jump was not noticed")
	}

	close(stop)

	select {
	case extra := <-jumps:
		t.Fatalf("a second jump was reported: %s", extra)
	case <-time.After(100 * time.Millisecond):
	}
}
