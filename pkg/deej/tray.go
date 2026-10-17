package deej

import (
	"github.com/getlantern/systray"

	"github.com/omriharel/deej/pkg/deej/icon"
	"github.com/omriharel/deej/pkg/deej/util"
)

func (d *Deej) initializeTray(onDone func()) {
	logger := d.logger.Named("tray")

	onReady := func() {
		logger.Debug("Tray instance ready")

		systray.SetTemplateIcon(icon.DeejLogo, icon.DeejLogo)
		systray.SetTitle("deej")
		systray.SetTooltip("deej")

		connectionStatus := systray.AddMenuItem("Controller: connecting...", "Connection status of your deej controller")
		connectionStatus.Disable()

		d.serial.OnConnectionStateChange(func(state ConnectionState, err error) {
			switch state {
			case StateConnected:
				connectionStatus.SetTitle("Controller: connected")
				systray.SetTooltip("deej - connected")
			case StateConnecting:
				connectionStatus.SetTitle("Controller: connecting...")
				systray.SetTooltip("deej - connecting")
			default:
				connectionStatus.SetTitle("Controller: not connected (retrying)")
				systray.SetTooltip("deej - controller not connected")
			}
		})

		systray.AddSeparator()

		settings := systray.AddMenuItem("Settings...", "Open deej's settings in your browser")

		editConfig := systray.AddMenuItem("Edit configuration", "Open config file with notepad")
		editConfig.SetIcon(icon.EditConfig)

		refreshSessions := systray.AddMenuItem("Re-scan audio sessions", "Manually refresh audio sessions if something's stuck")
		refreshSessions.SetIcon(icon.RefreshSessions)

		autostart := systray.AddMenuItem(autostartMenuTxt, "Start deej automatically when you log in")
		d.updateAutostartCheck(logger, autostart)

		calibrate, resetCalibration := d.addCalibrationTrayItems()

		if d.version != "" {
			systray.AddSeparator()
			versionInfo := systray.AddMenuItem(d.version, "")
			versionInfo.Disable()
		}

		systray.AddSeparator()
		quit := systray.AddMenuItem("Quit", "Stop deej and quit")

		// wait on things to happen
		go func() {
			for {
				select {

				// quit
				case <-quit.ClickedCh:
					logger.Info("Quit menu item clicked, stopping")

					d.signalStop()

				// settings page
				case <-settings.ClickedCh:
					logger.Info("Settings menu item clicked, opening the settings page")

					// starting the server and the browser can take a moment, keep the tray responsive
					go d.openSettings(logger)

				// edit config
				case <-editConfig.ClickedCh:
					logger.Info("Edit config menu item clicked, opening config for editing")

					editor := "notepad.exe"
					if util.Linux() {
						editor = "gedit"
					}

					if err := util.OpenExternal(logger, editor, userConfigFilepath); err != nil {
						logger.Warnw("Failed to open config file for editing", "error", err)
					}

				// toggle autostart
				case <-autostart.ClickedCh:
					logger.Info("Autostart menu item clicked, toggling autostart")

					d.toggleAutostart(logger, autostart)

				// refresh sessions
				case <-refreshSessions.ClickedCh:
					logger.Info("Refresh sessions menu item clicked, triggering session map refresh")

					// performance: the reason that forcing a refresh here is okay is that users can't spam the
					// right-click -> select-this-option sequence at a rate that's meaningful to performance
					d.sessions.refreshSessions(true)

				// slider calibration
				case <-calibrate.ClickedCh:
					d.toggleCalibration(logger)

				case <-resetCalibration.ClickedCh:
					d.resetCalibration(logger)
				}
			}
		}()

		// actually start the main runtime
		onDone()
	}

	onExit := func() {
		logger.Debug("Tray exited")
	}

	// start the tray icon
	logger.Debug("Running in tray")
	systray.Run(onReady, onExit)
}

func (d *Deej) stopTray() {
	d.logger.Debug("Quitting tray")
	systray.Quit()
}
