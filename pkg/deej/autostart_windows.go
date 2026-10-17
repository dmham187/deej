package deej

import (
	"errors"
	"fmt"

	"golang.org/x/sys/windows/registry"
)

// the per-user "Run" key: no administrator rights needed, and the entry shows up
// (and can be switched off) under Startup apps in the Task Manager
const (
	runKeyPath       = `Software\Microsoft\Windows\CurrentVersion\Run`
	autostartValue   = "deej"
	autostartMenuTxt = "Start with Windows"
)

// registryPath can be changed by tests so they don't touch the real Run key
var registryPath = runKeyPath

type windowsAutostart struct{}

func newAutostartBackend() autostartBackend {
	return windowsAutostart{}
}

func (windowsAutostart) read() (bool, string, error) {
	key, err := registry.OpenKey(registry.CURRENT_USER, registryPath, registry.QUERY_VALUE)
	if err != nil {
		if errors.Is(err, registry.ErrNotExist) {
			return false, "", nil
		}

		return false, "", fmt.Errorf("open registry key: %w", err)
	}
	defer key.Close()

	command, _, err := key.GetStringValue(autostartValue)
	if err != nil {
		if errors.Is(err, registry.ErrNotExist) {
			return false, "", nil
		}

		return false, "", fmt.Errorf("read registry value: %w", err)
	}

	return true, command, nil
}

func (windowsAutostart) write(command string) error {
	key, _, err := registry.CreateKey(registry.CURRENT_USER, registryPath, registry.SET_VALUE)
	if err != nil {
		return fmt.Errorf("open registry key: %w", err)
	}
	defer key.Close()

	if err := key.SetStringValue(autostartValue, command); err != nil {
		return fmt.Errorf("write registry value: %w", err)
	}

	return nil
}

func (windowsAutostart) remove() error {
	key, err := registry.OpenKey(registry.CURRENT_USER, registryPath, registry.SET_VALUE)
	if err != nil {
		if errors.Is(err, registry.ErrNotExist) {
			return nil
		}

		return fmt.Errorf("open registry key: %w", err)
	}
	defer key.Close()

	if err := key.DeleteValue(autostartValue); err != nil && !errors.Is(err, registry.ErrNotExist) {
		return fmt.Errorf("delete registry value: %w", err)
	}

	return nil
}
