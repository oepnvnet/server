#!/usr/bin/env bash
# Die ganze Geschichte aus dem Rohspeicher in einer zweiten Datenbank aufbauen, neben der laufenden, und dann tauschen.
#
#   sudo bash /opt/oepnv-zweit/repo/deploy/zweit/neuaufbau.sh <Befehl>
#
#   beginnen     Datenbank fahrtenschreiber_neu anlegen und den Verarbeiter dafür starten (alle Quellen ab ihrem ersten Tag)
#   stand        wie weit Quellen und Fakten sind, Speicher und Platte
#   plan         mit welchem Fahrplan jeder Tag gerechnet wird
#   fakten       Fakten aller abgeschlossenen Tage schreiben und prüfen, jeden Tag mit dem Fahrplan, der damals galt. Hält
#                den Verarbeiter so lange an. Nach einem Abbruch erneut aufrufen: gute Tage bleiben, schlechte entstehen neu
#   pruefen      jeden geschriebenen Tag prüfen (leer, unvollständig, falscher Fahrplan, verdichtete Tabellen)
#   vergleich    Fakten je Tag in beiden Datenbanken
#   tauschen     Quellen aufholen, letzte Tage schreiben, prüfen, dann die Datenbanken umbenennen und den Stapel mit der
#                neuen starten. Die öffentliche Seite steht dabei kurz. Wird sie nicht bereit, gilt von selbst der Stand davor
#   zurueck      wieder die alte Datenbank einsetzen (fahrtenschreiber_alt)
#   reparieren   nach einem hart abgebrochenen Tausch (Neustart der VM) den Stand davor herstellen
#   abbrechen    den Neuaufbau verwerfen: Dienste entfernen, fahrtenschreiber_neu löschen (nur mit --ja)
#
# Die laufenden Dienste merken bis „tauschen“ nichts außer der Last. Grenzen: NEU_VERARBEITER_CPUS (5), _SPEICHER (8g),
# _GOMEMLIMIT (6500MiB), NEU_AUSKUNFT_SPEICHER (4608m), NEU_AUSKUNFT_GOMEMLIMIT (3500MiB) in der Umgebung.
set -euo pipefail
cd "$(dirname "$(readlink -f "$0")")"
# shellcheck disable=SC1091
. ./lib.sh

: "${NEU_AB:=2026-10-06}"          # erster Tag der Fakten
: "${NEU_OFFEN_TAGE:=4}"           # so viele jüngste Tage schreibt erst „tauschen“ (ein Tag schließt nach zwei bis drei Tagen)
: "${NEU_STILLSTAND:=2700}"        # Sekunden ohne Fortschritt, bevor ein Schritt aufgibt
: "${NEU_WARTEN:=240}"             # Sekunden, bis die öffentliche Seite nach dem Tausch bereit sein muss
: "${NEU_WARTEN_QUELLEN:=900}"     # Sekunden, bis der Verarbeiter danach jede Quelle einmal zu Ende gelesen haben muss (die Seite läuft schon)
: "${NEU_PUFFER:=6}"               # Stunden nach der längsten Fahrt eines Tages, bis auch ihre letzten Meldungen da sind
: "${NEU_TAKT_ENDE:=5m}"           # Takt des Faktenschreibers vor dem Tausch: zwischen zwei Runden ist Ruhe zum Anhalten
: "${NEU_SCHREIBEN:=7200}"         # so viele Sekunden dürfen die letzten Tage vor dem Tausch höchstens brauchen, je Versuch
: "${NEU_MINDESTENS_PROZENT:=25}"  # ein Tag mit weniger Zeilen als dieser Anteil des mittleren Tages gilt als unvollständig
: "${NEU_PLATTE_GB:=100}"          # so viel muss auf der Datenplatte frei sein
: "${NEU_FAHRPLAN:=delfi_original_gtfs}" # auskunft.fahrplan_quelle
: "${NEU_FRISCH=delfi_original_rt iris vbb_rt vbn_rt}" # diese Quellen müssen vor dem Schreiben bis jetzt verarbeitet sein
LAUFEND=fahrtenschreiber NEU=fahrtenschreiber_neu ALT=fahrtenschreiber_alt
export NEU_DATENBANK=$NEU
ORDNER="$ZWEIT_DATEN/neuaufbau"
OFFENER_TAUSCH="$ORDNER/tausch.offen" # steht da, solange ein Tausch läuft: die Angaben von umstellen
DIENSTE="verarbeiter auskunft"
# Alle verdichteten Tabellen (datenbank.Verdichtungen): Jede zählt je Tag dieselben Halte wie ankunft. gleis_tag prüft
# schlechte_gleise für sich. TestNeuaufbauPrueftJedeTabelle hält beides vollständig.
VERDICHTET="ankunft_tag ankunft_drittel ankunft_linie ankunft_bahnhof"
NOTWEG="Bis dahin die Seite des bisherigen Stapels: sudo docker start deploy-auskunft-1; sobald curl -s 127.0.0.1:8082/health bereit meldet (einige Minuten), sudo systemctl stop oepnv-proxy-eingang"

dcn() {
  local abbild=()
  [ -r "$ZWEIT_ABBILD" ] && abbild=(--env-file "$ZWEIT_ABBILD")
  docker compose --project-directory "$ZWEIT_REPO/deploy/zweit" -f "$ZWEIT_REPO/deploy/zweit/neuaufbau.yml" \
    --env-file "$ZWEIT_ENV" "${abbild[@]}" "$@"
}

# ch: SQL von der Standardeingabe, Ausgabe mit Tabulatoren. Das Kennwort bleibt im Container.
ch() {
  # shellcheck disable=SC2016
  docker exec -i "$(dc ps -q clickhouse)" sh -c 'clickhouse-client --user fahrtenschreiber --password "$CLICKHOUSE_PASSWORT" --max_threads 2 -mn --format TSV'
}
frage() { printf '%s' "$1" | ch; }
# gibt_db NAME: endet mit Fehler, wenn ClickHouse nicht antwortet; „weiß nicht“ darf nie als „gibt es nicht“ gelten
gibt_db() {
  local n
  n=$(frage "SELECT count() FROM system.databases WHERE name = '$1'") || n="keine Antwort"
  case "$n" in 1) return 0 ;; 0) return 1 ;; *) fehler "ClickHouse sagt nicht, ob es $1 gibt ($n)." ;; esac
}

ordner() {
  install -d -m 755 "$ORDNER"
  install -d -m 755 -o 65532 -g 65532 "$ORDNER/verarbeiter" "$ORDNER/tage"
}

# quellen_offen ZIEL GELESEN [ERWARTET [FRISCH]]: Quellen aus /health des Verarbeiters (Standardeingabe), die nicht bis ZIEL gelesen
# sind; GELESEN sind Zeilen „Quelle<Tab>Unixzeit“ aus verarbeitung_stand. Eine Quelle gilt als gelesen, wenn ihr gespeicherter
# Stand nach ZIEL liegt, oder, falls sie nicht in FRISCH steht, wenn der Verarbeiter nach ZIEL (und in den letzten zehn Minuten)
# ohne Fehler am Ende ihrer Rohdaten war und nichts mehr wartet. Endet mit Fehler, wenn die Antwort unvollständig ist
quellen_offen() {
  python3 -c '
import datetime, json, sys, time
ziel, erwartet, frisch = int(sys.argv[1]), sys.argv[3].split(), sys.argv[4].split()
gelesen = dict(z.split("\t") for z in sys.argv[2].splitlines())
quellen = json.load(sys.stdin)["quellen"]
if not quellen:
    print("der Verarbeiter kennt noch keine Quelle")
for name in sorted(set(quellen) | set(erwartet) | set(frisch)):
    bis = int(gelesen.get(name, 0))
    q = quellen.get(name)
    ende = datetime.datetime.fromisoformat(q["geprueft"].replace("Z", "+00:00")).timestamp() if q else 0
    am_ende = q is not None and int(q["rueckstand"]) == 0 and ende >= max(ziel, time.time() - 600)
    if bis >= ziel or (name not in frisch and am_ende and (bis > 0 or name not in erwartet)):
        continue
    print(name, "bis", time.strftime("%d.%m. %H:%M UTC", time.gmtime(bis)) if bis > 0 else "noch nicht begonnen")
' "$1" "$2" "${3:-}" "${4:-}" 2>/dev/null
}

# gesundheit PORT: /health des Verarbeiters, nur wenn er mit 200 antwortet. Bei 503 hat eine Quelle einen Fehler oder steht, dann
# sagt auch der Rückstand nichts; er zählt, was beim letzten Lesen wartete
gesundheit() {
  local antwort
  antwort=$(curl -sS --max-time 20 -w '\n%{http_code}' "http://127.0.0.1:$1/health" 2>/dev/null) || { echo "Verarbeiter antwortet nicht"; return 1; }
  if [ "${antwort##*$'\n'}" != 200 ]; then
    echo "Verarbeiter meldet: $(printf '%s' "${antwort%$'\n'*}" | python3 -c 'import json, sys; print("; ".join(json.load(sys.stdin)["probleme"])[:300])' 2>/dev/null || echo "Fehler ${antwort##*$'\n'}")"
    return 1
  fi
  printf '%s' "${antwort%$'\n'*}"
}

# rueckstand ZIEL: Quellen, die der Verarbeiter des Neuaufbaus noch nicht bis ZIEL (Unixzeit) gelesen und gespeichert hat. Leer
# heißt aufgeholt; gelingt die Prüfung selbst nicht, steht das da.
rueckstand() {
  local gesund erwartet gelesen aus
  gesund=$(gesundheit "${NEU_PORT_VERARBEITER:-18291}") || { echo "$gesund"; return 0; }
  erwartet=$(frage "SELECT DISTINCT quelle FROM $LAUFEND.verarbeitung_stand") || { echo "ClickHouse antwortet nicht"; return 0; }
  gelesen=$(frage "SELECT quelle, toUnixTimestamp(max(letzte_zeit)) FROM $NEU.verarbeitung_stand GROUP BY quelle") || { echo "ClickHouse antwortet nicht"; return 0; }
  [ -n "$erwartet" ] || { echo "$LAUFEND nennt keine Quellen"; return 0; }
  aus=$(printf '%s' "$gesund" | quellen_offen "$1" "$gelesen" "$erwartet" "$NEU_FRISCH") || { echo "Verarbeiter antwortet unverständlich"; return 0; }
  printf '%s' "$aus"
}

# warte_aufgeholt ZIEL HOECHSTENS: wartet, bis rueckstand ZIEL leer ist
warte_aufgeholt() {
  local rest ende=$(($(date +%s) + $2))
  while rest=$(rueckstand "$1") || rest="Prüfung misslungen"; [ -n "$rest" ]; do
    [ "$(date +%s)" -lt "$ende" ] || fehler "Nicht aufgeholt: $(printf '%s' "$rest" | paste -sd, | sed 's/,/, /g')"
    sleep 10
  done
}

# laengste_fahrt: Sekunden vom Beginn des Betriebstags bis zur spätesten Ankunft irgendeiner Fahrt, über alle Fahrpläne (Fernbusse
# von DELFI: 68:55 Stunden)
laengste_fahrt() {
  local s
  s=$(frage "SELECT toInt64(ifNull(max(greatest(ifNull(an_sek, 0), ifNull(ab_sek, 0))), 0)) FROM $NEU.gtfs_fahrtinhalt WHERE quelle = '$NEU_FAHRPLAN'")
  [[ "$s" =~ ^[0-9]+$ ]] && [ "$s" -gt 0 ] || fehler "In $NEU stehen keine Fahrten von $NEU_FAHRPLAN."
  echo "$s"
}

# ende_von TAG LAENGSTE: Unixzeit, zu der alle Fahrten des Betriebstags vorbei und ihre letzten Meldungen da sind. Ein Betriebstag
# beginnt zwölf Stunden vor dem Mittag (Ortszeit), auch bei Zeitumstellung
ende_von() { echo $(($(TZ=Europe/Berlin date -d "$1 12:00" +%s) - 43200 + $2 + NEU_PUFFER * 3600)); }

# plan VON BIS: je Tag Abrufdatum und Version des Fahrplans, der ihn rechnet: der jüngste, der an dem Tag schon vorlag und
# ihn abdeckt (Kalender), sonst der früheste danach. Ohne passenden bleiben beide leer. auskunft.fahrplan_stand wählt über
# das Abrufdatum, darum zählt je Datum nur die letzte Version.
plan_tage() {
  frage "WITH g AS (SELECT toDate(abgerufen) AS geholt, argMax(version, abgerufen) AS version FROM $NEU.gtfs_version FINAL WHERE quelle = '$NEU_FAHRPLAN' GROUP BY geholt),
      k AS (SELECT version, min(von) AS von, max(bis) AS bis FROM
        (SELECT version, von, bis FROM $NEU.gtfs_kalender WHERE quelle = '$NEU_FAHRPLAN'
         UNION ALL SELECT version, datum, datum FROM $NEU.gtfs_kalender_ausnahme WHERE quelle = '$NEU_FAHRPLAN' AND art = 1) GROUP BY version),
      f AS (SELECT 1 AS e, g.version AS version, g.geholt AS geholt, k.von AS von, k.bis AS bis FROM g INNER JOIN k ON k.version = g.version)
    SELECT t.tag, if(countIf(von <= t.tag AND t.tag <= bis) = 0, '', toString(argMaxIf(geholt, rang, von <= t.tag AND t.tag <= bis))),
      argMaxIf(version, rang, von <= t.tag AND t.tag <= bis)
    FROM (SELECT t.tag AS tag, f.version AS version, f.geholt AS geholt, f.von AS von, f.bis AS bis, (f.geholt <= t.tag, if(f.geholt <= t.tag, 1, -1) * toInt32(f.geholt)) AS rang
      FROM (SELECT 1 AS e, toDate('$1') + number AS tag FROM numbers(greatest(0, dateDiff('day', toDate('$1'), toDate('$2')) + 1))) AS t LEFT JOIN f ON f.e = t.e) AS t
    GROUP BY t.tag ORDER BY t.tag"
}

# plan_sicher VON BIS: wie plan_tage; bricht ab, wenn kein Fahrplan einen der Tage abdeckt
plan_sicher() {
  local p ohne
  p=$(plan_tage "$1" "$2")
  [ -n "$p" ] || fehler "In $NEU liegt kein Fahrplan von $NEU_FAHRPLAN."
  ohne=$(printf '%s\n' "$p" | awk -F'\t' '$2 == "" {print $1}' | paste -sd' ')
  [ -z "$ohne" ] || fehler "Kein Fahrplan deckt diese Tage ab: $ohne. NEU_AB auf den ersten abgedeckten Tag setzen oder den fehlenden Fahrplan nachholen."
  printf '%s\n' "$p"
}

GRUND_GLEISE="Gleiswechsel je Tag fehlen oder weichen ab (gleis_tag)"

# runde_vorbei: Rückgabe 0, wenn der Faktenschreiber zwischen zwei Runden wartet. Eine Runde nimmt die Tage der Reihe nach und endet
# mit den vorläufigen Zeilen des laufenden Tags (Faktenschreiber.zeigeTag, TestNeuaufbauErkenntDieRunde)
runde_vorbei() {
  local letzte tag zeit
  letzte=$(docker logs --tail 300 oepnv-zweit-neu-auskunft-1 2>&1 | grep -E '"msg":"(Vorläufige Fakten|Faktentabelle) geschrieben"' | tail -1) || return 1
  tag=$(printf '%s' "$letzte" | sed -n 's/.*"tag":"\([0-9-]*\)".*/\1/p') zeit=$(printf '%s' "$letzte" | sed -n 's/^{"time":"\([^"]*\)".*/\1/p')
  [[ -n "$zeit" && ! "$tag" < "$(TZ=Europe/Berlin date +%F)" ]] && [ $(($(date +%s) - $(date -d "$zeit" +%s))) -ge 5 ]
}

# letzte_tage AB HEUTE: für die Warteschleife vor dem Tausch die Zahl der Tage mit endgültigen Zeilen und ihre Zeilen. Ein offener
# Tag bekommt die ersten endgültigen erst in der zweiten Runde: Sie zählen nur, wenn die Echtzeit nach dem Laden noch einmal
# nachlud. Bis dahin steht im Stand bis = 0
letzte_tage() {
  frage "SELECT countIf(b > '2000-01-01'), sum(z) FROM (SELECT argMax(bis, geschrieben) AS b, argMax(zeilen, geschrieben) AS z
    FROM $NEU.ankunft_lauf WHERE tag BETWEEN '$1' AND '$2' GROUP BY tag)"
}

# ohne_feste AB HEUTE: die Tage ohne endgültige Zeilen
ohne_feste() {
  frage "SELECT arrayStringConcat(arraySort(groupArray(toString(p.tag))), ', ') FROM (SELECT toDate('$1') + number AS tag FROM numbers(dateDiff('day', toDate('$1'), toDate('$2')) + 1)) AS p
    LEFT JOIN (SELECT tag, argMax(bis, geschrieben) AS b FROM $NEU.ankunft_lauf GROUP BY tag) AS l ON l.tag = p.tag WHERE NOT l.b > '2000-01-01'"
}

# schlechte_gleise PLAN [offen]: Tage aus PLAN, an denen gleis_tag nicht dieselben Halte und Gleiswechsel zählt wie iris_plan und
# iris_aenderung. Gerechnet mit derselben Abfrage wie in der Auskunft (datenbank.GleisHalte, TestNeuaufbauPrueftJedeTabelle):
# Der Abdruck in gleis_tag taugt nicht dafür, er ändert sich auch, wenn ClickHouse nur Zeilen zusammenlegt. Mit „offen“ genügt,
# dass der Tag da ist, denn bis zum Tausch kommen Zeilen dazu. Je Tag rund zwei Sekunden
schlechte_gleise() {
  local tag sql="USE $NEU; "
  for tag in $(printf '%s\n' "$1" | cut -f1); do
    sql="${sql}SELECT '$tag', '$GRUND_GLEISE' WHERE (SELECT count() > 0 FROM iris_plan WHERE betriebstag = '$tag') AND (SELECT count() = 0 FROM gleis_tag WHERE tag = '$tag')"
    [ -n "${2:-}" ] || sql="$sql OR (SELECT (count(), countIf(wechsel)) FROM (SELECT p.eva AS eva, p.soll AS soll, c.gl != '' AND c.gl != if(p.gab != '', p.gab, p.gan) AS wechsel FROM (SELECT eva, iris_id, argMax(gleis_an, abgerufen) AS gan, argMax(gleis_ab, abgerufen) AS gab, argMax(coalesce(soll_ab, soll_an), abgerufen) AS soll FROM iris_plan WHERE betriebstag = '$tag' GROUP BY eva, iris_id) AS p LEFT JOIN (SELECT eva, iris_id, argMaxIf(ist_gleis, abgerufen, ist_gleis != '') AS gl FROM iris_aenderung WHERE betriebstag = '$tag' GROUP BY eva, iris_id) AS c USING (eva, iris_id) WHERE if(p.gab != '', p.gab, p.gan) != '')) != (SELECT (sum(halte), sum(wechsel)) FROM gleis_tag WHERE tag = '$tag')"
    sql="$sql; "
  done
  frage "$sql"
}

# schlechte_tage PLAN [offen]: Tage aus PLAN (Ausgabe von plan_tage), deren Fakten nicht stimmen, mit Grund. Ohne „offen“ muss
# jeder Tag abgeschlossen und mit seinem Fahrplan gerechnet sein. Gezählt wird gegen ankunft FINAL: doppelte Zeilen fallen
# auf und verdichtete Tabellen, denen eine Runde fehlt.
schlechte_tage() {
  local fakten gleise
  fakten=$(schlechte_fakten "$1" "${2:-}") || return 1
  gleise=$(schlechte_gleise "$1" "${2:-}") || return 1
  # je Tag der erste Grund
  printf '%s\n' "$fakten" "$gleise" | awk -F'\t' 'NF && !da[$1]++' | sort
}

# In Blöcken von sieben Tagen: Alle Tage in einer Abfrage brauchen mehr als die 1,5 GB, die eine Abfrage belegen darf
schlechte_fakten() {
  local mitte ab block
  mitte=$(frage "SELECT median(n) FROM (SELECT count() AS n FROM $NEU.ankunft GROUP BY tag)") || return 1
  for ((ab = 1; ab <= $(printf '%s\n' "$1" | wc -l); ab += 7)); do
    block=$(printf '%s\n' "$1" | sed -n "$ab,$((ab + 6))p")
    schlechte_fakten_block "$block" "${2:-}" "$mitte" || return 1
  done
}

# schlechte_fakten_block PLAN OFFEN MITTE: wie schlechte_fakten für wenige Tage; MITTE sind die Zeilen eines mittleren Tages
schlechte_fakten_block() {
  local werte t in weicht="" leser="" joins="" gleich="${2:+<}" # offene Tage: Leser sehen auch die Fahrten, die noch unterwegs sind
  gleich=${gleich:-!=}
  in="WHERE tag IN ($(printf '%s\n' "$1" | awk -F'\t' '{printf "%s\x27%s\x27", (NR > 1 ? "," : ""), $1}'))"
  for t in $VERDICHTET; do
    weicht="$weicht${weicht:+, }if(e.n != $t.h, '$t', '')"
    joins="$joins LEFT JOIN (SELECT tag, sum(halte) AS h FROM $NEU.$t $in GROUP BY tag) AS $t ON $t.tag = p.tag"
    leser="$leser, if(x_$t.h != x.n, '${t}_aktuell', '')"
    joins="$joins LEFT JOIN (SELECT tag, sum(halte) AS h FROM $NEU.${t}_aktuell $in GROUP BY tag) AS x_$t ON x_$t.tag = p.tag"
  done
  weicht="arrayStringConcat(arrayFilter(x -> x != '', [$weicht]), ', ')"
  leser="arrayStringConcat(arrayFilter(x -> x != '', [if(x.n $gleich a.n, 'ankunft_aktuell', '')$leser]), ', ')"
  werte=$(printf '%s\n' "$1" | awk -F'\t' '{printf "%s(\x27%s\x27,\x27%s\x27)", (NR > 1 ? "," : ""), $1, $3}')
  frage "SELECT p.tag, multiIf(${2:+0 AND }l.fertig != 1, 'nicht abgeschlossen',
        a.n = 0, 'leer',
        a.n < $3 * $NEU_MINDESTENS_PROZENT / 100, concat('nur ', toString(a.n), ' Zeilen'),
        a.n != e.n, 'doppelte Zeilen',
        $weicht != '', concat('verdichtete Tabellen weichen ab: ', $weicht),
        $leser != '', concat('Auswertungen sehen nicht alle Halte: ', $leser),
        a.ohne * 2 > a.n, 'ohne Gemeinden geschrieben',
        ${2:+0 AND }l.fahrplan != concat('$NEU_FAHRPLAN ', p.version), concat('mit anderem Fahrplan: ', l.fahrplan), '') AS grund
    FROM (SELECT * FROM values('tag Date, version String', $werte)) AS p
    LEFT JOIN (SELECT tag, argMax(abgeschlossen, geschrieben) AS fertig, argMax(fahrplan, geschrieben) AS fahrplan FROM $NEU.ankunft_lauf $in GROUP BY tag) AS l ON l.tag = p.tag
    LEFT JOIN (SELECT tag, count() AS n, countIf(gemeinde IN ('', 'unbekannt')) AS ohne FROM $NEU.ankunft $in GROUP BY tag) AS a ON a.tag = p.tag
    LEFT JOIN (SELECT tag, count() AS n FROM $NEU.ankunft FINAL $in GROUP BY tag SETTINGS do_not_merge_across_partitions_select_final = 1) AS e ON e.tag = p.tag
    LEFT JOIN (SELECT tag, count() AS n FROM $NEU.ankunft_aktuell $in GROUP BY tag) AS x ON x.tag = p.tag
    $joins
    WHERE grund != '' ORDER BY p.tag"
}

# unfertig VON BIS [WAS]: Zahl der Tage (oder WAS, etwa welche), die noch nicht abgeschlossen, nicht ganz verdichtet oder für Auswertungen nicht vollständig sind
# (billig, für die Warteschleife)
unfertig() {
  local t weicht="" joins=""
  for t in $VERDICHTET ankunft_aktuell $(printf '%s_aktuell ' $VERDICHTET); do
    weicht="$weicht OR a.n != $t.h"
    joins="$joins LEFT JOIN (SELECT tag, $([ "$t" = ankunft_aktuell ] && echo 'count()' || echo 'sum(halte)') AS h FROM $NEU.$t WHERE tag BETWEEN '$1' AND '$2' GROUP BY tag) AS $t ON $t.tag = p.tag"
  done
  frage "SELECT ${3:-count()} FROM (SELECT toDate('$1') + number AS tag FROM numbers(dateDiff('day', toDate('$1'), toDate('$2')) + 1)) AS p
    LEFT JOIN (SELECT tag, argMax(abgeschlossen, geschrieben) AS fertig FROM $NEU.ankunft_lauf GROUP BY tag) AS l ON l.tag = p.tag
    LEFT JOIN (SELECT tag, count() AS n FROM $NEU.ankunft WHERE tag BETWEEN '$1' AND '$2' GROUP BY tag) AS a ON a.tag = p.tag
    $joins
    LEFT JOIN (SELECT betriebstag AS tag, 1 AS da FROM $NEU.iris_plan WHERE betriebstag BETWEEN '$1' AND '$2' GROUP BY tag) AS i ON i.tag = p.tag
    LEFT JOIN (SELECT tag, 1 AS da FROM $NEU.gleis_tag GROUP BY tag) AS g ON g.tag = p.tag
    WHERE l.fertig != 1$weicht OR i.da > g.da"
}

# mit_luecken: was /health der Auskunft des Neuaufbaus über Tage sagt, deren Echtzeit noch nie ganz lud; ihre Fakten schließen erst danach,
# spätestens drei Tage nach ihrem Ende. Leer, wenn es keine gibt oder sie nicht antwortet
mit_luecken() {
  curl -s --max-time 10 "http://127.0.0.1:${NEU_PORT_AUSKUNFT:-18292}/health" 2>/dev/null \
    | python3 -c 'import json, sys; print("; ".join(json.load(sys.stdin).get("luecken") or []))' 2>/dev/null || true
}

# verwerfen TAG…: Fakten, Stand und Tagesdatei dieser Tage im Neuaufbau löschen; der nächste Lauf schreibt sie neu. Die
# Tagesdatei muss mit: Sie hielte sonst Echtzeit fest, die beim ersten Schreiben noch nicht vollständig war. Nur aufrufen,
# solange die Auskunft des Neuaufbaus steht.
verwerfen() {
  [ $# -gt 0 ] || return 0
  local t tag sql="" liste="" tabellen
  tabellen=$(frage "SELECT name FROM system.tables WHERE database = '$NEU' AND startsWith(name, 'ankunft') AND partition_key = 'tag'")
  [ -n "$tabellen" ] || fehler "In $NEU stehen keine Tabellen mit Fakten."
  for t in $tabellen; do
    for tag in "$@"; do sql="${sql}ALTER TABLE $NEU.$t DROP PARTITION '$tag'; "; done
  done
  for tag in "$@"; do liste="$liste${liste:+,}'$tag'"; rm -f "$ORDNER/tage/tag-$tag.fstag"; done
  frage "${sql}ALTER TABLE $NEU.ankunft_lauf DELETE WHERE tag IN ($liste) SETTINGS mutations_sync = 2"
}

beginnen() {
  gibt_db $NEU && fehler "$NEU gibt es schon. Weiter mit „stand“, verwerfen mit „abbrechen --ja“."
  gibt_db $ALT && fehler "$ALT vom letzten Tausch gibt es noch. Erst prüfen und löschen: DROP DATABASE $ALT SYNC"
  local frei
  frei=$(df -BG --output=avail "$ZWEIT_DATEN" | tail -1 | tr -dc 0-9)
  [ "$frei" -ge "$NEU_PLATTE_GB" ] || fehler "Auf der Datenplatte sind nur $frei GB frei, nötig sind $NEU_PLATTE_GB (NEU_PLATTE_GB)."
  if [ -d "$ORDNER" ] && [ -n "$(find "$ORDNER" -type f -print -quit)" ]; then fehler "$ORDNER ist nicht leer (Rest eines früheren Laufs). Prüfen und wegräumen."; fi
  ordner
  dcn up -d verarbeiter
  echo "Neuaufbau läuft. Fortschritt: neuaufbau.sh stand"
}

stand() {
  gibt_db $NEU || fehler "$NEU gibt es nicht. Beginnen mit „beginnen“."
  echo "Quellen (verarbeitet bis; Rückstand auf die laufende Datenbank in Stunden):"
  frage "SELECT rightPad(l.quelle, 24), toString(n.letzte), round(dateDiff('second', n.letzte, l.letzte) / 3600, 1)
    FROM (SELECT quelle, max(letzte_zeit) AS letzte FROM $LAUFEND.verarbeitung_stand GROUP BY quelle) AS l
    LEFT JOIN (SELECT quelle, max(letzte_zeit) AS letzte FROM $NEU.verarbeitung_stand GROUP BY quelle) AS n ON n.quelle = l.quelle ORDER BY 3 DESC"
  echo "Noch nicht aufgeholt: $(rueckstand $(($(date +%s) - 600)) | paste -sd, | sed 's/,/, /g; s/^$/nichts/')"
  echo "Fakten: $(frage "SELECT concat(toString(count()), ' Tage fertig, ', toString(min(tag)), ' bis ', toString(max(tag))) FROM (SELECT tag FROM $NEU.ankunft_lauf GROUP BY tag HAVING argMax(abgeschlossen, geschrieben) = 1)")"
  frage "SELECT database, formatReadableSize(sum(bytes_on_disk)) FROM system.parts WHERE active AND database LIKE 'fahrtenschreiber%' GROUP BY database ORDER BY database"
  echo "Abgewiesen wegen Speicher in der letzten Stunde: $(frage "SELECT count() FROM system.query_log WHERE event_time > now() - 3600 AND event_date >= yesterday() AND exception_code = 241")"
  df -h --output=avail,pcent "$ZWEIT_DATEN" | tail -1 | awk '{print "Platte: " $1 " frei, " $2 " belegt"}'
  awk '/MemAvailable/ {printf "Speicher der VM: %.1f GiB verfügbar\n", $2/1048576}' /proc/meminfo
  docker stats --no-stream --format '{{.Name}}  {{.CPUPerc}}  {{.MemUsage}}' | grep -E 'oepnv-zweit' || true
}

# auskunft_starten: mit den Angaben NEU_* der Umgebung neu erstellen
auskunft_starten() {
  local aus
  aus=$(dcn up -d --force-recreate --no-deps auskunft 2>&1) || { printf '%s\n' "$aus" | tail -5 >&2; fehler "Die Auskunft des Neuaufbaus startet nicht."; }
}

plan() {
  gibt_db $NEU || fehler "$NEU gibt es nicht. Beginnen mit „beginnen“."
  echo "Tag, Abruf des Fahrplans, Version"
  plan_tage "$NEU_AB" "$(date -u +%F)"
}

pruefen() {
  gibt_db $NEU || fehler "$NEU gibt es nicht. Beginnen mit „beginnen“."
  local letzter p schlecht
  letzter=$(date -u -d "-$NEU_OFFEN_TAGE days" +%F)
  p=$(plan_sicher "$NEU_AB" "$letzter")
  schlecht=$(schlechte_tage "$p")
  if [ -n "$schlecht" ]; then
    printf '%s\n' "$schlecht"
    fehler "$(printf '%s\n' "$schlecht" | wc -l) von $(printf '%s\n' "$p" | wc -l) Tagen stimmen nicht. „fakten“ schreibt sie neu."
  fi
  echo "Alle $(printf '%s\n' "$p" | wc -l) Tage von $NEU_AB bis $letzter stimmen."
}

fakten() {
  gibt_db $NEU || fehler "$NEU gibt es nicht. Beginnen mit „beginnen“."
  local letzter p schlecht runde weg geholt von bis offen vorher seit laengste ziel gleise luecken
  letzter=$(date -u -d "-$NEU_OFFEN_TAGE days" +%F)
  laengste=$(laengste_fahrt)
  ziel=$(ende_von "$letzter" "$laengste")
  [ "$ziel" -le "$(date +%s)" ] || fehler "Die längste Fahrt kommt erst $((laengste / 3600)) Stunden nach Beginn ihres Betriebstags an, vom $letzter können noch Fahrten unterwegs sein. NEU_OFFEN_TAGE größer wählen (jetzt $NEU_OFFEN_TAGE)."
  warte_aufgeholt "$ziel" 60
  p=$(plan_sicher "$NEU_AB" "$letzter")
  # nicht beide zugleich: zusammen passen sie nicht in den freien Speicher
  dcn stop auskunft verarbeiter >/dev/null 2>&1
  trap 'dcn stop auskunft >/dev/null 2>&1; dcn rm -f auskunft >/dev/null 2>&1; dcn up -d verarbeiter >/dev/null 2>&1' EXIT
  for runde in 1 2 3; do
    schlecht=$(schlechte_tage "$p")
    [ -n "$schlecht" ] || break
    # gleis_tag füllt die Auskunft nach jeder ersten Runde nach, wo ein Tag fehlt (datenbank.FuelleNach); Fakten müssen dafür nicht weg
    gleise=$(printf '%s\n' "$schlecht" | awk -F'\t' -v g="$GRUND_GLEISE" '$2 == g {printf "ALTER TABLE '"$NEU"'.gleis_tag DROP PARTITION \x27%s\x27; ", $1}')
    [ -z "$gleise" ] || frage "$gleise"
    weg=$(printf '%s\n' "$schlecht" | awk -F'\t' -v g="$GRUND_GLEISE" '$2 != "nicht abgeschlossen" && $2 != g')
    if [ -n "$weg" ]; then
      printf '%s\n' "$weg"
      [ "$runde" -lt 3 ] || fehler "Diese Tage stimmen auch nach dem zweiten Schreiben nicht. Protokoll: docker logs --tail 100 oepnv-zweit-neu-auskunft-1"
      echo "$(date -u '+%F %T') Diese Tage entstehen neu."
      # shellcheck disable=SC2046
      verwerfen $(printf '%s\n' "$weg" | cut -f1)
    fi
    [ "$runde" -lt 3 ] || fehler "Auch im zweiten Anlauf nicht fertig: $(printf '%s\n' "$schlecht" | tr '\t' ' ' | paste -sd, | sed 's/,/, /g')"
    # je Fahrplan ein Lauf über seine zusammenhängenden Tage
    while IFS=$'\t' read -r geholt von bis <&3; do
      offen=$(unfertig "$von" "$bis")
      [ "$offen" != 0 ] || continue
      echo "$(date -u '+%F %T') Fahrplan vom $geholt: $von bis $bis, $offen Tage offen"
      NEU_FAHRPLAN_STAND=$geholt NEU_AB_TAG=$von NEU_BIS_TAG=$bis auskunft_starten
      vorher=$offen seit=$(date +%s)
      while [ "$offen" != 0 ]; do
        sleep 10
        offen=$(unfertig "$von" "$bis")
        if [ "$offen" != "$vorher" ]; then
          echo "$(date -u '+%F %T')   noch $offen"
          vorher=$offen seit=$(date +%s)
        elif [ $(($(date +%s) - seit)) -gt "$NEU_STILLSTAND" ]; then
          dcn logs --tail 20 auskunft >&2 || true
          luecken=$(mit_luecken)
          fehler "Seit $NEU_STILLSTAND s kein fertiger Tag (Protokoll oben). Offen: $(unfertig "$von" "$bis" "arrayStringConcat(arraySort(groupArray(toString(p.tag))), ', ')").${luecken:+ $luecken.} Danach erneut „fakten“ aufrufen; gute Tage bleiben."
        fi
      done
      dcn stop auskunft >/dev/null 2>&1
    done 3< <(printf '%s\n' "$p" | awk -F'\t' '$2 != g { if (g != "") print g "\t" v "\t" b; g = $2; v = $1 } { b = $1 } END { print g "\t" v "\t" b }')
  done
  echo "$(date -u '+%F %T') Fakten bis $letzter fertig und geprüft. Der Verarbeiter läuft wieder."
}

vergleich() {
  local db=$ALT
  gibt_db $ALT || db=$NEU
  echo "Tag, Zeilen in $LAUFEND, Zeilen in $db, Anteil mit Echtzeit in beiden (%)"
  frage "SELECT tag, sumIf(n, d = 1), sumIf(n, d = 2), round(100 * sumIf(e, d = 1) / sumIf(n, d = 1), 1), round(100 * sumIf(e, d = 2) / sumIf(n, d = 2), 1)
    FROM (SELECT tag, 1 AS d, count() AS n, countIf(echtzeit) AS e FROM $LAUFEND.ankunft GROUP BY tag
      UNION ALL SELECT tag, 2, count(), countIf(echtzeit) FROM $db.ankunft GROUP BY tag) GROUP BY tag ORDER BY tag"
}

# dienste_starten [alle]: Verarbeiter und Auskunft der öffentlichen Seite starten und warten, bis sie bereit sind. Zuerst die
# vorhandenen Container, wie sie vor dem Tausch liefen; scheitert das, legt compose sie an. „alle“: Der Verarbeiter muss danach
# jede Quelle einmal ohne Fehler zu Ende gelesen haben; bis dahin sagt sein 200 nichts. Rückgabe 1, wenn die Seite nicht bereit
# wird, 2, wenn sie es ist, aber der Verarbeiter ein Problem meldet oder nicht durchkommt.
dienste_starten() {
  local ende d n start gesund offen
  start=$(date +%s)
  for n in 1 2 3; do
    # shellcheck disable=SC2086
    if dc start $DIENSTE >/dev/null 2>&1 || dc up -d $DIENSTE; then break; fi
    echo "Starten misslungen (Versuch $n von 3)." >&2
    [ "$n" -lt 3 ] || return 1
    sleep 3
  done
  ende=$(($(date +%s) + NEU_WARTEN))
  until [ "$(status_von http://127.0.0.1:18192/bereit)" = 200 ]; do
    schleife && return 1
    if [ "$(date +%s)" -ge "$ende" ]; then echo "Nach $NEU_WARTEN s nicht bereit. Log: docker logs --tail 50 oepnv-zweit-auskunft-1" >&2; return 1; fi
    sleep 2
  done
  # die Auswertungen lesen über Sichten, die ihre Datenbank beim Namen nennen
  frage "SELECT count() FROM $LAUFEND.ankunft_aktuell WHERE tag = today()" >/dev/null || return 1

  echo "$(date -u '+%F %T') Die öffentliche Seite ist bereit, der Verarbeiter liest seine Quellen." >&2
  if [ -n "${1:-}" ]; then ende=$(($(date +%s) + NEU_WARTEN_QUELLEN)); else ende=$(($(date +%s) + NEU_WARTEN)); fi
  while :; do
    schleife && return 2
    if ! gesund=$(gesundheit 18191); then offen=$gesund
    elif [ -z "${1:-}" ]; then return 0
    else offen=$(printf '%s' "$gesund" | quellen_offen "$start" "") || offen="Verarbeiter antwortet unverständlich"; fi
    [ -n "$offen" ] || return 0
    if [ "$(date +%s)" -ge "$ende" ]; then
      echo "Der Verarbeiter ist nicht so weit: $(printf '%s' "$offen" | paste -sd, | sed 's/,/, /g'). Log: docker logs --tail 50 oepnv-zweit-verarbeiter-1" >&2
      return 2
    fi
    sleep 2
  done
}

# schleife: Rückgabe 0, wenn ein Dienst immer wieder neu startet
schleife() {
  local d
  for d in $DIENSTE; do
    if [ "$(docker inspect -f '{{.RestartCount}}' "$(dc ps -aq "$d")" 2>/dev/null || echo 0)" -ge 3 ]; then
      echo "$d startet immer wieder neu. Log: docker logs --tail 50 oepnv-zweit-$d-1" >&2
      return 0
    fi
  done
  return 1
}

# kennung_db A B: die UUIDs beider Datenbanken; sie bleiben beim Umbenennen gleich
kennung_db() { frage "SELECT uuid FROM system.databases WHERE name = '$1'; SELECT uuid FROM system.databases WHERE name = '$2'" | paste -sd' '; }
# kennung_ordner PFAD: Gerät und Inode; sie bleiben beim Verschieben gleich
kennung_ordner() { stat -c '%d:%i' "$1" 2>/dev/null || true; }

# umstellen WEG HER ORDNER_WEG ORDNER_HER: die laufende Datenbank heißt danach WEG, HER wird die laufende. Die Ordner der
# Dienste wandern mit: die laufenden nach neuaufbau/ORDNER_WEG<name>, neuaufbau/ORDNER_HER<name> wird der laufende.
# Scheitert irgendein Schritt, bevor die öffentliche Seite wieder bereit ist, stellt rette den Stand davor her.
umstellen() {
  local o db pfade
  db=$(kennung_db $LAUFEND "$2")
  pfade="$(kennung_ordner "$ZWEIT_DATEN/verarbeiter") $(kennung_ordner "$ZWEIT_DATEN/tage") $(kennung_ordner "$ORDNER/$4verarbeiter") $(kennung_ordner "$ORDNER/$4tage")"
  [ "$(printf '%s' "$db $pfade" | wc -w)" = 6 ] || fehler "Datenbank oder Ordner fehlen, nichts geändert."
  printf '%s\n' "$1" "$2" "$3" "$4" "$db" "$pfade" > "$OFFENER_TAUSCH.neu"
  sync "$OFFENER_TAUSCH.neu"
  mv "$OFFENER_TAUSCH.neu" "$OFFENER_TAUSCH"
  umbau_beginnt
  trap rette EXIT
  # shellcheck disable=SC2086
  dc stop $DIENSTE >/dev/null 2>&1
  if [ "$1" = $ALT ]; then
    frage "TRUNCATE TABLE $2.nutzung; INSERT INTO $2.nutzung SELECT * FROM $LAUFEND.nutzung; TRUNCATE TABLE $2.reise_anfrage; INSERT INTO $2.reise_anfrage SELECT * FROM $LAUFEND.reise_anfrage"
  fi
  frage "RENAME DATABASE $LAUFEND TO $1; RENAME DATABASE $2 TO $LAUFEND"
  for o in verarbeiter tage; do
    [ ! -e "$ORDNER/$3$o" ] || fehler "$ORDNER/$3$o gibt es schon."
    mv "$ZWEIT_DATEN/$o" "$ORDNER/$3$o"
    mv "$ORDNER/$4$o" "$ZWEIT_DATEN/$o"
  done
  if [ -d "$ORDNER/$3tage/sperrlisten" ] && [ ! -d "$ZWEIT_DATEN/tage/sperrlisten" ]; then
    cp -Rp "$ORDNER/$3tage/sperrlisten" "$ZWEIT_DATEN/tage/"
  fi
  # zurück auf eine alte Datenbank darf er Tage nachzuholen haben
  dienste_starten "$([ "$1" != $ALT ] || echo alle)" || fehler "Die Dienste kommen nach dem Umbenennen nicht in Gang (Meldung oben)."
  rm -f "$OFFENER_TAUSCH"
  trap - EXIT
}

# aufgeben TEXT: der Rückweg selbst ist gescheitert. Die Angaben bleiben liegen, reparieren setzt dort wieder an
aufgeben() {
  {
    echo "ALARM: $1"
    echo "Der Stand vor dem Tausch ist NICHT wiederhergestellt, die öffentliche Seite steht. So geht es weiter:"
    echo "  1. $NOTWEG"
    echo "  2. Ursache beheben: docker logs --tail 50 oepnv-zweit-clickhouse-1; df -h $ZWEIT_DATEN; ls -l $ORDNER"
    echo "  3. sudo bash $ZWEIT_REPO/deploy/zweit/neuaufbau.sh reparieren (beliebig oft, es macht dort weiter, wo es stehen blieb)"
    echo "Bis dahin nicht ausrollen und an Datenbanken und Ordnern nichts von Hand ändern."
  } >&2
  exit 1
}

# steht_wie_vorher: Datenbanken und Ordner sind an ihrem Platz, geprüft an UUID und Inode. Sonst Rückgabe 1 und was nicht stimmt
steht_wie_vorher() {
  local ist soll
  ist=$(kennung_db $LAUFEND "$her") || { echo "ClickHouse antwortet nicht"; return 1; }
  [ "$ist" = "$uuid_alt $uuid_neu" ] || { echo "$LAUFEND ist nicht die Datenbank von vorher"; return 1; }
  ist="$(kennung_ordner "$ZWEIT_DATEN/verarbeiter") $(kennung_ordner "$ZWEIT_DATEN/tage")" soll="$v_alt $t_alt"
  [ "$ist" = "$soll" ] || { echo "$ZWEIT_DATEN/verarbeiter oder tage ist nicht der Ordner von vorher"; return 1; }
}

# rette: den Stand vor einem abgebrochenen umstellen herstellen, von jedem Zwischenstand aus. Endet mit Fehler,
# denn der Tausch ist gescheitert; reparieren gibt für den Erfolg 0 an. Jeder Schritt wird geprüft; die Angaben zum Tausch
# verschwinden erst, wenn Datenbanken und Ordner nachweislich die von vorher sind und die Dienste damit laufen
rette() {
  trap - EXIT
  trap '' HUP INT TERM
  set +e
  local weg her ordner_weg ordner_her uuid_alt uuid_neu v_alt t_alt t_neu o n d name ist grund
  { read -r weg; read -r her; read -r ordner_weg; read -r ordner_her; read -r uuid_alt uuid_neu; read -r v_alt t_alt _ t_neu; } < "$OFFENER_TAUSCH"
  [ -n "$t_neu" ] || aufgeben "$OFFENER_TAUSCH ist unvollständig."
  echo "$(date -u '+%F %T') Tausch abgebrochen, stelle den Stand davor her." >&2
  for n in $(seq 1 60); do
    frage "SELECT 1" >/dev/null 2>&1 && break
    [ "$n" != 1 ] || dc start clickhouse >/dev/null 2>&1
    [ "$n" -lt 60 ] || aufgeben "ClickHouse antwortet nicht."
    sleep "${NEU_PAUSE:-5}"
  done
  # shellcheck disable=SC2086
  dc stop $DIENSTE >/dev/null 2>&1
  for d in $DIENSTE; do steht "oepnv-zweit-$d-1" || aufgeben "$d lässt sich nicht anhalten."; done

  for n in 1 2 3; do
    name=$(frage "SELECT name FROM system.databases WHERE uuid = '$uuid_alt'")
    [ "$name" = $LAUFEND ] && break
    if [ -n "$name" ]; then
      if [ "$(frage "SELECT uuid FROM system.databases WHERE name = '$LAUFEND'")" = "$uuid_neu" ]; then frage "RENAME DATABASE $LAUFEND TO $her"; fi
      frage "RENAME DATABASE $name TO $LAUFEND"
    fi
    [ "$n" = 3 ] || sleep "${NEU_PAUSE:-5}"
  done
  for o in verarbeiter tage; do
    if [ "$o" = tage ]; then d=$t_alt; else d=$v_alt; fi
    if [ "$(kennung_ordner "$ZWEIT_DATEN/$o")" != "$d" ] && [ "$(kennung_ordner "$ORDNER/$ordner_weg$o")" = "$d" ]; then
      if [ -d "$ZWEIT_DATEN/$o" ]; then mv -T "$ZWEIT_DATEN/$o" "$ORDNER/$ordner_her$o" || aufgeben "$ZWEIT_DATEN/$o lässt sich nicht verschieben."; fi
      mv -T "$ORDNER/$ordner_weg$o" "$ZWEIT_DATEN/$o" || aufgeben "$ORDNER/$ordner_weg$o lässt sich nicht verschieben."
    fi
  done
  # erst prüfen, dann starten: Die Dienste schrieben sonst in die falsche Datenbank
  grund=$(steht_wie_vorher) || aufgeben "$grund."
  n=0
  dienste_starten || n=$?
  [ "$n" != 1 ] || aufgeben "Datenbanken und Ordner sind wieder die von vorher, aber die Dienste werden nicht bereit."
  grund=$(steht_wie_vorher) || aufgeben "$grund."
  rm -f "$OFFENER_TAUSCH" || aufgeben "$OFFENER_TAUSCH lässt sich nicht löschen."
  echo "$(date -u '+%F %T') Der Stapel läuft wieder wie vor dem Tausch (Datenbank und Ordner geprüft)." >&2
  [ "$n" = 0 ] || echo "Die Seite läuft, der Verarbeiter meldet aber ein Problem (Meldung oben): curl -s 127.0.0.1:18191/health" >&2
  exit "${1:-1}"
}

tauschen() {
  gibt_db $NEU || fehler "$NEU gibt es nicht."
  gibt_db $ALT && fehler "$ALT gibt es noch; erst wegräumen."
  local letzter ab gestern heute p schlecht offene beginn seit vorher jetzt versuch deckt ziel ende luecken
  if [ -n "$(docker ps -q --filter name=oepnv-zweit-auskunft-b-)" ]; then fehler "Ein Ausrollen blieb unfertig, auskunft-b läuft noch. Erst ausrollen.sh."; fi
  dc config -q || fehler "compose.yml oder .env sind ungültig (Meldung oben), nichts getauscht."
  # sonst ließe sich nach dem Tausch nicht unterscheiden, ob er schuld ist
  p=$(gesundheit 18191) || fehler "Der Verarbeiter der öffentlichen Seite ist schon vorher nicht gesund. Erst das beheben, nichts getauscht. $p"
  letzter=$(date -u -d "-$NEU_OFFEN_TAGE days" +%F) heute=$(date -u +%F) gestern=$(date -u -d '-1 day' +%F)
  ab=$(date -u -d "$letzter +1 day" +%F)
  p=$(plan_sicher "$NEU_AB" "$letzter")
  schlecht=$(schlechte_tage "$p")
  if [ -n "$schlecht" ]; then printf '%s\n' "$schlecht" >&2; fehler "Diese Tage stimmen nicht. Erst „fakten“."; fi
  # die offenen Tage rechnet der neueste Fahrplan, wie im Betrieb
  deckt=$(frage "SELECT count() FROM (SELECT min(von) AS a, max(bis) AS b FROM (SELECT version, von, bis FROM $NEU.gtfs_kalender WHERE quelle = '$NEU_FAHRPLAN'
      UNION ALL SELECT version, datum, datum FROM $NEU.gtfs_kalender_ausnahme WHERE quelle = '$NEU_FAHRPLAN' AND art = 1)
    WHERE version = (SELECT argMax(version, abgerufen) FROM $NEU.gtfs_version WHERE quelle = '$NEU_FAHRPLAN')) WHERE a <= '$ab' AND b >= '$heute'")
  [ "$deckt" = 1 ] || fehler "Der neueste Fahrplan deckt $ab bis $heute nicht ab. NEU_OFFEN_TAGE kleiner wählen und erst „fakten“."

  trap 'dcn stop auskunft >/dev/null 2>&1; dcn rm -f auskunft >/dev/null 2>&1; dcn up -d verarbeiter >/dev/null 2>&1' EXIT
  dcn stop auskunft >/dev/null 2>&1
  echo "$(date -u '+%F %T') Quellen aufholen"
  dcn up -d verarbeiter >/dev/null 2>&1
  # alles, was bis jetzt aufgezeichnet ist: Gestern gilt danach als vollständig gelesen
  ziel=$(date +%s)
  warte_aufgeholt "$ziel" "$NEU_STILLSTAND"

  # Erst jetzt schreiben: Eine Fahrt wird endgültig, sobald sie vorbei ist, auch wenn ihr Ausfall noch nicht gelesen wäre.
  # Was ein früherer Versuch für diese Tage schrieb, zählt nicht.
  mapfile -t offene < <(for ((i = 0; i <= NEU_OFFEN_TAGE; i++)); do date -u -d "$ab +$i day" +%F; done)
  verwerfen "${offene[@]}"
  echo "$(date -u '+%F %T') $ab bis heute mit dem aktuellen Fahrplan schreiben, Fahrplan und Tage für einen schnellen Start ablegen"
  export NEU_VORLADEN=true NEU_AB_TAG=$ab NEU_TAKT=$NEU_TAKT_ENDE NEU_TAGE=9
  for versuch in 1 2 3; do
    auskunft_starten
    seit=$(date +%s) vorher="" ende=$(($(date +%s) + NEU_SCHREIBEN))
    while :; do
      sleep 10
      jetzt=$(letzte_tage "$ab" "$heute")
      if [ "${jetzt%%$'\t'*}" = "$NEU_OFFEN_TAGE" ] && runde_vorbei \
        && [ "$(curl -s -o /dev/null -w '%{http_code}' --max-time 10 "http://127.0.0.1:${NEU_PORT_AUSKUNFT:-18292}/bereit")" = 200 ] \
        && [ -z "$(rueckstand $(($(date +%s) - 600)) || echo misslungen)" ] \
        && [ -z "$(schlechte_gleise "$(plan_tage "$ab" "$gestern")" offen || echo misslungen)" ]; then break; fi
      if [ "$jetzt" != "$vorher" ]; then
        vorher=$jetzt seit=$(date +%s)
        echo "$(date -u '+%F %T')   ${jetzt%%$'\t'*} von $NEU_OFFEN_TAGE Tagen mit endgültigen Zeilen (${jetzt##*$'\t'})"
      fi
      if [ "$(date +%s)" -ge "$ende" ] || [ $(($(date +%s) - seit)) -gt "$NEU_STILLSTAND" ]; then
        dcn logs --tail 20 auskunft >&2 || true
        luecken=$(mit_luecken)
        fehler "Die letzten Tage werden nicht fertig: ${jetzt%%$'\t'*} von $NEU_OFFEN_TAGE mit endgültigen Zeilen nach $((($(date +%s) - ende + NEU_SCHREIBEN) / 60)) min (Grenze NEU_SCHREIBEN $((NEU_SCHREIBEN / 60)) min), seit $((($(date +%s) - seit) / 60)) min nichts Neues. Ohne endgültige Zeilen: $(ohne_feste "$ab" "$heute").${luecken:+ $luecken.} (Protokoll oben; Rückstand: $(rueckstand $(($(date +%s) - 600)) | paste -sd,)). Nichts getauscht."
      fi
    done
    dcn stop auskunft verarbeiter >/dev/null 2>&1
    p=$(plan_tage "$ab" "$gestern")
    [ "$(printf '%s\n' "$p" | wc -l)" = "$((NEU_OFFEN_TAGE - 1))" ] || fehler "Der Plan nennt nicht jeden Tag von $ab bis $gestern. Nichts getauscht."
    schlecht=$(schlechte_tage "$p" offen)
    [ -n "$schlecht" ] || break
    printf '%s\n' "$schlecht" >&2
    [ "$versuch" -lt 3 ] || fehler "Diese Tage stimmen auch nach drei Versuchen nicht. Nichts getauscht."
    echo "$(date -u '+%F %T') Diese Tage entstehen neu." >&2
    dcn up -d verarbeiter >/dev/null 2>&1
    # shellcheck disable=SC2046
    verwerfen $(printf '%s\n' "$schlecht" | cut -f1)
  done

  beginn=$(date +%s)
  echo "$(date -u '+%F %T') Tausch beginnt, die öffentliche Seite steht"
  umstellen $ALT $NEU vorher- ""
  echo "$(date -u '+%F %T UTC') Neuaufbau eingesetzt, Unterbrechung $(($(date +%s) - beginn)) s" | tee -a "$ZWEIT_WURZEL/ausrollen.log"
  dcn rm -f auskunft verarbeiter >/dev/null 2>&1 || true
  echo "Zurück: neuaufbau.sh zurueck. Die alte Datenbank bleibt als $ALT, bis jemand sie löscht."
}

zurueck() {
  gibt_db $ALT || fehler "$ALT gibt es nicht, kein Stand zum Zurückkehren."
  gibt_db $NEU && fehler "$NEU gibt es schon; erst wegräumen."
  umstellen $NEU $ALT "" vorher-
  echo "$(date -u '+%F %T UTC') alte Datenbank wieder eingesetzt" | tee -a "$ZWEIT_WURZEL/ausrollen.log"
  echo "Sie holt die Zeit seit dem Tausch aus dem Rohspeicher nach. Besuche seit dem Tausch stehen nur in $NEU.nutzung."
}

reparieren() {
  [ -s "$OFFENER_TAUSCH" ] || fehler "Es gibt keinen abgebrochenen Tausch."
  umbau_beginnt
  rette 0
}

abbrechen() {
  [ "${1:-}" = --ja ] || fehler "„abbrechen“ löscht $NEU und $ORDNER. Mit --ja bestätigen."
  dcn down >/dev/null 2>&1 || true
  frage "DROP DATABASE IF EXISTS $NEU SYNC"
  rm -rf "${ORDNER:?}/verarbeiter" "${ORDNER:?}/tage"
  echo "Neuaufbau verworfen."
}

[ "$(id -u)" = 0 ] || fehler "Mit sudo aufrufen."
trap 'exit 130' HUP INT TERM # damit der Rückweg auch läuft, wenn die SSH-Verbindung abreißt
befehl=${1:-}
if [ -s "$OFFENER_TAUSCH" ] && [ -n "$befehl" ] && [ "$befehl" != reparieren ] && [ "$befehl" != stand ]; then
  fehler "Ein Tausch wurde hart abgebrochen oder läuft noch. Läuft keiner mehr: neuaufbau.sh reparieren"
fi
case "$befehl" in
  beginnen | fakten | tauschen | zurueck | reparieren | abbrechen)
    exec 9>"$ZWEIT_SPERRE"
    flock -n 9 || fehler "Ein Ausrollen oder Neuaufbau läuft gerade (Sperre $ZWEIT_SPERRE)."
    shift
    "$befehl" "$@"
    ;;
  stand | plan | pruefen | vergleich) "$befehl" ;;
  *) sed -n '2,24p' "$0" | sed 's/^# \{0,1\}//'; exit 2 ;;
esac
