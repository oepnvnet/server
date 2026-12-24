#!/usr/bin/env bash
# Einstellungen von SSH (sshd-oepnv.conf) übernehmen, mit einem Rückweg, der von selbst greift.
# Aufruf auf dem Rechner mit dem Repo:  bash deploy/vm/ssh-anwenden.sh
# Ziel ist der SSH-Name oepnv (ZIEL=... für einen anderen), FRIST=... Sekunden bis zum Rückweg (Vorgabe 180).
#
# Ablauf:
#  1. eine neue Anmeldung als Betriebskonto mit sudo muss vorher gelingen
#  2. auf der VM stellt ein Zeitgeber (systemd-run, läuft ohne die SSH-Verbindung) nach FRIST Sekunden die bisherige Datei
#     wieder her und lädt sshd neu
#  3. neue Datei einsetzen, mit "sshd -t" prüfen, sshd neu laden; bestehende Verbindungen bleiben
#  4. vom Rechner aus neue Verbindungen öffnen: root wird abgewiesen, Anmeldung und sudo gelingen
#  5. erst dann hält diese neue Verbindung den Zeitgeber an. Misslingt 4., greift der Zeitgeber
# Zurück von Hand (auf der VM): sudo bash /etc/ssh/oepnv-ssh-zurueck.sh
set -euo pipefail

datei=/etc/ssh/sshd_config.d/oepnv.conf
rueckweg=/etc/ssh/oepnv-ssh-zurueck.sh
einheit=oepnv-ssh-zurueck

if [ "${1:-}" != "--auf-der-vm" ]; then
  cd "$(dirname "$0")"
  ziel=${ZIEL:-oepnv}
  frist=${FRIST:-180}
  # jede Prüfung über eine eigene Verbindung, nie über eine schon offene
  neu() { ssh -o ControlMaster=no -o ControlPath=none -o ConnectTimeout=15 -o BatchMode=yes "$@"; }

  neu "$ziel" 'sudo -n true' || { echo "FEHLER: Anmeldung oder sudo gelingt schon vorher nicht, nichts geändert." >&2; exit 1; }
  tar -cf - ssh-anwenden.sh sshd-oepnv.conf |
    neu "$ziel" "set -e; d=\$(mktemp -d); tar -xf - -C \"\$d\"; rc=0; sudo bash \"\$d/ssh-anwenden.sh\" --auf-der-vm $frist || rc=\$?; rm -rf \"\$d\"; exit \$rc"

  # sshd übernimmt die Datei erst kurz nach dem Neuladen; eine Prüfung davor sähe noch die alte. Dass root abgewiesen
  # wird, zeigt, dass die neue gilt; erst danach zählt die Anmeldung.
  sleep 3
  for i in 1 2 3 4 5 6; do
    neu -l root "$ziel" true 2>/dev/null || break
    [ "$i" -lt 6 ] || { echo "FEHLER: root kann sich noch anmelden. Der Zeitgeber stellt die bisherige Datei wieder her." >&2; exit 1; }
    sleep 1
  done
  if ! neu "$ziel" 'sudo -n true'; then
    echo "FEHLER: neue Anmeldung gelingt nicht. Der Zeitgeber stellt die bisherige Datei nach höchstens $frist s wieder her." >&2
    exit 1
  fi
  neu "$ziel" "sudo systemctl stop $einheit.timer && ! systemctl is-active --quiet $einheit.timer && sudo sshd -T | grep -i '^permitrootlogin'"
  echo "SSH übernommen: neue Anmeldung mit sudo gelingt, root wird abgewiesen, der Zeitgeber ist angehalten."
  exit 0
fi

# --- ab hier auf der VM, als root ---
frist=$2
neu=$(dirname "$(readlink -f "$0")")/sshd-oepnv.conf
sed -i 's/\r$//' "$neu"

systemctl stop "$einheit.timer" 2>/dev/null || true
systemctl reset-failed "$einheit.service" "$einheit.timer" 2>/dev/null || true
rm -f "$datei.vorher"
[ ! -f "$datei" ] || cp -p "$datei" "$datei.vorher" # die Endung .vorher liest sshd nicht (Include *.conf)
cat > "$rueckweg" <<ZURUECK
#!/bin/sh
# Stand vor dem letzten ssh-anwenden.sh wieder einsetzen
if [ -f $datei.vorher ]; then cp -p $datei.vorher $datei; else rm -f $datei; fi
/usr/sbin/sshd -t && systemctl reload ssh
ZURUECK
chmod 700 "$rueckweg"

systemd-run --quiet --unit "$einheit" --on-active="$frist" --timer-property=AccuracySec=1s /bin/sh "$rueckweg"
systemctl is-active --quiet "$einheit.timer" || { echo "FEHLER: der Zeitgeber läuft nicht, nichts geändert." >&2; exit 1; }
install -m 644 "$neu" "$datei"
if ! /usr/sbin/sshd -t; then
  sh "$rueckweg"
  systemctl stop "$einheit.timer"
  echo "FEHLER: sshd nimmt die Datei nicht an (Meldung oben), bisherige Datei wieder eingesetzt." >&2
  exit 1
fi
systemctl reload ssh
echo "Neue Datei aktiv; ohne Bestätigung stellt der Zeitgeber nach $frist s die bisherige wieder her."
