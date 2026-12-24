#!/usr/bin/env bash
# Kartengrund einrichten: Skript nach /opt/oepnv-karte, Timer für den monatlichen Abruf, beim ersten Mal den Grund
# holen (5,8 GB, gut 10 Minuten). Ausgeliefert wird er vom Eingang (deploy/proxy).
# Aufruf auf dem Rechner mit dem Repo:  bash deploy/karte/ausrollen.sh   (ZIEL=... für einen anderen SSH-Namen als oepnv)
set -euo pipefail

if [ "${1:-}" != "--auf-der-vm" ]; then
  cd "$(dirname "$0")"
  ziel=${ZIEL:-oepnv}
  tar -cf - kartengrund.sh systemd ausrollen.sh |
    ssh "$ziel" 'set -e; d=$(mktemp -d); tar -xf - -C "$d"; sudo bash "$d/ausrollen.sh" --auf-der-vm; rc=$?; rm -rf "$d"; exit $rc'
  exit $?
fi

# --- ab hier auf der VM, als root ---
neu=$(dirname "$(readlink -f "$0")")
find "$neu" -type f -exec sed -i 's/\r$//' {} +
install -d -m 755 /opt/oepnv-karte /daten/oepnv/karte/kartengrund
install -m 755 "$neu/kartengrund.sh" /opt/oepnv-karte/
install -m 644 "$neu"/systemd/oepnv-kartengrund.* /etc/systemd/system/
systemctl daemon-reload
systemctl enable --now oepnv-kartengrund.timer >/dev/null
if [ ! -f /daten/oepnv/karte/kartengrund/stand.json ]; then
  echo "Erster Abruf des Kartengrunds läuft im Hintergrund: journalctl -fu oepnv-kartengrund"
  systemctl start --no-block oepnv-kartengrund.service
fi
systemctl list-timers oepnv-kartengrund.timer --no-pager | head -2
