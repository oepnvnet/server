#!/usr/bin/env bash
# Die ganze Geschichte aus dem Rohspeicher in einer zweiten Datenbank aufbauen, neben der laufenden, und dann tauschen.
#
#   sudo bash /opt/oepnv-zweit/repo/deploy/zweit/neuaufbau.sh <Befehl>
#
#   beginnen     Datenbank fahrtenschreiber_neu anlegen und den Verarbeiter dafür starten (alle Quellen ab ihrem ersten Tag)
#   stand        wie weit Quellen und Fakten sind, Speicher und Platte
#   fakten       Fakten aller abgeschlossenen Tage schreiben, jeden Tag mit dem Fahrplan, der damals galt. Hält den
#                Verarbeiter so lange an. Nach einem Abbruch erneut aufrufen: fertige Tage bleiben
#   vergleich    Fakten je Tag in beiden Datenbanken
#   tauschen     letzte Tage schreiben, dann die Datenbanken umbenennen und den Stapel mit der neuen starten. Die öffentliche
#                Seite steht dabei kurz. Wird sie nicht gesund, tauscht das Skript von selbst zurück
#   zurueck      wieder die alte Datenbank einsetzen (fahrtenschreiber_alt)
#   abbrechen    den Neuaufbau verwerfen: Dienste entfernen, fahrtenschreiber_neu löschen (nur mit --ja)
#
# Die laufenden Dienste merken bis „tauschen“ nichts außer der Last. Grenzen: NEU_VERARBEITER_CPUS (3), _SPEICHER (5g),
# _GOMEMLIMIT (4000MiB), NEU_AUSKUNFT_SPEICHER (4608m), NEU_AUSKUNFT_GOMEMLIMIT (3500MiB) in der Umgebung.
set -euo pipefail
cd "$(dirname "$(readlink -f "$0")")"
# shellcheck disable=SC1091
. ./lib.sh

: "${NEU_AB:=2026-10-06}"          # erster Tag der Fakten
: "${NEU_OFFEN_TAGE:=5}"           # so viele jüngste Tage schreibt erst „tauschen“ (ein Tag schließt nach bis zu vier Tagen)
: "${NEU_STILLSTAND:=2700}"        # Sekunden ohne einen fertigen Tag, bevor „fakten“ abbricht
: "${NEU_PLATTE_GB:=100}"          # so viel muss auf der Datenplatte frei sein
: "${NEU_FAHRPLAN:=delfi_original_gtfs}" # auskunft.fahrplan_quelle
LAUFEND=fahrtenschreiber NEU=fahrtenschreiber_neu ALT=fahrtenschreiber_alt
export NEU_DATENBANK=$NEU
ORDNER="$ZWEIT_DATEN/neuaufbau"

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

# zurueckliegend: Quellen, deren Stand in der neuen Datenbank mehr als $1 Sekunden hinter der laufenden liegt
zurueckliegend() {
  frage "SELECT l.quelle, dateDiff('second', n.letzte, l.letzte)
    FROM (SELECT quelle, max(letzte_zeit) AS letzte FROM $LAUFEND.verarbeitung_stand GROUP BY quelle) AS l
    LEFT JOIN (SELECT quelle, max(letzte_zeit) AS letzte FROM $NEU.verarbeitung_stand GROUP BY quelle) AS n ON n.quelle = l.quelle
    WHERE dateDiff('second', n.letzte, l.letzte) > $1 ORDER BY 2 DESC"
}

fertige_tage() { # VON BIS
  frage "SELECT count() FROM (SELECT tag FROM $NEU.ankunft_lauf WHERE tag BETWEEN '$1' AND '$2' GROUP BY tag HAVING argMax(abgeschlossen, geschrieben) = 1)"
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
  echo "Fakten: $(frage "SELECT concat(toString(count()), ' Tage fertig, ', toString(min(tag)), ' bis ', toString(max(tag))) FROM (SELECT tag FROM $NEU.ankunft_lauf GROUP BY tag HAVING argMax(abgeschlossen, geschrieben) = 1)")"
  frage "SELECT database, formatReadableSize(sum(bytes_on_disk)) FROM system.parts WHERE active AND database LIKE 'fahrtenschreiber%' GROUP BY database ORDER BY database"
  echo "Abgewiesen wegen Speicher in der letzten Stunde: $(frage "SELECT count() FROM system.query_log WHERE event_time > now() - 3600 AND event_date >= yesterday() AND exception_code = 241")"
  df -h --output=avail,pcent "$ZWEIT_DATEN" | tail -1 | awk '{print "Platte: " $1 " frei, " $2 " belegt"}'
  awk '/MemAvailable/ {printf "Speicher der VM: %.1f GiB verfügbar\n", $2/1048576}' /proc/meminfo
  docker stats --no-stream --format '{{.Name}}  {{.CPUPerc}}  {{.MemUsage}}' | grep -E 'oepnv-zweit' || true
}

# auskunft_starten: mit den Angaben NEU_* der Umgebung neu erstellen
auskunft_starten() { dcn up -d --force-recreate --no-deps auskunft 2>&1 | grep -iE 'error|fehler' || true; }

fakten() {
  gibt_db $NEU || fehler "$NEU gibt es nicht. Beginnen mit „beginnen“."
  local rest versionen letzter n i von bis soll ist vorher seit
  rest=$(zurueckliegend 7200)
  [ -z "$rest" ] || fehler "Der Verarbeiter hat noch nicht aufgeholt (Quelle, Sekunden): $(printf '%s' "$rest" | tr '\n\t' '; ')"
  letzter=$(date -u -d "-$NEU_OFFEN_TAGE days" +%F)
  mapfile -t versionen < <(frage "SELECT toDate(min(abgerufen)) AS d FROM $NEU.gtfs_version WHERE quelle = '$NEU_FAHRPLAN' GROUP BY version ORDER BY d" | sort -u)
  [ "${#versionen[@]}" -gt 0 ] || fehler "In $NEU liegt kein Fahrplan von $NEU_FAHRPLAN."
  # nicht beide zugleich: zusammen passen sie nicht in den freien Speicher
  dcn stop verarbeiter >/dev/null 2>&1
  trap 'dcn stop auskunft >/dev/null 2>&1; dcn rm -f auskunft >/dev/null 2>&1; dcn up -d verarbeiter >/dev/null 2>&1' EXIT
  n=${#versionen[@]}
  for ((i = 0; i < n; i++)); do
    von=${versionen[$i]}
    [ "$i" -gt 0 ] || von=$NEU_AB # vor dem ersten Fahrplan gilt der erste
    [ "$von" \> "$NEU_AB" ] || von=$NEU_AB
    bis=$letzter
    if [ $((i + 1)) -lt "$n" ]; then bis=$(date -u -d "${versionen[$((i + 1))]} -1 day" +%F); fi
    [ "$bis" \< "$letzter" ] || bis=$letzter
    [ "$von" \> "$bis" ] && continue
    soll=$((($(date -u -d "$bis" +%s) - $(date -u -d "$von" +%s)) / 86400 + 1))
    ist=$(fertige_tage "$von" "$bis")
    echo "$(date -u '+%F %T') Fahrplan vom ${versionen[$i]}: $von bis $bis, $ist von $soll Tagen fertig"
    [ "$ist" -lt "$soll" ] || continue
    NEU_FAHRPLAN_STAND=${versionen[$i]} NEU_AB_TAG=$von NEU_BIS_TAG=$bis auskunft_starten
    vorher=$ist seit=$(date +%s)
    while [ "$ist" -lt "$soll" ]; do
      sleep 10
      ist=$(fertige_tage "$von" "$bis")
      if [ "$ist" != "$vorher" ]; then
        echo "$(date -u '+%F %T')   $ist von $soll"
        vorher=$ist seit=$(date +%s)
      elif [ $(($(date +%s) - seit)) -gt "$NEU_STILLSTAND" ]; then
        dcn logs --tail 20 auskunft >&2 || true
        fehler "Seit $NEU_STILLSTAND s kein fertiger Tag (Protokoll oben). Danach erneut „fakten“ aufrufen; fertige Tage bleiben."
      fi
    done
  done
  echo "$(date -u '+%F %T') Fakten bis $letzter fertig. Der Verarbeiter läuft wieder."
}

vergleich() {
  local db=$ALT
  gibt_db $ALT || db=$NEU
  echo "Tag, Zeilen in $LAUFEND, Zeilen in $db, Anteil mit Echtzeit in beiden (%)"
  frage "SELECT tag, sumIf(n, d = 1), sumIf(n, d = 2), round(100 * sumIf(e, d = 1) / sumIf(n, d = 1), 1), round(100 * sumIf(e, d = 2) / sumIf(n, d = 2), 1)
    FROM (SELECT tag, 1 AS d, count() AS n, countIf(echtzeit) AS e FROM $LAUFEND.ankunft GROUP BY tag
      UNION ALL SELECT tag, 2, count(), countIf(echtzeit) FROM $db.ankunft GROUP BY tag) GROUP BY tag ORDER BY tag"
}

# umstellen WEG HER ORDNER_WEG ORDNER_HER: die laufende Datenbank heißt danach WEG, HER wird die laufende. Die Ordner der
# Dienste wandern mit: die laufenden nach neuaufbau/ORDNER_WEG<name>, neuaufbau/ORDNER_HER<name> wird der laufende.
# Bricht ein Schritt ab, stellt rette den Stand davor her und startet die Dienste wieder.
umstellen() {
  local o
  trap 'echo "Tausch abgebrochen, stelle den Stand davor her." >&2; rette '"'$1' '$2' '$3' '$4'" EXIT
  dc stop auskunft verarbeiter >/dev/null 2>&1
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
  trap - EXIT
  dc up -d verarbeiter auskunft >/dev/null 2>&1
}

rette() { # dieselben Angaben wie umstellen; geht von jedem Zwischenstand aus zurück
  local o
  trap - EXIT
  set +e
  if gibt_db "$1"; then
    if gibt_db $LAUFEND; then frage "RENAME DATABASE $LAUFEND TO $2"; fi
    frage "RENAME DATABASE $1 TO $LAUFEND"
  fi
  for o in verarbeiter tage; do
    if [ -d "$ORDNER/$3$o" ]; then
      if [ -d "$ZWEIT_DATEN/$o" ]; then mv "$ZWEIT_DATEN/$o" "$ORDNER/$4$o"; fi
      mv "$ORDNER/$3$o" "$ZWEIT_DATEN/$o"
    fi
  done
  dc up -d verarbeiter auskunft >/dev/null 2>&1
  if ZWEIT_DIENSTE="verarbeiter auskunft" gesund_warten; then echo "Der Stapel läuft wieder wie vor dem Tausch." >&2; fi
  exit 1
}

tauschen() {
  gibt_db $NEU || fehler "$NEU gibt es nicht."
  gibt_db $ALT && fehler "$ALT gibt es noch; erst wegräumen."
  local offen letzter rest beginn ende
  letzter=$(date -u -d "-$NEU_OFFEN_TAGE days" +%F)
  offen=$(frage "SELECT count() FROM (SELECT tag FROM $LAUFEND.ankunft_lauf GROUP BY tag HAVING argMax(abgeschlossen, geschrieben) = 1) WHERE tag <= '$letzter' AND tag NOT IN (SELECT tag FROM $NEU.ankunft_lauf GROUP BY tag HAVING argMax(abgeschlossen, geschrieben) = 1)")
  [ "$offen" = 0 ] || fehler "$offen Tage sind in der laufenden Datenbank fertig, in der neuen nicht. Erst „fakten“."

  echo "$(date -u '+%F %T') Letzte Tage mit dem aktuellen Fahrplan schreiben, Fahrplan und Tage für einen schnellen Start ablegen"
  dcn up -d verarbeiter >/dev/null 2>&1
  NEU_VORLADEN=true NEU_AB_TAG=$(date -u -d "$letzter +1 day" +%F) auskunft_starten
  ende=$(($(date +%s) + NEU_STILLSTAND))
  until [ "$(frage "SELECT uniqExact(tag) FROM $NEU.ankunft_lauf WHERE tag > '$letzter' AND tag < today()")" -ge $((NEU_OFFEN_TAGE - 1)) ] \
    && [ "$(curl -s -o /dev/null -w '%{http_code}' --max-time 10 "http://127.0.0.1:${NEU_PORT_AUSKUNFT:-18292}/bereit")" = 200 ] && rest=$(zurueckliegend 600) && [ -z "$rest" ]; do
    [ "$(date +%s)" -lt "$ende" ] || fehler "Die neue Datenbank ist nach $NEU_STILLSTAND s nicht auf dem Stand der laufenden (Quelle, Sekunden: ${rest:-keine}). Nichts getauscht; „stand“ und die Logs von oepnv-zweit-neu prüfen."
    sleep 10
  done
  dcn stop auskunft verarbeiter >/dev/null 2>&1

  beginn=$(date +%s)
  echo "$(date -u '+%F %T') Tausch beginnt, die öffentliche Seite steht"
  umstellen $ALT $NEU vorher- ""
  if ZWEIT_DIENSTE="verarbeiter auskunft" gesund_warten; then
    dcn rm -f auskunft verarbeiter >/dev/null 2>&1
    echo "$(date -u '+%F %T UTC') Neuaufbau eingesetzt, Unterbrechung $(($(date +%s) - beginn)) s" | tee -a "$ZWEIT_WURZEL/ausrollen.log"
    echo "Zurück: neuaufbau.sh zurueck. Die alte Datenbank bleibt als $ALT, bis jemand sie löscht."
  else
    echo "Die Auskunft wird mit der neuen Datenbank nicht gesund, tausche zurück." >&2
    zurueck
    exit 1
  fi
}

zurueck() {
  gibt_db $ALT || fehler "$ALT gibt es nicht, kein Stand zum Zurückkehren."
  umstellen $NEU $ALT "" vorher-
  ZWEIT_DIENSTE="verarbeiter auskunft" gesund_warten || fehler "Auch die alte Datenbank wird nicht gesund. Logs: docker logs --tail 50 oepnv-zweit-auskunft-1"
  echo "$(date -u '+%F %T UTC') alte Datenbank wieder eingesetzt" | tee -a "$ZWEIT_WURZEL/ausrollen.log"
  echo "Sie holt die Zeit seit dem Tausch aus dem Rohspeicher nach. Besuche seit dem Tausch stehen nur in $NEU.nutzung."
}

abbrechen() {
  [ "${1:-}" = --ja ] || fehler "„abbrechen“ löscht $NEU und $ORDNER. Mit --ja bestätigen."
  dcn down >/dev/null 2>&1 || true
  frage "DROP DATABASE IF EXISTS $NEU SYNC"
  rm -rf "${ORDNER:?}/verarbeiter" "${ORDNER:?}/tage"
  echo "Neuaufbau verworfen."
}

[ "$(id -u)" = 0 ] || fehler "Mit sudo aufrufen."
befehl=${1:-}
case "$befehl" in
  beginnen | fakten | tauschen | zurueck | abbrechen)
    exec 9>"$ZWEIT_SPERRE"
    flock -n 9 || fehler "Ein Ausrollen oder Neuaufbau läuft gerade (Sperre $ZWEIT_SPERRE)."
    shift
    "$befehl" "$@"
    ;;
  stand | vergleich) "$befehl" ;;
  *) sed -n '2,17p' "$0" | sed 's/^# \{0,1\}//'; exit 2 ;;
esac
