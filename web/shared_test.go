package web

import (
	"os"
	"slices"
	"strings"
	"testing"

	"peerloom/internal/country"
)

// The chooser offers exactly the countries that the server accepts.
func TestCountriesAreThoseOfTheServer(t *testing.T) {
	text, err := os.ReadFile("src/lib/countries.ts")
	if err != nil {
		t.Fatal(err)
	}
	_, rest, _ := strings.Cut(string(text), "export const countries = `")
	list, _, _ := strings.Cut(rest, "`")
	codes := strings.Fields(list)
	var known []string
	for a := 'A'; a <= 'Z'; a++ {
		for b := 'A'; b <= 'Z'; b++ {
			if c := string(a) + string(b); country.Known(c) {
				known = append(known, c)
			}
		}
	}
	slices.Sort(codes)
	if len(known) != 249 || !slices.Equal(codes, known) {
		t.Errorf("the interface has %d countries, the server %d", len(codes), len(known))
	}
}
