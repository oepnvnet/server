package einstellungen

import (
	"fmt"
	"time"
)

// Alle Vorgaben des Sammlers stehen in dieser Datei. Der übrige Code liest nur Einstellungen.

const (
	dbMarketplace      = "https://apis.deutschebahn.com/db-api-marketplace/apis"
	irisOhneSchluessel = "https://iris.noncd.db.de/iris-tts/timetable"
	autobahnAPI        = "https://verkehr.autobahn.de/o/autobahn/"
	callabikeGBFS      = "https://api.mobidata-bw.de/sharing/gbfs/v3/callabike/"
	gbfsKatalog        = "https://raw.githubusercontent.com/MobilityData/gbfs/master/systems.csv"
	dwdCAP             = "https://opendata.dwd.de/weather/alerts/cap/COMMUNEUNION_DWD_STAT/"
	ninaAPI            = "https://warnung.bund.de/api31"
	dwdCDC             = "https://opendata.dwd.de/climate_environment/CDC/"
	dwdZehn            = dwdCDC + "observations_germany/climate/10_minutes/"
	pegelAPI           = "https://www.pegelonline.wsv.de/webservices/rest-api/v2/"
	openLigaDB         = "https://api.openligadb.de/getmatchdata/"
	ubaAPI             = "https://luftdaten.umweltbundesamt.de/api/air-data/v4/"
	rkiGitHub          = "https://raw.githubusercontent.com/robert-koch-institut/"
)

// Größte erlaubte Antworten (quellen.<name>.max_antwort_groesse), mehrfach so groß wie gemessen am 25.12.2026. Bei den Fahrplänen
// begrenzt der Speicher des Sammlers (1,5 GiB): bwgesamt hatte 769 MB, der DELFI-Fahrplan 668 MB.
const (
	grenzeFahrplan = 1 << 30
	grenzeEchtzeit = 256 << 20 // ein Feed für ganz Deutschland hat rund 54 MB
	grenzeRKI      = 256 << 20 // AMELAG 60 MB, GISD 33 MB
)

// Bedingungen der Umweltquellen (geprüft am 17.12.2026, docs/betrieb.md „Umweltdaten“).
const (
	dwdBedingungen   = "https://opendata.dwd.de/climate_environment/CDC/Terms_of_use.pdf"
	pegelBedingungen = "https://www.pegelonline.wsv.de/gast/nutzungsbedingungen"
	rkiBedingungen   = "https://creativecommons.org/licenses/by/4.0/deed.de"
)

// umweltQuellen liefert die Quellen der Umweltdaten. Alle sind aus, bis der Betreiber sie einschaltet; der Befehl
// nachtrag holt ihre Geschichte. Jede nennt Lizenz und Namensnennung.
func umweltQuellen() map[string]Quelle {
	basis := func(art, format string) Quelle {
		v := NeueQuelleVorlage()
		v.Aktiv = false
		v.Art = art
		v.Format = format
		v.Lizenz, v.Namensnennung, v.Bedingungen = "CC BY 4.0", "Deutscher Wetterdienst", dwdBedingungen
		return v
	}
	m := map[string]Quelle{}

	// Pegelonline (WSV): Wasserstand W und Abfluss Q aller Pegel im 15-Minuten-Raster. Die API hält nur 31 Tage; der
	// erste Abruf je Pegel holt alle 31, danach täglich die letzten zwei Tage (Überlappung gegen einen ausgefallenen Tag).
	pegel := basis("pegelonline", "pegelonline")
	pegel.IndexURL = pegelAPI + "stations.json?includeTimeseries=true"
	pegel.BasisURL = pegelAPI
	pegel.Zeitreihen = []string{"W", "Q"}
	pegel.Erstabruf, pegel.Folgeabruf = "P31D", "P2D"
	pegel.Uhrzeiten = []string{"01:30"}
	pegel.MaxProMinute = 120
	pegel.Lizenz, pegel.Namensnennung, pegel.Bedingungen = "dl-de/zero-2.0", "Wasserstraßen- und Schifffahrtsverwaltung des Bundes (WSV), PEGELONLINE", pegelBedingungen
	m["pegelonline"] = pegel

	// DWD, Stationen im 10-Minuten-Takt: „now“ hält den laufenden UTC-Tag. Drei Abrufe am Tag; der letzte nach
	// Mitternacht fängt die letzten Werte des Vortags, falls die Datei noch nicht auf den neuen Tag gewechselt hat.
	zehn := func(ordner, kurz, muster string) Quelle {
		v := basis("vorlage", "dwd-klima")
		v.Zerlegung, v.Kompression = "keiner", "keine"
		v.IndexURL = dwdZehn + ordner + "/now/"
		v.IndexMuster = `href="(10minutenwerte_` + muster + `_[0-9]+)_(?:now|akt)\.zip"`
		v.URLs = []string{dwdZehn + ordner + "/now/{schluessel}_now.zip", dwdZehn + ordner + "/now/zehn_now_" + kurz + "_Beschreibung_Stationen.txt"}
		v.Uhrzeiten = []string{"11:50", "23:45", "00:35"}
		v.MaxProMinute = 300
		v.NachtragIndexURL = dwdZehn + ordner + "/recent/"
		v.NachtragURLs = []string{dwdZehn + ordner + "/recent/{schluessel}_akt.zip", dwdZehn + ordner + "/recent/zehn_min_" + kurz + "_Beschreibung_Stationen.txt"}
		v.NachtragKuerzen, v.NachtragDatumsspalte, v.NachtragDatei = "csv", 1, "produkt"
		return v
	}
	m["dwd_zehn_tu"] = zehn("air_temperature", "tu", "TU")
	m["dwd_zehn_rr"] = zehn("precipitation", "rr", "nieder")
	m["dwd_zehn_ff"] = zehn("wind", "ff", "wind")
	m["dwd_zehn_fx"] = zehn("extreme_wind", "fx", "extrema_wind")

	// DWD, Tageswerte Niederschlag mit Schneehöhe und Neuschnee: „recent“ hält rund 500 Tage je Station (12 KB), also
	// genügt ein Abruf je Woche im Winterhalbjahr; der erste holt die Geschichte mit.
	schnee := basis("vorlage", "dwd-klima")
	schnee.Zerlegung, schnee.Kompression = "keiner", "keine"
	mp := dwdCDC + "observations_germany/climate/daily/more_precip/recent/"
	schnee.IndexURL = mp
	schnee.IndexMuster = `href="(tageswerte_RR_[0-9]+)_akt\.zip"`
	schnee.URLs = []string{mp + "{schluessel}_akt.zip", mp + "RR_Tageswerte_Beschreibung_Stationen.txt"}
	schnee.Uhrzeiten, schnee.Wochentage, schnee.Monate = []string{"11:00"}, []string{"mo"}, []int{10, 11, 12, 1, 2, 3, 4, 5}
	schnee.MaxProMinute = 300
	m["dwd_schnee"] = schnee

	// DWD, Stundenwerte der Sichtweite (Nebel) an 205 Stationen: nur „recent“ (rund 550 Tage, 60 KB je Station, täglich
	// bis gestern), also wöchentlich von September bis April; der Nachtrag kürzt auf die Tage ab umwelt.ab
	sicht := basis("vorlage", "dwd-klima")
	sicht.Zerlegung, sicht.Kompression = "keiner", "keine"
	vv := dwdCDC + "observations_germany/climate/hourly/visibility/recent/"
	sicht.IndexURL = vv
	sicht.IndexMuster = `href="(stundenwerte_VV_[0-9]+)_akt\.zip"`
	sicht.URLs = []string{vv + "{schluessel}_akt.zip", vv + "VV_Stundenwerte_Beschreibung_Stationen.txt"}
	sicht.Uhrzeiten, sicht.Wochentage, sicht.Monate = []string{"11:30"}, []string{"mo"}, []int{9, 10, 11, 12, 1, 2, 3, 4}
	sicht.MaxProMinute = 300
	sicht.NachtragKuerzen, sicht.NachtragDatumsspalte, sicht.NachtragDatei = "csv", 1, "produkt"
	m["dwd_sicht"] = sicht

	// DWD RADOLAN RW: stündliche Niederschlagshöhe auf dem 1-km-Raster (900 x 900), binär und gzip, im Archiv „recent“
	// rund 25 Minuten nach der vollen Stunde; der Verarbeiter tastet sie an den Rasterzellen mit Haltestellen ab.
	radolan := basis("zeitreihe", "radolan")
	radolan.Zerlegung, radolan.Kompression = "keiner", "keine"
	radolan.URLs = []string{dwdCDC + "grids_germany/hourly/radolan/recent/bin/raa01-rw_10000-{JJ}{MM}{TT}{hh}{mm}-dwd---bin.gz"}
	radolan.Intervall = Dauer(10 * time.Minute)
	radolan.Schritt, radolan.Verzug, radolan.Rueckschau = Dauer(time.Hour), Dauer(40*time.Minute), Dauer(24*time.Hour)
	m["dwd_radolan"] = radolan

	// DWD WarnWetter-App: Meldungen der Nutzer (Glätte, Nebel, Hagel, Schnee …) mit Ort, je Tag eine Datei, erst zwei
	// Tage später kurz nach Mitternacht UTC (die Datei vom 15.12.2026 kam am 17.12. um 00:02).
	warnwetter := basis("zeitreihe", "warnwetter")
	warnwetter.Zerlegung, warnwetter.Kompression = "keiner", "keine"
	warnwetter.URLs = []string{"https://opendata.dwd.de/weather/crowdsourcing/warnwetter/{JJJJ}/opendata_wettermeldung_{JJJJ}{MM}{TT}.geojson.bz2"}
	warnwetter.Intervall = Dauer(time.Hour)
	warnwetter.Schritt, warnwetter.Verzug, warnwetter.Rueckschau = Dauer(24*time.Hour), Dauer(48*time.Hour+15*time.Minute), Dauer(72*time.Hour)
	m["dwd_warnwetter"] = warnwetter

	// DWD Phänologie, Sofortmelder: herbstliche Blattverfärbung (31) und Blattfall (32) von Rotbuche und Stiel-Eiche,
	// dazu die Liste der Meldestationen. Ändert sich selten; gleiche Inhalte legt der Sammler nur als Verweis ab.
	ph := dwdCDC + "observations_germany/phenology/immediate_reporters/wild/recent/PH_Sofortmelder_Wildwachsende_Pflanze_"
	phaeno := basis("einfach", "phaenologie")
	// die Stationsliste zuerst: der Parser nimmt die Orte der Meldungen aus ihr
	phaeno.URLs = []string{dwdCDC + "help/PH_Beschreibung_Phaenologie_Stationen_Sofortmelder.txt", ph + "Rotbuche_akt.txt", ph + "Stiel-Eiche_akt.txt"}
	phaeno.Uhrzeiten = []string{"07:00"}
	m["dwd_phaenologie"] = phaeno

	// DWD Pollenflug (27 Gebiete, acht Pollenarten) und UV-Index (38 Stationen) für heute, morgen und übermorgen. Ein Archiv
	// gibt es nicht: Was nicht aufgezeichnet ist, fehlt für immer. Neu kommt der Pollenflug um 11 Uhr Ortszeit, der UV-Index
	// am frühen Morgen; der zweite Abruf am Tag fängt eine verspätete Ausgabe und einen Ausfall.
	gesundheit := func(format, datei, uhr string) Quelle {
		v := basis("einfach", format)
		v.URLs = []string{"https://opendata.dwd.de/climate_environment/health/alerts/" + datei}
		v.Uhrzeiten = []string{uhr, "16:30"}
		v.Bedingungen = "https://www.dwd.de/copyright"
		return v
	}
	m["dwd_pollen"] = gesundheit("pollen", "s31fg.json", "10:30")
	m["dwd_uv"] = gesundheit("uvindex", "uvi.json", "06:30")

	// Umweltbundesamt, Luftdaten v4: Stundenmittel von PM10, Ozon, NO2 und PM2,5 an allen Stationen und die Stationsliste,
	// je Tag fünf Dateien. Zwei Tage Verzug: Bis dahin haben die Länder nachgeliefert, und jede Datei kommt nur einmal.
	uba := basis("zeitreihe", "uba-luft")
	const ubaTag = "date_from={JJJJ}-{MM}-{TT}&time_from=1&date_to={JJJJ}-{MM}-{TT}&time_to=24&lang=de"
	uba.URLs = []string{ubaAPI + "meta/json?use=measure&" + ubaTag}
	for _, stoff := range []string{"1", "3", "5", "9"} {
		uba.URLs = append(uba.URLs, ubaAPI+"measures/json?component="+stoff+"&scope=2&"+ubaTag)
	}
	uba.Intervall = Dauer(time.Hour)
	uba.Schritt, uba.Verzug, uba.Rueckschau = Dauer(24*time.Hour), Dauer(50*time.Hour), Dauer(72*time.Hour)
	uba.MaxProMinute = 20
	uba.Lizenz, uba.Namensnennung, uba.Bedingungen = "Nutzung mit Quellenvermerk nach § 12a EGovG", "Umweltbundesamt mit Daten der Messnetze der Länder und des Bundes",
		"https://luftdaten.umweltbundesamt.de/datenschutz-haftung-und-urheberrecht"
	m["uba_luft"] = uba

	// Bundesamt für Strahlenschutz, Ortsdosisleistung (Gammastrahlung) der letzten Stunde an rund 1.700 Messstellen, alle in
	// einer Datei. Zehn Minuten vor der vollen Stunde haben fast alle Messstellen die vorige Stunde gemeldet.
	bfs := basis("einfach", "bfs-odl")
	bfs.URLs = []string{"https://www.imis.bfs.de/ogc/opendata/ows?service=WFS&version=1.1.0&request=GetFeature&typeName=opendata:odlinfo_odl_1h_latest&outputFormat=application/json"}
	for h := range 24 {
		bfs.Uhrzeiten = append(bfs.Uhrzeiten, fmt.Sprintf("%02d:50", h))
	}
	bfs.Lizenz, bfs.Namensnennung, bfs.Bedingungen = "dl-de/by-2.0", "Bundesamt für Strahlenschutz", "https://www.imis.bfs.de/geoportal/resources/sitepolicy.html"
	m["bfs_odl"] = bfs

	// OpenLigaDB: Spiele der 1. bis 3. Liga und des DFB-Pokals mit Anstoß in UTC, je Saison eine Datei. Die nächste Saison
	// steht schon dabei: Bis ihr Spielplan da ist, antwortet der Dienst mit einer leeren Liste (2 Byte)
	liga := basis("einfach", "openligadb")
	for _, l := range []string{"bl1", "bl2", "bl3", "dfb"} {
		liga.URLs = append(liga.URLs, openLigaDB+l+"/2026", openLigaDB+l+"/2027")
	}
	liga.Uhrzeiten = []string{"04:10"}
	liga.Lizenz, liga.Namensnennung, liga.Bedingungen = "ODbL 1.0", "OpenLigaDB (ODbL)", "https://www.openligadb.de/"
	m["openligadb"] = liga

	// RKI: Viruslast im Abwasser je Kläranlage (AMELAG), Influenzafälle je Land und Woche (IfSG), Arztbesuche wegen
	// Atemwegserkrankungen je Land und Woche (ARE). Täglich mit ETag; neu kommt meist einmal die Woche.
	rki := basis("einfach", "rki")
	rki.URLs = []string{
		rkiGitHub + "Abwassersurveillance_AMELAG/main/amelag_einzelstandorte.tsv",
		rkiGitHub + "Influenzafaelle_in_Deutschland/main/IfSG_Influenzafaelle.tsv",
		rkiGitHub + "ARE-Konsultationsinzidenz/main/ARE-Konsultationsinzidenz.tsv",
	}
	rki.Uhrzeiten = []string{"06:20"}
	rki.Lizenz, rki.Namensnennung, rki.Bedingungen = "CC BY 4.0", "Robert Koch-Institut", rkiBedingungen
	rki.MaxAntwortGroesse = grenzeRKI
	m["rki"] = rki

	// Ortsprofil, wöchentlich mit ETag (ändert sich viertel- oder ganzjährlich): Gemeindeverzeichnis des Statistischen
	// Bundesamts (Fläche, Einwohner, Dichte, Verstädterung, Mittelpunkt) und Deprivationsindex GISD des RKI
	destatis := basis("einfach", "profil")
	destatis.Kompression = "keine"
	destatis.URLs = []string{"https://www.destatis.de/DE/Themen/Laender-Regionen/Regionales/Gemeindeverzeichnis/Administrativ/Archiv/GVAuszugQ/AuszugGV3QAktuell.xlsx?__blob=publicationFile"}
	destatis.Uhrzeiten, destatis.Wochentage = []string{"05:10"}, []string{"di"}
	destatis.Lizenz, destatis.Namensnennung, destatis.Bedingungen = "Vervielfältigung und Verbreitung mit Quellenangabe gestattet",
		"Statistisches Bundesamt (Destatis), Gemeindeverzeichnis-Informationssystem GV-ISys", "https://www.destatis.de/DE/Service/Impressum/copyright-allgemein.html"
	m["destatis_gemeinden"] = destatis

	// SMARD (Bundesnetzagentur): Netzlast, Erzeugung aus Wind an Land und auf See und aus Photovoltaik für Deutschland
	// je Stunde; der Großhandelspreis fehlt, seine Lizenz wird beim Anbieter noch geprüft (17.12.2026)
	smard := basis("smard", "smard")
	smard.BasisURL = "https://www.smard.de/app/chart_data/"
	smard.Zeitreihen = []string{"410", "4067", "1225", "4068"}
	smard.Uhrzeiten = []string{"06:40"}
	smard.Lizenz, smard.Namensnennung, smard.Bedingungen = "CC BY 4.0", "Bundesnetzagentur | SMARD.de", "https://www.smard.de/home/datennutzung"
	m["smard"] = smard
	gisd := basis("einfach", "profil")
	gisd.URLs = []string{rkiGitHub + "German_Index_of_Socioeconomic_Deprivation_GISD/main/GISD_Bund.tsv"}
	gisd.Uhrzeiten, gisd.Wochentage = []string{"05:20"}, []string{"di"}
	gisd.Lizenz, gisd.Namensnennung, gisd.Bedingungen = "CC BY 4.0", "Robert Koch-Institut, German Index of Socioeconomic Deprivation (GISD)", rkiBedingungen
	gisd.MaxAntwortGroesse = grenzeRKI
	m["rki_gisd"] = gisd
	return m
}

// Regionale Sollfahrpläne mit fester Adresse (Liste von gtfs.mfdz.de, Stand 06.10.2026).
// Teilnetze, die in bwgesamt enthalten sind, und Adressen mit Datum oder Token fehlen.
var regionaleGTFS = []string{
	"https://opendata.avv.de/current_GTFS/AVV_GTFS_mit_SPNV.zip",
	"https://www.nvbw.de/fileadmin/user_upload/service/open_data/fahrplandaten_mit_liniennetz/bwgesamt.zip",
	"https://projekte.kvv-efa.de/GTFS/google_transit.zip",
	"https://www.mvg.de/static/gtfs/google_transit.zip",
	"https://www.mvv-muenchen.de/fileadmin/mediapool/developer/opendata/gesamt_gtfs.zip",
	"https://gtfs.openvrr.de/google_transit.zip",
	"https://gtfs.rhoenenergie-bus.de/GTFS.zip",
	"https://gtfs-sandbox-dds.rnv-online.de/latest/gtfs.zip",
	"https://www.vag-freiburg.de/fileadmin/gtfs/VAGFR.zip",
	"https://www.vbb.de/fileadmin/user_upload/VBB/Dokumente/API-Datensaetze/gtfs-mastscharf/GTFS.zip",
	"https://www.vgn.de/opendata/GTFS.zip",
	"https://www.vms.de/GTFS_VMS.zip",
	"https://www.vmt-thueringen.de/fileadmin/VMT_Redaktion/OPEN_DATA/VMT_GTFS.zip",
	"https://geoportal.vrn.de/services/sharing/rest/content/items/4ec4b1d131eb46a6bb8e216ce9b90eff/data",
	"https://download.vrs.de/gtfs/GTFS_VRS_mit_SPNV_hID_GlobalID.zip",
	"https://download.vvs.de/gtfs_realtime.zip",
	"https://data.opentransportdata.swiss/de/dataset/timetable-2026-gtfs2020/permalink",
}

// NeueQuelleVorlage liefert die Vorgaben für eine Quelle, die nur in der Konfigurationsdatei steht.
func NeueQuelleVorlage() Quelle {
	return Quelle{
		Aktiv:                true,
		StilleMelden:         true,
		Art:                  "einfach",
		Zerlegung:            "keiner",
		Kompression:          "zstd",
		Intervall:            Dauer(time.Minute),
		Wiederholungen:       5,
		WiederholungsPause:   Dauer(2 * time.Second),
		SchutzschalterNach:   3,
		SchutzschalterPause:  Dauer(5 * time.Minute),
		KontingentJeHost:     true,
		BahnhofslisteAbstand: Dauer(24 * time.Hour),
		Bahnhofsfilter:       "db",
		IndexAbstand:         Dauer(time.Hour),
		ProTakt:              1,
		PlanVorlaufStunden:   2,
	}
}

// Vorgaben liefert die vollständigen Standard-Einstellungen.
func Vorgaben() Einstellungen {
	q := func(aktiv bool, zerlegung string, intervall time.Duration, zugang string, urls ...string) Quelle {
		v := NeueQuelleVorlage()
		v.Aktiv = aktiv
		v.Zerlegung = zerlegung
		v.Intervall = Dauer(intervall)
		v.Zugang = zugang
		v.URLs = urls
		return v
	}

	// IRIS ohne Schlüssel (Quelle von Kriesel), Bahnhofsliste aus IRIS selbst.
	iris := NeueQuelleVorlage()
	iris.Art = "iris"
	iris.Zerlegung = "iris-xml"
	iris.Intervall = Dauer(time.Second)
	iris.ProTakt = 10
	iris.MaxProMinute = 600
	iris.GrossAb = 25
	iris.GrossAbstand = Dauer(100 * time.Second)
	iris.VollAbstand = Dauer(10 * time.Minute)
	iris.VorHalt = Dauer(4 * time.Minute)
	iris.HoechstAbstand = Dauer(20 * time.Minute)
	iris.RuheAbstand = Dauer(2 * time.Hour)
	iris.BasisURL = irisOhneSchluessel
	iris.Bahnhofsliste = []string{"iris"}
	iris.StadaURL = dbMarketplace + "/station-data/v2/stations"

	vorlage := func(intervall time.Duration, indexURL, muster string, urls ...string) Quelle {
		v := NeueQuelleVorlage()
		v.Art = "vorlage"
		v.Intervall = Dauer(intervall)
		v.IndexURL = indexURL
		v.IndexMuster = muster
		v.URLs = urls
		return v
	}
	autobahn := vorlage(15*time.Minute, autobahnAPI, `"(A[0-9][^"]*)"`)
	for _, dienst := range []string{"roadworks", "warning", "closure", "electric_charging_station", "parking_lorry", "webcam"} {
		autobahn.URLs = append(autobahn.URLs, autobahnAPI+"{schluessel}/services/"+dienst)
	}
	dwdWarnungen := vorlage(5*time.Minute, dwdCAP, `href="(Z_CAP_C_EDZW_[0-9]+_PVW_STATUS_PREMIUMDWD_COMMUNEUNION_DE\.zip)"`, dwdCAP+"{schluessel}")
	dwdWarnungen.NurNeue = true
	// Neue Warnungsdateien erscheinen alle paar Minuten; mit dem stündlichen Index der Vorlage kamen
	// sie bis zu einer Stunde zu spät (06.10.2026). Der Index wird bedingt (ETag) geholt.
	dwdWarnungen.IndexAbstand = dwdWarnungen.Intervall

	// Alle offenen Sharing-Systeme in Deutschland (Räder, Scooter, Autos) aus dem GBFS-Katalog.
	gbfs := NeueQuelleVorlage()
	gbfs.Art = "gbfs"
	gbfs.Intervall = Dauer(5 * time.Minute) // gemessen auf dem Messserver: rund 1 MB je Runde über alle Systeme
	gbfs.Zerlegung = "json:vehicles,bikes,stations,vehicle_types,plans,regions,alerts,features"
	gbfs.IndexURL = gbfsKatalog
	gbfs.IndexAbstand = Dauer(24 * time.Hour)
	gbfs.GBFSLaender = []string{"DE"}
	gbfs.GBFSHaeufig = []string{"vehicle_status", "free_bike_status", "station_status", "system_alerts"}
	gbfs.GBFSAusschluss = []string{"gbfs", "gbfs_versions"}
	gbfs.GBFSSeltenAbstand = Dauer(24 * time.Hour)
	gbfs.Wiederholungen = 1
	gbfs.SchutzschalterNach = 50

	// Bahnsteige und Umsteigezeiten je Bahnhof aus RIS::Stations, rotierend im Rahmen des
	// Testzugangs (10.000 Abrufe/Monat). Schlüssel: Haupt-EVA-Nummern aus StaDa.
	risDetails := vorlage(5*time.Minute, dbMarketplace+"/station-data/v2/stations?limit=10000", `"number":([0-9]{7}),"geographicCoordinates"`,
		dbMarketplace+"/ris-stations/v1/platforms/{schluessel}",
		dbMarketplace+"/ris-stations/v1/connecting-times/{schluessel}")
	risDetails.Aktiv = false
	risDetails.Zugang = "db"
	risDetails.Rotieren = true
	risDetails.ProTakt = 1
	risDetails.BudgetProTag = 300
	risDetails.IndexAbstand = Dauer(24 * time.Hour)
	dwdWarnungen.Kompression = "keine"

	// Bereits komprimierte Formate (Zip) werden unverändert abgelegt.
	zip := func(aktiv bool, intervall time.Duration, zugang string, urls ...string) Quelle {
		v := q(aktiv, "zip", intervall, zugang, urls...)
		v.Kompression = "keine"
		v.InhaltAbgleich = true // VRR 07.10.2026: 448 MB ZIP, 105 MB als Abgleich zum Vortag
		v.MaxAntwortGroesse = grenzeFahrplan
		return v
	}

	// Große Echtzeit-Antworten (ganzer Feed je Abruf) nachts als Unterschied zur vorigen ablegen
	echtzeit := func(intervall time.Duration, url string) Quelle {
		v := q(true, "protobuf", intervall, "", url)
		v.AntwortAbgleich = true // 09.10.2026: DELFI 45,0 → 8,8 MB, VBB 119 → 18 kB je Antwort
		v.MaxAntwortGroesse = grenzeEchtzeit
		return v
	}

	e := Einstellungen{
		Rohspeicher: Rohspeicher{
			Pfad:             "/daten/roh",
			WoerterbuchPfad:  "/daten/woerterbuecher",
			VollstandAbstand: Dauer(time.Hour),
			ZstdStufe:        3,

			NachverdichtenStufe:             19,
			NachverdichtenUhrzeit:           "02:30",
			NachverdichtenMindestensProzent: 10,
			NachverdichtenProbeMiB:          2,
			NachtlaufHoechstens:             Dauer(90 * time.Minute),
			GleicheInhalteEinmal:            true, // Fahrpläne ohne ETag kamen täglich vollständig neu (07.10.2026: 663 MB regional_gtfs)
			ZustandPfad:                     "/daten/zustand",
			ZustandSichern:                  Dauer(5 * time.Minute), // 154 MB bei 48 h Aufbewahrung: jede Minute wären 220 GB am Tag; ein Absturz verliert höchstens fünf Minuten Gedächtnis (Folge: doppelt abgelegte Antworten)
			// IRIS legt je Bahnhof und Stunde einen Eintrag an (3,2 Mio. nach 8 Tagen, 648 MB, jede Minute vollständig geschrieben)
			ZustandBehalten:     Dauer(48 * time.Hour),
			InhaltNachTagen:     2,
			InhaltVollstandTage: 7,
			InhaltFensterMiB:    32,
			InhaltZipStufe:      1,
			InhaltMaxKette:      400,
			InhaltArbeitPfad:    "/daten/arbeit",
			AntwortProgramm:     "/zstd",
			AntwortStufe:        12, // DELFI 09.10.2026: −81 % gegen die Ablage nach Teilstücken, 0,25 s je Antwort
			AntwortArbeitPfad:   "/arbeit",
			AntwortFensterMiB:   1024,
		},
		Abruf: Abruf{
			Zeitlimit: Dauer(2 * time.Minute),
			// für alle Quellen mit kleinen Antworten; die größte war am 25.12.2026 8,9 MB (GBFS)
			MaxAntwortGroesse: 64 << 20,
			Nutzeragent:       "fahrtenschreiber/0.1 (+https://github.com/oepnvnet/server)",
		},
		API: API{
			Aktiv: true, IPKopf: "X-Forwarded-For",
			JeMinute: 60, TeuerJeMinute: 20, ReisenJeStunde: 20,
			Gleichzeitig: 2, TeuerGleichzeitig: 1, ReisenGleichzeitig: 1,
			Warten: Dauer(30 * time.Second), ReiseWarten: Dauer(20 * time.Second), ReiseFrist: Dauer(5 * time.Minute),
			Besucher: 20000, MaxTage: 92, Kerne: 1, SpeicherMB: 16,
		},
		Statistik: Statistik{
			Aktiv:  true,
			Takt:   Dauer(time.Minute),
			IPKopf: "X-Real-Ip",
			Bots:   `(?i)bot|crawl|spider|slurp|curl/|wget|python|go-http|okhttp|java/|libwww|facebookexternalhit|whatsapp|telegram|discord|slack|preview|monitor|uptime|headless|lighthouse|semrush|ahrefs|mj12|bytespider`,
			Mobil:  `(?i)mobi|android|iphone|ipad`,
			DNT:    true,
			// Arten, die die Seite meldet: gewählte Sicht, ausgewählte Suchtreffer, Modus, Teilen, 3D
			Ereignisse:      []string{"sicht", "suche", "modus", "teilen", "drei", "auswahl", "langsam"},
			SchluesselMax:   80,
			JeMinute:        60,
			SchluesselJeTag: 5000,
			Aufbewahrung:    400,
			Tage:            30,
			Top:             10,
			MinBesucher:     3,
			DauerStufen:     []int{1, 5, 20},
			// Dateien, Vorschaubilder und die Rechnung der Reise (läuft absichtlich lange) haben keine Antwortzeit im Sinn der Auswertung
			OhneDauer:    []string{"/", "GET /assets/", "GET /{datei}", "GET /vorschau.png", "GET /teilen/", "GET /robots.txt", "GET /sitemap.xml", "GET /karte/strecken-odbl.json.gz", "GET /reise/zeiten", "GET /api/", "POST /mcp", "POST /statistik/ereignis", "GET /{$}", "GET /ort/", "GET /verbindung", "GET /zahlen"},
			Verteilungen: []string{"stunde", "wochentag", "sprache", "antwort"},
		},
		Status: Status{
			Adresse:               "127.0.0.1:8080",
			GesundNachIntervallen: 3,
			KopfFrist:             Dauer(10 * time.Second),
			Abschaltfrist:         Dauer(10 * time.Second),
		},
		Speicher:   Speicher{Warnschwelle: 85, Notschwelle: 95, Pruefabstand: Dauer(time.Minute)},
		ClickHouse: ClickHouse{Adresse: "clickhouse:9000", Datenbank: "fahrtenschreiber", Benutzer: "fahrtenschreiber", Zeitlimit: Dauer(time.Minute)},
		Verarbeiter: Verarbeiter{
			Buendelgroesse: 100_000,
			BuendelAbstand: Dauer(10 * time.Second),
			Warten:         Dauer(5 * time.Second),
			Zeitzone:       "Europe/Berlin",
			GrossAb:        100 << 20, // ein gtfs.de-Feed hat entpackt rund 54 MB (06.10.2026) und soll parallel laufen
			// IRIS hat tausende Ströme; ohne Grenze lief der Verarbeiter am 06.10.2026 beim Aufwärmen
			// in eine Speicherschleife
			AufwaermenPuffer: 128 << 20,
			Adresse:          "127.0.0.1:8081",
			// delfi_original_rt merkt sich rund 12 Millionen Halte (Dezember 2026): eine Sicherung braucht rund 9 s und
			// 260 MiB auf der Platte, Laden 13 s; ein Neustart spielt höchstens diesen Abstand an Antworten nach
			GedaechtnisAbstand: Dauer(30 * time.Minute),
			GedaechtnisDaten:   Dauer(2 * time.Hour), // beim Neuaufbau rund alle zwei Minuten eine Sicherung
			OhneFortschritt:    Dauer(15 * time.Minute),
		},
		Auskunft: Auskunft{
			Adresse: "127.0.0.1:8082",
			// compose.yml bindet ${FS_DATEN}/oberflaeche dort ein; deploy/oberflaeche.sh legt den Verweis aktuell auf den neuesten Stand
			OberflaecheOrdner: "/oberflaeche/aktuell",
			OeffentlichCSP:    "default-src 'self'; script-src 'self' 'unsafe-inline' 'wasm-unsafe-eval' blob: https://cdnjs.cloudflare.com https://cdn.jsdelivr.net; style-src 'self' 'unsafe-inline' https://cdnjs.cloudflare.com https://cdn.jsdelivr.net; img-src 'self' data: blob: https:; font-src 'self' data: https:; connect-src 'self' https:; worker-src 'self' blob:; child-src 'self' blob:; frame-ancestors 'self'; base-uri 'self'; form-action 'self'",
			// Zugriffe aus anderen Ländern sperrt man mit sperr_laender (leer: keine Sperre); die Listen kommen von ipdeny.com
			SperrQuelleV4:    "https://www.ipdeny.com/ipblocks/data/aggregated/{land}-aggregated.zone",
			SperrQuelleV6:    "https://www.ipdeny.com/ipv6/ipaddresses/blocks/{land}.zone",
			SperrAuffrischen: Dauer(24 * time.Hour),
			SperrWiederholen: Dauer(15 * time.Minute),
			SperrZeitlimit:   Dauer(30 * time.Second),
			SperrMaxMB:       8,
			SperrIPKopf:      "X-Real-Ip",
			SperrText:        "Von Ihrem Standort aus ({land}) ist dieser Dienst gesperrt. Wenn Sie sich in einem anderen Land befinden, prüfen Sie VPN oder Proxy und laden die Seite danach neu. / This service is blocked from your location ({land}). If you are in another country, check your VPN or proxy and reload the page.",
			OeffentlichAb:    "start",
			FahrplanQuelle:   "delfi_original_gtfs", // mit Zugnummern (trip_short_name), seit 07.10.2026
			// DELFI-Original nennt Linien der DB Fernverkehr nur mit Nummer („62“); IRIS kennt die Gattung je Zugnummer
			IRISGattungen: []string{"ICE", "IC", "EC", "ECE", "ICD", "RJ", "RJX", "NJ", "EN", "FLX", "TGV", "EST", "THA", "IR", "WB"},
			// DELFI liefert für rund 3 % der Fahrten an allen Halten dieselbe Zeit (07.10.2026: üstra 99 %, BSAG 40–72 %)
			SollzeitenMindesthalte: 3,
			// VBN/Connect hat für Niedersachsen und Bremen korrekte Zeiten (07.10.2026: keine Fahrt mit überall derselben Zeit),
			// NAH.SH für Schleswig-Holstein (Kiel, Lübeck, Flensburg)
			SollzeitenErsatz:         []string{"vbn_gtfs", "nahsh_gtfs"},
			SollzeitenToleranz:       Dauer(time.Minute),
			SollzeitenAnteil:         80,
			DoppelteFahrtenMeter:     500,
			BahnhofUmkreis:           400,
			SollzeitSpaetesterBeginn: Dauer(48 * time.Hour),
			// Rangfolge nach Entscheidung D1 (07.10.2026)
			EchtzeitVorrang: []string{"delfi_original_rt", "vbb_rt", "vbn_rt", "gtfsde_rt", "iris"},
			// IRIS ergänzt jede andere Quelle: Ausfälle, die DELFI fast nie meldet, und die jüngste Zeit je Halt
			// (docs/betrieb.md „IRIS neben den anderen Quellen“). Ohne Gattungen gelten alle.
			IRISEchtzeit:        "iris",
			IRISEchtzeitKlassen: []string{"zug", "sbahn"},
			// Quellen, deren Fahrt-Quelle der Fahrplan der Auskunft ist, passen direkt über die Trip-ID.
			// Trip-IDs im eigenen Soll (07.10.2026): DELFI-Original 100 %, gtfs.de 100 %, VBB 43 %, VBN 48 %.
			EchtzeitZuordnung: []string{
				"delfi_original_rt|delfi_original_gtfs|delfi_original_gtfs|",
				"gtfsde_rt|delfi_gtfs|delfi_gtfs|",
				"vbb_rt|delfi_original_gtfs|regional_gtfs|vbb.de",
				"vbn_rt|vbn_gtfs|vbn_gtfs|",
			},
			ZuordnungUmkreis:        300,
			ZuordnungUmkreisNamen:   60,
			ZuordnungNamensanteil:   50,   // „Hamburg Hbf“ und „Hamburg Hauptbahnhof“ teilen 1 von 2 Wörtern
			ZuordnungStapel:         5000, // hält die Abfrage unter max_query_size (256 KiB)
			ZuordnungKerne:          4,    // wie FS_AUSKUNFT_CPUS
			ZuordnungFassung:        Dauer(0),
			SpeicherZurueckgeben:    true,
			ZuordnungToleranz:       Dauer(90 * time.Second),
			ZuordnungFrueh:          Dauer(10 * time.Minute),
			ZuordnungSpaet:          Dauer(3 * time.Hour),
			ZuordnungDrift:          Dauer(20 * time.Minute),
			ZuordnungAbstand:        Dauer(5 * time.Minute), // Takt 10 min: pünktliche Fahrt 0–2 min gegen Nachbarfahrt 8–10 min
			ZuordnungPruefhalte:     5,
			ZuordnungMindesthalte:   2,
			ZuordnungMaxOffen:       2_000_000,
			Zeitzone:                "Europe/Berlin",
			TageImSpeicher:          7,                      // kleine Tage (Zukunft) kosten kaum Speicher; die Grenze setzt echtzeit_max_aenderungen
			EchtzeitAbrufRaster:     Dauer(5 * time.Second), // reicht 68 h nach Mitternacht UTC; mit 3 s fehlten Fernbussen die letzten Stunden
			EchtzeitMaxAenderungen:  100_000_000,            // rund 16 Byte je Änderung
			TagLadenZeitlimit:       Dauer(5 * time.Minute), // kalt 70–100 s je Tag (08.10.2026), Spielraum für zwei Tage im Vergleich
			Nachladen:               Dauer(time.Minute),
			EchtzeitGanzTakt:        Dauer(30 * time.Minute), // 21–40 s je vollem Tag auf dem Server (24.12.2026), zwei bis drei offene Tage
			EchtzeitAbschlussFrist:  Dauer(6 * time.Hour),
			EchtzeitVeraltetNach:    Dauer(5 * time.Minute),
			Suchfenster:             Dauer(2 * time.Hour), // wird verdoppelt, falls nötig; 6 h brauchten 17 s je Anfrage (06.10.2026)
			MaxReisedauer:           Dauer(24 * time.Hour),
			VerspaetungPuffer:       Dauer(3 * time.Hour),
			UmstiegHalt:             Dauer(2 * time.Minute),
			UmstiegStation:          Dauer(5 * time.Minute),
			FusswegRadius:           400,
			Umwegfaktor:             130,
			Gehgeschwindigkeit:      75,
			ReiseZeitenRasterMin:    15,
			ReiseZeitenVonStunde:    5,
			ReiseZeitenBisStunde:    22,
			ReiseZeitenSpanne:       Dauer(12 * time.Hour),
			ReiseZeitenBlock:        Dauer(3 * time.Hour),
			ReiseZeitenMaxTage:      28,
			ReiseZeitenMinTage:      10,
			ReiseZeitenGleichzeitig: 2, // zwei Tage zugleich: je Tag rund 0,5 GB Verbindungen (Lübeck → München, 10.10.2026)
			ReiseGleichzeitig:       1,
			ReiseZeitenStand:        17, // 27.12.2026: 17 = keine Umwege bei gleicher Ankunft (#215) und nur noch endgültige Tage (#206); 15 = Züge holen an langen Halten Verspätung auf, wenn IRIS das meldet; 14 = Ersatz, der auch ausfällt; doppelte Fahrten nur im direkten Vergleich; 13 = Echtzeit doppelter Fahrten auf das Soll der behaltenen umgerechnet; 12 = erreichte Halte je Seite, Ausfall mit Ersatz im selben Abruf ist keiner; 11 = Lage aus den letzten Angaben je Quelle, Ausfälle geben keine Verspätung weiter; 10 = der erste Zug gilt mit einer Minute Verfrühung nicht als verpasst; 9 = Ausfälle ganzer Fahrten; 8 = Ausfälle aus IRIS je Ankunft und Abfahrt; 7 = mit zug und weitere je Fahrt; 6 = ohne Angaben des vorigen Laufs, doppelte Fahrten einmal; 5 = anderer Lauf erst nach bestätigtem Halt; 4 = ohne Angaben eines anderen Laufs (Zeitleiste.Lage); 3 = Abschnitte, Riss und ohne_echtzeit je Fahrt
			ReiseZeitenAufbewahrung: Dauer(90 * 24 * time.Hour),
			ReiseZeitenNachtStunde:  5, // nach dem Abschluss des Vortags und dem nächtlichen Antwort-Abgleich
			ReiseZeitenSpeicher:     2000,
			ReiseEinzelnSpeicherMB:  32,
			CacheLaufend:            Dauer(5 * time.Second),
			CacheLaufendVeraltet:    Dauer(30 * time.Second),
			CacheAbgeschlossen:      Dauer(24 * time.Hour),
			CacheAbgeschlossenAlt:   Dauer(7 * 24 * time.Hour),
			AntwortenGepacktMB:      64,
			ReiseZeitenAuftraege:    6,
			ReiseZeitenFrist:        Dauer(30 * time.Minute),
			ReiseZeitenVerlassen:    Dauer(10 * time.Second), // die Seite fragt sofort weiter, nach einem Netzfehler bis zu fünfmal im Abstand von 2 s
			ReiseZeitenNachlauf:     Dauer(15 * time.Minute),
			ReiseZeitenAbschnitt:    Dauer(2 * time.Second), // kurz genug für Proxys, die eine Antwort erst am Ende weitergeben
			PrognoseStufenMin:       []int{30, 15, 5},
			PrognoseStichprobe:      20000,
			PrognoseMinHalte:        200,
			AnschlussUmstieg:        Dauer(4 * time.Minute),
			AnschlussFenster:        Dauer(30 * time.Minute),
			AnschlussVerkehr:        []string{"zug", "sbahn"},
			AnschlussMindestzahl:    3,
			AnschlussPaare:          10,
			AnschlussMaxTage:        7,
			TafelZeilen:             20,
			TafelRueckschau:         Dauer(90 * time.Minute),
			TafelFenster:            Dauer(4 * time.Hour),
			TafelNachlauf:           Dauer(2 * time.Minute),
			TafelUeber:              3,
			KorridorFaktor:          1.6,   // Lübeck → München über Hamburg, Hannover, Würzburg: 1,15 × Luftlinie
			KorridorRand:            40000, // 40 km um Start und Ziel
			ZugangRadius:            1000,
			ZugangMax:               12,
			MaxNeuplanungen:         10,
			PhotonLaender:           []string{"DE"},
			PhotonURL:               "https://photon.komoot.io/api",
			StoerungsWoerter:        []string{"sperrung", "ausfall", "fällt", "verspätung", "bauarbeiten", "ersatzverkehr", "störung", "umleitung", "einschränkung", "streik", "unwetter", "polizei", "notarzt"},
			PhotonParameter:         "lang=de&limit=1&bbox=5.5,47.0,15.5,55.2", // Deutschland
			GeoZeitlimit:            Dauer(10 * time.Second),
			KarteFenster:            Dauer(30 * time.Minute),
			KarteAbspielenSchritt:   Dauer(15 * time.Minute),
			KarteAbspielenTakt:      Dauer(2500 * time.Millisecond),
			KarteMaxObjekte:         5000,
			KarteZwischenspeicherMB: 256,
			KarteRechenkerne:        4,
			KarteRandProzent:        50,
			Vorladen:                true,
			VorladenTage:            7,
			TagDateienTage:          35,
			TagDateienStand:         10, // 27.12.2026: 10 = nach dem Lesen nachgeholt, was dabei ankam; 9 = erst nach der letzten Fahrt des Tages geschrieben; 8 = Meldungen aus IRIS vor dem Fahrplan ihres Halts; 7 = Ausfälle ganzer Fahrten; 6 = mit Wiederholungen; 5 = Halte, die IRIS bei Zügen mit Ausfällen weiter führt; 4 = Echtzeit alter Tage über den Inhalt der Fahrten
			TagDateienKompression:   "standard",
			TagDateienMaxAbweichend: 1000, // 11.10.2026: je Ladung desselben Fahrplans 4 von 2,9 Mio. Fahrten mit anderen Sollzeiten
			StartseiteTakt:          Dauer(time.Minute),
			LiveTakt:                Dauer(2 * time.Second),
			DatenstandTakt:          Dauer(time.Minute),
			LiveRuhe:                Dauer(time.Minute),     // die Seite fragt alle 3 s, solange sie offen ist
			LiveFenster:             Dauer(3 * time.Minute), // die Quellen liefern in Paketen (DELFI alle 2 Minuten): ein längeres Fenster glättet
			StartseiteTage:          7,
			StartseiteToleranz:      Dauer(5 * time.Minute),
			// Verkehrsarten: GTFS route_type, einfach (0 Straßenbahn, 1 U-Bahn, 2 Zug, 3 Bus, 4 Fähre …)
			// und erweitert (100–117 Zug, 109 S-Bahn, 200 Fernbus, 400 U-Bahn, 700 Bus, 900 Straßenbahn …)
			Gattungen: []string{
				"ICE|Fernverkehr|2,100-117|^ICE( |[0-9]|$)",
				"IC|Fernverkehr|2,100-117|^IC( |[0-9]|$)",
				"EC|Fernverkehr|2,100-117|^(EC|ECE|ECM)( |[0-9]|$)",
				"Railjet|Fernverkehr|2,100-117|^RJX?( |[0-9]|$)",
				"Nachtzug|Fernverkehr|2,100-117|^(EN|NJ)( |[0-9]|$)",
				"FlixTrain|Fernverkehr|2,100-117|^FLX( |[0-9]|$)",
				"Fernzug sonstige|Fernverkehr|2,100-117|^(THA|TGV|ES|EST|IR|WB)( |[0-9]|$)",
				"Fernzug sonstige|Fernverkehr|101,102|",
				"S-Bahn|Nahverkehr|2,100-117|^(S|RS)( |[0-9]|$)",
				"S-Bahn|Nahverkehr|109|",
				"RE|Nahverkehr|2,100-117|^(RE|IRE|MEX|FEX)( |[0-9]|$)",
				"RB|Nahverkehr|2,100-117|^(RB|R|RT)( |[0-9]|$)",
				"Regionalzug sonstige|Nahverkehr|2,100-117|",
				"U-Bahn|Nahverkehr|1,400-405|",
				"Straßenbahn|Nahverkehr|0,900-906|",
				"Fernbus|Fernverkehr|200-209|",
				"Bus|Nahverkehr|3,700-716,800|",
				"Fähre|Nahverkehr|4,1000-1099,1200|",
				"Seilbahn und Sonstige|Nahverkehr|5-7,11,12,1100-1799|",
			},
			KarteStile: []string{
				"OpenFreeMap hell|https://tiles.openfreemap.org/styles/positron", // OpenStreetMap, weltweit
				"OpenFreeMap farbig|https://tiles.openfreemap.org/styles/liberty",
				"OpenFreeMap dunkel|https://tiles.openfreemap.org/styles/dark",
				"basemap.de grau (nur Deutschland)|https://sgx.geodatenzentrum.de/gdz_basemapde_vektor/styles/bm_web_gry.json", // BKG
				"basemap.de farbig (nur Deutschland)|https://sgx.geodatenzentrum.de/gdz_basemapde_vektor/styles/bm_web_col.json",
			},
			KarteStilDunkel:  "OpenFreeMap dunkel",
			KarteSprache:     "de",
			KarteOrtsnamen:   []string{"place", "Name_Punkt"}, // OpenMapTiles (OpenFreeMap) und basemap.de
			KarteBibliothek:  "https://cdnjs.cloudflare.com/ajax/libs/maplibre-gl/4.7.1/maplibre-gl",
			KarteBahnBisZoom: 8,
			// Abschnitte ohne Zwischenhalt (ICE Hamburg – Berlin-Spandau) über die Bahnhöfe auf dem Weg zeichnen
			KarteStreckeKlassen:  []string{"zug", "sbahn"},
			KarteStreckeAb:       10000,
			KarteStreckeUmweg:    130,
			KarteStreckenBisZoom: 7,
			KarteHaltMaxFahrten:  300,
			KarteStreckenDatei:   "/gleise/strecken.json.gz",
			KarteStrassenDatei:   "/gleise/strassen/strassen.json.gz",
			KarteGleiseAbZoom:    []int{12, 9},
			KarteFahrzeugeTakt:   Dauer(30 * time.Second),
			// ganz Deutschland nur Fern- und Regionalzüge, ab Zoom 8 alle Bahnen und Fähren, ab Zoom 11 auch Busse
			KarteFahrzeugeStufen: []string{"0|5|zug", "8|8|zug,sbahn,stadtbahn,faehre", "11|10|alle"},
			KarteFahrzeugeRuhe:   Dauer(2 * time.Minute),
			KarteStehtAb:         Dauer(3 * time.Minute),
			KarteSucheAnzahl:     6,
			KarteFahrzeugeMB:     64,
			KarteGleisePruefen:   Dauer(time.Minute),
			LinienOhneGleis:      true,
			KarteLadeLeisteAb:    Dauer(200 * time.Millisecond),
			KarteLadeHinweisAb:   Dauer(3 * time.Second),
			NinaURL:              ninaAPI,
			NinaQuellen:          []string{"mowas", "dwd", "lhp", "police"},
			NinaAbstand:          Dauer(5 * time.Minute),
			NinaMax:              300,
			BaustellenDienste:    []string{"roadworks", "closure", "warning"},
			BaustellenLinienAb:   9,
		},
		Gleise: Gleise{
			Aktiv: true,
			// Geofabrik: täglich neu, rund 4,9 GB; Daten © OpenStreetMap-Mitwirkende, ODbL
			// Nachbarländer für Züge ins Ausland (Bericht 07.10.2026: Tschechien, Polen, Österreich, Schweiz, Italien,
			// Niederlande, Frankreich, Belgien, Dänemark); zusammen rund 19 GB
			OSMURLs: []string{
				"https://download.geofabrik.de/europe/germany-latest.osm.pbf",
				"https://download.geofabrik.de/europe/austria-latest.osm.pbf",
				"https://download.geofabrik.de/europe/switzerland-latest.osm.pbf",
				"https://download.geofabrik.de/europe/czech-republic-latest.osm.pbf",
				"https://download.geofabrik.de/europe/poland-latest.osm.pbf",
				"https://download.geofabrik.de/europe/netherlands-latest.osm.pbf",
				"https://download.geofabrik.de/europe/belgium-latest.osm.pbf",
				"https://download.geofabrik.de/europe/luxembourg-latest.osm.pbf",
				"https://download.geofabrik.de/europe/denmark-latest.osm.pbf",
				"https://download.geofabrik.de/europe/france-latest.osm.pbf",
				"https://download.geofabrik.de/europe/italy-latest.osm.pbf",
			},
			Pfad:        "/daten/gleise",
			Datei:       "strecken.json.gz",
			NetzDatei:   "gleisnetz.gob.zst",
			OSMAlter:    Dauer(7 * 24 * time.Hour),
			Takt:        Dauer(6 * time.Hour),
			Zeitlimit:   Dauer(2 * time.Hour),
			Schluessel:  "railway",
			Arten:       []string{"rail", "light_rail", "subway", "tram", "narrow_gauge", "funicular"},
			OhneService: []string{"yard", "siding", "spur"},
			Klassen:     []string{"zug", "sbahn", "stadtbahn"},
			Fang:        250,
			Kandidaten:  6,
			Umweg:       150,
			FangGewicht: 2,
			Toleranzen:  []int{1, 100, 500}, // feinste Stufe 1 m: Fahrzeuge bleiben bis Zoom 17 auf dem Gleis
			Kerne:       2,
			Bericht:     "ohne_strecke.csv",
			// Straßenbahnlinien prüfen: DELFI führt etwa Busse der VLP Ludwigslust-Parchim auch als Straßenbahn
			PruefeTypen:   []int{0, 900, 901, 902, 903, 904, 905, 906},
			PruefeArten:   []string{"tram", "light_rail", "subway", "rail", "narrow_gauge", "funicular"},
			PruefeAbstand: 300,
			PruefeAnteil:  50,
			ErsatzTyp:     3,
			// Standseilbahnen führt DELFI teils als Straßenbahn (Künzelsauer Bergbahn)
			TypJeArt:     []string{"funicular|7"},
			BerichtSuche: 2000,
		},
		// Busse auf dem Straßennetz von OpenStreetMap, dort wo der Fahrplan keinen genauen Verlauf hat. Nur der Auszug
		// Deutschland (rund 4 GB); das Netz ist viel größer als das Gleisnetz, der Dienst hat eigenen Speicher
		Strassen: Gleise{
			Aktiv:      true,
			Schluessel: "highway",
			OSMURLs:    []string{"https://download.geofabrik.de/europe/germany-latest.osm.pbf"},
			Pfad:       "/daten/gleise/strassen",
			Datei:      "strassen.json.gz",
			NetzDatei:  "strassennetz.gob.zst",
			OSMAlter:   Dauer(28 * 24 * time.Hour),
			Takt:       Dauer(6 * time.Hour),
			Zeitlimit:  Dauer(2 * time.Hour),
			Arten: []string{"motorway", "motorway_link", "trunk", "trunk_link", "primary", "primary_link", "secondary", "secondary_link",
				"tertiary", "tertiary_link", "unclassified", "residential", "living_street", "service", "road", "busway", "bus_guideway"},
			OhneService: []string{"parking_aisle", "driveway", "drive-through", "emergency_access"},
			Klassen:     []string{"bus"},
			Fang:        60,
			Kandidaten:  4,
			Umweg:       300,
			FangGewicht: 2,
			Toleranzen:  []int{1, 30}, // feinste Stufe 1 m: Busse bleiben bis Zoom 17 auf der Straße
			Kerne:       4,
			Bericht:     "ohne_strecke.csv",
		},
		Editor: Editor{
			Aktiv:                    true,
			Schreibtakt:              Dauer(5 * time.Minute),
			ClickHouseBenutzer:       "editor",
			MaxDauer:                 Dauer(20 * time.Second),
			MaxSpeicher:              2 << 30,
			Gleichzeitig:             4,
			Zwischenspeicher:         Dauer(10 * time.Minute),
			ZwischenspeicherFest:     Dauer(24 * time.Hour),
			ZwischenspeicherNachlauf: Dauer(6 * time.Hour),
			ZwischenspeicherMaxMB:    512,
			MaxZeitraumTage:          366,
			MaxZeilen:                5000,
			MaxVorschlaege:           50,
			SucheMaxWoerter:          5,
			AehnlichAnzahl:           5,
			AehnlichAbstand:          0.5,
			SucheVorrang:             "Hbf|Hauptbahnhof",
			SucheVorrangVorsatz:      `S\+U |S |U `,
			// kleinere Städte: Hauptbahnhof heißt „Wismar Bahnhof“; dazu verbreitete Kurzformen großer Städte
			SucheGleich: []string{"Hbf|Hauptbahnhof|Bahnhof", "Bf|Bahnhof", "Str.|Straße", "Kölle|Köln", "FFM|Frankfurt am Main", "HH|Hamburg",
				"MUC|München", "Ddorf|Düsseldorf", "KA|Karlsruhe"},
			Zeitzone:             "Europe/Berlin",
			MusterVerkehrsmittel: []string{"zug", "sbahn"},
			MusterSchwelle:       Dauer(time.Minute),
			MusterAnzahl:         12,
			PufferProzent:        80,
			Mindestfahrten:       200,
			ToleranzVorgabe:      Dauer(5 * time.Minute),
			Tageszeiten:          []string{"Nacht|0-5", "Früh|5-7", "Berufsverkehr morgens|7-9", "Vormittag|9-12", "Mittag|12-15", "Berufsverkehr abends|15-19", "Abend|19-24"},
			// Quelle: Wikipedia-Artikel der Verbünde (Abschnitt Verbundgebiet), abgerufen 12. und 14.10.2026; HVV nur im festen Kern,
			// VBB und saarVV über ihre Länder, MVV mit den Beitritten bis 1.1.2026. VVO ohne den Landkreis Bautzen und MDV ohne Anhalt-Bitterfeld,
			// weil dort nur ein Teil dazugehört. Ein Kreis gehört zum ersten Verbund, der ihn nennt. Die Kreise ohne Verbundtarif stehen am Ende
			// in Sammelgruppen je Land (MV, ST, TH, BY, NI).
			Verbuende: []string{
				"VBB|Verkehrsverbund Berlin-Brandenburg|Kreisfreie Stadt Berlin;Kreisfreie Stadt Brandenburg an der Havel;Kreisfreie Stadt Cottbus;Kreisfreie Stadt Frankfurt;Kreisfreie Stadt Potsdam;Landkreis Barnim;Landkreis Dahme-Spreewald;Landkreis Elbe-Elster;Landkreis Havelland;Landkreis Märkisch-Oderland;Landkreis Oberhavel;Landkreis Oberspreewald-Lausitz;Landkreis Oder-Spree;Landkreis Ostprignitz-Ruppin;Landkreis Potsdam-Mittelmark;Landkreis Prignitz;Landkreis Spree-Neiße;Landkreis Teltow-Fläming;Landkreis Uckermark",
				"saarVV|Saarländischer Verkehrsverbund|Landkreis Merzig-Wadern;Landkreis Neunkirchen;Landkreis Regionalverband Saarbrücken;Landkreis Saarlouis;Landkreis Saarpfalz-Kreis;Landkreis St. Wendel",
				"VRS|Verkehrsverbund Rhein-Sieg|Kreisfreie Stadt Köln;Kreisfreie Stadt Bonn;Kreisfreie Stadt Leverkusen;Kreis Rhein-Sieg-Kreis;Kreis Rhein-Erft-Kreis;Kreis Rheinisch-Bergischer Kreis;Kreis Oberbergischer Kreis;Kreis Euskirchen",
				"VVS|Verkehrs- und Tarifverbund Stuttgart|Stadtkreis Stuttgart;Landkreis Böblingen;Landkreis Esslingen;Landkreis Ludwigsburg;Landkreis Rems-Murr-Kreis;Landkreis Göppingen",
				"VGN|Verkehrsverbund Großraum Nürnberg|Kreisfreie Stadt Amberg;Kreisfreie Stadt Ansbach;Kreisfreie Stadt Coburg;Kreisfreie Stadt Bamberg;Kreisfreie Stadt Bayreuth;Kreisfreie Stadt Erlangen;Kreisfreie Stadt Fürth;Kreisfreie Stadt Hof;Kreisfreie Stadt Nürnberg;Kreisfreie Stadt Schwabach;Kreisfreie Stadt Weiden i.d.OPf.;Landkreis Amberg-Sulzbach;Landkreis Ansbach;Landkreis Bamberg;Landkreis Bayreuth;Landkreis Coburg;Landkreis Erlangen-Höchstadt;Landkreis Donau-Ries;Landkreis Forchheim;Landkreis Fürth;Landkreis Haßberge;Landkreis Hof;Landkreis Kitzingen;Landkreis Kronach;Landkreis Kulmbach;Landkreis Lichtenfels;Landkreis Neumarkt i.d.OPf.;Landkreis Neustadt a.d.Aisch-Bad Windsheim;Landkreis Neustadt a.d.Waldnaab;Landkreis Nürnberger Land;Landkreis Roth;Landkreis Tirschenreuth;Landkreis Weißenburg-Gunzenhausen;Landkreis Wunsiedel i.Fichtelgebirge",
				"VBN|Verkehrsverbund Bremen/Niedersachsen|Kreisfreie Stadt Bremen;Kreisfreie Stadt Bremerhaven;Kreisfreie Stadt Delmenhorst;Kreisfreie Stadt Oldenburg;Landkreis Ammerland;Landkreis Diepholz;Landkreis Oldenburg;Landkreis Osterholz;Landkreis Verden;Landkreis Wesermarsch",
				"VMT|Verkehrsverbund Mittelthüringen|Kreisfreie Stadt Erfurt;Kreisfreie Stadt Weimar;Kreisfreie Stadt Jena;Kreisfreie Stadt Gera;Landkreis Gotha;Landkreis Weimarer Land;Landkreis Saale-Holzland-Kreis;Landkreis Saale-Orla-Kreis;Landkreis Saalfeld-Rudolstadt",
				"VMS|Verkehrsverbund Mittelsachsen|Kreisfreie Stadt Chemnitz;Landkreis Erzgebirgskreis;Landkreis Zwickau;Landkreis Mittelsachsen",
				"KVV|Karlsruher Verkehrsverbund|Landkreis Germersheim;Landkreis Karlsruhe;Landkreis Rastatt;Landkreis Südliche Weinstraße;Landkreis Enzkreis;Stadtkreis Baden-Baden;Stadtkreis Karlsruhe;Stadtkreis Pforzheim;Kreisfreie Stadt Landau in der Pfalz",
				"HVV|Hamburger Verkehrsverbund|Kreisfreie Stadt Hamburg;Kreis Pinneberg;Kreis Segeberg;Kreis Stormarn;Kreis Herzogtum Lauenburg;Landkreis Harburg;Landkreis Stade;Landkreis Lüneburg",
				"MVV|Münchner Verkehrs- und Tarifverbund|Kreisfreie Stadt München;Landkreis München;Landkreis Dachau;Landkreis Ebersberg;Landkreis Erding;Landkreis Freising;Landkreis Fürstenfeldbruck;Landkreis Starnberg;Kreisfreie Stadt Rosenheim;Landkreis Rosenheim;Landkreis Bad Tölz-Wolfratshausen;Landkreis Miesbach;Landkreis Landsberg am Lech;Landkreis Weilheim-Schongau;Landkreis Garmisch-Partenkirchen;Landkreis Landshut;Kreisfreie Stadt Landshut;Landkreis Mühldorf a.Inn",
				"VRN|Verkehrsverbund Rhein-Neckar|Stadtkreis Mannheim;Stadtkreis Heidelberg;Kreisfreie Stadt Frankenthal;Kreisfreie Stadt Kaiserslautern;Kreisfreie Stadt Ludwigshafen am Rhein;Kreisfreie Stadt Neustadt an der Weinstraße;Kreisfreie Stadt Pirmasens;Kreisfreie Stadt Speyer;Kreisfreie Stadt Worms;Kreisfreie Stadt Zweibrücken;Landkreis Alzey-Worms;Landkreis Bad Dürkheim;Landkreis Bergstraße;Landkreis Donnersbergkreis;Landkreis Kaiserslautern;Landkreis Kusel;Landkreis Rhein-Neckar-Kreis;Landkreis Rhein-Pfalz-Kreis;Landkreis Südwestpfalz;Landkreis Neckar-Odenwald-Kreis;Landkreis Main-Tauber-Kreis",
				"VRM|Verkehrsverbund Rhein-Mosel|Kreisfreie Stadt Koblenz;Landkreis Ahrweiler;Landkreis Altenkirchen;Landkreis Cochem-Zell;Landkreis Mayen-Koblenz;Landkreis Neuwied;Landkreis Rhein-Hunsrück-Kreis;Landkreis Rhein-Lahn-Kreis;Landkreis Westerwaldkreis",
				"RNN|Rhein-Nahe-Nahverkehrsverbund|Landkreis Bad Kreuznach;Landkreis Birkenfeld;Landkreis Mainz-Bingen",
				"VRT|Verkehrsverbund Region Trier|Kreisfreie Stadt Trier;Landkreis Bernkastel-Wittlich;Landkreis Eifelkreis Bitburg-Prüm;Landkreis Trier-Saarburg;Landkreis Vulkaneifel",
				"WT|Westfalentarif|Kreis Borken;Kreis Coesfeld;Kreis Gütersloh;Kreis Herford;Kreis Hochsauerlandkreis;Kreis Höxter;Kreis Lippe;Kreis Minden-Lübbecke;Kreis Märkischer Kreis;Kreis Olpe;Kreis Paderborn;Kreis Siegen-Wittgenstein;Kreis Soest;Kreis Steinfurt;Kreis Unna;Kreis Warendorf;Kreisfreie Stadt Bielefeld;Kreisfreie Stadt Hamm;Kreisfreie Stadt Münster",
				"NAH.SH|Nahverkehrsverbund Schleswig-Holstein|Kreis Dithmarschen;Kreis Nordfriesland;Kreis Ostholstein;Kreis Plön;Kreis Rendsburg-Eckernförde;Kreis Schleswig-Flensburg;Kreis Steinburg;Kreisfreie Stadt Flensburg;Kreisfreie Stadt Kiel;Kreisfreie Stadt Lübeck;Kreisfreie Stadt Neumünster",
				"GVH|Großraum-Verkehr Hannover|Landkreis Region Hannover",
				"VRB|Verkehrsverbund Region Braunschweig|Kreisfreie Stadt Braunschweig;Kreisfreie Stadt Salzgitter;Kreisfreie Stadt Wolfsburg;Landkreis Gifhorn;Landkreis Goslar;Landkreis Helmstedt;Landkreis Peine;Landkreis Wolfenbüttel",
				"VSN|Verkehrsverbund Süd-Niedersachsen|Landkreis Göttingen;Landkreis Northeim;Landkreis Holzminden",
				"ROSA|ROSA Tarifverbund|Landkreis Hildesheim",
				"VNN|Verkehrsgemeinschaft Nordost-Niedersachsen|Landkreis Cuxhaven;Landkreis Lüchow-Dannenberg;Landkreis Rotenburg;Landkreis Heidekreis;Landkreis Uelzen",
				"VEJ|Verkehrsverbund Ems-Jade|Kreisfreie Stadt Emden;Kreisfreie Stadt Wilhelmshaven;Landkreis Aurich;Landkreis Friesland;Landkreis Leer;Landkreis Wittmund",
				"VOS|Verkehrsgemeinschaft Osnabrück|Kreisfreie Stadt Osnabrück;Landkreis Osnabrück",
				"VGB|Verkehrsgemeinschaft Grafschaft Bentheim|Landkreis Grafschaft Bentheim",
				"VGE|Verkehrsgemeinschaften im Emsland (Emsland-Süd und Mitte/Nord)|Landkreis Emsland",
				"VGC|Verkehrsgemeinschaft Landkreis Cloppenburg|Landkreis Cloppenburg",
				"VGV|Verkehrsgemeinschaft Landkreis Vechta|Landkreis Vechta",
				"VLN|Verkehrsservice Landkreis Nienburg|Landkreis Nienburg",
				"VLS|Verkehrsgemeinschaft Landkreis Schaumburg|Landkreis Schaumburg",
				"die Öffis|Öffentlicher Nahverkehr in Hameln-Pyrmont|Landkreis Hameln-Pyrmont",
				"VGW|Verkehrsgemeinschaft Wartburgregion|Landkreis Wartburgkreis",
				"VGLG|Verkehrsgemeinschaft des Landkreises Greiz|Landkreis Greiz",
				"VVW|Verkehrsverbund Warnow|Kreisfreie Stadt Rostock;Landkreis Rostock",
				"VVV|Verkehrsverbund Vogtland|Landkreis Vogtlandkreis",
				"ZVON|Verkehrsverbund Oberlausitz-Niederschlesien|Landkreis Görlitz;Landkreis Bautzen",
				"marego|Magdeburger Regionalverkehrsverbund|Kreisfreie Stadt Magdeburg;Landkreis Börde;Landkreis Jerichower Land;Landkreis Salzlandkreis",
				"VTO|Verkehrs- und Tarifgemeinschaft Ostharz|Landkreis Harz",
				"bodo|Bodensee-Oberschwaben Verkehrsverbund|Landkreis Bodenseekreis;Landkreis Ravensburg;Landkreis Lindau",
				"DING|Donau-Iller-Nahverkehrsverbund|Stadtkreis Ulm;Landkreis Alb-Donau-Kreis;Landkreis Biberach;Landkreis Neu-Ulm",
				"HNV|Heilbronner Hohenloher Haller Nahverkehr|Stadtkreis Heilbronn;Landkreis Heilbronn;Landkreis Hohenlohekreis",
				"KVSH|KreisVerkehr Schwäbisch Hall|Landkreis Schwäbisch Hall",
				"naldo|Verkehrsverbund Neckar-Alb-Donau|Landkreis Reutlingen;Landkreis Tübingen;Landkreis Sigmaringen;Landkreis Zollernalbkreis",
				"move|Verkehrsverbund Schwarzwald-Baar-Heuberg|Landkreis Rottweil;Landkreis Tuttlingen;Landkreis Schwarzwald-Baar-Kreis",
				"RVF|Regio-Verkehrsverbund Freiburg|Stadtkreis Freiburg im Breisgau;Landkreis Breisgau-Hochschwarzwald;Landkreis Emmendingen",
				"RVL|Regio Verkehrsverbund Lörrach|Landkreis Lörrach",
				"TGO|Tarifverbund Ortenau|Landkreis Ortenaukreis",
				"OAM|OstalbMobil|Landkreis Ostalbkreis",
				"HTV|Heidenheimer Tarifverbund|Landkreis Heidenheim",
				"VHB|Verkehrsverbund Hegau-Bodensee|Landkreis Konstanz",
				"WTV|Waldshuter Tarifverbund|Landkreis Waldshut",
				"VGC|Verkehrsgesellschaft Bäderkreis Calw|Landkreis Calw",
				"VGF|Verkehrs-Gemeinschaft Landkreis Freudenstadt|Landkreis Freudenstadt",
				"AVV|Augsburger Verkehrs- und Tarifverbund|Kreisfreie Stadt Augsburg;Landkreis Augsburg;Landkreis Aichach-Friedberg",
				"NVM|Nahverkehr Mainfranken|Kreisfreie Stadt Würzburg;Landkreis Würzburg;Kreisfreie Stadt Schweinfurt;Landkreis Schweinfurt;Landkreis Bad Kissingen;Landkreis Main-Spessart;Landkreis Rhön-Grabfeld",
				"VAB|Verkehrsgemeinschaft am Bayerischen Untermain|Kreisfreie Stadt Aschaffenburg;Landkreis Aschaffenburg;Landkreis Miltenberg",
				"RVV|Regensburger Verkehrsverbund|Kreisfreie Stadt Regensburg;Landkreis Regensburg",
				"VDW|Verbundtarif DonauWald|Landkreis Deggendorf;Landkreis Freyung-Grafenau;Landkreis Passau;Landkreis Regen",
				"VGI|Verkehrsverbund Großraum Ingolstadt|Kreisfreie Stadt Ingolstadt;Landkreis Eichstätt;Landkreis Neuburg-Schrobenhausen;Landkreis Pfaffenhofen a.d.Ilm",
				"mona|Mona Allgäu|Kreisfreie Stadt Kempten;Landkreis Oberallgäu",
				"OVG|Ostallgäuer Verkehrsgemeinschaft|Kreisfreie Stadt Kaufbeuren;Landkreis Ostallgäu",
				"VVM|Verkehrsverbund Mittelschwaben|Kreisfreie Stadt Memmingen;Landkreis Günzburg;Landkreis Unterallgäu",
				"TON|Tarif Oberpfalz Nord|Landkreis Schwandorf",
				"VLC|Verkehrsgemeinschaft Landkreis Cham|Landkreis Cham",
				"VGAÖ|Verkehrsgemeinschaft Altötting|Landkreis Altötting",
				"VLK|Verkehrsgemeinschaft Landkreis Kelheim|Landkreis Kelheim",
				"VSL|Verkehrsgemeinschaft Straubinger Land|Landkreis Straubing-Bogen",
				"VGRI|Verkehrsgemeinschaft Rottal-Inn|Landkreis Rottal-Inn",
				"VDL|Verkehrsgemeinschaft Dingolfing-Landau|Landkreis Dingolfing-Landau",
				"MV|Übrige Kreise in Mecklenburg-Vorpommern|Landkreis Ludwigslust-Parchim;Landkreis Nordwestmecklenburg;Landkreis Mecklenburgische Seenplatte;Landkreis Vorpommern-Greifswald;Landkreis Vorpommern-Rügen;Kreisfreie Stadt Schwerin",
				"ST|Übrige Kreise in Sachsen-Anhalt|Landkreis Altmarkkreis Salzwedel;Landkreis Stendal;Landkreis Anhalt-Bitterfeld;Landkreis Wittenberg;Kreisfreie Stadt Dessau-Roßlau;Landkreis Mansfeld-Südharz",
				"TH|Übrige Kreise in Thüringen|Landkreis Eichsfeld;Landkreis Unstrut-Hainich-Kreis;Landkreis Schmalkalden-Meiningen;Landkreis Ilm-Kreis;Landkreis Hildburghausen;Landkreis Sonneberg;Kreisfreie Stadt Suhl;Landkreis Nordhausen;Landkreis Kyffhäuserkreis;Landkreis Sömmerda",
				"BY|Übrige Kreise in Bayern|Landkreis Traunstein;Landkreis Berchtesgadener Land;Landkreis Dillingen a.d.Donau;Kreisfreie Stadt Passau;Kreisfreie Stadt Straubing",
				"NI|Übrige Kreise in Niedersachsen|Landkreis Celle",
				"RMV|Rhein-Main-Verkehrsverbund|Kreisfreie Stadt Frankfurt am Main;Kreisfreie Stadt Wiesbaden;Kreisfreie Stadt Darmstadt;Kreisfreie Stadt Offenbach am Main;Kreisfreie Stadt Mainz;Landkreis Main-Taunus-Kreis;Landkreis Hochtaunuskreis;Landkreis Rheingau-Taunus-Kreis;Landkreis Lahn-Dill-Kreis;Landkreis Marburg-Biedenkopf;Landkreis Gießen;Landkreis Vogelsbergkreis;Landkreis Fulda;Landkreis Main-Kinzig-Kreis;Landkreis Wetteraukreis;Landkreis Offenbach;Landkreis Darmstadt-Dieburg;Landkreis Limburg-Weilburg;Landkreis Odenwaldkreis;Landkreis Groß-Gerau",
				"VRR|Verkehrsverbund Rhein-Ruhr|Kreisfreie Stadt Bochum;Kreisfreie Stadt Bottrop;Kreisfreie Stadt Dortmund;Kreisfreie Stadt Duisburg;Kreisfreie Stadt Düsseldorf;Kreisfreie Stadt Essen;Kreisfreie Stadt Gelsenkirchen;Kreisfreie Stadt Hagen;Kreisfreie Stadt Herne;Kreisfreie Stadt Krefeld;Kreisfreie Stadt Mönchengladbach;Kreisfreie Stadt Mülheim an der Ruhr;Kreisfreie Stadt Oberhausen;Kreisfreie Stadt Remscheid;Kreisfreie Stadt Solingen;Kreisfreie Stadt Wuppertal;Kreis Ennepe-Ruhr-Kreis;Kreis Kleve;Kreis Mettmann;Kreis Recklinghausen;Kreis Rhein-Kreis Neuss;Kreis Viersen;Kreis Wesel",
				"NVV|Nordhessischer Verkehrsverbund|Kreisfreie Stadt Kassel;Landkreis Kassel;Landkreis Hersfeld-Rotenburg;Landkreis Waldeck-Frankenberg;Landkreis Schwalm-Eder-Kreis;Landkreis Werra-Meißner-Kreis",
				"AVV|Aachener Verkehrsverbund|Kreis Städteregion Aachen;Kreis Düren;Kreis Heinsberg",
				"VVO|Verkehrsverbund Oberelbe|Kreisfreie Stadt Dresden;Landkreis Meißen;Landkreis Sächsische Schweiz-Osterzgebirge",
				"MDV|Mitteldeutscher Verkehrsverbund|Kreisfreie Stadt Leipzig;Kreisfreie Stadt Halle;Landkreis Leipzig;Landkreis Nordsachsen;Landkreis Altenburger Land;Landkreis Burgenlandkreis;Landkreis Saalekreis",
			},
			// Belegt durch gleiche Fahrten unter beiden Namen (24.12.2026) oder durch das Netz der Linien
			BetreiberNamen: []string{"Nordwestmecklenburg|nahbus Nordwestmecklenburg", "NAHBUS GmbH|nahbus Nordwestmecklenburg", "Stadtbahn|SSB Stadtbahn", "Bus (SSB)|SSB Bus",
				"ODEG Ostdeutsche Eisenbahn GmbH|Ostdeutsche Eisenbahn GmbH", "AKMasten|Autokraft Kiel GmbH", "KVG_HVV|KVG Stade GmbH & Co. KG",
				"BRS Busverkehr Ruhr-Sieg GmbH|Busverkehr Ruhr-Sieg", "RBO-Bus|RBO-Busverkehr", "Harzer Schmalspurbahn|Harzer Schmalspurbahnen",
				"Lokale Nahverkehrsgesellschaft Fulda mbH|LNG Fulda", "Weser-Ems-Bus Auftragnehmerleistung von Wilmering|Bus Wilmering", "Busübernahme OVPS|OVPS",
				"VGBreitenbach|Verkehrsgesellschaft Breitenbach", "Schwebebahn|Wuppertaler Stadtwerke", "STRASSENBAHN|Stadtwerke Augsburg", "OMNIBUS|Stadtwerke Augsburg", "CD|České dráhy"},
			BetreiberUnbekannt: []string{`(Omni|Express)?bus`, `Stra(ß|ss)e`, `Linienverkehr`, `Bahnersatzverkehr`, `Regionalbuslinien`, `Nahreisezug`,
				`Anrufsammeltaxi|AST|Ruftaxi|Taxiverkehre`, `Kein Bereich`, `Bus \((Region|Stadtverkehr)\)`, `Bus (Region|Sonstige) .*`, `VRE24 .*`, `PVU-.*`,
				`Private nicht im .*`, `restliches .*`, `MEW Auftragnehmerleistungen`, `POB Vnetz .*`, `.*Fahrplan 20\d\d.*`, `.*Linien?b(ü|ue)ndel.*`, `Bündel [\d ]+`,
				`GT(Nord|Süd|Stadt).*`, `Lippe`, `(Buende|Herford|Lübbecke|Minden|Löhne/Oey) [A-Z]`, `LB \d.*`, `Linien [\d -]+`, `DivVgl.*`,
				`Bad Salzuflen|Bergisch Gladbach|Detmold|Emmendingen|Euskirchen|Forchheim|Freudenstadt|Haßberge|Koenigsbrunn|Lemgo|Lörrach|Meckenheim|Müllheim|Offenburg|Vorderpfalz|Weissenburg|Wermelskirchen|Westpfalz`},
			LinienMax:         3000,
			ListenDimensionen: []string{"linie", "betreiber"},
			// Kürzel der großen Stadtbetriebe; die Werte sind die Namen im DELFI-Fahrplan (geprüft am 13.10.2026),
			// viele Betriebe stehen dort je Verkehrsmittel einzeln
			SuchKuerzel: []string{
				"betreiber|BVG|Berliner Verkehrsbetriebe",
				"betreiber|MVG|Bus München;Straßenbahn München;U-Bahn München;NachtBus München;NachtTram München",
				"betreiber|KVB|Kölner VB",
				"betreiber|SSB|SSB Stadtbahn;SSB Bus",
				"betreiber|VAG|Bus Nürnberg;Tram Nürnberg;U-Bahn Nürnberg;VAG - Stadtbahn;VAG - BUS",
				"betreiber|VGF|Stadtwerke Verkehrsgesellschaft Frankfurt",
				"betreiber|HHA|Hochbahn Bus;Hochbahn U-Bahn",
				"betreiber|LVB|Leipziger Verkehrsbetriebe",
				"betreiber|BSAG|Bremer Straßenbahn AG",
				"betreiber|ASEAG|Aachener Straßenbahn- und Energieversorgungs-AG",
				"betreiber|Ruhrbahn|Essener Verkehrs AG, Omnibus;Essener Verkehrs AG, Straßenbahn;Essener Verkehrs AG, U-Bahn;Mülheimer Verkehrsgesellschaft",
				"betreiber|DSW21|Dortmunder Stadtwerke Bus;Dortmunder Stadtwerke U-Bahn;Dortmunder Stadtwerke Hochbahn",
				"betreiber|EVAG|Erfurter Verkehrsbetriebe AG",
				"betreiber|MVB|Magdeburger Verkehrsbetriebe",
				"betreiber|HAVAG|Hallesche Verkehrs-AG",
				"betreiber|RSAG|Rostocker Straßenbahn AG",
				"betreiber|ViP|Verkehrsbetrieb Potsdam GmbH",
				"betreiber|WSW|Wuppertaler Stadtwerke",
				"betreiber|SWB|Stadtwerke Bonn",
				"betreiber|BSVG|Braunschweiger Verkehrs-GmbH",
				"betreiber|Uestra|üstra Hannoversche Verkehrsbetriebe AG",
			},
			MaxDimensionen:      5,
			Verspaetungsklassen: []int{2, 5, 10, 15, 30, 60},
			Vorlaufklassen:      []int{5, 15, 30, 60, 120},
			GrenzenURL:          "https://sgx.geodatenzentrum.de/wfs_vg2500?SERVICE=WFS&VERSION=2.0.0&REQUEST=GetFeature&TYPENAMES=vg2500:vg2500_lan&OUTPUTFORMAT=application/json&SRSNAME=EPSG:4326",
			// BKG VG250 Gemeinden (rund 40 MB, 10 949 Gemeinden) und VG1000 Kreise (rund 4 MB), dl-de/by-2-0
			GemeindeNamen:    []string{"12053000|Frankfurt (Oder)"},
			GemeindenURL:     "https://sgx.geodatenzentrum.de/wfs_vg250?SERVICE=WFS&VERSION=2.0.0&REQUEST=GetFeature&TYPENAMES=vg250:vg250_gem&OUTPUTFORMAT=application/json&SRSNAME=EPSG:4326",
			KreiseURL:        "https://sgx.geodatenzentrum.de/wfs_vg1000?SERVICE=WFS&VERSION=2.0.0&REQUEST=GetFeature&TYPENAMES=vg1000:vg1000_krs&OUTPUTFORMAT=application/json&SRSNAME=EPSG:4326",
			GrenzenZeitlimit: Dauer(3 * time.Minute),
			GrenzenVersuche:  3,
			GrenzenPause:     Dauer(time.Minute),
			// OpenHolidays API (openholidaysapi.org), frei ohne Schlüssel; je Jahr ein Abruf
			FeiertageURL:        "https://openholidaysapi.org/PublicHolidays?countryIsoCode=DE&languageIsoCode=DE&validFrom={von}&validTo={bis}",
			FerienURL:           "https://openholidaysapi.org/SchoolHolidays?countryIsoCode=DE&languageIsoCode=DE&validFrom={von}&validTo={bis}",
			KalenderZeitlimit:   Dauer(30 * time.Second),
			KalenderPause:       Dauer(time.Hour),
			WetterQuellen:       []string{"dwd_warnungen"},
			WetterDringlichkeit: []string{"Immediate"},
			WetterVorlauf:       Dauer(72 * time.Hour),
			SchreibStapel:       100000,
			VorlaufSchwelle:     Dauer(time.Minute),
			NachholenJeRunde:    1,
			NeuSchreibenMaxTage: 31,
			AbTag:               "2026-10-06",
			FaktenSchreiben:     true,
			ErkundenTage:        7,
			ErkundenDimensionen: []string{"gattung", "bereich", "bundesland", "landkreis", "gemeinde", "betreiber", "linie", "bahnhof",
				"tageszeit", "wochentag", "tagesart", "wetter", "echtzeitquelle"},
			ListeAnzahl:             8,
			ListeMax:                200,
			VerlaufStundenTage:      3,
			KarteMaxBahnhoefe:       5000,
			OrteAnzahl:              400,
			LinienverlaufRichtungen: 2,
			ZugTage:                 28,
			LinienverlaufMinFahrten: 3,
			ZusammenhangMinHalte:    1000,
			WocheMinHalte:           500,
			ZahlenFruehMin:          30,
			ZahlenTage:              60,
			ZahlenKlassenMin:        []int{15, 30, 60},
			ZahlenStreckeStufenKm:   []int{5, 20, 50, 150},
			ZahlenSpitzeMaxMin:      600, // 10 h; DELFI meldet vereinzelt Tage Verspätung
			ZahlenDauerStunden:      []int{1, 6, 24, 72},
			ZahlenBahnhoefe:         12,
			NetzMaxHalte:            3000,
			NetzMaxKanten:           6000,
			NetzMaxPlanzeilen:       200_000,
			NetzMaxVerlaeufe:        500,
			NetzNamenTage:           7,
			NetzUmwegProzent:        160,
			NetzGleisSucheMax:       20000,
			NetzGleisStufe:          0,
			NetzVerlaufToleranzM:    5,
			NetzFahrplan:            "delfi_original_gtfs",
			NetzLaufwegDimensionen:  []string{"linie", "zugnummer"},
			PivotDimensionen: []string{"tag", "monat", "kalenderwoche", "wochentag", "werktag", "tagesart", "feiertag", "ferien", "wetter", "wetter_ereignis", "stunde", "tageszeit", "uhrzeit",
				"gattung", "bereich", "verkehrsmittel", "bundesland", "landkreis", "gemeinde", "betreiber", "linie", "zugnummer", "richtung", "bahnhof",
				"lage", "status", "verspaetungsklasse", "vorlaufklasse", "echtzeit", "echtzeitquelle"},
			PivotMaxZeilen:           200_000,
			ParallelJeAnfrage:        4,
			Warten:                   Dauer(10 * time.Second),
			Verdichten:               true,
			VerdichtenZusammenfassen: 2,
			PerspectiveURL:           "https://cdn.jsdelivr.net/npm/@perspective-dev/{paket}@5.5.1",

			AnsichtGutAb:                   92,
			AnsichtMittelAb:                85,
			AnsichtMinHalteStunde:          2000,
			AnsichtMinHalteAuswahl:         8, // ein Bahnhof hat 10 bis 20 Ankünfte je Stunde; editor.mindestfahrten (200) gilt für Erkunden
			AnsichtStundenVon:              6,
			AnsichtStundenBis:              22,
			AnsichtUmsteigeMuster:          "Hbf|Hauptbahnhof",
			AnsichtHeuteAbStunde:           12,
			AnsichtLageStunde:              8,
			AnsichtZahlenTabellen:          8,
			AnsichtName:                    "oepnv.net",
			SeoAdresse:                     "https://oepnv.net",
			SeoTitel:                       "Bus und Bahn in Deutschland, Fahrt für Fahrt in Daten",
			SeoBeschreibung:                "Lass die Daten sprechen: Jede Fahrt von Bus und Bahn in Deutschland, aufgezeichnet und ausgewertet. So zuverlässig fährt der öffentliche Verkehr, Tag für Tag und Ort für Ort.",
			QuellcodeURL:                   "https://github.com/oepnvnet/server",
			SeoMotto:                       "Lass die Daten sprechen.",
			TeilenTextMax:                  140,
			TeilenMaxLaenge:                4000,
			SitemapOrte:                    100,
			TeilenBilder:                   300,
			TeilenOrtDimensionen:           []string{"bahnhof", "gemeinde", "linie", "zugnummer"},
			AnsichtLadeProtokollAbMs:       400,
			AnsichtLadeProtokollNachlaufMs: 1200,
			AnsichtLadeFensterAbMs:         3000,
			AnsichtLadeFensterNachlaufMs:   800,
			AnsichtLadeFensterOhne:         []string{"/editor/werte", "/karte/namen"},
			AnsichtOrteStufen:              []string{"0:12", "6:30", "7:70", "8:150", "9:300", "10:400"},
			AnsichtOrteFaehnchenMax:        40,
			AnsichtOrteWelleMs:             2400,
			AnsichtOrteNeigung:             55,
			AnsichtOrteDrehung:             -12,
			AnsichtOrteSaeuleM:             3000,
			AnsichtOrteHoeheM:              2500,
			AnsichtPulsAbZoom:              10,
			AnsichtPulsZeitraffer:          60,
			AnsichtPulsAuffrischen:         Dauer(time.Minute),
			AnsichtPulsKuerzesterTakt:      Dauer(350 * time.Millisecond),
			AnsichtPulsStufen:              []int{2, 5},
			AnsichtPulsTakt:                []int{4, 12},
			// Terrain Tiles (Mapzen, AWS Open Data): frei, ohne Schlüssel, Terrarium-Kodierung, bis Zoom 15
			AnsichtGelaendeKacheln:      "https://s3.amazonaws.com/elevation-tiles-prod/terrarium/{z}/{x}/{y}.png",
			AnsichtGelaendeKodierung:    "terrarium",
			AnsichtGelaendeMaxZoom:      12,
			AnsichtGelaendeUeberhoehung: 1.5,
			AnsichtGelaendeSchummerung:  0.8,
			AnsichtGelaendeQuelle:       "Geländehöhen: Mapzen Terrain Tiles (AWS Open Data), u. a. SRTM und EU-DEM (Copernicus)",
			AnsichtOrteHinweis:          "fahrtenschreiber-3d-gesehen",
			AnsichtSucheDimensionen: []string{"bahnhof|Bahnhöfe|in", "gemeinde|Orte|in", "verbund|Verkehrsverbünde|im",
				"betreiber|Verkehrsunternehmen|bei", "landkreis|Kreise|in", "linie|Linien|auf der Linie", "zugnummer|Züge|mit"},
			AnsichtLinienBei: []string{"verbund", "betreiber", "landkreis", "bundesland", "gemeinde"},
			AnsichtListen: []string{"betreiber|Verkehrsunternehmen|Unternehmen|deutschland;verbund;landkreis;bundesland;gemeinde",
				"linie|Linien|Linie|verbund;betreiber;landkreis;bundesland;gemeinde"},
			AnsichtLinienSeite:             40,
			AnsichtAnlagenSeite:            50,
			AnsichtZahlenLiveMs:            3000,
			AnsichtZahlenAuffrischenS:      60,
			AnsichtTafelAuffrischenS:       60,
			AnsichtWaechterZeilen:          8,
			AnsichtStreckenMax:             10,
			AnsichtReiseVersuche:           5,
			AnsichtReisePauseMs:            2000,
			AnsichtReiseProtokollZeilen:    8,
			AnsichtZahlenFarben:            9,
			AnsichtZahlenTageBeschriftet:   14,
			AnsichtToleranzen:              []int{1, 2, 3, 5, 10, 15},
			AnsichtZeitraeume:              []int{7, 30},
			AnsichtWiederholen:             6,
			AnsichtWiederholenNach:         Dauer(8 * time.Second),
			AnsichtSucheTreffer:            5,
			AnsichtSucheVerzug:             Dauer(250 * time.Millisecond),
			AnsichtSucheMinZeichen:         2,
			AnsichtUrsachenAnzahl:          6,
			AnsichtStreckenAnzahl:          6,
			AnsichtMarkenAnzahl:            3,
			AnsichtOrtBahnhoefe:            300,
			AnsichtKarteRand:               48,
			AnsichtKarteMaxZoom:            12,
			AnsichtAbschnittMaxZoom:        13,
			AnsichtGleisSelten:             100,
			AnsichtLinieTage:               28,
			AnsichtLinieWochentage:         5,
			AnsichtLinieBahnhoefe:          3,
			AnsichtLinieMinHalte:           20,
			AnsichtVerbindungenAnzahl:      100,
			AnsichtHalteAnzahl:             60,
			AnsichtSucheZugMuster:          `(^|\s)\d+(\s|$)`,
			AnsichtVergleichVorgabe:        7,
			AnsichtVergleichAbstaende:      []int{1, 7},
			AnsichtVergleichSchritt:        5,
			AnsichtVergleichArt:            "senkrecht",
			AnsichtUnterschiedKennzahl:     "verspaetung",
			AnsichtUnterschiedMessung:      "absolut",
			AnsichtUnterschiedAbsolut:      2,
			AnsichtUnterschiedRelativ:      50,
			AnsichtUnterschiedRichtung:     "beide",
			AnsichtUnterschiedMinAnkuenfte: 3,
			AnsichtUnterschiedBasisMin:     1,
			AnsichtUnterschiedListe:        10,
			AnsichtWarnungenAktuell:        Dauer(time.Hour),

			AnlagenQuellen:        []string{"fasta"},
			AnlagenAusfall:        []string{"INACTIVE", "notAvailable"},
			AnlagenBetrieb:        []string{"ACTIVE", "available"},
			AnlagenTypen:          []string{"ELEVATOR|Aufzug|Aufzüge", "ESCALATOR|Rolltreppe|Rolltreppen"},
			AnlagenFeedTage:       14,
			AnlagenFeedMax:        50,
			AnlagenUmkreis:        400,
			AnlagenVerlaufSchritt: Dauer(time.Hour),
			AnlagenVerlaufPunkte:  400,
			AnlagenNeuStunden:     24,
			AnlagenTop:            10,
			AnlagenListeMax:       1000,
			AnlagenNetzTage:       7,
			AnlagenBahnhofMin:     3,

			GleiswechselMinHalte: 200,
			GleiswechselAnzahl:   10,
			GleiswechselUmkreis:  400,

			LeihRueckblick:  Dauer(14 * 24 * time.Hour),
			LeihUmkreis:     300,
			LeihArten:       []string{"Rad|Räder|bicycle,bike,nextbike,callabike,cab:,fifteen", "Roller|Roller|scooter,ridedott,voi,bolt,zeus,yimi,lime,tier,rideatom,hopp", "Auto|Autos|carsharing,stadtmobil,teilauto,flinkster,getaround,naturenergie,gruene-flotte,mikar,deer"},
			LeihSonst:       "Leihfahrzeug|Leihfahrzeuge",
			LeihRaster:      40,
			LeihMaxBreiteKm: 80,
			LeihAbZoom:      11,
			LeihStunden:     []int{8, 12, 17},
			WetterFenster:   Dauer(30 * time.Minute),
			WetterSchwere:   []string{"Minor", "Moderate", "Severe", "Extreme"},
			AnlagenGruende:  []string{"under construction|Bauarbeiten", "under maintenance|Wartung", "monitoring disrupted|Meldung gestört", "monitoring not available|Meldung gestört", "not monitored|ohne Meldung", "not available|nicht verfügbar"},
		},
		Benachrichtigung: Benachrichtigung{
			Wiederholsperre:   Dauer(time.Hour),
			StillstandQuellen: []string{"delfi_original_rt", "vbb_rt", "vbn_rt", "iris", "fasta"},
			StillstandNach:    Dauer(30 * time.Minute),
			// VBB liefert immer wieder 30 bis 65 min lang eine leere Antwort (02.11. bis 12.11.2026: 16-mal)
			StillstandNachJeQuelle: map[string]Dauer{"vbb_rt": Dauer(90 * time.Minute)},
			StillstandPruefabstand: Dauer(5 * time.Minute),
			StillstandRueckschau:   Dauer(24 * time.Hour),
		},
		Waechter: Waechter{
			Name:                "fahrtenschreiber",
			Prometheus:          "http://prometheus:9090",
			Takt:                Dauer(30 * time.Second),
			Ordner:              "/waechter",
			UmbauHoechstens:     Dauer(2 * time.Hour),
			Nachlauf:            Dauer(10 * time.Minute),
			EntwarnungNach:      Dauer(15 * time.Minute),
			PrometheusFehltNach: Dauer(10 * time.Minute),
		},
		Umwelt: Umwelt{
			Aktiv:               false,
			Ab:                  "2026-10-06",
			Takt:                Dauer(time.Hour),
			KalenderVorlaufTage: 400,
			BezugTage:           7,
			// Messnetze: Temperatur rund 470, Niederschlag 1.370, Wind 280 Stationen; Pegel nur an Flüssen
			BezugUmkreis: map[string]int{"dwd_zehn_tu": 30000, "dwd_zehn_rr": 20000, "dwd_zehn_ff": 40000, "dwd_zehn_fx": 40000,
				"dwd_schnee": 20000, "pegelonline": 10000, "dwd_phaenologie": 25000,
				// Pollen: Abstand zum Gebiet, null innerhalb
				"dwd_pollen": 5000, "dwd_uv": 80000, "uba_luft": 20000, "bfs_odl": 20000},
		},
		Quellen: map[string]Quelle{
			"delfi_gtfs":          zip(true, 6*time.Hour, "", "https://download.gtfs.de/germany/free/latest.zip"),
			"gtfsde_rt":           q(true, "protobuf", 10*time.Second, "", "https://realtime.gtfs.de/realtime-free.pb"),
			"db_gtfs":             zip(false, 5*time.Minute, "db"),
			"db_gtfs_rt":          q(false, "protobuf", 20*time.Second, "db"),
			"iris":                iris,
			"stada":               q(false, "keiner", 24*time.Hour, "db", dbMarketplace+"/station-data/v2/stations"),
			"ris_stations":        q(false, "keiner", 24*time.Hour, "db", dbMarketplace+"/ris-stations/v1/stations?limit=10000"),
			"ris_stationsdetails": risDetails,
			"fasta":               q(false, "keiner", 5*time.Minute, "db", dbMarketplace+"/fasta/v2/facilities"),

			"iris_stationen": q(true, "xml:station", 24*time.Hour, "", irisOhneSchluessel+"/station/*"),
			"vbb_rt":         echtzeit(30*time.Second, "https://production.gtfsrt.vbb.de/data"),

			// DELFI-Original: Sollfahrplan von opendata-oepnv.de (CC-BY 4.0, Freigabelink leitet auf die aktuelle Datei)
			// und die passende bundesweite Echtzeit (CC-BY-SA 4.0, Mobilithek-Angebot 858688352316981248) über den
			// öffentlichen Spiegel des MOTIS-Projekts. Rund zehnmal mehr Fahrten mit Echtzeit als gtfsde_rt (07.10.2026).
			// Der Spiegel sendet keine Cache-Angaben und baut die Datei je Abruf neu; jede Minute genügt.
			"delfi_original_gtfs": zip(true, 24*time.Hour, "", "https://www.opendata-oepnv.de/ht/de/datensaetze/sharing?tx_vrrkit_view%5Bsharing%5D=eyJkYXRhc2V0IjoiZGV1dHNjaGxhbmR3ZWl0ZS1zb2xsZmFocnBsYW5kYXRlbi1ndGZzIn0"),
			"delfi_original_rt":   echtzeit(time.Minute, "https://germany.motis-project.org/gtfsrt"),
			// VBN (Bremen/Niedersachsen, connect): Sollfahrplan und Echtzeit, CC-BY-SA 4.0
			"vbn_gtfs": zip(true, 24*time.Hour, "", "https://www.connect-info.net/opendata/gtfs/connect-nds-lowlevel/eyqasqtsse"),
			"vbn_rt":   echtzeit(30*time.Second, "http://gtfsr.vbn.de/gtfsr_connect.bin"),
			// NAH.SH (Schleswig-Holstein): Sollfahrplan, CC-BY 4.0, über opendata-oepnv.de (rund 27 MB)
			"nahsh_gtfs":    zip(true, 24*time.Hour, "", "https://www.connect-info.net/opendata/gtfs/nah.sh/rjqfrkqhgu"),
			"regional_gtfs": zip(true, 24*time.Hour, "", regionaleGTFS...),
			"autobahn":      autobahn,
			"gbfs_de":       gbfs,

			// Call a Bike als GBFS 3.0 über MobiData BW, ohne Schlüssel (ttl der Status-Feeds 240 s)
			"callabike":            q(true, "keiner", 4*time.Minute, "", callabikeGBFS+"vehicle_status", callabikeGBFS+"station_status"),
			"callabike_stammdaten": q(true, "keiner", 24*time.Hour, "", callabikeGBFS+"station_information", callabikeGBFS+"system_information", callabikeGBFS+"vehicle_types"),
			"dwd_warnungen":        dwdWarnungen,

			// Warn-App NINA (bund.dev): aktuelle Warnungen je Quelle als Liste
			"nina": q(true, "keiner", 5*time.Minute, "", ninaAPI+"/mowas/mapData.json", ninaAPI+"/dwd/mapData.json", ninaAPI+"/lhp/mapData.json", ninaAPI+"/police/mapData.json"),

			// OpenStation (DB InfraGO) über die Mobilithek, ohne Zugangsdaten
			"openstation_netex": q(true, "xml:StopPlace", 24*time.Hour, "", "https://bahnhof.de/daten/netex"),
			"openstation_siri":  q(true, "xml:FacilityCondition", time.Minute, "", "https://bahnhof.de/daten/siri-lite/fm.xml"),
		},
	}
	for name, q := range umweltQuellen() {
		e.Quellen[name] = q
	}
	for name, g := range map[string]int64{"gtfsde_rt": grenzeEchtzeit, "db_gtfs_rt": grenzeEchtzeit, "vbn_gtfs": 512 << 20, "nahsh_gtfs": 512 << 20,
		"openstation_netex": 512 << 20} { // NeTEx 311 MB, VBN 95 MB, NAH.SH 35 MB
		q := e.Quellen[name]
		q.MaxAntwortGroesse = g
		e.Quellen[name] = q
	}
	formate := map[string]string{
		"delfi_gtfs": "gtfs", "regional_gtfs": "gtfs", "db_gtfs": "gtfs", "delfi_original_gtfs": "gtfs", "vbn_gtfs": "gtfs", "nahsh_gtfs": "gtfs",
		"gtfsde_rt": "gtfs-rt", "vbb_rt": "gtfs-rt", "db_gtfs_rt": "gtfs-rt", "delfi_original_rt": "gtfs-rt", "vbn_rt": "gtfs-rt",
		"iris":    "iris",
		"gbfs_de": "gbfs", "callabike": "gbfs", "callabike_stammdaten": "gbfs",
		"autobahn": "autobahn", "dwd_warnungen": "dwd-cap",
		"openstation_siri": "siri-fm", "fasta": "fasta", "openstation_netex": "netex",
		"stada": "dokument", "ris_stations": "dokument", "ris_stationsdetails": "dokument", "iris_stationen": "dokument",
		"nina": "dokument",
	}
	for name, format := range formate {
		q := e.Quellen[name]
		q.Format = format
		e.Quellen[name] = q
	}
	// Verläufe (shapes.txt) des Fahrplans, nach dem die Auskunft rechnet: 09.10.2026 alle 2,88 Mio. Fahrten mit
	// Verlauf, 259.361 Verläufe, shapes.txt 302 MB
	if q, ok := e.Quellen["delfi_original_gtfs"]; ok {
		q.Verlaeufe = true
		e.Quellen["delfi_original_gtfs"] = q
	}
	// Große Antworten: Zips der Sollfahrpläne und NeTEx von OpenStation (entpackt rund 300 MB, als
	// Teilstücke gespeichert, der Rahmen im Rohspeicher ist deutlich kleiner)
	for _, name := range []string{"delfi_gtfs", "regional_gtfs", "db_gtfs", "openstation_netex", "delfi_original_gtfs", "vbn_gtfs", "nahsh_gtfs"} {
		q := e.Quellen[name]
		q.Gross = true
		e.Quellen[name] = q
	}
	return e
}
