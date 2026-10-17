package deej

import (
	"fmt"
	"io/ioutil"
	"os"
	"path/filepath"
)

const autostartMenuTxt = "Start at login"

// autostartDir can be changed by tests
var autostartDir = defaultAutostartDir()

func defaultAutostartDir() string {
	if configHome := os.Getenv("XDG_CONFIG_HOME"); configHome != "" {
		return filepath.Join(configHome, "autostart")
	}

	home, err := os.UserHomeDir()
	if err != nil {
		return filepath.Join(".config", "autostart")
	}

	return filepath.Join(home, ".config", "autostart")
}

type linuxAutostart struct{}

func newAutostartBackend() autostartBackend {
	return linuxAutostart{}
}

func autostartFile() string {
	return filepath.Join(autostartDir, "deej.desktop")
}

func (linuxAutostart) read() (bool, string, error) {
	data, err := ioutil.ReadFile(autostartFile())
	if err != nil {
		if os.IsNotExist(err) {
			return false, "", nil
		}

		return false, "", fmt.Errorf("read autostart file: %w", err)
	}

	command, _ := execFromDesktopEntry(string(data))

	return true, command, nil
}

func (linuxAutostart) write(command string) error {
	if err := os.MkdirAll(autostartDir, 0755); err != nil {
		return fmt.Errorf("create autostart directory: %w", err)
	}

	if err := writeFileAtomic(autostartFile(), []byte(desktopEntry(command))); err != nil {
		return fmt.Errorf("write autostart file: %w", err)
	}

	return nil
}

func (linuxAutostart) remove() error {
	if err := os.Remove(autostartFile()); err != nil && !os.IsNotExist(err) {
		return fmt.Errorf("remove autostart file: %w", err)
	}

	return nil
}
