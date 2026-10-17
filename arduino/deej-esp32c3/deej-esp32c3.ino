// deej firmware for the ESP32-C3 Super Mini (see docs/adr/0006-firmware-protokoll-esp32.md,
// docs/adr/0010-firmware-diagnose.md and docs/adr/0012-firmware-konfiguration-ueber-gui.md)
//
// Board:  "Nologo ESP32C3 Super Mini" (or any ESP32-C3), "USB CDC On Boot: Enabled"
// Wiring: 5 sliders on A0..A4 (GPIO0..GPIO4, all ADC1), 3.3V and GND. The deej client can change which pins
//         are used and how many sliders there are (see "Commands" below), without flashing
//
// Protocol (text lines, CRLF terminated, compatible with the original deej client):
//   v0|v1|v2|v3|v4      slider values 0..1023. Sent when a slider moved, and at least
//                       once per HEARTBEAT_MS so the PC can tell "idle" from "dead"
//   !info|boot|<text>   the firmware just started
//   !info|hello|<text>  the PC opened the serial port (the full slider line follows)
//                       <text> is "fw=<version> sliders=<n> reset=<why the chip last restarted>"
//   !err|slider_fault|<index>   slider <index> (counted from 0) reads erratically, e.g. a loose wire
//                       or a broken potentiometer. Its last good value is held until it calms down
//   !info|slider_ok|<index>     that slider calmed down and is used again
// Lines starting with "!" are ignored by the original deej client.
//
// Commands (PC -> controller, text lines, CRLF or LF terminated, 64 characters at most). Nothing is stored:
// after a restart the built-in defaults apply until the PC sends its settings again. Without any command
// this firmware behaves like 0.2.0. The parsing is in deej_protocol.h
//   ?caps                          -> !caps|1|fw=<version>|pins=<allowed GPIOs>|max=<most sliders>
//   !set|pins|<gpio>,<gpio>,...    -> !ok|set|pins            stage the slider pins, slider 0 first (not used yet)
//                                     !err|set_invalid|pins   if the list is invalid; nothing changes
//   !apply                         -> !ok|apply               use the staged pins now (a sliders line follows)
//   !defaults                      -> !ok|defaults            built-in pins, applied at once
// Anything else is ignored.

#include <esp_system.h>

#include "deej_protocol.h"

#define FW_VERSION "0.3.0"

// the most sliders the arrays can hold
const int MAX_SLIDERS = 8;

// slider pins used until the PC says otherwise (GPIO numbers), and how many there are
const int DEFAULT_PINS[] = {A0, A1, A2, A3, A4};
const int DEFAULT_SLIDER_COUNT = sizeof(DEFAULT_PINS) / sizeof(DEFAULT_PINS[0]);

// GPIOs the PC may choose from. ESP32-C3 Super Mini: the ADC1 inputs GPIO0..GPIO4. GPIO5 is ADC2 (unreliable),
// GPIO8/GPIO9 are strapping pins and GPIO18/GPIO19 are the USB lines. Other boards: change this list
const int ALLOWED_PINS[] = {0, 1, 2, 3, 4};
const int ALLOWED_PIN_COUNT = sizeof(ALLOWED_PINS) / sizeof(ALLOWED_PINS[0]);

// in use right now
int sliderCount = DEFAULT_SLIDER_COUNT;
int sliderPins[MAX_SLIDERS];

// staged by "!set", used by "!apply" (0 = nothing staged)
int stagedPins[MAX_SLIDERS];
int stagedCount = 0;

LineReader commandLine;

// bytes read from the PC per loop(), so that a flood of input can't slow the sliders down
const int MAX_COMMAND_BYTES_PER_LOOP = 32;

// the ADC is noisy: average several reads per slider
const int ADC_SAMPLES = 8;

// voltage (in millivolts, as measured by the factory-calibrated ADC) that counts as 1023.
// The calibrated read is more linear than the raw one, especially near both ends
const int ADC_FULL_SCALE_MV = 3100;

// minimum change (in 0..1023 units) that counts as a slider move
const int CHANGE_THRESHOLD = 2;

// a hand can't move a slider this far between two reads, so many such jumps mean a faulty input
const int JUMP_THRESHOLD = 60;
const int JUMPS_FOR_FAULT = 8;
const unsigned long FAULT_WINDOW_MS = 1000;
const unsigned long FAULT_CLEAR_MS = 5000;
const unsigned long FAULT_REPORT_MS = 60000;

const unsigned long HEARTBEAT_MS = 1000;
const unsigned long LOOP_DELAY_MS = 5;
const unsigned long USB_WAIT_MS = 2000;

int currentValues[MAX_SLIDERS];
int sentValues[MAX_SLIDERS];

// per-slider fault tracking
int lastReads[MAX_SLIDERS];
int jumpCounts[MAX_SLIDERS];
unsigned long windowStartMs[MAX_SLIDERS];
unsigned long lastJumpMs[MAX_SLIDERS];
unsigned long lastFaultReportMs[MAX_SLIDERS];
bool faulty[MAX_SLIDERS];
bool faultReportDue[MAX_SLIDERS];
bool recoveryReportDue[MAX_SLIDERS];
int heldValues[MAX_SLIDERS];

unsigned long lastSendMs = 0;
bool hostConnected = false;

const char* resetReasonName() {
  switch (esp_reset_reason()) {
    case ESP_RST_POWERON:   return "power_on";
    case ESP_RST_EXT:       return "external";
    case ESP_RST_SW:        return "software";
    case ESP_RST_PANIC:     return "panic";
    case ESP_RST_INT_WDT:   return "int_wdt";
    case ESP_RST_TASK_WDT:  return "task_wdt";
    case ESP_RST_WDT:       return "wdt";
    case ESP_RST_DEEPSLEEP: return "deep_sleep";
    case ESP_RST_BROWNOUT:  return "brownout";
    case ESP_RST_USB:       return "usb";
    default:                return "other";
  }
}

void sendInfo(const char* code) {
  Serial.print("!info|");
  Serial.print(code);
  Serial.print("|fw=" FW_VERSION " sliders=");
  Serial.print(sliderCount);
  Serial.print(" reset=");
  Serial.print(resetReasonName());
  Serial.print("\r\n");
}

// uses the given pins from now on: resets everything that belongs to a slider and makes the next loop()
// send a complete slider line. Callers pass validated pins (1..MAX_SLIDERS entries, all in ALLOWED_PINS)
void applyPins(const int* pins, int count, unsigned long now) {
  sliderCount = count;

  for (int i = 0; i < MAX_SLIDERS; i++) {
    sliderPins[i] = i < count ? pins[i] : 0;
    currentValues[i] = 0;
    sentValues[i] = -1;
    lastReads[i] = -1;
    jumpCounts[i] = 0;
    windowStartMs[i] = now;
    lastJumpMs[i] = 0;
    lastFaultReportMs[i] = 0;
    faulty[i] = false;
    faultReportDue[i] = false;
    recoveryReportDue[i] = false;
    heldValues[i] = 0;

    if (i < count) {
      pinMode(sliderPins[i], INPUT);
    }
  }

  // send right away (sentValues of -1 would trigger it as well)
  lastSendMs = 0;
}

void setup() {
  applyPins(DEFAULT_PINS, DEFAULT_SLIDER_COUNT, 0);

  // the baud rate is irrelevant for native USB, it only matters for UART boards
  Serial.begin(9600);

  // restart by itself if loop() ever hangs (the Arduino core feeds the watchdog after each loop())
  enableLoopWDT();

  // give the PC a moment to open the port, but don't hang if nobody does
  unsigned long start = millis();
  while (!Serial && millis() - start < USB_WAIT_MS) {
    delay(10);
  }

  sendInfo("boot");
}

void loop() {
  bool connected = Serial;  // true while the PC has the port open
  bool justConnected = connected && !hostConnected;
  hostConnected = connected;

  unsigned long now = millis();

  // commands first: after "!apply" this very round reads the new pins and sends the full line
  if (connected) {
    readCommands(now);
  }

  readSliders(now);

  // writing without a listener can stall on native USB, so stay quiet until the PC is there
  if (connected) {
    if (justConnected) {
      sendInfo("hello");
    }

    if (justConnected || slidersMoved() || now - lastSendMs >= HEARTBEAT_MS) {
      sendSliderValues();
      lastSendMs = now;

      for (int i = 0; i < sliderCount; i++) {
        sentValues[i] = currentValues[i];
      }
    }

    reportFaults(now);
  }

  delay(LOOP_DELAY_MS);
}

// reads what the PC sent (a few bytes per round) and acts on complete lines
void readCommands(unsigned long now) {
  for (int budget = MAX_COMMAND_BYTES_PER_LOOP; budget > 0 && Serial.available() > 0; budget--) {
    int c = Serial.read();

    if (c >= 0 && commandLine.feed((char)c)) {
      handleCommand(commandLine.line(), now);
    }
  }
}

void handleCommand(const char* line, unsigned long now) {
  int pins[MAX_SLIDERS];
  int count = 0;

  switch (parseCommand(line, ALLOWED_PINS, ALLOWED_PIN_COUNT, MAX_SLIDERS, pins, &count)) {
    case CMD_CAPS:
      sendCaps();
      break;

    case CMD_SET_PINS:
      stagedCount = count;
      for (int i = 0; i < count; i++) {
        stagedPins[i] = pins[i];
      }
      Serial.print("!ok|set|pins\r\n");
      break;

    case CMD_SET_PINS_BAD:
      Serial.print("!err|set_invalid|pins\r\n");
      break;

    case CMD_APPLY:
      if (stagedCount > 0) {
        applyPins(stagedPins, stagedCount, now);
        stagedCount = 0;
      }
      Serial.print("!ok|apply\r\n");
      break;

    case CMD_DEFAULTS:
      stagedCount = 0;
      applyPins(DEFAULT_PINS, DEFAULT_SLIDER_COUNT, now);
      Serial.print("!ok|defaults\r\n");
      break;

    default:
      break;
  }
}

void sendCaps() {
  Serial.print("!caps|");
  Serial.print(PROTOCOL_VERSION);
  Serial.print("|fw=" FW_VERSION "|pins=");

  for (int i = 0; i < ALLOWED_PIN_COUNT; i++) {
    if (i > 0) {
      Serial.print(',');
    }

    Serial.print(ALLOWED_PINS[i]);
  }

  Serial.print("|max=");
  Serial.print(MAX_SLIDERS);
  Serial.print("\r\n");
}

// averaged, calibrated read of one slider as 0..1023
int readSlider(int pin) {
  long sum = 0;

  for (int s = 0; s < ADC_SAMPLES; s++) {
    sum += analogReadMilliVolts(pin);
  }

  long value = sum / ADC_SAMPLES * 1023 / ADC_FULL_SCALE_MV;

  return constrain((int)value, 0, 1023);
}

// reads all sliders, and watches each one for erratic behaviour
void readSliders(unsigned long now) {
  for (int i = 0; i < sliderCount; i++) {
    int value = readSlider(sliderPins[i]);

    updateFaultState(i, value, now);

    currentValues[i] = faulty[i] ? heldValues[i] : value;
  }
}

void updateFaultState(int i, int value, unsigned long now) {
  if (lastReads[i] >= 0 && abs(value - lastReads[i]) >= JUMP_THRESHOLD) {
    jumpCounts[i]++;
    lastJumpMs[i] = now;
  }

  lastReads[i] = value;

  if (now - windowStartMs[i] >= FAULT_WINDOW_MS) {
    if (!faulty[i] && jumpCounts[i] >= JUMPS_FOR_FAULT) {
      faulty[i] = true;
      faultReportDue[i] = true;
      lastFaultReportMs[i] = now;

      // keep what the PC last saw, a broken input must not move the volume around
      heldValues[i] = sentValues[i] >= 0 ? sentValues[i] : value;
    }

    jumpCounts[i] = 0;
    windowStartMs[i] = now;
  }

  if (faulty[i] && now - lastJumpMs[i] >= FAULT_CLEAR_MS) {
    faulty[i] = false;
    recoveryReportDue[i] = true;
  }
}

// true if any slider changed enough since the last line we sent
bool slidersMoved() {
  for (int i = 0; i < sliderCount; i++) {
    int difference = abs(currentValues[i] - sentValues[i]);

    if (difference >= CHANGE_THRESHOLD) {
      return true;
    }

    // always report the end stops exactly, even for a one-unit change
    if (difference > 0 && (currentValues[i] == 0 || currentValues[i] == 1023)) {
      return true;
    }
  }

  return false;
}

void sendSliderValues() {
  for (int i = 0; i < sliderCount; i++) {
    Serial.print(currentValues[i]);

    if (i < sliderCount - 1) {
      Serial.print('|');
    }
  }

  Serial.print("\r\n");
}

// tells the PC about faulty sliders: once when detected, then once a minute while it lasts
void reportFaults(unsigned long now) {
  for (int i = 0; i < sliderCount; i++) {
    if (faulty[i] && !faultReportDue[i] && now - lastFaultReportMs[i] >= FAULT_REPORT_MS) {
      faultReportDue[i] = true;
      lastFaultReportMs[i] = now;
    }

    if (faultReportDue[i]) {
      Serial.print("!err|slider_fault|");
      Serial.print(i);
      Serial.print("\r\n");
      faultReportDue[i] = false;
    }

    if (recoveryReportDue[i]) {
      Serial.print("!info|slider_ok|");
      Serial.print(i);
      Serial.print("\r\n");
      recoveryReportDue[i] = false;
    }
  }
}
