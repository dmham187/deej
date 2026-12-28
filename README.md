# deej (fork)

deej is an **open-source hardware volume mixer** for Windows and Linux PCs. Real sliders control the volume of different apps (your music player, the game, your voice chat) without leaving what you are doing.

This is a fork of [omriharel/deej](https://github.com/omriharel/deej) (MIT license, based on upstream version 0.9.10). It keeps the original serial protocol and `config.yaml` format, so original Arduino sketches and configs keep working. It adds:

- **Automatic port detection** (`com_port: auto`): deej finds the controller by its USB IDs and by checking that it really speaks the deej protocol
- **Automatic reconnect**: unplug the controller, let the PC sleep, or start deej before plugging in. deej keeps trying and picks up where it left off
- **Settings page** in your browser (tray: *Settings...*) that edits `config.yaml` and keeps your comments
- **Slider calibration** (tray: *Calibrate sliders...*) with three positions: 100 %, 50 %, 0 %
- **Start with Windows** switch in the tray menu
- **ESP32-C3 firmware** that sends on change plus a heartbeat, reports its version and restart reason, and flags faulty sliders
- A **log file** for every build (`logs\deej-latest-run.log`), and `config.yaml` is found next to the executable, whatever the working directory

> The fork is developed and tested on Windows with an ESP32-C3 Super Mini and 5 sliders. The Linux code paths exist but have not been run on a real Linux system in this fork.

Design decisions are written down as [Architecture Decision Records](./docs/adr/README.md) (in German).

## Contents

- [Quick start](#quick-start)
- [Hardware](#hardware)
- [Firmware](#firmware)
- [Running deej](#running-deej)
- [Configuration](#configuration)
- [Calibration](#calibration)
- [Troubleshooting](#troubleshooting)
- [Serial protocol](#serial-protocol)
- [Building from source](#building-from-source)
- [License and credits](#license-and-credits)

## Quick start

1. Build the hardware ([below](#hardware)) and flash the [firmware](#firmware)
2. Put `deej.exe` and `config.yaml` in one folder and start `deej.exe`
3. Right-click the tray icon, choose **Settings...** and map your sliders to apps
4. Choose **Calibrate sliders...** once and follow the notifications

## Hardware

- A microcontroller with a USB serial connection: the ESP32-C3 Super Mini is what this fork is developed with, Arduino Nano/Uno boards work as well
- One potentiometer (slider) per channel. Outer pins to **3.3 V** and **GND**, the middle pin (wiper) to an analog pin
- On the ESP32-C3 use `A0`..`A4` (GPIO0..GPIO4). They are all on ADC1, which keeps working if you later use Wi-Fi

> **Important:** ESP32 pins are **not 5 V tolerant**. Power the sliders from 3.3 V. The upstream [schematic](./assets/schematic.png) shows the wiring principle for an Arduino, which uses 5 V.

A small capacitor (about 100 nF) between 3V3 and GND near the sliders often calms noisy readings better than any software.

## Firmware

The ESP32-C3 firmware is in [`arduino/deej-esp32c3`](./arduino/deej-esp32c3/deej-esp32c3.ino).

1. In the Arduino IDE install the **esp32 by Espressif Systems** board package (tested with 3.3.11)
2. Choose the board **Nologo ESP32C3 Super Mini** and set **USB CDC On Boot: Enabled**
3. Upload. Close deej first, it holds the serial port
4. Slider count and pins are set from deej (settings page, section **Controller**, or `controller.pins` in `config.yaml`), no need to change the sketch. Without a setting the firmware uses 5 sliders on `A0`..`A4`

With `arduino-cli` the board is `esp32:esp32:nologo_esp32c3_super_mini`.

What the firmware does:

- Sends the slider values when one moved, and at least once per second as a heartbeat
- Averages 8 calibrated ADC reads per slider, which is more linear than the raw ADC
- Reports `fw=<version> sliders=<n> reset=<reason>` when the PC opens the port
- Holds the last good value of a slider that reads erratically and reports it (`!err|slider_fault|<index>`)
- Restarts itself if its main loop hangs (watchdog)
- Version 0.3.0 and newer accept the slider pins from deej (see below). Without any command it behaves like 0.2.0

The original Arduino sketches in [`arduino`](./arduino) still work: deej does not need the heartbeat, but then set `connection_timeout_seconds: 0` if your sketch only sends on change.

### Choosing the slider pins from deej

Firmware 0.3.0 can be told by deej which GPIOs the sliders are on, and how many there are. deej sends this every time it connects (and when you change it), the firmware keeps it in RAM only. After a restart without deej the firmware uses its built-in pins again.

```yaml
controller:
  pins: [0, 1, 2, 3, 4]   # GPIO numbers, slider 0 first. The number of sliders is the length of the list
```

- On the ESP32-C3 Super Mini the choices are the ADC1 inputs `GPIO0`..`GPIO4`, at most 8 sliders are supported by the firmware. A list the controller can't use is not sent: deej shows a notification and keeps the controller's current pins
- Without `controller:` deej asks the firmware for its defaults, so a controller that was set up earlier returns to them
- With the original sketches and firmware 0.2.0 the setting is ignored: deej asks once (`?caps`), gets no answer and leaves the controller alone
- After you change the pins or the number of sliders, calibrate again: the stored calibration belongs to the old pins

> If you change the firmware's scaling, calibrate again: the calibration stores the raw values it saw.

## Running deej

1. Download the release zip, or [build from source](#building-from-source)
2. Keep `deej.exe` and `config.yaml` in the **same folder**. deej looks for `config.yaml` next to the executable (or where `--config <path>` points)
3. Start `deej.exe`. It runs in the system tray

Command-line options: `--config <path>`, `--verbose` / `-v` (log every serial line).

### Tray menu

| Entry | What it does |
|-------|--------------|
| Controller: ... | Connection status (connected, connecting, not connected) |
| Settings... | Opens the settings page in your browser |
| Edit configuration | Opens `config.yaml` in Notepad |
| Start with Windows | Switches autostart on or off. It shows the real state from the system |
| Calibrate sliders... | Guided three-position calibration |
| Reset slider calibration | Removes the calibration (kept as `calibration.yaml.bak`) |
| Re-scan audio sessions | Refreshes the app list if something is stuck |
| Quit | Stops deej |

### Settings page

*Settings...* starts a small web server on `127.0.0.1` (random port, secret token) and opens it in your browser. It shows live slider bars and the connection state, and edits mappings, port, noise reduction, autostart and calibration. The volume curve (linear or logarithmic, with a live dB hint, and a curve per slider) is in the sections **Behaviour** and **Sliders**. Saving changes only the lines you changed in `config.yaml`, keeps comments, and writes `config.yaml.bak` the first time. The server stops after 10 minutes without use.

### Autostart

Windows: the tray switch writes the `deej` value under `HKCU\Software\Microsoft\Windows\CurrentVersion\Run` (it also appears in Task Manager under Startup apps). If you move the folder, start deej once by hand and it repairs the entry. Linux: `~/.config/autostart/deej.desktop`.

## Configuration

`config.yaml` is plain YAML and reloads while deej runs. A commented sample is in [`config.yaml.example`](./config.yaml.example). `config.yaml` itself is git-ignored, so your settings never end up in a commit.

```yaml
slider_mapping:
  0: master
  1: chrome.exe
  2: spotify.exe
  3: discord.exe
  4: deej.unmapped

invert_sliders: false
com_port: auto
baud_rate: 9600
noise_reduction: default
```

| Key | Meaning | Default |
|-----|---------|---------|
| `slider_mapping` | Slider number (counted from 0) to one target or a list of targets | none |
| `invert_sliders` | Top of the slider is 0 % | `false` |
| `com_port` | `auto`, or a fixed port like `COM4` or `/dev/ttyACM0` | `auto` |
| `baud_rate` | Only matters for UART boards. A native USB board such as the ESP32-C3 ignores it | `9600` |
| `noise_reduction` | `low`, `default` or `high` | `default` |
| `reconnect_max_interval_seconds` | Longest pause between reconnect attempts | `10` |
| `connection_timeout_seconds` | Renew the connection if the controller sends nothing for this long. `0` turns it off | `5` |
| `volume_curve` | How slider positions become volumes: `linear` (as is) or `log` (like a mixing console fader, the whole travel is audible) | `linear` |
| `volume_curve_range_db` | How many dB the `log` curve spans from top to bottom (10 to 80, bigger is steeper) | `20` |
| `slider_curves` | A curve for single sliders, e.g. `0: log` | none |
| `usb_ids` | USB `VID:PID` list for auto detection (`*` accepts any product). Without it deej uses a built-in list: Espressif, CP210x, CH340, FTDI, Arduino | built-in |
| `controller.pins` | GPIO numbers of the sliders, slider 0 first (the length is the slider count). Needs firmware 0.3.0 or newer, see [Firmware](#choosing-the-slider-pins-from-deej) | firmware defaults |

Special targets: `master`, `mic`, `deej.unmapped` (all apps not bound to a slider). Windows only: `system` (system sounds), `deej.current` (active window), or a device's full name such as `Speakers (Realtek High Definition Audio)`.

### Files deej writes

| File | Purpose |
|------|---------|
| `logs\deej-latest-run.log` | Log of the latest run (next to the executable) |
| `calibration.yaml` | Slider calibration, next to `config.yaml` |
| `config.yaml.bak` | Copy of your config before the settings page first changed it |

## Calibration

Sliders are rarely perfect: the ESP32 ADC does not reach exactly 0 and 1023, and the middle position is seldom 50 %. The calibration records the raw value at 100 %, 50 % and 0 % for every slider and maps readings between those points linearly.

1. Tray: **Calibrate sliders...** (or the button on the settings page). The controller must be connected
2. When the notification says so, move **all** sliders to 100 %, hold still for about a second, then to 50 %, then to 0 %
3. deej saves `calibration.yaml`. App volumes do not change while you calibrate

You can edit `calibration.yaml` by hand. It reloads automatically. A broken slider blocks saving all of them, so unplug or fix it first.

## Troubleshooting

- **`deej.exe` does not start or crashes:** read `logs\deej-latest-run.log`. `deej-debug.exe` is the same build with a console window
- **"Can't find configuration":** put `config.yaml` next to `deej.exe`, or start with `--config <path>`
- **"Can't find your controller":** check the cable, close the Arduino serial monitor and other programs that hold the port. deej keeps trying and connects as soon as the controller appears
- **Auto detection finds the wrong device:** set `com_port: COM4` or restrict `usb_ids`
- **Volume jumps or flickers:** raise `noise_reduction`, add a capacitor, and calibrate again
- **A slider is reported as faulty:** check its wiring. deej keeps its last good value until it calms down
- **The settings page says the server is gone:** it stopped after 10 minutes idle. Click **Settings...** again

## Serial protocol

Text lines terminated by CRLF, at 9600 baud for UART boards:

```
512|0|1023|300|771        slider values 0..1023 (the original deej protocol)
!info|boot|fw=0.2.0 ...    status from the firmware (ignored by the original client)
!err|slider_fault|3        problem report, counted from slider 0
```

Firmware 0.3.0 and newer also read lines from the PC (CRLF or LF, 64 characters at most, anything else is ignored). deej sends them only after it recognised the controller:

```
?caps                           ->  !caps|1|fw=0.3.0|pins=0,1,2,3,4|max=8
!set|pins|0,2,4                 ->  !ok|set|pins            (or !err|set_invalid|pins)
!apply                          ->  !ok|apply               (a full slider line follows)
!defaults                       ->  !ok|defaults
```

The details are in [ADR-0006](./docs/adr/0006-firmware-protokoll-esp32.md) and [ADR-0010](./docs/adr/0010-firmware-diagnose.md).

## Building from source

You need Go 1.16 or newer. The module has `go 1.16` in `go.mod`.

```bash
go build ./...
go test -race ./pkg/...
```

Windows build scripts are in [`pkg/deej/scripts`](./pkg/deej/scripts):

- `build-dev.bat` builds `deej-dev.exe` (console window, debug log)
- `build-release.bat` builds `deej-release.exe` (no console, info log)

The version shown in the log comes from `git describe`, so tag the commit first (for example `git tag -a v0.10.1 -m "..."`).

Linux needs `libgtk-3-dev` and `libappindicator3-dev` for the tray. The Linux code has not been run in this fork.

Layout: `pkg/deej` is the client, `pkg/deej/gui` the settings page (embedded files in `web/`), `arduino/` the sketches, `docs/adr` the design decisions.

## License and credits

MIT, see [LICENSE](./LICENSE). deej was created by [Omri Harel](https://github.com/omriharel/deej); the copyright notice of the original author stays in the license file. The upstream [contributing note](./docs/CONTRIBUTING.md) explains why this fork exists: pull requests to upstream are not generally accepted, forks are welcome.
