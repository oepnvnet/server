#!/usr/bin/env bash
# Vergleicht den zweiten Stapel mit dem laufenden für einen UTC-Tag.
#
#   sudo bash /opt/oepnv-zweit/repo/deploy/zweit/vergleich.sh <JJJJ-MM-TT> [tabellen|anfragen|roh]
#
# Ohne zweite Angabe laufen alle drei Teile:
#   tabellen  Zeilen und Prüfsumme je Tabelle und Quelle in beiden ClickHouse-Datenbanken, über die stabilen Spalten
#             (ohne Einfügezeiten). Änderungsprotokolle: die Zeilen aus den Abrufen des Tages, die großen je Stunde,
#             dazu doppelte Zeilen und Zeilen, die nur eine Seite hat. Tabellen mit Endstand (Replacing): der Stand je
#             Schlüssel am Ende des Tages (argMax nach der Versionsspalte), in Scheiben nach dem Hash des Schlüssels,
#             unabhängig davon, ob ClickHouse schon zusammengeführt hat. Fakten (ankunft*): ebenso; sie gelten erst als
#             fertig, wenn ankunft_lauf den Tag auf beiden Seiten abgeschlossen hat, vorher stehen sie als „vorläufig“
#             da. GTFS: je Version, die der zweite Stapel kennt. Nicht verglichen: Zustand (verarbeitung_stand),
#             Besucher (nutzung), Zwischenspeicher (reise_*), gtfs_fahrtinhalt (über den Inhalts-Hash in gtfs_fahrt).
#   anfragen  die Antworten der öffentlichen Lese-Schnittstellen beider Auskünfte auf die Anfragen in
#             vergleich-anfragen.txt, auf den Tag festgelegt; JSON wird sortiert und ohne Laufzeitfelder verglichen.
#   roh       Antworten je Quelle in beiden Rohspeichern, nur für die Quellen, die der zweite Stapel selbst abruft.
#             Die Abrufe liegen zeitlich versetzt, gleich heißt hier: Zahl der Antworten weicht höchstens 2 % ab.
#
# Ausgabe: je Teil eine Zeile „gleich / verschieden“, darunter jede Abweichung. Alles steht in
# /opt/oepnv-zweit/vergleich/<Tag>/zusammenfassung.tsv (Teil, was, Quelle, live, zweit, Ergebnis, Hinweis); ein Lauf nur
# über einzelne Teile oder Tabellen ersetzt dort nur deren Zeilen. Einzelheiten je Tabelle und Anfrage liegen daneben.
# Rückgabe 0 bei voller Gleichheit, 1 bei einer Abweichung, 2 bei einem Fehler.
#
# Kosten für den laufenden Stapel: lesende Abfragen mit readonly, max_threads 2 und höchstens 2 GB Speicher, eine nach
# der anderen, große Tabellen in Scheiben; die Anfragen gehen einzeln an den internen Port der laufenden Auskunft.
# Scheitert eine Abfrage am Speicher (Code 241) oder an der Verbindung, folgt sie nach einer Pause noch einmal
# (VERGLEICH_VERSUCHE, Vorgabe 5; VERGLEICH_PAUSE Sekunden, Vorgabe 30, wächst je Versuch).
#
# VERGLEICH_TABELLEN="tabelle1 tabelle2" beschränkt den Teil tabellen auf diese Tabellen.
# VERGLEICH_ZEILEN=0 lässt die Suche nach Zeilen weg, die nur eine Seite hat (sie liest abweichende Scheiben noch einmal).
#
# Prüfen, dass der Vergleich Abweichungen findet: VERGLEICH_STOERUNG=1 ändert bei jeder dritten Anfrage die Anfrage an
# den zweiten Stapel (anderer Tag) und muss „verschieden“ melden.
set -euo pipefail
cd "$(dirname "$(readlink -f "$0")")"
# shellcheck disable=SC1091
. ./lib.sh
: "${LIVE_CLICKHOUSE:=deploy-clickhouse-1}"
: "${ZWEIT_CLICKHOUSE:=oepnv-zweit-clickhouse-1}"
: "${LIVE_AUSKUNFT:=127.0.0.1:8082}"
: "${ZWEIT_AUSKUNFT:=127.0.0.1:18192}"
: "${VERGLEICH_ORDNER:=$ZWEIT_WURZEL/vergleich}"
: "${VERGLEICH_VERSUCHE:=5}"
: "${VERGLEICH_PAUSE:=30}"
: "${VERGLEICH_ZEILEN:=1}"
ROH_QUELLEN="callabike callabike_stammdaten dwd_warnungen openstation_netex openstation_siri"

tag="${1:-}"
[[ "$tag" =~ ^[0-9]{4}-[0-9]{2}-[0-9]{2}$ ]] || { sed -n '2,36p' "$0"; exit 2; }
teile="${2:-tabellen anfragen roh}"
morgen=$(date -u -d "$tag +1 day" +%F)
ordner="$VERGLEICH_ORDNER/$tag"
install -d -m 755 "$ordner" "$ordner/sql"
zusammenfassung="$ordner/zusammenfassung.tsv"
neu="$ordner/zusammenfassung.neu"
: > "$neu"
abweichung=0

# sql <container> <sql-datei> <ergebnis-datei>: SQL aus der Datei ausführen, Ergebnis als TSV. Die Datei wird je Versuch
# neu gelesen; das Ergebnis steht erst nach einem gelungenen Versuch in der Ergebnisdatei.
sql() {
  local c=$1 datei=$2 ergebnis=$3 versuch=1
  while :; do
    if docker exec -i "$c" sh -c 'p="${CLICKHOUSE_PASSWORD:-$CLICKHOUSE_PASSWORT}"; u="${CLICKHOUSE_USER:-fahrtenschreiber}"
      exec clickhouse-client --user "$u" --password "$p" -d fahrtenschreiber --readonly 1 --max_threads 2 \
        --max_memory_usage 2000000000 --max_execution_time 900 --format TSV' < "$datei" > "$ergebnis.teil" 2> "$ergebnis.fehler"; then
      mv "$ergebnis.teil" "$ergebnis"; rm -f "$ergebnis.fehler"; return 0
    fi
    if [ "$versuch" -ge "$VERGLEICH_VERSUCHE" ] ||
      ! grep -qE 'MEMORY_LIMIT_EXCEEDED|Code: (241|209|210|159|394)\b|Connection refused|Timeout exceeded|Broken pipe' "$ergebnis.fehler"; then
      echo "Abfrage an $c gescheitert (Versuch $versuch, SQL in $datei): $(head -c 400 "$ergebnis.fehler")" >&2
      return 1
    fi
    echo "Abfrage an $c, Versuch $versuch gescheitert, nächster in $((VERGLEICH_PAUSE * versuch)) s: $(head -c 200 "$ergebnis.fehler")" >&2
    sleep $((VERGLEICH_PAUSE * versuch))
    versuch=$((versuch + 1))
  done
}
# sqlq <container> <sql>: kurze Abfrage, Ergebnis auf stdout
sqlq() {
  local d
  d=$(mktemp "$ordner/sql/q.XXXXXX")
  printf '%s' "$2" > "$d"
  sql "$1" "$d" "$d.aus" && cat "$d.aus"
  rm -f "$d" "$d.aus"
}
# beide <stamm> <sql>: dieselbe Abfrage an beide Seiten (die des zweiten Stapels mit übersetzten GTFS-Versionen),
# Ergebnisse in <stamm>.live und <stamm>.zweit
beide() {
  printf '%s' "$2" > "$1.sql.live"
  zweit_sicht "$2" > "$1.sql.zweit"
  sql "$LIVE_CLICKHOUSE" "$1.sql.live" "$1.live" && sql "$ZWEIT_CLICKHOUSE" "$1.sql.zweit" "$1.zweit"
}

# GTFS-Versionen: Die Version ist der Hash des ZIP. Der zweite Stapel liest ältere ZIP-Antworten neu gepackt aus dem
# Rohspeicher und vergibt so andere Versionen für denselben Abruf (oepnvnet/server#39). Zuordnung über Quelle, Strom
# und Abrufzeit; auf der Seite des zweiten Stapels werden version und fahrplan in die Werte des laufenden übersetzt.
versionen_zuordnen() {
  local q="SELECT concat(quelle, '|', strom, '|', toString(abgerufen)), quelle, version FROM gtfs_version FINAL"
  LC_ALL=C join -t $'\t' <(sqlq "$ZWEIT_CLICKHOUSE" "$q" | LC_ALL=C sort) <(sqlq "$LIVE_CLICKHOUSE" "$q" | LC_ALL=C sort) \
    | awk -F'\t' '$3 != $5 { print $2 "\t" $3 "\t" $5 }' > "$ordner/versionen.tsv"
  liste() { awk -F'\t' -v s="$1" 'BEGIN { printf "[" } { v = (s == 0) ? $2 : (s == 1) ? $3 : (s == 2) ? $1 " " $2 : $1 " " $3
    printf "%s\x27%s\x27", (NR > 1 ? "," : ""), v } END { printf "]" }' "$ordner/versionen.tsv"; }
  ZWEIT_VERSION="transform(version, $(liste 0), $(liste 1), version)"
  ZWEIT_FAHRPLAN="transform(fahrplan, $(liste 2), $(liste 3), fahrplan)"
  export ZWEIT_VERSION ZWEIT_FAHRPLAN
}
# zweit_sicht <SQL>: die Spalten version und fahrplan des zweiten Stapels in die Werte des laufenden übersetzen
zweit_sicht() {
  if [ ! -s "$ordner/versionen.tsv" ]; then printf '%s' "$1"; return; fi
  printf '%s' "$1" | perl -pe 's/(?<![\w.])version(?![\w\x27])/$ENV{ZWEIT_VERSION}/g; s/(?<![\w.])fahrplan(?![\w\x27])/$ENV{ZWEIT_FAHRPLAN}/g'
}

spalten() { # spalten <tabelle> <ohne,komma,getrennt>: gemeinsame Spalten beider Seiten ohne die genannten
  local t=$1 ohne=$2 q
  q="SELECT name FROM system.columns WHERE database = 'fahrtenschreiber' AND table = '$t' AND name NOT IN ('$(sed "s/,/','/g" <<<"$ohne")') ORDER BY position"
  LC_ALL=C comm -12 <(sqlq "$LIVE_CLICKHOUSE" "$q" | LC_ALL=C sort) <(sqlq "$ZWEIT_CLICKHOUSE" "$q" | LC_ALL=C sort) | paste -sd, -
}
hat_quelle() { sqlq "$ZWEIT_CLICKHOUSE" "SELECT count() FROM system.columns WHERE database = 'fahrtenschreiber' AND table = '$1' AND name = 'quelle'"; }
schluessel_von() { sqlq "$ZWEIT_CLICKHOUSE" "SELECT sorting_key FROM system.tables WHERE database = 'fahrtenschreiber' AND name = '$1'"; }
# version_von <tabelle>: Versionsspalte von ReplacingMergeTree(<spalte>), leer ohne
version_von() { sqlq "$ZWEIT_CLICKHOUSE" "SELECT extract(engine_full, 'ReplacingMergeTree\\\\((\\\\w+)\\\\)') FROM system.tables WHERE database = 'fahrtenschreiber' AND name = '$1'"; }

# Tabellen: name|art|bedingung|ohne|scheiben|eingrenzung
#   art log: Zeilen mit Abrufzeit des Tages, scheiben 24 = je Stunde von abgerufen; stand: Endstand je Schlüssel bis
#   Tagesende; schluessel: Endstand je Schlüssel; final: klein, mit FINAL. eingrenzung: zusätzliche Bedingung, damit
#   der Primärschlüssel greift (gleich auf beiden Seiten, ändert die verglichene Menge nicht).
TABELLEN="
echtzeit_aenderung|log|toDate(abgerufen) = '$tag'||24|start_datum BETWEEN toDate('$tag') - 7 AND toDate('$tag') + 7
iris_aenderung|log|toDate(abgerufen) = '$tag'||24|betriebstag BETWEEN toDate('$tag') - 7 AND toDate('$tag') + 7
gbfs_fahrzeug|log|toDate(abgerufen) = '$tag'||24|
gbfs_station_status|log|toDate(abgerufen) = '$tag'||24|
gbfs_station|log|toDate(abgerufen) = '$tag'||1|
anlage_status|log|toDate(abgerufen) = '$tag'||1|
anlage|log|toDate(abgerufen) = '$tag'||1|
autobahn_ereignis|log|toDate(abgerufen) = '$tag'||1|
dokument|log|toDate(abgerufen) = '$tag'||1|
netex_bahnhof|log|toDate(abgerufen) = '$tag'||1|
netex_steig|log|toDate(abgerufen) = '$tag'||1|
echtzeit_fahrt|stand|start_datum = '$tag'|abgerufen|4|
iris_plan|stand|betriebstag = '$tag'|abgerufen|4|
iris_meldung|stand|toDate(abgerufen) = '$tag'|abgerufen|4|
meldung|stand|toDate(abgerufen) = '$tag'|abgerufen|1|
dwd_warnung|stand|toDate(abgerufen) = '$tag'|abgerufen|1|
betriebsereignis|final|toDate(zeit) = '$tag'||1|
quarantaene|final|tag = '$tag'|erfasst|1|
ankunft|schluessel|tag = '$tag'|geschrieben|16|
ankunft_lauf|final|tag = '$tag'|geschrieben,bis|1|
ankunft_bahnhof|log|tag = '$tag'||1|
ankunft_linie|log|tag = '$tag'||1|
ankunft_tag|log|tag = '$tag'||1|
"
# GTFS-Tabellen: Scheiben je Tabelle (gtfs_fahrt FINAL brauchte am 19.12.2026 im Ganzen 3,19 GiB)
GTFS_TABELLEN="gtfs_version:1 gtfs_fahrt:16 gtfs_haltestelle:2 gtfs_linie:1 gtfs_betreiber:1 gtfs_kalender:1 gtfs_kalender_ausnahme:2 gtfs_fahrtverlauf:4 gtfs_verlaufpunkt:16"

nur() { [ -z "${VERGLEICH_TABELLEN:-}" ] || [[ " $VERGLEICH_TABELLEN " == *" $1 "* ]]; }

# Fakten sind erst fertig, wenn beide Seiten den Tag abgeschlossen haben (ankunft_lauf.abgeschlossen = 1, etwa zwei
# Tage danach). Vorher hängen sie vom Zeitpunkt der letzten Runde ab.
fakten_stand() {
  local q="SELECT max(abgeschlossen) FROM ankunft_lauf FINAL WHERE tag = '$tag'" l z
  l=$(sqlq "$LIVE_CLICKHOUSE" "$q"); z=$(sqlq "$ZWEIT_CLICKHOUSE" "$q")
  if [ "$l" = 1 ] && [ "$z" = 1 ]; then FAKTEN="abgeschlossen"; else FAKTEN="vorläufig: abgeschlossen live ${l:-0}, zweit ${z:-0}"; fi
}

# vergleiche_scheiben <tabelle> <stamm> <hinweis>: Zeilen "quelle<TAB>scheibe<TAB>zeilen<TAB>summe<TAB>doppelt" beider
# Seiten je Quelle zu einer Zeile der Zusammenfassung; mit den Zählungen aus <stamm>.nur (nur_eine_seite)
vergleiche_scheiben() {
  local name=$1 stamm=$2 hinweis=$3
  LC_ALL=C join -t $'\t' -a1 -a2 -e '-' -o '0,1.2,1.3,1.4,2.2,2.3,2.4' \
    <(awk -F'\t' '{ print $1 "|" $2 "\t" $3 "\t" $4 "\t" $5 }' "$stamm.live" | LC_ALL=C sort) \
    <(awk -F'\t' '{ print $1 "|" $2 "\t" $3 "\t" $4 "\t" $5 }' "$stamm.zweit" | LC_ALL=C sort) > "$stamm.paare"
  awk -F'\t' -v t="$name" -v h="$hinweis" -v nur="${stamm}.nur" 'BEGIN { OFS = "\t"
      while ((getline zeile < nur) > 0) { split(zeile, f, "\t"); nl[f[1]] += f[2]; nz[f[1]] += f[3]; na[f[1]] += f[4]; gesucht[f[1]] = 1 } }
    { split($1, k, "|"); q = k[1]; if (!(q in l)) { l[q] = 0; z[q] = 0; dl[q] = 0; dz[q] = 0; anders[q] = 0 }
      l[q] += ($2 == "-") ? 0 : $2; z[q] += ($5 == "-") ? 0 : $5; dl[q] += ($4 == "-") ? 0 : $4; dz[q] += ($7 == "-") ? 0 : $7
      if ($2 != $5 || $3 != $6) anders[q]++ }
    END { for (q in l) {
      x = h
      if (dl[q] + dz[q] > 0) x = x (x ? "; " : "") "doppelt live " dl[q] ", zweit " dz[q]
      if (q in gesucht) x = x (x ? "; " : "") "nur live " nl[q] ", nur zweit " nz[q] (na[q] ? ", anders " na[q] : "")
      print "tabellen", t, q, l[q], z[q], (anders[q] ? "verschieden" : "gleich"), x } }' "$stamm.paare" >> "$neu"
}

# einzeln <stamm> <sql-ohne-scheibe> <scheiben-ausdruck> <n>: Abfrage je Scheibe an beide Seiten, Ergebnisse mit
# Scheibennummer gesammelt in <stamm>.live und <stamm>.zweit. Die Abfrage enthält __SCHEIBE__ für die Bedingung.
einzeln() {
  local stamm=$1 q=$2 ausdruck=$3 n=$4 i bed
  : > "$stamm.live"; : > "$stamm.zweit"
  for ((i = 0; i < n; i++)); do
    if [ "$n" = 1 ]; then bed=1; else bed="$ausdruck = $i"; fi
    beide "$stamm.s$i" "${q//__SCHEIBE__/$bed}" || return 1
    awk -F'\t' -v i="$i" 'BEGIN { OFS = "\t" } { print $1, i, $2, $3, ($4 == "" ? 0 : $4) }' "$stamm.s$i.live" >> "$stamm.live"
    awk -F'\t' -v i="$i" 'BEGIN { OFS = "\t" } { print $1, i, $2, $3, ($4 == "" ? 0 : $4) }' "$stamm.s$i.zweit" >> "$stamm.zweit"
    rm -f "$stamm.s$i.live" "$stamm.s$i.zweit" "$stamm.s$i.sql.live" "$stamm.s$i.sql.zweit"
  done
}

# nur_eine_seite <stamm> <sql-zeilen> <scheiben-ausdruck> <n>: für jede abweichende Scheibe die Zeilen (Hash, bei
# Endständen Schlüssel und Hash) beider Seiten holen und zählen, was nur links, nur rechts oder bei gleichem Schlüssel
# anders ist. Ergebnis je Quelle in <stamm>.nur (quelle, nur live, nur zweit, anders).
nur_eine_seite() {
  local stamm=$1 q=$2 ausdruck=$3 n=$4 zeile quelle scheibe bed d
  : > "$stamm.nur"
  [ "$VERGLEICH_ZEILEN" = 1 ] || return 0
  while IFS= read -r zeile; do
    # nicht mit IFS=Tab lesen: ein leerer Quellenname am Anfang ginge verloren
    quelle=${zeile%%$'\t'*}; scheibe=${zeile#*$'\t'}
    if [ "$n" = 1 ]; then bed=1; else bed="$ausdruck = $scheibe"; fi
    d="$stamm.z-$scheibe-${quelle//[^A-Za-z0-9_]/_}"
    beide "$d" "$(printf '%s' "${q//__SCHEIBE__/$bed}" | sed "s/__QUELLE__/'$quelle'/")" || return 1
    LC_ALL=C sort -o "$d.live" "$d.live"; LC_ALL=C sort -o "$d.zweit" "$d.zweit"
    if awk -F'\t' 'NF > 1 { f = 1 } END { exit !f }' "$d.live" "$d.zweit"; then
      # Schlüssel und Wert: nur auf einer Seite oder mit anderem Wert
      LC_ALL=C join -t $'\t' -a1 -a2 -e '-' -o '0,1.2,2.2' "$d.live" "$d.zweit" |
        awk -F'\t' -v q="$quelle" '$3 == "-" { l++ } $2 == "-" { z++ } $2 != "-" && $3 != "-" && $2 != $3 { a++ }
          END { print q "\t" l + 0 "\t" z + 0 "\t" a + 0 }' >> "$stamm.nur"
    else
      printf '%s\t%s\t%s\t0\n' "$quelle" "$(LC_ALL=C comm -23 "$d.live" "$d.zweit" | wc -l)" "$(LC_ALL=C comm -13 "$d.live" "$d.zweit" | wc -l)" >> "$stamm.nur"
    fi
    rm -f "$d".*
  done < "$stamm.abweichend"
}

tabellen() {
  local t art bed ohne n eing cols q quelle key ver agg hinweis ausdruck z
  if nur ankunft || nur ankunft_lauf || nur ankunft_bahnhof || nur ankunft_linie || nur ankunft_tag; then fakten_stand; fi
  while IFS='|' read -r t art bed ohne n eing; do
    [ -n "$t" ] || continue
    nur "$t" || continue
    cols=$(spalten "$t" "${ohne:-_}")
    [ -n "$cols" ] || { printf 'tabellen\t%s\t-\t-\t-\tfehlt\t\n' "$t" >> "$neu"; continue; }
    quelle=$([ "$(hat_quelle "$t")" = 1 ] && echo quelle || echo "'-'")
    [ -n "$eing" ] && bed="$bed AND $eing"
    hinweis=""; [[ "$t" == ankunft* ]] && hinweis=$FAKTEN
    stamm="$ordner/t-$t"
    case $art in
      log)
        ausdruck="toHour(abgerufen)"; [ "$n" = 1 ] && ausdruck=1
        q="SELECT $quelle, count(), sum(cityHash64(toString(tuple($cols)))), count() - uniqExact(cityHash64(toString(tuple($cols))))
           FROM $t WHERE $bed AND __SCHEIBE__ GROUP BY 1"
        z="SELECT cityHash64(toString(tuple($cols))) FROM $t WHERE $bed AND __SCHEIBE__ AND $quelle = __QUELLE__" ;;
      final)
        ausdruck=1
        q="SELECT $quelle, count(), sum(cityHash64(toString(tuple($cols)))) FROM $t FINAL WHERE $bed AND __SCHEIBE__ GROUP BY 1"
        z="SELECT cityHash64(toString(tuple($cols))) FROM $t FINAL WHERE $bed AND __SCHEIBE__ AND $quelle = __QUELLE__" ;;
      stand|schluessel)
        key=$(schluessel_von "$t"); ver=$(version_von "$t")
        agg="any(cityHash64(toString(tuple($cols))))"; [ -n "$ver" ] && agg="argMax(cityHash64(toString(tuple($cols))), $ver)"
        [ "$art" = stand ] && bed="$bed AND abgerufen < '$morgen'"
        ausdruck="cityHash64($key) % $n"
        q="SELECT q, count(), sum(cityHash64(k, h)) FROM (SELECT $quelle AS q, cityHash64($key) AS k, $agg AS h
           FROM $t WHERE $bed AND __SCHEIBE__ GROUP BY q, k) GROUP BY q"
        z="SELECT k, h FROM (SELECT cityHash64($key) AS k, $agg AS h FROM $t WHERE $bed AND __SCHEIBE__ AND $quelle = __QUELLE__ GROUP BY k)" ;;
    esac
    einzeln "$stamm" "$q" "$ausdruck" "$n" || { echo "FEHLER bei Tabelle $t" >&2; exit 2; }
    vergleiche_scheiben_vorbereiten "$stamm"
    nur_eine_seite "$stamm" "$z" "$ausdruck" "$n" || { echo "FEHLER bei Tabelle $t (Zeilen einer Seite)" >&2; exit 2; }
    vergleiche_scheiben "$t" "$stamm" "$hinweis"
  done <<<"$TABELLEN"

  # GTFS: alle Abrufe, die der zweite Stapel bis zum Ende des Tages verarbeitet hat, auf beiden Seiten. Version und Größe
  # hängen seit #39 am Inhalt statt am gepackten ZIP (#39); gegen ältere Stände zählen sie nicht. Die Tabellen
  # haben keine Versionsspalte: gleiche Schlüssel einer Version tragen gleiche Zeilen.
  local abrufe paar
  abrufe=$(sqlq "$ZWEIT_CLICKHOUSE" "SELECT DISTINCT concat(quelle, '|', strom, '|', toString(abgerufen)) FROM gtfs_version WHERE abgerufen < '$morgen'" \
    | awk 'BEGIN { printf "[" } { printf "%s\x27%s\x27", (NR > 1 ? "," : ""), $0 } END { printf "]" }')
  for paar in $GTFS_TABELLEN; do
    t=${paar%%:*}; n=${paar#*:}
    nur "$t" || continue
    ohne=_; [ "$t" = gtfs_version ] && ohne=groesse
    cols=$(spalten "$t" "$ohne"); key=$(schluessel_von "$t")
    ausdruck="cityHash64($key) % $n"; stamm="$ordner/t-$t"
    bed="(quelle, version) IN (SELECT quelle, version FROM gtfs_version FINAL WHERE has(${abrufe:-[]}, concat(quelle, '|', strom, '|', toString(abgerufen))))"
    q="SELECT q, count(), sum(cityHash64(k, h)) FROM (SELECT quelle AS q, cityHash64($key) AS k, any(cityHash64(toString(tuple($cols)))) AS h
       FROM $t WHERE $bed AND __SCHEIBE__ GROUP BY q, k) GROUP BY q"
    z="SELECT k, h FROM (SELECT cityHash64($key) AS k, any(cityHash64(toString(tuple($cols)))) AS h FROM $t WHERE $bed AND __SCHEIBE__ AND quelle = __QUELLE__ GROUP BY k)"
    einzeln "$stamm" "$q" "$ausdruck" "$n" || { echo "FEHLER bei Tabelle $t" >&2; exit 2; }
    vergleiche_scheiben_vorbereiten "$stamm"
    nur_eine_seite "$stamm" "$z" "$ausdruck" "$n" || { echo "FEHLER bei Tabelle $t (Zeilen einer Seite)" >&2; exit 2; }
    vergleiche_scheiben "$t" "$stamm" ""
  done
}

# vergleiche_scheiben_vorbereiten <stamm>: abweichende Scheiben bestimmen, bevor nach einzelnen Zeilen gesucht wird
vergleiche_scheiben_vorbereiten() {
  local stamm=$1
  : > "$stamm.nur"
  LC_ALL=C join -t $'\t' -a1 -a2 -e '-' -o '0,1.2,1.3,2.2,2.3' \
    <(awk -F'\t' '{ print $1 "|" $2 "\t" $3 "\t" $4 }' "$stamm.live" | LC_ALL=C sort) \
    <(awk -F'\t' '{ print $1 "|" $2 "\t" $3 "\t" $4 }' "$stamm.zweit" | LC_ALL=C sort) |
    awk -F'\t' '$2 != $4 || $3 != $5 { split($1, k, "|"); print k[1] "\t" k[2] }' > "$stamm.abweichend"
}

anfragen() {
  local programm
  programm=$(cat <<'PY'
import gzip, hashlib, json, sys, urllib.request, urllib.error, datetime
tag, live, zweit, ordner, stoerung = sys.argv[1:6]
# GTFS-Versionen des zweiten Stapels -> laufender Stapel (versionen.tsv, oepnvnet/server#39)
ABBILD = {}
try:
    for z in open(ordner + "/versionen.tsv"):
        q, vz, vl = z.rstrip(chr(10)).split(chr(9))
        ABBILD[vz] = vl
except FileNotFoundError:
    pass
vortag = (datetime.date.fromisoformat(tag) - datetime.timedelta(days=1)).isoformat()
# Felder, die je Aufruf anders sind (Laufzeit, Zeitpunkt der Antwort), nicht der Inhalt
FLUECHTIG = {"millisekunden", "ms", "dauer_ms", "dauer", "sekunden", "erzeugt", "jetzt", "gerechnet", "zeitpunkt",
             "laufzeit", "abfrage_ms", "zwischengespeichert", "zwischenspeicher", "cache", "alter_s"}
# Listen ohne feste Reihenfolge: GeoJSON-Objekte der Karte; „wacklig“ von /karte/anschluesse (oepnvnet/server#27);
# „anlagen“ von /muster/anlagen (gleich beschriebene Aufzüge tauschten bis 0.14 die Plätze, #103)
OHNE_REIHENFOLGE = {"features", "wacklig", "anlagen"}

def hole(adresse, methode, pfad, koerper):
    daten = koerper.encode() if koerper else None
    r = urllib.request.Request("http://" + adresse + pfad, data=daten, method=methode,
                               headers={"Accept-Encoding": "gzip", "Content-Type": "application/json"})
    try:
        with urllib.request.urlopen(r, timeout=300) as a:
            status, roh, enc = a.status, a.read(), a.headers.get("Content-Encoding", "")
    except urllib.error.HTTPError as e:
        status, roh, enc = e.code, e.read(), e.headers.get("Content-Encoding", "")
    if enc == "gzip":
        roh = gzip.decompress(roh)
    return status, roh

def normal(x):
    if isinstance(x, dict):
        return {k: (sorted((normal(e) for e in v), key=lambda e: json.dumps(e, sort_keys=True))
                    if k in OHNE_REIHENFOLGE and isinstance(v, list) else normal(v))
                for k, v in sorted(x.items()) if k not in FLUECHTIG}
    if isinstance(x, list):
        return [normal(v) for v in x]
    return x

def blaetter(x, pfad="", aus=None):
    aus = {} if aus is None else aus
    if isinstance(x, dict):
        for k, v in x.items(): blaetter(v, pfad + "." + k, aus)
    elif isinstance(x, list):
        for i, v in enumerate(x): blaetter(v, pfad + "[%d]" % i, aus)
    else:
        aus[pfad] = x
    return aus

def abbilden(x):
    if isinstance(x, dict):
        return {k: abbilden(v) for k, v in x.items()}
    if isinstance(x, list):
        return [abbilden(v) for v in x]
    if isinstance(x, str):
        for vz, vl in ABBILD.items():
            x = x.replace(vz, vl)
    return x

def form(status, roh, zweite=False):
    try:
        d = json.loads(roh)
        return status, normal(abbilden(d) if zweite else d)
    except ValueError:
        pass
    try:  # Text wie CSV (/erkunden/pivot): Zeile für Zeile vergleichen
        zeilen = roh.decode("utf-8").splitlines()
        return status, {"zeilen": abbilden(zeilen) if zweite else zeilen}
    except UnicodeDecodeError:
        return status, "sha256:" + hashlib.sha256(roh).hexdigest()

nr = 0
for zeile in sys.stdin:
    zeile = zeile.strip()
    if not zeile or zeile.startswith("#"):
        continue
    nr += 1
    teile = zeile.split(" ", 2)
    methode, pfad = teile[0], teile[1].replace("{tag}", tag).replace("{vortag}", vortag)
    koerper = teile[2].replace("{tag}", tag).replace("{vortag}", vortag) if len(teile) > 2 else ""
    pfad2, koerper2 = pfad, koerper
    if stoerung == "1" and nr % 3 == 0:
        pfad2, koerper2 = pfad.replace(tag, vortag), koerper.replace(tag, vortag)
    try:
        a = form(*hole(live, methode, pfad, koerper))
        b = form(*hole(zweit, methode, pfad2, koerper2), zweite=True)
    except Exception as e:
        print("anfragen\t%s %s\t-\t-\t-\tfehler: %s\t" % (methode, pfad, e))
        continue
    with open("%s/a-%02d.json" % (ordner, nr), "w") as f:
        json.dump({"anfrage": zeile, "live": {"status": a[0], "antwort": a[1]}, "zweit": {"status": b[0], "antwort": b[1]}}, f, ensure_ascii=False, indent=1)
    if a == b:
        print("anfragen\t%s %s\t-\t%d\t%d\tgleich\t" % (methode, pfad, a[0], b[0]))
        continue
    la, lb = blaetter(a[1]), blaetter(b[1])
    anders = sorted(k for k in set(la) | set(lb) if la.get(k) != lb.get(k))
    beispiel = ", ".join(anders[:3])
    print("anfragen\t%s %s\t%d Werte anders (%s)\t%d\t%d\tverschieden\t" % (methode, pfad, len(anders), beispiel, a[0], b[0]))
PY
)
  python3 -c "$programm" "$tag" "$LIVE_AUSKUNFT" "$ZWEIT_AUSKUNFT" "$ordner" "${VERGLEICH_STOERUNG:-0}" \
    < vergleich-anfragen.txt >> "$neu"
}

roh() {
  local q args_l=() args_z=()
  for q in $ROH_QUELLEN; do
    args_l+=(-v "$QUELLE_DATEN/roh/$q:/daten/roh/$q:ro")
    args_z+=(-v "$ZWEIT_DATEN/daten/roh/$q:/daten/roh/$q:ro")
  done
  bericht() { docker run --rm --network none --read-only --cap-drop ALL --cpus 1 --memory 2g "$@" \
    -v "$ZWEIT_REPO/deploy/zweit/fahrtenschreiber.toml:/konfig/fahrtenschreiber.toml:ro" \
    -v "$QUELLE_DATEN/woerterbuecher:/daten/woerterbuecher:ro" \
    oepnv-zweit:aktuell rohbericht -konfig /konfig/fahrtenschreiber.toml -von "$tag" -bis "$tag" \
    | awk -F'|' 'NR>2 {gsub(/ /, "", $2); gsub(/ /, "", $5); gsub(/ /, "", $7); print $2 "\t" $5 "\t" $7}'; }
  # die NeTEx-Datei braucht beim Lesen rund 1,1 GiB; misslingt ein Bericht, steht das als Zeile da
  if ! { bericht "${args_l[@]}" | LC_ALL=C sort > "$ordner/r.live"; } || ! { bericht "${args_z[@]}" | LC_ALL=C sort > "$ordner/r.zweit"; }; then
    printf 'roh\trohbericht\t-\t-\t-\tfehler\t\n' >> "$neu"
    return
  fi
  LC_ALL=C join -t $'\t' -a1 -a2 -e 0 -o '0,1.2,1.3,2.2,2.3' "$ordner/r.live" "$ordner/r.zweit" | awk -F'\t' 'BEGIN{OFS="\t"}
    { d = ($2 > 0) ? ($4 - $2) / $2 : 1; if (d < 0) d = -d
      print "roh", "Antworten (Fehler live " $3 ", zweit " $5 ")", $1, $2, $4, ((d <= 0.02 && $2 > 0) ? "gleich" : "verschieden"), "" }' >> "$neu"
}

FAKTEN=""
versionen_zuordnen
for teil in $teile; do
  case $teil in tabellen|anfragen|roh) "$teil" ;; *) echo "Unbekannter Teil $teil (tabellen, anfragen, roh)." >&2; exit 2 ;; esac
done

# zusammenfassung.tsv: die Zeilen dieses Laufs ersetzen die eines früheren Laufs mit gleichem Teil und gleichem „was“
touch "$zusammenfassung"
awk -F'\t' 'NR == FNR { neu[$1 "\t" $2] = 1; next } !(($1 "\t" $2) in neu)' "$neu" "$zusammenfassung" | cat - "$neu" > "$zusammenfassung.tmp"
mv "$zusammenfassung.tmp" "$zusammenfassung"
rm -f "$neu"
rm -rf "$ordner/sql"

echo "Vergleich $tag (UTC), laufender Stapel gegen zweiten Stapel ($(cut -c1-12 "$ZWEIT_WURZEL/stand" 2>/dev/null))"
[ -n "$FAKTEN" ] && echo "Fakten (ankunft*): $FAKTEN"
printf '%-9s %7s %12s\n' Teil gleich verschieden
awk -F'\t' '{ n[$1]++; if ($6 == "gleich") g[$1]++ } END { for (t in n) printf "%-9s %7d %12d\n", t, g[t], n[t] - g[t] }' "$zusammenfassung" | sort
if awk -F'\t' '$6 != "gleich" { f = 1 } END { exit !f }' "$zusammenfassung"; then
  echo
  echo "Abweichungen (Teil, was, Quelle oder Hinweis, live, zweit, Hinweis):"
  awk -F'\t' 'BEGIN{OFS="  "} $6 != "gleich" { print $1, $2, $3, $4, $5, $7 }' "$zusammenfassung"
  abweichung=1
fi
if awk -F'\t' '$7 ~ /doppelt|vorläufig/ && $6 == "gleich" { f = 1 } END { exit !f }' "$zusammenfassung"; then
  echo
  echo "Hinweise (doppelte Zeilen, vorläufige Fakten):"
  awk -F'\t' 'BEGIN{OFS="  "} $7 ~ /doppelt|vorläufig/ && $6 == "gleich" { print $1, $2, $3, $7 }' "$zusammenfassung"
fi
echo "Einzelheiten: $ordner"
exit $abweichung
