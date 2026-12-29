# Changelog

Versionen nach semver: PATCH für Fehlerbehebungen, MINOR für neue Funktionen, MAJOR für Brüche
in Konfiguration, Datenformat oder API.

## Unveröffentlicht

## 0.18.50 (29.12.2026)

- Ein neuer Fahrplan beendet die Auskunft nicht mehr an ihrer Speichergrenze: Vor dem Laden gibt sie die abgeschlossenen Tage frei, und ihr
  Container darf 6 statt 5 GiB. In der Nacht zum 29.12. fehlte die Seite deshalb 55 Sekunden.

## 0.18.49 (28.12.2026)

## 0.18.48 (27.12.2026)

## 0.18.47 (27.12.2026)

- Tabellen von Hand: 118 Konzerte von Oktober bis Dezember 2026 in den größten Hallen von Berlin, Hamburg, Köln, Düsseldorf und München
  und der Streik bei der Saarbahn vom 22. bis 24.12. (#72).

## 0.18.46 (27.12.2026)

- Ortsprofil: Zahl der Bahnübergänge und Ampelanlagen je Gemeinde aus OpenStreetMap (`umwelt_profil`, Quelle `osm`, Lizenz ODbL). Die
  Tabelle ist eingebaut und wird einmal im Jahr neu gezählt, siehe `docs/betrieb.md` (#71).

## 0.18.45 (27.12.2026)

- Verarbeiter: Ein Neustart oder ein Schreibfehler mitten in einem Bündel verdoppelt keine Zeilen mehr, auch nicht beim Aufholen. Wie
  man ältere doppelte Zeilen findet und entfernt, steht in `docs/betrieb.md` (#212).
- `/health`: Die Zähler `unpassend`, `gewichen` und `ohne_halt` zählen jede Zeile einmal. Bisher zählten sie nach jedem Laden am Stück die
  letzten 30 Minuten noch einmal (#212).

## 0.18.44 (27.12.2026)

- Karte, Prognosen und einzelne Reisen an abgeschlossenen Tagen: Gleiche Fragen zur selben Zeit rechnen einmal statt jede für sich. Die
  übrigen warten auf das Ergebnis (#213).
- Eine neue Datei mit Gleisen liest eine Anfrage statt aller, die gerade warten, und danach rechnet alles nur einmal neu. Eine unlesbare
  Datei versucht die Auskunft erst nach `auskunft.karte_gleise_pruefen` wieder (#213).
- Auch ein Absturz bei der Suche nach einem neuen Fahrplan beendet die Auskunft nicht mehr, und die Livezahlen zeigen nach einem den
  letzten Stand, wie nach einem Fehler der Datenbank.

## 0.18.43 (27.12.2026)

- Ein Absturz im Hintergrund beendet nicht mehr die ganze Auskunft: Wege der Karte, Längen der Fahrten, NINA, Zahlen der Startseite,
  Livezahlen, ein neuer Fahrplan, Fahrplan- und Tagesdatei, nächtliche Reisen, Nachfüllen, Nutzungszahlen, Länder-Sperre und Grenzen. Es
  gilt weiter, was vorher galt, der Stapel steht im Log, und der nächste Durchlauf versucht es wieder. Beim Laden eines Tages und beim
  Schreiben der Fakten bleibt es beim Neustart (#205).

## 0.18.42 (27.12.2026)

- Der Beginn der Aufzeichnung ist in 0,2 statt bis zu 4 Sekunden gelesen. Auf ihn wartete einmal in der Stunde, wer die Karte öffnete.

## 0.18.41 (27.12.2026)

- Die Fakten schließen einen Tag erst, wenn seine Echtzeit nach seinem Ende einmal am Stück lud, ohne dass dabei etwas dazukam. Bisher
  schlossen sie nach sechs Stunden auch ohne das, etwa wenn die Datenbank so lange nicht antwortete oder noch aufholte. Ein Zug, dessen
  Ausfall zurückgenommen war, konnte dort für immer als ausgefallen stehen. Gelingt es drei Tage lang nicht, gelten sie, wie sie sind,
  und das Log warnt. `/health` nennt solche Tage unter `luecken`.
- Hängt der Neuaufbau an einzelnen Tagen, nennt `neuaufbau.sh` sie.

## 0.18.40 (27.12.2026)

## 0.18.39 (27.12.2026)

- Weitere Zahlen sind höchstens eine Stunde alt: die älteren Tage der Startseite, die Liste der Gemeinden der API und der Beginn der
  Aufzeichnung. Bisher blieben sie sechs Stunden oder bis Mitternacht, auch wenn alte Tage dazukamen. Antwortet die Datenbank nicht, zeigt
  die Startseite nach einer Stunde einen Fehler statt des letzten Stands.
- Die Längen der Fahrten auf der Seite „Zahlen“ entstehen neu, sobald eine neue Datei mit Gleisen oder Straßen da ist, auch wenn niemand
  die Karte öffnet. Fragt lange niemand nach Fahrzeugen, zeigt schon die erste Antwort zu einem alten Zeitpunkt die neuen Wege.
- `auskunft.cache_abgeschlossen` und `cache_abgeschlossen_veraltet` dürfen höchstens `1h` sein. Mit einem größeren Wert startet der Dienst
  nicht.
- Der Eingang mit Zwischenspeicher (`deploy/proxy/cache`) liefert abgelaufene Antworten nur noch, solange die Auskunft es erlaubt.

## 0.18.38 (27.12.2026)

- Kommen die Verspätung und der Ausfall einer Fahrt mit demselben Nachladen, steht sie in den Fakten nicht mehr als gefahren, wenn der
  Faktenschreiber genau dazwischen las.
- Mit `editor.verdichten = false` zählt eine Runde, die abbrach und noch einmal schreibt, keine Fahrt doppelt.
- Der Vergleich beim Start erkennt auch andere Verspätungen mit gleicher Summe und eine andere Zahl ausgefallener Fahrten.

## 0.18.37 (27.12.2026)

- Karte, Tafel, Anschlüsse, Fahrzeuge, Reisen und Prognosen gelten nur dann länger, wenn alle Tage dahinter schon abgeschlossen
  waren, als die Rechnung begann. Bisher entschied das Datum: Ein alter Tag, der noch nachlud, oder einer, der während der Rechnung
  schloss, blieb mit falschen Zeiten einen Tag lang in Browser und Proxy und im Dienst selbst noch länger. Antworten aus offenen Tagen
  rechnet der Dienst neu, sobald sich einer davon ändert.
- Kein Speicher im Dienst gibt eine Antwort aus Tagen oder Fakten heraus, die älter als eine Stunde ist, und kein Browser bekommt eine
  ältere als „unverändert“ bestätigt. Bisher blieben Auswertungen einen Tag, Karte und Reisen, bis der Platz ausging.
  `editor.zwischenspeicher_fest` entfällt: aus der Konfiguration entfernen, sonst startet der Dienst nicht.
- Kommt eine neue Datei mit Gleisen oder Straßen, rechnet die Auskunft auch die Längen der Fahrten neu. Bisher blieben sie bis zum nächsten
  Fahrplan.
- Antworten über abgeschlossene Tage gelten in Browser und Proxy eine Stunde statt einen Tag (`auskunft.cache_abgeschlossen`,
  `cache_abgeschlossen_veraltet`). Danach fragen sie nach und bekommen meist nur „unverändert“.
- Ändern sich Fahrplan, Namen der Stationen, die Wege auf der Karte oder die Fakten, rechnet die Auskunft alles einmal neu, und kein
  Browser behält die alte Antwort über die Stunde hinaus. Bisher blieb ein Fahrzeug nach einer neuen Streckendatei am alten Ort.
- Zahlen aus den Fakten gelten erst länger, wenn jeder Tag ihres Zeitraums abgeschlossen ist, auch in den Vorschaubildern und in
  der API. Bisher zählte nur der letzte, und sechs Stunden nach seinem Ende galt er als fertig, obwohl noch Meldungen kamen.
- Lassen sich Gleise oder Störungsmeldungen gerade nicht laden, gilt die Antwort nur kurz. Bisher fehlten sie bis zu einen Tag lang.
- Eine Frage mit Sekunden an Karte oder Reise verschiebt nicht mehr die Antwort aller anderen in derselben Minute.
- Die Seite „Zahlen“ zeigt Aufzüge und Rolltreppen immer von jetzt. Zu einem alten Tag standen reparierte bis zu einen Tag lang als
  kaputt da.
- Das Vorschaubild eines Ortes zeigt nicht mehr den Bahnhof gleichen Namens, wenn die Abfrage zur Gemeinde scheitert.
- Die Karte zu einem Zeitpunkt in der Zukunft und zu Tagen außerhalb des Fahrplans gilt nur noch kurz.
- Ersetzt eine Ersatzfahrt eine ausgefallene nicht mehr, zeigt die Karte den Ausfall gleich.
- Die Karte nennt Halte und Abschnitte mit gleich vielen Fahrten immer in derselben Reihenfolge.

## 0.18.36 (27.12.2026)

- Reisen: In die Datenbank kommen nur noch Ergebnisse von Tagen, die sich nicht mehr ändern. Bisher blieb gestern für immer so stehen,
  wie er am nächsten Morgen aussah, ohne spätere Berichtigungen. Alle Reisen rechnen einmal neu (`auskunft.reise_zeiten_stand` 17,
  derselbe Stand wie in 0.18.35).
  Dasselbe gilt für die Güte der Prognosen im Arbeitsspeicher.
- Ein Tag schließt erst, wenn während seines letzten Ladens nichts mehr für ihn ankam; sonst lädt er noch einmal. Bisher konnte eine
  Berichtigung oder ein Fahrplan einer anderen Quelle, der dabei kam, für immer fehlen, auch in den Fakten, oder eine Meldung landete bei
  der falschen Fahrt.
  Solange er offen ist, liest er nach jedem Laden am Stück 30 Minuten Überlappung, bevor Fakten beendeter Fahrten entstehen: Eine
  Zeile, die beim Lesen ankam und etwas älter war als die jüngste, fehlte dort für immer.
  Alle Tagesdateien entstehen einmal neu (`auskunft.tag_dateien_stand` 10).
- Filtert `auskunft.iris_echtzeit_kategorien` die Meldungen aus IRIS, zählt die Gattung, die zuletzt im Plan stand.
- Holte der Verarbeiter auf, während die Auskunft Echtzeit las, konnten Zeilen fremder Quellen (gtfs.de, VBB, VBN) und Meldungen aus
  IRIS bis zum nächsten Laden am Stück fehlen.
- Endet die letzte Fahrt eines Tages am Folgetag vor 21 Uhr, zählte schon ein Laden vor Mitternacht als das letzte, und die Fakten schlossen
  den Tag vor ihm. Beides wartet jetzt auf Mitternacht.
- Fehlt einer Tagesdatei wegen geänderter Sollzeiten die Echtzeit einzelner Fahrten, entsteht sie neu, sobald Fakten, eine Reise oder die
  Prognosen den Tag brauchen.
- Ein Absturz beim Rechnen der Karte, der Fahrzeuge oder einer von mehreren Abfragen einer Seite ist nur noch ein Fehler dieser Anfrage
  und beendet nicht mehr den Dienst (#205).

## 0.18.35 (27.12.2026)

- Reisen schlagen keine Umwege mehr vor: Von Köln Hbf nach Bonn ging es mit der S-Bahn hinaus nach Mülheim und dort in den RE5, der
  danach in Köln Hbf hält. Kommen zwei Wege in derselben Minute an, zählt jetzt der mit weniger Umstiegen. In der API steht nicht mehr
  vorn, was an weniger als der Hälfte der Tage fuhr. Alle Reisen rechnen einmal neu (`auskunft.reise_zeiten_stand` 17, #215).

## 0.18.34 (27.12.2026)

## 0.18.33 (27.12.2026)

- Fernzüge behalten ihre Gattung, auch wenn sie in den letzten Tagen nicht fuhren: Der ICE 1525 vom 18. Dezember hieß nach Weihnachten
  nur noch „91“, und die Suche fand ihn nicht. Die Einstellung `auskunft.iris_gattungen_tage` entfällt; wer sie gesetzt hat, muss sie
  löschen (#214).

## 0.18.32 (27.12.2026)

- API, MCP-Server und `oepnv` sagen überall, unter welcher Lizenz die Daten stehen: CC BY-SA 4.0 mit Nennung der Quellen. Die
  Daten der Deutschen Bahn (IRIS) kommen ohne Lizenzangabe und sind davon ausgenommen. Jede Antwort hat dafür das Feld `nennung`.
- `/api/v1/daten` nennt als Quelle der Aufzüge und Rolltreppen FaSta der Deutschen Bahn (CC BY 4.0) statt OpenStation.
- API und MCP-Server sind auf oepnv.net eingeschaltet.
- MCP-Server: Jede Nachricht zählt gegen die Grenze des Besuchers, bevor der Server sie liest. Sie darf 32 KB lang sein und muss in
  10 Sekunden ankommen. Wer keine Frage mehr frei hat, liest den Grund als Antwort des Werkzeugs, und die Sitzung geht weiter. Ein
  Werkzeug antwortet nach höchstens 55 Sekunden.
- API: Die teuren Fragen eines Besuchers laufen nacheinander, damit andere drankommen. Ein Platz ruht so lange, wie er gerechnet hat,
  höchstens 20 statt 2 Sekunden. Eine Frage wartet bis zu 30 statt 3 Sekunden auf ihn (`api.warten`), und wer keinen bekommt, verliert dafür
  keine Frage. `api.kerne` ist jetzt 1 und gilt auch für die Gleise.
- API: Nach einer Reise wartet derselbe Besucher so lange, wie sie rechnete, mindestens 20 Sekunden und höchstens 5 Minuten. Am
  Stück rechnet die API höchstens 5 Minuten an einer Reise (`api.reise_frist`), fertige Tage bleiben gespeichert. Seite und API rechnen
  ihre Reisen getrennt, auch dieselbe zur gleichen Zeit.
- Wer nach einer Reise fragt, deren Rechnung gerade abläuft oder abgebrochen wird, bekommt eine neue statt eines Fehlers.
- API: Fragen nach heute und gestern gelten in Zwischenspeichern nur noch bis Mitternacht, auch wenn die Antwort erst danach fertig wird.
  Vorher konnte dort einen Tag lang der falsche Tag stehen.
- `oepnv` und die Antworten des MCP-Servers geben keine Steuerzeichen aus Namen weiter, und `oepnv` folgt keiner Weiterleitung von
  https auf http.

## 0.18.31 (27.12.2026)

- Der Verarbeiter lädt beim Start keine Änderungserkennung mehr von Quellen, von denen seit 48 Stunden nichts kommt. Die der
  abgeschalteten Quelle `gtfsde_rt` lag nach dem Neuaufbau mit rund 2 GB im Speicher, und in der Nacht zum 27.12. beendete der Kernel
  den Verarbeiter an seiner Speichergrenze.

## 0.18.30 (26.12.2026)

## 0.18.29 (26.12.2026)

- Die Prüfung im Neuaufbau (`neuaufbau.sh pruefen`, `fakten`, `tauschen`) rechnet in Blöcken von sieben Tagen. Über elf Wochen
  in einem Stück brach sie an der Speichergrenze von ClickHouse ab, und der Tausch wäre nicht möglich gewesen.

## 0.18.28 (26.12.2026)

- `/health` des Sammlers meldet Quellen mit einer Datei am Tag (DWD WarnWetter, Luftwerte des Umweltbundesamts) nicht mehr drei
  Stunden nach dem letzten Abruf als ausgefallen.

## 0.18.27 (25.12.2026)

- Ein Absturz beim Rechnen einer Reise beendet nur noch diese Rechnung, nicht mehr die ganze Auskunft. Der Stapel steht im Log.
- Suche nach Halten und Linien: höchstens 16 Wörter. Eine Eingabe aus hundert einzelnen Buchstaben kostete bis zu einer Sekunde
  Rechenzeit. Der längste Haltename in Deutschland hat zwölf Wörter.

## 0.18.26 (25.12.2026)

- Der Eingang trennt Besucher, die den Inhalt ihrer Anfrage nicht binnen zehn Sekunden schicken. Vorher hielten langsame Anfragen
  ihre Verbindungen beliebig lange offen, und einige tausend davon hätten alle Seiten unter oepnv.net lahmgelegt. Er darf jetzt
  1 GB Speicher belegen statt 256 MB.
- Der Eingang gibt an die Auskunft nur noch die geprüfte Adresse des Besuchers weiter. Eine selbst mitgeschickte zählt weder für die
  Grenzen der API noch für Statistik und Länder-Sperre, auch wenn der Proxy davor sie einmal durchlassen sollte.

## 0.18.25 (25.12.2026)

- Verspätungen von Zügen erreichen uns früher, mit gleich vielen Abrufen: Der Sammler fragt IRIS nicht mehr reihum bei allen 17.487
  Stationen, eine Runde dauerte 57 Minuten. Große Bahnhöfe kommen jetzt alle zwei Minuten dran, alle anderen
  meist spätestens alle 20 Minuten, solange dort Züge fahren.
  Neue Einstellungen unter `quellen.iris`: `gross_ab`, `gross_abstand`, `voll_abstand`, `vor_halt`, `hoechst_abstand`, `ruhe_abstand`;
  `pro_takt` zählt jetzt Abrufe statt Bahnhöfe.

## 0.18.24 (25.12.2026)

- Neuaufbau: `tauschen` wartet, bis jeder der letzten Tage endgültige Zeilen hat, und hält den Schreiber erst nach einer ganzen Runde
  an. Vorher hielt es ihn nach der ersten an, in der offene Tage nur vorläufige haben, verwarf sie als leer und gab nach drei
  Versuchen auf. Nach zwei Stunden ohne Ergebnis endet es mit einer Meldung.

## 0.18.23 (25.12.2026)

- Fahrten werden in den Fakten nur zwischen zwei ganzen Abrufen endgültig. Scheitert ein Nachladen mitten im Schreiben, schreibt die
  nächste Runde sie noch einmal, und der Rest eines Tages wartet, bis der Tag schließt.
- Ein Nachladen, das hängt, hält einen Tag nicht mehr länger als `auskunft.echtzeit_abschluss_frist` offen.
- Nach einem Absturz mitten im Tausch zeigen alle Auswertungen eines offenen Tages wieder dieselben Fahrten, auch wenn die Zahl der
  Halte zufällig gleich war.

## 0.18.22 (25.12.2026)

- Leser sehen einen Tag der Fakten immer ganz: Jede Runde baut ihn daneben fertig und tauscht ihn in einem Schritt ein. Beim
  Fahrplanwechsel, beim Neuschreiben und nach einem Absturz zählt keine Fahrt doppelt, und keine fehlt. `ankunft_aktuell` und
  ihre verdichteten Tabellen sind dafür echte Tabellen. Die Umstellung läuft beim Start, löscht keine Zeile, und der Weg zurück
  zu 0.18.18 braucht keinen Handgriff.
- Ein zweiter Fahrplanwechsel lässt keinen Tag mehr vorläufig stehen, und ein abgebrochener Abschluss mischt keine Fahrpläne.
- Was gemeldet wird, während ein Tag zum letzten Mal lädt, steht in den Fakten. Bricht das Nachladen mitten im Tag ab, liest
  das nächste noch einmal ab derselben Stelle, und so lange schließt der Tag nicht.
- Antworten zu einem Tag, der neu entstand, bleiben nicht mehr einen Tag lang auf dem alten Stand.
- `neuaufbau.sh` tauscht nur, wenn auch die Tabellen der Auswertungen vollständig sind.
- Zwei Fahrpläne, die zugleich laden wollen, warten nicht mehr aufeinander.

## 0.18.21 (25.12.2026)

## 0.18.20 (25.12.2026)

- Züge, zu denen nur die Bahnhöfe der DB etwas melden, behalten ihre Verspätung nicht mehr bis zum Ziel, wenn sie sie an einem
  langen Halt aufholen: Der NJ 403 stand mit +24 in Mannheim, obwohl er 28 Minuten in Frankfurt hält und die Bahn +6 meldete.
  (`auskunft.reise_zeiten_stand` 15)

## 0.18.19 (25.12.2026)

- Die Seite Zusammenhänge antwortet: Dem lesenden Benutzer der Datenbank fehlte das Recht an ihrer Tabelle.

## 0.18.18 (25.12.2026)

- Lädt ein Tag am Stück neu, geht nichts mehr verloren, was in dieser Zeit gemeldet wird. Beim letzten Laden fehlte eine solche
  Verspätung sonst für immer in den Fakten.
- Nach einem Fahrplanwechsel bleiben die Zahlen eines offenen Tages stehen, bis die neuen fertig sind, auch wenn die Echtzeit
  gerade nicht lädt. Dasselbe gilt, wenn das Schreiben der Fakten scheitert.
- `/health` wartet nicht mehr auf langsame Abfragen und hält so keine anderen Anfragen auf.

## 0.18.17 (25.12.2026)

- Sammler: Jede Quelle hat ihre eigene größte Antwort (`quellen.<name>.max_antwort_groesse`), bisher galten für alle 2 GiB, mehr
  als der Sammler Speicher hat. `abruf.max_antwort_groesse` gilt für Quellen ohne eigene Grenze und ist jetzt 64 MiB: Wer eigene
  Quellen mit großen Antworten eingetragen hat, setzt dort eine Grenze. Liefert eine Quelle zu viel, pausiert nur sie.
- Umweltdaten: Werte mit einem Datum in der Zukunft kommen nicht mehr in die Tabellen (der 31.12.9999 stand als 28.01.2106 da).

## 0.18.16 (25.12.2026)

- Gleiswechsel zeigen einen berichtigten Tag sofort, statt eine gemerkte Antwort bis zu 24 Stunden weiter zu geben.

## 0.18.15 (25.12.2026)

- Meldungen per Mail für den zweiten Stapel: Der neue Dienst `waechter` meldet Beginn und Ende jeder Störung je einmal, mit dem, was
  los ist und was zu tun ist: stille Quellen, Rückstand, ausgefallene oder neu gestartete Dienste, ClickHouse, volle Platte,
  oepnv.net, nächtliche Läufe. Beim Ausrollen und in einer Wartung (`meldungen.sh pause`) schweigt er. Einschalten mit
  `deploy/zweit/meldungen.sh einrichten`.
- Neu: Abschnitt `[waechter]`, `quellen.<name>.stille_melden` und Kennzahlen für stille Quellen und die nächtlichen Reisezeiten.
  Das Verschicken einer Mail endet nach einer Minute, auch wenn der Mailserver schweigt.
- Prometheus kommt nach einem Neustart der VM wieder von selbst. Das Neuladen in `deploy/monitoring/ausrollen.sh` lief über
  `docker kill`; Docker hielt ihn danach für von Hand angehalten und startete ihn weder beim Booten noch nach einem Absturz.

## 0.18.14 (25.12.2026)

## 0.18.13 (25.12.2026)

- Neuaufbau: Ein Tag wird erst geschrieben, wenn auch die längste Fahrt des Fahrplans vorbei ist (bis 68:55 Stunden). Aufgeholt ist
  der Verarbeiter nur, wenn er gesund ist und jede Quelle zu Ende gelesen hat; dasselbe gilt nach dem Tausch. Geprüft werden alle
  verdichteten Tabellen, auch `ankunft_drittel` und `gleis_tag`.
- `/health` des Verarbeiters nennt jede Quelle mit Rohdaten von Anfang an und in `geprueft`, wann sie zuletzt ohne Fehler zu Ende
  gelesen war. Ein behobener Lesefehler steht dort nicht mehr bis zum nächsten Datensatz.

## 0.18.12 (25.12.2026)

- Ein Tag, der sich nicht laden oder schreiben lässt, hält keinen anderen mehr auf: Er behält seinen Stand, lädt weiter jede
  Minute nach und versucht es in wachsenden Abständen wieder. Steht das Nachladen, nennen `/health` und `/bereit` den Tag, und
  Prometheus warnt. (`auskunft.echtzeit_abschluss_frist`, `auskunft.echtzeit_veraltet_nach`)
- Tage mit langen Fernbussen bleiben offen, bis der letzte angekommen ist; späte Meldungen fehlen nicht mehr. Nach einem
  Neustart gilt der Fahrplan von heute, auch wenn der neueste erst morgen beginnt. (`auskunft.tag_dateien_stand` 9,
  `auskunft.echtzeit_abruf_raster` 5 Sekunden)
- Fällt auch der Ersatz eines Zugs aus, erfährt es, wer am Bahnsteig wartet. Der Vorlauf beginnt nicht mehr mit einer Prognose,
  die nicht galt, und Züge dreier Unternehmen gelten nur als derselbe, wenn jeder Halt nah genug liegt.
  (`auskunft.reise_zeiten_stand` 14)

## 0.18.11 (25.12.2026)

- Gleiswechsel zählen richtig, wenn der Plan der Bahn nachträglich das neue Gleis nennt.
- „Zahlen“ zeigt die Pünktlichkeit am Anfang und Ende einer Fahrt auch dann richtig, wenn die neue Tabelle erst zum Teil gefüllt
  ist oder zwischendurch eine ältere Version lief; betroffene Tage heilen von selbst.
- Leihfahrzeuge verschwinden auch dann von der Karte, wenn ihre Abmeldung verspätet ankommt. Meldet sich ein Anbieter nach einem
  Tag Pause wieder, sind auch seine unbewegten Fahrzeuge sofort zurück.
- Nach dem ersten Start entstehen die neuen Tabellen Tag für Tag nach den laufenden Fakten statt davor, bei 80 Tagen in rund
  18 Minuten; danach erst rechnen die Zusammenhänge.

## 0.18.10 (25.12.2026)

- Umweltdaten, Tabellen von Hand: 23 große Universitäten mit Vorlesungszeit und Studierenden, Besucherzahlen der Messen,
  Verdi-Streiks bei SWEG, regiobus, ÜSTRA und AVG im Oktober und November, das Pokalspiel von Jeddeloh in Oldenburg. Die ISPO
  steht nicht mehr für München da, sie fand in Amsterdam statt. Gestrichene Zeilen verschwinden auch aus der Datenbank. (#72)

## 0.18.9 (25.12.2026)

- Umweltdaten: Ortsprofil je Kreis aus dem Atlas INKAR mit Pkw-Dichte, Haushaltseinkommen, Pendlern, Weg zur nächsten
  Haltestelle und Fahrzeit zum nächsten Fernbahnhof. (#71)

## 0.18.8 (25.12.2026)

- Umweltdaten: Ortsdosisleistung (Gammastrahlung) je Messstelle und Stunde vom Bundesamt für Strahlenschutz, neue Quelle
  `bfs_odl`, ab dem Einschalten. (#71)

## 0.18.7 (25.12.2026)

- Zusammenhänge: Bekommt eine Gemeinde eine andere Wetterstation, rechnen ihre Tage neu, und Zeilen einer älteren Rechnung
  zählen nie mehr mit. Gemeinden wechseln die Station nur noch, wenn eine andere mehr als 2 km näher liegt.

## 0.18.6 (25.12.2026)

- Umweltdaten: Feinstaub, Stickstoffdioxid und Ozon je Station und Stunde vom Umweltbundesamt, neue Quelle `uba_luft`.
  `umwelt-nachtrag.sh` holt die Geschichte seit dem 06.10.2026. (#71)

## 0.18.5 (25.12.2026)

- Umweltdaten: Pollenflug (acht Arten in 27 Gebieten) und UV-Index des DWD, neue Quellen `dwd_pollen` und `dwd_uv`. Beide haben
  kein Archiv und beginnen mit dem Einschalten. (#71)

## 0.18.4 (25.12.2026)

- Zwei Züge mit gleicher Nummer zählen auch dann einzeln, wenn sie an weit entfernten Halten gleichen Namens halten
  („Bahnhof“), und nennt ein zweites Unternehmen denselben Zug mit anderen Zeiten, stimmt die Verspätung.
- Ein neuer Fahrplan, der erst morgen gilt, löst den bisherigen erst morgen ab, und Tage, die er nicht mehr kennt, schließt
  der alte. Zwei Halte mit ergänzter Stadt heißen nie gleich.
- Fakten entstehen nur noch mit Orten: Fehlen die Grenzen der Gemeinden ganz, wartet die Auskunft auf sie, statt Tage mit
  „unbekannt“ abzuschließen. (`auskunft.reise_zeiten_stand` 13)

## 0.18.3 (25.12.2026)

## 0.18.2 (25.12.2026)

- Meldungen, die verspätet oder berichtigt in die Datenbank kommen, fehlen nicht mehr: Jeder offene Tag lädt alle halbe Stunde
  am Stück neu (`auskunft.echtzeit_ganz_takt`), und Fakten schließen eine Fahrt nur mit einem solchen Tag. Damit gleichen die
  Zahlen des Betriebs denen eines Neuaufbaus.
- Fällt ein Zug unterwegs aus, behält er die Halte, an denen er schon war, auch wenn danach noch eine spätere Abfahrt gemeldet
  war. Ein zurückgenommener Ausfall widerspricht einem späteren nicht mehr, und wer am Bahnsteig wartet, hört nichts von einem
  Ausfall, wenn im selben Abruf Ersatz fährt. Der Vorlauf zählt nur Ankündigungen in die Richtung, in die es kam.
  (`auskunft.reise_zeiten_stand` 12)

## 0.18.1 (24.12.2026)

- Zusammenhänge: Heimspiele werden je Haltestelle mit derselben Haltestelle am selben Wochentag verglichen, an Tagen ohne Spiel
  in der Nähe. Ein Tag rechnet erst mit vollständigem Wetter und Spielplan und rechnet neu, wenn Werte berichtigt oder Spiele
  verlegt werden.
- Schnee: Gemeinden bekommen die nächste Station, die noch meldet. Bisher zeigten zwei Drittel auf Stationen, die keinen
  Schnee messen.

## 0.18.0 (24.12.2026)

- MCP-Server für KI-Programme unter `/mcp` und mit `oepnv mcp`: sieben Werkzeuge für dieselben Fragen wie die API, nur lesend
  und mit denselben Grenzen. `/llms.txt` zeigt KI-Programmen den Weg dorthin.

## 0.17.0 (24.12.2026)

- `oepnv`: ein Programm für die Kommandozeile, das alle Fragen der API stellt, etwa `oepnv abfahrten "Köln Hbf"`. Es zeigt
  Tabellen und mit `--json` die ganze Antwort. Eine Datei ohne Abhängigkeiten für Windows, macOS und Linux; der Ablauf
  „oepnv bauen“ hängt sie von Hand gestartet an ein GitHub-Release.

## 0.16.0 (24.12.2026)

- Öffentliche API unter `/api/v1`, ohne Anmeldung und ohne Schlüssel: Halte, Orte, Linien und Züge suchen, Abfahrten jetzt
  oder früher, Pünktlichkeit je Stunde, Wochentag oder Tag, einzelne Fahrten, Reisen von A nach B, Aufzüge, dazu Zeitraum,
  Quellen und Lizenzen. Beschreibung als OpenAPI 3.1 unter `/api/v1/openapi.json`. Fehler sagen, was nicht stimmt und was hilft.
- Grenzen der API je Besucher und für alle zusammen (`[api]`), danach 429 mit `Retry-After`. Reisen der API machen denen der
  Seite Platz. Adressen von Besuchern speichert sie nicht.
- Suche: Absturz behoben, wenn der erste Halt des Fahrplans gemeint war, bevor die Gemeinden geladen sind.

## 0.15.23 (24.12.2026)

- „Zahlen“ antwortet in rund einer statt in 4 bis 9 Sekunden, Gleiswechsel über vier Wochen in unter einer statt in 18, auch
  mit langer Geschichte. Neue Tabellen `ankunft_drittel` und `gleis_tag`; die Auskunft füllt sie nach dem Start selbst.
- Zahlen: Strecke und Pünktlichkeit nach Länge zählen heute auch Fahrten, die noch unterwegs sind. Die größte Verspätung ist
  nicht mehr der Wert 9:06 Stunden, der für alles darüber steht.

## 0.15.22 (24.12.2026)

- Leihräder und Roller, die länger als 24 Stunden still stehen, erscheinen auf der Karte und im Bestand: am 24.12. fehlten
  dadurch 24.000 von 76.000. `editor.leih_rueckblick` steht jetzt auf 14 Tagen; die Karte liest nach dem Start nur noch neue
  Meldungen. Fahrzeuge eines Anbieters, dessen Feed einen Tag schweigt, fallen weg. #151

## 0.15.21 (24.12.2026)

- Ausfälle und Verspätungen von Zügen gehen im laufenden Betrieb nicht mehr verloren, wenn die Bahn sie meldet, bevor der
  Fahrplan des Halts da ist: Am 15.12. betraf das rund 2.800 ausgefallene Halte von 650 Zügen, die als angefahren galten.
  Ein Tag ergibt dieselben Zahlen, gleich in wie vielen Schritten er lädt.
- Ein ausgefallener Halt gibt seine Verspätung nicht weiter, ein Zug behält die Halte, an denen er vor dem Ausfall war, und
  am ersten Halt zählt die Abfahrt. Ausfälle gelten auch, wenn sie unter der anderen Kennung eines doppelt genannten Zugs
  stehen. Eine Fahrt, die DELFI unter neuer Kennung wieder einstellt, wird auch erkannt, wenn ihre Halte nach und nach kommen.
  Tagesdateien und gespeicherte Reisen entstehen einmal neu (`auskunft.tag_dateien_stand` 8, `auskunft.reise_zeiten_stand` 11).

## 0.15.20 (24.12.2026)

- Karte: `/karte/ausfaelle` nennt mit `von`, wie viele Abfahrten an dem Halt in der nächsten Stunde geplant waren. So hebt die
  Karte hervor, wo es auffällt: An den meisten Halten fällt 1 von 20 Abfahrten aus.

## 0.15.19 (24.12.2026)

- Neuaufbau: Der Rückweg nach einem gescheiterten Tausch meldet Erfolg erst, wenn Datenbanken und Ordner nachweislich wieder die
  von vorher sind; sonst sagt er, wie es weitergeht. „Aufgeholt“ prüft den gespeicherten Stand jeder Quelle, und eine Prüfung,
  die selbst scheitert, gilt nicht mehr als bestanden.
- Dasselbe beim Ausrollen, bei der Übernahme des Sammlers (sie wartet jetzt wirklich auf den Wächter) und beim Nachtrag der
  Umweltdaten, der fehlgeschlagene Abrufe als Fehler meldet. Beim ersten Aufbau startet der Verarbeiter vor der Auskunft.

## 0.15.18 (24.12.2026)

- Auskunft: Nach einem neuen Fahrplan wird der alte frei (gut 1 GB). Zwischenspeicher der Karte, der Linien, der Reisen und der
  Stationsnamen hielten ihn fest, jeder Wechsel kam dazu. Auch Anfragen, die beim Wechsel noch rechnen, holen ihn nicht zurück.

## 0.15.17 (24.12.2026)

- 0.15.16 hatte die Änderungen aus 0.15.12 bis 0.15.15 versehentlich wieder entfernt; sie sind zurück.

## 0.15.16 (24.12.2026)

- Radarniederschlag: gespeichert wird jede Rasterzelle mit Regen, nicht mehr nur die mit Halt. Beim Neuaufbau der Geschichte
  ging sonst der Regen an allen Halten verloren, deren Fahrplan noch nicht gelesen war.

## 0.15.15 (24.12.2026)

- Reise: Der erste Zug gilt nicht mehr als verpasst, wenn er laut Meldung eine Minute vor Plan abfuhr und die Quelle nur
  ganze Minuten kennt. Umstiege rechnen wie bisher. (`auskunft.reise_zeiten_stand` 10) #156

- `/karte/tafel` liefert mit `bis` alle Fahrten eines Zeitraums in einer Antwort, etwa eine ganze Stunde. Ohne `bis`
  verdrängen verspätete Fahrten von vorher keine pünktlichen mehr; neues Feld `gekuerzt`. #154
- Die Tafel nennt Züge, die nur einen Teil ihres Wegs fahren: `endet_in` bei Abfahrten, `beginnt_in` bei Ankünften. #155

## 0.15.14 (24.12.2026)

- `/karte/tafel` liefert mit `bis` alle Fahrten eines Zeitraums in einer Antwort, etwa eine ganze Stunde. Ohne `bis`
  verdrängen verspätete Fahrten von vorher keine pünktlichen mehr; neues Feld `gekuerzt`. #154
- Die Tafel nennt Züge, die nur einen Teil ihres Wegs fahren: `endet_in` bei Abfahrten, `beginnt_in` bei Ankünften. #155

## 0.15.13 (24.12.2026)

- Ausrollen ohne Unterbrechung: Der neue Stand der Auskunft startet neben dem laufenden und übernimmt erst, wenn er alles
  geladen hat; wird er nicht bereit, bleibt der bisherige. Reicht der Speicher nicht für beide, sagt `ausrollen.sh` es und
  wechselt wie bisher. ClickHouse, Sammler und Verarbeiter starten nur neu, wenn sich an ihnen etwas geändert hat. Neu:
  `auskunft.oeffentlich_ab` und `editor.fakten_schreiben`.

## 0.15.12 (24.12.2026)

- `/karte/tafel` liefert mit `bis` alle Fahrten eines Zeitraums in einer Antwort, etwa eine ganze Stunde. Ohne `bis`
  verdrängen verspätete Fahrten von vorher keine pünktlichen mehr; neues Feld `gekuerzt`. #154

## 0.15.11 (24.12.2026)

- `klauspost/compress` 1.21: Stufe 19 beim nächtlichen Nachverdichten packt wie bisher. Das neue, viel langsamere
  Ultra-Verfahren der Bibliothek gilt erst ab `rohspeicher.nachverdichten_stufe` 20.

## 0.15.10 (24.12.2026)

## 0.15.9 (24.12.2026)

- Züge mit gleicher Nummer, gleichem Anfang und gleichem Ende, aber anderem Weg zählen wieder einzeln, etwa die ICE über
  Frankfurt und über Hanau.
- Echtzeit alter Tage landet nicht mehr bei einer Fahrt, die im neuen Fahrplan ihre Kennung behalten hat. Ein Halt mit
  ergänzter Stadt fällt nicht mit einem zusammen, der schon so heißt. Übernommene Sollzeiten und ihre Halte kommen immer aus
  derselben Fassung.
- Ein Tag mit vielen zusätzlichen Fahrten lädt wieder: Seit 0.15.7 wurde die Abfrage nach ihren Halten zu lang, und die Echtzeit
  des ganzen Tages fehlte.

## 0.15.8 (24.12.2026)

- Seite „Zusammenhänge“ unter `/zusammenhaenge` mit Titel und Beschreibung; die Sitemap nennt sie, sobald es eine Aussage gibt.

## 0.15.7 (24.12.2026)

- Ausfälle, die der DELFI-Feed nur für die ganze Fahrt nennt, erscheinen jetzt: rund 5.000 Fahrten am Tag, vor allem Straßenbahnen
  und Busse, standen bisher als planmäßig da. Fahrten, die der Feed erst nach ihrer Ankunft herausnimmt oder unter neuer
  Kennung wieder einstellt, bleiben gefahren. Neue Tabelle `echtzeit_fahrt_aenderung`; ältere Tage
  füllt der Neuaufbau. (`auskunft.tag_dateien_stand` 7, `auskunft.reise_zeiten_stand` 9)
- Der Vorlauf einer Störung zählt nur Meldungen, die auch gelten, nicht die eines anderen Laufs.

## 0.15.6 (24.12.2026)

- Karte: Halte in Kacheln (`/karte/halte`), die ganze Linie mit allem, was auf ihr fährt (`/karte/linie`), ausgefallene
  Abfahrten der nächsten Stunde (`/karte/ausfaelle`), Aufzüge außer Betrieb (`/karte/aufzuege`), Baustellen auf Autobahnen
  (`/karte/baustellen/{z}/{x}/{y}`), Leihfahrzeuge (`/karte/leihen`) und der Text einer Warnung (`/karte/warnung`).
  `/karte/konfig` nennt sie unter `ebenen`. Die Tafel nennt je Abfahrt `fahrt` und `linie_seite`.
- Leihfahrzeuge: Autos zählen als Autos (`editor.leih_arten`).

## 0.15.5 (24.12.2026)

- Zahlen eines Tages ändern sich nicht mehr, wenn er abgeschlossen wird, und ein neuer Fahrplan mitten am Tag lässt keine
  Fahrt doppelt stehen oder fehlen: Offene Tage entstehen dann ganz neu. Ein Tag ohne Fahrplan bleibt offen und meldet einen
  Fehler, statt leer als fertig zu gelten. Abgeschlossen heißt er erst mit den verdichteten Tabellen.
- Die Orte der Halte hängen nicht mehr daran, ob das BKG beim Start erreichbar ist: Die Auskunft legt die Grenzen in
  `auskunft.tag_dateien` ab. Ein Neuaufbau ohne Grenzen bricht ab. Tagesdateien entstehen einmal neu
  (`auskunft.tag_dateien_stand` 6).

## 0.15.4 (24.12.2026)

- Suche: Wer „Köln H“ tippt, bekommt zuerst „Köln Hbf“ und dann „Köln Heumarkt“, auch wenn dort mehr Bahnen halten. Das gilt
  in der Suche nach Halten und in der der Karte.

## 0.15.3 (24.12.2026)

- Zusammenhänge: `GET /muster/zusammenhaenge` sagt, wie viel öfter Busse und Bahnen bei Regen, rund um Heimspiele und in den
  Ferien zu spät sind, verglichen mit gleichen Orten, Tageszeiten und Tagen, mit Zahl der Tage und Unsicherheit. Was die
  Regeln nicht erfüllt, fehlt. Rechnet im Verarbeiter, sobald `umwelt.aktiv` an ist.

## 0.15.2 (24.12.2026)

- Umweltdaten: Der zweite Stapel zeichnet Wetter, Pegel, Spielpläne und die übrigen Quellen auf; `umwelt-nachtrag.sh` holt die
  Geschichte seit dem 06.10.2026. In einer leeren Datenbank wartet der Radarniederschlag auf den ersten Fahrplan. (#73)

## 0.15.1 (24.12.2026)

- Fällt nur ein Halt aus, gilt nicht mehr der ganze Zug als ausgefallen, und nimmt die Bahn einen Ausfall zurück, fährt der
  Zug wieder. Endet ein Zug vorzeitig, zählt seine Ankunft dort, und die Tafel zeigt nur die Abfahrt als entfallen. Ausfälle
  gelten auch, wenn zwei Unternehmen denselben Zug nennen. Meldungen ohne passenden Halt verdrängen keine Echtzeit mehr.
  Tagesdateien und gespeicherte Reisen entstehen einmal neu (`auskunft.tag_dateien_stand` 5, `auskunft.reise_zeiten_stand` 8).

## 0.15.0 (24.12.2026)

## 0.14.37 (24.12.2026)

- Zweiter Stapel: `sammler-uebernehmen.sh` nimmt Quellen, die nur er abrief (Umweltdaten), mit in den gemeinsamen Rohspeicher
  und beim Rückweg zurück. Ein schon angehaltener Wächter des bisherigen Stapels bleibt angehalten.
- Neuaufbau der Geschichte: Vorgaben für den freien Speicher seit dem Anhalten von `deploy-auskunft-1` und
  `deploy-strassen-1` (5 Kerne, 8 GB).

## 0.14.36 (24.12.2026)

- Karte: `GET /karte/suche?text=` findet Halte und Linien in ganz Deutschland mit ihrer Lage, auch wo die Karte noch nichts
  geladen hat, dazu ein Fahrzeug der Linie, das gerade fährt (`auskunft.karte_suche_anzahl`). (#84)
- Karte: Die Tafel eines Fahrzeugs nennt mit `linie_seite` den Namen der Linienseite. (#85)
- Karte: Entsteht eine Verspätung zwischen zwei Halten, steht der Zug dort, wo er vermutlich stand, statt den ganzen Abschnitt
  zu schleichen (`beine[].steht`, `auskunft.karte_steht_ab`). (#83)

## 0.14.35 (24.12.2026)

- Neuaufbau der Geschichte: `neuaufbau.sh` prüft jeden Tag, bevor es tauscht (leer, unvollständig, doppelt, falscher Fahrplan,
  verdichtete Tabellen), und schreibt schlechte neu. Die letzten Tage entstehen erst, wenn alle Quellen aufgeholt haben.
  Startet die öffentliche Seite nach dem Tausch nicht, gilt von selbst wieder der Stand davor, auch nach einem harten
  Abbruch (`reparieren`). Tage, die kein Fahrplan abdeckt, nennt das Skript, statt sie leer zu schreiben.
- Neuaufbau: Ersatz für fehlende Sollzeiten (VBN, NAH.SH) nimmt auch die Halte aus dem Fahrplan des Tages.

## 0.14.34 (24.12.2026)

- Reise: Halte mit Komma oder Ziffer im Namen („Düren, Bf“) gelten als Halt, nicht als Adresse. (#138)
- Fernzüge heißen auch so, wie sie auf der Anzeige stehen: Tafel, Reise, Karte, Zugseite, Suche und Listen nennen neben der
  Linie den Zug, „ICE 556“ statt „ICE 19“ (`zug`, in Suche und Listen `anzeige`). Aus „THA“ wird Eurostar.
- Ziele sind lesbar: `ziel_name` schreibt „MG Hbf /Europaplatz“ als „Mönchengladbach Hbf/Europaplatz“ und „Hauptbahnhof“ als
  „Stuttgart Hauptbahnhof“ aus. `richtung` bleibt, wie der Fahrplan sie nennt.
- Reise sagt, wenn sie bei dichtem Takt nur einen Teil der Abfahrten zeigt (`stichprobe`), und je Abfahrt, wie viele bis zur
  nächsten gezeigten noch fahren (`weitere`). Reisezeiten entstehen dafür einmal neu (`auskunft.reise_zeiten_stand` 7).

## 0.14.33 (24.12.2026)

## 0.14.32 (24.12.2026)

- Reise: „Frankfurt“ ist Frankfurt am Main statt Frankfurt (Oder). Heißen mehrere Städte so, gewinnt die mit den meisten
  Fahrten, und `von` und `nach` nennen die anderen unter `auch`, dazu die `gemeinde`. Gleicher Start und gleiches Ziel bekommen
  sofort eine Meldung.
- Reise: Unsinn wie „xyz“ führt nicht mehr zu einem Friseur in Belgien. Namen, die kein Halt sind, gelten nur für Orte in
  Deutschland (`auskunft.photon_laender`), nicht für Läden und Büros, und jedes Wort muss im Treffer stehen.
- Reise: „koeln“ und „muenchen“ finden Köln und München.
- Lage: Sie zählt nur, was bis jetzt geschah. `GET /karte/lage` nennt mit `bis`, wie weit sie zählt, und mit `zukunft`, dass
  ein Zeitpunkt noch kommt; vorher standen dort Verspätungen für später am Tag.
- Neu: `GET /orte/aehnlich?name=Titisee` schlägt Orte vor, wenn es unter einem Namen keinen gibt.
- Die Gemeinde Frankfurt (Oder) heißt auch so (`editor.gemeinde_namen`), nicht nur „Frankfurt“. Das gilt für neu geschriebene
  Tage; ältere zeigen den neuen Namen nach dem Neuschreiben.

## 0.14.31 (24.12.2026)

- Umweltdaten: Die Spielpläne der Saison 2027/28 kommen von selbst dazu, sobald OpenLigaDB sie hat. (#73)

## 0.14.30 (24.12.2026)

## 0.14.29 (24.12.2026)

- Zahlen, Zug und Linie nennen den ersten Tag, von dem es Daten gibt, statt des ganzen Fensters („vom 17. Dezember“ statt „vom
  26. Oktober“). Der Datenstand beginnt am selben Tag; bisher zählten Tage mit, von denen nur der Fahrplan da ist.

## 0.14.28 (24.12.2026)

- Tafel, Karte und Reise zeigen für Tage vor dem letzten Fahrplan wieder die gemeldeten Zeiten: DELFI vergibt jede Woche
  neue Kennungen, darum fehlte dort bei rund zwei Dritteln der Fahrten die Echtzeit. Tagesdateien entstehen einmal neu
  (`auskunft.tag_dateien_stand`). (#19)

## 0.14.27 (24.12.2026)

- Die Version eines Fahrplans hängt an seinem Inhalt, nicht am gepackten ZIP: Ein Neuaufbau aus dem Rohspeicher vergibt
  dieselben Versionen wie der laufende Betrieb. Nach dem Ausrollen liest der Verarbeiter jeden Fahrplan beim nächsten
  Abruf einmal neu ein. (#39)
- Ein Bus mit Zeiten ab 90 Uhr im Fahrplan hält Tage nicht mehr fast vier Tage offen: Fahrten, die erst 48 Stunden nach
  Beginn ihres Betriebstags abfahren, zählen nicht (`auskunft.sollzeit_spaetester_beginn`). (#102)
- Fällt ein Zug an allen Halten aus, steht er auf Tafel und Karte als „ausgefallen“ statt als „Halt entfällt“.

## 0.14.26 (24.12.2026)

- Die vorläufigen Fakten des laufenden Tages brauchen beim Schreiben rund 200 MB weniger Arbeitsspeicher.
- Aufzüge: Der Link eines Bahnhofs führt auf seine Seite, auch wenn die Bahn ihn anders schreibt als der Fahrplan („Mainz
  Hbf“, „Mainz, Hauptbahnhof“). Tafel, Filter und Umstiege verstehen beide Schreibweisen. (#87)
- `/erkunden/orte` nennt keine unbekannten Orte mehr, und Essen heißt „Essen“ statt „Essen (Kreisfreie Stadt Essen)“; nur
  die Namensvettern tragen ihren Kreis. (#88)

## 0.14.25 (24.12.2026)

- Seiten eines Zugs und einer Linie laden in rund einer statt in 10 bis 23 Sekunden: Die Abfragen lesen nur noch die Zeilen
  der Linie statt aller Fahrten des Zeitraums.
- Suche: Züge erscheinen nur noch, wenn ein Wort im Zug selbst steht. „Köln Hbf“ findet keine Straßenbahnfahrten mit
  Betriebsnummern mehr, „ICE Fulda“ weiter die ICE in Fulda. Die Suche nach Zügen braucht so rund eine statt 2 bis 12 Sekunden.
- Suche ohne Umlaute: „koeln“ und „muenchen“ finden Köln und München.
- `POST /erkunden/verbindungen` liefert mit `nur_linien: true` nur die Linien eines Halts mit ihren Werten, ohne Laufwege, in
  Bruchteilen einer Sekunde statt 4 bis 10.
- Nach einem Neustart zählt die Auskunft `/start/zahlen` und die Gleiswechsel von heute selbst vorab; alle Besucher warten
  auf dieselbe Rechnung, statt jeder auf eine eigene.

## 0.14.24 (24.12.2026)

- Reise: Eine Rechnung kann die Seite nicht mehr anhalten. Gestern und heute bleiben im Speicher, auch wenn eine Reise über
  viele Tage rechnet; bisher luden Karte und Tafel sie danach jedes Mal 10 bis 17 s neu. Wer die Seite verlässt, beendet
  seine Rechnung nach zehn Sekunden (`auskunft.reise_zeiten_verlassen`), eine einzelne Reise sofort. Einzelne Reisen
  rechnen nacheinander (`auskunft.reise_einzeln_gleichzeitig`), und während ein neuer Fahrplan lädt, rechnet keine.
- Reise: schneller, bei gleichem Ergebnis. Köln Hbf → Bonn Hbf über sieben Tage braucht 1,5 statt 9,8 s: Die Tage rechnen der
  Reihe nach, das Netz reicht nur so weit wie nötig, und Tagesdateien lesen sich in einem Drittel der Zeit.
- Zweiter Stapel: neun statt vier Tage im Speicher (`auskunft.tage_im_speicher`), sieben davon vorab geladen.

## 0.14.23 (24.12.2026)

- `/aufzuege` ist eine Seite wie die anderen: Neu laden und geteilte Links öffnen sie, mit eigenem Titel. Die Sitemap
  nennt sie und die Karte.
- Karte: „Zu meinem Standort“ darf den Browser nach dem Standort fragen (`Permissions-Policy: geolocation=(self)`).
- Fehlermeldungen sagen Besuchern, was sie tun können, statt Einstellungen, das Log oder die Kennung des Fahrplans zu
  nennen. Die Ursache steht im Log der Auskunft.

## 0.14.22 (24.12.2026)

- Ausgefallene Regionalzüge und S-Bahnen stehen auf der Tafel und in den Auswertungen als ausgefallen. Bisher kannte die
  Seite von rund 700 ganz gestrichenen Fahrten am Tag fast keine: Der Feed von DELFI meldet Ausfälle kaum, und die Angaben
  der Deutschen Bahn je Bahnhof (IRIS) galten nur für den Fernverkehr ohne andere Quelle. Jetzt ergänzen sie jede Quelle,
  auch bei großen Verspätungen (`auskunft.iris_echtzeit_klassen`, `iris_echtzeit_kategorien`).

## 0.14.21 (24.12.2026)

- Ulm erscheint nicht mehr unpünktlicher, als es war: Meldet ein Feed unter einer Fahrt auch die Zeiten der Bahn davor oder
  danach, zählen sie nicht mehr. Bei den Stadtwerken Ulm waren am 14. und 15.12. damit 89 statt 78 % der Halte pünktlich.
  Reisezeiten entstehen einmal neu (`auskunft.reise_zeiten_stand` 6). (#108)

## 0.14.20 (24.12.2026)

- Große Bahnhöfe sind vollständig: Zu „Frankfurt (Main) Hauptbahnhof“ gehören jetzt auch die S-Bahnen im Tiefbahnhof, zu
  „Köln Hbf“ die Stadtbahnen an Dom und Breslauer Platz, auf der Tafel und in den Zahlen (`auskunft.bahnhof_umkreis`).
- Gleichnamige Halte verschiedener Städte zählen in den Auswertungen getrennt: Aus „Marienplatz“ werden „Marienplatz
  (München)“, „Marienplatz (Stuttgart)“ und „Marienplatz (Ingolstadt)“. Namen, die ihre Stadt schon nennen oder nur
  einmal vorkommen, bleiben. Alte Links auf „Marienplatz“ zeigen weiter alle Städte. Gilt für Tage, die ab dieser Version
  geschrieben werden. (#69)

## 0.14.19 (24.12.2026)

- Fahrten, die der Fahrplan unter zwei Unternehmen nennt, zählen nur noch einmal, etwa der RE1 der ODEG (rund 4.000 am Tag);
  auf Tafel und Karte stehen sie auch nur einmal (`auskunft.doppelte_fahrten_meter`). (#78)
- Verkehrsunternehmen heißen überall gleich: Zählnummern („vlexx1“) und Unterstriche fallen weg, bekannte Kennungen
  werden zum Unternehmen („AKMasten“ → Autokraft Kiel GmbH), Platzhalter wie „Bus8“ stehen als „unbekannt“
  (`editor.betreiber_namen`, neu `editor.betreiber_unbekannt`). Linien zeigen die neuen Namen ab dem Neuschreiben der
  Tage. (#90)

## 0.14.18 (24.12.2026)

- Zweiter Stapel: `deploy/zweit/neuaufbau.sh` baut die ganze Geschichte in einer zweiten Datenbank neben der laufenden auf,
  schreibt die Fakten jedes Tages mit dem Fahrplan, der damals galt, und tauscht die Datenbanken mit Rückweg.
- Auskunft: `auskunft.fahrplan_stand` rechnet mit dem Fahrplan eines vergangenen Tages, `editor.bis_tag` begrenzt die
  geschriebenen Tage; beide für den Neuaufbau.

## 0.14.17 (24.12.2026)

- Zweiter Stapel: `deploy/zweit/sammler-uebernehmen.sh` lässt seinen Sammler alle Quellen im Rohspeicher des bisherigen
  Stapels weiter aufzeichnen, prüft frische Antworten und kehrt sonst von selbst zurück. `gleise` und `strassen` stehen
  in `compose.yml` bereit. Reihenfolge der Ablösung in `docs/betrieb.md`. Auf dem Server ist noch nichts umgestellt.

## 0.14.16 (24.12.2026)

- „Heute“ in Erkunden, Eigene Frage, Zahlen und auf den Ortsseiten liegt nur noch Minuten hinter der Tafel, bisher
  mindestens drei Stunden: Fahrten, die noch unterwegs sind oder gerade ankamen, zählen vorläufig mit, bis sie endgültig
  feststehen. Der Faktenschreiber läuft dafür alle 5 statt 10 Minuten (`editor.schreibtakt`). (#41)

## 0.14.15 (24.12.2026)

- VM: `deploy/vm/ssh-anwenden.sh` übernimmt Einstellungen von SSH mit einem Rückweg, der von selbst greift: Gelingt danach
  keine neue Anmeldung mit sudo, gilt nach drei Minuten wieder die bisherige Datei. `sshd-oepnv.conf` verbietet die
  Anmeldung als root (#58), `docker-daemon.json` hält Container am Leben, wenn der Docker-Daemon neu startet (#60).

## 0.14.14 (24.12.2026)

- Sammler: Der nächtliche Lauf packt und prüft Datensätze Stück für Stück, statt sie mehrfach ganz zu entpacken. Mit der
  NeTEx-Datei von OpenStation (300 MB) sinkt sein Speicher von 1,3 GiB auf 0,1 GiB, bei gleichem Ergebnis und gleicher
  Dauer (#28).

## 0.14.13 (24.12.2026)

- Zweiter Stapel: `ausrollen.sh` und `zurueck.sh` starten die Go-Dienste über die ID des Abbilds
  (`/opt/oepnv-zweit/abbild.env`) statt über das Tag `oepnv-zweit:aktuell` (#61). Geänderte Einstellungen von ClickHouse
  erstellen deren Container beim Ausrollen neu; bisher galten sie erst nach einem Neustart von Hand.

## 0.14.12 (24.12.2026)

- Fahrzeugkarte: Neue Dateien der Dienste `gleise` und `strassen` gelten nach höchstens `auskunft.karte_gleise_pruefen`
  (1 min), ohne Neustart der Auskunft (#92).

## 0.14.11 (24.12.2026)

- Dienste `gleise` und `strassen`: Ob es etwas zu tun gibt, entscheiden sie jetzt am Kopf der gespeicherten Dateien. Bisher
  lud `strassen` dafür alle sechs Stunden das ganze Straßennetz (6 bis 8 GB); auf der VM ging dabei der Speicher aus, und
  der Kernel beendete andere Dienste. Nach jeder Runde geben sie ihren Speicher zurück. Ältere Netzdateien gelten weiter
  und bekommen den Kopf bei der ersten Runde.

## 0.14.10 (24.12.2026)

- oepnv.net fällt nicht mehr mehrmals am Tag für bis zu eine Minute aus. Im zweiten Stapel rechnet die Auskunft einen Tag
  einer Reise zugleich statt zwei und hat 5 statt 4 GiB: Der Kernel beendete sie jede Nacht beim Ergänzen der gefragten
  Strecken. `auskunft` und `clickhouse` gehen bei knappem Speicher und knapper CPU jetzt vor, seit sie die öffentliche
  Seite sind.
- Zweiter Stapel: Auch `system.query_metric_log` bleibt in kompakten Teilen. Die Merges dieser Tabelle zählten bis zu
  3,4 GiB und brachen weiter Abfragen ab (#97).

## 0.14.9 (19.12.2026)

- Die Karte auf oepnv.net zeigt wieder Straßen und Orte: Der Eingang holt den Kartengrund beim Dienst hinter
  next.oepnv.net, solange sein eigener Container den Ordner nicht eingebunden hat. Der Eingang prüft den Weg nach
  jedem Neuladen.

## 0.14.8 (19.12.2026)

- oepnv.net zeigt die neue Oberfläche aus dem zweiten Stapel: Der allgemeine Weg im Eingang führt zu dessen Auskunft
  (`oepnv-zweit-auskunft-1:8083`), `pruefung.txt` verlangt die Fahrzeugkarte in `/karte/konfig`. Der zweite Stapel
  sucht Adressen über Photon, zeigt NINA-Warnungen und sperrt Länder wie der bisherige. Rückweg:
  `bash deploy/anmeldung/eingang-neu-laden.sh --zurueck`.

## 0.14.7 (19.12.2026)

- Eingang: `eingang-neu-laden.sh` prüft nach dem Neuladen auch die Wege aus `deploy/proxy/pruefung.txt` (Weg und Text
  der Antwort). Mit `WAECHTER_STUNDEN` wacht danach eine systemd-Einheit und setzt nach drei Fehlern in Folge von selbst
  den Stand davor ein; `--zurueck` tut das von Hand.
- Zweiter Stapel: `editor.ab_tag` entfällt, die Fakten beginnen wie beim laufenden Stapel am 06.10.2026. Ablauf des
  Neuaufbaus und des Umschaltens der öffentlichen Seite in `docs/betrieb.md`.

## 0.14.6 (19.12.2026)

- Verarbeiter: Die Änderungserkennung braucht nur noch rund ein Drittel des Speichers. GTFS-RT und IRIS merken sich Schlüssel
  als 64-Bit-Hash statt als Text; zwei Tage von vier Echtzeitquellen brauchen lebend 0,6 statt 1,6 GiB, der größte
  Heap sinkt von 3,4 auf 1,4 GiB. Sicherungen haben Fassung 2; ältere gelten nicht, der erste Start danach wärmt einmal
  wie früher auf.
- Verarbeiter: Die Sicherung der Erkennung folgt auch den Daten (`verarbeiter.gedaechtnis_daten`, Vorgabe 2 h). Beim
  Aufholen lag sie bis zu einem Tag zurück, und ein Neustart spielte alles nach; jetzt höchstens zwei Stunden, ein
  Neustart dauert 80 s statt 20 min. Sicherungen werden nacheinander geladen.
- Verarbeiter: `/health` meldet 503, wenn er dreimal startet, ohne einen Stand zu sichern (`neustarts.json` im Ordner
  der Sicherungen), und wenn eine Quelle bei Rückstand seit `verarbeiter.ohne_fortschritt` (15 min) nichts sichert.
  Neue Kennzahl `fahrtenschreiber_verarbeitet_probleme`.
- Statusseite: Ein Dienst, der in 30 Minuten mindestens dreimal startet, macht seinen Teil zum Ausfall. Prometheus warnt
  bei Neustarts, bei Speichertod eines Containers und bei Problemen des Verarbeiters (`deploy/monitoring/prometheus/regeln.yml`).
- Zweiter Stapel: Verarbeiter mit 4,5 GiB und `GOMEMLIMIT` 3500 MiB, gemessen. `dc` in `lib.sh` gibt
  `/opt/oepnv-zweit/.env` an compose; bisher setzte jedes `dc up` die Vorgaben aus `compose.yml` statt der Werte dort.

## 0.14.5 (19.12.2026)

- Zweiter Stapel: ClickHouse bricht kein Einfügen mehr ab, weil `system.metric_log` breite Teile zusammenführen will
  (#97). Ein solcher Merge zählte rund 3,7 GiB Schreibpuffer für 1.435 Spalten, scheiterte an der Grenze und begann
  sofort neu; das war die Ursache der Abweisungen seit dem 18.12. `deploy/zweit/clickhouse/systemprotokolle.xml` hält
  `metric_log` in kompakten Teilen; ohne Neustart gilt das mit einem `ALTER TABLE … MODIFY SETTING` (docs/betrieb.md).

## 0.14.4 (19.12.2026)

- Zweiter Stapel: ClickHouse weist kein Einfügen mehr ab, weil freigegebener Speicher doppelt zählte (#97). Sie misst
  ihren Speicher über die cgroup, gibt freie Seiten ab 5 % der Grenze zurück und hat 4 GiB in einem Container von
  5 GiB (`ZWEIT_CLICKHOUSE_SPEICHER`), je Abfrage 1,5 GB.
- `deploy/zweit/vergleich.sh` vergleicht große Tabellen je Stunde oder in Scheiben, wiederholt Abfragen nach einem
  Speicherfehler, nennt doppelte Zeilen und Zeilen nur einer Seite und markiert Fakten als vorläufig, bis beide Seiten
  den Tag abgeschlossen haben. Ein Teillauf ersetzt in `zusammenfassung.tsv` nur seine Zeilen (#103).
- `/muster/anlagen` ordnet gleich beschriebene Aufzüge nach ihrer Nummer statt zufällig.

## 0.14.3 (19.12.2026)

- Verarbeiter: Ein Schreibfehler schreibt keine Zeile mehr doppelt. Dieselben Zeilen gehen nach `verarbeiter.warten`
  noch einmal hinaus, statt dass die Quelle beim gesicherten Stand neu beginnt und schon geschriebene Tabellen
  wiederholt (#98).
- Verarbeiter: Ein Neustart schreibt nichts Unverändertes mehr. Die Änderungserkennung jeder Quelle liegt alle
  `verarbeiter.gedaechtnis_abstand` (Vorgabe 30 min) in `verarbeiter.gedaechtnis_pfad` (Vorgabe leer: aus); beim
  Start spielt der Verarbeiter die Antworten seit der Sicherung ohne Schreiben nach (#99). Der zweite Stapel sichert
  nach `/daten/oepnv/zweit/verarbeiter`.

## 0.14.2 (19.12.2026)

- Echtzeit verspäteter Züge bleibt, wenn der DELFI-Feed kurz eine alte Prognose wiederholt. Ein Halt gilt erst als
  passiert, wenn der nächste Abruf der Fahrt ihn bestätigt; vorher hielt die Regel gegen einen anderen Lauf (0.5.4)
  etwa den RE1 26857 am 18.12. für einen anderen Lauf und zeigte Köln Hbf mit +36 statt +43 Minuten (#100).
  `auskunft.reise_zeiten_stand` 4 → 5; geschriebene Fakten ändern sich mit `fakten-neu`.
- Zwei Wetterwarnungen gleicher Schwere: `wetter_ereignis` nennt die, die früher begann, dann die im Alphabet erste,
  statt der, die ClickHouse zuerst liefert (#101).

## 0.14.1 (19.12.2026)

- Zweiter Stapel: Die Auskunft liest ihre Streckendateien aus dem eigenen Ordner `/daten/oepnv/zweit/gleise/` statt aus
  dem des laufenden Stapels (dessen Dienste schreiben das alte Format). `ausrollen.sh` legt den Ordner an.

## 0.14.0 (18.12.2026)

- Fahrzeugkarte: Busse fahren auf getrennten Fahrbahnen auf ihrer eigenen und halten Einbahnstraßen ein. Der Dienst
  `strassen` legt jede Richtung eines Paars für sich (Bahnsteige dieser Richtung, `oneway`, Kreisverkehre, Autobahnen)
  und speichert den Rückweg, wo er abweicht. Streckendateien haben `fassung` 4; das Straßennetz hat Fassung 3 und wird
  einmal neu aus dem Auszug gebaut (das Gleisnetz bleibt). Die Auskunft nimmt je Richtung den eigenen Verlauf.

## 0.13.0 (18.12.2026)

- Fahrzeugkarte: Fahrzeuge bleiben bis Zoom 17 auf der gezeichneten Straße und dem Gleis, auch in Kurven und
  Kreisverkehren. Die feinste Stufe der Verläufe ist auf 1 m statt 5 m (Straßen) und 10 m (Gleise) vereinfacht
  (`strassen.toleranzen` und `gleise.toleranzen`, Vorgabe `[1, 30]` und `[1, 100, 500]`).
- `tempo` enthält die engen Kurven: Busse biegen mit rund 15 km/h ab und fahren mit 15 bis 18 km/h durch einen
  Kreisverkehr, Straßenbahnen nehmen eine Kurve mit 25 m mit 16 km/h. Die Dienste `gleise` und `strassen` lesen die
  Kurven aus dem vollen Verlauf; Streckendateien haben jetzt `fassung` 3, ältere legen sie einmal neu. Das gespeicherte
  Netz bleibt gültig.

## 0.12.0 (18.12.2026)

- Fahrzeugkarte: Jeder Verlauf in `/karte/fahrzeuge` und `/karte/fahrzeug` nennt unter `tempo` die erlaubte
  Geschwindigkeit entlang des Wegs (Meter und km/h im Wechsel). Die Seite fährt damit langsam durch Tempo-30-Zonen und
  schnell auf freier Strecke, mit Anfahren und Bremsen je Fahrzeugart.
- Dienste `gleise` und `strassen`: Jede Kante trägt die Geschwindigkeit aus `maxspeed` von OpenStreetMap (sonst die
  Vorgabe in Deutschland; Busse höchstens 80, auf der Autobahn 100, Straßenbahngleise höchstens 70), jede Strecke ein
  Feld `tempo`. Gespeicherte Netze ohne Tempo werden einmal neu aus den Auszügen gelesen, alle Strecken neu gelegt.
- `gleise -fahrplan <Datei>.fsplan` nimmt die Abschnitte aus der Fahrplandatei statt aus ClickHouse, damit die Dateien
  auch abseits des Servers entstehen können.

## 0.11.2 (17.12.2026)

- Kartengrund für `/karte`: Vektorkacheln von Deutschland (Land, Wasser, Wald, Straßen, Gleise, Grenzen, Namen) aus
  der Protomaps-Basemap als eine PMTiles-Datei unter `/daten/oepnv/karte/kartengrund`, einmal im Monat neu geholt
  (`deploy/karte`, Timer `oepnv-kartengrund`). next.oepnv.net liefert sie unter `/kartengrund/` mit Range-Anfragen
  aus; der Eingang ist für die Zeit nach dem Wechsel vorbereitet (`deploy/proxy`, nicht angewandt).
- next.oepnv.net packt Skripte, Stile und Seiten mit zstd oder gzip (bisher kamen sie ungepackt, ein Drittel der Bytes).
- Die Auskunft liefert `.pbf` (Glyphen der Karte) als `application/x-protobuf` und gepackt aus.

## 0.11.1 (17.12.2026)

- next.oepnv.net: Die Seite `/erkunden` kommt aus dem Ordner der Oberfläche. Sie ging an die Auskunft, deren
  `index.html` zu einem anderen Stand der Oberfläche gehört, und blieb weiß. `deploy/next/ausrollen.sh` prüft das
  für jede Seite.

## 0.11.0 (17.12.2026)

- Fahrzeugkarte: `GET /karte/fahrzeuge/{z}/{x}/{y}` liefert jedes Fahrzeug, das gerade fährt, in einer Kachel mit den
  Abschnitten bis mindestens zwei Takte weiter (Halte, geplante und erwartete Zeiten, Verlauf auf Gleis oder Straße als
  Polyline); `GET /karte/fahrzeug?id=` eine Fahrt mit allen Halten und ihrem ganzen Verlauf. Alle 30 s
  (`auskunft.karte_fahrzeuge_takt`) entsteht ein Stand für ganz Deutschland aus Fahrplan und Echtzeit im Speicher, an
  der Uhr ausgerichtet; jede Antwort gilt genau bis zum nächsten Stand (`Cache-Control: max-age` bis dahin). Stufen
  nach Zoom (`auskunft.karte_fahrzeuge_stufen`): ganz Deutschland nur Fern- und Regionalzüge, ab Zoom 8 alle Bahnen,
  ab Zoom 11 auch Busse; was eine Stufe nicht einzeln zeigt, kommt als Zahl je Zelle. `/karte/konfig` nennt Takt und
  Stufen unter `fahrzeuge`. Neue Metriken `fahrtenschreiber_fahrzeug_stand_sekunden`, `fahrtenschreiber_fahrzeuge_im_stand`.

## 0.10.0 (17.12.2026)

- `GET /muster/zahlen`: je Gattung die geplante Strecke (`km_geplant`, `km_gefahren` ohne Ausfälle, Länge einer Fahrt im
  Mittel und Median, Abstand der Halte, Reisegeschwindigkeit laut Plan, Anteil entlang Gleis oder Straße gemessen),
  dazu `laengen_stufen` (Pünktlichkeit nach Länge der Fahrt, `editor.zahlen_strecke_stufen_km`) und `drittel`
  (Pünktlichkeit an Anfang, Mitte und Ende der Fahrt). Die Länge jeder Fahrt rechnet die Auskunft einmal je
  Fahrplanversion aus den Streckendateien von Gleisen und Straßen, sonst als Luftlinie.

## 0.9.2 (17.12.2026)

- Tests: Der Test von Erkunden löscht keine Bautabellen der Verdichtung mehr. Liefen `internal/abfrage` und
  `internal/datenbank` gleichzeitig gegen dieselbe Testdatenbank, schlug `TestVerdichtungInRunden` zeitweise fehl
  (lokal 2 von 6 Läufen).

## 0.9.1 (17.12.2026)

## 0.9.0 (17.12.2026)

- Die Seiten `/zug/<Name>`, `/linie/<Name>` und `/karte` der Oberfläche bekommen `index.html` mit eigenem Titel,
  Beschreibung und Kanon; `/karte` leitete auf die Startseite. Die Sitemap schreibt Orte wie ihren Kanon
  (`Frankfurt%20(Oder)` statt `Frankfurt%20%28Oder%29`).

## 0.8.2 (17.12.2026)

## 0.8.1 (17.12.2026)

- Umweltdaten, weitere Quellen (aus): Sichtweite je Station und Stunde (`dwd_sicht`), Netzlast und Erzeugung aus Wind
  und Sonne (`smard`, neue Art `smard`), Ortsprofil je Gemeinde aus dem Gemeindeverzeichnis (`destatis_gemeinden`) und
  dem Deprivationsindex des RKI (`rki_gisd`). `docs/betrieb.md` nennt je Form eine Abfrage, die sie mit `ankunft`
  verbindet, mit Ergebnis auf echten Daten, und Platz und Abrufe je Quelle.
- WarnWetter: die Datei eines Tages erscheint erst zwei Tage später (`verzug` 48 h 15 min statt 24 h 15 min); eine
  leere Datei des DWD schreibt keine Meldungen statt in die Quarantäne zu gehen. Phänologie holt die Stationsliste vor
  den Meldungen, damit jedes Ereignis seinen Ort hat.
- `nachtrag` holt Dateien ohne Zeit im Namen (etwa „recent“ des DWD) wieder, wenn sie vor dem Tag nach `-bis`
  abgerufen wurden; so schließt ein späterer Nachtrag die Tage bis zum Einschalten.

## 0.8.0 (17.12.2026)

- Neu: `GET /zug` und `GET /linie` für die Seiten eines Zugs und einer Linie: je Tag Pünktlichkeit, Ausfälle und
  Verspätung am Ziel, je Halt in der Reihenfolge der Fahrt mittlere und 90-%-Verspätung, Zuwachs seit dem vorigen
  Halt, Pünktlichkeit und Ausfälle. Ohne Zeitraum die letzten `editor.zug_tage` (28) Tage bis gestern.

## 0.7.0 (17.12.2026)

- `/muster/anlagen` nennt für Aufzüge und Rolltreppen, die am Ende des Zeitraums stehen, den Beginn des laufenden
  Ausfalls (`seit`, `seit_beginn`), wie `/muster/anlagen/lage`.

## 0.6.1 (17.12.2026)

- Ortssuche: Schreibweisen aus `editor.suche_gleich` zählen in der Reihenfolge wie der Text selbst, und die Vorgabe
  kennt verbreitete Kurzformen großer Städte („Kölle“, „FFM“, „HH“, „MUC“, „Ddorf“, „KA“). „Kölle“ findet Köln vor
  Kölleda. Die Reise findet Halte auch über ihre Gemeinde: „Stuttgart Hbf“ und „Stuttgart“ führen zum Stuttgarter
  Hauptbahnhof, den der VVS nur „Hauptbahnhof“ nennt, statt zu „Stadtwerke Stuttgart“.

## 0.6.0 (17.12.2026)

- `POST /muster/gleiswechsel`, `/muster/ursachen` und `/muster/entstehung` nehmen `stunden` (1 bis 48) wie Erkunden:
  die letzten Stunden bis jetzt statt ganzer Tage. Gleiswechsel nennt dann je Stunde den Tag. Andere Muster lehnen
  `stunden` mit einer Meldung ab (#48).

## 0.5.4 (17.12.2026)

- Echtzeit: Angaben eines anderen Laufs unter derselben Fahrt zählen nicht mehr. Der DELFI-Feed meldet für SWU Ulm nach
  dem Ende einer Fahrt die Zeiten des nächsten Laufs unter derselben trip_id; Ulm zeigte darum rund 40 % Pünktlichkeit
  (Linie 4 immer einen Takt „zu spät“). Auf der Aufnahme vom 14.12.2026: SWU 37 → 79 %, ganz Deutschland 91,1 →
  91,8 %. Gilt für Fakten, Tafel, Karte und Reise; schon geschriebene Fakten ändern sich mit `fakten-neu`.
  `auskunft.reise_zeiten_stand` steht auf 4.

## 0.5.3 (17.12.2026)

- Die Pünktlichkeit einer Frage (Editor, Vorschaubilder, Teilen) wartet wie jede andere Abfrage bis zu
  `editor.warten` auf einen freien Platz, statt sofort 503 „zu viele Abfragen“ zu melden. Mit zwei Plätzen belegten
  die Orte eines Vorschaubilds beide und die Pünktlichkeit daneben scheiterte (#45, der Test schlug in CI zeitweise fehl).

## 0.5.2 (17.12.2026)

- Umweltdaten: neue Quellen für Pegelonline, DWD-Stationen im 10-Minuten-Takt, Schneehöhe, Radarniederschlag
  (RADOLAN), WarnWetter-Meldungen, Laubfall, Fußballspiele (OpenLigaDB mit Stadien aus Wikidata) und RKI (Abwasser,
  Grippe, Atemwegserkrankungen), alle per Vorgabe aus. Neue Tabellen `umwelt_*` in wenigen Formen (Punktreihe,
  Flächenreihe, Tageskalender, Ereignis, Profil) mit Bezug über AGS und Zeit; Umweltlauf im Verarbeiter
  (`umwelt.aktiv`) mit Kalender, Tageslicht je Kreis, nächstem Messort je Gemeinde und Tabellen von Hand (Streiks,
  Messen, Konzerte, Semester). Beschreibung: `docs/betrieb.md`, „Umweltdaten“.
- Neuer Befehl `nachtrag`: holt die Geschichte einer Quelle einmalig und gedrosselt nach `<quelle>.nachtrag`.
- Quellen können nach festen Uhrzeiten laufen (`uhrzeiten`, `wochentage`, `monate`); neue Arten `zeitreihe` und
  `pegelonline`; eine `vorlage` holt Adressen ohne `{schluessel}` einmal je Takt.
- Der Verarbeiter liest weitere Rohspeicher nur lesend (`verarbeiter.weitere_rohspeicher`); der zweite Stapel bindet
  dafür seinen eigenen unter `/daten/eigen` ein.

## 0.5.1 (17.12.2026)

- Vorschaubilder (`/vorschau.png`, `/vorschau/ort/…`, `/teilen/{z}/vorschau.png`) und Teilen-Seiten scheiterten
  zeitweise mit 503 „zu viele Abfragen“, obwohl Plätze frei waren: Die Pünktlichkeit belegte einen zweiten Platz,
  während der äußere schon einen hielt. Jetzt belegen beide Abfragen nur ihre eigenen Plätze (#45).

## 0.5.0 (17.12.2026)

- Öffentliche Statusseite unter status.oepnv.net (`cmd/statusseite`, `deploy/status`): ob die Seite antwortet, ob die
  Quellen ankommen, ob die Verarbeitung nachkommt und ob die Zahlen aktuell sind, je Teil 90 Tage als Reihe von Tagen
  und die Störungen daraus; `GET /status.json` mit demselben Stand. Liest nur Prometheus, im Takt, nie je Besucher.
- Überwachung: Blackbox-Exporter ruft https://oepnv.net/ alle 30 s von außen ab (Job `seite`).
- Härtung der VM (`deploy/vm`): Firewall für die Ports 8083 und 8090 mit einem Rückweg, der von selbst greift; SSH ohne
  X11 und mit weniger Versuchen; Journal höchstens 500 MB; next, cAdvisor und Beszel ohne neue Rechte.
- next.oepnv.net setzt `%%KANON%%` und `%%BILD%%` der neuen Oberfläche.

## 0.4.0 (17.12.2026)

- `/reise/zeiten`: Jede Fahrt nennt die Fahrten ihres Plans als `abschnitte` (Linie, Von, Nach, Soll und Ist, Ausfall)
  und mit `gerissen` den Halt `riss`, an dem der Plan riss; die Seite kann eine Verbindung mit Umstieg so Schritt für
  Schritt zeigen. Fuhr der Reisende mit einem Verkehrsmittel ohne Echtzeit, ist der Ausgang unbekannt
  (`ohne_echtzeit: true`, `ist_min: null`) statt pünktlich. `auskunft.reise_zeiten_stand` steht auf 3; gespeicherte
  Ergebnisse werden neu gerechnet.

## 0.3.28 (17.12.2026)

- `/karte/anschluesse`: `haeufig` und `wacklig` stehen bei gleicher Anfrage in gleicher Reihenfolge; Gleichstände
  ordnet das Paar (Von, Herkunft, Nach, Ziel). Vorher hing die Reihenfolge an einer Map (#27).

## 0.3.27 (17.12.2026)

- Der nächtliche Lauf des Sammlers packt ein Segment nur noch auf `rohspeicher.nachverdichten_stufe` neu, wenn eine
  Probe mindestens `rohspeicher.nachverdichten_mindestens_prozent` (Vorgabe 10) spart; sonst bleibt es, wie es
  aufgezeichnet wurde. Am 16.12.2026 hätte das iris (6 % für 71 min), gbfs_de (5 % für 9 min) und callabike
  ausgelassen: Nachverdichten rund 5 statt 86 min auf einem Kern, rund 53 MB am Tag mehr auf der Platte.
- Der nächtliche Lauf endet spätestens nach `rohspeicher.nachtlauf_hoechstens` (Vorgabe 1h30m); der Rest folgt in der
  nächsten Nacht. Neue Metriken `fahrtenschreiber_nachtlauf_*`: Dauer, Abbruch, Segmente, Arbeitszeit und gesparte
  Bytes je Quelle.

## 0.3.26 (17.12.2026)

- „Heute“ als die letzten 24 Stunden: `/erkunden/pivot`, `/erkunden/orte` und `/erkunden/abfrage` nehmen `stunden` (1 bis
  48) statt `von`/`bis`, der Verlauf kommt dann je Stunde; `/erkunden/verzeichnis` nennt `stunden_max`.

## 0.3.25 (17.12.2026)

- Die Seiten `/lage`, `/erkunden` und `/abfrage` der Oberfläche bekommen `index.html` (`/erkunden` leitete auf `/`
  weiter). Teilen-Links mit anderen Filtern als einem Ort führen nach `/erkunden` mit den Filtern als lesbaren
  Parametern statt auf die Startseite. Die Sitemap nennt alle Seiten und die 100 Gemeinden mit den meisten Halten
  (`editor.sitemap_orte`).
- `index.html` bekommt je Adresse Titel, Beschreibung, kanonische Adresse (`%%KANON%%`) und Vorschaubild (`%%BILD%%`) für
  Suchmaschinen und Link-Vorschauen; neu dafür `/vorschau/ort/<Name>.png` und `/vorschau.png?tag=`. Teilen-Links und
  Kanon nutzen dieselbe Form der Adresse wie die Oberfläche.

## 0.3.24 (17.12.2026)

- `/karte/lage` liefert immer `summe` (Ankünfte, Ausfälle, Ankünfte mit Echtzeit, mittlere Verspätung, Halte,
  Abschnitte) über den ganzen Rahmen und Objekte nur mit `rahmen`; ohne Rahmen nur die Summe für ganz Deutschland
  (240 Byte statt 11,9 MB). Mit Rahmen rechnet die Auskunft nur die Fahrten, die den Rahmen berühren (Hamburg 25 ms
  statt 1,26 s für ganz Deutschland, gleiche Antwort). `auskunft.karte_max_objekte` steht auf 5000 statt 30000
  (Rahmen ganz Deutschland 2,0 statt 11,9 MB); Abschnitte nennen die durchfahrenen Bahnhöfe nicht mehr (`p`).

- Jeder Zwischenspeicher der Auskunft hat eine Grenze in Bytes oder Tagen und meldet seine Größe
  (`fahrtenschreiber_zwischenspeicher_bytes`). Die Kartenlagen sind jetzt nach Megabyte begrenzt: neue Einstellung
  `auskunft.karte_zwischenspeicher_mb` (256) statt `karte_zwischenspeicher` (Anzahl; 32 Lagen konnten 2,6 GB belegen).
  Wege der Gleis- und Straßendatei bleiben kodiert (375 → 121 MiB), Texte des Fahrplans liegen in großen Blöcken.
  Gemessen mit aufgenommenen Daten: unter Last 3,4 statt 7,9 GiB mit `GOMEMLIMIT` auf dem lebenden Heap mal 1,3;
  Empfehlung für oepnv.net `FS_AUSKUNFT_GOMEMLIMIT=4800MiB`, `FS_AUSKUNFT_SPEICHER=6g` (siehe `docs/betrieb.md`).

## 0.3.23 (17.12.2026)

## 0.3.22 (17.12.2026)

- Vorbereitet, nicht in Betrieb: `deploy/proxy/cache/` mit einem Eingang aus nginx, der die öffentliche Seite nach den
  Köpfen der Auskunft zwischenspeichert (veraltete Antworten während des Erneuerns, 304 zur Auskunft, getrennte gepackte
  Formen, höchstens 2 GB auf einem Volume) und Namen, Anmeldung und `X-Forwarded-For` wie der bisherige Eingang
  behandelt. Wechsel und Rückweg in `docs/betrieb.md`.

## 0.3.21 (17.12.2026)

- Jede Antwort der Auskunft trägt genaue Köpfe für Browser und Zwischenspeicher: `Cache-Control` nach der Klasse der
  Route (abgeschlossene Tage 24 Stunden plus 7 Tage `stale-while-revalidate`, Daten von heute 5 Sekunden, Dateien mit
  Hash ein Jahr `immutable`, Seiten `no-cache`, Fehler und Antworten je Besucher nie), einen starken ETag und 304 bei
  bekanntem Stand. Tafel, Reise und Karte über abgeschlossene Tage beantworten 304, ohne zu rechnen. Alle Textantworten
  ab 1 KiB kommen gepackt (zstd oder gzip), auch die von Muster, Erkunden und Editor. Neue Einstellungen
  `auskunft.cache_laufend`, `cache_laufend_veraltet`, `cache_abgeschlossen`, `cache_abgeschlossen_veraltet` und
  `antworten_gepackt_mb`; `auskunft.karte_cache_frisch`, `karte_cache_alt`, `editor.teilen_cache_frisch` und
  `teilen_cache_alt` entfallen (aus der Konfiguration entfernen, sonst startet der Dienst nicht).

## 0.3.20 (17.12.2026)

- `/reise/einzeln` rechnet eine Reise in 0,16 statt 1,37 s (Kassel Hbf → Göttingen auf aufgenommenen Daten): Die
  Verbindungssuche nimmt ihre Fahrten aus dem Musterindex und prüft den Korridor je Haltemuster. Reisen über
  abgeschlossene Tage kommen beim zweiten Mal aus einem Zwischenspeicher, neue Einstellung
  `auskunft.reise_einzeln_speicher_mb` (Vorgabe 32, 0 schaltet ab).

## 0.3.19 (17.12.2026)

- Die Livezahlen (`/start/live`) misst die Auskunft nur noch, solange jemand sie abfragt (neue Einstellung
  `auskunft.live_ruhe`, Vorgabe 1 Minute), sonst einmal je `auskunft.live_fenster`. Bisher fragte sie ClickHouse rund
  um die Uhr alle 2 bis 3 Sekunden (1.080 Abfragepaare je Stunde). Die Antwort darf `auskunft.live_takt` lang aus einem
  Zwischenspeicher kommen.

## 0.3.18 (17.12.2026)

- Neu: zweiter Stapel in `deploy/zweit/` (Compose-Projekt `oepnv-zweit`), der neben dem laufenden auf derselben VM
  läuft: eigenes Image, eigene ClickHouse mit Prometheus-Endpunkt, eigene Ordner, Ports nur auf 127.0.0.1, Grenzen
  für CPU und Speicher, nachrangig bei CPU und Speicher. Sein Verarbeiter liest die Rohdaten des laufenden Stapels nur
  lesend; selbst ruft er nur Quellen, die einen zweiten Abrufer zulassen. `ausrollen.sh` und `zurueck.sh` bringen
  ihn auf einen Stand und zurück, `vergleich.sh <Tag>` vergleicht Tabellen, Antworten der Auskunft und Rohdaten
  beider Stapel, `messen.sh` misst, was er den laufenden kostet. Beschreibung in `docs/betrieb.md`, „Zweiter Stapel“.
- `deploy/oberflaeche.sh` nimmt mit `OBERFLAECHE_ZIEL` einen anderen Zielordner.

## 0.3.17 (17.12.2026)

- Die Bahntafel antwortet in 1,4 bis 3,7 ms statt 0,22 bis 0,24 s (gemessen mit dem Fahrplan vom Dezember 2026), die
  Kartenlage für ganz Deutschland in 0,27 statt 0,43 s: ein Index nach Haltemuster findet die Fahrten, die einen
  Bahnhof bedienen oder im Zeitfenster fahren, statt alle Fahrten des Tages durchzugehen. Er belegt 50 MiB.

## 0.3.16 (17.12.2026)

- Der Faktenschreiber baut die verdichteten Tabellen (`ankunft_tag`, `ankunft_linie`, `ankunft_bahnhof`) nicht mehr nach
  jeder Runde für jeden offenen Tag aus `ankunft FINAL` neu, sondern rechnet nur die Zeilen der Runde ein und legt einen
  Tag zusammen, sobald er auf das Doppelte gewachsen oder abgeschlossen ist. Gemessen an einem Tag: 153 s statt 3.422 s
  ClickHouse-Zeit, 34 Mio. statt 378 Mio. geschriebene Zeilen. Die Antworten der Sichten bleiben gleich. Neue
  Einstellung `editor.verdichten_zusammenfassen` (Vorgabe 2). Beim ersten Start gleicht der Faktenschreiber alle Tage mit
  `ankunft` ab und baut nur abweichende neu; Tabellen und Spalten ändern sich nicht.
- `fakten-neu` löscht einen Tag auch aus den verdichteten Tabellen.

## 0.3.15 (17.12.2026)

- Die Auskunft legt den vorbereiteten Fahrplan neben die Tagesdateien (`auskunft.tag_dateien`) und liest ihn nach einem
  Neustart von dort, solange ClickHouse dieselbe Version nennt: 2,2 s statt 17 bis 23 s, ohne die Abfrage über
  4,6 GiB. Fahrten findet die Auskunft über ihre trip_id jetzt in einer sortierten Liste statt einer Map (86 MiB
  weniger: 14 statt 100 MiB).
- Neu: `GET /bereit` antwortet erst mit 200, wenn Fahrplan und die Echtzeit für „jetzt“ geladen sind. Damit kann ein
  vorgeschalteter Proxy eine neue Auskunft erst dann bedienen lassen; der Ablauf für ein Aktualisieren ohne
  Unterbrechung steht in `docs/betrieb.md`.

## 0.3.14 (17.12.2026)

- Neue Einstellung `status.profil` (Vorgabe aus): schaltet `/debug/pprof/` auf der Statusadresse des Sammlers ein, wie
  `verarbeiter.profil` beim Verarbeiter.

## 0.3.13 (17.12.2026)

## 0.3.12 (17.12.2026)

- Der nächtliche Antwort-Abgleich bricht bei leeren Antworten nicht mehr ab: Eine leere Antwort oder eine Antwort nach
  einer leeren packt er ohne Bezug. Segmente, die deshalb liegen blieben (etwa `vbn_rt` vom 05.11.2026), legt die
  nächste Nacht ab (#18).

## 0.3.11 (17.12.2026)

## 0.3.10 (17.12.2026)

## 0.3.9 (17.12.2026)

## 0.3.8 (17.12.2026)

## 0.3.7 (17.12.2026)

- Die Auskunft meldet unter `/metrics` Dauer und Größe der Antworten je Route (Muster im ServeMux, fremde Pfade als
  `unbekannt`) und Statusklasse, laufende Anfragen, Treffer und Fehlgriffe der Zwischenspeicher, Tage im Speicher samt
  geschätzter Größe, die Dauer des Ladens eines Tages, laufende und wartende Rechnungen von `/reise/zeiten` und den
  Datenstand je Quelle aus ClickHouse. Alle Metriken mit Labels und der Zahl der Reihen stehen in `docs/betrieb.md`
  unter „Metriken“.
- Neue Einstellung `auskunft.datenstand_takt` (Vorgabe `1m`, `0` schaltet ab): so oft liest die Auskunft den Datenstand
  je Quelle für `fahrtenschreiber_daten_stand_sekunden`.

## 0.3.6 (17.12.2026)

- Der Sammler meldet je Quelle Dauer und Ergebnis jedes HTTP-Abrufs, Schutzschalter, Pausen, Fehlschläge in Folge, die
  Verspätung der Takte und die ausstehenden Abrufe eines Takts, dazu Größe und Dauer des Sicherns der Zustandsdatei.
- Der Verarbeiter meldet geschriebene Zeilen je Quelle und Tabelle, übersprungene Datensätze, den Rückstand im Segment
  und Fehler je Art.
- `verarbeitung_stand` bekommt die Spalte `letzte_zeit` (Zeit des jüngsten verarbeiteten Datensatzes). Bestehende
  Datenbanken bekommen sie beim Start der Dienste; der Wert füllt sich mit dem nächsten verarbeiteten Datensatz.

## 0.3.5 (17.12.2026)

- Verarbeiter und Auskunft melden Dauer, Fehler und gelesene Zeilen je ClickHouse-Abfrage. Jede Stelle im Code, die
  ClickHouse fragt, trägt dafür einen festen Namen (`datenbank.Benenne`); ohne Namen nimmt die Verbindung keine
  Anweisung an.

## 0.3.4 (17.12.2026)

- Die Oberfläche ist jetzt ein eigenes Projekt (https://github.com/oepnvnet/frontend). Die Auskunft liefert ihre gebauten
  Dateien aus dem Ordner `auskunft.oberflaeche_ordner` (Vorgabe `/oberflaeche/aktuell`): `/`, `/ort/<Name>`,
  `/verbindung` und `/zahlen` bekommen `index.html`, dazu `/assets/` und `/favicon.svg`. Ein neuer Stand gilt ohne
  Neustart; fehlt er, antworten die Seiten mit 503 und einem Hinweis. Die eingebettete Seite unter `/gestalt/` entfällt,
  `/editor`, `/erkunden`, `/karte` und `/entwurf/` führen auf `/`.
- Neu: `deploy/oberflaeche.sh` holt `frontend.tar.gz` aus dem neuesten Release von `oepnvnet/frontend` und legt es nach
  `${FS_DATEN}/oberflaeche`; `ausrollen.sh` ruft es bei jedem Ausrollen auf, `compose.yml` bindet den Ordner in die
  Auskunft ein. Einstellungen: `OBERFLAECHE_QUELLE`, `OBERFLAECHE_BEHALTEN`.
- Teilen-Links führen mit genau einem Bahnhof oder einer Gemeinde nach `/ort/<Name>`, sonst auf `/`; der Feed der
  Aufzüge und Rolltreppen verlinkt `/ort/<Bahnhof>`.
- `statistik.ohne_dauer` nennt die neuen Muster (`GET /assets/`, `GET /{datei}`, die Seiten) statt `GET /gestalt/`. Wer
  den Wert in `fahrtenschreiber.toml` gesetzt hat, passt ihn an.
- Die Vorgabe für `editor.ansicht_name` ist jetzt `oepnv.net`. Der Hinweis „Betrieben mit oepnv.net“ und der Verweis
  auf den Quellcode stehen in der Fußzeile der neuen Oberfläche; `NOTICE` nennt die Stelle.

## 0.3.3 (17.12.2026)

## 0.3.2 (17.12.2026)

- Das Repository liegt jetzt in der Organisation `oepnvnet` unter https://github.com/oepnvnet/server. Der Modulpfad
  lautet `github.com/oepnvnet/server`; Links, Vorgaben (`editor.quellcode_url`, Nutzeragent, `AKTUALISIEREN_QUELLE`)
  und Anleitungen zeigen auf die neue Adresse.

## 0.3.1 (07.12.2026)

- `deploy/aktualisieren.sh` meldet beim ersten Lauf ohne Datei `VERSION` „unbekannt“ und schreibt keine Fehlerzeile mehr.

## 0.3.0 (07.12.2026)

- Neu: `deploy/aktualisieren.sh` holt einen Tag von GitHub, bringt die Dateien auf diesen Stand, sichert das laufende Image als
  Rückweg und ruft `ausrollen.sh` auf (`sudo bash aktualisieren.sh [vX.Y.Z]`). Einstellungen: `AKTUALISIEREN_QUELLE`,
  `AKTUALISIEREN_AUSROLLEN`, `AKTUALISIEREN_BILD`, `AKTUALISIEREN_BILDER_BEHALTEN`. Beschreibung in `docs/betrieb.md`.

## 0.2.1 (07.12.2026)

- Sicherheit: `golang.org/x/image` auf 0.48.0 und OpenTelemetry (`otel`, `otel/trace`) auf 1.48.0 aktualisiert. Das schließt
  vier Meldungen von Dependabot (TIFF- und Palettenbilder in `x/image`, Längenbegrenzung in `otel/trace`).

## 0.2.0 (07.12.2026)

- Der Quellcode ist öffentlich unter https://github.com/brightcolor/oepnv.net, Lizenz AGPL-3.0 mit zusätzlicher
  Bedingung nach Abschnitt 7 (b) in `NOTICE`.
- Die Kopfzeile zeigt „Betrieben mit oepnv.net“ und einen Link „Quellcode“. Die neue Einstellung `editor.quellcode_url`
  legt fest, wohin der Link zeigt (Vorgabe: dieses Repository).
- Neu im Repository: `README.md` für Mitwirkende, `CONTRIBUTING.md`, `CODE_OF_CONDUCT.md`, `SECURITY.md`,
  `INSTANCES.md`, Vorlagen für Issues und Pull Requests und eine CI mit GitHub Actions.
- Der Modulpfad lautet jetzt `github.com/brightcolor/oepnv.net`.
- Die Versionsnummer vergibt GitHub beim Merge eines Pull Requests nach `main`: Das Label `major`, `minor` oder
  `patch` bestimmt die Stufe (ohne Label `patch`), die CI trägt die Nummer ein und setzt das Tag `vX.Y.Z`.
  Neu sind `VERSION`, `bin/next-version`, `bin/set-version` und `.github/workflows/release.yml`. Der Ablauf steht
  in `CONTRIBUTING.md`.

## 0.1.0 (07.10.2026)

Erste Version mit Nummer. Sie fasst den Stand seit Projektbeginn am 05.10.2026 zusammen.

### Aufzeichnung

- Sammler mit 17 Quellen legt alle Antworten im Rohspeicher ab, mit zstd-Wörterbüchern und
  Nachverdichtung; Werkzeuge `rohauszug`, `rohbericht`, `woerterbuch`, `nachverdichten`.
- Verarbeiter schreibt Sollfahrplan (GTFS), Echtzeit (GTFS-RT), IRIS, Meldungen, Sharing (GBFS),
  Autobahn, DWD-Warnungen, Anlagenstatus, NeTEx-Bahnhöfe und Stammdaten nach ClickHouse;
  `neuaufbau` setzt eine Quelle zurück, `messbericht` zeigt den Stand der Datenbank.

### Rekonstruktion

- Dienst `auskunft` beantwortet „von A nach B ab T“ mit Soll, realistischem Reisenden und
  rückblickend bestmöglicher Ankunft; Orte als Name, Adresse, Koordinate oder Halt.
- Echtzeit fremder Quellen wird über Halte und Zeiten zugeordnet, auf mehreren Kernen
  (`auskunft.zuordnung_kerne`); fehlende Sollzeiten kommen aus Ersatzquellen.
- Verspätungskarte mit Strecken auf den Gleisen von OpenStreetMap (Befehl `gleise`) und
  NINA-Warnungen.
- Abfrage-Editor für Pünktlichkeit, Verspätung und Ausfälle je Dimension.
- Speicher der Auskunft verkleinert: geteilte Fahrtinhalte, gestraffte Listen, freier Speicher
  geht zurück ans System.

### Neu in dieser Version

- Versionsnummer: Befehl `version`, und jeder Dienst schreibt sie beim Start ins Log.

### Behoben

- NINA: Wettlauf beim gleichzeitigen Schreiben der Flächenkarte, gefunden mit `go test -race`.
