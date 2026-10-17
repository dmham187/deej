# ADR-0007: Slider-Kalibrierung

- **Status:** Accepted
- **Datum:** 2026-10-17
- **Betrifft:** `pkg/deej/calibration*.go` (neu), `pkg/deej/serial.go`, `pkg/deej/tray.go`, `pkg/deej/deej.go`

## Kontext

`SerialIO.handleLine` rechnet jeden Rohwert linear um: `raw / 1023`, dann
`util.NormalizeScalar` (abgerundet auf 2 Nachkommastellen), optional
`1 - x` bei `invert_sliders`, danach das Rauschfilter-Gate
(`util.SignificantlyDifferent`). Das setzt voraus, dass ein Slider den vollen
Bereich 0..1023 linear ausnutzt.

Am ESP32-C3 (ADR-0006) stimmt das nicht:

- Der ADC ist nichtlinear und erreicht die Enden selten exakt. Ein Slider am
  unteren/oberen Anschlag liefert z. B. 12 bzw. 1010, die Mittelstellung nicht
  511. Folge: die Lautstärke erreicht weder 0 % noch 100 %, und die Mitte ist
  verschoben.
- Je nach Verdrahtung kann der Rohwert am „oberen“ Anschlag der kleinere sein.
  Dafür gibt es bisher nur den globalen Schalter `invert_sliders`.

Gewünscht: Jeder Slider wird an drei Positionen (100 %, 50 %, 0 %) vermessen;
aus den Rohwerten wird eine stückweise lineare Abbildung gebildet.

## Entscheidungstreiber

- Ohne Kalibrierung muss sich deej **exakt wie bisher** verhalten.
- Eine fehlende oder kaputte Kalibrierung darf den Start nie verhindern.
- `config.yaml` ist handgepflegt (Kommentare!) und wird per fsnotify neu
  geladen; Programm-Schreibzugriffe sollen sie nicht anfassen.
- Die Erfassung muss ohne die (noch nicht vorhandene) GUI funktionieren,
  die GUI (ADR-0004) soll dieselbe Logik später wiederverwenden.
- Wenig Eingriffe in `serial.go`/`config.go`/`tray.go` (Merge-Konflikte mit
  Upstream).

## Betrachtete Optionen

### Option A: Kalibrierwerte in `config.yaml`
Eine Quelle der Wahrheit. Aber: Schreiben zerstört Kommentare (viper kann sie
nicht erhalten, siehe ADR-0004), und jedes Speichern löst den Config-Reload samt
Benachrichtigung „Configuration reloaded“ aus.

### Option B: Eigene Datei `calibration.yaml` neben `config.yaml`
Maschinell erzeugte Messdaten getrennt von handgepflegten Einstellungen.
`config.yaml` bleibt unberührt; die Datei ist trotzdem lesbar und von Hand
editierbar. Nachteil: eine Datei mehr.

### Option C: `logs/preferences.yaml` (interne Config)
Existiert schon, liegt aber im Log-Verzeichnis und wird von viper nur gelesen,
nicht überwacht. Kein guter Ort für Daten, die der Nutzer behalten will.

## Entscheidung (vorgeschlagen)

**Option B.** Pfad `calibration.yaml`, aufgelöst genauso wie `config.yaml`
(heute relativ zum Arbeitsverzeichnis; folgt automatisch der Pfadauflösung
aus ADR-0005, sobald diese umgesetzt ist).

### Datenmodell und Dateiformat

Kalibrierung ist **pro Slider** (Index in der Firmware-Reihenfolge), nicht
global: Jeder Potentiometer hat eigene Endwerte.

```yaml
version: 1
slider_count: 5          # nur informativ: Anzahl bei der Kalibrierung
sliders:
  0:
    raw_0: 12            # Rohwert bei 0 %
    raw_50: 508          # Rohwert bei 50 %
    raw_100: 1010        # Rohwert bei 100 %
  3:
    raw_0: 1012          # umgekehrte Richtung ist erlaubt
    raw_50: 530
    raw_100: 9
```

- Slider ohne Eintrag sind **unkalibriert** und nutzen die bisherige
  Abbildung `raw / 1023`. Man kann also einzelne Slider kalibrieren.
- Eine `version`, die neuer ist als bekannt, führt dazu, dass die Datei
  ignoriert wird (Log + Benachrichtigung), nicht „halb“ interpretiert.
- Werte stehen in **Hardware-Richtung**, also unabhängig von
  `invert_sliders` (siehe unten).

### Abbildung (reiner Kern, ohne I/O)

Stützpunkte `(raw_0 → 0.0)`, `(raw_50 → 0.5)`, `(raw_100 → 1.0)`,
dazwischen linear interpoliert, außerhalb auf `[0, 1]` begrenzt. Funktioniert
in beiden Richtungen (`raw_0 < raw_100` und `raw_0 > raw_100`).

- **Endschnappen:** Ergebnisse ab 0,99 werden auf 1,0 gesetzt. Grund:
  `NormalizeScalar` rundet ab, ein am Anschlag um ±3 rauschender Rohwert
  würde sonst zwischen 100 % und 99 % pendeln und die 100 % teils nie
  erreichen. Das Rauschfilter-Gate schnappt bereits an exakt 0.0/1.0.
- Danach läuft die bestehende Kette unverändert weiter (`NormalizeScalar`,
  Invertierung, Gate).

### Validierung

Pro Slider, beim Laden und vor dem Speichern:

1. Alle Werte liegen in 0..1023.
2. **Streng monoton**, in einer der beiden Richtungen:
   `raw_0 < raw_50 < raw_100` oder `raw_0 > raw_50 > raw_100`.
3. **Mindestabstand** zwischen benachbarten Punkten: 40 Rohwerte (≈ 4 % des
   Bereichs). Kleinere Abstände bedeuten fast sicher, dass ein Slider nicht
   bewegt wurde oder defekt ist, und würden die Interpolation extrem steil
   machen.

Beim **Laden** wird ein ungültiger Slider-Eintrag einzeln verworfen (Log;
dieser Slider ist dann unkalibriert), gültige bleiben erhalten. Eine nicht
parsbare Datei gilt als nicht vorhanden. Beim **Erfassen** wird dagegen
alles-oder-nichts gespeichert: gibt es einen ungültigen Slider, wird nichts
geschrieben und die Meldung nennt die betroffenen Slider und den Grund.

### Wechselwirkung mit `invert_sliders`

Die Kalibrierung beschreibt die **Hardware** (Rohwert → Position 0..1) und
kommt **vor** der Invertierung: `Rohwert → Kalibrierung → [1 − x] → Gate`.
Dadurch bleibt die Kalibrierung gültig, wenn der Schalter später geändert wird.
Die Erfassung fragt in Lautstärke-Begriffen („Slider auf 100 % Lautstärke“).
Ist `invert_sliders` aktiv, liegt dieser Rohwert physikalisch bei
Hardware-Position 0; der Assistent legt ihn deshalb unter `raw_0` ab. Der
Nutzer muss das nicht wissen. Die Richtung (`raw_0 > raw_100`) ergibt sich
allein aus den gemessenen Werten.

### Wechselwirkung mit dem Rauschfilter-Gate

Die Kalibrierung wird **vor** dem Gate angewandt; das Gate arbeitet weiter auf
den Skalaren. Es ändert sich nichts an Schwellwerten. Wird die Kalibrierung
neu geladen oder gespeichert, wird eine Neusynchronisation angestoßen
(derselbe Mechanismus wie beim Config-Reload: `lastKnownNumSliders = 0`),
damit alle Lautstärken mit der neuen Abbildung neu gesetzt werden.

### Änderung der Slider-Anzahl

Einträge sind nach Index adressiert. Gibt die Firmware weniger Slider aus,
werden überzählige Einträge ignoriert; gibt sie mehr aus, sind die neuen
unkalibriert. `slider_count` dient nur einer Log-Warnung bei Abweichung. Beim
Neukalibrieren gilt die aktuell gemeldete Anzahl; die Datei wird komplett
ersetzt.

### Speicherung und Neuladen

- Laden beim Start (fehlend/ungültig → unkalibriert, Start läuft weiter) und
  bei Änderung: fsnotify auf das Verzeichnis (die Datei kann fehlen und wird
  per Rename ersetzt), Entprellen ~100 ms. Eine fehlerhaft bearbeitete Datei
  lässt die zuletzt gültige Kalibrierung aktiv und löst eine
  Benachrichtigung aus.
- Schreiben **atomar**: temporäre Datei im selben Verzeichnis, `fsync`,
  Rename über das Ziel. Auf Windows ersetzt `os.Rename` bestehende Dateien.
- „Kalibrierung zurücksetzen“ benennt die Datei in `calibration.yaml.bak` um
  (statt endgültig zu löschen) und schaltet sofort auf unkalibriert.

### Geführter Ablauf (ohne GUI)

Tray-Eintrag **„Calibrate sliders…“** startet einen Assistenten, der alle
Slider **gleichzeitig** erfasst, in drei Schritten: 100 %, 50 %, 0 %.

1. Beim Start werden die Slider-Bewegungsereignisse **ausgesetzt**: Während
   der Kalibrierung ändern Slider keine App-Lautstärken. Danach werden sie
   wieder zugelassen und eine Neusynchronisation angestoßen.
2. Pro Schritt: Benachrichtigung „Move all sliders to 100 % … hold still“ und
   Tray-Statuszeile. Nach einer kurzen Schonfrist (3 s, damit die Meldung
   gelesen werden kann) gilt ein Schritt als erfasst, wenn **alle** Slider
   1 s lang stabil sind (Streuung ≤ 8 Rohwerte je Slider). Erfasst wird der
   Median je Slider. Zusätzlich muss sich jeder Slider gegenüber dem
   vorherigen Schritt um mindestens den Mindestabstand bewegt haben, sonst
   wird weiter gewartet (verhindert, dass ein unbewegter Slider drei Mal
   denselben Wert liefert).
3. **Abbruch** über denselben Tray-Eintrag (er wird während des Laufs zu
   „Cancel calibration“); **Timeout** 60 s pro Schritt.
4. Am Ende Validierung (alle Slider), atomares Speichern, Benachrichtigung
   „Calibration saved“ bzw. eine Fehlermeldung mit Slider-Nummer.

Zweiter Tray-Eintrag **„Reset slider calibration“**.

### Interne API (für die spätere GUI)

Die Erfassung ist ein eigenständiger, tray-freier Baustein:

- `captureCalibration(ctx, rawSamples, clock, cfg, onEvent)` liest
  `RawSample`-Werte, meldet Fortschritt als `calibrationEvent` (Aufforderung,
  erfasst, fertig) und liefert die `Calibration` oder einen Fehler. Zeit
  kommt über ein `calibrationClock`-Interface, damit Tests ohne Warten laufen.
- `calibrationManager` hält die aktive Kalibrierung (threadsicher), lädt/
  speichert/überwacht die Datei und startet/bricht den Assistenten ab
  (`StartWizard`, `CancelWizard`, `Reset`).
- Die GUI (ADR-0004) ruft dieselben Methoden auf und stellt `onEvent` als
  Fortschrittsanzeige dar (z. B. per Server-Sent Events). Der Tray ist nur ein
  weiterer Konsument dieser Ereignisse.

### Roh-Zugriff in `serial.go`

`SerialIO.SubscribeToRawValues()` liefert einen **gepufferten** Kanal mit
`RawSample{At, Values []int}`; die Zustellung ist nicht blockierend (volle
Puffer verwerfen Samples). Ohne Abonnenten kostet der normale Pfad einen
atomaren Zähler-Vergleich. Dazu `SetMoveEventsSuspended(bool)`.

## Konsequenzen

- Positiv: Slider erreichen zuverlässig 0 % und 100 %, die Mitte stimmt;
  unkalibrierte Setups unverändert; `config.yaml` unberührt.
- Positiv: Der Erfassungskern ist ohne Hardware testbar und von der GUI
  wiederverwendbar.
- Negativ: Zusätzliche Datei und eigener Watcher.
- Negativ: Alles-oder-nichts beim Erfassen: ein defekter oder abgezogener
  Slider verhindert das Speichern aller Slider (siehe offene Fragen).
- Risiko: Bei einem verrauschten Slider (Streuung > 8) wird der Schritt nie
  „stabil“ und läuft in den Timeout. Toleranz ist eine Konstante.
- Folgearbeiten: Anzeige in der GUI (Roh- und kalibrierter Wert live).

## Offene Fragen

- Soll beim Erfassen ein Teil der Slider (z. B. nur die verbundenen)
  ausgewählt werden können?
- Sind 40 Rohwerte Mindestabstand und 8 Rohwerte Stabilitätstoleranz für die
  reale Hardware passend? Die Werte sind benannte Konstanten.
- Soll das Endschnappen (0,99 → 1,0) konfigurierbar sein?

## Akzeptanzkriterien

- [ ] Ohne `calibration.yaml` ist das Verhalten byte-identisch zu vorher.
- [ ] Rohwerte an den kalibrierten Punkten ergeben genau 0,0 / 0,5 / 1,0;
      darüber hinaus wird auf 0..1 begrenzt; beide Richtungen funktionieren.
- [ ] Nicht monotone oder zu nahe Punkte werden mit klarer Meldung abgelehnt.
- [ ] Defekte oder fehlende Datei verhindert den Start nicht.
- [ ] Der Assistent ändert während des Laufs keine Lautstärken und stellt sie
      danach wieder her; Abbruch und Timeout funktionieren.
- [ ] Speichern ist atomar; Änderung der Datei von Hand wird übernommen.
