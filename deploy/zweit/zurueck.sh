#!/usr/bin/env bash
# Zweiten Stapel auf das Image vor dem letzten Ausrollen zurücksetzen (oepnv-zweit:vorher) und prüfen.
#
#   sudo bash /opt/oepnv-zweit/repo/deploy/zweit/zurueck.sh
#
# Holt auch die Dateien dieses Stands (compose.yml, fahrtenschreiber.toml), damit Image und Einstellungen zusammenpassen.
# Wechselt wie ausrollen.sh ohne Unterbrechung. Ein zweiter Aufruf tauscht wieder zurück. Daten bleiben, wie sie sind: ein Stand, der beim Start das Schema
# umgebaut hat, braucht dafür einen eigenen Rückweg.
set -euo pipefail
cd "$(dirname "$(readlink -f "$0")")"
# shellcheck disable=SC1091
. ./lib.sh

# stand_merken: der vorige Stand gilt, der bisherige wird der vorige (nutzt die Angaben aus haupt)
stand_merken() {
  docker tag oepnv-zweit:aktuell oepnv-zweit:zwischen
  docker tag oepnv-zweit:vorher oepnv-zweit:aktuell
  docker tag oepnv-zweit:zwischen oepnv-zweit:vorher
  docker rmi oepnv-zweit:zwischen >/dev/null
  printf '%s\n' "$vorher" > "$ZWEIT_WURZEL/stand"
  printf '%s\n' "$jetzt" > "$ZWEIT_WURZEL/stand.vorher"
}

haupt() {
  local vorher jetzt id f=0 rc=0
  [ "$(id -u)" = 0 ] || fehler "Mit sudo aufrufen."
  docker image inspect oepnv-zweit:vorher >/dev/null 2>&1 || fehler "Es gibt kein voriges Image (oepnv-zweit:vorher)."
  vorher=$(cat "$ZWEIT_WURZEL/stand.vorher" 2>/dev/null || true)
  [ -n "$vorher" ] || fehler "$ZWEIT_WURZEL/stand.vorher fehlt; der vorige Stand ist unbekannt."
  jetzt=$(cat "$ZWEIT_WURZEL/stand")
  exec 9>"$ZWEIT_SPERRE"
  flock -w 900 9 || fehler "Ein Ausrollen des zweiten Stapels läuft (Sperre $ZWEIT_SPERRE)."
  ein_sammler
  kein_offener_tausch
  umbau_beginnt
  echo "Zurück: ${jetzt:0:12} -> ${vorher:0:12} ($(date -u '+%F %T UTC'))"

  g checkout --quiet --force --detach "$vorher"
  id=$(abbild_id oepnv-zweit:vorher)
  # Datei und Abbild müssen denselben Stand meinen
  if docker image inspect "oepnv-zweit:${vorher:0:12}" >/dev/null 2>&1 && [ "$(abbild_id "oepnv-zweit:${vorher:0:12}")" != "$id" ]; then
    g checkout --quiet --force --detach "$jetzt"
    fehler "stand.vorher (${vorher:0:12}) und oepnv-zweit:vorher meinen verschiedene Stände. Gezielt: ausrollen.sh <Commit>. Nichts geändert."
  fi
  # shellcheck disable=SC2064
  trap "umstellung_verwerfen '$jetzt'" EXIT
  umstellung_planen "$vorher" "$id"
  clickhouse_vorab || f=1
  auskunft_umstellen "$id" || rc=$?
  if [ "$rc" = 1 ]; then
    umstellung_verwerfen "$jetzt"
    fehler "Der vorige Stand wird nicht bereit. Alle Dienste laufen unverändert mit ${jetzt:0:12}."
  fi
  [ "$rc" = 0 ] || f=1
  trap - EXIT

  uebrige_umstellen || f=1
  bilder_pruefen "$id" || f=1
  gesund_warten || f=1
  echo "$(date -u '+%F %T UTC') ${vorher:0:12} $(tr -d '[:space:]' < "$ZWEIT_REPO/VERSION") zurück $([ "$f" = 0 ] && echo gesund || echo FEHLER)" >> "$ZWEIT_WURZEL/ausrollen.log"
  [ "$f" = 0 ] || fehler "Der vorige Stand ist nicht gesund. Logs: docker logs --tail 50 oepnv-zweit-<dienst>-1"
  echo "Zurück fertig."
}

haupt "$@"; exit $?
