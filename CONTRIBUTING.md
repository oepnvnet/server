# Zu oepnv.net beitragen

Schön, dass du mitmachen möchtest. Diese Seite beschreibt den Weg vom Einfall zum Pull Request.
Issues und Pull Requests auf Deutsch oder Englisch sind gleichermaßen willkommen.

## Bevor du anfängst

- Kleine Korrekturen (Tippfehler, klare Fehler, fehlende Tests) kannst du direkt als Pull Request senden.
- Bei größeren Änderungen eröffne zuerst ein Issue oder eine [Diskussion](https://github.com/oepnvnet/server/discussions).
  Dort klären wir Richtung und Zuschnitt, bevor du Arbeit hineinsteckst.
- Sicherheitslücken gehören nicht in ein öffentliches Issue. Der Weg steht in [SECURITY.md](SECURITY.md).
- Es gilt der [Verhaltenskodex](CODE_OF_CONDUCT.md).

## Entwicklungsumgebung

Voraussetzung ist Go 1.26 oder neuer.

```bash
git clone https://github.com/<dein-konto>/server.git
cd server
go build ./...
go vet ./...
gofmt -l .
go test -race ./...
```

`gofmt -l .` gibt nichts aus, wenn alles formatiert ist. Die CI führt dieselben Prüfungen aus.

`go test -race` braucht cgo: einen C-Compiler und die zlib-Entwicklungsdateien (Debian und Ubuntu:
`sudo apt install gcc zlib1g-dev pkg-config`). Ohne beides lässt sich `go test ./...` ohne `-race` ausführen; die CI prüft mit `-race`.

### Tests gegen ein echtes ClickHouse

Einige Tests laufen gegen eine Datenbank und überspringen sich, solange `FS_TEST_CLICKHOUSE` fehlt.

```bash
docker run -d --name fs-clickhouse -p 9000:9000 \
  -e CLICKHOUSE_USER=fahrtenschreiber -e CLICKHOUSE_PASSWORD=nur-fuer-tests \
  -e CLICKHOUSE_DEFAULT_ACCESS_MANAGEMENT=1 clickhouse/clickhouse-server:25.8
FS_TEST_CLICKHOUSE=localhost:9000 FS_TEST_CLICKHOUSE_PASSWORT=nur-fuer-tests go test ./...
```

Die ganze Kette (Rohspeicher, Verarbeiter, ClickHouse, Auskunft) prüft ein Test mit aufgezeichneten Antworten aus
`internal/e2e/testdata`. Er braucht dasselbe ClickHouse und das Build-Tag `e2e`; die CI führt ihn nachts und bei
Änderungen am Go-Code aus (Workflow E2E):

```bash
FS_TEST_CLICKHOUSE=localhost:9000 FS_TEST_CLICKHOUSE_PASSWORT=nur-fuer-tests go test -tags e2e ./internal/e2e/...
```

Tests mit weiteren Voraussetzungen (Netz, große Dateien) nennen ihre Umgebungsvariable im Kommentar am Anfang.

## Aufbau des Codes

| Ordner | Inhalt |
|---|---|
| `cmd/fahrtenschreiber` | Programm mit allen Befehlen |
| `cmd/oepnv` | Kommandozeile für die öffentliche API; Befehle und Hilfe entstehen aus `internal/api/vertrag` |
| `internal/einstellungen` | Einstellungen: Typen, Vorgaben, Prüfung mit verständlichen Meldungen |
| `internal/sammler`, `internal/abruf`, `internal/quellen` | Abruf der Datenquellen |
| `internal/verarbeitung` | Parser und Schreiben nach ClickHouse |
| `internal/rekonstruktion` | Reisen rekonstruieren |
| `internal/oberflaeche` | liefert die gebaute Oberfläche aus [oepnvnet/frontend](https://github.com/oepnvnet/frontend) aus |
| `internal/abfrage` | Schnittstellen für Erkunden, Abfrage-Editor, Muster und Teilen |
| `internal/api`, `internal/api/vertrag` | öffentliche API unter `/api/v1`: Antworten und Grenzen; Beschreibung der Endpunkte |
| `deploy` | Docker, Compose, Beispielkonfiguration, Wächter |
| `docs` | Betrieb, Entscheidungen, Entwürfe, Recherche |

Der bestehende Code verwendet deutsche Bezeichner und deutsche Kommentare. Passe dich in einem Paket dem
umliegenden Code an.

## Regeln für Änderungen

1. **Einstellungen statt feste Werte.** Schwellen, Zeiträume, Grenzen, Intervalle, Adressen und Listen von Mustern
   stehen als Einstellung mit Vorgabe in `internal/einstellungen` (Typ in `typen.go`, Vorgabe in `vorgaben.go`,
   Prüfung in `pruefen.go`) und in `deploy/fahrtenschreiber.beispiel.toml` mit einer Erklärung.
2. **Verständliche Fehlermeldungen.** Eine Meldung nennt die Ursache und den nächsten Schritt, etwa
   „`abruf.nutzeragent` ist leer. Einen Namen mit Kontaktadresse angeben, …“. Meldungen sind deutsch mit echten Umlauten.
3. **Tests.** Jede Änderung am Verhalten bringt Tests mit, auch mit anderen Werten als der Vorgabe.
4. **Keine Geheimnisse und keine echten Daten.** Zugangsdaten, Tokens, Mailadressen und Server im Code, in Tests
   und in der Dokumentation sind Platzhalter (`example.org`, `203.0.113.7`). Testdaten sind klein und aus Quellen,
   deren Lizenz die Weitergabe erlaubt.
5. **Dokumentation.** Neue Befehle, Einstellungen und Verhalten gehören in `docs/betrieb.md`, Entscheidungen mit
   Begründung in `docs/entscheidungen.md`, Änderungen für Nutzer in `CHANGELOG.md` unter „Unveröffentlicht“.
6. **Kleine Pull Requests.** Ein Pull Request löst eine Sache. Das erleichtert die Durchsicht.

## Pull Request senden

1. Forke das Repository und lege einen Zweig an, etwa `fix/gleiswechsel-ohne-gleis`.
2. Committe mit Signatur: `git commit -s`. Die Zeile `Signed-off-by: Name <mail>` bestätigt das
   [Developer Certificate of Origin](https://developercertificate.org/): Du darfst den Beitrag unter der Lizenz
   des Projekts (AGPL-3.0) einreichen.
3. Schreibe eine Commit-Nachricht, die erklärt, was sich ändert und warum.
4. Öffne den Pull Request gegen `main` und fülle die Vorlage aus. Die CI muss grün sein.
5. Maintainer prüfen den Beitrag und melden sich mit Rückfragen oder Änderungswünschen. Beim Merge vergibt die
   CI die Versionsnummer (nächster Abschnitt).

## Version und Tag beim Merge

GitHub vergibt die Version, sobald ein Pull Request nach `main` gemergt ist (`.github/workflows/release.yml`).
Pull Requests ändern `VERSION` und `internal/version/version.go` nicht, damit gleichzeitige Pull Requests nicht an
diesen Dateien kollidieren.

- **Stufe:** Sie kommt aus den Labels des Pull Requests, die ein Maintainer setzt. `major` hebt die erste Stelle an
  (`0.4.2` wird `1.0.0`), `minor` die zweite (`0.4.2` wird `0.5.0`), `patch` die dritte (`0.4.2` wird `0.4.3`).
  Trägt ein Pull Request mehrere dieser Labels, gilt das höchste. Ohne eines gilt `patch`. Als Faustregel:
  `major` für Brüche in Konfiguration, Datenformat oder API, `minor` für neue Funktionen, `patch` für Korrekturen.
- **Ablauf:** Der Lauf startet beim Push des Merge-Commits nach `main`, liest die Labels des zugehörigen Pull Requests (sie stehen vor dem Merge) und nimmt die höchste Version unter den Tags `v*` (ohne Tag die Datei `VERSION`), rechnet mit
  `bin/next-version` und trägt das Ergebnis mit `bin/set-version` ein: in `VERSION`, in die Konstante in
  `internal/version/version.go` und in `README.md`, `CHANGELOG.md` und `docs/betrieb.md`. Dann entstehen ein Commit
  (`Version X.Y.Z (Pull Request #N)`, mit `[skip ci]`) und das annotierte Tag `vX.Y.Z`. Die Läufe warten aufeinander.
  Der Push nach `main` läuft über einen Deploy-Key (Secret `RELEASE_DEPLOY_KEY`), der im Regelsatz „main“ als Ausnahme steht.
  Dafür muss die Organisation `oepnvnet` Deploy-Keys erlauben.
- **Hinweise „seit Version“:** Wo die Nummer im Text steht (Changelog, Dokumentation), schreibst du im Pull Request
  den Platzhalter `@@VERSION@@`, zum Beispiel „seit Version @@VERSION@@“. Der Lauf ersetzt ihn beim Merge.
- **Changelog:** Einträge stehen unter „Unveröffentlicht“. Beim Merge entsteht darunter der Abschnitt
  `## X.Y.Z (Datum)` mit diesen Einträgen, und „Unveröffentlicht“ ist wieder leer.
- **Tests:** `internal/version/skripte_test.go` prüft die Rechnung und das Eintragen, auch mit anderen Werten als der
  aktuellen Version. Er prüft außerdem, dass `VERSION` und die Konstante übereinstimmen.

## Lizenz deiner Beiträge

Mit deinem Beitrag stimmst du zu, dass er unter der GNU Affero General Public License, Version 3 steht, zusammen
mit der zusätzlichen Bedingung in [NOTICE](NOTICE). Dein Urheberrecht bleibt bei dir.

## Betreiber einer eigenen Instanz

Wenn du oepnv.net öffentlich betreibst, trage die Instanz in [INSTANCES.md](INSTANCES.md) ein (Pull Request mit einer
Tabellenzeile). Die Pflicht zum Hinweis „Betrieben mit oepnv.net“ steht in [NOTICE](NOTICE).
