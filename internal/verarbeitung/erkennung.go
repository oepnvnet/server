package verarbeitung

import (
	"encoding/json"
	"fmt"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"time"
)

// fingerabdruck bildet einen Hash über die Werte; Zeiger zählen mit ihrem Ziel, nil als „-“.
// Häufige Typen schreiben ihre Bytes direkt; fmt kostete 16 % der CPU (Profil 06.10.2026).
func fingerabdruck(werte ...any) uint64 {
	h := fnvBasis
	var b []byte
	for _, w := range werte {
		b = b[:0]
		switch v := w.(type) {
		case string:
			h.text(v)
		case []byte:
			h.roh(v)
		case json.RawMessage:
			h.roh(v)
		case []string:
			for _, s := range v {
				h.text(s)
				h.roh([]byte{1})
			}
		case bool:
			b = strconv.AppendBool(b, v)
		case int:
			b = strconv.AppendInt(b, int64(v), 10)
		case int32:
			b = strconv.AppendInt(b, int64(v), 10)
		case int64:
			b = strconv.AppendInt(b, v, 10)
		case uint8:
			b = strconv.AppendUint(b, uint64(v), 10)
		case uint16:
			b = strconv.AppendUint(b, uint64(v), 10)
		case uint32:
			b = strconv.AppendUint(b, uint64(v), 10)
		case uint64:
			b = strconv.AppendUint(b, v, 10)
		case float32:
			b = strconv.AppendFloat(b, float64(v), 'g', -1, 32)
		case float64:
			b = strconv.AppendFloat(b, v, 'g', -1, 64)
		case time.Time:
			b = strconv.AppendInt(b, v.UnixMilli(), 10)
		case nil:
			b = append(b, '-')
		case *time.Time:
			b = zeigerWert(b, v, func(b []byte, t time.Time) []byte { return strconv.AppendInt(b, t.UnixMilli(), 10) })
		case *float64:
			b = zeigerWert(b, v, func(b []byte, f float64) []byte { return strconv.AppendFloat(b, f, 'g', -1, 64) })
		case *float32:
			b = zeigerWert(b, v, func(b []byte, f float32) []byte { return strconv.AppendFloat(b, float64(f), 'g', -1, 32) })
		case *int32:
			b = zeigerWert(b, v, func(b []byte, i int32) []byte { return strconv.AppendInt(b, int64(i), 10) })
		case *uint32:
			b = zeigerWert(b, v, func(b []byte, i uint32) []byte { return strconv.AppendUint(b, uint64(i), 10) })
		case *uint16:
			b = zeigerWert(b, v, func(b []byte, i uint16) []byte { return strconv.AppendUint(b, uint64(i), 10) })
		default:
			if r := reflect.ValueOf(w); r.Kind() == reflect.Pointer {
				if r.IsNil() {
					b = append(b, '-')
				} else {
					b = strconv.AppendUint(b, fingerabdruck(r.Elem().Interface()), 16)
				}
			} else {
				b = fmt.Append(b, w)
			}
		}
		b = append(b, 0)
		h.roh(b)
	}
	return uint64(h)
}

func zeigerWert[T any](b []byte, v *T, schreibe func([]byte, T) []byte) []byte {
	if v == nil {
		return append(b, '-')
	}
	return schreibe(b, *v)
}

// fnv64 ist FNV-1a über 64 Bit, ohne Umweg über hash.Hash (keine Kopie von Texten).
type fnv64 uint64

const fnvBasis fnv64 = 14695981039346656037

func (f *fnv64) text(s string) {
	for i := 0; i < len(s); i++ {
		*f = (*f ^ fnv64(s[i])) * 1099511628211
	}
}

func (f *fnv64) roh(b []byte) {
	for _, c := range b {
		*f = (*f ^ fnv64(c)) * 1099511628211
	}
}

func (f *fnv64) trenner() { *f = (*f ^ 0xff) * 1099511628211 }

func (f *fnv64) zahl(v uint64) {
	for range 8 {
		*f = (*f ^ fnv64(v&0xff)) * 1099511628211
		v >>= 8
	}
}

// schluessel bildet aus den Teilen eines Schlüssels einen 64-Bit-Hash. GTFS-RT und IRIS merken sich Millionen
// Schlüssel (delfi_original_rt rund 12 Millionen über drei Betriebstage); als Text mit dem Namen der Quelle belegten sie
// rund 70 Byte je Eintrag, als Hash rund 20. Eine Kollision ist bei 12 Millionen Schlüsseln unwahrscheinlich (etwa 1 zu
// 250.000) und unterdrückte höchstens eine Änderungszeile.
func schluessel(teile ...string) uint64 {
	h := fnvBasis
	for _, t := range teile {
		h.text(t)
		h.trenner()
	}
	return uint64(h)
}

// bestand merkt sich je Strom die Fingerabdrücke der Einträge aus der letzten Antwort.
// Damit erkennen Parser Änderungen und Einträge, die verschwunden sind.
type bestand map[string]map[string]uint64

// runde vergleicht eine neue Antwort eines Stroms mit der vorigen.
type runde struct {
	b       bestand
	strom   string
	alt     map[string]uint64
	aktuell map[string]uint64
}

func (b bestand) runde(strom string) *runde {
	alt := b[strom]
	return &runde{b: b, strom: strom, alt: alt, aktuell: make(map[string]uint64, len(alt))}
}

// geaendert meldet, ob der Eintrag neu ist oder sich seit der vorigen Antwort geändert hat.
func (r *runde) geaendert(schluessel string, fa uint64) bool {
	if bisher, ok := r.aktuell[schluessel]; ok && bisher == fa {
		return false // doppelt in derselben Antwort
	}
	r.aktuell[schluessel] = fa
	alt, ok := r.alt[schluessel]
	return !ok || alt != fa
}

// ende liefert die Einträge der vorigen Antwort, die jetzt fehlen (sortiert), und merkt sich die neue.
func (r *runde) ende() []string {
	var weg []string
	for s := range r.alt {
		if _, ok := r.aktuell[s]; !ok {
			weg = append(weg, s)
		}
	}
	slices.Sort(weg)
	r.b[r.strom] = r.aktuell
	return weg
}

// flexZahl liest eine Zahl, die als Zahl oder als Text vorliegt.
func flexZahl(raw json.RawMessage) *float64 {
	s := strings.Trim(strings.TrimSpace(string(raw)), `"`)
	if s == "" || s == "null" {
		return nil
	}
	f, err := strconv.ParseFloat(s, 64)
	if err != nil {
		return nil
	}
	return &f
}

func flexUint32(raw json.RawMessage) *uint32 {
	f := flexZahl(raw)
	if f == nil || *f < 0 {
		return nil
	}
	return zeiger(uint32(*f))
}

func flexFloat32(raw json.RawMessage) *float32 {
	f := flexZahl(raw)
	if f == nil {
		return nil
	}
	return zeiger(float32(*f))
}

// flexBool liest true, 1 und "true" als wahr.
func flexBool(raw json.RawMessage) uint8 {
	switch strings.ToLower(strings.Trim(strings.TrimSpace(string(raw)), `"`)) {
	case "true", "1":
		return 1
	}
	return 0
}

// flexZeit liest Unix-Sekunden oder einen Zeitstempel nach RFC 3339; zone gilt für Angaben ohne Zone.
func flexZeit(raw json.RawMessage, zone *time.Location) *time.Time {
	s := strings.TrimSpace(string(raw))
	if s == "" || s == "null" {
		return nil
	}
	if !strings.HasPrefix(s, `"`) {
		if f, err := strconv.ParseFloat(s, 64); err == nil && f > 0 {
			return zeiger(time.Unix(int64(f), 0).UTC())
		}
		return nil
	}
	var t string
	if json.Unmarshal(raw, &t) != nil {
		return nil
	}
	return textZeit(t, zone)
}

// textZeit liest die Zeitformen der Kontextquellen.
func textZeit(s string, zone *time.Location) *time.Time {
	s = strings.TrimSpace(s)
	if s == "" {
		return nil
	}
	if zone == nil {
		zone = time.UTC
	}
	for _, f := range []string{time.RFC3339Nano, "2006-01-02T15:04:05.000-0700", "2006-01-02T15:04:05-0700"} {
		if t, err := time.Parse(f, s); err == nil {
			return zeiger(t.UTC())
		}
	}
	for _, f := range []string{"2006-01-02T15:04:05", "02.01.2006 15:04", "02.01.2006", "2006-01-02"} {
		if t, err := time.ParseInLocation(f, s, zone); err == nil {
			return zeiger(t.UTC())
		}
	}
	return nil
}
