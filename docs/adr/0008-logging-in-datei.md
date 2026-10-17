# ADR-0008: Logging in Datei bei allen Build-Typen

- **Status:** Accepted
- **Datum:** 2026-10-17
- **Betrifft:** `pkg/deej/logger.go`, `pkg/deej/config.go`, `pkg/deej/panic.go`, `pkg/deej/util/util.go`

## Kontext

`NewLogger` schrieb nur beim Build-Typ `release` in eine Datei
(`logs/deej-latest-run.log`). Dev- und untypisierte Builds loggten nur nach
stderr. Wer `deej-dev.exe` startet oder deej per Autostart (ADR-0005) ohne
Konsole laufen lässt, hat damit keine Möglichkeit, Probleme zu diagnostizieren.
Zusätzlich war der Pfad relativ zum Arbeitsverzeichnis, das bei Autostart
z. B. `C:\Windows\System32` ist.

## Entscheidungstreiber

- Fehlerdiagnose muss bei jedem Build-Typ und ohne Konsole möglich sein.
- Ein Logging-Problem darf deej nie am Start hindern.
- Log, Crashlogs und `preferences.yaml` sollen zusammen liegen.

## Betrachtete Optionen

### Option A: Datei nur bei Release (Status quo)
Kein Mehraufwand, löst das Problem aber nicht.

### Option B: Alle Build-Typen schreiben in dieselbe Datei
Einheitlich und einfach. Dev-Builds behalten zusätzlich die farbige
Debug-Ausgabe auf stderr.

## Entscheidung

Option B.

- Jeder Build-Typ schreibt `logs/deej-latest-run.log` (pro Start überschrieben,
  „latest run“). Release: Info-Level, nur Datei. Dev/untypisiert: Debug-Level,
  stderr (farbig) **und** Datei (ohne ANSI-Farbcodes).
- Das Verzeichnis `logs` liegt **neben der ausführbaren Datei**
  (`util.ExecutableDir()`, Symlinks aufgelöst; Rückfall: Arbeitsverzeichnis).
  Dasselbe Verzeichnis nutzen Crashlogs und `logs/preferences.yaml`.
- Lässt sich Verzeichnis oder Datei nicht anlegen, startet deej trotzdem: Es
  wird nur nach stderr geloggt und eine Warnung mit dem Grund ausgegeben.
- Die erste Info-Zeile nennt den Pfad der Logdatei.

## Konsequenzen

- Positiv: Diagnose auch bei Autostart und Dev-Builds möglich.
- Negativ / Risiken: Liegt die Exe in einem schreibgeschützten Ordner
  (z. B. `Program Files`), gibt es kein Log (nur die Warnung auf stderr).
  Das Log früherer Läufe geht verloren (keine Rotation).
- Folgearbeiten: `config.yaml` wird weiterhin relativ zum Arbeitsverzeichnis
  gesucht; das löst ADR-0005. Optional: Rotation oder Log pro Lauf.

## Offene Fragen

- Soll das Log rotiert oder pro Lauf mit Zeitstempel aufbewahrt werden?

## Akzeptanzkriterien

- [x] Alle Build-Typen schreiben `logs/deej-latest-run.log` neben der Exe.
- [x] Dev-Logdatei enthält Debug-Zeilen und keine ANSI-Codes.
- [x] Fehler beim Anlegen von Verzeichnis oder Datei verhindern den Start nicht.
