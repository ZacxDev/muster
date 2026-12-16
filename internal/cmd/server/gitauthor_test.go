package server

import (
	"context"
	"errors"
	"io"
	"log"
	"testing"
	"time"
)

func TestBotNoreplyEmail(t *testing.T) {
	for slug, want := range map[string]string{
		"fixture-app":  "fixture-app[bot]@users.noreply.github.com",
		" Fixture-2 ":  "Fixture-2[bot]@users.noreply.github.com",
		"":             "",
		"a b":          "",
		"x@y":          "",
		"app\nname":    "",
		"app[bot]":     "",
		"someone.else": "",
	} {
		if got := botNoreplyEmail(slug); got != want {
			t.Errorf("botNoreplyEmail(%q) = %q, want %q", slug, got, want)
		}
	}
}

// TestGitBotEmailIsLearntInTheBackground: the source answers "" (ccd's
// fallback) until the slug has been read, then the App's bot address; a failed
// read leaves it "".
func TestGitBotEmailIsLearntInTheBackground(t *testing.T) {
	logger := log.New(io.Discard, "", 0)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	release := make(chan struct{})
	src := gitBotEmail(ctx, func(context.Context) (string, error) {
		<-release
		return "fixture-app", nil
	}, logger)
	if got := src(); got != "" {
		t.Fatalf("before the slug is read the source answers %q, want \"\"", got)
	}
	close(release)
	deadline := time.Now().Add(10 * time.Second)
	for src() == "" && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	if got := src(); got != "fixture-app[bot]@users.noreply.github.com" {
		t.Fatalf("after the read the source answers %q", got)
	}

	failed := make(chan struct{})
	bad := gitBotEmail(ctx, func(context.Context) (string, error) {
		defer close(failed)
		return "", errors.New("no route to GitHub")
	}, logger)
	<-failed
	if got := bad(); got != "" {
		t.Fatalf("after a failed read the source answers %q, want \"\"", got)
	}
}
