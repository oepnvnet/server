-- Schema des Verarbeiters. Alle Zeiten in UTC. Anweisungen sind mit ";" am Zeilenende getrennt.

CREATE TABLE IF NOT EXISTS verarbeitung_stand (
    quelle LowCardinality(String),
    tag Date,
    datensatz UInt64,
    aktualisiert DateTime64(3, 'UTC'),
    letzte_zeit DateTime64(3, 'UTC')
) ENGINE = ReplacingMergeTree(aktualisiert) ORDER BY quelle;

CREATE TABLE IF NOT EXISTS quarantaene (
    quelle LowCardinality(String),
    tag Date,
    datensatz UInt64,
    strom String,
    zeit DateTime64(3, 'UTC'),
    fehler String,
    erfasst DateTime64(3, 'UTC')
) ENGINE = ReplacingMergeTree(erfasst) ORDER BY (quelle, tag, datensatz);

CREATE TABLE IF NOT EXISTS betriebsereignis (
    quelle LowCardinality(String),
    zeit DateTime64(3, 'UTC'),
    ereignis LowCardinality(String),
    grund LowCardinality(String),
    meldung String
) ENGINE = ReplacingMergeTree ORDER BY (quelle, zeit, ereignis);

CREATE TABLE IF NOT EXISTS gtfs_version (
    quelle LowCardinality(String),
    strom String,
    version String,
    abgerufen DateTime64(3, 'UTC'),
    etag String,
    groesse UInt64
) ENGINE = ReplacingMergeTree(abgerufen) ORDER BY (quelle, strom, version);

CREATE TABLE IF NOT EXISTS gtfs_betreiber (
    quelle LowCardinality(String),
    version String,
    agency_id String,
    name String,
    zeitzone String,
    url String
) ENGINE = ReplacingMergeTree ORDER BY (quelle, version, agency_id);

CREATE TABLE IF NOT EXISTS gtfs_linie (
    quelle LowCardinality(String),
    version String,
    route_id String,
    agency_id String,
    short_name String,
    long_name String,
    route_type UInt16
) ENGINE = ReplacingMergeTree ORDER BY (quelle, version, route_id);

CREATE TABLE IF NOT EXISTS gtfs_haltestelle (
    quelle LowCardinality(String),
    version String,
    stop_id String CODEC(ZSTD(3)),
    name String CODEC(ZSTD(3)),
    lat Float64,
    lon Float64,
    location_type UInt8,
    parent_station String CODEC(ZSTD(3)),
    platform_code String CODEC(ZSTD(3))
) ENGINE = ReplacingMergeTree ORDER BY (quelle, version, stop_id);

CREATE TABLE IF NOT EXISTS gtfs_fahrt (
    quelle LowCardinality(String),
    version String,
    trip_id String CODEC(ZSTD(3)),
    route_id String CODEC(ZSTD(3)),
    service_id String CODEC(ZSTD(3)),
    headsign String CODEC(ZSTD(3)),
    short_name String CODEC(ZSTD(3)),
    direction_id UInt8,
    inhalt UInt64
) ENGINE = ReplacingMergeTree ORDER BY (quelle, version, trip_id);

-- Halte einer Fahrt, einmal je Inhalt (Hash über stop_sequence, stop_id, Ankunft, Abfahrt). Fahrten mit
-- gleichem Inhalt teilen ihn, auch über Fahrplanversionen hinweg; gtfs_fahrt.inhalt verweist darauf.
-- Sortiert nach Haltemuster (Hash nur über stop_sequence und stop_id): gleiche Linienwege liegen beisammen.
CREATE TABLE IF NOT EXISTS gtfs_fahrtinhalt (
    quelle LowCardinality(String),
    muster UInt64,
    inhalt UInt64,
    stop_sequence UInt32,
    stop_id String,
    an_sek Nullable(Int32) CODEC(Delta, ZSTD),
    ab_sek Nullable(Int32) CODEC(Delta, ZSTD)
) ENGINE = ReplacingMergeTree ORDER BY (quelle, muster, inhalt, stop_sequence);

CREATE TABLE IF NOT EXISTS gtfs_kalender (
    quelle LowCardinality(String),
    version String,
    service_id String,
    tage UInt8,
    von Date,
    bis Date
) ENGINE = ReplacingMergeTree ORDER BY (quelle, version, service_id);

CREATE TABLE IF NOT EXISTS gtfs_kalender_ausnahme (
    quelle LowCardinality(String),
    version String,
    service_id String,
    datum Date,
    art UInt8
) ENGINE = ReplacingMergeTree ORDER BY (quelle, version, service_id, datum);

-- Codecs gemessen am 07.10.2026 (71 Mio. Zeilen): 11,5 → 6,5 Byte je Zeile, Tagesscan der Auskunft schneller
-- als ohne Codecs. ZSTD(3) statt LZ4 spart weitere 27 %, verlangsamt den Scan aber um 30 %. Echtzeit
-- liefert ganze Sekunden, nur abgerufen hat Millisekunden.
CREATE TABLE IF NOT EXISTS echtzeit_aenderung (
    quelle LowCardinality(String),
    abgerufen DateTime64(3, 'UTC') CODEC(Delta, LZ4),
    feed_zeit DateTime('UTC') CODEC(Delta, LZ4),
    start_datum Date,
    trip_id String CODEC(LZ4),
    route_id String CODEC(LZ4),
    stop_sequence UInt32 CODEC(Delta, LZ4),
    stop_id String CODEC(ZSTD(1)),
    an_zeit Nullable(DateTime('UTC')) CODEC(Delta, LZ4),
    an_verspaetung Nullable(Int32) CODEC(T64, LZ4),
    ab_zeit Nullable(DateTime('UTC')) CODEC(Delta, LZ4),
    ab_verspaetung Nullable(Int32) CODEC(T64, LZ4),
    halt_status UInt8,
    fahrt_status UInt8
) ENGINE = MergeTree PARTITION BY toYYYYMM(start_datum) ORDER BY (quelle, start_datum, trip_id, stop_sequence, abgerufen);

CREATE TABLE IF NOT EXISTS echtzeit_fahrt (
    quelle LowCardinality(String),
    abgerufen DateTime64(3, 'UTC'),
    start_datum Date,
    trip_id String,
    route_id String,
    fahrt_status UInt8,
    fahrzeug String
) ENGINE = ReplacingMergeTree(abgerufen) PARTITION BY toYYYYMM(start_datum) ORDER BY (quelle, start_datum, trip_id);

-- Wechsel des Status ganzer Fahrten: Ausfall, zusätzliche Fahrt und zurück. echtzeit_fahrt behält nur den letzten Stand; viele
-- Ausfälle nennt DELFI nur je Fahrt, ohne Halte. Fahrten, die immer planmäßig waren, stehen hier nicht.
CREATE TABLE IF NOT EXISTS echtzeit_fahrt_aenderung (
    quelle LowCardinality(String),
    abgerufen DateTime64(3, 'UTC') CODEC(Delta, LZ4),
    start_datum Date,
    trip_id String CODEC(ZSTD(1)),
    fahrt_status UInt8
) ENGINE = MergeTree PARTITION BY toYYYYMM(start_datum) ORDER BY (quelle, start_datum, trip_id, abgerufen);

CREATE TABLE IF NOT EXISTS meldung (
    quelle LowCardinality(String),
    meldung_id String,
    abgerufen DateTime64(3, 'UTC'),
    beginn Nullable(DateTime64(3, 'UTC')),
    ende Nullable(DateTime64(3, 'UTC')),
    ursache UInt16,
    wirkung UInt16,
    kopf String,
    text String,
    linien Array(String),
    halte Array(String),
    fahrten Array(String)
) ENGINE = ReplacingMergeTree(abgerufen) ORDER BY (quelle, meldung_id);

CREATE TABLE IF NOT EXISTS iris_plan (
    betriebstag Date,
    eva UInt32,
    iris_id String CODEC(ZSTD(3)),
    abgerufen DateTime64(3, 'UTC') CODEC(ZSTD(3)),
    kategorie LowCardinality(String),
    zugnummer String CODEC(ZSTD(3)),
    betreiber LowCardinality(String),
    typ LowCardinality(String),
    filter LowCardinality(String),
    linie String CODEC(ZSTD(3)),
    soll_an Nullable(DateTime64(3, 'UTC')) CODEC(Delta, ZSTD(3)),
    soll_ab Nullable(DateTime64(3, 'UTC')) CODEC(Delta, ZSTD(3)),
    gleis_an String CODEC(ZSTD(3)),
    gleis_ab String CODEC(ZSTD(3)),
    pfad_an String CODEC(ZSTD(3)),
    pfad_ab String CODEC(ZSTD(3))
) ENGINE = ReplacingMergeTree(abgerufen) PARTITION BY toYYYYMM(betriebstag) ORDER BY (betriebstag, eva, iris_id);

CREATE TABLE IF NOT EXISTS iris_aenderung (
    betriebstag Date,
    eva UInt32,
    iris_id String CODEC(ZSTD(3)),
    abgerufen DateTime64(3, 'UTC') CODEC(Delta, ZSTD(3)),
    art LowCardinality(String),
    ist_zeit Nullable(DateTime64(3, 'UTC')) CODEC(Delta, ZSTD(3)),
    ist_gleis String CODEC(ZSTD(3)),
    status LowCardinality(String),
    storno_zeit Nullable(DateTime64(3, 'UTC')) CODEC(ZSTD(3)),
    pfad String CODEC(ZSTD(3)),
    linie String CODEC(ZSTD(3))
) ENGINE = MergeTree PARTITION BY toYYYYMM(betriebstag) ORDER BY (betriebstag, eva, iris_id, art, abgerufen);

-- Gleiswechsel je Betriebstag, Station und Stunde (Ortszeit, 255 ohne Zeit), aus iris_plan und iris_aenderung
-- (datenbank.FuelleNach). plan_abdruck und aenderung_abdruck fassen den Inhalt zusammen, aus dem der Tag entstand; die Zeile
-- mit eva 0 steht für den Tag selbst.
CREATE TABLE IF NOT EXISTS gleis_tag (
    tag Date,
    eva UInt32,
    stunde UInt8,
    halte UInt64,
    wechsel UInt64,
    plan_abdruck UInt64,
    aenderung_abdruck UInt64
) ENGINE = MergeTree PARTITION BY tag ORDER BY (tag, eva, stunde);
-- bis 0.18.5 standen dort die Zahlen der Zeilen
ALTER TABLE gleis_tag RENAME COLUMN IF EXISTS plan_zeilen TO plan_abdruck;
ALTER TABLE gleis_tag RENAME COLUMN IF EXISTS aenderung_zeilen TO aenderung_abdruck;

CREATE TABLE IF NOT EXISTS iris_meldung (
    meldung_id String,
    eva UInt32,
    iris_id String,
    abgerufen DateTime64(3, 'UTC'),
    typ LowCardinality(String),
    code Nullable(UInt16),
    kategorie String,
    prio String,
    von Nullable(DateTime64(3, 'UTC')),
    bis Nullable(DateTime64(3, 'UTC')),
    zeitstempel Nullable(DateTime64(3, 'UTC')),
    geloescht UInt8
) ENGINE = ReplacingMergeTree(abgerufen) ORDER BY (meldung_id, eva, iris_id);

-- Kontextquellen (Plan 1c). Tabellen mit "vorhanden" sind Änderungsprotokolle: eine Zeile je
-- Änderung, vorhanden = 0, sobald ein Eintrag aus der Antwort verschwindet.

CREATE TABLE IF NOT EXISTS dokument (
    quelle LowCardinality(String),
    strom String,
    abgerufen DateTime64(3, 'UTC'),
    groesse UInt64,
    inhalt String CODEC(ZSTD(3))
) ENGINE = MergeTree PARTITION BY toYYYYMM(abgerufen) ORDER BY (quelle, strom, abgerufen);

CREATE TABLE IF NOT EXISTS gbfs_fahrzeug (
    quelle LowCardinality(String),
    system LowCardinality(String),
    fahrzeug_id String CODEC(ZSTD(3)),
    abgerufen DateTime64(3, 'UTC') CODEC(ZSTD(3)),
    feed_zeit Nullable(DateTime64(3, 'UTC')) CODEC(ZSTD(3)),
    vorhanden UInt8,
    lat Nullable(Float64) CODEC(ZSTD(3)),
    lon Nullable(Float64) CODEC(ZSTD(3)),
    reserviert UInt8,
    defekt UInt8,
    typ LowCardinality(String),
    reichweite_m Nullable(Float32) CODEC(Gorilla, ZSTD(3)),
    ladestand Nullable(Float32) CODEC(Gorilla, ZSTD(3)),
    station_id String CODEC(ZSTD(3)),
    gemeldet Nullable(DateTime64(3, 'UTC')) CODEC(DoubleDelta, ZSTD(3))
) ENGINE = MergeTree PARTITION BY toYYYYMM(abgerufen) ORDER BY (quelle, system, fahrzeug_id, abgerufen);

CREATE TABLE IF NOT EXISTS gbfs_station_status (
    quelle LowCardinality(String),
    system LowCardinality(String),
    station_id String,
    abgerufen DateTime64(3, 'UTC'),
    feed_zeit Nullable(DateTime64(3, 'UTC')),
    vorhanden UInt8,
    fahrzeuge Nullable(UInt32),
    plaetze Nullable(UInt32),
    installiert UInt8,
    ausleihe UInt8,
    rueckgabe UInt8,
    je_typ String,
    gemeldet Nullable(DateTime64(3, 'UTC'))
) ENGINE = MergeTree PARTITION BY toYYYYMM(abgerufen) ORDER BY (quelle, system, station_id, abgerufen);

CREATE TABLE IF NOT EXISTS gbfs_station (
    quelle LowCardinality(String),
    system LowCardinality(String),
    station_id String,
    abgerufen DateTime64(3, 'UTC'),
    vorhanden UInt8,
    name String,
    lat Nullable(Float64),
    lon Nullable(Float64),
    kapazitaet Nullable(UInt32),
    daten String CODEC(ZSTD(3))
) ENGINE = MergeTree ORDER BY (quelle, system, station_id, abgerufen);

CREATE TABLE IF NOT EXISTS autobahn_ereignis (
    quelle LowCardinality(String),
    dienst LowCardinality(String),
    autobahn LowCardinality(String),
    kennung String,
    abgerufen DateTime64(3, 'UTC'),
    vorhanden UInt8,
    typ LowCardinality(String),
    titel String,
    untertitel String,
    beschreibung String,
    lat Nullable(Float64),
    lon Nullable(Float64),
    gesperrt UInt8,
    kuenftig UInt8,
    beginn Nullable(DateTime64(3, 'UTC')),
    daten String CODEC(ZSTD(3))
) ENGINE = MergeTree PARTITION BY toYYYYMM(abgerufen) ORDER BY (quelle, dienst, autobahn, kennung, abgerufen);

CREATE TABLE IF NOT EXISTS dwd_warnung (
    quelle LowCardinality(String),
    kennung String,
    abgerufen DateTime64(3, 'UTC'),
    gesendet DateTime64(3, 'UTC'),
    status LowCardinality(String),
    art LowCardinality(String),
    bezuege Array(String),
    ereignis LowCardinality(String),
    ii Nullable(UInt16),
    gruppen Array(String),
    schwere LowCardinality(String),
    dringlichkeit LowCardinality(String),
    sicherheit LowCardinality(String),
    wirksam Nullable(DateTime64(3, 'UTC')),
    beginn Nullable(DateTime64(3, 'UTC')),
    ende Nullable(DateTime64(3, 'UTC')),
    titel String,
    text String,
    hinweis String,
    gebiete Array(String),
    warnzellen Array(UInt64),
    parameter Map(String, String)
) ENGINE = ReplacingMergeTree(abgerufen) PARTITION BY toYYYYMM(gesendet) ORDER BY (quelle, kennung);

CREATE TABLE IF NOT EXISTS anlage_status (
    quelle LowCardinality(String),
    anlage_id String,
    abgerufen DateTime64(3, 'UTC'),
    vorhanden UInt8,
    status LowCardinality(String),
    erlaeuterung String
) ENGINE = MergeTree PARTITION BY toYYYYMM(abgerufen) ORDER BY (quelle, anlage_id, abgerufen);

CREATE TABLE IF NOT EXISTS anlage (
    quelle LowCardinality(String),
    anlage_id String,
    abgerufen DateTime64(3, 'UTC'),
    vorhanden UInt8,
    typ LowCardinality(String),
    beschreibung String,
    lat Nullable(Float64),
    lon Nullable(Float64),
    bahnhof String,
    betreiber String
) ENGINE = MergeTree ORDER BY (quelle, anlage_id, abgerufen);

CREATE TABLE IF NOT EXISTS netex_bahnhof (
    quelle LowCardinality(String),
    stopplace_id String,
    abgerufen DateTime64(3, 'UTC'),
    vorhanden UInt8,
    name String,
    eva Nullable(UInt32),
    ds100 String,
    stada String,
    typ LowCardinality(String),
    ort String,
    plz String,
    strasse String,
    lat Nullable(Float64),
    lon Nullable(Float64),
    steige Array(String)
) ENGINE = MergeTree ORDER BY (quelle, stopplace_id, abgerufen);

-- Bahnsteige aus NeTEx (OpenStation), je geändertem Bahnhof alle seine Bahnsteige mit derselben Abrufzeit;
-- gültig sind die Zeilen der jüngsten Abrufzeit eines Bahnhofs. Höhe über Schienenoberkante in cm.
CREATE TABLE IF NOT EXISTS netex_steig (
    quelle LowCardinality(String),
    stopplace_id String,
    steig_id String,
    abgerufen DateTime64(3, 'UTC'),
    name String,
    art LowCardinality(String),
    gleise Array(String),
    abschnitte Array(String),
    hoehe_cm Nullable(UInt16),
    laenge_m Nullable(Float32),
    breite_m Nullable(Float32),
    lage LowCardinality(String),
    licht LowCardinality(String),
    stufenfrei LowCardinality(String),
    rollstuhl LowCardinality(String),
    leitsystem LowCardinality(String),
    ansagen LowCardinality(String),
    anzeigen LowCardinality(String),
    ebener_einstieg LowCardinality(String),
    wetterschutz UInt8
) ENGINE = MergeTree ORDER BY (quelle, stopplace_id, abgerufen, steig_id);

CREATE OR REPLACE VIEW messluecke AS
SELECT quelle, zeit AS von, if(naechstes = '', NULL, naechste_zeit) AS bis, grund, meldung,
       if(ereignis = 'ausfall', 'ausfall', 'gemeldet') AS art
FROM (
    SELECT quelle, zeit, ereignis, grund, meldung,
           leadInFrame(zeit) OVER w AS naechste_zeit,
           leadInFrame(ereignis) OVER w AS naechstes
    FROM betriebsereignis FINAL
    WINDOW w AS (PARTITION BY quelle ORDER BY zeit ROWS BETWEEN CURRENT ROW AND 1 FOLLOWING)
)
WHERE ereignis IN ('luecke_beginn', 'ausfall');

-- Zuordnung über Betriebstag und Zugnummer (nur Ziffern). gtfs.de/DELFI enthält keine Zugnummern
-- (trip_short_name leer); Treffer entstehen mit Feeds, die sie führen (DB-GTFS).
CREATE OR REPLACE VIEW fahrt_zuordnung AS
SELECT DISTINCT betriebstag, replaceRegexpAll(zugnummer, '[^0-9]', '') AS nummer, 'iris' AS herkunft,
       replaceRegexpOne(iris_id, '-[0-9]+$', '') AS fahrt_id
FROM iris_plan WHERE zugnummer != ''
UNION ALL
SELECT DISTINCT e.start_datum AS betriebstag, replaceRegexpAll(f.short_name, '[^0-9]', '') AS nummer, toString(e.quelle) AS herkunft, e.trip_id AS fahrt_id
FROM (SELECT DISTINCT quelle, start_datum, trip_id FROM echtzeit_fahrt) AS e
INNER JOIN (SELECT DISTINCT trip_id, short_name FROM gtfs_fahrt WHERE short_name != '') AS f ON f.trip_id = e.trip_id;

CREATE OR REPLACE VIEW zuordnungsquote AS
SELECT betriebstag, count() AS iris_fahrten, countIf(gefunden) AS in_echtzeit, round(100 * countIf(gefunden) / count(), 1) AS prozent
FROM (
    SELECT DISTINCT betriebstag, nummer,
           (betriebstag, nummer) IN (SELECT betriebstag, nummer FROM fahrt_zuordnung WHERE herkunft != 'iris') AS gefunden
    FROM fahrt_zuordnung WHERE herkunft = 'iris' AND nummer != ''
)
GROUP BY betriebstag;

-- Faktentabelle des Abfrage-Editors: je Betriebstag, Fahrt und Halt eine Zeile (Faktenschreiber der Auskunft)
-- nach Fahrt sortiert: aufeinanderfolgende Zeilen gleichen sich, das komprimiert rund dreimal besser als nach Station (07.10.2026)
-- je Tag eine Partition: neu schreiben löscht den Tag per DROP PARTITION sofort von der Platte (ältere Datenbanken
-- stellt die Auskunft beim Start um, datenbank.TeileAnkunftNachTagen)
CREATE TABLE IF NOT EXISTS ankunft (
    tag Date,
    fahrt String CODEC(ZSTD(3)),
    pos UInt16 CODEC(Delta, ZSTD(1)),
    soll_an DateTime('UTC') CODEC(Delta, ZSTD(1)),
    ist_an Nullable(DateTime('UTC')) CODEC(Delta, ZSTD(1)),
    verspaetung_s Int32 CODEC(ZSTD(1)),
    status LowCardinality(String),
    echtzeit UInt8,
    vorlauf_s Nullable(Int32) CODEC(ZSTD(1)),
    stunde UInt8,
    minute UInt16 CODEC(Delta, ZSTD(1)),
    wochentag UInt8,
    linie LowCardinality(String),
    zugnummer LowCardinality(String),
    richtung LowCardinality(String),
    verkehrsmittel LowCardinality(String),
    route_type UInt16,
    betreiber LowCardinality(String),
    station String CODEC(ZSTD(3)),
    station_name LowCardinality(String),
    halt LowCardinality(String),
    lat Float32 CODEC(ZSTD(1)),
    lon Float32 CODEC(ZSTD(1)),
    bundesland LowCardinality(String),
    fahrplan LowCardinality(String),
    geschrieben DateTime('UTC'),
    quelle LowCardinality(String),
    echtzeit_quelle LowCardinality(String),
    lage LowCardinality(String),
    landkreis LowCardinality(String),
    gemeinde LowCardinality(String),
    ags LowCardinality(String),
    tagesart LowCardinality(String),
    feiertag LowCardinality(String),
    ferien LowCardinality(String),
    wetter LowCardinality(String),
    wetter_ereignis LowCardinality(String)
) ENGINE = ReplacingMergeTree(geschrieben) PARTITION BY tag ORDER BY (tag, verkehrsmittel, linie, fahrt, pos);

-- Verdichtete Faktentabellen für /erkunden, je Tag aus ankunft FINAL neu gebaut (Tausch der Partition).
-- verteilung zählt gefahrene Halte mit Echtzeit je angefangener Verspätungsminute (0 bis 60, 61 = mehr):
-- pünktlich bei Toleranz T Minuten = Summe der Plätze 0 bis T.
CREATE TABLE IF NOT EXISTS ankunft_linie (
    tag Date,
    stunde UInt8,
    wochentag UInt8,
    linie LowCardinality(String),
    betreiber LowCardinality(String),
    route_type UInt16,
    verkehrsmittel LowCardinality(String),
    bundesland LowCardinality(String),
    landkreis LowCardinality(String),
    tagesart LowCardinality(String),
    feiertag LowCardinality(String),
    ferien LowCardinality(String),
    wetter LowCardinality(String),
    wetter_ereignis LowCardinality(String),
    echtzeit_quelle LowCardinality(String),
    echtzeit UInt8,
    halte UInt64,
    mit UInt64,
    gefahren UInt64,
    verspaetung_summe Int64,
    ausfaelle UInt64,
    verteilung Array(UInt64)
) ENGINE = MergeTree PARTITION BY tag ORDER BY (tag, linie, stunde, bundesland, echtzeit_quelle, echtzeit);

CREATE TABLE IF NOT EXISTS ankunft_bahnhof (
    tag Date,
    wochentag UInt8,
    station String CODEC(ZSTD(3)),
    station_name LowCardinality(String),
    bundesland LowCardinality(String),
    landkreis LowCardinality(String),
    gemeinde LowCardinality(String),
    tagesart LowCardinality(String),
    feiertag LowCardinality(String),
    ferien LowCardinality(String),
    wetter LowCardinality(String),
    wetter_ereignis LowCardinality(String),
    linie LowCardinality(String),
    betreiber LowCardinality(String),
    route_type UInt16,
    verkehrsmittel LowCardinality(String),
    echtzeit_quelle LowCardinality(String),
    echtzeit UInt8,
    lat Float32,
    lon Float32,
    halte UInt64,
    mit UInt64,
    gefahren UInt64,
    verspaetung_summe Int64,
    ausfaelle UInt64,
    verteilung Array(UInt64)
) ENGINE = MergeTree PARTITION BY tag ORDER BY (tag, station_name, station, linie, echtzeit_quelle, echtzeit);

-- Tageswerte für die Sicht „Zahlen“ (Verlauf) und die Zusammenhänge: eine Zeile je Betriebstag. Die Zählwerte tragen
-- dieselben Namen wie in ankunft_linie, damit dieselben Ausdrücke (verzeichnis.toml) darüber laufen. Die Fahrten stehen
-- einzeln da, weil sie sich aus den verdichteten Linientabellen nicht ableiten lassen (eine Fahrt gehört zu vielen Stunden).
CREATE TABLE IF NOT EXISTS ankunft_tag (
    tag Date,
    fahrten UInt64,
    fahrten_ausgefallen UInt64,
    halte UInt64,
    mit UInt64,
    gefahren UInt64,
    verspaetung_summe Int64,
    ausfaelle UInt64,
    verteilung Array(UInt64)
) ENGINE = MergeTree PARTITION BY tag ORDER BY tag;

-- Tageswerte je Drittel der Fahrt (0 Anfang, 1 Mitte, 2 Ende, nach Zahl der Halte) für die Sicht „Zahlen“: drei Zeilen je
-- Betriebstag. Aus ankunft gerechnet braucht das für jede Frage ein Fenster über alle Fahrten des Tages.
CREATE TABLE IF NOT EXISTS ankunft_drittel (
    tag Date,
    drittel UInt8,
    halte UInt64,
    mit UInt64,
    gefahren UInt64,
    verspaetung_summe Int64,
    ausfaelle UInt64,
    verteilung Array(UInt64)
) ENGINE = MergeTree PARTITION BY tag ORDER BY (tag, drittel);

-- Stand des Faktenschreibers je Betriebstag
CREATE TABLE IF NOT EXISTS ankunft_lauf (
    tag Date,
    fahrplan String,
    bis DateTime('UTC'),
    abgeschlossen UInt8,
    zeilen UInt64,
    geschrieben DateTime('UTC')
) ENGINE = ReplacingMergeTree(geschrieben) ORDER BY tag;

-- Verläufe der Fahrten (shapes.txt) für Quellen mit verlaeufe = true: je Fahrt ihr Verlauf, je Verlauf die Punkte
CREATE TABLE IF NOT EXISTS gtfs_fahrtverlauf (
    quelle LowCardinality(String),
    version String,
    trip_id String CODEC(ZSTD(3)),
    shape_id String CODEC(ZSTD(3))
) ENGINE = ReplacingMergeTree ORDER BY (quelle, version, trip_id);

CREATE TABLE IF NOT EXISTS gtfs_verlaufpunkt (
    quelle LowCardinality(String),
    version String,
    shape_id String,
    seq UInt32 CODEC(Delta, ZSTD),
    lat Float32 CODEC(Gorilla, ZSTD),
    lon Float32 CODEC(Gorilla, ZSTD)
) ENGINE = ReplacingMergeTree ORDER BY (quelle, version, shape_id, seq);

-- Umzüge bestehender Datenbanken
-- Zeit des jüngsten verarbeiteten Datensatzes je Quelle (Datenstand auf der Statusseite)
ALTER TABLE verarbeitung_stand ADD COLUMN IF NOT EXISTS letzte_zeit DateTime64(3, 'UTC');
ALTER TABLE gtfs_fahrt ADD COLUMN IF NOT EXISTS inhalt UInt64;

-- Quelle der Echtzeit je Fahrt (auskunft.echtzeit_vorrang), leer ohne Echtzeit
ALTER TABLE ankunft ADD COLUMN IF NOT EXISTS echtzeit_quelle LowCardinality(String);
ALTER TABLE ankunft ADD COLUMN IF NOT EXISTS lage LowCardinality(String);
ALTER TABLE ankunft ADD COLUMN IF NOT EXISTS landkreis LowCardinality(String);
ALTER TABLE ankunft ADD COLUMN IF NOT EXISTS gemeinde LowCardinality(String);
ALTER TABLE ankunft ADD COLUMN IF NOT EXISTS ags LowCardinality(String);
ALTER TABLE ankunft_linie ADD COLUMN IF NOT EXISTS landkreis LowCardinality(String) AFTER bundesland;
ALTER TABLE ankunft_bahnhof ADD COLUMN IF NOT EXISTS landkreis LowCardinality(String) AFTER bundesland;
ALTER TABLE ankunft_bahnhof ADD COLUMN IF NOT EXISTS gemeinde LowCardinality(String) AFTER landkreis;
ALTER TABLE ankunft ADD COLUMN IF NOT EXISTS tagesart LowCardinality(String);
ALTER TABLE ankunft ADD COLUMN IF NOT EXISTS feiertag LowCardinality(String);
ALTER TABLE ankunft ADD COLUMN IF NOT EXISTS ferien LowCardinality(String);
ALTER TABLE ankunft_linie ADD COLUMN IF NOT EXISTS tagesart LowCardinality(String) AFTER landkreis;
ALTER TABLE ankunft_linie ADD COLUMN IF NOT EXISTS feiertag LowCardinality(String) AFTER tagesart;
ALTER TABLE ankunft_linie ADD COLUMN IF NOT EXISTS ferien LowCardinality(String) AFTER feiertag;
ALTER TABLE ankunft_bahnhof ADD COLUMN IF NOT EXISTS tagesart LowCardinality(String) AFTER gemeinde;
ALTER TABLE ankunft_bahnhof ADD COLUMN IF NOT EXISTS feiertag LowCardinality(String) AFTER tagesart;
ALTER TABLE ankunft_bahnhof ADD COLUMN IF NOT EXISTS ferien LowCardinality(String) AFTER feiertag;
ALTER TABLE ankunft ADD COLUMN IF NOT EXISTS wetter LowCardinality(String);
ALTER TABLE ankunft ADD COLUMN IF NOT EXISTS wetter_ereignis LowCardinality(String);
ALTER TABLE ankunft_linie ADD COLUMN IF NOT EXISTS wetter LowCardinality(String) AFTER ferien;
ALTER TABLE ankunft_linie ADD COLUMN IF NOT EXISTS wetter_ereignis LowCardinality(String) AFTER wetter;
ALTER TABLE ankunft_bahnhof ADD COLUMN IF NOT EXISTS wetter LowCardinality(String) AFTER ferien;
ALTER TABLE ankunft_bahnhof ADD COLUMN IF NOT EXISTS wetter_ereignis LowCardinality(String) AFTER wetter;

-- Endstand der Echtzeit ergibt sich aus echtzeit_aenderung (argMax je Halt); die Kopie entfällt.
DROP TABLE IF EXISTS echtzeit_halt;

-- Halte je Version und Fahrt stehen seit dem 07.10.2026 inhaltsadressiert in gtfs_fahrtinhalt.
DROP TABLE IF EXISTS gtfs_halt;

-- Endstand je IRIS-Halt ergibt sich aus iris_aenderung (argMax je Halt); die Kopie entfällt (07.10.2026).
DROP TABLE IF EXISTS iris_stand;

-- Reisezeiten der Sicht „Reise“: je Strecke (aufgelöste Namen), Raster, Zeitfenster und abgeschlossenem Tag die
-- Fahrten aller Abfahrtszeiten als JSON. stand ist die Rechenweise (auskunft.reise_zeiten_stand); die Auskunft
-- räumt andere Stände und alles über auskunft.reise_zeiten_aufbewahrung nachts ab.
CREATE TABLE IF NOT EXISTS reise_zeiten (
    stand UInt32,
    von String,
    nach String,
    raster UInt16,
    von_h UInt8,
    bis_h UInt8,
    tag Date,
    fahrten String CODEC(ZSTD(3)),
    gerechnet DateTime('UTC')
) ENGINE = ReplacingMergeTree(gerechnet) ORDER BY (stand, von, nach, raster, von_h, bis_h, tag);

-- Gefragte Strecken (wie eingegeben) für das nächtliche Ergänzen der Reisezeiten, ohne Bezug zu Personen
CREATE TABLE IF NOT EXISTS reise_anfrage (
    von String,
    nach String,
    raster UInt16,
    von_h UInt8,
    bis_h UInt8,
    gefragt DateTime('UTC')
) ENGINE = ReplacingMergeTree(gefragt) ORDER BY (von, nach, raster, von_h, bis_h);

-- Nutzung der öffentlichen Seiten (Paket nutzung): Summen je Tag, Art und Name, ohne Bezug zu Personen. besucher zählt die
-- verschiedenen Besucher des Tages (Kurzzeichen nur im Arbeitsspeicher, hier steht nur die Zahl).
CREATE TABLE IF NOT EXISTS nutzung (
    tag Date,
    art LowCardinality(String),
    schluessel String,
    anzahl UInt64,
    besucher UInt64
) ENGINE = SummingMergeTree ORDER BY (tag, art, schluessel);

-- Umweltdaten (Wetter, Wasser, Kalender, Ereignisse, Gesundheit, Ortsprofil) in wenigen Formen, die über Ort und Zeit
-- an die Fakten passen. Ort: Gemeinde = ags (8 Stellen), Kreis = substring(ags, 1, 5), Land = substring(ags, 1, 2);
-- Messorte über umwelt_bezug (je Gemeinde der nächste) oder ihre Koordinaten. Zeit: zeit ist der Beginn des Zeitraums
-- in UTC, dauer_s seine Länge (600, 3600, 86400, 604800); Tage und Wochen beginnen um 00:00 des Kalendertags in
-- Deutschland, als UTC-Zeit geschrieben (toDate(zeit) = ankunft.tag). Abfragen je Form: docs/betrieb.md „Umweltdaten“.

-- Herkunft je Quelle für die Namensnennung (Umweltlauf aus den Einstellungen)
CREATE TABLE IF NOT EXISTS umwelt_quelle (
    quelle LowCardinality(String),
    name String,
    lizenz String,
    namensnennung String,
    bedingungen String,
    oeffentlich UInt8,
    geschrieben DateTime('UTC')
) ENGINE = ReplacingMergeTree(geschrieben) ORDER BY quelle;

-- Messorte der Punktreihen: Wetterstationen, Pegel, Meldestationen der Phänologie, Kläranlagen
CREATE TABLE IF NOT EXISTS umwelt_ort (
    quelle LowCardinality(String),
    ort String,
    name String,
    lat Float32,
    lon Float32,
    hoehe_m Nullable(Float32),
    land LowCardinality(String),
    daten Map(String, String),
    abgerufen DateTime('UTC')
) ENGINE = ReplacingMergeTree(abgerufen) ORDER BY (quelle, ort);

-- Form 1, Punktreihe: ein Wert je Messort, Größe und Zeitraum (DWD 10 Minuten und Tag, Pegel, RADOLAN je Rasterzelle,
-- Abwasser je Kläranlage)
CREATE TABLE IF NOT EXISTS umwelt_punkt (
    quelle LowCardinality(String),
    groesse LowCardinality(String),
    ort String CODEC(ZSTD(3)),
    zeit DateTime('UTC') CODEC(Delta, ZSTD(3)),
    dauer_s UInt32 CODEC(ZSTD(3)),
    wert Float32 CODEC(ZSTD(3)),
    abgerufen DateTime('UTC') CODEC(Delta, ZSTD(3))
) ENGINE = ReplacingMergeTree(abgerufen) PARTITION BY toYYYYMM(zeit) ORDER BY (quelle, groesse, ort, zeit);

-- Form 2, Flächenreihe: ein Wert je Gebiet (ebene land, kreis oder gemeinde, gebiet = AGS-Präfix, '00' für Deutschland),
-- Größe und Zeitraum (Grippe je Land und Woche, Tageslicht je Kreis)
CREATE TABLE IF NOT EXISTS umwelt_gebiet (
    quelle LowCardinality(String),
    groesse LowCardinality(String),
    ebene LowCardinality(String),
    gebiet LowCardinality(String),
    zeit DateTime('UTC') CODEC(Delta, ZSTD(3)),
    dauer_s UInt32,
    wert Float32,
    abgerufen DateTime('UTC')
) ENGINE = ReplacingMergeTree(abgerufen) PARTITION BY toYear(zeit) ORDER BY (quelle, groesse, ebene, gebiet, zeit);

-- Form 3, Tageskalender: Merkmale eines Tages je Land (land = AGS-Präfix, '00' für ganz Deutschland), wert meist 1,
-- text etwa der Name des Feiertags
CREATE TABLE IF NOT EXISTS umwelt_kalender (
    quelle LowCardinality(String),
    tag Date,
    land LowCardinality(String),
    merkmal LowCardinality(String),
    wert Float32,
    text String,
    abgerufen DateTime('UTC')
) ENGINE = ReplacingMergeTree(abgerufen) PARTITION BY toYear(tag) ORDER BY (quelle, merkmal, land, tag);

-- Form 4, Ereignis mit Ort und Zeitspanne: Spiele, Streiks, Messen, Konzerte, Semester, Laubfall, Meldungen der
-- WarnWetter-App. Ort als Punkt (lat, lon, umkreis_m) oder Gebiet (ags-Präfix in gebiet, '00' bundesweit).
CREATE TABLE IF NOT EXISTS umwelt_ereignis (
    quelle LowCardinality(String),
    art LowCardinality(String),
    kennung String,
    name String,
    beginn DateTime('UTC'),
    ende DateTime('UTC'),
    lat Nullable(Float32),
    lon Nullable(Float32),
    umkreis_m UInt32,
    gebiet LowCardinality(String),
    wert Nullable(Float32),
    link String,
    daten Map(String, String),
    abgerufen DateTime('UTC')
) ENGINE = ReplacingMergeTree(abgerufen) PARTITION BY toYYYYMM(beginn) ORDER BY (quelle, art, kennung);

-- Form 5, Profil: feste Kennzahlen je Gebiet (gemeinde, kreis, land) zu einem Stand
CREATE TABLE IF NOT EXISTS umwelt_profil (
    quelle LowCardinality(String),
    merkmal LowCardinality(String),
    ebene LowCardinality(String),
    gebiet String,
    wert Float64,
    stand Date,
    abgerufen DateTime('UTC')
) ENGINE = ReplacingMergeTree(abgerufen) ORDER BY (quelle, merkmal, ebene, gebiet, stand);

-- Zuordnung je Gemeinde: der nächste Messort einer Punktquelle zur Mitte ihrer Haltestellen (Umweltlauf)
CREATE TABLE IF NOT EXISTS umwelt_bezug (
    quelle LowCardinality(String),
    ags LowCardinality(String),
    ort String,
    abstand_m UInt32,
    gebaut DateTime('UTC')
) ENGINE = ReplacingMergeTree(gebaut) ORDER BY (quelle, ags);

-- Zusammenhänge (Paket zusammenhang): Halte je Frage (Regen, Spiel, Ferien …), Verkehrsmittel, Ort (Kreis, oder Entfernung,
-- Stadion und Haltestelle), Tageszeit, Art des Tages und Tag. teil 0: ohne das Ereignis, ab 1: mit (Stärke, Stunde zum Anstoß).
CREATE TABLE IF NOT EXISTS zusammenhang_tag (
    frage LowCardinality(String),
    art LowCardinality(String),
    ort String CODEC(ZSTD(3)),
    band UInt8,
    tagart UInt8,
    tag Date,
    teil UInt8,
    alle UInt32,
    echt UInt32,
    halte UInt32,
    spaet UInt32,
    stationen UInt16
) ENGINE = MergeTree PARTITION BY frage ORDER BY (frage, art, ort, band, tagart, tag, teil);

-- Welche Tage je Frage gerechnet sind: mit welcher Fassung der Abfrage, aus welchem Stand der Fakten und der Umweltdaten
-- (umwelt: Fingerabdruck ihrer Werte, geprueft: neuester Abruf, der darin steckt, bezug: Fingerabdruck der Zuordnung von
-- Gemeinden zu Stationen)
CREATE TABLE IF NOT EXISTS zusammenhang_lauf (
    frage LowCardinality(String),
    tag Date,
    fassung UInt32,
    fakten DateTime('UTC'),
    gerechnet DateTime('UTC'),
    umwelt UInt64,
    geprueft DateTime('UTC'),
    bezug UInt64
) ENGINE = ReplacingMergeTree(gerechnet) ORDER BY (frage, tag);
ALTER TABLE zusammenhang_lauf ADD COLUMN IF NOT EXISTS umwelt UInt64, ADD COLUMN IF NOT EXISTS geprueft DateTime('UTC'), ADD COLUMN IF NOT EXISTS bezug UInt64;

-- Die fertigen Aussagen als JSON (GET /muster/zusammenhaenge); verworfen nennt je Frage den Grund und wird nicht ausgeliefert
CREATE TABLE IF NOT EXISTS zusammenhang_aussage (
    stand DateTime('UTC'),
    inhalt String CODEC(ZSTD(3)),
    verworfen String CODEC(ZSTD(3))
) ENGINE = MergeTree ORDER BY stand;
