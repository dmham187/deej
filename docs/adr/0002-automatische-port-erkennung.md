# ADR-0002: Automatische Erkennung des Serial-Ports

- **Status:** Proposed
- **Datum:** 2026-10-17
- **Betrifft:** `pkg/deej/serial.go`, `pkg/deej/config.go`, `config.yaml`, `go.mod`

## Kontext

Der COM-Port steht fest in `config.yaml` (`com_port: COM4`). Er ändert sich
aber, wenn der Controller an einen anderen USB-Anschluss gesteckt wird oder
Windows die Nummer neu vergibt. Ist der Port falsch, benachrichtigt deej und
**beendet sich** (`deej.go`, `run()`).

Die verwendete Bibliothek `jacobsa/go-serial` kann Ports öffnen, aber **nicht
auflisten** und liefert keine USB-Metadaten (VID/PID).

ESP-Boards melden sich je nach USB-Seriell-Chip unterschiedlich an, z. B.:

| Chip | VID:PID (typisch) |
|------|-------------------|
| Silicon Labs CP210x | `10C4:EA60` |
| WCH CH340/CH341 | `1A86:7523` |
| FTDI FT232 | `0403:6001` |
| ESP32-S2/S3/C3 natives USB (CDC) | `303A:xxxx` (Espressif) |

Diese Werte sind **nicht eindeutig für „unseren“ Controller**: Dieselben
Wandler stecken in vielen anderen Geräten.

## Entscheidungstreiber

- Zero-Config für den Normalfall, aber kein falsches Ansprechen fremder Geräte.
- Port-Wechsel und Neustart des Controllers sollen ohne Eingriff funktionieren.
- Es darf kein Neustart („Reset“) des ESP durch das bloße Probieren ausgelöst
  werden, wenn sich das vermeiden lässt.
- Feste Konfiguration muss weiterhin möglich sein.

## Betrachtete Optionen

### Option A: Nur Filter nach USB-VID/PID
Einfach und schnell. Aber nicht eindeutig (siehe oben); bei mehreren
passenden Geräten wird geraten.

### Option B: Nur Handshake/Probing
Jeden Port öffnen und prüfen, ob gültige deej-Zeilen
(`expectedLinePattern`) ankommen. Eindeutig, aber fremde Geräte werden
geöffnet. Bei ESP-Boards mit Auto-Reset-Schaltung kann das Öffnen über
DTR/RTS einen **Reset** auslösen; zudem blockiert ein offener Port andere
Programme kurzzeitig.

### Option C: Firmware meldet Identität
Die Firmware sendet beim Start oder auf Anfrage eine Kennung (z. B.
`deej-esp32 v1`). Sehr robust, erfordert aber geänderte Firmware und bricht
die Kompatibilität mit Standard-deej-Sketchen (diese wären nur über Option B
erkennbar).

### Option D (kombiniert): VID/PID als Vorfilter, Datenstrom als Verifikation
1. Alle Ports auflisten, USB-Ports mit passender VID/PID (konfigurierbare
   Liste, sinnvolle Defaults) als Kandidaten ordnen.
2. Kandidaten nacheinander **passiv** öffnen und für wenige Sekunden lesen;
   ein Port gilt als deej-Controller, wenn mindestens N gültige Zeilen
   (`expectedLinePattern`) kommen.
3. Optional (später): Firmware-Kennung nach Option C als Schnellpfad.

## Entscheidung (vorgeschlagen)

**Option D.** `com_port` erhält den Wert `auto`; das wird der Default für neue
Installationen. Ein fester Wert wie `COM4` bleibt unverändert gültig und hat
Vorrang. Zusätzliche, optionale Schlüssel:

```yaml
com_port: auto            # oder z. B. COM4
usb_ids:                  # optional, überschreibt die Default-Liste (VID:PID)
  - "10C4:EA60"
  - "1A86:7523"
```

Der zuletzt erfolgreich genutzte Port wird in `preferences.yaml` (interne
Config, existiert bereits) gemerkt und beim nächsten Versuch zuerst probiert.

**Bibliothek:** Für die Enumeration wird `go.bug.st/serial/enumerator`
(liefert Name, `IsUSB`, VID, PID, Seriennummer) vorgeschlagen. Ob zusätzlich
das Öffnen/Lesen auf dieselbe Bibliothek umgestellt wird oder
`jacobsa/go-serial` bleibt, ist offen (siehe unten). Die Erkennungslogik wird
als eigenes Paket/Datei (`serial_discovery.go`) gekapselt, um Merge-Konflikte
mit Upstream klein zu halten (ADR-0001).

## Konsequenzen

- Positiv: Kein manuelles Eintragen des Ports; Umstecken funktioniert.
- Positiv: Fest konfigurierter Port bleibt unverändert nutzbar.
- Negativ: Zusätzliche Abhängigkeit; Enumeration ist plattformabhängig
  (Windows: SetupAPI/Registry, Linux: sysfs/udev) und muss auf beiden
  getestet werden.
- Risiko: Passives Öffnen kann bei Auto-Reset-Boards trotzdem einen Reset
  auslösen. Abmilderung: DTR/RTS beim Öffnen nicht setzen, soweit die
  Bibliothek das zulässt; Probing nur bei Kandidaten mit passender VID/PID.
- Risiko: Mehrere deej-Controller gleichzeitig sind nicht abgedeckt; es wird
  der erste verifizierte genommen (Mehrfachgeräte sind außerhalb des Umfangs).
- Die Erkennung wird bei **jedem** Verbindungsversuch ausgeführt, siehe
  ADR-0003.

## Offene Fragen

- Welchen genauen ESP-Controller/USB-Chip nutzt du? (Bestimmt die
  Default-VID/PID-Liste und ob natives USB-CDC im Spiel ist.)
- Läuft die Firmware mit 9600 Baud wie Upstream oder schneller (ESP32 verträgt
  115200)? Bei `auto` ist `baud_rate` weiterhin ein Pflichtparameter beim
  Öffnen.
- Soll die Firmware zusätzlich eine Kennung senden (Option C)? Das wäre eine
  eigene Firmware-ADR.
- Wechsel der Serial-Bibliothek ja/nein.

## Akzeptanzkriterien

- [ ] `com_port: auto` verbindet sich ohne weitere Angaben mit dem Controller.
- [ ] Umstecken an einen anderen USB-Port führt nach Wiederverbinden zur
      richtigen Verbindung ohne Config-Änderung.
- [ ] Fremde serielle Geräte werden nicht dauerhaft blockiert oder gestört.
- [ ] Feste Portangabe funktioniert weiter wie bisher.
- [ ] Unit-Tests für Kandidatenauswahl und Zeilenverifikation (ohne Hardware,
      mit gemocktem Port).
