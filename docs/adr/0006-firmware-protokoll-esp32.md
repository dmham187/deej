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

## Offene Fragen

- Wie viele Slider und welche Pins am C3 Super Mini?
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
