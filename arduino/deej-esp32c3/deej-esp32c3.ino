// deej firmware for the ESP32-C3 Super Mini (see docs/adr/0006-firmware-protokoll-esp32.md)
//
// Board:  "Nologo ESP32C3 Super Mini" (or any ESP32-C3), "USB CDC On Boot: Enabled"
// Wiring: sliders on A0..A4 (GPIO0..GPIO4, all ADC1), 3.3V and GND
//
// Protocol (text lines, CRLF terminated, compatible with the original deej client):
//   v0|v1|v2|v3|v4      slider values 0..1023. Sent when a slider moved, and at least
//                       once per HEARTBEAT_MS so the PC can tell "idle" from "dead"
//   !info|boot          the firmware just started
//   !info|hello         the PC opened the serial port (the full slider line follows)
//   !err|adc_fail       reading a slider failed (repeated at most every ERROR_REPORT_MS)
// Lines starting with "!" are ignored by the original deej client.

const int NUM_SLIDERS = 5;
const int analogInputs[NUM_SLIDERS] = {A0, A1, A2, A3, A4};

// the ADC is noisy: average several reads per slider
const int ADC_SAMPLES = 8;

// minimum change (in 0..1023 units) that counts as a slider move
const int CHANGE_THRESHOLD = 2;

const unsigned long HEARTBEAT_MS = 1000;
const unsigned long LOOP_DELAY_MS = 5;
const unsigned long ERROR_REPORT_MS = 10000;
const unsigned long USB_WAIT_MS = 2000;

int currentValues[NUM_SLIDERS];
int sentValues[NUM_SLIDERS];

unsigned long lastSendMs = 0;
unsigned long lastErrorMs = 0;
bool reportedError = false;
bool hostConnected = false;
bool adcFailed = false;

void setup() {
  for (int i = 0; i < NUM_SLIDERS; i++) {
    pinMode(analogInputs[i], INPUT);
    sentValues[i] = -1;
  }

  // the baud rate is irrelevant for native USB, it only matters for UART boards
  Serial.begin(9600);

  // give the PC a moment to open the port, but don't hang if nobody does
  unsigned long start = millis();
  while (!Serial && millis() - start < USB_WAIT_MS) {
    delay(10);
  }

  Serial.print("!info|boot\r\n");
}

void loop() {
  bool connected = Serial;  // true while the PC has the port open
  bool justConnected = connected && !hostConnected;
  hostConnected = connected;

  readSliders();

  // writing without a listener can stall on native USB, so stay quiet until the PC is there
  if (connected) {
    if (justConnected) {
      Serial.print("!info|hello\r\n");
    }

    unsigned long now = millis();

    if (justConnected || slidersMoved() || now - lastSendMs >= HEARTBEAT_MS) {
      sendSliderValues();
      lastSendMs = now;

      for (int i = 0; i < NUM_SLIDERS; i++) {
        sentValues[i] = currentValues[i];
      }
    }

    reportErrors(now);
  }

  delay(LOOP_DELAY_MS);
}

// reads all sliders as 0..1023 (the ESP32 ADC delivers 12 bits, so divide by 4)
void readSliders() {
  adcFailed = false;

  for (int i = 0; i < NUM_SLIDERS; i++) {
    long sum = 0;

    for (int s = 0; s < ADC_SAMPLES; s++) {
      int raw = analogRead(analogInputs[i]);

      if (raw < 0) {
        adcFailed = true;
        raw = 0;
      }

      sum += raw;
    }

    currentValues[i] = constrain((int)(sum / ADC_SAMPLES / 4), 0, 1023);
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

void reportErrors(unsigned long now) {
  if (!adcFailed) {
    reportedError = false;
    return;
  }

  if (!reportedError || now - lastErrorMs >= ERROR_REPORT_MS) {
    Serial.print("!err|adc_fail\r\n");
    lastErrorMs = now;
    reportedError = true;
  }
}
