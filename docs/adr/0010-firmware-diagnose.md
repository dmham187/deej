# ADR-0010: Firmware-Diagnose und genauere Messung

- **Status:** Proposed
- **Datum:** 2026-10-17
- **Betrifft:** `arduino/deej-esp32c3/deej-esp32c3.ino`, `pkg/deej/serial_messages.go`

## Kontext

Die ESP32-C3-Firmware (ADR-0006) sendet Sliderwerte und kennt Meldezeilen mit
`!`. Im Betrieb zeigten sich vier Lücken:

1. **Defekter Slider:** Ein defekter Slider 5 ließ die Kalibrierung scheitern
   (ADR-0007), ohne dass irgendwo stand, woran es liegt. Ein loser oder
   kaputter Eingang liefert unruhige Werte, die auch die Lautstärke der
   zugeordneten App herumspringen lassen würden.
2. **Unbekannter Firmwarestand:** Aus dem Log war nicht ersichtlich, welche
   Firmware gerade auf dem Chip läuft und warum er zuletzt neu gestartet ist.
3. **Messgenauigkeit:** `analogRead()` ist beim ESP32-ADC an den Rändern
   unlinear. Der Chip hat eine Werkskalibrierung (eFuse), die
   `analogReadMilliVolts()` nutzt.
4. **Hängende Firmware:** Ein Hänger der Hauptschleife blieb unbemerkt, bis
   der Client das Stille-Timeout erreichte, und der Chip erholte sich nicht
   von selbst.

`adc_fail` aus ADR-0006 hat sich als unzuverlässiger Indikator erwiesen
(`analogReadMilliVolts` meldet einen Fehler nur durch den Wert 0, den auch ein
gesunder Slider am Anschlag liefert).

## Entscheidung

1. **Slider-Fehlererkennung in der Firmware.** Pro Slider werden Sprünge
   zwischen zwei Messungen gezählt (≥ 60 von 1023, das kann eine Hand in 5 ms
   nicht). Bei ≥ 8 Sprüngen innerhalb von 1 s gilt der Slider als fehlerhaft:
   - Die Firmware meldet `!err|slider_fault|<index>` (Index ab 0 wie in
     `config.yaml`), danach höchstens einmal pro Minute erneut.
   - Der **zuletzt gesendete gute Wert wird gehalten**, damit ein defekter
     Eingang die Lautstärke nicht verändert.
   - Nach 5 s ohne Sprung gilt der Slider wieder als gesund (`!info|slider_ok|<index>`).
   Ein Slider, der dauerhaft stabil am Anschlag oder an einem festen Wert
   hängt (z. B. Leitung zu GND), ist von einem gesunden Slider am Anschlag
   nicht zu unterscheiden und wird **nicht** erkannt.
2. **Version und Neustartgrund.** `!info|boot` und `!info|hello` tragen
   `fw=<version> sliders=<n> reset=<grund>` (`power_on`, `task_wdt`, `panic`,
   `brownout`, `usb`, …). Der Client loggt den Text bereits.
3. **Kalibrierte Messung.** `analogReadMilliVolts()` mit 8 Messungen
   gemittelt, skaliert mit `ADC_FULL_SCALE_MV` (3100) auf 0–1023.
   **Folge:** Die Rohwerte ändern sich, bestehende Kalibrierungen
   (`calibration.yaml`) müssen neu aufgenommen werden.
4. **Watchdog.** `enableLoopWDT()`; der Arduino-Core füttert den Watchdog nach
   jedem `loop()`. Hängt die Schleife länger als das Task-Watchdog-Timeout
   (Core-Standard, 5 s), startet der Chip neu, USB wird neu erkannt, der Client
   verbindet sich über ADR-0003 neu und liest im `hello` `reset=task_wdt`.
5. **Client.** `!err|slider_fault|<n>` löst pro Slider eine Desktop-Meldung
   aus (Schlüssel aus Code und Text; die Entprellung aus ADR-0006 gilt je
   Slider). `adc_fail` bleibt dem Client bekannt, wird aber nicht mehr gesendet.

## Verworfen

- **Status-LED:** Das Gerät steckt im Gehäuse, die LED wäre nicht sichtbar.
- **Slider-Fehler per Rail-Erkennung** (dauerhaft 0 oder Maximum): nicht
  unterscheidbar von einem Slider am Anschlag.

## Konsequenzen

- Positiv: Defekte Eingänge sind benannt und beeinflussen die Lautstärke nicht.
- Positiv: Im Log steht die Firmware-Version und der Neustartgrund.
- Negativ: Die Schwellwerte für „unruhig“ sind geschätzt und müssen am
  Gerät geprüft werden (zu empfindlich: gesunde Slider bei schnellem Ziehen
  melden einen Fehler; zu unempfindlich: ein defekter Slider bleibt unerkannt).
- Negativ: `ADC_FULL_SCALE_MV` ist ein Schätzwert. Liegt der ADC darunter in
  der Sättigung, erreicht der Slider nie 1023. Das gleicht die Kalibrierung
  aus; die Linearität bleibt trotzdem besser.
- Folgearbeit: Die Kalibrierung könnte als fehlerhaft gemeldete Slider
  überspringen, statt komplett zu scheitern (ADR-0007).

## Offene Fragen

- Passen `JUMP_THRESHOLD = 60` und `JUMPS_FOR_FAULT = 8` zu deinen
  Slidern, ohne bei schnellem Ziehen falsch zu melden?
- Der defekte Slider 5 ist abgeklemmt. Wie verhält sich ein losgelöster
  Eingang genau? (Ein Test mit einem frei hängenden Pin wäre aufschlussreich.)

## Akzeptanzkriterien

- [ ] Im Log steht beim Verbinden `fw=0.2.0 sliders=4 reset=…`.
- [ ] Bei einem frei hängenden Eingang kommt eine Meldung, und die
      Lautstärke der zugeordneten App ändert sich nicht.
- [ ] Gesunde Slider melden auch bei schnellem Ziehen keinen Fehler.
- [ ] Nach einer neuen Kalibrierung erreichen alle Slider 0 % und 100 %.
- [ ] Hängt die Firmware (Test mit absichtlicher Endlosschleife), startet der
      Chip neu und `reset=task_wdt` erscheint im Log.
