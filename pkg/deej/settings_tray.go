package deej

import "go.uber.org/zap"

// openSettings starts the settings page's server if needed and opens it in the browser (tray: "Settings...")
func (d *Deej) openSettings(logger *zap.SugaredLogger) {
	if err := d.settings.Open(); err != nil {
		logger.Warnw("Failed to open the settings page", "error", err)
		d.notifier.Notify("Can't open the settings", "deej couldn't start its settings page, see deej's logs. You can still use \"Edit configuration\".")
	}
}
