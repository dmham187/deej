# ADR-0005: Autostart (wählbar)

- **Status:** Proposed
- **Datum:** 2026-10-17
- **Betrifft:** neue Datei `pkg/deej/autostart_*.go`, `pkg/deej/config.go`, `pkg/deej/logger.go`, `pkg/deej/tray.go`

## Kontext

deej startet derzeit nur manuell. Die offizielle Anleitung empfiehlt, eine
Verknüpfung in den Autostart-Ordner zu legen.

Ein Autostart funktioniert mit dem aktuellen Code **nicht zuverlässig**,
weil Pfade relativ zum Arbeitsverzeichnis aufgelöst werden:

- `config.go`: `AddConfigPath(".")`, `userConfigFilepath = "config.yaml"`.
- `config.go`: `internalConfigPath = path.Join(".", logDirectory)`
  (`logs/preferences.yaml`).
- `logger.go`: das Log-Verzeichnis liegt ebenfalls relativ.

Je nach Startmethode (Registry-Run-Key, Aufgabenplanung) ist das
Arbeitsverzeichnis `C:\Windows\System32` oder das Benutzerverzeichnis.
Dann meldet deej „Can't find configuration“ und beendet sich.

## Entscheidungstreiber

- Autostart soll **optional** und per Schalter (Tray, GUI) wählbar sein.
- Kein Administratorrecht nötig.
- Der Schalter zeigt den **tatsächlichen** Zustand, nicht nur einen
  gespeicherten Wunsch.
- Keine Hintergrund-Dienste: deej braucht die Benutzersitzung (Tray,
  Audiogeräte des Benutzers).

## Betrachtete Optionen (Windows)

### Option A: Registry `HKCU\Software\Microsoft\Windows\CurrentVersion\Run`
- (+) Kein Admin, kein Zusatzprogramm, Eintrag erscheint im Task-Manager unter
  „Autostart“ und ist dort für den Nutzer abschaltbar.
- (+) `golang.org/x/sys/windows/registry` ist über `x/sys` bereits im Projekt.
- (−) Eintrag zeigt auf festen Exe-Pfad; wird die Datei verschoben, ist er
  veraltet.

### Option B: Verknüpfung im Autostart-Ordner
- (+) Sichtbar und manuell löschbar.
- (−) Braucht COM/Shell-Link-API oder PowerShell zum Erzeugen; mehr
  Fremdcode, Arbeitsverzeichnis ließe sich setzen.

### Option C: Aufgabenplanung (Task Scheduler)
- (+) Verzögerter Start, Arbeitsverzeichnis einstellbar.
- (−) Aufwendiger, bei „mit höchsten Rechten“ Admin nötig.

## Entscheidung (vorgeschlagen)

### Windows
**Option A.** Eintrag `deej` unter dem Run-Schlüssel mit dem **absoluten,
quotierten Exe-Pfad**. Zustand wird beim Anzeigen immer aus der Registry
gelesen. Ist der Eintrag aktiv, aber zeigt auf einen anderen Pfad als die
laufende Exe, wird er beim Start aktualisiert.

### Linux
XDG-Autostart: Datei `~/.config/autostart/deej.desktop` mit `Exec=` auf den
absoluten Pfad. Gleiche Schnittstelle (aktivieren/deaktivieren/abfragen) wie
unter Windows, plattformspezifisch hinter Build-Tags
(`autostart_windows.go`, `autostart_linux.go`), analog zum bestehenden Muster
`session_*.go`.

### Pfadauflösung (Voraussetzung, auch für ADR-0004)
Config, Log-Verzeichnis und interne Preferences werden relativ zum
**Verzeichnis der ausführbaren Datei** aufgelöst (`os.Executable()`), nicht
relativ zum Arbeitsverzeichnis. Zusätzlich ein optionaler Schalter
`--config <pfad>`. Das Verhalten bei manuellem Start aus dem Exe-Ordner bleibt
identisch. Ein anderer Standort (z. B. `%APPDATA%\deej`) wird bewusst **nicht**
eingeführt, damit die portable Nutzung („Ordner kopieren“) erhalten bleibt.

### Schalter
- Tray-Menü: Eintrag „Mit Windows starten“ als Häkchen.
- GUI (ADR-0004): derselbe Schalter.
- Der Zustand wird nicht in `config.yaml` doppelt gehalten; die Quelle ist das
  Betriebssystem.

### Startverhalten
Beim Autostart kann der Controller oder die Audio-Hardware noch nicht bereit
sein. Das ist durch ADR-0003 (Wiederverbinden ohne Beenden) abgedeckt.
Audio-Sessions werden ohnehin neu eingelesen; ein kurzer Start-Verzögerung-
Schalter ist daher zunächst nicht vorgesehen.

## Konsequenzen

- Positiv: Ein Klick, ohne Admin, im Task-Manager sichtbar und wieder
  abschaltbar.
- Positiv: Die Pfadkorrektur beseitigt auch einen Fehler beim Start per
  Verknüpfung mit abweichendem „Ausführen in“.
- Negativ: Verschieben der Exe erfordert einmaliges Neustarten von deej
  (Selbstheilung des Eintrags).
- Risiko: Antivirenprogramme bewerten Run-Key-Einträge teils kritisch.
  Gering, weil nur im eigenen Benutzerzweig geschrieben wird.
- Die Pfadänderung wirkt auf `config.go` und `logger.go` (Merge-Konflikte mit
  Upstream möglich, ADR-0001).

## Offene Fragen

- Soll deej bei Autostart minimiert/still starten (ohnehin nur Tray) oder
  eine Meldung zeigen?
- Linux: Reicht XDG-Autostart, oder soll es ein systemd-User-Unit geben?
- Soll der Autostart-Schalter beim ersten Start einmalig angeboten werden?

## Akzeptanzkriterien

- [ ] Tray-Häkchen „Mit Windows starten“ legt den Run-Key an bzw. entfernt ihn;
      der Zustand überlebt Neustart von deej.
- [ ] Nach Windows-Anmeldung startet deej, findet `config.yaml` und ist
      funktionsfähig, auch wenn das Arbeitsverzeichnis `System32` ist.
- [ ] Eintrag erscheint im Task-Manager (Autostart) und lässt sich dort
      deaktivieren; der Tray-Zustand folgt dem.
- [ ] Verschobene Exe wird beim nächsten Start in den Eintrag übernommen.
- [ ] Linux: `.desktop`-Datei wird angelegt/entfernt.

## Ergänzung 2026-10-17: Umsetzung (Branch `feature/autostart`)

- **Pfadauflösung** (`pkg/deej/paths.go`): `--config <pfad>` hat Vorrang, sonst
  `config.yaml` neben der exe, sonst (Rückfall für `go run` und ältere
  Gewohnheiten) im Arbeitsverzeichnis. Gibt es keine Datei, zeigt die
  Fehlermeldung den Ort neben der exe. `calibration.yaml` liegt neben der
  jeweils benutzten `config.yaml`; Logs und `preferences.yaml` liegen schon
  neben der exe (ADR-0008).
- **Windows:** Wert `deej` unter `HKCU\Software\Microsoft\Windows\CurrentVersion\Run`
  mit quotiertem absolutem Pfad, bei gesetztem `--config` samt Argument.
  Umsetzung in `autostart_windows.go`, Tests mit einem eigenen Testschlüssel
  unter `HKCU\Software\deej-test`, der Run-Schlüssel bleibt unberührt.
- **Linux:** `~/.config/autostart/deej.desktop` (beachtet `XDG_CONFIG_HOME`);
  Dateiformat und Quoting sind plattformunabhängig getestet. Der Linux-Code
  wurde hier **nicht kompiliert und nicht ausgeführt** (das Tray-Paket braucht
  cgo/GTK).
- **Tray:** Menüeintrag „Start with Windows“ bzw. „Start at login“ mit Haken.
  Der Haken wird beim Anzeigen und nach jedem Klick aus dem Betriebssystem
  gelesen, nicht aus der Config.
- **Selbstheilung:** Beim Start wird ein aktiver Eintrag, der auf einen anderen
  Pfad zeigt, auf die laufende exe aktualisiert. Autostart wird nie von selbst
  eingeschaltet.
- **Geprüft:** Eine exe, die mit Arbeitsverzeichnis `C:\Windows\System32`
  gestartet wurde, fand `config.yaml` neben sich und schrieb ihr Log dorthin.
- **Offen:** Startverzögerung und einmaliges Anbieten beim ersten Start sind
  nicht umgesetzt. systemd-User-Unit unter Linux ebenfalls nicht.
