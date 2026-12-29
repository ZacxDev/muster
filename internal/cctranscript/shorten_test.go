package cctranscript

import (
	"fmt"
	"math/rand"
	"strings"
	"testing"

	"github.com/ZacxDev/muster/internal/redact"
)

var redacting = Redacting(redact.Secrets)

// Whatever is shown of a text much longer than its cap is what redacting ALL of
// it would show there, for secrets up to shortenSecret long, standing anywhere,
// one after another or alone.
func TestWhatIsShownIsWhatRedactingTheWholeWouldShow(t *testing.T) {
	r := rand.New(rand.NewSource(1))
	for range 300 {
		max := []int{80, 256, 4096}[r.Intn(3)]
		var b strings.Builder
		for b.Len() < max+3*shortenReach {
			switch n := []int{8, 60, 900, shortenSecret - 40}[r.Intn(4)]; r.Intn(4) {
			case 0:
				fmt.Fprintf(&b, "--password '%s' ", strings.Repeat("S3", n/2))
			case 1:
				fmt.Fprintf(&b, "https://u:%s@h.example.test/x ", strings.Repeat("S3", n/2))
			case 2:
				b.WriteString("pwd=S3S3 ") // its mark is longer than it
			default:
				b.WriteString(strings.Repeat("words ", n/6))
			}
		}
		got, ok := strings.CutSuffix(redacting.Text(b.String(), max), "…")
		if !ok || len(got) > max-3 {
			t.Fatalf("%d bytes for a cap of %d, cut %v", len(got), max, ok)
		}
		if whole := redact.Secrets(b.String()); !strings.HasPrefix(whole, got) || strings.Contains(got, "S3") {
			t.Fatalf("shown at %d:\n%q", max, got)
		}
	}
}

// A text with no secret near its start is cut where Cap cuts it, to the byte;
// the zero Shortener is Cap itself.
func TestATextWithNothingToRedactIsCutAsBefore(t *testing.T) {
	long := strings.Repeat("é words ", 8000) + "--password 'far beyond' "
	for _, max := range []int{64, 256, 4096} {
		if got := redacting.Text(long, max); got != Cap(long, max) {
			t.Errorf("at %d: %q", max, got)
		}
		if got := (Shortener{}).Text("--password 'x' "+long, max); got != Cap("--password 'x' "+long, max) {
			t.Errorf("the zero value at %d: %q", max, got)
		}
	}
	if got := redacting.Input(`{"b":1.50,"a":"x"}`); got != `{"b":1.50,"a":"x"}` {
		t.Errorf("an input with nothing to redact was rewritten: %s", got)
	}
}

// What a longer secret does is not covered, and is written down here: one whose
// pattern needs its end is shown; a key block, whose does not, is not.
func TestASecretLongerThanTheReach(t *testing.T) {
	if got := redacting.Text("--password '"+strings.Repeat("S3", shortenReach)+"'", 40); !strings.Contains(got, "S3") {
		t.Errorf("a quoted secret of %d bytes is redacted now: say so in Shortener's comment: %q", 2*shortenReach, got)
	}
	key := "-----BEGIN " + "RSA PRIVATE KEY-----\n" + strings.Repeat("S3S3\n", shortenReach) + "-----END " + "RSA PRIVATE KEY-----"
	if got := redacting.Text(key, 40); got != "«redacted»…" {
		t.Errorf("a long key block: %q", got)
	}
}

func TestAnInputsStringsAreRedactedAsTheirNamesSay(t *testing.T) {
	for in, want := range map[string]string{
		`{"password":"correct horse","n":1}`:                 `{"n":1,"password":"«redacted»"}`,
		`{"env":{"api_key":"plain words"},"q":"tea"}`:        `{"env":{"api_key":"«redacted»"},"q":"tea"}`,
		`{"args":["--password 'a b'","ok"]}`:                 `{"args":["--password «redacted»","ok"]}`,
		`["--password 'a b'"]`:                               `["--password «redacted»"]`,
		`{"password":"","token_count":3,"file_path":"/w/x"}`: `{"password":"","token_count":3,"file_path":"/w/x"}`,
		`--password 'a b'`:                                   `--password «redacted»`,
		``:                                                   ``,
	} {
		if got := redacting.Input(in); got != want {
			t.Errorf("Input(%s)\n got %s\nwant %s", in, got, want)
		}
	}
	if got := redacting.Target("mcp__db__open", `{"password":"correct horse"}`); got != "«redacted»" {
		t.Errorf("a target that is a credential: %q", got)
	}
}

// The cost is the cap's, not the text's: a 30 MiB result costs what a small one does.
func TestTheCostIsBoundedByTheCap(t *testing.T) {
	read := 0
	c := Redacting(func(s string) string { read += len(s); return redact.Secrets(s) })
	huge := "--password 'a b' " + strings.Repeat("output of a build ", 30<<20/18)
	if got := c.Text(huge, MaxOutput); !strings.HasPrefix(got, "--password «redacted» output") || len(got) > MaxOutput {
		t.Fatalf("%.60q, %d bytes", got, len(got))
	}
	if read > 2*(MaxOutput+shortenReach) {
		t.Errorf("read %d bytes of %d", read, len(huge))
	}
}

// A name in an input can be a secret as well as a value: at the top, inside, in
// an input sent whole and in one that is cut.
func TestAnInputsNamesAreRedacted(t *testing.T) {
	token := "gh" + "p_" + strings.Repeat("a1B2", 9)
	c := Redacting(redact.Secrets)
	for _, tc := range []struct{ name, in, want string }{
		{"at the top, its value with it", `{"` + token + `":"on"}`, `{"«redacted»":"«redacted»"}`},
		{"over a number", `{"` + token + `":1}`, `{"«redacted»":1}`},
		{"inside", `{"a":{"` + token + `":true}}`, `{"a":{"«redacted»":true}}`},
		{"in a list", `[{"` + token + `":1}]`, `[{"«redacted»":1}]`},
		{"in a cut input", `{"a":"` + strings.Repeat("b", 3000) + `","` + token + `":1}`, `{"a":"` + strings.Repeat("b", 253) + `…","«redacted»":1}`},
	} {
		if got := c.Input(tc.in); got != tc.want {
			t.Errorf("%s: %s, want %s", tc.name, got, tc.want)
		}
	}
}
