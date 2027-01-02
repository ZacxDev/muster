package redact

import (
	"math/rand"
	"strings"
	"testing"
)

// TestEachSecretShapeIsRedacted: each secret shape the
// summary may carry is replaced by «redacted» — the WHOLE output pinned, so a
// redaction that eats the command around it fails too — and look-alikes that
// are not secrets are left as they are. None of the values below is anyone's.
func TestEachSecretShapeIsRedacted(t *testing.T) {
	for _, c := range []struct{ in, want string }{
		// The curl from the audit: a header, userinfo and a token query param.
		{`curl -H "Authorization: Bearer ghp_0123abcd9" https://ci:hunter22@api.example.test/v1/x?page=2&token=abc123`,
			`curl -H "Authorization: «redacted»" https://«redacted»@api.example.test/v1/x?page=2&token=«redacted»`},
		{`curl -H 'Proxy-Authorization: Basic dXNlcjpwYXNz' https://example.test`, `curl -H 'Proxy-Authorization: «redacted»' https://example.test`},
		{`http GET example.test "Authorization:token deadbeef42"`, `http GET example.test "Authorization:«redacted»"`},
		{`grpcurl -H bearer eyJhbGciOi.J9x.y1 example.test:443`, `grpcurl -H bearer «redacted» example.test:443`},
		{`mysql -u app -p s3cret -h db`, `mysql -u app -p «redacted» -h db`},
		{`tool --password=hunter2 --token "abc def" --api-key 'k1'`, `tool --password=«redacted» --token «redacted» --api-key «redacted»`},
		{`curl -u admin:pa55 https://example.test`, `curl -u «redacted» https://example.test`},
		{`AWS_SECRET_ACCESS_KEY=wJalr42 PGPASSWORD='p w' API_TOKEN="t0k" make deploy`, `AWS_SECRET_ACCESS_KEY=«redacted» PGPASSWORD=«redacted» API_TOKEN=«redacted» make deploy`},
		{`export OPENAI_API_KEY=sk-proj-abcdef1234567890`, `export OPENAI_API_KEY=«redacted»`},
		{`echo sk-live-abcdef123456 xoxb-12345678 glpat-abcdefghij12 ghp_0123abcd9`, `echo «redacted» «redacted» «redacted» «redacted»`},
		{`git push https://x:github_pat_11AAAAAAA0abcdefghij@github.example.test/o/r`, `git push https://«redacted»@github.example.test/o/r`},
		{`aws configure set aws_access_key_id AKIAIOSFODNN7EXA`, `aws configure set aws_access_key_id «redacted»`},
		{`muster login mst_abcdef123456 mmt_abcdef123456 mpl_abcdef123456`, `muster login «redacted» «redacted» «redacted»`},
		{`wget "https://cdn.example.test/f?X-Amz-Signature=abcd1234&sig=zz9&api_key=k&v=3"`, `wget "https://cdn.example.test/f?X-Amz-Signature=«redacted»&sig=«redacted»&api_key=«redacted»&v=3"`},
		// Not secrets: left alone.
		{`npm publish --tag next`, `npm publish --tag next`},
		{`git add -u && ps -u root`, `git add -u && ps -u root`},
		{`a basic approach with Bearer tokens`, `a basic approach with Bearer tokens`},
		{`Edit internal/api/x.go`, `Edit internal/api/x.go`},
		{`go test ./internal/mirrorhost -run TestRisky`, `go test ./internal/mirrorhost -run TestRisky`},
	} {
		if got := Secrets(c.in); got != c.want {
			t.Errorf("redact(%q)\n got %q\nwant %q", c.in, got, c.want)
		}
	}
}

// TestFlagRightAfterABareShortFlagIsRedacted: a secret flag that comes right
// after a bare -u or -p (one with no value of its own) has its value redacted
// too. The flag pattern once took the second flag as the first one's value,
// and the match consumed it, so the value after it was never looked at.
func TestFlagRightAfterABareShortFlagIsRedacted(t *testing.T) {
	for _, c := range []struct{ in, want string }{
		{`tool -u --token t0kval9 -v`, `tool -u --token «redacted» -v`},
		{`mysql -p --password pw4val -h db`, `mysql -p --password «redacted» -h db`},
		{`mysql -u -p s3cret -h db`, `mysql -u -p «redacted» -h db`},
		{`tool -U --API-KEY k3yval7`, `tool -U --API-KEY «redacted»`},
		// Controls that were already redacted: a word between the flags.
		{`tool -u admin --token t0kval9 -v`, `tool -u admin --token «redacted» -v`},
		{`mysql -u app -p s3cret -h db`, `mysql -u app -p «redacted» -h db`},
	} {
		if got := Secrets(c.in); got != c.want {
			t.Errorf("Secrets(%q)\n got %q\nwant %q", c.in, got, c.want)
		}
	}
}

// shapeCorpus is every input TestEachSecretShapeIsRedacted pins, and a few
// spellings only the patterns' case folding matches.
var shapeCorpus = []string{
	`curl -H "Authorization: Bearer ghp_0123abcd9" https://ci:hunter22@api.example.test/v1/x?page=2&token=abc123`,
	`curl -H 'Proxy-Authorization: Basic dXNlcjpwYXNz' https://example.test`,
	`http GET example.test "Authorization:token deadbeef42"`,
	`grpcurl -H bearer eyJhbGciOi.J9x.y1 example.test:443`,
	`mysql -u app -p s3cret -h db`,
	`tool --password=hunter2 --token "abc def" --api-key 'k1'`,
	`curl -u admin:pa55 https://example.test`,
	`AWS_SECRET_ACCESS_KEY=wJalr42 PGPASSWORD='p w' API_TOKEN="t0k" make deploy`,
	`export OPENAI_API_KEY=sk-proj-abcdef1234567890`,
	`echo sk-live-abcdef123456 xoxb-12345678 glpat-abcdefghij12 ghp_0123abcd9`,
	`git push https://x:github_pat_11AAAAAAA0abcdefghij@github.example.test/o/r`,
	`aws configure set aws_access_key_id AKIAIOSFODNN7EXA`,
	`muster login mst_abcdef123456 mmt_abcdef123456 mpl_abcdef123456`,
	`wget "https://cdn.example.test/f?X-Amz-Signature=abcd1234&sig=zz9&api_key=k&v=3"`,
	`npm publish --tag next`, `git add -u && ps -u root`, `a basic approach with Bearer tokens`,
	// Case folding: upper case, the Kelvin sign (folds with k) and the long
	// s (folds with s) — each matched by a (?i) pattern.
	`AUTHORIZATION: BEARER ABC123DEF`, `MYSQL -P S3CRET`, "API_\u212aEY=v4lue", `PAſſWORD=hunter2`, `https://x.example.test/?ſig=abc9`,
	"api_\u212aey=v4lue", "BAſIC dXNlcjpwYXNz42",
	// One input per literal the filter looks for, so dropping any one of
	// them from the filter is seen.
	`X_SECRET=s1`, `X_PASSWD=s2`, `X_PWD=s3`,
	`https://h.example.test/?tokenx=a1`, `https://h.example.test/?keyx=a2`, `https://h.example.test/?secretx=a3`,
	`https://h.example.test/?passx=a4`, `https://h.example.test/?authx=a5`, `https://h.example.test/?sigx=a6`,
	`gho_abcdef123`, `ghu_abcdef123`, `ghs_abcdef123`, `ghr_abcdef123`, `github_pat_abcdef123`,
	`xoxa-12345678`, `xoxp-12345678`, `xoxo-12345678`, `xoxs-12345678`, `xoxr-12345678`,
	`Basic dXNlcjpwYXNz42`,
}

// TestTheFilterNeverChangesWhatIsRedacted: Secrets (each pattern skipped when
// the literal it needs is absent) and secrets with every pattern run agree on
// every shape, its case-folded spellings, and many random mixtures of them
// with prose — so the filter is a cost saving, never a change of what is
// redacted.
func TestTheFilterNeverChangesWhatIsRedacted(t *testing.T) {
	corpus := append([]string(nil), shapeCorpus...)
	frag := append(append([]string(nil), corpus...), "the quick brown fox", "x=1", "a@b", "://", "--", "-p", "key", "Token", "=", " ", "\n",
		// The sharper tests' edges (redact.go's afterAny, hasFlag,
		// hasDiscordRun): each separator the patterns allow between the word
		// and what follows it, quotes, a flag at the start and after each kind
		// of space, and token runs either side of 24 before a dot.
		"\t", "\r", "\f", "\v", ":", "'", `"`, "?", "&", ";", ".", "-", "_", "PASSWORD", "api_key", "apiKey", "Signature",
		"--TOKEN", "-U", "--pass", "\t-p", "\n--secret", "M"+strings.Repeat("a", 22), "N"+strings.Repeat("b0", 12), "O"+strings.Repeat("Z", 27),
		strings.Repeat("x", 6), strings.Repeat("y", 30),
		// reAssignSp with each kind of space either side of the "=".
		"TOKEN =\t'v4l'", "api_key=\n\"v9\"", "pwd\f=\r'x1'", "secret\t= \"s3\"",
		// reYAMLSecret with spaces and tabs before its ":".
		"password \t: FAKE1", "apikey\t:x2", "token  :'t3'",
		// reDiscord at its shortest (a 24-byte run before the first dot) and
		// at its longest (28), whole.
		"M"+strings.Repeat("q", 23)+".FAKE00."+strings.Repeat("w", 27), "O"+strings.Repeat("Q", 27)+".FAKE001."+strings.Repeat("W", 40))
	r := rand.New(rand.NewSource(1))
	for i := 0; i < 20000; i++ {
		var b strings.Builder
		for j := r.Intn(6); j >= 0; j-- {
			f := frag[r.Intn(len(frag))]
			if r.Intn(4) == 0 && len(f) > 2 { // a slice of a shape, cut anywhere
				a := r.Intn(len(f))
				f = f[a : a+r.Intn(len(f)-a)+1]
			}
			b.WriteString(f)
		}
		corpus = append(corpus, b.String())
	}
	differ := 0
	for _, c := range corpus {
		if got, want := Secrets(c), secrets(c, false, nil); got != want {
			t.Errorf("filtered %q\n got %q\nwant %q", c, got, want)
		}
		if secrets(c, false, nil) != c {
			differ++
		}
	}
	// CONTROL: the corpus exercises redaction, not just prose.
	if differ < 1000 {
		t.Fatalf("only %d of %d inputs had anything redacted", differ, len(corpus))
	}
}

// TestEveryAlternativeOfTheSharedWordListsIsRedacted spells, from a LITERAL
// list here (not the slices in redact.go, which it is checking), a secret in
// every form each word list builds — spaced assignment, YAML, flag, query
// parameter — and pins the whole redacted output. Deleting a word from
// redact.go's list removes it from the pattern and its filter alike
// (alternatives), and this test is what then goes red.
func TestEveryAlternativeOfTheSharedWordListsIsRedacted(t *testing.T) {
	var cases []struct{ in, want string }
	add := func(in, want string) { cases = append(cases, struct{ in, want string }{in, want}) }
	for _, w := range []string{"key", "token", "secret", "password", "passwd", "pwd"} {
		add("set DB_"+strings.ToUpper(w)+` = "hunter2" now`, "set DB_"+strings.ToUpper(w)+" = «redacted» now")
		add("db_"+w+" = 'hunter2'", "db_"+w+" = «redacted»")
	}
	for _, w := range []string{"password", "passwd", "token", "secret", "api_key", "apikey"} {
		add("db:\n  x_"+w+": hunter2\n  host: h", "db:\n  x_"+w+": «redacted»\n  host: h")
	}
	for _, w := range []string{"--password", "--passwd", "--pass", "--token", "--access-token", "--auth-token", "--api-key", "--apikey",
		"--secret", "--client-secret"} {
		add("tool "+w+" abc123 next", "tool "+w+" «redacted» next")
		add("tool "+w+"=abc123", "tool "+w+"=«redacted»")
	}
	add("mysql -p abc123", "mysql -p «redacted»")
	add("curl -u admin:abc123 x", "curl -u «redacted» x")
	for _, w := range []string{"token", "key", "secret", "sig", "signature", "password", "passwd", "pass", "auth"} {
		add("https://h.example.test/p?a=1&x"+w+"=abc123&b=2", "https://h.example.test/p?a=1&x"+w+"=«redacted»&b=2")
		// The word INSIDE the name (?tokenx=), which only reQuery reads.
		add("https://h.example.test/p?a=1&"+w+"x-y=abc123", "https://h.example.test/p?a=1&"+w+"x-y=«redacted»")
	}
	for _, c := range cases {
		if got := Secrets(c.in); got != c.want {
			t.Errorf("redact(%q)\n got %q\nwant %q", c.in, got, c.want)
		}
	}
}
