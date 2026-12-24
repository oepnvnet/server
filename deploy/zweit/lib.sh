# Gemeinsames für ausrollen.sh, zurueck.sh und vergleich.sh des zweiten Stapels. Einlesen mit `. ./lib.sh` im Ordner deploy/zweit.
# Einstellungen über die Umgebung; die Vorgaben passen zur VM von oepnv.net.

: "${ZWEIT_WURZEL:=/opt/oepnv-zweit}"            # Checkout (repo/), .env und Stand des Stapels
: "${ZWEIT_DATEN:=/daten/oepnv/zweit}"            # eigene Daten: clickhouse/, daten/, tage/, oberflaeche/, gleise/, verarbeiter/
: "${QUELLE_DATEN:=/daten/fahrtenschreiber/daten}" # Rohdaten des laufenden Stapels, nur gelesen
: "${ZWEIT_QUELLE:=https://github.com/oepnvnet/server.git}"
: "${ZWEIT_BAUER:=oepnv-zweit-bau}"               # eigener BuildKit mit CPU- und Speichergrenze
: "${ZWEIT_BAUER_CPUS:=2}"
: "${ZWEIT_BAUER_SPEICHER:=3g}"
: "${ZWEIT_BAUER_IMAGE:=moby/buildkit:v0.35.2@sha256:806a47f64ca083ba5729962932a9a5221cce2caf09948e20e671161835091f0c}"
: "${ZWEIT_WARTEN:=600}"                          # Sekunden, bis jeder Dienst gesund sein muss (die Auskunft lädt den Fahrplan)
: "${ZWEIT_SPERRE:=/run/lock/oepnv-zweit.lock}"
export ZWEIT_DATEN QUELLE_DATEN
ZWEIT_ENV="$ZWEIT_WURZEL/.env"; export ZWEIT_ENV
ZWEIT_REPO="$ZWEIT_WURZEL/repo"
# ID des laufenden Abbilds als ZWEIT_IMAGE. Nicht in .env: die ist auch die Umgebung der Dienste, und compose erstellte
# mit jeder neuen ID auch ClickHouse neu.
ZWEIT_ABBILD="$ZWEIT_WURZEL/abbild.env"
# da, solange der Sammler dieses Stapels alle Quellen abruft (sammler-uebernehmen.sh): Quellen, Ordner und Grenzen
ZWEIT_UEBERNAHME="$ZWEIT_WURZEL/uebernahme.env"
# ZWEIT_START: nur diese Dienste starten und prüfen (Vorgabe alle), etwa beim ersten Aufbau "clickhouse"
: "${ZWEIT_START:=clickhouse sammler verarbeiter auskunft}"
# Gibt es die Datei strecken.an im Ordner des Stapels, gehören gleise und strassen dazu (docs/betrieb.md, „Streckendateien“)
if [ -e "$ZWEIT_WURZEL/strecken.an" ] && [ "$ZWEIT_START" = "clickhouse sammler verarbeiter auskunft" ]; then
  ZWEIT_START="$ZWEIT_START gleise strassen"
fi
ZWEIT_DIENSTE=$(printf '%s
' $ZWEIT_START | { grep -vx clickhouse || true; } | tr '
' ' ')

fehler() { echo "FEHLER: $*" >&2; exit 1; }

# dc: docker compose für diesen Stapel, aus dem Checkout. --env-file: die Grenzen in compose.yml (${ZWEIT_*_SPEICHER} und
# andere) kommen aus $ZWEIT_ENV; ohne die Angabe setzte jedes `dc up` die Vorgaben aus compose.yml ein, auch wenn .env
# andere Werte nannte (19.12.2026, Verarbeiter mit 3 statt 7 GiB neu erstellt).
dc() {
  [ -r "$ZWEIT_ENV" ] || fehler "$ZWEIT_ENV fehlt oder ist nicht lesbar; ohne sie nähme compose die Vorgaben. Als root ausführen."
  local abbild=()
  [ -r "$ZWEIT_ABBILD" ] && abbild=(--env-file "$ZWEIT_ABBILD")
  [ -r "$ZWEIT_UEBERNAHME" ] && abbild+=(--env-file "$ZWEIT_UEBERNAHME")
  # Prüfsumme der Dateien von ClickHouse als Label: ändert sich eine, erstellt compose den Container neu. Ohne sie bliebe
  # er beim alten Stand, denn eingebundene Dateien zählen für compose nicht.
  ZWEIT_CLICKHOUSE_KONFIG=$(cat "$ZWEIT_REPO"/deploy/zweit/clickhouse/*.xml "$ZWEIT_REPO"/deploy/clickhouse/p*.xml | sha256sum | cut -c1-16) \
    docker compose --project-directory "$ZWEIT_REPO/deploy/zweit" -f "$ZWEIT_REPO/deploy/zweit/compose.yml" \
    --env-file "$ZWEIT_ENV" "${abbild[@]}" "$@"
}

# abbild_merken BILD: die Go-Dienste starten mit genau diesem Abbild (ID), nicht mit einem Tag, das jemand umhängen kann
abbild_merken() {
  local id
  id=$(docker image inspect -f '{{.Id}}' "$1") || fehler "Das Abbild $1 fehlt."
  printf '# von ausrollen.sh oder zurueck.sh geschrieben: %s\nZWEIT_IMAGE=%s\n' "$1" "$id" > "$ZWEIT_ABBILD.neu"
  chmod 644 "$ZWEIT_ABBILD.neu"
  mv "$ZWEIT_ABBILD.neu" "$ZWEIT_ABBILD"
}

# ein_sammler: bricht ab, wenn nach der Übernahme auch der bisherige Sammler läuft. Zwei Sammler im selben Rohspeicher
# zerstören sich die Segmente.
ein_sammler() {
  [ -e "$ZWEIT_UEBERNAHME" ] || return 0
  [ "$(docker inspect -f '{{.State.Running}}' "${ALT_SAMMLER:-deploy-sammler-1}" 2>/dev/null || echo false)" = true ] || return 0
  fehler "Der bisherige Sammler (${ALT_SAMMLER:-deploy-sammler-1}) läuft neben dem neuen im selben Rohspeicher. Einen sofort anhalten: docker stop ${ALT_SAMMLER:-deploy-sammler-1}"
}

# ordner_anlegen: eigene Datenordner mit den Eigentümern der Container (ClickHouse 101, Go-Dienste 65532)
ordner_anlegen() {
  install -d -m 755 "$ZWEIT_DATEN"
  install -d -m 750 -o 101 -g 101 "$ZWEIT_DATEN/clickhouse"
  install -d -m 755 -o 65532 -g 65532 "$ZWEIT_DATEN/daten" "$ZWEIT_DATEN/daten/roh" "$ZWEIT_DATEN/daten/zustand" \
    "$ZWEIT_DATEN/daten/arbeit" "$ZWEIT_DATEN/tage" "$ZWEIT_DATEN/gleise" "$ZWEIT_DATEN/gleise/strassen" \
    "$ZWEIT_DATEN/verarbeiter"
  install -d -m 755 "$ZWEIT_DATEN/oberflaeche"
}

# gesund_warten: jeder Dienst antwortet gesund, ClickHouse meldet healthy. Ausgabe je Dienst; Rückgabe 1 bei einem Fehler.
gesund_warten() {
  local ende=$(( $(date +%s) + ZWEIT_WARTEN )) f=0 name port erlaubt pfad
  until [ "$(docker inspect -f '{{.State.Health.Status}}' "$(dc ps -q clickhouse)" 2>/dev/null)" = healthy ]; do
    if [ "$(date +%s)" -ge "$ende" ]; then echo "FEHLER: clickhouse ist nicht gesund. Log: docker logs --tail 50 oepnv-zweit-clickhouse-1" >&2; return 1; fi
    sleep 3
  done
  echo "Gesund: clickhouse"
  for paar in sammler=18190 verarbeiter=18191 auskunft=18192; do
    name=${paar%%=*}; port=${paar#*=}
    case " $ZWEIT_DIENSTE " in *" $name "*) ;; *) continue ;; esac
    # /health des Verarbeiters meldet 503, solange eine Quelle gestört ist (etwa während er aufholt); dort genügt eine Antwort
    erlaubt=200; [ "$name" = verarbeiter ] && erlaubt='200|503'
    # die Auskunft ist erst bereit, wenn Fahrplan und Echtzeit für jetzt geladen sind (/bereit ab 0.3.15, sonst /health)
    pfad=/health
    if [ "$name" = auskunft ]; then
      pfad=/bereit
      [ "$(curl -s --max-time 10 -o /dev/null -w '%{http_code}' "http://127.0.0.1:$port/bereit")" = 404 ] && pfad=/health
    fi
    until curl -sS --max-time 10 -o /dev/null -w '%{http_code}' "http://127.0.0.1:$port$pfad" 2>/dev/null | grep -qxE "$erlaubt"; do
      if [ "$(date +%s)" -ge "$ende" ]; then
        echo "FEHLER: $name antwortet unter 127.0.0.1:$port$pfad nicht gesund. Log: docker logs --tail 50 oepnv-zweit-$name-1" >&2
        f=1; break
      fi
      sleep 5
    done
    [ "$f" = 0 ] && echo "Gesund: $name"
  done
  return $f
}

# bilder_pruefen BILD: jeder Go-Dienst läuft mit diesem Image
bilder_pruefen() {
  local soll ist c f=0
  soll=$(docker image inspect -f '{{.Id}}' "$1")
  for d in $ZWEIT_DIENSTE; do
    c=$(dc ps -q "$d" | head -1)
    ist=$([ -n "$c" ] && docker inspect -f '{{.Image}}' "$c" || echo fehlt)
    if [ "$ist" != "$soll" ]; then echo "FEHLER: $d nutzt nicht $1." >&2; f=1; else echo "Image ok: $d"; fi
  done
  return $f
}
