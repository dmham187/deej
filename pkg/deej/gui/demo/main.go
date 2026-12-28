// Command demo serves deej's real settings page with a fake backend, so the page can be tried and styled
// without a controller, audio sessions or the rest of deej:
//
//	go run ./pkg/deej/gui/demo
//
// It copies config.yaml.example to a temporary folder and edits that copy only. Sliders move by themselves,
// the "controller" connects after a moment, and changing the temporary config file by hand shows up in the page.
// The fake controller supports the firmware settings (controller.pins) unless started with -legacy.
package main

import (
	"bytes"
	"flag"
	"fmt"
	"io/ioutil"
	"math"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"time"

	"go.uber.org/zap"

	"github.com/omriharel/deej/pkg/deej/gui"
	"github.com/omriharel/deej/pkg/deej/util"
)

func main() {
	example := flag.String("example", "config.yaml.example", "the config file to start from (copied, never modified)")
	idle := flag.Duration("idle", gui.DefaultIdleTimeout, "stop after this long without requests")
	sliders := flag.Int("sliders", 4, "number of simulated sliders")
	offline := flag.Bool("offline", false, "start without a connected controller")
	linux := flag.Bool("linux", false, "pretend to run on Linux (no system sounds, no devices)")
	plainCurve := flag.Bool("plain-curve", false, "leave the volume curve keys out of the config (the default curve)")
	legacy := flag.Bool("legacy", false, "simulate a controller with an older firmware that has no settings support")
	flag.Parse()

	dir, err := ioutil.TempDir("", "deej-gui-demo")
	if err != nil {
		fail(err)
	}

	defer os.RemoveAll(dir)

	configPath := filepath.Join(dir, "config.yaml")

	data, err := ioutil.ReadFile(*example)
	if err != nil {
		fail(fmt.Errorf("read %s (run this from the repository root, or pass -example): %w", *example, err))
	}

	// the demo starts with a logarithmic curve, a fractional range and one slider that overrides it, so that the
	// page has something to show. -plain-curve starts like a config file that never heard of the curve
	if !*plainCurve {
		extra := "\nvolume_curve: log  # demo\nvolume_curve_range_db: 32.5\nslider_curves:\n  1: linear\n"

		if bytes.Contains(data, []byte("\r\n")) {
			extra = strings.ReplaceAll(extra, "\n", "\r\n")
		}

		data = append(data, []byte(extra)...)
	}

	if err := ioutil.WriteFile(configPath, data, 0644); err != nil {
		fail(err)
	}

	fake := gui.NewFakeBackend(configPath)
	fake.SetWizardStepGap(3 * time.Second)

	info := fake.Info()
	info.Version = "demo"

	targets := gui.Targets{
		Special:   []string{"master", "mic", "system", "deej.current", "deej.unmapped"},
		Processes: []string{"chrome.exe", "spotify.exe", "discord.exe", "firefox.exe", "vlc.exe", "steam.exe", "obs64.exe"},
		Devices:   []string{"speakers (realtek high definition audio)", "headphones (usb audio device)", "microphone (usb audio device)"},
	}

	if *linux {
		info.Platform = gui.PlatformLinux
		targets.Special = []string{"master", "mic", "deej.unmapped"}
		targets.Devices = []string{}
	}

	fake.SetInfo(info)
	fake.SetTargets(targets)
	fake.SetPorts([]gui.Port{
		{Name: "COM3", USB: false},
		{Name: "COM6", USB: true, VID: "303A", PID: "1001"},
		{Name: "COM9", USB: true, VID: "0403", PID: "6015"},
	}, nil)

	if !*offline {
		fake.SetConnection(gui.ConnectionInfo{State: gui.StateConnecting, ConfiguredPort: "auto"})

		time.AfterFunc(2*time.Second, func() {
			fake.SetConnection(gui.ConnectionInfo{State: gui.StateConnected, Port: "COM6", ConfiguredPort: "auto"})
		})
	} else {
		fake.SetConnection(gui.ConnectionInfo{State: gui.StateDisconnected, ConfiguredPort: "auto",
			Error: "open serial connection: no deej controller found on any serial port"})
	}

	fake.SimulateController(*legacy, "0.3.0", []int{0, 1, 2, 3, 4}, 8)

	stop := make(chan struct{})
	defer close(stop)

	go simulateSliders(fake, *sliders, stop)
	go announceConfigChanges(fake, configPath, stop)

	logger, _ := zap.NewDevelopment()

	manager := gui.NewManager(fake, gui.Options{
		Logger:      logger.Sugar(),
		WriteFile:   util.WriteFileAtomic,
		IdleTimeout: *idle,
		OpenBrowser: func(url string) error {
			fmt.Println("Settings page:", url)
			return nil
		},
	})

	if err := manager.Open(); err != nil {
		fail(err)
	}

	fmt.Println("Config file used by the demo:", configPath)
	fmt.Println("Press Ctrl+C to stop.")

	interrupted := make(chan os.Signal, 1)
	signal.Notify(interrupted, os.Interrupt)

	// run until interrupted or until the server stops itself because nobody uses it
	for manager.Running() {
		select {
		case <-interrupted:
			manager.Close()
		case <-time.After(500 * time.Millisecond):
		}
	}
}

func fail(err error) {
	fmt.Fprintln(os.Stderr, "demo:", err)
	os.Exit(1)
}

// simulateSliders moves the sliders through different patterns, like hands on a real mixer would
func simulateSliders(fake *gui.FakeBackend, defaultCount int, stop <-chan struct{}) {
	ticker := time.NewTicker(20 * time.Millisecond)
	defer ticker.Stop()

	start := time.Now()

	for {
		select {
		case <-stop:
			return
		case <-ticker.C:
		}

		if fake.Connection().State != gui.StateConnected {
			continue
		}

		// a controller with settings reports as many sliders as it was told to use
		count := defaultCount
		if n := fake.SimulatedSliderCount(); n > 0 {
			count = n
		}

		t := time.Since(start).Seconds()
		raw := make([]int, count)
		percent := make([]float64, count)

		for i := 0; i < count; i++ {
			p := 0.5 + 0.5*math.Sin(t*(0.5+0.35*float64(i))+float64(i))
			raw[i] = int(p * 1023)
			percent[i] = math.Round(p*100) / 100
		}

		fake.PublishSliders(gui.SliderSample{Raw: raw, Percent: percent})
	}
}

// announceConfigChanges tells the page when someone edits the demo config by hand
func announceConfigChanges(fake *gui.FakeBackend, path string, stop <-chan struct{}) {
	ticker := time.NewTicker(300 * time.Millisecond)
	defer ticker.Stop()

	var last time.Time

	if info, err := os.Stat(path); err == nil {
		last = info.ModTime()
	}

	for {
		select {
		case <-stop:
			return
		case <-ticker.C:
		}

		if info, err := os.Stat(path); err == nil && !info.ModTime().Equal(last) {
			last = info.ModTime()
			fake.EmitConfigReloaded()
		}
	}
}
