#!/usr/bin/env bash
# Firewall der VM einrichten oder ändern, mit einem Rückweg, der von selbst greift.
# Aufruf auf dem Rechner mit dem Repo:  bash deploy/vm/sperre-anwenden.sh
# Ziel ist der SSH-Name oepnv (ZIEL=... für einen anderen).
#
# Ablauf auf der VM:
#  1. https://oepnv.net/ muss vorher mit 200 antworten
#  2. ein Zeitgeber nimmt die Regeln nach 60 Sekunden wieder heraus (systemd-run, läuft auch, wenn die SSH-Verbindung
#     abreißt)
#  3. Regeln setzen, dann prüfen: https://oepnv.net/ antwortet, der Prüfweg nennt die öffentliche Adresse der VM,
#     und aus einem Docker-Netz ist die Auskunft über die Adresse der VM nicht mehr erreichbar
#  4. gelingt alles: Zeitgeber anhalten und oepnv-sperre.service einschalten (gilt nach jedem Neustart); sonst die
#     Regeln sofort herausnehmen
# Zurück von Hand: sudo systemctl disable --now oepnv-sperre
set -euo pipefail

if [ "${1:-}" != "--auf-der-vm" ]; then
  cd "$(dirname "$0")"
  ziel=${ZIEL:-oepnv}
  tar -cf - sperre-anwenden.sh oepnv-sperre oepnv-sperre.service |
    ssh "$ziel" 'set -e; d=$(mktemp -d); tar -xf - -C "$d"; sudo bash "$d/sperre-anwenden.sh" --auf-der-vm; rc=$?; rm -rf "$d"; exit $rc'
  exit $?
fi

# --- ab hier auf der VM, als root ---
neu=$(dirname "$(readlink -f "$0")")
sed -i 's/\r$//' "$neu/oepnv-sperre" "$neu/oepnv-sperre.service"

seite() {
  local code
  for _ in 1 2 3 4 5; do
    code=$(curl -s -o /dev/null -w '%{http_code}' --max-time 15 https://oepnv.net/ || true)
    [ "$code" = 200 ] && return 0
    sleep 2
  done
  echo "https://oepnv.net/ antwortet mit $code" >&2
  return 1
}
besucher() {
  local a
  a=$(curl -s --max-time 10 https://status.oepnv.net/eingang-pruefen | sed -n 's/^Adresse des Besuchers: //p')
  printf '%s' "$a" | grep -Eq '^[0-9.]+$' && ! printf '%s' "$a" | grep -Eq '^(10|172|100|127)\.' ||
    { echo "Prüfweg nennt '$a' statt der öffentlichen Adresse der VM" >&2; return 1; }
}
# aus einem Docker-Netz über die Adresse der VM: vorher erreichbar, danach nicht
# (Abbild mit wget: das des Eingangs, über den Digest)
werkzeug=caddy:2.10-alpine@sha256:4c6e91c6ed0e2fa03efd5b44747b625fec79bc9cd06ac5235a779726618e530d
von_innen() {
  docker run --rm --network oepnv-proxy_default --entrypoint wget "$werkzeug" -q -T 4 -O /dev/null "http://172.31.90.1:$1/" 2>/dev/null
}

seite || { echo "FEHLER: schon vorher gestört, nichts geändert." >&2; exit 1; }
# ohne Regeln muss die Prüfung von innen durchkommen, sonst sagt sie danach nichts
if [ -x /usr/local/sbin/oepnv-sperre ]; then /usr/local/sbin/oepnv-sperre aus; fi
von_innen 8083 || { echo "FEHLER: die Prüfung aus einem Docker-Netz erreicht 8083 schon ohne Regeln nicht." >&2; exit 1; }
install -m 755 "$neu/oepnv-sperre" /usr/local/sbin/oepnv-sperre
install -m 644 "$neu/oepnv-sperre.service" /etc/systemd/system/oepnv-sperre.service
systemctl daemon-reload

systemctl stop oepnv-sperre-zurueck.timer 2>/dev/null || true
systemctl reset-failed oepnv-sperre-zurueck.service oepnv-sperre-zurueck.timer 2>/dev/null || true
systemd-run --quiet --unit oepnv-sperre-zurueck --on-active=60 /usr/local/sbin/oepnv-sperre aus
echo "Regeln setzen; ohne Bestätigung nimmt sie der Zeitgeber nach 60 s wieder heraus."
/usr/local/sbin/oepnv-sperre an

ok=1
seite || ok=0
besucher || ok=0
if [ "$ok" = 1 ]; then
  # Wirkung: ohne Antwort aus einem Docker-Netz
  if von_innen 8083 || von_innen 8090; then echo "FEHLER: 8083 oder 8090 aus einem Docker-Netz noch erreichbar." >&2; ok=0; fi
fi
if [ "$ok" != 1 ]; then
  /usr/local/sbin/oepnv-sperre aus
  systemctl stop oepnv-sperre-zurueck.timer 2>/dev/null || true
  echo "FEHLER: Regeln wieder herausgenommen." >&2
  seite && echo "https://oepnv.net/ antwortet wieder." >&2
  exit 1
fi
systemctl stop oepnv-sperre-zurueck.timer
systemctl enable --now oepnv-sperre.service >/dev/null 2>&1
/usr/local/sbin/oepnv-sperre zeige
echo "Firewall gesetzt und eingeschaltet; https://oepnv.net/ antwortet mit 200."
