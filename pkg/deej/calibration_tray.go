package deej

import (
	"github.com/getlantern/systray"
	"go.uber.org/zap"
)

const (
	calibrateIdleTitle = "Calibrate sliders..."
)

// the tray front-end of the calibration wizard (ADR-0007). The menu item is "Calibrate sliders..." and turns
// into "Cancel calibration" for as long as the wizard runs, showing what it currently asks for

// addCalibrationTrayItems adds the calibration entries to the tray menu and returns them so that the tray's
// event loop can dispatch their clicks to toggleCalibration and resetCalibration
func (d *Deej) addCalibrationTrayItems() (calibrate *systray.MenuItem, reset *systray.MenuItem) {
	systray.AddSeparator()

	calibrate = systray.AddMenuItem(calibrateIdleTitle, "Record the range of each slider for accurate volume levels")
	reset = systray.AddMenuItem("Reset slider calibration", "Go back to the default slider mapping")

	d.calibration.OnWizardStatus(func(running bool, status string) {
		if running {
			calibrate.SetTitle("Cancel calibration (" + status + ")")
			reset.Disable()
		} else {
			calibrate.SetTitle(calibrateIdleTitle)
			reset.Enable()
		}
	})

	return calibrate, reset
}

// toggleCalibration starts the wizard, or cancels it if it is already running
func (d *Deej) toggleCalibration(logger *zap.SugaredLogger) {
	if d.calibration.IsWizardRunning() {
		logger.Info("Cancel calibration menu item clicked, cancelling")
		d.calibration.CancelWizard()

		return
	}

	logger.Info("Calibrate sliders menu item clicked, starting the wizard")

	if err := d.calibration.StartWizard(); err != nil {
		logger.Warnw("Failed to start the calibration wizard", "error", err)
	}
}

func (d *Deej) resetCalibration(logger *zap.SugaredLogger) {
	logger.Info("Reset calibration menu item clicked")

	if err := d.calibration.Reset(); err != nil {
		logger.Warnw("Failed to reset the calibration", "error", err)
	}
}
