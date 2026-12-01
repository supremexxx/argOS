package ingestion

import (
	"regexp"
	"strings"
	"testing"
)

// The reference matches primitives with this expression.
var referencePrimitive = regexp.MustCompile(`^(?:true|false|null|-?(?:0|[1-9][0-9]*)(?:\.[0-9]+)?(?:[eE][+-]?[0-9]+)?)`)

func FuzzPrimitive(f *testing.F) {
	for _, seed := range []string{"", "-", "0", "01", "-0.5e+3,", "1.", "1.e3", "1e", "1e+", "12abc", "true", "tru", "nullx", "false]", ".5", "+1", "9E-9"} {
		f.Add(seed)
	}
	f.Fuzz(func(t *testing.T, text string) {
		if want, got := len(referencePrimitive.FindString(text)), primitive([]byte(text)); want != got {
			t.Fatalf("%q: %d, want %d", text, got, want)
		}
	})
}

func TestUnpairedSurrogates(t *testing.T) {
	// Each name is a list of UTF-16 code units, spelled as JSON escapes.
	for units, want := range map[string]bool{"0061": false, "d83d de00": false, "d800": true, "dc00": true, "d800 0061": true, "d800 d800": true, "de00 d83d": true} {
		token := `"`
		for _, unit := range strings.Fields(units) {
			token += string(rune(92)) + "u" + unit
		}
		key, err := keyUnits([]byte(token + `"`))
		if err != nil || unpaired(key) != want {
			t.Error(units, err)
		}
	}
}
