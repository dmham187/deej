# ADR-0003: Automatisches Wiederverbinden

- **Status:** Accepted
- **Datum:** 2026-10-17
- **Betrifft:** `pkg/deej/serial.go`, `pkg/deej/deej.go`, `pkg/deej/tray.go`

## Kontext

Beobachtetes Verhalten im Upstream-Code (Commit `9c0307b`):

1. **Verlust im Betrieb:** In `SerialIO.readLine` endet die Lese-Goroutine bei
   jedem Lesefehler (z. B. USB abgezogen) per `return`. Der `select` in
   `Start()` wartet weiter auf `lineChannel`, der nie wieder etwas liefert und
   nie geschlossen wird. Ergebnis: deej läuft weiter, reagiert nicht mehr auf
   Slider, es gibt weder Meldung noch Wiederverbindung. `connected` bleibt
   `true`.
2. **Start ohne Controller:** Schlägt der erste `Start()` fehl (Port belegt
   oder nicht vorhanden), meldet deej das und **beendet sich**.
3. **Aufräumen:** Nach `close()` läuft die `for`/`select`-Schleife weiter
   (kein `return`), die Goroutine leckt.
4. **Zustand:** `connected`, `conn` und `lastKnownNumSliders` werden aus
   mehreren Goroutinen ohne Synchronisation gelesen und geschrieben.

Typische Auslöser in der Praxis: Kabel gezogen, USB-Hub-Standby, Rechner
Standby/Ruhezustand, Brownout oder Reset des ESP, Firmware-Flash über
dieselbe Schnittstelle.

## Entscheidungstreiber

- deej soll ohne Benutzereingriff wieder arbeiten, sobald der Controller
  zurück ist, auch wenn er beim Start noch gar nicht angeschlossen war.
- Nach dem Wiederverbinden müssen die Lautstärken **neu synchronisiert**
  werden (Sliderstände können sich geändert haben).
- Keine Benachrichtigungs-Flut bei wiederholten Fehlversuchen.
- Der Zustand soll für Tray und GUI sichtbar sein.

## Betrachtete Optionen

### Option A: Minimal-Patch
Bei Lesefehler `close()` aufrufen und `Start()` in einer Schleife wiederholen.
Wenig Code, lässt aber die Zustands-Races und das Startverhalten bestehen.

### Option B: Verbindungs-Supervisor mit Zustandsautomat
Eine einzelne Goroutine besitzt die Verbindung und durchläuft die Zustände
`Disconnected → Discovering → Connecting → Connected → Disconnected`.
Alle Fehler führen in `Disconnected` mit Backoff. Zustandsänderungen werden
über einen Event-Kanal veröffentlicht.

### Option C: Auf OS-Geräteereignisse (Hotplug) reagieren
Windows `WM_DEVICECHANGE` bzw. Linux udev. Schnell, aber plattformspezifisch
und aufwendig; Polling reicht für dieses Anwendungsprofil.

## Entscheidung (vorgeschlagen)

**Option B**, Hotplug (C) ausdrücklich verworfen.

- Der Supervisor ist der einzige Besitzer von `conn`. Lesefehler und EOF
  beenden die Verbindung, schließen sie sauber und lösen den
  Wiederverbindungszyklus aus.
- **Backoff:** 1 s, 2 s, 4 s, 8 s, danach konstant 10 s, bis zum Erfolg.
  Unbegrenzte Versuche. Bei jedem Versuch läuft die Port-Erkennung aus
  ADR-0002 (der Port kann sich geändert haben).
- **Kein Beenden mehr** bei erstem Verbindungsfehler. Fehler „Port belegt“
  und „Port existiert nicht“ sind Zustände, keine Abbruchgründe.
- **Stille Verbindungsabbrüche:** Kommen länger als ein konfigurierbares
  Timeout (Default 5 s) keine gültigen Zeilen mehr, gilt die Verbindung als
  tot und wird neu aufgebaut. Das setzt voraus, dass die Firmware
  kontinuierlich sendet (Upstream-Sketch tut das alle ~10 ms).
- **Resync:** Nach jedem erfolgreichen Verbindungsaufbau wird
  `lastKnownNumSliders = 0` gesetzt, damit alle Slider einmal neu gemeldet
  werden (bestehender Mechanismus in `handleLine`).
- **Benachrichtigungen:** Genau eine bei Verlust („Controller getrennt“),
  genau eine bei Wiederherstellung. Keine bei jedem Fehlversuch.
- **Status:** `SerialIO` veröffentlicht den Zustand (`Disconnected`,
  `Connecting`, `Connected`) mit letztem Fehler. Tray-Tooltip/Icon und die GUI
  (ADR-0004) lesen diesen Status.
- **Synchronisation:** Zustand wird hinter Mutex bzw. über den Supervisor-
  Kanal geführt; die Races aus Punkt 4 entfallen.
- **Konfigurationsänderung** (Port/Baudrate) löst einen kontrollierten
  Neuaufbau über denselben Supervisor aus statt `Stop()` + `Start()`.

Neue optionale Config-Schlüssel (alle mit Defaults):

```yaml
reconnect_max_interval_seconds: 10
connection_timeout_seconds: 5
```

## Konsequenzen

- Positiv: Der in dieser Anfrage geforderte Betrieb ohne Eingriff, auch bei
  Standby/Resume und beim Start ohne Controller.
- Positiv: Behebt nebenbei Goroutine-Leck und Races.
- Negativ: Größerer Umbau von `serial.go` (Merge-Konflikte mit Upstream
  möglich, siehe ADR-0001).
- Risiko: Polling alle 10 s im Dauerbetrieb ohne Controller ist vernachlässigbar,
  aber bei vielen belegten Ports ist die Erkennung (ADR-0002) zu
  drosseln.
- Folgearbeit: `Stop()` muss blockierungsfrei sein (aktuell sendet es auf
  einen ungepufferten Kanal; ohne lauschende Goroutine blockiert es).

## Ergänzung 2026-10-17: Umsetzung und Firmware-Verhalten

Umgesetzt auf Branch `feature/auto-reconnect` (Supervisor in `serial.go`,
Tests in `serial_test.go`, Status im Tray). Beim ersten fehlgeschlagenen
Verbindungsversuch gibt es **eine** Benachrichtigung, danach keine mehr bis
zum Verlust einer bestehenden Verbindung.

Die Upstream-Firmware sendet **kontinuierlich alle 10 ms**, nicht bei Änderung.
Gewünscht ist Senden bei Änderung. Dann darf das Stille-Timeout nicht auf
„Sliderbewegung“ warten, sondern braucht einen **Heartbeat der Firmware**:
siehe [ADR-0006](0006-firmware-protokoll-esp32.md). Bis die neue Firmware
existiert, gilt `connection_timeout_seconds: 0` für Firmware, die nur bei
Änderung sendet.

## Offene Fragen

- Verhalten bei Systemstandby: Reicht Backoff, oder sollen wir Power-Events
  auswerten? (Am echten Rechner zu prüfen.)

## Akzeptanzkriterien

- [ ] Controller im Betrieb abziehen → Tray zeigt „getrennt“, eine
      Benachrichtigung; Wiedereinstecken → Verbindung binnen ≤ 10 s, Slider
      wirken sofort wieder.
- [ ] deej ohne angeschlossenen Controller starten → läuft weiter, verbindet
      sich nach dem Einstecken.
- [ ] Rechner Standby/Resume → Verbindung stellt sich selbstständig wieder her.
- [ ] Beenden über Tray funktioniert in jedem Zustand ohne Hänger.
- [ ] `go test -race` für den Supervisor mit simuliertem Port ist grün.
