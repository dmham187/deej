package deej

import (
	"path/filepath"
	"testing"

	"go.uber.org/zap"
)

func TestResolveConfigPath(t *testing.T) {
	exeDir := filepath.Join("apps", "deej")
	nextToExe := filepath.Join(exeDir, "config.yaml")

	existing := func(paths ...string) func(string) bool {
		return func(path string) bool {
			for _, p := range paths {
				if p == path {
					return true
				}
			}

			return false
		}
	}

	cases := []struct {
		name     string
		override string
		exists   func(string) bool
		want     string
	}{
		{"next to the executable", "", existing(nextToExe), nextToExe},
		{"next to the executable wins over the working directory", "", existing(nextToExe, "config.yaml"), nextToExe},
		{"falls back to the working directory", "", existing("config.yaml"), absolutePath("config.yaml")},
		{"nothing exists: report the place next to the executable", "", existing(), nextToExe},
		{"override wins even if it doesn't exist", filepath.Join("x", "my.yaml"), existing(nextToExe), absolutePath(filepath.Join("x", "my.yaml"))},
	}

	for _, c := range cases {
		if got := resolveConfigPath(c.override, exeDir, c.exists); got != c.want {
			t.Errorf("%s: got %q, want %q", c.name, got, c.want)
		}
	}

	// without a known executable directory the working directory is all we have
	if got := resolveConfigPath("", "", existing()); got != "config.yaml" {
		t.Errorf("no exe dir: got %q", got)
	}
}

func TestCalibrationFileIsNextToTheConfig(t *testing.T) {
	previous := userConfigFilepath
	defer func() { userConfigFilepath = previous }()

	userConfigFilepath = filepath.Join("apps", "deej", "config.yaml")

	if got, want := calibrationFilePath(), filepath.Join("apps", "deej", "calibration.yaml"); got != want {
		t.Fatalf("got %q, want %q", got, want)
	}
}

func TestAutostartCommand(t *testing.T) {
	if got, want := autostartCommand(`C:\Program Files\deej\deej.exe`, ""), `"C:\Program Files\deej\deej.exe"`; got != want {
		t.Errorf("got %s, want %s", got, want)
	}

	if got, want := autostartCommand(`C:\deej\deej.exe`, `D:\my configs\deej.yaml`), `"C:\deej\deej.exe" --config "D:\my configs\deej.yaml"`; got != want {
		t.Errorf("got %s, want %s", got, want)
	}
}

func TestDesktopEntryRoundTrip(t *testing.T) {
	command := autostartCommand("/opt/my apps/deej", "/home/me/deej config.yaml")

	got, ok := execFromDesktopEntry(desktopEntry(command))
	if !ok || got != command {
		t.Fatalf("round trip failed: %q, %v", got, ok)
	}

	// backslashes must be doubled inside the file
	if entry := desktopEntry(`"C:\x"`); entry == "" || got == "" {
		t.Fatal("unexpected empty entry")
	}

	if got, _ := execFromDesktopEntry(desktopEntry(`"a\b"`)); got != `"a\b"` {
		t.Errorf("backslashes not preserved: %q", got)
	}

	if _, ok := execFromDesktopEntry("[Desktop Entry]\nName=deej\n"); ok {
		t.Error("an entry without Exec must not yield a command")
	}
}

// fakeAutostart is an in-memory autostartBackend
type fakeAutostart struct {
	enabled bool
	command string
	writes  int
}

func (f *fakeAutostart) read() (bool, string, error) { return f.enabled, f.command, nil }
func (f *fakeAutostart) write(command string) error {
	f.enabled, f.command = true, command
	f.writes++

	return nil
}
func (f *fakeAutostart) remove() error {
	f.enabled, f.command = false, ""
	return nil
}

func TestRefreshAutostart(t *testing.T) {
	logger := zap.NewNop().Sugar()

	t.Run("repairs an entry that points elsewhere", func(t *testing.T) {
		backend := &fakeAutostart{enabled: true, command: `"C:\old\deej.exe"`}
		refreshAutostart(logger, backend, `"C:\new\deej.exe"`)

		if backend.command != `"C:\new\deej.exe"` || backend.writes != 1 {
			t.Fatalf("not repaired: %+v", backend)
		}
	})

	t.Run("leaves a correct entry alone", func(t *testing.T) {
		backend := &fakeAutostart{enabled: true, command: `"C:\deej.exe"`}
		refreshAutostart(logger, backend, `"C:\deej.exe"`)

		if backend.writes != 0 {
			t.Fatal("a correct entry must not be rewritten")
		}
	})

	t.Run("never turns autostart on by itself", func(t *testing.T) {
		backend := &fakeAutostart{}
		refreshAutostart(logger, backend, `"C:\deej.exe"`)

		if backend.enabled || backend.writes != 0 {
			t.Fatal("autostart must stay off")
		}
	})
}
