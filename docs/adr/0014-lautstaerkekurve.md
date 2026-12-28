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
- Die Anzeige des Windows-Lautstärkereglers stimmt bei `log` nicht mit der Sliderstellung überein.
- `GetVolume()` liefert auf zwei Stellen gerundete Werte, der Vergleich mit dem berechneten Wert schlägt bei
  `log` fast immer fehl. Folge ist nur, dass bei jeder Bewegung gesetzt wird.

## Offene Fragen

- ~~Welcher Bereich passt zu Sonar?~~ Beantwortet durch Hören: 40 dB war in der Mitte zu leise (−21 dB), 20 dB passt (Mitte etwa −12 dB, grob „halb so laut“).
- ~~Soll die Einstellungsseite eine Kurve pro Slider anbieten?~~ Ja, siehe Ergänzung.
- Soll eine Messung nachgeholt werden (Sinus über Sonar, Pegel am Kopfhörer-Loopback)?

## Akzeptanzkriterien

- [ ] Mit `volume_curve: log` ändert sich die Lautstärke eines Sonar-Reglers über den ganzen Sliderweg hörbar.
- [ ] `linear` verhält sich wie bisher.
- [ ] Ungültige Werte in der Config werden gemeldet, deej läuft weiter.

## Ergänzung: Kurve auf der Einstellungsseite

Die Einstellungsseite (`pkg/deej/gui`) kennt die Kurve jetzt und schreibt `volume_curve`, `volume_curve_range_db` und
`slider_curves` mit denselben Garantien wie die übrigen Schlüssel (Kommentare, Zeilenenden und unberührte Zeilen
bleiben, ein unveränderter Speichervorgang schreibt nichts).

- **Wo:** Karte „Behaviour“: Auswahl *Volume curve* (Linear / Logarithmic) und, nur bei Logarithmic, der Bereich in dB
  (10 bis 80, Schritt 1 in der Eingabe; Kommastellen wie 32,5 aus der Datei bleiben erhalten). Karte „Sliders“: pro
  Slider eine Auswahl *Curve* mit „Use default (…)“, „Linear“, „Logarithmic“. „Use default“ löscht den Eintrag in
  `slider_curves`, der letzte Eintrag entfernt den ganzen Schlüssel.
- **Live-Hinweis:** Die Seite rechnet im Browser mit derselben Formel wie der Client (`gain = (10^((x−1)·R/20) −
  10^(−R/20)) / (1 − 10^(−R/20))`, bei `linear` `gain = x`) und zeigt dB bei 25 %, 50 % und 75 % der Sliderstellung. Die
  Angabe „etwa N % so laut“ ist die Faustregel „10 dB weniger klingt halb so laut“, also `2^(dB/10)`. Die Formel steht
  als Kommentar in `app.js` und muss mit `pkg/deej/volume_curve.go` übereinstimmen; ein JS-Test gibt es nicht (kein
  JS-Testaufbau im Repository).
- **Standardwerte werden nicht geschrieben:** Fehlt ein Schlüssel in der Datei und die Seite zeigt den Standard (`linear`,
  20, keine Einträge), bleibt die Datei, wie sie ist, auch bei einer neuen Datei. Geschrieben wird nur, wenn der Wert vom
  abweicht, was die Datei effektiv sagt. Steht ein Schlüssel in der Datei, wird er auch auf den Standard zurückgesetzt
  geschrieben (sonst bliebe der alte Wert).
- **Lesen wie der Client:** Namen ohne Rücksicht auf Groß-/Kleinschreibung, geschrieben wird klein. Ungültige Werte in
  der Datei (unbekannter Name, Bereich außerhalb 10 bis 80, Slidernummer keine Zahl) zeigt die Seite als Standard bzw.
  ignoriert sie wie `loadVolumeCurves`; sie bleiben unverändert, bis der Nutzer den Wert ändert. Die Seite selbst lehnt
  ungültige Eingaben beim Speichern ab (Fehlercodes `volume_curve_invalid`, `volume_curve_range_invalid`,
  `slider_curve_invalid`), statt sie zu ersetzen.
- **Wo der ADR schwieg:** (1) `slider_curves` für Slider ohne Zuordnung bleiben erhalten und werden nicht angezeigt, die
  Seite zeigt Karten nur für zugeordnete bzw. erkannte Slider. (2) Slidernummern gelten wie bei `slider_mapping` bis 255.
  (3) Ein Request ohne die neuen Felder (älterer Client) bedeutet Standardwerte. (4) Die Anzeige zeigt die Kurve des
  Standards, nicht die der einzelnen Slider.
