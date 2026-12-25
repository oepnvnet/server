package vertrag

import (
	"fmt"
	"reflect"
	"strings"
	"unicode"
)

// steuert meldet Zeichen, die ein Terminal steuern oder die Schreibrichtung umkehren. In Namen aus den Feeds haben sie nichts
// verloren: Damit ließe sich Text fälschen, den jemand auf seinem Rechner liest.
func steuert(r rune) bool { return unicode.IsControl(r) || unicode.Is(unicode.Bidi_Control, r) }

// Sauber ersetzt solche Zeichen durch Leerzeichen, auch Zeilenumbrüche und Tabulatoren.
func Sauber(s string) string {
	return strings.Map(func(r rune) rune {
		if steuert(r) {
			return ' '
		}
		return r
	}, s)
}

// SauberJSON schreibt sie in gültigem JSON als \u009b: derselbe Wert, aber ohne Wirkung im Terminal. Umbrüche zwischen den
// Feldern bleiben.
func SauberJSON(roh []byte) []byte {
	var b strings.Builder
	for _, r := range string(roh) {
		if steuert(r) && r != '\n' && r != '\r' && r != '\t' {
			fmt.Fprintf(&b, `\u%04x`, r)
			continue
		}
		b.WriteRune(r)
	}
	return []byte(b.String())
}

// SaubereTexte reinigt jeden Text in der Antwort v, einem Zeiger auf einen der Typen dieses Pakets.
func SaubereTexte(v any) { reinige(reflect.ValueOf(v)) }

func reinige(v reflect.Value) {
	switch v.Kind() {
	case reflect.Pointer:
		if !v.IsNil() {
			reinige(v.Elem())
		}
	case reflect.Slice:
		for i := range v.Len() {
			reinige(v.Index(i))
		}
	case reflect.Struct:
		if v.Type() == zeitTyp {
			return
		}
		for i := range v.NumField() {
			reinige(v.Field(i))
		}
	case reflect.String:
		v.SetString(Sauber(v.String()))
	}
}
