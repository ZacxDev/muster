package server

import (
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/pem"
	"slices"
	"strings"
	"testing"

	"github.com/ZacxDev/muster/internal/lander"
)

// TestAHalfConfiguredLanderRefusesTheBoot, naming the variable; unset, there
// is none; whole, it starts by practising.
func TestAHalfConfiguredLanderRefusesTheBoot(t *testing.T) {
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	whole := map[string]string{
		envLander:          `{"repo":"acme/widgets","owner_id":7,"app_id":9,"workflow":".github/workflows/ci.yml","required_jobs":["gate"]}`,
		envLanderAppKey:    string(pem.EncodeToMemory(&pem.Block{Type: "RSA PRIVATE KEY", Bytes: x509.MarshalPKCS1PrivateKey(key)})),
		envLanderReviewKey: strings.Repeat("k", 32),
	}
	with := func(name, v string) func(string) string {
		return func(n string) string {
			if n == name {
				return v
			}
			return whole[n]
		}
	}
	c, err := parseLander(with("", ""))
	if err != nil || c == nil || c.OwnerID != 7 || c.AppID != 9 || c.Mode != lander.ModeShadow || c.Base != "main" {
		t.Fatalf("whole: %+v, %v", c, err)
	}
	reviewers := func(v string) string { return strings.Replace(whole[envLander], `{`, `{"reviewers":`+v+`,`, 1) }
	if got := c.Pair(); !slices.Equal(got, []string{"claude", "codex"}) {
		t.Fatalf("with no reviewers named they are %v", got)
	}
	if two, err := parseLander(with(envLander, reviewers(`["claude","claude-b"]`))); err != nil || !slices.Equal(two.Pair(), []string{"claude", "claude-b"}) {
		t.Fatalf("two Claudes: %+v, %v", two, err)
	}
	if c, err := parseLander(with(envLander, " ")); c != nil || err != nil {
		t.Fatalf("unset: %+v, %v", c, err)
	}
	for _, bad := range []struct{ name, value, says string }{
		{envLanderAppKey, "", envLanderAppKey},
		{envLanderAppKey, "not a key", envLanderAppKey},
		{envLanderReviewKey, "", envLanderReviewKey},
		{envLanderReviewKey, "short", envLanderReviewKey},
		{envLander, "yes", envLander},
		{envLander, strings.Replace(whole[envLander], `"owner_id":7,`, "", 1), "owner_id"},
		{envLander, strings.Replace(whole[envLander], `"app_id"`, `"ap_id"`, 1), "ap_id"},
		{envLander, strings.Replace(whole[envLander], `["gate"]`, `[]`, 1), "required_jobs"},
		{envLander, reviewers(`["claude"]`), "exactly two different"},
		{envLander, reviewers(`[]`), "exactly two different"},
		{envLander, reviewers(`["claude","claude"]`), "exactly two different"},
		{envLander, reviewers(`["claude","claude-b","codex"]`), "exactly two different"},
		{envLander, reviewers(`["claude","gemini"]`), "exactly two different"},
		{envLander, reviewers(`["claude","Codex"]`), "exactly two different"},
		{envLander, reviewers(`"claude"`), "reviewers"},
	} {
		c, err := parseLander(with(bad.name, bad.value))
		if err == nil || !strings.Contains(err.Error(), bad.says) {
			t.Errorf("%s=%q: %+v, %v; want a refusal naming %s", bad.name, bad.value, c, err, bad.says)
		}
		if err != nil && bad.value != "" && strings.Contains(err.Error(), "not a key") {
			t.Errorf("the refusal quotes the key: %v", err)
		}
	}
	if err := enableLander(config{Lander: c}, nil, nil); err == nil || !strings.Contains(err.Error(), envDatabase) {
		t.Fatalf("with no database: %v", err)
	}
}
