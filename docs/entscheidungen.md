# Entscheidungen

Fortlaufendes Protokoll der Entscheidungen des Maintainers, neueste oben. Jede
Entscheidung nennt Datum, Frage, Wahl und Begründung.

## 24.12.2026 · Öffentliche API

Anlass: Auftrag des Maintainers, die Daten für Entwickler, Redaktionen, Verkehrsunternehmen und KI-Programme zu öffnen, ohne
Konto und ohne Schlüssel.

| # | Punkt | Festlegung | Grund |
|---|---|---|---|
| E80 | Sprache | deutsche Namen ohne Umlaute, mit Einheit am Ende (`verspaetung_min`) | die Adressen der Seite und alle Schnittstellen davor sind deutsch; eine Sprache statt zwei |
| E81 | Eine Beschreibung | Endpunkte und Antworten stehen einmal in Go (`internal/api/vertrag`); OpenAPI, Prüfung der Angaben und weitere Zugänge entstehen daraus | nichts davon kann veralten |
| E82 | Schutz der Seite | eigene, wenige Plätze, die nach jeder Antwort ruhen; Reisen der API weichen denen der Seite; Tage, die nur die API braucht, verlassen den Speicher zuerst | Grenzen je Adresse allein halten viele Adressen nicht auf, und Reisen hatten die Seite schon lahmgelegt |
| E83 | Adressen von Besuchern | nur als Kurzzeichen im Arbeitsspeicher, aus der ersten Adresse in `X-Forwarded-For` | keine Adresse speichern; der Eingang ersetzt die Kopfzeile, ein Programm kann sie nicht fälschen |
| E84 | Lizenz der Antworten | CC BY-SA 4.0 | die Echtzeit von DELFI, VBN und gtfs.de steht unter CC BY-SA und verlangt für Bearbeitungen dieselbe Lizenz |

## 24.12.2026 · Zusammenhänge auswerten

Anlass: die Seite „Zusammenhänge“. Regeln aus der Recherche vom 17.12.2026 (Einheit ist der Tag, Gleiches mit Gleichem,
Mindestzahlen, Bestätigung an einem zweiten Zeitraum).

| # | Punkt | Festlegung | Grund |
|---|---|---|---|
| E75 | Ort der Rechnung | im Verarbeiter, einmal am Tag, über kleine Tageswerte; die Auskunft liest ein fertiges JSON | die öffentliche Seite rechnet nichts, und ein Neuaufbau füllt die Tabellen von selbst |
| E76 | Vergleich | Schichten aus Ort, Tageszeit, Art des Tages und vier Wochen; Anteil verspäteter Halte statt mittlerer Minuten | wenige sehr späte Züge bestimmen den Mittelwert |
| E77 | Unsicherheit | Ziehen ganzer Tage, bei Ferien ganzer Wochen | Halte eines Tages teilen Wetter und Störungen |
| E78 | Regeln fest im Code | Mindestzahlen, Falscherkennungsrate und Echtzeit-Grenze sind keine Einstellungen; die Mindestzahlen kommen aus der Recherche, keine ist am Ergebnis nachgestellt | wer sie nach dem Ergebnis verschieben kann, findet immer etwas |
| E79 | Streiks nicht | keine Frage dazu | Ausfälle ohne Meldung sehen aus wie fehlende Echtzeit |
| E85 | Heimspiele je Haltestelle | jede Haltestelle gegen sich selbst, gleicher Wochentag, gleiche Stunde, ohne Heimspiel in 8 km (25.12.2026); vorher der Kilometerring an irgendeinem Werktag | die Seite verspricht dieselben Haltestellen und Wochentage; montags und freitags fahren andere Linien |
| E86 | Tage rechnen neu | Fingerabdruck der Umweltdaten je Tag, gerechnet wird erst mit vollständigen Daten | Nachträge, Berichtigungen und verlegte Spiele kommen später |

## 17.12.2026 · Strecke je Gattung

Anlass: Linus zur Grafik „Wer oft fährt, fährt pünktlicher“: „Can we also plot this against distance driven“.

| # | Punkt | Festlegung | Grund |
|---|---|---|---|
| E72 | Ort der Rechnung | Länge je Fahrt in der Auskunft, einmal je Fahrplanversion; die Zahlen holen die Fahrten des Tages aus `ankunft` und ergänzen die Länge über den Hash der trip_id | keine neue Spalte in `ankunft` und kein Umbau des Faktenschreibers (Schema aller Schreiber, Vergleich der Stapel); 3,1 s und 55 MiB je Fahrplan |
| E73 | Quelle der Länge | Meter der Streckendateien von Gleisen und Straßen (OSM), sonst Luftlinie; je Gattung steht der gemessene Anteil in der Antwort | `shape_dist_traveled` wird nicht aufgezeichnet, DELFI-Verläufe der Züge folgen nur den Halten; die Luftlinie unterschätzt um 4 bis 11 % (Median) |
| E74 | Ausfälle | geplante km zählen jede Fahrt, gefahrene km keine ganz ausgefallene, teilweise ausgefallene nach dem Anteil bedienter Halte | genau je Abschnitt bräuchte jede Zeile von `ankunft` statt je Fahrt eine; teilweise Ausfälle sind selten |

## 17.12.2026 · Umweltdaten aufzeichnen

Anlass: Verspätungen sollen später mit Wetter, Wasser, Kalender, Ereignissen und Gesundheit verglichen werden. Auswahl
und Bedingungen der Quellen aus der Recherche vom 17.12.2026; Vorgaben des Betreibers: offene Quellen zuerst, Quellen
mit Schlüssel erlaubt (registriert der Betreiber), Tabellen von Hand mit Quelle je Zeile, RKI-Daten aufzeichnen, aber
nicht zeigen, Berliner Versammlungen nicht.

| # | Punkt | Festlegung | Grund |
|---|---|---|---|
| E60 | Formen statt Tabellen je Quelle | Punktreihe, Flächenreihe, Tageskalender, Ereignis, Profil, dazu Orte, Zuordnung je Gemeinde und Herkunft; Ort über AGS-Präfix oder Koordinaten, Zeit als Beginn in UTC und Dauer, Tage als Kalendertag | jede neue Quelle passt ohne neue Tabelle und ohne neue Abfrage an die Fakten; eine Abfrage je Form genügt |
| E61 | Alles aus | jede Umweltquelle und der Umweltlauf sind per Vorgabe aus; nichts schreibt in `ankunft*` | der Vergleichstag 18.12.2026 und der laufende Stapel bleiben unberührt, der Betreiber schaltet je Quelle ein |
| E62 | Nachtrag in eigenem Ordner | `nachtrag` schreibt nach `<quelle>.nachtrag`, der Verarbeiter liest ihn als eigene Quelle mit dem Parser der Quelle | der Rohspeicher hat keine Sperre zwischen zwei Schreibern; so gibt es keinen Streit mit dem Sammler und keine Reihenfolge (vor oder nach dem Einschalten) |
| E63 | Zeitplan | `uhrzeiten`, `wochentage`, `monate` je Quelle; nach einem Neustart erst zur nächsten Uhrzeit | „now“ des DWD hält nur den laufenden UTC-Tag, Abrufe müssen kurz vor Mitternacht liegen; ein Intervall von einer Woche hätte nach jedem Ausrollen 2.321 Dateien neu geholt |
| E64 | Pegelonline | täglich zwei Tage je Zeitreihe, beim ersten Mal 31 Tage; nur Werte auf dem 15-Minuten-Raster schreiben; die 31 Tage am 17.12.2026 gesichert | die API hält 31 Tage; 226 von 739 Wasserständen kommen minütlich, das 15-Minuten-Raster genügt für Tage und Stunden und spart vier Fünftel der Zeilen |
| E65 | RADOLAN | Binärformat aus `CDC/grids_germany/hourly/radolan/recent/bin` (je Stunde rund 35 KB) statt HDF5; jede Zelle über 0 mm, je Stunde zwei Summenzeilen (bis 24.12.2026 nur Zellen mit Halt: Ein Neuaufbau kannte beim Lesen erst einen Teil der Fahrpläne und hätte den Regen an allen übrigen Halten für immer verworfen) | das Binärformat liest Go ohne Bibliothek; das Archiv „recent“ ist rund 25 Minuten nach der Stunde da und reicht bis Januar 2025, Live und Nachtrag sind dieselbe Quelle |
| E66 | Zuordnung je Gemeinde | nächster Messort je Gemeinde (Mitte ihrer Halte), RADOLAN je Halt über die Rasterzelle in SQL | 10.500 Gemeinden statt 460.000 Halten; Wetterstationen liegen 15 bis 40 km auseinander, feiner als die Gemeinde wird es nicht; Regen auf 1 km braucht den Halt und kostet als Ausdruck keine Zeile |
| E67 | Kalender und Tageslicht gerechnet | Merkmale bundesweit und je Land, Feiertage und Ferien aus der OpenHolidays API wie die Fakten, Tageslicht je Kreis (Sonnenaufgangsgleichung, auf zwei Minuten am NOAA-Rechner geprüft) | keine Abrufe außer zwei je Jahr; die Sonne verschiebt sich innerhalb eines Kreises um höchstens wenige Minuten, je Gemeinde wären es 15-mal so viele Zeilen |
| E68 | Gesundheit nicht öffentlich | `umwelt_quelle.oeffentlich = 0` für `rki` | Entscheidung des Betreibers vom 17.12.2026: erst zeigen, wenn er das Ergebnis über eine Saison gesehen hat |

## 25.12.2026 · Meldungen per Mail

Anlass: Der Wächter des bisherigen Stapels ist seit dem 24.12.2026 angehalten, stille Quellen und ausgefallene Dienste des zweiten
fielen niemandem auf.

| # | Punkt | Festlegung | Grund |
|---|---|---|---|
| E87 | Wer entscheidet, was gestört ist | die Regeln in Prometheus; ein kleiner Dienst (`waechter`) verschickt nur | Prometheus misst schon alles Nötige, und die Regeln lassen sich mit gestellten Messwerten testen |
| E88 | Kein Alertmanager, keine Warnungen aus Grafana | eigener Dienst mit dem vorhandenen Mailversand (`benachrichtigung.*`) | beide kennen die Sperre des Ausrollens nicht, wiederholen von sich aus, und der Zugang zum Mailserver läge an einer zweiten Stelle |
| E89 | Wie lange eine Quelle still sein darf | aus ihrem Abstand oder Zeitplan in den Einstellungen | eine neue Quelle ist ohne weitere Angabe überwacht; die Abstände stimmten im Dezember 2026 mit den gemessenen Pausen überein |

## 17.12.2026 · Statusseite und Härtung der VM

Anlass: öffentliche Statusseite unter status.oepnv.net (Entscheidung von Linus: öffentlich, ohne Mail und Push) und
Härtung der VM vor dem Wechsel auf den zweiten Stapel.

| # | Punkt | Festlegung | Grund |
|---|---|---|---|
| E50 | Quelle der Statusseite | nur Prometheus, gelesen von einem eigenen Go-Dienst im Takt (30 s, Verlauf 5 min); Besucher lösen keine Abfrage aus | die Seite muss stehen, wenn oepnv.net ausfällt; Prometheus darf von außen nicht belastbar sein. Kosten: 0,0008 Kerne, 6 MiB, 45 ms Abfragezeit je 30 s |
| E51 | Ob die Seite antwortet | Blackbox-Exporter ruft https://oepnv.net/ alle 30 s über den ganzen Weg der Besucher ab; Kennung mit „monitor“, zählt nicht als Besucher | `up` der Auskunft sagt nur, dass ihr interner Port antwortet, nicht ob ein Besucher die Seite bekommt |
| E52 | Wann eine Quelle gestört ist | aus ihrem üblichen Abstand (sechsmal der Median des Alters über 7 Tage, mindestens 10 min, seltene Quellen 26 h) statt einer Liste je Quelle | die Abstände stehen in der Konfiguration des jeweiligen Stapels; aus den Messwerten gilt die Grenze für beide Stapel, ohne eine Datei des Stapels einzubinden |
| E53 | Störungen | aus den Proben abgeleitet (erste gestörte bis erste gute), keine Texte von Hand | Linus: keine handgeschriebenen Störungstexte nötig |
| E54 | Seite | Svelte mit `@oepnvnet/style` im Server-Repo neben dem Dienst, ein Abbild für beides | Seite und JSON ändern sich zusammen; kein Release des Frontends nötig, und die Seite hängt nicht an dessen Auslieferung |
| E55 | Ports 8083 und 8090 | Firewall in `DOCKER-USER` (umgelenkte Verbindungen nur aus `wt0`) statt anderer Bindungen in Compose | eine andere Bindung hieße, die Container des Eingangs und der laufenden Auskunft neu zu erstellen; der Notweg über 8083 aus `wt0` bleibt so erhalten. Die Compose-Dateien des Eingangs binden 8090 künftig an 127.0.0.1 |
| E56 | Eingang von außen | auf eth0 neue TCP-Verbindungen nur für SSH, UDP offen | nichts anderes muss von dort erreichbar sein; NetBird braucht UDP |
| E57 | Wechsel mit Rückweg | jede Regel kommt mit einem Zeitgeber, der sie nach 60 s herausnimmt, wenn die Prüfung von außen nicht gelingt | Regeln am Weg der Besucher dürfen ihn nie länger als eine Minute stören, auch wenn die SSH-Verbindung abreißt |
| E58 | Container des Eingangs | nicht neu erstellt; Digest, no-new-privileges und Protokollgrenze stehen in Compose und gelten beim Wechsel auf nginx | ein neuer Container trennt laufende Verbindungen des NetBird-Proxys |
| E59 | root per SSH, Neustart, Docker-Updates | offen (#58, #59, #60) | brauchen Linus oder ein Fenster |
## 17.12.2026 · Echtzeit eines anderen Laufs

Anlass: Ulm zeigte rund 40 % Pünktlichkeit. Ursache im Feed: DELFI meldet für SWU Ulm nach dem Ende einer Fahrt die
Zeiten des nächsten Laufs unter derselben trip_id; die Verspätung entsprach dem Takt (Linie 4: werktags 20, sonntags
29 Minuten, seit mindestens 25.11.2026).

| # | Punkt | Festlegung | Grund |
|---|---|---|---|
| E69 | Erkennen statt Quelle sperren | ein Abruf, der einen Halt vor dem zuletzt passierten mehr als 5 Minuten später meldet, und alle späteren Abrufe der Fahrt zählen nicht | die Angaben bis dahin stimmen; eine gesperrte Quelle hätte Ulm ganz ohne Echtzeit gelassen. Dasselbe Muster zeigen die Ringbahn in Berlin und spät nachgeschickte Abrufe anderer Feeds |
| E70 | Grenzen | passiert erst 5 Minuten nach der gemeldeten Zeit, Widerspruch ab 5 Minuten | mit 2 Minuten Nachlauf strich die Regel bei der S-Bahn Berlin verfeinerte Prognosen (Zug lief später als eine Prognose, die vier Minuten zurücklag); ein anderer Lauf liegt einen Takt (10 bis 30 Minuten) daneben |
| E71 | Ort | in `Zeitleiste.Lage`, nicht im Verarbeiter | wirkt gleich für Fakten, Tafel, Karte und Reise und für alte Tage aus den Tagesdateien, ohne die Rohdaten oder ClickHouse umzuschreiben |

## 17.12.2026 · Reise: Abschnitte und unbekannter Ausgang

Anlass: Fahrten ohne Echtzeit zählten in `/reise/zeiten` als pünktlich, weil der Reisende dort das Soll erlebt. Auf
der Aufnahme (13.11. bis 15.12.2026, 7 bis 9 Uhr) traf das Kassel Hbf → Göttingen bei 129 von 144 Fahrten.

| # | Punkt | Festlegung | Grund |
|---|---|---|---|
| E48 | Ohne Echtzeit | eine Reise, in der ein gefahrenes Verkehrsmittel keine Echtzeit hatte, hat keinen Ausgang (`ist_min` null) und trägt `ohne_echtzeit`; sie zählt weder als pünktlich noch als nicht angekommen | ein Soll ist keine Beobachtung; eine Teilschätzung („mindestens so spät“) wäre für die Seite nicht von einer Messung zu unterscheiden |
| E49 | Abschnitte | Fahrten des Plans mit Soll und Endstand der Echtzeit, auch nach einem Riss; Halte mit dem Namen der Station; `riss` ist der geplante Ausstieg der zuletzt gefahrenen Fahrt | die Seite zählt je Abschnitt und Umstieg über die Tage, dafür muss jede Fahrt dieselbe Kette zeigen, egal wo sie riss |

## 17.12.2026 · Nächtlicher Lauf des Sammlers nach Gewinn

Anlass: Baseline vom 17.12.2026. Der nächtliche Lauf hielt jede Nacht ab 02:30 UTC 1,5 bis 2,5 Stunden einen Kern voll;
iris allein 71 min mit zstd-Stufe 19 für 6 % weniger Platz, gbfs_de 9 min für 5 %.

| # | Punkt | Festlegung | Grund |
|---|---|---|---|
| E45 | Entscheidung je Segment | Probe von 2 MiB aus bis zu 64 Stellen mit der Zielstufe packen; unter `rohspeicher.nachverdichten_mindestens_prozent` (10) bleibt das Segment wie aufgezeichnet | Segmente vom 16.12.2026 auf einer Kopie: die Probe trifft die Ersparnis des ganzen Segments auf 0,8 Punkte (iris 6,7 gegen 6,4 %, gbfs_de 4,7 gegen 4,8 %, autobahn und fasta genau) und kostet für iris 13 s CPU; iris (71 min), gbfs_de (9 min) und callabike fallen weg, Nachverdichten rund 5 statt 86 min, 53 MB am Tag mehr auf der Platte. Stufe 9 spart viel weniger (autobahn 3,4 statt 11 %, fasta 6,7 statt 17 %), ein Mittelweg über die Stufe lohnt nicht |
| E46 | Belassene Segmente | bekommen den Kopf `FSRV0001` (gleiches Rahmenformat), kein zweites Mal prüfen | sonst prüfte jede Nacht alle alten Segmente wieder |
| E47 | Grenze | der ganze Lauf endet nach `rohspeicher.nachtlauf_hoechstens` (1h30m), das Segment in Arbeit bleibt unverändert; Metriken je Quelle | ein Lauf darf keinen Kern stundenlang unbemerkt halten; nebenläufig packen hätte mehr Kerne gekostet, die die Seite braucht |

## 17.12.2026 · Verdichtung je Runde statt Neuaufbau

Anlass: Baseline vom 17.12.2026. Der Faktenschreiber baute nach jeder Runde mit neuen Zeilen alle verdichteten Tabellen
eines offenen Tages aus `ankunft FINAL` neu: 6.152 s ClickHouse-Zeit in 7 Tagen (mehr als alle Lesezugriffe), rund 90 %
aller eingefügten Zeilen, auch für 13 neue Zeilen.

| # | Punkt | Festlegung | Grund |
|---|---|---|---|
| E40 | Fortschreiben | je Runde ein `INSERT … SELECT` über die Zeilen mit `geschrieben` = Runde in die bestehenden Tabellen; Leser summieren Teilsummen | 15.12.2026, alle 269 Runden auf einer Kopie: Neuaufbau je Runde 3.422 s ClickHouse-Zeit und 378 Mio. geschriebene Zeilen, je Runde einrechnen 153 s und 34 Mio. (dazu 43 s Merges); Tabellen danach gleich |
| E41 | Kein Materialized View | der Faktenschreiber rechnet selbst ein, nach dem Schreiben und dem Stand | ein View auf `ankunft` zählt jede wiederholte Runde (Abbruch zwischen `ankunft` und Stand) doppelt und sieht `DROP PARTITION` von `fakten-neu` nicht; so bleibt jeder Schritt prüfbar |
| E42 | Richtigkeit | nach jeder Runde Summe von `halte` je Tabelle gegen `count()` des Tages in `ankunft`; bei Abweichung Neuaufbau aus `ankunft FINAL` (vorher `OPTIMIZE … FINAL`, wenn `ankunft` doppelte Zeilen hat); beim Start einmal über alle Tage | 15.12.2026 auf dem Live-Stand: keine doppelten Zeilen, jede Fahrt in genau einer Runde, Station bestimmt Name, Land, Kreis, Lage; die Prüfung kostet je Runde ein paar Millisekunden, über alle 73 Tage 0,5 s |
| E43 | Zusammenfassen | aus der Tabelle selbst (nicht aus `ankunft`), sobald ein Tag `editor.verdichten_zusammenfassen` (2) mal so viele Zeilen hat wie nach dem letzten Mal (frühestens ab 10.000), bei Abschluss und in der ersten Runde nach dem Start | ohne Zusammenfassen hätte `ankunft_bahnhof` am 15.12. 15,2 Mio. statt 1,4 Mio. Zeilen; mit Faktor 2 lesen die Sichten für offene Tage höchstens doppelt so viele Zeilen, abgeschlossene Tage gleichen dem Neuaufbau |
| E44 | Tabellen | Schema, Engine und Sortierung bleiben (MergeTree) | `SummingMergeTree` summiert Felder wie `verteilung` nicht (getestet mit 25.8), `SimpleAggregateFunction(sumForEach, …)` gibt es nicht; ohne Schemawechsel braucht eine bestehende Datenbank keinen Umzug |

## 17.12.2026 · Auskunft schneller, kleiner und mit Zwischenspeichern

Messung des Betriebs am 17.12.2026: Neustart 48 s, davon 23 s Fahrplan; Bahntafel 0,4 s je Bahnhof; Speicher bis
7,45 GiB bei 3,2 GB lebenden Daten.

| # | Punkt | Festlegung | Grund |
|---|---|---|---|
| E33 | Fahrplan nach dem Neustart | vorbereiteter Fahrplan als Datei neben den Tagesdateien, gültig je Version und Einstellungen der Vorbereitung; ClickHouse nur bei neuer Version | aus ClickHouse 17 bis 20 s und 4,6 GiB gelesen, aus der Datei 2,2 s; dasselbe Muster wie die Tagesdateien, keine neue Einstellung |
| E34 | Fahrten an einem Bahnhof und im Zeitfenster | Index nach Haltemuster für den ganzen Fahrplan (Fahrten je Muster nach erster Abfahrt, Muster je Bahnhof) plus Bitliste je Tag, statt einer Liste je Tag und Halt | 294.000 Muster statt 40 Mio. Halte: 50 MiB für alle Tage; eine Liste je Halt und Tag hätte 16,5 Mio. Einträge je Tag gebraucht. Tafel 230 → 3 ms |
| E35 | Verbindungssuche | Fahrten aus dem Musterindex, Korridor je Muster, Korridor für dasselbe Paar nur einmal gebaut; Antworten abgeschlossener Tage im Zwischenspeicher nach Bytes | gemessen 1,37 s → 0,16 s je Reise; 57 % der Zeit ging zuletzt in den Korridor, der für jede Neuplanung neu entstand |
| E36 | Köpfe für Zwischenspeicher | eine Schicht für alle Routen (`internal/frische`): Klasse je Route bei der Anmeldung, ETag und 304, Packen; ETag abgeschlossener Tage aus dem Datenstand statt aus der Antwort | vorher setzten einzelne Routen eigene Köpfe, keine einen ETag, Muster und Erkunden packten nicht (erkunden/linien 359 KB); eine Pflicht bei der Anmeldung verhindert Routen ohne Köpfe; 304 ohne Rechnung kostet fast nichts |
| E37 | Zwischenspeicher im Eingang | nginx 1.29 mit `proxy_cache` auf einem Volume statt Caddy mit cache-handler (Souin) | im Versuch am 17.12.2026 bestand nginx alle Prüfungen; Caddy 2.11 mit cache-handler 0.17 lieferte nach max-age nie den alten Stand (`stale-while-revalidate` mit jedem Speicher fehlgeschlagen) und braucht einen eigenen Build; nginx übernimmt Namen, Anmeldung über authentik und `X-Forwarded-For` unverändert. Cache auf der Platte, weil ein tmpfs beim schnellen Füllen über die Grenze lief und Antworten abbrach. Preis: die Zähler wechseln von `caddy_http_*` zu `nginx_*` |
| E38 | Speicher der Auskunft | jeder Zwischenspeicher nach Bytes oder Tagen begrenzt (gemeinsamer `zwischenspeicher.Speicher`), `GOGC` 100 mit `GOMEMLIMIT` auf dem lebenden Heap mal 1,3 statt 12,5 GiB | gemessen: `GOGC` 50 oder 25 senken den Speicher auch, kosten aber 17 bzw. 23 % mehr Rechenzeit; `GOMEMLIMIT` 3500MiB bei 2,7 GB lebendem Heap hielt den Speicher bei 3,4 GiB ohne messbare Mehrkosten (154 statt 151 s). Die Kartenlagen nach Anzahl belegten bis 2,6 GB |
| E39 | Kartenlage | ohne Rahmen nur eine Summe, Objekte nur im Rahmen, gerechnet nur für Fahrten, deren Haltemuster den Rahmen berührt; höchstens 5000 Objekte je Art | ganz Deutschland als GeoJSON waren 11,9 MB; die Seite „Lage“ braucht nur Summen und summierte bisher eine abgeschnittene Liste; Hamburg 25 ms statt 1,26 s |

## 17.12.2026 · Oberfläche als eigenes Projekt

Entscheidung des Maintainers: Die eingebettete Oberfläche entfällt, die neue lebt in https://github.com/oepnvnet/frontend.

| # | Punkt | Festlegung | Grund |
|---|---|---|---|
| E30 | Auslieferung | gebaute Dateien aus einem Ordner auf der Platte (`auskunft.oberflaeche_ordner`), nicht im Programm eingebettet | die Oberfläche hat einen eigenen Build und eigene Versionen; ein neuer Stand braucht keinen Neustart |
| E31 | Ausrollen | `deploy/oberflaeche.sh` holt `frontend.tar.gz` aus dem neuesten Release von `oepnvnet/frontend`, je Stand ein Ordner, Verweis `aktuell` | Wechsel in einem Schritt; der vorige Stand bleibt für offene Seiten |
| E32 | Teilen-Links | Ziel aus den geprüften Werten: ein Bahnhof oder eine Gemeinde nach `/ort/<Name>`, sonst `/`, ein Tag als `?tag=` | die neue Oberfläche liest keinen Zustand aus dem Anker |

## 08.10.2026 · Plattenplatz: ZIPs inhaltsgleich, gtfs.de-Echtzeit aus, Faktentabelle je Tag

Auftrag des Maintainers: „guckmal ob du die daten irgendwie besser deduplizieren kannst“, dann „2x ja - und ja
abschalten“ und „bau beides“. Gemessen am VRR-Fahrplan vom 07.10.: ZIP 448 MB, Inhalt mit zstd 232 MB,
Zeilenabgleich zum Vortag 94 MB, mit Verweisen nur vorwärts 105 MB.

| # | Punkt | Festlegung | Grund |
|---|---|---|---|
| E26 | Ablage der ZIP-Antworten (Wahl des Maintainers, Abweichung von P2) | inhaltsgleich: jede Datei im ZIP Byte für Byte, SHA-256 und Größe des Original-ZIP im Datensatz; die gepackten Bytes des ZIP sind nicht wiederherstellbar | Verbünde packen täglich neu, deflate ist nicht bitgenau nachzubauen; 1,5–2 GB je Tag |
| E27 | Verfahren | nachts Zeilenabgleich zur nächsten Fassung des Stroms, Verweise nur vorwärts, Rest zstd; vollständige Fassung an jedem 7. Tag (`rohspeicher.inhalt_vollstand_tage`); Prüfung jeder Datei vor dem Ersetzen | Lesen ohne Zwischendateien (Verarbeiter liest `/daten` nur lesend), kurze Ketten |
| E28 | gtfs.de-Echtzeit (Wahl des Maintainers) | abgeschaltet seit 07.10.2026, 22:26 UTC; Daten bis dahin bleiben | Auskunft rechnet mit DELFI-Original; 2,2–2,7 GB je Tag |
| E29 | Faktentabelle `ankunft` | je Tag eine Partition, neu schreiben per `fakten-neu` (`DROP PARTITION`) | `DELETE` blendet Zeilen nur aus; am 07.10. lagen 95 Mio. Zeilen bei 32 Mio. gültigen |

## 07.10.2026 · Strecken auf den Gleisen (OpenStreetMap)

Auftrag des Maintainers: „mach das osm - achte auf die lizenz“. Vorher geprüft: DELFI liefert in `shapes.txt` für
Fern- und Regionalzüge nur Halte (1,8 Punkte je Halt, Sprünge bis 263 km).

| # | Punkt | Festlegung | Grund |
|---|---|---|---|
| E22 | Quelle der Gleise (Wahl des Maintainers) | OpenStreetMap, Auszug Deutschland von Geofabrik | einzige freie Quelle mit allen Gleisen |
| E23 | Aufbau | eigener Dienst `gleise` rechnet die Streckendatei; die Auskunft liest nur die Datei | Gleisnetz braucht Speicher, die Auskunft ist bei 6,6 von 8 GiB |
| E25 | Straßenbahnlinien ohne Gleis (Wahl des Maintainers: „a und b“) | automatisch als Bus führen und den Fehler an DELFI melden (Entwurf, Versand durch den Maintainer) | DELFI führt Buslinien der VLP und VVR zusätzlich mit route_type 0 |
| E24 | Lizenz | ODbL: Namensnennung auf der Karte, Streckendatei öffentlich unter ODbL zum Download, OSM-Daten getrennt von ClickHouse | Share-Alike gilt für die abgeleitete Datenbank, die Karte selbst ist ein Produced Work |

## 07.10.2026 · Zugnummer, Umstellung auf DELFI-Original

Auftrag des Maintainers: „wo bekommen wir die zugnummer her? die ist wichtig“, dann „stell um“.

| # | Punkt | Festlegung | Grund |
|---|---|---|---|
| E19 | Fahrplan der Auskunft (Wahl des Maintainers) | `delfi_original_gtfs` sofort, vor dem Ende der 24-h-Messung | nur DELFI-Original hat Zugnummern (`trip_short_name`); gtfs.de hat keine |
| E20 | Gattung der Fernzüge | IRIS-Gattung je Zugnummer vor Liniennamen aus Ziffern | DELFI-Original nennt DB-Fernverkehrslinien nur mit Nummer |
| E21 | Dimension | „Zug- oder Fahrtnummer“: Linie und Nummer, etwa „ICE 10 644“ | Nummern allein sind über Betreiber hinweg nicht eindeutig |

## 07.10.2026 · Mehr Dimensionen im Satz-Editor, weiter im Pivot

Auftrag des Maintainers: Satz-Editor mit sehr viel mehr Dimensionen; die Frage samt Filter in den Pivot übertragen.

| # | Punkt | Festlegung | Grund |
|---|---|---|---|
| E12 | Umfang (Wahl des Maintainers) | alle vier Gruppen: aus vorhandenen Daten, Landkreis und Stadt, Feiertage und Schulferien, Wetterwarnungen | – |
| E13 | Dimensionen je Frage | bis `editor.max_dimensionen` (Vorgabe 5); ab vier eine Tabelle je Kombination | Kreuztabelle und kleine Vielfache reichen bis drei |
| E14 | Übergabe in den Pivot | Knopf „Im Pivot weiter“ öffnet `/erkunden` im Reiter Pivot mit Kennzahl, Zeitraum, Toleranz, Bedingungen und Dimensionen als aufklappbare Ebenen | Pivot rechnet im Browser weiter, ohne neue Frage an den Server |
| E15 | Kreis und Gemeinde | BKG VG250 Gemeinden und VG1000 Kreisnamen, beim Start geladen; eindeutige Namen („Landkreis Kassel“, „Neustadt (Landkreis Coburg)“) | amtliche Grenzen, frei (dl-de/by-2-0); der Gemeindeschlüssel verbindet Kalender und DWD-Warnzellen |
| E16 | Feiertage und Schulferien | OpenHolidays API je Jahr; Tagesart je Halt aus dem Land der Gemeinde; Feiertage nur für Teile eines Landes zählen nicht | frei ohne Schlüssel, alle Länder in einer Quelle |
| E17 | Wetter | ernsteste DWD-Warnung der Gemeinde zur Soll-Zeit aus der eigenen Aufzeichnung `dwd_warnung`; Update und Cancel beenden die frühere Meldung | Daten liegen schon vor; Gemeinde-Warnzelle = „8“ + Gemeindeschlüssel |
| E18 | Zugnummer | zunächst keine Dimension; überholt durch E19 bis E21 | `trip_short_name` fehlt im gtfs.de-Fahrplan |

## 07.10.2026 · Seite „Erkunden“

Auftrag des Maintainers: „der editor gefällt mir noch nicht“ (Optik, Bedienung und Umfang). Recherche: Metabase,
Superset, Perspective, Rill, Grafana. Entwurf: `docs/superpowers/specs/2026-10-07-erkunden-design.md`.

| # | Punkt | Festlegung | Grund |
|---|---|---|---|
| E5 | Ansatz (Wahl des Maintainers) | Eigenbau im Stil von Rill (Kacheln, Verlauf, klickbare Bestenlisten) plus Perspective-Pivot | öffentlich ohne Anmeldung, deutsch, unsere Kennzahlen und Grenzen; fertige Werkzeuge verlangen Anmeldung oder Rill Cloud |
| E6 | Alter Editor (Wahl des Maintainers) | bleibt parallel unter `/editor`, neue Seite unter `/erkunden` | – |
| E7 | Karte (Wahl des Maintainers) | Reiter mit Bahnhöfen, Farbe nach Kennzahl, Klick filtert | – |
| E8 | Geschwindigkeit | verdichtete Tabellen `ankunft_linie` und `ankunft_bahnhof`, je Tag aus `ankunft FINAL` neu gebaut; Verteilung je Verspätungsminute hält die Toleranz exakt; ClickHouse 6 statt 2 CPUs | volle Anfrage 4 s → 0,3–0,4 s; Antworten gleich wie aus `ankunft` (Test) |
| E11 | Ersatz der Sollzeiten (Wahl des Maintainers: „ja“) | Zeiten aus `vbn_gtfs` übernehmen, wo Linie, Startzeit und erster Halt passen (`auskunft.sollzeiten_ersatz`) | VBN/Connect hat für alle Betroffenen in Niedersachsen und Bremen korrekte Zeiten; 89 % der Fahrten ersetzt |
| E10 | Fahrten ohne Sollzeiten | Fahrten mit derselben Soll-Zeit an allen Halten (`auskunft.sollzeiten_mindesthalte`, Vorgabe 3) zählen nicht in Pünktlichkeit, Karte und Reisen; Faktenzeilen mit Status `ohne_sollzeiten` | Fehler im DELFI-Fahrplan: rund 3 % der Fahrten, üstra und GVH 99 %, BSAG 40–72 %; Bremen zeigte 33,7 % statt 89,7 % Pünktlichkeit |
| E9 | Pivot-Daten | vorsummierte Zeilen des Ausschnitts als CSV, Perspective rechnet im Browser; kein SQL vom Browser | öffentliche Seite ohne Datenbankzugang |

## 07.10.2026 · DELFI-Original mit allen Echtzeitquellen

Auftrag des Maintainers: „wir brauchen so viele Daten wie möglich – achte aber darauf, dass wir die Daten
nicht redundant speichern“. Entwurf: `docs/superpowers/specs/2026-10-07-delfi-original-design.md`.

| # | Punkt | Festlegung | Grund |
|---|---|---|---|
| D1 | Vorrang der Echtzeit (Wahl des Maintainers) | je Fahrt eine Quelle: `delfi_original_rt`, `vbb_rt`, `vbn_rt`, `gtfsde_rt` | DELFI-Original hat die meisten Fahrten; kein Mischen innerhalb einer Fahrt |
| D2 | Speicher des Servers (Wahl des Maintainers) | darf bis 32 GB RAM wachsen, nach der 24-h-Messung | der Server hatte 28 GB frei |
| D3 | Vorgehen (Wahl des Maintainers) | Plan schreiben und umsetzen | – |
| D4 | Sollfahrplan inhaltsadressiert | Halte je Fahrtinhalt einmal in `gtfs_fahrtinhalt` (Hash über stop_sequence, stop_id, Ankunft, Abfahrt); `gtfs_fahrt.inhalt` verweist darauf; `gtfs_halt` entfällt nach dem Umzug | jede Version stand bisher vollständig da (DELFI-Original 58,8 Mio. Zeilen je Version); Fahrten mit gleichen Halten teilen sich ihren Inhalt, auch über Versionen |
| D5 | Endstand der Echtzeit | `echtzeit_halt` entfällt (ersetzt V4 vom 06.10.); Endstand per `argMax` aus `echtzeit_aenderung` | dieselbe Information stand doppelt da (286 MiB) |
| D6 | Name der Zuordnung fremder Fahrten | neue Tabelle `fahrt_abbildung` | `fahrt_zuordnung` ist schon die Sicht IRIS ↔ GTFS-RT (V7 vom 06.10.) |
| D7 | Zuordnung zur Laufzeit | keine Tabelle `fahrt_abbildung`; die Auskunft ordnet beim Laden der Echtzeit zu (Halte über ID oder Name und Umkreis, Fahrten über Soll-Zeiten oder Prognosen) | gilt je Betriebstag und Kalender; ohne eigene Ablage keine Doppelung |
| D8 | Gleiche Antworten (Wunsch Maintainer: „führe alle Optimierungen durch – achte aber auf die Performance“) | Antwort mit gleichem Inhalt wie die zuletzt gespeicherte des Stroms als „unverändert“ ablegen (`rohspeicher.gleiche_inhalte_einmal`) | Fahrpläne ohne ETag kamen täglich vollständig neu (663 MB `regional_gtfs` am 07.10.) |
| D9 | Codecs in ClickHouse | `echtzeit_aenderung` Delta + LZ4 (heißer Pfad der Auskunft), übrige Tabellen ZSTD(3); Echtzeit-Zeiten in Sekunden; `iris_stand` entfällt | Messung 07.10.: `echtzeit_aenderung` 11,5 → 6,5 Byte je Zeile und Tagesscan schneller; ZSTD(3) hätte 27 % mehr gespart, den Scan aber um 30 % verlangsamt |

## 07.10.2026 · Weitere Echtzeitquellen

| # | Punkt | Festlegung | Grund |
|---|---|---|---|
| Q1 | DELFI-Original (Wahl des Maintainers) | Sollfahrplan von opendata-oepnv.de und passende Echtzeit über den MOTIS-Spiegel aufzeichnen | rund zehnmal mehr Fahrten mit Echtzeit als gtfs.de; Historie beginnt sofort, Umstellung der Rekonstruktion folgt |
| Q2 | VBN (Wahl des Maintainers) | Fahrplan und Echtzeit aufzeichnen | frei, wenig Aufwand |
| Q3 | Abrufabstand DELFI-Original | 1 min | Spiegel eines Forschungsprojekts ohne Cache-Angaben, rund 11 MB je Abruf |
| Q4 | VRS (Bonn), HVV, RMV | vorerst nicht | Nutzungsvereinbarung bzw. Vertrag nötig oder nur Einzelabfragen; Entscheidung des Maintainers |

Recherche: Mobility Database, Transitous (`feeds/de.json`), Anbieterseiten; Ergebnis im Chat vom 07.10.2026.

## 07.10.2026 · Teilprojekt 3 Abfrage-Editor

| # | Punkt | Festlegung | Grund |
|---|---|---|---|
| E1 | Umfang v1 (Wahl des Maintainers) | Faktentabelle `ankunft` und Fragen zur Pünktlichkeit mit Kombinieren; Ankommen A→B und Kontextdaten später | Grundlage für alle Fragen, schnell nutzbar |
| E2 | Zugang (Wahl des Maintainers) | Öffentlich wie die Karte, Grenzen je Abfrage | Teilen per Link |
| E3 | Faktentabelle (Wahl des Maintainers) | Aus der Rekonstruktion in Go geschrieben | Editor und Karte zeigen dieselben Zahlen |
| E4 | BVG-Echtzeit | Eigenes Projekt nach dem Editor | gtfs.de enthält kaum BVG; VBB-Echtzeit passt nur zu 11 % zum gespeicherten VBB-Fahrplan |

Design: `docs/superpowers/specs/2026-10-07-abfrage-editor-design.md`.

## 06.10.2026 · Verspätungskarte

| # | Punkt | Festlegung | Grund |
|---|---|---|---|
| V1 | Grundkarte (Wunsch des Maintainers) | basemap.de grau über MapLibre | amtliche, freie Vektorkarte; Stil als Einstellung `karte_stil` |
| V2 | Tiefe | Bis Zoom 8 Züge und S-Bahnen, darüber alle Verkehrsmittel | bundesweit wären es über 600.000 Halte |
| V3 | Baustellen (bund.dev) | aus der eigenen Aufzeichnung der Autobahn-API, Stand je Kennung bis zum Zeitpunkt | folgt dem Zeitregler; die Live-API kennt nur den heutigen Stand |
| V4 | Warnungen (bund.dev) | NINA live mit Flächen, Listen zusätzlich als Quelle `nina` aufgezeichnet | NINA hat keine Historie; so entsteht sie ab jetzt |
| V6 | Grundkarte, geändert (Wunsch des Maintainers) | OpenFreeMap als Vorgabe, basemap.de wählbar; im Dunkelmodus OpenFreeMap dunkel | basemap.de endet an der Grenze, das irritierte; OpenFreeMap zeigt die Welt, frei und ohne Schlüssel |
| V5 | Umfang der Antworten | Übersicht nur Punkte, Linien ab Zoom 9, Beschreibung per Klick, gzip | bundesweit 10,7 MB auf 162 KB |

## 06.10.2026 · Teilprojekt 2 Rekonstruktion

| # | Punkt | Festlegung | Grund |
|---|---|---|---|
| R1 | Zweck (Wahl des Maintainers) | Einzelabfrage zuerst, Massenauswertung danach mit eigener Spec | Kern für Abfrage-Editor und Buchung |
| R2 | Ankunft (Wahl des Maintainers) | Drei Fassungen: Soll, realistisch (Wissensstand zum Zeitpunkt), rückblickend bestmöglich | Abstand zeigt, was Verspätungen und Prognosen kosten |
| R3 | Netz (Wahl des Maintainers) | Gesamter ÖPNV aus DELFI mit Adressen | — |
| R4 | Ansatz (Wahl des Maintainers) | Eigener Router (Connection Scan) in Go auf den ClickHouse-Daten; Fußwege zuerst über Luftlinie, OSM später | Nur ein eigener Router kann den Wissensstand zu jedem Zeitpunkt abbilden |
| R5 | Arbeitsweise | Maintainer: „mach wie du denkst und ziehs durch ohne zwischenstopps“ | — |
| R6 | Echtzeit im Speicher | Je Betriebstag alle Änderungen kompakt (12 Byte), Verspätungen als Sekunden in `int16`; Stand um t durch Abspielen bis t | 35 Mio. Änderungen am 06.10. bis 15 Uhr; Abfragen in ClickHouse je Neuplanung wären zu langsam |
| R7 | Laden | Zeilen gestreamt in Schlüsselreihenfolge, Kennungen als `cityHash64` | `groupArray` je Fahrt trieb den Speicherwert von ClickHouse über die Grenze |
| R8 | ClickHouse-Speicherwächter | `memory_worker_use_cgroup` aus, Abgleich alle 100 ms, Grenze beim Doppelten der cgroup (`deploy/clickhouse/speicher.xml`); THP auf der VM `madvise` | Der Wächter meldete 5,4–5,7 GiB, der Prozess belegte nachweislich 1,2 GB |
| R9 | Orte | Namen zuerst unter den Haltestellen (Kürzel ausgeschrieben, Hauptbahnhof bevorzugt), Adressen über Photon | Photon fand für „Kassel Hbf“ eine Straße in Bremen |
| R10 | Meldungen | Störung bei bekannter Ursache/Wirkung oder Störungswort im Titel (`stoerungs_woerter`), sonst Hinweis; Text zeigt nur Störungen | gtfs.de liefert Ausstattung (Bordrestaurant) als Meldung mit unbekannter Ursache |
| R11 | Suchfenster | Erstes Fenster 2 h, Verdopplung bis 24 h | 6 h kosteten 17 s je Anfrage |

## 06.10.2026 · Plan 1c Kontextquellen

| # | Punkt | Festlegung | Grund |
|---|---|---|---|
| K1 | Arbeitsweise | Maintainer: „plan1c“, wie Plan 1b ohne Zwischenabnahmen | Fortsetzung von V3 |
| K2 | Änderungsprotokolle | GBFS-Fahrzeuge und -Stationsstatus, Autobahn-Ereignisse, Anlagenstatus, Stationsstammdaten und NeTEx-Bahnhöfe: eine Zeile je Änderung, `vorhanden = 0`, sobald ein Eintrag aus der Antwort verschwindet | Ausleihen, Sperrungen und Störungen sind genau diese Wechsel; unveränderte Abrufe kosten keinen Platz |
| K3 | Fingerabdrücke | Zeitstempel, die sich bei jedem Abruf ändern (`last_reported`, `last_updated`), zählen nicht als Änderung | Sonst wäre jede Runde eine Änderung jedes Fahrzeugs; die Rohdaten behalten die Zeitstempel |
| K4 | Format `dokument` | StaDa, RIS::Stations, RIS-Details, IRIS-Stationsliste, sonstige GBFS-Feeds, GBFS-Katalog und Autobahn-Liste als Text in `dokument`, nur bei Änderung | Stammdaten ändern sich selten; Auswertung später mit den JSON- und XML-Funktionen von ClickHouse, ohne festes Schema vorab |
| K5 | DWD | Jede Warnung einmal je Kennung (`ReplacingMergeTree`), Bezüge auf frühere Warnungen als Liste, Warnzellen als Zahlen | CAP-Warnungen sind unter ihrer Kennung unveränderlich; Aktualisierungen kommen als neue Warnung |
| K6 | NeTEx | Kennungen, Adresse, Lage und Steignamen je Bahnhof; das vollständige XML bleibt im Rohspeicher, der Fingerabdruck zählt direkt über die Bytes | Die Datei hat entpackt 307 MB; mit Kopie lag der Heap bei 987 MB, ohne bei 378 MB |
| K7 | Spalte `quelle` | Alle neuen Tabellen führen `quelle` | Neuaufbau je Quelle; eine zweite Quelle gleicher Art (etwa NeTEx aus DELFI) passt ohne Umbau |
| K8 | Aufwärmen begrenzt | `verarbeiter.aufwaermen_puffer` (Vorgabe 128 MiB): darüber werden gemerkte Antworten sofort eingespielt; nach dem Überspringen sofort | Speicherschleife 05:22–10:39 UTC mit 134 Neustarts: IRIS hat tausende Ströme, die gemerkten Antworten überschritten 2 GB |
| K9 | Speicher des Verarbeiters | 3 GB, `GOMEMLIMIT` 2500MiB nur für den Verarbeiter (`FS_VERARBEITER_SPEICHER`, `FS_VERARBEITER_GOMEMLIMIT`) | Gemessen 1,7 GB im Lauf, dazu einzelne große Datensätze; der damalige Messserver hatte 4,5 GB frei |
| K10 | Große Datensätze | Einstellung `gross` je Quelle (Vorgabe für GTFS-Zips und NeTEx); dazu gilt eine Quelle als groß, sobald ein Datensatz `gross_ab` (Vorgabe 100 MiB) erreicht | Die Sperre sah nur die Rahmengröße im Rohspeicher; NeTEx ist dort klein, zusammengesetzt 307 MB |
| K11 | Leser und GTFS-RT sparsam | Gemerkte Teile in eigenem Speicher; übersprungene Datensätze ohne Zusammensetzen; GTFS-RT eintragsweise entpackt | Heap-Profile auf dem Messserver: 975 MB in festgehaltenen zstd-Puffern, 435 MB je entpacktem gtfs.de-Feed |
| K12 | Fehlersuche | `verarbeiter.profil` schaltet pprof auf der Statusadresse ein (Vorgabe aus); `/metrics` mit Go-Laufzeitwerten | Die Ursachen der Speicherschleife ließen sich nur mit Profilen finden |

## 06.10.2026 · Plan 1b Verarbeitung

| # | Punkt | Festlegung | Grund |
|---|---|---|---|
| V1 | Zuschnitt (Wahl des Maintainers) | 1b Bahn-Kern (GTFS, GTFS-RT, IRIS, Meldungen, Betriebsereignisse), 1c Kontextquellen | Kernfrage zuerst auswertbar |
| V2 | ClickHouse (Wahl des Maintainers) | Auf dem Messserver, Container `clickhouse` 25.8, 1 CPU, 3 GB | Messlauf am selben Ort; Umzug später gemeinsam |
| V3 | Arbeitsweise | Maintainer: „ja machs fertig ohne abnahmen“. Spec, Plan, Umsetzung, Einspielen ohne Zwischenabnahmen; Plan nennt Aufgaben, Dateien und Tests, der Code entsteht in der Aufgabe | Tempo; Ergebnisse vollständig im Repo |
| V4 | Änderungsprotokoll Echtzeit | Je Halt nur neue Werte (`echtzeit_aenderung`), Endstand in `echtzeit_halt` (seit 07.10. ersetzt durch D5) | Messung 03:06 UTC: 318.214 Prognosen, je Minute rund 12.300 neu oder geändert |
| V5 | Neustart des Verarbeiters | Liest das Segment des Stand-Tages von vorn, wärmt die Änderungserkennung mit dem letzten Stand jedes Stroms auf, schreibt ab dem gespeicherten Datensatz | Abgleich braucht die vorigen Teilstücke; ohne Aufwärmen würde der erste Feed alle Prognosen erneut schreiben |
| V6 | GTFS-Versionen | Version = Hash des Zip-Inhalts; bekannte Versionen werden nicht erneut eingelesen | Server ohne ETag liefern dieselbe Datei täglich |
| V7 | Fahrt-Zuordnung | Sicht über Betriebstag und Zugnummer (nur Ziffern) zwischen IRIS und GTFS-RT (`gtfs_fahrt.short_name`) | Ohne eigene Tabelle jederzeit anpassbar |
| V8 | Build-Cache | Dockerfile mit Cache-Mounts | Neubauten legten den Go-Cache als Schicht ab (6,7 GB auf dem Messserver) |
| V9 | Speicher des Verarbeiters | Kopfmodus für Quellen ohne Parser; keine gemerkten Teile für Quellen mit Intervall ≥ `vollstand_abstand`; Leser vergisst Ketten älter als `vollstand_abstand`; große Datensätze (`verarbeiter.gross_ab`, Vorgabe 50 MiB) nacheinander, Sperre vor dem Lesen | Erster Start lief 15-mal in die Speichergrenze (siehe ein Messprotokoll des Maintainers (nicht veröffentlicht)) |
| V10 | Zugnummern | gtfs.de/DELFI führt keine Zugnummern; `fahrt_zuordnung` trifft erst mit DB-GTFS. Zuordnung über Halt und Zeit in Teilprojekt 2 | Befund in ClickHouse: `trip_short_name` leer, Trip-IDs von Echtzeit und Soll passen (43.015) |

## 06.10.2026 · Umfang der Datenbasis

| # | Frage | Entscheidung | Begründung / Folgen |
|---|---|---|---|
| 11 | Welche Daten? | So viele wie möglich, auch ohne festen Zweck: alle erreichbaren Quellen zu Bahn, ÖPNV und Kontext (Wetter, Straße, Feiertage, Infrastruktur) | Maintainer: „was wir damit genau noch alles machen wollen wissen wir nicht daher brauchen wir das alles“. Katalog in `docs/recherche/2026-10-06-quellenkatalog.md` |

## 06.10.2026 · Umsetzung Plan 1a

| # | Punkt | Festlegung | Grund |
|---|---|---|---|
| U1 | Arbeitsweise | Umsetzung direkt in der Sitzung (Wahl des Maintainers: „direkt“), auf Zweig `plan-1a-sammler`, nach jeder Aufgabe Commit und Push | `main` bleibt bis zur Zusammenführung unverändert |
| U2 | Abweichung Test `TestWoerterbuchVerkleinertKleineDatensaetze` | Wörterbuch wird auf Stufe 3 trainiert, die Kompression läuft weiter auf Stufe 19 | Training auf Stufe 19 dauerte im Test sehr lange; geprüft wird dasselbe Verhalten |
| U3 | Abweichung Test-Helfer `neuerTestSchreiber` | Schließt den Schreiber per `t.Cleanup` | Windows löscht offene Dateien im Temp-Verzeichnis eines Tests nicht |
| U4 | `go test -race` | Läuft im CI. Auf dem Entwicklungsrechner fehlt ein C-Compiler für cgo | Plan sah das vor |
| U5 | Probelauf | 33 Sekunden gegen gtfs.de, Ergebnis im Messprotokoll des Maintainers (nicht veröffentlicht) | Erste Bestätigung mit echten Daten |
| U15 | Sharing-Systeme (GBFS) | Quellenart `gbfs`: alle offenen Systeme aus dem GBFS-Katalog von MobilityData für `DE` (243 ohne Anmeldung, 173 erreichbar, 296 Status-Feeds); Status alle 5 min, übrige Feeds täglich. Neue Zerlegung `json:<Liste>` | Messung lokal: Folgeabruf nach Abgleich 25 % der Rohgröße, weil fast jedes Element einen eigenen Zeitstempel trägt. Lokale Hochrechnung (7–8 MB je Runde) enthielt den Erstabruf; auf dem Messserver gemessen: rund 1 MB je Runde, ca. 290 MB/Tag, ca. 105 GB/Jahr. Feldweises Filtern würde die Rohdaten verändern und entfällt |
| U13 | RIS::Stations (Testzugang aktiv) | `ris_stations`: alle Stationen täglich in einem Abruf. `ris_stationsdetails`: Bahnsteige und Umsteigezeiten je Bahnhof über die neue Rotation der Quellenart `vorlage`, 1 Abruf alle 5 min, höchstens 300/Tag; ein Durchlauf (10.816 Abrufe) dauert gut 37 Tage | Kontingent 10.000 Abrufe/Monat; Daten ändern sich selten. Die Rotation richtet sich nach dem letzten Versuch je URL aus der Zustandsdatei und setzt nach Neustarts fort |
| U14 | GBFS Call a Bike | Aufzeichnung über MobiData BW (GBFS 3.0, ohne Schlüssel): `callabike` alle 4 min, `callabike_stammdaten` täglich. DB-Pfad `shared-mobility-gbfs/v2/de/<System>/gbfs` antwortet nach dem Abo noch 401 | Offener Weg ohne Kontingent; DB-Weg als Reserve |
| U10 | Mehr Quellen (Wahl des Maintainers: „ja“) | IRIS ohne Schlüssel als Vorgabe aktiv (600 Abrufe/min, Bahnhofsliste aus IRIS, Filter `db`); neue Quellenart `vorlage`; neue Quellen `iris_stationen`, `vbb_rt`, `regional_gtfs` (17 Verbünde), `autobahn`, `dwd_warnungen` | Größtmögliche Datenbasis (Entscheidung 11). Probelauf 70 s: alle Quellen liefern |
| U11 | DWD-Beobachtungen | Keine Live-Aufzeichnung | Der DWD archiviert sie dauerhaft (`recent/`, `historical/`); sie lassen sich jederzeit nachladen. Live aufgezeichnet wird, was verschwindet |
| U12 | Wagenreihung über Proxy | Abgelehnt | bahn.de sperrt per Bot-Schutz (`OPS_BLOCKED`, auch vom Heimanschluss). Umgehen verstößt gegen die Nutzungsbedingungen. Weg: RIS::Transports-Testzugang (1.000/Tag) oder Anfrage bei der DB |
| U7 | Effizienz (Wahl des Maintainers: „ja“) | Live zstd-Stufe 3, nächtliches Nachverdichten auf Stufe 19 mit Prüfung und Austausch der Datei; Zip unkomprimiert; Datensätze direkt in die Datei; Lesepuffer vorbelegt; Zustandsdatei für ETags und Zeitpunkte | Messlauf auf dem Messserver: Stufe 19 auf das DELFI-Zip sparte 4 % und löste zwei Speicherabstürze aus; Messung: Stufe 19 kostet das 4- bis 11-Fache an Rechenzeit für 10 bis 20 % Platz |
| U8 | Regel „Rohdaten nie verändern“ | Nachverdichten darf ein abgeschlossenes Segment ersetzen, wenn jeder Datensatz byte-gleich geprüft ist; Segmentkopf `FSRV0001` kennzeichnet das | Gleicher Inhalt, weniger Platz; der Austausch ist atomar |
| U9 | Nachverdichten je Datensatz | Ist die neue Fassung eines Datensatzes nicht kleiner, bleibt der alte Rahmen | Test zeigte: Bei sehr kleinen Datensätzen kann Stufe 19 größer ausfallen als Stufe 1 |
| U6 | OpenStation (Wahl des Maintainers: „ja“) | Neue Quellen `openstation_netex` (24 h) und `openstation_siri` (1 min), als Vorgabe aktiv; neue Zerlegung `xml:<Element>[,<Element>…]`, `iris-xml` läuft als `xml:s` | Offene Daten ohne Zugangsdaten und ohne Abrufgrenze; Aufzugsstatus ohne FaSta-Abo. Probelauf: Faktor 92 (NeTEx) und 74 (SIRI), siehe ein Messprotokoll des Maintainers (nicht veröffentlicht) |

## 05.10.2026 · Brainstorming Teilprojekt 1 (Aufzeichnung)

| # | Frage | Entscheidung | Begründung / Folgen |
|---|---|---|---|
| 1 | Aufteilung des Vorhabens | Vier Teilprojekte: Aufzeichnung, Rekonstruktion, Abfrage-Editor, Buchung mit Zuverlässigkeitswert. Start mit der Aufzeichnung | Echtzeitdaten gibt es nur live. Die Datenbasis beginnt mit dem Start des Sammlers |
| 2 | Zweck | Erst privat, später öffentlich | Datenmodell und Betrieb tragen einen späteren öffentlichen Start |
| 3 | Betrieb | Neuer eigener Server nur für dieses Projekt | Größe wird nach dem Messlauf festgelegt |
| 4 | Detailtiefe | Alle Rohantworten verlustfrei | Umgesetzt mit Abgleich auf Teilstückebene und zstd mit Wörterbuch, damit der Speicherbedarf klein bleibt |
| 5 | Aufbewahrung | Dauerhaft, alles auf dem Server | Speicherplanung über den Messlauf |
| 6 | Programmiersprache | Freie Wahl nach Leistung → Go | Dauerbetrieb, wenig Speicher, viele gleichzeitige Abrufe |
| 7 | Speicher für strukturierte Daten | ClickHouse | Starke Kompression, schnelle Auswertung über Jahre, mehrere Nutzer gleichzeitig |
| 8 | Projektname | `fahrtenschreiber` | Repo `oepnvnet/server` auf GitHub, öffentlich unter AGPL-3.0 |
| 9 | Spec | Freigegeben („passt“) | `docs/superpowers/specs/2026-10-05-aufzeichnung-design.md` |
| 10 | Arbeitsweise | Alles ins Git, alle Ergebnisse im Repo dokumentieren | Recherche unter `docs/recherche/`, Entscheidungen hier |

## Planungsentscheidungen (Claude, zur Kenntnis)

| # | Punkt | Festlegung | Grund |
|---|---|---|---|
| P1 | Umsetzung von Teilprojekt 1 | Zwei Pläne: **1a Sammler** (Abruf, Rohspeicher, Planer, Status, Betrieb) und **1b Verarbeitung** (Parser, ClickHouse, Fahrt-Schlüssel, Neuaufbau, Messbericht) | Der Sammler kann früh laufen und Daten sichern. Die Rohdaten sind maßgeblich, 1b baut die Tabellen später vollständig daraus auf |
| P2 | Abgleich im Rohspeicher | Ein einheitliches Verfahren: Jede Antwort wird an formatabhängigen Schnittstellen in lückenlos aneinandergrenzende Teilstücke zerlegt. Gespeichert werden Teilstücke, die im vorigen Datensatz desselben Stroms fehlen | Bitgenaue Wiederherstellung für jedes Format, ohne Neukodierung. Ohne Zerlegung wird daraus der Abgleich ganzer Antworten |
| P3 | Lücken und Starts | Werden als eigene Datensätze im Rohspeicher abgelegt (`_betrieb`) | Rohdaten bleiben die einzige maßgebliche Quelle, 1b überträgt sie nach `messluecke` |
| P4 | RIS::Journeys | Kommt mit Teilprojekt 2 | Dient gezielten Einzelabfragen, passt zur Rekonstruktion |
| P5 | Ort der Einstellungen | Vorgaben in `internal/einstellungen/vorgaben.go`, Grenzen in `pruefen.go`, Beschreibungen in `deploy/fahrtenschreiber.beispiel.toml`, Umgebungsvariablen `FS__ABSCHNITT__SCHLUESSEL` | Go-Projektaufbau; Spec Abschnitt 8 entsprechend angepasst |
| P6 | Quellen mit DB-Zugang | Als Vorgabe abgeschaltet, Beispielkonfiguration beschreibt das Einschalten | Der Sammler startet ohne Zugangsdaten mit den offenen Quellen (DELFI, gtfs.de). Mit eingeschalteter DB-Quelle und fehlenden Zugangsdaten bricht der Start mit klarer Meldung ab |
| P7 | Ablauf eines Datensatzes | Zwischenversuche einer Wiederholung werden nur gezählt; gespeichert wird das Endergebnis (Antwort oder Fehler) | Rohspeicher enthält jedes Ergebnis, ohne von Wiederholungen aufgebläht zu werden |
| P8 | Fehler, die den Schutzschalter auslösen | Netz, Serverfehler (5xx), abgelehnter Zugang (401/403), Fehler beim Bestimmen der Abrufe. Einzelne 4xx und zu große Antworten werden nur gespeichert | Ein fehlender Bahnhof soll die ganze Quelle nicht anhalten |
