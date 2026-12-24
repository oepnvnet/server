#!/usr/bin/env bash
# Zweiten Stapel auf das Image vor dem letzten Ausrollen zurücksetzen (oepnv-zweit:vorher) und prüfen.
#
#   sudo bash /opt/oepnv-zweit/repo/deploy/zweit/zurueck.sh
#
# Holt auch die Dateien dieses Stands (compose.yml, fahrtenschreiber.toml), damit Image und Einstellungen zusammenpassen.
# Ein zweiter Aufruf tauscht wieder zurück. Daten bleiben, wie sie sind: ein Stand, der beim Start das Schema
# umgebaut hat, braucht dafür einen eigenen Rückweg.
set -euo pipefail
cd "$(dirname "$(readlink -f "$0")")"
# shellcheck disable=SC1091
. ./lib.sh

haupt() {
  local vorher jetzt
  [ "$(id -u)" = 0 ] || fehler "Mit sudo aufrufen."
  docker image inspect oepnv-zweit:vorher >/dev/null 2>&1 || fehler "Es gibt kein voriges Image (oepnv-zweit:vorher)."
  vorher=$(cat "$ZWEIT_WURZEL/stand.vorher" 2>/dev/null || true)
  [ -n "$vorher" ] || fehler "$ZWEIT_WURZEL/stand.vorher fehlt; der vorige Stand ist unbekannt."
  jetzt=$(cat "$ZWEIT_WURZEL/stand")
  exec 9>"$ZWEIT_SPERRE"
  flock -w 900 9 || fehler "Ein Ausrollen des zweiten Stapels läuft (Sperre $ZWEIT_SPERRE)."
  ein_sammler
  echo "Zurück: ${jetzt:0:12} -> ${vorher:0:12} ($(date -u '+%F %T UTC'))"

  git -c safe.directory="$ZWEIT_REPO" -C "$ZWEIT_REPO" checkout --quiet --force --detach "$vorher"
  docker tag oepnv-zweit:aktuell oepnv-zweit:zwischen
  docker tag oepnv-zweit:vorher oepnv-zweit:aktuell
  docker tag oepnv-zweit:zwischen oepnv-zweit:vorher
  docker rmi oepnv-zweit:zwischen >/dev/null
  abbild_merken oepnv-zweit:aktuell
  printf '%s\n' "$vorher" > "$ZWEIT_WURZEL/stand"
  printf '%s\n' "$jetzt" > "$ZWEIT_WURZEL/stand.vorher"

  # shellcheck disable=SC2086
  dc up -d --remove-orphans $ZWEIT_START 2>&1 | grep -E 'Recreat|Creat|Start' || true
  local f=0
  bilder_pruefen oepnv-zweit:aktuell || f=1
  gesund_warten || f=1
  echo "$(date -u '+%F %T UTC') ${vorher:0:12} $(tr -d '[:space:]' < "$ZWEIT_REPO/VERSION") zurück $([ "$f" = 0 ] && echo gesund || echo FEHLER)" >> "$ZWEIT_WURZEL/ausrollen.log"
  [ "$f" = 0 ] || fehler "Der vorige Stand ist nicht gesund. Logs: docker logs --tail 50 oepnv-zweit-<dienst>-1"
  echo "Zurück fertig."
}

haupt "$@"; exit $?
