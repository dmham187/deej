package deej

// the parts of SerialIO that the settings page needs (ADR-0009), kept out of serial.go to keep merges easy

// ConnectionDetails returns the connection state, the last error, the port in use (only while connected)
// and the com_port value deej currently runs with (e.g. "auto" or "COM4")
func (sio *SerialIO) ConnectionDetails() (state ConnectionState, lastErr error, port string, configured string) {
	sio.stateLock.RLock()
	defer sio.stateLock.RUnlock()

	if sio.state == StateConnected {
		port = sio.connOptions.PortName
	}

	return sio.state, sio.lastError, port, sio.configuredPort
}
