#!/usr/bin/env bash
# Neue Wege im Eingang (deploy/proxy/Caddyfile) übernehmen, ohne den Container neu zu starten, mit Rückweg.
# Aufruf auf dem Rechner mit dem Repo:
#
#   bash deploy/anmeldung/eingang-neu-laden.sh                  # Caddyfile des Repos übernehmen
#   WAECHTER_STUNDEN=48 bash deploy/anmeldung/eingang-neu-laden.sh   # danach so lange wachen und von selbst zurückkehren
#   bash deploy/anmeldung/eingang-neu-laden.sh --zurueck        # den Stand vor dem letzten Neuladen wieder einsetzen
#
# Ziel ist der SSH-Name oepnv (ZIEL=... für einen anderen).
#
# Ablauf auf der VM:
#  1. https://oepnv.net/ muss vorher mit 200 antworten, sonst bricht das Skript ab
#  2. die neue Datei im Container mit "caddy validate" prüfen
#  3. die laufende Datei nach /opt/oepnv-proxy/Caddyfile.vorher sichern, die neue an ihre Stelle schreiben (in die
#     bestehende Datei, nicht ersetzen: der Container hat die Datei selbst eingebunden und sähe eine neue nicht)
#  4. "caddy reload", danach https://oepnv.net/ prüfen, dass die Adresse des Besuchers ankommt, und jede Zeile aus
#     deploy/proxy/pruefung.txt (Weg und Text, der in der Antwort stehen muss)
#  5. misslingt 4., die gesicherte Datei zurückschreiben und erneut laden
#  6. mit WAECHTER_STUNDEN: ein Wächter (systemd-Einheit oepnv-eingang-waechter) prüft so lange jede Minute dieselben
#     Wege am Eingang selbst; nach drei Fehlern in Folge setzt er die gesicherte Datei ein und lädt neu
# Container und oepnv-proxy-eingang bleiben unberührt; laufende Verbindungen behalten ihren Weg.
set -euo pipefail

if [ "${1:-}" != "--auf-der-vm" ] && [ "${1:-}" != "--waechter" ]; then
  cd "$(dirname "$0")"
  ziel=${ZIEL:-oepnv}
  art=${1:-}
  case "$art" in "" | --zurueck) ;; *) echo "Unbekannte Angabe \"$art\". Erlaubt: nichts oder --zurueck." >&2; exit 1 ;; esac
  tar -cf - eingang-neu-laden.sh -C ../proxy Caddyfile pruefung.txt |
    ssh "$ziel" "set -e; d=\$(mktemp -d); tar -xf - -C \"\$d\"; rc=0; sudo WAECHTER_STUNDEN='${WAECHTER_STUNDEN:-}' bash \"\$d/eingang-neu-laden.sh\" --auf-der-vm $art || rc=\$?; rm -rf \"\$d\"; exit \$rc"
  exit $?
fi

# --- ab hier auf der VM, als root ---
ordner=/opt/oepnv-proxy
cd "$ordner"
lokal="http://${PROXY_ADRESSE:-127.0.0.1:8090}"

# inhalt_pruefen DATEI BASIS [curl-Angaben]: jede Zeile "<Weg> <Text>" der Datei muss unter BASIS mit 200 antworten und
# den Text enthalten. Leerzeilen und Zeilen mit # zählen nicht.
inhalt_pruefen() {
  local datei=$1 basis=$2 weg text antwort
  shift 2
  [ -r "$datei" ] || return 0
  while read -r weg text; do
    case "$weg" in "" | \#*) continue ;; esac
    antwort=$(curl -fsS --compressed --max-time 20 "$@" "$basis$weg" 2>/dev/null || true)
    if [ -z "$antwort" ] || ! printf '%s' "$antwort" | grep -qF -- "$text"; then
      echo "$basis$weg antwortet nicht mit 200 oder enthält \"$text\" nicht" >&2
      return 1
    fi
  done <"$datei"
}

# öffentliche Seite: 200; Prüfweg auf status.oepnv.net: nennt die Adresse des Besuchers, also die der VM selbst
pruefen() {
  local code
  for _ in 1 2 3 4 5; do
    code=$(curl -s -o /dev/null -w '%{http_code}' --max-time 20 https://oepnv.net/ || true)
    [ "$code" = 200 ] && break
    sleep 2
  done
  if [ "$code" != 200 ]; then
    echo "https://oepnv.net/ antwortet mit $code" >&2
    return 1
  fi
  # der Prüfweg status.oepnv.net/eingang-pruefen muss die öffentliche Adresse der VM nennen, keine aus dem VPN oder
  # einem Docker-Netz (sonst ginge X-Forwarded-For verloren)
  if grep -q '/eingang-pruefen' Caddyfile; then
    local adresse
    adresse=$(curl -s --max-time 10 https://status.oepnv.net/eingang-pruefen | sed -n 's/^Adresse des Besuchers: //p')
    if ! printf '%s' "$adresse" | grep -Eq '^[0-9a-f.:]+$' || printf '%s' "$adresse" | grep -Eq '^(10|172|100|127)\.'; then
      echo "status.oepnv.net nennt als Adresse des Besuchers '$adresse' statt der öffentlichen Adresse der VM" >&2
      return 1
    fi
  fi
}
neu_laden() { docker compose exec -T proxy caddy reload --config /etc/caddy/Caddyfile --adapter caddyfile; }

# --- Wächter: läuft als systemd-Einheit, prüft am Eingang selbst (ohne den Weg über das VPN, dessen Ausfall kein Grund
# für den Rückweg ist) und kehrt nach drei Fehlern in Folge von selbst zum gesicherten Stand zurück
if [ "${1:-}" = "--waechter" ]; then
  ende=$(($(date +%s) + ${2:?Stunden fehlen} * 3600))
  fehler=0
  echo "$(date -u '+%F %T UTC') Wächter beginnt, wacht ${2} Stunden" >>waechter.log
  while [ "$(date +%s)" -lt "$ende" ]; do
    sleep 60
    if [ "$(curl -s -o /dev/null -w '%{http_code}' --max-time 20 -H 'Host: oepnv.net' "$lokal/" || true)" = 200 ] &&
      inhalt_pruefen pruefung.txt "$lokal" -H 'Host: oepnv.net' 2>>waechter.log; then
      fehler=0
      continue
    fi
    fehler=$((fehler + 1))
    echo "$(date -u '+%F %T UTC') Prüfung misslungen ($fehler in Folge)" >>waechter.log
    if [ "$fehler" -ge 3 ]; then
      cp -p Caddyfile Caddyfile.verworfen
      cat Caddyfile.vorher >Caddyfile
      neu_laden >>waechter.log 2>&1 || true
      echo "$(date -u '+%F %T UTC') RÜCKWEG: Caddyfile.vorher wieder eingesetzt, der verworfene Stand liegt in Caddyfile.verworfen" >>waechter.log
      exit 1
    fi
  done
  echo "$(date -u '+%F %T UTC') Wächter endet ohne Rückweg" >>waechter.log
  exit 0
fi

# --- Rückweg von Hand: den Stand vor dem letzten Neuladen wieder einsetzen
if [ "${2:-}" = "--zurueck" ]; then
  [ -s Caddyfile.vorher ] || { echo "FEHLER: $ordner/Caddyfile.vorher fehlt, kein Stand zum Zurückkehren." >&2; exit 1; }
  systemctl stop oepnv-eingang-waechter 2>/dev/null || true
  cp -p Caddyfile Caddyfile.verworfen
  cat Caddyfile.vorher >Caddyfile
  neu_laden
  if pruefen; then
    echo "Stand vor dem letzten Neuladen wieder aktiv, https://oepnv.net/ antwortet mit 200. Der verworfene Stand liegt in $ordner/Caddyfile.verworfen."
    exit 0
  fi
  echo "ALARM: der alte Stand antwortet nicht. Direkter Weg: sudo systemctl stop oepnv-proxy-eingang" >&2
  exit 1
fi

quelle=$(dirname "$(readlink -f "$0")")
neu=$quelle/Caddyfile
sed -i 's/\r$//' "$neu" "$quelle/pruefung.txt"

if cmp -s "$neu" Caddyfile; then
  echo "Der Eingang hat diesen Stand schon."
  exit 0
fi
pruefen || { echo "FEHLER: schon vor dem Neuladen gestört, nichts geändert." >&2; exit 1; }

docker compose exec -T proxy sh -c 'cat > /config/Caddyfile.neu' <"$neu"
if ! docker compose exec -T proxy caddy validate --config /config/Caddyfile.neu --adapter caddyfile >/tmp/caddy-validate.log 2>&1; then
  cat /tmp/caddy-validate.log >&2
  echo "FEHLER: die neue Caddyfile ist ungültig (Meldung oben), nichts geändert." >&2
  exit 1
fi

systemctl stop oepnv-eingang-waechter 2>/dev/null || true
cp -p Caddyfile Caddyfile.vorher
cp "$neu" "Caddyfile.$(date +%Y%m%d-%H%M%S)"
cat "$neu" >Caddyfile

if neu_laden && pruefen && inhalt_pruefen "$quelle/pruefung.txt" https://oepnv.net; then
  ls -1t Caddyfile.2* 2>/dev/null | tail -n +11 | xargs -r rm -f # die letzten zehn Stände bleiben
  install -m 644 "$quelle/pruefung.txt" pruefung.txt
  install -m 755 "$quelle/eingang-neu-laden.sh" eingang-neu-laden.sh
  echo "Eingang neu geladen, https://oepnv.net/ antwortet mit 200."
  if [ -n "${WAECHTER_STUNDEN:-}" ]; then
    systemctl reset-failed oepnv-eingang-waechter 2>/dev/null || true
    systemd-run --quiet --unit oepnv-eingang-waechter --description "Rückweg des Eingangs von oepnv.net" \
      bash "$ordner/eingang-neu-laden.sh" --waechter "$WAECHTER_STUNDEN"
    echo "Wächter läuft $WAECHTER_STUNDEN Stunden (systemctl status oepnv-eingang-waechter, Protokoll $ordner/waechter.log)."
  fi
  exit 0
fi

echo "FEHLER nach dem Neuladen: alte Caddyfile wird wiederhergestellt." >&2
cat Caddyfile.vorher >Caddyfile
neu_laden || true
if pruefen; then
  echo "Alter Stand wieder aktiv, https://oepnv.net/ antwortet mit 200." >&2
else
  echo "ALARM: auch der alte Stand antwortet nicht. Direkter Weg: sudo systemctl stop oepnv-proxy-eingang" >&2
fi
exit 1
