# ADR-0012: Firmware-Einstellungen über die GUI

- **Status:** Proposed
- **Datum:** 2026-10-17
- **Betrifft:** `arduino/deej-esp32c3`, `pkg/deej/serial*.go`, `pkg/deej/gui`, Protokoll (ADR-0006)

## Kontext

In ADR-0004 war offen, ob die GUI auch die Firmware abdecken soll. Antwort des
Nutzers: **Ja.** Heute ist die Firmware fest einkompiliert, Änderungen bedeuten
Quelltext ändern und neu flashen. Das betrifft:

| Wert | Heute | Stelle im Sketch |
|------|-------|------------------|
| Anzahl der Slider und ihre Pins | 5, `A0`–`A4` | `NUM_SLIDERS`, `analogInputs` |
| Messungen pro Slider (Mittelung) | 8 | `ADC_SAMPLES` |
| Vollausschlag in mV | 3100 | `ADC_FULL_SCALE_MV` |
| Änderungsschwelle | 2 | `CHANGE_THRESHOLD` |
| Heartbeat | 1000 ms | `HEARTBEAT_MS` |
| Fehlererkennung (Sprung, Anzahl, Fenster) | 60 / 8 / 1 s | `JUMP_THRESHOLD`, ... (ADR-0010) |

Das Protokoll läuft bisher **nur vom Controller zum PC** (ADR-0006). Der Client
schreibt nichts auf die serielle Verbindung. Zusätzlich plant der Nutzer ein
Display (OLED oder größer, noch offen); auch das bräuchte einen Weg vom PC zum
Controller.

## Entscheidungstreiber

- Einstellungen ändern ohne neu zu flashen und ohne Arduino IDE.
- Die Original-Sketche und Firmware ohne diese Funktion müssen weiter laufen;
  die GUI muss erkennen, ob eine Firmware das kann.
- Ungültige Werte dürfen den Controller nicht unbrauchbar machen (Pins, die
  USB belegen, Strapping-Pins).
- Die Einstellungen gehören zum Gerät: ein anderer PC mit demselben Controller
  soll dasselbe Verhalten sehen.
- Kalibrierung (ADR-0007) hängt von den Rohwerten ab, Änderungen an Pins oder
  Skalierung müssen das berücksichtigen.

## Betrachtete Optionen

### Option A: Befehlskanal über die vorhandene serielle Verbindung, Speicherung im Controller
Der PC sendet Textzeilen, die Firmware antwortet mit `!`-Zeilen und speichert
die Werte im nichtflüchtigen Speicher (`Preferences`/NVS des ESP32).
- (+) Kein neuer Weg, nur eine Richtung mehr im bestehenden Protokoll.
- (+) Wirkt sofort, überlebt Neustart, gehört zum Gerät.
- (+) Dieselbe Strecke dient später dem Display.
- (−) Die Firmware braucht Eingabe-Parsing, Prüfung und Speicherlogik.

### Option B: Firmware aus der GUI heraus flashen
Die GUI bringt eine fertige Firmware mit und schreibt sie per `esptool`.
- (+) Auch Updates der Firmware wären möglich.
- (−) Größter Aufwand und Risiko (falscher Port, abgebrochener Vorgang).
- (−) Einstellungen blieben einkompiliert, nur das Werkzeug wäre bequemer.
- Bleibt als eigene spätere ADR denkbar.

### Option C: Sketch aus der GUI erzeugen und mit `arduino-cli` bauen
- (−) Setzt eine Toolchain beim Nutzer voraus. Verworfen.

## Entscheidung (vorgeschlagen)

**Option A**, schrittweise:

1. **Fähigkeiten melden.** Der PC sendet `?caps`. Die Firmware antwortet mit
   `!caps|<version>|<einstellung>=<min>..<max>|...` und nennt zusätzlich die
   erlaubten Pins. Antwortet sie nicht (Original-Sketch, alte Firmware),
   bleibt der Abschnitt „Controller“ in der GUI ausgeblendet. Das ist die
   Rückwärtskompatibilität: unbekannte Eingaben ignorieren die Original-Sketche.
2. **Lesen und Schreiben.** `?get` listet die aktuellen Werte, `!set|<name>|<wert>`
   setzt einen Wert, die Firmware prüft und antwortet mit `!ok` oder
   `!err|set_invalid|<name>`. `!save` schreibt in den NVS, `!reset` stellt die
   Werkseinstellungen wieder her.
3. **Zustand im Controller ist maßgeblich.** Die GUI liest ihn und zeigt ihn an,
   `config.yaml` bekommt keine Firmware-Werte.
4. **Pins prüft die Firmware.** Sie lehnt Pins ab, die nicht als ADC1-Eingang
   taugen oder von USB bzw. dem Start belegt sind. Die GUI zeigt nur die
   gemeldeten erlaubten Pins an.
5. **Änderung von Pins oder Anzahl macht die Kalibrierung ungültig.** Die GUI
   weist darauf hin und bietet die Kalibrierung an (oder setzt sie zurück).
6. **GUI:** neuer Abschnitt „Controller“ mit Version, Slider-Anzahl und Pins,
   Glättung, Schwellen und Heartbeat; erweiterte Fehlererkennungswerte unter
   „Advanced“. Speichern wirkt sofort am Gerät.

Die konkrete Liste der Einstellungen und das Zeilenformat werden bei der
Umsetzung festgelegt und in dieser ADR ergänzt.

## Konsequenzen

- Die Firmware liest erstmals vom PC. Das braucht nicht blockierendes Parsen in
  `loop()` und Obergrenzen für Zeilenlängen, damit Müll auf der Leitung nichts
  zerstört.
- Die Arrays für Slider werden auf eine feste Obergrenze dimensioniert
  (z. B. 8) statt auf `NUM_SLIDERS`. Der C3 Super Mini hat nur fünf ADC1-Pins.
- Der Client schreibt zum ersten Mal auf die serielle Verbindung. Das gehört in
  den Supervisor (ADR-0003) und darf nie den Lesepfad blockieren.
- Beim Öffnen des Ports (Auto-Erkennung, ADR-0002) bleibt die Verbindung
  passiv. `?caps` wird erst nach der Verifikation gesendet.
- Das Protokoll braucht eine Versionsnummer, damit spätere Erweiterungen
  (Display) erkennbar sind.
- Die Original-Firmware wird nicht verändert.

## Offene Fragen

- **Welche Einstellungen genau?** Vorschlag: Anzahl und Pins, Mittelung,
  Änderungsschwelle, Heartbeat; Fehlererkennung nur erweitert. Was fehlt oder ist
  überflüssig?
- **Soll die GUI die Firmware auch flashen können (Option B)?** Das wäre eine
  eigene ADR.
- **Display:** Sobald entschieden ist, ob OLED oder größer, ist zu prüfen, ob das
  Befehlsformat dafür reicht oder getrennte Nachrichten nötig sind.
- Soll die Firmware beim Start ein Zeitfenster anbieten, in dem sie auf
  Konfiguration wartet, oder jederzeit antworten? (Vorschlag: jederzeit.)
- Wie wird mit zwei Quellen für die Slider-Anzahl umgegangen, wenn der Client
  eine andere Zahl erkennt als die Firmware meldet?

## Akzeptanzkriterien

- [ ] Die GUI erkennt, ob die Firmware Einstellungen unterstützt, und blendet den
      Abschnitt sonst aus.
- [ ] Eine Änderung der Slider-Anzahl wirkt ohne Neuflashen und bleibt nach dem
      Trennen und Wieder-Anstecken erhalten.
- [ ] Ungültige Werte und Pins werden von Firmware und GUI abgelehnt, das Gerät
      bleibt nutzbar.
- [ ] Original-Sketche und die Firmware 0.2.0 laufen unverändert weiter.
- [ ] Nach einer Pin-Änderung weist die GUI auf die Kalibrierung hin.
- [ ] Tests mit simuliertem Port für Parsing und Fehlerfälle; kein Blockieren des
      Lesepfads durch Schreibvorgänge.
