#!/usr/bin/env bash
# Überwachung (Prometheus, Grafana, Exporter) ausrollen: Dateien auf die VM kopieren, Abbilder nach Digest holen,
# starten, prüfen.
# Aufruf auf dem Rechner mit dem Repo:  bash deploy/monitoring/ausrollen.sh
# Ziel ist der SSH-Name oepnv (ZIEL=... für einen anderen). /opt/oepnv-monitoring/.env muss es schon geben
# (Vorlage .env.beispiel). Endet mit Fehler, wenn ein Dienst nicht gesund ist oder Prometheus ein Ziel nicht erreicht.
#
# Vor jeder Änderung sichert das Skript die bisherigen Dateien nach /opt/oepnv-monitoring/vorher; zurueck.sh stellt
# sie wieder her. Die Messwerte bleiben bei beidem erhalten.
set -euo pipefail

if [ "${1:-}" != "--auf-der-vm" ]; then
  cd "$(dirname "$0")"
  ziel=${ZIEL:-oepnv}
  tar -cf - compose.yml prometheus grafana blackbox ausrollen.sh zurueck.sh |
    ssh "$ziel" 'set -e; d=$(mktemp -d); tar -xf - -C "$d"; sudo bash "$d/ausrollen.sh" --auf-der-vm; rc=$?; rm -rf "$d"; exit $rc'
  exit $?
fi

# --- ab hier auf der VM, als root ---
neu=$(dirname "$(readlink -f "$0")")
ordner=/opt/oepnv-monitoring
daten=/daten/oepnv/monitoring
: "${WARTEN:=180}" # Sekunden, bis alle Dienste gesund sein müssen

install -d -m 755 "$ordner"
if [ ! -s "$ordner/.env" ]; then
  echo "FEHLER: $ordner/.env fehlt. Aus deploy/monitoring/.env.beispiel anlegen (Rechte 600), dann erneut ausrollen." >&2
  exit 1
fi
chmod 600 "$ordner/.env"
# Prometheus läuft als 65534, Grafana als 472
install -d -m 750 -o 65534 -g 65534 "$daten/prometheus"
install -d -m 750 -o 472 -g 0 "$daten/grafana"

# Dateien aus einem Windows-Checkout können CRLF tragen
find "$neu" -type f \( -name '*.yml' -o -name '*.json' -o -name '*.sh' \) -exec sed -i 's/\r$//' {} +

cd "$ordner"
if [ -f compose.yml ]; then
  rm -rf vorher && mkdir vorher
  cp -a compose.yml prometheus grafana vorher/
  if [ -d blackbox ]; then cp -a blackbox vorher/; fi
fi
# Ordner, die in Container eingebunden sind, nur leeren und füllen, nie ersetzen: ein Container behielte sonst den
# gelöschten alten Ordner. Deshalb bindet compose.yml nur ganze Ordner ein, nie einen Unterordner.
ersetze_inhalt() { install -d "$2" && find "$2" -mindepth 1 -delete && cp -a "$1/." "$2/"; }
ersetze_inhalt "$neu/prometheus" prometheus
ersetze_inhalt "$neu/grafana" grafana
ersetze_inhalt "$neu/blackbox" blackbox
cp "$neu/compose.yml" "$neu/ausrollen.sh" "$neu/zurueck.sh" .
chmod -R go-w . && chmod -R a+rX prometheus grafana blackbox

docker compose config -q
docker compose pull -q
# nicht über compose: Prometheus hat eine feste Adresse, ein zweiter Container daneben bekäme sie nicht
docker run --rm --network none -v "$ordner/prometheus:/etc/prometheus:ro" --entrypoint promtool "$(docker compose config --images prometheus)" \
  check config /etc/prometheus/prometheus.yml >/dev/null || {
  echo "FEHLER: prometheus.yml oder regeln.yml ist ungültig (Meldung oben). Der laufende Prometheus liest sie erst nach einem Signal. Zurück: sudo bash $ordner/zurueck.sh" >&2
  exit 1
}
ausgabe=$(docker compose up -d --remove-orphans 2>&1) || {
  echo "$ausgabe" >&2
  echo "FEHLER: docker compose up -d ist fehlgeschlagen (Meldung oben). Zurück: sudo bash $ordner/zurueck.sh" >&2
  exit 1
}
printf '%s\n' "$ausgabe" | grep -E 'Recreat|Creat|Start' || echo "Alle Dienste liefen schon mit diesem Stand."

fehler() {
  echo "FEHLER: $1 Zurück: sudo bash $ordner/zurueck.sh" >&2
  exit 1
}
ende=$((SECONDS + WARTEN))
for dienst in prometheus grafana; do
  until [ "$(docker inspect -f '{{.State.Health.Status}}' "$(docker compose ps -q "$dienst")" 2>/dev/null)" = healthy ]; do
    if [ $SECONDS -ge $ende ]; then
      docker compose logs --tail 30 "$dienst" >&2
      fehler "$dienst ist nach $WARTEN s nicht gesund (Protokoll oben)."
    fi
    sleep 5
  done
done
# geänderte Ziele ohne Neustart übernehmen; erst wenn Prometheus läuft, ein frisch gestarteter endete sonst am Signal
# Das Signal kommt aus dem Container, nicht von „docker kill“: Danach gälte er als von Hand angehalten, und Docker startete ihn
# weder nach einem Absturz noch nach einem Neustart der VM (25.12.2026)
docker compose exec -T prometheus kill -HUP 1
for dienst in node-exporter cadvisor blackbox; do
  [ "$(docker inspect -f '{{.State.Running}}' "$(docker compose ps -q "$dienst")" 2>/dev/null)" = true ] ||
    fehler "$dienst läuft nicht: docker compose -f $ordner/compose.yml logs $dienst"
done

# über die Adressen, unter denen der Eingang die Dienste erreicht
[ "$(curl -s -o /dev/null -w '%{http_code}' http://172.31.90.11:9090/-/ready)" = 200 ] || fehler "Prometheus antwortet dem Eingang nicht."
[ "$(curl -s -o /dev/null -w '%{http_code}' http://172.31.90.12:3000/api/health)" = 200 ] || fehler "Grafana antwortet dem Eingang nicht."

# alle Ziele erreichbar? Prometheus liest alle 15 s; nach dem Start eine Runde abwarten. Ziele der beiden Stapel dürfen
# fehlen (der bisherige steht zum Teil still), sie werden nur genannt.
sleep 20
unten() {
  curl -s --data-urlencode "query=$1" http://172.31.90.11:9090/api/v1/query |
    grep -o '"instance":"[^"]*"' | cut -d'"' -f4 | sort -u | paste -sd' ' || true
}
fehlt=$(unten 'up{stack=""} == 0')
[ -z "$fehlt" ] || fehler "Prometheus erreicht diese Ziele nicht: $fehlt (Seite Status > Targets)."
fehlt=$(unten 'up{stack!=""} == 0')
[ -z "$fehlt" ] || echo "Hinweis: Ziele der Stapel nicht erreichbar: $fehlt"
# ohne Regeln fiele keine Störung auf
grep -q '"mail":"ja"' <<<"$(curl -s 'http://172.31.90.11:9090/api/v1/rules?type=alert')" || fehler "Prometheus hat keine Regeln mit mail geladen (docker compose logs prometheus)."

docker compose ps --format '{{.Service}}: {{.Status}}'
echo "Überwachung läuft, alle Ziele erreichbar."
