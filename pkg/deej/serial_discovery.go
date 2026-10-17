package deej

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"strconv"
	"strings"
	"time"

	"github.com/jacobsa/go-serial/serial"
	"go.bug.st/serial/enumerator"
	"go.uber.org/zap"
)

const (

	// the com_port value that makes deej look for the controller by itself
	autoPortName = "auto"

	// how many well-formed lines a port has to produce before we accept it as our controller
	probeValidLines = 3

	// how long we wait for those lines before giving up on a port
	defaultProbeTimeout = 3 * time.Second
)

// errNoControllerFound is returned when auto-detection finds no port that behaves like a deej controller
var errNoControllerFound = errors.New("no deej controller found on any serial port")

// usbID identifies a USB device by vendor and product ID. An empty product ID matches any product
type usbID struct {
	vid string
	pid string
}

// defaultUSBIDs lists USB-to-serial chips and native USB ports commonly found on deej controllers
var defaultUSBIDs = []string{
	"303A:*",    // Espressif native USB (ESP32-C3/S2/S3 USB-Serial/JTAG or CDC)
	"10C4:EA60", // Silicon Labs CP210x (many ESP32 dev boards)
	"1A86:*",    // WCH CH340/CH341 (many ESP and Nano clones)
	"0403:6001", // FTDI FT232
	"2341:*",    // Arduino
	"2A03:*",    // Arduino.org
}

// PortInfo is the subset of port details auto-detection cares about
type PortInfo struct {
	Name  string
	IsUSB bool
	VID   string
	PID   string
}

// listSerialPorts enumerates the serial ports currently known to the operating system
func listSerialPorts() ([]PortInfo, error) {
	details, err := enumerator.GetDetailedPortsList()
	if err != nil {
		return nil, fmt.Errorf("enumerate serial ports: %w", err)
	}

	ports := make([]PortInfo, 0, len(details))
	for _, detail := range details {
		ports = append(ports, PortInfo{
			Name:  detail.Name,
			IsUSB: detail.IsUSB,
			VID:   detail.VID,
			PID:   detail.PID,
		})
	}

	return ports, nil
}

// parseUSBIDs turns entries like "10C4:EA60" or "303A:*" into usbIDs. Malformed entries are returned separately
func parseUSBIDs(entries []string) (ids []usbID, invalid []string) {
	for _, entry := range entries {
		parts := strings.Split(strings.TrimSpace(entry), ":")

		if len(parts) != 2 || !isHex(parts[0]) || (parts[1] != "*" && !isHex(parts[1])) {
			invalid = append(invalid, entry)
			continue
		}

		id := usbID{vid: strings.ToUpper(parts[0])}
		if parts[1] != "*" {
			id.pid = strings.ToUpper(parts[1])
		}

		ids = append(ids, id)
	}

	return ids, invalid
}

func isHex(s string) bool {
	if s == "" {
		return false
	}

	_, err := strconv.ParseUint(s, 16, 32)
	return err == nil
}

func (id usbID) matches(port PortInfo) bool {
	if !port.IsUSB || !strings.EqualFold(port.VID, id.vid) {
		return false
	}

	return id.pid == "" || strings.EqualFold(port.PID, id.pid)
}

// rankCandidates returns the ports worth probing, best first: the port that worked last time (if it
// is still there), then every USB port matching one of the IDs, in the order the system listed them
func rankCandidates(ports []PortInfo, ids []usbID, lastGood string) []PortInfo {
	candidates := []PortInfo{}

	for _, port := range ports {
		if lastGood != "" && strings.EqualFold(port.Name, lastGood) {
			candidates = append([]PortInfo{port}, candidates...)
			continue
		}

		for _, id := range ids {
			if id.matches(port) {
				candidates = append(candidates, port)
				break
			}
		}
	}

	return candidates
}

// isAutoPort tells whether the configured com_port asks for auto-detection
func isAutoPort(configured string) bool {
	configured = strings.TrimSpace(configured)
	return configured == "" || strings.EqualFold(configured, autoPortName)
}

// discover finds the controller among the serial ports and returns it opened and ready to read from.
// The port that worked last time is used without verification (a silent controller is then caught by
// the silence timeout), every other candidate has to prove itself by streaming valid deej lines
func (sio *SerialIO) discover(base serial.OpenOptions) (io.ReadWriteCloser, string, error) {
	ports, err := sio.listPorts()
	if err != nil {
		return nil, "", err
	}

	ids, invalid := parseUSBIDs(sio.usbIDEntries())
	if len(invalid) > 0 {
		sio.logger.Warnw("Ignoring malformed usb_ids entries", "entries", invalid)
	}

	candidates := rankCandidates(ports, ids, sio.lastGoodPort)
	sio.logger.Debugw("Looking for controller", "ports", len(ports), "candidates", len(candidates))

	for _, candidate := range candidates {
		options := base
		options.PortName = candidate.Name

		conn, err := sio.openPort(options)
		if err != nil {
			sio.logger.Debugw("Can't open candidate port", "port", candidate.Name, "error", err)
			continue
		}

		if strings.EqualFold(candidate.Name, sio.lastGoodPort) {
			return conn, candidate.Name, nil
		}

		verified, ok := probe(conn, probeValidLines, sio.probeTimeout)
		if !ok {
			sio.logger.Debugw("Candidate port doesn't speak the deej protocol", "port", candidate.Name)
			continue
		}

		sio.logger.Infow("Found controller", "port", candidate.Name, "vid", candidate.VID, "pid", candidate.PID)
		return verified, candidate.Name, nil
	}

	return nil, "", errNoControllerFound
}

func (sio *SerialIO) usbIDEntries() []string {
	if len(sio.deej.config.USBIDs) > 0 {
		return sio.deej.config.USBIDs
	}

	return defaultUSBIDs
}

// probe reads from a freshly opened port until it saw enough valid deej lines. On success it returns a
// connection that replays what was read, so the caller loses no data. On failure the port is closed
func probe(conn io.ReadWriteCloser, validLines int, timeout time.Duration) (io.ReadWriteCloser, bool) {
	reader := bufio.NewReader(conn)
	result := make(chan bool, 1)

	// the status lines ("!info|hello|...") read on the way, for the session to replay. Only touched by the
	// goroutine below until it reports its result
	var statusLines []string

	go func() {
		valid := 0

		for {
			line, err := reader.ReadString('\n')
			if err != nil {

				// idle reads are reported as "no progress" on some platforms, they aren't a failure
				if errors.Is(err, io.ErrNoProgress) {
					continue
				}

				result <- false
				return
			}

			if strings.HasPrefix(line, "!") && len(statusLines) < probeReplayLines {
				statusLines = append(statusLines, line)
			}

			if expectedLinePattern.MatchString(line) {
				valid++
				if valid >= validLines {
					result <- true
					return
				}
			}
		}
	}()

	select {
	case ok := <-result:
		if ok {
			return &bufferedConn{ReadWriteCloser: conn, reader: reader, statusLines: statusLines}, true
		}

	case <-time.After(timeout):
	}

	// closing unblocks the reader goroutine, which then exits on its own
	conn.Close()
	return nil, false
}

// bufferedConn reads through the bufio.Reader that probing used, so buffered bytes aren't lost
type bufferedConn struct {
	io.ReadWriteCloser
	reader *bufio.Reader

	// the status lines that probing consumed (see replayProbeMessages)
	statusLines []string
}

// probeReplayLines is how many status lines of a probe are kept. A controller says a few things at connect time
const probeReplayLines = 16

// replayProbeMessages hands the status lines that discovery read while verifying the port (the firmware's
// "!info|hello" and "!info|boot", which carry its version and why it restarted) to the session, as if it
// had read them itself. A connection that wasn't probed has none
func (sio *SerialIO) replayProbeMessages(logger *zap.SugaredLogger, conn io.ReadWriteCloser) {
	probed, ok := conn.(*bufferedConn)
	if !ok {
		return
	}

	lines := probed.statusLines
	probed.statusLines = nil

	for _, line := range lines {
		sio.handleFirmwareMessage(logger, line)
	}
}

func (b *bufferedConn) Read(p []byte) (int, error) {
	return b.reader.Read(p)
}
