package deej

import (
	"runtime/debug"
	"time"
)

// Standby handling. After the PC wakes up, the serial port handle of the old connection can't be trusted
// (the USB device went away and came back), and audio sessions may have changed. Windows tells programs about
// it through window messages, which deej has no window for, so a clock jump is used instead: a timer that
// fires every few seconds notices when much more wall-clock time than that has passed

const (

	// how often the clock is looked at
	resumeCheckInterval = 2 * time.Second

	// this much more time than expected means the PC was asleep
	resumeGapThreshold = 10 * time.Second
)

// watchForResume runs until the stop channel is closed
func (d *Deej) watchForResume(stop <-chan struct{}) {
	watchClockJumps(stop, resumeCheckInterval, resumeGapThreshold, time.Now, func(gap time.Duration) {
		d.logger.Infow("The PC seems to have been in standby, renewing the controller connection and the audio sessions",
			"away", gap.Round(time.Second))

		d.afterResume()
	}, func(r interface{}) {
		d.logger.Errorw("Recovered from a panic in the standby watcher", "panic", r, "stack", string(debug.Stack()))
	})
}

// watchClockJumps calls onJump with the extra time whenever more than interval+threshold of wall-clock time passed
// between two ticks. The clock and the panic reporter are parameters so that tests can drive it
func watchClockJumps(stop <-chan struct{}, interval time.Duration, threshold time.Duration,
	clock func() time.Time, onJump func(extra time.Duration), onPanic func(interface{})) {

	defer func() {
		if r := recover(); r != nil {
			onPanic(r)
		}
	}()

	ticker := time.NewTicker(interval)
	defer ticker.Stop()

	// Round(0) strips the monotonic clock reading, which may not count the time spent in standby
	last := clock().Round(0)

	for {
		select {
		case <-stop:
			return

		case <-ticker.C:
			now := clock().Round(0)
			gap := now.Sub(last)
			last = now

			if gap > interval+threshold {
				onJump(gap)
			}
		}
	}
}

// afterResume gets deej into a clean state after standby
func (d *Deej) afterResume() {
	d.serial.RenewConnection()
	d.sessions.refreshSessions(true)
}
