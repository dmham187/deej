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

## Ergänzung: Umsetzung der ersten Fassung

Stand der Umsetzung (Firmware 0.3.0, Client, Einstellungsseite). Der Status bleibt
**Proposed**, bis die Firmware auf echter Hardware geprüft ist. Das Verhalten der
Firmware wurde nur durch einen Host-Test der Zeilenanalyse
(`arduino/tests/protocol_test.cpp`) und durch Kompilieren abgesichert, der Client
durch Tests mit simulierten Verbindungen.

### Zeilenformat

Alle Zeilen sind Text, mit CRLF oder LF beendet. PC → Controller höchstens 64 Zeichen
ohne Zeilenende; längere Zeilen, Zeilen mit Steuerzeichen oder Bytes außerhalb von
druckbarem ASCII (auch NUL) werden ohne Wirkung verworfen. Ein `\r` wird überlesen.

| PC → Controller | Antwort | Bedeutung |
|-----------------|---------|-----------|
| `?caps` | `!caps\|1\|fw=<version>\|pins=<gpio,gpio,...>\|max=<n>` | Fähigkeiten. `1` ist die Protokollversion, `pins` sind die erlaubten GPIOs, `max` die größte Slider-Anzahl |
| `!set\|pins\|<gpio,gpio,...>` | `!ok\|set\|pins` oder `!err\|set_invalid\|pins` | Vormerken. Gültig: 1 bis `max` Einträge, nur Dezimalzahlen ohne Vorzeichen, Leerzeichen und führende Nullen, jeder Eintrag in der Liste der erlaubten Pins, keiner doppelt. Bei ungültiger Liste ändert sich nichts |
| `!apply` | `!ok\|apply` | Vorgemerkte Werte atomar übernehmen (`pinMode`, Fehler- und Sprungzustand je Slider zurücksetzen, `sentValues = -1`, `lastSend = 0`); danach folgt sofort eine vollständige Slider-Zeile. Ohne vorgemerkte Werte ändert sich nichts, die Antwort kommt trotzdem |
| `!defaults` | `!ok\|defaults` | Eingebaute Pins vormerken und übernehmen |

Alles andere wird ohne Antwort ignoriert, auch `!set|<anderer Name>|...` (Abweichung vom
Entscheidungsteil, der dafür `!err|set_invalid|<name>` nannte: mit nur einer Einstellung
gibt es nichts anderes zu melden).
Statt `<einstellung>=<min>..<max>` enthält `!caps` die Felder `pins=` und `max=`;
unbekannte Felder darf der Client ignorieren, damit spätere Versionen (Display)
Felder ergänzen können. `!info|hello` und `!info|boot` melden weiterhin die **aktuelle**
Slider-Anzahl (`sliders=<n>`).

Die Firmware liest höchstens 32 Byte pro `loop()`-Durchlauf, damit der 5-ms-Takt bleibt.
Die Analyse steht ohne Arduino-Abhängigkeit in `deej_protocol.h`.

### Erlaubte Pins

ESP32-C3 Super Mini: **GPIO0 bis GPIO4** (ADC1). GPIO5 ist ADC2 und unzuverlässig,
GPIO8 und GPIO9 sind Strapping-Pins, GPIO18 und GPIO19 sind USB. Die Liste steht als
eine Konstante (`ALLOWED_PINS`) im Sketch, andere Boards ändern nur diese. Obergrenze
der Arrays: `MAX_SLIDERS = 8`. Standard: 5 Slider auf `A0` bis `A4`. Die Standard-Pins
werden **nicht** in `!caps` gemeldet; steht kein `controller:` in der Config, zeigt die
Seite „Firmware-Standard“ und bietet erst beim Wählen eigener Pins eine Liste an.

### Zeitlimits

| Wert | Festgelegt |
|------|------------|
| Warten auf `!caps` | 1,5 s; `?caps` wird nach 0,5 s **einmal wiederholt**, weil ein Befehl verloren gehen kann, solange die Firmware ihren USB-Port noch aufbaut. Zwei Antworten sind harmlos |
| Warten auf `!ok\|apply` bzw. `!ok\|defaults` | 1 s, danach Warnung im Log, **eine** Benachrichtigung, Slider-Zeilen gelten wieder |
| Schreiben auf die Verbindung | 3 s; danach gilt die Verbindung als hängend und wird über den normalen Reconnect-Weg neu aufgebaut |
| Warteschlange der Schreibbefehle | 8 Zeilen, nie blockierend; läuft sie über, zählt das wie ein hängendes Schreiben |
| Wiederholung derselben Benachrichtigung | frühestens nach 10 Minuten |

### Ablauf im Client (Präzisierungen)

- `controller.pins` wird in `config.go` geprüft (1 bis 8 Einträge, ganze Zahlen,
  nicht negativ, ohne Doppelte); ungültig bedeutet Warnung im Log und „Abschnitt fehlt“.
  Gegen die gemeldeten erlaubten Pins und `max` prüft der Client erst nach `!caps`.
  Ungültige Pins werden nicht gesendet (einmalige Benachrichtigung, Zustand `error`
  mit Code `pins_invalid`); der Controller behält dann seine bisherigen Pins.
- Nach `!caps`: Gibt es `controller.pins`, folgen `!set|pins|...` und `!apply` ohne
  Zwischenschritt. Gibt es den Abschnitt nicht, sendet der Client `!defaults`, damit
  ein Controller mit alten RAM-Werten deterministisch zurückkehrt.
- Bis die Bestätigung kommt, ignoriert der Client Slider-Zeilen (eigenes Flag, nicht das
  der Kalibrierung). Die Bestätigung wird in der Reihenfolge der Zeilen verarbeitet:
  Wenn `!ok|apply` gelesen ist, gilt die nächste Zeile bereits wieder. Danach
  `RequestResync()`. Mehrere ausstehende Übernahmen werden gezählt.
- Erneut gesendet wird bei Änderung von `controller.pins` im Hot-Reload (nur wenn sich
  die Liste ändert, ohne Reconnect) und bei `!info|boot` mitten in der Verbindung. Bei
  einer Firmware ohne Antwort („legacy“) löst `!info|boot` eine erneute Frage nach
  `?caps` aus (die Firmware kann inzwischen neu geflasht sein).
- Antwortet die Firmware auf `!set` mit `!err|set_invalid|...`, wird das geloggt und
  einmal angezeigt; der Zustand ist danach `error` (Code `set_invalid`), obwohl `!apply`
  folgt (es wirkt dann nicht, weil nichts vorgemerkt ist).
- Die Firmware-Version und der Neustartgrund erscheinen jetzt auch beim Verbinden im
  Log: `probe()` in der automatischen Erkennung las die `!info`-Zeilen bisher und
  verwarf sie, jetzt werden sie (höchstens 16) an die Sitzung weitergegeben. Die
  Erkennung bleibt passiv, `?caps` wird erst nach der Verifizierung gesendet.
- Schreiben geschieht in einer Goroutine je Verbindung (`serial_writer.go`) mit
  Warteschlange und Zeitlimit. Der Lesepfad und der Supervisor warten nie darauf.

### Zustand für die Seite

`GET /api/controller` und das Ereignis `controller` liefern: `state` (`unknown`,
`legacy`, `applying`, `ready`, `error`), `supported`, `firmware`, `protocol`,
`allowed_pins`, `max_sliders`, `applied_pins` (leer: Firmware-Standard oder unbekannt)
und bei `error` einen `error`-Code (`pins_invalid`, `set_invalid`, `apply_timeout`,
`caps_malformed`). Die gemeldeten Fähigkeiten bleiben nach dem Trennen bekannt (Zustand
dann `unknown`), bis ein anderer Controller sich als `legacy` herausstellt. Solange
nichts gemeldet wurde, prüft die Seite nur die Grenzen, die jeder Controller hat
(1 bis 8, eindeutig, nicht negativ).

Die Einstellungsseite hat den Abschnitt „Controller“. Bei `legacy`, oder ohne Verbindung
und ohne bekannte Fähigkeiten, zeigt sie nur eine Erklärung. Nach dem Speichern geänderter
Pins oder einer geänderten Anzahl erscheint der Hinweis zur Kalibrierung mit Schaltfläche
(nur auf der Seite, solange sie offen ist); `calibration.yaml` wird nie automatisch
gelöscht. Der Client schreibt zusätzlich einen Log-Eintrag, wenn sich die Pins gegenüber
der vorigen Übernahme geändert haben.

### Beantwortete offene Fragen

- Timeouts: 1,5 s für `?caps`, 1 s für `!ok|apply` (siehe Tabelle).
- Zwei Quellen für die Slider-Anzahl: Nach `!ok|apply` ist die Zeile der Firmware
  maßgeblich. Der Client erkennt die Anzahl aus der Slider-Zeile wie bisher
  („Detected sliders“) und setzt alles neu, wenn sie sich ändert.

### Nicht Teil dieser Fassung

Einstellungen außer Pins und Anzahl, NVS, Flashen aus der GUI, Display. Nicht geprüft
(braucht Hardware): das Verhalten der Firmware 0.3.0 auf dem Controller und das Schreiben
auf den echten seriellen Port unter Windows (z. B. ob das erste `?caps` ankommt, bevor
die Firmware das Öffnen des Ports bemerkt hat; deshalb die Wiederholung).

## Ergänzung 2026-10-17: Ergebnisse des Code-Reviews

- **Ungültiges `controller.pins`:** Ein vorhandener, aber unbrauchbarer Eintrag (Tippfehler) wird
  nicht mehr wie ein fehlender Abschnitt behandelt. Der Client sendet dann **nichts** (insbesondere
  kein `!defaults`), der Controller behält seine Pins, und es gibt eine Meldung. Nur ein wirklich
  fehlender Abschnitt führt zu `!defaults`.
- **Feste Ports:** Bei `com_port: COM4` (und beim zuletzt genutzten Port nach einem Neuaufbau) findet
  keine Verifikation statt. `?caps` geht dort an das Gerät, das der Nutzer ausdrücklich eingestellt hat.
  Original-Sketche ignorieren die Eingabe. Die Aussage „nichts vor der Verifikation“ gilt nur für
  `com_port: auto`.
- **Bewusst nicht geändert:** Ändert die Seite Pins und ist die Pin-Liste für den verbundenen
  Controller ungültig, lässt sich bis zur Korrektur nichts anderes speichern. Außerhalb des
  einfachen Fall-Umschreibens (`controller:` als Flow-Mapping) formatiert der Patcher die übrigen
  Schlüssel des Abschnitts neu.
