package gui

import (
	"crypto/rand"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"io/fs"
	"net"
	"net/http"
	"path"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"go.uber.org/zap"
)

const (
	tokenHeader = "X-Deej-Token"

	maxBodyBytes = 1 << 20

	heartbeatInterval = 15 * time.Second

	// live slider values are sent at most this often
	sliderInterval = 50 * time.Millisecond
)

// server is one run of the settings web server: from the click on "Settings..." until it is stopped
type server struct {
	backend Backend
	logger  *zap.SugaredLogger
	store   *configStore
	web     fs.FS

	token    string
	listener net.Listener
	port     int
	http     *http.Server
	hub      *hub
	routes   map[string]map[string]handler

	idleTimeout time.Duration

	// unix nanoseconds of the last request that counts as use
	lastActivity int64

	stopOnce sync.Once
	stopCh   chan struct{}
	doneCh   chan struct{}

	// called once when the server has stopped by itself or on request
	onStopped func()

	unsubscribe func()

	pumpLock sync.Mutex
	pumpStop chan struct{}
}

type serverOptions struct {
	Backend     Backend
	Logger      *zap.SugaredLogger
	WriteFile   func(path string, data []byte) error
	IdleTimeout time.Duration
	OnStopped   func()
}

func newToken() (string, error) {
	raw := make([]byte, 32)
	if _, err := rand.Read(raw); err != nil {
		return "", fmt.Errorf("generate token: %w", err)
	}

	return hex.EncodeToString(raw), nil
}

// newServer binds a free port on the loopback interface. Nothing is served until start
func newServer(opts serverOptions) (*server, error) {
	token, err := newToken()
	if err != nil {
		return nil, err
	}

	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return nil, fmt.Errorf("listen: %w", err)
	}

	web, err := webFS()
	if err != nil {
		listener.Close()
		return nil, err
	}

	s := &server{
		backend:     opts.Backend,
		logger:      opts.Logger,
		web:         web,
		token:       token,
		listener:    listener,
		port:        listener.Addr().(*net.TCPAddr).Port,
		idleTimeout: opts.IdleTimeout,
		stopCh:      make(chan struct{}),
		doneCh:      make(chan struct{}),
		onStopped:   opts.OnStopped,
	}

	s.store = &configStore{
		path:          opts.Backend.Info().ConfigPath,
		writeFile:     opts.WriteFile,
		noteSelfWrite: opts.Backend.NoteSelfWrite,
		controller:    opts.Backend.Controller,
	}

	s.hub = newHub(func(bool) { s.reconcilePump() })
	s.routes = s.apiRoutes()
	s.touch()

	s.http = &http.Server{
		Handler:           s,
		ReadHeaderTimeout: 10 * time.Second,
		ReadTimeout:       30 * time.Second,
		IdleTimeout:       2 * time.Minute,
	}

	return s, nil
}

// start begins serving and watching for idleness
func (s *server) start() {
	s.unsubscribe = s.backend.Subscribe(s.onBackendEvent)

	go func() {
		defer close(s.doneCh)

		if err := s.http.Serve(s.listener); err != nil && err != http.ErrServerClosed {
			s.logger.Warnw("Settings server stopped unexpectedly", "error", err)
		}
	}()

	go s.watchIdle()
}

// stop shuts the server down: no more listener, all event streams closed. It is safe to call repeatedly
func (s *server) stop() {
	s.stopOnce.Do(func() {
		close(s.stopCh)

		if s.unsubscribe != nil {
			s.unsubscribe()
		}

		s.stopPump()
		s.http.Close()

		if s.onStopped != nil {
			s.onStopped()
		}
	})
}

func (s *server) stopped() <-chan struct{} {
	return s.stopCh
}

func (s *server) url() string {
	return fmt.Sprintf("http://127.0.0.1:%d/?token=%s", s.port, s.token)
}

func (s *server) touch() {
	atomic.StoreInt64(&s.lastActivity, time.Now().UnixNano())
}

func (s *server) idleFor() time.Duration {
	return time.Since(time.Unix(0, atomic.LoadInt64(&s.lastActivity)))
}

func (s *server) watchIdle() {
	if s.idleTimeout <= 0 {
		return
	}

	interval := s.idleTimeout / 20
	if interval < 5*time.Millisecond {
		interval = 5 * time.Millisecond
	}

	if interval > 30*time.Second {
		interval = 30 * time.Second
	}

	ticker := time.NewTicker(interval)
	defer ticker.Stop()

	for {
		select {
		case <-s.stopCh:
			return

		case <-ticker.C:
			if s.idleFor() >= s.idleTimeout {
				s.logger.Infow("Settings page idle, stopping the settings server", "idle", s.idleTimeout)
				s.stop()

				return
			}
		}
	}
}

// ---- security ----

func (s *server) allowedHosts() []string {
	return []string{
		fmt.Sprintf("127.0.0.1:%d", s.port),
		fmt.Sprintf("localhost:%d", s.port),
	}
}

func (s *server) hostAllowed(host string) bool {
	for _, allowed := range s.allowedHosts() {
		if strings.EqualFold(host, allowed) {
			return true
		}
	}

	return false
}

func (s *server) originAllowed(origin string) bool {
	for _, host := range s.allowedHosts() {
		if strings.EqualFold(origin, "http://"+host) {
			return true
		}
	}

	return false
}

func (s *server) tokenValid(r *http.Request) bool {
	given := r.Header.Get(tokenHeader)
	if given == "" {
		given = r.URL.Query().Get("token")
	}

	return subtle.ConstantTimeCompare([]byte(given), []byte(s.token)) == 1
}

func isMutating(method string) bool {
	return method != http.MethodGet && method != http.MethodHead && method != http.MethodOptions
}

// ServeHTTP applies the checks of ADR-0004 to every request, then dispatches
func (s *server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	h := w.Header()
	h.Set("Cache-Control", "no-store")
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("Referrer-Policy", "no-referrer")
	h.Set("X-Frame-Options", "DENY")
	h.Set("Content-Security-Policy", "default-src 'none'; script-src 'self'; style-src 'self'; img-src 'self' data:; "+
		"connect-src 'self'; base-uri 'none'; form-action 'none'; frame-ancestors 'none'")

	// DNS rebinding: a foreign name pointing at 127.0.0.1 carries a foreign Host header
	if !s.hostAllowed(r.Host) {
		writeError(w, newAPIError(http.StatusForbidden, CodeBadHost, "Unexpected Host header."))
		return
	}

	// browsers tell us when another site caused the request
	if site := r.Header.Get("Sec-Fetch-Site"); site != "" && site != "same-origin" && site != "none" {
		writeError(w, newAPIError(http.StatusForbidden, CodeBadOrigin, "Cross-site requests are not allowed."))
		return
	}

	if isMutating(r.Method) {
		if origin := r.Header.Get("Origin"); origin != "" && !s.originAllowed(origin) {
			writeError(w, newAPIError(http.StatusForbidden, CodeBadOrigin, "Unexpected Origin header."))
			return
		}
	}

	if !strings.HasPrefix(r.URL.Path, "/api/") {
		s.serveStatic(w, r)
		return
	}

	if !s.tokenValid(r) {
		writeError(w, newAPIError(http.StatusForbidden, CodeBadToken, "Missing or wrong token. Open the settings from deej's tray menu."))
		return
	}

	if isMutating(r.Method) && !strings.HasPrefix(r.Header.Get("Content-Type"), "application/json") {
		writeError(w, newAPIError(http.StatusUnsupportedMediaType, CodeUnsupportedMediaType, "Requests must be application/json."))
		return
	}

	r.Body = http.MaxBytesReader(w, r.Body, maxBodyBytes)

	s.touch()
	s.routeAPI(w, r)
}

// ---- static files ----

var contentTypes = map[string]string{
	".html": "text/html; charset=utf-8",
	".css":  "text/css; charset=utf-8",
	".js":   "text/javascript; charset=utf-8",
	".json": "application/json; charset=utf-8",
	".svg":  "image/svg+xml",
	".png":  "image/png",
	".ico":  "image/x-icon",
}

func (s *server) serveStatic(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		writeError(w, newAPIError(http.StatusMethodNotAllowed, CodeMethodNotAllowed, "Method not allowed."))
		return
	}

	name := path.Clean("/" + r.URL.Path)

	if name == "/" {
		if !s.tokenValid(r) {
			w.Header().Set("Content-Type", "text/plain; charset=utf-8")
			w.WriteHeader(http.StatusForbidden)
			io.WriteString(w, "Open the settings from deej's tray icon (Settings...).\n")

			return
		}

		name = "/index.html"
		s.touch()
	}

	data, err := fs.ReadFile(s.web, strings.TrimPrefix(name, "/"))
	if err != nil || name == "/index.html" && r.URL.Path != "/" {
		writeError(w, newAPIError(http.StatusNotFound, CodeNotFound, "Not found."))
		return
	}

	if contentType, ok := contentTypes[path.Ext(name)]; ok {
		w.Header().Set("Content-Type", contentType)
	}

	w.Write(data)
}

// ---- JSON helpers ----

func writeJSON(w http.ResponseWriter, status int, v interface{}) {
	body, err := json.Marshal(v)
	if err != nil {
		http.Error(w, "internal error", http.StatusInternalServerError)
		return
	}

	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	w.Write(body)
}

type errorBody struct {
	Error struct {
		Code    string       `json:"code"`
		Message string       `json:"message"`
		Fields  []FieldError `json:"fields,omitempty"`
	} `json:"error"`
}

func writeError(w http.ResponseWriter, err error) {
	apiErr, ok := err.(*apiError)
	if !ok {
		apiErr = newAPIError(http.StatusInternalServerError, CodeInternal, "%v", err)
	}

	var body errorBody
	body.Error.Code = apiErr.Code
	body.Error.Message = apiErr.Message
	body.Error.Fields = apiErr.Fields

	writeJSON(w, apiErr.Status, body)
}

func decodeBody(r *http.Request, v interface{}) error {
	if err := json.NewDecoder(r.Body).Decode(v); err != nil {
		return newAPIError(http.StatusBadRequest, CodeBadRequest, "The request body is not valid JSON: %v", err)
	}

	return nil
}

// ---- API ----

type handler func(w http.ResponseWriter, r *http.Request)

// apiRoutes maps path and method to the handler. It is built once per server
func (s *server) apiRoutes() map[string]map[string]handler {
	return map[string]map[string]handler{
		"/api/info":               {http.MethodGet: s.handleInfo},
		"/api/settings":           {http.MethodGet: s.handleGetSettings, http.MethodPut: s.handlePutSettings},
		"/api/targets":            {http.MethodGet: s.handleTargets},
		"/api/targets/refresh":    {http.MethodPost: s.handleRefreshTargets},
		"/api/ports":              {http.MethodGet: s.handlePorts},
		"/api/connection":         {http.MethodGet: s.handleConnection},
		"/api/controller":         {http.MethodGet: s.handleController},
		"/api/autostart":          {http.MethodGet: s.handleGetAutostart, http.MethodPut: s.handlePutAutostart},
		"/api/calibration":        {http.MethodGet: s.handleCalibration},
		"/api/calibration/start":  {http.MethodPost: s.handleCalibrationStart},
		"/api/calibration/cancel": {http.MethodPost: s.handleCalibrationCancel},
		"/api/calibration/reset":  {http.MethodPost: s.handleCalibrationReset},
		"/api/events":             {http.MethodGet: s.handleEvents},
		"/api/ping":               {http.MethodPost: func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(http.StatusNoContent) }},
	}
}

func (s *server) routeAPI(w http.ResponseWriter, r *http.Request) {
	methods, ok := s.routes[strings.TrimSuffix(r.URL.Path, "/")]
	if !ok {
		writeError(w, newAPIError(http.StatusNotFound, CodeNotFound, "Unknown API endpoint."))
		return
	}

	h, ok := methods[r.Method]
	if !ok {
		writeError(w, newAPIError(http.StatusMethodNotAllowed, CodeMethodNotAllowed, "Method not allowed."))
		return
	}

	h(w, r)
}

func (s *server) handleInfo(w http.ResponseWriter, r *http.Request) {
	info := s.backend.Info()
	_, exists, _ := s.store.read()

	if info.DefaultUSBIDs == nil {
		info.DefaultUSBIDs = []string{}
	}

	writeJSON(w, http.StatusOK, struct {
		Info
		ConfigExists       bool `json:"config_exists"`
		IdleTimeoutSeconds int  `json:"idle_timeout_seconds"`
	}{info, exists, int(s.idleTimeout / time.Second)})
}

type settingsResponse struct {
	Settings   Settings `json:"settings"`
	Revision   string   `json:"revision"`
	Exists     bool     `json:"exists"`
	ConfigPath string   `json:"config_path"`
}

func (s *server) handleGetSettings(w http.ResponseWriter, r *http.Request) {
	settings, revision, exists, err := s.store.load()
	if err != nil {
		writeError(w, err)
		return
	}

	writeJSON(w, http.StatusOK, settingsResponse{settings, revision, exists, s.store.path})
}

func (s *server) handlePutSettings(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Settings     Settings `json:"settings"`
		BaseRevision string   `json:"base_revision"`
	}

	if err := decodeBody(r, &req); err != nil {
		writeError(w, err)
		return
	}

	saved, revision, err := s.store.save(req.Settings, req.BaseRevision)
	if err != nil {
		writeError(w, err)
		return
	}

	s.logger.Infow("Settings saved from the settings page")
	writeJSON(w, http.StatusOK, settingsResponse{saved, revision, true, s.store.path})
}

func (s *server) handleTargets(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, s.sortedTargets())
}

func (s *server) handleRefreshTargets(w http.ResponseWriter, r *http.Request) {
	s.backend.RefreshTargets()
	writeJSON(w, http.StatusOK, s.sortedTargets())
}

func (s *server) sortedTargets() Targets {
	t := s.backend.Targets()

	t.Special = append([]string{}, t.Special...)
	t.Processes = append([]string{}, t.Processes...)
	t.Devices = append([]string{}, t.Devices...)

	sortFold(t.Processes)
	sortFold(t.Devices)

	return t
}

func sortFold(list []string) {
	sort.Slice(list, func(i, j int) bool {
		a, b := strings.ToLower(list[i]), strings.ToLower(list[j])
		if a != b {
			return a < b
		}

		return list[i] < list[j]
	})
}

func (s *server) handlePorts(w http.ResponseWriter, r *http.Request) {
	ports, err := s.backend.Ports()

	response := struct {
		Ports []Port `json:"ports"`
		Error string `json:"error,omitempty"`
	}{Ports: []Port{}}

	if err != nil {
		response.Error = err.Error()
	}

	patterns := s.usbPatterns()

	for _, port := range ports {
		port.Likely = port.USB && matchesAnyUSBID(port, patterns)
		response.Ports = append(response.Ports, port)
	}

	sort.SliceStable(response.Ports, func(i, j int) bool {
		if response.Ports[i].Likely != response.Ports[j].Likely {
			return response.Ports[i].Likely
		}

		return false
	})

	writeJSON(w, http.StatusOK, response)
}

// usbPatterns returns the usb_ids in effect: the configured ones, or the built-in defaults
func (s *server) usbPatterns() []string {
	if settings, _, _, err := s.store.load(); err == nil && len(settings.USBIDs) > 0 {
		return settings.USBIDs
	}

	return s.backend.Info().DefaultUSBIDs
}

func matchesAnyUSBID(port Port, patterns []string) bool {
	for _, pattern := range patterns {
		parts := strings.Split(strings.TrimSpace(pattern), ":")
		if len(parts) != 2 {
			continue
		}

		if strings.EqualFold(parts[0], port.VID) && (parts[1] == "*" || strings.EqualFold(parts[1], port.PID)) {
			return true
		}
	}

	return false
}

func (s *server) handleConnection(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, s.backend.Connection())
}

// controllerInfo is what the backend knows about the controller's settings, with lists that are never null
func (s *server) controllerInfo() ControllerInfo {
	info := s.backend.Controller()

	if info.State == "" {
		info.State = ControllerUnknown
	}

	info.AllowedPins = append([]int{}, info.AllowedPins...)
	info.AppliedPins = append([]int{}, info.AppliedPins...)

	return info
}

func (s *server) handleController(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, s.controllerInfo())
}

func (s *server) handleGetAutostart(w http.ResponseWriter, r *http.Request) {
	enabled, err := s.backend.Autostart()

	response := struct {
		Enabled   bool   `json:"enabled"`
		Supported bool   `json:"supported"`
		Error     string `json:"error,omitempty"`
	}{Enabled: enabled, Supported: err == nil}

	if err != nil {
		response.Error = err.Error()
	}

	writeJSON(w, http.StatusOK, response)
}

func (s *server) handlePutAutostart(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Enabled bool `json:"enabled"`
	}

	if err := decodeBody(r, &req); err != nil {
		writeError(w, err)
		return
	}

	if err := s.backend.SetAutostart(req.Enabled); err != nil {
		s.logger.Warnw("Couldn't change autostart from the settings page", "error", err)
		writeError(w, newAPIError(http.StatusInternalServerError, CodeAutostartFailed, "Autostart could not be changed: %v", err))

		return
	}

	s.handleGetAutostart(w, r)
}

func (s *server) calibrationInfo() CalibrationInfo {
	info := s.backend.Calibration()
	if info.Calibrated == nil {
		info.Calibrated = []int{}
	}

	return info
}

func (s *server) handleCalibration(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, s.calibrationInfo())
}

func (s *server) handleCalibrationStart(w http.ResponseWriter, r *http.Request) {
	if !s.backend.Calibration().Available {
		writeError(w, newAPIError(http.StatusNotFound, CodeCalibrationNA, "Calibration is not available."))
		return
	}

	switch err := s.backend.StartCalibration(); err {
	case nil:
		writeJSON(w, http.StatusAccepted, s.calibrationInfo())
	case ErrNotConnected:
		writeError(w, newAPIError(http.StatusConflict, CodeNotConnected, "The controller is not connected."))
	case ErrBusy:
		writeError(w, newAPIError(http.StatusConflict, CodeBusy, "A calibration is already in progress."))
	default:
		writeError(w, newAPIError(http.StatusInternalServerError, CodeInternal, "%v", err))
	}
}

func (s *server) handleCalibrationCancel(w http.ResponseWriter, r *http.Request) {
	s.backend.CancelCalibration()
	writeJSON(w, http.StatusAccepted, s.calibrationInfo())
}

func (s *server) handleCalibrationReset(w http.ResponseWriter, r *http.Request) {
	switch err := s.backend.ResetCalibration(); err {
	case nil:
		writeJSON(w, http.StatusOK, s.calibrationInfo())
	case ErrBusy:
		writeError(w, newAPIError(http.StatusConflict, CodeBusy, "A calibration is in progress, cancel it first."))
	default:
		writeError(w, newAPIError(http.StatusInternalServerError, CodeInternal, "%v", err))
	}
}

// ---- events ----

type configEvent struct {
	Revision string `json:"revision"`
}

func (s *server) configEvent() configEvent {
	data, _, _ := s.store.read()
	return configEvent{Revision: revisionOf(data)}
}

func (s *server) onBackendEvent(event Event) {
	if event.Name == EventConfig {
		s.hub.publish(EventConfig, s.configEvent())
		return
	}

	if event.Name == EventController {
		s.hub.publish(EventController, s.controllerInfo())
		return
	}

	s.hub.publish(event.Name, event.Data)
}

func encodeMessage(name string, data interface{}) message {
	encoded, err := json.Marshal(data)
	if err != nil {
		encoded = []byte("null")
	}

	return message{name: name, data: encoded}
}

func (s *server) handleEvents(w http.ResponseWriter, r *http.Request) {
	flusher, ok := w.(http.Flusher)
	if !ok {
		writeError(w, newAPIError(http.StatusInternalServerError, CodeInternal, "Streaming is not supported."))
		return
	}

	h := w.Header()
	h.Set("Content-Type", "text/event-stream")
	h.Set("Cache-Control", "no-cache")
	h.Set("X-Accel-Buffering", "no")

	w.WriteHeader(http.StatusOK)
	io.WriteString(w, "retry: 3000\n\n")
	flusher.Flush()

	initial := []message{
		encodeMessage(EventConnection, s.backend.Connection()),
		encodeMessage(EventCalibration, s.calibrationInfo()),
		encodeMessage(EventController, s.controllerInfo()),
		encodeMessage(EventConfig, s.configEvent()),
	}

	client, unsubscribe := s.hub.subscribe(initial)
	defer unsubscribe()

	heartbeat := time.NewTicker(heartbeatInterval)
	defer heartbeat.Stop()

	for {
		select {
		case <-r.Context().Done():
			return

		case <-s.stopCh:
			return

		case <-heartbeat.C:
			if _, err := io.WriteString(w, ": ping\n\n"); err != nil {
				return
			}

			flusher.Flush()

		case <-client.wake:
			for _, m := range client.take() {
				if _, err := fmt.Fprintf(w, "event: %s\ndata: %s\n\n", m.name, m.data); err != nil {
					return
				}
			}

			flusher.Flush()
		}
	}
}

// ---- live slider values ----

// reconcilePump runs the slider pump while at least one page listens, and only then
func (s *server) reconcilePump() {
	s.pumpLock.Lock()
	defer s.pumpLock.Unlock()

	select {
	case <-s.stopCh:
		return
	default:
	}

	switch {
	case s.hub.count() > 0 && s.pumpStop == nil:
		s.pumpStop = make(chan struct{})
		go s.pumpSliders(s.pumpStop)

	case s.hub.count() == 0 && s.pumpStop != nil:
		close(s.pumpStop)
		s.pumpStop = nil
	}
}

func (s *server) stopPump() {
	s.pumpLock.Lock()
	defer s.pumpLock.Unlock()

	if s.pumpStop != nil {
		close(s.pumpStop)
		s.pumpStop = nil
	}
}

// pumpSliders forwards the backend's slider samples to the pages, at most once per sliderInterval. It
// always keeps reading from the backend, so a slow page can never back up the producer
func (s *server) pumpSliders(stop <-chan struct{}) {
	samples, unsubscribe := s.backend.SubscribeSliders()
	defer unsubscribe()

	ticker := time.NewTicker(sliderInterval)
	defer ticker.Stop()

	var latest SliderSample
	dirty := false

	for {
		select {
		case <-stop:
			return

		case sample, ok := <-samples:
			if !ok {
				return
			}

			latest = sample
			dirty = true

		case <-ticker.C:
			if dirty {
				s.hub.publish("sliders", latest)
				dirty = false
			}
		}
	}
}
