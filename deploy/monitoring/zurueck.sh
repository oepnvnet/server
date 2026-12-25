#!/usr/bin/env bash
# Überwachung auf den Stand vor dem letzten Ausrollen zurücksetzen (Dateien und damit Abbilder; Messwerte bleiben).
# Aufruf: ssh oepnv sudo bash /opt/oepnv-monitoring/zurueck.sh
# Ganz abschalten, ohne Messwerte zu löschen: ssh oepnv sudo docker compose -f /opt/oepnv-monitoring/compose.yml down
set -euo pipefail
ordner=/opt/oepnv-monitoring
cd "$ordner"

if [ ! -f vorher/compose.yml ]; then
  echo "FEHLER: $ordner/vorher fehlt, es gibt keinen früheren Stand." >&2
  exit 1
fi
# eingebundene Ordner nur leeren und füllen, nie ersetzen
for o in prometheus grafana blackbox; do
  [ -d "vorher/$o" ] || continue
  find "$o" -mindepth 1 -delete && cp -a "vorher/$o/." "$o/"
done
cp vorher/compose.yml .

docker compose up -d --remove-orphans --wait --wait-timeout 180
# nicht über „docker kill“, siehe ausrollen.sh
docker compose exec -T prometheus kill -HUP 1
for url in http://172.31.90.11:9090/-/ready http://172.31.90.12:3000/api/health; do
  [ "$(curl -s -o /dev/null -w '%{http_code}' "$url")" = 200 ] || {
    echo "FEHLER: $url antwortet nach dem Zurücksetzen nicht. Protokoll: docker compose -f $ordner/compose.yml logs" >&2
    exit 1
  }
done
echo "Überwachung läuft wieder mit dem früheren Stand."
