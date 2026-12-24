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
: "${NEU_TAKT_ENDE:=10m}"          # Takt des Faktenschreibers vor dem Tausch: zwischen zwei Runden ist Ruhe zum Anhalten
: "${NEU_RUHE:=45}"                # so viele Sekunden ohne neuen Stand gelten als Ruhe
: "${NEU_MINDESTENS_PROZENT:=25}"  # ein Tag mit weniger Zeilen als dieser Anteil des mittleren Tages gilt als unvollständig
: "${NEU_PLATTE_GB:=100}"          # so viel muss auf der Datenplatte frei sein
: "${NEU_FAHRPLAN:=delfi_original_gtfs}" # auskunft.fahrplan_quelle
: "${NEU_FRISCH=delfi_original_rt iris vbb_rt vbn_rt}" # diese Quellen müssen vor dem Schreiben bis jetzt verarbeitet sein
LAUFEND=fahrtenschreiber NEU=fahrtenschreiber_neu ALT=fahrtenschreiber_alt
export NEU_DATENBANK=$NEU
ORDNER="$ZWEIT_DATEN/neuaufbau"
OFFENER_TAUSCH="$ORDNER/tausch.offen" # steht da, solange ein Tausch läuft: die Angaben von umstellen
DIENSTE="verarbeiter auskunft"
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
gibt_db() { [ "$(frage "SELECT count() FROM system.databases WHERE name = '$1'")" = 1 ]; }

ordner() {
  install -d -m 755 "$ORDNER"
  install -d -m 755 -o 65532 -g 65532 "$ORDNER/verarbeiter" "$ORDNER/tage"
}

# rueckstand SEKUNDEN: Quellen, die der Verarbeiter des Neuaufbaus noch nicht bis zum Ende der Aufzeichnung gelesen hat und
# deren letzter Datensatz älter ist; dazu Quellen, die er noch nicht kennt, und jede aus NEU_FRISCH, deren letzter Datensatz
# älter ist, auch wenn nichts mehr wartet (dann steht die Aufzeichnung selbst). Leer: alles aufgeholt.
rueckstand() {
  local gesund erwartet
  gesund=$(curl -s --max-time 20 "http://127.0.0.1:${NEU_PORT_VERARBEITER:-18291}/health" || true)
  erwartet=$(frage "SELECT DISTINCT quelle FROM $LAUFEND.verarbeitung_stand" | paste -sd' ')
  printf '%s' "$gesund" | python3 -c '
import datetime, json, sys
grenze, erwartet, frisch = int(sys.argv[1]), sys.argv[2].split(), sys.argv[3].split()
try:
    quellen = json.load(sys.stdin)["quellen"]
except Exception:
    sys.exit(print("verarbeiter antwortet nicht"))
jetzt = datetime.datetime.now(datetime.timezone.utc)
for name in sorted(set(quellen) | set(erwartet)):
    q = quellen.get(name)
    if q is None:
        print(name, "noch nicht begonnen")
        continue
    alter = (jetzt - datetime.datetime.fromisoformat(q["letzte_zeit"].replace("Z", "+00:00"))).total_seconds()
    if alter > grenze and (q["rueckstand"] != 0 or name in frisch):
        print(name, "bei", q["letzte_zeit"] if not q["letzte_zeit"].startswith("0001") else q["tag"])
' "$1" "$erwartet" "$NEU_FRISCH"
}

# warte_aufgeholt SEKUNDEN HOECHSTENS: wartet, bis rueckstand SEKUNDEN leer ist
warte_aufgeholt() {
  local rest ende=$(($(date +%s) + $2))
  while rest=$(rueckstand "$1"); [ -n "$rest" ]; do
    [ "$(date +%s)" -lt "$ende" ] || fehler "Nicht aufgeholt: $(printf '%s' "$rest" | paste -sd, | sed 's/,/, /g')"
    sleep 10
  done
}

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

# schlechte_tage PLAN [offen]: Tage aus PLAN (Ausgabe von plan_tage), deren Fakten nicht stimmen, mit Grund. Ohne „offen“ muss
# jeder Tag abgeschlossen und mit seinem Fahrplan gerechnet sein. Gezählt wird gegen ankunft FINAL: doppelte Zeilen fallen
# auf und verdichtete Tabellen, denen eine Runde fehlt.
schlechte_tage() {
  local werte
  werte=$(printf '%s\n' "$1" | awk -F'\t' '{printf "%s(\x27%s\x27,\x27%s\x27)", (NR > 1 ? "," : ""), $1, $3}')
  frage "SELECT p.tag, multiIf(${2:+0 AND }l.fertig != 1, 'nicht abgeschlossen',
        a.n = 0, 'leer',
        a.n < m.mitte * $NEU_MINDESTENS_PROZENT / 100, concat('nur ', toString(a.n), ' Zeilen'),
        a.n != e.n, 'doppelte Zeilen',
        e.n != t.h OR e.n != li.h OR e.n != b.h, 'verdichtete Tabellen weichen ab',
        a.ohne * 2 > a.n, 'ohne Gemeinden geschrieben',
        ${2:+0 AND }l.fahrplan != concat('$NEU_FAHRPLAN ', p.version), concat('mit anderem Fahrplan: ', l.fahrplan), '') AS grund
    FROM (SELECT * FROM values('tag Date, version String', $werte)) AS p
    LEFT JOIN (SELECT tag, argMax(abgeschlossen, geschrieben) AS fertig, argMax(fahrplan, geschrieben) AS fahrplan FROM $NEU.ankunft_lauf GROUP BY tag) AS l ON l.tag = p.tag
    LEFT JOIN (SELECT tag, count() AS n, countIf(gemeinde IN ('', 'unbekannt')) AS ohne FROM $NEU.ankunft GROUP BY tag) AS a ON a.tag = p.tag
    LEFT JOIN (SELECT tag, count() AS n FROM $NEU.ankunft FINAL GROUP BY tag SETTINGS do_not_merge_across_partitions_select_final = 1) AS e ON e.tag = p.tag
    LEFT JOIN (SELECT tag, sum(halte) AS h FROM $NEU.ankunft_tag GROUP BY tag) AS t ON t.tag = p.tag
    LEFT JOIN (SELECT tag, sum(halte) AS h FROM $NEU.ankunft_linie GROUP BY tag) AS li ON li.tag = p.tag
    LEFT JOIN (SELECT tag, sum(halte) AS h FROM $NEU.ankunft_bahnhof GROUP BY tag) AS b ON b.tag = p.tag
    CROSS JOIN (SELECT median(n) AS mitte FROM (SELECT count() AS n FROM $NEU.ankunft GROUP BY tag)) AS m
    WHERE grund != '' ORDER BY p.tag"
}

# unfertig VON BIS: Zahl der Tage, die noch nicht abgeschlossen oder nicht ganz verdichtet sind (billig, für die Warteschleife)
unfertig() {
  frage "SELECT count() FROM (SELECT toDate('$1') + number AS tag FROM numbers(dateDiff('day', toDate('$1'), toDate('$2')) + 1)) AS p
    LEFT JOIN (SELECT tag, argMax(abgeschlossen, geschrieben) AS fertig FROM $NEU.ankunft_lauf GROUP BY tag) AS l ON l.tag = p.tag
    LEFT JOIN (SELECT tag, count() AS n FROM $NEU.ankunft GROUP BY tag) AS a ON a.tag = p.tag
    LEFT JOIN (SELECT tag, sum(halte) AS h FROM $NEU.ankunft_tag GROUP BY tag) AS t ON t.tag = p.tag
    LEFT JOIN (SELECT tag, sum(halte) AS h FROM $NEU.ankunft_linie GROUP BY tag) AS li ON li.tag = p.tag
    LEFT JOIN (SELECT tag, sum(halte) AS h FROM $NEU.ankunft_bahnhof GROUP BY tag) AS b ON b.tag = p.tag
    WHERE l.fertig != 1 OR a.n != t.h OR a.n != li.h OR a.n != b.h"
}

# verwerfen TAG…: Fakten, Stand und Tagesdatei dieser Tage im Neuaufbau löschen; der nächste Lauf schreibt sie neu. Die
# Tagesdatei muss mit: Sie hielte sonst Echtzeit fest, die beim ersten Schreiben noch nicht vollständig war. Nur aufrufen,
# solange die Auskunft des Neuaufbaus steht.
verwerfen() {
  [ $# -gt 0 ] || return 0
  local t tag sql="" liste=""
  for t in $(frage "SELECT name FROM system.tables WHERE database = '$NEU' AND startsWith(name, 'ankunft') AND partition_key = 'tag'"); do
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
  echo "Noch nicht aufgeholt: $(rueckstand 600 | paste -sd, | sed 's/,/, /g; s/^$/nichts/')"
  echo "Fakten: $(frage "SELECT concat(toString(count()), ' Tage fertig, ', toString(min(tag)), ' bis ', toString(max(tag))) FROM (SELECT tag FROM $NEU.ankunft_lauf GROUP BY tag HAVING argMax(abgeschlossen, geschrieben) = 1)")"
  frage "SELECT database, formatReadableSize(sum(bytes_on_disk)) FROM system.parts WHERE active AND database LIKE 'fahrtenschreiber%' GROUP BY database ORDER BY database"
  echo "Abgewiesen wegen Speicher in der letzten Stunde: $(frage "SELECT count() FROM system.query_log WHERE event_time > now() - 3600 AND event_date >= yesterday() AND exception_code = 241")"
  df -h --output=avail,pcent "$ZWEIT_DATEN" | tail -1 | awk '{print "Platte: " $1 " frei, " $2 " belegt"}'
  awk '/MemAvailable/ {printf "Speicher der VM: %.1f GiB verfügbar\n", $2/1048576}' /proc/meminfo
  docker stats --no-stream --format '{{.Name}}  {{.CPUPerc}}  {{.MemUsage}}' | grep -E 'oepnv-zweit' || true
}

# auskunft_starten: mit den Angaben NEU_* der Umgebung neu erstellen
auskunft_starten() { dcn up -d --force-recreate --no-deps auskunft 2>&1 | grep -iE 'error|fehler' || true; }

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
  local letzter p schlecht runde weg geholt von bis offen vorher seit
  letzter=$(date -u -d "-$NEU_OFFEN_TAGE days" +%F)
  warte_aufgeholt 7200 60
  p=$(plan_sicher "$NEU_AB" "$letzter")
  # nicht beide zugleich: zusammen passen sie nicht in den freien Speicher
  dcn stop auskunft verarbeiter >/dev/null 2>&1
  trap 'dcn stop auskunft >/dev/null 2>&1; dcn rm -f auskunft >/dev/null 2>&1; dcn up -d verarbeiter >/dev/null 2>&1' EXIT
  for runde in 1 2 3; do
    schlecht=$(schlechte_tage "$p")
    [ -n "$schlecht" ] || break
    weg=$(printf '%s\n' "$schlecht" | awk -F'\t' '$2 != "nicht abgeschlossen"')
    if [ -n "$weg" ]; then
      printf '%s\n' "$weg"
      [ "$runde" -lt 3 ] || fehler "Diese Tage stimmen auch nach dem zweiten Schreiben nicht. Protokoll: docker logs --tail 100 oepnv-zweit-neu-auskunft-1"
      echo "$(date -u '+%F %T') Diese Tage entstehen neu."
      # shellcheck disable=SC2046
      verwerfen $(printf '%s\n' "$weg" | cut -f1)
    fi
    [ "$runde" -lt 3 ] || fehler "Nicht abgeschlossen: $(printf '%s\n' "$schlecht" | cut -f1 | paste -sd' ')"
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
          fehler "Seit $NEU_STILLSTAND s kein fertiger Tag (Protokoll oben). Danach erneut „fakten“ aufrufen; gute Tage bleiben."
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

# dienste_starten: Verarbeiter und Auskunft der öffentlichen Seite starten und warten, bis sie bereit sind. Zuerst die
# vorhandenen Container, wie sie vor dem Tausch liefen; scheitert das, legt compose sie an. Rückgabe 1, wenn sie es nach
# NEU_WARTEN Sekunden nicht sind oder immer wieder neu starten.
dienste_starten() {
  local ende d n
  for n in 1 2 3; do
    # shellcheck disable=SC2086
    if dc start $DIENSTE >/dev/null 2>&1 || dc up -d $DIENSTE; then break; fi
    echo "Starten misslungen (Versuch $n von 3)." >&2
    [ "$n" -lt 3 ] || return 1
    sleep 3
  done
  ende=$(($(date +%s) + NEU_WARTEN))
  # /health des Verarbeiters meldet 503, solange er aufholt; 000 heißt keine Antwort
  until [ "$(curl -s --max-time 10 -o /dev/null -w '%{http_code}' http://127.0.0.1:18192/bereit)" = 200 ] \
    && [ "$(curl -s --max-time 10 -o /dev/null -w '%{http_code}' http://127.0.0.1:18191/health)" != 000 ]; do
    for d in $DIENSTE; do
      if [ "$(docker inspect -f '{{.RestartCount}}' "$(dc ps -aq "$d")" 2>/dev/null || echo 0)" -ge 3 ]; then
        echo "$d startet immer wieder neu. Log: docker logs --tail 50 oepnv-zweit-$d-1" >&2
        return 1
      fi
    done
    if [ "$(date +%s)" -ge "$ende" ]; then echo "Nach $NEU_WARTEN s nicht bereit. Log: docker logs --tail 50 oepnv-zweit-auskunft-1" >&2; return 1; fi
    sleep 2
  done
  # die Auswertungen lesen über Sichten, die ihre Datenbank beim Namen nennen
  frage "SELECT count() FROM $LAUFEND.ankunft_aktuell WHERE tag = today()" >/dev/null
}

# umstellen WEG HER ORDNER_WEG ORDNER_HER: die laufende Datenbank heißt danach WEG, HER wird die laufende. Die Ordner der
# Dienste wandern mit: die laufenden nach neuaufbau/ORDNER_WEG<name>, neuaufbau/ORDNER_HER<name> wird der laufende.
# Scheitert irgendein Schritt, bevor die öffentliche Seite wieder bereit ist, stellt rette den Stand davor her.
umstellen() {
  local o
  printf '%s\n' "$1" "$2" "$3" "$4" > "$OFFENER_TAUSCH"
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
  dienste_starten || fehler "Die öffentliche Seite wird nach dem Umbenennen nicht bereit."
  rm -f "$OFFENER_TAUSCH"
  trap - EXIT
}

# rette: den Stand vor einem abgebrochenen umstellen herstellen, von jedem Zwischenstand aus. Endet mit Fehler,
# denn der Tausch ist gescheitert; reparieren gibt für den Erfolg 0 an
rette() {
  trap - EXIT
  trap '' HUP INT TERM
  set +e
  local weg her ordner_weg ordner_her o n
  { read -r weg; read -r her; read -r ordner_weg; read -r ordner_her; } < "$OFFENER_TAUSCH"
  echo "$(date -u '+%F %T') Tausch abgebrochen, stelle den Stand davor her." >&2
  for n in $(seq 1 60); do
    frage "SELECT 1" >/dev/null 2>&1 && break
    [ "$n" != 1 ] || dc start clickhouse >/dev/null 2>&1
    if [ "$n" = 60 ]; then
      echo "ALARM: ClickHouse antwortet nicht, nichts zurückgestellt. Sobald sie läuft: neuaufbau.sh reparieren. $NOTWEG" >&2
      exit 1
    fi
    sleep 5
  done
  # shellcheck disable=SC2086
  dc stop $DIENSTE >/dev/null 2>&1
  if gibt_db "$weg"; then
    if gibt_db $LAUFEND; then frage "RENAME DATABASE $LAUFEND TO $her"; fi
    frage "RENAME DATABASE $weg TO $LAUFEND"
  fi
  for o in verarbeiter tage; do
    if [ -d "$ORDNER/$ordner_weg$o" ]; then
      if [ -d "$ZWEIT_DATEN/$o" ]; then mv "$ZWEIT_DATEN/$o" "$ORDNER/$ordner_her$o"; fi
      mv "$ORDNER/$ordner_weg$o" "$ZWEIT_DATEN/$o"
    fi
  done
  if dienste_starten; then
    rm -f "$OFFENER_TAUSCH"
    echo "$(date -u '+%F %T') Der Stapel läuft wieder wie vor dem Tausch." >&2
    exit "${1:-1}"
  else
    echo "ALARM: Auch der Stand davor wird nicht bereit. Erneut versuchen: neuaufbau.sh reparieren. $NOTWEG" >&2
  fi
  exit 1
}

tauschen() {
  gibt_db $NEU || fehler "$NEU gibt es nicht."
  gibt_db $ALT && fehler "$ALT gibt es noch; erst wegräumen."
  local letzter ab gestern heute p schlecht offene beginn seit vorher jetzt versuch deckt
  if [ -n "$(docker ps -q --filter name=oepnv-zweit-auskunft-b-)" ]; then fehler "Ein Ausrollen blieb unfertig, auskunft-b läuft noch. Erst ausrollen.sh."; fi
  dc config -q || fehler "compose.yml oder .env sind ungültig (Meldung oben), nichts getauscht."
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
  warte_aufgeholt 600 "$NEU_STILLSTAND"

  # Erst jetzt schreiben: Eine Fahrt wird endgültig, sobald sie vorbei ist, auch wenn ihr Ausfall noch nicht gelesen wäre.
  # Was ein früherer Versuch für diese Tage schrieb, zählt nicht.
  mapfile -t offene < <(for ((i = 0; i <= NEU_OFFEN_TAGE; i++)); do date -u -d "$ab +$i day" +%F; done)
  verwerfen "${offene[@]}"
  echo "$(date -u '+%F %T') $ab bis heute mit dem aktuellen Fahrplan schreiben, Fahrplan und Tage für einen schnellen Start ablegen"
  export NEU_VORLADEN=true NEU_AB_TAG=$ab NEU_TAKT=$NEU_TAKT_ENDE NEU_TAGE=9
  for versuch in 1 2 3; do
    auskunft_starten
    seit=$(date +%s) vorher=""
    while :; do
      sleep 10
      # Tage mit Stand, Sekunden seit dem letzten Stand, Tage mit abweichender Verdichtung
      jetzt=$(frage "SELECT uniqExactIf(tag, tag < '$heute'), dateDiff('second', max(geschrieben), now()) >= $NEU_RUHE FROM $NEU.ankunft_lauf WHERE tag >= '$ab'")
      if [ "$jetzt" = "$((NEU_OFFEN_TAGE - 1))"$'\t'1 ] \
        && [ "$(curl -s -o /dev/null -w '%{http_code}' --max-time 10 "http://127.0.0.1:${NEU_PORT_AUSKUNFT:-18292}/bereit")" = 200 ] \
        && [ -z "$(rueckstand 600)" ]; then break; fi
      if [ "$jetzt" != "$vorher" ]; then vorher=$jetzt seit=$(date +%s); fi
      if [ $(($(date +%s) - seit)) -gt "$NEU_STILLSTAND" ]; then
        dcn logs --tail 20 auskunft >&2 || true
        fehler "Seit $NEU_STILLSTAND s kein Fortschritt (Protokoll oben; Rückstand: $(rueckstand 600 | paste -sd,)). Nichts getauscht."
      fi
    done
    dcn stop auskunft verarbeiter >/dev/null 2>&1
    schlecht=$(schlechte_tage "$(plan_tage "$ab" "$gestern")" offen)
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
