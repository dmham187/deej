# ADR-0004: GUI für die Konfiguration

- **Status:** Accepted
- **Datum:** 2026-10-17
- **Betrifft:** neues Paket `pkg/deej/gui` (o. ä.), `pkg/deej/tray.go`, `pkg/deej/config.go`, `go.mod`

## Kontext

Konfiguriert wird ausschließlich durch Editieren von `config.yaml`. Der
Tray-Eintrag „Edit configuration“ öffnet die Datei in Notepad/gedit
(`tray.go`). Das ist für Einsteiger fehleranfällig (YAML-Syntax, Prozessnamen
raten, Slider-Indizes ab 0).

Relevante Eigenschaften der bestehenden Config:

- Schlüssel: `slider_mapping`, `invert_sliders`, `com_port`, `baud_rate`,
  `noise_reduction`. Die Datei enthält **erklärende Kommentare**.
- Werte in `slider_mapping` sind ein Name oder eine Liste; Sonderwerte:
  `master`, `mic`, `system`, `deej.current`, `deej.unmapped`, vollständige
  Gerätenamen (Windows).
- Die Datei wird per fsnotify überwacht und bei Änderung neu geladen
  (Hot-Reload). Zusätzlich existiert `preferences.yaml` im Log-Verzeichnis
  als interne Config.
- Die laufende `sessionMap` kennt alle aktuell aktiven Audio-Prozesse. Das
  ist die ideale Quelle für eine Auswahlliste.
- Die Slider-Anzahl wird erst zur Laufzeit aus dem Datenstrom erkannt
  (`Detected sliders`).

## Entscheidungstreiber

- Einfachheit für Nicht-Programmierer: Prozesse aus Liste wählen statt tippen.
- Live-Rückmeldung: aktuelle Sliderwerte und Verbindungsstatus sichtbar.
- Die Datei `config.yaml` bleibt gültige, von Hand editierbare Quelle der
  Wahrheit (Rückwärtskompatibilität, ADR-0001).
- Kleine Binary, einfacher Build ohne C-Toolchain wünschenswert.
- Linux nicht ausschließen.

## Betrachtete Optionen

### Option A: Lokale Weboberfläche, eingebettet
deej startet einen HTTP-Server auf `127.0.0.1` (freier Port), die Oberfläche
(HTML/JS) wird per `go:embed` in die Binary eingebettet. Tray-Eintrag
„Einstellungen“ öffnet den Standardbrowser.
- (+) Reines Go, **kein CGO**, plattformübergreifend, trivial zu bauen.
- (+) Live-Daten (Slider, Status) einfach per Server-Sent Events/WebSocket.
- (+) Leicht testbar (HTTP-API unabhängig von der Oberfläche).
- (−) Öffnet ein Browserfenster statt eines „richtigen“ App-Fensters.
- (−) Lokaler Server braucht Absicherung (siehe Entscheidung).
- (−) `go:embed` benötigt Go ≥ 1.16 (`go.mod` ist `go 1.14`).

### Option B: Native Windows-GUI (`lxn/walk`)
`walk` ist bereits als indirekte Abhängigkeit im `go.mod`.
- (+) Natives Aussehen, kein Browser.
- (−) Nur Windows; Linux-Parität verloren.
- (−) Projekt `lxn/walk` ist wenig gepflegt; Manifest-Handling umständlich.

### Option C: Cross-Platform-Toolkit (Fyne / Gio / Wails)
- Fyne/Gio: eine Codebasis, aber auf Windows meist CGO bzw. größere Binary;
  Fyne bringt eigene Tray-Behandlung mit, die mit `getlantern/systray`
  kollidieren kann.
- Wails: nutzt WebView2, zusätzliche Laufzeit, eigener Build-Prozess.
- (−) Deutlich größere Eingriffe in Build und Tray.

### Option D: Eingebettete WebView (Webview-Bibliothek)
Wie A, aber in eigenem Fenster. Benötigt WebView2/WebKitGTK und meist CGO.
Kann später auf A aufsetzen, ohne die API zu ändern.

## Entscheidung (vorgeschlagen)

**Option A**, mit klarer Trennung zwischen HTTP-API und Oberfläche, damit
später ein WebView-Fenster (D) ohne API-Änderung möglich bleibt.

### Funktionsumfang erste Version

1. Slider-Zuordnung: pro Slider Auswahl aus laufenden Prozessen, Sonderwerten
   (`master`, `mic`, `system`, `deej.current`, `deej.unmapped`), Geräten und
   freier Eingabe; mehrere Ziele pro Slider.
2. Verbindung: Port (`auto` oder fest, Liste erkannter Ports), Baudrate,
   Statusanzeige (ADR-0002/0003).
3. `invert_sliders`, `noise_reduction`.
4. Autostart-Schalter (ADR-0005).
5. Live-Anzeige der Slider-Werte (zum Testen der Zuordnung).

### Schreiben der Config

- `config.yaml` bleibt die Quelle der Wahrheit. Die GUI liest und schreibt sie
  und nutzt dafür den **bestehenden Hot-Reload**; es gibt keinen zweiten
  Übernahmepfad.
- `viper.WriteConfig` ist ungeeignet (verwirft Kommentare, sortiert Schlüssel).
  Zu bewerten ist eine kommentarerhaltende YAML-Bearbeitung
  (`gopkg.in/yaml.v3` mit Node-API). Fallback: Datei beim ersten GUI-Speichern
  als `config.yaml.bak` sichern und mit der Standardkommentierung neu
  schreiben.
- Schreiben erfolgt **atomar** (temporäre Datei + Umbenennen), vorher
  Validierung.
- Eigene Schreibvorgänge dürfen keine doppelte Benachrichtigung „Configuration
  reloaded“ auslösen; der Watcher bekommt eine Unterdrückung für
  selbstverursachte Events.
- Manuelle Änderungen an der Datei bei offener GUI werden erkannt und die GUI
  aktualisiert sich.

### Sicherheit des lokalen Servers

- Nur `127.0.0.1` (nicht `0.0.0.0`).
- Zufälliges Sitzungs-Token in der URL, die der Tray öffnet; alle
  schreibenden Anfragen prüfen Token und `Host`-/`Origin`-Header
  (Schutz vor DNS-Rebinding und fremden Webseiten, die `localhost` anfragen).
- Server nur aktiv, solange die GUI per Tray geöffnet wurde, oder mit
  Leerlauf-Timeout. Kein Dauer-Listener ohne Grund.

## Konsequenzen

- Positiv: Einsteigerfreundliche Konfiguration, Linux bleibt möglich, keine
  C-Toolchain nötig.
- Negativ: Anhebung von `go 1.14` auf mindestens `go 1.16` in `go.mod`
  (lokal ist Go 1.25 vorhanden). Die Upstream-Build-Skripte bleiben nutzbar.
- Negativ: Frontend-Code (HTML/CSS/JS) wird Teil des Repos. Bewusst ohne
  Build-Kette (kein npm), statische Dateien.
- Risiko: Der Tray-Eintrag „Edit configuration“ bleibt als Fallback
  bestehen.
- Folgearbeit: `tray.go` erhält Einträge „Einstellungen…“, Verbindungsstatus
  und Autostart-Häkchen.

## Ergänzung 2026-10-17: Antworten auf offene Fragen

- **Browser genügt.** Option A ist damit bestätigt; Option D bleibt als
  spätere Erweiterung möglich.
- **Sprache:** Zunächst nur Englisch, aber **mehrsprachigkeitsfähig** von
  Anfang an: Alle Texte stehen in Sprachdateien (`locales/en.json`, per
  `go:embed`), die Oberfläche greift nur über Schlüssel darauf zu. Eine
  weitere Sprache (z. B. `de.json`) ist dann nur eine neue Datei plus
  Auswahl in den Einstellungen bzw. Browser-Sprache als Default. Fehlende
  Schlüssel fallen auf Englisch zurück. Das gilt zunächst für die GUI; die
  Texte der Tray-Menüs und Benachrichtigungen sollen später denselben Katalog
  nutzen.

## Ergänzung 2026-10-17: Weitere Antworten des Nutzers

- **Firmware:** Die GUI soll auch Firmware-Einstellungen abdecken (z. B.
  Slider-Anzahl, Pins). Das ist ein eigenes Vorhaben und wird in
  [ADR-0012](0012-firmware-konfiguration-ueber-gui.md) entworfen.
- **Config schreiben:** Neuschreiben mit Standardkommentaren würde genügen. Die
  Umsetzung (ADR-0009) erhält Kommentare, Reihenfolge und Zeilenenden ohnehin und
  übertrifft das damit. Weiterer Aufwand für Randfälle ist nicht nötig. Sollte
  sich eine Datei nicht sicher ändern lassen, wäre ein Neuschreiben mit den
  Standardkommentaren aus `config.yaml.example` (nach Sicherungskopie) die
  akzeptierte Rückfalllösung. Sie ist bisher nicht umgesetzt: In solchen Fällen
  lehnt die Seite das Speichern mit einer Fehlermeldung ab.

## Offene Fragen

Keine.

## Akzeptanzkriterien

- [ ] Tray → „Einstellungen“ öffnet die Oberfläche; ohne Token oder von
      fremdem Host sind Anfragen abgewiesen.
- [ ] Zuordnung per Auswahllisten ändern, Speichern wirkt ohne Neustart.
- [ ] Manuell editierte `config.yaml` wird in der GUI nach Änderung
      angezeigt; GUI-Speichern erzeugt keine Fehlermeldung bei gültigem YAML.
- [ ] Ungültige Eingaben werden vor dem Schreiben abgelehnt; die Config wird
      nie halb geschrieben.
- [ ] Live-Slider-Werte sind sichtbar.
- [ ] Build weiterhin mit den vorhandenen `build-*.bat` und `build-*.sh`.
