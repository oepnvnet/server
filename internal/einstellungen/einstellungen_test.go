package einstellungen

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func schreibeDatei(t *testing.T, inhalt string) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "fahrtenschreiber.toml")
	if err := os.WriteFile(p, []byte(inhalt), 0o600); err != nil {
		t.Fatal(err)
	}
	return p
}

func erwarteFehler(t *testing.T, err error, teile ...string) {
	t.Helper()
	if err == nil {
		t.Fatalf("Fehler erwartet mit %q, bekam nil", teile)
	}
	for _, teil := range teile {
		if !strings.Contains(err.Error(), teil) {
			t.Errorf("Fehlermeldung enthält %q nicht:\n%s", teil, err)
		}
	}
}

func TestVorgabenSindGueltig(t *testing.T) {
	if err := Vorgaben().Pruefe(); err != nil {
		t.Fatalf("Vorgaben ungültig: %v", err)
	}
}

func TestOhneDateiGeltenVorgaben(t *testing.T) {
	e, err := Lade("", nil)
	if err != nil {
		t.Fatal(err)
	}
	if e.Rohspeicher.ZstdStufe != 3 || e.Rohspeicher.NachverdichtenStufe != 19 || e.Quellen["gtfsde_rt"].Intervall.D() != 10*time.Second {
		t.Fatalf("Vorgaben nicht übernommen: %+v", e.Rohspeicher)
	}
}

func TestDateiUeberschreibtNurGesetzteWerte(t *testing.T) {
	p := schreibeDatei(t, "[rohspeicher]\nzstd_stufe = 7\n\n[quellen.gtfsde_rt]\nintervall = \"30s\"\n")
	e, err := Lade(p, nil)
	if err != nil {
		t.Fatal(err)
	}
	if e.Rohspeicher.ZstdStufe != 7 {
		t.Errorf("zstd_stufe = %d, erwartet 7", e.Rohspeicher.ZstdStufe)
	}
	if e.Rohspeicher.Pfad != "/daten/roh" {
		t.Errorf("pfad = %q, Vorgabe erwartet", e.Rohspeicher.Pfad)
	}
	q := e.Quellen["gtfsde_rt"]
	if q.Intervall.D() != 30*time.Second {
		t.Errorf("intervall = %s, erwartet 30s", q.Intervall.D())
	}
	if q.Wiederholungen != 5 || len(q.URLs) != 1 || q.URLs[0] != "https://realtime.gtfs.de/realtime-free.pb" {
		t.Errorf("übrige Werte der Quelle verändert: %+v", q)
	}
	if e.Quellen["delfi_gtfs"].Intervall.D() != 6*time.Hour {
		t.Errorf("andere Quelle verändert")
	}
}

func TestNeueQuelleAusDatei(t *testing.T) {
	p := schreibeDatei(t, "[quellen.vbb_rt]\nurls = [\"https://example.org/rt.pb\"]\nzerlegung = \"protobuf\"\nintervall = \"15s\"\n")
	e, err := Lade(p, nil)
	if err != nil {
		t.Fatal(err)
	}
	q, ok := e.Quellen["vbb_rt"]
	if !ok {
		t.Fatal("Quelle vbb_rt fehlt")
	}
	if !q.Aktiv || q.Art != "einfach" || q.Wiederholungen != 5 || q.Intervall.D() != 15*time.Second || q.Zerlegung != "protobuf" {
		t.Fatalf("Quelle falsch zusammengesetzt: %+v", q)
	}
}

func TestUmgebungUeberschreibtDatei(t *testing.T) {
	p := schreibeDatei(t, "[speicher]\nwarnschwelle = 60\n")
	e, err := Lade(p, []string{
		"PATH=/usr/bin",
		"FS__SPEICHER__WARNSCHWELLE=70",
		"FS__QUELLEN__GTFSDE_RT__INTERVALL=45s",
		"FS__BENACHRICHTIGUNG__ZIELE=ntfy:https://ntfy.example/a, ntfy:https://ntfy.example/b",
	})
	if err != nil {
		t.Fatal(err)
	}
	if e.Speicher.Warnschwelle != 70 {
		t.Errorf("warnschwelle = %d, erwartet 70", e.Speicher.Warnschwelle)
	}
	if e.Quellen["gtfsde_rt"].Intervall.D() != 45*time.Second {
		t.Errorf("intervall = %s, erwartet 45s", e.Quellen["gtfsde_rt"].Intervall.D())
	}
	if len(e.Benachrichtigung.Ziele) != 2 || e.Benachrichtigung.Ziele[1] != "ntfy:https://ntfy.example/b" {
		t.Errorf("ziele = %v", e.Benachrichtigung.Ziele)
	}
}

func TestUnbekannteEinstellung(t *testing.T) {
	_, err := Lade(schreibeDatei(t, "[rohspeicher]\npfadd = \"/x\"\n"), nil)
	erwarteFehler(t, err, "rohspeicher.pfadd", "unbekannt")
}

func TestFalscherTyp(t *testing.T) {
	_, err := Lade(schreibeDatei(t, "[quellen.gtfsde_rt]\nintervall = 30\n"), nil)
	erwarteFehler(t, err, "quellen.gtfsde_rt.intervall", "Zeitspanne")
}

func TestPruefungNenntWertUndBereich(t *testing.T) {
	_, err := Lade(schreibeDatei(t, "[rohspeicher]\nzstd_stufe = 40\n\n[speicher]\nwarnschwelle = 90\nnotschwelle = 80\n"), nil)
	erwarteFehler(t, err, "rohspeicher.zstd_stufe = 40", "1 bis 22", "speicher.notschwelle = 80")
}

func TestTagLadenZeitlimit(t *testing.T) {
	e, err := Lade(schreibeDatei(t, "[auskunft]\ntag_laden_zeitlimit = \"15m\"\n"), nil)
	if err != nil || e.Auskunft.TagLadenZeitlimit.D() != 15*time.Minute {
		t.Fatalf("tag_laden_zeitlimit aus der Datei: %v", err)
	}
	e, err = Lade("", []string{"FS__AUSKUNFT__TAG_LADEN_ZEITLIMIT=90s"})
	if err != nil || e.Auskunft.TagLadenZeitlimit.D() != 90*time.Second {
		t.Fatalf("tag_laden_zeitlimit aus der Umgebung: %v", err)
	}
	_, err = Lade(schreibeDatei(t, "[auskunft]\ntag_laden_zeitlimit = \"5s\"\n"), nil)
	erwarteFehler(t, err, "auskunft.tag_laden_zeitlimit = 5s", "10s bis 2h0m0s")
}

func TestStillstandNachJeQuelle(t *testing.T) {
	e, err := Lade("", nil)
	if err != nil || e.Benachrichtigung.StillstandNachJeQuelle["vbb_rt"].D() != 90*time.Minute || len(e.Benachrichtigung.StillstandNachJeQuelle) != 1 {
		t.Fatalf("Vorgabe vbb_rt = 90m erwartet: %v %v", e.Benachrichtigung.StillstandNachJeQuelle, err)
	}
	e, err = Lade(schreibeDatei(t, "[benachrichtigung]\nstillstand_nach_je_quelle = { iris = \"45m\", vbb_rt = \"2h\" }\n"), nil)
	if err != nil || e.Benachrichtigung.StillstandNachJeQuelle["iris"].D() != 45*time.Minute || e.Benachrichtigung.StillstandNachJeQuelle["vbb_rt"].D() != 2*time.Hour {
		t.Fatalf("Werte aus der Datei: %v %v", e.Benachrichtigung.StillstandNachJeQuelle, err)
	}
	e, err = Lade("", []string{"FS__BENACHRICHTIGUNG__STILLSTAND_NACH_JE_QUELLE__VBN_RT=1h"})
	if err != nil || e.Benachrichtigung.StillstandNachJeQuelle["vbn_rt"].D() != time.Hour || e.Benachrichtigung.StillstandNachJeQuelle["vbb_rt"].D() != 90*time.Minute {
		t.Fatalf("Wert aus der Umgebung: %v %v", e.Benachrichtigung.StillstandNachJeQuelle, err)
	}
	_, err = Lade(schreibeDatei(t, "[benachrichtigung.stillstand_nach_je_quelle]\nautobahn = \"1h\"\n"), nil)
	erwarteFehler(t, err, "stillstand_nach_je_quelle.autobahn", "stillstand_quellen")
	_, err = Lade(schreibeDatei(t, "[benachrichtigung.stillstand_nach_je_quelle]\nvbb_rt = \"30s\"\n"), nil)
	erwarteFehler(t, err, "stillstand_nach_je_quelle.vbb_rt = 30s", "1m0s bis 168h0m0s")
	_, err = Lade(schreibeDatei(t, "[benachrichtigung]\nstillstand_rueckschau = \"1h\"\n"), nil)
	erwarteFehler(t, err, "stillstand_nach_je_quelle.vbb_rt = 1h30m0s", "stillstand_rueckschau = 1h0m0s")
	_, err = Lade(schreibeDatei(t, "[benachrichtigung.stillstand_nach_je_quelle]\nvbb_rt = 5\n"), nil)
	if err == nil {
		t.Fatal("Zahl ohne Einheit soll abgelehnt werden")
	}
}

func TestKontingentJeHost(t *testing.T) {
	e, err := Lade("", nil)
	if err != nil || !e.Quellen["gbfs_de"].KontingentJeHost || !e.Quellen["vbb_rt"].KontingentJeHost {
		t.Fatalf("Vorgabe kontingent_je_host = true erwartet: %v", err)
	}
	e, err = Lade(schreibeDatei(t, "[quellen.gbfs_de]\nkontingent_je_host = false\n"), nil)
	if err != nil || e.Quellen["gbfs_de"].KontingentJeHost || !e.Quellen["vbb_rt"].KontingentJeHost {
		t.Fatalf("kontingent_je_host = false aus der Datei gilt nur für gbfs_de: %v", err)
	}
}

func TestAktiveQuelleOhneURL(t *testing.T) {
	_, err := Lade(schreibeDatei(t, "[quellen.db_gtfs_rt]\naktiv = true\n"), nil)
	erwarteFehler(t, err, "quellen.db_gtfs_rt", "urls")
}

func TestUnbekanntesBenachrichtigungsziel(t *testing.T) {
	_, err := Lade(schreibeDatei(t, "[benachrichtigung]\nziele = [\"telegram:123\"]\n"), nil)
	erwarteFehler(t, err, "telegram:123", "ntfy:", "mail:")
}

func TestMailZielBrauchtSMTP(t *testing.T) {
	_, err := Lade(schreibeDatei(t, "[benachrichtigung]\nziele = [\"mail:info@example.org\"]\n"), nil)
	erwarteFehler(t, err, "smtp_server", "smtp_absender")
}

func TestStillstandQuellenUndGrenzen(t *testing.T) {
	_, err := Lade(schreibeDatei(t, "[benachrichtigung]\nstillstand_quellen = [\"gibtsnicht\"]\n"), nil)
	erwarteFehler(t, err, "stillstand_quellen", "gibtsnicht")
	_, err = Lade(schreibeDatei(t, "[benachrichtigung]\nstillstand_nach = \"2h\"\nstillstand_rueckschau = \"1h\"\n"), nil)
	erwarteFehler(t, err, "stillstand_rueckschau")
	e, err := Lade(schreibeDatei(t, "[benachrichtigung]\nstillstand_quellen = [\"vbb_rt\"]\nstillstand_nach = \"10m\"\n"), nil)
	if err != nil {
		t.Fatal(err)
	}
	if b := e.Benachrichtigung; len(b.StillstandQuellen) != 1 || b.StillstandNach.D() != 10*time.Minute {
		t.Errorf("stillstand = %v %v", b.StillstandQuellen, b.StillstandNach)
	}
}

func TestZugaengeFehlen(t *testing.T) {
	e := Vorgaben()
	if err := e.PruefeZugaenge(func(string) string { return "" }); err != nil {
		t.Fatalf("Vorgaben sollen ohne Zugangsdaten starten: %v", err)
	}
	q := e.Quellen["fasta"]
	q.Aktiv = true
	e.Quellen["fasta"] = q
	erwarteFehler(t, e.PruefeZugaenge(func(string) string { return "" }), "fasta", "DB_CLIENT_ID", "DB_API_KEY")
	if err := e.PruefeZugaenge(func(string) string { return "gesetzt" }); err != nil {
		t.Fatalf("mit Zugang unerwarteter Fehler: %v", err)
	}
}

func TestXMLZerlegungWirdGeprueft(t *testing.T) {
	_, err := Lade(schreibeDatei(t, "[quellen.gtfsde_rt]\nzerlegung = \"xml:\"\n\n[quellen.delfi_gtfs]\nzerlegung = \"xml:Stop Place\"\n"), nil)
	erwarteFehler(t, err, "quellen.gtfsde_rt.zerlegung", "quellen.delfi_gtfs.zerlegung", "xml:<Element>")
	e, err := Lade(schreibeDatei(t, "[quellen.gtfsde_rt]\nzerlegung = \"xml:StopPlace,Quay\"\n"), nil)
	if err != nil || e.Quellen["gtfsde_rt"].Zerlegung != "xml:StopPlace,Quay" {
		t.Fatalf("gültige XML-Zerlegung abgelehnt: %v", err)
	}
}

func TestOpenStationIstVorgegeben(t *testing.T) {
	e := Vorgaben()
	for name, zerlegung := range map[string]string{"openstation_netex": "xml:StopPlace", "openstation_siri": "xml:FacilityCondition"} {
		q, ok := e.Quellen[name]
		if !ok || !q.Aktiv || q.Zugang != "" || q.Zerlegung != zerlegung || len(q.URLs) != 1 {
			t.Errorf("%s falsch vorgegeben: %+v", name, q)
		}
	}
}

func TestEffizienzEinstellungen(t *testing.T) {
	e := Vorgaben()
	if e.Quellen["delfi_gtfs"].Kompression != "keine" || e.Quellen["db_gtfs"].Kompression != "keine" || e.Quellen["gtfsde_rt"].Kompression != "zstd" {
		t.Fatalf("Kompression je Quelle falsch vorgegeben")
	}
	_, err := Lade(schreibeDatei(t, "[rohspeicher]\nnachverdichten_uhrzeit = \"25:00\"\nnachverdichten_stufe = 23\nzustand_sichern = \"1s\"\n\n[quellen.gtfsde_rt]\nkompression = \"lz4\"\n"), nil)
	erwarteFehler(t, err, "rohspeicher.nachverdichten_uhrzeit", "rohspeicher.nachverdichten_stufe = 23", "rohspeicher.zustand_sichern", "quellen.gtfsde_rt.kompression")
	e, err = Lade(schreibeDatei(t, "[rohspeicher]\nnachverdichten_stufe = 0\nnachverdichten_uhrzeit = \"23:59\"\n\n[quellen.gtfsde_rt]\nkompression = \"keine\"\n"), nil)
	if err != nil || e.Rohspeicher.NachverdichtenStufe != 0 || e.Quellen["gtfsde_rt"].Kompression != "keine" {
		t.Fatalf("gültige Werte abgelehnt: %v", err)
	}
}

func TestVorlageWirdGeprueft(t *testing.T) {
	_, err := Lade(schreibeDatei(t, "[quellen.x]\nart = \"vorlage\"\nindex_url = \"https://a.test/\"\nindex_muster = \"A[0-9]+\"\nurls = [\"https://a.test/fest\"]\nindex_abstand = \"10s\"\n"), nil)
	erwarteFehler(t, err, "quellen.x.index_muster", "Klammergruppe", "ohne {schluessel}", "quellen.x.index_abstand")
	e, err := Lade(schreibeDatei(t, "[quellen.x]\nart = \"vorlage\"\nindex_url = \"https://a.test/\"\nindex_muster = \"(A[0-9]+)\"\nurls = [\"https://a.test/{schluessel}/b\"]\nnur_neue = true\n"), nil)
	if err != nil || !e.Quellen["x"].NurNeue {
		t.Fatalf("gültige Vorlage abgelehnt: %v", err)
	}
}

func TestIRISOhneSchluesselVorgegeben(t *testing.T) {
	q := Vorgaben().Quellen["iris"]
	if !q.Aktiv || q.Zugang != "" || q.Bahnhofsliste[0] != "iris" || q.Bahnhofsfilter != "db" || !strings.Contains(q.BasisURL, "iris.noncd.db.de") {
		t.Fatalf("IRIS falsch vorgegeben: %+v", q)
	}
	_, err := Lade(schreibeDatei(t, "[quellen.iris]\nbahnhofsfilter = \"fern\"\nbahnhofsliste = [\"iris\", \"abc\"]\n"), nil)
	erwarteFehler(t, err, "quellen.iris.bahnhofsfilter", "\"abc\"")
}

func TestRISStationsdetailsVorgegeben(t *testing.T) {
	e := Vorgaben()
	q := e.Quellen["ris_stationsdetails"]
	if q.Aktiv || q.Art != "vorlage" || !q.Rotieren || q.Zugang != "db" || q.BudgetProTag <= 0 || len(q.URLs) != 2 {
		t.Fatalf("ris_stationsdetails falsch vorgegeben: %+v", q)
	}
	if r := e.Quellen["ris_stations"]; len(r.URLs) != 1 || !strings.Contains(r.URLs[0], "stations?limit=") {
		t.Fatalf("ris_stations ohne Adresse: %+v", r)
	}
	_, err := Lade(schreibeDatei(t, "[quellen.ris_stationsdetails]\npro_takt = 0\n"), nil)
	erwarteFehler(t, err, "quellen.ris_stationsdetails.pro_takt")
}

func TestGBFSVorgegeben(t *testing.T) {
	q := Vorgaben().Quellen["gbfs_de"]
	if !q.Aktiv || q.Art != "gbfs" || len(q.GBFSLaender) != 1 || q.GBFSLaender[0] != "DE" || !strings.HasPrefix(q.Zerlegung, "json:") || q.GBFSSeltenAbstand.D() != 24*time.Hour {
		t.Fatalf("gbfs_de falsch vorgegeben: %+v", q)
	}
	_, err := Lade(schreibeDatei(t, "[quellen.gbfs_de]\ngbfs_laender = []\ngbfs_haeufig = []\ngbfs_selten_abstand = \"30s\"\nzerlegung = \"json:\"\n"), nil)
	erwarteFehler(t, err, "quellen.gbfs_de.gbfs_laender", "quellen.gbfs_de.gbfs_haeufig", "quellen.gbfs_de.gbfs_selten_abstand", "quellen.gbfs_de.zerlegung")
}

func TestVerarbeitungEinstellungen(t *testing.T) {
	e := Vorgaben()
	if e.ClickHouse.Adresse != "clickhouse:9000" || e.ClickHouse.Datenbank != "fahrtenschreiber" || e.Verarbeiter.Buendelgroesse != 100000 || e.Verarbeiter.Zeitzone != "Europe/Berlin" {
		t.Fatalf("Vorgaben: %+v %+v", e.ClickHouse, e.Verarbeiter)
	}
	for name, format := range map[string]string{"delfi_gtfs": "gtfs", "regional_gtfs": "gtfs", "gtfsde_rt": "gtfs-rt", "vbb_rt": "gtfs-rt", "iris": "iris", "gbfs_de": "gbfs", "callabike": "gbfs", "autobahn": "autobahn", "dwd_warnungen": "dwd-cap", "openstation_siri": "siri-fm", "fasta": "fasta", "openstation_netex": "netex", "stada": "dokument", "iris_stationen": "dokument"} {
		if e.Quellen[name].Format != format {
			t.Errorf("%s.format = %q, erwartet %q", name, e.Quellen[name].Format, format)
		}
	}
	_, err := Lade(schreibeDatei(t, "[clickhouse]\nadresse = \"ohneport\"\ndatenbank = \"a-b\"\nzeitlimit = \"0s\"\n\n[verarbeiter]\nbuendelgroesse = 10\nzeitzone = \"Mars/Olymp\"\nwarten = \"10m\"\naufwaermen_puffer = 10\n\n[quellen.iris]\nformat = \"csv\"\n"), nil)
	erwarteFehler(t, err, "clickhouse.adresse", "clickhouse.datenbank", "clickhouse.zeitlimit", "verarbeiter.buendelgroesse", "verarbeiter.zeitzone", "verarbeiter.warten", "verarbeiter.aufwaermen_puffer", "quellen.iris.format")
	e, err = Lade(schreibeDatei(t, "[clickhouse]\nadresse = \"10.0.0.5:9440\"\n\n[verarbeiter]\nbuendelgroesse = 5000\nbuendel_abstand = \"3s\"\naufwaermen_puffer = 2097152\n"), nil)
	if err != nil || e.Verarbeiter.AufwaermenPuffer != 2<<20 || e.ClickHouse.Adresse != "10.0.0.5:9440" || e.Verarbeiter.Buendelgroesse != 5000 || e.Verarbeiter.BuendelAbstand.D() != 3*time.Second {
		t.Fatalf("abweichende Werte: %v", err)
	}
}

func TestAuskunftEinstellungen(t *testing.T) {
	a := Vorgaben().Auskunft
	if a.FahrplanQuelle != "delfi_original_gtfs" || len(a.EchtzeitVorrang) != 5 || a.EchtzeitVorrang[0] != "delfi_original_rt" || a.EchtzeitVorrang[4] != a.IRISEchtzeit || len(a.EchtzeitZuordnung) != 4 || a.UmstiegHalt.D() != 2*time.Minute || a.Gehgeschwindigkeit != 75 {
		t.Fatalf("Vorgaben: %+v", a)
	}
	_, err := Lade(schreibeDatei(t, "[auskunft]\nfahrplan_quelle = \"gtfsde_rt\"\nechtzeit_vorrang = [\"delfi_gtfs\", \"vbb_rt\", \"vbb_rt\"]\nechtzeit_zuordnung = [\"vbb_rt\", \"vbb_rt|iris|vbb_rt|\"]\nzuordnung_mindesthalte = 9\numwegfaktor = 50\nsuchfenster = \"10m\"\nzeitzone = \"Mond/Krater\"\nphoton_url = \"ftp://x\"\n"), nil)
	erwarteFehler(t, err, "auskunft.fahrplan_quelle", "auskunft.echtzeit_vorrang", "auskunft.echtzeit_zuordnung", "auskunft.zuordnung_mindesthalte", "auskunft.umwegfaktor", "auskunft.suchfenster", "auskunft.zeitzone", "auskunft.photon_url")
	e, err := Lade(schreibeDatei(t, "[auskunft]\numstieg_halt = \"3m\"\nfussweg_radius = 250\nechtzeit_vorrang = [\"gtfsde_rt\", \"vbb_rt\"]\nzuordnung_umkreis = 500\nzuordnung_toleranz = \"2m\"\n"), []string{"FS__AUSKUNFT__ZUGANG_MAX=5"})
	if err != nil || e.Auskunft.UmstiegHalt.D() != 3*time.Minute || e.Auskunft.FusswegRadius != 250 || len(e.Auskunft.EchtzeitVorrang) != 2 || e.Auskunft.ZuordnungUmkreis != 500 || e.Auskunft.ZuordnungToleranz.D() != 2*time.Minute || e.Auskunft.ZugangMax != 5 {
		t.Fatalf("abweichende Werte: %v %+v", err, e.Auskunft)
	}
	// IRIS als Echtzeitquelle: nur eine Quelle mit format = "iris"; ohne Gattungen gelten alle
	_, err = Lade(schreibeDatei(t, "[auskunft]\niris_echtzeit = \"vbb_rt\"\niris_echtzeit_kategorien = []\niris_echtzeit_klassen = [\"luftschiff\"]\n"), nil)
	erwarteFehler(t, err, "auskunft.iris_echtzeit = \"vbb_rt\"", "auskunft.iris_echtzeit_klassen")
}

func TestTagDateienEinstellungen(t *testing.T) {
	a := Vorgaben().Auskunft
	if a.TagDateien != "" || a.TagDateienTage != 35 || a.TagDateienStand != 10 || a.TagDateienKompression != "standard" || a.TagDateienMaxAbweichend != 1000 {
		t.Fatalf("Vorgaben: %q %d %d %q", a.TagDateien, a.TagDateienTage, a.TagDateienStand, a.TagDateienKompression)
	}
	e, err := Lade(schreibeDatei(t, "[auskunft]\ntag_dateien = \"/daten/tage\"\ntag_dateien_tage = 10\ntag_dateien_stand = 7\ntag_dateien_kompression = \"aus\"\ntag_dateien_max_abweichend = 0\n"), nil)
	if err != nil || e.Auskunft.TagDateien != "/daten/tage" || e.Auskunft.TagDateienTage != 10 || e.Auskunft.TagDateienStand != 7 || e.Auskunft.TagDateienKompression != "aus" || e.Auskunft.TagDateienMaxAbweichend != 0 {
		t.Fatalf("eigene Werte: %v %+v", err, e.Auskunft.TagDateien)
	}
	_, err = Lade(schreibeDatei(t, "[auskunft]\ntag_dateien = \"tage\"\ntag_dateien_tage = 0\ntag_dateien_kompression = \"maximal\"\ntag_dateien_max_abweichend = -1\n"), nil)
	erwarteFehler(t, err, "auskunft.tag_dateien = \"tage\"", "absoluter Pfad", "auskunft.tag_dateien_tage = 0", "auskunft.tag_dateien_kompression", "auskunft.tag_dateien_max_abweichend = -1")
}

func TestOberflaecheOrdner(t *testing.T) {
	if o := Vorgaben().Auskunft.OberflaecheOrdner; o != "/oberflaeche/aktuell" {
		t.Fatalf("Vorgabe: %q", o)
	}
	e, err := Lade(schreibeDatei(t, "[auskunft]\noberflaeche_ordner = \"/srv/oepnv/frontend\"\n"), nil)
	if err != nil || e.Auskunft.OberflaecheOrdner != "/srv/oepnv/frontend" {
		t.Fatalf("eigener Wert: %v %q", err, e.Auskunft.OberflaecheOrdner)
	}
	if e, err = Lade("", []string{"FS__AUSKUNFT__OBERFLAECHE_ORDNER=/tmp/dist"}); err != nil || e.Auskunft.OberflaecheOrdner != "/tmp/dist" {
		t.Fatalf("aus der Umgebung: %v %q", err, e.Auskunft.OberflaecheOrdner)
	}
	_, err = Lade(schreibeDatei(t, "[auskunft]\noberflaeche_ordner = \" \"\n"), nil)
	erwarteFehler(t, err, "auskunft.oberflaeche_ordner ist leer")
}

func TestZuordnungEintrag(t *testing.T) {
	rt, halte, fahrten, strom, err := ZuordnungEintrag("vbb_rt|delfi_original_gtfs|regional_gtfs|vbb.de")
	if err != nil || rt != "vbb_rt" || halte != "delfi_original_gtfs" || fahrten != "regional_gtfs" || strom != "vbb.de" {
		t.Fatalf("%q %q %q %q %v", rt, halte, fahrten, strom, err)
	}
	if _, _, f, _, err := ZuordnungEintrag("x|y"); err != nil || f != "" {
		t.Fatalf("kurzer Eintrag: %v", err)
	}
	for _, s := range []string{"", "|y", "x|", "a|b|c|d|e"} {
		if _, _, _, _, err := ZuordnungEintrag(s); err == nil {
			t.Errorf("%q soll abgelehnt werden", s)
		}
	}
}

func TestDWDIndexImTakt(t *testing.T) {
	q := Vorgaben().Quellen["dwd_warnungen"]
	if q.IndexAbstand != q.Intervall || q.IndexAbstand.D() != 5*time.Minute {
		t.Fatalf("DWD-Index alle %s, Intervall %s", q.IndexAbstand.D(), q.Intervall.D())
	}
}

func TestKartenStile(t *testing.T) {
	e, err := Lade(schreibeDatei(t, "[auskunft]\nkarte_stile = [\"Eigene|https://karte.example/stil.json\"]\nkarte_stil_dunkel = \"\"\n"), nil)
	if err != nil || len(e.Auskunft.KarteStile) != 1 || e.Auskunft.KarteStilDunkel != "" {
		t.Fatalf("eigene Grundkarte: %v %v", err, e.Auskunft.KarteStile)
	}
	_, err = Lade(schreibeDatei(t, "[auskunft]\nkarte_stile = [\"ohne Trennzeichen\"]\nkarte_stil_dunkel = \"\"\n"), nil)
	erwarteFehler(t, err, "auskunft.karte_stile", "Name|Stil-URL")
	_, err = Lade(schreibeDatei(t, "[auskunft]\nkarte_stile = [\"Eigene|https://karte.example/stil.json\"]\n"), nil)
	erwarteFehler(t, err, "karte_stil_dunkel = \"OpenFreeMap dunkel\"", "nicht in auskunft.karte_stile")
	_, err = Lade(schreibeDatei(t, "[auskunft]\nkarte_stile = []\nkarte_stil_dunkel = \"\"\n"), nil)
	erwarteFehler(t, err, "auskunft.karte_stile ist leer")
}

func TestKartenSprache(t *testing.T) {
	e, err := Lade(schreibeDatei(t, "[auskunft]\nkarte_sprache = \"en\"\n"), nil)
	if err != nil || e.Auskunft.KarteSprache != "en" {
		t.Fatalf("Sprache en: %v %q", err, e.Auskunft.KarteSprache)
	}
	_, err = Lade(schreibeDatei(t, "[auskunft]\nkarte_sprache = \"Deutsch\"\n"), nil)
	erwarteFehler(t, err, "auskunft.karte_sprache = \"Deutsch\"", "Sprachkürzel")
}

func TestKarteRand(t *testing.T) {
	e, err := Lade(schreibeDatei(t, "[auskunft]\nkarte_rand_prozent = 150\nkarte_rechenkerne = 8\n"), nil)
	if err != nil || e.Auskunft.KarteRandProzent != 150 || e.Auskunft.KarteRechenkerne != 8 {
		t.Fatalf("Rand 150 %% und 8 Kerne: %v %+v", err, e.Auskunft.KarteRandProzent)
	}
	_, err = Lade(schreibeDatei(t, "[auskunft]\nkarte_rand_prozent = 500\n"), nil)
	erwarteFehler(t, err, "auskunft.karte_rand_prozent = 500", "0 bis 300")
}

func TestEditorEinstellungen(t *testing.T) {
	e, err := Lade(schreibeDatei(t, "[editor]\ngleichzeitig = 2\nmindestfahrten = 50\ntageszeiten = [\"Morgen|5-10\", \"Rest|10-5\"]\n"), nil)
	if err != nil || e.Editor.Gleichzeitig != 2 || e.Editor.Mindestfahrten != 50 || len(e.Editor.Tageszeiten) != 2 {
		t.Fatalf("eigene Werte: %v %+v", err, e.Editor)
	}
	_, err = Lade(schreibeDatei(t, "[editor]\ngleichzeitig = 0\n"), nil)
	erwarteFehler(t, err, "editor.gleichzeitig = 0", "1 bis 64")
	_, err = Lade(schreibeDatei(t, "[editor]\ntageszeiten = [\"Morgen 5-10\"]\n"), nil)
	erwarteFehler(t, err, "editor.tageszeiten", "Name|von-bis")
	e, err = Lade(schreibeDatei(t, "[editor]\nmax_dimensionen = 7\nverspaetungsklassen = [1, 3]\n"), nil)
	if err != nil || e.Editor.MaxDimensionen != 7 || len(e.Editor.Verspaetungsklassen) != 2 {
		t.Fatalf("7 Dimensionen, zwei Klassen: %v %+v", err, e.Editor)
	}
	_, err = Lade(schreibeDatei(t, "[editor]\nmax_dimensionen = 9\n"), nil)
	erwarteFehler(t, err, "editor.max_dimensionen = 9", "1 bis 8")
	_, err = Lade(schreibeDatei(t, "[editor]\nverspaetungsklassen = [5, 2]\n"), nil)
	erwarteFehler(t, err, "editor.verspaetungsklassen", "aufsteigen")
	_, err = Lade(schreibeDatei(t, "[editor]\nvorlaufklassen = []\n"), nil)
	erwarteFehler(t, err, "editor.vorlaufklassen", "1 bis 20")
	_, err = Lade(schreibeDatei(t, "[editor]\nferien_url = \"https://example.org/ferien?jahr=2026\"\n"), nil)
	erwarteFehler(t, err, "editor.ferien_url", "{von} und {bis}")
	e, err = Lade(schreibeDatei(t, "[editor]\nfeiertage_url = \"\"\ngemeinden_url = \"\"\n"), nil)
	if err != nil || e.Editor.FeiertageURL != "" || e.Editor.GemeindenURL != "" {
		t.Fatalf("ohne Kalender und Gemeinden: %v", err)
	}
	_, err = Lade(schreibeDatei(t, "[editor]\nab_tag = \"gestern\"\n"), nil)
	erwarteFehler(t, err, "editor.ab_tag", "JJJJ-MM-TT")
}

func TestAnsichtName(t *testing.T) {
	if n := Vorgaben().Editor.AnsichtName; n != "oepnv.net" {
		t.Fatalf("Vorgabe %q", n)
	}
	e, err := Lade(schreibeDatei(t, "[editor]\nansicht_name = \"Verkehrsschreiber\"\n"), nil)
	if err != nil || e.Editor.AnsichtName != "Verkehrsschreiber" {
		t.Fatalf("eigener Name: %v %q", err, e.Editor.AnsichtName)
	}
	_, err = Lade(schreibeDatei(t, "[editor]\nansicht_name = \"  \"\n"), nil)
	erwarteFehler(t, err, "editor.ansicht_name", "1 bis 60 Zeichen")
}

func TestQuellcodeURL(t *testing.T) {
	if u := Vorgaben().Editor.QuellcodeURL; u != "https://github.com/oepnvnet/server" {
		t.Fatalf("Vorgabe %q", u)
	}
	e, err := Lade(schreibeDatei(t, "[editor]\nquellcode_url = \"https://git.example.org/fork\"\n"), nil)
	if err != nil || e.Editor.QuellcodeURL != "https://git.example.org/fork" {
		t.Fatalf("eigene Adresse: %v %q", err, e.Editor.QuellcodeURL)
	}
	_, err = Lade(schreibeDatei(t, "[editor]\nquellcode_url = \"kein-link\"\n"), nil)
	erwarteFehler(t, err, "editor.quellcode_url")
}

func TestOrteEinstellungen(t *testing.T) {
	e, err := Lade(schreibeDatei(t, "[editor]\norte_anzahl = 50\nansicht_orte_stufen = [\"0:5\", \"7.5:20\"]\nansicht_orte_neigung = 30\nansicht_orte_welle_ms = 0\n"), nil)
	if err != nil || e.Editor.OrteAnzahl != 50 || len(e.Editor.AnsichtOrteStufen) != 2 || e.Editor.AnsichtOrteNeigung != 30 || e.Editor.AnsichtOrteWelleMs != 0 {
		t.Fatalf("eigene Werte: %v %+v", err, e.Editor.AnsichtOrteStufen)
	}
	_, err = Lade(schreibeDatei(t, "[editor]\nansicht_orte_stufen = [\"8:10\", \"6:30\", \"neun\"]\nansicht_orte_neigung = 90\norte_anzahl = 0\n"), nil)
	erwarteFehler(t, err, "editor.ansicht_orte_stufen enthält \"6:30\"", "editor.ansicht_orte_stufen enthält \"neun\"", "editor.ansicht_orte_neigung = 90", "editor.orte_anzahl = 0")
	_, err = Lade(schreibeDatei(t, "[editor]\nansicht_orte_stufen = []\n"), nil)
	erwarteFehler(t, err, "editor.ansicht_orte_stufen ist leer")
	if e, err = Lade(schreibeDatei(t, "[editor]\nansicht_orte_hinweis = \"\"\n"), nil); err != nil || e.Editor.AnsichtOrteHinweis != "" {
		t.Fatalf("ohne Pulsieren: %v", err)
	}
	_, err = Lade(schreibeDatei(t, "[editor]\nansicht_orte_hinweis = \"Mein Schlüssel\"\n"), nil)
	erwarteFehler(t, err, "editor.ansicht_orte_hinweis = \"Mein Schlüssel\"", "Kleinbuchstaben")
}

func TestTeilenEinstellungen(t *testing.T) {
	e, err := Lade(schreibeDatei(t, "[editor]\nseo_adresse = \"https://fahrtenschreiber.test\"\nteilen_text_max = 0\n"), nil)
	if err != nil || e.Editor.SeoAdresse != "https://fahrtenschreiber.test" || e.Editor.TeilenTextMax != 0 {
		t.Fatalf("eigene Werte: %v %+v", err, e.Editor.SeoAdresse)
	}
	_, err = Lade(schreibeDatei(t, "[editor]\nseo_adresse = \"https://oepnv.net/\"\nteilen_max_laenge = 10\nseo_titel = \"\"\n"), nil)
	erwarteFehler(t, err, "editor.seo_adresse = \"https://oepnv.net/\" endet auf /", "editor.teilen_max_laenge = 10", "editor.seo_titel braucht")
}

func TestVerbuendeUndBetreiber(t *testing.T) {
	v := Vorgaben().Editor
	if len(v.Verbuende) < 10 || v.LinienMax != 3000 || v.BetreiberNamen[0] != "Nordwestmecklenburg|nahbus Nordwestmecklenburg" {
		t.Fatalf("Vorgaben: %d Verbünde, %d, %v", len(v.Verbuende), v.LinienMax, v.BetreiberNamen)
	}
	k, name, kreise, err := VerbundEintrag("VVS|Verkehrs- und Tarifverbund Stuttgart|Stadtkreis Stuttgart; Landkreis Esslingen;")
	if err != nil || k != "VVS" || name != "Verkehrs- und Tarifverbund Stuttgart" || len(kreise) != 2 || kreise[1] != "Landkreis Esslingen" {
		t.Fatalf("Eintrag: %v %q %q %v", err, k, name, kreise)
	}
	e, err := Lade(schreibeDatei(t, "[editor]\nverbuende = [\"XY|Test-Verbund|Landkreis A\"]\nlinien_max = 10\nansicht_linien_seite = 5\n"), nil)
	if err != nil || len(e.Editor.Verbuende) != 1 || e.Editor.LinienMax != 10 || e.Editor.AnsichtLinienSeite != 5 {
		t.Fatalf("eigene Werte: %v", err)
	}
	_, err = Lade(schreibeDatei(t, "[editor]\nverbuende = [\"XY|Test|\", \"AB|B|K\", \"AB|B|L\", \"AB|C|M\"]\nbetreiber_namen = [\"nur Name\"]\nansicht_suche_dimensionen = [\"bahnhof|Bahnhöfe\"]\n"), nil)
	erwarteFehler(t, err, "editor.verbuende: Eintrag \"XY|Test|\"", "\"B (AB)\" zweimal", "editor.betreiber_namen", "editor.ansicht_suche_dimensionen enthält")
	// gleiches Kürzel mit anderem Namen ist erlaubt (AVV in Aachen und Augsburg)
	if _, err = Lade(schreibeDatei(t, "[editor]\nverbuende = [\"AB|Erster|K\", \"AB|Zweiter|L\"]\n"), nil); err != nil {
		t.Fatalf("gleiches Kürzel: %v", err)
	}
	// Kürzel und Listen: Vorgaben, eigene Werte, Fehler
	if len(v.SuchKuerzel) < 10 || len(v.AnsichtListen) != 2 || len(v.ListenDimensionen) != 2 {
		t.Fatalf("Vorgaben: %d Kürzel, %v, %v", len(v.SuchKuerzel), v.AnsichtListen, v.ListenDimensionen)
	}
	d, k, w, err := KuerzelEintrag("betreiber|MVG|Bus München; U-Bahn München;")
	if err != nil || d != "betreiber" || k != "MVG" || len(w) != 2 || w[1] != "U-Bahn München" {
		t.Fatalf("Kürzel: %v %q %q %v", err, d, k, w)
	}
	e, err = Lade(schreibeDatei(t, "[editor]\nsuch_kuerzel = [\"linie|Ringbahn|S41 · S-Bahn Berlin\"]\nlisten_dimensionen = [\"betreiber\"]\nansicht_listen = [\"betreiber|Firmen|Firma|deutschland\"]\n"), nil)
	if err != nil || len(e.Editor.SuchKuerzel) != 1 || e.Editor.ListenDimensionen[0] != "betreiber" || e.Editor.AnsichtListen[0] != "betreiber|Firmen|Firma|deutschland" {
		t.Fatalf("eigene Werte: %v", err)
	}
	_, err = Lade(schreibeDatei(t, "[editor]\nsuch_kuerzel = [\"betreiber|BVG\"]\nlisten_dimensionen = [\"linie\"]\nansicht_listen = [\"betreiber|Firmen|Firma|deutschland\", \"linie|Linien\"]\n"), nil)
	erwarteFehler(t, err, "editor.such_kuerzel: Eintrag \"betreiber|BVG\"", "editor.ansicht_listen nennt \"betreiber\"", "editor.ansicht_listen: Eintrag \"linie|Linien\"")
}

func TestLadefenster(t *testing.T) {
	e, err := Lade(schreibeDatei(t, "[editor]\nansicht_lade_fenster_ab_ms = 500\nansicht_lade_fenster_nachlauf_ms = 0\nansicht_lade_fenster_ohne = [\"/reise/einzeln\"]\n"), nil)
	if err != nil || e.Editor.AnsichtLadeFensterAbMs != 500 || e.Editor.AnsichtLadeFensterNachlaufMs != 0 || len(e.Editor.AnsichtLadeFensterOhne) != 1 {
		t.Fatalf("eigene Werte: %v %+v", err, e.Editor.AnsichtLadeFensterOhne)
	}
	_, err = Lade(schreibeDatei(t, "[editor]\nansicht_lade_fenster_ab_ms = 700000\n"), nil)
	erwarteFehler(t, err, "editor.ansicht_lade_fenster_ab_ms = 700000", "0 bis 600000")
	_, err = Lade(schreibeDatei(t, "[editor]\nansicht_lade_fenster_ohne = [\"editor/werte?x=1\"]\n"), nil)
	erwarteFehler(t, err, "editor.ansicht_lade_fenster_ohne", "Pfade ohne Abfrageteil")
}

func TestNeueEchtzeitQuellen(t *testing.T) {
	e := Vorgaben()
	for name, format := range map[string]string{"delfi_original_gtfs": "gtfs", "delfi_original_rt": "gtfs-rt", "vbn_gtfs": "gtfs", "vbn_rt": "gtfs-rt"} {
		q, ok := e.Quellen[name]
		if !ok || !q.Aktiv || q.Format != format || len(q.URLs) != 1 {
			t.Fatalf("Quelle %s: %+v", name, q)
		}
	}
	if !e.Quellen["delfi_original_gtfs"].Gross || e.Quellen["delfi_original_rt"].Intervall.D() != time.Minute {
		t.Fatal("DELFI-Original: Fahrplan groß, Echtzeit jede Minute")
	}
}

func TestTypJeArt(t *testing.T) {
	if a, typ, err := TypJeArtEintrag(" funicular | 7 "); err != nil || a != "funicular" || typ != 7 {
		t.Fatalf("%q %d %v", a, typ, err)
	}
	_, err := Lade(schreibeDatei(t, "[gleise]\ntyp_je_art = [\"funicular\"]\n"), nil)
	erwarteFehler(t, err, "gleise.typ_je_art", "Gleisart|route_type")
}

func TestAnsichtEinstellungen(t *testing.T) {
	e, err := Lade(schreibeDatei(t, "[editor]\nansicht_gut_ab = 95\nansicht_mittel_ab = 70\nansicht_toleranzen = [2, 5, 20]\nansicht_umsteige_muster = \"Bf$\"\nansicht_suche_verzug = \"1s\"\nansicht_suche_min_zeichen = 3\nansicht_verbindungen_anzahl = 3\nansicht_suche_zug_muster = '^\\d'\n"), nil)
	if err != nil || e.Editor.AnsichtGutAb != 95 || e.Editor.AnsichtMittelAb != 70 || len(e.Editor.AnsichtToleranzen) != 3 || e.Editor.AnsichtSucheVerzug.D() != time.Second || e.Editor.AnsichtSucheMinZeichen != 3 ||
		e.Editor.AnsichtVerbindungenAnzahl != 3 || e.Editor.AnsichtSucheZugMuster != `^\d` {
		t.Fatalf("andere Werte als die Vorgabe: %v %+v", err, e.Editor)
	}
	_, err = Lade(schreibeDatei(t, "[editor]\nansicht_gut_ab = 80\nansicht_mittel_ab = 90\nansicht_stunden_von = 20\nansicht_stunden_bis = 21\nansicht_umsteige_muster = \"Hbf(\"\nansicht_toleranzen = [1, 2]\nansicht_halte_anzahl = 0\nansicht_suche_zug_muster = \"(\"\n"), nil)
	erwarteFehler(t, err, "editor.ansicht_mittel_ab = 90", "editor.ansicht_stunden_bis = 21", "editor.ansicht_umsteige_muster", "kein regulärer Ausdruck",
		"editor.ansicht_toleranzen enthält die Vorgabe", "5 min", "editor.ansicht_halte_anzahl", "editor.ansicht_suche_zug_muster")
}

func TestVergleichEinstellungen(t *testing.T) {
	e, err := Lade(schreibeDatei(t, "[editor]\nansicht_vergleich_vorgabe = 1\nansicht_vergleich_abstaende = [1, 14, 28]\nansicht_vergleich_schritt = 10\n"), nil)
	if err != nil || e.Editor.AnsichtVergleichVorgabe != 1 || len(e.Editor.AnsichtVergleichAbstaende) != 3 || e.Editor.AnsichtVergleichSchritt != 10 {
		t.Fatalf("andere Werte als die Vorgabe: %v %+v", err, e.Editor)
	}
	_, err = Lade(schreibeDatei(t, "[editor]\nansicht_vergleich_vorgabe = 0\nansicht_vergleich_abstaende = [7, 400]\nansicht_vergleich_schritt = 80\nansicht_vergleich_art = \"diagonal\"\n"), nil)
	erwarteFehler(t, err, "editor.ansicht_vergleich_vorgabe = 0", "editor.ansicht_vergleich_abstaende = 400", "editor.ansicht_vergleich_schritt = 80", "editor.ansicht_vergleich_art")
	e, err = Lade(schreibeDatei(t, "[editor]\nansicht_vergleich_art = \"waagerecht\"\nansicht_warnungen_aktuell = \"3h\"\nwetter_fenster = \"2h\"\nwetter_schwere = [\"Severe\", \"Extreme\"]\n[auskunft]\nkarte_ortsnamen = [\"Siedlung\"]\n"), nil)
	if err != nil || e.Editor.AnsichtVergleichArt != "waagerecht" || e.Editor.AnsichtWarnungenAktuell.D() != 3*time.Hour || e.Editor.WetterFenster.D() != 2*time.Hour ||
		len(e.Editor.WetterSchwere) != 2 || e.Auskunft.KarteOrtsnamen[0] != "Siedlung" {
		t.Fatalf("andere Werte als die Vorgabe: %v", err)
	}
	_, err = Lade(schreibeDatei(t, "[editor]\nwetter_fenster = \"10s\"\nwetter_schwere = [\"Heftig\"]\n[auskunft]\nkarte_ortsnamen = [\" \"]\n"), nil)
	erwarteFehler(t, err, "editor.wetter_fenster", "editor.wetter_schwere", "auskunft.karte_ortsnamen")
	e, err = Lade(schreibeDatei(t, "[editor]\nansicht_vergleich_art = \"unterschiede\"\nansicht_unterschied_kennzahl = \"ausfaelle\"\nansicht_unterschied_messung = \"relativ\"\nansicht_unterschied_relativ = 25.5\nansicht_unterschied_richtung = \"mehr\"\n"), nil)
	if err != nil || e.Editor.AnsichtUnterschiedKennzahl != "ausfaelle" || e.Editor.AnsichtUnterschiedRelativ != 25.5 || e.Editor.AnsichtUnterschiedRichtung != "mehr" {
		t.Fatalf("Unterschiede, andere Werte als die Vorgabe: %v", err)
	}
	_, err = Lade(schreibeDatei(t, "[editor]\nansicht_unterschied_kennzahl = \"puenktlichkeit\"\nansicht_unterschied_messung = \"faktor\"\nansicht_unterschied_absolut = -1\nansicht_unterschied_richtung = \"seitwaerts\"\nansicht_unterschied_basis_min = 0\n"), nil)
	erwarteFehler(t, err, "editor.ansicht_unterschied_kennzahl", "editor.ansicht_unterschied_messung", "editor.ansicht_unterschied_absolut = -1", "editor.ansicht_unterschied_richtung", "editor.ansicht_unterschied_basis_min = 0")
}

func TestAnlagenEinstellungen(t *testing.T) {
	e, err := Lade(schreibeDatei(t, "[editor]\nanlagen_umkreis = 800\nanlagen_typen = [\"ELEVATOR|Lift|Lifte\"]\nanlagen_quellen = [\"fasta\", \"openstation_siri\"]\n"), nil)
	if err != nil || e.Editor.AnlagenUmkreis != 800 || e.Editor.AnlagenTypen[0] != "ELEVATOR|Lift|Lifte" || len(e.Editor.AnlagenQuellen) != 2 {
		t.Fatalf("andere Werte als die Vorgabe: %v %+v", err, e.Editor)
	}
	_, err = Lade(schreibeDatei(t, "[editor]\nanlagen_umkreis = 10\nanlagen_typen = [\"ELEVATOR|Lift\"]\nanlagen_ausfall = []\n"), nil)
	erwarteFehler(t, err, "editor.anlagen_umkreis = 10", "TYP|Name|Mehrzahl", "editor.anlagen_ausfall ist leer")
}

func TestGleiswechselEinstellungen(t *testing.T) {
	e, err := Lade(schreibeDatei(t, "[editor]\ngleiswechsel_min_halte = 50\ngleiswechsel_anzahl = 25\ngleiswechsel_umkreis = 1000\n"), nil)
	if err != nil || e.Editor.GleiswechselMinHalte != 50 || e.Editor.GleiswechselAnzahl != 25 || e.Editor.GleiswechselUmkreis != 1000 {
		t.Fatalf("andere Werte als die Vorgabe: %v %+v", err, e.Editor)
	}
	_, err = Lade(schreibeDatei(t, "[editor]\ngleiswechsel_anzahl = 0\ngleiswechsel_umkreis = 9000\n"), nil)
	erwarteFehler(t, err, "editor.gleiswechsel_anzahl = 0", "editor.gleiswechsel_umkreis = 9000")
}

func TestLeihEinstellungen(t *testing.T) {
	e, err := Lade(schreibeDatei(t, "[editor]\nleih_umkreis = 500\nleih_stunden = [6, 18]\nleih_rueckblick = \"6h\"\nleih_arten = [\"Moped|Mopeds|emmy\"]\n"), nil)
	if err != nil || e.Editor.LeihUmkreis != 500 || len(e.Editor.LeihStunden) != 2 || e.Editor.LeihRueckblick.D().Hours() != 6 || e.Editor.LeihArten[0] != "Moped|Mopeds|emmy" {
		t.Fatalf("andere Werte als die Vorgabe: %v %+v", err, e.Editor)
	}
	_, err = Lade(schreibeDatei(t, "[editor]\nleih_stunden = [25]\nleih_arten = [\"Rad|Räder\"]\nleih_sonst = \"Fahrzeug\"\nleih_raster = 1\n"), nil)
	erwarteFehler(t, err, "editor.leih_stunden = 25", "Name|Mehrzahl|muster", "editor.leih_sonst", "editor.leih_raster = 1")
}

func TestSucheVorrang(t *testing.T) {
	e, err := Lade(schreibeDatei(t, "[editor]\nsuche_vorrang = \"Bf$\"\n"), nil)
	if err != nil || e.Editor.SucheVorrang != "Bf$" {
		t.Fatalf("anderer Wert: %v", err)
	}
	_, err = Lade(schreibeDatei(t, "[editor]\nsuche_vorrang = \"Hbf(\"\n"), nil)
	erwarteFehler(t, err, "editor.suche_vorrang", "kein regulärer Ausdruck")
}

func TestSucheGleichEinstellung(t *testing.T) {
	e, err := Lade(schreibeDatei(t, "[editor]\nsuche_gleich = [\"Pl.|Platz\"]\n"), nil)
	if err != nil || len(e.Editor.SucheGleich) != 1 {
		t.Fatalf("anderer Wert: %v", err)
	}
	_, err = Lade(schreibeDatei(t, "[editor]\nsuche_gleich = [\"Hbf\"]\n"), nil)
	erwarteFehler(t, err, "editor.suche_gleich", "weniger als zwei")
}

// Länger als eine Stunde darf kein Browser und kein Proxy eine Antwort behalten.
func TestLebensdauerHoechstensEineStunde(t *testing.T) {
	if _, err := Lade(schreibeDatei(t, "[auskunft]\ncache_abgeschlossen = \"1h\"\ncache_abgeschlossen_veraltet = \"1h\"\n"), nil); err != nil {
		t.Fatal(err)
	}
	_, err := Lade(schreibeDatei(t, "[auskunft]\ncache_abgeschlossen = \"24h\"\ncache_abgeschlossen_veraltet = \"61m\"\n"), nil)
	erwarteFehler(t, err, "auskunft.cache_abgeschlossen = 24h", "auskunft.cache_abgeschlossen_veraltet = 1h1m0s", "0s bis 1h0m0s")
}

func TestZwischenspeicherEinstellungen(t *testing.T) {
	e, err := Lade(schreibeDatei(t, "[editor]\nzwischenspeicher_max_mb = 64\nzwischenspeicher_nachlauf = \"30m\"\n"), nil)
	if err != nil || e.Editor.ZwischenspeicherMaxMB != 64 || e.Editor.ZwischenspeicherNachlauf.D() != 30*time.Minute {
		t.Fatalf("andere Werte als die Vorgabe: %v %+v", err, e.Editor)
	}
	_, err = Lade(schreibeDatei(t, "[editor]\nzwischenspeicher_max_mb = 0\nzwischenspeicher_nachlauf = \"100h\"\n"), nil)
	erwarteFehler(t, err, "editor.zwischenspeicher_max_mb = 0", "editor.zwischenspeicher_nachlauf")
}

func TestAntwortAbgleichEinstellungen(t *testing.T) {
	v := Vorgaben()
	for _, q := range []string{"delfi_original_rt", "vbb_rt", "vbn_rt"} {
		if !v.Quellen[q].AntwortAbgleich || v.Quellen[q].InhaltAbgleich {
			t.Fatalf("%s: Vorgabe antwort_abgleich fehlt", q)
		}
	}
	e, err := Lade(schreibeDatei(t, "[rohspeicher]\nantwort_programm = \"/usr/bin/zstd\"\nantwort_stufe = 6\nantwort_arbeit_pfad = \"/daten/arbeit\"\nantwort_fenster_mib = 256\n"), nil)
	if err != nil || e.Rohspeicher.AntwortProgramm != "/usr/bin/zstd" || e.Rohspeicher.AntwortStufe != 6 || e.Rohspeicher.AntwortFensterMiB != 256 {
		t.Fatalf("andere Werte als die Vorgabe: %v %+v", err, e.Rohspeicher)
	}
	_, err = Lade(schreibeDatei(t, "[rohspeicher]\nantwort_programm = \"\"\nantwort_stufe = 30\nantwort_arbeit_pfad = \"\"\nantwort_fenster_mib = 8\n[quellen.vbb_rt]\ninhalt_abgleich = true\n"), nil)
	erwarteFehler(t, err, "rohspeicher.antwort_programm", "rohspeicher.antwort_stufe = 30", "rohspeicher.antwort_arbeit_pfad", "rohspeicher.antwort_fenster_mib = 8",
		"antwort_abgleich und inhalt_abgleich schließen sich aus")
}

func TestPulsUndGelaende(t *testing.T) {
	v := Vorgaben().Editor
	if v.AnsichtPulsAbZoom != 10 || v.AnsichtPulsZeitraffer != 60 || len(v.AnsichtPulsStufen) != 2 || v.AnsichtGelaendeKodierung != "terrarium" {
		t.Fatalf("Vorgaben: %+v", v.AnsichtPulsStufen)
	}
	e, err := Lade(schreibeDatei(t, "[editor]\nansicht_puls_ab_zoom = 12\nansicht_puls_zeitraffer = 30\nansicht_puls_auffrischen = \"30s\"\nansicht_puls_kuerzester_takt = \"1s\"\nansicht_puls_stufen = [1, 3]\nansicht_puls_takt = [2, 6]\nansicht_gelaende_kacheln = \"\"\nansicht_gelaende_ueberhoehung = 2.5\nansicht_gelaende_schummerung = 0.3\n"), nil)
	if err != nil || e.Editor.AnsichtPulsAbZoom != 12 || e.Editor.AnsichtPulsZeitraffer != 30 || e.Editor.AnsichtPulsAuffrischen.D() != 30*time.Second || e.Editor.AnsichtPulsKuerzesterTakt.D() != time.Second ||
		e.Editor.AnsichtPulsStufen[1] != 3 || e.Editor.AnsichtPulsTakt[0] != 2 || e.Editor.AnsichtGelaendeKacheln != "" || e.Editor.AnsichtGelaendeUeberhoehung != 2.5 || e.Editor.AnsichtGelaendeSchummerung != 0.3 {
		t.Fatalf("eigene Werte: %v", err)
	}
	_, err = Lade(schreibeDatei(t, "[editor]\nansicht_puls_ab_zoom = 3\nansicht_puls_stufen = [5, 2]\nansicht_puls_takt = [4]\nansicht_gelaende_kacheln = \"https://example.org/hoehe.png\"\nansicht_gelaende_kodierung = \"png\"\nansicht_gelaende_ueberhoehung = 9\nansicht_gelaende_schummerung = 2\n"), nil)
	erwarteFehler(t, err, "editor.ansicht_puls_ab_zoom", "editor.ansicht_puls_stufen", "editor.ansicht_puls_takt", "Platzhalter {z}", "editor.ansicht_gelaende_kodierung", "editor.ansicht_gelaende_ueberhoehung", "editor.ansicht_gelaende_schummerung")
}

func TestAnlagenAuswertung(t *testing.T) {
	v := Vorgaben().Editor
	if v.AnlagenVerlaufSchritt.D() != time.Hour || v.AnlagenVerlaufPunkte != 400 || v.AnlagenNeuStunden != 24 || v.AnlagenTop != 10 || v.AnlagenListeMax != 1000 || v.AnlagenNetzTage != 7 {
		t.Fatalf("Vorgaben: %+v", v)
	}
	e, err := Lade(schreibeDatei(t, "[editor]\nanlagen_verlauf_schritt = \"30m\"\nanlagen_verlauf_punkte = 100\nanlagen_neu_stunden = 12\nanlagen_top = 5\nanlagen_liste_max = 50\nanlagen_netz_tage = 14\nanlagen_bahnhof_min = 5\nansicht_anlagen_seite = 20\n"), nil)
	if err != nil || e.Editor.AnlagenVerlaufSchritt.D() != 30*time.Minute || e.Editor.AnlagenVerlaufPunkte != 100 || e.Editor.AnlagenNeuStunden != 12 || e.Editor.AnlagenTop != 5 ||
		e.Editor.AnlagenListeMax != 50 || e.Editor.AnlagenNetzTage != 14 || e.Editor.AnsichtAnlagenSeite != 20 || e.Editor.AnlagenBahnhofMin != 5 {
		t.Fatalf("eigene Werte: %v", err)
	}
	_, err = Lade(schreibeDatei(t, "[editor]\nanlagen_verlauf_schritt = \"1s\"\nanlagen_verlauf_punkte = 5\nanlagen_neu_stunden = 0\nanlagen_top = 500\nanlagen_liste_max = 1\nanlagen_netz_tage = 400\nanlagen_bahnhof_min = 0\nansicht_anlagen_seite = 0\n"), nil)
	erwarteFehler(t, err, "editor.anlagen_verlauf_schritt", "editor.anlagen_verlauf_punkte", "editor.anlagen_neu_stunden", "editor.anlagen_top", "editor.anlagen_liste_max", "editor.anlagen_netz_tage", "editor.anlagen_bahnhof_min", "editor.ansicht_anlagen_seite")
}

func TestStatistik(t *testing.T) {
	v := Vorgaben().Statistik
	if !v.Aktiv || v.Takt.D() != time.Minute || v.IPKopf != "X-Real-Ip" || !v.DNT || v.MinBesucher != 3 || v.Tage != 30 || len(v.Ereignisse) != 7 || len(v.DauerStufen) != 3 || len(v.Verteilungen) != 4 {
		t.Fatalf("Vorgaben: %+v", v)
	}
	e, err := Lade(schreibeDatei(t, "[statistik]\naktiv = false\ntakt = \"10s\"\nip_kopf = \"\"\nbots = \"(?i)robot\"\nmobil = \"phone\"\ndnt = false\nereignisse = [\"sicht\"]\nschluessel_max = 40\nje_minute = 5\nschluessel_je_tag = 100\naufbewahrung_tage = 60\ntage = 7\ntop = 3\nmin_besucher = 5\ndauer_stufen = [2, 10]\nohne_dauer = [\"GET /x\"]\nverteilungen = [\"stunde\"]\n"), nil)
	if err != nil || e.Statistik.Aktiv || e.Statistik.Takt.D() != 10*time.Second || e.Statistik.IPKopf != "" || e.Statistik.Bots != "(?i)robot" || e.Statistik.DNT ||
		len(e.Statistik.Ereignisse) != 1 || e.Statistik.SchluesselMax != 40 || e.Statistik.JeMinute != 5 || e.Statistik.Aufbewahrung != 60 || e.Statistik.Tage != 7 || e.Statistik.Top != 3 || e.Statistik.MinBesucher != 5 || len(e.Statistik.DauerStufen) != 2 || e.Statistik.OhneDauer[0] != "GET /x" || e.Statistik.Verteilungen[0] != "stunde" {
		t.Fatalf("eigene Werte: %v %+v", err, e.Statistik)
	}
	_, err = Lade(schreibeDatei(t, "[statistik]\ntakt = \"1s\"\nbots = \"([\"\nereignisse = [\"Sicht!\"]\nschluessel_max = 2\nje_minute = 0\naufbewahrung_tage = 10\ntage = 20\ntop = 0\nmin_besucher = 0\nip_kopf = \"X Real\"\ndauer_stufen = [5, 5]\nverteilungen = [\"Stunde!\"]\n"), nil)
	erwarteFehler(t, err, "statistik.takt", "statistik.bots", "statistik.ereignisse enthält", "statistik.schluessel_max", "statistik.je_minute", "statistik.tage", "statistik.top", "statistik.min_besucher", "statistik.ip_kopf", "statistik.dauer_stufen enthält", "statistik.verteilungen enthält")
}

func TestLiveZahlen(t *testing.T) {
	v := Vorgaben()
	if v.Auskunft.LiveTakt.D() != 2*time.Second || v.Auskunft.LiveFenster.D() != 3*time.Minute || v.Editor.AnsichtZahlenLiveMs != 3000 || v.Editor.AnsichtZahlenAuffrischenS != 60 {
		t.Fatalf("Vorgaben: %+v %+v", v.Auskunft.LiveTakt, v.Editor.AnsichtZahlenLiveMs)
	}
	e, err := Lade(schreibeDatei(t, "[auskunft]\nlive_takt = \"5s\"\nlive_fenster = \"1m\"\n[editor]\nansicht_zahlen_live_ms = 0\nansicht_zahlen_auffrischen_s = 120\n"), nil)
	if err != nil || e.Auskunft.LiveTakt.D() != 5*time.Second || e.Auskunft.LiveFenster.D() != time.Minute || e.Editor.AnsichtZahlenLiveMs != 0 || e.Editor.AnsichtZahlenAuffrischenS != 120 {
		t.Fatalf("eigene Werte: %v", err)
	}
	_, err = Lade(schreibeDatei(t, "[auskunft]\nlive_takt = \"10ms\"\nlive_fenster = \"1s\"\n[editor]\nansicht_zahlen_live_ms = 200\nansicht_zahlen_auffrischen_s = 3\n"), nil)
	erwarteFehler(t, err, "auskunft.live_takt", "auskunft.live_fenster", "editor.ansicht_zahlen_live_ms", "editor.ansicht_zahlen_auffrischen_s")
	_, err = Lade(schreibeDatei(t, "[auskunft]\nlive_takt = \"30s\"\nlive_fenster = \"10s\"\n"), nil)
	erwarteFehler(t, err, "kürzer als auskunft.live_takt")
}

func TestZustandBehalten(t *testing.T) {
	if v := Vorgaben().Rohspeicher.ZustandBehalten.D(); v != 48*time.Hour {
		t.Fatalf("Vorgabe: %s", v)
	}
	e, err := Lade(schreibeDatei(t, "[rohspeicher]\nzustand_behalten = \"72h\"\n"), nil)
	if err != nil || e.Rohspeicher.ZustandBehalten.D() != 72*time.Hour {
		t.Fatalf("eigener Wert: %v", err)
	}
	_, err = Lade(schreibeDatei(t, "[rohspeicher]\nzustand_behalten = \"1h\"\n"), nil)
	erwarteFehler(t, err, "rohspeicher.zustand_behalten")
}

func TestDatenstandTakt(t *testing.T) {
	if Vorgaben().Auskunft.DatenstandTakt.D() != time.Minute {
		t.Fatalf("Vorgabe auskunft.datenstand_takt: %s", Vorgaben().Auskunft.DatenstandTakt.D())
	}
	e, err := Lade(schreibeDatei(t, "[auskunft]\ndatenstand_takt = \"0s\"\n"), nil)
	if err != nil || e.Auskunft.DatenstandTakt.D() != 0 {
		t.Fatalf("0 schaltet ab: %v %v", err, e.Auskunft.DatenstandTakt)
	}
	e, err = Lade(schreibeDatei(t, "[auskunft]\ndatenstand_takt = \"5m\"\n"), nil)
	if err != nil || e.Auskunft.DatenstandTakt.D() != 5*time.Minute {
		t.Fatalf("5m: %v %v", err, e.Auskunft.DatenstandTakt)
	}
	_, err = Lade(schreibeDatei(t, "[auskunft]\ndatenstand_takt = \"1s\"\n"), nil)
	erwarteFehler(t, err, "auskunft.datenstand_takt")
}
