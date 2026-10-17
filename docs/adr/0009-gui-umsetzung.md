# ADR-0009: Umsetzung der Konfigurations-GUI

- **Status:** Accepted
- **Datum:** 2026-10-17
- **Betrifft:** neues Paket `pkg/deej/gui` (+ `gui/web`, `gui/demo`), `pkg/deej/gui_backend.go`, `pkg/deej/config.go` (Watcher), `pkg/deej/tray.go`, `pkg/deej/calibration_manager.go`, `pkg/deej/util`, `go.mod`

## Kontext

[ADR-0004](0004-konfigurations-gui.md) entscheidet sich für eine lokale
Weboberfläche (Option A), lässt aber die Umsetzung offen: Form der HTTP-API,
Live-Daten, Schreiben der Config, Sprachmechanismus, Paketaufbau. Diese ADR hält
die konkreten Entscheidungen fest. Sie baut auf den Bausteinen der Schwester-ADRs
auf: Pfad `userConfigFilepath` und Autostart-Funktionen (0005), Verbindungsstatus
(0002/0003) und den Kalibrierungs-Manager (0007).

Befunde im Code, die die Entscheidungen prägen:

- `SerialIO.SubscribeToSliderMoveEvents` liefert **ungepufferte** Kanäle und
  `handleLine` sendet blockierend. Ein GUI-Abonnent, der nicht mehr liest,
  würde den Serial-Leser und damit alle Slider anhalten.
- `CanonicalConfig.onConfigReloaded` sendet blockierend an alle
  Reload-Abonnenten; `SubscribeToChanges` ist nicht synchronisiert. Abonnenten
  müssen deshalb früh (vor `run()`) und dauerhaft lesend registriert werden.
- Der Config-Watcher beruht auf `viper.WatchConfig`. Dessen Ereignisschleife
  **beendet sich dauerhaft**, sobald sie ein `Remove` der Config-Datei sieht
  (`viper.go`, `event.Op&fsnotify.Remove`). Atomares Ersetzen (temporäre Datei +
  Rename) erzeugt unter Windows genau diese Folge `Remove`, `Create`: es gibt
  dann weder einen Reload noch je wieder einen. Gemessen mit fsnotify und viper
  v1.7.1 auf Windows 11; dasselbe Problem hat jeder Editor, der per Rename speichert.
  Das atomare Schreiben aus ADR-0004 ist damit mit dem alten Watcher nicht vereinbar.
- Experiment: `yaml.v3` mit Node-API **und** Encoder (`SetIndent(2)`) schreibt
  `config.yaml.example` nicht stabil zurück. Kommentare bleiben zwar erhalten,
  aber Leerzeilen verschwinden, und zwischen den Zeilen eines Kommentarblocks
  erscheinen neue Leerzeilen. „Nur geänderte Schlüssel unterscheiden sich“ ist so
  nicht erreichbar.
- Viper liest einen **skalaren** `slider_mapping`-Wert als ein Ziel (so auch
  Gerätenamen mit Leerzeichen), eine Liste als mehrere. Das ist per Test gegen
  Viper abgesichert; `usb_ids` als Skalar dagegen wird an Leerzeichen zerlegt.

## Entscheidungstreiber

- Ein langsamer oder toter Browser-Tab darf deej nie stören.
- Die GUI soll ohne Hardware und ohne `*Deej` testbar sein.
- `config.yaml` bleibt von Hand editierbar; GUI-Speichern ändert nur, was der
  Nutzer geändert hat (Diff-freundlich, Kommentare und Leerzeilen bleiben).
- Kein Dauer-Listener, kein CGO, keine Build-Kette fürs Frontend.
- Wenig Eingriffe in `serial.go`/`config.go` (Merge-Konflikte, ADR-0001).

## Entscheidungen

### 1. Paketaufbau: `pkg/deej/gui` ohne Import von `deej`

`gui` definiert kleine Schnittstellen (`ConfigHost`, `TargetSource`, `PortSource`,
`ConnectionSource`, `SliderSource`, `AutostartControl`, `CalibrationControl`,
`EventSource`, zusammengefasst als `Backend`). `*Deej` erfüllt sie über einen
Adapter `pkg/deej/gui_backend.go` (Paket `deej` importiert `gui`, nie umgekehrt;
kein Importzyklus). Das Paket `gui` kennt weder Viper noch die `sessionMap`;
Tests und die Demo nutzen `gui.FakeBackend`.

Struktur:

| Datei | Inhalt |
|-------|--------|
| `gui/backend.go` | Schnittstellen und Datentypen |
| `gui/settings.go` | `Settings`, Defaults, Validierung |
| `gui/configfile.go` | Lesen und kommentarerhaltendes Patchen von `config.yaml` |
| `gui/configstore.go` | Revision, Backup, atomares Schreiben |
| `gui/hub.go` | nicht blockierende SSE-Verteilung |
| `gui/server.go` | HTTP-Handler, Sicherheitsprüfungen, API |
| `gui/manager.go` | Lebenszyklus (Start auf Klick, Leerlauf-Stopp) |
| `gui/web/` | `index.html`, `app.css`, `app.js`, `i18n.js`, `locales/*.json` (per `go:embed`) |
| `gui/demo/` | Demo-Programm mit Fake-Backend |

### 2. Server, Lebenszyklus, Sicherheit

- Der Server startet **erst beim Klick** auf den Tray-Eintrag „Settings...“,
  bindet `127.0.0.1:0` (freier Port) und öffnet `http://127.0.0.1:<port>/?token=<hex>`.
  Läuft er schon, wird nur der Browser erneut geöffnet.
- **Leerlauf:** Nach 10 Minuten ohne Anfrage (SSE-Verbindung und
  Heartbeats zählen nicht) stoppt der Server und schließt alle SSE-Verbindungen. Eine
  sichtbare Seite sendet einmal pro Minute `POST /api/ping`, ein offener,
  sichtbarer Tab hält die Sitzung also am Leben, ein vergessener Hintergrund-Tab nicht.
  Beim Beenden von deej wird der Server mitgestoppt. Der nächste Klick startet
  einen neuen Server mit neuem Port und Token.
- **Token:** 32 Byte aus `crypto/rand`, hex. Im Log erscheinen nur die ersten 4 Zeichen.
  `/` liefert die Seite nur mit gültigem `?token=`; die Seite legt das Token in
  `sessionStorage` (Rückfall: im Speicher) und entfernt es per `history.replaceState`
  aus der Adresszeile. API-Aufrufe senden `X-Deej-Token`; `EventSource` kann keine
  Header setzen und nutzt `?token=` an `/api/events`. Vergleich mit
  `subtle.ConstantTimeCompare`.
- **Host:** jede Anfrage (auch statische Dateien) muss `Host: 127.0.0.1:<port>` oder
  `localhost:<port>` haben (DNS-Rebinding), sonst 403 `bad_host`.
- **Herkunft:** Ist `Sec-Fetch-Site` gesetzt, muss es `same-origin` oder `none`
  sein. Schreibende Methoden prüfen zusätzlich `Origin` (falls gesetzt, muss er
  `http://127.0.0.1:<port>` oder `http://localhost:<port>` sein) und verlangen
  `Content-Type: application/json`. Ohne `Origin` und `Sec-Fetch-Site`
  (curl o. ä.) genügt das Token.
- Keine CORS-Header. Antworten tragen `Cache-Control: no-store`,
  `X-Content-Type-Options: nosniff`, `Referrer-Policy: no-referrer`,
  `X-Frame-Options: DENY` und eine strikte CSP (`default-src 'self'`,
  `frame-ancestors 'none'`). Body-Limit 1 MiB.
- Browser öffnen: neues `util.OpenURL` (Windows `rundll32 url.dll,FileProtocolHandler`,
  Linux `xdg-open`, direkt per `exec`, **ohne Shell**). `util.OpenExternal` wird
  bewusst nicht genutzt: es baut einen Shell-String, und `?` in der URL würde
  unter `bash -c` als Glob gelesen.

### 3. HTTP-API (JSON, alles unter `/api/`)

| Methode, Pfad | Zweck |
|---------------|-------|
| `GET /api/info` | `platform`, `version`, `config_path`, `config_exists` |
| `GET /api/settings` | `{settings, revision, exists}` aus der **Datei** (fehlende Schlüssel = Defaults) |
| `PUT /api/settings` | `{settings, base_revision}` validieren, schreiben; 200 `{settings, revision}`, 400 `validation_failed`, 409 `config_changed` |
| `GET /api/targets` | `{special[], processes[], devices[]}`; `special` enthält nur Ziele, die auf der Plattform existieren |
| `POST /api/targets/refresh` | Audio-Sitzungen neu einlesen (gedrosselt), liefert die Liste |
| `GET /api/ports` | `{ports:[{name, usb, vid, pid, likely}], error?}`; `likely` = passt zu `usb_ids` bzw. den Defaults |
| `GET /api/connection` | `{state, error, port, configured_port}` |
| `GET /api/autostart` / `PUT /api/autostart` | `{enabled}` (wirkt sofort, ist nicht Teil von „Save“) |
| `GET /api/calibration` | `{available, running, status, step, steps, calibrated[], last_result}` |
| `POST /api/calibration/start` / `cancel` / `reset` | Assistent steuern (409 `not_connected`/`busy`) |
| `GET /api/events` | Server-Sent Events (siehe 4) |
| `POST /api/ping` | hält die Sitzung am Leben |

Fehler haben immer die Form
`{"error": {"code": "...", "message": "English text", "fields": [{"field", "code", "message", "params"}]}}`.
`code` ist stabil (Schlüssel `errors.<code>` in der Sprachdatei), `message` ist
englischer Klartext und Rückfall. `fields` gibt es nur bei `validation_failed`
(`field` z. B. `baud_rate`, `slider_mapping.2`, `usb_ids.1`).

Settings-Form (`slider_mapping` ist ein Objekt `"<Index>": [Ziele]`):

```json
{"slider_mapping": {"0": ["master"], "1": ["chrome.exe", "spotify.exe"]},
 "invert_sliders": false, "com_port": "auto", "baud_rate": 9600,
 "noise_reduction": "default", "usb_ids": [],
 "reconnect_max_interval_seconds": 10, "connection_timeout_seconds": 5}
```

`revision` ist der SHA-256 der Dateiinhalte (gekürzt). Ändert sich die Datei
zwischen Laden und Speichern, lehnt der Server mit 409 ab, statt eine
manuelle Änderung zu überschreiben.

### 4. Live-Daten: Server-Sent Events und ein nicht blockierender Abgriff

- **Slider:** `GET /api/events` liefert `event: sliders` mit
  `{raw:[...], percent:[...]}` (0..1, entspricht dem, was deej anwendet:
  Kalibrierung, Invertierung, **ohne** Rauschfilter-Gate, damit die Balken
  flüssig laufen). Quelle ist das bestehende `SubscribeToRawValues` (ADR-0007):
  gepuffert, verwirft bei vollem Puffer, kostet ohne Abonnent einen atomaren
  Zähler. Es gibt **keinen** neuen Eingriff in `serial.go`. Das Abonnement besteht nur,
  solange mindestens ein SSE-Client verbunden ist; die Werte werden auf höchstens
  20 Hz zusammengefasst.
- **Zustände:** `event: connection`, `event: calibration`, `event: config`
  (Config wurde neu geladen) über denselben Strom.
- **Nicht blockierend:** Der `hub` hält pro Client eine Map „letzter Wert je
  Ereignisname“ und einen Weckkanal der Größe 1. `Publish` sperrt nur kurz die
  Client-Map, schreibt nie auf das Netz und blockiert nie. Ein stehender Client
  überschreibt höchstens seine eigenen Werte (alle Ereignisse sind
  „letzter Stand zählt“). Heartbeat-Kommentar alle 15 s.
- Die Registrierung bei `SerialIO`/Kalibrierungs-Manager/Config erfolgt **einmal**
  bei der Erzeugung des Adapters (vor `run()`), die Callbacks leiten an die jeweils
  aktuellen SSE-Abonnenten weiter. Damit entstehen weder unsynchronisierte
  `SubscribeToChanges`-Aufrufe noch Abonnenten, die sich nie abmelden.

### 5. Schreiben der Config (Abweichung von ADR-0004: Textpatch statt Node-Re-Encode)

ADR-0004 schlägt `yaml.v3` mit Node-API vor. Das Experiment (siehe Kontext) zeigt,
dass der Encoder das Layout verändert. Entscheidung: `yaml.v3` wird zum **Parsen**
genutzt (Node-Baum mit Zeile/Spalte und Kommentaren), geschrieben wird per
**Textpatch auf den Originalbytes**:

1. Datei parsen, Einträge des Top-Level-Mappings und von `slider_mapping` mit
   ihren Zeilenbereichen bestimmen (Ende = letzte Zeile vor dem nächsten
   Eintrag, ohne nachlaufende Leer- und Kommentarzeilen, die zum nächsten Eintrag gehören).
2. Eingabe mit dem **aktuellen** Dateiinhalt vergleichen. Nur Schlüssel (bzw.
   einzelne Slider-Einträge), deren Wert sich geändert hat, werden ersetzt;
   neue Schlüssel werden am Dateiende angehängt, entfernte Slider-Einträge
   gelöscht. Alles andere bleibt Byte für Byte erhalten, einschließlich Leerzeilen,
   Kommentaren und Zeilenenden (CRLF/LF wird erkannt). Skalare behalten Kommentare
   in derselben Zeile.
3. Werte werden mit `yaml.Marshal` gerendert (automatisches Quoting), mehrere
   Ziele als Block-Liste, ein Ziel als Skalar. Eine bestehende Listen- bzw.
   Flow-Schreibweise eines Slider-Eintrags bleibt erhalten.
4. Das Ergebnis wird **nochmals geparst und gelesen**; weicht es von der Eingabe
   ab (Patch-Fehler), wird nichts geschrieben (Fehler `write_failed`).
5. Schreiben mit `util.WriteFileAtomic` (aus `calibration_store.go` herausgelöst,
   dort bleibt `writeFileAtomic` als dünner Aufruf). Vor dem ersten Überschreiben
   wird `config.yaml.bak` angelegt, **falls sie nicht existiert**; sie wird nie
   überschrieben. Existiert die Datei nicht, wird sie aus den Eingaben neu erzeugt.
6. `usb_ids` leer: ein vorhandener Schlüssel wird zu `usb_ids: []` (Kommentare
   bleiben), ein fehlender wird nicht angelegt.

Nicht von der GUI verwaltet: `logs/preferences.yaml` (interne Config, ihr
`slider_mapping` wird weiterhin in die Laufzeitzuordnung gemischt, die GUI zeigt
nur `config.yaml`).

Validierung (vor dem Schreiben, gleiche Regeln wie `config.go`, an einer Stelle
strenger): `baud_rate > 0`; `reconnect_max_interval_seconds >= 1`;
`connection_timeout_seconds >= 0`; `noise_reduction` ∈ {`low`,`default`,`high`};
`usb_ids` jeweils `VID:PID` mit 1–4 Hex-Ziffern oder `VID:*` (config.go akzeptiert
bis 8 Ziffern; USB-IDs sind 16 Bit); `com_port` nicht leer (`auto` wird
kleingeschrieben); Slider-Index ganzzahlig 0..255; Ziele nicht leer, ohne
Zeilenumbruch, höchstens 200 Zeichen, Duplikate werden entfernt.

### 6. Keine doppelte „Configuration reloaded“-Meldung

Der Watcher übernimmt GUI-Schreibvorgänge wie jede andere Änderung (derselbe
Reload-Pfad, ADR-0004), unterdrückt aber den Toast:

- Die GUI meldet vor dem Schreiben den SHA-256 der neuen Bytes
  (`NoteSelfWrite`). Nach einem erfolgreichen Reload vergleicht der Watcher den
  Hash der Datei mit dem gemeldeten (10 s gültig); bei Gleichheit entfällt nur
  die Benachrichtigung. Eine **manuelle** Änderung hat einen anderen Hash und
  meldet weiterhin. Ein Hash statt eines Zeitfensters verhindert, dass eine
  gleichzeitige Handänderung verschluckt wird.
- **Eigener Watcher statt `viper.WatchConfig`** (Abweichung von „bestehender
  Hot-Reload“ in ADR-0004; der Reload-Pfad `Load` → Benachrichtigung →
  `onConfigReloaded` bleibt derselbe, nur der Auslöser ist ersetzt). Er überwacht
  das Verzeichnis per fsnotify, reagiert auf `Write` und `Create` der
  Config-Datei (`Remove`/`Rename` sind nur die kurze Lücke beim Ersetzen),
  entprellt 100 ms nach dem letzten Ereignis und lädt nur neu, wenn sich der
  Inhalt (SHA-256) tatsächlich geändert hat. Das ersetzt auch die frühere
  Sperre „maximal ein Reload je 500 ms“, die eine zweite echte Änderung
  verschluckte. Editoren, die per Rename speichern, werden damit erstmals erkannt.

### 7. Externe Änderungen

Nach jedem erfolgreichen Reload sendet der Server `event: config` mit der
aktuellen Revision. Die Seite ignoriert das Ereignis, wenn die Revision ihrem
Stand entspricht (eigenes Speichern). Sonst lädt sie das Formular neu, **falls es
unverändert ist**, und zeigt andernfalls ein Banner „config.yaml hat sich
geändert“ mit „Neu laden“ und „Meine Änderungen behalten“. Eine ungültige Datei
löst keinen Reload aus; beim nächsten `GET /api/settings` meldet der Server
`config_unreadable` mit der Parser-Meldung.

### 8. Sprachen

- Alle UI-Texte stehen in `web/locales/en.json` (flache Schlüssel,
  `{name}`-Platzhalter). Das HTML nutzt `data-i18n`, `data-i18n-title`,
  `data-i18n-aria-label`, `data-i18n-placeholder`; Skripte nutzen `t('key', {params})`.
- `web/locales/languages.json` listet die Sprachen (`code`, `name`). Beim Laden
  wird `navigator.languages` gegen die Liste geprüft (erst voller Code, dann
  Basissprache), `en.json` wird **immer** geladen und ist Rückfall pro Schlüssel.
  Eine neue Sprache = neue JSON-Datei + Eintrag in `languages.json`; es wird
  jetzt **keine** weitere Sprache angelegt.
- Der Server sendet Fehler als stabilen Code plus englischen Text; die Seite
  zeigt `errors.<code>` aus der Sprachdatei, falls vorhanden, sonst `message`.
- Ein Test prüft, dass alle im HTML/JS verwendeten Schlüssel (und alle
  Fehlercodes des Servers) in `en.json` existieren.
- Tray-Menü und Toasts bleiben vorerst englische Literale (wie in ADR-0004
  vorgesehen: später derselbe Katalog).

### 9. Kalibrierung in der GUI

Die GUI ruft `StartWizard`, `CancelWizard`, `IsWizardRunning`, `Reset` und
`OnWizardStatus` des Managers auf (ADR-0007). Neu am Manager ist nur
`OnWizardResult(func(code, detail string))` (`saved`, `cancelled`, `failed`),
damit die Seite das Ergebnis anzeigen kann; die Toasts bleiben unverändert.
Die Statustexte werden im Adapter in Codes (`starting`, `move_100`, `move_50`,
`move_0`) mit Schritt 1–3 übersetzt. Die Seite zeigt zusätzlich die Roh-/Prozentbalken
(aus dem Slider-Strom), damit man die Bewegung sieht.

### 10. Abhängigkeit

`gopkg.in/yaml.v3 v3.0.1` (bereits im Modulcache, Viper zieht yaml.v3 ohnehin
indirekt). Die `go`-Direktive in `go.mod` wird von 1.14 auf **1.16** angehoben,
weil der Compiler `go:embed` bei `go 1.14` ablehnt (ADR-0004: „mindestens
1.16“). Höher geht es nicht: der Code nutzt keine APIs jenseits Go 1.16 und
keine Generics.

## Bewusst nicht umgesetzt

- Firmware-Einstellungen (Slider-Anzahl, Pins): bleibt offen aus ADR-0004.
- Weitere Sprachen, Sprachauswahl im UI (nur Browser-Sprache), lokalisierte Tray-Texte.
- Bearbeiten von `calibration.yaml` oder Werten einzelner Slider-Kalibrierungen.
- Lautstärke-Vorschau über die Balken hinaus, Mute, Profile.
- Authentifizierung über das Token hinaus; HTTPS (nur Loopback).
- Mehrere gleichzeitige Browser-Sitzungen mit Konfliktauflösung über die Revision hinaus.
- Eigenes App-Fenster (Option D aus ADR-0004).

## Konsequenzen

- Positiv: GUI ist ohne Hardware testbar (Fake-Backend, `httptest`), die Demo zeigt
  dieselbe Oberfläche. Handgepflegte `config.yaml` bleibt diff-freundlich.
- Positiv: Ein hängender Browser kann die Serial-Schleife nicht aufhalten.
- Negativ: Der Textpatch ist eigener Code (Zeilenlogik) und braucht Tests mit
  Grenzfällen (Flow-Stil, fehlende Schlüssel, CRLF). Die Absicherung ist die
  Rückprüfung nach dem Patch.
- Negativ: Der Austausch des Watchers in `config.go` ist der größte Eingriff in
  bestehenden Code (Merge mit Upstream, ADR-0001). Dafür gibt es Tests mit echtem
  Dateisystem (Rename-Ersetzung mehrfach hintereinander, Doppelereignisse).
- Risiko: Ein Wechsel des Verzeichnisses der Config zur Laufzeit wird nicht
  verfolgt (wie bisher).

## Akzeptanzkriterien

- [ ] Tray → „Settings...“ öffnet die Seite; ohne Token, mit fremdem `Host` oder
      `Origin` antwortet der Server mit 403.
- [ ] Speichern ändert nur geänderte Schlüssel, Kommentare/Leerzeilen bleiben; ungültige Eingaben schreiben nichts.
- [ ] Speichern über die GUI löst den Reload aus, aber keinen „Configuration reloaded“-Toast; Handänderungen melden weiter.
- [ ] Ein stehender SSE-Client blockiert weder Serial-Leser noch Server.
- [ ] Nach 10 Minuten Leerlauf ist der Listener geschlossen.
- [ ] Alle UI-Texte kommen aus `en.json`; fehlende Schlüssel fallen auf Englisch zurück.

## Ergänzung 2026-10-17: Ergebnisse des Code-Reviews

Behoben:
- **Datenrennen im Session-Map:** `lastSessionRefresh` und `unmappedSessions` werden jetzt über
  `refreshLock` geschützt, weil Tray, Slider-Pfad und Einstellungsseite sie aus verschiedenen
  Goroutinen lesen und schreiben.
- **Speichern gegen parallele Bearbeitung:** `save()` liest die Datei unmittelbar vor dem Ersetzen
  noch einmal und meldet bei Abweichung `config_changed`. Ein Rest-Zeitfenster bleibt, weil das
  Ersetzen per Umbenennen gegenüber fremden Schreibern nicht atomar sein kann.
- **Zeilenenden:** Unveränderte Zeilen behalten ihr eigenes Zeilenende, und eine fehlende letzte
  Zeilenschaltung bleibt fehlend.
- **USB-IDs:** Die Seite akzeptiert bis zu 8 Hex-Ziffern, wie der Parser in `serial_discovery.go`.
- **Doppelte Sliderschlüssel** (`"1"` und `"01"`) werden mit `slider_index_duplicate` abgelehnt.
- **Doppelte Logik:** `handleLine` und die Live-Balken nutzen dieselbe Funktion `volumeScalar`.
- Routentabelle wird einmal pro Server gebaut; tote Prüfung `Available` entfernt.

Bewusst nicht geändert:
- **Token in der Befehlszeile des Browser-Starts:** Die URL mit Token steht kurz in der
  Befehlszeile von `rundll32`/`xdg-open`. Prozesse desselben Benutzers könnten die
  Einstellungs-API damit aufrufen, sie könnten aber ebenso direkt `config.yaml` oder die Registry
  ändern. Für andere Benutzer sind Befehlszeilen nicht lesbar. Eine Verbesserung (einmaliges
  Start-Token, das gegen ein Sitzungstoken getauscht wird) wäre möglich, bräuchte aber Änderungen an
  Server und Seite und wird auf später verschoben.
- **`/api/ports` liest die Config bei jedem Aufruf neu:** eine kleine Datei, selten aufgerufen;
  Zwischenspeichern lohnt den Aufwand nicht.
