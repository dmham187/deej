package gui

import (
	"embed"
	"fmt"
	"io/fs"
	"sync"
	"time"

	"go.uber.org/zap"
)

//go:embed web
var webFiles embed.FS

// webFS returns the embedded front-end, rooted at the web directory
func webFS() (fs.FS, error) {
	sub, err := fs.Sub(webFiles, "web")
	if err != nil {
		return nil, fmt.Errorf("open embedded web files: %w", err)
	}

	return sub, nil
}

// DefaultIdleTimeout is how long the server stays up without a request
const DefaultIdleTimeout = 10 * time.Minute

// Options configures a Manager
type Options struct {
	Logger *zap.SugaredLogger

	// WriteFile replaces a file atomically. Required (util.WriteFileAtomic)
	WriteFile func(path string, data []byte) error

	// OpenBrowser opens the URL in the user's browser. Required
	OpenBrowser func(url string) error

	// IdleTimeout stops the server after this long without requests. Zero means DefaultIdleTimeout
	IdleTimeout time.Duration
}

// Manager starts the settings server on demand and stops it again when it isn't needed (ADR-0009).
// While no server runs, nothing listens and nothing is subscribed
type Manager struct {
	backend Backend
	opts    Options

	lock sync.Mutex
	srv  *server
}

// NewManager creates a manager. It does not start anything
func NewManager(backend Backend, opts Options) *Manager {
	if opts.IdleTimeout <= 0 {
		opts.IdleTimeout = DefaultIdleTimeout
	}

	if opts.Logger == nil {
		opts.Logger = zap.NewNop().Sugar()
	}

	opts.Logger = opts.Logger.Named("gui")

	return &Manager{backend: backend, opts: opts}
}

// Open makes sure the server runs and opens the settings page in the browser
func (m *Manager) Open() error {
	m.lock.Lock()

	if m.srv == nil {
		srv, err := newServer(serverOptions{
			Backend:     m.backend,
			Logger:      m.opts.Logger,
			WriteFile:   m.opts.WriteFile,
			IdleTimeout: m.opts.IdleTimeout,
		})
		if err != nil {
			m.lock.Unlock()
			return err
		}

		srv.onStopped = func() { m.forget(srv) }
		srv.start()
		m.srv = srv

		m.opts.Logger.Infow("Settings server started", "port", srv.port, "token", shortToken(srv.token))
	}

	url := m.srv.url()
	m.lock.Unlock()

	if err := m.opts.OpenBrowser(url); err != nil {
		return fmt.Errorf("open browser: %w", err)
	}

	return nil
}

func (m *Manager) forget(srv *server) {
	m.lock.Lock()
	defer m.lock.Unlock()

	if m.srv == srv {
		m.srv = nil
	}
}

// Close stops the server if it runs
func (m *Manager) Close() {
	m.lock.Lock()
	srv := m.srv
	m.srv = nil
	m.lock.Unlock()

	if srv != nil {
		srv.stop()
	}
}

// Running tells whether the server is up
func (m *Manager) Running() bool {
	m.lock.Lock()
	defer m.lock.Unlock()

	return m.srv != nil
}

// URL returns the address of the running server including the token, or "" if it isn't running
func (m *Manager) URL() string {
	m.lock.Lock()
	defer m.lock.Unlock()

	if m.srv == nil {
		return ""
	}

	return m.srv.url()
}

// shortToken is what may appear in logs
func shortToken(token string) string {
	if len(token) <= 4 {
		return "****"
	}

	return token[:4] + "..."
}
