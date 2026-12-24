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
# (Vorlage env.vorlage). Endet mit Fehler, wenn ein Dienst nicht gesund wird; der Stapel bleibt dann auf dem neuen
# Stand, der Rückweg ist zurueck.sh. ZWEIT_START="clickhouse" startet nur die genannten Dienste (erster Aufbau).
set -euo pipefail
cd "$(dirname "$(readlink -f "$0")")"
# shellcheck disable=SC1091
. ./lib.sh

# Der ganze Ablauf steht in einer Funktion: Bash liest sie vollständig, bevor der Checkout diese Datei ersetzt.
haupt() {
  local ref="${1:-main}" ziel sha bild bisher
  [ "$(id -u)" = 0 ] || fehler "Mit sudo aufrufen."
  [ -r "$ZWEIT_ENV" ] || fehler "$ZWEIT_ENV fehlt. Vom Rechner des Betreibers aus anlegen, Befehl in deploy/zweit/env.vorlage."
  exec 9>"$ZWEIT_SPERRE"
  flock -w 900 9 || fehler "Ein anderes Ausrollen des zweiten Stapels läuft seit 15 Minuten (Sperre $ZWEIT_SPERRE)."
  ein_sammler
  echo "Ausrollen beginnt: $(date -u '+%F %T UTC')"

  if [ ! -d "$ZWEIT_REPO/.git" ]; then
    git clone --quiet "$ZWEIT_QUELLE" "$ZWEIT_REPO"
  fi
  g() { git -c safe.directory="$ZWEIT_REPO" -C "$ZWEIT_REPO" "$@"; }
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

  # Rückweg: das laufende Image und seinen Stand merken, bevor aktuell umgehängt wird
  if docker image inspect oepnv-zweit:aktuell >/dev/null 2>&1 && [ "$(docker image inspect -f '{{.Id}}' oepnv-zweit:aktuell)" != "$(docker image inspect -f '{{.Id}}' "$bild")" ]; then
    docker tag oepnv-zweit:aktuell oepnv-zweit:vorher
    printf '%s\n' "$bisher" > "$ZWEIT_WURZEL/stand.vorher"
  fi
  docker tag "$bild" oepnv-zweit:aktuell
  abbild_merken "$bild"
  printf '%s\n' "$sha" > "$ZWEIT_WURZEL/stand"

  OBERFLAECHE_ZIEL="$ZWEIT_DATEN/oberflaeche" bash "$ZWEIT_REPO/deploy/oberflaeche.sh" \
    || echo "Ausrollen geht mit der bisherigen Oberfläche weiter."

  # shellcheck disable=SC2086
  dc up -d --remove-orphans $ZWEIT_START 2>&1 | grep -E 'Recreat|Creat|Start|Stopp|Remov' || echo "Alle Dienste liefen schon mit diesem Stand."
  local f=0
  bilder_pruefen oepnv-zweit:aktuell || f=1
  gesund_warten || f=1

  # Images aufräumen: aktuell, vorher und die drei jüngsten Stände bleiben
  docker image ls oepnv-zweit --format '{{.CreatedAt}}\t{{.Tag}}' | sort -r | cut -f2 \
    | grep -vxE 'aktuell|vorher' | tail -n +4 | while read -r t; do docker rmi "oepnv-zweit:$t" >/dev/null 2>&1 || true; done

  echo "$(date -u '+%F %T UTC') ${sha:0:12} $(tr -d '[:space:]' < "$ZWEIT_REPO/VERSION") $([ "$f" = 0 ] && echo gesund || echo FEHLER)" >> "$ZWEIT_WURZEL/ausrollen.log"
  if [ "$f" != 0 ]; then
    echo "Ausrollen mit Fehlern beendet. Zurück zum vorigen Stand: sudo bash $ZWEIT_REPO/deploy/zweit/zurueck.sh" >&2
    exit 1
  fi
  echo "Ausrollen fertig: $(date -u '+%F %T UTC')"
}

haupt "$@"; exit $?
