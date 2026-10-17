package deej

import (
	"github.com/getlantern/systray"
	"go.uber.org/zap"
)

// updateAutostartCheck makes the tray check mark show what the operating system says
func (d *Deej) updateAutostartCheck(logger *zap.SugaredLogger, item *systray.MenuItem) {
	enabled, err := autostartEnabled()
	if err != nil {
		logger.Warnw("Couldn't read the autostart state", "error", err)
		item.Uncheck()

		return
	}

	if enabled {
		item.Check()
	} else {
		item.Uncheck()
	}
}

// toggleAutostart flips autostart and tells the user if that didn't work
func (d *Deej) toggleAutostart(logger *zap.SugaredLogger, item *systray.MenuItem) {
	enabled, err := autostartEnabled()
	if err != nil {
		logger.Warnw("Couldn't read the autostart state", "error", err)
		d.notifier.Notify("Can't change autostart", "deej couldn't read the current setting, see deej's logs.")

		return
	}

	if err := setAutostart(!enabled); err != nil {
		logger.Warnw("Couldn't change autostart", "enable", !enabled, "error", err)
		d.notifier.Notify("Can't change autostart", "The setting could not be saved, see deej's logs.")
	} else {
		logger.Infow("Changed autostart", "enabled", !enabled)
	}

	d.updateAutostartCheck(logger, item)
}
