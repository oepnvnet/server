#!/usr/bin/env bash
# Meldungen über Störungen des zweiten Stapels per Mail (Dienst waechter, docs/betrieb.md „Meldungen per Mail“).
#
#   sudo bash /opt/oepnv-zweit/repo/deploy/zweit/meldungen.sh <Befehl>
#
#   einrichten     Empfänger, Mailserver und Zugang vom bisherigen Stapel übernehmen und den Dienst starten
#   test           eine Testmail schicken
#   stand          was gerade gestört ist, und ob der Dienst arbeitet
#   pause [DAUER]  Wartung: so lange keine Meldungen, etwa 90m oder 3h (Vorgabe 1h, höchstens 24h). Läuft von selbst ab,
#                  auch über einen Neustart der VM hinweg. ausrollen.sh und zurueck.sh brauchen das nicht
#   weiter         Wartung vorzeitig beenden
set -euo pipefail
cd "$(dirname "$(readlink -f "$0")")"
# shellcheck disable=SC1091
. ./lib.sh

: "${ALT_ENV:=/opt/fahrtenschreiber/repo/deploy/.env}"
: "${ALT_KONFIG:=/opt/fahrtenschreiber/repo/deploy/fahrtenschreiber.toml}"
PAUSE="$ZWEIT_DATEN/waechter/pause"

# melder_schreiben: melder.env aus den Angaben des bisherigen Stapels, ohne einen Wert anzuzeigen. Die Zeilen des Zugangs
# bleiben, wie sie dort stehen: compose liest beide Dateien nach denselben Regeln (Anführungszeichen, $)
melder_schreiben() {
  [ -r "$ALT_ENV" ] && [ -r "$ALT_KONFIG" ] || fehler "$ALT_ENV oder $ALT_KONFIG fehlt. $ZWEIT_MELDER von Hand anlegen, Namen in docs/betrieb.md, „Meldungen per Mail“."
  (umask 077 && python3 - "$ALT_KONFIG" "$ALT_ENV" > "$ZWEIT_MELDER.neu" <<'P'
import sys, tomllib
with open(sys.argv[1], "rb") as f:
    b = tomllib.load(f).get("benachrichtigung", {})
zugang = {}
for zeile in open(sys.argv[2], encoding="utf-8"):
    name, gleich, wert = zeile.rstrip("\r\n").partition("=")
    if gleich and name in ("SMTP_BENUTZER", "SMTP_PASSWORT") and wert:
        zugang[name] = wert
fehlt = [n for n in ("ziele", "smtp_server", "smtp_absender") if not b.get(n)] + [n for n in ("SMTP_BENUTZER", "SMTP_PASSWORT") if n not in zugang]
if fehlt:
    sys.exit("Beim bisherigen Stapel fehlen: " + ", ".join(fehlt))
print("# von meldungen.sh aus den Einstellungen des bisherigen Stapels übernommen")
print("FS__BENACHRICHTIGUNG__ZIELE=" + ",".join(b["ziele"]))
print("FS__BENACHRICHTIGUNG__SMTP_SERVER=" + b["smtp_server"])
print("FS__BENACHRICHTIGUNG__SMTP_ABSENDER=" + b["smtp_absender"])
for name, wert in zugang.items():
    print(name + "=" + wert)
P
  ) || { rm -f "$ZWEIT_MELDER.neu"; fehler "Nichts geändert."; }
  mv "$ZWEIT_MELDER.neu" "$ZWEIT_MELDER"
  echo "Angaben stehen in $ZWEIT_MELDER (nur für root lesbar)."
}

einrichten() {
  exec 9>"$ZWEIT_SPERRE"
  flock -n 9 || fehler "Ein Ausrollen läuft gerade (Sperre $ZWEIT_SPERRE)."
  local aus
  # die Hilfe endet mit einem Fehler, darum zählt nur ihr Text
  aus=$(dc --profile meldungen run --rm --no-deps -T waechter waechter -h 2>&1) || true
  [[ "$aus" == *-pruefe* ]] || fehler "Der laufende Stand kennt den Dienst waechter noch nicht. Erst ausrollen.sh main."
  if [ -s "$ZWEIT_MELDER" ]; then echo "$ZWEIT_MELDER gibt es schon und bleibt."; else melder_schreiben; fi
  ordner_anlegen
  aus=$(dc up -d --no-deps waechter 2>&1) || { printf '%s\n' "$aus" | tail -5 >&2; fehler "waechter startet nicht."; }
  ZWEIT_DIENSTE=waechter ZWEIT_WARTEN=60 gesund_warten || exit 1
  stand
  echo "Ab jetzt meldet er. Probe: meldungen.sh test"
}

test_schicken() {
  [ -s "$ZWEIT_MELDER" ] || fehler "$ZWEIT_MELDER fehlt. Erst: meldungen.sh einrichten"
  local aus
  aus=$(dc --profile meldungen run --rm --no-deps -T waechter meldetest -konfig /konfig/fahrtenschreiber.toml 2>&1) || {
    printf '%s\n' "$aus" | grep -v '^ *Container ' >&2
    fehler "Die Testmail ließ sich nicht verschicken."
  }
  echo "Testmail ist beim Mailserver. Kommt sie nicht an, im Spam und auf dem Mailserver nachsehen."
}

stand() {
  laeuft waechter || fehler "waechter läuft nicht, Störungen meldet niemand. Starten: meldungen.sh einrichten"
  waechter_ruft stand
}

pause() {
  local dauer=${1:-1h} minuten bis
  [[ "$dauer" =~ ^([0-9]+)([mh])$ ]] || fehler "\"$dauer\" ist keine Dauer. Etwa 90m oder 3h."
  minuten=${BASH_REMATCH[1]}
  [ "${BASH_REMATCH[2]}" = m ] || minuten=$((minuten * 60))
  { [ "$minuten" -ge 1 ] && [ "$minuten" -le 1440 ]; } || fehler "Erlaubt sind 1m bis 24h."
  ordner_anlegen
  bis=$(date -u -d "+$minuten minutes" +%FT%TZ)
  printf '%s\n' "$bis" > "$PAUSE.neu"
  chmod 644 "$PAUSE.neu"
  mv "$PAUSE.neu" "$PAUSE"
  echo "Keine Meldungen bis $(TZ=Europe/Berlin date -d "$bis" '+%d.%m. %H:%M %Z') und zehn Minuten danach."
}

weiter() {
  rm -f "$PAUSE"
  echo "Wartung beendet. Was dann noch gestört ist, meldet er in zehn Minuten."
}

[ "$(id -u)" = 0 ] || fehler "Mit sudo aufrufen."
befehl=${1:-}
[ $# -eq 0 ] || shift
case "$befehl" in
  einrichten | stand | pause | weiter) "$befehl" "$@" ;;
  test) test_schicken ;;
  *) sed -n '2,11p' "$0" | sed 's/^# \{0,1\}//'; exit 2 ;;
esac
