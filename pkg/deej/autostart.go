package deej

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"go.uber.org/zap"
)

// autostart makes deej start when the user logs in (ADR-0005). The operating system is the source of truth:
// whether it is on is always read from the registry (Windows) or the autostart folder (Linux), never from deej's config

// autostartBackend is implemented per platform in autostart_windows.go and autostart_linux.go
type autostartBackend interface {

	// read returns whether autostart is on and the command line it would run
	read() (enabled bool, command string, err error)

	// write turns autostart on with the given command line, replacing an older one
	write(command string) error

	// remove turns autostart off. Removing something that isn't there is not an error
	remove() error
}

// autostartCommand builds the command line to put into the autostart entry: the absolute path of the
// executable, plus --config if the user pointed deej to a specific config file
func autostartCommand(exePath string, configOverride string) string {
	command := quoteArg(exePath)

	if configOverride != "" {
		command += " --config " + quoteArg(configOverride)
	}

	return command
}

func quoteArg(arg string) string {
	return `"` + strings.Replace(arg, `"`, `\"`, -1) + `"`
}

// currentAutostartCommand is the command line that would start the running deej
func currentAutostartCommand() (string, error) {
	exePath, err := os.Executable()
	if err != nil {
		return "", fmt.Errorf("determine executable path: %w", err)
	}

	if resolved, err := filepath.EvalSymlinks(exePath); err == nil {
		exePath = resolved
	}

	override := ""
	if configPathOverride != "" {
		override = absolutePath(configPathOverride)
	}

	return autostartCommand(exePath, override), nil
}

// autostartEnabled reports whether the operating system will start deej at login
func autostartEnabled() (bool, error) {
	enabled, _, err := newAutostartBackend().read()
	return enabled, err
}

// setAutostart turns autostart on or off
func setAutostart(enabled bool) error {
	backend := newAutostartBackend()

	if !enabled {
		return backend.remove()
	}

	command, err := currentAutostartCommand()
	if err != nil {
		return err
	}

	return backend.write(command)
}

// refreshAutostart repairs an enabled autostart entry that points somewhere else than the running deej,
// for example after the folder was moved. It never turns autostart on by itself
func refreshAutostart(logger *zap.SugaredLogger, backend autostartBackend, wanted string) {
	enabled, current, err := backend.read()
	if err != nil {
		logger.Warnw("Couldn't read the autostart entry", "error", err)
		return
	}

	if !enabled || current == wanted {
		return
	}

	logger.Infow("Autostart entry points elsewhere, updating it", "was", current, "now", wanted)

	if err := backend.write(wanted); err != nil {
		logger.Warnw("Couldn't update the autostart entry", "error", err)
	}
}

// refreshAutostart is called at startup
func (d *Deej) refreshAutostart() {
	command, err := currentAutostartCommand()
	if err != nil {
		d.logger.Warnw("Skipping autostart check", "error", err)
		return
	}

	refreshAutostart(d.logger.Named("autostart"), newAutostartBackend(), command)
}

// desktopEntry is the XDG autostart file for the given command line (used on Linux)
func desktopEntry(command string) string {
	return "[Desktop Entry]\n" +
		"Type=Application\n" +
		"Name=deej\n" +
		"Comment=Hardware volume mixer\n" +
		"Exec=" + escapeDesktopExec(command) + "\n" +
		"Terminal=false\n" +
		"X-GNOME-Autostart-enabled=true\n"
}

// escapeDesktopExec doubles the backslashes, as the desktop entry spec requires inside quoted Exec arguments
func escapeDesktopExec(command string) string {
	return strings.Replace(command, `\`, `\\`, -1)
}

// execFromDesktopEntry extracts the command line from the contents of an autostart file
func execFromDesktopEntry(contents string) (string, bool) {
	for _, line := range strings.Split(contents, "\n") {
		if strings.HasPrefix(line, "Exec=") {
			return strings.Replace(strings.TrimPrefix(strings.TrimRight(line, "\r"), "Exec="), `\\`, `\`, -1), true
		}
	}

	return "", false
}
