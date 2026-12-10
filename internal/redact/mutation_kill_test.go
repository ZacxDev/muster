package redact

import "testing"

// ---------------------------------------------------------------------------
// The edges a mutation sweep found unpinned (scripts/mutation-sweep.py). Each
// case below names the mutant it kills; every one of those mutants survived
// the whole package before this file, so each is a line of the redactor the
// suite could lose without going red.
//
// The values are synthetic and distinct from the constants the code compares
// against (no value is 12 or 40 characters where the rule's bound is 12 or
// 40, and no entropy sits on 2.5), so a mutant that hardcodes the bound
// cannot pass by coincidence.
// ---------------------------------------------------------------------------

// TestACredentialNamedValueMustItselfLookSecret: a URL's token= parameter is a
// credential NAME, so HasSecretValue refuses it only when the VALUE is
// secret-shaped (literalSecret). Each pair straddles one of that rule's
// bounds: the length floor, the entropy floor, and the UUID exception to the
// resource-name excuse.
func TestACredentialNamedValueMustItselfLookSecret(t *testing.T) {
	const url = "curl https://example.test/hook?token="
	cases := []struct {
		value string
		want  bool
		why   string // the mutant this case kills
	}{
		// secret-min-length: 10 characters of high entropy are too short; 14 are not.
		{"Ab3dE5gH9k", false, "a 10-character value is under the floor"},
		{"Ab3dE5gH9kLmPq", true, "a 14-character high-entropy value is a secret"},
		// secret-entropy: 14 characters, letters and digits, ~1.59 bits per character.
		{"aabbaabbaabb12", false, "a low-entropy value is not secret-shaped"},
		// secret-uuid: a UUID would pass as a dashed resource name without its exception.
		{fakeUUID, true, "a UUID is a secret, not a resource name"},
	}
	for _, c := range cases {
		if got := HasSecretValue(url + c.value); got != c.want {
			t.Errorf("HasSecretValue(%q) = %v, want %v: %s", url+c.value, got, c.want, c.why)
		}
	}
}

// TestTheKeyRuleExcusesWhatIsNotALiteral: a credential-like KEY refuses any
// LITERAL, so each excuse isLiteral and credKey make is a false refusal of an
// ordinary manifest line when it is lost.
func TestTheKeyRuleExcusesWhatIsNotALiteral(t *testing.T) {
	for _, line := range []string{
		"rotateToken: on",                      // literal-yaml-booleans: a YAML 1.1 boolean
		"rotateToken: no",                      // literal-yaml-booleans
		"token: https://example.test/callback", // literal-url: a URL is not a literal
		"existingSecretToken: release-creds",   // key-existingsecret: names a Secret held elsewhere
	} {
		if HasSecretValue(line) {
			t.Errorf("HasSecretValue(%q) = true; it holds no literal credential", line)
		}
	}
	// The same credential keys holding a real literal still refuse, so the
	// lines above pass because of their values, not because the keys are
	// ignored. (existingSecret… is excused whatever it holds: it names a
	// Secret, and its value is that Secret's name.)
	for _, line := range []string{"rotateToken: hunter2", "token: hunter2"} {
		if !HasSecretValue(line) {
			t.Errorf("HasSecretValue(%q) = false; a literal under a credential key must refuse", line)
		}
	}
}

// TestAnEnvNameWithATrailingCommentIsStillACredential (unquote-comment): the
// pair rule reads `name:` through unquote, which drops a trailing YAML
// comment; without that the comment's last word decides whether the name is
// credential-like.
func TestAnEnvNameWithATrailingCommentIsStillACredential(t *testing.T) {
	lines := []string{
		"env:",
		"  - name: DB_PASSWORD # read by the migrator",
		"    value: hunter2",
	}
	if !HasSecretPairIn("deploy.yaml", lines, nil) {
		t.Fatal("a credential env entry whose name carries a comment was not refused")
	}
}

// TestOnlyAFortyCharacterRunIsAnAWSSecret (redact-aws-len): the AWS secret
// access key rule is exactly 40 characters; a longer mixed-case run in text
// that says aws (a build digest, a base64 blob) is left alone, and the 40 is
// still redacted beside it.
func TestOnlyAFortyCharacterRunIsAnAWSSecret(t *testing.T) {
	long44 := fakeLong40 + "Zq9W" // 44 characters, mixed case with digits
	in := "aws artifact digest " + long44
	if got := Secrets(in); got != in {
		t.Fatalf("Secrets(%q) = %q; a 44-character run is not an AWS secret", in, got)
	}
	in = "aws secret access key " + fakeLong40
	if got, want := Secrets(in), "aws secret access key "+Mark; got != want {
		t.Fatalf("Secrets(%q) = %q, want %q", in, got, want)
	}
}
