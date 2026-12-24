package einstellungen

import (
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
)

// pruefeAnsicht prüft die Einstellungen der Darstellung unter / (editor.ansicht_*).
func pruefeAnsicht(p *pruefer, ed Editor) {
	p.url("editor.seo_adresse", ed.SeoAdresse)
	if strings.HasSuffix(ed.SeoAdresse, "/") {
		p.melde("editor.seo_adresse = %q endet auf /. Die Adresse ohne / am Ende eintragen, etwa \"https://oepnv.net\".", ed.SeoAdresse)
	}
	if n := len([]rune(ed.SeoTitel)); n == 0 || n > 120 {
		p.melde("editor.seo_titel braucht 1 bis 120 Zeichen; jetzt sind es %d.", n)
	}
	if n := len([]rune(ed.SeoBeschreibung)); n == 0 || n > 300 {
		p.melde("editor.seo_beschreibung braucht 1 bis 300 Zeichen; jetzt sind es %d. Suchmaschinen zeigen meist die ersten 160.", n)
	}
	p.url("editor.quellcode_url", ed.QuellcodeURL)
	if n := len([]rune(ed.SeoMotto)); n == 0 || n > 80 {
		p.melde("editor.seo_motto braucht 1 bis 80 Zeichen; jetzt sind es %d.", n)
	}
	p.zahl("editor.teilen_text_max", int64(ed.TeilenTextMax), 0, 500)
	p.zahl("editor.teilen_max_laenge", int64(ed.TeilenMaxLaenge), 256, 16_000)
	p.zahl("editor.teilen_bilder", int64(ed.TeilenBilder), 0, 10_000)
	p.zahl("editor.sitemap_orte", int64(ed.SitemapOrte), 0, 50_000)
	if n := len([]rune(strings.TrimSpace(ed.AnsichtName))); n == 0 || n > 60 {
		p.melde("editor.ansicht_name = %q: Der Name braucht 1 bis 60 Zeichen, etwa \"oepnv.net\".", ed.AnsichtName)
	}
	p.zahl("editor.ansicht_gut_ab", int64(ed.AnsichtGutAb), 1, 100)
	p.zahl("editor.ansicht_mittel_ab", int64(ed.AnsichtMittelAb), 0, int64(max(ed.AnsichtGutAb, 0)))
	p.zahl("editor.ansicht_min_halte_stunde", int64(ed.AnsichtMinHalteStunde), 0, 10_000_000)
	p.zahl("editor.ansicht_min_halte_auswahl", int64(ed.AnsichtMinHalteAuswahl), 1, 100_000)
	p.zahl("editor.ansicht_stunden_von", int64(ed.AnsichtStundenVon), 0, 22)
	p.zahl("editor.ansicht_stunden_bis", int64(ed.AnsichtStundenBis), int64(ed.AnsichtStundenVon)+2, 24)
	if _, err := regexp.Compile(ed.AnsichtUmsteigeMuster); err != nil || ed.AnsichtUmsteigeMuster == "" {
		p.melde("editor.ansicht_umsteige_muster = %q ist kein regulärer Ausdruck. Eine Form wie \"Hbf|Hauptbahnhof\" eintragen.", ed.AnsichtUmsteigeMuster)
	}
	p.zahl("editor.ansicht_heute_ab_stunde", int64(ed.AnsichtHeuteAbStunde), 0, 24)
	p.zahl("editor.ansicht_lage_stunde", int64(ed.AnsichtLageStunde), 0, 23)
	p.zahl("editor.ansicht_zahlen_tabellen", int64(ed.AnsichtZahlenTabellen), 1, 100)
	p.zahl("editor.ansicht_lade_protokoll_ab_ms", int64(ed.AnsichtLadeProtokollAbMs), 0, 60_000)
	p.zahl("editor.ansicht_lade_protokoll_nachlauf_ms", int64(ed.AnsichtLadeProtokollNachlaufMs), 0, 60_000)
	p.zahl("editor.ansicht_lade_fenster_ab_ms", int64(ed.AnsichtLadeFensterAbMs), 0, 600_000)
	p.zahl("editor.ansicht_lade_fenster_nachlauf_ms", int64(ed.AnsichtLadeFensterNachlaufMs), 0, 60_000)
	p.zahl("editor.ansicht_orte_faehnchen_max", int64(ed.AnsichtOrteFaehnchenMax), 0, 500)
	p.zahl("editor.ansicht_orte_welle_ms", int64(ed.AnsichtOrteWelleMs), 0, 20_000)
	p.zahl("editor.ansicht_orte_neigung", int64(ed.AnsichtOrteNeigung), 0, 85)
	p.zahl("editor.ansicht_orte_drehung", int64(ed.AnsichtOrteDrehung), -180, 180)
	p.zahl("editor.ansicht_orte_saeule_m", int64(ed.AnsichtOrteSaeuleM), 100, 50_000)
	p.zahl("editor.ansicht_orte_hoehe_m", int64(ed.AnsichtOrteHoeheM), 0, 100_000)
	p.zahl("editor.ansicht_puls_ab_zoom", int64(ed.AnsichtPulsAbZoom), 5, 17)
	p.zahl("editor.ansicht_puls_zeitraffer", int64(ed.AnsichtPulsZeitraffer), 1, 3600)
	p.dauer("editor.ansicht_puls_auffrischen", ed.AnsichtPulsAuffrischen, 10*time.Second, 10*time.Minute)
	p.dauer("editor.ansicht_puls_kuerzester_takt", ed.AnsichtPulsKuerzesterTakt, 100*time.Millisecond, 10*time.Second)
	for _, s := range [][2]any{{"editor.ansicht_puls_stufen", ed.AnsichtPulsStufen}, {"editor.ansicht_puls_takt", ed.AnsichtPulsTakt}} {
		w := s[1].([]int)
		if len(w) != 2 || w[0] < 1 || w[1] <= w[0] || w[1] > 1000 {
			p.melde("%s = %v braucht zwei aufsteigende Grenzen ab 1, etwa [2, 5].", s[0], w)
		}
	}
	if ed.AnsichtGelaendeKacheln != "" {
		p.url("editor.ansicht_gelaende_kacheln", ed.AnsichtGelaendeKacheln)
		if !strings.Contains(ed.AnsichtGelaendeKacheln, "{z}") || !strings.Contains(ed.AnsichtGelaendeKacheln, "{x}") || !strings.Contains(ed.AnsichtGelaendeKacheln, "{y}") {
			p.melde("editor.ansicht_gelaende_kacheln = %q braucht die Platzhalter {z}, {x} und {y}, etwa \"https://…/terrarium/{z}/{x}/{y}.png\", oder bleibt leer.", ed.AnsichtGelaendeKacheln)
		}
	}
	p.eins("editor.ansicht_gelaende_kodierung", ed.AnsichtGelaendeKodierung, "terrarium", "mapbox")
	p.zahl("editor.ansicht_gelaende_max_zoom", int64(ed.AnsichtGelaendeMaxZoom), 1, 15)
	p.kommazahl("editor.ansicht_gelaende_ueberhoehung", ed.AnsichtGelaendeUeberhoehung, .5, 5)
	p.kommazahl("editor.ansicht_gelaende_schummerung", ed.AnsichtGelaendeSchummerung, 0, 1)
	if ed.AnsichtOrteHinweis != "" && !regexp.MustCompile(`^[a-z0-9-]{1,64}$`).MatchString(ed.AnsichtOrteHinweis) {
		p.melde("editor.ansicht_orte_hinweis = %q: Der Name darf nur Kleinbuchstaben, Ziffern und Bindestriche enthalten (1 bis 64 Zeichen), etwa \"fahrtenschreiber-3d-gesehen\", oder leer bleiben.", ed.AnsichtOrteHinweis)
	}
	if len(ed.AnsichtSucheDimensionen) == 0 {
		p.melde("editor.ansicht_suche_dimensionen ist leer. Mindestens eine Dimension eintragen, etwa [\"bahnhof|Bahnhöfe|in\"].")
	}
	for _, s := range ed.AnsichtSucheDimensionen {
		if t := strings.Split(s, "|"); len(t) != 3 || strings.TrimSpace(t[0]) == "" || strings.TrimSpace(t[1]) == "" || strings.TrimSpace(t[2]) == "" {
			p.melde("editor.ansicht_suche_dimensionen enthält %q. Jeder Eintrag hat die Form \"Dimension|Überschrift|Vorwort\", etwa \"verbund|Verkehrsverbünde|im\".", s)
		}
	}
	p.zahl("editor.ansicht_linien_seite", int64(ed.AnsichtLinienSeite), 1, 10_000)
	p.zahl("editor.ansicht_anlagen_seite", int64(ed.AnsichtAnlagenSeite), 1, 10_000)
	if ed.AnsichtZahlenLiveMs != 0 {
		p.zahl("editor.ansicht_zahlen_live_ms", int64(ed.AnsichtZahlenLiveMs), 1000, 600_000)
	}
	if ed.AnsichtZahlenAuffrischenS != 0 {
		p.zahl("editor.ansicht_zahlen_auffrischen_s", int64(ed.AnsichtZahlenAuffrischenS), 10, 86_400)
	}
	for _, s := range ed.AnsichtListen {
		d, _, _, _, err := ListeEintrag(s)
		if err != nil {
			p.melde("editor.ansicht_listen: %v", err)
		} else if !slices.Contains(ed.ListenDimensionen, d) {
			p.melde("editor.ansicht_listen nennt %q, editor.listen_dimensionen aber nicht. Die Dimension dort ergänzen oder den Eintrag entfernen.", d)
		}
	}
	if len(ed.AnsichtOrteStufen) == 0 {
		p.melde("editor.ansicht_orte_stufen ist leer. Mindestens eine Stufe \"Zoom:Anzahl\" eintragen, etwa [\"0:12\", \"8:150\"].")
	}
	vorZoom := -1.0
	for _, s := range ed.AnsichtOrteStufen {
		z, _, ok := orteStufe(s)
		if !ok || z <= vorZoom {
			p.melde("editor.ansicht_orte_stufen enthält %q. Jede Stufe hat die Form \"Zoom:Anzahl\" (Zoom 0 bis 22, Anzahl ab 0), mit steigendem Zoom.", s)
			continue
		}
		vorZoom = z
	}
	for _, pfad := range ed.AnsichtLadeFensterOhne {
		if !strings.HasPrefix(pfad, "/") || strings.ContainsAny(pfad, "?# ") {
			p.melde("editor.ansicht_lade_fenster_ohne enthält %q. Einträge sind Pfade ohne Abfrageteil, etwa \"/editor/werte\".", pfad)
		}
	}
	p.zahl("editor.ansicht_tafel_auffrischen_s", int64(ed.AnsichtTafelAuffrischenS), 10, 3600)
	p.zahl("editor.ansicht_waechter_zeilen", int64(ed.AnsichtWaechterZeilen), 1, 100)
	p.zahl("editor.ansicht_strecken_max", int64(ed.AnsichtStreckenMax), 1, 100)
	p.zahl("editor.ansicht_reise_versuche", int64(ed.AnsichtReiseVersuche), 0, 100)
	p.zahl("editor.ansicht_reise_pause_ms", int64(ed.AnsichtReisePauseMs), 0, 60000)
	p.zahl("editor.ansicht_reise_protokoll_zeilen", int64(ed.AnsichtReiseProtokollZeilen), 1, 100)
	p.zahl("editor.ansicht_zahlen_farben", int64(ed.AnsichtZahlenFarben), 0, 10)
	p.zahl("editor.ansicht_zahlen_tage_beschriftet", int64(ed.AnsichtZahlenTageBeschriftet), 1, 366)
	if len(ed.AnsichtToleranzen) == 0 {
		p.melde("editor.ansicht_toleranzen ist leer. Mindestens einen Wert in Minuten eintragen, etwa [5].")
	}
	vorgabe := int(ed.ToleranzVorgabe.D() / time.Minute)
	enthalten := false
	for _, t := range ed.AnsichtToleranzen {
		p.zahl("editor.ansicht_toleranzen", int64(t), 0, 60)
		enthalten = enthalten || t == vorgabe
	}
	if len(ed.AnsichtToleranzen) > 0 && !enthalten {
		p.melde("editor.ansicht_toleranzen enthält die Vorgabe editor.toleranz_vorgabe (%d min) nicht. Den Wert %d in die Liste aufnehmen.", vorgabe, vorgabe)
	}
	for _, z := range ed.AnsichtZeitraeume {
		p.zahl("editor.ansicht_zeitraeume", int64(z), 1, int64(max(ed.MaxZeitraumTage, 1)))
	}
	p.zahl("editor.ansicht_wiederholen", int64(ed.AnsichtWiederholen), 0, 50)
	p.dauer("editor.ansicht_wiederholen_nach", ed.AnsichtWiederholenNach, time.Second, 5*time.Minute)
	p.zahl("editor.ansicht_suche_treffer", int64(ed.AnsichtSucheTreffer), 1, 50)
	p.dauer("editor.ansicht_suche_verzug", ed.AnsichtSucheVerzug, 0, 5*time.Second)
	p.zahl("editor.ansicht_suche_min_zeichen", int64(ed.AnsichtSucheMinZeichen), 1, 10)
	p.zahl("editor.ansicht_ursachen_anzahl", int64(ed.AnsichtUrsachenAnzahl), 1, 20)
	p.zahl("editor.ansicht_strecken_anzahl", int64(ed.AnsichtStreckenAnzahl), 1, int64(max(ed.MusterAnzahl, 1)))
	p.zahl("editor.ansicht_marken_anzahl", int64(ed.AnsichtMarkenAnzahl), 0, int64(ed.AnsichtStreckenAnzahl))
	p.zahl("editor.ansicht_ort_bahnhoefe", int64(ed.AnsichtOrtBahnhoefe), 1, 100_000)
	p.zahl("editor.ansicht_karte_rand", int64(ed.AnsichtKarteRand), 0, 400)
	p.zahl("editor.ansicht_karte_max_zoom", int64(ed.AnsichtKarteMaxZoom), 5, 17)
	p.zahl("editor.ansicht_abschnitt_max_zoom", int64(ed.AnsichtAbschnittMaxZoom), 5, 17)
	p.zahl("editor.ansicht_gleis_selten", int64(ed.AnsichtGleisSelten), 2, 100_000)
	p.zahl("editor.ansicht_linie_tage", int64(ed.AnsichtLinieTage), 1, int64(max(ed.MaxZeitraumTage, 1)))
	p.zahl("editor.ansicht_linie_wochentage", int64(ed.AnsichtLinieWochentage), 1, 7)
	p.zahl("editor.ansicht_linie_bahnhoefe", int64(ed.AnsichtLinieBahnhoefe), 1, 50)
	p.zahl("editor.ansicht_linie_min_halte", int64(ed.AnsichtLinieMinHalte), 1, 100_000)
	p.zahl("editor.ansicht_verbindungen_anzahl", int64(ed.AnsichtVerbindungenAnzahl), 1, 200)
	p.zahl("editor.ansicht_halte_anzahl", int64(ed.AnsichtHalteAnzahl), 1, 1000)
	if _, err := regexp.Compile(ed.AnsichtSucheZugMuster); err != nil || ed.AnsichtSucheZugMuster == "" {
		p.melde("editor.ansicht_suche_zug_muster = %q ist kein regulärer Ausdruck. Eine Form wie \"(^|\\s)\\d+(\\s|$)\" eintragen (ein Wort nur aus Ziffern).", ed.AnsichtSucheZugMuster)
	}
	p.zahl("editor.ansicht_vergleich_vorgabe", int64(ed.AnsichtVergleichVorgabe), 1, 366)
	for _, n := range ed.AnsichtVergleichAbstaende {
		p.zahl("editor.ansicht_vergleich_abstaende", int64(n), 1, 366)
	}
	p.zahl("editor.ansicht_vergleich_schritt", int64(ed.AnsichtVergleichSchritt), 1, 50)
	p.eins("editor.ansicht_vergleich_art", ed.AnsichtVergleichArt, "senkrecht", "waagerecht", "nebeneinander", "unterschiede")
	p.eins("editor.ansicht_unterschied_kennzahl", ed.AnsichtUnterschiedKennzahl, "verspaetung", "ausfaelle", "ankuenfte")
	p.eins("editor.ansicht_unterschied_messung", ed.AnsichtUnterschiedMessung, "absolut", "relativ")
	p.kommazahl("editor.ansicht_unterschied_absolut", ed.AnsichtUnterschiedAbsolut, 0, 10_000)
	p.kommazahl("editor.ansicht_unterschied_relativ", ed.AnsichtUnterschiedRelativ, 0, 10_000)
	p.eins("editor.ansicht_unterschied_richtung", ed.AnsichtUnterschiedRichtung, "mehr", "weniger", "beide")
	p.zahl("editor.ansicht_unterschied_min_ankuenfte", int64(ed.AnsichtUnterschiedMinAnkuenfte), 1, 10_000)
	p.kommazahl("editor.ansicht_unterschied_basis_min", ed.AnsichtUnterschiedBasisMin, 0.01, 10_000)
	p.zahl("editor.ansicht_unterschied_liste", int64(ed.AnsichtUnterschiedListe), 0, 100)
	p.dauer("editor.ansicht_warnungen_aktuell", ed.AnsichtWarnungenAktuell, 0, 7*24*time.Hour)
	p.dauer("editor.wetter_fenster", ed.WetterFenster, time.Minute, 6*time.Hour)
	if len(ed.WetterSchwere) == 0 {
		p.melde("editor.wetter_schwere ist leer. Mindestens eine Schwere eintragen, etwa [\"Moderate\", \"Severe\", \"Extreme\"].")
	}
	for _, s := range ed.WetterSchwere {
		p.eins("editor.wetter_schwere", s, "Minor", "Moderate", "Severe", "Extreme")
	}

	for name, liste := range map[string][]string{"editor.anlagen_quellen": ed.AnlagenQuellen, "editor.anlagen_ausfall": ed.AnlagenAusfall, "editor.anlagen_typen": ed.AnlagenTypen} {
		if len(liste) == 0 {
			p.melde("%s ist leer. Mindestens einen Eintrag setzen; die Vorgabe steht in deploy/fahrtenschreiber.beispiel.toml.", name)
		}
	}
	for _, t := range ed.AnlagenTypen {
		if teile := strings.Split(t, "|"); len(teile) != 3 || teile[0] == "" || teile[1] == "" || teile[2] == "" {
			p.melde("editor.anlagen_typen: %q hat nicht die Form \"TYP|Name|Mehrzahl\", etwa \"ELEVATOR|Aufzug|Aufzüge\".", t)
		}
	}
	p.zahl("editor.anlagen_feed_tage", int64(ed.AnlagenFeedTage), 1, 366)
	p.zahl("editor.anlagen_feed_max", int64(ed.AnlagenFeedMax), 1, 1000)
	p.zahl("editor.anlagen_umkreis", int64(ed.AnlagenUmkreis), 50, 5000)
	p.zahl("editor.gleiswechsel_min_halte", int64(ed.GleiswechselMinHalte), 1, 1_000_000)
	p.zahl("editor.gleiswechsel_anzahl", int64(ed.GleiswechselAnzahl), 1, 200)
	p.zahl("editor.gleiswechsel_umkreis", int64(ed.GleiswechselUmkreis), 50, 5000)
	p.dauer("editor.leih_rueckblick", ed.LeihRueckblick, 10*time.Minute, 60*24*time.Hour)
	p.zahl("editor.leih_umkreis", int64(ed.LeihUmkreis), 25, 3000)
	for _, a := range ed.LeihArten {
		if teile := strings.SplitN(a, "|", 3); len(teile) != 3 || teile[0] == "" || teile[1] == "" || strings.Trim(teile[2], ", ") == "" {
			p.melde("editor.leih_arten: %q hat nicht die Form \"Name|Mehrzahl|muster,muster\", etwa \"Rad|Räder|bicycle,nextbike\".", a)
		}
	}
	if teile := strings.SplitN(ed.LeihSonst, "|", 2); len(teile) != 2 || teile[0] == "" || teile[1] == "" {
		p.melde("editor.leih_sonst = %q hat nicht die Form \"Name|Mehrzahl\", etwa \"Leihfahrzeug|Leihfahrzeuge\".", ed.LeihSonst)
	}
	p.zahl("editor.leih_raster", int64(ed.LeihRaster), 4, 400)
	p.zahl("editor.leih_max_breite_km", int64(ed.LeihMaxBreiteKm), 1, 2000)
	p.zahl("editor.leih_ab_zoom", int64(ed.LeihAbZoom), 3, 17)
	if len(ed.LeihStunden) == 0 {
		p.melde("editor.leih_stunden ist leer. Mindestens eine Stunde eintragen, etwa [8, 17].")
	}
	for _, h := range ed.LeihStunden {
		p.zahl("editor.leih_stunden", int64(h), 0, 23)
	}
	for _, g := range ed.AnlagenGruende {
		if teile := strings.Split(g, "|"); len(teile) != 2 || teile[0] == "" || teile[1] == "" {
			p.melde("editor.anlagen_gruende: %q hat nicht die Form \"Erläuterung|Text\", etwa \"under construction|Bauarbeiten\".", g)
		}
	}
}

// orteStufe liest eine Stufe "Zoom:Anzahl" aus editor.ansicht_orte_stufen.
func orteStufe(s string) (zoom float64, anzahl int, ok bool) {
	z, n, gefunden := strings.Cut(s, ":")
	zoom, errZ := strconv.ParseFloat(strings.TrimSpace(z), 64)
	anzahl, errN := strconv.Atoi(strings.TrimSpace(n))
	return zoom, anzahl, gefunden && errZ == nil && errN == nil && zoom >= 0 && zoom <= 22 && anzahl >= 0
}
