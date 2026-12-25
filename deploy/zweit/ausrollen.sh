#!/usr/bin/env bash
# Zweiten Stapel auf einen Stand bringen: Stand holen, Image bauen, Oberfläche holen, Dienste starten, alle prüfen.
#
#   sudo bash /opt/oepnv-zweit/repo/deploy/zweit/ausrollen.sh [main|<Tag>|<Commit>]
#
# Ohne Angabe gilt main (origin/main). Das Image heißt oepnv-zweit:<Commit, 12 Zeichen> und wird zu oepnv-zweit:aktuell;
# das bisherige bleibt als oepnv-zweit:vorher, zurueck.sh kehrt dahin zurück. Die Dienste starten mit der ID des Images
# (/opt/oepnv-zweit/abbild.env). Gebaut wird in einem eigenen BuildKit
# mit ZWEIT_BAUER_CPUS Kernen und ZWEIT_BAUER_SPEICHER Speicher, damit das Bauen dem laufenden Stapel nichts nimmt.
# Beim ersten Lauf legt das Skript Checkout, Datenordner und Bauer an; /opt/oepnv-zweit/.env muss es schon geben
# (Vorlage env.vorlage).
# Die Auskunft wechselt ohne Unterbrechung (lib.sh, auskunft_umstellen); wird die neue nicht bereit, bleibt alles beim
# bisherigen Stand. Reicht der Speicher nicht für zwei, sagt das Skript es und wechselt mit Unterbrechung. Sammler,
# Verarbeiter und ClickHouse starten nur neu, wenn sich an ihnen etwas ändert (dienste.txt). Endet mit Fehler, wenn danach ein
# Dienst nicht gesund wird; der Stapel bleibt dann auf dem neuen Stand, der Rückweg ist zurueck.sh.
# ZWEIT_START="clickhouse" startet nur die genannten Dienste (erster Aufbau).
set -euo pipefail
cd "$(dirname "$(readlink -f "$0")")"
# shellcheck disable=SC1091
. ./lib.sh

# stand_merken: der neue Stand gilt, der bisherige ist der Rückweg (nutzt die Angaben aus haupt)
stand_merken() {
  if [ -n "$bisher" ] && [ "$bisher" != "$sha" ]; then
    docker tag "oepnv-zweit:${bisher:0:12}" oepnv-zweit:vorher 2>/dev/null || docker tag oepnv-zweit:aktuell oepnv-zweit:vorher
    printf '%s\n' "$bisher" > "$ZWEIT_WURZEL/stand.vorher"
  fi
  docker tag "$bild" oepnv-zweit:aktuell
  printf '%s\n' "$sha" > "$ZWEIT_WURZEL/stand"
}

# Der ganze Ablauf steht in einer Funktion: Bash liest sie vollständig, bevor der Checkout diese Datei ersetzt.
haupt() {
  local ref="${1:-main}" ziel sha bild id bisher f=0 rc=0
  [ "$(id -u)" = 0 ] || fehler "Mit sudo aufrufen."
  [ -r "$ZWEIT_ENV" ] || fehler "$ZWEIT_ENV fehlt. Vom Rechner des Betreibers aus anlegen, Befehl in deploy/zweit/env.vorlage."
  exec 9>"$ZWEIT_SPERRE"
  flock -w 900 9 || fehler "Ein anderes Ausrollen des zweiten Stapels läuft seit 15 Minuten (Sperre $ZWEIT_SPERRE)."
  ein_sammler
  kein_offener_tausch
  umbau_beginnt
  echo "Ausrollen beginnt: $(date -u '+%F %T UTC')"

  if [ ! -d "$ZWEIT_REPO/.git" ]; then
    git clone --quiet "$ZWEIT_QUELLE" "$ZWEIT_REPO"
  fi
  g fetch --quiet --force --tags origin || fehler "Stand von $ZWEIT_QUELLE lässt sich nicht holen."
  case "$ref" in
    main) ziel=origin/main ;;
    v[0-9]*) ziel="refs/tags/$ref" ;;
    *) ziel="$ref" ;;
  esac
  sha=$(g rev-parse --verify --quiet "$ziel^{commit}") || fehler "\"$ref\" gibt es nicht. Erlaubt: main, ein Tag wie v0.3.5 oder ein Commit."
  bild="oepnv-zweit:${sha:0:12}"
  bisher=$(cat "$ZWEIT_WURZEL/stand" 2>/dev/null || true)
  g checkout --quiet --force --detach "$sha"
  echo "Stand: $(tr -d '[:space:]' < "$ZWEIT_REPO/VERSION") ($ref, ${sha:0:12}), vorher ${bisher:-keiner}"

  ordner_anlegen
  if ! docker image inspect "$bild" >/dev/null 2>&1; then
    if ! docker buildx inspect "$ZWEIT_BAUER" >/dev/null 2>&1; then
      docker buildx create --name "$ZWEIT_BAUER" --driver docker-container \
        --driver-opt "image=$ZWEIT_BAUER_IMAGE" \
        --driver-opt "cpu-period=100000" --driver-opt "cpu-quota=$(awk "BEGIN{print int($ZWEIT_BAUER_CPUS*100000)}")" \
        --driver-opt "memory=$ZWEIT_BAUER_SPEICHER" --driver-opt "memory-swap=$ZWEIT_BAUER_SPEICHER" >/dev/null
    fi
    echo "Baue $bild (höchstens $ZWEIT_BAUER_CPUS Kerne, $ZWEIT_BAUER_SPEICHER)"
    nice -n 10 docker buildx build --builder "$ZWEIT_BAUER" --load --quiet -t "$bild" \
      -f "$ZWEIT_REPO/deploy/Dockerfile" "$ZWEIT_REPO" >/dev/null || fehler "Das Image ließ sich nicht bauen; der Stapel läuft unverändert weiter."
    docker buildx prune --builder "$ZWEIT_BAUER" -f --keep-storage 3GB >/dev/null || true
    # der Bauer belegt im Leerlauf rund 500 MiB; buildx startet ihn beim nächsten Bauen von selbst
    docker stop "buildx_buildkit_${ZWEIT_BAUER}0" >/dev/null 2>&1 || true
  fi

  id=$(abbild_id "$bild")
  # Bis die neue Auskunft dient, lässt sich alles zurücknehmen, auch wenn jemand das Skript abbricht
  # shellcheck disable=SC2064
  trap "umstellung_verwerfen '$bisher'" EXIT
  umstellung_planen "$sha" "$id"
  clickhouse_vorab || f=1
  auskunft_umstellen "$id" || rc=$?
  if [ "$rc" = 1 ]; then
    umstellung_verwerfen "$bisher"
    echo "$(date -u '+%F %T UTC') ${sha:0:12} nicht eingesetzt, weiter ${bisher:0:12}" >> "$ZWEIT_WURZEL/ausrollen.log"
    fehler "Nicht ausgerollt. Alle Dienste laufen unverändert mit ${bisher:0:12}."
  fi
  [ "$rc" = 0 ] || f=1
  trap - EXIT

  # erst jetzt: Eine neue Oberfläche braucht oft Schnittstellen der neuen Auskunft
  OBERFLAECHE_ZIEL="$ZWEIT_DATEN/oberflaeche" bash "$ZWEIT_REPO/deploy/oberflaeche.sh" \
    || echo "Ausrollen geht mit der bisherigen Oberfläche weiter."

  uebrige_umstellen || f=1
  bilder_pruefen "$id" || f=1
  gesund_warten || f=1

  # Images aufräumen: aktuell, vorher, die drei jüngsten Stände und die der laufenden Dienste bleiben (ihr Tag nennt den Stand)
  docker image ls oepnv-zweit --format '{{.CreatedAt}}\t{{.Tag}}' | sort -r | cut -f2 \
    | grep -vxE 'aktuell|vorher' | tail -n +4 | while read -r t; do
      docker ps -aq --filter "name=oepnv-zweit-" | xargs -r docker inspect -f '{{.Image}}' | grep -F "$(abbild_id "oepnv-zweit:$t")" >/dev/null && continue
      docker rmi "oepnv-zweit:$t" >/dev/null 2>&1 || true; done

  echo "$(date -u '+%F %T UTC') ${sha:0:12} $(tr -d '[:space:]' < "$ZWEIT_REPO/VERSION") $([ "$f" = 0 ] && echo gesund || echo FEHLER)" >> "$ZWEIT_WURZEL/ausrollen.log"
  if [ "$f" != 0 ]; then
    echo "Ausrollen mit Fehlern beendet. Zurück zum vorigen Stand: sudo bash $ZWEIT_REPO/deploy/zweit/zurueck.sh" >&2
    exit 1
  fi
  echo "Ausrollen fertig: $(date -u '+%F %T UTC')"
}

haupt "$@"; exit $?
