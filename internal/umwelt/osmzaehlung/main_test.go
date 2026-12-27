package main

import (
	"testing"

	"github.com/oepnvnet/server/internal/gleise"
)

// Eine Kreuzung mit vier Ampeln und ein Übergang über zwei Gleise sind je eine Stelle, die nächste Kreuzung eine eigene.
func TestStellen(t *testing.T) {
	kreuzung := []gleise.Punkt{{51.31270, 9.47970}, {51.31290, 9.47990}, {51.31310, 9.47970}, {51.31290, 9.47950}}
	if n := len(stellen(kreuzung, 40)); n != 1 {
		t.Errorf("Kreuzung: %d Stellen", n)
	}
	if n := len(stellen(append(kreuzung, gleise.Punkt{51.31450, 9.47970}), 40)); n != 2 {
		t.Errorf("mit der nächsten Kreuzung: %d Stellen", n)
	}
}
