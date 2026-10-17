package deej

import (
	"testing"

	"golang.org/x/sys/windows/registry"
)

// the test uses its own registry key, the real Run key stays untouched
const testRegistryPath = `Software\deej-test\Run`

func useTestRegistryKey(t *testing.T) {
	t.Helper()

	previous := registryPath
	registryPath = testRegistryPath

	t.Cleanup(func() {
		registryPath = previous
		registry.DeleteKey(registry.CURRENT_USER, testRegistryPath)
		registry.DeleteKey(registry.CURRENT_USER, `Software\deej-test`)
	})
}

func TestWindowsAutostartRoundTrip(t *testing.T) {
	useTestRegistryKey(t)

	backend := newAutostartBackend()

	// nothing there yet, not even the key
	enabled, _, err := backend.read()
	if err != nil || enabled {
		t.Fatalf("expected disabled without error, got %v / %v", enabled, err)
	}

	// removing what isn't there is fine
	if err := backend.remove(); err != nil {
		t.Fatalf("remove on empty registry: %v", err)
	}

	command := `"C:\Program Files\deej\deej.exe" --config "D:\my configs\config.yaml"`
	if err := backend.write(command); err != nil {
		t.Fatalf("write: %v", err)
	}

	enabled, got, err := backend.read()
	if err != nil || !enabled || got != command {
		t.Fatalf("read after write: %v, %q, %v", enabled, got, err)
	}

	// writing again replaces the command
	if err := backend.write(`"C:\other\deej.exe"`); err != nil {
		t.Fatalf("rewrite: %v", err)
	}

	if _, got, _ := backend.read(); got != `"C:\other\deej.exe"` {
		t.Fatalf("command not replaced: %q", got)
	}

	if err := backend.remove(); err != nil {
		t.Fatalf("remove: %v", err)
	}

	if enabled, _, _ := backend.read(); enabled {
		t.Fatal("still enabled after remove")
	}
}
