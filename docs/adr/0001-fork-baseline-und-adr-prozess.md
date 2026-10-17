# ADR-0001: Fork-Baseline und ADR-Prozess

- **Status:** Accepted
- **Datum:** 2026-10-17
- **Betrifft:** gesamtes Repository

## Kontext

deej ist ein Hardware-Lautstärkemixer (Arduino-Firmware + Go-Client für
Windows und Linux, MIT-Lizenz). Der Upstream-Maintainer schreibt in
[docs/CONTRIBUTING.md](../CONTRIBUTING.md) ausdrücklich, dass er
Pull Requests voraussichtlich nicht übernimmt und Forks ausdrücklich begrüßt.
Dieser Fork wird lokal mit Git geführt, ohne GitHub-Fork.

Ziel-Hardware ist ein **ESP-basierter Controller** (ESP32/ESP8266) statt eines
Arduino Nano. Das Protokoll bleibt zunächst gleich: Zeilen der Form
`1023|512|0|...\r\n` über USB-Serial (siehe `expectedLinePattern` in
`pkg/deej/serial.go`).

## Entscheidung

1. **Baseline:** Branch `master` bleibt unverändert auf Upstream-Stand
   (Remote `upstream`). Entwicklung läuft auf `develop` und Feature-Branches.
2. **Upstream-Pflege:** Upstream-Änderungen werden bei Bedarf mit
   `git fetch upstream` geholt und per Merge nach `develop` übernommen.
3. **Lizenz:** MIT bleibt erhalten; der Copyright-Hinweis von Omri Harel
   bleibt in `LICENSE`.
4. **Kompatibilität:** Das serielle Protokoll und das Format von
   `config.yaml` bleiben rückwärtskompatibel. Neue Schlüssel haben Defaults,
   die das bisherige Verhalten ergeben, soweit nicht in einer ADR anders
   begründet.
5. **Dokumentation von Entscheidungen:** Jede architekturrelevante Änderung
   bekommt eine ADR in `docs/adr/` (Format: [0000-template.md](0000-template.md)).
6. **Plattformen:** Windows ist primäre Zielplattform. Linux soll nicht
   verschlechtert werden; Features werden so entworfen, dass Linux-Pendants
   möglich sind (siehe jeweilige ADR), müssen aber nicht sofort mitgeliefert
   werden.

## Konsequenzen

- Merge-Konflikte mit Upstream sind bei Änderungen in `serial.go`,
  `config.go`, `tray.go` und `deej.go` zu erwarten. Neue Funktionalität
  wird deshalb bevorzugt in **neuen Dateien/Paketen** gekapselt.
- Der Upstream ist laut Repo-Seite wenig aktiv; der Merge-Aufwand ist
  voraussichtlich gering.
