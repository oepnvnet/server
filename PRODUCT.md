# Product

<!-- impeccable:product-schema 1 -->

## Platform

web

## Users

Zwei gleichwertige Gruppen (bestätigt vom Maintainer, 08.10.2026):

- **Öffentlichkeit:** Interessierte, Presse, Fahrgäste. Sie wollen ohne Vorwissen verstehen, warum es im öffentlichen Verkehr hakt und wie sie trotzdem gut ankommen.
- **Analysten, allen voran der Maintainer:** graben tief, filtern, vergleichen, pivotieren und bauen eigene Abfragen.

Der Einstieg erzählt für alle; dahinter liegt das volle Werkzeug, ohne Seitenwechsel in eine andere Welt.

## Product Purpose

oepnv.net zeichnet den öffentlichen Verkehr in Deutschland lückenlos auf (Sollfahrplan, Echtzeit, Ausfälle, Gleiswechsel, Meldungen, Aufzugsstörungen). Ziel (Maintainer, 08.10.2026): **verstehen, warum es hakt, und Muster erkennen, mit denen man trotzdem das Beste herausholt.** Es geht ausdrücklich nicht darum, die Bahn oder Verkehrsunternehmen an den Pranger zu stellen.

Die vier Leitfragen:
1. Warum hakt es? (Ursachen: Folgeverspätung, Engpässe, Bau, Technik, Wetter, Einwirkung von außen)
2. Wo entsteht es? (Abschnitte und Halte, an denen Minuten neu dazukommen)
3. Wann läuft es gut? (Tageszeit, Wochentag, Wetter)
4. Wie reise ich gut? (Umstiegspuffer, verlässliche Züge und Zeiten, wann sich Neuplanen lohnt)

Erfolg: Ein Mensch ohne Vorwissen versteht in wenigen Sätzen, was heute los war und was er daraus für seine Reise machen kann; wer tiefer will, findet jede Zahl bis zur Fahrt und zum Halt.

## Positioning

Eigene, vollständige Aufzeichnung aller Verkehrsmittel bundesweit (DELFI, IRIS, regionale Echtzeit), nicht nur Fernverkehr. Live-Lage und rückblickende Auswertung stehen in einem Arbeitsraum mit der Zeit als gemeinsamer Achse: dieselbe Auswahl (Zeitraum, Bedingungen) gilt in Erkunden und Eigene Frage und steht in der Adresse.

## Operating Context

- Öffentlich unter https://oepnv.net. Die Oberfläche ist ein eigenes Projekt (https://github.com/oepnvnet/frontend); die Auskunft liefert ihre gebauten Dateien aus und beantwortet die Schnittstellen.
- Seiten: Überblick (`/`), Ort (`/ort/<Name>`), Zug (`/zug/<Name>`), Linie (`/linie/<Name>`), Karte (`/karte`), Reise (`/verbindung`), Zahlen (`/zahlen`), Zusammenhänge (`/zusammenhaenge`), Erkunden (`/erkunden`), Eigene Frage (`/abfrage`), Lage (`/lage`), Aufzüge (`/aufzuege`).
- Was gewählt ist, steht hinter dem Fragezeichen der Adresse; Links lassen sich teilen.

## Capabilities and Constraints

- Kennzahlen: Pünktlichkeit (Toleranz einstellbar), mittlere Verspätung, 90-%-Wert, Ausfallquote, Anteil mit Echtzeit, Zahl der Halte.
- Rund 30 Dimensionen: Gattung, Linie, Zug- oder Fahrtnummer, Bahnhof, Bundesland, Landkreis, Gemeinde, Tageszeit, Wochentag, Tagesart, Feiertag, Ferien, Wetterwarnung, Echtzeitquelle und weitere; Suche nach Linien auch über Halt und Ort.
- Karte: Verspätung je Bahnhof und Abschnitt auf OSM-Gleisen, Prognose für die Zukunft, Durchfahrten, Autobahn-Baustellen, NINA-Warnungen; ODbL- und DELFI-Namensnennung ist Pflicht.
- **Stack:** Svelte 5 mit Vite in https://github.com/oepnvnet/frontend, Bausteine aus https://github.com/oepnvnet/style; `npm run build` erzeugt statische Dateien, die die Auskunft ausliefert.
- **Eine Ansicht für alle (Entscheidung des Maintainers, 24.12.2026):** Es gibt keinen getrennten Expertenmodus. Jede Seite beginnt mit einem Satz und wenigen Zahlen. Die Tiefe steht in zwei Seiten: **Erkunden** (Kennzahl, Zeitraum und Bedingungen wählen, nach einer Dimension aufteilen) und **Eigene Frage** (nach mehreren Dimensionen aufteilen, die Zahlen als Tabelle laden, die Datenbankabfrage ansehen). Beide teilen ihre Auswahl. Hell oder dunkel wählt jeder selbst, auf jeder Seite.
- **Mobil voll nutzbar.**
- Bestehende Adressen `/karte`, `/erkunden`, `/editor` sind keine Pflicht (der Maintainer hat sie nicht als Vorgabe gewählt); Weiterleitungen sind erlaubt.
- Fehlermeldungen in der Sprache der Nutzer mit nächstem Schritt; alle Werte und Grenzen kommen aus Einstellungen.

## Brand Commitments

- Name „oepnv.net“ (Einstellung `editor.ansicht_name`); Marke und Gestaltung in https://github.com/oepnvnet/style.
- Sprache Deutsch, sachlich, Du-Form gegenüber dem Maintainer; Texte ohne Negativabgrenzungen („X, nicht Y“).
- Haltung nach außen (Suchmaschinen, Teilen, Vorschaubilder; Vorgabe des Maintainers vom 12.10.2026): „Lass die Daten sprechen“ (`editor.seo_motto`). Bus und Bahn fahren meist zuverlässig, schlecht läuft es punktuell und oft nur gefühlt; die Texte zeigen, was die Aufzeichnung zeigt, ohne Verspätungen in den Vordergrund zu rücken. Zahlen positiv lesen: „9 von 10 waren pünktlich“.

## Evidence on Hand

- Echte Daten ab 06.10.2026: rund 16 Mio. Halte je Tag, 335 Mio. Datensätze, 2,9 Mio. Fahrten im Fahrplan.
- Keine Testimonials, Pressestimmen oder Nutzerzahlen; nichts davon erfinden.

## Product Principles

1. Verstehen vor Bewerten: Ursachen und Muster zeigen, keine Ranglisten zum Anprangern.
2. Wenige Zahlen auf einmal; jede Aussage in einem Satz, den man ohne Vorwissen versteht.
3. Aus Mustern werden Hinweise für die eigene Reise.
4. Eine Auswahl, alle Sichten; Tiefe in Erkunden und Eigene Frage, jede Zahl nachvollziehbar bis zur Fahrt und zum Halt.
5. Ehrlich über Datenlage: Echtzeitanteil, Prognose und Lücken sichtbar machen.

## Accessibility & Inclusion

Mobil voll bedienbar; Farbe trägt nie allein Bedeutung (Verspätungsstufen auch als Zahl/Text).
