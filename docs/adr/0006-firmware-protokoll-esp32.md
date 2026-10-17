# ADR-0006: Firmware und Protokoll für den ESP32-C3

- **Status:** Proposed
- **Datum:** 2026-10-17
- **Betrifft:** `arduino/` (neue ESP32-Firmware), `pkg/deej/serial.go`

## Kontext

Das Upstream-Protokoll ist eine Textzeile `v0|v1|...|vN\r\n` mit Werten
0–1023 (`expectedLinePattern`). Die Upstream-Firmware
(`arduino/deej-5-sliders-vanilla`) liest die Slider und sendet **alle 10 ms**
eine Zeile, unabhängig davon, ob sich etwas geändert hat.

Zielhardware: **ESP32-C3 Super Mini** mit nativem USB-Serial/JTAG
(siehe ADR-0002). Abweichungen zum Arduino:

- **ADC-Auflösung:** Der ESP32 liest standardmäßig 12 Bit (0–4095). Der
  Client verwirft Zeilen, deren **erster** Wert > 1023 ist (`handleLine`).
  Die Firmware muss deshalb auf 10 Bit skalieren
  (`analogReadResolution(10)` oder `map`).
- **ADC-Nichtlinearität:** Der ESP32-ADC ist an den Rändern ungenau und
  rauscht; eine Glättung (Mittelwert über wenige Messungen) in der Firmware
  ist sinnvoll.
- **Pins:** Die C3 Super Mini hat nur wenige ADC-Pins (GPIO0–GPIO4); Slider-
  Anzahl und Pin-Zuordnung hängen davon ab.

Der Wunsch ist, nur **bei Änderung** zu senden. Dann entsteht ohne zusätzliche
Signale ein Problem: Der Client kann „Controller ruhig“ nicht von „Verbindung
tot“ unterscheiden (Stille-Timeout aus ADR-0003).

## Entscheidungstreiber

- Alte Clients und die Upstream-Firmware sollen mit dem neuen Protokoll
  weiter zusammenarbeiten (ADR-0001).
- Der Client soll Verbindungsabbruch **und** Firmware-Fehler erkennen.
- Möglichst einfach, textbasiert und menschenlesbar in einem Serial Monitor.

## Betrachtete Optionen

### Option A: Weiter kontinuierlich senden
Funktioniert mit allem, ist aber ständiger Datenverkehr und Last für
Client-Parsing ohne Nutzen.

### Option B: Nur bei Änderung, ohne Heartbeat
Der Client könnte ein Timeout nicht nutzen; ein hängender ESP bleibt
unbemerkt.

### Option C: Bei Änderung, plus periodischer Heartbeat
Wird eine Zeile gesendet, wenn sich ein Wert geändert hat **oder** seit der
letzten Zeile ≥ 1 s vergangen ist. Der Heartbeat ist **die vollständige
aktuelle Sliderzeile** – ein gültiges Upstream-Paket. Es braucht keine neue
Zeilenart.
- (+) Rückwärtskompatibel, keine Protokolländerung für den Heartbeat.
- (+) Nach einem Reconnect sind die Slider spätestens eine Sekunde später
  synchron (Client setzt beim Verbinden `lastKnownNumSliders = 0`).
- (+) Das Stille-Timeout (5 s) hat Spielraum für 4 verlorene Heartbeats.

### Option D: Zusätzlich Status-/Fehlerzeilen
Zeilen, die mit `!` beginnen, sind **Meldungen der Firmware** und passen nicht
auf `expectedLinePattern`; Upstream-Clients ignorieren sie daher
(Pattern-Mismatch). Beispiel: `!err|adc_fail\r\n`, `!info|boot\r\n`.

## Entscheidung (vorgeschlagen)

**Option C und D zusammen.**

1. **Sliderzeile** wie bisher (`v0|v1|...\r\n`, Werte 0–1023). Gesendet bei
   Änderung (mit kleiner Hysterese gegen ADC-Rauschen) und mindestens alle
   1000 ms als Heartbeat.
2. **Meldezeilen** beginnen mit `!`, Format `!<art>|<code>[|<text>]\r\n`.
   Festgelegte Arten:
   - `!info|boot` – Firmware gestartet (zeigt unbeabsichtigten Reset).
   - `!err|<code>` – Fehler, z. B. `adc_fail`.
3. **Client:** Meldezeilen werden geloggt; `!err` löst eine einmalige
   Desktop-Benachrichtigung aus (entprellt, wie die Verbindungsmeldungen aus
   ADR-0003). `!info|boot` mitten in einer bestehenden Verbindung wird als
   Hinweis „Controller wurde neu gestartet“ geloggt und löst einen Resync aus.
4. Das Stille-Timeout (`connection_timeout_seconds`) bleibt Standard 5 s; für
   Firmware ohne Heartbeat ist der Wert `0`.
5. **Baudrate:** unverändert 9600 als Defaultwert (bei nativem USB-CDC
   ohne Wirkung, siehe ADR-0002).
6. **Neue Firmware** für den C3 als eigener Ordner
   (`arduino/deej-esp32c3/`), die Upstream-Sketche bleiben unverändert.

## Konsequenzen

- Positiv: Keepalive ohne neue Zeilenart, voll rückwärtskompatibel.
- Positiv: Desktop kann Firmwarefehler anzeigen.
- Negativ: Der Client braucht ein Parsing für `!`-Zeilen vor dem
  Pattern-Check.
- Risiko: Firmware, die hängt, aber noch USB-seitig lebt, sendet auch keinen
  Heartbeat mehr. Das ist so gewollt: Dann greift das Timeout und deej
  meldet den Controller als nicht erreichbar.
- Folgearbeit: Auf der Firmware-Seite ein Watchdog, damit ein hängender ESP
  sich neu startet und dann `!info|boot` meldet.

## Ergänzung 2026-10-17: Aktuell eingesetzte Firmware

Die laufende Firmware ist der Upstream-Sketch mit drei Abweichungen:

- **5 Slider** an `A0`–`A4`.
- **Skalierung `analogRead(...) / 4`:** Das macht aus 12 Bit (0–4095) die
  Werte 0–1023. Der ADC-Wert 4095 ergibt 1023, die Skalierung passt damit zum
  Client. Eine Mittelung gegen ADC-Rauschen gibt es nicht.
- **Startmeldung** `Geht los...` nach `Serial.begin(9600)`. Sie passt nicht auf
  `expectedLinePattern` und wird vom Client ignoriert, weshalb sie aktuell
  unschädlich ist. Mit dieser ADR wird sie durch `!info|boot` ersetzt.
  Hinweis: Beim nativen USB-CDC des C3 kann eine Meldung direkt nach dem Start
  verloren gehen, wenn der PC den Port noch nicht geöffnet hat. Zuverlässig ist
  sie nur, wenn die Firmware sie nach dem Öffnen des Ports wiederholt oder
  der Client per `Serial`-Verbindungsstatus wartet (`if (Serial)`).
- Sendet weiterhin **kontinuierlich alle 10 ms** (kein Senden bei Änderung,
  kein Heartbeat). Solange das so ist, ist `connection_timeout_seconds: 5`
  unproblematisch, und die Reconnect-Logik aus ADR-0003 funktioniert ohne
  Firmware-Änderung.

Damit ist die Slider-Anzahl (5, Pins `A0`–`A4`) für die erste
ESP32-Firmware festgelegt.

## Ergänzung 2026-10-17: Umsetzung (Branch `feature/esp32-firmware`)

- **Firmware:** `arduino/deej-esp32c3/deej-esp32c3.ino`, 5 Slider an `A0`–`A4`.
  Kompiliert mit `arduino-cli` für `esp32:esp32:nologo_esp32c3_super_mini`
  (ESP32-Core 3.3.11, „USB CDC On Boot“ aktiv). Noch nicht auf dem Gerät
  geflasht und erprobt.
- **Senden:** bei Änderung (Schwelle 2 von 1023, Endanschläge werden immer exakt
  gemeldet) und mindestens alle 1000 ms als Heartbeat; ADC-Mittelung über
  8 Messungen; Schleife alle 5 ms. Gesendet wird nur, solange der PC den Port
  geöffnet hat (`if (Serial)`), damit native USB-Schreibzugriffe nicht blockieren.
- **Meldezeilen:** `!info|boot` beim Start, `!info|hello` sobald der PC den Port
  öffnet (neu gegenüber der Entscheidung oben; danach folgt sofort die
  vollständige Sliderzeile), `!err|adc_fail` bei fehlgeschlagenem ADC-Lesen,
  höchstens alle 10 s.
- **Client:** `pkg/deej/serial_messages.go`. `!info` wird geloggt, `boot` und
  `hello` lösen einen Resync aller Slider aus. `!err` wird geloggt und löst pro
  Fehlercode höchstens alle 10 Minuten eine Desktop-Benachrichtigung aus.
  Unbekannte Arten werden ignoriert.
- **Nicht umgesetzt:** Watchdog (die API unterscheidet sich zwischen ESP32-Core
  2.x und 3.x und ist ohne Gerät schwer zu prüfen). `adc_fail` ist nur eine
  Vorsichtsmaßnahme, ob `analogRead` auf dem C3 überhaupt Fehler zurückgibt, ist
  ungeprüft.
- **Verhalten bei Pegelsprung:** Der Client begrenzt nichts; die
  Rauschunterdrückung des Clients wirkt zusätzlich zur Schwelle der Firmware.

## Offene Fragen

- Slider-Anzahl: Die ursprüngliche Frage ist mit 5 beantwortet; ob sie später
  per GUI/Firmware konfigurierbar sein soll, ist offen (ADR-0004).
- Soll die Firmware später auch Befehle vom PC entgegennehmen (z. B.
  Slider-Anzahl abfragen, LED-Status)? Das wäre ein eigenes Protokoll-Update.
- Heartbeat-Intervall 1 s ausreichend oder lieber 500 ms?

## Akzeptanzkriterien

- [ ] Firmware sendet nur bei Änderung plus Heartbeat, Werte liegen in 0–1023.
- [ ] Upstream-deej (ohne Änderung) kann die Firmware nutzen.
- [ ] Zieht man das Kabel, meldet der Client binnen Timeout; hält die
      Firmware an, erkennt der Client dies per Timeout.
- [ ] `!err|...` führt zu genau einer Benachrichtigung.
- [ ] Unit-Tests für das Parsen von Meldezeilen im Client.
