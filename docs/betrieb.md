## Betrieb

Die Angaben beschreiben den Betrieb von oepnv.net. Eine eigene Instanz braucht einen eigenen
Server, eigene Zugangsdaten zu den Datenquellen und eigene Pfade.

| Merkmal | Wert |
|---|---|
| Server | Linux-Server mit Docker und Docker Compose |
| Ressourcen | Beispiel oepnv.net: 8 Kerne, 32 GB RAM; Grenzen in `.env`: Sammler 2 Kerne/6 GB, ClickHouse 2/8 GB, Verarbeiter 3/4 GB (`GOMEMLIMIT` 3500MiB), Auskunft 16 GB (`GOMEMLIMIT` 14GiB) |
| Code und Konfiguration | `/opt/fahrtenschreiber/repo` (Git-Checkout eines Tags von GitHub, angelegt von `deploy/aktualisieren.sh`), `.env` und `fahrtenschreiber.toml` in `deploy/` |
| Daten | eigene Platte `/daten` (XFS): Rohdaten `/daten/fahrtenschreiber/daten`, ClickHouse `/daten/fahrtenschreiber/clickhouse` |
| Platte vergrößern | Platte im Hypervisor vergrößern, in der VM `sudo xfs_growfs /daten`, im laufenden Betrieb |
| Zugangsdaten | nur in `deploy/.env` (Rechte 600) und im Passwortmanager des Betreibers, nie im Git |
| Aktualisieren | auf dem Server in `deploy/` `sudo bash aktualisieren.sh` (siehe „Ausrollen und Wächter“) |
| Oberfläche | `<Daten>/oberflaeche/aktuell`, geholt von `deploy/oberflaeche.sh` (siehe „Oberfläche“) |
| Eingang, Anmeldung, Überwachung | eigene Compose-Projekte `/opt/oepnv-proxy`, `/opt/oepnv-anmeldung`, `/opt/oepnv-monitoring`, `/opt/oepnv-next`, `/opt/oepnv-status` (siehe „Eingang und interne Namen“ und folgende); Firewall und Härtung unter „Härtung der VM“ |

## Einrichtung auf einem neuen Server

1. Repo klonen nach `/srv/fahrtenschreiber/repo`.
2. Datenverzeichnis anlegen und dem Container-Benutzer geben:
   ```bash
   mkdir -p /srv/fahrtenschreiber/daten && chown 65532:65532 /srv/fahrtenschreiber/daten
   ```
3. `deploy/.env.beispiel` nach `deploy/.env` kopieren und ausfüllen.
4. `deploy/fahrtenschreiber.beispiel.toml` nach `deploy/fahrtenschreiber.toml` kopieren und Quellen einschalten, für die ein Zugang besteht.
5. Oberfläche holen, prüfen und starten:
   ```bash
   cd /srv/fahrtenschreiber/repo/deploy
   sudo bash oberflaeche.sh
   docker compose run --rm sammler einstellungen
   docker compose up -d --build
   curl -s 127.0.0.1:8080/health
   ```

## Befehle

| Zweck | Befehl |
|---|---|
| Wirksame Einstellungen | `docker compose run --rm sammler einstellungen` |
| Versionsnummer | `docker compose run --rm sammler version`; jeder Dienst schreibt sie beim Start ins Log (`Fahrtenschreiber startet`) |
| Ströme eines Tages | `docker compose run --rm sammler rohauszug -quelle gtfsde_rt -tag 2026-10-06` |
| Antwort wiederherstellen | `docker compose run --rm sammler rohauszug -quelle gtfsde_rt -tag 2026-10-06 -strom https://realtime.gtfs.de/realtime-free.pb -bis 2026-10-06T08:00:00Z > feed.pb` |
| Speicherbericht | `docker compose run --rm sammler rohbericht -von 2026-10-06 -bis 2026-10-12` |
| Tag von Hand nachverdichten | `docker compose run --rm sammler nachverdichten -quelle gtfsde_rt -tag 2026-10-06` |
| ZIP-Antworten eines Tages inhaltsgleich ablegen | `docker compose run --rm --no-deps sammler inhalt-ablegen -konfig /konfig/fahrtenschreiber.toml -quelle regional_gtfs -tag 2026-10-06` (sonst nachts automatisch) |
| Wörterbuch trainieren | `docker compose run --rm sammler woerterbuch -quelle iris -tag 2026-10-06`, danach `docker compose restart sammler` |
| Statusseite | SSH-Tunnel `ssh -L 8080:127.0.0.1:8080 <server>`, dann http://127.0.0.1:8080 |

## Messlauf

1. Sammler mit allen verfügbaren Quellen starten.
2. Nach dem ersten vollen UTC-Tag je Quelle ein Wörterbuch trainieren und den Sammler neu starten.
3. Am Ende `rohbericht` über den ganzen Zeitraum ausführen.
4. Bericht, Kontingentverbrauch (Statusseite, `/metrics`) und Lücken in einem Messprotokoll festhalten, Servergröße und Intervalle daraus ableiten, in `docs/entscheidungen.md` eintragen.

## Speicher und CPU

- Zustandsdatei des Sammlers (`rohspeicher.zustand_pfad/abruf.json`, Gedächtnis der Abrufe über Neustarts): IRIS legt je Bahnhof
  und Stunde einen Eintrag an (`plan/<eva>/<JJMMTT>/<HH>`). Bis zum 14.10.2026 fielen Einträge nie heraus: 3,2 Mio. Einträge,
  648 MB, jede Minute vollständig neu geschrieben (rund 11 MB/s, etwa 900 GB am Tag, dazu die CPU für das Kodieren).
  Seitdem entfernt der Sammler Einträge ohne Abruf seit `rohspeicher.zustand_behalten` (Vorgabe 48 h) beim Laden, bei jedem
  Sichern und beim Beenden, und schreibt die Datei ohne Einrückung (154 MB statt 648 MB) und alle 5 statt jede Minute
  (`rohspeicher.zustand_sichern`; rund 0,5 MB/s statt 11 MB/s). Ein später doch wieder abgerufener Strom beginnt wie ein neuer;
  ein Absturz verliert höchstens fünf Minuten Gedächtnis und legt dann einzelne Antworten doppelt ab.
- Abrufe bei IRIS (`quellen.iris`): 600 in der Minute, mehr nicht. Bis 0.18.24 ging der Sammler reihum über alle 17.487 Stationen,
  eine Runde dauerte 57 Minuten, nach einem Neustart zwei Stunden. Seitdem bestimmt der Plan die Reihenfolge (`internal/quellen/iris.go`):
  - Pläne der Stationen mit Verkehr (rund 7.500 mit einem Zug in den letzten 14 Tagen) liegen mindestens eine Stunde im Voraus vor.
  - Änderungen: Bahnhöfe ab `gross_ab` Zügen in der nächsten Stunde alle `gross_abstand`, jeder andere spätestens nach
    `hoechst_abstand` und, soweit die Abrufe reichen, noch einmal in den `vor_halt` vor einem Zug; zuerst, wo mehr Züge gleich fahren.
    Fährt in der nächsten Stunde keiner, genügt `ruhe_abstand`. Eine Prognose verschiebt den Zug auch hier.
  - Zwischen zwei `fchg` (alle Änderungen eines Bahnhofs, bis 370 kB) fragt der Sammler bei kurzem Abstand `rchg`: dieselben Meldungen,
    aber nur die der letzten zwei Minuten, unter 1 kB. Beide landen in `iris_aenderung`. Spätestens nach `voll_abstand` kommt wieder `fchg`.
  - Die übrigen rund 10.000 Stationen fragt er alle sechs Stunden nach Änderungen, an vollen Tagen nach höchstens zehn; `fchg` nennt vergangene Züge noch mehr als zwölf
    Stunden. Ihre Pläne holt er trotzdem jede Stunde, wenn Platz ist, höchstens zehn Stunden später (IRIS hat sie zwölf): Vier bis
    zwölf Stationen am Tag sehen ihren ersten Zug, meist einen Ersatzbus in der Nacht.
  - Nach einem Neustart weiß er aus der Zustandsdatei, welche Pläne er hat, wo Züge fahren (`iris-verkehr/<eva>`) und wann er wo zuletzt
    fragte. Das gilt auch für eine Datei, die ein älterer Sammler schrieb.
  - Nachgespielt mit den Antworten vom 22.12.2026, 11 bis 24 Uhr UTC: Bei der Abfahrt ist der letzte Abruf im Median 1,0 min alt
    (ab 25 Züge je Stunde), 4,7 min (10 bis 25), 8,8 min (4 bis 10) und 10,3 min (weniger), vorher überall 29 min. IRIS liefert dafür
    am Tag rund 8,7 statt 2,2 GB (vor der Kompression), weil der Sammler öfter dort fragt, wo die Antworten lang sind.
- Ausrollen und Wächter (seit 18.10.2026): Alle Dienste lesen dieselbe `deploy/fahrtenschreiber.toml`, jeder mit dem Image vom Tag seiner letzten Erstellung. Ein neuer Schlüssel bricht Dienste mit altem Image beim nächsten Neustart ab („… ist eine unbekannte Einstellung“) und Docker startet sie im Minutentakt neu. So stand der Verarbeiter vom 17.10.2026 12:36 UTC (Beenden durch den Kernel wegen Speichermangels) bis zum 18.10.2026 20:26 UTC still, weil am 15.10. nur die Auskunft neu erstellt worden war (Schlüssel `auskunft.sperr_*`).
  - **Ausrollen von GitHub:** Im Ordner `deploy` des Servers `sudo bash aktualisieren.sh` (ohne Angabe das höchste Tag `vX.Y.Z`) oder `sudo bash aktualisieren.sh v0.2.1` für einen bestimmten Stand, auch einen älteren. Das Skript holt die Tags von GitHub, bringt die Dateien auf den Stand des Tags (Dateien des Betreibers wie `deploy/.env` und `deploy/fahrtenschreiber.toml` bleiben), sichert das laufende Image als `fahrtenschreiber:vor-aktualisierung-<Zeitstempel>` (die letzten `AKTUALISIEREN_BILDER_BEHALTEN` bleiben, Vorgabe 3) und ruft `ausrollen.sh` auf (das auch die Oberfläche holt). Beim ersten Lauf legt es im Ordner einen Git-Checkout an. Einstellungen: `AKTUALISIEREN_QUELLE` (Vorgabe `https://github.com/oepnvnet/server.git`, bei einem eigenen Fork dessen Adresse), `AKTUALISIEREN_AUSROLLEN` (`nein` holt nur die Dateien), `AKTUALISIEREN_BILD`, `AKTUALISIEREN_BILDER_BEHALTEN`, gesetzt in der Umgebung oder in `/etc/default/fahrtenschreiber-wachter`. Rückweg: `docker tag fahrtenschreiber:vor-aktualisierung-<Zeitstempel> fahrtenschreiber:lokal`, dann `sudo docker compose up -d --force-recreate` im Ordner `deploy`.
  - **Ausrollen von Hand:** Dateien nach `/opt/fahrtenschreiber/repo` kopieren (`tar … | ssh fahrtenschreiber 'sudo tar -x -C /opt/fahrtenschreiber/repo --no-same-owner'`), dann im Ordner `deploy` `sudo bash ausrollen.sh`. Das Skript baut das Image, holt die Oberfläche (`oberflaeche.sh`, ein Fehler dabei lässt den bisherigen Stand stehen und bricht nicht ab), erstellt ALLE Dienste neu, die vom Stand der Dateien abweichen, prüft, dass jeder Container dasselbe Image nutzt und jede Statusseite gesund antwortet, kürzt den Build-Cache (`AUSROLLEN_CACHE`, Vorgabe 3 GB) und aktualisiert den Wächter. Es endet mit Fehler, wenn eine Prüfung scheitert.
  - **Wächter:** systemd-Timer `fahrtenschreiber-wachter` (alle 5 Minuten, `deploy/wachter.sh`; eingerichtet mit `installiere-wachter.sh`, das `ausrollen.sh` selbst aufruft). Je Lauf: (1) `docker compose up -d` gleicht jeden Dienst mit abweichendem Image oder abweichenden Dateien (compose.yml, `.env`) an, ein Dienst mit altem Image heilt sich so von selbst; (2) Meldung bei Neustartschleifen (mindestens `WACHTER_NEUSTARTS` Neustarts seit dem letzten Lauf), beim Beenden durch den Kernel (Speichermangel, gefunden im Kernel-Log) und bei Diensten, die nicht laufen oder fehlen; (3) Meldung, sobald ein Dienst `WACHTER_SPEICHER_PROZENT` (85) seiner Speichergrenze belegt, vor dem Beenden; (4) Meldung, wenn eine Statusseite (Sammler, Verarbeiter, Auskunft) zwei Läufe in Folge nicht gesund antwortet; Zustände melden auch ihr Ende („Behoben“). Meldungen gehen über den Befehl `fahrtenschreiber melde` an `benachrichtigung.ziele` (Mail), derselbe Befund höchstens alle sechs Stunden. Jede Meldung nennt Ursache und nächsten Schritt.
  - **Einstellungen:** `/etc/default/fahrtenschreiber-wachter` (Vorlage `deploy/wachter.beispiel`, alle Werte dort beschrieben). Wartung: `sudo touch /etc/fahrtenschreiber/wachter.aus` hält den Wächter an, Löschen der Datei setzt ihn fort. Beachten: Der Wächter startet Dienste, die jemand von Hand angehalten hat, und erstellt nach jeder Änderung an `.env` oder `compose.yml` die betroffenen Dienste neu (so geschah es bei den ersten Läufen). Probelauf ohne Meldungen: `sudo env WACHTER_TROCKEN=1 bash wachter.sh`; Verlauf: `sudo journalctl -u fahrtenschreiber-wachter`.
  - **Grenzen:** Ein echter Speichermangel lässt sich nicht von selbst beheben; Docker startet den Dienst neu und der Wächter meldet es mit dem Hinweis, `FS_<DIENST>_SPEICHER` in `deploy/.env` anzuheben (`GOMEMLIMIT` auf rund 80 Prozent der Grenze). In `compose.yml` liegt `GOMEMLIMIT` jedes Dienstes bei rund 80 Prozent von `mem_limit`.
- Speicher des Verarbeiters: bis 18.10.2026 `FS_VERARBEITER_SPEICHER=4g` mit `FS_VERARBEITER_GOMEMLIMIT=3500MiB` in `deploy/.env`; beim Verarbeiten erreichte er 4,2 GB und wurde beendet. Seit 18.10.2026 6 GB und 4800 MiB, Auskunft 16 GB und 12800 MiB (Sicherungen `.env.vor-verarbeiter-speicher-20261018`, `.env.vor-gomemlimit-20261018`). Hinweis im Log: Beenden durch den Kernel zeigt `journalctl -k | grep -i oom`.
- Belegung am 14.10.2026 (Platte `/` 32 GB, Platte `/daten` 500 GB):
  - `/`: Docker-Build-Cache. Jedes Ausrollen mit `docker compose build` legt rund 0,9 GB ab; nach 20 Läufen
    belegte er 18,5 GB (Platte zu 69 % voll). Nach dem Ausrollen `docker builder prune -f --keep-storage 3GB` aufrufen;
    das Image und die laufenden Container bleiben, der nächste Bau lädt nur Teile neu.
  - `/daten`: Rohdaten 22 GB (rund 2,2 GB je Tag mit der Quelle gtfsde_rt, seit ihrer Abschaltung am 07.10.2026 etwa 1,7 GB),
    ClickHouse 5,0 GB nach dem Aufräumen (vorher 9,3 GB), Arbeitsdateien in `/daten/fahrtenschreiber/analyse` 0,9 GB.
  - ClickHouse-Systemprotokolle: Der Text der Abfragen im `query_log` belegte 2,7 GB (Abfragen von 16 KB, zehntausendfach am Tag).
    `deploy/clickhouse/profil.xml` kürzt ihn auf 2.000 Zeichen und schaltet `processors_profile_log` und die Profiler
    (`trace_log`) ab; `protokolle.xml` hält `query_log` und `part_log` 7 Tage und misst `metric_log` nur alle 10 Sekunden.
    Ändert sich die Konfiguration eines Systemprotokolls, benennt ClickHouse die alte Tabelle in `…_0` um und legt eine
    neue an; die alte danach mit `DROP TABLE system.<name>_0 SYNC` entfernen.
- Der Sammler packt live mit `rohspeicher.zstd_stufe` (Vorgabe 3). Jede Nacht um `rohspeicher.nachverdichten_uhrzeit`
  (UTC) läuft der nächtliche Lauf, Segment für Segment auf einem Kern: inhaltsgleiche Ablage der ZIP-Quellen,
  Antwort-Abgleich der großen Echtzeit-Quellen, dann Nachverdichten der übrigen Segmente der Vortage auf
  `rohspeicher.nachverdichten_stufe` (Vorgabe 19). Ab 20 nimmt der Lauf das Ultra-Verfahren: 13 bis 24 % kleiner als
  Stufe 19, aber 5 bis 20 Mal so viel Rechenzeit; `iris` allein braucht damit mehr als eine Nacht.
- Nachverdichten nur mit Gewinn: Vor jedem Segment packt der Lauf eine Probe von `rohspeicher.nachverdichten_probe_mib`
  (2 MiB, aus bis zu 64 Stellen der Datei) mit der Zielstufe. Spart sie weniger als
  `rohspeicher.nachverdichten_mindestens_prozent` (Vorgabe 10), bleibt das Segment, wie es aufgezeichnet wurde: es
  bekommt nur den Kopf eines nachverdichteten Segments (`FSRV0001`, gleiches Rahmenformat) und gilt als erledigt
  (Log „Segment bleibt wie aufgezeichnet, die Probe spart zu wenig“ mit `probe_prozent`). Sonst entsteht das neue
  Segment, wird Datensatz für Datensatz gegen das alte geprüft und ersetzt es erst dann; je Datensatz bleibt die
  kleinere Fassung. `0` packt jedes Segment neu; der Befehl `nachverdichten` packt immer neu.
  Gemessen an den Segmenten vom 16.12.2026 (Probe gegen ganzes Segment, Stufe 19): iris 6,7 % gegen 6,4 %, gbfs_de
  4,7 % gegen 4,8 %, callabike 6,8 % gegen 6,0 %, autobahn 11,0 % gegen 11,0 %, fasta 17,0 % gegen 17,0 %. Mit der
  Vorgabe bleiben iris, gbfs_de und callabike, wie sie sind; das Nachverdichten fiel damit von 86 min auf rund 5 min
  (Sammler-Log 16.12.2026: iris 71 min, gbfs_de 9 min), die Platte wächst um rund 53 MB am Tag mehr. Stufe 9 statt 19
  spart deutlich weniger (autobahn 3,4 statt 11 %, fasta 6,7 statt 17 %), deshalb kein Mittelweg über die Stufe.
- Der Lauf endet spätestens nach `rohspeicher.nachtlauf_hoechstens` (Vorgabe 1h30m, `0` ohne Grenze). Das Segment in
  Arbeit bleibt dann unverändert, die übrigen folgen in der nächsten Nacht (Log „Nächtlicher Lauf nach
  rohspeicher.nachtlauf_hoechstens beendet“, Metrik `nachtlauf_abgebrochen`). Ältere Segmente kommen je Quelle zuerst.
- Zip-Quellen (`kompression = "keine"`) werden live unverändert abgelegt. Mit
  `inhalt_abgleich = true` (Vorgabe für alle Zip-Quellen) legt der Sammler beim
  nächtlichen Lauf jedes Segment ab `rohspeicher.inhalt_nach_tagen` (2) Tagen
  inhaltsgleich ab: jede Datei im ZIP Zeile für Zeile gegen die nächste Fassung
  des Stroms (gleiche Zeilen als Verweis, Rest mit zstd), Wiederholungen eines
  Tages als Verweis. Segmentkopf danach `FSRI0001`; Log „Segment inhaltsgleich
  abgelegt und geprüft“. Gemessen VRR: 448 MB → 105 MB je Fassung.
- Vor dem Ersetzen wird jede Datei des wiederhergestellten ZIP per SHA-256 gegen
  das Original geprüft; bei einem Fehler bleibt das Segment unverändert (Log
  „Inhaltsgleiche Ablage fehlgeschlagen“). Zwischendateien liegen unter
  `rohspeicher.inhalt_arbeit_pfad` und werden danach gelöscht.
- Lesen (Verarbeiter, `rohauszug`) baut wieder ein ZIP: jede Datei gleich, Namen,
  Reihenfolge, Zeitstempel, Kommentare wie im Original; die gepackten Bytes
  weichen ab (SHA-256 des Original-ZIP steht im Datensatz). Verweise zeigen auf
  spätere Tage; jeder `rohspeicher.inhalt_vollstand_tage`-te Tag (7) steht
  vollständig. Ein Tag braucht deshalb zum Lesen die Segmente bis zum nächsten
  vollständigen Tag. Diese Segmente nie einzeln löschen.
- Echtzeit-Quellen mit großen Antworten (`antwort_abgleich = true`, Vorgabe für `delfi_original_rt`, `vbb_rt`,
  `vbn_rt`) legt der nächtliche Lauf statt des Nachverdichtens im Antwort-Abgleich ab: jede Antwort als
  zstd-Unterschied zur vorigen Antwort desselben Stroms (`--patch-from`, Programm `rohspeicher.antwort_programm`,
  im Image `/zstd`, Stufe `rohspeicher.antwort_stufe`). Segmentkopf danach `FSRA0001`; Log „Segment im
  Antwort-Abgleich abgelegt und geprüft“. Gemessen 09.10.2026 an 40 DELFI-Antworten: 45,0 MB → 8,8 MB (Stufe 12).
  Jede Antwort wird vor dem Ersetzen gegen das Original geprüft; ältere, schon nachverdichtete Segmente wandelt
  der Lauf mit um. Von Hand: `docker compose run --rm sammler antwort-ablegen -quelle delfi_original_rt -tag 2026-10-08`.
  Eine leere Antwort oder eine Antwort nach einer leeren packt der Lauf ohne Bezug (zstd bricht mit `--patch-from`
  bei einer leeren Datei ab).
- Lesen braucht das Programm nicht, aber den Inhalt der vorigen Antwort: Segmente im Antwort-Abgleich werden wie
  alle Segmente von Anfang an gelesen; je Strom hält der Leser eine Antwort (DELFI rund 50 MB). Zwischendateien
  liegen unter `rohspeicher.antwort_arbeit_pfad` (`/arbeit`, tmpfs, Größe `FS_ANTWORT_ARBEIT`).
- Speicher beim Umwandeln: größte Fassung zweimal plus 12 Byte je Zeile der
  größten Datei (VRR shapes.txt: 25 Mio. Zeilen, rund 300 MB). `FS_SPEICHER`
  dafür mindestens 4g.
- `FS_SPEICHER` begrenzt den Container, `GOMEMLIMIT` lässt Go vorher aufräumen.
  Spitzenbedarf ist etwa die größte Antwort einer Quelle plus Reserve.
- Die Zustandsdatei unter `rohspeicher.zustand_pfad` merkt sich ETags und den
  letzten Erfolg je Strom. Nach einem Neustart wartet jede Quelle bis zum Ende
  ihres laufenden Intervalls.

## Metriken

Sammler (`status.adresse`, Vorgabe Port 8080), Verarbeiter (`verarbeiter.adresse`, 8081) und Auskunft
(`auskunft.adresse`, 8082) liefern unter `/metrics` Werte im Format von Prometheus. Die Dienste `gleise` und
`strassen` haben keinen Port und keine Metriken. Alle Namen beginnen mit `fahrtenschreiber_`, Zähler enden auf
`_gesamt` (die Länder-Sperre auf `_total`), Zeitpunkte sind Unix-Sekunden: das Alter steht in PromQL als
`time() - fahrtenschreiber_letzter_erfolg_sekunden`.

Labels haben feste Wertemengen. `quelle` ist der Name einer Quelle aus der Konfiguration, nie eine Adresse, ein Strom
oder ein Bahnhof. `route` ist das Muster im ServeMux (`GET /karte/tafel`, `GET /ort/{name}`), jede Adresse ohne
eigenes Muster zählt als `unbekannt` (Pfade mit einem Teil wie `/wp-login.php` fallen unter
`GET /{datei}` der Oberfläche, Klasse 4xx). `abfrage` ist der feste Name einer Stelle im Code, die ClickHouse fragt (Liste
unten). Die Reihen einer Quelle, Route oder Abfrage werden beim ersten Gebrauch einmal aufgelöst; danach kostet eine
Messung eine atomare Operation, auch je Abruf und je Datensatz.

Histogramme mit Grenzen (in Sekunden oder Bytes):

| Histogramm | Grenzen |
|---|---|
| `http_anfrage_sekunden` | 0,001 0,0025 0,005 0,01 0,025 0,05 0,1 0,25 0,5 1 2,5 5 10 20 (gemessen: Mittel 5 ms, 95 % unter 44 ms, Ausreißer bis 17 s) |
| `http_antwort_bytes` | 256 1 KiB 4 KiB 16 KiB 64 KiB 256 KiB 1 MiB 4 MiB |
| `clickhouse_abfrage_sekunden` | 0,001 0,0025 0,005 0,01 0,025 0,05 0,1 0,25 1 5 30 |
| `clickhouse_einfuegen_sekunden` | 0,005 0,01 0,025 0,05 0,1 0,25 0,5 1 2,5 10 30 |
| `abruf_dauer_sekunden` | 0,01 0,025 0,05 0,1 0,25 0,5 1 2,5 5 10 30 60 |
| `takt_verspaetung_sekunden` | 0,001 0,01 0,1 0,5 1 5 15 30 60 120 300 |
| `tag_laden_sekunden` | 0,5 1 2,5 5 10 30 60 120 300 600 |
| `zustand_sichern_sekunden` | 0,01 0,05 0,1 0,25 0,5 1 2,5 5 10 30 |

### Sammler

| Name (ohne `fahrtenschreiber_`) | Labels | Bedeutung |
|---|---|---|
| `abrufe_gesamt` | quelle, ergebnis (erfolg, fehler) | gespeicherte Datensätze je Ergebnis |
| `bytes_roh_gesamt` | quelle | Bytes der Antworten vor Abgleich und Kompression |
| `bytes_gespeichert_gesamt` | quelle | Bytes im Rohspeicher |
| `letzter_erfolg_sekunden` | quelle | Zeitpunkt des letzten erfolgreichen Abrufs |
| `luecke_offen` | quelle | 1, solange eine Lücke offen ist |
| `restbudget` | quelle | verbleibende Abrufe des UTC-Tages (nur Quellen mit Budget) |
| `speicher_belegt_prozent` | | Belegung des Datenträgers mit dem Rohspeicher |
| `abruf_dauer_sekunden` | quelle | Dauer jedes HTTP-Versuchs, Wiederholungen einzeln |
| `abruf_ergebnisse_gesamt` | quelle, ergebnis | HTTP-Versuche je Ergebnis: ok, unveraendert (304 oder gleicher Inhalt), http_4xx, http_429, http_5xx, netz, zu_gross, ungueltig |
| `schutzschalter_offen` | quelle | 1, solange die Quelle nach `schutzschalter_nach` Fehlschlägen pausiert |
| `pause_bis_sekunden` | quelle | Ende der laufenden oder letzten Pause (Schutzschalter, 429, Tagesbudget); offen, solange größer als `time()` |
| `fehler_in_folge` | quelle | Fehlschläge in Folge seit dem letzten Erfolg |
| `takt_verspaetung_sekunden` | quelle | so viel später als geplant begann ein Takt; wächst, wenn ein Takt länger als sein Intervall braucht |
| `takt_offen` | quelle | Abrufe des laufenden Takts, die noch ausstehen |
| `zustand_datei_bytes` | | Größe von `abruf.json` nach dem letzten Sichern |
| `zustand_datei_eintraege` | | Ströme in `abruf.json` |
| `zustand_sichern_sekunden` | | Dauer des Sicherns von `abruf.json` |
| `nachtlauf_laeuft` | | 1, solange der nächtliche Lauf arbeitet |
| `nachtlauf_dauer_sekunden` | | Dauer des letzten nächtlichen Laufs |
| `nachtlauf_ende_sekunden` | | Zeitpunkt seines Endes |
| `nachtlauf_abgebrochen` | | 1, wenn der letzte Lauf an `rohspeicher.nachtlauf_hoechstens` endete |
| `nachtlauf_segmente_gesamt` | quelle, art, ergebnis | Segmente je Art (inhalt, antwort, nachverdichten) und Ergebnis (abgelegt, belassen, fehler, abgebrochen) |
| `nachtlauf_arbeit_sekunden_gesamt` | quelle, art | Arbeitszeit je Quelle; der Lauf nutzt einen Kern, also etwa CPU-Sekunden |
| `nachtlauf_bytes_gespart_gesamt` | quelle, art | auf der Platte gesparte Bytes |

Fehlersuche: `status.profil = true` (oder `FS__STATUS__PROFIL=true` in `.env`) schaltet `/debug/pprof/` auf der
Statusadresse des Sammlers ein, die Compose nur an `127.0.0.1` veröffentlicht (`FS_STATUS`). Vorgabe aus. Profile
holen: `curl -s -o cpu.pb.gz "127.0.0.1:8080/debug/pprof/profile?seconds=30"` (etwa während des nächtlichen
Nachverdichtens) und `curl -s -o heap.pb.gz 127.0.0.1:8080/debug/pprof/heap`, auswerten mit `go tool pprof -top cpu.pb.gz`.

### Verarbeiter

| Name | Labels | Bedeutung |
|---|---|---|
| `verarbeitet_datensaetze` | quelle | verarbeitete Datensätze seit dem Start |
| `verarbeitet_quarantaene` | quelle | Datensätze in der Quarantäne seit dem Start |
| `verarbeitet_letzte_zeit_sekunden` | quelle | Zeit des zuletzt verarbeiteten Datensatzes; `time() - x` ist der Rückstand in Sekunden |
| `verarbeitet_fehler` | quelle | 1, solange die Verarbeitung der Quelle gestört ist |
| `verarbeitet_zeilen_gesamt` | quelle, tabelle | nach ClickHouse geschriebene Zeilen |
| `verarbeitet_uebersprungen_gesamt` | quelle | beim Fortsetzen übersprungene, schon verarbeitete Datensätze |
| `verarbeitet_rueckstand_bytes` | quelle | ungelesene Bytes im aktuellen Segment beim letzten Sichern (das Segment kennt keine Zahl der Datensätze; ältere Tage zeigt `verarbeitet_letzte_zeit_sekunden`) |
| `verarbeitet_fehler_gesamt` | quelle, art | Fehler je Art: parser (Quarantäne), beschaedigt (Quarantäne), schreiben (Einfügen gescheitert, Durchlauf beginnt neu), durchlauf (anderer Abbruch) |

Dazu die Werte des ClickHouse-Zugriffs (unten) und die Go-Laufzeit (`go_*`).

### Auskunft

| Name | Labels | Bedeutung |
|---|---|---|
| `http_anfrage_sekunden` | route, klasse (1xx bis 5xx) | Dauer einer Anfrage an internem und öffentlichem Port |
| `http_antwort_bytes` | route | Größe der Antwort, nach gzip |
| `http_laufend` | | Anfragen in Arbeit |
| `zwischenspeicher_zugriffe_gesamt` | speicher, ergebnis (treffer, fehlgriff) | Zugriffe je Zwischenspeicher: tage (Echtzeit eines Tages), karte (Kartenlagen), reise_zeiten (Ergebnisse je Paar und Tag), abfrage (Antworten des Abfrage-Editors und der Sichten) |
| `tage_im_speicher` | | Tage mit Echtzeit im Arbeitsspeicher |
| `tage_im_speicher_bytes` | | geschätzter Speicher dieser Tage (Änderungen, Listen, Verzeichnisse; ohne Fahrplan) |
| `tag_laden_sekunden` | art (datei, clickhouse) | Dauer des Ladens eines Tages |
| `reise_zeiten_auftraege_laufend` | | laufende Rechnungen von `/reise/zeiten` (höchstens `reise_zeiten_auftraege`) |
| `reise_zeiten_tage_laufend` | | Tage, die gerade gerechnet werden (höchstens `reise_zeiten_gleichzeitig`) |
| `reise_zeiten_tage_wartend` | | Tage, die auf einen Platz zum Rechnen warten |
| `reise_zeiten_abgewiesen_gesamt` | | Anfragen, die wegen `reise_zeiten_auftraege` abgewiesen wurden |
| `daten_stand_sekunden` | quelle | Zeit des jüngsten verarbeiteten Datensatzes je Quelle, wie ClickHouse ihn kennt (`verarbeitung_stand.letzte_zeit`); die Auskunft liest ihn alle `auskunft.datenstand_takt` (Vorgabe 1 Minute, 0 schaltet ab), nie je Anfrage |
| `fahrzeug_stand_sekunden` | | Histogramm: Rechenzeit eines Stands der Fahrzeugkarte (alle fahrenden Fahrzeuge in Deutschland) |
| `fahrzeuge_im_stand` | | Fahrzeuge im zuletzt gerechneten Stand der Fahrzeugkarte |
| `api_abgewiesen_gesamt` | grund (besucher, platz, reise) | Fragen an die öffentliche API, mit 429 abgewiesen: Grenze des Besuchers, kein freier Platz, schon `api.reisen_gleichzeitig` Reisen |
| `sperre_abgewiesen_total` | land | von der Länder-Sperre abgewiesene Anfragen |
| `sperre_netze` | land, familie | Netze je gesperrtem Land |

Dazu die Werte des ClickHouse-Zugriffs und die Go-Laufzeit.

### ClickHouse-Zugriff (Verarbeiter und Auskunft)

| Name | Labels | Bedeutung |
|---|---|---|
| `clickhouse_abfrage_sekunden` | abfrage | Dauer einer Abfrage bis zum Ende ihrer Zeilen |
| `clickhouse_abfrage_fehler_gesamt` | abfrage | fehlgeschlagene Abfragen; vom Aufrufer abgebrochene zählen nicht |
| `clickhouse_zeilen_gelesen_gesamt` | abfrage | vom Server gelesene Zeilen (Fortschritt der Abfrage) |
| `clickhouse_bytes_gelesen_gesamt` | abfrage | vom Server gelesene Bytes, unkomprimiert |
| `clickhouse_einfuegen_sekunden` | tabelle | Dauer eines Bündels INSERT |
| `clickhouse_einfuegen_zeilen_gesamt` | tabelle | geschriebene Zeilen |

Jede Stelle, die ClickHouse fragt, braucht einen Namen: eine Paketvariable
`var abfrageX = datenbank.Benenne("x")`, die beim Aufruf mitgeht (`ch.Zeilen(ctx, abfrageX, sql, …)`). Ohne Namen
nimmt die Verbindung keine Anweisung an; der Test `TestAbfrageNamenFest` prüft im ganzen Code, dass `Benenne` nur
feste Texte in Paketvariablen bekommt und kein Name doppelt vorkommt. Die Namen:

- datenbank: `ankunft_lauf_stand`, `ankunft_partition`, `ankunft_tag_loeschen`, `ankunft_umbau`, `datenbank_anlegen`,
  `datenstand`, `gtfs_inhalte`, `gtfs_versionen`, `leser_einrichten`, `loeschen`, `schema`, `verarbeitung_stand`,
  `verdichten`, `verdichten_runde`, `verdichten_zusammenfassen`, `verdichtung_abweichend`, `verdichtung_bautabellen`,
  `verdichtung_doppelte`, `verdichtung_stand`, `nachfuellen_bauen`, `nachfuellen_offen`, `nachfuellen_stand`, `gleistage_bauen`, `gleistage_leeren`, `gleistage_stand`
- Auskunft (rekonstruktion): `aufzeichnungsbeginn`, `baustellen`, `fahrplan_fahrten`, `fahrplan_fahrtinhalte`,
  `fahrplan_haltestellen`, `fahrplan_kalender`, `fahrplan_kalender_ausnahmen`, `fahrplan_linien`, `fakten_stand`,
  `fremde_fahrten`, `fremde_halte`, `fremde_linien`, `fremde_zeilen`, `gefragte_reisen`, `iris_gattungen`,
  `juengste_aenderungen`, `lade_echtzeit`, `lade_fremd`, `lade_iris`, `lies_reisezeiten`, `live_echtzeit`,
  `live_tabellen`, `meldungen`, `neueste_version`, `soll_fahrten`, `statistik_autobahn`, `statistik_echtzeit`,
  `statistik_tabellen`, `tafel_gleise`, `tageszahlen`, `tageszahlen_gattungen`, `wetterwarnungen`
- Abfrage-Editor und Sichten (abfrage): `abdeckung_ankunft`, `abdeckung_echtzeit`, `anlagen_aus`, `anlagen_ausfaelle`,
  `anlagen_ausfall_grund`, `anlagen_beginn`, `anlagen_bestand`, `anlagen_meldungen_am`, `anlagen_stammdaten`,
  `anlagen_verlauf`, `bahnhoefe_im_netz`, `bahnhof_lage`, `bahnsteige_am`, `editor_datenstand`, `editor_frage`,
  `editor_werte`, `editor_zusatz`, `entstehung`, `erkunden_karte`, `erkunden_kennzahlen`, `erkunden_pivot`,
  `erkunden_rangliste`, `erkunden_verlauf`, `evas_fuer`, `gleiswechsel`, `gleiswechsel_luecke`, `gleiswechsel_namen`, `gleiswechsel_stand`,
  `karte_leih_erste`, `karte_leih_neue`, `karte_leih_stationen`, `karte_leih_stunden`, `karte_leih_systeme`, `lade_fertig`, `lade_verlaufpunkte`, `leih_bestand`, `linien_liste`, `linienverlauf`, `netz_werte`, `nutzung_je_tag`,
  `nutzung_rangliste`, `nutzung_suchen`, `nutzung_verteilt`, `orte_gemeinden`, `orte_standort`, `plan_netz`,
  `plan_version`, `puffer_am`, `suche_orte`, `ursachen`, `verbindungen_plan`, `verbindungen_werte`, `wetter_zu`,
  `zahlen_drittel`, `zahlen_fahrten`, `zahlen_gattungen`, `zahlen_spitze`, `zahlen_stufen`, `zahlen_tag`, `zahlen_verlauf`, `zusaetze`, `zusammenhang_land`,
  `zusammenhang_warnung`, `zusammenhang_woche`
- Zusammenhänge (zusammenhang): `zusammenhaenge_messnetz`, `zusammenhaenge_offen`, `zusammenhaenge_quellen`, `zusammenhaenge_stand`,
  `zusammenhaenge_tag`, `zusammenhaenge_tageswerte`, `zusammenhaenge_vorhanden`
- Befehle: `messbericht`, `gleise_haltestellen`, `gleise_linien`, `linien_ohne_gleis` (ohne `/metrics`)

### Zahl der Reihen

Ein Histogramm kostet je Labelwert seine Grenzen plus drei Reihen (`+Inf`, `_sum`, `_count`). Gerechnet mit
25 Quellen (`deploy/fahrtenschreiber.beispiel.toml`), etwa 70 Routen und gut 100 Abfragenamen; Reihen entstehen erst
beim ersten Gebrauch.

| Dienst | üblich | höchstens | größte Posten |
|---|---|---|---|
| Sammler | 1 200 | 1 400 | `abruf_dauer_sekunden` und `takt_verspaetung_sekunden` je 15 bzw. 14 × Quellen, `nachtlauf_*` rund 5 × Quellen |
| Verarbeiter | 900 | 1 000 | `clickhouse_einfuegen_*` je Tabelle (rund 30 × 15), `verarbeitet_zeilen_gesamt` (Quelle × Tabelle, rund 100) |
| Auskunft | 4 300 | 7 500 | `http_anfrage_sekunden` (Route × Klasse × 17), `clickhouse_abfrage_*` (Abfrage × 17), `http_antwort_bytes` (Route × 11) |

Neue Quellen, Routen oder Abfragestellen erhöhen die Zahl entsprechend; Pfade, Bahnhöfe, Ströme und Eingaben
der Besucher nie.

## Eingang und interne Namen

Alle Namen unter oepnv.net zeigen auf einen vorgeschalteten NetBird-Proxy. Er beendet TLS und reicht die Anfragen über
das VPN an Port 8083 der VM; `oepnv-proxy-eingang.service` lenkt sie auf den Caddy in `/opt/oepnv-proxy`
(`deploy/proxy`). Der Caddy verteilt nach Namen; jeder Name, der in der Caddyfile nicht steht, geht an die öffentliche
Seite (Auskunft, Port 8083).

| Name | Ziel | Zugang |
|---|---|---|
| auth.oepnv.net | authentik (`/opt/oepnv-anmeldung`) | öffentlich, ist die Anmeldung |
| next.oepnv.net | neue Oberfläche (`/opt/oepnv-next`) | nur mit Sitzung |
| grafana.oepnv.net | Grafana (`/opt/oepnv-monitoring`) | nur mit Sitzung, dann Anmeldung per OIDC |
| prometheus.oepnv.net | Prometheus (`/opt/oepnv-monitoring`) | nur mit Sitzung |
| status.oepnv.net | Statusseite (`/opt/oepnv-status`); `/eingang-pruefen` nennt dem Aufrufer seine Adresse, wie sie beim Eingang ankommt | öffentlich |

Die Dienste hängen am Netz des Eingangs (`oepnv-proxy_default`, 172.31.90.0/24) mit festen Adressen ab 172.31.90.10
und Namen (`oepnv-anmeldung`, `oepnv-prometheus`, `oepnv-grafana`, `oepnv-next`); der Container des Eingangs bleibt
dabei unverändert. Die Kennzahlen des Eingangs liegen auf Port 2020 (`metrics` in der Caddyfile), erreichbar nur aus
den Docker-Netzen.

Wege ändern: `deploy/proxy/Caddyfile` bearbeiten, dann auf dem Rechner mit dem Repo

```bash
bash deploy/anmeldung/eingang-neu-laden.sh
```

Das Skript prüft, dass https://oepnv.net/ vorher mit 200 antwortet, prüft die neue Datei mit `caddy validate` im
Container, sichert die laufende als `/opt/oepnv-proxy/Caddyfile.vorher`, schreibt die neue in die bestehende Datei
(der Container bindet die Datei selbst ein und sähe eine ersetzte nicht) und lädt mit `caddy reload` neu. Danach prüft
es https://oepnv.net/ und, dass https://status.oepnv.net/eingang-pruefen die öffentliche Adresse der VM als Besucher
nennt (sonst ginge `X-Forwarded-For` verloren), und jede Zeile aus `deploy/proxy/pruefung.txt`: ein Weg unter
https://oepnv.net und ein Text, der in der Antwort stehen muss. Misslingt eine Prüfung, schreibt es die gesicherte
Datei zurück und lädt erneut. Die letzten zehn Stände liegen als `Caddyfile.<Zeitstempel>` daneben. Den Container des
Eingangs nie neu starten oder neu erstellen und `oepnv-proxy-eingang` nicht anfassen: beides trennt laufende
Verbindungen. Mehr Speicher bekommt er im Betrieb mit `docker update --memory 1g --memory-swap 1g oepnv-proxy-proxy-1`.

Der Inhalt einer Anfrage muss binnen zehn Sekunden da sein (`read_body`), sonst trennt der Eingang. Antworten dürfen
länger dauern. An die Auskunft gibt er in `X-Forwarded-For` und `X-Real-Ip` nur die geprüfte Adresse des Besuchers.

```bash
WAECHTER_STUNDEN=48 bash deploy/anmeldung/eingang-neu-laden.sh   # nach dem Neuladen 48 Stunden wachen
bash deploy/anmeldung/eingang-neu-laden.sh --zurueck             # Stand vor dem letzten Neuladen wieder einsetzen
```

Mit `WAECHTER_STUNDEN` startet das Skript nach dem Neuladen die systemd-Einheit `oepnv-eingang-waechter`. Sie fragt
jede Minute am Eingang selbst (127.0.0.1:8090 mit dem Namen oepnv.net, ohne den Weg über das VPN) die Startseite und
die Wege aus `pruefung.txt` ab. Nach drei Fehlern in Folge setzt sie `Caddyfile.vorher` wieder ein, lädt neu und endet;
der verworfene Stand liegt dann in `Caddyfile.verworfen`, der Verlauf in `/opt/oepnv-proxy/waechter.log`. `--zurueck`
tut dasselbe von Hand und hält den Wächter an.

## Anmeldung (authentik)

authentik 2026.11 unter auth.oepnv.net, Compose-Projekt `/opt/oepnv-anmeldung` (`deploy/anmeldung`): Server, Worker
und PostgreSQL 16, seit 2025.10 ohne Redis. Daten unter `/daten/oepnv/anmeldung` (`postgres`, `daten`, `sicherung`).

| Merkmal | Wert |
|---|---|
| Grenzen | Server 640 MB/1 Kern, Worker 512 MB/1 Kern, PostgreSQL 256 MB/0,5 Kern; Wurzel nur lesbar, alle Fähigkeiten entzogen; Protokolle 3 × 10 MB je Container |
| Einrichtung | Blueprint `deploy/anmeldung/blueprints/oepnv.yaml`; der Worker wendet ihn beim Start und bei jeder Änderung an |
| Benutzer | `akadmin` (Notfall), `linus`; Gruppe „oepnv Admins“ (Administratoren von authentik und Grafana) |
| Anwendungen | Grafana (OIDC), Grafana Zugang, Prometheus und next (Proxy-Provider, forward_auth im Eingang über den eingebauten Outpost); Zugang nur für „oepnv Admins“ |
| Zugangsdaten | `/opt/oepnv-anmeldung/.env` (Rechte 600); Vorlage `.env.beispiel` nennt die Einträge im Passwortmanager |
| Mail | nicht eingerichtet: kein Zurücksetzen des Kennworts per Mail, keine Einladungen. Ein vergessenes Kennwort setzt ein Administrator in der Oberfläche (Verzeichnis > Benutzer) |

Hinter zwei Proxys: authentik vertraut nur dem Eingang (`AUTHENTIK_LISTEN__TRUSTED_PROXY_CIDRS` 172.31.90.0/24) und
übernimmt von ihm Host, `X-Forwarded-Proto` und `X-Forwarded-For`, die der Eingang vom NetBird-Proxy unverändert
weiterreicht. So zeigen alle Weiterleitungen auf `https://auth.oepnv.net`, und die Ereignisse nennen die Adresse des
Besuchers.

Neue Benutzer müssen ihr Kennwort bei der ersten Anmeldung ändern, wenn sie das Attribut `passwort_aendern: true`
tragen: der Ablauf `default-authentication-flow` zeigt dann nach der Kennwortabfrage das Formular
`oepnv-passwort-erstwechsel`, das neue Kennwort schreibt `default-password-change-write`, und ein verstecktes Feld
setzt das Attribut zurück. `linus` bekommt das Attribut beim Anlegen. Der Blueprint legt `linus` nur einmal an
(`state: created`) und überschreibt sein Kennwort danach nie.

Ein weiterer Name hinter der Anmeldung: im Blueprint einen Proxy-Provider (`mode: forward_single`, `external_host`),
eine Anwendung mit Bindung an „oepnv Admins“ und den Provider beim eingebauten Outpost eintragen; in der Caddyfile den
Block wie bei Prometheus (`route { import anmeldung; reverse_proxy … }`).

```bash
bash deploy/anmeldung/ausrollen.sh                       # Dateien kopieren, Abbilder nach Digest, starten, prüfen
ssh oepnv sudo bash /opt/oepnv-anmeldung/zurueck.sh      # Stand vor dem letzten Ausrollen
```

`ausrollen.sh` sichert vor jeder Änderung die Datenbank nach `sicherung/vor-ausrollen.sql.gz` und die Dateien nach
`/opt/oepnv-anmeldung/vorher`; es endet mit Fehler, wenn Server, Worker oder Datenbank nicht gesund werden oder
authentik dem Eingang nicht antwortet. `zurueck.sh` stellt die Dateien wieder her und spielt die Datenbank nur ein,
wenn das letzte Ausrollen das Abbild gewechselt hat (eine neue Fassung baut die Datenbank um). Neue Fassung: Tag und
Digest in `compose.yml` ändern (`docker buildx imagetools inspect ghcr.io/goauthentik/server:<Fassung>`).

## next.oepnv.net

Vorläufig, bis der zweite Stapel läuft: Compose-Projekt `/opt/oepnv-next` (`deploy/next`) mit einem Caddy (128 MB,
0,5 Kern, Wurzel nur lesbar). Er liefert die neue Oberfläche aus `/daten/oepnv/next/oberflaeche/aktuell` und reicht
die Datenwege an den öffentlichen Port der laufenden Auskunft (`auskunft:8083` im Netz `deploy_default`), dasselbe
Ziel wie der allgemeine Weg im Eingang. `X-Forwarded-For` und `X-Real-Ip` gehen unverändert durch; Zählung und
Länder-Sperre der Auskunft sehen den Besucher wie auf oepnv.net. Besuche auf next zählen deshalb in der Statistik der
öffentlichen Seite mit.

- Datenwege: allein in `deploy/next/Caddyfile` (`@daten`), abgeleitet aus `DATEN` in `vite.config.js` der Oberfläche
  und den öffentlichen Routen der Auskunft. Jeder andere Weg bekommt `index.html` (die Oberfläche liest den Weg selbst).
- Zwischenspeicher: Dateien unter `/assets/` `public, max-age=31536000, immutable`, alles andere `no-cache`.
  Skripte, Stile, Seiten und die Glyphen der Karte gehen mit zstd oder gzip raus.
- Kartengrund: `/kartengrund/*` aus `/daten/oepnv/karte/kartengrund` (siehe „Kartengrund“).
- Oberfläche: der Timer `oepnv-next-oberflaeche` startet alle 5 Minuten `/opt/oepnv-next/oberflaeche.sh`. Es fragt
  GitHub nach dem neuesten Release von oepnvnet/frontend und lädt nur bei einem neuen. `frontend.tar.gz` wird neben
  den aktuellen Stand entpackt, die Platzhalter `%%…%%` in `index.html` gesetzt (Adresse https://next.oepnv.net),
  dann zeigt `aktuell` in einem Schritt auf den neuen Stand. Der vorige Stand bleibt liegen.

```bash
bash deploy/next/ausrollen.sh                      # Dateien, Timer, Oberfläche, Container, Prüfung
ssh oepnv sudo bash /opt/oepnv-next/zurueck.sh     # Container und Caddyfile vor dem letzten Ausrollen
ssh oepnv journalctl -u oepnv-next-oberflaeche     # was der Timer geholt hat
```

Sobald der zweite Stapel läuft, zeigt der Block `@next` in `deploy/proxy/Caddyfile` statt auf `oepnv-next:8080` auf
dessen Auskunft, die den Ordner der Oberfläche selbst ausliefert; danach `/opt/oepnv-next` mit
`docker compose down` abbauen und den Timer abschalten (`systemctl disable --now oepnv-next-oberflaeche.timer`).

## Überwachung

Compose-Projekt `/opt/oepnv-monitoring` (`deploy/monitoring`), Daten unter `/daten/oepnv/monitoring`.

| Dienst | Aufgabe | Grenze | Weg |
|---|---|---|---|
| Prometheus 3.17 | sammelt alle 15 s | 1 GB, 1 Kern | Netze `deploy_default`, `oepnv-zweit`, Eingang (172.31.90.11) |
| Grafana 13.4 | Dashboards | 384 MB, 1 Kern | Eingang (172.31.90.12) |
| node_exporter | Werte der VM | 128 MB, 0,25 Kern | Netz des Hosts, hört nur auf 172.31.91.1:9100 |
| cAdvisor | Werte je Container | 128 MB, 0,25 Kern | eigenes Netz |
| Blackbox-Exporter 0.30 | ruft alle 30 s https://oepnv.net/ von außen ab (Job `seite`, für die Statusseite) | 32 MB, 0,1 Kern | eigenes Netz, ins Internet |

Was Prometheus liest (`deploy/monitoring/prometheus/prometheus.yml`):

- Sammler, Verarbeiter und Auskunft beider Stapel über die Netze der Stapel unter den Namen ihrer Container, mit dem
  Label `stack` (`live` für `deploy`, `zweit` für `oepnv-zweit`). Der laufende Stapel meldet nur die älteren
  Kennzahlen; Tafeln mit den neuen Namen bleiben bei `live` leer.
- ClickHouse des zweiten Stapels über seinen eingebauten Endpunkt (Port 9363), nur die Werte des Dashboards. Der
  laufende ClickHouse fehlt: sein eingebauter Endpunkt verlangt eine Änderung an seiner Konfiguration, und der einzige
  nur lesende Benutzer (`editor`) darf die Systemtabellen nicht lesen. Seine Rechenzeit, seinen Speicher und seine
  Plattenzugriffe zeigt cAdvisor, die Dauer der Abfragen die Go-Dienste.
- Eingang (Caddy, Port 2020), VM, Container; von authentik, Prometheus und Grafana nur je ein paar Werte (zusammen
  sparen die Filter rund 6 500 Reihen).

Was als Störung gilt, steht in `deploy/monitoring/prometheus/regeln.yml` und auf der Seite Alerts unter prometheus.oepnv.net.
Per Mail meldet sie der Dienst `waechter` des zweiten Stapels, siehe „Meldungen per Mail“.

Dashboards (Startseite ist „VM“): Aufzeichnung je Quelle, Verarbeitung, Öffentliche Seite,
ClickHouse, VM, Eingang. Sie stehen als JSON in `deploy/monitoring/grafana/dashboards` und lassen sich in Grafana nicht
speichern: ändern im Repo, dann ausrollen. Bei den Dashboards der Stapel wählt „Stapel“ zwischen live und zweit.

Anmeldung: grafana.oepnv.net steht hinter forward_auth wie Prometheus, ohne Sitzung kommt nichts von Grafana an.
Danach meldet Grafana selbst per OIDC bei authentik an (`generic_oauth`, kein Anmeldeformular, keine Basic-Auth, kein
anonymer Zugang). Mitglieder von „oepnv Admins“ werden Grafana-Administratoren, alle anderen kommen nicht hinein.
Benutzer ohne Mailadresse in authentik bekommen in Grafana `<Name>@auth.oepnv.net`. Der lokale `admin` (Kennwort in
`.env`) ist nur für den Notfall:
`docker compose exec grafana grafana cli admin reset-admin-password …` setzt es neu.

Abstand und Aufbewahrung: Prometheus liest alle 15 s, so oft wie cAdvisor die Container misst; kurze Spitzen der
Auskunft und des Sammlers bleiben so sichtbar, und die Rechenzeit dafür ist kaum messbar (siehe Kosten). Gemessen am
17.12.2026: 5 600 gespeicherte Reihen (VM 1 800, Container 1 250, Eingang 700, zweiter Stapel ohne Auskunft 700,
laufender Stapel 230), 375 Proben je Sekunde. Der erste Block (04:35 bis 06:00 UTC) belegt 4,1 MB für 1,85 Mio.
Proben, 2,2 Byte je Probe samt Index: heute rund 75 MB am Tag. Mit der Auskunft des zweiten Stapels (üblich 4 300
Reihen) werden es rund 10 000 Reihen und 130 MB am Tag. Prometheus behält 90 Tage, damit der Vergleich der Stapel und
die Entwicklung über Monate in Grafana bleiben, und höchstens 12 GB, so viel wie 90 Tage bei 130 MB am Tag
(`PROMETHEUS_AUFBEWAHRUNG`, `PROMETHEUS_HOECHSTENS` in `.env`). Was zuerst erreicht ist, gilt: wächst die Zahl der
Reihen, kürzt die Grenze die Zeit, statt die Platte zu füllen.

Kosten am 17.12.2026 (cAdvisor, Mittel über 10 Minuten): Überwachung 0,02 Kerne und 315 MB (Grafana 214, Prometheus
67, cAdvisor 23, node_exporter 11), authentik 0,03 Kerne und 527 MB, next 11 MB. cAdvisor allein kostet 0,3 % eines
Kerns, der Blackbox-Exporter 0,03 % und 10 MB.

```bash
bash deploy/monitoring/ausrollen.sh                        # Dateien, Abbilder, starten, alle Ziele prüfen
ssh oepnv sudo bash /opt/oepnv-monitoring/zurueck.sh       # Stand vor dem letzten Ausrollen, Messwerte bleiben
```

`ausrollen.sh` endet mit Fehler, wenn Prometheus oder Grafana nicht gesund werden oder Prometheus ein Ziel außerhalb
des zweiten Stapels nicht erreicht; fehlende Ziele des zweiten Stapels nennt es nur. Ordner, die in Container
eingebunden sind (`prometheus`, `grafana`, bei authentik `blueprints`), leeren und füllen die Skripte nur: ein ersetzter
Ordner bliebe im laufenden Container der alte. Deshalb bindet `compose.yml` immer nur ganze Ordner ein.

## Statusseite

status.oepnv.net zeigt öffentlich und ohne Anmeldung, ob die Seite antwortet, ob die Quellen ankommen, ob die
Verarbeitung nachkommt und ob die Zahlen aktuell sind, dazu je Teil 90 Tage als Reihe von Tagen und die Störungen,
die sich aus den Messwerten ergeben. Niemand schreibt Störungstexte. Sie verschickt nichts; Mails an den Betreiber kommen vom
Dienst `waechter` („Meldungen per Mail“).

| Merkmal | Wert |
|---|---|
| Code | Dienst `cmd/statusseite`, Logik `internal/statusseite`, Seite (Svelte mit `@oepnvnet/style`) `internal/statusseite/seite` |
| Compose-Projekt | `/opt/oepnv-status` (`deploy/status`), Container `oepnv-status-status-1`, 172.31.90.14 im Netz des Eingangs, Name `oepnv-status`, kein Port auf der VM |
| Abbild | gebaut auf der VM aus dem eingecheckten Stand (`oepnv-status:<Commit>`), in `.env` über seine ID (`STATUS_ABBILD=sha256:…`); Grundabbilder im Dockerfile über den Digest |
| Grenzen | 64 MB, 0,25 Kern, 64 Prozesse, `GOMEMLIMIT` 48 MiB; Wurzel nur lesbar, alle Fähigkeiten entzogen, no-new-privileges, Protokolle 3 × 10 MB |
| Abhängig von | nur Prometheus (`oepnv-prometheus:9090`); fällt die öffentliche Seite aus, zeigt sie das |
| Stapel | `STATUS_STAPEL` in `/opt/oepnv-status/.env` (Vorgabe `live`): das Label `stack` des Stapels hinter oepnv.net |
| Kosten (17.12.2026) | 0,0008 Kerne, 6 MiB; Abfragen an Prometheus je 30 s zusammen 45 ms, Verlauf je 5 min 12 ms |

```bash
bash deploy/status/ausrollen.sh                       # Stand HEAD bauen (ein Kern, 2 GB), starten, prüfen; sonst zurück
ssh oepnv sudo bash /opt/oepnv-status/zurueck.sh      # Abbild und compose.yml vor dem letzten Ausrollen
```

Seite und Schnittstelle: `GET /` liefert die Seite mit dem Stand als JSON im HTML (kein zweiter Abruf, kein
Flackern), `GET /status.json` denselben Stand, beide `Cache-Control: public, max-age=30` mit ETag. Der Dienst fragt
Prometheus selbst alle 30 Sekunden (Zustand) und alle 5 Minuten (Verlauf der letzten halben Stunde); Besucher lösen
keine Abfrage aus. Beim Start liest er 90 Tage in Stücken von 10 Tagen. Die Antwort nennt nur Zustände, Zeiten und die
Namen der Quellen, wie Besucher sie kennen („Echtzeit VBB“, Liste in `internal/statusseite/quellen.go`), keine Dienste,
Adressen, Kennzahlen oder etwas über Besucher; der Dienst schreibt kein Zugriffsprotokoll.

Was als gestört gilt (`internal/statusseite/bewertung.go`):

| Teil | gut | gestört | ausgefallen |
|---|---|---|---|
| Seite | Abruf von https://oepnv.net/ (Blackbox, alle 30 s) gelingt | | in 5 Minuten misslingt mehr als jeder fünfte Abruf; ohne Blackbox-Werte zählt `up` der Auskunft |
| Aufzeichnung | jede Quelle kam innerhalb ihrer Grenze | einige Quellen nicht | alle nicht, oder der Sammler ist für Prometheus nicht erreichbar oder startete in 30 Minuten mindestens dreimal |
| Verarbeitung | Rückstand (letzter Abruf minus zuletzt verarbeiteter Datensatz) unter 15 Minuten | bei einigen Quellen mehr, oder `verarbeitet_fehler` | bei allen, oder der Verarbeiter ist nicht erreichbar oder startete in 30 Minuten mindestens dreimal |
| Auswertung | was die Auskunft in ClickHouse sieht (`daten_stand_sekunden`), liegt höchstens 20 Minuten hinter dem letzten Abruf | bei einigen Quellen mehr | bei allen, oder die Auskunft startete in 30 Minuten mindestens dreimal |

Die Grenze einer Quelle folgt aus ihrem üblichen Abstand: der Median ihres Alters über 7 Tage ist etwa der halbe
Abstand, sechsmal der Median (drei ausgefallene Abrufe, wie `status.gesund_nach_intervallen`) gilt als gestört,
mindestens 10 Minuten; Quellen, die seltener als stündlich kommen, frühestens nach 26 Stunden. Der letzte Abruf ist
der jüngere von `letzter_erfolg_sekunden` (Sammler) und `verarbeitet_letzte_zeit_sekunden`, denn der Sammler kennt nach
einem Neustart Quellen erst nach ihrem nächsten Abruf. Ein Teil, den der Stapel nie meldet, fehlt auf der Seite: die
Auswertung erscheint erst mit einer Auskunft ab 0.3.7 (beim laufenden Stapel also nach dem Wechsel).

Verlauf und Störungen: eine Probe je 5 Minuten. Ein Tag (Europe/Berlin) ist schlecht ab 15 Minuten Ausfall, zäh bei
jeder anderen Störung, ohne Probe leer. Eine Störung reicht von der ersten gestörten Probe bis zur ersten guten;
Proben ohne Messwerte unterbrechen sie nicht. Die Seite zeigt gute Tage grau, gestörte farbig, Tage ohne Messung als
niedrigen Strich (`Tagesreihe` in oepnvnet/style). Messwerte gibt es seit dem 17.12.2026 (Beginn der Überwachung);
Prometheus behält 90 Tage, so weit reicht auch der Verlauf.

Fällt Prometheus aus, zeigt die Seite nach 3 Minuten „Gerade keine Messwerte“ und die Zeit der letzten Messung. Zum
Ausprobieren auf dem Rechner: Tunnel `ssh -L 19090:172.31.90.11:9090 oepnv`, dann in `internal/statusseite/seite`
`npm run build` und `STATUS_PROMETHEUS=http://127.0.0.1:19090 STATUS_SEITE=dist STATUS_ADRESSE=127.0.0.1:8095 go run ../../../cmd/statusseite`.

Beim Wechsel von oepnv.net auf den zweiten Stapel: in `/opt/oepnv-status/.env` `STATUS_STAPEL=zweit` setzen und
`docker compose -f /opt/oepnv-status/compose.yml up -d` (der Verlauf davor bleibt der des laufenden Stapels).

## Härtung der VM

Stand 17.12.2026. Dateien unter `deploy/vm`.

Firewall (`oepnv-sperre`, systemd-Unit `oepnv-sperre.service`, startet nach Docker und NetBird und mit Docker neu):

- Docker veröffentlicht 8083 (öffentlicher Port der laufenden Auskunft, `FS_AUSKUNFT_OEFFENTLICH=0.0.0.0:8083`) und
  8090 (Eingang) auf allen Adressen der VM. Nach den Regeln von Docker waren sie für das private Netz der VM (eth0,
  10.60.0.0/24) offen; aus jedem Docker-Netz über die Adressen der VM erreichbar (geprüft), an der Länder-Sperre vorbei
  und mit selbst gesetztem `X-Forwarded-For`. Eine Regel in `DOCKER-USER` verwirft jetzt neue Verbindungen, die Docker auf diese Ports umlenkt
  und die nicht aus `wt0` kommen. Der Weg der Besucher (Umlenkung aus `wt0` auf den Eingang) und der Notweg
  (`systemctl stop oepnv-proxy-eingang`: `wt0` direkt auf 8083) bleiben offen, ebenso `127.0.0.1:8083` und
  `127.0.0.1:8090` auf der VM (docker-proxy) und Verbindungen innerhalb eines Docker-Netzes (Eingang zu `auskunft:8083`).
  Kein Container wurde dafür neu erstellt.
- Auf eth0 nimmt die VM neue TCP-Verbindungen nur für SSH an (vorher offen: LLMNR 5355, node_exporter auf
  172.31.91.1:9100 für Nachbarn im Netz); UDP 5355 ist zu. Anderes UDP bleibt offen, NetBird braucht es.
- Einrichten oder ändern: `bash deploy/vm/sperre-anwenden.sh`. Es prüft vorher https://oepnv.net/ und dass die
  Prüfung aus einem Docker-Netz 8083 erreicht, stellt einen Zeitgeber, der die Regeln nach 60 Sekunden wieder
  herausnimmt, setzt sie, prüft https://oepnv.net/, den Prüfweg auf status.oepnv.net und dass 8083 und 8090 aus einem
  Docker-Netz nicht mehr antworten, und schaltet erst dann die Unit ein und den Zeitgeber ab. Den Zeitgeber selbst
  am 17.12.2026 einmal ablaufen lassen: nach 10 Sekunden waren die Regeln weg. Zurück von Hand:
  `sudo systemctl disable --now oepnv-sperre`; Zähler: `sudo oepnv-sperre zeige`.
- Nicht geprüft: dass die Regeln einen Neustart von Docker überstehen (`PartOf=docker.service` setzt sie neu; Docker
  neu zu starten hieße, den laufenden Stapel anzuhalten).

SSH und Docker (Dateien vorbereitet, auf der VM noch nicht übernommen, Stand 24.12.2026):

- SSH: `bash deploy/vm/ssh-anwenden.sh` setzt `sshd-oepnv.conf` ein (root darf sich nicht mehr anmelden, #58). Vorher
  stellt es einen Zeitgeber, der nach drei Minuten die bisherige Datei zurückholt; ihn hält erst eine neue Verbindung an,
  in der Anmeldung und sudo gelingen. Eine ungültige Datei nimmt das Skript sofort zurück. In einer Sandbox geprüft: guter
  Fall, ausgesperrtes Betriebskonto (nach der Frist wieder offen), ungültige Datei. Zurück von Hand:
  `sudo bash /etc/ssh/oepnv-ssh-zurueck.sh`.
- Docker: `deploy/vm/docker-daemon.json` als `/etc/docker/daemon.json` schaltet `live-restore` ein (#60); übernommen mit
  `sudo dockerd --validate --config-file /etc/docker/daemon.json && sudo systemctl reload docker`, kein Container hält an.
  In einer Sandbox geprüft: Nach einem Neustart des Daemons laufen die Container mit derselben Startzeit und ihren Netzen
  weiter.

Container (Stand je Compose-Projekt; ✓ erfüllt):

| Projekt | Wurzel nur lesbar | Fähigkeiten | no-new-privileges | Abbild mit Digest | Protokolle | Grenzen |
|---|---|---|---|---|---|---|
| oepnv-proxy (Caddy) | ✓ | ✓ (nur NET_BIND_SERVICE) | ab nächstem Erstellen | ab nächstem Erstellen | Vorgabe des Daemons 5 × 50 MB, ab nächstem Erstellen 3 × 10 MB | ✓ |
| oepnv-anmeldung | ✓ | ✓ | ✓ | ✓ | ✓ | ✓ |
| oepnv-monitoring | ✓ | ✓ (cAdvisor seit 17.12. nur SYSLOG und DAC_READ_SEARCH) | ✓ (cAdvisor seit 17.12.) | ✓ | ✓ | ✓ |
| oepnv-next | ✓ | ✓ (nur NET_BIND_SERVICE) | ✓ seit 17.12. | ✓ | ✓ | ✓ |
| oepnv-zweit | ✓ | ✓ | ✓ | ✓ (die auf der VM gebauten Go-Dienste über die Abbild-ID) | ✓ | ✓ |
| oepnv-status | ✓ | ✓ | ✓ | ✓ (Abbild-ID) | ✓ | ✓ |
| beszel-agent (`/opt/beszel-agent`, `deploy/beszel`) | ✓ seit 17.12. | ✓ seit 17.12. | ✓ seit 17.12. | ✓ seit 17.12. | ✓ seit 17.12. | 64 MB, 0,25 Kern seit 17.12. |
| deploy (laufender Stapel) | – | – | – | ClickHouse nur `25.8`, Go-Dienste `fahrtenschreiber:lokal` | Vorgabe des Daemons | ✓ |

Der Eingang läuft weiter mit dem Container vom 16.12.2026 (er wird nie neu erstellt, sonst reißen Verbindungen ab);
`deploy/proxy/compose.yml` und `deploy/proxy/cache/compose.yml` tragen Digest, no-new-privileges, Protokollgrenze und
`127.0.0.1:8090` und gelten beim Wechsel auf den Eingang mit Zwischenspeicher. Der laufende Stapel bleibt unverändert;
der zweite Stapel, der ihn beim Wechsel ersetzt, erfüllt alles.

Weiteres auf der VM:

| Punkt | Stand |
|---|---|
| Lauschende Ports | auf allen Adressen nur SSH (22), docker-proxy 8083 und 8090 (Firewall oben), LLMNR 5355 (Firewall oben); NetBird auf seiner Adresse im VPN; alles andere auf 127.0.0.1 oder dem Gateway eines Docker-Netzes |
| SSH | von außen Port 2240 (Weiterleitung auf 22 der VM), nur Schlüssel; seit 17.12. ohne X11-Weiterleitung, höchstens 3 Versuche, 30 s bis zur Anmeldung (`deploy/vm/sshd-oepnv.conf` als `/etc/ssh/sshd_config.d/oepnv.conf`). root darf sich seit 25.12.2026 nicht anmelden (`deploy/vm/ssh-anwenden.sh`) |
| Updates | `unattended-upgrades` spielt die Sicherheitsupdates von Debian täglich ein, ohne Neustart; Docker kommt aus dem Repo von Docker und wird nicht automatisch erneuert (`live-restore` ist seit 25.12.2026 an, ein Update startet die Container nicht neu) |
| Neustart | zuletzt am 25.12.2026 (Kern 6.12.122), die Seite war rund 30 Sekunden weg; danach `docker ps` mit vorher vergleichen, Prometheus blieb dabei aus und brauchte `docker start` |
| Protokolle | Docker `json-file`, Vorgabe 5 × 50 MB je Container, die eigenen Projekte 3 × 10 oder 20 MB; Container-Protokolle zusammen 9 MB; Journal höchstens 500 MB (`deploy/vm/journald-oepnv.conf`) |
| Platte | `/` 48 % von 32 GB, `/daten` 34 % von 500 GB |
| Aufgeräumt | Build-Cache älter als 7 Tage (435 MB), ein verwaistes Volume mit dem Fingerabdruck eines früheren Beszel-Agents (gesichert in `/root/archiv`). Behalten: die Rückweg-Abbilder des laufenden Stapels (`fahrtenschreiber:vor-*`), die drei jüngsten `oepnv-zweit:*`, die Abbilder für den Eingang mit Zwischenspeicher, die angehaltenen BuildKit-Container `oepnv-zweit-bau` und `oepnv-status-bau` (die Ausrollen-Skripte starten sie zum Bauen) |

## Verarbeitung in ClickHouse

- Dienste in `deploy/compose.yml`: `clickhouse` (Daten unter `FS_CLICKHOUSE_DATEN`,
  natives Protokoll nur auf `127.0.0.1:19000`) und `verarbeiter` (liest die
  Rohdaten nur lesend, Status auf `127.0.0.1:8081`).
- `.env` braucht `CLICKHOUSE_PASSWORT` (zufällig erzeugen:
  `openssl rand -hex 24`). Der Verarbeiter legt Datenbank, Tabellen und Sichten
  beim Start selbst an.
- Der Verarbeiter merkt sich je Quelle Tag und Datensatznummer in
  `verarbeitung_stand`. Nach einem Neustart setzt er dort fort.
- Scheitert ein Schreiben (etwa ClickHouse ohne Speicher), schickt er dieselben
  Zeilen nach `verarbeiter.warten` noch einmal, bis es klappt; jeder Versuch
  steht als Warnung im Log und in
  `fahrtenschreiber_verarbeitet_fehler_gesamt{art="schreiben"}`. Bis 0.14 begann
  die Quelle dann neu beim gesicherten Stand und schrieb, was vor dem Fehler
  schon geschrieben war, ein zweites Mal (#98).
- Die Parser schreiben nur, was sich geändert hat. Ihr Wissen darüber sichert
  der Verarbeiter je Quelle in `verarbeiter.gedaechtnis_pfad` (Vorgabe leer: aus;
  zweiter Stapel `/gedaechtnis`, auf der VM `/daten/oepnv/zweit/verarbeiter`),
  sobald seit der letzten Sicherung `verarbeiter.gedaechtnis_abstand` (Vorgabe
  30 min) vergangen ist oder die Daten um `verarbeiter.gedaechtnis_daten`
  (Vorgabe 2 h) weiter sind. Nach einem Neustart liest er die Sicherung, eine
  Quelle nach der anderen, und spielt die Antworten von ihr bis zum gesicherten
  Stand ohne Schreiben nach (höchstens rund 2 h Aufzeichnung); danach schreibt er
  genau, was er ohne Neustart geschrieben hätte. Eine Sicherung, die hinter dem
  Stand liegt (nach `neuaufbau`), gilt nicht; eine ältere Fassung der Datei auch
  nicht (dann einmal das Aufwärmen unten).
  Kommt von einer Quelle seit 48 Stunden nichts mehr, bleibt ihre Sicherung
  ungelesen liegen und belegt keinen Speicher.
- Ein Bündel geht Tabelle für Tabelle nach ClickHouse, der Stand zuletzt. Endet
  der Verarbeiter dazwischen, sucht er nach dem Neustart Zeilen ab seinem Stand
  und schreibt so weit nur, was noch fehlt (Log „standen schon da“), ebenso beim
  zweiten Versuch nach einem Schreibfehler. Bringt eine Antwort dieselbe Zeile
  mehrmals, steht sie danach ebenso oft da. Bekannte Grenze: Kämen zwei
  Antworten einer Quelle in derselben Millisekunde an und endete er genau
  zwischen ihnen, fehlten gleiche Zeilen der zweiten. Verglichen wird in einer
  eigenen Tabelle, `<tabelle>_neustart_` und 16 Zeichen aus 0–9 und a–f; bleibt
  eine liegen, löscht sie ein späterer Start. Der Stand folgt jedem Bündel, auch
  beim Aufholen. Bis zum 27.12.2026 blieben solche Zeilen doppelt, siehe
  „Doppelte Zeilen finden und entfernen“.
- GTFS-RT und IRIS merken sich Schlüssel als 64-Bit-Hash statt als Text: bei
  `delfi_original_rt` rund 12 Millionen Halte über drei Betriebstage. Die
  Sicherung von zwei Tagen DELFI ist 127 MiB groß. Eine Kollision zweier
  Schlüssel ist bei dieser Zahl unwahrscheinlich (etwa 1 zu 250.000) und
  unterdrückte höchstens eine Änderungszeile.
- `/health` antwortet 503 mit `probleme`, wenn eine Quelle gestört ist, wenn eine
  Quelle bei Rückstand seit `verarbeiter.ohne_fortschritt` (Vorgabe 15 min)
  keinen Stand gesichert hat, oder wenn der Verarbeiter dreimal gestartet ist,
  ohne dass dazwischen eine Quelle einen Stand gesichert hat. Die Starts zählt
  `neustarts.json` in `verarbeiter.gedaechtnis_pfad` (ohne den Ordner zählt
  nichts). `fahrtenschreiber_verarbeitet_probleme` nennt die Zahl der Probleme.
- Ohne Ordner oder ohne passende Sicherung wärmt er die Änderungserkennung mit
  der letzten Antwort jedes Stroms aus dem Tag des Stands auf. Was darin fehlt
  (Fahrten, die gerade nicht im Feed standen, Stationen, die einmal am Tag
  kommen), schreibt er dann noch einmal, in Tabellen mit Endstand mit neuer
  Abrufzeit (#99). Die gemerkten Antworten sind durch
  `verarbeiter.aufwaermen_puffer` begrenzt (Vorgabe 128 MiB); darüber spielt er
  sie sofort ein.
- Speicher: `FS_VERARBEITER_SPEICHER` (Vorgabe 3g) und `FS_VERARBEITER_GOMEMLIMIT`
  (Vorgabe 2500MiB) gelten nur für den Verarbeiter. Größter Einzeldatensatz ist
  die NeTEx-Datei von OpenStation mit entpackt rund 300 MB.
- Große Datensätze verarbeitet immer nur eine Quelle gleichzeitig: Quellen mit
  `gross = true` (Vorgabe für die GTFS-Zips und `openstation_netex`) und Quellen,
  die einmal einen Datensatz ab `verarbeiter.gross_ab` (Vorgabe 100 MiB) geliefert
  haben.
- Fehlersuche: `verarbeiter.profil = true` (oder `FS__VERARBEITER__PROFIL=true`
  in `.env`) schaltet `/debug/pprof/` auf der Statusadresse ein. Profile holen:
  `curl -s -o heap.pb.gz 127.0.0.1:8081/debug/pprof/heap` und
  `curl -s -o cpu.pb.gz "127.0.0.1:8081/debug/pprof/profile?seconds=30"`, auswerten
  mit `go tool pprof -top heap.pb.gz`. `/metrics` enthält die Go-Laufzeitwerte
  (`go_memstats_heap_inuse_bytes` u. a.).
- Welche Tabelle eine Quelle füllt, bestimmt `format` in der Konfiguration:

| Format | Tabellen |
|---|---|
| `gtfs` | `gtfs_version`, `gtfs_betreiber`, `gtfs_linie`, `gtfs_haltestelle`, `gtfs_fahrt` (mit Verweis `inhalt`), `gtfs_fahrtinhalt` (Halte je Inhalt, über Versionen geteilt), `gtfs_kalender`, `gtfs_kalender_ausnahme` |
| `gtfs-rt` | `echtzeit_aenderung` (Endstand je Halt: `argMax` nach `abgerufen`), `echtzeit_fahrt` (letzter Stand je Fahrt), `echtzeit_fahrt_aenderung` (jeder Wechsel zwischen planmäßig, zusätzlich und ausgefallen), `meldung` |
| `iris` | `iris_plan`, `iris_aenderung` (Endstand je Halt: `argMax` nach `abgerufen`), `iris_meldung` |
| `gbfs` | `gbfs_fahrzeug`, `gbfs_station_status`, `gbfs_station`; übrige Feeds in `dokument` |
| `autobahn` | `autobahn_ereignis`; Liste der Autobahnen in `dokument` |
| `dwd-cap` | `dwd_warnung` |
| `siri-fm` | `anlage_status` |
| `fasta` | `anlage_status`, `anlage` |
| `netex` | `netex_bahnhof` |

Gleiche Antworten: Gleicht eine Antwort inhaltlich der zuletzt gespeicherten desselben Stroms
(Hash in der Zustandsdatei `abruf.json`, auch über Tage und Neustarts), legt der Sammler nur einen
Datensatz „unverändert“ mit `gleich = inhalt` ab (`rohspeicher.gleiche_inhalte_einmal`). Der Inhalt
steht im früheren Datensatz; ein Neuaufbau braucht dafür den Tag, an dem er zuletzt neu kam.

Codecs (gemessen 07.10.2026): `echtzeit_aenderung` Delta + LZ4 (11,5 → 6,5 Byte je Zeile, Tagesscan der
Auskunft 1,4 → 1,2–1,4 s; ZSTD(3) hätte 4,7 Byte erreicht, den Scan aber auf 1,9 s verlangsamt),
IRIS, GBFS, `gtfs_fahrt`, `gtfs_haltestelle` ZSTD(3) (24–48 % kleiner). Umzug einer bestehenden
Datenbank: Spalten mit `ALTER TABLE … MODIFY COLUMN … CODEC(…)` ändern, dann `OPTIMIZE TABLE … FINAL`;
bei Typwechseln (`echtzeit_aenderung`: Zeiten in Sekunden) neue Tabelle anlegen, mit `INSERT … SELECT`
füllen, Zeilen und Prüfsumme vergleichen, `EXCHANGE TABLES`; Verarbeiter währenddessen gestoppt.

Sollfahrplan ohne doppelte Ablage: Die Halte einer Fahrt stehen einmal je Inhalt in
`gtfs_fahrtinhalt` (Hash über stop_sequence, stop_id, Ankunft, Abfahrt), sortiert nach dem
Haltemuster, damit gleiche Linienwege beieinander liegen. `gtfs_fahrt.inhalt` verweist darauf;
Fahrten mit gleichen Zeiten und neue Versionen mit unveränderten Fahrten teilen sich den Inhalt.
Umfang 07.10.2026: 111,6 Mio. Zeilen, 281 MiB für 20 Versionen (vorher `gtfs_halt` 190,5 Mio.
Zeilen, 1.008 MiB). Der Neuaufbau einer GTFS-Quelle löscht Inhalte, auf die keine Fahrt mehr
verweist.
| `dokument` | `dokument` |

Tabellen mit der Spalte `vorhanden` sind Änderungsprotokolle: eine Zeile je
Änderung, `vorhanden = 0`, sobald ein Eintrag aus der Antwort verschwindet. Den
Stand zu einem Zeitpunkt liefert `argMax(…, abgerufen)` je Schlüssel bis zu
diesem Zeitpunkt, etwa:

```sql
SELECT system, fahrzeug_id, argMax(lat, abgerufen) AS lat, argMax(lon, abgerufen) AS lon
FROM gbfs_fahrzeug
WHERE abgerufen <= '2026-10-06 08:00:00'
GROUP BY system, fahrzeug_id
HAVING argMax(vorhanden, abgerufen) = 1
```

### Doppelte Zeilen finden und entfernen

Tabellen mit `ReplacingMergeTree` legen gleiche Zeilen selbst zusammen. In den Tabellen mit `MergeTree` konnte bis zum 27.12.2026 ein
Neustart mitten in einem Bündel Zeilen verdoppeln: `echtzeit_aenderung`, `echtzeit_fahrt_aenderung`, `iris_aenderung`, `gbfs_*`,
`autobahn_ereignis`, `anlage_status`, `anlage`, `dokument` und `netex_*`. Auskunft und Fakten fassen gleiche Zeilen zusammen; falsch
sind nur Zählungen auf diesen Tabellen.

Finden, je Betriebstag (20 Mio. Zeilen: 2,5 s, 330 MiB). Bei `iris_aenderung` heißt der Tag `betriebstag`, sonst hilft
`toDate(abgerufen)`; `quelle` fehlt dort.

Manche dieser Zeilen brachte die Quelle selbst: Eine Antwort nennt einen Halt etwa mit 60, 120 und wieder 60 Sekunden. Sie zählen hier mit,
denn von einem Neustart unterscheidet sie nichts.

```sql
SELECT quelle, sum(n - 1) AS zu_viel
FROM (SELECT quelle, cityHash64(toString(tuple(*))) AS h, count() AS n
      FROM echtzeit_aenderung WHERE start_datum = '2026-12-25' GROUP BY quelle, h HAVING n > 1)
GROUP BY quelle
SETTINGS max_threads = 2, max_bytes_before_external_group_by = 500000000
```

Entfernen, je Monat. ClickHouse schreibt den Monat dafür neu und braucht so lange noch einmal seinen Platz; `DEDUPLICATE` entfernt nur
Zeilen, die in jeder Spalte gleich sind. Vorher eine Sicherung prüfen, nicht während eines Neuaufbaus.

Nur für `echtzeit_aenderung`, `echtzeit_fahrt_aenderung` und `iris_aenderung`. Dort schadet es nicht, dass auch die Wiederholungen aus
einer Antwort gehen: Zeitleiste, Fakten und Statistik hängen weder von der Zahl noch von der Reihenfolge gleicher Zeilen ab, denn bei
gleicher Abrufzeit gilt die größte Verspätung. Nur die gezählten Änderungen je Stunde und Quelle werden kleiner. Die übrigen Tabellen so
lassen: Aufzüge und Leihräder nehmen bei gleicher Abrufzeit die letzte Zeile, und das kann eine Wiederholung sein. Sie sind klein, und
doppelte Zeilen aus einem Neustart ändern dort kein Ergebnis.

```sql
OPTIMIZE TABLE echtzeit_aenderung PARTITION 202612 FINAL DEDUPLICATE
```

| Zweck | Befehl |
|---|---|
| Starten | `docker compose up -d clickhouse verarbeiter` |
| Fortschritt | `curl -s 127.0.0.1:8081/health` |
| Messbericht | `docker compose run --rm --no-deps verarbeiter messbericht -konfig /konfig/fahrtenschreiber.toml -von 2026-10-06 -bis 2026-10-12` |
| Neuaufbau einer Quelle | `docker compose stop verarbeiter`, dann `docker compose run --rm --no-deps verarbeiter neuaufbau -konfig /konfig/fahrtenschreiber.toml -quelle iris -von 2026-10-06 -bis 2026-10-06`, dann `docker compose start verarbeiter` |
| SQL-Konsole | `docker compose exec clickhouse clickhouse-client -u fahrtenschreiber --password "$CLICKHOUSE_PASSWORT" -d fahrtenschreiber` |

## Auskunft (Rekonstruktion von Reisen)

Der Dienst `auskunft` hält den DELFI-Fahrplan und die Echtzeit der zuletzt
gefragten Betriebstage im Speicher und beantwortet, wann man von A nach B
angekommen wäre: laut Soll, als realistischer Reisender mit dem damaligen Wissen
und rückblickend bestmöglich.

| Zweck | Befehl |
|---|---|
| Starten | `docker compose up -d auskunft` (lädt den Fahrplan beim Start, rund 2,5 GB) |
| Zustand | `curl -s 127.0.0.1:8082/health` (Fahrplanversion, Tage im Speicher) |
| Reise als Text | `docker compose exec -T auskunft /fahrtenschreiber reise -konfig /konfig/fahrtenschreiber.toml -von "Kassel Hbf" -nach "Göttingen" -ab "2026-10-06 08:00"` |
| Reise als JSON | `curl -s "127.0.0.1:8082/reise?von=Kassel%20Hbf&nach=G%C3%B6ttingen&ab=2026-10-06%2008:00"` |

- Orte: Haltestellenname (zuerst unter den eigenen Halten gesucht, „Hbf“ wird
  ausgeschrieben), Adresse mit Hausnummer oder Postleitzahl (Photon),
  Koordinate `lat,lon` oder `halt:<stop_id>`.
- Zeit: `JJJJ-MM-TT HH:MM` in Ortszeit oder RFC 3339.
- Die erste Anfrage zu einem Tag lädt dessen Echtzeit (06.10.2026: 35 Mio.
  Änderungen in 8 s). `auskunft.tage_im_speicher` begrenzt die Tage im Speicher.
- Einstellungen im Abschnitt `[auskunft]` (siehe Beispielkonfiguration):
  Umstiegszeiten, Fußwege, Suchfenster, Neuplanungen, Photon, Störungswörter.
- Laden eines Tages: Zuordnung fremder Echtzeit auf `auskunft.zuordnung_kerne` Kernen (4), der nächste
  Stapel kommt schon aus ClickHouse; 07.10.2026: 60 s für den 06.10. (46 Mio. Änderungen), vorher 100 s.
  Tage laden nacheinander, damit der Speicher nicht kurzzeitig über die Grenze steigt.
- Das Laden eines Tages läuft unabhängig von der Anfrage, die es auslöst: Beendet der Browser
  die Anfrage (andere Sicht, Zeitgrenze des Proxys), lädt der Tag fertig und liegt für die nächste
  Anfrage im Speicher. Weitere Anfragen nach demselben Tag warten auf dieses eine Laden.
  `auskunft.tag_laden_zeitlimit` (5 min, 10 s bis 2 h) begrenzt das Laden; die Zeit zählt ab
  Beginn des Ladens. Beendete Anfragen stehen als Info „Kartenanfrage beendet“ im Log.
- Profiler nur am internen Port: `curl -o cpu.prof "127.0.0.1:8082/debug/pprof/profile?seconds=60"`,
  auswerten mit `go tool pprof -top cpu.prof`; Speicher unter `/debug/pprof/heap`.
- Speicher (seit Version 0.3.24): Jeder Zwischenspeicher hat eine Grenze und meldet seine Größe unter
  `fahrtenschreiber_zwischenspeicher_bytes{speicher}`:

  | Speicher | Grenze |
  |---|---|
  | Echtzeit der Tage (`tage`) | `tage_im_speicher` Tage und `echtzeit_max_aenderungen` Änderungen |
  | Kartenlagen (`karte`) | `karte_zwischenspeicher_mb` (256 MB; eine Lage für ganz Deutschland mit allen Verkehrsmitteln rund 80 MB) |
  | Reisen abgeschlossener Tage (`reise_einzeln`) | `reise_einzeln_speicher_mb` (32 MB) |
  | gepackte Antworten (`gepackt`) | `antworten_gepackt_mb` (64 MB) |
  | Antworten der Abfragen (`abfrage`) | `editor.zwischenspeicher_max_mb` |
  | Reisezeiten (`reise_zeiten`) | `reise_zeiten_speicher` Ergebnisse |
  | aktive Fahrten je Tag | 40 Tage (je rund 3,7 MB) |

  Kleiner geworden: Wege der Gleis- und Straßendatei bleiben kodiert im Speicher (375 → 121 MiB, gemessen mit den
  Dateien vom 13.12.2026), Texte des Fahrplans liegen in großen Blöcken (nach dem Laden aus ClickHouse 1,3 statt
  10,7 Mio. Objekte, 112 MiB weniger), Fahrten nach trip_id in einer Liste statt einer Map (100 → 14 MiB).
- Speicherbereinigung: `GOGC` bleibt bei 100, `GOMEMLIMIT` steht auf dem lebenden Heap mal rund 1,3. Gemessen am
  17.12.2026 mit dem Programm und aufgenommenen Daten (Fahrplan, 20 Tage Echtzeit, Anfragen an Tafel, Karte und Reise
  im Wechsel, Windows-PC, Werte des Prozesses):

  | Programm und Einstellung | Speicher nach dem Laden | unter Last | Rechenzeit |
  |---|---|---|---|
  | vor diesen Änderungen, `GOGC=100`, `GOMEMLIMIT=12500MiB` (wie auf der VM) | 2,74 GiB | 7,85 GiB, bleibt | 146 s |
  | neu, `GOGC=100`, `GOMEMLIMIT=12500MiB` | 2,75 GiB | 5,13 GiB | 151 s |
  | neu, `GOGC=50` | 2,71 GiB | 4,17 GiB | 177 s |
  | neu, `GOGC=25` | 2,46 GiB | 3,36 GiB | 187 s |
  | neu, `GOGC=100`, `GOMEMLIMIT=3500MiB` | 2,75 GiB | 3,43 GiB | 154 s |

  Für oepnv.net mit 31 Tagen: `FS_AUSKUNFT_GOMEMLIMIT=4800MiB` und `FS_AUSKUNFT_SPEICHER=6g` (die Vorgaben in
  `compose.yml`) statt 12,5 GiB und 16g. Geschätzt, nicht gemessen: 31 statt 20 Tage legen rund 0,7 GB zu (rund
  60 MB je Tag), dazu Gleis- und Straßenwege (121 MiB) und die Zwischenspeicher bis zu ihren Grenzen; der lebende
  Heap liegt dann bei rund 3,7 GB. Steigt er über `GOMEMLIMIT`, räumt Go häufiger auf (höchstens die Hälfte der
  Rechenzeit), bis `FS_AUSKUNFT_SPEICHER` erreicht ist; der Wächter meldet vorher 85 % der Grenze.
- Prüfung der Suche nur am internen Port: `/debug/fahrt?tag=2026-10-06&linie=ICE%2018&halt=Hamburg` zeigt je
  Halt Soll, Ist und „bedient“, wie die Suche sie sieht; `/debug/zugang?ort=Hamburg%20Hbf` die Halte, mit
  denen Start oder Ziel beginnen, samt Fußwegen.

### Neustart und Aktualisieren ohne Unterbrechung

- Ablauf beim Start: Fahrplan (aus der Fahrplandatei, sonst aus ClickHouse), dann die Echtzeit der Tage für „jetzt“
  (heute, kurz nach Mitternacht auch gestern; offene Tage kommen immer aus ClickHouse, rund 15 s für einen ganzen
  Tag), danach im Hintergrund die abgeschlossenen Tage aus den Tagesdateien.
- `GET /bereit` (interner und öffentlicher Port) antwortet erst mit 200, wenn Fahrplan und die Tage für „jetzt“ im
  Speicher liegen; vorher 503 mit `fehlt` (etwa `["Echtzeit 2026-12-17"]`), immer mit `Cache-Control: no-store`.
  `/health` bleibt die Prüfung, ob der Dienst lebt (200, sobald der Fahrplan da ist).
- Beide nennen unter `veraltet` jeden offenen Tag, dessen Echtzeit seit `auskunft.echtzeit_veraltet_nach` (5 Minuten) nicht
  mehr nachlädt, etwa `["Echtzeit 2026-12-17, zuletzt nachgeladen 17.12.2026 08:05"]`. Der Status bleibt 200, denn die Seite
  zeigt den letzten Stand. `/health` nennt je Tag auch `nachgeladen`, `am_stueck` und die letzten `fehler`. Prometheus warnt nach
  zehn Minuten (`EchtzeitSteht`, aus `fahrtenschreiber_echtzeit_rueckstand_sekunden`).
- `auskunft.oeffentlich_ab` sagt, ab wann der öffentliche Port Verbindungen annimmt: `start` (sofort, Vorgabe), `bereit`
  (sobald `/bereit` 200 liefert) oder `geladen` (sobald auch die Tage aus `tage_vorladen` im Speicher liegen). Einmal offen,
  bleibt er es, auch während ein neuer Fahrplan lädt. Ein Eingang mit zwei Zielen nimmt so nie eine Auskunft, die noch lädt.
- Beim Beenden (SIGTERM) nimmt die Auskunft keine Verbindungen mehr an und beendet laufende Anfragen innerhalb von
  `status.abschaltfrist`. Offene Rechnungen von `/reise/zeiten`, die länger brauchen, gehen verloren; die Seite fragt neu.
- Zwei Auskünfte dürfen kurz nebeneinander laufen, auch mit demselben Ordner `auskunft.tag_dateien`. Fakten schreibt aber
  immer nur eine: Die zweite bekommt `editor.fakten_schreiben = false`, sonst zählten verdichtete Tabellen doppelt.
- Der zweite Stapel macht das beim Ausrollen selbst, siehe „Einrichten, ausrollen, zurück“ im Abschnitt „Zweiter Stapel“.

### Abstürze

Stürzt eine Anfrage oder eine Arbeit im Hintergrund ab, ist das nur ein Fehler dieser Anfrage oder dieses Durchlaufs
(`internal/absturz`). Es gilt weiter, was vorher galt, und der nächste Durchlauf versucht es wieder. Im Log steht „… abgestürzt“ mit
dem Stapel: `docker logs <container> 2>&1 | grep abgestürzt`.

An zwei Stellen beendet ein Absturz mit Absicht den Dienst: beim Laden eines Tages und beim Schreiben der Fakten. Dort könnte ein halber
Stand bleiben; nach dem Neustart prüft die Auskunft alles neu.

### Eingang mit Zwischenspeicher (vorbereitet, nicht in Betrieb)

`deploy/proxy/cache/` enthält einen Eingang, der die Antworten der öffentlichen Seite nach ihren Köpfen
zwischenspeichert (siehe „Zwischenspeicher und Köpfe“): nginx 1.29 statt Caddy, über den Digest festgelegt, dazu der
`nginx-prometheus-exporter` für Zähler. Er übernimmt alles aus `deploy/proxy/Caddyfile`: dieselben Namen (auth, next
mit Anmeldung über authentik, grafana/prometheus/status als Platzhalter, Bluesky unter oepnv.net, alles andere die
öffentliche Seite), dieselbe feste Adresse und dieselben Netze, `X-Forwarded-For` unverändert.

- Zwischenspeicher: nur für die öffentliche Seite, Schlüssel ohne Namen (alle Namen zeigen dieselbe Seite), höchstens
  2 GB auf einem Volume und 32 MB Schlüssel; veraltete Einträge prüft nginx mit `If-None-Match` (die Auskunft antwortet
  304) und liefert währenddessen den alten Stand (`stale-while-revalidate`, `proxy_cache_background_update`); gleiche
  Anfragen zugleich gehen nur einmal an die Auskunft (`proxy_cache_lock`). Die Kopfzeile `X-Cache` zeigt HIT, MISS,
  STALE, UPDATING oder REVALIDATED. Einen abgelaufenen Eintrag bekommt nur jemand, solange `stale-while-revalidate` es erlaubt
  (`proxy_cache_use_stale off`; mit `updating` oder `error` wäre es jeder Eintrag, gleich wie alt). Antwortet die Auskunft nicht, sieht
  der Besucher danach den Fehler statt eines alten Stands. `Date` nennt die Zeit der Auskunft, damit Browser das Alter richtig zählen.
- Geprüft am 17.12.2026 mit einem Stub, der die Köpfe der Auskunft sendet (`internal/frische`): Treffer innerhalb von
  max-age, veraltete Antwort in 3 ms mit Erneuern im Hintergrund, getrennte Formen je `Accept-Encoding` (gzip, zstd,
  ungepackt) mit eigenen ETags, 304 bei bekanntem ETag, `private` und Fehler nicht gespeichert, `X-Forwarded-For`
  unverändert, Namen, Anmeldung (302 zur Anmeldung ohne Sitzung, mit Sitzung Benutzer an next), Bluesky nur unter
  oepnv.net. 3 GB in 60 s durch den Zwischenspeicher: kein abgebrochener Abruf, nginx 27 MiB.
- Zähler: statt `caddy_http_*` liefert der `zaehler` `nginx_*` (Verbindungen, Anfragen) auf Port 9113; Dauer und Größe
  je Route meldet die Auskunft selbst. Prometheus muss das Ziel umstellen.
- Wechsel (nur auf Ansage, mit einem Rückweg, der von selbst greift): Dateien nach `/opt/oepnv-proxy` neben die
  bisherigen legen, `docker compose -f cache/compose.yml config` prüfen, dann in einem Schritt umschalten und prüfen:
  ```bash
  cd /opt/oepnv-proxy
  docker compose down && docker compose -f cache/compose.yml up -d
  ok=; for i in $(seq 1 30); do
    c=$(curl -s -o /dev/null -w '%{http_code}' -H 'Host: oepnv.net' 172.31.90.2/robots.txt)
    [ "$c" = 200 ] && ok=1 && break; sleep 1
  done
  [ -n "$ok" ] || { docker compose -f cache/compose.yml down; docker compose up -d; }
  ```
  Danach prüfen: `curl -sI -H 'Host: oepnv.net' 172.31.90.2/karte/konfig | grep -i 'x-cache\|cache-control'` (zweimal:
  MISS, dann HIT), `X-Forwarded-For` in den Zählern der Auskunft, Anmeldung auf next. Zurück: `docker compose -f
  cache/compose.yml down && docker compose up -d`. Die festen Verbindungen des vorgeschalteten Proxys bleiben beim
  Wechsel des Containers nicht bestehen; der Wechsel trennt laufende Abrufe einmal.

### Reisezeiten (Sicht „Reise“, seit 10.10.2026)

- `GET /reise/zeiten?von=&nach=&von_h=&bis_h=&tage=alle|werktag|samstag|sonntag`, mit `fortschritt=1` als
  NDJSON (Schritte, zuletzt `ergebnis` oder `fehler`). Je Abfahrtszeit im Raster (`auskunft.reise_zeiten_raster_min`)
  und abgeschlossenem Tag: Plan suchen, ihn mit `Reisender.fahre` in Wirklichkeit fahren, bei einem Riss die
  nächstbeste Verbindung nach Ist-Zeiten.
- `von` und `nach` nennen, wohin die Eingabe aufgelöst wurde: `name`, `gemeinde`, `herkunft`. Tragen mehrere Städte den
  Namen („Frankfurt“), gilt der Bahnhof der Stadt mit den meisten Fahrten, und `auch` nennt die der anderen (`eingabe`
  `halt:<stop_id>`, `name`, `gemeinde`). Umlaute zählen ausgeschrieben gleich („koeln“). Was kein Halt ist, geht an die
  Adresssuche; ohne Hausnummer oder Komma gelten nur Treffer in `auskunft.photon_laender`, keine Läden und Büros.
- Jede Fahrt (`ergebnis.abfahrten[].fahrten[]`) nennt die Fahrten ihres Plans als `abschnitte`
  (`linie`, `von`, `nach` mit dem Namen der Station, `soll_ab`, `soll_an`, `ist_ab`, `ist_an` als `HH:MM`, `ausfall`),
  ohne Fußwege. `ist_*` sind `null` ohne Echtzeit oder bei Ausfall; sie stehen auch für Abschnitte nach einem Riss,
  die der Reisende nicht mehr fuhr, damit die Seite je Abschnitt zählen kann, wie oft er zu spät kam. Mit
  `gerissen` nennt `riss` den Halt, an dem der Plan riss: den geplanten Ausstieg der zuletzt gefahrenen Fahrt
  (gleich `abschnitte[k].nach`), ohne gefahrene Fahrt den Einstieg der ersten.
- Je Tag stehen nur die Abfahrten im Raster. `weitere` zählt je Fahrt, wie viele Abfahrten laut Plan bis zur nächsten
  gezeigten noch liegen; fehlt es, dauert die Reise länger als 90 Minuten, und es ist nicht gezählt. `stichprobe` ist wahr,
  sobald irgendwo welche fehlen (U3 und U6 zwischen Marienplatz und Sendlinger Tor).
- Zugnamen: `zug` nennt einen Zug wie auf Anzeige und Fahrkarte, im Fernverkehr Gattung und Zugnummer („ICE 556“), sonst die
  Linie. Es steht in `/reise/zeiten`, `/reise/einzeln`, `/karte/tafel`, `/karte/halt`, `/karte/fahrzeug`, `/zug` und in den
  Kacheln der Karte, wenn es von `linie` abweicht; `/editor/werte` und die Listen von Erkunden nennen es `anzeige`. `linie`,
  `nummer` und die Werte der Dimensionen bleiben, wie sie sind: An ihnen hängen Adressen und Bedingungen.
- Ziele: `ziel_name` ist der letzte Halt, ausgeschrieben (`internal/rekonstruktion/anzeige.go`): die Stadt vor
  „Hauptbahnhof“, Kennzeichen und Abkürzungen der Stadt voll, wenn der Halt in ihr liegt, ohne Zeichen für S- und U-Bahn.
- Fuhr der Reisende (nach Plan oder nach dem Riss) mit einem Verkehrsmittel ohne Echtzeit, ist der Ausgang
  unbekannt: `ohne_echtzeit: true` und `ist_min: null`. Vorher stand dort das Soll dieser Fahrt, und die Reise zählte
  als pünktlich. `ist_min: null` ohne `ohne_echtzeit` heißt weiter: nicht angekommen. Gemessen auf der Aufnahme
  13.11. bis 15.12.2026 (7 bis 9 Uhr, 18 Tage): Kassel Hbf → Göttingen 129 von 144 Fahrten ohne Echtzeit (RE98 und
  RT5 bis Wilhelmshöhe; Tage vor dem Fahrplanwechsel am 13.12. haben kaum passende Echtzeit, Issue #19), Berlin Hbf →
  Potsdam Hbf 13 von 144.
- Jede Rechnung läuft als Auftrag (höchstens `auskunft.reise_zeiten_auftraege` zugleich, längstens
  `auskunft.reise_zeiten_frist`); gleiche Anfragen teilen sich einen. Fragt `auskunft.reise_zeiten_verlassen` (10 s) lang
  niemand mehr nach, endet die Rechnung; ihre fertigen Tage bleiben im Zwischenspeicher. Auch eine einzelne Reise
  (`/reise/einzeln`) hört auf zu suchen, sobald ihre Anfrage endet; davon rechnen `auskunft.reise_einzeln_gleichzeitig`
  (1) zugleich, weitere warten.
- Eine Rechnung nimmt ihre Tage der Reihe nach und liest so jeden Tag höchstens einmal aus seiner Datei. Gestern und heute
  weichen dabei nie aus dem Speicher: Karte und Tafel brauchen sie, und sie laden 10 bis 17 s aus ClickHouse. Solange ein
  neuer Fahrplan neben dem alten lädt, wartet jede Reise.
- Die Verbindungen reichen zuerst nur eine Stunde und die Luftlinie mit 100 km/h über die letzte Abfahrt hinaus; reicht das
  nicht, verdoppelt sich das Fenster bis `auskunft.reise_zeiten_spanne`. Das Ergebnis ist dasselbe wie mit dem vollen Fenster. Mit `fortschritt=1`
  antwortet die Auskunft in Abschnitten von `auskunft.reise_zeiten_abschnitt` (Vorgabe 2 s) und schließt mit
  `{"weiter": n, "auftrag": id}`; die Seite fragt mit `ab=n&auftrag=id` weiter. Grund: ein vorgeschalteter Proxy gibt eine
  Antwort erst am Ende weiter und bricht lange Antworten ab. Eine fertige Rechnung bleibt
  `auskunft.reise_zeiten_nachlauf` abrufbar.
- Beim Start lädt die Auskunft nach den Tagen für „jetzt“ die `auskunft.vorladen_tage` (Vorgabe 7) jüngsten
  abgeschlossenen Tage, solange sie neben ihnen in den Speicher passen (`auskunft.tage_im_speicher`,
  `auskunft.echtzeit_max_aenderungen`); sonst Log „Vorladen abgeschlossener Tage beendet“. Je Tag 12–75 s, am
  10.10.2026 waren alle Tage gut drei Minuten nach dem Start geladen (gut 4 GiB). Danach braucht eine neue Strecke
  von 5 bis 22 Uhr über vier Tage rund 5–10 s.
- Speicher (seit 11.10.2026): eine Echtzeitangabe belegt 8 Byte (Abrufzeit in Schritten von
  `auskunft.echtzeit_abruf_raster`, Vorgabe 5 s, Position und Status in einem Feld); Tage vor gestern gibt die
  Auskunft nach dem Laden frei von allem, was nur zum Nachladen dient (Zuordnung fremder Quellen, IRIS-Index),
  und legt ihre Änderungen am Stück ab (eine Liste je Tag mit sortiertem Verzeichnis der Fahrten, Quelle als
  Nummer). Wiederholte Angaben bleiben (seit Version 0.15.5): Aus ihnen liest die Auskunft, dass ein Zug schon da
  war; ohne sie änderten rund 130 Fahrten je Tag beim Abschließen ihre Zeiten. Log „Echtzeit eines Tages kompakt
  abgelegt“. Ein gewöhnlicher Tag braucht so rund 100 MB, 28 Tage für Reise rund 3 GB plus
  1,1 GB Fahrplan. Auf dem Server: `tage_im_speicher = 31`, `echtzeit_max_aenderungen = 450000000`,
  `vorladen_tage = 28`. Ist `reise_zeiten_max_tage + 2` größer als `tage_im_speicher`, warnt die Auskunft beim
  Start („Reise rechnet über mehr Tage, als im Speicher bleiben“): dann lädt jede neue Strecke ältere Tage nach.
- Tagesdateien (seit 11.10.2026): Jeder abgeschlossene Tag kommt zusätzlich als Datei nach `auskunft.tag_dateien`
  (compose.yml: `/tage`, auf dem Server `/daten/fahrtenschreiber/daten/tage`, vorher anlegen mit
  `sudo install -d -o 65532 -g 65532 /daten/fahrtenschreiber/daten/tage`). Nach einem Neustart liest die Auskunft
  die Tage von dort: 0,75 s je gewöhnlichem Tag statt 13–70 s aus ClickHouse, der 06.10. 2 s statt 76 s. Größe mit
  `tag_dateien_kompression = "standard"` (zstd): rund 55 MB je Tag, 06.10. 145 MB. Logs: „Tagesdatei
  geschrieben“, „Echtzeit eines Tages aus der Tagesdatei geladen“, „Tagesdatei passt nicht mehr“ (andere
  Fahrplanversion, anderes Raster, andere Echtzeitquellen oder höherer `tag_dateien_stand`; der Tag kommt dann aus
  ClickHouse und die Datei wird neu geschrieben). Fahrten stehen in der Datei mit dem Hash ihrer trip_id, weil
  ClickHouse den Fahrplan bei jeder Ladung in anderer Reihenfolge liefert. Je Fahrt prüft ein Abdruck der
  Sollzeiten, ob die Verspätungen noch passen. Fahrten mit geänderten Sollzeiten bleiben ohne Echtzeit, sichtbar im
  Log als `fahrten_ohne_echtzeit_wegen_geaenderter_sollzeiten`; bei gleicher Fahrplanversion ist der Wert 0 (seit
  12.10.2026, siehe „Fahrten ohne Sollzeiten“). Sind es mehr als `tag_dateien_max_abweichend` (1000), kommt der
  Tag aus ClickHouse. Dateien, die `tag_dateien_tage` (35) zurückliegen, löscht die Auskunft.
  **Nach einer Änderung am Laden der Echtzeit `auskunft.tag_dateien_stand` erhöhen.** Der erste Start danach liest die Tage zum Vorladen
  aus ClickHouse statt aus den Dateien (auf dem Server 21 bis 40 s je vollem Tag, einer nach dem anderen), ältere bei der ersten Frage
  oder nachts um `auskunft.reise_zeiten_nacht_stunde`.
- Fahrplandatei (seit Version 0.3.15): Neben den Tagesdateien liegt der fertig vorbereitete Fahrplan
  (`fahrplan-<auskunft.fahrplan_quelle>.fsplan`, Sollzeiten ersetzt, Gattungen aus IRIS, Linien ohne Gleis als Bus).
  Beim Start fragt die Auskunft ClickHouse nur nach der neuesten Version; passt die Datei dazu, liest sie den
  Fahrplan von dort. Gemessen am 17.12.2026 mit dem DELFI-Fahrplan (3,64 Mio. Fahrten, 40 Mio. Halte): Datei 185 MB,
  aus ClickHouse 17 bis 20 s (darin eine Abfrage über 4,6 GiB), aus der Datei 2,2 s, danach 1,5 s für die Fußwege. Die Datei gilt nicht mehr bei
  einer neuen Version, anderer Quelle oder anderen Einstellungen der Vorbereitung (`sollzeiten_*`,
  `echtzeit_zuordnung`-Regeln, `linien_ohne_gleis`, `iris_gattungen*`); dann lädt die Auskunft aus ClickHouse und
  schreibt die Datei neu. Logs: „Fahrplan aus der Fahrplandatei gelesen“, „Fahrplandatei geschrieben“, „Fahrplandatei
  passt nicht“. Die Gattungen aus IRIS und die Typen aus der Streckendatei sind so alt wie die Datei, wie bei einer
  Auskunft, die seit dem Laden der Version läuft. Von Hand erneuern: Datei löschen und die Auskunft neu starten.

## Öffentliche API

`/api/v1` beantwortet Fragen von Programmen, ohne Anmeldung und ohne Schlüssel. Die Beschreibung steht an einer Stelle,
`internal/api/vertrag`: Endpunkte, Parameter und Antworten. Daraus entstehen die Prüfung der Parameter, die OpenAPI-Datei
`/api/v1/openapi.json` und alle weiteren Zugänge; `TestAntwortenPassenZurBeschreibung` prüft jede Antwort gegen diese Datei.
Die Seite `/api` der Oberfläche erklärt sie Besuchern.

| Adresse | Frage | Kosten |
|---|---|---|
| `/api/v1/suche?text=` | Halte, Orte, Linien, Züge | Arbeitsspeicher; Orte einmal am Tag aus der Datenbank |
| `/api/v1/abfahrten?halt=&zeit=` | Abfahrten und Ankünfte, jetzt oder früher | Arbeitsspeicher; ein Tag, der dort fehlt, zählt als teuer |
| `/api/v1/puenktlichkeit?ort=&halt=&linie=&zug=&von=&bis=&je=` | Pünktlichkeit, auch je Stunde, Wochentag, Tag | teuer (eine Abfrage) |
| `/api/v1/fahrt?zug=&tag=` | eine Fahrt mit allen Halten | wie Abfahrten |
| `/api/v1/reise?von=&nach=` | wie verlässlich eine Reise ist | eigene Rechnung, Status 202, solange sie läuft |
| `/api/v1/aufzuege?halt=` | Aufzüge und Rolltreppen | teuer |
| `/api/v1/daten` | Zeitraum, Quellen, Lizenzen, Namensnennung | teuer |

- **Zwischenspeicher:** Antworten über abgeschlossene Tage gelten draußen lange, aber nur unter einer Adresse mit festem Tag. Meint
  die Frage heute, gestern oder jetzt, auch ohne Angabe, gilt die Antwort höchstens bis zur Mitternacht des Tages, an dem die Frage
  begann, danach darf sie niemand mehr ausliefern (`must-revalidate`). Der Eingang speichert sie gar nicht (`X-Accel-Expires: 0`), denn
  nginx gäbe sie beim Erneuern und bei Fehlern auch abgelaufen weiter; die API hat dafür ihren eigenen Zwischenspeicher.
- **Stabil:** Felder kommen dazu, keines fällt weg oder ändert seinen Sinn. Alles andere wäre `/api/v2`. Die übrigen Adressen
  (`/karte/…`, `/erkunden/…`) gehören der Oberfläche und ändern sich ohne Ankündigung.
- **Fehler** haben immer dieselbe Form: `fehler` (was nicht stimmt), `hilfe` (was hilft, oft mit Vorschlägen), `art`, `parameter`.
- **Grenzen je Besucher** (`[api]`): `je_minute` 60 Fragen, davon `teuer_je_minute` 20 teure, `reisen_je_stunde` 20 neue Reisen.
  Danach 429 mit `Retry-After`. Antworten aus dem Zwischenspeicher der API zählen nicht als teuer. Die teuren Fragen eines
  Besuchers laufen nacheinander, und seine nächste kommt erst dran, wenn der Platz der vorigen ausgeruht hat. Der Besucher ist die erste
  Adresse in `api.ip_kopf` (`X-Forwarded-For`), bei IPv6 sein Netz /64. Gespeichert wird sie nirgends: Im Arbeitsspeicher
  steht ein Kurzzeichen aus Adresse und einem Zufallswert, der mit dem Neustart wechselt.
- **Grenzen für alle zusammen** schützen die Seite, auch wenn viele Adressen zugleich fragen: `gleichzeitig` 2 leichte
  Fragen und `teuer_gleichzeitig` 1 teure, höchstens `kerne` 1 Kern in ClickHouse. Von den vier Plätzen der Datenbank (`editor.gleichzeitig`)
  belegt die API so höchstens einen. Ein Platz ruht nach einer Antwort so lange, wie sie gerechnet hat, höchstens
  20 Sekunden (nur das Laden eines alten Tages dauert länger). Alle warten der Reihe nach; wer `warten` (30 s) lang keinen Platz bekommt,
  erhält 429. `Retry-After` nennt den Rest der Ruhe, zwei Sekunden früher: Wer dann wiederkommt, steht schon in der Schlange. Unter 20 s
  sollte `warten` nicht liegen, sonst bekommt 429 auch, wer allein eine Frage nach der anderen stellt. Fehlte ein Platz für eine leichte
  Frage, zählt sie nicht gegen `je_minute`; fehlte einer für eine teure, zählt sie nicht gegen `teuer_je_minute`.
- **Reisen** der API rechnen einzeln (`reisen_gleichzeitig`) und nur, solange auf der Seite keine Reise rechnet. Beginnt dort
  eine, bricht der laufende Tag der API sofort ab und beginnt danach neu. Nach jedem Tag ruhen sie so lange, wie er gerechnet hat. Sie zählen nicht gegen `auskunft.reise_zeiten_auftraege`
  und kommen nicht in das nächtliche Ergänzen. Am Stück rechnet die API höchstens `reise_frist` (5 min) an einer Reise; fertige Tage bleiben
  gespeichert, die nächste Frage setzt dort fort. Fragt die Seite nach derselben Reise, rechnet sie selbst; fertige Tage teilen sich
  beide. Je Besucher rechnet eine Reise zugleich, und die nächste beginnt erst nach einer Pause: so lange, wie die vorige rechnete,
  mindestens 20 Sekunden, höchstens 5 Minuten. Alle anderen kommen nach 15 Sekunden wieder und sind so dazwischen dran. Adressen mit Straße löst die API nicht auf, denn die Adresssuche (Photon) gehört
  einem Dritten.
- **Quellen und Lizenzen** nennt `internal/api/quellen.go`. Eine neue Quelle, aus der Antworten entstehen, gehört dorthin.
  Die Daten gehen unter CC BY-SA 4.0 hinaus. Ausgenommen ist, was aus IRIS kommt: Zum Zugang ohne Schlüssel nennt die Bahn keine Lizenz.
  Beides steht in `internal/api/vertrag/lizenz.go` und von dort in jeder Antwort (`nennung`), in der OpenAPI-Datei, in
  `/llms.txt`, in der Anleitung des MCP-Servers und in `oepnv hilfe`.
- **Beispiele** in der Beschreibung sind echte Antworten aus `internal/api/vertrag/beispiele`. Hat eine Antwort ein neues Feld,
  schlägt `TestBeispieleGelten` fehl, bis sie neu aufgenommen sind:
  `OEPNV_AUFNEHMEN=https://oepnv.net go test ./internal/api/vertrag -run Aufnehmen`.
- **MCP-Server** unter `/mcp` (Streamable HTTP, nur `POST`) und mit `oepnv mcp` über stdio: dieselben Fragen als Werkzeuge für
  KI-Programme (`internal/api/mcp`), nach der Spezifikation 2026-07-28 ohne Sitzung, dazu die Fassungen davor mit `initialize`.
  Er teilt sich Grenzen und Plätze mit `/api/v1`. Jede Nachricht zählt als eine Frage, auch die Liste der Werkzeuge, und zwar
  bevor der Server sie liest. Eine Nachricht hat höchstens 32 KB und muss in 10 Sekunden da sein, sonst endet die Verbindung. Wer keine
  Frage mehr frei hat, dessen Nachrichten liest der Server nur bis 4 KB: Ein Werkzeug antwortet dann mit Status 200 und dem Grund als
  Ergebnis (`isError`), die Liste der Werkzeuge mit einem Fehler von JSON-RPC, der Anfang einer Sitzung ganz normal. Längere bekommen 429.
  Ein 429 auf alles beendete in älteren Python-Programmen die Sitzung. Ein Werkzeug antwortet nach höchstens 55 Sekunden, denn viele
  Programme geben nach 60 auf; was bis dahin geladen ist, bleibt. Antworten lassen Leeres und Koordinaten weg und zeigen zehn Einträge.
- **`/llms.txt`** führt KI-Programme zu API und MCP-Server.
- **`oepnv`** (`cmd/oepnv`) fragt die API auf der Kommandozeile. Veröffentlichen: Actions, „oepnv bauen“, „Run workflow“, ein Tag
  angeben (leer: das neueste). Der Lauf hängt sechs Dateien und ihre Prüfsummen an ein GitHub-Release, zunächst als Entwurf.
  Danach laden Verweise wie `https://github.com/oepnvnet/server/releases/latest/download/oepnv-linux-amd64` immer die neueste.
  `OEPNV_ADRESSE` nennt eine andere Instanz.
- **Abschalten:** `api.aktiv = false`, ohne Neubau auch `FS__API__AKTIV=false`.
- **Beobachten:** `fahrtenschreiber_api_abgewiesen_gesamt` und `fahrtenschreiber_http_anfrage_sekunden{route=~"GET /api/.*"}`.
  Leichte Fragen haben keine Grenze, wie viele ein Besucher zugleich stellt. Kommt ihre Dauer in die Nähe einer Sekunde, kann einer die
  anderen verdrängen; dann braucht es auch dort eine Reihenfolge je Besucher. Die Dauer samt Warten auf einen Platz zeigt
  `histogram_quantile(0.95, sum by (le, route) (rate(fahrtenschreiber_http_anfrage_sekunden_bucket{route=~"GET /api/v1/(suche|abfahrten|fahrt)"}[1h])))`.

Lasttest vom 24.12.2026 (damals mit zwei Kernen je Frage, höchstens 2 Sekunden Ruhe und 3 Sekunden Warten, heute ist die API sparsamer), lokal mit den Daten der laufenden Seite (17. bis 23.12.) und den Grenzen der VM (5 GiB, 2 Kerne):
Besucher der Seite allein und neben Programmen, die mit 64 Fragen zugleich aus 200 Adressen fragen, ohne auf `Retry-After` zu
hören. Mittlere Antwortzeit der Seite, dahinter der Wert, unter dem 95 % liegen:

| Seite | allein | neben der API | neben der API, Grenzen aus |
|---|---|---|---|
| Abfahrtstafel | 0,10 s (0,47) | 0,14 s (0,34) | 0,43 s (0,21) |
| Karte | 0,02 s (0,10) | 0,04 s (0,13) | 0,06 s (0,05) |
| Ort auswerten | 0,09 s (0,22) | 0,14 s (0,31) | 1,24 s (0,20) |
| Reise, Tage im Speicher, neben 16 Reisen der API | 0,18 s | 0,24 s | nicht gemessen |

Keine Anfrage der Seite schlug fehl, der Speicher blieb bei höchstens 3,8 GiB. In der letzten Spalte steht in Klammern der
Mittelwert ohne API aus demselben Lauf, denn der Rechner war dabei stärker belegt.

## Zwischenspeicher und Köpfe

Seit Version 0.3.21 setzt eine gemeinsame Schicht (`internal/frische`) für jede Antwort der Auskunft
`Cache-Control`, einen starken `ETag`, beantwortet `If-None-Match` mit 304 und packt Text ab 1 KiB mit zstd oder gzip
(nach `Accept-Encoding`, mit `Vary: Accept-Encoding`; jede gepackte Form hat ihren eigenen ETag mit `-zs` bzw. `-gz`).
Jede Route nennt bei der Anmeldung ihre Klasse; ohne Klasse lässt sie sich nicht anmelden, und
`TestAuskunftNurMitKlassen` findet jede Stelle, die die Schicht umgeht. Fehler (4xx, 5xx) und Weiterleitungen tragen
immer `no-store`. Antworten auf POST bekommen keinen ETag.

| Klasse | Cache-Control (Vorgaben) | Routen |
|---|---|---|
| abgeschlossen | `public, max-age=3600, stale-while-revalidate=3600` (`auskunft.cache_abgeschlossen`, `cache_abgeschlossen_veraltet`) | Klasse „nach Tag“ über abgeschlossene Tage |
| nach Tag | wie „laufend“, aus endgültigen Tagen wie „abgeschlossen“ | `/karte/tafel`, `/reise/einzeln`, `/karte/lage`, `/karte/halt`, `/karte/anschluesse`, `/karte/prognosen`, `/karte/fahrzeuge/…`, `/karte/fahrzeug`, `/karte/linie/fahrzeuge`, `/karte/ausfaelle/…` (der laufende Stand gilt genau bis zum nächsten: `max-age` bis dahin, `stale-while-revalidate` höchstens 5 s), `/karte/baustellen`, `/karte/baustelle` (Fenster samt `verspaetung_puffer` vor gestern), aus den Fakten `/zug`, `/linie`, `/muster/zusammenhang`, `/vorschau.png`, `/teilen/{z}/vorschau.png` (jeder Tag des gefragten Zeitraums abgeschlossen) |
| laufend | `public, max-age=5, stale-while-revalidate=30` (`auskunft.cache_laufend`, `cache_laufend_veraltet`) | `/start/zahlen`, `/start/live`, `/karte/konfig`, `/karte/warnungen`, `/muster/zahlen` (auch zu einem alten Tag stehen darin die Aufzüge von jetzt) |
| Minute | `public, max-age=60, stale-while-revalidate=60` | `/erkunden/…`, `/muster/…` (POST), `/editor/…`, `/muster/nutzung`, `/muster/anlagen/uebersicht`, `/muster/anlagen/meldungen` |
| Stunde | `public, max-age=3600, stale-while-revalidate=3600` | `/api/v1/openapi.json`, `/reise/zeiten` (Ergebnis bis gestern; längstens eine Stunde ab der ältesten Rechnung darin, mit Tagen, die sich noch ändern, 15 Minuten), `/muster/zusammenhaenge`, `/karte/namen`, `/karte/strecken-odbl.json.gz`, `/teilen/{z}`, `/robots.txt`, `/sitemap.xml` |
| Datei | `public, max-age=31536000, immutable` | `/assets/…` (Hash im Namen) |
| Seite | `no-cache` (jedes Mal fragen, unverändert 304) | `/`, `/ort/…`, `/verbindung`, `/zahlen`, Dateien der obersten Ebene, Weiterleitungen alter Adressen |
| privat | `private, no-store` | `POST /statistik/ereignis` |
| nie | `no-store` | `/reise/zeiten?fortschritt=1` (Abschnitte), `/api/v1/reise`, solange sie rechnet, `/bereit`, `/health`, `/metrics`, `/reise`, `/debug/…`, `/fakten/neu`, unbekannte Adressen |

- `/api/v1/…`: über abgeschlossene Tage wie „abgeschlossen“, sonst genau so lange, wie die Antwort im Zwischenspeicher der
  API noch gilt (15 s bis 30 min).
- **Älter als eine Stunde gibt es nichts** (`frische.Hoechstens`): Kein Speicher im Dienst gibt eine Antwort aus Tagen oder Fakten heraus,
  deren Rechnung länger her ist, gleich wie oft jemand fragt. Entsteht sie aus einem Ergebnis im Speicher, erbt sie dessen Alter. Der ETag
  aus dem Stand der Daten wechselt jede Stunde, je Adresse zu einer anderen Minute, damit nicht alles zugleich neu rechnet. Eine
  Änderung, die der Dienst nicht bemerkt, ist so nach einer Stunde im Dienst und nach zwei beim Besucher weg, dazu höchstens eine Stunde
  `stale-while-revalidate`. In den Auswertungen zählt die Stunde ab dem Ende der Abfragen, und Vorschaubilder hängen bis zu fünf Minuten länger.
  Die Grenze gilt für Antworten, nicht für das, woraus sie entstehen: geladene Tage und ihre Dateien, und Reisezeiten fertiger Tage in der
  Datenbank. Die ändern sich nur mit `auskunft.tag_dateien_stand` und `reise_zeiten_stand`.
- Dieselbe Stunde gilt für die älteren Tage der Startseite, den letzten Stand von `/start/zahlen` und `/start/live`, wenn die Datenbank
  nicht antwortet (danach 503), die Liste der Gemeinden der API und den Beginn der Aufzeichnung. Die Tage der Startseite, die Gemeinden und
  der Beginn entstehen auch neu, sobald der Zähler des Beiwerks steigt. `auskunft.cache_abgeschlossen` und `cache_abgeschlossen_veraltet`
  dürfen höchstens eine Stunde sein; mit mehr startet der Dienst nicht.
- Eine neue Datei mit Wegen gilt für Fahrzeuge zu alten Zeitpunkten und den Weg einer Linie sofort: Die erste Frage wartet, bis sie gelesen
  ist (einige Sekunden). Der laufende Stand wartet nicht.
- Endgültig ist eine Antwort aus der Echtzeit nur, wenn alle ihre Betriebstage abgeschlossen und vollständig waren, als die Rechnung
  sie zum ersten Mal las, gleich nach welchem Datum jemand fragt (`internal/rekonstruktion/herkunft.go`). Ein alter Tag, für den
  noch Echtzeit ankommt, und ein Tag, der erst während der Rechnung schließt, ergeben eine vorläufige Antwort. Die Speicher im Dienst
  halten dasselbe fest: Lagen, einzelne Reisen, Prognosen und vergangene Stände der Fahrzeugkarte aus offenen Tagen rechnen neu, sobald
  einer dieser Tage neue Meldungen hat oder schließt, höchstens einmal je Minute und nur, wenn jemand fragt. Reisen über mehrere Tage
  gelten vorläufig 15 Minuten, längstens bis einer ihrer Tage schließt.
- Gleiche Fragen zur selben Zeit rechnet der Dienst einmal: Lagen, einzelne Reisen an abgeschlossenen Tagen, Prognosen (`merke`) und Stände der
  Fahrzeugkarte. Die übrigen warten. Ändert sich währenddessen einer der Tage oder das Beiwerk, zählt für sie erst die nächste Rechnung.
- Was eine Antwort außer den Tagen formt, heißt Beiwerk: Fahrplan, Namen der Stationen und Gemeinden, Wege auf Gleis und Straße, Längen
  der Fahrten, zurückgesetzte Fakten. Lädt oder ersetzt die Auskunft davon etwas, steigt ein Zähler (`BeiwerkNeu`). Er steht in jedem ETag
  aus dem Stand der Daten und neben jeder Antwort im Speicher, auch bei den Auswertungen und in der API: Danach rechnet alles einmal neu. Eine neue Datei
  mit Gleisen liest dafür eine Anfrage, die übrigen warten, und was zu einem Fahrplan entsteht, der nicht gilt, zählt nicht.
  Fehlt etwas davon noch, etwa nach einem Start, oder ändert es sich während der Rechnung, ist die Antwort vorläufig. Der Zähler beginnt
  mit jedem Start neu; ETags von davor gelten dann nicht mehr. In den Auswertungen gilt nach jeder Änderung fünf Minuten lang nichts als
  abgeschlossen, denn so lange endet vielleicht noch eine Rechnung von davor.
- Ist eine eingestellte Datei mit Wegen (`auskunft.karte_strecken_datei`, `karte_strassen_datei`) noch nie lesbar gewesen, bleiben Lage
  und Fahrzeuge kurz. Wer ohne sie auskommt, leert die Einstellung.
- Scheitert eine Abfrage nebenbei, ist die Antwort auch vorläufig und bleibt in keinem Speicher (`vermisst`): Gleise (Tafel, einzelne
  Reise, `/api/v1/abfahrten`, `/api/v1/fahrt`) und Störungsmeldungen einer einzelnen Reise.
- Sekunden in einer Frage zählen: Um 8:05:30 ist der Zug um 8:05 weg. Nur `/karte/lage` zählt je Minute, damit alle Besucher einer Minute
  sich eine Rechnung teilen, und rechnet dann mit der vollen.
- Ein Zeitpunkt in der Zukunft und Tage, die der Fahrplan nicht kennt, gelten wie „laufend“, bis sie vorbei sind.
- ETag ohne Rechnung: Tafel, Reise, Lage und Fahrzeuge aus endgültigen Tagen bilden ihren ETag aus Fassung des Programms, Fahrplan,
  Stand der Tagesdateien (`tag_dateien_stand`, Echtzeitplan, Raster), Beiwerk, der Anfrage und der laufenden Stunde. Kennt der Browser oder der Proxy ihn, antwortet die
  Auskunft 304, bevor sie etwas rechnet. Alle anderen Antworten bekommen einen ETag aus ihrem Inhalt (xxhash).
- Gepackte Antworten mit festem ETag bleiben bis `auskunft.antworten_gepackt_mb` (64 MB) im Speicher (Zähler
  `fahrtenschreiber_zwischenspeicher_*{speicher="gepackt"}`), damit dieselbe große Antwort nicht jedes Mal neu gepackt
  wird.
- Die Länder-Sperre antwortet mit 403 und `no-store`; ein Zwischenspeicher davor kann gesperrten Besuchern aber schon
  gespeicherte öffentliche Antworten geben (alle Antworten außer „privat“ sind für alle gleich).

## Zahlen live

- Die Sicht „Zahlen“ aktualisiert sich selbst, solange sie offen und sichtbar ist:
  - **Livezahlen** alle `editor.ansicht_zahlen_live_ms` (3000; 0 schaltet ab): Datenpunkte, Rate je Sekunde, Größe der
    Datenbank, Änderungen je Echtzeitquelle und die Tabellen. Quelle ist `GET /start/live`; der Dienst misst höchstens
    alle `auskunft.live_takt` (2 s, `system.parts` und ein Zähler je Quelle, einige Millisekunden), gleich wie viele
    Besucher fragen, und rechnet die Rate aus den Messungen der letzten `auskunft.live_fenster` (3 Minuten). Die Quellen
    liefern in Paketen (DELFI alle 2 Minuten), ein langes Fenster glättet. Der Zähler läuft zwischen den Messungen mit
    der Rate weiter und springt nie zurück.
  - Seit Version 0.3.19 misst der Takt nur, solange in den letzten `auskunft.live_ruhe` (Vorgabe 1 Minute) jemand
    `/start/live` gefragt hat; sonst einmal je `live_fenster`, damit die Rate für den nächsten Besucher einen Bezug hat.
    Vorher maß er rund um die Uhr: 1.080 Abfragepaare je Stunde, 2.057 s ClickHouse in 7 Tagen. Die Antwort trägt
    die Klasse „laufend“ (siehe „Zwischenspeicher und Köpfe“), ein Zwischenspeicher davor beantwortet die übrigen Abrufe.
  - **Alle Abschnitte** alle `editor.ansicht_zahlen_auffrischen_s` (60; 0 schaltet ab) im Hintergrund, ohne Ladeanzeige und
    ohne neue Wachstumsanimation; nicht, solange ein Element des Inhalts den Fokus hat. Die Güte der Prognosen bleibt stehen.

## Nutzung der Seite zählen (Besucher, Suchen, Verbindungen)

- `[statistik]` schaltet das Zählen ein (Vorgabe: an) und steuert Muster für Roboter und Mobilgeräte, erlaubte Meldungen,
  Grenzen und die Auswertung. Die Auswertung steht in „Zahlen“ unter „Wer die Seite nutzt“ (`GET /muster/nutzung`).
- Datenschutz: Es gibt keine Cookies und keine gespeicherten Adressen. Ein Besucher ist ein Kurzzeichen
  (HMAC über Adresse und Browserkennung mit einem Zufallswert, der nur im Arbeitsspeicher steht und mit dem Tag
  wechselt); es verlässt den Arbeitsspeicher nie. In die Tabelle `nutzung` gehen nur Summen je Tag, Art und Name.
  Roboter und Link-Vorschauen (`statistik.bots`) und Besucher mit „Do Not Track“ oder Global Privacy Control
  (`statistik.dnt`) zählen nicht. Die Adresse kommt aus der Kopfzeile `statistik.ip_kopf` (der Proxy setzt `X-Real-Ip`).
  Nach einem Neustart des Dienstes beginnt der Tag mit neuem Zufallswert; wer vorher und nachher kommt, zählt zweimal.
- Gezählt wird: Besucher und Aufrufe der Seiten (`/`, `/ort/…`, `/verbindung`, `/zahlen`), Gerät (Mobil, Computer), Herkunft der Verweisung (nur der
  Rechnername), gewählte Sichten, ausgewählte Suchtreffer (nur der Treffer, nie der getippte Text),
  gefragte Verbindungen (nur Haltestellen mit Namen; Adressen und Koordinaten zählen ohne Namen), geöffnete Abfahrtstafeln,
  geteilte und geöffnete Teilen-Links und die Vorschau-Abrufe der Messenger.
- Weitere Zahlen: Stunde des Tages (Ortszeit), Wochentag und Sprache des Browsers je Aufruf; gewählter Zeitraum (heute,
  gestern, anderer Tag, Zeitraum) und Verkehrsmittel der Auswahl; nachgefahrene Abfahrten; Antwortzeiten je Abfrage des
  öffentlichen Ports in Klassen nach `statistik.dauer_stufen` (Fehler ab Status 500; Dateien, Vorschaubilder, die Reise-
  Rechnung und unbekannte Adressen nach `statistik.ohne_dauer` ausgenommen); wie oft das Wartefenster erschien und
  bei welchen Abfragen (`langsam`). Arten in `statistik.verteilungen` zeigt „Zahlen“ vollständig, nicht als Rangliste.
- Namen erscheinen in den Ranglisten erst, wenn `statistik.min_besucher` verschiedene Besucher sie nutzten (Summe der
  Besucher je Tag). Die Seite meldet Ereignisse mit `POST /statistik/ereignis` (nur Arten aus `statistik.ereignisse`,
  höchstens `statistik.je_minute` je Besucher und Minute, höchstens `statistik.schluessel_je_tag` Namen je Art und Tag).
- Aufbewahrung: `statistik.aufbewahrung_tage`; der Dienst löscht Älteres täglich. Die Datenschutzerklärung der Seite sollte
  dieses Zählen nennen.

## Aufzüge und Rolltreppen: Verlauf und Seite mit allen Ausfällen

- Die Sicht „Zahlen“ zeigt zu den Aufzügen und Rolltreppen einen Verlauf (gestapelte Fläche, ein Punkt je
  `editor.anlagen_verlauf_schritt`, höchstens `anlagen_verlauf_punkte`), Kennzahlen (Anteil, neu und behoben in den
  letzten `anlagen_neu_stunden`, Hälfte der Ausfälle behoben nach …), Gründe und die Stunden, in denen Ausfälle beginnen
  und enden. Ein Knopf führt zur Seite „Aufzüge und Rolltreppen“ (Sicht `aufzuege`, kein Reiter, Adresse `#{"s":"aufzuege"}`).
- Die Seite listet die Anlagen, die gerade stehen (filterbar nach Typ, Grund und Text, sortierbar, zuerst
  `ansicht_anlagen_seite` Zeilen, höchstens `anlagen_liste_max`), die längsten Ausfälle und die Anlagen mit den meisten
  Ausfällen (`anlagen_top`). Der Bahnhofsname ist ein Link in den Überblick, wenn die Ankünfte der letzten
  `anlagen_netz_tage` Tage den Bahnhof kennen.
- „Bahnhöfe mit den meisten Ausfällen“ (Zahlen und Seite) hat zwei Schalter: Typ (alle, Aufzug, Rolltreppe) und Maß.
  Absolut zählt die Ausfälle. Relativ bezieht sie auf die Zahl der Anlagen und die Zeit: „Zeit außer Betrieb“ ist
  Ausfallstunden geteilt durch Anlagen mal beobachtete Stunden (seit der ersten Meldung), „Ausfälle je Anlage“ ist
  Ausfälle geteilt durch Anlagen. Bahnhöfe mit weniger als `editor.anlagen_bahnhof_min` Anlagen des Typs stehen relativ
  nicht in der Liste. Die Listen (je `zahlen_bahnhoefe` Zeilen) kommen fertig vom Server (`bahnhof_listen`).
- Daten: `GET /muster/anlagen/uebersicht` (`abfrage/anlagen_zahlen.go`) rechnet aus den Statuswechseln in `anlage_status`
  (Quelle `anlagen_quellen`, Ausfall nach `anlagen_ausfall`). Ausfälle, die schon in der ersten Meldung standen, haben
  keinen bekannten Beginn und zählen nicht als „neu“. Der Verlauf beginnt mit dem ersten Ausfall; der Sprung am Anfang
  ist der Bestand zu Beginn der Aufzeichnung.
- `POST /muster/anlagen` mit Bahnhof nennt für jede Anlage, die am Ende des Zeitraums steht, `seit`: die erste Meldung
  des laufenden Ausfalls (RFC 3339, auch vor dem Zeitraum), wie `/muster/anlagen/lage`. Stand die Anlage schon in der
  ersten Meldung der Aufzeichnung, trägt sie `seit_beginn: true`; `seit` ist dann nur die Grenze der Aufzeichnung.

## Verkehrsverbünde, Unternehmen und Kreise

- Ein Klick auf Zeit oder Ort im Satz oben rechts öffnet mittig das Fenster „Auswahl ändern“ mit Zeitwahl und Suche.
  Die Suche beginnt ab `editor.ansicht_suche_min_zeichen` Zeichen (Vorgabe 2), links und im Fenster.

- Die Suche links findet neben Bahnhöfen, Orten, Linien und Zügen auch Verkehrsverbünde, Verkehrsunternehmen und
  Kreise (`editor.ansicht_suche_dimensionen`, "Dimension|Überschrift|Vorwort"; das Vorwort steht im Satz: „im“,
  „bei“, „in“).
- Verbünde sind Gebiete aus Kreisen (`editor.verbuende`, "Kürzel|Name|Kreis;Kreis;…" mit den Kreisnamen der
  Aufzeichnung, Dimension `verbund`). Ein Kreis gehört zum ersten Verbund, der ihn nennt; Gemeinden, die einzeln zu
  einem Verbund gehören, fehlen. Vorgabe (12.10.2026, nach den Wikipedia-Artikeln der Verbünde): VBB, saarVV, VRS,
  VVS, VGN, VBN, VMT, VMS, KVV, HVV (nur im festen Kern) und MVV (mit den Beitritten bis 1.1.2026), seit 14.10.2026 auch RMV, VRR, NVV, AVV Aachen, VVO (ohne den nur teilweise zugehörigen Landkreis Bautzen), MDV (ohne Anhalt-Bitterfeld) und rund 60 weitere Verbünde und Verkehrsgemeinschaften (VRN, VRM, RNN, VRT, Westfalentarif, NAH.SH, GVH, VRB, VSN, VEJ, ZVON, marego, bodo, DING, naldo, RVF, AVV Augsburg, NVM, RVV, VGI und die Verbünde einzelner Landkreise in Baden-Württemberg, Bayern und Niedersachsen). Kreise ohne Verbundtarif für den ganzen Kreis stehen in fünf Sammelgruppen je Land („Übrige Kreise in Mecklenburg-Vorpommern, Sachsen-Anhalt, Thüringen, Bayern, Niedersachsen“), damit jeder Kreis eine Zuordnung hat; Gebiete, die nur Teile eines Kreises umfassen, sind dem ersten nennenden Verbund zugeordnet. Gleiche Kürzel sind erlaubt, solange Kürzel und Name zusammen nur einmal vorkommen. Kreisnamen der Aufzeichnung:
  `SELECT landkreis FROM ankunft_linie WHERE tag >= today() - 3 GROUP BY landkreis`.
- Namen der Unternehmen: Der Fahrplan nennt manche nur mit dem Kreis („Nordwestmecklenburg“ für nahbus), unter zwei
  Namen, mit angehängter Zählnummer („vlexx1“) oder mit einer Kennung aus der Planung („Bus8“). Seit Version 0.14.19
  setzt die Auskunft die Namen beim Laden des Fahrplans, darum gleich für Fakten, Linien, Tafel und Karte:
  `editor.betreiber_namen` ("Name im Fahrplan|Anzeigename") zuerst, sonst fallen Unterstriche und angehängte Zählnummern
  weg. Was dann noch auf ein Muster aus `editor.betreiber_unbekannt` passt, heißt in den Fakten „unbekannt (Bus8)“, damit
  gleichnamige Linien verschiedener Gegenden getrennt bleiben; die Dimension `betreiber` zeigt dafür „unbekannt“, Karte
  und Fahrten nennen kein Unternehmen. Tage, die vorher geschrieben wurden, behalten die alten Namen bis zum Neuschreiben.
- Doppelte Fahrten: Der DELFI-Fahrplan enthält manche Fahrt zweimal, einmal je Unternehmen, das sie liefert (15.12.2026:
  rund 4.400 Paare, etwa der RE1 der ODEG). Seit Version 0.14.19 zählt je Tag nur eine: gleicher Linienname, gleiches
  Verkehrsmittel, gleich viele Halte, an jedem Halt dieselbe Zeit und höchstens `auskunft.doppelte_fahrten_meter` (500 m)
  Abstand. Bei gleicher Fahrtnummer dürfen Zwischenhalte andere Zeiten haben (die Echtzeit wird umgerechnet), müssen aber derselbe Ort sein (seit Version
  0.15.9; vorher genügten erster und letzter Halt, und 132 Paare zählten zu Unrecht als eines, etwa die ICE der Linie
  20 über Frankfurt und über Hanau). Es bleibt die Fahrt mit bekanntem Unternehmen, sonst
  die der Linie mit mehr Fahrten; fehlt ihr Echtzeit, gilt die der anderen. Gleiche Fahrten desselben Unternehmens
  bleiben beide (das können zwei Wagen sein), ebenso Paare mit verschieden vielen Halten (rund 200 am Tag). Log: „Fahrten,
  die der Fahrplan unter zwei Unternehmen nennt“.
- Ist ein Gebiet gewählt (`editor.ansicht_linien_bei`), zeichnet der Überblick Linien und Halte des Gebiets auf der
  Karte (`/erkunden/netz`, über die Fahrten der Ankünfte dort; VBB an einem Tag rund 0,9 s, bei 3.000 Halten gekappt).
- Listen im Überblick (`editor.ansicht_listen`, "Dimension|Mehrzahl|Spaltenkopf|bei;bei"): Vorgabe sind „Alle
  Verkehrsunternehmen“ ohne gewählten Ort (`deutschland`) und in Verbund, Kreis, Land oder Ort, dazu „Alle Linien“ in
  jedem Gebiet. Daten aus `POST /erkunden/linien` mit `dimension` (erlaubt: `editor.listen_dimensionen`), höchstens
  `editor.linien_max` Zeilen, zuerst `ansicht_linien_seite`. Das Fenster „Auswahl ändern“ führt mit „Alle
  Verkehrsunternehmen“ direkt zur Liste.
- Kürzel für die Suche (`editor.such_kuerzel`, "Dimension|Kürzel|Wert;Wert"): „BVG“, „MVG“, „KVB“ und weitere finden
  die Betriebe unter ihren Namen im Fahrplan, schon ab den ersten Buchstaben, und stehen vorn. Die Werte sind die
  gezeigten Namen (nach `editor.betreiber_namen`). Namen im Fahrplan prüfen:
  `SELECT toString(betreiber) b, sum(halte) n FROM ankunft_linie WHERE tag = yesterday() GROUP BY b ORDER BY n DESC`.

## Suche nach Orten und Halten

- `POST /editor/werte` (Kopfsuche, Ortssuche, Erkunden): Jedes Wort muss im Wert stehen, in einer seiner
  Schreibweisen aus `editor.suche_gleich` („Kölle|Köln“, „FFM|Frankfurt am Main“, „Hbf|Hauptbahnhof|Bahnhof“). Die
  Reihenfolge wertet den ganzen Namen, den Namensanfang und den Zusatz aus `editor.suche_vorrang`; jede Schreibweise
  zählt dabei wie der Text selbst, sonst stand „Kölleda“ für „Kölle“ vor „Köln“. Bei gleicher Wertung entscheidet
  die Zahl der Halte: der große Ort vor dem kleinen, der nur gleich anfängt („Ham“: Hamburg vor Hameln). Testtabelle
  mit echten Namen: `TestOrtssucheReihenfolgeEcht` in `internal/abfrage`.
- Reise (`/reise/zeiten`, `/reise/einzeln`, `ort=`): Die Auskunft sucht Halte im Fahrplan. Ein Wort, das der Name
  nicht trägt, darf im Namen seiner Gemeinde stehen (BKG VG250, sobald die Grenzen geladen sind), wenn der Name ein
  anderes Wort der Eingabe oder Bahnhof/Hauptbahnhof trägt: der VVS nennt den Stuttgarter Hauptbahnhof nur
  „Hauptbahnhof“, „Stuttgart Hbf“ fand vorher „Stadtwerke Stuttgart“. Nur eine Stadt („Stuttgart“, „Ulm“) führt zu
  ihrem Bahnhof, wenn dessen Name nur aus der Stadt und Bahnhof/Hauptbahnhof besteht. Eine Suche über alle Halte
  dauert auf dem DELFI-Fahrplan rund 16 ms (vorher 11 bis 15 ms).

## Zug und Linie

- `GET /zug?name=S19%2032005&von=&bis=` (Wert der Dimension „Zug- oder Fahrtnummer“) und
  `GET /linie?name=RE4%20%C2%B7%20DB%20Regio%20NRW` (Wert der Dimension „Linie“), ohne Zeitraum die letzten
  `editor.zug_tage` (28) Tage bis gestern, höchstens `editor.max_zeitraum_tage`. Antwort: `name`, `linie`, `betreiber`,
  `richtung`, `von`, `bis`, `toleranz_min`, `tage` (je Tag `puenktlich_anteil`, `ausfaelle`, `verspaetung_ziel_min`,
  `fahrten`, `fahrten_ohne_echtzeit`) und `halte` in der Reihenfolge der Fahrt (`name`, `folge`, `soll_an` als
  häufigste Zeit laut Plan, `mittel_an_min`, `p90_an_min`, `zuwachs_min` = Mittel minus Mittel am vorigen Halt,
  `puenktlich_anteil`, `ausfaelle`, `fahrten`). `ankunft` kennt nur Ankünfte; am ersten Halt ist `soll_an` die Abfahrt.
- Reihenfolge: mittlere Sekunden seit der ersten Abfahrt der Fahrt laut Plan. Eine Linie nennt die Halte ihrer
  Hauptrichtung (Ziel mit den meisten Fahrten), auch Halte von Zweigen und Umleitungen mit ihrer Zahl der Fahrten;
  die Tage zählen alle Fahrten beider Richtungen.
- Ohne Fahrten im Zeitraum 404, falscher Name 400. Zeiträume bis gestern gelten wie abgeschlossene Tage
  (`Cache-Control` der Klasse `abgeschlossen`). Auf dem zweiten Stapel über vier Tage rund 0,9 s je Anfrage mit zwei
  Threads.

Vorschläge zu einem Ort, den es nicht gibt: `GET /orte/aehnlich?name=Titisee` nennt höchstens `editor.aehnlich_anzahl`
Gemeinden und Bahnhöfe vom Vortag (`name`, `art` gemeinde oder bahnhof, `land`, `halte`): zuerst Namen, die so beginnen, dann
solche mit demselben ersten Wort, dann ähnlich geschriebene (`editor.aehnlich_abstand`).

## Suchmaschinen und Teilen

- Seiten der Oberfläche: Titel, Beschreibung, Kanon und Vorschau aus `editor.ansicht_name`, `editor.seo_titel`,
  `editor.seo_beschreibung` und `editor.seo_adresse` (Platzhalter `%%…%%` in `index.html` der Oberfläche, gesetzt beim Ausliefern),
  `editor.quellcode_url` (Link „Quellcode“ in der Kopfzeile, neben dem Hinweis „Betrieben mit oepnv.net“; bei einer veränderten Fassung auf deren Quellcode setzen),
  dazu Open Graph, Twitter-Karte und strukturierte Daten (schema.org `WebApplication`). Vorschaubild der Startseite:
  `/vorschau.png` (der Tag, den die Anwendung beim Öffnen zeigt, für ganz Deutschland).
- Je Seite (seit Version 0.3.25): `%%TITEL%%`, `%%BESCHREIBUNG%%`, `%%KANON%%` und `%%BILD%%` setzt die Auskunft für
  jede Anfrage nach der Adresse. Der Kanon ist `seo_adresse` plus die Adresse in der Form der Oberfläche
  (`src/lib/weg.svelte.ts`): nur die Parameter, die die Seite kennt, mit gültigen Werten, ohne Vorgaben, in fester
  Reihenfolge. Titel: Startseite mit `tag` „Pünktlichkeit am 16. Dezember 2026“; `/ort/<Name>` „<Name>: wie pünktlich
  Bus und Bahn fahren“ (mit `tag` „… am <Tag> fuhren“) und als Beschreibung der Satz des Teilen-Bilds, wenn er in
  300 ms vorliegt; `/verbindung?von=A&nach=B` „Von A nach B: wann am besten losfahren“; `/zug/<Name>` „<Name>:
  Pünktlichkeit an jedem Halt“, `/linie/<Linie · Betreiber>` „Linie <Linie> (<Betreiber>): …“ (beide ohne Parameter);
  `/zahlen`, `/karte`, `/lage`, `/erkunden`, `/abfrage` feste Titel. Bilder: `/vorschau.png?tag=…` für die Startseite, `/vorschau/ort/<Name>.png?tag=…`
  für einen Ort (die Gemeinde, ohne Halte dort der Bahnhof dieses Namens), sonst das Bild der Startseite.
- `/robots.txt` erlaubt alles und nennt `/sitemap.xml`; die Sitemap nennt unter `seo_adresse` alle Seiten ohne Namen
  (`OhneNamen` in `internal/oberflaeche`, dieselbe Liste wie die Routen) und `/ort/<Name>` für die
  `editor.sitemap_orte` (100) Gemeinden mit den meisten Halten am Vortag, in derselben Schreibweise wie der Kanon der
  Seite. Züge und Linien stehen nicht darin (zu viele, sie ändern sich mit dem Fahrplan).
- Teilen: Der Link `/teilen/{z}` trägt die Ansicht (Tage `v` und `b`, Toleranz `t`, Filter `f`) und einen eigenen Text
  (Feld `n`) als base64url-JSON, höchstens `teilen_max_laenge` Zeichen. Die Seite dahinter nennt Titel, Beschreibung und
  `og:image` (`/teilen/{z}/vorschau.png`), steht auf `noindex` und leitet Menschen sofort weiter: mit genau einem
  Bahnhof oder einer Gemeinde als Filter nach `/ort/<Name>`, ohne Filter auf `/` (ein einzelner Tag kommt in beiden als
  `?tag=` mit), mit anderen Filtern oder einem Zeitraum nach `/erkunden?von=…&bis=…&<dimension>=…&nicht_<dimension>=…`
  (seit Version 0.3.25; Form der Adressen wie in der Oberfläche).
  Ein kaputter Link führt auf `/`.
- Vorschaubilder: 1200 × 630 PNG, gezeichnet in Go (`abfrage/teilbild.go`, Schrift Archivo unter SIL OFL in
  `abfrage/schrift/`). Im Speicher bis zu `teilen_bilder` Bilder; jedes bleibt
  5 Minuten; die Köpfe für Browser und Netzwerke setzt die Klasse der Route (siehe „Zwischenspeicher
  und Köpfe“). Der eigene Text wird von Steuerzeichen befreit,
  auf `teilen_text_max` Zeichen gekürzt und als Zitat gesetzt; Zahlen und Karte kommen immer aus der Aufzeichnung.
- Prüfen, wie Netzwerke den Link sehen: `curl -s https://oepnv.net/teilen/{z} | grep og:` und das Bild direkt öffnen.
- Ergebnisse je Strecke und Tag liegen in `reise_zeiten` (rund 8 KB je Strecke und Tag), gefragte Strecken in
  `reise_anfrage`. Nach einem Neustart kommt eine schon gerechnete Strecke aus der Datenbank (Hamburg → Berlin:
  181 s gerechnet, danach 0,17 s).
- Erster Einstieg einer Reise: Wer zur Planzeit am Gleis steht, bekommt den Zug auch, wenn die Meldung genau auf eine volle
  Minute fällt und höchstens eine Minute vor Plan liegt. Die Feeds melden Züge in ganzen Minuten, 07:44 kann 07:44:59 sein.
  Sekundengenau oder zwei Minuten zu früh heißt verpasst, an Umstiegen zählt die gemeldete Zeit. Aufgezeichnete Daten vom
  14. und 15.12.2026: 243 Züge auf dem Raster von 15 Minuten fuhren laut Meldung genau eine Minute zu früh; von 80
  Reisen mit solchen Zügen kommen 75 früher an, meist um eine Stunde, pünktlich sind 72 statt 2.
- Kommen zwei Wege in derselben Minute an, zählt der mit weniger Umstiegen (`ohneUmwege`). Sonst schlug die Suche vor, von
  Köln Hbf nach Mülheim hinauszufahren und dort in den RE5 zu steigen, der danach in Köln Hbf hält. Ein Umstieg mehr bleibt, wenn er eine
  frühere Ankunft bringt. Kosten: Eine Suche mit Umstiegen braucht rund 40 % länger (0,9 statt 0,7 ms bei 200.000 Verbindungen), das Bauen
  der Verbindungen davor überwiegt. Je gleichzeitiger Suche kommen bei 549.000 Halten rund 11 MB je Umstieg dazu.
- **Nach jeder Änderung an Suche, Reisender oder `Zeitleiste.Lage` `auskunft.reise_zeiten_stand` erhöhen**
  (Vorgabe im Code und in `fahrtenschreiber.toml`): gespeicherte Ergebnisse älterer Stände gelten dann nicht
  mehr und werden nachts abgeräumt.
- In die Datenbank kommen nur Ergebnisse, die sich nicht mehr ändern: Der Tag und die Nachbartage, deren Echtzeit die Reise braucht,
  sind abgeschlossen und vollständig geladen, und der Fahrplan hat an jedem davon Fahrten. Das ist meist nach drei Tagen so. Bis dahin gilt ein Ergebnis
  `auskunft.reise_zeiten_nachlauf` (15 min) im Arbeitsspeicher, danach rechnet die nächste Frage den Tag neu (auf dem Server 4 bis 8 s je
  Strecke und Tag). Ein endgültiges bleibt dort eine Stunde und kommt dann wieder aus der Datenbank. Die Zeit zählt ab der Rechnung des Tages, auch wenn eine spätere Rechnung ihn übernimmt, und länger gilt
  auch die Antwort der API oder ein Zwischenspeicher davor nicht. Nur wer auf genau diese Rechnung wartete (`auftrag=`), holt ihr Ergebnis
  bis eine Minute nach ihrem Ende noch ab, bei der API jeder, weil dort niemand eine Nummer nennt. Bis Stand 15 stand gestern für immer so da, wie er am nächsten Morgen aussah.
- Nachts zur Stunde `auskunft.reise_zeiten_nacht_stunde` (Vorgabe 5 Uhr Ortszeit) räumt die Auskunft ab
  (anderer Stand, älter als `auskunft.reise_zeiten_aufbewahrung`, Vorgabe 90 Tage) und ergänzt jede in dieser
  Zeit gefragte Strecke um die Tage, die sich seither nicht mehr ändern; Log „Reisezeiten nachts ergänzt“. Nach einem höheren Stand
  rechnet sie alle Tage neu.

### Bahntafel (seit 10.10.2026)

- `GET /karte/tafel?bahnhof=<Name der Station>&art=ab|an&zeit=JJJJ-MM-TT HH:MM&wissen=ist|stand&verkehr=zug,sbahn,…`:
  alle Halte und Steige mit dem Namen der Station, Soll ab `zeit − auskunft.tafel_rueckschau` bis
  `zeit + auskunft.tafel_fenster`; Züge, deren Ist-Zeit länger als `auskunft.tafel_nachlauf` vor `zeit` liegt,
  fallen weg; `auskunft.tafel_zeilen` mit Soll ab `zeit` (Verspätete von davor stehen zusätzlich da, die letzte Minute ist
  vollständig, `gekuerzt` sagt, ob noch welche folgen). Mit `bis=JJJJ-MM-TT HH:MM` stattdessen alle Fahrten mit Soll ab
  `zeit` und vor `bis`, höchstens `auskunft.tafel_fenster` lang. Fährt ein Zug nur einen Teil seines Wegs, nennt
  `endet_in` bei Abfahrten seinen letzten und `beginnt_in` bei Ankünften seinen ersten Halt; `richtung` und `ziel_name`
  bleiben beim Plan. Ohne `zeit`: jetzt mit Prognose; vergangene Zeiten zeigen Ist
  (`wissen=stand`: den Stand zur gewählten Zeit).
- Gleise aus `iris_plan` und `iris_aenderung` über Zugnummer und Soll-Minute (Ankunft und Abfahrt getrennt);
  an Halten ohne IRIS bleibt die Spalte leer. Doppelte Züge (gleiche Minute, Linie, Richtung) erscheinen einmal.
- Die Seite frischt „jetzt“ alle `editor.ansicht_tafel_auffrischen_s` Sekunden auf.
- Musterindex (seit Version 0.3.17): Tafel, Karte und Verbindungssuche gehen nicht mehr alle Fahrten des Tages
  durch. Nach dem Laden des Fahrplans ordnet die Auskunft die Fahrten nach ihrem Haltemuster (Folge der Halte) und
  nach erster Abfahrt und merkt sich je Bahnhof die Muster, die ihn bedienen; ob eine Fahrt an einem Tag verkehrt,
  sagt eine Bitliste je Tag. Die Tafel fragt so nur die Fahrten, die den Bahnhof im Fenster bedienen können, die Karte
  nur die Fahrten im Zeitfenster (ohne Echtzeit nur mit ihren Sollzeiten, mit Echtzeit um `verspaetung_puffer`
  erweitert). Gemessen am 17.12.2026 mit dem Fahrplan `bf24126e783ea339` (294.000 Muster): Tafel mit der Echtzeit
  des 15.12. 323–340 ms → 0,9–3,2 ms, Kartenlage für ganz Deutschland 830 → 766 ms. Speicher: 50 MiB für den Index, 0,43 MiB je Tag;
  gebaut in rund 1,3 s neben den Fußwegen. Antworten mit und ohne Index sind gleich (3.606 Tafeln, Kartenlagen,
  Fahrten an Halten und Reisen auf aufgenommenen Daten, `TestAufnahmeMusterIndexGleich`).
- Verbindungssuche (seit Version 0.3.20): Auch die Suche nimmt ihre Fahrten aus dem Musterindex. Der Korridor
  (`auskunft.korridor_faktor`) wird je Muster statt je Fahrt geprüft und für dasselbe Paar von Start und Ziel nur
  einmal gebaut; Halte weit nördlich oder südlich fallen ohne die volle Rechnung heraus. Gemessen am 17.12.2026 auf
  aufgenommenen Daten (Kassel Hbf → Göttingen, 15.12. 8 Uhr, mit Echtzeit): 1,08 s → 0,14 s je Reise, gleiche Antworten für 40 Reisen
  (`TestAufnahmeReisenGleich`).
- Ein Tag, der nicht im Speicher liegt, kommt aus seiner Tagesdatei (0,2 bis 0,7 s) und nur ohne Datei aus ClickHouse
  (rund 15 s); Tagesdateien bleiben `auskunft.tag_dateien_tage` (35) Tage liegen. Länger dauert eine Reise nur für
  Tage, die älter sind oder nie abgeschlossen im Speicher lagen.

### Weitere Auswertungen (seit 10.10.2026)

| Weg | Was | Einstellungen |
|---|---|---|
| `GET /reise/einzeln?von=&nach=&ab=` | eine Abfahrt nachfahren (V2), wie das interne `/reise`; Reisen über abgeschlossene Tage (Vortag bis Ende von `max_reisedauer` vor gestern) kommen beim zweiten Mal aus einem Zwischenspeicher von `auskunft.reise_einzeln_speicher_mb` (Vorgabe 32 MB); je Fahrt Linie, Zugnummer (`nummer`), Richtung, Betreiber, Ausfall und alle Halte von Einstieg bis Ausstieg (`halte`: `soll_an`, `soll_ab`, `ist_an`, `ist_ab`, `geschaetzt`, `ausgelassen`, `gleis`, `gleis_ist`; Ist ist alles, was je über die Fahrt bekannt wurde; Gleise aus IRIS über Zugnummer und Soll-Minute wie bei der Bahntafel, `gleis_ist` nur bei einem Gleiswechsel) | wie `/reise` |
| `GET /karte/anschluesse?bahnhof=` | Anschlusssicherheit je Linienpaar (V3) | `auskunft.anschluss_*` |
| `GET /karte/prognosen` | Güte der Prognosen je Quelle und Gattung (A2) | `auskunft.prognose_*` |
| `POST /muster/linienverlauf` | Verspätung entlang der Linie (A1) | `editor.linienverlauf_*` |
| `GET /muster/zusammenhaenge` | Regen, Spiele, Ferien: geprüfte Aussagen, siehe „Zusammenhänge“ | `umwelt.aktiv` |
| `GET /muster/zusammenhang` | Wetter, Ferien, Feiertage und die Woche (A3, A4) | `editor.zusammenhang_min_halte`, `editor.woche_min_halte` |
| `GET /muster/zahlen` | enthält jetzt `quellen`: Abdeckung je Quelle (B1) | `editor.zahlen_frueh_min` |
| `GET /muster/anlagen/meldungen?bahnhof=[&format=atom]` | Wechsel der Aufzüge und Rolltreppen, als JSON oder Atom-Feed (V5) | `editor.anlagen_feed_*` |

| `POST /muster/bahnsteige` | Bahnsteige eines Bahnhofs aus `netex_steig` (Höhe, Länge, Breite, Dach, Barrierefreiheit, Gleise, Abschnitte) | über `evasFuer` wie die Gleiswechsel |

**Bahnsteige (seit 11.10.2026).** Der Verarbeiter schreibt bei jedem geänderten Bahnhof aus OpenStation (NeTEx)
alle Bahnsteige nach `netex_steig`: je Quay ohne `ParentQuayRef` eine Zeile, Kanten (`railPlatform`) als `gleise`,
Abschnitte (`railPlatformSector`) als `abschnitte`. Höhe in cm (NeTEx nennt Meter, einige Bahnhöfe Zentimeter).
Gültig sind die Zeilen der jüngsten Abrufzeit eines Bahnhofs. Spalt zum Zug und Einstiegshöhe der Fahrzeuge
enthält die Quelle nicht; `LevelAccessIntoVehicle` steht überall auf `unknown` oder `false`. Nach einem Neustart des
Verarbeiters schreibt der nächste Abruf alle Bahnhöfe neu; sonst `neuaufbau -quelle openstation_netex`.

Meine Strecken (V4) und beobachtete Bahnhöfe (V5) liegen nur im Browser (`localStorage`), der Server kennt sie nicht.

### Warnung bei Ausfall einer Quelle (seit 10.10.2026)

- Die Auskunft sieht alle `benachrichtigung.stillstand_pruefabstand` (Vorgabe 5 min) nach, wann jede Quelle aus
  `benachrichtigung.stillstand_quellen` zuletzt etwas abgelegt hat: `echtzeit_aenderung` und `anlage_status` je
  Quelle, `iris_aenderung` als `iris`. Inaktive Quellen übergeht sie.
- Nach `benachrichtigung.stillstand_nach` (Vorgabe 30 min) Stille meldet sie einmal „<quelle> liefert keine neuen
  Daten“, bei neuen Daten „liefert wieder Daten“ mit der Dauer der Pause. Beides steht im Log der Auskunft
  (Warnung) und geht an `benachrichtigung.ziele`. Längste Pausen in der Aufzeichnung (4 Tage bis 10.10.2026):
  delfi 4 min, vbn 2 min, vbb 16 min, IRIS 18 min, fasta 20 min.
- Eigene Schwelle je Quelle (seit 12.11.2026): `benachrichtigung.stillstand_nach_je_quelle`, Vorgabe
  `{ vbb_rt = "90m" }`. Anlass: VBB (`production.gtfsrt.vbb.de`) lieferte vom 02.11. bis 12.11.2026 16-mal für 31 bis
  65 min eine leere Antwort (15 Byte, nur Kopf), jedes Mal mit zwei Mails. Längere Pausen von VBB meldet die Auskunft
  weiter. Einträge müssen in `stillstand_quellen` stehen und dürfen `stillstand_rueckschau` nicht überschreiten;
  per Umgebung etwa `FS__BENACHRICHTIGUNG__STILLSTAND_NACH_JE_QUELLE__VBB_RT=2h`.
- Mail: `ziele = ["mail:betrieb@example.org"]`, `smtp_server = "smtp.example.org:25"` (STARTTLS),
  `smtp_absender = "fahrtenschreiber@example.org"`; `SMTP_BENUTZER` und `SMTP_PASSWORT` stehen in `deploy/.env`.
  Der Absender braucht SPF, DKIM und DMARC. Nach Änderungen Auskunft
  und Sammler neu starten; der Sammler nutzt dieselben Ziele für Lücken im Abruf und den Speicher.
- Versand prüfen: `docker compose run --rm -T --no-deps auskunft meldetest -konfig /konfig/fahrtenschreiber.toml`
  schickt eine Testmeldung an alle Ziele.
- Abrufgrenze eines einzelnen Anbieters (seit 12.11.2026): Antwortet ein Host mit 429, pausieren nur die Abrufe an
  diesen Host (`quellen.<name>.kontingent_je_host`, Vorgabe true). Die übrigen Hosts der Quelle laufen weiter, es
  entsteht keine Lücke und keine Mail; das Log des Sammlers zeigt die Pause mit `nur_host`, der Rohspeicher den
  Fehler-Datensatz mit Status 429. Anlass: `yoio.rideatom.com` (drei Yoio-Systeme in `gbfs_de`) antwortete vom
  02.11. bis 12.11.2026 46-mal mit 429. Jedes Mal hielt das alle Systeme von `gbfs_de` fünf Minuten an und
  verschickte „Lücke bei gbfs_de“, „gbfs_de läuft wieder“ und teils „Statusseite von sammler meldet nicht gesund“.

### Fahrplan DELFI-Original (seit 07.10.2026)

`auskunft.fahrplan_quelle = delfi_original_gtfs` (2,88 Mio. Fahrten). Der Fahrplan nennt die Nummer
jeder Fahrt (`trip_short_name`, Spalte `ankunft.zugnummer`, ohne führende Nullen): alle Züge, rund
drei Viertel der Busse und Straßenbahnen. Die Echtzeit von DELFI passt direkt, gtfs.de, VBB und VBN
werden zugeordnet.

- Linien der DB Fernverkehr heißen im DELFI-Fahrplan nur „62“. Die Auskunft setzt die IRIS-Gattung
  der Zugnummer davor („ICE 62“, „IC 62“; `auskunft.iris_gattungen`): die von den Tagen, an denen die Fahrt selbst verkehrt, sonst
  die jüngste aus der ganzen Aufzeichnung. Log
  „Gattungen aus IRIS übernommen“ (07.10.: 1.196 Zugnummern, 7.124 Fahrten).
- Flache Sollzeiten (an allen Halten dieselbe Zeit) kommen aus VBN und NAH.SH: 84.330 von 85.954
  Fahrten ersetzt. Ringlinien werden über die längste gemeinsame Folge von Halten ausgerichtet.
- DELFI-Original führt manche Haltestelle unter zwei IDs am selben Ort (etwa `de:03241:841:3:845`
  und `000090841005`); die Zuordnung nimmt bei gleicher ID die Halte im Umkreis mit ähnlichem Namen dazu.
- gtfs.de-Fahrten mit flachen Sollzeiten (BSAG) werden über Linie, ersten Halt und erste Abfahrt zugeordnet.
- Probelauf für eine Fahrt ohne Sollzeiten: `docker compose run --rm --no-deps auskunft sollzeiten
  -konfig /konfig/fahrtenschreiber.toml -fahrt <trip_id>` (zeigt Ersatzfahrten, Halte ohne Gegenstück
  und den Grund eines Fehlschlags).
- Stand 07.10.2026: 83,4 % der Halte mit Echtzeit (Berlin 99,5 %, Hamburg 99,3 %, Hannover 94,8 %,
  Bremen 94,4 %); am 06.10. lief die DELFI-Echtzeit noch kaum (67,7 %).
- ClickHouse braucht `deploy/clickhouse/speicher.xml`: Ohne diese Datei bricht
  der Speicherwächter von ClickHouse das Laden des Fahrplans ab.

### Echtzeit aller Quellen

Die Auskunft lädt die Echtzeitquellen aus `auskunft.echtzeit_vorrang` in Rangfolge
(DELFI-Original, VBB, VBN, gtfs.de). Je Fahrt gilt eine Quelle: Angaben einer Quelle mit
höherem Rang ersetzen die einer niedrigeren, umgekehrt weichen sie. `ankunft.echtzeit_quelle`
hält fest, woher die Echtzeit einer Fahrt stammt (Editor-Dimension „Echtzeitquelle“).

- Direkt über die Trip-ID passt eine Quelle, deren Fahrt-Quelle in `auskunft.echtzeit_zuordnung`
  der Fahrplan der Auskunft ist (oder die dort fehlt).
- Fremde Quellen werden zugeordnet: Halte über gleiche ID (mit Station und Bahnsteigen) oder
  Name und Umkreis (`zuordnung_umkreis`, `zuordnung_umkreis_ohne_namen`, `zuordnung_namensanteil`);
  Fahrten über die Soll-Zeiten ihrer eigenen Sollfahrt (`zuordnung_toleranz`) oder, ohne Sollfahrt,
  über Prognosen (`zuordnung_frueh`, `zuordnung_spaet`, `zuordnung_drift`). Geprüft werden
  `zuordnung_pruefhalte` Halte, `zuordnung_mindesthalte` müssen passen. Bei Gleichstand entscheiden
  Linienname und dann die kleinste Abweichung mit `zuordnung_abstand` Vorsprung; sonst bleibt die
  Fahrt mehrdeutig und ohne Echtzeit.
- Gleiche Daten ergeben bei jedem Laden dieselbe Zuordnung (seit 12.10.2026; vorher schwankte etwa
  `vbb_rt` am 06.10. zwischen 62.848 und 62.852 zugeordneten Fahrten): Ohne Sollfahrt zählt je Halt
  die neueste Prognose, Gleichstände entscheidet die `trip_id` des Fahrplans, und Angaben im selben
  Schritt der Zeitleiste stehen nach ihren Werten geordnet. Reihenfolge der Zeilen aus ClickHouse,
  Zahl der Kerne und Nummerierung der Fahrten spielen keine Rolle. Die Vorgabe von
  `tag_dateien_stand` stieg dafür auf 2.
- Echtzeit noch nicht zugeordneter Fahrten wartet im Speicher (höchstens `zuordnung_max_offen`
  Zeilen je Quelle und Tag) und wird bei neuen Angaben erneut geprüft.
- Zustand je Tag und Quelle in `/health` (`fahrten_je_quelle`, `gewichen`, `ohne_halt`, `zuordnung`). Jede Zeile zählt einmal, auch wenn
  ein Tag sie überlappend noch einmal liest; nur ein Laden, das abbrach, zählt beim nächsten Mal zum Teil doppelt.
- Probelauf ohne Schreiben: `docker compose run --rm --no-deps auskunft zuordnung -konfig
  /konfig/fahrtenschreiber.toml -tag 2026-10-07` (lädt Fahrplan und Echtzeit des Tages und zeigt
  je Quelle Fahrten mit Echtzeit, gewichene Angaben und die Zuordnung).

Probelauf 07.10.2026, 01:25 UTC (Fahrplan `delfi_gtfs`): DELFI-Original 27.194 von 29.260
Fahrten zugeordnet, VBB 6.147 von 6.574 (5.430 Fahrten zusätzlich zu DELFI), VBN 3.108 von 6.129
(Halte-IDs der VBN-Echtzeit stehen in keinem Fahrplan; Halt über `stop_sequence` der Sollfahrt),
gtfs.de 916 Fahrten zusätzlich; zusammen 33.496 Fahrten mit Echtzeit.

Probelauf mit DELFI-Original als Fahrplan (`-e FS__AUSKUNFT__FAHRPLAN_QUELLE=delfi_original_gtfs`),
ganzer 06.10.2026: 112 s, Speicher bis 4,6 GiB; VBB 62.807 von 63.891 Fahrten zugeordnet, gtfs.de
505.502 von 543.039 (25.076 mehrdeutig, 12.461 ohne Treffer); zusammen 554.715 Fahrten mit Echtzeit
(mit `delfi_gtfs` als Fahrplan 568.699). DELFI-Echtzeit lief am 06.10. noch nicht; ab einem vollen
Tag kommen ihre Fahrten dazu. Fahrten mit Sollfahrt ohne eindeutigen Treffer geben ihre Zeilen frei
(`abgelegt`), damit `zuordnung_max_offen` für Fahrten ohne Sollfahrt bleibt.

**Angaben eines anderen Laufs (seit Dezember 2026).** Manche Feeds melden unter einer trip_id nach dem Ende der Fahrt
die Zeiten des nächsten Laufs: DELFI für SWU Ulm (Linie 4 am 15.12.2026, Fahrt 10:04: bis 10:32 Halte 12 bis 14
pünktlich, ab 11:01 Halte 0 bis 22 mit +19 bis +26 Minuten), die S-Bahn Berlin für die Ringbahn (S41/S42, die nächste
Runde unter derselben Fahrt) und spät nachgeschickte Abrufe nach dem Ende einer Fahrt. `Zeitleiste.Lage` liest die
Abrufe einer Fahrt der Reihe nach. Meldet ein Abruf einen Halt vor dem zuletzt passierten mehr als 5 Minuten nach
dessen Zeit, gehören er und alle späteren Abrufe dieser Fahrt zu einem anderen Lauf und zählen nicht. Als passiert
gilt ein Halt, wenn seine gemeldete Zeit beim Abruf mindestens 5 Minuten zurücklag und der nächste Abruf der Fahrt
ihn bestätigt: Er nennt den Halt nicht oder mit einer Zeit, die höchstens 5 Minuten abweicht. Die S-Bahn Berlin
meldet Prognosen, die bis zu vier Minuten zurückliegen, während der Zug noch fährt (Grenzen `vorbeiNach`, `fremdAb`
in `zeitleiste.go`). Der DELFI-Feed wechselt bei manchen Fahrten zwischen einem frischen und einem veralteten Stand
(18.12.2026, RE1 26857 in Köln Hbf: ab 07:29, drei Minuten später wieder die alte Prognose 07:16, dann 07:30); ohne
die Bestätigung galt der Halt mit der alten Zeit als passiert und die echte Verspätung danach als anderer Lauf (#100).
Das gilt für Fakten, Tafel, Karte und Reise, auch für Tage aus den Tagesdateien.

Seit Version 0.14.21 erkennt `Zeitleiste.laufVon` drei weitere Fälle (#108):

- Voriger Lauf: Liegen alle Halte eines Abrufs vor dem letzten mindestens 8 Minuten vor dem Soll, zählt der Abruf nicht
  (SWU Ulm, Linie 5 am 14.12.2026: um 06:46 die Zeiten des Laufs von 06:20 unter der Fahrt von 06:40). Meldet der nächste
  Abruf ebenso einheitlich mindestens 8 Minuten nach dem Soll, ist das der nächste Lauf und zählt auch nicht.
- Nächster Lauf ohne passierten Halt: Wurde das Fahrzeug an einem Halt gesehen (die Zeit war beim Abruf höchstens 10
  Minuten alt) und bekommt danach ein früherer Halt eine um mehr als 5 Minuten spätere Zeit, beginnt ein anderer Lauf,
  wenn die Verspätung auf 3 Minuten genau zu einer späteren Fahrt derselben Linie und Haltefolge an diesem Tag passt. Ohne
  diese Bedingung verlor die Regel echte Verspätungen von Zügen, deren Zeiten der Feed nachträglich berichtigt.
- Zeiten mehr als 9 Stunden neben dem Soll sind ein Fehler im Feed und zählen nicht (bisher gekappt als −546 Minuten).

Gemessen auf der Aufnahme vom 14. und 15.12. (gefahrene Halte mit Echtzeit, höchstens 5 Minuten nach Soll): SWU Ulm 78,5 →
89,4 %, Stadtwerke Bonn 84,9 → 85,1 %, S-Bahn Berlin 92,6 → 92,8 %, ganz Deutschland 91,61 → 91,68 %; 0,6 % der Fahrten
ändern sich.

Gemessen auf der Aufnahme (alle Fahrten mit Echtzeit, Ankunft höchstens 5 Minuten nach Soll): SWU Ulm am 14.12.
37,2 → 78,7 %, am 13.12. 34,7 → 88,0 %; ganz Deutschland 91,1 → 91,8 % bzw. 95,6 → 96,1 %; S-Bahn Berlin 89,0 →
93,9 % (vor allem Ringbahn-Runden und nachgeschickte Abrufe). Ein Fall unter 234 geänderten S-Bahn-Fahrten blieb
unklar (S8 am 14.12., 22:47: der Feed nannte erst Halt 15 pünktlich, dann Halt 14 elf Minuten später). Tafel und
Kartenlage brauchen gleich lang wie vorher. Fakten schon geschriebener Tage ändern sich erst mit `fakten-neu` (siehe
„Erkunden“); auf dem zweiten Stapel entsteht die Geschichte beim Neuaufbau ohnehin neu.

Die Bestätigung (Dezember 2026) gemessen auf der Aufnahme vom 14. und 15.12., jeder Halt mit eigener Echtzeit,
höchstens 5 Minuten nach Soll, vorher → nachher (ohne Regel): SWU Ulm 73,4 → 72,1 % (28,7 %) und 77,3 → 75,3 %
(30,3 %), S-Bahn Berlin 87,8 → 87,1 % (79,4 %) und 87,0 → 86,7 % (79,1 %), ganz Deutschland 89,3 → 89,2 % (88,3 %). Am
14.12. verwirft die Regel bei 1.131 Fahrten weniger und bei 308 früher als vorher. In den angesehenen Stichproben der
ersten Gruppe wechselte der Feed zwischen zwei Ständen wie beim RE1; was die Regel jetzt durchlässt, sind vor allem
SWU-Fahrten, deren alter Lauf nur einen Abruf nach dem letzten passierten Halt hatte.

**Echtzeit älterer Tage (seit Version 0.14.28).** DELFI veröffentlicht jede Woche einen neuen Fahrplan und vergibt dabei die
meisten trip_ids neu; die Auskunft hält nur den neuesten. Die Echtzeit eines Tages davor nennt noch die alten IDs. Am
24.12.2026 fand so nur ein gutes Drittel der Fahrten vom 18.12. ihre Sollfahrt, Tafel, Karte und Reise zeigten den Rest ohne
Echtzeit. Halte und Zeiten einer Fahrt stehen über alle Fassungen unter demselben Schlüssel (`gtfs_fahrt.inhalt`):
`ladeNachfolger` ordnet eine alte Fahrt darüber der Fahrt des Tages im neuen Fahrplan zu, mit demselben Liniennamen und
bevorzugt derselben Nummer. Fahrten, die ihre ID behalten, folgen keiner anderen. Zusammen finden 94 % der Fahrten des 18.12. eine Sollfahrt mit gleichem Inhalt. Die zwei
Abfragen laufen einmal je Tag, an dem ein anderer Fahrplan galt, und brauchen je rund 0,5 s und 80 und 205 MB. Fakten schreibt der
Neuaufbau mit dem Fahrplan des Tages (`auskunft.fahrplan_stand`), dort ist nichts zuzuordnen. Tage vor dem ersten Tag des
Fahrplans lädt die Auskunft nicht mehr (#19).

**IRIS neben den anderen Quellen (seit Version 0.14.22).** Die Quelle `auskunft.iris_echtzeit` (Vorgabe `iris`) ergänzt
die Echtzeit jeder anderen Quelle, statt nur Fahrten ohne Echtzeit zu füllen: Ist-Zeiten und ausfallende Halte aus
`iris_aenderung`, Zugnummer und Soll aus `iris_plan`, alle Gattungen (`iris_echtzeit_kategorien` leer) und die
Verkehrsklassen `iris_echtzeit_klassen` (Zug und S-Bahn). Eine Meldung findet ihre Fahrt über Zugnummer
(`trip_short_name`) und Soll-Minute am Halt, ohne Namen der Bahnhöfe; Schlüssel, die auf mehrere Fahrten passen, bleiben
ungenutzt. `Zeitleiste.Lage` führt beide je Halt zusammen:

- Ausfall: Was IRIS zuletzt als ausgefallen meldete, fällt aus, bis IRIS es zurücknimmt, auch wenn die neue Prognose
  selbst nicht zählt. IRIS meldet Ankunft und Abfahrt getrennt: Endet ein Zug vorzeitig, entfällt am letzten Halt nur die
  Abfahrt (`Lage.AbAus`), beginnt er später, nur die Ankunft (`Lage.AnAus`). Die Tafel zeigt die Seite, nach der gefragt
  ist; `ankunft` zählt die Ankunft, am ersten Halt die Abfahrt.
- Hinter einem Ausfall zählt keine alte Prognose: Ein Halt, der entfällt, gibt seine Verspätung nicht weiter, und beginnt der
  Zug laut IRIS erst an einem Halt, gilt dort die Abfahrt aus IRIS. Am ersten Halt zählt immer die Abfahrt; DELFI nennt dort
  oft auch eine Ankunft, die einige Minuten später liegt und nichts verschiebt.
- Halte ohne Ausfall: `iris_aenderung` nennt nur Änderungen. Zu Zügen mit Ausfällen lädt die Auskunft deshalb aus
  `iris_plan` die Halte, die IRIS weiter führt; sie fallen nicht mit aus. Halte, die IRIS gar nicht führt, fallen nur aus,
  wenn sie zwischen ausgefallenen liegen (höchstens so viele wie dort zusammen ausfallen) oder am Ende der Fahrt neben
  mindestens zwei und höchstens so vielen, wie dort ausfallen.
- Nennt der Fahrplan eine Fahrt doppelt, gilt die beste andere Quelle beider Fahrten und dazu alles aus IRIS und jeder
  Ausfall der ganzen Fahrt, gleich unter welcher der beiden es steht.
- Zeit: Es gilt die jüngste Meldung, gewählt aus der letzten jeder Quelle. Eine Zeit aus IRIS zählt aber nur, wenn der Zug beim Abruf schon da war, wenn für den
  Halt sonst nichts bekannt ist oder wenn sie später ist: Der Sammler fragt jeden Bahnhof nur alle paar Minuten ab, eine
  kleinere Prognose aus IRIS ist meist die ältere.
- Die Erkennung eines anderen Laufs betrifft nur die anderen Quellen. `ankunft.echtzeit_quelle` nennt die andere Quelle,
  `iris` nur, wenn es keine gibt.

**Ausfälle ganzer Fahrten (seit Version 0.15.7).** DELFI nennt die meisten Ausfälle nur je Fahrt, ohne einen Halt: 5.590 am
14. und 4.527 am 15.12.2026. Sie standen in `echtzeit_fahrt`, die Auskunft las sie nicht. Jetzt schreibt der Verarbeiter
jeden Wechsel nach `echtzeit_fahrt_aenderung`, und `Zeitleiste.Lage` entscheidet:

- Vor der Abfahrt und ohne Zeichen, dass das Fahrzeug unterwegs ist, fällt die Fahrt aus. Bei Zügen stimmt das zu 99 % mit
  IRIS überein.
- War es laut der letzten Meldung schon an einem Halt, der gilt, bleiben die Halte bis zur Meldung, der Rest fällt aus. Die S-Bahnen Berlin und Hannover nehmen jede
  Fahrt nach ihrer Ankunft so aus dem Feed; diese Fahrten bleiben gefahren.
- Nennt IRIS danach noch Zeiten oder streicht IRIS nur einen Teil, gilt IRIS.
- Nennt eine zusätzliche Fahrt unter anderer Kennung mindestens 60 % der Halte zur selben Minute (± 2), fährt sie an der
  Stelle der ausgefallenen, und diese bleibt stehen (74 Fahrten je Tag).
- Der Status verdrängt keine Quelle mit niedrigerem Rang, und deren spätere Meldungen heben ihn auf. Fremde Quellen
  (`vbn_rt`) laden ihn nicht: 97 % ihrer Ausfälle nennt DELFI auch.

Ausgefallene Halte vorher und nachher: Straßen-, Stadt- und U-Bahn 1,04 → 2,29 % (14.12.) und 1,01 → 2,07 % (15.12.), Bus
0,27 → 0,69 % und 0,30 → 0,58 %, Fähre 0,01 → 2,69 % und 0,03 → 2,25 %, Zug 3,93 → 3,99 % und 3,46 → 3,50 %, S-Bahn
4,77 → 4,80 % und 6,28 → 6,29 %. Ältere Tage bekommen sie erst mit dem Neuaufbau aus dem Rohspeicher.

Bis Dezember 2026 galt IRIS nur für den Fernverkehr und nur ohne andere Quelle, weil es Lücken im Fernverkehr füllen
sollte. Der DELFI-Feed meldet Ausfälle aber fast nie. Gemessen am 15.12.2026, Züge und S-Bahnen mit Echtzeit von DELFI:

| | DELFI allein | IRIS allein | zusammen |
|---|---|---|---|
| ganz ausgefallene Züge / S-Bahnen (IRIS: 282 / 449) | 0 / 0 | 282 / 449 | 282 / 449 |
| 5 min vor Abfahrt erkannt: am Ende 10+ min zu spät, Züge | 1.809 von 2.734 | 1.572 | 1.905 |
| dasselbe, S-Bahnen | 736 von 1.206 | 672 | 795 |
| Prognose 5 min vorher auf 2 min genau, gegen den Endstand von IRIS, Züge / S-Bahnen | 74,0 / 73,1 % | 73,3 / 74,3 % | 75,5 / 75,3 % |
| dasselbe gegen den Endstand von DELFI | 79,2 / 79,6 % | 74,4 / 76,3 % | 78,4 / 80,0 % |

**Laden in Schritten.** Ein Tag, den die Auskunft jede Minute nachlädt, muss dasselbe ergeben wie einer, der am Stück lädt.
Bis Version 0.15.21 war das nicht so: `iris_plan` nennt einen Halt oft erst nach den ersten Meldungen zu ihm (am 15.12.2026
bei 23 % der Meldungen), und diese gingen beim Nachladen verloren. Nachgespielt in Schritten von 30 Minuten standen so am
15.12. rund 2.800 ausgefallene Halte von 650 Zügen als angefahren da. Jetzt lädt jede Abfrage auch, was durch neue Zeilen in
der jeweils anderen Tabelle dazukommt, und der Tag gleicht in 99 Schritten dem am Stück Halt für Halt. `TestEigenschaften…`
prüft das und die Regeln oben an zufälligen Fahrten; mehr Fälle mit
`go test ./internal/rekonstruktion -run Eigenschaften -eigenschaften 2000000`.

Das Nachladen liest nur, was jünger ist als das schon Geladene. Eine Zeile, die später mit älterer Zeit eingetragen oder
berichtigt wird, sieht es nie: ein neues Soll aus IRIS, einen nachgeholten Abruf, eine alte trip_id, die erst nach dem
Zuordnen Echtzeit bekommt. Seit Version 0.18.2 lädt deshalb jeder offene Tag alle `auskunft.echtzeit_ganz_takt` (30
Minuten) noch einmal am Stück und tritt an die Stelle des alten; ein solcher Fehler hält höchstens so lange. Endgültig
schreibt der Faktenschreiber eine Fahrt erst, wenn der Tag nach ihrem Ende und `auskunft.verspaetung_puffer` am Stück
geladen ist, sonst bleibt sie vorläufig. So gleichen die Fakten des Betriebs denen eines Neuaufbaus. Log „Echtzeit eines
Tages am Stück neu geladen“. Was das Nachladen in der Zeit bringt, in der ein Tag am Stück lädt, holt er nach, bevor er den
bisherigen ablöst. Ein voller Tag braucht auf dem Server 21 bis 40 s und so lange rund 200 MB mehr
Arbeitsspeicher; es lädt immer nur ein Tag, das Nachladen jede Minute läuft daneben weiter.

**Jeder Tag für sich.** Seit Version 0.18.12 hält ein Tag, der sich nicht laden lässt, leer ist oder keinen Fahrplan hat, keinen
anderen auf (`internal/rekonstruktion/tagesbetrieb.go`):

- Nachladen, Laden am Stück und Fahrplan laufen getrennt, das Nachladen je Tag nebeneinander. Ein neuer Fahrplan, der
  sich nicht laden lässt, hält die Echtzeit nicht auf.
- Ein Tag, dessen Laden am Stück scheitert, behält seinen Stand, lädt weiter jede Minute nach und versucht es im nächsten
  Durchlauf wieder, danach in Abständen von 1, 2, 4 … Minuten bis `auskunft.echtzeit_ganz_takt`. Tage ohne Fehler gehen vor.
- Offen bleibt ein Tag, bis seine letzte Fahrt und `auskunft.verspaetung_puffer` vorbei sind, mindestens bis zum Ende des Folgetags. An
  Tagen mit Fernbussen (bis 68:55) sind so drei Tage zugleich offen. Dann lädt er am Stück und schließt, wenn dabei nichts für ihn
  ankam. Dafür zählt er vor und nach dem Laden die Zeilen je Quelle und Tabelle und vergleicht die letzte Abrufzeit (gemessen am
  27.12.2026: 0,3 s), dazu die Fassungen der Fahrpläne, mit denen er zuordnet. Sind es dieselben, sähe auch ein frischer Dienst nichts
  anderes. Kam etwas, ist er im nächsten Durchlauf wieder dran, gewöhnlich eine Minute später, danach in denselben Abständen wie oben.
  Er kommt schnell zur Ruhe: VBB und VBN schicken ab etwa 6:30 Uhr am Folgetag nichts mehr, DELFI noch 4 bis 7 Zeilen in den letzten
  Stunden vor dem Schließen. IRIS führt jeden Zug unter dem Kalendertag, an dem er losfährt. Vom Folgetag zählen nur Züge, die vor der
  letzten Ankunft des Tages losfahren; die übrigen melden noch bis mittags.
- Geschlossen kommt er in seine Tagesdatei. Gelingt das `auskunft.echtzeit_abschluss_frist` (6 Stunden) lang nicht, schließt er mit
  dem, was er hat, und ohne Tagesdatei: Nach einem Neustart lädt er neu. Ein Nachladen, das dann noch
  hängt, bricht dafür ab. Kam der Tag erst nach seinem Ende in den Speicher, etwa nach einem Neustart, zählt die Frist ab da.
- Vollständig ist ein Tag nur nach einem Laden am Stück, bei dem nichts dazukam. Ein Nachholen danach ersetzt das nicht, denn es behält,
  wie das Laden fremde Fahrten, Halte und alte Kennungen zugeordnet hat. Ein Tag, der ohne das schließt, hat Lücken: Vielleicht fehlt zu
  einem Ausfall die Rücknahme. Besucher sehen ihn, wie er ist, aber die Fahrten, die noch vorläufig waren, bleiben es, und in
  `ankunft_lauf` bleibt er offen. Nach den offenen Tagen lädt er weiter am Stück, 1, 2, 4 … Minuten nach dem vorigen Versuch, höchstens
  alle sechs Stunden: rund zehnmal am ersten Tag, danach viermal am Tag. Kommt dabei einmal nichts dazu, schließen die Fakten. Gelingt es
  bis drei Tage nach seinem Ende nicht, schreiben sie ihn, wie er ist, und das Log warnt einmal („vielleicht mit Lücken“). Ist der Grund
  danach behoben, lädt und schreibt ihn `fakten-neu` neu. Lässt sich ein Tag gar nicht laden, bleibt er offen und behält seine
  vorläufigen Zeilen. `/health` nennt solche Tage unter `luecken` und antwortet weiter mit 200.
- Ab dem Ende eines Tages bis zum Schließen wird keine Fahrt mehr endgültig. Was danach noch kommt, einzelne Zeilen von DELFI und IRIS,
  fehlt dem Tag: Wann eine Zeile ankam, steht nicht in der Datenbank.
- Solange ein Tag offen ist, liest er nach jedem Laden am Stück zweimal nach, was währenddessen ankam: je Quelle ab 30 Minuten vor ihrem
  Stand davor, spätestens ab der letzten Soll-Ankunft des Tages. Erst dann werden Fahrten endgültig. Der Verarbeiter schreibt die Zeilen
  einer Quelle in der Reihenfolge ihrer Abrufzeit, auch wenn er aufholt, denn der Sammler holt je Quelle einen Abruf nach dem anderen
  (auch bei IRIS) und stempelt ihn, wenn die Antwort da ist. Bricht er zwischen zwei Tabellen eines Bündels ab, schreibt er die
  fehlenden nach dem Neustart; beim Aufholen deckt ein Bündel mehr als 30 Minuten ab, und dann folgen ältere
  Zeilen auf neuere. Auch eine zurückgestellte Uhr oder ein Ordner `<quelle>.nachtrag` für eine Echtzeitquelle bricht die Reihenfolge.
  In der Zeitleiste holt das nächste Laden am Stück solche Zeilen, in den Fakten schon endgültiger Fahrten fehlen sie.
- Fehlt einer Tagesdatei wegen geänderter Sollzeiten Echtzeit, ersetzen Fakten, Reisen und Prognosen sie: Der Tag lädt einmal aus
  ClickHouse und schreibt sie neu. Karte und Tafel zeigen ihn bis dahin mit den Lücken.
- Endgültige Fahrten liest der Faktenschreiber nur zwischen zwei ganzen Abrufen, je `editor.schreib_stapel` Zeilen; ein Nachladen, das
  dann beginnt, wartet so lange. Scheitert eins, während sie entstehen, auch noch beim Schreiben der letzten Zeilen, schreibt die
  nächste Runde sie noch einmal (Log „lud die Echtzeit nicht vollständig nach“). Die letzten Fahrten eines Tages warten, bis er
  geschlossen ist; vorher gelten auch seine Fakten nicht als abgeschlossen.
- Bricht das Lesen aus IRIS oder von Ausfällen ganzer Fahrten ab, verfällt, was noch nicht vollständig gelesen ist: Zu einem Ausfall
  fehlt sonst vielleicht die Rücknahme oder die Fahrt, die an seiner Stelle fährt. Große IRIS-Abfragen übernimmt die Auskunft in
  Stapeln von 200.000 Meldungen; fertige Stapel bleiben.
- Der Faktenschreiber schreibt jeden Tag für sich. Scheitert einer, während andere gelingen, kommt er nach ihnen wieder dran,
  höchstens eine Stunde später. Einen früheren Fahrplan hält er nur, solange er den einen Tag damit schließt. Auch
  dafür muss der Tag in Ruhe laden; sonst versucht er es 5, 10, 20, 40 und 80 Minuten nach dem ersten Mal wieder, danach jede Stunde.
  `auskunft.echtzeit_abschluss_frist` nach dem ersten Mal hat auch er Lücken und versucht es höchstens alle sechs Stunden wieder. Drei Tage
  nach seinem Ende schließt er mit dem, was er am Stück geladen hat und was sich nachholen ließ (`/health`, `luecken`).
  Lässt sich der Fahrplan oder der Tag selbst nicht laden, bleibt er offen.

`TestEigenschaftenStoerungen` lässt Laden und Schreiben im Betrieb über mehrere Tage zufällig scheitern und vergleicht mit einem
frischen Dienst; mehr Fälle mit `go test ./internal/rekonstruktion -run Stoerungen -stoerungen 1000`.

(Prognosen: jede zweite Fahrt.) Dazu bekommen rund 2.000 Fahrten am Tag Echtzeit, die vorher keine hatten. Kosten: 15 MB
Arbeitsspeicher je Tag und 14 MB für das Verzeichnis der Fahrten je offenem Tag; die Abfrage beim Nachladen braucht 0,08 s
Rechenzeit in ClickHouse je Minute (vorher 0,18 s), ein ganzer Tag 1,5 s und 250 MiB.

Seit Version 0.15.1 reißt ein ausgefallener Halt nicht mehr den ganzen Zug mit. Gemessen an Zügen und S-Bahnen vom
14. und 15.12.2026: 20 und 25 Züge galten als ganz ausgefallen, obwohl sie Teile ihres Wegs fuhren; an 700 bis 760
Halten je Tag kam der Zug an, stand aber als ausgelassen da, und an 560 bis 680 zählte eine Ankunft, die ausfiel. Die
Ausfallquote sinkt um 0,04 Prozentpunkte; Busse und Bahnen ohne IRIS ändern sich nicht. An 550 bis 600 Halten hinter
ausgefallenen ändert sich die Verspätung: Sie weicht im Mittel 1,4 statt 9,7 und 4,1 Minuten vom Endstand von IRIS ab.

## Kennzahlen der Aufzeichnung

`GET /start/zahlen` liefert Kennzahlen der Aufzeichnung: Datensätze und Platz je
Tabelle, Pünktlichkeit, Verspätung und Ausfälle der letzten `auskunft.startseite_tage` Tage
(aus `ankunft`), Echtzeit je Quelle am laufenden Tag, aktive Autobahn-Baustellen und -Sperrungen,
NINA-Warnungen. Die Auskunft berechnet sie höchstens
jede `auskunft.startseite_takt` im Hintergrund neu. Aus zwei Messungen ergibt sich der Zuwachs je
Sekunde, mit dem die Seite die Zähler live weiterzählt.

Die Tabelle „Pünktlichkeit nach Gattung“ zeigt je Betriebstag Fern- und Nahverkehr als Summe und
darunter die Gattungen (ICE, IC, EC, Railjet, RE, RB, S-Bahn, U-Bahn, Straßenbahn, Bus, Fähre …).

### Gattungen (`auskunft.gattungen`)

Jeder Eintrag lautet `"Gattung|Bereich|Verkehrsarten|Muster"`; die erste passende Regel gilt,
sonst „ohne Zuordnung“. Verkehrsarten sind GTFS-`route_type`s als Zahlen oder Bereiche
(`2,100-117`), das Muster ein regulärer Ausdruck (RE2) auf den Liniennamen (`^ICE( |[0-9]|$)`).
Beides darf leer sein. Startseite und Editor-Dimensionen „Gattung“ und „Fern- oder Nahverkehr“
nutzen dieselben Regeln. Eine neue Gattung ist ein neuer Eintrag; die Faktentabelle bleibt
unverändert, weil die Zuordnung bei jeder Abfrage aus `linie` und `route_type` entsteht.


## Oberfläche

Die Oberfläche ist ein eigenes Projekt: https://github.com/oepnvnet/frontend (Svelte), gestaltet mit
https://github.com/oepnvnet/style. `npm run build` baut sie zu statischen Dateien in `dist/`; die Auskunft liefert sie
aus dem Ordner `auskunft.oberflaeche_ordner` (Vorgabe `/oberflaeche/aktuell`), am internen wie am öffentlichen Port.

| Adresse | Antwort |
|---|---|
| `/`, `/ort/<Name>`, `/zug/<Name>`, `/linie/<Name>`, `/verbindung`, `/zahlen`, `/karte`, `/lage`, `/erkunden`, `/abfrage` | `index.html` mit gesetzten Platzhaltern, `Cache-Control: no-cache`; was gewählt ist, steht hinter dem Fragezeichen |
| `/assets/…` | Dateien mit Hash im Namen, `Cache-Control: public, max-age=31536000, immutable` |
| `/favicon.svg` und andere Dateien der obersten Ebene | unverändert, `Cache-Control: no-cache` |
| `/editor`, `/karte` (302), `/entwurf/…` (301) | Weiterleitung auf `/`; `/karte/…` und `/erkunden/…` bleiben Schnittstellen |

- Die Daten kommen aus den Schnittstellen unter `/start/`, `/erkunden/`, `/muster/`, `/karte/`, `/reise/`, `/editor/` und
  `/teilen/`. Die Oberfläche meidet `/reise`, das am internen Port die Reise als JSON liefert.
- Die Auskunft prüft je Anfrage, ob sich `index.html` geändert hat, und liest sie dann neu. Ein neu entpackter Stand gilt
  ohne Neustart.
- Fehlt `index.html`, startet die Auskunft trotzdem und schreibt eine Warnung ins Log („Die Oberfläche fehlt: …“). Die
  Seiten antworten dann mit 503 und demselben Satz, die Schnittstellen laufen weiter.
- Ausrollen: `deploy/oberflaeche.sh` holt `frontend.tar.gz` aus dem neuesten Release von `oepnvnet/frontend`
  (`OBERFLAECHE_QUELLE`), entpackt es nach `${FS_DATEN}/oberflaeche/stand-<Zeit>` und hängt den Verweis `aktuell` in einem
  Schritt auf den neuen Stand. Die letzten `OBERFLAECHE_BEHALTEN` Stände (2) bleiben liegen, damit offene Seiten ihre
  Dateien finden. Misslingt der Abruf, bleibt der bisherige Stand. `ausrollen.sh` ruft das Skript bei jedem Ausrollen
  auf; eine neue Oberfläche allein: `sudo bash oberflaeche.sh` im Ordner `deploy`. `compose.yml` bindet
  `${FS_DATEN}/oberflaeche` schreibgeschützt unter `/oberflaeche` ein.
- Das Archiv `frontend.tar.gz` enthält den Inhalt von `dist/` mit `index.html` auf oberster Ebene
  (`tar -czf frontend.tar.gz -C dist .`).
- Einige Abschnitte unten nennen noch Sichten, Knöpfe und Fenster der früher eingebetteten Seite (Sicht
  „Zahlen“, Erkunden, Abfrage-Editor). Ihre Schnittstellen und Einstellungen gelten weiter.

## Verspätungskarte

Die Auskunft liefert unter `/karte/…` die Daten einer Karte: Bahnhöfe und
Halte nach mittlerer Verspätung, Abschnitte zwischen zwei Halten nach
Verspätungszuwachs, dazu Autobahn-Baustellen und NINA-Warnungen. Die Grundkarte
ist im Bedienfeld wählbar (`karte_stile`): OpenFreeMap (OpenStreetMap, weltweit)
ist die Vorgabe, im Dunkelmodus die dunkle Variante (`karte_stil_dunkel`);
basemap.de (BKG) zeigt nur Deutschland. Die Wahl merkt sich der Browser. Bis Zoomstufe 8 zeigt die Karte Züge und S-Bahnen, darüber
auch U-Bahn, Tram und Bus.

**Öffentlich:** Ein Reverse-Proxy beendet TLS und leitet zum Port 8083 der Auskunft. Dieser Port liefert die Oberfläche und ihre Schnittstellen, dazu
Sicherheitsköpfe (`auskunft.oeffentlich_csp`); `/reise`, `/health` und `/metrics`
gibt es nur intern auf Port 8082. Der Port 8083 wird in `.env` mit
`FS_AUSKUNFT_OEFFENTLICH=0.0.0.0:8083` freigegeben (Vorgabe `127.0.0.1:8083`).

**Länder-Sperre** (seit 15.10.2026, `auskunft.sperr_*`): Besucher aus den Ländern in `auskunft.sperr_laender` bekommen am öffentlichen Port 403 mit `sperr_text`. Die Netze eines Landes holt die Auskunft aus den Listen von ipdeny.com (`sperr_quelle_v4`, `sperr_quelle_v6`), legt sie in `sperr_ordner` ab (auf dem Server `/tage/sperrlisten`) und holt sie alle `sperr_auffrischen` neu; misslingt ein Abruf, gilt die bisherige Liste weiter, eine Fehlerseite ersetzt sie nie. Die Adresse des Besuchers steht in der Kopfzeile `sperr_ip_kopf` (der Proxy setzt `X-Real-Ip`). Zähler `fahrtenschreiber_sperre_abgewiesen_total{land}` und `fahrtenschreiber_sperre_netze{land,familie}` auf Port 8082 unter `/metrics`; Log „Sperrliste geladen“. Weitere Länder: Code in `sperr_laender` ergänzen und die Auskunft neu starten. Eigene Adressen, die immer durchkommen sollen, in `sperr_ausnahmen`. Die Listen sind nach Ländern geführt und nie ganz genau: ein Besucher mit VPN außerhalb des Landes kommt durch, selten trifft es Adressen in anderen Ländern.

**Adresse https://oepnv.net:** Die Schreibweisen `opnv.net`, `www.opnv.net` und `www.oepnv.net` leiten dauerhaft (308) mit Pfad und Query auf `oepnv.net` weiter.

Die Schieberegler für Tag und Uhrzeit beginnen beim ersten Abruf der Echtzeit
(`aufzeichnung_ab` in `/karte/konfig`, 06.10.2026, 02:09). Abspielen hält bei der aktuellen Zeit an
(`karte_abspielen_schritt`, `karte_abspielen_takt`); eine Zeit in der Zukunft trägt den Hinweis
„Prognose“. Mittlere und höchste Verspätung zählen nur Fahrten mit Echtzeit; Abschnitte entstehen nur
aus Fahrten mit Echtzeit.

### Strecken und Durchfahrten (seit 07.10.2026)

- Ein Abschnitt ohne Halt dazwischen (ICE Wittenberge – Berlin-Spandau) folgt dem kürzesten Weg über
  Bahnhöfe, die andere Züge auf dem Weg bedienen. Grundlage ist das Streckennetz aus allen Abschnitten
  der Verkehrsklassen `karte_strecke_klassen` im Fahrplan, einmal je Fahrplan gebaut. Abschnitte ab
  `karte_strecke_ab` Metern (10 km); der Weg darf höchstens `karte_strecke_umweg` Prozent der Luftlinie
  lang sein (130 %), sonst bleibt der Strich gerade. Lange Sprünge auf dem Weg werden selbst verfeinert.
- Durchfahrten sind gestrichelt und seitlich versetzt gezeichnet, die durchfahrenen Bahnhöfe als hohle
  Ringe. Ein Klick listet alle Verbindungen an der Stelle mit Linien, Kennzahlen und den Bahnhöfen ohne
  Halt und hebt die gewählte hervor.
- Das Bahnhofs-Popup nennt Züge, die ohne Halt durchfahren (kursiv), mit einer Zeit, die nach dem Weg
  zwischen den Nachbarhalten geschätzt ist.
- Darstellung „automatisch“ zeigt bis `karte_strecken_bis_zoom` (7) Strecken: je Stück zwischen zwei
  Bahnhöfen zusammengefasst, Zuwachs nach Fahrten gewichtet. Darüber einzelne Verbindungen.

Aufruf vom Arbeitsplatz über einen Tunnel (auch für die internen Pfade):

```bash
ssh -N -L 18082:127.0.0.1:8082 fahrtenschreiber
```

Danach `http://127.0.0.1:18082/` öffnen.

| Pfad | Liefert |
|---|---|
| `/karte/konfig` | Grundkarte, Bibliothek, Zoomstufen, Zeitfenster, Verkehrsmittel |
| `/karte/lage?zeit&wissen=ist\|stand&verkehr&rahmen` | `summe` (Ankünfte, Ausfälle, Ankünfte mit Echtzeit, mittlere Verspätung in min, Halte, Abschnitte) über den ganzen Rahmen; nur mit `rahmen` dazu Halte und Abschnitte darin als GeoJSON, je höchstens `karte_max_objekte` (5000), die mit den meisten Fahrten zuerst. Ohne `rahmen` gilt ganz Deutschland und die Antwort enthält nur die Summe (seit Version 0.3.24; vorher 11,8 MB GeoJSON) |
| `/karte/fahrzeuge/{z}/{x}/{y}?zeit` | Fahrzeugkarte: jedes Fahrzeug, das gerade fährt, in der Web-Mercator-Kachel z/x/y (Zoomstufen aus `karte_fahrzeuge_stufen`), siehe „Fahrzeugkarte“ |
| `/karte/suche?text=` | Halte und Linien in ganz Deutschland mit Lage, höchstens `auskunft.karte_suche_anzahl` je Gruppe; eine Linie mit Rahmen um ihre Halte, `linie_seite` und einem Fahrzeug, das gerade fährt (`null`: keines) |
| `/karte/fahrzeug?id&zoom&zeit` | eine Fahrt der Fahrzeugkarte mit allen Halten (geplant, erwartet, `entfällt`) und dem Verlauf je Abschnitt |
| `/karte/halt?id&zeit&wissen&verkehr` | Fahrten eines Halts im Zeitfenster, mit Durchfahrten (`durchfahrt: true`), höchstens `karte_halt_max_fahrten` |
| `/karte/baustellen?zeit&rahmen&linien=0\|1` | Autobahn-Ereignisse im Stand des Zeitpunkts, aus `autobahn_ereignis` |
| `/karte/baustelle?id&zeit` | ein Autobahn-Ereignis mit Beschreibung und Linie |
| `/karte/warnungen` | aktuelle NINA-Warnflächen (mowas, dwd, lhp, police) |
| `/karte/warnung?id` | Text einer dieser Warnungen: Beschreibung, was zu tun ist, Gebiet, Absender |
| `/karte/halte/{z}/{x}/{y}` | Halte für die Live-Karte, je Station einer; Stufen in `/karte/konfig` unter `ebenen.halte` |
| `/karte/ausfaelle/{z}/{x}/{y}?zeit` | Halte, an denen Abfahrten der nächsten Stunde ausfallen (`n` von `von` geplanten), im Stand der Fahrzeugkarte |
| `/karte/linie?name&bei&zoom` | ganze Linie: Weg, Halte, Endhalte, Rahmen. `name` ist `linie_seite`; `mehrfach`: den Namen gibt es an mehreren Orten, dann wählt `bei=Breite,Länge` den nächsten |
| `/karte/linie/fahrzeuge?name&bei&zoom&zeit` | alles, was gerade auf ihr fährt, in der Form von `/karte/fahrzeuge` |
| `/karte/baustellen/{z}/{x}/{y}` | Baustellen, Sperrungen und Warnungen auf Autobahnen, die jetzt gelten, nur mit Titel (Zoomstufe 6) |
| `/karte/aufzuege` | Aufzüge und Rolltreppen außer Betrieb in ganz Deutschland; `halte` nennt den Bahnhof, wie Karte und Tafel ihn nennen |
| `/karte/leihen/{z}/{x}/{y}` | freie Räder, Roller und Autos, Stationen mit ihrer Zahl (Zoomstufe 12) |

- Antworten der Karte gehen kompakt und, wenn der Browser es annimmt, gzip-gepackt raus.
  `/karte/lage` nutzt kurze Schlüssel ohne Namen (Legende in `/karte/konfig` unter
  `schluessel`); Namen liefert `/karte/namen?ids=…` beim Klick. Abschnitte nennen die Zahl der durchfahrenen Bahnhöfe
  (`u`), ihre Kennungen nicht mehr (früher `p`).
- Fahrplanwechsel (etwa einmal in der Woche, kurz nach 0 Uhr UTC): Der neue Fahrplan lädt neben dem alten (je gut 1 GB). Vorher gehen die
  abgeschlossenen Tage aus dem Speicher (`gibTageFrei`), denn am 29.12.2026 reichten 5 GiB dafür nicht, und die Seite fehlte 55 Sekunden.
  Danach räumt `vergissFahrplan` alles weg, was den
  alten nennt. Ein neuer Zwischenspeicher, der einen Fahrplan nennt, gehört dort und in `TestAlterFahrplanWirdFrei` hinein.
- Tages-Speicher: Die Auskunft hält höchstens `tage_im_speicher` Tage und
  `echtzeit_max_aenderungen` Änderungen (Vorgabe 100 Mio., rund 16 Byte je Änderung);
  darüber weicht der am längsten ungenutzte Tag. Die Karte lädt nur Tage, deren
  Fahrten das Zeitfenster erreichen. Speicher des Dienstes: siehe „Auskunft“, Punkt Speicher.
- Geschwindigkeit: Eine Kartenlage rechnet auf `karte_rechenkerne` Kernen (compose
  gibt `auskunft` 4 Kerne, `FS_AUSKUNFT_CPUS`). `vorladen` holt beim Start die Tage,
  die die Karte für „jetzt“ braucht. Lagen gelten wie Daten von heute, bis ihr Zeitfenster samt
  `verspaetung_puffer` vor gestern liegt; dann wie abgeschlossene Tage (siehe „Zwischenspeicher und Köpfe“). Die Seite lädt einen Rand von `karte_rand_prozent`
  (50 %) je Seite und in der Übersicht ganz Deutschland; beim Verschieben fragt sie
  erst außerhalb davon neu.
- Autobahn-Ereignisse folgen dem Zeitregler, denn sie kommen aus der Aufzeichnung
  (seit 06.10.2026). NINA-Warnungen zeigen immer den aktuellen Stand; die Listen
  zeichnet die Quelle `nina` zusätzlich auf (Tabelle `dokument`).
- Einstellungen in `[auskunft]`: `karte_fenster`, `karte_max_objekte`,
  `oeffentlich_adresse`, `oeffentlich_csp`, `karte_stile`, `karte_stil_dunkel`, `karte_sprache`, `karte_bibliothek`, `karte_bahn_bis_zoom`, `baustellen_dienste`,
  `baustellen_linien_ab_zoom`, `nina_url`, `nina_quellen`, `nina_abstand`, `nina_max`.
- Ist NINA nicht erreichbar, meldet die Karte das unter der Statuszeile; die
  übrigen Ebenen arbeiten weiter.
- Ortsnamen auf den OpenStreetMap-Karten in `karte_sprache` (Vorgabe de), sonst Landessprache.
- Ladeanzeige: Dauert eine Anfrage länger als `karte_lade_leiste_ab` (200 ms),
  läuft oben eine Leiste. Ab `karte_lade_hinweis_ab` (3 s) erklärt ein Hinweis
  über der Karte, was gerade lädt, etwa die Echtzeit eines neuen Tages oder die
  Grundkarte.

## Fahrzeugkarte

`/karte/fahrzeuge/{z}/{x}/{y}` zeigt jedes Fahrzeug, das gerade fährt, an seiner Stelle auf seinem Weg. Die Auskunft
rechnet alle `karte_fahrzeuge_takt` (30 s) einen **Stand** für ganz Deutschland, nur aus Fahrplan und Echtzeit im
Speicher, ohne Abfrage an ClickHouse. Die Stände sind an der Uhr ausgerichtet (`stand` ist durch den Takt teilbar);
jede Antwort gilt bis zum nächsten Stand (`max-age` bis dahin), so teilen alle Besucher dieselben Antworten im
Eingangsproxy. Solange in den letzten `karte_fahrzeuge_ruhe` (2 min) jemand gefragt hat, rechnet sie den nächsten
Stand drei Sekunden vor seiner Zeit; ohne Besucher rechnet sie nichts. Nichts davon hängt am Besucher.

- **Kacheln:** Web-Mercator XYZ. `karte_fahrzeuge_stufen` nennt je Stufe `ab_zoom|kachel_zoom|klassen`; Vorgabe
  `0|5|zug` (ganz Deutschland: Fern- und Regionalzüge), `8|8|zug,sbahn,stadtbahn,faehre`, `11|10|alle`. Die Seite
  liest die Stufen aus `/karte/konfig` (`fahrzeuge`) und fragt die Kacheln ihrer Ansicht. Ein Fahrzeug liegt in genau
  einer Kachel, nach seiner Lage zum Stand. Klassen, die eine Stufe nicht einzeln zeigt, kommen als Zahl je Zelle
  (`zellen`, Kachel in 16 × 16 Zellen, Lage = Schwerpunkt der Fahrzeuge).
- **Fahrzeug:** `id` (Betriebstag und Hash der trip_id, über die Stände gleich), `linie`, `nummer`, `art` (Gattung
  nach `auskunft.gattungen`), `klasse`, `ziel`, `betreiber`, `echtzeit`, `verspaetung` (Sekunden am nächsten
  Ereignis: Abfahrt, solange es steht, sonst Ankunft; `null` ohne Echtzeit), `lon`/`lat` (Lage zum Stand), `ende`
  und `beine`: die Abschnitte zwischen bedienten Halten ab dem ersten noch nicht beendeten, bis mindestens zwei Takte
  nach dem Stand, je mit `von`, `nach` (Schlüssel in `halte`), `ab_soll`, `ab`, `an_soll`, `an` (Unix-Sekunden) und
  `weg` (Schlüssel in `wege`). Ausgefallene Fahrten fehlen; ausgelassene Halte überspringt der Abschnitt.
- **Verläufe:** `wege[k].punkte` ist eine Polyline (Google, Genauigkeit 1e-5, Breite zuerst) in Fahrtrichtung, je Stufe
  vereinfacht: Bahnen aus der Streckendatei des Dienstes gleise (1, 100, 500 m), Busse aus der des Dienstes strassen
  (1, 30 m); feinste Stufe in der obersten Kartenstufe, also ab Zoom 11 für alle Fahrzeuge. `art`: `gleis`, `strasse`,
  `luftlinie` (kein Verlauf bekannt, Großkreis mit einem Punkt je 20 km) oder `gemischt`. Die Auskunft liest beide
  Dateien bei der ersten Anfrage nach einem neuen Fahrplan (rund 7 s) und hält die Verläufe kodiert am Stück (133 MB). Hat eine Richtung einen eigenen Verlauf, gilt er, sonst der
  der Gegenrichtung umgedreht.
- **Lage auf der Straße:** Die feinste Stufe weicht höchstens 1,5 m vom Weg in OpenStreetMap ab (Vereinfachung 1 m und
  Rundung der Polyline auf 1e-5 Grad); der Kartengrund zeichnet die Straßen bis auf 0,3 m genau dort (95 %). So bleibt
  ein Fahrzeug bis Zoom 17 auf der gezeichneten Straße, auch in Kurven und Kreisverkehren. Gemessen am 18.12.2026 an
  Punkten alle 2 m entlang der Verläufe gegen das Netz aus OpenStreetMap:

  | | Stufe 5 m bzw. 10 m (bis 0.12) | Stufe 1 m |
  |---|---|---|
  | Bus, Hamburg | Median 0,76 m, 95 % 3,3 m, höchstens 5,3 m | 0,23 m, 0,73 m, 1,5 m |
  | U-Bahn und S-Bahn, Hamburg | 1,2 m, 6,1 m, 9,8 m | 0,24 m, 0,77 m, 1,4 m |
  | Straßenbahn, Bremen | 1,0 m, 5,2 m, 10,1 m | 0,26 m, 0,76 m, 1,4 m |
  | Lage in der Seite, Bus 218 Hamburg (je Sekunde) | 0,47 m, 3,5 m, 4,4 m | 0,40 m, 0,66 m, 1,1 m |

- **Tempo:** `wege[k].tempo` nennt die Geschwindigkeit entlang des Verlaufs in Fahrtrichtung: Meter und km/h im
  Wechsel, etwa `[372,30,24,14,391,50]` (372 m Tempo 30, 24 m Kurve mit 14 km/h, dann 391 m Tempo 50). Es kommt aus
  den Streckendateien (siehe „Gleise und Strecken“, Feld `tempo`) und enthält die Kurven; fehlt es für ein Stück
  (Luftlinie, Datei ohne Tempo), fehlt das Feld.
- **Übergang am Halt:** Der Dienst legt jedes Paar von Halten für sich auf die Straße, am selben Halt enden und
  beginnen zwei Wege darum oft einige Meter auseinander (Bus: 10 % über 3 m, 3 % über 10 m; Bahn: 14 % über 3 m). Das
  Fahrzeug steht am Ende des vorigen Wegs und gleitet auf den ersten 40 m in den neuen, statt am Halt zu springen.
- **Bewegen (Seite):** Zur Zeit t gilt der erste Abschnitt mit `an > t`. Vor `ab` steht das Fahrzeug am Anfang seiner
  Linie (Halt am Bahnhof, Warten am ersten Halt), danach fährt es die Linie entlang. Mit `tempo` rechnet die Seite je
  Verlauf, Klasse und Fahrzeit einmal eine Fahrt: in Schritten von max(10 m, Länge/500) so schnell, wie Tempo und Anfahren
  erlauben (Bus 1,0 m/s², Tram und U-Bahn 1,2, S-Bahn 0,9, Zug 0,45), rückwärts so, dass es vor langsameren Stücken
  und am Halt ebenso bremst. Gibt der Fahrplan mehr Zeit (`ab` bis `an`), sinkt eine gemeinsame Höchstgeschwindigkeit,
  bis die Fahrt die Zeit füllt: Das Fahrzeug fährt auf den schnellen Stücken langsamer; Kurven, Anfahren und Bremsen
  bleiben, bis die Höchstgeschwindigkeit unter ihr Tempo fällt. Bus 218 U Fuhlsbüttel → Preetzer Straße (787 m in 3 min)
  fährt so 16 km/h auf der Geraden und biegt mit 14 km/h ab. Gibt der Fahrplan weniger Zeit, als die Fahrt braucht,
  fährt es überall im selben Verhältnis schneller. Ohne `tempo` fährt es
  gleichmäßig mit festem Anfahren und Bremsen (je 18 % der Zeit). Gemessen wird entlang der Linie (Abstände wie die
  Auskunft: Breite und Länge mal Kosinus der Breite). Kein Abschnitt mit `an > t`: es steht am Ende des letzten; mit
  `ende` verschwindet es dann. Ohne Echtzeit sind die erwarteten Zeiten die geplanten.
- **Stehzeit:** Kommen zwischen zwei Halten mindestens `auskunft.karte_steht_ab` (3 min) Verspätung dazu, nennt `steht` von
  wann bis wann der Zug vermutlich stand: so lange, wie dazukam, bis zu der Meldung, die davon zuerst mindestens die Hälfte
  nannte. Davor und danach fährt er nach Plan. War die Verspätung schon vor der Abfahrt gemeldet, fehlt `steht`, und er fährt
  gleichmäßig langsamer. `lon` und `lat` folgen dem schon; wo er stand, weiß keine Quelle.
- **Eine Fahrt:** `/karte/fahrzeug?id=…&zoom=…` liefert alle Halte (`an`/`ab` erwartet, `null` bei `entfällt`) und je
  Abschnitt den Verlauf in der Stufe zum Zoom; nur für Fahrten der Tage, die der Stand berührt (sonst 404).
- **Vergangenheit:** `zeit=` (wie bei `/karte/lage`) rechnet den Stand zu diesem Zeitpunkt mit allem, was je bekannt
  wurde; solche Stände hält ein Zwischenspeicher (`karte_fahrzeuge_mb`, die Hälfte für Stände, die Hälfte für fertige
  Kacheln).

Gemessen am 17.12.2026 mit `GOMAXPROCS=2` (wie der zweite Stapel), Aufnahme vom 15.12. und laufender Betrieb auf
dem Server (Probe neben dem zweiten Stapel, 19:20 Ortszeit):

| | Fahrzeuge | Antwort roh | zstd | gzip | Zeit |
|---|---|---|---|---|---|
| Stand ganz Deutschland, 15.12. 13:37 | 39.890 (34.166 Busse, 2.005 Züge) | | | | 268 ms Rechnen, 54 MB belegt, Stand 7 MB |
| Stand ganz Deutschland, 17.12. 19:20 | 22.177 bis 22.581 | | | | auf dem Server (2 Kerne, Nice 10) 10 von 11 Ständen 0,1 bis 0,25 s, einer unter 0,5 s; der erste nach dem Start 3 s mehr (Verläufe lesen) |
| Hamburg, Zoom 12 (2 Kacheln z10) | 743 bis 982 | 432 bis 660 KB | 97 bis 139 KB | 96 bis 147 KB | je Kachel 1 bis 6 ms neu, unter 1 ms danach |
| Hessen, Zoom 8 (12 Kacheln z8) | 1.922 bis 2.106 | 1,2 bis 1,5 MB | 275 bis 329 KB | 267 bis 337 KB | zusammen 20 bis 32 ms neu |
| Deutschland, Zoom 6 (4 Kacheln z5) | 1.842 bis 1.949 | 1,0 bis 1,1 MB | 236 bis 251 KB | 237 bis 265 KB | zusammen 12 bis 15 ms neu |

Speicher der Auskunft dazu: 96 MB lebender Heap auf dem Server (Verläufe 74 MB, Stände 12 MB, Kacheln 11 MB), höchstens
`karte_fahrzeuge_mb` mehr für vergangene Stände und Kacheln.

Was das Tempo kostet, gemessen am 18.12.2026 lokal mit `GOMAXPROCS=2` und der Aufnahme vom 15.12. (dieselben Stände
mit Streckendateien ohne und mit Tempo; vier Kacheln z10 um Hamburg, 815 bis 897 Fahrzeuge):

| | ohne Tempo | mit Tempo |
|---|---|---|
| vier Kacheln, 08:00:30 | 604 KB roh, 127 KB gzip | 628 KB roh, 134 KB gzip |
| je Fahrzeug, 08:00 bis 17:30 | 584 bis 690 B roh, 126 bis 145 B gzip | 605 bis 717 B roh, 132 bis 153 B gzip |
| eine Fahrt (Bus, `/karte/fahrzeug`, Zoom 12) | 6,5 bis 8,0 KB roh, 1,9 bis 2,1 KB gzip | 7,0 bis 8,6 KB roh, 2,0 bis 2,3 KB gzip |
| Verläufe im Speicher | 73 MB | 81 MB |

Die Seite hält bei 5.000 Fahrzeugen 59,6 bis 59,9 Bilder je Sekunde (ohne Tempo 59,9), bei 40.000 59,5 bis 59,7
(ohne 59,5), gemessen mit `OEPNV_KARTE=beispiel` und `OEPNV_KARTE_ALLE=1`. Die Tabelle eines Verlaufs kostet 3 bis 9 µs;
sie entsteht erst, wenn ein Fahrzeug den Abschnitt fährt, nicht alle beim Eintreffen eines Stands.

Feinste Stufe 1 m und Kurven (Streckendateien Fassung 3, ganz Deutschland), dieselben Kacheln: 686 statt 628 KB roh,
164 statt 134 KB gzip (je Fahrzeug 188 statt 153 B gzip); eine Fahrt 9,5 statt 8,6 KB roh; Verläufe im Speicher 127
statt 81 MB.

### Ebenen der Live-Karte

`/karte/konfig` nennt unter `ebenen`, was dieser Server liefert und in welchen Kacheln. Jede Ebene kommt aus dem Speicher,
damit viele Ausschnitte keine Abfragen kosten:

- **Halte** entstehen beim ersten Aufruf aus dem Fahrplan (rund 1,5 s, 15 MB) und neu, sobald die Namen der Stationen da sind
  („Marienplatz (München)“). Verbünde führen manchen Halt mehrfach: gleicher Name im Umkreis von 1 km ist ein Punkt.
- **Ausfälle** zählt die Fahrzeugkarte beim Rechnen ihres Stands mit; eigene Rechenzeit kosten sie kaum.
- **Linien** hängen über gemeinsame Halte zusammen. Gibt es „1 · DB Regio Bus Bayern“ in zwei Städten, sind das zwei Linien.
  Die letzten bleiben im Speicher, höchstens 8 MB. Seltene Stücke ohne bekannten Verlauf (unter 10 % der Fahrten) fehlen.
- **Baustellen** liest die Auskunft höchstens alle 5 Minuten, wenn jemand die Ebene zeigt.
- **Leihfahrzeuge** ebenso: Stationen aus `gbfs_station_status`, dazu freie Fahrzeuge, die sich in `editor.leih_rueckblick`
  (14 Tage) gemeldet haben; `gbfs_fahrzeug` bekommt nur bei Änderungen eine Zeile. Den Rückblick liest die Auskunft einmal
  nach dem Start, je System und in Scheiben von 2 Mio. Zeilen, danach alle 5 Minuten ab der ersten
  Stunde, deren Zeilenzahl sich geändert hat, auch wenn verspätete Zeilen dazukommen. Liegt sie über einen Tag zurück oder
  sind Zeilen verschwunden, liest sie alles neu. Meldet ein Feed 24 Stunden nichts, zählen seine Fahrzeuge nicht. Am 24.12.2026 standen 23.879 von 75.706 freien Fahrzeugen länger
  als 24 Stunden still und fehlten bis dahin.

Namensnennung auf der Karte: Warnungen BBK (NINA) und Deutscher Wetterdienst, Baustellen Die Autobahn GmbH des Bundes, Aufzüge DB
InfraGO, Leihfahrzeuge MobiData BW und die Anbieter.

## Kartengrund

Der Hintergrund der Karte `/karte` (Land, Wasser, Wald und Parks, Bebauung, Straßen bis zur Wohnstraße, Gleise,
Grenzen, Namen von Orten, Stadtteilen, Straßen und Gewässern) kommt aus eigenen Vektorkacheln: eine PMTiles-Datei
auf der VM, die MapLibre in der Seite per Range-Anfrage in Stücken liest. Der Browser fragt dafür nur oepnv.net,
ohne Schlüssel und ohne fremden Kacheldienst. Die Schrift der Namen (Poppins als Glyphen) und der Stil liegen bei
der Oberfläche (oepnvnet/frontend, `src/seiten/karte/grund/`, `public/assets/kartenschrift-1/`).

- **Quelle:** der tägliche Planet-Build der Protomaps-Basemap (Version 4, aus OpenStreetMap und Natural Earth),
  https://build.protomaps.com. `pmtiles extract` holt per Range-Anfrage nur die Kacheln im Rahmen; es läuft kein
  Dienst dafür.
- **Inhalt:** bis Zoom 7 Europa von Irland bis Weißrussland (`-12,40,32,62`, 36 MB), ab Zoom 8 bis 14 Deutschland
  mit Rand bis Amsterdam, Basel, Wien und Kopenhagen (`4.0,45.8,17.0,56.2`); darüber vergrößert MapLibre bis
  Zoom 17. Beides in einer Datei (`pmtiles merge`). Build vom 17.12.2026: 5,87 GB.
- **Ablage:** `/daten/oepnv/karte/kartengrund/deutschland-<Build>.pmtiles` und `stand.json` (nennt die aktuelle
  Datei; die Seite liest es zuerst). Die vorige Datei bleibt liegen, ältere gehen. Werkzeug (`pmtiles`, Version und
  Prüfsumme fest im Skript) unter `/daten/oepnv/karte/werkzeug`, Protokoll in `/daten/oepnv/karte/kartengrund.log`.
- **Erneuern:** einmal im Monat (Timer `oepnv-kartengrund`, am 3. um 03:30 UTC plus bis zu einer Stunde) mit
  niedrigster CPU- und Plattenpriorität, zwei Verbindungen und höchstens 2 GB Speicher (Seitencache); 17.12.2026:
  33 Minuten, 52 s CPU. Eine Datei unter 3 GB oder ein Fehler lässt den bisherigen Grund stehen.
- **Ausliefern:** heute der Caddy von next (`deploy/next/Caddyfile`, `handle /kartengrund/*`, Ordner nur lesend
  eingebunden). Die Datei trägt den Tag ihres Builds im Namen und bekommt `public, max-age=31536000, immutable`,
  `stand.json` `max-age=300`. Ohne `encode`: Die Kacheln in der Datei sind schon gepackt. 6.000 Stücke zu 60 KB
  kosteten 3,3 s CPU; der Container blieb bei 15 MB eigenem Speicher (der Rest bis 128 MB ist Seitencache).
- **Nach dem Wechsel:** Der Eingang liefert `/kartengrund/` selbst aus, für oepnv.net und next.oepnv.net (dort
  hinter der Anmeldung). Vorbereitet und nicht angewandt: `deploy/proxy/Caddyfile` (`import kartengrund`, greift nur,
  wenn die Datei im Container liegt, sonst geht die Anfrage weiter wie bisher), `deploy/proxy/compose.yml` und
  `deploy/proxy/cache/compose.yml` (Ordner nur lesend unter `/srv/kartengrund`), `deploy/proxy/cache/nginx.conf`
  (`location /kartengrund/`, nicht durch den Zwischenspeicher). Mit dem nächsten Neuerstellen des Eingangs ist es da;
  geprüft in Wegwerf-Containern auf der VM (206 auf Range, `stand.json` 200, ohne Einbindung weiter an den Dienst).
  Die Glyphen der Karte (`.pbf`) liefert die Auskunft mit `application/x-protobuf` und gepackt aus.
- **Lizenz:** Daten © OpenStreetMap-Mitwirkende (ODbL 1.0); die Karte nennt „© OpenStreetMap“ mit Link auf
  https://www.openstreetmap.org/copyright. Natural Earth ist gemeinfrei. Die Orte der Suche stammen weiter aus
  VG250 (© GeoBasis-DE / BKG, dl-de/by-2-0) und stehen mit in der Zeile. Poppins: SIL Open Font License.

```bash
bash deploy/karte/ausrollen.sh                                  # Skript und Timer einrichten, beim ersten Mal holen
ssh oepnv sudo systemctl start oepnv-kartengrund                # jetzt neu holen (neuester Build)
ssh oepnv sudo bash /opt/oepnv-karte/kartengrund.sh 20261217    # einen bestimmten Build
ssh oepnv journalctl -u oepnv-kartengrund                        # was zuletzt geholt wurde
```

Zurück auf den vorigen Grund: in `stand.json` den Namen der vorigen Datei eintragen (sie liegt noch im Ordner).

## Gleise und Strecken (OpenStreetMap, ODbL)

Der Dienst `gleise` legt jeden Abschnitt zwischen zwei Stationen (Züge, S-Bahn, U-Bahn und Tram,
`gleise.klassen`) auf die Gleise von OpenStreetMap. Die Karte zeichnet die Abschnitte danach entlang der
Gleise; fehlt ein Verlauf, folgen sie wie bisher den Bahnhöfen.

| Schritt | Wie |
|---|---|
| Auszüge | `gleise.osm_urls` (Geofabrik: Deutschland und zehn Nachbarländer, zusammen rund 19 GB) nach `/daten/gleise/<Name>.osm.pbf`, je Auszug neu wenn älter als `gleise.osm_alter` (7 Tage), bedingt mit `If-Modified-Since`; Wege an Grenzen zählen einmal |
| Gleisnetz | zwei Durchgänge über den Auszug: Wege mit `railway` in `gleise.arten`, ohne `service` aus `gleise.ohne_service`, dann die Koordinaten ihrer Punkte; Kanten zwischen Weichen |
| Abschnitte | Paare aufeinanderfolgender Halte aus der neuesten Version von `auskunft.fahrplan_quelle`, je Paar von Stationen das Bahnsteigpaar mit den meisten Fahrten; auf Straßen je Richtung (siehe unten, Richtungen) |
| Anlegen | Gleise im Umkreis `gleise.fang` um die Bahnsteige (bis `gleise.kandidaten`), kürzester Weg (A*), höchstens `gleise.umweg` Prozent der Luftlinie; Vereinfachung je `gleise.toleranzen` (1, 100, 500 m) |
| Ergebnis | `/daten/gleise/strecken.json.gz`; die Auskunft liest es als `/gleise/strecken.json.gz` (`auskunft.karte_strecken_datei`) und prüft je `karte_gleise_pruefen`, ob es neu ist |
| Stufe | je Zoomstufe der Karte (`karte_gleise_ab_zoom`: 1 m ab Zoom 12, 100 m ab Zoom 9, darunter 500 m) |
| Tempo | je Kante die erlaubte Geschwindigkeit (siehe unten); je Strecke als `tempo` (Meter und km/h im Wechsel in Richtung `von` → `nach`), gleiche Geschwindigkeiten zusammengefasst, Stücke unter 50 m im längeren Nachbarn aufgegangen; darüber die Kurven als eigene, kürzere Läufe (siehe unten) |
| Takt | `gleise.takt` (6 h): neue Runde nur bei neuem Fahrplan oder Auszug; Strecken mit gleichem OSM-Stand werden übernommen. Ob es etwas zu tun gibt, steht im Kopf der gespeicherten Dateien; das Netz lädt der Dienst nur für eine neue Runde |

- Einrichten: Verzeichnis anlegen, bevor die Auskunft startet (sonst legt Docker es für root an):
  `sudo install -d -o 65532 -g 65532 /daten/fahrtenschreiber/daten/gleise`
- Eine Runde von Hand: `docker compose run --rm --no-deps gleise gleise -konfig /konfig/fahrtenschreiber.toml -einmal`
- Log: „OSM-Auszug geladen“, „Gleisnetz gelesen“, „Strecken geschrieben“ (mit `gelegt`, `ohne_gleis`,
  `ohne_weg`, `linien_ohne_gleis`). Abschnitte ohne Strecke stehen mit Grund, Verkehrsart und Abstand zum
  nächsten Gleis in `/daten/gleise/ohne_strecke.csv` (`gleise.bericht`, nur auf dem Server).
- **Linien ohne Gleis:** Linien mit route_type aus `gleise.pruefe_typen` (Straßenbahn), deren Halte zu
  weniger als `pruefe_anteil` Prozent (50) im Umkreis `pruefe_abstand` (300 m) an einem Gleis liegen,
  kommen als `linien_ohne_gleis` mit `ersatz_typ` (3, Bus) in die Streckendatei; Halte außerhalb
  Deutschlands zählen nicht. Die Auskunft führt sie beim Laden des Fahrplans als Bus
  (`auskunft.linien_ohne_gleis`, Log „Linien ohne Gleis mit neuem Typ geführt“). Liegen genug Halte an einer
  Gleisart aus `gleise.typ_je_art` (`funicular|7`), bekommt die Linie diesen Typ. Stand 07.10.2026: 32
  Buslinien (29 VLP Ludwigslust-Parchim, 3 VVR Vorpommern-Rügen; Straßenbahn-Variante nur am 19. und
  20.09.2026) und die Künzelsauer Bergbahn als Standseilbahn (7); Meldung an DELFI als Entwurf in
  `docs/meldungen/2026-10-07-delfi-route-type-0.md`.

**Busse auf dem Straßennetz (Dienst `strassen`).** Derselbe Dienst mit `-netz strassen` legt die Abschnitte der
Busse (`strassen.klassen`) auf das Straßennetz von OpenStreetMap: Wege mit `highway` in `strassen.arten`, ohne
`service` aus `strassen.ohne_service` (Parkplätze, Einfahrten), Fang 60 m, Umweg bis 300 %. Nur der Auszug
Deutschland (rund 4 GB, `strassen.osm_alter` 28 Tage); Netz und Ergebnis unter `/daten/gleise/strassen/`, die
Auskunft liest `/gleise/strassen/strassen.json.gz` (`auskunft.karte_strassen_datei`). Eigener Dienst in
`deploy/compose.yml` mit mehr Speicher (`FS_STRASSEN_SPEICHER`, Vorgabe 12 GB; `FS_STRASSEN_GOMEMLIMIT` 9 GiB).
Die Karte im Überblick nimmt für ein Stück zwischen zwei Halten zuerst den Gleisweg, dann den Weg über
durchfahrene Bahnhöfe, dann den Verlauf laut Fahrplan, wenn er vom geraden Weg abweicht, dann die Straße.
Eine Runde von Hand: `docker compose run --rm --no-deps strassen gleise -netz strassen -konfig /konfig/fahrtenschreiber.toml -einmal`.

**Tempo der Wege.** Beim Lesen des Netzes bekommt jede Kante eine Geschwindigkeit in km/h (ein Byte):

- `maxspeed`, sonst das kleinere aus `maxspeed:forward` und `maxspeed:backward`, sonst `maxspeed:type`, `zone:maxspeed`,
  `zone:traffic` oder `source:maxspeed`. Werte: Zahl (km/h), `30 mph`, `walk` (7), `none` (130), `DE:urban` (50),
  `DE:rural` (100), `DE:motorway` (130), `DE:zone30` oder `DE:zone:30`, `DE:living_street` (10), mehrere mit `;`:
  der kleinste. `signals` und `variable` zählen nicht.
- Ohne Angabe gilt die Vorgabe in Deutschland: Wohnstraße 50, verkehrsberuhigter Bereich 10, `service` 20, Autobahn
  130, Auffahrten 80; Haupt-, Land- und Kreisstraßen 50 mit Gehweg (`sidewalk`) oder Beleuchtung (`lit=yes`), sonst 100.
  Gleise: `rail` 100, mit `service` (Abstell-, Verbindungsgleis) 40, `light_rail` 80, `subway` 70, `tram` 50,
  `narrow_gauge` 50, `funicular` 20.
- Danach die Grenzen der Fahrzeuge: auf Straßen (nur Busse) höchstens 80, auf der Autobahn 100; auf
  Straßenbahngleisen höchstens 70. Über 255 km/h zählt als 255.

**Kurven.** In engen Kurven fährt ein Fahrzeug langsamer, als die Straße erlaubt: v = √(a_quer · r). Den Halbmesser r
liest der Dienst beim Legen aus dem vollen Verlauf von OpenStreetMap, nicht aus einer vereinfachten Stufe; so fährt ein
Fahrzeug in jeder Zoomstufe gleich. Er tastet den Verlauf alle 2 m ab und legt an jeder Stelle einen Kreis durch die
Punkte 20 m davor und danach, für kurze Bögen auch 10 m. Richtungswechsel unter 6° (auf 20 m) und 12° (auf 10 m)
zählen nicht, so machen unruhige Punkte keine Kurve; Bögen über rund 190 m sieht er nicht, dort gilt `maxspeed`.

| | a_quer | kleinster Halbmesser | Beispiele |
|---|---|---|---|
| Straßen (Busse) | 1,2 m/s² | 14 m | Abbiegen an einer Kreuzung 15 km/h, Kreisverkehr mit 15 bis 20 m 15 bis 18 km/h, Bogen mit 200 m 55 km/h |
| Gleise (Bahnen aller Art) | 0,8 m/s² | 18 m | Tramkurve mit 25 m 16 km/h, Weichenstraße mit 100 m 32 km/h |

Busse 1,2 statt 1,0 m/s²: Mit 1,0 biegen sie an Kreuzungen mit 13 km/h ab. Eine Datei dient Straßenbahnen (angenehm 0,8
bis 1,0) und Zügen (0,65 bis 0,85); 0,8 liegt in beiden Bereichen. Eine Ecke in OpenStreetMap ist ein einzelner Punkt;
der kleinste Halbmesser steht für den Bogen, den das Fahrzeug dort wirklich fährt. Jede Kurve geht mit ihrem
kleinsten Wert als eigener Lauf in `tempo` (der Teil, in dem die Grenze höchstens 30 % darüber liegt); Reste unter 6 m
zwischen zwei Läufen gehen im langsameren auf. Die Seite bremst davor und fährt danach wieder an.

**Richtungen.** Auf Straßen legt der Dienst jede Richtung eines Paars für sich, gefangen an den Bahnsteigen dieser
Richtung, und hält Einbahnstraßen ein: `oneway` (`yes`, `1`, `-1`), Kreisverkehre und Autobahnen; `oneway:bus=no` oder
`oneway:psv=no` erlauben Bussen beide Richtungen. So fährt ein Bus auf getrennten Fahrbahnen auf seiner eigenen. Findet
sich in Fahrtrichtung kein Weg (Fehler im Netz), legt er ihn ohne Richtung, statt das Paar auf die Luftlinie zu setzen
(Log `gegen_einbahn`). Den Rückweg speichert er nur, wenn er mehr als 3 m vom umgedrehten Hinweg abweicht
(`je_richtung`, sonst `rueckweg_gleich`); die Auskunft nimmt für eine Richtung zuerst ihren eigenen Verlauf, sonst den
der Gegenrichtung umgedreht. Gleise legen ein Paar wie bisher einmal. Deutschland, Fahrplan vom 15.12.: 827.297
Abschnitte statt 775.311, 14.354 Paare mit eigenem Rückweg, 35.202 Rückwege gleich, 647 gegen eine Einbahnstraße;
Straßendatei 75,8 statt 73,1 MB, Verläufe in der Auskunft 133 statt 127 MB.

Das gespeicherte Netz trägt eine Fassung (`gleise.NetzFassung`): Straßen 3 seit den Einbahnstraßen, Gleise 2 seit dem
Tempo der Kanten. Ein älteres Netz liest der Dienst nicht: Er holt die Auszüge neu und baut das Netz. Die
Streckendatei trägt `fassung` (`gleise.Fassung`, 4 seit den Richtungen); Strecken einer älteren Datei legt er neu statt
sie zu übernehmen.

**Abseits des Servers.** `gleise -fahrplan <Datei>.fsplan` nimmt die Abschnitte aus der Fahrplandatei der Auskunft
statt aus ClickHouse; die Linien ohne Gleis kommen dann aus der bisherigen Streckendatei am Ziel (die Fahrplandatei
führt sie schon mit neuem Typ). So rechnet ein anderer Rechner die Dateien, und Netz und Streckendatei gehen fertig auf
den Server. Gemessen am 18.12.2026 auf einem PC (16 Threads, `gleise.kerne` wie auf dem Server, `GOMEMLIMIT=9GiB`),
Fahrplan vom 15.12.:

| | Netz lesen | Strecken legen | Spitze | Datei |
|---|---|---|---|---|
| `strassen`, Deutschland (4,9 GB) | 114 s, 7,4 Mio. Knoten, 8,7 Mio. Kanten | 185 s, 781.257 von 827.297 Abschnitten | 9,2 GB | 76 MB (Fassung 3: 73 MB, 2: 45 MB, ohne Tempo 39 MB) |
| `gleise`, nur Deutschland | 98 s, 187.638 Kanten | 19 s, 27.126 von 32.059 Paaren | 2,2 GB | 3,9 MB (Fassung 2: 2,3 MB) |
| `strassen`, Hamburg (54 MB) | unter 1 s | 2 s, 7.280 Paare | 1,6 GB (davon der Fahrplan) | 0,3 MB |

Mit allen zehn Nachbarländern (19 GB) ist das Gleisnetz nicht gemessen; das Laden der Auszüge kommt dazu (Deutschland
202 s).
- **Ausland:** Seit 07.10.2026 mit den Auszügen von Österreich, Schweiz, Tschechien, Polen, Niederlande,
  Belgien, Luxemburg, Dänemark, Frankreich und Italien. Die Prüfung der Linien ohne Gleis zählt weiter nur
  Halte in Deutschland.

### Lizenz

- **OpenStreetMap:** Daten © OpenStreetMap-Mitwirkende, Open Database License 1.0 (ODbL).
- **Namensnennung:** Die Karte nennt in der Zuschreibung „Strecken: © OpenStreetMap-Mitwirkende“ mit
  Link auf https://www.openstreetmap.org/copyright und auf die Streckendatei; die Legende erklärt die
  Quelle. Das genügt für das Kartenbild (ein „Produced Work“ nach ODbL 4.3).
- **Share-Alike:** Die Streckendatei ist eine aus OSM abgeleitete Datenbank und wird öffentlich genutzt.
  Sie steht deshalb vollständig unter ODbL 1.0 zum Download unter `/karte/strecken-odbl.json.gz`
  (Felder `lizenz`, `quellen`, `osm_stand`, `hinweis` in der Datei) und ist reproduzierbar aus dem
  Quelltext (ODbL 4.6).
- **Trennung:** OSM-Daten fließen nicht in ClickHouse und nicht in andere Tabellen. Die übrigen Daten des
  Fahrtenschreibers bleiben damit außerhalb der ODbL.
- **DELFI:** Die Streckendatei enthält Haltestellen-Kennungen aus dem DELFI-Fahrplan (Creative Commons BY);
  die Datei nennt DELFI e.V. als Quelle.
- **Geofabrik:** Abruf mit eigenem User-Agent höchstens wöchentlich und bedingt (`If-Modified-Since`).
- **Bibliothek:** `github.com/paulmach/osm` (MIT).

## Erkunden

Die Schnittstellen unter `/erkunden/` liefern den gewählten Ausschnitt (Zeitraum, Filter als Chips)
mit Kacheln (Pünktlichkeit, Verspätung, Ausfälle, Halte, Echtzeitanteil), Verlauf je Tag oder Stunde und
Bestenlisten je Dimension (`editor.erkunden_dimensionen`). Klick auf einen Wert filtert, mit Umschalttaste
schließt er aus; der Zustand steht in der Adresse. Reiter „Karte“ (Bahnhöfe, Farbe nach Kennzahl) und
„Pivot“ (Perspective, `editor.perspective_url`). Entwurf: `docs/superpowers/specs/2026-10-07-erkunden-design.md`.

„Heute“ als die letzten 24 Stunden (seit Version 0.3.26): `POST /erkunden/pivot`, `/erkunden/orte` und
`/erkunden/abfrage` nehmen `stunden` (1 bis 48, `stunden_max` in `GET /erkunden/verzeichnis`). Dann gelten `von` und
`bis` nicht; gezählt wird jeder Halt, dessen Betriebstag und Stunde der Sollzeit (Ortszeit) ab dem Beginn der Stunde
`stunden - 1` Stunden vor der laufenden bis zur laufenden Stunde liegen, aus einer Tabelle mit der Spalte `stunde`
(`ankunft_linie`, sonst `ankunft`; `ankunft_bahnhof` hat keine Stunde). Der Verlauf kommt dann je Stunde
(`JJJJ-MM-TT HH`). Fahrten nach Mitternacht zählen mit dem Betriebstag des Vortags und ihrer Uhrzeit, wie überall in
den Fakten; im Fenster fehlen darum die Fahrten des Vortags zwischen 0 und 4 Uhr, die zum Betriebstag davor gehören.
Antworten mit `stunden` gelten eine Minute (`Cache-Control: public, max-age=60`).

Dasselbe Fenster nehmen `POST /muster/gleiswechsel`, `/muster/ursachen` und `/muster/entstehung` (`stunden` in der
Musterfrage, Issue #48), jeweils über die Zeitspalte ihrer Tabelle: Gleiswechsel nach der geplanten Zeit des Halts
(`iris_plan`), Ursachen nach der Zeit der Meldung (`iris_meldung.abgerufen`), Entstehung nach der geplanten Ankunft des
Abschnitts (`ankunft.soll_an`; der Halt davor darf vor dem Fenster liegen). Gleiswechsel nennt dann je Stunde auch
den Tag (`stunden[].tag`), in zeitlicher Folge. Die übrigen Muster lehnen `stunden` mit 400 ab.

| Teil | Wo |
|---|---|
| Schnittstelle | `GET /erkunden/verzeichnis`, `POST /erkunden/abfrage` (Kacheln, Verlauf, Listen), `POST /erkunden/karte`, `POST /erkunden/pivot` (CSV) |
| Verdichtung | `ankunft_linie` (je Tag, Stunde, Linie, Bundesland, Echtzeitquelle), `ankunft_bahnhof` (je Tag, Bahnhof, Linie) und `ankunft_tag` (eine Zeile je Tag mit den einzeln gezählten Fahrten); der Faktenschreiber rechnet nach jeder Runde nur deren neue Zeilen ein (`editor.verdichten`, Ablauf unter „Verdichtung je Runde“) |
| Tabellenwahl | je Teilabfrage die kleinste Tabelle mit allen Spalten (`spalten` je Dimension, `ausdruck_verdichtet` je Kennzahl im Verzeichnis), sonst `ankunft` |
| Grenzen | wie der Editor (Benutzer `editor`), dazu `editor.parallel_je_anfrage`, `editor.warten`, `editor.liste_max`, `editor.karte_max_bahnhoefe`, `editor.pivot_max_zeilen` |

- Messung 07.10.2026 (2 Tage, 16,7 Mio. Zeilen in `ankunft`, 0,36 Mio. in `ankunft_linie`, 0,93 Mio. in
  `ankunft_bahnhof`): volle Anfrage mit 9 Listen 0,3–0,4 s, Karte 0,08 s, Pivot 0,05 s.
- Die Verteilung `verteilung` zählt gefahrene Halte mit Echtzeit je angefangener Verspätungsminute (0 bis 60,
  61 = mehr): Pünktlichkeit für jede Toleranz bis 60 min exakt; der 90-%-Wert hat Minutengenauigkeit.
- Neu verdichten eines Tages: Zeilen des Tages in `ankunft_linie`, `ankunft_bahnhof` oder `ankunft_tag` löschen
  (`ALTER TABLE … DROP PARTITION 'JJJJ-MM-TT'`) und die Auskunft neu starten; der Abgleich beim Start baut ihn neu.

### Verdichtung je Runde

Der Faktenschreiber schreibt alle 5 Minuten (`editor.schreibtakt`) die Fahrten nach `ankunft`, die inzwischen vorbei
sind; jede Fahrt genau einmal, alle ihre Halte in einer Runde, alle Zeilen einer Runde mit demselben `geschrieben`.

- `ankunft_lauf.abgeschlossen` steht erst, wenn auch die verdichteten Tabellen des Tages stimmen; `zeilen` zählt alle seit
  dem Beginn des Tages. Bricht das Verdichten ab, holt die nächste Runde es nach.
- Hat der Fahrplan an einem Tag keine Fahrt, bleibt der Tag offen, und jede Runde meldet den Fehler; die anderen Tage
  entstehen trotzdem.
- Ein Fahrplan, der heute noch keine Fahrt hat, gilt erst ab seinem ersten Tag; bis dahin bleibt der bisherige. Nach
  einem Neustart lädt die Auskunft dafür die Version davor. Kennt der
  geltende einen offenen Tag nicht mehr, schließt ihn 72 Stunden nach seinem Beginn der Fahrplan, mit dem er begann. DELFI
  reicht 15 Tage zurück, dort kommt beides nicht vor.
- Kommt ein neuer Fahrplan (DELFI sonntags gegen 1:20 Uhr), entstehen die noch offenen Tage davor ganz neu, Log „Neuer
  Fahrplan: Der noch offene Tag wird ganz neu geschrieben“. Das dauert einige Minuten je Tag; so lange stehen die alten
  Zahlen. Bis Dezember 2026 bestand jeder Samstag aus zwei Fahrplänen, einzelne Fahrten standen doppelt (12.12.: 8, 19.12.:
  7) und andere fehlten.

- Nach jeder Runde mit neuen Zeilen rechnet er nur diese Zeilen in die drei verdichteten Tabellen ein: je Tabelle ein
  `INSERT … SELECT … FROM ankunft WHERE tag = … AND geschrieben = …` (Abfrage `verdichten_runde`). Ein offener Tag hat
  so je Schlüssel mehrere Zeilen mit Teilsummen; alle Leser summieren (`sum`, `sumForEach`), die Antworten sind
  dieselben wie mit einer Zeile je Schlüssel. Wer Zeilen zählt oder mittelt, gruppiert vorher nach den Schlüsseln
  (`datenbank.VerdichtungsGruppen`).
- Danach prüft er den Tag (`verdichtung_stand`): Die Summe von `halte` jeder verdichteten Tabelle muss gleich der Zahl
  der Zeilen in `ankunft` sein. Weicht sie ab (Runde zwischen `ankunft` und Verdichtung abgebrochen, Neustart, neue
  Tabelle), baut er die Tabelle für den Tag aus `ankunft FINAL` neu wie früher (Bautabelle, `REPLACE PARTITION`). Hat
  `ankunft` doppelte Zeilen (eine abgebrochene Runde schrieb Fahrten, die die nächste noch einmal schrieb), legt
  `OPTIMIZE TABLE ankunft PARTITION … FINAL` sie vorher zusammen (Log „doppelte Zeilen in ankunft zusammengelegt“).
- Zusammenfassen: Hat eine Tabelle für den Tag `editor.verdichten_zusammenfassen`-mal (Vorgabe 2) so viele Zeilen wie
  nach dem letzten Zusammenfassen, legt er sie zu einer Zeile je Schlüssel zusammen (aus der Tabelle selbst, nicht aus
  `ankunft`; Abfrage `verdichten_zusammenfassen`, Tausch der Partition). Ebenso, sobald der Tag abgeschlossen ist, und
  in der ersten Runde eines Tages nach dem Start. Ein abgeschlossener Tag hat damit genau die Zeilen des Neuaufbaus.
- Beim Start gleicht er einmal alle Tage ab (`verdichtung_abweichend`, eine Abfrage über alle Tage, rund 0,5 s bei
  73 Tagen) und baut nur abweichende neu. Das ist auch der Umzug einer bestehenden Datenbank: Tabellen und Spalten
  bleiben gleich, eine Datenbank mit vollständig gebauten Tagen passt schon. Bricht eine Runde ab, prüft die nächste
  den Tag zuerst.
- Entsteht ein Tag ganz neu (erste Runde, neuer Fahrplan, `fakten-neu`), schreibt die Runde alle seine endgültigen Zeilen in
  Bautabellen (`<tabelle>_fest_bau_JJJJMMTT`), verdichtet sie dort und tauscht dann die Partitionen.
- Messung mit den 269 Runden des 15.12.2026 (16,5 Mio. Zeilen in `ankunft`, Kopie vom Live-Stand, lokales
  ClickHouse 25.8 mit 4 Kernen): Neuaufbau je Runde 3.422 s ClickHouse-Zeit, 378 Mio. geschriebene Zeilen
  (64,8 GiB), je Runde im Median 12,8 s; je Runde einrechnen 153 s, 33,9 Mio. Zeilen (6,1 GiB), Median 0,22 s, dazu
  43 s Merges im Hintergrund. Die Tabellen des abgeschlossenen Tages gleichen dem Neuaufbau Zeile für Zeile.
- Erste Runde mit Zeilen nach einem Start oder Fehler: Sie prüft gegen `count() FINAL` (rund 0,5 s für einen Tag), denn
  eine abgebrochene Runde kann Fahrten geschrieben haben, die die nächste noch einmal schreibt.
- Die CSP der öffentlichen Seiten erlaubt `cdn.jsdelivr.net`, `blob:` und `'wasm-unsafe-eval'` für Perspective.

### Fahrten mit unmöglichen Sollzeiten

Fahrten, die laut Soll erst `auskunft.sollzeit_spaetester_beginn` (48 h) nach Beginn ihres Betriebstags abfahren, zählen
seit Version 0.14.27 nirgends. Im DELFI-Fahrplan steht eine Buslinie mit Zeiten von 90:09 bis 90:55 Uhr; an jedem ihrer
Tage blieb die Faktentabelle fast vier Tage offen. Log: „Fahrten mit unmöglichen Sollzeiten ausgelassen“.

### Gleichnamige Halte

Verbünde nennen Halte oft ohne die Stadt; am 15.12.2026 trugen 1.135 Namen Halte in mehreren Städten. Seit Version
0.14.20 schreibt der Faktenschreiber dort die Stadt in `station_name`: „Marienplatz (München)“.

- Ohne Zusatz bleibt ein Name, den nur eine Stadt hat, und in der Stadt, die er selbst nennt („Köln Hbf“). Stationen
  gleichen Namens bis 1 km auseinander sind derselbe Ort, auch über eine Gemeindegrenze.
- Tafel, Karte und Fahrten zeigen den Namen aus dem Fahrplan. `bahnhof` in `/karte/tafel`, `/karte/anschluesse`,
  `/muster/…` und Filter auf `bahnhof` nehmen beide Formen; ein Name ohne Stadt meint alle Städte.
- Nebenhalte großer Bahnhöfe zählen zum Bahnhof: Der Fahrplan führt die S-Bahnen in Frankfurt unter „Frankfurt (Main)
  Hauptbahnhof tief“ und die Stadtbahnen in Köln unter „Köln Dom/Hbf“. Ein Halt gehört zu einem Bahnhof mit Zügen, wenn er
  höchstens `auskunft.bahnhof_umkreis` (400 m) entfernt ist, weniger Züge hat, „Bahnhof“ oder „Hauptbahnhof“ im Namen trägt
  und sonst alle Wörter des Bahnhofs außer dem Ort. Am 15.12.2026 gilt das für 1.022 Bahnhöfe. In `station_name` steht der
  Name des Bahnhofs, in `halt` und `station` der Nebenhalt; `/karte/tafel` zeigt für den Bahnhof alle, für den Nebenhalt nur
  ihn. Die Zahlen eines Bahnhofs umfassen damit auch seine Stadtbahnen und Busse, wie bisher schon dort, wo sie im Fahrplan
  denselben Namen tragen.
- Namen anderer Quellen der Bahn („Mainz Hbf“ statt „Mainz, Hauptbahnhof“) finden den Bahnhof über ihre Wörter: ohne
  „Bahnhof“ und „S+U“, mit der Stadt, wenn der Name sie nicht nennt, und ohne Zusätze in Klammern, solange nur eine Stadt
  passt. Von 1.377 Bahnhöfen mit Aufzügen oder Rolltreppen finden so 86 % ihre Station (vorher 33 %); `netz` in
  `/muster/anlagen/uebersicht` nennt sie.
- Welche Namen mehrdeutig sind, hängt am geladenen Fahrplan (Log „Gleichnamige Halte verschiedener Städte
  unterschieden“) und braucht die Gemeindegrenzen (`editor.gemeinden_url`).
- Tage, die vorher geschrieben wurden, tragen den Namen ohne Stadt, bis sie neu geschrieben sind.

### Der laufende Tag

Eine Fahrt steht erst in `ankunft`, wenn ihr Ende plus `auskunft.verspaetung_puffer` (3 h) vorbei ist. Bis dahin hält der
Faktenschreiber sie seit Version 0.14.16 vorläufig bereit, damit „heute“ nur Minuten hinter der Tafel liegt:

- `ankunft_aktuell`, `ankunft_linie_aktuell`, `ankunft_bahnhof_aktuell`, `ankunft_drittel_aktuell` und `ankunft_tag_aktuell` halten
  je Tag den ganzen Stand: die endgültigen Fahrten und vorläufig alle, die begonnen haben, mit den Halten, deren Soll-Zeit
  erreicht ist. Ein verspäteter Halt zählt mit der gemeldeten Prognose. Auswertungen lesen diese Tabellen. Zug, Linie und
  Laufweg brauchen ganze Fahrten und lesen `ankunft`.
- Seit dem 25.12.2026 sind das echte Tabellen; vorher waren es Sichten auf `ankunft` und `ankunft_offen`. Jede Runde
  (`editor.schreibtakt`) baut den Tag daneben fertig: die vorläufigen Zeilen in `<tabelle>_offen_bau_JJJJMMTT`, den ganzen Tag in
  `<tabelle>_aktuell_bau_JJJJMMTT`, die Teile dort nur als Verweis auf dieselben Dateien. Dann tauscht sie die Partition. Leser
  sehen den Tag von vorher oder den neuen, nie einen halben und nie eine Fahrt doppelt, auch nicht nach einem Absturz.
- `<tabelle>_offen` mit den vorläufigen Zeilen allein bleibt gepflegt. Auswertungen lesen sie nicht; aus ihr und den
  endgültigen Zeilen setzt eine ältere Version den Tag zusammen, und die Umstellung baut daraus `<tabelle>_aktuell`.
- Welcher Fahrplan zählt und bis wohin die endgültigen Fahrten stehen, sagt `ankunft_lauf`. Reihenfolge einer Runde: endgültige
  Zeilen, verdichtete, Tausch für die Leser, zuletzt der Stand. Steht hinter dem Fahrplan „(neu)“, zählen die endgültigen
  Zeilen des Tages nicht, und die nächste Runde ersetzt ihn ganz: während er neu entsteht, nach einem Abbruch dabei und nach
  `fakten-neu`. `bis` auf null heißt, es gibt keine endgültige Zeile.
- Die Dateien abgeschlossener Tage sind in `ankunft` und `ankunft_aktuell` dieselben und liegen nur einmal auf der Platte.
  `system.parts` und `stand` von `neuaufbau.sh` zählen sie zweimal. Hat ClickHouse in `ankunft` Teile zusammengeführt, setzt die
  Auskunft den Tag spätestens zehn Minuten später neu ein (Abfrage `aktuelle_abgleichen`), auch beim Start. Fehlen in `ankunft`
  Halte, bleibt der Tag für die Leser stehen (Log „weniger endgültige Halte, als Leser sehen“); `fakten-neu` schreibt ihn neu.
- Die Umstellung läuft beim ersten Start der Auskunft, die Fakten schreibt, und kopiert nichts (80 Tage im Test: 1,2 s, kein
  Platz auf der Platte). Sie löscht auch nichts: Getauscht wird erst, wenn jeder Tag alle Zeilen hat.
- Zurück geht es ohne Handgriff. Version 0.18.18 legt die Sichten beim Start wieder an und sieht dieselben Zeilen. Einen Tag,
  der gerade neu entstand, sieht sie vielleicht bis zu ihrer nächsten Runde doppelt; dann ersetzt sie ihn. Kennt ihr
  Fahrplan einen Tag mit „(neu)“ nicht mehr, bleibt er so stehen, bis wieder eine neuere Version läuft. Wer mehrmals
  zwischen den Versionen wechselt und jedes Mal mitten im Ersetzen abbricht, sammelt vorläufige Zeilen an und sieht Fahrten
  mehrfach; die nächste Runde, die durchläuft, räumt sie weg.
- Beim Start vergleicht die Auskunft an offenen Tagen die verdichteten Tabellen mit `ankunft_aktuell`, auch welche Fahrten und
  Verspätungen darin stehen, und baut abweichende neu (Abfrage `aktuelle_abgleichen`). Ein Tag mit 16 Mio. Zeilen braucht mit zwei
  Kernen rund 5 s und höchstens 290 MiB.
- Nach jeder Runde verwirft die Auskunft gemerkte Antworten zu offenen Tagen.
- Kosten in der vollsten Stunde (Dienstag 15.12.2026, 17:30 Uhr, 3,5 Mio. vorläufige Zeilen, 44 MiB, lokales ClickHouse 25.8 mit
  4 Kernen): je Runde rund 16 s Rechenzeit in ClickHouse, höchstens 0,33 GiB je Abfrage, und rund 20 s in der Auskunft.
- Prüfen: `SELECT max(soll_an) FROM
  ankunft_aktuell WHERE tag = today()`; Log „Vorläufige Fakten geschrieben“.

### Fahrten ohne Sollzeiten

Der DELFI-Fahrplan (gtfs.de und DELFI-Original) enthält für rund 3 % der Fahrten an allen Halten dieselbe
Zeit, vor allem in Niedersachsen, Bremen und Schleswig-Holstein (üstra und GVH 99 %, BSAG 40–72 %,
Braunschweig, Göttingen, Kiel, Lübeck). Jede Ist-Zeit erschiene dort als Verspätung. Die Auskunft markiert
solche Fahrten beim Laden (`auskunft.sollzeiten_mindesthalte`, Log „Fahrten ohne verwertbare Sollzeiten“,
`/health` → `fahrten_ohne_sollzeiten`); die Faktentabelle schreibt sie mit Status `ohne_sollzeiten` und ohne
Echtzeit, Karte und Reiseauskunft lassen sie aus.

Vorher übernimmt die Auskunft die Zeiten aus den Quellen `auskunft.sollzeiten_ersatz` (Vorgabe `vbn_gtfs`,
Connect: Niedersachsen und Bremen, und `nahsh_gtfs`, NAH.SH: Schleswig-Holstein): gleiche Linie, erste Abfahrt höchstens
`auskunft.sollzeiten_toleranz` entfernt, gleicher erster Halt; mindestens `auskunft.sollzeiten_anteil` Prozent
der Halte müssen sich finden, Lücken werden aufgefüllt. Log „Sollzeiten übernommen“. Stand 07.10.2026:
44.646 von 50.195 Fahrten ersetzt (2 s); BSAG am 06.10. mit 120.192 Halten in der Wertung (86,8 % pünktlich),
Großraumverkehr Hannover 147.951 (87,4 %). Mit NAH.SH (seit 07.10.2026 10:48 UTC aufgezeichnet) 44.919
ersetzt; ohne Ersatz bleiben 5.276 Fahrten: Bürgerbusse und Anrufsammeltaxis (ohne feste Zeiten) sowie
einzelne Linien von BSAG, Region Braunschweig und Emden, deren Startzeit oder Linienname im VBN-Fahrplan
abweicht.

Fahrten mit gleichen Halten und Zeiten teilen im Speicher ihre Positionen, auch über Linien hinweg (DELFI: Linie
4 und N4 der VBN, 216 und 226 des VRB). Jede Fahrt sucht ihren Ersatz zu den unveränderten Zeiten; bekommen
Fahrten mit geteilten Positionen verschiedene Zeiten, erhält jede eigene Positionen, Fahrten ohne Ersatz behalten
die alten (Log „Sollzeiten übernommen“ → `mit_eigenen_positionen`). Bis 12.10.2026 schrieb jede Linie ihre Zeiten
in die geteilten Positionen, und die zufällige Reihenfolge entschied, welche blieb: Bei jedem Laden derselben
Version hatten so einzelne Fahrten andere Sollzeiten und verloren in den Tagesdateien ihre Echtzeit. Die Vorgabe
von `tag_dateien_stand` stieg dafür auf 3. Die kaputten Fahrten in Kiel und Lübeck betreffen das DELFI-Original; dort greift NAH.SH nach der
Umstellung (Plan 4, Phase 3).

## Abfrage-Editor

Die Schnittstellen unter `/editor/` beantworten Fragen zu Pünktlichkeit,
Verspätung und Ausfällen, aufgeteilt nach bis zu `editor.max_dimensionen` Dimensionen (Vorgabe 5): Tag, Monat,
Kalenderwoche, Stunde, Tageszeit, Wochentag, Werktag, Uhrzeit, Verkehrsmittel, Gattung, Fern- oder Nahverkehr,
Betreiber, Linie, Bahnhof, Richtung, Bundesland, Kreis, Gemeinde, Tagesart, Feiertag, Schulferien, Wetterwarnung, Wetterereignis, Lage im Laufweg, Status des Halts, Verspätungsklasse, Vorlauf der
Meldung, Echtzeit und Echtzeitquelle. Ab vier Dimensionen zeigt die Antwort eine Tabelle je Kombination.
„Im Pivot weiter“ öffnet `/erkunden` im Reiter Pivot mit Kennzahl, Zeitraum, Toleranz, Bedingungen und
Dimensionen der Frage; alle Dimensionen stehen dort als aufklappbare Ebenen. Design und Plan:
`docs/superpowers/specs/2026-10-07-abfrage-editor-design.md`.

| Teil | Wo |
|---|---|
| Faktentabelle | `ankunft` (je Betriebstag, Fahrt und Halt eine Zeile), Stand je Tag in `ankunft_lauf` |
| Faktenschreiber | im Dienst `auskunft`, Takt `editor.schreibtakt`; schreibt Fahrten, deren Ende plus `auskunft.verspaetung_puffer` vorbei ist, die übrigen vorläufig (siehe „Der laufende Tag“); holt Tage ab `editor.ab_tag` nach |
| Verzeichnis | `internal/abfrage/verzeichnis.toml` (Kennzahlen, Dimensionen, Vorlagen); eine neue Dimension ist ein neuer Eintrag |
| Schnittstelle | `GET /editor/verzeichnis`, `POST /editor/werte` (Dimension, Suche, Frage: Zeitraum und übrige Bedingungen schränken die Vorschläge ein), `POST /editor/abfrage` |
| Leser | ClickHouse-Benutzer `editor` (nur `SELECT` auf die Tabellen in `internal/datenbank/leser.go`), Profil `editor_profil` mit Zeit- und Speichergrenze; Kennwort `CLICKHOUSE_EDITOR_PASSWORT` in `.env`  |
| Bundesland | aus der Koordinate der Station und den Landesgrenzen des BKG (VG2500, `editor.grenzen_url`) |
| Kreis, Gemeinde | aus der Koordinate und den Gemeindegrenzen des BKG (VG250, `editor.gemeinden_url`, rund 40 MB), Kreisnamen aus VG1000 (`editor.kreise_url`); Spalten `landkreis`, `gemeinde`, `ags` (achtstelliger Gemeindeschlüssel). Abruf bei jedem Start der Auskunft im Hintergrund, bis zu `editor.grenzen_versuche` Mal; Log „Gemeinden geladen“ |
| Tagesart, Feiertag, Ferien | je Halt aus dem Land des Gemeindeschlüssels und der OpenHolidays API (`editor.feiertage_url`, `editor.ferien_url`, je Jahr ein Abruf, im Speicher der Auskunft); Stufen Werktag Schulzeit, Werktag Schulferien, Samstag, Sonntag, Feiertag, ohne Kalender (Ausland). Feiertage nur für Teile eines Landes (etwa Augsburger Friedensfest) zählen nicht. Fehlt der Kalender, bleibt die Spalte leer und der Log meldet „Feiertage und Ferien nicht geladen“ |
| Wetterwarnung | je Halt die ernsteste DWD-Warnung für die Gemeinde zur Soll-Zeit (Warnzelle „8“ + Gemeindeschlüssel) aus `dwd_warnung` (`editor.wetter_quellen`, `wetter_dringlichkeit`, `wetter_vorlauf`); Spalten `wetter` (CAP-Schwere Minor bis Extreme, „keine“, leer = nicht erfasst) und `wetter_ereignis`. Ein Update oder Cancel beendet die Warnung, auf die es sich bezieht. Bei gleicher Schwere gilt die Warnung, die früher begann, dann das Ereignis im Alphabet |

- Klassen: `editor.verspaetungsklassen` (Obergrenzen in Minuten, Vorgabe 2, 5, 10, 15, 30, 60) und
  `editor.vorlaufklassen` (Vorgabe 5, 15, 30, 60, 120). Die Obergrenze gehört zur Klasse, wie bei der Toleranz.
- Lage im Laufweg steht in der Spalte `lage` (start, unterwegs, ziel) und ist ab dem 08.10.2026 gefüllt;
  ältere Tage zeigen „nicht erfasst“, bis sie neu geschrieben sind.
- Zug- oder Fahrtnummer aus `trip_short_name` von DELFI-Original (seit 07.10.2026, siehe Auskunft).
- Eine Linie ist Linienname und Betreiber (etwa „RE4 · National Express“), weil gleiche Namen in vielen Regionen vorkommen. DELFI liefert kein Fahrtziel; als Richtung gilt der Endhalt.
- Grundmenge der Kennzahlen sind Halte mit Echtzeit; ausgefallene und ausgelassene
  zählen als unpünktlich. gtfs.de meldet Ausfälle als „alle Halte ausgelassen“; solche
  Fahrten stehen als `ausgefallen` in der Tabelle.
- Umfang: rund 16 Mio. Zeilen am Tag, nach dem Zusammenführen der Teile rund 120 MiB.
- Prüfen: `SELECT tag, count(), argMax(abgeschlossen, geschrieben) FROM ankunft_lauf …`
  bzw. `SELECT tag, count() FROM ankunft GROUP BY tag`; Log der Auskunft „Faktentabelle geschrieben“.
- Grenzen: Die Auskunft lädt sie bei jedem Start und legt sie gepackt in `auskunft.tag_dateien` ab
  (`grenzen-….json.gz`). Ist das BKG nicht erreichbar, gelten die abgelegten. Fehlen sie auch dort, entstehen keine
  Fakten, bis sie da sind (Log „Grenzen fehlen“, neuer Versuch nach zehnmal `editor.grenzen_pause`): Ein Tag, der ohne
  Orte abgeschlossen ist, bliebe so. Mit `editor.bis_tag` (Neuaufbau) endet der Dienst stattdessen mit einem Fehler. Wer
  ohne Orte auskommt, lässt die Adressen leer.
- Je Tag eine Partition (seit 08.10.2026; ältere Datenbanken stellt die Auskunft beim Start um,
  Log „Faktentabelle ankunft umgestellt“).
- Neu schreiben: `docker compose exec -T auskunft /fahrtenschreiber fakten-neu -konfig /konfig/fahrtenschreiber.toml -von 2026-10-06 -bis 2026-10-07`.
  Die Auskunft merkt die Tage vor; ihre nächste Runde setzt den Stand zurück, die folgenden Runden schreiben sie neu. Bis dahin
  bleiben die alten Zahlen stehen (je Runde höchstens
  `editor.nachholen_je_runde` nicht geladene Tage, je Auftrag höchstens `editor.neu_schreiben_max_tage` Tage).
  Zeilen bitte nie per `DELETE` entfernen: ClickHouse blendet sie nur aus und behält sie auf der Platte.
- Zwischenspeicher der Auswertungen: Antworten bleiben höchstens `editor.zwischenspeicher_max_mb` groß (als JSON gemessen, im
  Arbeitsspeicher 0,7- bis 1,6-mal so viel). Wie lange, sagt der Stand jedes einzelnen Tages im Zeitraum in `ankunft_lauf`:
  - Alle abgeschlossen: eine Stunde. Nur dann bekommen auch Browser und Proxy eine lange Lebensdauer und die API eine feste Antwort.
  - Alle abgeschlossen oder vom Faktenschreiber schon `editor.zwischenspeicher_nachlauf` (Vorgabe 6 h) über ihr Ende hinaus
    geschrieben, keiner mit Lücken: eine Stunde, auch über seine Runden hinweg. Danach kommen nur vereinzelte Nachzügler (am 09.10.2026 rund 100 Zeilen
    eines Tages mit 16 Mio.). Das braucht es für gestern: Der Tag schließt erst um Mitternacht, und ohne diese Stufe rechnete jede
    Frage nach ihm alle paar Minuten neu. Nach außen gelten diese Antworten kurz.
  - Sonst `editor.zwischenspeicher`, höchstens eine Stunde und höchstens bis zur nächsten Runde. Ein Tag ab `editor.ab_tag`, der in `ankunft_lauf` noch fehlt,
    zählt als offen.
  Es zählen alle gefragten Tage, auch wenn die Antwort erst mit dem ersten Tag mit Echtzeit beginnt. Schreibt der Faktenschreiber einen
  Tag für `fakten-neu` neu, verwirft die Auskunft sofort alles, auch die Vorschaubilder.
- Bis 0.18 blieben Antworten zu abgeschlossenen Tagen 24 Stunden (`editor.zwischenspeicher_fest`, entfallen: aus der Konfiguration
  entfernen, sonst startet der Dienst nicht). Seither rechnet dieselbe Frage nach vorgestern oder früher höchstens einmal je Stunde statt
  einmal am Tag. Für gestern und heute ändert sich nichts, sie blieben schon vorher höchstens eine Stunde. `/zug`, `/linie`,
  `/muster/zusammenhang` und die Vorschaubilder fängt außerdem der Proxy davor ab. Was eine Frage kostet, steht unten; die teuersten sind die
  Verbindungen eines großen Bahnhofs (1,4 bis 1,7 s), „Zahlen“ mit der Länge der Fahrten (1 bis 2 s) und die Suche über 30 Tage (0,4 bis 1,1 s).

### Geschwindigkeit der Abfragen (Stand 11.10.2026)

Gemessen auf dem Server ohne Zwischenspeicher; Ausgangslage aus `system.query_log` der letzten 24 Stunden.

| Abfrage | vorher | nachher | Wie |
|---|---|---|---|
| Suche beim Tippen, ein Tag | 0,24–0,66 s | 0,09–0,19 s | kleinste Tabelle mit allen Spalten (`ankunft_bahnhof`), Dimensionen mit `zusatz_spalten` |
| Suche beim Tippen, 30 Tage | 1,1–4,1 s | 0,36–1,08 s | ebenso |
| Seite eines Zugs, 28 Tage, je Abfrage (24.12.2026) | 5,5 s, 155 Mio. Zeilen | 0,3 s, 4 Mio. Zeilen | Bedingung auf Zug oder Linie nennt auch die Spalte `linie`, nach der `ankunft` sortiert ist (`linie_vor` in `verzeichnis.toml`) |
| Suche nach Zügen beim Tippen (24.12.2026) | 2–12 s | 0,5–1 s | ein Wort muss im Zug stehen (`suche_im_namen`), alles andere fällt vor dem Gruppieren weg |
| Linien eines Halts (`/erkunden/verbindungen` mit `nur_linien`, 24.12.2026) | 4–10 s | 0,1–0,3 s | ohne Laufwege und Fahrplan |
| Netz einer Linie oder eines Zugs | 3,0–3,6 s | 0,46–0,72 s | `planFahrten` mit Vorfilter auf `gtfs_fahrt`, Name je Linie per Fensterfunktion, Verläufe über die Obermenge |
| Verbindungen am Bahnhof Hamburg Hbf | 4,5–8,1 s | 1,4–1,7 s | ebenso; Gleis- und Straßendatei lädt die Auskunft beim Start |

Ein Bahnhof im Überblick stellt rund 15 Anfragen zugleich. Auf dem Server deshalb `[editor] gleichzeitig = 8`
(Vorgabe 4, ClickHouse hat 6 Kerne): Köln Hbf am 08.10., kalt nach einem Neustart, war mit 4 Plätzen nach 4,8 s
fertig, mit 8 nach 2,8 s.

Im Hintergrund: Beginn der Aufzeichnung einmal je Stunde (vorher je Minute 257 Mio. Zeilen), Wächter für stille
Quellen mit Grenze auf `start_datum` (190 → 55 Mio. Zeilen), Startzahlen der Tage vor gestern einmal je Stunde.
Vorschläge, Treffer-Halte, Richtungen und Verläufe sind bei Gleichstand fest gewählt: gleiche Frage, gleiche Antwort.

Offen: Die Zuordnung fremder Echtzeit schwankt zwischen zwei Ladevorgängen um einige Dutzend Fahrten
(VBB am 06.10.: 62.848 oder 62.852 von rund 63.000).

## Zweiter Stapel

Ein zweiter Stapel läuft auf derselben VM neben dem laufenden, mit eigenem Image, eigener ClickHouse, eigenen
Ordnern und eigenen Grenzen. Er dient dem Probebetrieb neuer Stände und dem Vergleich mit dem laufenden Stapel;
`next.oepnv.net` zeigt auf ihn. Er ändert nichts am laufenden Stapel und liest von ihm nur die aufgezeichneten
Rohdaten. Dateien: `deploy/zweit/`.

| Merkmal | Wert |
|---|---|
| Compose-Projekt | `oepnv-zweit`, Container `oepnv-zweit-<dienst>-1`, Netz `oepnv-zweit` |
| Code | `/opt/oepnv-zweit/repo` (Checkout, von `ausrollen.sh` auf den gewünschten Stand gebracht) |
| Zugangsdaten | `/opt/oepnv-zweit/.env` (Rechte 600): `CLICKHOUSE_PASSWORT`, `CLICKHOUSE_EDITOR_PASSWORT`; Vorlage `env.vorlage` |
| Daten | `/daten/oepnv/zweit/`: `clickhouse/`, `daten/` (Rohspeicher des eigenen Sammlers), `tage/`, `oberflaeche/`, `gleise/` (Streckendateien, siehe unten) |
| Gelesen, nur lesend | `/daten/fahrtenschreiber/daten/roh` und `woerterbuecher/` des laufenden Stapels |
| Image | `oepnv-zweit:<Commit>`, in Betrieb auch `oepnv-zweit:aktuell`, der Stand davor `oepnv-zweit:vorher`; die Dienste starten mit der ID aus `/opt/oepnv-zweit/abbild.env`; Sammler und Verarbeiter behalten ihr Image, solange sich an ihnen nichts ändert |
| ClickHouse | gleiche Hauptversion wie der laufende Stapel, über den Digest festgelegt; Prometheus-Endpunkt eingebaut |
| Meldungen | Dienst `waechter`, Angaben in `/opt/oepnv-zweit/melder.env` (Rechte 600); die übrigen Dienste verschicken nichts |

Ports, alle nur auf 127.0.0.1:

| Dienst | Port | Inhalt |
|---|---|---|
| sammler | 18190 | Statusseite, `/health`, `/metrics` |
| verarbeiter | 18191 | `/health`, `/metrics` |
| auskunft | 18192 | API, `/health`, `/metrics`, `/debug/pprof/` |
| auskunft öffentlich | 18193 | Oberfläche und ihre Schnittstellen; im Netz `oepnv-zweit` unter `auskunft:8083` |
| auskunft-b, auskunft-b öffentlich | 18194, 18195 | wie auskunft; nur während eines Ausrollens |
| clickhouse | 19100 | natives Protokoll |
| clickhouse | 19363 | `/metrics` (Prometheus) |

### Quellen: selbst abrufen oder aus der Aufzeichnung

Der Verarbeiter des zweiten Stapels liest den Rohspeicher des laufenden Stapels (Wiedergabe). Er verarbeitet jede
Quelle, deren Ordner dort liegt, ob sie in `deploy/zweit/fahrtenschreiber.toml` aktiv ist oder nicht; ein Anbieter
bekommt dadurch keinen einzigen Abruf mehr. `aktiv` gilt nur für den eigenen Sammler. Er ruft nur Quellen ab, deren
Anbieter einen zweiten Abrufer ausdrücklich zulassen (ohne Schlüssel, ohne genannte Grenze, große öffentliche Stelle,
klare Bedingungen): `callabike`, `callabike_stammdaten` (MobiData BW), `dwd_warnungen` (DWD), `openstation_netex`,
`openstation_siri` (DB InfraGO über die Mobilithek), dazu die Umweltdaten, die der laufende Stapel nicht kennt. Er schreibt
in einen eigenen Rohspeicher. Verarbeitet werden daraus nur die Umweltdaten; bei den übrigen zählt der Vergleich die
Antworten gegen die des laufenden Stapels. Er meldet sich als `oepnv.net-zweit/0.1`.

Alle anderen Quellen spielt der Stapel ab: Schlüssel und Kontingente (DB API Marketplace), Grenzen je Adresse
(VBB: 7 Abrufe je Minute), kleine oder private Anbieter (MOTIS-Spiegel, gtfs.de, Verbünde, connect-info.net),
inoffizielle Schnittstellen (IRIS) und Anbieter ohne Bedingungen (Autobahn, NINA, GBFS-Betreiber). Die Auskunft fragt
weder Photon noch NINA (beide Adressen zeigen auf eine tote Adresse im Container) und sperrt keine Länder (Listen von
ipdeny.com). `gleise` und `strassen` laufen nicht.

### Streckendateien

Die Auskunft des zweiten Stapels liest ihre Streckendateien aus `/daten/oepnv/zweit/gleise/` (im Container `/gleise`,
nur lesend): `strecken.json.gz` (Gleise) und `strassen/strassen.json.gz` (Straßen). Die des laufenden Stapels liest sie
nicht mehr: Dessen Dienste `gleise` und `strassen` schreiben ein älteres Format ohne Tempo und Richtungen, und der
laufende Stapel darf keine Dateien des neuen Formats bekommen. `ausrollen.sh` legt die Ordner mit Eigentümer 65532 an.

Die Dateien entstehen von Hand auf einem anderen Rechner (siehe „Abseits des Servers“ unter Gleise und Strecken) aus der
Fahrplandatei des zweiten Stapels (`/daten/oepnv/zweit/tage/fahrplan-delfi_original_gtfs.fsplan`) und den Linien ohne
Gleis aus der Streckendatei des laufenden Stapels, und werden hingelegt:

```sh
scp strecken.json.gz oepnv:/tmp/ && scp strassen.json.gz oepnv:/tmp/
ssh oepnv 'sudo install -m 644 -o 65532 -g 65532 /tmp/strecken.json.gz /daten/oepnv/zweit/gleise/ &&
  sudo install -m 644 -o 65532 -g 65532 /tmp/strassen.json.gz /daten/oepnv/zweit/gleise/strassen/'
```

Neue Dateien gelten ohne Neustart: Die Auskunft prüft alle `auskunft.karte_gleise_pruefen` (1 min), ob sich eine
geändert hat, und liest sie im Hintergrund; bis dahin gelten die bisherigen Verläufe weiter, auch wenn die neue Datei
nicht lesbar ist. Fehlen die Dateien oder sind sie aus einem älteren Format, läuft die
Karte weiter: ohne Datei auf Luftlinien, mit einer Datei ohne `tempo` mit gleichmäßiger Bewegung. Kommt ein neuer
Fahrplan, haben neue Paare von Halten keinen Verlauf, bis die Dateien neu gerechnet sind. Die Dienste `gleise` und
`strassen` stehen dafür in `compose.yml` bereit und laufen, sobald es `/opt/oepnv-zweit/strecken.an` gibt (siehe „Den
bisherigen Stapel ablösen“).

Ungetestet bleiben dadurch im neuen Sammler: IRIS-Planer, GBFS-Verzeichnis, GTFS-RT mit nächtlichem
Antwort-Abgleich, Zugänge mit Schlüssel, ZIP-Ablage (`inhalt-ablegen`), Kontingente und 429-Pausen.

### Grenzen

Bemessen nach dem freien Speicher der VM, nicht nach den Grenzen des laufenden Stapels, deren Summe schon über dem
Speicher der VM liegt. Seit dem Umschalten am 19.12.2026 ist dieser Stapel die öffentliche Seite: `auskunft` und
`clickhouse` haben `cpu_shares` 1024 wie der bisherige Stapel und `oom_score_adj` -300 (bei Speichermangel beendet der
Kernel sie zuletzt), `verarbeiter` und `sammler` `cpu_shares` 512. Alle Dienste laufen mit nur lesbarem Wurzeldateisystem, ohne Capabilities, mit
`no-new-privileges` und Log-Rotation (3 × 20 MB); ClickHouse läuft als Benutzer 101 ohne Startskript-Rechte.

| Dienst | CPU | Speicher | `GOMEMLIMIT` | Gemessen |
|---|---|---|---|---|
| clickhouse | 2 | 5 GiB (`max_server_memory_usage` 4 GiB, je Abfrage 1,5 GB, kleine Caches, 4 Hintergrundplätze) | | 0,5 bis 0,9 GiB; beim Aufholen bis 1,6 Kerne |
| sammler | 0,5 | 1,5 GiB | 1200 MiB | rund 20 MiB, beim täglichen Abruf der NeTEx-Datei kurz 0,4 GiB; der nächtliche Lauf bleibt darunter (bis 24.12.2026 1,1 GiB, #28) |
| verarbeiter | 2 | 4,5 GiB | 3500 MiB | lebend höchstens rund 3,1 GiB (GTFS-Fahrplan von DELFI neben der Erkennung aller Quellen), siehe unten; beim Neuaufbau `ZWEIT_VERARBEITER_CPUS=4` |
| auskunft | 2 | 5 GiB | 4000 MiB | lebend 2,2 GiB mit vier Tagen im Speicher, 3,2 GiB, solange eine Reise rechnet; Fahrplan in 30 s geladen |

**Größte Antwort je Quelle.** Der Sammler hält eine Antwort ganz im Speicher, der Verarbeiter beim Lesen auch. Darum hat jede
Quelle eine Grenze (`quellen.<name>.max_antwort_groesse`, sonst `abruf.max_antwort_groesse`):

| Quellen | Grenze | Größte Antwort |
|---|---|---|
| Fahrpläne `delfi_gtfs`, `delfi_original_gtfs`, `regional_gtfs`, `db_gtfs` | 1 GiB | 769 MB (bwgesamt), 668 MB (DELFI) |
| `openstation_netex`, `vbn_gtfs`, `nahsh_gtfs` | 512 MiB | 311, 95 und 35 MB |
| Echtzeit (`gtfs-rt`), `rki`, `rki_gisd` | 256 MiB | rund 54 MB, 60 MB und 33 MB |
| alle übrigen | 64 MiB | 8,9 MB (GBFS), 8,3 MB (StaDa), sonst unter 4 MB |

Eine größere Antwort ist ein Fehler nur dieser Quelle: Sie steht mit Grund im Rohspeicher und auf der Statusseite, zählt in
`fahrtenschreiber_abruf_ergebnisse_gesamt{ergebnis="zu_gross"}`, und nach `schutzschalter_nach` Takten pausiert die Quelle mit
einer Meldung. Nennt der Anbieter die Länge vorher, lädt der Sammler sie gar nicht. Die Fahrpläne haben wegen der 1,5 GiB des
Sammlers am wenigsten Luft: Wächst bwgesamt über 1 GiB, brauchen Grenze und `ZWEIT_SAMMLER_SPEICHER` mehr. Beim Entpacken
gelten eigene Grenzen (DWD je Station und WarnWetter 64 MiB, Gemeindeverzeichnis 128 MiB, Warnungen 32 MiB je Datei, RADOLAN
8 MiB), darüber geht die Antwort in die Quarantäne.

Die Werte stehen als Vorgaben in `compose.yml` und lassen sich in `/opt/oepnv-zweit/.env` ändern
(`ZWEIT_<DIENST>_CPUS`, `_SPEICHER`, `_GOMEMLIMIT`); `dc` in `lib.sh` (und damit `ausrollen.sh` und `zurueck.sh`) gibt
die Datei mit `--env-file` an compose. Bis 0.14.5 fehlte das, und jedes `dc up` erstellte Dienste mit den Vorgaben
aus `compose.yml` neu. Gebaut wird in einem eigenen BuildKit (`oepnv-zweit-bau`) mit 2 Kernen und 3 GiB, der nach dem
Bauen ruht.

**Speicher des Verarbeiters (19.12.2026).** Beim Neuaufbau ab dem 13.12. beendete der Kernel den Verarbeiter bei
3 GiB (anon-rss 3,1 GB); danach startete er 857-mal und starb jedes Mal rund 30 s nach dem Start beim Nachspielen,
4,5 Stunden lang, während `/health` gesund meldete. Ursachen: Die Erkennung aller Quellen belegte als Text rund
1,8 GiB, dazu kam der GTFS-Fahrplan von DELFI (2,2 GiB lebend, nacheinander mit anderen großen Datensätzen); und die
Sicherung wurde nur nach der Uhr fällig, beim Aufholen (eine Stunde Aufzeichnung je Minute) lag sie fast einen Tag
Daten hinter dem Stand. Gemessen auf dem Rechner mit zwei Tagen Aufzeichnung von `delfi_original_rt`, `iris`, `vbb_rt`
und `vbn_rt` (alle gleichzeitig, ohne `GOMEMLIMIT`), vorher → nachher:

| | Dauer | größter Heap | lebend danach |
|---|---|---|---|
| Neuaufbau 13. und 14.12. | 36 → 30 min | 3,4 → 1,4 GiB | 1,64 → 0,60 GiB |
| Neustart mit Sicherungen | 20 min → 80 s | 3,5 → 1,4 GiB | 1,67 → 0,60 GiB |
| GTFS-Fahrplan DELFI (13.12.), mit `GOMEMLIMIT` 1500 MiB | 2 min 44 s | 2,2 GiB | |
| NeTEx von OpenStation (19.12.) | 9 s | 1,3 GiB | |

Der Neustart schrieb in beiden Fassungen keine Zeile neu. Daraus die Grenzen: lebend höchstens rund 3,1 GiB,
`GOMEMLIMIT` 3500 MiB darüber, der Container mit 1 GiB für Stapel, Puffer und Spielraum bei 4,5 GiB; für Neuaufbau und
Betrieb dieselben, beim Neuaufbau nur mehr Kerne. Der laufende Stapel (0.3.3) hat dieselbe Erkennung als Text und
liegt bei 4,2 von 6 GiB.

**Speicher der Auskunft (24.12.2026).** Vom 19. bis zum 24.12.2026 startete die Auskunft 28-mal neu, immer durch den
Kernel beendet; jeder Neustart kostete die öffentliche Seite rund 20 Sekunden bis eine Minute. Zwei Ursachen:

- 6-mal an der eigenen Grenze von 4 GiB: fünfmal kurz nach 5 Uhr, wenn sie die gefragten Strecken um den Vortag
  ergänzt (`auskunft.reise_zeiten_nacht_stunde`), einmal beim Laden eines neuen Fahrplans neben dem alten. Der nächtliche
  Lauf wurde nie fertig. Je Tag, der zugleich rechnet, kommt rund 1 GiB dazu. Gemessen auf dem Rechner mit Lübeck Hbf →
  München Hbf, 5 bis 22 Uhr, `GOGC=10`: lebend 1,24 GiB vorher, 2,27 GiB mit einem Tag, 3,18 GiB mit zwei. Darum
  `reise_zeiten_gleichzeitig = 1` und 5 GiB (seit dem 29.12.2026 6 GiB, siehe „Fahrplanwechsel“).
- 22-mal, weil der VM der Speicher ausging: Der Dienst `strassen` des bisherigen Stapels lud alle sechs Stunden das ganze
  Straßennetz (5,7 bis 7,3 GiB), auch wenn es nichts zu tun gab, und `oom_score_adj` 500 machte die öffentliche Seite zum
  ersten Opfer. Der Verarbeiter wurde dabei 6-mal beendet.

Seit den festen Rechenplätzen, den wiederverwendeten Listen und den Tagen der Reihe nach (0.14.x, 24.12.2026), gemessen
mit den aufgezeichneten Tagen 9. bis 16.12.2026 im Container mit 5 GiB und 2 Kernen, `GOMEMLIMIT` 4000 MiB:

| | vorher | nachher |
|---|---|---|
| Köln Hbf → Bonn Hbf, 6 bis 9 Uhr, sieben Tage | 9,8 s | 1,5 s |
| danach Freiburg Hbf → Titisee | nach 26 s nicht fertig | 0,1 s |
| Tafel eines Bahnhofs währenddessen, längste | 42,7 s | 0,1 s |
| Köln → Bonn, nachdem drei Besucher lange Reisen verließen | nach 25 s nicht fertig | 8,2 s |
| Tafel währenddessen, längste | 74,7 s | 0,1 s |
| heute oder gestern neu aus ClickHouse geladen | 2-mal | nie |

Zehn Vergleichsreisen (kurz, lang, über Mitternacht, Wochenende) gaben Zeichen für Zeichen dieselbe Antwort. Der Heap darf
bis `GOMEMLIMIT` wachsen und tut es unter Last auch (Spitze 4,2 GiB); mit 3000 MiB rechnete derselbe Ablauf gleich schnell,
gebraucht wird also weniger als 3 GiB. Auf dem Server kommen die Zwischenspeicher der Karte und der Auswertungen dazu
(höchstens rund 0,8 GiB).

**Speicher von ClickHouse (#97).** `system.metric_log` hat je Kennzahl eine Spalte (1.435 in 25.8). Sobald ein
zusammengeführter Teil größer als `min_bytes_for_wide_part` (10 MiB) wird, schreibt ClickHouse ihn breit, mit einem
eigenen Schreibpuffer je Spalte und Teilstrom: rund 3,7 GiB, fast nie beschrieben, aber gezählt. Im zweiten Stapel war
das am 18.12.2026 um 09:16 UTC so weit (vorher brauchte ein solcher Merge rund 60 MiB). Der Merge scheiterte an jeder
Grenze darunter, begann sofort neu, und jeder Versuch nahm einem laufenden Einfügen den Speicher: erst über „current
RSS“ (jemallocs `stats.resident` zählt die unbeschriebenen Puffer mit; 449 Abweisungen am 18.12.), mit 4 GiB Grenze und
Messung über die cgroup über die gezählte Summe („would use 4,00 GiB … OvercommitTracker decision: Query was selected
to stop“, 19.12.). Der Prozess belegte dabei 1 bis 1,6 GiB. Der laufende Stapel hat dieselben Merges (gezählt bis
6,5 GiB in einem Container von 3 GiB), aber keine wirksame Grenze: `max_server_memory_usage_to_ram_ratio` 2 in
`deploy/clickhouse/speicher.xml`.

`deploy/zweit/clickhouse/systemprotokolle.xml` hält `metric_log` darum immer in kompakten Teilen
(`min_bytes_for_wide_part` 1 GiB; eine Woche sind rund 25 MB): Sie schreiben alle Spalten mit gleichem Codec durch einen
Puffer. Die Datei gilt nach einem Neustart; ohne Neustart wirkt dasselbe sofort mit
`ALTER TABLE system.metric_log MODIFY SETTING min_bytes_for_wide_part = 1073741824`. `system.query_metric_log` (1.021
Spalten, eine je Ereignis) hat denselben Fehler und seit dem 24.12.2026 dieselbe Einstellung; bis dahin scheiterten dort
seit dem 19.12. 26.047 Merges mit bis zu 3,4 GiB gezähltem Speicher, und mit ihnen rund 80 Abfragen, auch der öffentlichen
Seite. Daneben misst `server.xml` den
Speicher über die cgroup (25.8 liest anon, sock und Kernel aus `memory.stat`, ohne Dateicache) und gibt freie Seiten ab
5 % der Grenze zurück; `abfragen.xml` begrenzt jede Abfrage auf 1,5 GB und lässt Gruppieren und Sortieren ab 1 GB auf
die Platte ausweichen.

Probe in einer Sandbox (ClickHouse 25.8.33 mit diesen Dateien, Container 5 GiB, 2 Kerne, je 30 Minuten wie beim
Neuaufbau: acht Schreiber mit 1.000 bis 21.000 Zeilen je Einfügen in zwölf Tabellen, Merges einer Tabelle mit 8 Mio.
Zeilen). Damit `metric_log` schon nach Minuten breit zusammenführt, lag die Schwelle in der ersten Zeile bei 256 KiB:

| metric_log | abgewiesene Einfügen | Speicherfehler gesamt | gezählt höchstens | Merges höchstens |
|---|---|---|---|---|
| breit (wie im zweiten Stapel) | 4 | 179 | 3,4 GiB | 3,0 GiB |
| kompakt (systemprotokolle.xml) | 0 | 0 | 0,7 GiB | 0,2 GiB |

Mit breitem `metric_log` gelang dessen Merge nie (am Ende 34 Teile), jemallocs `stats.resident` stieg auf 4,7 GiB bei 0,9 GiB
im Prozess, wie im zweiten Stapel. Die Sandbox hat 3,9 GB Speicher; ClickHouse nahm deshalb 3,4 statt 4 GiB als Grenze.
### Einrichten, ausrollen, zurück

Einmal einrichten:

```bash
# vom Rechner des Betreibers: Zugangsdaten aus dem Passwortmanager auf die VM
vw exec --stdin-file deploy/zweit/env.vorlage -- ssh oepnv "sudo install -d -m 755 /opt/oepnv-zweit && sudo install -m 600 /dev/stdin /opt/oepnv-zweit/.env"
# auf der VM
sudo git clone https://github.com/oepnvnet/server.git /opt/oepnv-zweit/repo
cd /opt/oepnv-zweit && sudo ZWEIT_START=clickhouse bash repo/deploy/zweit/ausrollen.sh main
# Beginn der Verarbeitung je Quelle festlegen (siehe „Geschichte“), dann alles starten
cd repo/deploy/zweit && sudo bash -c '. ./lib.sh; for q in $(ls /daten/fahrtenschreiber/daten/roh); do
  dc run --rm --no-deps -T verarbeiter neuaufbau -konfig /konfig/fahrtenschreiber.toml -quelle $q -von 2026-12-13; done'
sudo ZWEIT_START="clickhouse sammler verarbeiter" bash ausrollen.sh main   # die Auskunft erst, wenn er aufgeholt hat
sudo bash ausrollen.sh main
```

| Zweck | Befehl (auf der VM) |
|---|---|
| Stand ausrollen | `sudo bash /opt/oepnv-zweit/repo/deploy/zweit/ausrollen.sh [main\|v0.3.8\|<Commit>]` |
| Zurück zum vorigen Stand | `sudo bash /opt/oepnv-zweit/repo/deploy/zweit/zurueck.sh` |
| Verlauf der Stände | `cat /opt/oepnv-zweit/ausrollen.log` |
| Vergleich eines Tages | `sudo bash /opt/oepnv-zweit/repo/deploy/zweit/vergleich.sh 2026-12-18` |
| Kosten für den laufenden Stapel | `bash deploy/zweit/messen.sh aufzeichnen <Datei>`, danach `… auswerten <Datei> <von> <bis>` |
| Logs | `sudo docker logs --tail 50 oepnv-zweit-<dienst>-1` |
| Störungen, Testmail, Wartung | `sudo bash /opt/oepnv-zweit/repo/deploy/zweit/meldungen.sh stand`, `test`, `pause 1h` |

`ausrollen.sh` holt den Stand, baut das Image und stellt dann um:

1. Es sagt je Dienst, ob er neu entsteht und warum. Sammler und Verarbeiter laufen weiter, wenn sich weder ihre Pakete
   (`dienste.txt`) noch ihre Einstellungen noch ihr Teil von `compose.yml` und `.env` geändert haben. ClickHouse entsteht nur neu,
   wenn sich ihr Abbild, ihre Grenzen oder ihre Dateien ändern; das unterbricht die Auswertungen, das Skript sagt es vorher.
2. Neben der laufenden Auskunft startet `auskunft-b` mit dem neuen Stand. Bis sie alle Tage geladen hat und der Eingang sie
   erreicht, nimmt sie keine Verbindung an, und die bisherige dient weiter. Im Netz `oepnv-zweit` hören beide auf
   `oepnv-zweit-auskunft-1`; Caddy bekommt beide Adressen und nimmt die, die eine Verbindung annimmt.
3. Dann entsteht `auskunft` neu. Die alte nimmt keine Verbindungen mehr an und beendet ihre laufenden Anfragen (höchstens
   60 s), `auskunft-b` dient. Ist die neue `auskunft` bereit, beendet sich `auskunft-b` genauso.
4. Oberfläche holen, die übrigen betroffenen Dienste neu starten, alles prüfen.

Wird `auskunft-b` nicht bereit (Absturz, 10 Minuten vorbei, Speicher der VM unter 768 MB), entfernt das Skript sie, nimmt
Checkout und `abbild.env` zurück und endet mit Fehler; nichts anderes lief je mit dem neuen Stand. Scheitert erst Schritt 3, dient
`auskunft-b` mit demselben Stand weiter, bis ein weiteres Ausrollen oder `zurueck.sh` gelingt. Scheitert Schritt 4, nennt das
Skript `zurueck.sh`. Bricht jemand das Skript ab, genügt es, es noch einmal aufzurufen.

Mit Unterbrechung (rund eine Minute) und einer Zeile, warum, wechselt es nur, wenn

- der Speicher nicht reicht: verfügbar sein müssen der Verbrauch der laufenden Auskunft plus 15 % und 1,5 GB, also rund 6 GB,
- der Stand `auskunft-b` nicht hat (vor dem 24.12.2026),
- die laufende Auskunft nicht bereit ist oder `ZWEIT_NACHEINANDER=1` gesetzt ist.

Laufende Anfragen haben dann nur 15 s zum Beenden. Neue hält der Eingang bis zu 20 s fest, bevor er einen Fehler meldet;
`POST` scheitert sofort, weil Caddy 2.10 den Inhalt nicht ein zweites Mal senden kann.

Nach `zurueck.sh` auf einen Stand vor dem 24.12.2026 liegt im Checkout wieder das alte `ausrollen.sh`. Damit das nächste Ausrollen
schon das neue nimmt, vorher in `/opt/oepnv-zweit/repo` `sudo git fetch` und `sudo git checkout --detach origin/main`.

`zurueck.sh` wechselt genauso auf das vorige Image (`oepnv-zweit:vorher`) und dessen Dateien. Ein Stand, der beim Start das Schema
umbaut, braucht für den Rückweg zusätzlich die Daten von vorher.

Nach dem Weg zurück auf 0.15.1 und einem zweiten Ausrollen bleiben zwei Fehler an den Tagen, die 0.15.1 verarbeitet hat:

- Fuhr eine ausgefallene Fahrt unter 0.15.1 wieder, gilt sie weiter als ausgefallen, weil 0.15.1 das nicht in
  `echtzeit_fahrt_aenderung` schreibt. Das behebt erst ein Neuaufbau aus dem Rohspeicher.
- Schrieb 0.15.1 einen Tag neu und blieb dabei seine Summe gleich, stimmen die Drittel der Strecken nicht. `fakten-neu` für den
  Tag behebt es.

### Meldungen per Mail

Der Dienst `waechter` meldet Störungen des zweiten Stapels: eine Mail, wenn etwas beginnt, eine, wenn es vorbei ist, dazwischen
keine. Beginnt mehreres zugleich, steht es in einer Mail. Jede sagt, was los ist und was zu tun ist.

Fällt die ganze VM aus, fällt auch der Dienst `waechter` aus. Dafür fragt GitHub von außen
(`.github/workflows/erreichbar.yml`). Bestellt ist ein Lauf alle zehn Minuten, GitHub startete am 27.12.2026 aber nur vier in 23 Stunden,
mit bis zu sieben Stunden Abstand. So lange kann ein Ausfall unbemerkt bleiben. Antwortet oepnv.net drei Minuten lang nicht, schlägt der Lauf fehl, und GitHub schickt eine Mail
an den, der die Datei zuletzt geändert hat, bei einem langen Ausfall höchstens alle drei Stunden.

Was eine Störung ist, entscheidet Prometheus nach `deploy/monitoring/prometheus/regeln.yml`; der Dienst fragt alle 30 Sekunden
nach den Regeln mit dem Label `mail: "ja"` und führt Buch in `/daten/oepnv/zweit/waechter/stand.json`. Eine neue Störung ist also
eine neue Regel mit `betreff`, `was` und `tun`, dazu ein Fall in `internal/waechter/testdata/regeln_test.yml`.

| Störung | Ab wann |
|---|---|
| Quelle liefert nichts | kein Abruf seit dem Anderthalbfachen ihres Abstands und zehn Minuten; bei Quellen mit Uhrzeit sechs Stunden nach einem verpassten Termin (`planer.ErwartetAb`) |
| Quelle bringt nichts Neues | Antworten kommen, der Inhalt steht still: 30 Minuten, `vbb_rt` 90, `openstation_siri` 3 Stunden (`benachrichtigung.stillstand_*`) |
| Echtzeit steht still | die Auskunft lädt zehn Minuten nichts nach |
| Verarbeitung kommt nicht nach | 20 Minuten hinter der Aufzeichnung, oder `/health` meldet 15 Minuten ein Problem |
| Dienst antwortet nicht, Auskunft lädt ewig | 5 und 15 Minuten |
| Dienst neu gestartet, wegen Speichermangels beendet, VM neu gestartet | sofort, wenn es niemand angekündigt hat |
| ClickHouse nimmt keine Daten an | zehn Minuten lang immer wieder |
| Platte voll | `/` oder `/daten` über 80 % |
| oepnv.net antwortet nicht | die Hälfte der Abrufe von fünf Minuten misslingt, das sind rund vier Minuten Ausfall |
| Nächtlicher Lauf nicht fertig | Sammler: kein Ende seit 27 Stunden oder an der Zeitgrenze abgebrochen; Reisezeiten: vier Stunden nach Beginn nicht fertig |
| Überwachung blind | Prometheus antwortet zehn Minuten nicht, wertet eine Regel nicht aus, oder Messwerte fehlen |

Keine Meldungen gibt es, solange `ausrollen.sh`, `zurueck.sh`, `sammler-uebernehmen.sh` oder der Tausch von `neuaufbau.sh` läuft
(Sperre `/run/lock/oepnv-zweit-umbau.lock`), in einer angekündigten Wartung und jeweils zehn Minuten danach. Was dann noch
gestört ist, meldet er; Neustarts aus dieser Zeit nur, wenn ein Dienst nicht zur Ruhe kommt. Ein Ausrollen, das nach zwei Stunden
nicht fertig ist, ist selbst eine Störung. Vorbei gilt etwas erst nach 15 Minuten ohne die Störung.

```sh
cd /opt/oepnv-zweit/repo/deploy/zweit
sudo bash meldungen.sh einrichten     # einmal: Empfänger, Mailserver und Zugang vom bisherigen Stapel übernehmen, starten
sudo bash meldungen.sh test           # eine Testmail
sudo bash meldungen.sh stand          # was gestört ist und wann er zuletzt nachsah
sudo bash meldungen.sh pause 1h       # vor einem Neustart der VM oder Arbeiten von Hand; läuft von selbst ab
sudo bash meldungen.sh weiter         # Wartung vorzeitig beenden
```

- Der Zugang steht nur in `/opt/oepnv-zweit/melder.env`: `SMTP_BENUTZER`, `SMTP_PASSWORT`, `FS__BENACHRICHTIGUNG__ZIELE`
  (`mail:<Adresse>`), `FS__BENACHRICHTIGUNG__SMTP_SERVER`, `FS__BENACHRICHTIGUNG__SMTP_ABSENDER`. Nicht in `.env`: Die lesen alle
  Dienste, und jede Änderung daran erstellte auch ClickHouse neu. Mit der Datei gehört `waechter` zu jedem Ausrollen.
- Endet eine Quelle für immer oder soll sie nicht gemeldet werden: `quellen.<name>.stille_melden = false`.
- Nicht gemeldet wird, wenn die ganze VM, ihr Netz oder Docker ausfällt: Der Wächter läuft auf derselben VM. Dafür bräuchte es
  eine Prüfung von außerhalb. Kommt die VM wieder, meldet er den Neustart.

### Geschichte

Seit Version 0.14.27 hängt die Version eines Fahrplans (`gtfs_version.version`, `ankunft.fahrplan`) an Name, Prüfsumme und Länge
der Dateien im ZIP, nicht mehr an den gepackten Bytes, und `groesse` ist die ungepackte Größe. Ein Neuaufbau aus dem
Rohspeicher vergibt damit dieselben Versionen. Eine Datenbank von vorher liest jeden Fahrplan beim nächsten Abruf einmal
unter seiner neuen Version ein.

Die ClickHouse des zweiten Stapels beginnt leer. Die Geschichte kommt aus den Rohdaten, nicht aus der laufenden
ClickHouse: Der Rohspeicher ist die Quelle der Wahrheit, und der Neuaufbau prüft dabei die Verarbeitung des neuen
Stands. `neuaufbau -quelle <q> -von <Tag>` setzt auf einer leeren Datenbank nur den Stand der Quelle; der Verarbeiter
beginnt dort. GTFS-Quellen müssen an dem Tag beginnen, an dem ihr Fahrplan zuletzt neu kam (ein unveränderter Abruf
legt nur einen Verweis ab):
`SELECT quelle, strom, max(abgerufen) FROM gtfs_version FINAL GROUP BY quelle, strom` auf der laufenden ClickHouse.

Gemessen am 17.12.2026: 4,3 Tage Aufzeichnung (13.12. 00:00 bis 17.12. 06:42 UTC) in 1 h 40 min mit 3 bis 4 Kernen
für den Verarbeiter, also rund 23 Minuten je Tag. Den Takt gibt `delfi_original_rt` vor: ein Strom, tagsüber rund eine
Stunde Aufzeichnung je Minute; mehr Kerne helfen darüber hinaus kaum. Danach schreibt die Auskunft die Fakten, einen Tag
je Runde in rund 3 Minuten. Die ganze Geschichte seit dem 06.10.2026 (rund 72 Tage, `regional_gtfs` muss dort beginnen,
weil der Fahrplan der MVG seitdem unverändert ist) braucht damit rund 28 Stunden Verarbeitung und rund 4 Stunden Fakten.
Für den Probebetrieb begann jede Quelle am 13.12.2026: dem Fahrplanwechsel und dem Tag des aktuellen DELFI-Fahrplans.

Während des Aufholens stieg die Antwortzeit von `/health` der laufenden Auskunft im Median von 97 auf 100 bis 103 ms,
im 95. Perzentil von 106 auf 104 bis 115 ms; `/start/zahlen` blieb bei 1 bis 2 ms, die Datenplatte war zu 1 bis 17 %
beschäftigt, frei blieben mindestens 8,6 GiB. Mit 4 Kernen für den Verarbeiter stieg das 95. Perzentil auf 110 ms; der
Neuaufbau läuft deshalb mit höchstens 3 Kernen.

Was nur in der laufenden ClickHouse steht (Besucherzahlen `nutzung`, `reise_anfrage`, `reise_zeiten`), kommt beim
Umschalten Tabelle für Tabelle mit `INSERT INTO … SELECT * FROM remote('clickhouse:9000', fahrtenschreiber.<tabelle>,
'fahrtenschreiber', '<Kennwort>') SETTINGS max_threads = 2, max_memory_usage = 2000000000` herüber (die ClickHouse des
zweiten Stapels muss dafür im Netz des laufenden Stapels erreichbar sein).

Seit dem 19.12.2026 (Beginn 20:02 UTC) baut der zweite Stapel die ganze Geschichte ab dem 06.10.2026 auf, mit 3 Kernen
für den Verarbeiter (`ZWEIT_VERARBEITER_CPUS=3` in `.env`, danach wieder entfernen). `editor.ab_tag` steht seitdem
nicht mehr in `deploy/zweit/fahrtenschreiber.toml`; es gilt die Vorgabe 06.10.2026. Ablauf eines Neuaufbaus:

```bash
cd /opt/oepnv-zweit/repo/deploy/zweit
sudo bash -c '. ./lib.sh; dc stop verarbeiter auskunft sammler'
sudo docker exec oepnv-zweit-clickhouse-1 sh -c 'clickhouse-client --user fahrtenschreiber --password "$CLICKHOUSE_PASSWORT" -q "DROP DATABASE fahrtenschreiber SYNC"'
sudo rm -f /daten/oepnv/zweit/verarbeiter/*.gedaechtnis
sudo ZWEIT_START=clickhouse bash ausrollen.sh main
sudo bash -c '. ./lib.sh; for q in $(ls /daten/fahrtenschreiber/daten/roh); do
  dc run --rm --no-deps -T verarbeiter neuaufbau -konfig /konfig/fahrtenschreiber.toml -quelle $q -von 2026-10-06; done'
sudo ZWEIT_START="clickhouse sammler verarbeiter" bash ausrollen.sh main   # die Auskunft erst, wenn er aufgeholt hat
```

### Neuaufbau neben dem Betrieb

`deploy/zweit/neuaufbau.sh` baut die ganze Geschichte in der Datenbank `fahrtenschreiber_neu` derselben ClickHouse auf,
während die öffentliche Seite mit `fahrtenschreiber` weiterläuft, und benennt am Ende beide um. Eigenes Compose-Projekt
`oepnv-zweit-neu` (`neuaufbau.yml`), Ordner `/daten/oepnv/zweit/neuaufbau`.

| Befehl | Was |
|---|---|
| `neuaufbau.sh beginnen` | Verarbeiter für die neue Datenbank starten; eine leere Datenbank beginnt je Quelle am ersten aufgezeichneten Tag |
| `neuaufbau.sh stand` | Rückstand je Quelle, fertige Tage, abgewiesene Abfragen, Platte, Speicher |
| `neuaufbau.sh plan` | welcher Fahrplan welchen Tag rechnet |
| `neuaufbau.sh fakten` | Fakten aller abgeschlossenen Tage, je Fahrplan ein Lauf, danach geprüft; schlechte Tage entstehen neu. Nach einem Abbruch einfach erneut |
| `neuaufbau.sh pruefen` | jeden geschriebenen Tag prüfen (rund eine Minute) |
| `neuaufbau.sh vergleich` | Zeilen und Anteil mit Echtzeit je Tag in beiden Datenbanken |
| `neuaufbau.sh tauschen` | Quellen aufholen, letzte Tage schreiben, prüfen, umbenennen; wird die Seite nicht bereit, gilt von selbst wieder der Stand davor |
| `neuaufbau.sh zurueck` | wieder die alte Datenbank (`fahrtenschreiber_alt`) |
| `neuaufbau.sh reparieren` | nach einem hart abgebrochenen Tausch (Neustart der VM) den Stand davor herstellen |
| `neuaufbau.sh abbrechen --ja` | Neuaufbau verwerfen |

**Fakten mit dem Fahrplan von damals.** Die Auskunft rechnet alle Tage mit dem neuesten Fahrplan. Für die Fakten alter Tage
geht das nicht: Eine Fassung von DELFI reicht rund zwei Wochen zurück, die vom 20.12.2026 beginnt am 05.12. `fakten` startet
die Auskunft deshalb je Fassung einmal mit `auskunft.fahrplan_stand`, `editor.ab_tag` und `editor.bis_tag`. Jeden Tag rechnet
die jüngste Fassung, die an ihm schon abgerufen war und ihn laut Kalender abdeckt; deckt keine ihn ab, bricht das Skript ab
und nennt ihn. An dem Tag, an dem eine neue Fassung erscheint, meldet DELFI die Echtzeit teils noch unter den alten
Kennungen (am 09.11. und 16.11.2026 für rund 90 % der Fahrten); dort hilft die Zuordnung über den Inhalt („Echtzeit
älterer Tage“).

**Prüfung.** Ein Tag gilt nur, wenn er abgeschlossen ist, mit seinem Fahrplan gerechnet wurde, Zeilen hat (mindestens ein
Viertel des mittleren Tages, `NEU_MINDESTENS_PROZENT`), keine doppelten (`ankunft FINAL`), wenn jede verdichtete
Tabelle dieselbe Zahl Halte nennt, die Gemeinden geladen waren und `gleis_tag` dieselben Gleiswechsel zählt wie die Zeilen von IRIS (nachgerechnet, rund zwei Sekunden je Tag). Welche Tabellen es
gibt, hält `TestNeuaufbauPrueftJedeTabelle` vollständig: Eine neue Tabelle mit Zeilen je Tag muss geprüft oder dort begründet ausgenommen sein. `fakten` löscht andere Tage und schreibt sie neu,
`tauschen` verweigert den Tausch.

**Aufgeholt** heißt: Der Verarbeiter antwortet unter `/health` mit 200, für jede Quelle aus `NEU_FRISCH` steht in
`verarbeitung_stand` eine Zeit nach dem Ziel, und jede andere Quelle mit Rohdaten hat er nach dem Ziel ohne Fehler bis ans Ende
gelesen (`geprueft` in `/health`). Ziel ist bei `tauschen` der Augenblick des Aufrufs, bei `fakten` das Ende der längsten Fahrt, die
irgendein Fahrplan am letzten Tag kennt (Fernbusse von DELFI: 68:55 Stunden), und sechs Stunden (`NEU_PUFFER`). Antwortet der
Verarbeiter nicht, mit 503 oder unverständlich, gilt nichts als aufgeholt.

**Letzte Tage.** `tauschen` wartet, bis der Verarbeiter jede Quelle bis dahin gelesen hat, verwirft dann,
was ein früherer Versuch für die letzten vier Tage schrieb (samt Tagesdateien), und schreibt sie erst danach. Eine Fahrt wird
endgültig, sobald sie vorbei ist; ein Ausfall, der erst später gelesen wird, änderte sie nicht mehr. Ein offener Tag
bekommt die ersten endgültigen Zeilen erst in der zweiten Runde des Faktenschreibers, fünf Minuten nach der ersten
(`NEU_TAKT_ENDE`). Das Skript wartet, bis jeder der letzten Tage welche hat, höchstens zwei Stunden (`NEU_SCHREIBEN`), hält den
Schreiber dann zwischen zwei Runden an und prüft auch diese Tage.

**Rückweg.** Solange der Tausch läuft, steht `neuaufbau/tausch.offen` da. Scheitert ein Schritt, bis die öffentliche Seite
bereit ist, stellt das Skript Datenbanken und Ordner zurück und startet die Dienste wieder. Bricht es hart ab, bleibt die
Datei liegen; `reparieren` macht von jedem Zwischenstand aus dasselbe. Die Datei nennt UUID der Datenbanken und Inode der
Ordner von vorher. Erst wenn beide wieder an ihrem Platz sind und die Dienste damit laufen, meldet das Skript Erfolg und löscht
sie. Nach dem Tausch muss auch der
Verarbeiter gesund sein und jede Quelle einmal zu Ende gelesen haben (`NEU_WARTEN_QUELLEN`, die Seite läuft da schon wieder), sonst
geht es zurück. Gelingt der Rückweg nicht, startet es keinen Dienst mit der falschen Datenbank und nennt die nächsten Schritte; `reparieren` darf
beliebig oft laufen.

Verarbeiter und Auskunft des Neuaufbaus haben `cpu_shares` 64 und `oom_score_adj` 800: Fehlt Speicher, trifft es sie
zuerst, und der Verarbeiter macht bei seinem gesicherten Stand weiter. Für `fakten` hält das Skript den Verarbeiter an, weil
beide zusammen nicht in den freien Speicher passen.

Ablauf in einer Sandbox geprüft (Testdaten mit zwei Fahrplänen): Aufbau, eine hängende Quelle, Tage ohne Fahrplan, beschädigte
Fakten, misslungener Start nach dem Tausch, harter Abbruch, Tausch, Rückweg. Mit den echten Daten noch nicht gelaufen.

### Umschalten der öffentlichen Seite

oepnv.net zeigt nach dem Umschalten die neue Oberfläche aus dem zweiten Stapel. Umgeschaltet wird nur der Weg im
Eingang; der laufende Stapel bleibt unverändert in Betrieb, sein Sammler zeichnet weiter auf, und der Verarbeiter des
zweiten Stapels liest weiter dessen Rohspeicher. Der Rückweg ist deshalb allein der Weg im Eingang.

Voraussetzungen:

- Der Verarbeiter des zweiten Stapels hat aufgeholt (`curl -s 127.0.0.1:18191/health`), die Auskunft läuft und hat die
  Fakten aller Tage geschrieben (`SELECT count(), min(tag), max(tag) FROM ankunft_lauf FINAL WHERE abgeschlossen`).
- next.oepnv.net zeigt jede Seite mit Daten, auch für einen Tag im Oktober.
- Der Eingang erreicht die Auskunft des zweiten Stapels. Einmalig, ohne Neustart des Containers:
  `sudo docker network connect oepnv-zweit oepnv-proxy-proxy-1` (`deploy/proxy/compose.yml` nennt das Netz für den Fall,
  dass der Container doch einmal neu entsteht). Probe:
  `sudo docker exec oepnv-proxy-proxy-1 wget -q -O /dev/null http://oepnv-zweit-auskunft-1:8083/`.

Ablauf, vom Rechner mit dem Repo:

1. Einstellungen des zweiten Stapels für den öffentlichen Betrieb auf main bringen (`deploy/zweit/fahrtenschreiber.toml`:
   Adresssuche, NINA und Länder-Sperre wie beim laufenden Stapel) und ausrollen:
   `ssh oepnv sudo bash /opt/oepnv-zweit/repo/deploy/zweit/ausrollen.sh main`.
2. Besucherzahlen herüberholen (siehe „Geschichte“, Tabellen `nutzung` und `reise_anfrage`).
3. In `deploy/proxy/Caddyfile` zeigt der allgemeine Weg auf `oepnv-zweit-auskunft-1:8083`, in
   `deploy/proxy/pruefung.txt` steht eine Zeile, die nur der neue Stand erfüllt (`/karte/konfig fahrzeuge`). Dann:
   `WAECHTER_STUNDEN=48 bash deploy/anmeldung/eingang-neu-laden.sh`. Antwortet die neue Seite nicht wie verlangt, ist
   nach wenigen Sekunden wieder der alte Stand aktiv; fällt sie in den 48 Stunden danach aus, kehrt der Wächter von
   selbst zurück.
4. Statusseite auf den Stapel hinter oepnv.net stellen: `STATUS_STAPEL=zweit` in `/opt/oepnv-status/.env`, dann
   `bash deploy/status/ausrollen.sh`.

Zurück: `bash deploy/anmeldung/eingang-neu-laden.sh --zurueck`. Danach antwortet wieder die Auskunft des laufenden
Stapels; Besuche, die der zweite Stapel inzwischen gezählt hat, bleiben in dessen ClickHouse.

Nach dem Umschalten kommt eine neue Oberfläche nicht mehr von selbst auf die öffentliche Seite (der Timer von
next.oepnv.net gilt nur dort): `sudo OBERFLAECHE_ZIEL=/daten/oepnv/zweit/oberflaeche bash
/opt/oepnv-zweit/repo/deploy/oberflaeche.sh` holt das neueste Release, die Auskunft braucht dafür keinen Neustart.

### Den bisherigen Stapel ablösen

Seit dem 24.12.2026, 20:27 UTC, stehen `deploy-auskunft-1` und `deploy-strassen-1`: Beide zusammen passten nicht mehr in
den Speicher und beendeten sich im Wechsel, 50-mal in 16 Minuten. Der Wächter ist dafür angehalten
(`/etc/fahrtenschreiber/wachter.aus`); ohne die Datei startete er beide wieder. Sammler, Verarbeiter, `gleise` und
ClickHouse laufen weiter. Wer die alte Seite braucht, startet erst `docker start deploy-auskunft-1` und wartet, bis
`127.0.0.1:8082/health` bereit meldet; `systemctl stop oepnv-proxy-eingang` allein zeigt nichts mehr.

Der bisherige Stapel (`deploy-*`) läuft, bis der zweite die ganze Geschichte hat und alle Quellen selbst abruft. Reihenfolge;
jeder Schritt hat seinen eigenen Rückweg:

| Schritt | Wie | Zurück |
|---|---|---|
| 1. Eingang mit eigenem Kartengrund | `deploy/proxy/compose.yml` einsetzen und `docker compose up -d` in `/opt/oepnv-proxy` (rund 1 s Unterbrechung) | vorige `compose.yml`, `up -d`, `docker network connect oepnv-zweit oepnv-proxy-proxy-1` |
| 2. Geschichte seit dem 06.10.2026 | zweite Datenbank neben der laufenden aufbauen, vergleichen, tauschen | Datenbanken wieder umbenennen |
| 3. Alle Quellen selbst abrufen | `sudo bash deploy/zweit/sammler-uebernehmen.sh uebernehmen` | `… zurueck` |
| 4. Bisherige Dienste anhalten | `docker stop deploy-auskunft-1 deploy-verarbeiter-1 deploy-gleise-1 deploy-strassen-1 deploy-clickhouse-1`; die Datei `/etc/fahrtenschreiber/wachter.aus` aus Schritt 3 bleibt liegen, sonst startet der Wächter sie wieder. Container und Daten bleiben | `docker start` derselben Container |
| 5. `gleise` und `strassen` | `sudo touch /opt/oepnv-zweit/strecken.an`, dann `ausrollen.sh` | Datei löschen, `docker rm -f oepnv-zweit-gleise-1 oepnv-zweit-strassen-1` |
| 6. `next.oepnv.net` | Block `@next` und den Ersatzweg für `/kartengrund/*` aus dem `Caddyfile` nehmen, Eingang neu laden, Timer aus, `docker compose down` in `/opt/oepnv-next` | Caddyfile zurück (`eingang-neu-laden.sh --zurueck`), `up -d` |

**Sammler (Schritt 3).** `sammler-uebernehmen.sh pruefen` zeigt die Voraussetzungen und ändert nichts. `uebernehmen` hält
`deploy-sammler-1` an und startet den Sammler des zweiten Stapels auf dessen Rohspeicher
(`/daten/fahrtenschreiber/daten`) mit derselben Zustandsdatei; beide Verarbeiter lesen dort weiter. Die Quellen stehen in
`deploy/zweit/quellen-alle.env` (verglichen am 24.12.2026: die wirksamen Einstellungen aller Quellen, von `[abruf]` und
`[rohspeicher]` sind dieselben wie beim bisherigen Sammler). Die Zugangsdaten der DB-Schnittstellen und die Schalter dieser
Quellen übernimmt das Skript aus der `.env` des bisherigen Stapels nach `/opt/oepnv-zweit/sammler.env` (Rechte 600).
Legen die wichtigsten Quellen nicht binnen sieben Minuten neue Antworten ab, kehrt es von selbst zurück. Beide Sammler
dürfen nie zugleich laufen: `ausrollen.sh` und `zurueck.sh` brechen dann ab. Der bisherige Stapel darf danach auch nicht
mehr mit `docker compose up` angefasst werden. In einer Sandbox geprüft: Übernahme, stille Quelle (von selbst zurück),
beide zugleich, Rückweg.

**Alter Wächter.** Nach Schritt 4 hat er nichts mehr zu tun. Abschalten, damit eine gelöschte `wachter.aus` die alten Dienste
nicht wieder startet: `sudo systemctl disable --now fahrtenschreiber-wachter.timer`. Zurück: `enable --now`. Die Meldungen
übernimmt schon vorher der Dienst `waechter` („Meldungen per Mail“); er braucht vom bisherigen Stapel nichts mehr, sobald
`melder.env` angelegt ist.

Bis zur Übernahme ruft der zweite Stapel seine Quellen in den eigenen Rohspeicher ab (`/daten/oepnv/zweit/daten/roh`), danach
schreibt er in den gemeinsamen. Quellen, die es nur im eigenen gibt (Umweltdaten), zieht das Skript mit Aufzeichnung und
Gedächtnis der Abrufe um und beim Rückweg zurück: Der Verarbeiter nimmt je Quelle nur den ersten Ordner, den er findet.
Nachträge (`*.nachtrag`) bleiben im eigenen. War der Wächter schon vorher angehalten, bleibt er es nach dem Rückweg.

**Streckendienste (Schritt 5).** Erst nach Schritt 4: Eine Runde von `strassen` belegt bis zu 9,2 GB, und neben dem
bisherigen Stapel sind rund 6 GB frei. Die erste Runde lädt die Auszüge (rund 19 GB, `gleise.auszuege_behalten` löscht sie
danach) und baut beide Netze. Danach rechnen die Dienste bei jedem neuen Fahrplan selbst, und die Auskunft übernimmt die
Dateien ohne Neustart.

### Vergleich

`vergleich.sh <Tag>` vergleicht einen UTC-Tag in drei Teilen und gibt je Teil „gleich / verschieden“ aus, darunter
jede Abweichung. Alles steht in `/opt/oepnv-zweit/vergleich/<Tag>/zusammenfassung.tsv` (Teil, was, Quelle, live,
zweit, Ergebnis, Hinweis); ein Lauf über einzelne Teile oder Tabellen ersetzt dort nur deren Zeilen. Einzelheiten je
Tabelle (`t-<tabelle>.*`) und Anfrage (`a-<nr>.json`) liegen daneben.

- Tabellen: Zeilen und Prüfsumme je Tabelle und Quelle über die Spalten, die beide Seiten haben, ohne Einfügezeiten.
  Änderungsprotokolle zählen die Zeilen aus den Abrufen des Tages, die großen (`echtzeit_aenderung`, `iris_aenderung`,
  `gbfs_fahrzeug`, `gbfs_station_status`) je Stunde; der Hinweis nennt doppelte Zeilen je Seite und, für abweichende
  Stunden, die Zeilen, die nur eine Seite hat. Tabellen mit Endstand vergleichen den Stand je Schlüssel am Tagesende
  (`argMax` nach der Versionsspalte, unabhängig vom Zusammenführen), in Scheiben nach dem Hash des Schlüssels; eine
  neu gestempelte Zeile mit gleichen Werten zählt nicht als Abweichung. Ebenso `ankunft` (16 Scheiben) und die
  GTFS-Tabellen (je Version, die der zweite Stapel kennt; `gtfs_fahrt` und `gtfs_verlaufpunkt` in 16 Scheiben).
  Die Fakten (`ankunft*`) gelten erst als fertig, wenn `ankunft_lauf` den Tag auf beiden Seiten abgeschlossen hat
  (etwa zwei Tage danach); vorher steht „vorläufig“ im Hinweis. Nicht verglichen: `verarbeitung_stand`, `nutzung`,
  `reise_*`, `gtfs_fahrtinhalt` (über den Inhalts-Hash in `gtfs_fahrt` erfasst).
- Anfragen: die Antworten beider Auskünfte auf die Anfragen in `vergleich-anfragen.txt`, auf den Tag festgelegt;
  JSON sortiert und ohne Laufzeitfelder (`millisekunden`, `alter_s` und ähnliche), Listen ohne feste Reihenfolge
  (GeoJSON-Objekte, `wacklig`, #27, `anlagen`, das ältere Stände bei gleich beschriebenen Aufzügen in wechselnder Reihenfolge liefern) sortiert, Text wie CSV Zeile für Zeile.
- GTFS-Versionen: Der zweite Stapel vergibt für denselben Abruf eine andere Version, wenn er ein schon nachts neu
  abgelegtes ZIP liest (#39). Der Vergleich ordnet Versionen über Quelle, Strom und Abrufzeit zu und übersetzt
  `version` und `fahrplan` des zweiten Stapels in die Werte des laufenden.
- Roh: Antworten der selbst abgerufenen Quellen in beiden Rohspeichern; gleich heißt höchstens 2 % Unterschied.

Lesende Abfragen an die laufende ClickHouse mit `readonly`, `max_threads` 2 und 2 GB Speicher, eine nach der anderen,
große Tabellen in Scheiben. Scheitert eine Abfrage am Speicher (Code 241) oder an der Verbindung, kommt sie nach einer
Pause noch einmal (`VERGLEICH_VERSUCHE`, Vorgabe 5; `VERGLEICH_PAUSE`, Vorgabe 30 s, wächst je Versuch); jeder Versuch
liest die Abfrage neu aus ihrer Datei. `VERGLEICH_TABELLEN="ankunft iris_plan"` beschränkt den Teil Tabellen,
`VERGLEICH_ZEILEN=0` lässt die Suche nach Zeilen einer Seite weg. `VERGLEICH_STOERUNG=1` verändert jede dritte
Anfrage an den zweiten Stapel und muss „verschieden“ melden. Ein Tag zählt
für den Vergleich nur, wenn der Stand des zweiten Stapels an ihm gleich blieb (`ausrollen.log`) und beide Verarbeiter
ihn ganz verarbeitet haben.

## Umweltdaten

Wetter, Wasser, Kalender, Ereignisse, Gesundheit und Ortsprofil, um Verspätungen mit ihnen zu vergleichen. In den Vorgaben
sind alle Quellen aus; der zweite Stapel (oepnv.net) schaltet sie ein. Nichts davon ändert die Fakten (`ankunft*`).
Die Entscheidungen stehen in `docs/entscheidungen.md` (E60 bis E68).

### Einschalten

1. Geschichte holen, einmal je Quelle, gedrosselt: `docker compose run --rm --no-deps sammler nachtrag -konfig
   /konfig/fahrtenschreiber.toml -quelle dwd_radolan` (Vorgabe `-von` = `umwelt.ab`, `-bis` = gestern; `-pause`
   Abstand zwischen zwei Abrufen, Vorgabe aus `max_pro_minute` der Quelle, mindestens 1 s). Der Nachtrag legt jede
   Antwort unter `<rohspeicher.pfad>/<quelle>.nachtrag/` ab; ein zweiter Lauf setzt fort und überspringt, was schon da
   ist (Dateien ohne Zeit im Namen, etwa „recent“ des DWD, holt er wieder, wenn sie vor dem Tag nach `-bis` abgerufen
   wurden), eine Sperrdatei verhindert zwei Läufe zugleich. Auf 429 wartet er nach `Retry-After` und fragt erneut.
   Quellen mit `nachtrag_kuerzen = "csv"` (DWD 10 Minuten: `recent` hält rund 500 Tage je Station) legen nur die
   Zeilen ab `-von` ab.
2. `[quellen.<name>] aktiv = true` je Quelle; der Sammler ruft sie nach ihrem Zeitplan ab (`uhrzeiten`, siehe unten).
3. `[umwelt] aktiv = true` startet im Verarbeiter den Umweltlauf (Kalender, Tageslicht, Zuordnung, Tabellen von Hand,
   Herkunft); von Hand einmal: `docker compose run --rm --no-deps verarbeiter umwelt -konfig /konfig/fahrtenschreiber.toml`.

Der Verarbeiter liest `<quelle>` und `<quelle>.nachtrag` wie zwei Quellen mit eigenem Stand und dem Parser der Quelle;
die Zeilen tragen beide den Namen der Quelle, Überschneidungen fallen in den ReplacingMergeTree-Tabellen zusammen.
`verarbeiter.weitere_rohspeicher` nennt weitere Wurzeln, nur lesend: eine Quelle, deren Ordner unter
`rohspeicher.pfad` fehlt, liest er aus der ersten Wurzel, die ihn hat. Der zweite Stapel bindet so seinen eigenen
Rohspeicher unter `/daten/eigen` ein (`deploy/zweit/compose.yml`); Quellen, die auch der laufende Stapel hat, liest er
weiter von dort. Parser verwerfen Werte vor `umwelt.ab` (Vorgabe 06.10.2026, Beginn der Fakten) und Werte aus der Zukunft:
Messwerte ab einer Stunde nach dem Abruf, Spiele ab zwei Jahren. Liegt alles in der Zukunft, oder passt der Ausgabetag von
Pollenflug und UV-Index nicht zum Abruf (ein Tag danach bis 31 Tage davor), geht die Antwort in die Quarantäne.

**Auf oepnv.net.** `deploy/zweit/fahrtenschreiber.toml` schaltet alle Quellen und den Umweltlauf ein. Die Geschichte seit dem
06.10.2026 kommt einmal dazu, nach dem ersten Ausrollen:

```sh
sudo bash /opt/oepnv-zweit/repo/deploy/zweit/umwelt-nachtrag.sh
```

Das Skript hängt die am 17.12.2026 gesicherten Nachträge (06.10. bis 16.12.2026, 276 MB unter
`/daten/oepnv/umwelt-nachtrag/roh/`) in den eigenen Rohspeicher ein und holt die Tage ab dem 17.12. nach (rund 90
Minuten, ein Abruf je Sekunde); ein zweiter Aufruf setzt fort. Schlägt ein Abruf fehl, endet es mit Fehler und nennt die
Quelle. Der Verarbeiter nimmt die Ordner von selbst auf, der eines Neuaufbaus ebenso.
Für `uba_luft` gibt es keine Sicherung, das Skript holt sie ganz ab dem 06.10.2026 (rund 400 Abrufe, 20 Minuten).
Pollenflug, UV-Index und Gammadosis haben kein Archiv, der Nachtrag holt für sie nichts: Sie beginnen mit dem Ausrollen.
Pegelonline (16.11. bis 17.12.2026 gesichert, 28,8 MB) braucht keinen Nachtrag: Der erste eigene Abruf holt 31 Tage.
Liegen zwischen Sicherung und Einschalten mehr als 31 Tage (ab dem 17.01.2027), fehlen die Tage dazwischen für immer.

### Zeitplan statt Intervall

`quellen.<name>.uhrzeiten` (UTC, `"HH:MM"`), dazu auf Wunsch `wochentage` (`"mo"` … `"so"`) und `monate` (1 bis 12):
Takte nur zu diesen Zeiten, nach einem Neustart erst zur nächsten. Die Statusseite misst eine solche Quelle an der
längsten Lücke des Zeitplans. Zwei neue Arten: `zeitreihe` (je Zeitpunkt eine Datei, Platzhalter `{JJJJ}`, `{JJ}`,
`{MM}`, `{TT}`, `{hh}`, `{mm}` in UTC; jeder Takt fragt die Zeitpunkte im Abstand `schritt` der letzten `rueckschau`,
die `verzug` alt sind und noch nie gelangen) und `pegelonline` (Übersicht und je Pegel die Zeitreihen aus
`zeitreihen`, beim ersten Mal `erstabruf`, danach `folgeabruf`). Eine `vorlage` holt Adressen ohne `{schluessel}`
einmal je Takt (etwa die Stationsliste eines DWD-Verzeichnisses).

### Quellen

| Quelle | Inhalt, Auflösung | Ab | Abruf | Lizenz, Namensnennung |
|---|---|---|---|---|
| `pegelonline` | Wasserstand und Abfluss aller Pegel, 15 Minuten (minütliche Reihen auf das 15-Minuten-Raster) | 16.11.2026 | täglich 01:30, Übersicht und 834 Zeitreihen der letzten zwei Tage | dl-de/zero-2.0, keine Pflicht; genannt „WSV, PEGELONLINE“ |
| `dwd_zehn_tu`, `_rr`, `_ff`, `_fx` | Temperatur in 2 m und 5 cm, Feuchte; Niederschlag; Wind; Böen; je Station 10 Minuten | 06.10.2026 | 11:50, 23:45 und 00:35 das Verzeichnis „now“ (465, 1.370, 276, 276 Stationen) | CC BY 4.0, „Deutscher Wetterdienst“ |
| `dwd_schnee` | Niederschlag, Schneehöhe, Neuschnee je Station und Tag (2.321 Stationen) | 06.10.2026 | montags 11:00, Oktober bis Mai; die Datei hält rund 500 Tage | CC BY 4.0, „Deutscher Wetterdienst“ |
| `dwd_radolan` | Radarniederschlag RADOLAN RW je Stunde auf dem 1-km-Raster, jede Zelle mit Niederschlag | 06.10.2026 | je Stunde eine Datei, 40 min nach der Stunde | CC BY 4.0, „Deutscher Wetterdienst“ |
| `dwd_warnwetter` | Meldungen der WarnWetter-App (Glätte, Nebel, Schnee, Hagel …) mit Ort und Zeit | 06.10.2026 | je Tag eine Datei, zwei Tage später kurz nach Mitternacht UTC; manche Tage sind leer (01.11.2026) | CC BY 4.0, „Deutscher Wetterdienst“ |
| `dwd_sicht` | Sichtweite (Nebel) je Station und Stunde (205 Stationen) | 06.10.2026 | montags 11:30, September bis April; nur „recent“ (rund 550 Tage, bis gestern) | CC BY 4.0, „Deutscher Wetterdienst“ |
| `smard` | Netzlast, Erzeugung aus Wind an Land, auf See und Photovoltaik in Deutschland je Stunde (Flächenreihe, Gebiet `00`) | 06.10.2026 | täglich 06:40 die letzten zwei Wochen je Reihe (12 Abrufe); ohne Großhandelspreis, siehe „SMARD-Großhandelspreis“ | CC BY 4.0, „Bundesnetzagentur \| SMARD.de“ |
| `destatis_gemeinden` | je Gemeinde Fläche, Einwohner, Einwohner je km², Grad der Verstädterung, Mittelpunkt (Profil) | Stand 31.12.2025 | dienstags 05:10, eine Datei (1,9 MB), neu je Quartal | Quellenangabe Pflicht: „Statistisches Bundesamt (Destatis), Gemeindeverzeichnis-Informationssystem GV-ISys“; Änderungen kenntlich machen |
| `rki_gisd` | Deprivationsindex je Gemeinde und Kreis, Wert und Quintil (Profil) | Stand 2023 | dienstags 05:20 mit ETag, eine Datei (33 MB), neu einmal im Jahr | CC BY 4.0, „Robert Koch-Institut“ |
| `dwd_phaenologie` | Blattverfärbung und Blattfall von Rotbuche und Stiel-Eiche je Meldestation | 06.10.2026 | täglich 07:00 | CC BY 4.0, „Deutscher Wetterdienst“ |
| `dwd_pollen` | Pollenflug-Gefahrenindex, acht Pollenarten in 27 Gebieten, Vorhersage für heute, morgen und übermorgen | ab dem Einschalten, kein Archiv | täglich 10:30 und 16:30 mit ETag, neu um 11 Uhr Ortszeit | CC BY 4.0, „Deutscher Wetterdienst“ |
| `dwd_uv` | UV-Index an 38 Stationen, Höchstwert für heute, morgen und übermorgen | ab dem Einschalten, kein Archiv | täglich 06:30 und 16:30 mit ETag | CC BY 4.0, „Deutscher Wetterdienst“ |
| `uba_luft` | PM10, PM2,5, NO2 und Ozon, Stundenmittel an rund 420 Stationen (µg/m³) | 06.10.2026 | je Tag fünf Dateien, zwei Tage später um 02 Uhr UTC; Archiv ab 2016 | Quellenvermerk nach § 12a EGovG: „Umweltbundesamt mit Daten der Messnetze der Länder und des Bundes“, Änderungen kenntlich machen |
| `bfs_odl` | Ortsdosisleistung (Gammastrahlung) je Stunde an rund 1.700 Messstellen; steigt bei Regen | ab dem Einschalten, kein Archiv | stündlich um :50 eine Datei mit der letzten Stunde aller Messstellen | dl-de/by-2.0, „Bundesamt für Strahlenschutz“ |
| `openligadb` | Spiele der 1. bis 3. Liga und des DFB-Pokals 2026/27 und 2027/28 vom Anstoß bis zwei Stunden danach im Heimstadion (Tabelle `stadien`) | 06.10.2026 | täglich 04:10, acht Dateien (2027/28 leer, bis der Spielplan steht); zur Saison 2028/29 die Adressen ergänzen | ODbL 1.0, „OpenLigaDB (ODbL)“; Stadien Wikidata (CC0) |
| `rki` | Viruslast im Abwasser je Kläranlage und Tag (AMELAG); Influenzafälle und Arztbesuche wegen Atemwegserkrankungen je Land und Woche | 06.10.2026 | täglich 06:20 mit ETag, neu meist einmal die Woche | CC BY 4.0, „Robert Koch-Institut“; keine Seite zeigt es (`umwelt_quelle.oeffentlich = 0`), bis der Betreiber das Ergebnis gesehen hat |
| `kalender` (gerechnet) | Zeitumstellung, Fahrplanwechsel, Zahltag (letzter Bankarbeitstag: Gehälter und Renten), Black Friday, Adventszeit und -samstage, Karneval; je Land Feiertage, Schulferien, Brückentage; je Kreis Sonnenaufgang, -untergang, Ende der Dämmerung und Tageslicht in Minuten | 06.10.2026 bis heute + `kalender_vorlauf_tage` (400) | Umweltlauf einmal am Tag; Feiertage und Ferien zwei Abrufe je Jahr bei der OpenHolidays API | gerechnet; „OpenHolidays API“ |
| `inkar` | je Kreis Pkw je 1.000 Einwohner, Haushaltseinkommen je Einwohner und Monat, Anteil der Ein- und Auspendler, Weg zur nächsten Haltestelle, Fahrzeit mit dem Pkw zum nächsten Fernbahnhof (Profil) | Stand 2022 bis 2024, Ausgabe 07/2025 | Umweltlauf, aus der eingebauten Tabelle `inkar.csv` | dl-de/by-2.0, „BBSR Bonn 2025“; Auswahl, gerundet |
| `osm` | je Gemeinde die Zahl der Bahnübergänge und der Ampelanlagen (Profil) | Stand 26.12.2026 | Umweltlauf, aus der eingebauten Tabelle `osm.csv` | ODbL 1.0, „© OpenStreetMap-Mitwirkende“; Gemeinden „© GeoBasis-DE / BKG“ (dl-de/by-2-0) |
| `hand_streiks`, `hand_messen`, `hand_konzerte`, `hand_semester` | Tabellen von Hand, siehe unten | 06.10.2026 | Umweltlauf | eigene Zusammenstellung, Quelle je Zeile |

Jede Seite, die Werte zeigt, nennt die Namensnennung aus `umwelt_quelle` (`namensnennung`, `lizenz`, `bedingungen`).
Bedingungen geprüft am 17.12.2026: DWD ([Terms of use](https://opendata.dwd.de/climate_environment/CDC/Terms_of_use.pdf)),
WSV ([Nutzungsbedingungen](https://www.pegelonline.wsv.de/gast/nutzungsbedingungen)), OpenLigaDB
([openligadb.de](https://www.openligadb.de/); eine veröffentlichte abgeleitete Datenbank bleibt ODbL, Zahlen auf einer
Seite zu zeigen ist frei), RKI (CC BY 4.0, je Repository in `LIZENZ`), Wikidata (CC0). Am 25.12.2026: Pollenflug und UV-Index liegen außerhalb des
CDC-Bereichs, für sie gilt der [Copyright-Hinweis des DWD](https://www.dwd.de/copyright) (Geodaten unter CC BY 4.0 mit
Quellenvermerk). Die [Bedingungen der Luftdaten](https://luftdaten.umweltbundesamt.de/datenschutz-haftung-und-urheberrecht)
erlauben, die Daten kommerziell und nicht kommerziell zu vervielfältigen, zu verändern, zu verbinden und weiterzugeben; das
Umweltbundesamt steht im Quellenvermerk, Änderungen auch. Die Lizenz CC BY-NC-ND dort gilt für Texte und Grafiken, nicht für
die Daten. Das BfS gibt seine Messdaten nach den [Nutzungsbedingungen](https://www.imis.bfs.de/geoportal/resources/sitepolicy.html)
des Geoportals unter „freien Datenlizenzen“ heraus (GeoNutzV oder dl-de/by-2.0, „auch für die ODL-Datenschnittstelle“); die
Metadaten der Messstellen auf [GovData](https://www.govdata.de/) nennen dl-de/by-2.0. Alle Abrufe senden
`abruf.nutzeragent` (Name des Projekts und Adresse des Quellcodes, keine Person).

### Platz und Abrufe je Tag

ClickHouse: gemessen am 17.12.2026 aus den Nachträgen (06.10. bis 16.12.2026), je Quelle einzeln zusammengeführt.
Rohspeicher: im Betrieb nach dem Zeitplan; „gemessen“ aus den Nachträgen, „geschätzt“ aus den Größen im Verzeichnis
des Anbieters. Zusammen rund 3,5 MB am Tag in ClickHouse und rund 20 MB am Tag im Rohspeicher, davon zwei Drittel
DWD-ZIPs, die sich nicht weiter packen lassen. Der Nachtrag vom 17.12.2026 liegt mit 276 MB auf der VM unter
`/daten/oepnv/umwelt-nachtrag/roh/`.

| Quelle | Abrufe am Tag | Geladen am Tag | Rohspeicher am Tag | ClickHouse am Tag | Zeilen am Tag |
|---|---|---|---|---|---|
| `pegelonline` | 836 | rund 56 MB (gemessen: 873 MB für 31 Tage) | rund 1,9 MB | 64 KB | 76.000 |
| `dwd_zehn_tu`, `_rr`, `_ff`, `_fx` | rund 7.200 (dreimal 2.387 Stationen) | rund 7 MB (geschätzt) | rund 7 MB | 381 KB (tu 236, rr 49, fx 51, ff 45) | 475.000 |
| `dwd_schnee` | 2.322 je Woche, Oktober bis Mai | 4 MB (28 MB je Woche) | 4 MB | 4 KB | 5.500 |
| `dwd_sicht` | 206 je Woche, September bis April | 2 MB (14 MB je Woche) | 2 MB | 11 KB | 4.800 |
| `dwd_radolan` | 24 | 1,2 MB (gemessen) | 1,2 MB | rund 2,8 MB | 1,7 Mio. |
| `dwd_warnwetter` | 1 | 35 KB | 35 KB | 47 KB | 1.600 |
| `dwd_phaenologie` | 3 | 2 MB | nur bei Änderung, 0,1 MB | unter 1 KB | 10 |
| `dwd_pollen`, `dwd_uv` | 4 (ETag) | 19 KB | unter 5 KB | unter 5 KB (geschätzt) | 830 |
| `uba_luft` | 5 | 2,7 MB | rund 0,2 MB (geschätzt) | rund 60 KB (geschätzt) | 33.000 |
| `bfs_odl` | 24 | 21 MB | rund 1,5 MB (geschätzt) | rund 80 KB (geschätzt) | 38.000 |
| `openligadb` | 4 | 1,5 MB | nur bei Änderung, 0,1 MB | 1 KB | 12 |
| `rki` | 3 (ETag) | neu meist einmal die Woche 62 MB | im Mittel 2,6 MB (18 MB je Fassung) | 2 KB | 520 |
| `smard` | 12 | 0,1 MB | 20 KB | unter 1 KB | 96 |
| `destatis_gemeinden` | 1 je Woche | 1,9 MB je Woche | 1,9 MB je Quartal | 0,6 MB je Fassung | 66.000 je Fassung |
| `rki_gisd` | 1 je Woche (ETag) | 33 MB je Fassung | 5 MB je Fassung (jährlich) | 0,2 MB je Fassung | 22.000 je Fassung |
| `kalender` | 2 je Jahr | | | 3 KB (beim ersten Mal 1,3 MB bis heute + 400 Tage) | 1.630 |

Der Umweltlauf brauchte beim ersten Mal 5 s (Kalender, 760.000 Zeilen Tageslicht, Zuordnung für 10.563 Gemeinden),
danach schreibt er je Tag rund 1.600 Zeilen Tageslicht und den Kalender neu. Größter einzelner Datensatz ist die
AMELAG-Tabelle des RKI mit 60 MB.

### Formen und Schlüssel

Wenige Tabellen statt einer je Quelle; jede passt über Ort und Zeit an die Fakten. Ort: `ankunft.ags` (Gemeinde, acht
Stellen), `substring(ags, 1, 5)` (Kreis), `substring(ags, 1, 2)` (Land; `'00'` ist Deutschland); Messorte über
`umwelt_bezug` oder ihre Koordinaten; RADOLAN über die Rasterzelle des Halts (`datenbank.RadolanZelleSQL`). Zeit:
`zeit` ist der Beginn des Zeitraums in UTC, `dauer_s` seine Länge; Tage und Wochen beginnen um 00:00 des Kalendertags
(`toDate(zeit) = ankunft.tag`), Wochen am Montag.

| Tabelle | Form | Spalten für den Bezug |
|---|---|---|
| `umwelt_ort` | Messorte der Punktreihen: Station, Pegel, Meldestation | `quelle`, `ort`, `lat`, `lon`, `hoehe_m`, `land`, `daten` |
| `umwelt_punkt` | Punktreihe: Wert je Ort, Größe und Zeitraum | `quelle`, `groesse`, `ort`, `zeit`, `dauer_s`, `wert` |
| `umwelt_gebiet` | Flächenreihe: Wert je Land, Kreis oder Gemeinde | `ebene`, `gebiet` (AGS-Präfix), `zeit`, `dauer_s` |
| `umwelt_kalender` | Tageskalender je Land | `tag`, `land`, `merkmal`, `wert`, `text` |
| `umwelt_ereignis` | Ereignis mit Ort und Zeitspanne | `art`, `beginn`, `ende`, `lat`/`lon`/`umkreis_m` oder `gebiet`, `wert`, `link` |
| `umwelt_profil` | feste Kennzahl je Gebiet zu einem Stand | `merkmal`, `ebene`, `gebiet`, `stand` |
| `umwelt_bezug` | je Gemeinde der nächste Messort einer Punktquelle | `quelle`, `ags`, `ort`, `abstand_m` |
| `umwelt_quelle` | Lizenz und Namensnennung je Quelle | `quelle`, `oeffentlich` |

Merkmale in `umwelt_profil`: `flaeche_km2`, `einwohner`, `einwohner_je_km2`, `verstaedterung` (1 dicht, 2 mittel, 3
gering besiedelt), `mitte_lat`, `mitte_lon` (Destatis, je Gemeinde); `gisd_wert`, `gisd_quintil` (RKI, je Gemeinde und
Kreis); `pkw_je_1000`, `haushaltseinkommen_euro`, `einpendler_prozent`, `auspendler_prozent`, `haltestelle_entfernung_m` (zur
nächsten Haltestelle mit mindestens 20 Abfahrten am Tag), `pkw_min_fernbahnhof` (INKAR, je Kreis); `bahnuebergaenge`, `ampeln` (OpenStreetMap, je Gemeinde). Größen in `umwelt_gebiet`: `netzlast_mwh`, `wind_land_mwh`, `wind_see_mwh`, `photovoltaik_mwh` (SMARD),
`influenza_faelle`, `influenza_inzidenz`, `are_konsultationen_je_100000` (RKI, je Land und Woche), `sonnenaufgang_min`,
`sonnenuntergang_min`, `daemmerung_ende_min`, `tageslicht_min` (Kalender, je Kreis). Größen in `umwelt_punkt`: `sichtweite_m` (DWD Stunde, `zeit` = MESS_DATUM minus eine Stunde), `temperatur_c`, `temperatur_boden_c`, `feuchte_prozent`, `niederschlag_mm`, `wind_ms`,
`boe_ms` (DWD 10 Minuten, `zeit` = MESS_DATUM minus 10 Minuten); `niederschlag_mm`, `schneehoehe_cm`, `neuschnee_cm`
(DWD Tag, `zeit` = MESS_DATUM, Messzeitraum nach der Beschreibung des DWD); `wasserstand_cm`, `abfluss_m3s`
(Pegelonline); `pollen_<art>` (DWD, `ort` = Nummer des Gebiets, Stufe 0 bis 3 in halben Schritten: „1-2“ ist 1,5) und
`uv_index` (DWD), beide Vorhersagen: Der neueste Abruf gilt, und fällt ein Tag aus, bleibt die Vorhersage vom Tag davor;
`no2_ug_m3`, `o3_ug_m3`, `pm10_ug_m3`, `pm25_ug_m3` (UBA, siehe unten); `gammadosis_usv_h` (BfS);
`niederschlag_mm` je Rasterzelle, dazu `zellen_gemessen` und `zellen_mit_niederschlag` unter
`ort = 'gesamt'` (RADOLAN: fehlt eine Zelle in einer Stunde mit Summenzeile, fiel dort nichts); `abwasser_<erreger>_messung`
und `_kurve` (RKI, `ort` = `<Land>:<Standort>`, etwa `05:Aachen`, passt auf `concat(substring(ags, 1, 2), ':',
gemeinde)`). Arten in `umwelt_ereignis`: `spiel`, `laubfaerbung`, `laubfall`, die Kategorien der WarnWetter-App
(`glaette`, `nebel`, `regen`, `schneedecke`, `wind`, `gewitter` …), `streik`, `messe`, `konzert`, `vorlesungszeit`,
`vorlesungsfrei`.

**Zeiten der Luftdaten.** Das UBA rechnet das ganze Jahr in MEZ (UTC+1), der Schlüssel eines Werts ist der Beginn der
Stunde. Der Hinweis in den Antworten der API („in der jeweils zum Messzeitpunkt gültigen Zeit (MEZ bzw. MESZ)“) stimmt nicht:
Am 29.03.2026 liefert sie die Stunde 02:00, die es in der Sommerzeit nicht gibt, und die Werte der Station Berlin-Wedding
sind im Juli, Oktober und Dezember 2026 mit demselben festen Abstand gleich denen des
[Berliner Messnetzes](https://luftdaten.berlin.de/api/doc), das UTC-Abstände mitschreibt (geprüft am 25.12.2026, 123
Stunden, keine Abweichung). Die Stationen einer Punktreihe trägt `umwelt_ort.daten` mit `art` (`Hintergrund`, `Verkehr`,
`Industrie`) und `umgebung`.

`umwelt_bezug` baut der Umweltlauf einmal am Tag: Mitte jeder Gemeinde = Mittel der Halte der letzten zwei Tage in
`ankunft`, dazu je Quelle aus `umwelt.bezug_umkreis` der nächste Ort (Meter; Vorgabe Temperatur 30 km, Niederschlag
20 km, Wind 40 km, Schnee 20 km, Pegel 10 km, Phänologie 25 km, UV-Index 80 km ohne Stationen ab 1.000 m Höhe, Luftdaten
20 km und nur Stationen der Art „Hintergrund“ mit NO2, weil Stationen an Hauptstraßen und Fabriken nur ihre Umgebung messen,
Gammadosis 20 km); weiter entfernte Gemeinden bekommen keine Zeile. Eine Gemeinde behält ihren Ort, bis ein anderer mehr als 2 km näher liegt oder er 30
Tage nichts gemeldet hat: Jeder Wechsel rechnet die Zusammenhänge aller Tage neu. Beim Pollenflug zählt statt des nächsten Orts
das Gebiet, in dem die Gemeinde liegt
(Umrisse des DWD in `internal/umwelt/tabellen/pollengebiete.csv`, auf rund 1 km vereinfacht).

### Tabellen von Hand

CSV in `internal/umwelt/tabellen/` (eingebaut; `umwelt.tabellen` nennt stattdessen einen Ordner): UTF-8, Komma,
Zeilen mit `#` am Anfang sind Bemerkungen, die erste andere Zeile nennt die Spalten. Jede Zeile braucht in `quelle`
die Adresse, die sie belegt. Der Umweltlauf weist eine Tabelle mit einer Zeile ohne Adresse, mit Ende vor Beginn oder
mit einem Gebiet, das kein AGS-Präfix ist, ganz ab (Log „Umweltlauf unterbrochen“). Eine gestrichene oder verschobene Zeile
verschwindet beim nächsten Umweltlauf auch aus `umwelt_ereignis`. Zeiten: `JJJJ-MM-TT` (ganzer Tag)
oder `JJJJ-MM-TT HH:MM` (Ortszeit).

| Tabelle | Spalten | Stand 27.12.2026 |
|---|---|---|
| `streiks` | `beginn`, `ende`, `gebiet` (AGS-Präfixe mit Komma, `00` bundesweit), `betreiber`, `verkehr` (`bahn`, `nahverkehr`, `beides`), `name`, `quelle`, `vollstaendig` | GDL bei der Saarbahn (44 Abschnitte, 8.10. bis 24.12.), Verdi bei SWEG Bus (23.10., 2. bis 6.11.), regiobus Hannover (2., 4., 6., 8. und 9.11.), ÜSTRA (9.11., ein Betriebshof) und AVG Karlsruhe (13.11.); bei der DB kein Streik (Friedenspflicht). Unvollständig: örtliche Streiks können fehlen |
| `messen` | `beginn`, `ende`, `name`, `ort`, `lat`, `lon`, `besucher`, `besucher_jahr`, `besucher_quelle`, `quelle` | 25 große Messen von EXPO REAL bis VALVE WORLD EXPO, Termine geprüft; Besucher laut Veranstalter, bei drei Messen von der letzten Ausgabe |
| `konzerte` | wie `messen` | NFL-Spiel in München (15.11.), elf Konzerte der Festhalle Frankfurt und 118 aus der größten Halle in Berlin (28), Hamburg (24), Köln (29), Düsseldorf (14) und München (23), belegt durch die Hallen selbst. In Berlin und Köln kann eine späte Absage fehlen; kleinere Hallen, Comedy und Shows fehlen mit Absicht |
| `semester` | `hochschule`, `ort`, `lat`, `lon`, `studierende`, `art` (`vorlesungszeit`, `vorlesungsfrei`), `beginn`, `ende`, `quelle` | 23 der 24 Universitäten mit mehr als 25.000 Studierenden vor Ort (Hochschulkompass der HRK), es fehlt Erlangen-Nürnberg (Seiten hinter einer Sperre gegen Programme); bei sechs ist keine Weihnachtspause belegt |
| `stadien` | `verein`, `wikidata_verein`, `stadion`, `wikidata_stadion`, `lat`, `lon`, `quelle` | 72 Gastgeber der Saison 2026/27, 63 mit Stadion; ohne Ort neun Amateurvereine, die in der ersten Pokalrunde vor der Aufzeichnung ausschieden |

### INKAR

`internal/umwelt/tabellen/inkar.csv` hält sechs Kennzahlen je Kreis aus dem Atlas INKAR des BBSR. Sie kommt nicht über den
Sammler: Die Gesamtdatei hat 434 MB, entpackt 6,8 GB, und erscheint einmal im Jahr. Für eine neue Ausgabe die Kennzahlen in
der Anwendung auf [inkar.de](https://www.inkar.de/) für die Ebene Kreise mit dem neuesten Jahr abrufen (Kennungen 13201, 6011,
13301, 13302, 13114, 13103) und die Tabelle ersetzen, danach Ausgabe und Jahr der Namensnennung in `internal/umwelt/lauf.go`.
Lizenz laut der [Seite des BBSR](https://www.bbsr.bund.de/BBSR/DE/daten-karten/raumentwicklung/2025/inkar.html), geprüft am
25.12.2026: Datenlizenz Deutschland, Namensnennung, Version 2.0.

### Bahnübergänge und Ampeln

`internal/umwelt/tabellen/osm.csv` hält je Gemeinde zwei Zahlen aus OpenStreetMap, auch die Null. Die Dienste `gleise` und
`strassen` lesen denselben Auszug, zählen aber nicht mit: Die Zahlen ändern sich kaum, einmal im Jahr genügt. Das braucht
rund 5 GB Platz, 1 GB Speicher und auf vier Kernen eine Minute, auf einem beliebigen Rechner mit Go, nicht auf dem Server:

```sh
curl -fLO https://download.geofabrik.de/europe/germany-latest.osm.pbf
curl -f "<editor.gemeinden_url>" | gzip > gemeinden.json.gz
go run ./internal/umwelt/osmzaehlung germany-latest.osm.pbf gemeinden.json.gz > osm.csv && mv osm.csv internal/umwelt/tabellen/
```

- **Bahnübergänge** (18.716): Punkte mit `railway=level_crossing` auf Gleisen der Eisenbahn. Es fehlen reine Fußwege
  (`railway=crossing`), Straßenbahnen, Stadtbahnen sowie Werks-, Museums- und Abstellgleise. Punkte bis 30 m Abstand sind ein
  Übergang, denn OpenStreetMap hat einen je Gleis.
- **Ampeln** (65.347): Ampelanlagen an Kreuzungen und Überwegen. Punkte bis 40 m Abstand sind eine Anlage, denn OpenStreetMap hat
  oft einen je Zufahrt. Für Berlin kommen so 2.338 heraus, für Hamburg 1.880; ein
  [Bericht des Berliner Senats](https://www.berlin.de/sen/uvk/_assets/verkehr/verkehrsplanung/fussverkehr/mobilitaetsgesetz/fussverkehrsstrategie/abschlussbericht_fussverkehrsfreundlich_ampeln2016.pdf)
  nennt 2.147 und 1.719 (2016). Die Zahl hängt am Abstand: Bei 20 m wären es bundesweit rund 95.500, bei 80 m rund 59.700. Sie taugt zum Vergleich von
  Gemeinden, nicht als Bestand. Wo weniger Freiwillige eintragen, kann sie zu klein sein.
- **Eingleisige Abschnitte** fehlen mit Absicht. OpenStreetMap zeichnet jedes Gleis einzeln und trägt die Zahl der Gleise einer Strecke nicht verlässlich ein.

Die Tabelle ist eine abgeleitete Datenbank und steht deshalb selbst unter der ODbL, nicht unter der AGPL (`NOTICE`). Eine Seite, die
die Zahlen zeigt, nennt „© OpenStreetMap-Mitwirkende“ mit Verweis auf <https://www.openstreetmap.org/copyright>.

### SMARD-Großhandelspreis

Der Preis bleibt aus. Die [Seite zur Datennutzung](https://www.smard.de/home/datennutzung) stellt alle Daten aus „Marktdaten
visualisieren“ unter CC BY 4.0, schreibt aber dahinter, gelesen am 27.12.2026: „Wir überprüfen rechtliche Fragen zur Lizenzierung der
Großhandelspreise derzeit umfassend im Rahmen des aktuellen Festlegungsverfahrens HEDWIG. […] Wir sind bestrebt hierzu ein neues
Konzept aufzustellen.“ Damit ist die Lizenz für den Preis offen. Fällt der Vorbehalt weg, kommt der Filter des Preises in
`quellen.smard.zeitreihen` und sein Name in `smardGroessen` (`internal/verarbeitung/smard.go`) dazu.

### Abfragen je Form

Je Form eine Abfrage, die sie mit `ankunft` verbindet, gelaufen am 17.12.2026 auf einer Kopie der Fakten vom 13. bis
16.12.2026 (zweiter Stapel; der 13.12. ist dort nur zum Teil verarbeitet) mit den Umweltdaten aus den Nachträgen, auf
ClickHouse 25.8 mit `max_threads = 2`. Pünktlich heißt hier unter 6 Minuten. Die Zahlen zeigen, dass die Verbindung
trägt; sie sind keine Aussage (vier Tage sind vier Beobachtungen des Wetters).

**Punktreihe über den nächsten Messort je Gemeinde** (3,9 s):

```sql
-- Punktreihe über den nächsten Messort je Gemeinde: Pünktlichkeit nach Temperatur in derselben Stunde
WITH temperatur AS (
    SELECT b.ags, toStartOfHour(p.zeit) AS stunde, avg(p.wert) AS grad
    FROM umwelt_punkt AS p
    INNER JOIN (SELECT ags, ort FROM umwelt_bezug FINAL WHERE quelle = 'dwd_zehn_tu') AS b ON b.ort = p.ort
    WHERE p.quelle = 'dwd_zehn_tu' AND p.groesse = 'temperatur_c'
      AND p.zeit >= '2026-12-12 23:00:00' AND p.zeit < '2026-12-17 00:00:00'
    GROUP BY b.ags, stunde
)
SELECT multiIf(t.grad < -2, 'unter -2 °C', t.grad < 0, '-2 bis 0 °C', t.grad < 2, '0 bis 2 °C', t.grad < 5, '2 bis 5 °C', '5 °C und mehr') AS temperatur,
       count() AS halte, round(avg(a.verspaetung_s) / 60, 2) AS mittel_min, round(countIf(a.verspaetung_s < 360) / count(), 3) AS puenktlich
FROM ankunft AS a
INNER JOIN temperatur AS t ON t.ags = a.ags AND t.stunde = toStartOfHour(a.soll_an)
WHERE a.tag BETWEEN '2026-12-13' AND '2026-12-16' AND a.echtzeit = 1 AND a.status = 'gefahren'
GROUP BY temperatur ORDER BY min(t.grad)
```

| Temperatur | Halte | Mittel (min) | Pünktlich |
|---|---|---|---|
| unter -2 °C | 120.235 | 2,65 | 88,8 % |
| -2 bis 0 °C | 1.236.656 | 1,81 | 92,0 % |
| 0 bis 2 °C | 4.166.143 | 1,61 | 93,2 % |
| 2 bis 5 °C | 4.928.917 | 1,77 | 92,8 % |
| 5 °C und mehr | 34.650.812 | 2,01 | 91,5 % |

**Punktreihe am Halt (Radar)** (6,0 s):

```sql
-- Punktreihe am Halt: RADOLAN-Niederschlag in der Rasterzelle des Halts in derselben Stunde; Stunden ohne Summenzeile
-- (Datei fehlte) bleiben weg, eine fehlende Zelle in einer Stunde mit Summenzeile heißt 0 mm
WITH regen AS (
    SELECT toUInt32(ort) AS zelle, zeit AS stunde, max(wert) AS mm FROM umwelt_punkt
    WHERE quelle = 'dwd_radolan' AND groesse = 'niederschlag_mm' AND zeit >= '2026-12-12 23:00:00' AND zeit < '2026-12-17 00:00:00'
    GROUP BY zelle, stunde
), gemessen AS (
    SELECT DISTINCT zeit FROM umwelt_punkt
    WHERE quelle = 'dwd_radolan' AND groesse = 'zellen_gemessen' AND zeit >= '2026-12-12 23:00:00' AND zeit < '2026-12-17 00:00:00'
)
SELECT multiIf(r.mm = 0, 'trocken', r.mm < 0.5, 'unter 0,5 mm', r.mm < 2, '0,5 bis 2 mm', '2 mm und mehr') AS regen,
       count() AS halte, round(avg(a.verspaetung_s) / 60, 2) AS mittel_min, round(countIf(a.verspaetung_s < 360) / count(), 3) AS puenktlich
FROM (SELECT verspaetung_s, toStartOfHour(soll_an) AS stunde, <RadolanZelleSQL> AS zelle
      FROM ankunft WHERE tag BETWEEN '2026-12-13' AND '2026-12-16' AND echtzeit = 1 AND status = 'gefahren'
        AND toStartOfHour(soll_an) IN (SELECT zeit FROM gemessen)) AS a
LEFT JOIN regen AS r ON r.zelle = a.zelle AND r.stunde = a.stunde
GROUP BY regen ORDER BY min(r.mm)
```

| Regen in der Stunde | Halte | Mittel (min) | Pünktlich |
|---|---|---|---|
| trocken | 37.511.587 | 1,97 | 91,7 % |
| unter 0,5 mm | 4.340.592 | 1,93 | 91,8 % |
| 0,5 bis 2 mm | 3.259.247 | 1,73 | 92,6 % |
| 2 mm und mehr | 192.011 | 1,86 | 92,4 % |

**Flächenreihe je Kreis (Tageslicht)** (2,6 s):

```sql
-- Flächenreihe je Kreis: Halte bei Dunkelheit und bei Tageslicht (Sonnenaufgang und -untergang in Minuten Ortszeit)
WITH sonne AS (
    SELECT gebiet AS kreis, toDate(zeit) AS tag, anyIf(wert, groesse = 'sonnenaufgang_min') AS auf, anyIf(wert, groesse = 'sonnenuntergang_min') AS unter
    FROM umwelt_gebiet FINAL
    WHERE quelle = 'kalender' AND ebene = 'kreis' AND zeit BETWEEN '2026-12-13 00:00:00' AND '2026-12-16 00:00:00'
    GROUP BY kreis, tag
)
SELECT if(toHour(a.soll_an, 'Europe/Berlin') * 60 + toMinute(a.soll_an, 'Europe/Berlin') BETWEEN s.auf AND s.unter, 'hell', 'dunkel') AS licht,
       count() AS halte, round(avg(a.verspaetung_s) / 60, 2) AS mittel_min, round(countIf(a.verspaetung_s < 360) / count(), 3) AS puenktlich
FROM ankunft AS a
INNER JOIN sonne AS s ON s.kreis = substring(a.ags, 1, 5) AND s.tag = a.tag
WHERE a.tag BETWEEN '2026-12-13' AND '2026-12-16' AND a.echtzeit = 1 AND a.status = 'gefahren'
GROUP BY licht
```

| Licht | Halte | Mittel (min) | Pünktlich |
|---|---|---|---|
| hell | 21.783.639 | 2,03 | 91,5 % |
| dunkel | 23.639.590 | 1,87 | 92,1 % |

**Tageskalender je Land** (4,0 s):

```sql
-- Tageskalender je Land: Tage mit und ohne Merkmal (hier Fahrplanwechsel und Schulferien)
WITH k AS (
    SELECT tag, land, groupArray(merkmal) AS merkmale
    FROM umwelt_kalender FINAL
    WHERE quelle = 'kalender' AND tag BETWEEN '2026-12-13' AND '2026-12-16'
    GROUP BY tag, land
)
SELECT a.tag, has(bund.merkmale, 'fahrplanwechsel') AS fahrplanwechsel, has(land.merkmale, 'schulferien') AS schulferien,
       count() AS halte, round(avg(a.verspaetung_s) / 60, 2) AS mittel_min, round(countIf(a.verspaetung_s < 360) / count(), 3) AS puenktlich
FROM ankunft AS a
LEFT JOIN k AS bund ON bund.tag = a.tag AND bund.land = '00'
LEFT JOIN k AS land ON land.tag = a.tag AND land.land = substring(a.ags, 1, 2)
WHERE a.tag BETWEEN '2026-12-13' AND '2026-12-16' AND a.echtzeit = 1 AND a.status = 'gefahren' AND a.ags != ''
GROUP BY a.tag, fahrplanwechsel, schulferien ORDER BY a.tag, schulferien
```

| Tag | Fahrplanwechsel | Schulferien | Halte | Mittel (min) | Pünktlich |
|---|---|---|---|---|---|
| 13.12. | ja | nein | 5.548.550 | 1,36 | 95,6 % |
| 14.12. | nein | nein | 13.226.471 | 2,06 | 91,0 % |
| 15.12. | nein | nein | 13.264.230 | 2,10 | 90,9 % |
| 16.12. | nein | nein | 13.383.978 | 1,93 | 92,0 % |

**Ereignis mit Ort (Spiele)** (2,0 s):

```sql
-- Ereignis mit Ort: Halte im Umkreis von 3 km um das Stadion, zwei Stunden vor dem Anstoß bis zwei Stunden nach dem Ende,
-- gegen dieselben Halte am selben Tag außerhalb dieser Zeit
WITH spiele AS (
    SELECT name, beginn - INTERVAL 2 HOUR AS von, ende + INTERVAL 2 HOUR AS bis, lat, lon
    FROM umwelt_ereignis FINAL
    WHERE quelle = 'openligadb' AND art = 'spiel' AND lat IS NOT NULL AND beginn >= '2026-12-13 00:00:00' AND beginn < '2026-12-14 00:00:00'
)
SELECT s.name, a.soll_an BETWEEN s.von AND s.bis AS um_das_spiel,
       count() AS halte, round(avg(a.verspaetung_s) / 60, 2) AS mittel_min, round(countIf(a.verspaetung_s < 360) / count(), 3) AS puenktlich
FROM ankunft AS a
CROSS JOIN spiele AS s
WHERE a.tag = '2026-12-13' AND a.echtzeit = 1 AND a.status = 'gefahren'
  AND abs(a.lat - s.lat) < 0.03 AND abs(a.lon - s.lon) < 0.05 AND geoDistance(a.lon, a.lat, s.lon, s.lat) < 3000
GROUP BY s.name, um_das_spiel ORDER BY s.name, um_das_spiel
```

Neun Spiele am 13.12.2026; Auszug:

| Spiel | um das Spiel | Halte | Mittel (min) | Pünktlich |
|---|---|---|---|---|
| SV Werder Bremen – Bayer 04 Leverkusen | nein | 14.809 | 1,64 | 96,1 % |
| SV Werder Bremen – Bayer 04 Leverkusen | ja | 6.785 | 4,12 | 81,6 % |
| TSG Hoffenheim – FC Bayern München | nein | 411 | 1,15 | 96,6 % |
| TSG Hoffenheim – FC Bayern München | ja | 264 | 2,86 | 77,7 % |
| VfL Bochum – 1. FC Heidenheim 1846 | nein | 8.507 | 1,42 | 95,2 % |
| VfL Bochum – 1. FC Heidenheim 1846 | ja | 5.022 | 1,49 | 95,2 % |

**Ereignis mit Gebiet (Streiks)** (2,8 s):

```sql
-- Ereignis mit Gebiet: je Streikabschnitt die Halte im Gebiet während des Streiks gegen dieselben Gebiete an den übrigen
-- Stunden der Tage; das Gebiet passt über die Präfixe des AGS (Land, Kreis, Gemeinde) und '00' für bundesweit
WITH streiks AS (
    SELECT kennung, gebiet, beginn, ende, name FROM umwelt_ereignis FINAL
    WHERE quelle = 'hand_streiks' AND beginn < '2026-12-17 00:00:00' AND ende > '2026-12-13 00:00:00'
)
SELECT s.name, s.gebiet, s.beginn, s.ende, a.soll_an >= s.beginn AND a.soll_an < s.ende AS im_streik,
       count() AS halte, countIf(a.status IN ('ausgefallen', 'ausgelassen')) AS ausfaelle,
       round(countIf(a.status = 'gefahren' AND a.verspaetung_s < 360) / countIf(a.status = 'gefahren'), 3) AS puenktlich
FROM (SELECT *, arrayJoin(['00', substring(ags, 1, 2), substring(ags, 1, 5), ags]) AS praefix FROM ankunft
      WHERE tag BETWEEN '2026-12-13' AND '2026-12-16' AND echtzeit = 1 AND ags != '') AS a
INNER JOIN streiks AS s ON s.gebiet = a.praefix
WHERE toDate(a.soll_an, 'Europe/Berlin') BETWEEN toDate(s.beginn, 'Europe/Berlin') AND toDate(s.ende, 'Europe/Berlin')
GROUP BY s.name, s.gebiet, s.beginn, s.ende, im_streik ORDER BY s.beginn, im_streik
```

| Abschnitt | im Streik | Halte | Ausfälle | Pünktlich |
|---|---|---|---|---|
| Saarbahn 11.12. 18:15 bis 14.12. 08:15 | nein | 65.456 | 92 | 88,3 % |
| Saarbahn 11.12. 18:15 bis 14.12. 08:15 | ja | 43.627 | 111 | 93,4 % |
| Saarbahn 15.12. 12:30 bis 16.12. 03:20 | nein | 121.009 | 225 | 89,6 % |
| Saarbahn 15.12. 12:30 bis 16.12. 03:20 | ja | 48.775 | 67 | 89,0 % |

**Profil je Gemeinde** (6,9 s):

```sql
-- Profil je Gemeinde: Pünktlichkeit nach Grad der Verstädterung (Destatis) und Deprivation (GISD-Quintil des RKI)
WITH p AS (
    SELECT gebiet AS ags, nullIf(anyIf(wert, quelle = 'destatis_gemeinden' AND merkmal = 'verstaedterung'), 0) AS verstaedterung,
           nullIf(anyIf(wert, quelle = 'rki_gisd' AND merkmal = 'gisd_quintil'), 0) AS gisd
    FROM umwelt_profil FINAL WHERE ebene = 'gemeinde' GROUP BY gebiet
)
SELECT p.verstaedterung, p.gisd, count() AS halte, round(avg(a.verspaetung_s) / 60, 2) AS mittel_min,
       round(countIf(a.verspaetung_s < 360) / count(), 3) AS puenktlich
FROM ankunft AS a INNER JOIN p ON p.ags = a.ags
WHERE a.tag BETWEEN '2026-12-13' AND '2026-12-16' AND a.echtzeit = 1 AND a.status = 'gefahren'
GROUP BY p.verstaedterung, p.gisd ORDER BY p.verstaedterung, p.gisd
```

Auszug (Verstädterung 1 = dicht besiedelt, GISD-Quintil 1 = geringe, 5 = hohe Deprivation):

| Verstädterung | GISD | Halte | Mittel (min) | Pünktlich |
|---|---|---|---|---|
| 1 | 1 | 9.048.224 | 1,98 | 92,0 % |
| 1 | 5 | 5.435.083 | 1,81 | 92,1 % |
| 3 | 1 | 945.376 | 2,28 | 90,3 % |
| 3 | 5 | 854.501 | 1,75 | 92,4 % |

`<RadolanZelleSQL>` ist `datenbank.RadolanZelleSQL` (Spalten `lat`, `lon` in Grad); ein Test prüft, dass er für
jeden Ort dieselbe Zelle liefert wie der Verarbeiter:

```sql
if((6370.04 * (1 + sin(radians(60))) / (1 + sin(radians(lat))) * cos(radians(lat)) * sin(radians(lon - 10)) + 523.4622) BETWEEN 0 AND 899.999 AND (-6370.04 * (1 + sin(radians(60))) / (1 + sin(radians(lat))) * cos(radians(lat)) * cos(radians(lon - 10)) + 4658.6447) BETWEEN 0 AND 899.999, toUInt32(floor(-6370.04 * (1 + sin(radians(60))) / (1 + sin(radians(lat))) * cos(radians(lat)) * cos(radians(lon - 10)) + 4658.6447)) * 900 + toUInt32(floor(6370.04 * (1 + sin(radians(60))) / (1 + sin(radians(lat))) * cos(radians(lat)) * sin(radians(lon - 10)) + 523.4622)), 4294967295)
```

## Zusammenhänge

Was Wetter, Spiele und Ferien mit der Pünktlichkeit machen (Paket `zusammenhang`). Der Verarbeiter rechnet mit `umwelt.aktiv`
einmal am Tag, sobald ein Tag abgeschlossen ist und seine Umweltdaten da sind; `GET /muster/zusammenhaenge` liest nur das
Ergebnis.

1. **Tageswerte** (`zusammenhang_tag`): je Frage, Verkehrsmittel, Ort (Kreis, bei Spielen Entfernung, Stadion und
   Haltestelle), Tageszeit, Art des Tages und Tag die Halte mit und ohne das Ereignis. Eine Abfrage je Frage und Tag mit zwei
   Threads und höchstens 1,5 GB, zusammen rund 0,9 MB am Tag. `zusammenhang_lauf` merkt sich je Tag, woraus er gerechnet ist: Fassung der Frage, Stand der
   Fakten, Fingerabdruck der Umweltdaten und der Zuordnung von Gemeinden zu Stationen. Ändert sich eines davon (`fakten-neu`, ein Nachtrag, ein berichtigter Messwert,
   ein verlegtes Spiel, eine andere Station), rechnet der Tag neu. Ein neuer Abruf mit denselben Werten ändert nichts. Zeilen
   einer älteren Fassung zählen nie, auch solange ihr Tag noch auf Umweltdaten wartet.
2. **Aussagen** (`zusammenhang_aussage`): eine je Frage und Verkehrsmittel, als JSON mit Zahl der Tage, Vergleich,
   Unsicherheit und Quellen. Mit 79 Tagen (11,6 Mio. Zeilen) dauert das auf dem Server rund 35 s.

Ein Tag wartet, bis seine Umweltdaten **vollständig** sind:

- Wetter: 300 Stationen für die Temperatur, 900 für Regen, 180 für Böen, die mindestens 155 von 192 Werten zwischen
  Mitternacht und 7 Uhr am nächsten Morgen gemeldet haben; beim Schnee 1.200 Stationen mit dem Wert des Tages. Die Zuordnung der
  Gemeinden (`umwelt_bezug`) umfasst ebenso viele Stationen
- Spiele: alle vier Wettbewerbe der Saison mit mindestens 200 Spielen je Liga im neuesten Abruf, und jedes Spiel des Tages ist
  beendet. Bleibt eines sieben Tage offen, zählt sein Stadion an dem Tag nicht. Ein Spiel gilt so, wie der neueste Abruf es nennt

Mehrere Abrufe desselben Messwerts: Es gilt der neueste.

Die ganze Geschichte entsteht nach dem Einschalten und nach einem Neuaufbau von selbst: je Tag sieben Abfragen von zwei bis
drei Sekunden (geschätzt aus gleichartigen Abfragen auf 15 Mio. Halten), für 80 Tage rund 25 Minuten.

| Frage | Mit Ereignis | Verglichen mit |
|---|---|---|
| `regen` | Stunden mit mindestens 1 mm an der nächsten Station, ohne Sturm und Frost; `staerke`: fünf Stufen ab dem ersten Tropfen | Stunden ohne Regen im selben Kreis |
| `sturm` | Böen ab 17,2 m/s (Windstärke 8) | Böen unter 10,8 m/s bei gleichem Regen |
| `frost` | unter 0 Grad | 3 bis 12 Grad bei gleichem Regen |
| `schnee` | mindestens 1 cm Schnee am Morgen | kein Schnee |
| `spiel` | bis 3 km um ein Stadion, zwei Stunden vor bis vier Stunden nach dem Anstoß; `stunde`: −4 bis 5, `entfernung`: 0 bis 8 km | dieselbe Haltestelle zur selben Stunde am selben Wochentag derselben vier Wochen; keiner der 8 km nahen Vereine spielt zu Hause. Schulferien und Feiertage nur unter sich |
| `ferien`, `feiertag` | Werktage in den Schulferien, Feiertage auf einem Werktag; ohne 24.12. bis 1.1. | Werktage mit Schule; `tageszeit`: je drei Stunden |

**Gleiches mit Gleichem.** Verglichen wird nur innerhalb einer Schicht: derselbe Ort, dieselbe Tageszeit (drei Stunden, bei
Spielen eine), dieselbe Art von Tag (Werktag mit Schule, in den Ferien, Samstag, Sonntag oder Feiertag) und derselbe
Abschnitt von vier Wochen, neu ab jedem Fahrplanwechsel. Je Schicht zählt der Unterschied im Anteil der Halte, die mehr als
`editor.toleranz_vorgabe` zu spät sind, gewichtet nach den Halten mit Ereignis.

**Unsicherheit.** Der 95-%-Bereich kommt aus 1.000 Ziehungen ganzer Tage mit Zurücklegen, bei Ferien und Feiertagen ganzer
Wochen. Die Zahl der Halte macht ihn nicht enger.

**Ausgeliefert wird eine Aussage nur, wenn alles zutrifft:**

- mindestens fünf Tage mit Ereignis und zehn Vergleichstage in jeder Hälfte des Zeitraums, zusammen 20 Vergleichstage und 20
  Haltestellen. Ein Tag zählt, wenn er mindestens ein Zehntel des Mittels beiträgt
- der Bereich schließt die Null aus, und die erste Hälfte besteht nach Benjamini-Hochberg (5 %) unter allen geprüften Fragen
- die zweite Hälfte bestätigt sie: gleiche Richtung, Bereich ohne Null. Geteilt wird am mittleren Tag mit Ereignis
- der Anteil der Halte mit Echtzeit unterscheidet sich um höchstens fünf Prozentpunkte
- jede Quelle steht mit `oeffentlich = 1` in `umwelt_quelle`; die Daten des RKI bleiben damit draußen

Die übrigen stehen mit dem Grund im Log („Zusammenhänge gerechnet“, `verworfen`) und in `zusammenhang_aussage.verworfen`. Ein
Teil (`teile`) fehlt, wenn er weniger als fünf Tage mit Ereignis oder 20 Vergleichstage hat.

Nicht dabei: Streiks. Die Feeds sagen nicht, ob eine Fahrt ohne Echtzeit ausfiel; bei der Saarbahn haben
im Streik 49 statt 71 % der Halte Echtzeit, und zu den übrigen Streiks der Tabelle gibt es weniger als fünf Tage.
Zeitumstellung, Fahrplanwechsel und Zahltag gibt es zu selten.

Eine Seite schreibt „bei Regen“, nicht „wegen Regen“, und nennt `quellen`.

## Rückweg

`docker compose down` stoppt den Sammler. Die Rohdaten unter `FS_DATEN` bleiben vollständig erhalten.

### Strecke je Gattung in der Sicht „Zahlen“

`GET /muster/zahlen?tag=` nennt je Gattung (`gattungen[]`, dieselben Gattungen und derselbe Tag wie bisher) zusätzlich:

| Feld | Bedeutung |
|---|---|
| `km_geplant` | Summe der geplanten Länge aller Fahrten des Tages, auch ausgefallener |
| `km_gefahren` | ohne ganz ausgefallene Fahrten; teilweise ausgefallene nach dem Anteil ihrer bedienten Halte |
| `fahrt_km_mittel`, `fahrt_km_median` | Länge einer Fahrt |
| `halt_abstand_km` | mittlerer Abstand aufeinanderfolgender Halte (`km_geplant` / (Halte − Fahrten)) |
| `tempo_kmh` | Reisegeschwindigkeit laut Plan: `km_geplant` / Fahrzeit laut Plan (erste Abfahrt bis letzte Ankunft) |
| `km_weg_anteil` | Prozent der Kilometer, die entlang Gleis oder Straße gemessen sind; der Rest ist Luftlinie |
| `fahrten_mit_strecke` | Fahrten, deren Länge bekannt ist (der aktuelle Fahrplan kennt die trip_id); nur sie zählen in den km-Feldern |

Dazu `laengen_stufen` (alle Gattungen, Grenzen `editor.zahlen_strecke_stufen_km`, Vorgabe 5, 20, 50, 150 km; eine Grenze
gehört zur Stufe darüber): `von_km`, `bis_km` (null: offen), `fahrten`, `halte`, `mit_echtzeit`, `puenktlichkeit`
(Halte mit Echtzeit höchstens Toleranz spät, wie bei den Gattungen). Und `drittel` (anfang, mitte, ende nach der
Position des Halts gegen die Zahl der Halte der Fahrt): `mit_echtzeit`, `puenktlichkeit`, `mittel` (Minuten).

- Länge einer Fahrt: je Paar aufeinanderfolgender Stationen die Meter aus der Streckendatei der Gleise
  (`auskunft.karte_strecken_datei`), sonst aus der der Straßen (`karte_strassen_datei`), sonst die Luftlinie zwischen den
  Halten. Die Auskunft rechnet das einmal je Fahrplanversion und Stand der Dateien im Hintergrund, sobald die Zahlen danach
  fragen (Log „Längen der Fahrten gerechnet“): 3,6 Mio. Fahrten mit 72,7 Mio. Paaren in 3,1 s auf 16 Threads, 55 MiB
  mehr Heap. Bis dahin fehlen die km-Felder (`null`, `laengen_stufen` leer) und die Antwort wird nicht gemerkt; die
  nächste Anfrage nach ein paar Sekunden hat sie. Laden des Fahrplans und Start werden nicht langsamer.
- shapes.txt und `shape_dist_traveled` zeichnet der Verarbeiter nicht auf (`gtfs_verlaufpunkt` hält nur Punkte, für
  Quellen mit `verlaeufe = true`); die DELFI-Verläufe folgen bei Zügen ohnehin nur den Halten.
- Abdeckung auf der Aufnahme (Fahrplan vom Dezember 2026): 98,5 % der Paare haben einen Weg; nach Kilometern Zug 98,1 %,
  S-Bahn 99,4 %, Straßenbahn 99,0 %, U-Bahn 96,3 %, Bus 86,5 %, Fernbus 38 %, Fähre 0 %. Fehler der Luftlinie, wo beides
  bekannt ist (Weg / Luftlinie über dieselben Halte, Median, 10 bis 90 %): Zug 1,091 (1,030 bis 1,191), S-Bahn 1,047,
  Straßenbahn 1,042, U-Bahn 1,041, Bus 1,118 (1,055 bis 1,233); die Luftlinie unterschätzt also um 4 bis 11 %.
- Probe: ICE 25 Hamburg Dammtor → München Hbf 778,9 km auf den Gleisen (bekannt rund 780 km), Luftlinie über die Halte
  682,0 km, direkt 612,7 km.
- Kosten der Antwort für einen Tag (zweiter Stapel, 15./16.12.2026, zwei Threads): Fahrten des Tages 1,1 s in ClickHouse
  (819.000 Zeilen), Rechnung in Go 0,7 s, Drittel 1,6 s. Abgeschlossene Tage bleiben eine Stunde im Speicher.
  Der Faktenschreiber und die nächtlichen Läufe ändern sich nicht.

### Sicht „Zahlen“ und Zusammenhänge aus verdichteten Tabellen (seit 19.11.2026)

Anlass: Die Sicht „Zahlen“ zeigte „Das Laden dauert gerade etwas“, „Zahlen des Tages“ endete mit Fehler. Der Verlauf über
`editor.zahlen_tage` (60) Tage zählte die Fahrten je Tag exakt (`uniqExact(fahrt)`) über die ganze Tabelle `ankunft`
(651 Mio. Zeilen) und überschritt `editor.max_speicher` (2 GiB): ClickHouse meldete `MEMORY_LIMIT_EXCEEDED` (Code 241)
nach 14 s, in `system.query_log` am 17. und 19.11.2026 mehrfach. „Zusammenhänge“ las für jede Gruppe alle Zeilen (6 bis
13 s je Abfrage, fünf Abfragen nacheinander).

- Der Verlauf liest `ankunft_tag`; die Fahrten stehen dort einzeln, weil sie sich aus `ankunft_linie` nicht ableiten
  lassen (eine Fahrt gehört zu vielen Stunden). Die Zählwerte haben dieselben Namen wie in `ankunft_linie`, deshalb gelten
  die Ausdrücke aus `verzeichnis.toml` unverändert.
- Zusammenhänge liest `ankunft_linie` (18 Mio. statt 651 Mio. Zeilen). Die Pünktlichkeit kommt aus der Verteilung je
  Minute; die Toleranz zählt in ganzen Minuten (`editor.toleranz_vorgabe`, höchstens 60). Gemessen über 60 Tage: 0,1 bis
  0,2 s je Abfrage, Ergebnisse gegen die Abfrage über `ankunft` an zwei Tagen verglichen und gleich.
- Mit `editor.verdichten = false` laufen beide Sichten wie bisher über `ankunft`; dieser Weg braucht für 60 Tage mehr
  Speicher, als die Vorgabe erlaubt.
- Beim ersten Start nach dem Ausrollen baut der Faktenschreiber `ankunft_tag` für alle vorhandenen Tage nach (Log
  „Faktentabelle verdichtet“ mit `nachgeholt`). Die Runde für den heutigen Tag folgt danach.
- Rückweg: Dienste auf das vorige Image zurücksetzen. `ankunft_tag` stört die ältere Fassung nicht; sie liest die Tabelle nicht.
- Seit dem 25.12.2026 liest „Zahlen“ auch Gattungen, Stufen, Umfang und Drittel der Fahrt aus den verdichteten Tabellen
  (`ankunft_linie`, `ankunft_tag`, `ankunft_bahnhof`, `ankunft_drittel` mit drei Zeilen je Tag). Über `ankunft` gehen nur noch
  die Fahrten mit ihrer Länge, die größte Verspätung und die Ausreißer je Quelle. Die Abfragen eines Tages brauchen am Server
  nacheinander 1,0 statt 7 bis 8 s und laufen nebeneinander. Verspätungen über 9 Stunden speichert die Auskunft als
  32.767 Sekunden; dieser Wert zählt nicht mehr als größte Verspätung.
- **Gleiswechsel** liest `gleis_tag`: je Tag, Station und Stunde die Halte mit Gleisangabe und die mit anderem Gleis. Fehlt ein
  Tag noch, rechnet die Antwort mit den Angaben je Halt. Die letzten Stunden (`stunden`) rechnet sie immer so. Eine gemerkte Antwort gilt höchstens eine Stunde
  und nur, bis sich ein Tag ihres Zeitraums neu füllt.
- **Nachfüllen** (`datenbank.FuelleNach`): Die Auskunft, die Fakten schreibt, hält `ankunft_drittel` und `gleis_tag` alle
  10 Minuten auf dem Stand. Ein Tag entsteht neu, wenn `ankunft_drittel` andere Summen hat als `ankunft_tag` (auch nach einem
  Rückweg auf eine Version, die die Tabelle nicht kennt) oder wenn sich der Inhalt von `iris_plan` oder `iris_aenderung` geändert
  hat: die letzten drei Tage bei jedem Lauf, alle übrigen einmal am Tag. Bis dahin rechnet „Zahlen“ den Tag über `ankunft`.
- Nach dem ersten Ausrollen fehlen alle Tage. Das Nachfüllen beginnt, wenn die erste Runde der laufenden Fakten steht (spätestens
  nach 15 Minuten), baut einen Tag nach dem anderen auf einem Kern und pausiert nach jedem so lang, wie er brauchte. Am
  25.12.2026 dauerte ein Tag mit 15 Mio. Halten am Server 4,7 s für die Drittel (308 MB) und 1,8 s für die Gleise (580 MB). Bei
  80 Tagen sind das 9 Minuten Rechenzeit, mit den Pausen rund 18. Log am Ende: „Drittel der Fahrt und Gleiswechsel
  nachgefüllt“. Die Zusammenhänge im Verarbeiter warten darauf, höchstens 45 Minuten.
