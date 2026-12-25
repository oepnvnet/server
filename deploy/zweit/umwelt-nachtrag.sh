#!/usr/bin/env bash
# Die Geschichte der Umweltdaten in den Rohspeicher des zweiten Stapels bringen (docs/betrieb.md „Umweltdaten“):
# die gesicherten Nachträge (06.10. bis 16.12.2026) einhängen und die Tage danach bis gestern nachholen.
#
#   sudo bash /opt/oepnv-zweit/repo/deploy/zweit/umwelt-nachtrag.sh
#
# Erst ausrollen, damit der Sammler die Quellen schon selbst abruft, dann einmal aufrufen (rund 90 Minuten, ein Abruf je Sekunde).
# Nach einem Abbruch erneut aufrufen: Es überspringt, was da ist. Der Verarbeiter nimmt neue Ordner von selbst auf.
set -euo pipefail
cd "$(dirname "$(readlink -f "$0")")"
# shellcheck disable=SC1091
. ./lib.sh

: "${UMWELT_NACHTRAG:=/daten/oepnv/umwelt-nachtrag/roh}"
: "${UMWELT_VON:=2026-12-17}" # erster Tag nach den gesicherten Nachträgen
# ohne die Quellen, deren eigener Abruf die Lücke füllt: pegelonline holt beim ersten Mal 31 Tage, die übrigen immer alles
# (dwd_pollen, dwd_uv und bfs_odl haben kein Archiv)
: "${UMWELT_QUELLEN:=dwd_zehn_tu dwd_zehn_rr dwd_zehn_fx dwd_zehn_ff dwd_radolan dwd_schnee dwd_sicht dwd_warnwetter smard}"
: "${UMWELT_GANZ:=uba_luft}" # ohne gesicherten Nachtrag: ab umwelt.ab holen

[ "$(id -u)" = 0 ] || fehler "Mit sudo aufrufen."
roh="$ZWEIT_DATEN/daten/roh"
[ -d "$roh" ] || fehler "$roh fehlt. Erst ausrollen."

if [ -z "$(find "$UMWELT_NACHTRAG" "$roh" -maxdepth 1 -name '*.nachtrag' -print -quit 2>/dev/null)" ]; then
  fehler "Die gesicherten Nachträge liegen weder in $UMWELT_NACHTRAG noch in $roh. Den Ordner mit UMWELT_NACHTRAG=… nennen."
fi
for o in "$UMWELT_NACHTRAG"/*.nachtrag; do
  [ -d "$o" ] || continue # schon eingehängt
  q=$(basename "$o")
  if [ -e "$roh/$q" ]; then echo "übersprungen: $roh/$q gibt es schon, $o bleibt liegen"; continue; fi
  mv "$o" "$roh/$q"
  echo "eingehängt: $q"
done

f=0
nachtrag() { # Quelle, weitere Argumente
  echo "$(date -u '+%F %T') $*"
  dc run --rm --no-deps -T sammler nachtrag -konfig /konfig/fahrtenschreiber.toml -quelle "$@" </dev/null || { echo "FEHLER: $1" >&2; f=1; }
}
for q in $UMWELT_QUELLEN; do nachtrag "$q" -von "$UMWELT_VON"; done
for q in $UMWELT_GANZ; do nachtrag "$q"; done
[ "$f" = 0 ] || fehler "Nicht alle Quellen nachgeholt. Erneut aufrufen; was da ist, bleibt."
echo "$(date -u '+%F %T') Umweltdaten bis gestern im Rohspeicher"
