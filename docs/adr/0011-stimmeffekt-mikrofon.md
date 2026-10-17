# ADR-0011: Stimmeffekt (Tonhöhe) für das Mikrofon

- **Status:** Proposed (zurückgestellt, nicht in Arbeit)
- **Datum:** 2026-10-17
- **Betrifft:** neues Modul, noch nicht festgelegt; später `pkg/deej/tray.go`, GUI (ADR-0004), Slider-Ziele in `config.yaml`

## Kontext

Wunsch: Die eigene Stimme im Gespräch (Discord, Teams, OBS usw.) per Slider höher
oder tiefer machen. Es geht ausdrücklich um das **Mikrofon**, nicht um die
Wiedergabe.

deej steuert heute nur die **Lautstärke** über die Windows-Audio-Sitzungen
(`session_windows.go`). An den Klang eines Signals kommt man über diese
Schnittstelle nicht heran. Ein Stimmeffekt muss das Audio selbst verarbeiten:

```
Mikrofon ─► Aufnahme ─► Tonhöhenverschiebung ─► virtuelles Audiogerät ─► Gesprächs-Programm
```

Das Gesprächs-Programm wählt das virtuelle Gerät (z. B. VB-Cable) als Mikrofon.
Der Slider stellt die Verschiebung in Halbtönen ein. Die bei der Kalibrierung
(ADR-0007) ermittelte Mittelstellung bei 50 % würde „unverändert“ bedeuten.

Diese ADR hält Recherche und Richtung fest. Eine Entscheidung ist **noch nicht
getroffen**, begonnen wurde nichts.

## Entscheidungstreiber

- Nur Tonhöhe oder echte Stimmveränderung (andere Person, anderes Geschlecht)?
- Verzögerung: für Gespräche etwa bis 50 ms (Schätzung, nicht gemessen).
- Klangqualität bei kleinen und großen Verschiebungen.
- Aufwand und Wartbarkeit; keine neue C-Toolchain, wenn sich das vermeiden lässt
  (das Projekt baut bisher ohne cgo).
- Lizenz: deej steht unter MIT; GPL-Bausteine wirken auf das Gesamtprodukt.
- Erweiterbarkeit, ausdrücklicher Wunsch: Quelloffene Lösung, die sich anpassen
  lässt.

## Betrachtete Optionen

### Option A: Fertiges quelloffenes Programm nutzen
Recherche-Ergebnisse (Webrecherche vom 2026-10-17; Repos **nicht** geöffnet, Zustand
und Windows-Tauglichkeit sind ungeprüft):

| Projekt | Art | Hinweise |
|---------|-----|----------|
| [poigoe](https://poigoe.readthedocs.io) | Python, Tonhöhe in Echtzeit mit Praat, Kommandozeile | Windows-Support unklar |
| [ppsrt](https://github.com/pprablanc/ppsrt) | Python, Tonhöhe in Echtzeit mit `pyaudio`, Steuerung per Tastatur | Windows-Support unklar |
| [AVoc](https://pypi.org/project/avoc/) | KI-Stimmwandler mit Tonhöhe und Hotkeys | Schwerpunkt Linux |
| w-okada voice-changer | KI-Stimmwandler (RVC u. a.), Browser-Oberfläche | Windows/Mac/Linux, für Echtzeit laut Drittquelle NVIDIA-GPU, Lizenz **nicht** geprüft, für Teile (Beatrice-Stimme) kein kommerzieller Einsatz |
| [Equalizer APO](https://equalizerapo.sourceforge.io/) | Equalizer (GPLv2), VST- und Voicemeeter-Unterstützung | **Kein** Tonhöhenverschieber; Anwendungen mit exklusivem WASAPI/ASIO werden umgangen |

Vorteil: wenig eigener Aufwand. Nachteil: eigenes Programm mit eigener Bedienung,
deej könnte es höchstens von außen steuern; ob die Programme dafür eine
Schnittstelle haben, ist nicht geprüft.

### Option B: Eigenes Modul in Go mit Tonhöhen-Bibliothek
Aufnahme und Ausgabe über WASAPI (`go-wca` ist bereits Abhängigkeit), Verschiebung
mit einer Bibliothek. Kandidaten (Angaben aus Vorwissen, **vor einer
Entscheidung prüfen**):
- **SoundTouch**: C++, LGPL, Tonhöhe und Tempo.
- **Rubber Band**: C++, GPL (kommerzielle Lizenz erhältlich), gute Qualität.
- Beide brauchen cgo oder einen separaten Hilfsprozess. Eine reine Go-Umsetzung
  (z. B. Phasenvocoder/WSOLA) wäre möglich, aber Eigenentwicklung mit
  Qualitätsrisiko.

Vorteil: Slider steuert direkt, ein Programm, volle Kontrolle. Nachteil: größter Aufwand.

### Option C: KI-Stimmwandler als eigenes Programm, deej steuert nur Parameter
Für echte Stimmveränderung. Hoher Ressourcenbedarf (GPU), eigene Modelle mit
eigenen Lizenzen. Nur sinnvoll, wenn mehr als eine Tonhöhenverschiebung gewünscht ist.

### Option D: Wiedergabe pro Programm verändern
Nicht Teil dieser ADR. Es würde bedeuten, jedes Programm auf ein virtuelles Gerät
umzuleiten und das Signal selbst weiterzuleiten. Sehr aufwendig.

## Vorläufige Richtung (keine Entscheidung)

1. **Zuerst ein Prototyp** außerhalb von deej: Mikrofon aufnehmen, Tonhöhe
   verschieben, auf VB-Cable ausgeben (Python oder Go). Gemessen wird
   Verzögerung (Ziel unter ca. 50 ms), CPU-Last und Klang bei ±2, ±4 und ±6
   Halbtönen.
2. Danach entscheiden, ob **B** (eigenes Modul) genügt oder ob **A/C** besser passt.
3. Erst dann die Anbindung an deej: neues Slider-Ziel (z. B. `fx:pitch`),
   Tray-Schalter, Eintrag in der GUI, Lizenzprüfung der gewählten Bibliothek.

## Konsequenzen (falls umgesetzt)

- Ein virtuelles Audiogerät ist Voraussetzung. Das ist ein Treiber, den der
  Nutzer selbst installiert (z. B. VB-Cable); deej liefert ihn nicht mit.
- Neue Fehlerquellen: Gerät fehlt, Abtastraten passen nicht, Mikrofon wird von
  einem anderen Programm exklusiv belegt.
- Der Effekt läuft nur, solange deej läuft; das Gesprächs-Programm hört sonst
  Stille. Das gehört in die Fehlerbehandlung (Statusanzeige in Tray und GUI).
- Zusätzliche Last durch Echtzeit-Audioverarbeitung.

## Offene Fragen

- Reicht eine Tonhöhenverschiebung, oder soll die Stimme auch anders klingen
  (Formanten)? Das entscheidet über Option B oder C.
- Ist ein virtuelles Gerät wie VB-Cable bereits installiert und akzeptabel?
- Ist cgo/GPL akzeptabel, oder soll das Projekt MIT-kompatibel und ohne C
  bleiben?
- Soll der Effekt dauerhaft laufen oder nur bei Bedarf (Tray-Schalter)?
- Welche Verzögerung ist im Alltag tolerierbar? (am Prototyp messen)

## Akzeptanzkriterien (für eine spätere Umsetzung)

- [ ] Prototyp liefert Messwerte zu Verzögerung, CPU und Klang.
- [ ] Entscheidung zwischen Option A, B oder C ist dokumentiert (neue ADR oder
      Überarbeitung dieser).
- [ ] Lizenz der gewählten Bibliothek ist geprüft und mit MIT vereinbar bzw.
      bewusst akzeptiert.
- [ ] Slider-Mittelstellung entspricht „unverändert“.
- [ ] Fällt das virtuelle Gerät aus, bleibt deej stabil und meldet das.
