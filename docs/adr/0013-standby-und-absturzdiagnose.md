# ADR-0013: Standby-Robustheit und Absturzdiagnose

- **Status:** Proposed
- **Datum:** 2026-11-15
- **Betrifft:** `pkg/deej/serial.go`, `serial_safe.go`, `resume.go`, `logger.go`, `deej.go`

## Kontext

Beobachtung des Nutzers: **deej verschwindet, wenn der PC in den Standby geht.** Das Log der
Release-Version 0.10.0 (laufend seit 14:18) endet am 15.11.2026 um 18:12:27 mit

```
WARN  deej.serial  Serial connection lost  {"reason": "no data received for 5s"}
```

Windows meldet den Standby um 18:12:22. Nach dieser Zeile gibt es **keine weitere Zeile**, auch nicht die
Benachrichtigung „Controller disconnected“ oder einen Wiederverbindungsversuch, die sonst innerhalb einer
Sekunde folgen. Der Prozess läuft nicht mehr. Es gibt keinen Eintrag zu einem Absturz in der Windows-Ereignisanzeige,
keine `deej-crash-*.log` und keine „Stopping“-Zeile, also kein geordnetes Beenden.

Die Ursache ist **nicht bewiesen**. Der Code nach der Log-Zeile (`onConnectionLost`) aktualisiert Tray und
Einstellungsseite über Listener und zeigt eine Benachrichtigung. Beides lief bisher auf der Goroutine des
Verbindungs-Supervisors. Ein Panic oder Hänger dort (etwa beim Tray, dessen Fenster nach dem Aufwachen ungültig sein
kann) würde den Supervisor stoppen oder den Prozess beenden. Ein GUI-Build ohne Konsole verliert die Ausgabe eines
Go-Panics ganz, weil nichts auf Standardfehler hört, und `recoverFromPanic` aus Upstream wird nirgends verwendet.

## Entscheidung

Zwei Ziele: die wahrscheinlichen Ursachen entschärfen und beim nächsten Mal eine Spur hinterlassen.

1. **Listener und Benachrichtigungen vom Supervisor entkoppeln.** Zustandsänderungen gehen in eine Warteschlange
   (32 Einträge) und werden von einer eigenen Goroutine an Tray und GUI gemeldet. Benachrichtigungen laufen in
   eigenen Goroutinen. Jeder Aufruf ist mit `recover` geschützt, ein Panic wird mit Stack im Log vermerkt. Ein
   hängender Tray oder Toast blockiert die Wiederverbindung nicht mehr.
2. **Absturzspur.** `recoverFromPanic` schützt jetzt den Supervisor: Es schreibt `deej-crash-*.log` und beendet
   deej geordnet. Für Release-Builds ohne Konsole wird der Standardfehler auf die Logdatei umgelenkt (Windows:
   `SetStdHandle`), damit auch unbehandelte Panics anderer Goroutinen und fatale Laufzeitfehler im Log landen.
3. **Standby erkennen.** Ein Zeitgeber vergleicht alle 2 s die Wanduhr. Springt sie um mehr als 10 s, gilt das als
   Aufwachen aus dem Standby: deej erneuert die Verbindung zum Controller sofort (`RenewConnection`) und liest die
   Audiositzungen neu. Der alte Port-Handle gilt danach nicht mehr als vertrauenswürdig.
4. **Zustandsänderungen auf Info-Ebene loggen.** Auch Release-Logs zeigen jetzt `Connection state changed`.

## Konsequenzen

- Positiv: Eine Ursache im Tray oder bei Benachrichtigungen kann die Verbindung nicht mehr beenden. Tritt der Fehler
  anderswo auf, steht er im Log oder in einer Absturzdatei.
- Negativ: Die eigentliche Ursache ist weiter offen. Verschwindet deej weiterhin, liefert das nächste Log den Grund.
- Die Wanduhr-Erkennung kann bei großen Zeitkorrekturen (NTP, manuell) fälschlich auslösen. Folge ist nur eine
  Erneuerung der Verbindung.
- Benachrichtigungen sind nicht mehr geordnet gegenüber dem Zustandswechsel.

## Offene Fragen

- Läuft der Prozess nach dem Aufwachen noch (Task-Manager) oder ist er weg? Das Log der 0.10.0 beantwortet das nicht.
- Hilft ein Zeichen aus Windows (`WM_POWERBROADCAST`) besser als die Uhr-Erkennung? Dafür braucht deej ein eigenes
  Fenster.

## Akzeptanzkriterien

- [ ] Nach Standby und Aufwachen läuft deej weiter und verbindet sich innerhalb weniger Sekunden mit dem Controller.
- [ ] Das Log zeigt dabei `The PC seems to have been in standby` und die Zustandswechsel.
- [ ] Ein Panic in Tray, Benachrichtigung oder Supervisor hinterlässt einen Eintrag im Log bzw. eine Absturzdatei.
