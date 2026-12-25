package api

import (
	"slices"
	"time"

	"github.com/oepnvnet/server/internal/api/vertrag"
)

// herkunft ist eine Quelle samt den Namen, unter denen sie in den Einstellungen steht ([quellen.<name>]).
type herkunft struct {
	vertrag.Quelle
	schluessel []string
}

const (
	ccBy      = "CC BY 4.0"
	ccByURL   = "https://creativecommons.org/licenses/by/4.0/deed.de"
	ccBySa    = vertrag.Lizenz
	ccBySaURL = vertrag.LizenzURL
)

// quellen nennt jede Quelle, aus der Antworten der API entstehen, mit der Lizenz, die ihr Anbieter nennt (nachgesehen am
// 24.12.2026 auf den verlinkten Seiten; NAH.SH und der Fahrplan des VBN nach den Angaben in einstellungen/vorgaben.go, FaSta
// nach der Lizenzbeschreibung im DB API Marketplace, 25.12.2026).
// DELFI nennt keine Version, der Link führt zur aktuellen. Zum Zugang von IRIS ohne Schlüssel nennt die Bahn keine Lizenz
// (CC BY 4.0 gilt für dieselben Daten im DB API Marketplace); das steht so in der Antwort, statt eine zu erfinden. Kommt
// eine Quelle dazu, die die API nutzt, gehört sie hierher.
var quellen = []herkunft{
	{vertrag.Quelle{Name: "DELFI", Inhalt: "Fahrplan für ganz Deutschland", Lizenz: "CC BY", LizenzURL: ccByURL, Nennung: "DELFI e. V.", URL: "https://www.opendata-oepnv.de/"}, []string{"delfi_original_gtfs"}},
	{vertrag.Quelle{Name: "DELFI", Inhalt: "Echtzeit für ganz Deutschland", Lizenz: "CC BY-SA", LizenzURL: ccBySaURL, Nennung: "DELFI e. V.", URL: "https://mobilithek.info/offers/858688352316981248"}, []string{"delfi_original_rt"}},
	{vertrag.Quelle{Name: "gtfs.de", Inhalt: "Echtzeit für ganz Deutschland, wo DELFI keine hat", Lizenz: ccBySa, LizenzURL: ccBySaURL, Nennung: "gtfs.de", URL: "https://gtfs.de/de/realtime/"}, []string{"gtfsde_rt"}},
	{vertrag.Quelle{Name: "VBB", Inhalt: "Echtzeit in Berlin und Brandenburg", Lizenz: ccBy, LizenzURL: ccByURL, Nennung: "VBB Verkehrsverbund Berlin-Brandenburg GmbH", URL: "https://production.gtfsrt.vbb.de/"}, []string{"vbb_rt"}},
	{vertrag.Quelle{Name: "VBN und Connect", Inhalt: "Echtzeit und fehlende Zeiten in Bremen und Niedersachsen", Lizenz: ccBySa, LizenzURL: ccBySaURL, Nennung: "VBN, Connect Fahrplanauskunft GmbH", URL: "https://www.vbn.de/service/entwicklerinfos"}, []string{"vbn_rt", "vbn_gtfs"}},
	{vertrag.Quelle{Name: "NAH.SH", Inhalt: "Fehlende Zeiten in Schleswig-Holstein", Lizenz: ccBy, LizenzURL: ccByURL, Nennung: "NAH.SH", URL: "https://www.opendata-oepnv.de/"}, []string{"nahsh_gtfs"}},
	{vertrag.Quelle{Name: "Deutsche Bahn, IRIS", Inhalt: "Zeiten, Ausfälle und Gleise der Züge an Bahnhöfen", Lizenz: "vom Anbieter nicht angegeben", Nennung: "Deutsche Bahn (IRIS)", URL: "https://iris.noncd.db.de/"}, []string{"iris"}},
	{vertrag.Quelle{Name: "Deutsche Bahn, FaSta", Inhalt: "Aufzüge und Rolltreppen", Lizenz: ccBy, LizenzURL: ccByURL, Nennung: "Deutsche Bahn AG", URL: "https://developers.deutschebahn.com/db-api-marketplace/apis/product/fasta"}, []string{"fasta"}},
	{vertrag.Quelle{Name: "DB InfraGO, OpenStation", Inhalt: "Bahnhöfe der Aufzüge und Rolltreppen", Lizenz: "CC0 1.0", LizenzURL: "https://creativecommons.org/publicdomain/zero/1.0/deed.de", URL: "https://github.com/dbinfrago/openstation-docs"}, []string{"openstation_netex"}},
	{vertrag.Quelle{Name: "Bundesamt für Kartographie und Geodäsie", Inhalt: "Grenzen der Gemeinden, Kreise und Länder", Lizenz: "dl-de/by-2-0", LizenzURL: "https://www.govdata.de/dl-de/by-2-0", Nennung: "GeoBasis-DE / BKG", URL: "https://gdz.bkg.bund.de/"}, nil},
}

// kurzeNennung steht in jeder Antwort: Lizenz, Ausnahme und die Adresse, unter der alle Quellen stehen.
func (a *API) kurzeNennung() string {
	return "Daten: oepnv.net, " + vertrag.Lizenz + ", Quellen: " + a.adresse + vertrag.Finde("daten").Pfad() + ". " + vertrag.OhneLizenz
}

// nennung ist der Text, mit dem Nutzer der API ihre Pflicht zur Namensnennung erfüllen.
func (a *API) nennung() string {
	namen := ""
	var schon []string
	for _, q := range quellen {
		if q.Nennung == "" || slices.Contains(schon, q.Nennung) {
			continue
		}
		schon = append(schon, q.Nennung)
		if namen != "" {
			namen += ", "
		}
		namen += q.Nennung
	}
	return "Daten: oepnv.net (" + a.adresse + "), bearbeitet, aus Daten von " + namen + ". Lizenz: " + vertrag.Lizenz + ", " + vertrag.LizenzURL + ". " + vertrag.OhneLizenz
}

func quellenMitStand(stand map[string]time.Time, zone *time.Location) []vertrag.Quelle {
	aus := make([]vertrag.Quelle, len(quellen))
	for i, q := range quellen {
		aus[i] = q.Quelle
		for _, s := range q.schluessel {
			if t, ok := stand[s]; ok && !t.IsZero() && (aus[i].Stand == nil || t.After(*aus[i].Stand)) {
				t = t.In(zone).Truncate(time.Second)
				aus[i].Stand = &t
			}
		}
	}
	return aus
}
