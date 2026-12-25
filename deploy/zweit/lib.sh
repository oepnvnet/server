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
# Empfänger und Zugang für Meldungen per Mail; gibt es die Datei, gehört der Dienst waechter dazu (meldungen.sh)
ZWEIT_MELDER="$ZWEIT_WURZEL/melder.env"; export ZWEIT_MELDER
# Wer sie hält, startet gerade Dienste neu (umbau_beginnt); so lange meldet waechter nichts
: "${ZWEIT_UMBAU:=/run/lock/oepnv-zweit-umbau.lock}"
# ZWEIT_START: nur diese Dienste starten und prüfen (Vorgabe alle), etwa beim ersten Aufbau "clickhouse"
: "${ZWEIT_START:=clickhouse sammler verarbeiter auskunft}"
if [ "$ZWEIT_START" = "clickhouse sammler verarbeiter auskunft" ]; then
  # Gibt es die Datei strecken.an im Ordner des Stapels, gehören gleise und strassen dazu (docs/betrieb.md, „Streckendateien“)
  if [ -e "$ZWEIT_WURZEL/strecken.an" ]; then ZWEIT_START="$ZWEIT_START gleise strassen"; fi
  if [ -s "$ZWEIT_MELDER" ]; then ZWEIT_START="$ZWEIT_START waechter"; fi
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

# umbau_beginnt: bis das Skript endet, auch hart, gelten Neustarts als gewollt. Nicht die Sperre ZWEIT_SPERRE: Die hält auch
# ein Neuaufbau über Stunden, und in der Zeit sollen Meldungen kommen
umbau_beginnt() { exec 8>"$ZWEIT_UMBAU"; flock -w 5 8 || echo "Hinweis: $ZWEIT_UMBAU ist belegt." >&2; }

g() { git -c safe.directory="$ZWEIT_REPO" -C "$ZWEIT_REPO" "$@"; }
abbild_id() { docker image inspect -f '{{.Id}}' "$1" 2>/dev/null || fehler "Das Abbild $1 fehlt."; }
container_von() { docker ps -aq --filter "name=^oepnv-zweit-$1-1\$"; } # auch Dienste, die der Checkout nicht mehr kennt
# bleibt_stehen DIENST: compose ließe den laufenden Container bei "up" stehen (--dry-run ändert nichts)
bleibt_stehen() { dc --dry-run up -d --no-deps "$1" 2>&1 | grep -E "Container oepnv-zweit-$1-1 +Running" >/dev/null; }
# steht CONTAINER: Rückgabe 0 nur, wenn Docker sicher sagt, dass er nicht läuft (angehalten oder nicht da)
steht() {
  local da
  da=$(docker ps -aq --filter "name=^$1\$") || return 1
  [ -z "$da" ] || [ "$(docker inspect -f '{{.State.Running}}' "$1" 2>/dev/null)" = false ]
}
laeuft() { [ "$(docker inspect -f '{{.State.Running}}' "$(container_von "$1")" 2>/dev/null)" = true ]; }
frei_mb() { awk '/MemAvailable/ {print int($2 / 1024)}' /proc/meminfo; }
status_von() { curl -s --max-time 10 -o /dev/null -w '%{http_code}' "$1" 2>/dev/null || true; }

# wirksam DIENST ABBILD: die Einstellungen aus fahrtenschreiber.toml, wie dieses Abbild sie liest, ohne die Abschnitte, die
# der Dienst nicht benutzt
wirksam() {
  local weg='api|auskunft|gleise|strassen|statistik|waechter'
  [ "$1" != sammler ] || weg="$weg|editor"
  docker run --rm --network none -v "$ZWEIT_REPO/deploy/zweit/fahrtenschreiber.toml:/k.toml:ro" "$2" einstellungen -konfig /k.toml 2>&1 \
    | awk -v weg="^\\\\[(\\\\[)?($weg)[].]" '/^\[/ {aus = ($0 ~ weg)} !aus'
}

# betroffen DIENST SHA ID: Rückgabe 0 und der Grund auf der Ausgabe, wenn der Dienst für diesen Stand neu entstehen muss
betroffen() {
  local d=$1 sha=$2 neu=$3 alt stand pfade
  laeuft "$d" || { echo "läuft nicht"; return 0; }
  alt=$(docker inspect -f '{{.Image}}' "$(container_von "$d")")
  if [ "$alt" = "$neu" ] && bleibt_mit "$d" "$neu"; then return 1; fi
  [ "$d" != auskunft ] || { echo "neuer Stand"; return 0; }
  stand=$(docker image inspect -f '{{range .RepoTags}}{{println .}}{{end}}' "$alt" 2>/dev/null | sed -n 's/^oepnv-zweit:\([0-9a-f]\{12\}\)$/\1/p' | head -1)
  [ -n "$stand" ] || { echo "Stand seines Abbilds unbekannt"; return 0; }
  mapfile -t pfade < <(sed -n "s/^$d //p" "$ZWEIT_REPO/deploy/zweit/dienste.txt" 2>/dev/null)
  [ "${#pfade[@]}" -gt 0 ] || { echo "keine Angaben in dienste.txt"; return 0; }
  if ! g diff --quiet "$stand" "$sha" -- "${pfade[@]}" ':(exclude,glob)**/*_test.go' ':(exclude,glob)**/testdata/**'; then
    echo "geändert: $(g diff --name-only "$stand" "$sha" -- "${pfade[@]}" ':(exclude,glob)**/*_test.go' ':(exclude,glob)**/testdata/**' | xargs -r -n1 dirname | sort -u | paste -sd' ')"
    return 0
  fi
  if ! bleibt_mit "$d" "$alt"; then echo "geändert: compose.yml, .env oder Quellen"; return 0; fi
  # Das bisherige Abbild muss die neue Datei auch lesen können: Beim nächsten Neustart bekommt der Dienst sie.
  if ! { alt=$(wirksam "$d" "$alt") && neu=$(wirksam "$d" "$neu") && [ "$alt" = "$neu" ]; }; then echo "geänderte Einstellungen"; return 0; fi
  return 1
}

# bleibt_mit DIENST ID: compose ließe den Dienst mit diesem Abbild stehen
bleibt_mit() {
  local var
  var="ZWEIT_IMAGE_$(printf '%s' "$1" | tr 'a-z-' 'A-Z_')"
  (export "$var=$2"; bleibt_stehen "$1")
}

# umstellung_planen SHA ID: stellt fest, welche Go-Dienste neu entstehen (NEUE_DIENSTE), und merkt sich die Abbilder: Der
# Checkout steht schon auf SHA. Bis umstellung_gilt lässt sich alles mit umstellung_verwerfen zurücknehmen.
NEUE_DIENSTE="" UMSTELLUNG_OFFEN="" HELFER_NEU="" CLICKHOUSE_NEU=""
umstellung_planen() {
  local sha=$1 id=$2 d grund behalten=""
  NEUE_DIENSTE=""
  case " $ZWEIT_START " in *" waechter "*)
    if ! dc --profile meldungen config --services 2>/dev/null | grep -x waechter >/dev/null; then
      echo "waechter: Diesen Dienst kennt der Stand noch nicht. Bis zum nächsten Ausrollen kommen KEINE Meldungen per Mail."
      ZWEIT_START=${ZWEIT_START/ waechter/}
      ZWEIT_DIENSTE=${ZWEIT_DIENSTE/ waechter/}
    fi ;;
  esac
  for d in $ZWEIT_DIENSTE; do
    case "$d" in gleise | strassen) NEUE_DIENSTE="$NEUE_DIENSTE $d"; continue ;; esac
    if grund=$(betroffen "$d" "$sha" "$id"); then
      echo "$d: entsteht neu ($grund)"
      NEUE_DIENSTE="$NEUE_DIENSTE $d"
    else
      echo "$d: unverändert, läuft weiter"
      behalten="$behalten$(printf 'ZWEIT_IMAGE_%s=%s' "$(printf '%s' "$d" | tr a-z A-Z)" "$(docker inspect -f '{{.Image}}' "$(container_von "$d")")")"$'\n'
    fi
  done
  if [ -e "$ZWEIT_ABBILD" ]; then cp -p "$ZWEIT_ABBILD" "$ZWEIT_ABBILD.vorher"; else rm -f "$ZWEIT_ABBILD.vorher"; fi
  UMSTELLUNG_OFFEN=1
  printf '# von ausrollen.sh oder zurueck.sh geschrieben: Abbild des Stands %s, darunter Dienste, die das ihre behalten\nZWEIT_IMAGE=%s\n%s' \
    "${sha:0:12}" "$id" "$behalten" > "$ZWEIT_ABBILD.neu"
  chmod 644 "$ZWEIT_ABBILD.neu"
  mv "$ZWEIT_ABBILD.neu" "$ZWEIT_ABBILD"
}
# umstellung_gilt: ab hier gilt der neue Stand; stand_merken (ausrollen.sh, zurueck.sh) hält ihn fest
umstellung_gilt() {
  [ -n "$UMSTELLUNG_OFFEN" ] || return 0
  UMSTELLUNG_OFFEN=""
  rm -f "$ZWEIT_ABBILD.vorher"
  stand_merken
}
umstellung_verwerfen() { # BISHERIGER_SHA
  [ -n "$UMSTELLUNG_OFFEN" ] || return 0
  UMSTELLUNG_OFFEN=""
  [ -z "$HELFER_NEU" ] || helfer_beenden
  if [ -e "$ZWEIT_ABBILD.vorher" ]; then mv "$ZWEIT_ABBILD.vorher" "$ZWEIT_ABBILD"; else rm -f "$ZWEIT_ABBILD"; fi
  [ -z "$1" ] || g checkout --quiet --force --detach "$1"
  [ -z "$CLICKHOUSE_NEU" ] || { echo "clickhouse: zurück zu den bisherigen Einstellungen"; dc up -d clickhouse >/dev/null 2>&1; }
}

# --- Auskunft ohne Unterbrechung wechseln -------------------------------------------------------------------------------
# Neben der laufenden startet auskunft-b mit dem neuen Stand; im Netz hören beide auf den Namen, den der Eingang benutzt. Sie
# öffnet ihren öffentlichen Port erst, wenn alles geladen ist. Dann entsteht auskunft neu: Die alte nimmt keine Verbindungen
# mehr an und beendet ihre Anfragen, der Eingang nimmt auskunft-b. Ist auskunft wieder bereit, geht auskunft-b auf dieselbe
# Weise. Am Ende läuft immer nur auskunft.
: "${ZWEIT_EINGANG_CONTAINER:=oepnv-proxy-proxy-1}"
: "${ZWEIT_RESERVE_MB:=1536}"               # so viel Speicher muss neben beiden Auskünften frei bleiben
AUSKUNFT_BEREIT=http://127.0.0.1:18193/bereit HELFER_BEREIT=http://127.0.0.1:18195/bereit # öffentliche Ports: antworten erst, wenn sie offen sind

helfer_beenden() {
  local c
  c=$(container_von auskunft-b)
  [ -z "$c" ] || { docker stop "$c" >/dev/null && docker rm "$c" >/dev/null; } || true
  HELFER_NEU=""
}

# einzeln_weil: Rückgabe 0 und der Grund, wenn der Wechsel nicht nebeneinander geht
einzeln_weil() {
  local rss
  if [ "${ZWEIT_NACHEINANDER:-}" = 1 ]; then echo "ZWEIT_NACHEINANDER=1 gesetzt ist"; return 0; fi
  if ! dc --profile wechsel config --services 2>/dev/null | grep -x auskunft-b >/dev/null; then echo "dieser Stand den Helfer auskunft-b noch nicht kennt"; return 0; fi
  if ! laeuft auskunft || [ "$(status_von http://127.0.0.1:18192/bereit)" != 200 ]; then echo "die laufende Auskunft nicht bereit ist"; return 0; fi
  rss=$(awk '/VmRSS/ {print int($2 / 1024)}' "/proc/$(docker inspect -f '{{.State.Pid}}' "$(container_von auskunft)")/status" 2>/dev/null || true)
  if [ "${rss:-0}" -le 0 ]; then echo "sich der Speicherbedarf der laufenden nicht lesen lässt"; return 0; fi
  if [ "$(frei_mb)" -lt $((rss * 115 / 100 + ZWEIT_RESERVE_MB)) ]; then
    echo "der Speicher für zwei Auskünfte nicht reicht ($(frei_mb) MB verfügbar, nötig $((rss * 115 / 100 + ZWEIT_RESERVE_MB)) MB)"; return 0
  fi
  return 1
}

helfer_starten() {
  local ende grund=""
  echo "Auskunft: der neue Stand startet neben dem laufenden ($(date -u '+%T UTC'))"
  helfer_beenden
  HELFER_NEU=1
  dc --profile wechsel up -d --no-deps auskunft-b >/dev/null 2>&1 || grund="sie ließ sich nicht starten"
  ende=$(($(date +%s) + ZWEIT_WARTEN))
  while [ -z "$grund" ] && [ "$(status_von "$HELFER_BEREIT")" != 200 ]; do
    if ! laeuft auskunft-b; then grund="sie hat sich beendet"
    elif [ "$(frei_mb)" -lt $((ZWEIT_RESERVE_MB / 2)) ]; then grund="der Speicher der VM wurde knapp ($(frei_mb) MB)"
    elif [ "$(date +%s)" -ge "$ende" ]; then grund="sie war nach $ZWEIT_WARTEN s nicht bereit"
    else sleep 1; fi
  done
  if [ -z "$grund" ] && ! docker exec "$ZWEIT_EINGANG_CONTAINER" wget -q -T 10 -O /dev/null http://oepnv-zweit-auskunft-b-1:8083/bereit; then
    grund="der Eingang ($ZWEIT_EINGANG_CONTAINER) erreicht sie nicht"
  fi
  [ -n "$grund" ] || return 0
  docker logs --tail 15 "$(container_von auskunft-b)" 2>&1 | cut -c1-300 >&2 || true
  helfer_beenden
  echo "Die neue Auskunft taugt nicht: $grund (Protokoll oben). Die bisherige lief die ganze Zeit weiter." >&2
  return 1
}

auskunft_warten() {
  local ende=$(($(date +%s) + ZWEIT_WARTEN))
  until [ "$(status_von http://127.0.0.1:18192/bereit)" = 200 ] && [ "$(status_von "$AUSKUNFT_BEREIT")" = 200 ]; do
    if [ "$(date +%s)" -ge "$ende" ]; then echo "auskunft ist nach $ZWEIT_WARTEN s nicht bereit. Log: docker logs --tail 50 oepnv-zweit-auskunft-1" >&2; return 1; fi
    sleep 1
  done
}

# auskunft_umstellen ID: Rückgabe 0 fertig, 1 nichts geändert (der bisherige Stand dient weiter), 2 neuer Stand, aber nicht gesund
auskunft_umstellen() {
  local grund helfer=1 aus
  case " $NEUE_DIENSTE " in
    *" auskunft "*) ;;
    *)
      umstellung_gilt
      [ -n "$(container_von auskunft-b)" ] || return 0
      echo "Auskunft: Der Helfer eines abgebrochenen Ausrollens läuft noch und geht, sobald auskunft bereit ist."
      auskunft_warten || return 2
      helfer_beenden
      return 0
      ;;
  esac
  if [ "$(status_von "$HELFER_BEREIT")" = 200 ] && [ "$(status_von "$AUSKUNFT_BEREIT")" != 200 ]; then
    echo "Auskunft: Der Helfer eines abgebrochenen Ausrollens dient noch und bleibt, bis die neue bereit ist."
  elif grund=$(einzeln_weil); then
    echo "Auskunft: Wechsel MIT UNTERBRECHUNG (rund eine Minute), weil $grund."
    helfer=""
    helfer_beenden
  else
    helfer_starten || return 1
  fi
  umstellung_gilt
  # Lief noch keine, etwa beim ersten Aufbau, muss zuerst der Verarbeiter laufen: Von ihm kommt der Fahrplan
  laeuft auskunft || uebrige_umstellen || true
  # ohne Vertretung zählt jede Sekunde: lange Anfragen höchstens 15 s zu Ende führen
  [ -n "$helfer" ] || docker stop -t 15 "$(container_von auskunft)" >/dev/null 2>&1 || true
  echo "Auskunft: Wechsel ($(date -u '+%T UTC'))"
  aus=$(dc up -d --no-deps auskunft 2>&1) || printf '%s\n' "$aus" | tail -5 >&2
  # die alte darf nicht als neue gelten, wenn compose sie stehen ließ
  if [ "$(docker inspect -f '{{.Image}}' "$(container_von auskunft)" 2>/dev/null)" != "$1" ]; then
    echo "auskunft ließ sich nicht mit dem neuen Abbild anlegen." >&2
    aus=fehlt
  else aus=""; fi
  if [ -n "$aus" ] || ! auskunft_warten; then
    [ -z "$helfer" ] || echo "auskunft-b mit demselben Stand dient weiter. Ursache beheben, dann erneut ausrollen." >&2
    return 2
  fi
  [ -z "$helfer" ] || helfer_beenden
  echo "Auskunft: fertig ($(date -u '+%T UTC'))"
}

# uebrige_umstellen: alles außer der Auskunft. compose lässt stehen, was sich nicht geändert hat.
uebrige_umstellen() {
  local rest aus rc=0
  rest=$(printf '%s\n' $ZWEIT_START | grep -vx auskunft | paste -sd' ' || true)
  [ -n "$rest" ] || return 0
  # shellcheck disable=SC2086
  aus=$(dc up -d --remove-orphans $rest 2>&1) || rc=1
  if [ "$rc" != 0 ]; then printf '%s\n' "$aus" | tail -5 >&2; else printf '%s\n' "$aus" | grep -E ' (Recreated|Created|Started|Removed)' || true; fi
  return $rc
}

# clickhouse_vorab: Ändert sich ClickHouse, muss sie vor der Auskunft neu starten; das unterbricht die Seite
clickhouse_vorab() {
  case " $ZWEIT_START " in *" clickhouse "*) ;; *) return 0 ;; esac
  if laeuft clickhouse; then
    if bleibt_stehen clickhouse; then echo "clickhouse: unverändert, läuft weiter"; return 0; fi
    echo "clickhouse: entsteht neu (Abbild, Grenzen oder Einstellungen geändert). Auswertungen gehen so lange nicht."
    CLICKHOUSE_NEU=1
  fi
  local aus
  aus=$(dc up -d clickhouse 2>&1) || { printf '%s\n' "$aus" | tail -5 >&2; echo "clickhouse ließ sich nicht anlegen." >&2; return 1; }
  ZWEIT_DIENSTE="" gesund_warten
}

# ein_sammler: bricht ab, wenn nach der Übernahme auch der bisherige Sammler läuft. Zwei Sammler im selben Rohspeicher
# zerstören sich die Segmente.
ein_sammler() {
  [ -e "$ZWEIT_UEBERNAHME" ] || return 0
  steht "${ALT_SAMMLER:-deploy-sammler-1}" && return 0
  fehler "Der bisherige Sammler (${ALT_SAMMLER:-deploy-sammler-1}) läuft (oder Docker antwortet nicht) neben dem neuen im selben Rohspeicher. Einen sofort anhalten: docker stop ${ALT_SAMMLER:-deploy-sammler-1}"
}

# kein_offener_tausch: bricht ab, solange ein Tausch der Datenbanken (neuaufbau.sh) nicht zu Ende ist: Die Dienste starteten
# sonst mit der falschen Datenbank
kein_offener_tausch() {
  [ ! -e "$ZWEIT_DATEN/neuaufbau/tausch.offen" ] || fehler "Ein Tausch der Datenbanken ist nicht zu Ende. Erst: sudo bash $ZWEIT_REPO/deploy/zweit/neuaufbau.sh reparieren"
}

# ordner_anlegen: eigene Datenordner mit den Eigentümern der Container (ClickHouse 101, Go-Dienste 65532)
ordner_anlegen() {
  install -d -m 755 "$ZWEIT_DATEN"
  install -d -m 750 -o 101 -g 101 "$ZWEIT_DATEN/clickhouse"
  install -d -m 755 -o 65532 -g 65532 "$ZWEIT_DATEN/daten" "$ZWEIT_DATEN/daten/roh" "$ZWEIT_DATEN/daten/zustand" \
    "$ZWEIT_DATEN/daten/arbeit" "$ZWEIT_DATEN/tage" "$ZWEIT_DATEN/gleise" "$ZWEIT_DATEN/gleise/strassen" \
    "$ZWEIT_DATEN/verarbeiter" "$ZWEIT_DATEN/waechter"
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
    # die Auskunft ist erst bereit, wenn Fahrplan und Echtzeit für jetzt geladen sind
    pfad=/health; [ "$name" = auskunft ] && pfad=/bereit
    until curl -sS --max-time 10 -o /dev/null -w '%{http_code}' "http://127.0.0.1:$port$pfad" 2>/dev/null | grep -qxE "$erlaubt"; do
      if [ "$(date +%s)" -ge "$ende" ]; then
        echo "FEHLER: $name antwortet unter 127.0.0.1:$port$pfad nicht gesund. Log: docker logs --tail 50 oepnv-zweit-$name-1" >&2
        f=1; break
      fi
      sleep 5
    done
    [ "$f" = 0 ] && echo "Gesund: $name"
  done
  case " $ZWEIT_DIENSTE " in *" waechter "*)
    until waechter_ruft stand >/dev/null 2>&1 && waechter_ruft pruefe >/dev/null 2>&1; do
      if [ "$(date +%s)" -ge "$ende" ] || ! laeuft waechter; then
        echo "FEHLER: waechter arbeitet nicht, Störungen meldet niemand. Log: docker logs --tail 50 oepnv-zweit-waechter-1" >&2
        return 1
      fi
      sleep 2
    done
    echo "Gesund: waechter" ;;
  esac
  return $f
}

# waechter_ruft stand|pruefe: den laufenden Wächter nach seinem Stand fragen
waechter_ruft() { docker exec oepnv-zweit-waechter-1 /fahrtenschreiber waechter "-$1" -konfig /konfig/fahrtenschreiber.toml; }

# bilder_pruefen ID: jeder Dienst aus NEUE_DIENSTE läuft mit diesem Abbild
bilder_pruefen() {
  local ist c d f=0
  for d in $NEUE_DIENSTE; do
    c=$(dc ps -q "$d" | head -1)
    ist=$([ -n "$c" ] && docker inspect -f '{{.Image}}' "$c" || echo fehlt)
    if [ "$ist" != "$1" ]; then echo "FEHLER: $d nutzt nicht das neue Abbild." >&2; f=1; else echo "Abbild ok: $d"; fi
  done
  return $f
}
