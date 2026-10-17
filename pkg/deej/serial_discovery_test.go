package deej

import (
	"bufio"
	"errors"
	"io"
	"os"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jacobsa/go-serial/serial"
)

func TestParseUSBIDs(t *testing.T) {
	ids, invalid := parseUSBIDs([]string{"10c4:ea60", " 303A:* ", "nonsense", "1234", "12:34:56", "ZZZZ:0001", "0403:"})

	if len(ids) != 2 || ids[0] != (usbID{vid: "10C4", pid: "EA60"}) || ids[1] != (usbID{vid: "303A"}) {
		t.Fatalf("unexpected ids: %+v", ids)
	}

	if len(invalid) != 5 {
		t.Fatalf("expected 5 invalid entries, got %v", invalid)
	}
}

func TestDefaultUSBIDsAreValid(t *testing.T) {
	ids, invalid := parseUSBIDs(defaultUSBIDs)

	if len(invalid) != 0 || len(ids) != len(defaultUSBIDs) {
		t.Fatalf("default ids must all parse, invalid: %v", invalid)
	}
}

func TestIsAutoPort(t *testing.T) {
	for _, value := range []string{"auto", "AUTO", " Auto ", ""} {
		if !isAutoPort(value) {
			t.Errorf("%q should mean auto", value)
		}
	}

	for _, value := range []string{"COM4", "/dev/ttyACM0"} {
		if isAutoPort(value) {
			t.Errorf("%q should be a fixed port", value)
		}
	}
}

func TestRankCandidates(t *testing.T) {
	ports := []PortInfo{
		{Name: "COM1"}, // built-in port, not USB
		{Name: "COM3", IsUSB: true, VID: "0403", PID: "6001"},
		{Name: "COM5", IsUSB: true, VID: "303a", PID: "1001"},
		{Name: "COM6", IsUSB: true, VID: "046D", PID: "C52B"}, // some mouse receiver
		{Name: "COM9", IsUSB: true, VID: "10C4", PID: "EA60"},
		{Name: "COM10", IsUSB: true, VID: "10C4", PID: "EA71"}, // same vendor, different product
	}

	ids, _ := parseUSBIDs(defaultUSBIDs)

	names := func(ports []PortInfo) []string {
		result := []string{}
		for _, port := range ports {
			result = append(result, port.Name)
		}

		return result
	}

	got := names(rankCandidates(ports, ids, ""))
	want := []string{"COM3", "COM5", "COM9"}

	if len(got) != len(want) {
		t.Fatalf("got %v, want %v", got, want)
	}

	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("got %v, want %v", got, want)
		}
	}

	// the port that worked last time goes first, even if its IDs wouldn't match
	got = names(rankCandidates(ports, ids, "com6"))
	if len(got) != 4 || got[0] != "COM6" {
		t.Fatalf("last good port should come first, got %v", got)
	}

	// ... but only while it still exists
	got = names(rankCandidates(ports, ids, "COM42"))
	if len(got) != 3 {
		t.Fatalf("vanished last good port must not appear, got %v", got)
	}
}

func TestProbeAcceptsDeejStreamAndReplaysData(t *testing.T) {
	conn := newFakeConn()

	go func() {
		conn.w.Write([]byte("garbage\r\n"))
		for _, line := range []string{"10|20\r\n", "11|21\r\n", "12|22\r\n", "13|23\r\n"} {
			conn.w.Write([]byte(line))
		}
	}()

	verified, ok := probe(conn, 3, time.Second)
	if !ok {
		t.Fatal("expected the stream to be accepted")
	}

	// whatever was buffered while probing must still be readable
	line, err := bufio.NewReader(verified).ReadString('\n')
	if err != nil || line != "13|23\r\n" {
		t.Fatalf("expected the unread line to be replayed, got %q (%v)", line, err)
	}
}

func TestProbeRejectsOtherDevices(t *testing.T) {
	cases := map[string]func(c *fakeConn){
		"silent": func(c *fakeConn) {},
		"chatty but not deej": func(c *fakeConn) {
			for i := 0; i < 20; i++ {
				c.w.Write([]byte("AT+OK\r\n"))
			}
		},
		"fails right away": func(c *fakeConn) { c.unplug() },
	}

	for name, behave := range cases {
		behave := behave

		t.Run(name, func(t *testing.T) {
			conn := newFakeConn()
			go behave(conn)

			if _, ok := probe(conn, 3, 100*time.Millisecond); ok {
				t.Fatal("device must be rejected")
			}

			if _, err := conn.r.Read(make([]byte, 1)); err == nil {
				t.Fatal("rejected port must be closed")
			}
		})
	}
}

// portBank is a set of fake serial ports with a changeable device list
type portBank struct {
	mu     sync.Mutex
	list   []PortInfo
	conns  map[string]*fakeConn
	opened map[string]int
	closed map[string]*int32
}

func newPortBank() *portBank {
	return &portBank{
		conns:  map[string]*fakeConn{},
		opened: map[string]int{},
		closed: map[string]*int32{},
	}
}

func (b *portBank) add(info PortInfo, behave func(c *fakeConn)) {
	b.mu.Lock()
	defer b.mu.Unlock()

	b.list = append(b.list, info)
	b.conns[info.Name] = nil

	if behave != nil {
		conn := newFakeConn()
		b.conns[info.Name] = conn
		go behave(conn)
	}
}

func (b *portBank) remove(name string) {
	b.mu.Lock()
	defer b.mu.Unlock()

	kept := []PortInfo{}
	for _, info := range b.list {
		if info.Name != name {
			kept = append(kept, info)
		}
	}

	b.list = kept
}

func (b *portBank) listPorts() ([]PortInfo, error) {
	b.mu.Lock()
	defer b.mu.Unlock()

	return append([]PortInfo{}, b.list...), nil
}

func (b *portBank) open(options serial.OpenOptions) (io.ReadWriteCloser, error) {
	b.mu.Lock()
	defer b.mu.Unlock()

	conn, exists := b.conns[options.PortName]
	if !exists {
		return nil, os.ErrNotExist
	}

	b.opened[options.PortName]++

	if conn == nil {
		return nil, os.ErrPermission
	}

	return conn, nil
}

func (b *portBank) openCount(name string) int {
	b.mu.Lock()
	defer b.mu.Unlock()

	return b.opened[name]
}

// streaming makes a device that sends valid deej lines until its connection is closed
func streaming(line string) func(c *fakeConn) {
	return func(c *fakeConn) {
		for {
			if _, err := c.w.Write([]byte(line)); err != nil {
				return
			}

			time.Sleep(2 * time.Millisecond)
		}
	}
}

func newAutoSerialIO(t *testing.T, bank *portBank) (*SerialIO, *recordingNotifier, chan SliderMoveEvent) {
	t.Helper()

	sio, notifier, events := newTestSerialIO(t, &portScript{}, 0)

	sio.deej.config.ConnectionInfo.COMPort = "auto"
	sio.openPort = bank.open
	sio.listPorts = bank.listPorts
	sio.probeTimeout = 100 * time.Millisecond

	return sio, notifier, events
}

func TestAutoDetectionPicksTheDeejController(t *testing.T) {
	bank := newPortBank()
	bank.add(PortInfo{Name: "COM1"}, streaming("1\r\n"))                                          // not USB: never touched
	bank.add(PortInfo{Name: "COM3", IsUSB: true, VID: "0403", PID: "6001"}, func(c *fakeConn) {}) // USB serial, but silent
	bank.add(PortInfo{Name: "COM5", IsUSB: true, VID: "303A", PID: "1001"}, streaming("512|0\r\n"))

	sio, _, events := newAutoSerialIO(t, bank)

	if err := sio.Start(); err != nil {
		t.Fatalf("start: %v", err)
	}

	waitForState(t, sio, StateConnected)

	first := waitForEvent(t, events)
	second := waitForEvent(t, events)

	if first.SliderID != 0 || second.SliderID != 1 {
		t.Fatalf("unexpected events: %+v %+v", first, second)
	}

	if bank.openCount("COM1") != 0 {
		t.Fatal("non-USB port must not be probed")
	}

	if sio.currentPortName() != "COM5" {
		t.Fatalf("connected to %q, want COM5", sio.currentPortName())
	}
}

func TestAutoDetectionWaitsForControllerToAppear(t *testing.T) {
	bank := newPortBank()
	bank.add(PortInfo{Name: "COM3", IsUSB: true, VID: "0403", PID: "6001"}, func(c *fakeConn) {})

	sio, notifier, events := newAutoSerialIO(t, bank)

	if err := sio.Start(); err != nil {
		t.Fatalf("start: %v", err)
	}

	// nothing to find yet: stays disconnected, reports why, and doesn't quit
	deadline := time.Now().Add(2 * time.Second)
	for {
		state, err := sio.ConnectionStatus()
		if state == StateDisconnected && errors.Is(err, errNoControllerFound) {
			break
		}

		if time.Now().After(deadline) {
			t.Fatalf("expected disconnected with errNoControllerFound, got %s / %v", state, err)
		}

		time.Sleep(time.Millisecond)
	}

	bank.add(PortInfo{Name: "COM8", IsUSB: true, VID: "303A", PID: "1001"}, streaming("700\r\n"))

	waitForState(t, sio, StateConnected)
	waitForEvent(t, events)

	if got := notifier.count(); got != 1 {
		t.Fatalf("expected one notification for the whole search, got %d", got)
	}
}

func TestAutoDetectionRetriesLastPortFirstAfterReplug(t *testing.T) {
	bank := newPortBank()
	bank.add(PortInfo{Name: "COM5", IsUSB: true, VID: "303A", PID: "1001"}, streaming("512\r\n"))

	sio, _, events := newAutoSerialIO(t, bank)

	if err := sio.Start(); err != nil {
		t.Fatalf("start: %v", err)
	}

	waitForState(t, sio, StateConnected)
	waitForEvent(t, events)

	// the controller reappears on another port after the cable was pulled
	bank.mu.Lock()
	old := bank.conns["COM5"]
	bank.mu.Unlock()

	bank.remove("COM5")
	bank.add(PortInfo{Name: "COM6", IsUSB: true, VID: "303A", PID: "1001"}, streaming("512\r\n"))
	old.unplug()

	deadline := time.Now().Add(2 * time.Second)
	for sio.currentPortName() != "COM6" {
		if time.Now().After(deadline) {
			t.Fatalf("never moved over to COM6, still %q", sio.currentPortName())
		}

		time.Sleep(time.Millisecond)
	}

	waitForState(t, sio, StateConnected)
	waitForEvent(t, events)
}

func TestAutoSettingDoesNotTriggerRenewal(t *testing.T) {
	bank := newPortBank()
	bank.add(PortInfo{Name: "COM5", IsUSB: true, VID: "303A", PID: "1001"}, streaming("512\r\n"))

	sio, _, _ := newAutoSerialIO(t, bank)

	if err := sio.Start(); err != nil {
		t.Fatalf("start: %v", err)
	}

	waitForState(t, sio, StateConnected)

	if sio.connectionParamsChanged() {
		t.Fatal("an unchanged com_port: auto must not look like a parameter change")
	}

	sio.deej.config.ConnectionInfo.COMPort = "COM9"

	if !sio.connectionParamsChanged() {
		t.Fatal("switching from auto to a fixed port must renew the connection")
	}

	sio.deej.config.ConnectionInfo.COMPort = "auto"
	atomic.StoreInt32(&sio.resyncRequested, 0)
}

func (sio *SerialIO) currentPortName() string {
	sio.stateLock.RLock()
	defer sio.stateLock.RUnlock()

	return sio.connOptions.PortName
}
