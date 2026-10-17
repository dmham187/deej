// deej firmware for the ESP32-C3 Super Mini (see docs/adr/0006-firmware-protokoll-esp32.md
// and docs/adr/0010-firmware-diagnose.md)
//
// Board:  "Nologo ESP32C3 Super Mini" (or any ESP32-C3), "USB CDC On Boot: Enabled"
// Wiring: 5 sliders on A0..A4 (GPIO0..GPIO4, all ADC1), 3.3V and GND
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

#include <esp_system.h>

#define FW_VERSION "0.2.0"

const int NUM_SLIDERS = 5;
const int analogInputs[NUM_SLIDERS] = {A0, A1, A2, A3, A4};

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

int currentValues[NUM_SLIDERS];
int sentValues[NUM_SLIDERS];

// per-slider fault tracking
int lastReads[NUM_SLIDERS];
int jumpCounts[NUM_SLIDERS];
unsigned long windowStartMs[NUM_SLIDERS];
unsigned long lastJumpMs[NUM_SLIDERS];
unsigned long lastFaultReportMs[NUM_SLIDERS];
bool faulty[NUM_SLIDERS];
bool faultReportDue[NUM_SLIDERS];
bool recoveryReportDue[NUM_SLIDERS];
int heldValues[NUM_SLIDERS];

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
  Serial.print(NUM_SLIDERS);
  Serial.print(" reset=");
  Serial.print(resetReasonName());
  Serial.print("\r\n");
}

void setup() {
  for (int i = 0; i < NUM_SLIDERS; i++) {
    pinMode(analogInputs[i], INPUT);
    sentValues[i] = -1;
    lastReads[i] = -1;
  }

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
  readSliders(now);

  // writing without a listener can stall on native USB, so stay quiet until the PC is there
  if (connected) {
    if (justConnected) {
      sendInfo("hello");
    }

    if (justConnected || slidersMoved() || now - lastSendMs >= HEARTBEAT_MS) {
      sendSliderValues();
      lastSendMs = now;

      for (int i = 0; i < NUM_SLIDERS; i++) {
        sentValues[i] = currentValues[i];
      }
    }

    reportFaults(now);
  }

  delay(LOOP_DELAY_MS);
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
  for (int i = 0; i < NUM_SLIDERS; i++) {
    int value = readSlider(analogInputs[i]);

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
  for (int i = 0; i < NUM_SLIDERS; i++) {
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
  for (int i = 0; i < NUM_SLIDERS; i++) {
    Serial.print(currentValues[i]);

    if (i < NUM_SLIDERS - 1) {
      Serial.print('|');
    }
  }

  Serial.print("\r\n");
}

// tells the PC about faulty sliders: once when detected, then once a minute while it lasts
void reportFaults(unsigned long now) {
  for (int i = 0; i < NUM_SLIDERS; i++) {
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
