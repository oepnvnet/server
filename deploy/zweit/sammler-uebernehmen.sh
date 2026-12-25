#!/usr/bin/env bash
# Der Sammler des zweiten Stapels ruft alle Quellen selbst ab und löst den des bisherigen Stapels ab.
#
#   sudo bash /opt/oepnv-zweit/repo/deploy/zweit/sammler-uebernehmen.sh <Befehl>
#
#   pruefen       Voraussetzungen zeigen, nichts ändern
#   uebernehmen   den bisherigen Sammler anhalten, den neuen auf dessen Rohspeicher starten und prüfen
#   zurueck       wieder den bisherigen Sammler laufen lassen
#
# Der neue Sammler schreibt im selben Rohspeicher weiter (/daten/fahrtenschreiber/daten) und liest dieselbe
# Zustandsdatei: Kein Anbieter wird doppelt gefragt, und beide Verarbeiter lesen weiter, wo sie sind. Die Lücke dauert so
# lange wie Anhalten und Starten. Nie dürfen beide Sammler zugleich dort schreiben, sie zerstörten sich die Segmente.
# Darum hält das Skript auch den Wächter des bisherigen Stapels an, der sonst dessen Sammler wieder startet
# (/etc/fahrtenschreiber/wachter.aus); lag die Datei schon da, steht sie nach dem Rückweg wieder so. Quellen, die nur der
# zweite Stapel abrief (Umweltdaten), ziehen mit ihrer Aufzeichnung um: Der Verarbeiter liest je Quelle nur einen Ordner. Gelingt eine Prüfung nach dem Start nicht, kehrt es von selbst zurück.
set -euo pipefail
cd "$(dirname "$(readlink -f "$0")")"
# shellcheck disable=SC1091
. ./lib.sh

: "${ALT_SAMMLER:=deploy-sammler-1}"
: "${ALT_ENV:=/opt/fahrtenschreiber/repo/deploy/.env}"
: "${WACHTER_AUS:=/etc/fahrtenschreiber/wachter.aus}"
: "${FRISCH_QUELLEN:=delfi_original_rt iris vbb_rt vbn_rt gbfs_de}" # jede davon muss nach dem Start neue Antworten ablegen
: "${FRISCH_WARTEN:=420}"                                            # Sekunden; gbfs_de kommt alle fünf Minuten
SCHLUESSEL="$ZWEIT_WURZEL/sammler.env"
WACHTER_VORHER="$ZWEIT_WURZEL/wachter.aus.vorher" # Inhalt von WACHTER_AUS vor der Übernahme, falls es sie gab
UMGEZOGEN="$ZWEIT_WURZEL/uebernahme.quellen"      # Quellen, deren Ordner umgezogen sind
EIGEN="$ZWEIT_DATEN/daten"

laeuft() { [ "$(docker inspect -f '{{.State.Running}}' "$1" 2>/dev/null || echo false)" = true ]; }
segment() { echo "$QUELLE_DATEN/roh/$1/$(date -u +%Y)/$(date -u +%F).seg"; }

pruefen() {
  local f=0 q
  if laeuft "$ALT_SAMMLER"; then echo "ok      $ALT_SAMMLER läuft und zeichnet auf"; else echo "FEHLT   $ALT_SAMMLER läuft nicht"; f=1; fi
  if [ -e "$ZWEIT_UEBERNAHME" ]; then echo "FEHLT   $ZWEIT_UEBERNAHME gibt es schon: der zweite Stapel hat übernommen"; f=1; fi
  if [ "$(stat -c %u "$QUELLE_DATEN/roh")" = 65532 ]; then echo "ok      Rohspeicher gehört dem Benutzer der Go-Dienste"; else echo "FEHLT   $QUELLE_DATEN/roh gehört nicht 65532"; f=1; fi
  if [ -s "$QUELLE_DATEN/zustand/abruf.json" ]; then echo "ok      Zustandsdatei da"; else echo "FEHLT   $QUELLE_DATEN/zustand/abruf.json"; f=1; fi
  for q in DB_CLIENT_ID DB_API_KEY; do
    if grep -qE "^$q=.+" "$SCHLUESSEL" 2>/dev/null || grep -qE "^$q=.+" "$ALT_ENV" 2>/dev/null; then echo "ok      $q vorhanden"; else echo "FEHLT   $q in $SCHLUESSEL und $ALT_ENV"; f=1; fi
  done
  for q in $FRISCH_QUELLEN; do
    if [ -n "$(find "$(segment "$q")" -mmin -10 2>/dev/null)" ]; then echo "ok      $q schreibt"; else echo "FEHLT   $q: heute kein Segment, das jünger als 10 Minuten ist"; f=1; fi
  done
  echo "Speicher der VM: $(awk '/MemAvailable/ {printf "%.1f", $2/1048576}' /proc/meminfo) GiB verfügbar (der neue Sammler darf ${ZWEIT_SAMMLER_ALLE_SPEICHER:-4g}, der alte gibt seinen frei)"
  return $f
}

# quellen_umziehen: Ordner der Quellen, die nur dieser Stapel abrief, in den gemeinsamen Rohspeicher. Nachträge bleiben, der
# Verarbeiter liest sie aus dem eigenen. Beide Sammler stehen dabei.
quellen_umziehen() {
  local o q
  : > "$UMGEZOGEN"
  for o in "$EIGEN"/roh/*/; do
    q=$(basename "$o")
    case "$q" in "*" | *.nachtrag) continue ;; esac
    [ ! -e "$QUELLE_DATEN/roh/$q" ] || continue
    echo "$q" >> "$UMGEZOGEN"
    mv "$EIGEN/roh/$q" "$QUELLE_DATEN/roh/$q"
  done
  # Gedächtnis der Abrufe mitnehmen, sonst holte der Sammler dort alles noch einmal. Beide Dateien sind ein JSON-Objekt ohne
  # Leerraum; steht ein Strom in beiden, gilt der zweite Eintrag, also der des gemeinsamen Rohspeichers.
  local eigen="$EIGEN/zustand/abruf.json" ziel="$QUELLE_DATEN/zustand/abruf.json"
  if [ -s "$UMGEZOGEN" ] && [ "$(head -c 2 "$eigen" 2>/dev/null)" = '{"' ] && [ "$(head -c 2 "$ziel")" = '{"' ] && [ "$(tail -c 1 "$eigen")" = '}' ]; then
    { head -c -1 "$eigen"; printf ','; tail -c +2 "$ziel"; } > "$ziel.neu"
    python3 -c 'import json, sys; json.load(open(sys.argv[1]))' "$ziel.neu" 2>/dev/null || fehler "Die Zustandsdateien lassen sich nicht zusammenführen ($ziel.neu)."
    chown 65532:65532 "$ziel.neu"
    mv "$ziel.neu" "$ziel"
  elif [ -s "$UMGEZOGEN" ]; then
    echo "Hinweis: $eigen oder $ziel ist leer oder anders aufgebaut; der Sammler holt die umgezogenen Quellen einmal ganz." >&2
  fi
}

quellen_zurueck() {
  local q rest=""
  [ -e "$UMGEZOGEN" ] || return 0
  while read -r q; do
    if [ -d "$EIGEN/roh/$q" ] && [ ! -e "$QUELLE_DATEN/roh/$q" ]; then continue; fi # nie umgezogen oder schon zurück
    if [ -e "$EIGEN/roh/$q" ] || ! mv "$QUELLE_DATEN/roh/$q" "$EIGEN/roh/$q"; then rest="$rest $q"; fi
  done < "$UMGEZOGEN"
  if [ -n "$rest" ]; then
    echo "FEHLER: Diese Quellen ließen sich nicht zurückziehen:$rest. Ordner in $QUELLE_DATEN/roh und $EIGEN/roh vergleichen." >&2
    printf '%s\n' $rest > "$UMGEZOGEN"
    return 1
  fi
  rm -f "$UMGEZOGEN"
}

uebernehmen() {
  pruefen || fehler "Voraussetzungen fehlen, nichts geändert."
  if [ ! -s "$SCHLUESSEL" ]; then
    # Zugangsdaten und Schalter der Quellen mit Schlüssel, nur diese Zeilen; nichts davon wird angezeigt
    (umask 077 && { echo "# aus $ALT_ENV übernommen: Quellen mit Schlüssel"; grep -E '^(DB_CLIENT_ID|DB_API_KEY|FS__QUELLEN__[A-Z_]+)=' "$ALT_ENV"; } > "$SCHLUESSEL")
  fi
  install -d "$(dirname "$WACHTER_AUS")"
  [ ! -e "$WACHTER_AUS" ] || cp -p "$WACHTER_AUS" "$WACHTER_VORHER"
  echo "sammler-uebernehmen.sh $(date -u '+%F %T UTC'): Der zweite Stapel zeichnet auf. Nicht löschen, sonst startet der Wächter den bisherigen Sammler." >> "$WACHTER_AUS"
  # ein Lauf des Wächters, der schon begonnen hat, darf den Sammler nicht mehr starten
  # (sein Dienst ist oneshot: Er heißt „activating“, solange er arbeitet, und is-active sagt dann nein)
  local n lauf
  for ((n = 0; ; n++)); do
    lauf=$(systemctl show -p ActiveState --value fahrtenschreiber-wachter.service) || lauf=unbekannt
    case "$lauf" in inactive | failed) break ;; esac
    [ "$n" -lt 150 ] || { zurueck_wachter; fehler "Der Wächter (fahrtenschreiber-wachter.service) wird nicht fertig: $lauf. Nichts geändert."; }
    sleep 2
  done
  trap 'echo "Abgebrochen, kehre zurück." >&2; zurueck' EXIT
  local beginn q rest ende aus
  beginn=$(date +%s)
  docker stop -t 90 "$ALT_SAMMLER" >/dev/null
  steht "$ALT_SAMMLER" || fehler "$ALT_SAMMLER lässt sich nicht anhalten."
  dc stop sammler >/dev/null 2>&1
  steht oepnv-zweit-sammler-1 || fehler "Der Sammler dieses Stapels lässt sich nicht anhalten."
  quellen_umziehen
  cat > "$ZWEIT_UEBERNAHME" <<UMGEBUNG
# von sammler-uebernehmen.sh geschrieben: der Sammler dieses Stapels ruft alle Quellen ab
ZWEIT_QUELLEN=./quellen-alle.env
ZWEIT_SAMMLER_DATEN=$QUELLE_DATEN
ZWEIT_SAMMLER_CPUS=${ZWEIT_SAMMLER_ALLE_CPUS:-2}
ZWEIT_SAMMLER_SPEICHER=${ZWEIT_SAMMLER_ALLE_SPEICHER:-4g}
ZWEIT_SAMMLER_GOMEMLIMIT=${ZWEIT_SAMMLER_ALLE_GOMEMLIMIT:-2800MiB}
ZWEIT_SAMMLER_ARBEIT=512m
UMGEBUNG
  aus=$(dc up -d sammler 2>&1) || { printf '%s\n' "$aus" | tail -5 >&2; fehler "Der neue Sammler startet nicht."; }
  steht "$ALT_SAMMLER" || fehler "$ALT_SAMMLER läuft wieder."
  echo "Neuer Sammler gestartet, Lücke $(($(date +%s) - beginn)) s. Warte auf frische Antworten."
  touch -d "@$(date +%s)" "$ZWEIT_WURZEL/.uebernahme-beginn"
  ende=$(($(date +%s) + FRISCH_WARTEN))
  while :; do
    rest=""
    for q in $FRISCH_QUELLEN; do [ -n "$(find "$(segment "$q")" -newer "$ZWEIT_WURZEL/.uebernahme-beginn" 2>/dev/null)" ] || rest="$rest $q"; done
    [ -n "$rest" ] || break
    [ "$(date +%s)" -lt "$ende" ] || fehler "Keine neuen Antworten von:$rest"
    sleep 5
  done
  [ "$(docker inspect -f '{{.RestartCount}}' "$(dc ps -q sammler)")" = 0 ] || fehler "Der neue Sammler startet immer wieder neu."
  trap - EXIT
  rm -f "$ZWEIT_WURZEL/.uebernahme-beginn"
  echo "$(date -u '+%F %T UTC') Sammler übernommen" | tee -a "$ZWEIT_WURZEL/ausrollen.log"
  echo "Zurück: sammler-uebernehmen.sh zurueck. $ALT_SAMMLER bleibt angehalten, auch nach einem Neustart der VM."
}

# zurueck_wachter: Hielt schon vor der Übernahme jemand den Wächter an, bleibt er aus. Er startete sonst auch die Dienste, die
# dafür angehalten wurden
zurueck_wachter() { if [ -e "$WACHTER_VORHER" ]; then mv "$WACHTER_VORHER" "$WACHTER_AUS"; else rm -f "$WACHTER_AUS"; fi; }

zurueck() {
  trap - EXIT
  local f=0 n
  dc stop sammler >/dev/null 2>&1 || true
  steht oepnv-zweit-sammler-1 || fehler "Der neue Sammler läuft noch (oder Docker antwortet nicht); den bisherigen nicht gestartet. Erst: docker stop oepnv-zweit-sammler-1, dann erneut „zurueck“."
  rm -f "$ZWEIT_UEBERNAHME" "$ZWEIT_WURZEL/.uebernahme-beginn"
  quellen_zurueck || f=1
  for n in 1 2 3; do
    if docker start "$ALT_SAMMLER" >/dev/null && sleep 5 && laeuft "$ALT_SAMMLER"; then break; fi
    [ "$n" -lt 3 ] || fehler "$ALT_SAMMLER startet nicht, es zeichnet NIEMAND auf. Ursache: docker logs --tail 50 $ALT_SAMMLER; dann erneut „zurueck“. Der Wächter bleibt so lange aus."
  done
  zurueck_wachter
  dc up -d sammler >/dev/null 2>&1 || { echo "FEHLER: Der Sammler dieses Stapels (Umweltdaten) startet nicht: docker logs --tail 50 oepnv-zweit-sammler-1" >&2; f=1; }
  echo "$(date -u '+%F %T UTC') Sammler zurück beim bisherigen Stapel$([ "$f" = 0 ] || echo ", mit Fehlern")" | tee -a "$ZWEIT_WURZEL/ausrollen.log"
  return "$f"
}

[ "$(id -u)" = 0 ] || fehler "Mit sudo aufrufen."
case "${1:-}" in
  uebernehmen | zurueck)
    exec 9>"$ZWEIT_SPERRE"
    flock -n 9 || fehler "Ein Ausrollen läuft gerade (Sperre $ZWEIT_SPERRE)."
    umbau_beginnt
    "$1"
    ;;
  pruefen) pruefen ;;
  *) echo "Aufruf: sammler-uebernehmen.sh pruefen|uebernehmen|zurueck" >&2; exit 2 ;;
esac
