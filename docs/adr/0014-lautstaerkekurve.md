# ADR-0014: Lautstärkekurve zwischen Slider und Windows

- **Status:** Accepted
- **Datum:** 2026-12-28
- **Betrifft:** `pkg/deej/volume_curve.go`, `session_map.go`, `config.go`

## Kontext

deej gibt die Sliderstellung (0 bis 1) unverändert an Windows weiter (`SetMasterVolume` für Apps,
`SetMasterVolumeLevelScalar` für Geräte und Master). Bei Apps ist der Wert eine **Amplitude**: 0,5 sind etwa
−6 dB, 0,1 etwa −20 dB. Das Ohr hört Lautstärke logarithmisch, deshalb ändert sich im oberen Teil des Sliders
hörbar wenig, und fast alles passiert im unteren Drittel.

Der Nutzer steuert die virtuellen Geräte von SteelSeries Sonar (Gaming, Chat, Media, Aux, Microphone) und
beobachtet genau das. Windows legt bei echten Audiogeräten selbst eine Kurve über den Wert, bei virtuellen
Treibern nur, wenn der Treiber es tut. Wie Sonar den Wert tatsächlich umsetzt, ist **nicht gemessen**; auf
eine Messung (Sinus aufnehmen) wurde verzichtet, die Wirkung soll durch Ausprobieren beurteilt werden.

## Entscheidung

Eine Kurve zwischen dem Slider und dem Aufruf an Windows (`handleSliderMoveEvent`):

- `volume_curve: linear` (Standard): wie bisher.
- `volume_curve: log`: Die Sliderstellung ist ein Pegel in dB wie beim Mischpult-Fader. Oben 0 dB, unten stumm.
  `gain = (10^((x−1)·R/20) − 10^(−R/20)) / (1 − 10^(−R/20))` mit dem Bereich `R` aus
  `volume_curve_range_db` (Standard 20, erlaubt 10 bis 80). Bei 20 dB liegt die Mitte bei etwa −12 dB.
- `slider_curves: {<nr>: linear|log}` überschreibt die Kurve für einzelne Slider, weil nicht jedes Ziel
  gleich reagiert (Master oder manche Apps passen eventuell schon).
- Ungültige Werte werden gemeldet und durch den Standard ersetzt, ein Tippfehler stoppt deej nicht.

Die Kurve wirkt **nur auf das, was Windows bekommt**. Die Balken auf der Einstellungsseite, die
Kalibrierung und die Rauschunterdrückung arbeiten weiter mit der Sliderstellung.

## Konsequenzen

- Positiv: Der ganze Weg des Sliders ist hörbar; die Steilheit lässt sich einstellen.
- Negativ: Die Einstellungsseite kennt die Kurve noch nicht, sie wird nur in `config.yaml` gesetzt
  (die Seite kann Schlüssel, die sie nicht kennt, unverändert lassen).
- Die Anzeige des Windows-Lautstärkereglers stimmt bei `log` nicht mit der Sliderstellung überein.
- `GetVolume()` liefert auf zwei Stellen gerundete Werte, der Vergleich mit dem berechneten Wert schlägt bei
  `log` fast immer fehl. Folge ist nur, dass bei jeder Bewegung gesetzt wird.

## Offene Fragen

- ~~Welcher Bereich passt zu Sonar?~~ Beantwortet durch Hören: 40 dB war in der Mitte zu leise (−21 dB), 20 dB passt (Mitte etwa −12 dB, grob „halb so laut“).
- Soll die Einstellungsseite eine Kurve pro Slider anbieten?
- Soll eine Messung nachgeholt werden (Sinus über Sonar, Pegel am Kopfhörer-Loopback)?

## Akzeptanzkriterien

- [ ] Mit `volume_curve: log` ändert sich die Lautstärke eines Sonar-Reglers über den ganzen Sliderweg hörbar.
- [ ] `linear` verhält sich wie bisher.
- [ ] Ungültige Werte in der Config werden gemeldet, deej läuft weiter.
