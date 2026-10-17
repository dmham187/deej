# ADR-0012: Firmware-Einstellungen über die GUI

- **Status:** Proposed
- **Datum:** 2026-10-17
- **Betrifft:** `arduino/deej-esp32c3`, `pkg/deej/serial*.go`, `pkg/deej/config.go`, `pkg/deej/gui`, Protokoll (ADR-0006)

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

Alles andere, was man in deej einstellt (Zuordnung, Invertieren, Rauschfilter,
Port, Kalibrierung), liegt schon auf dem PC und berührt die Firmware nicht.

## Entscheidungstreiber

- Einstellungen ändern ohne neu zu flashen und ohne Arduino IDE.
- Die Original-Sketche und die Firmware 0.2.0 müssen weiter laufen; die GUI muss
  erkennen, ob eine Firmware das kann.
- Ungültige Werte dürfen den Controller nicht unbrauchbar machen (Pins, die
  USB belegen, Strapping-Pins).
- **Eine** Quelle für Einstellungen. Kalibrierung (ADR-0007) liegt auf dem PC und
  hängt von den Rohwerten und Pins ab.
- Der Controller muss auch ohne laufendes deej sinnvoll starten.

## Betrachtete Optionen

### Option A1: Der PC schickt die Werte bei jedem Verbinden, die Firmware hält sie nur im RAM
Die Einstellungen stehen in `config.yaml`. Sobald deej den Controller erkannt
hat, sendet es die Werte per Befehl; die Firmware übernimmt sie sofort. Ohne PC
läuft sie mit eingebauten Standardwerten.
- (+) Eine Quelle (`config.yaml`), die GUI schreibt sie bereits.
- (+) Kein NVS-Code, kein Speichern im Controller, Firmware wird einfacher.
- (+) Pin-Änderung und Kalibrierung lassen sich am selben Ort zusammen behandeln.
- (−) Die Werte liegen nicht im Gerät: Ein anderer PC oder ein serieller Monitor
  sieht nur die Standardwerte.

### Option A2: Die Firmware speichert die Werte selbst (NVS)
- (+) Das Gerät bringt seine Einstellungen überall mit.
- (−) Mehr Firmware-Code (Speichern, Zurücksetzen), zwei Orte für Einstellungen.
- (−) Pins können sich ändern, ohne dass die Kalibrierung auf dem PC es merkt.

### Option B: Firmware aus der GUI heraus flashen
Würde Updates der Firmware erlauben, ist aber aufwendig und riskant (falscher
Port, abgebrochener Vorgang) und löst die Frage der Einstellungen nicht. Bleibt als
eigene spätere ADR denkbar.

### Option C: Sketch aus der GUI erzeugen und mit `arduino-cli` bauen
Setzt eine Toolchain beim Nutzer voraus. Verworfen.

## Entscheidung (vorgeschlagen)

**Option A1.**

### Befehle (PC → Controller, Textzeilen mit CRLF)

- `?caps`: Die Firmware antwortet `!caps|<protokollversion>|fw=<version>|<einstellung>=<min>..<max>|...`
  und nennt die erlaubten Pins. Eine Firmware ohne diese Funktion antwortet nicht.
- `!set|<name>|<wert>`: setzt einen Wert im RAM. Antwort `!ok|set|<name>` oder
  `!err|set_invalid|<name>`. Die erste Fassung kennt nur `pins` (siehe unten),
  z. B. `!set|pins|0,1,2,4`.
- `!apply`: übernimmt alle gesetzten Werte auf einmal (misst ab dann mit den neuen
  Pins und der neuen Anzahl) und antwortet `!ok|apply`.
- `!defaults`: stellt die eingebauten Standardwerte wieder her.

Die Original-Sketche ignorieren eingehende Bytes. Das genaue Zeilenformat und die
Liste der Einstellungen werden bei der Umsetzung festgelegt und hier ergänzt.

### Ablauf beim Verbinden (Client)

1. Verbinden und Verifizieren wie bisher (ADR-0002, ADR-0003). Das Verifizieren
   bleibt passiv, es wird nichts gesendet.
2. Danach `?caps`. Kommt innerhalb von etwa 1,5 s keine Antwort, gilt die
   Firmware als „ohne Einstellungen“: Der Abschnitt „Controller“ der GUI bleibt
   ausgeblendet und deej arbeitet wie bisher.
3. Antwortet sie, sendet deej die Werte aus `config.yaml` (`!set`, dann `!apply`).
4. Bis `!ok|apply` bestätigt ist, **ignoriert der Client Slider-Zeilen**, damit
   Lautstärken nicht mit der falschen Anzahl oder Zuordnung flackern. Bleibt die
   Bestätigung nach einem Timeout aus, arbeitet deej mit dem, was ankommt, und
   zeigt einen Hinweis.
5. Ändert der Nutzer die Werte in der GUI, wird `config.yaml` geschrieben; der
   Hot-Reload führt dieselben Schritte 3 und 4 aus, **ohne Neustart des Controllers**.

### Verhalten des Controllers

- **Start ohne deej:** läuft mit den Standardwerten, misst, sendet aber nichts,
  solange der Port nicht offen ist (wie in 0.2.0).
- **deej beendet, Controller bleibt eingesteckt:** behält die letzten Werte im
  RAM bis zum Stromverlust. Beim nächsten Start schickt deej sie neu.
- **Neustart des ESP** (z. B. Watchdog, Strom): zurück auf Standardwerte; beim
  nächsten Verbinden schickt deej sie wieder. Der Client erkennt den Neustart
  an `!info|boot|... reset=...` und setzt die Werte erneut.
- Ein Neustart zum Übernehmen ist nicht nötig; `ESP.restart()` bleibt als
  Notlösung.

### Pins und Kalibrierung

- Die Firmware prüft Pins und lehnt solche ab, die nicht als ADC1-Eingang taugen
  oder von USB bzw. dem Start belegt sind. Die GUI bietet nur die gemeldeten
  erlaubten Pins an.
- Ändert der Nutzer Pins oder Anzahl, weist die GUI darauf hin, dass die
  Kalibrierung neu aufgenommen werden sollte (ADR-0007), und bietet sie an.

### Umfang der ersten Fassung (Entscheidung des Nutzers)

Einstellbar sind **nur die Slider-Anzahl und die genutzten Pins**. Beides ist eine
einzige Liste: die Pins in der Reihenfolge der Slider (der Eintrag an Stelle 0 ist
Slider 0). Die Anzahl ergibt sich aus der Länge der Liste. Glättung, Schwellen,
Heartbeat und die Fehlererkennung (ADR-0010) bleiben vorerst einkompilierte
Konstanten. Das Flashen aus der GUI ist **nicht** vorgesehen.

In `config.yaml`:

```yaml
controller:
  pins: [0, 1, 2, 3, 4]    # GPIO-Nummern der Slider, Slider 0 zuerst
```

Fehlt der Abschnitt, gelten die Standardwerte der Firmware.

### GUI

Neuer Abschnitt „Controller“: Version der Firmware, Slider-Anzahl und je Slider ein
Pin aus der Liste der erlaubten Pins (aus `?caps`). Speichern schreibt
`config.yaml` und löst den Ablauf oben aus.

## Konsequenzen

- Die Firmware liest erstmals vom PC: nicht blockierendes Parsen in `loop()`,
  Obergrenzen für Zeilenlängen, damit Müll auf der Leitung nichts zerstört.
- Die Arrays für Slider werden auf eine feste Obergrenze dimensioniert (z. B. 8),
  damit Anzahl und Pins im Betrieb geändert werden können. Der C3 Super Mini hat
  nur fünf ADC1-Pins.
- Der Client schreibt zum ersten Mal auf die serielle Verbindung. Das gehört in
  den Supervisor (ADR-0003) und darf den Lesepfad nie blockieren.
- Die `config.yaml` bekommt einen neuen Abschnitt für den Controller; fehlt er,
  gelten die Standardwerte der Firmware. Bestehende Configs bleiben gültig.
- Das Protokoll braucht eine Versionsnummer, damit spätere Erweiterungen
  (Display) erkennbar sind.
- Die Original-Firmware und Firmware 0.2.0 werden nicht verändert.
- Ein anderer PC mit demselben Controller hat die Einstellungen nicht, bis dort
  eine passende `config.yaml` liegt.

## Offene Fragen

Beantwortet vom Nutzer:

- **Einstellungen:** nur Slider-Anzahl und genutzte Pins.
- **Flashen aus der GUI:** nicht nötig, Option B entfällt.
- **Display:** kommt später; die Frage, ob dafür Einstellungen schon beim Start
  ohne PC gelten müssen (dann Standardwerte oder A2), wird dann gestellt.

Noch offen:

- Wie lange wartet der Client auf `?caps` und auf `!ok|apply` (Vorschlag 1,5 s
  und 1 s)?
- Wie wird mit zwei Quellen für die Slider-Anzahl umgegangen, wenn der Client
  eine andere Zahl erkennt als die Firmware meldet?

## Akzeptanzkriterien

- [ ] Die GUI erkennt, ob die Firmware Einstellungen unterstützt, und blendet den
      Abschnitt sonst aus.
- [ ] Eine Änderung der Slider-Anzahl wirkt ohne Neuflashen und ohne Neustart des
      Controllers.
- [ ] Nach Neustart des Controllers oder von deej gelten dieselben Werte wie
      zuvor, ohne Zutun des Nutzers.
- [ ] Ohne deej startet der Controller mit Standardwerten und bleibt nutzbar.
- [ ] Ungültige Werte und Pins werden von Firmware und GUI abgelehnt, das Gerät
      bleibt nutzbar.
- [ ] Original-Sketche und die Firmware 0.2.0 laufen unverändert weiter.
- [ ] Nach einer Pin-Änderung weist die GUI auf die Kalibrierung hin.
- [ ] Tests mit simuliertem Port für Parsing, Timeout und Fehlerfälle; Schreiben
      blockiert den Lesepfad nicht.
