# Architecture Decision Records (ADR)

Dieses Verzeichnis hält die Architekturentscheidungen dieses Forks von
[omriharel/deej](https://github.com/omriharel/deej) fest. Jede Datei beschreibt
**eine** Entscheidung: Kontext, betrachtete Optionen, Entscheidung, Folgen.

## Index

| ADR | Titel | Status |
|-----|-------|--------|
| [0001](0001-fork-baseline-und-adr-prozess.md) | Fork-Baseline und ADR-Prozess | Accepted |
| [0002](0002-automatische-port-erkennung.md) | Automatische Erkennung des Serial-Ports | Accepted |
| [0003](0003-automatisches-wiederverbinden.md) | Automatisches Wiederverbinden | Accepted |
| [0004](0004-konfigurations-gui.md) | GUI für die Konfiguration | Accepted |
| [0005](0005-autostart.md) | Autostart (wählbar) | Accepted |
| [0006](0006-firmware-protokoll-esp32.md) | Firmware und Protokoll (ESP32-C3, Heartbeat) | Accepted |
| [0007](0007-slider-kalibrierung.md) | Slider-Kalibrierung | Accepted |
| [0008](0008-logging-in-datei.md) | Logging in Datei bei allen Build-Typen | Accepted |
| [0009](0009-gui-umsetzung.md) | Umsetzung der Konfigurations-GUI | Accepted |
| [0010](0010-firmware-diagnose.md) | Firmware-Diagnose und genauere Messung | Proposed |
| [0011](0011-stimmeffekt-mikrofon.md) | Stimmeffekt (Tonhöhe) für das Mikrofon | Proposed (zurückgestellt) |
| [0012](0012-firmware-konfiguration-ueber-gui.md) | Firmware-Einstellungen über die GUI | Proposed |
| [0013](0013-standby-und-absturzdiagnose.md) | Standby-Robustheit und Absturzdiagnose | Proposed |
| [0014](0014-lautstaerkekurve.md) | Lautstärkekurve zwischen Slider und Windows | Accepted |

Neue ADRs: [0000-template.md](0000-template.md) kopieren, nächste freie Nummer
vergeben, in diese Tabelle eintragen.

## Status-Werte

`Proposed` → `Accepted` → (`Deprecated` | `Superseded by ADR-XXXX`).
Eine akzeptierte ADR wird nicht umgeschrieben, sondern durch eine neue ersetzt.

## Abhängigkeiten und empfohlene Umsetzungsreihenfolge

```
0005 (Pfadauflösung der Config)  ──►  0004 (GUI schreibt Config)
0003 (Reconnect-Supervisor)      ──►  0002 (Erkennung läuft bei jedem Versuch)
0003 + 0002                       ──►  0004 (GUI zeigt Verbindungsstatus/Ports)
```

1. **0003 Reconnect** – behebt einen echten Robustheitsmangel und schafft den
   Supervisor, auf dem 0002 aufsetzt.
2. **0002 Port-Erkennung** – Erweiterung des Verbindungsaufbaus.
3. **0005 Autostart** – enthält die Vorarbeit „Config relativ zur .exe“, die
   auch die GUI braucht.
4. **0004 GUI** – größter Block, setzt die anderen drei voraus.

## Querschnitts-Befunde aus dem Quellcode (Stand Commit `9c0307b`)

Diese Punkte sind die Grundlage mehrerer ADRs:

- `serial.go`: Bricht `reader.ReadString` ab (Controller abgezogen), beendet
  sich nur die Lese-Goroutine. Der äußere `select` wartet danach endlos auf
  einen Kanal, der nie wieder Daten liefert. deej läuft weiter, reagiert aber
  nicht mehr, ohne Meldung. Zusätzlich terminiert die `select`-Schleife auch
  nach `close()` nicht.
- `deej.go`: Scheitert der **erste** Verbindungsaufbau (Port belegt oder nicht
  vorhanden), zeigt deej eine Benachrichtigung und **beendet sich**.
- `config.go`: `config.yaml` wird relativ zum aktuellen Arbeitsverzeichnis
  gelesen (`AddConfigPath(".")`). Das ist bei Autostart nicht das
  Exe-Verzeichnis.
- `config.go`: Die Config wird per fsnotify überwacht und bei Änderung
  neu geladen. Schreibzugriffe durch eine GUI lösen damit automatisch einen
  Reload aus.
- `go.mod`: `go 1.14`, Serial-Bibliothek `jacobsa/go-serial` ohne
  Port-Enumeration. Lokale Toolchain ist Go 1.25.
