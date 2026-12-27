package vertrag

// Lizenz ist die Lizenz, unter der oepnv.net seine Daten weitergibt.
const (
	Lizenz    = "CC BY-SA 4.0"
	LizenzURL = "https://creativecommons.org/licenses/by-sa/4.0/deed.de"
)

// OhneLizenz nimmt aus, was wir nicht lizenzieren können: Zum Zugang von IRIS ohne Schlüssel nennt die Bahn keine Lizenz.
const OhneLizenz = "Die Daten der Deutschen Bahn (IRIS) kommen ohne Lizenzangabe und fallen nicht unter diese Lizenz."

// LizenzText sagt, unter welcher Lizenz die Daten stehen und wen man nennt. wo liefert den vollständigen Text der Nennung.
func LizenzText(wo string) string {
	return "Die Daten von oepnv.net stehen unter " + Lizenz + ". Wer sie weitergibt, nennt oepnv.net und die Quellen; den Text dafür liefert " + wo + ". " + OhneLizenz
}

// Herkunft steht in jeder Antwort mit Daten. Daten nennt an ihrer Stelle jede Quelle einzeln.
type Herkunft struct {
	Nennung string `json:"nennung" doc:"Diesen Text nennen, wenn du die Daten zeigst oder weitergibst; er nennt auch die Lizenz"`
}

// Nenne setzt die Nennung.
func (h *Herkunft) Nenne(text string) { h.Nennung = text }
