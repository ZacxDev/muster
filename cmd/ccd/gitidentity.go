package main

import (
	"errors"
	"fmt"
	"io"
	"os/exec"
	"regexp"
	"strings"
)

// The pod's git author identity, set by `ccd seed` (seed.go).
//
// 🔴 WITHOUT IT AN AGENT CANNOT COMMIT: the image's git has no user.name or
// user.email, so `git commit` fails "Author identity unknown", and an agent left
// to fix that itself invents one — or borrows a person's. muster tells the pod
// its agent's name (agentspec.EnvCCDAgentName) and, when the deployment has a
// GitHub App, the App's bot noreply address (agentspec.EnvCCDGitEmail); seed
// makes them the GLOBAL identity:
//
//	user.name  = "<agent> (muster agent)"
//	user.email = CCD_GIT_EMAIL, else "<agent>@agents.muster.invalid"
//
// 🔴 NEITHER EVER NAMES A PERSON. The fallback domain is under `.invalid`, a TLD
// reserved never to resolve (RFC 2606), so it can reach nobody's inbox.
//
// 🔴 AN IDENTITY ALREADY SET IS KEPT, key by key: an operator's (a system
// gitconfig an image built FROM this one carries, a global one on the pod) is
// never overridden, and a repository's own local identity wins over the global
// one anyway, as git always does. HOME is the image's, not the volume's, so on
// every pod start the global identity is empty and seed sets it afresh.

const (
	envAgentName = "CCD_AGENT_NAME"
	envGitEmail  = "CCD_GIT_EMAIL"
	// gitFallbackDomain is the fallback email's domain: reserved, never routable.
	gitFallbackDomain = "agents.muster.invalid"
)

// gitAgentName is a name the identity can be made from: an agent slug.
var gitAgentName = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,62}$`)

// gitEmailShape is an email seed accepts from CCD_GIT_EMAIL: one address, no
// space, no angle bracket, no control character.
var gitEmailShape = regexp.MustCompile(`^[A-Za-z0-9._+\[\]-]+@[A-Za-z0-9.-]+\.[A-Za-z]{2,}$`)

// gitConfigRunner runs `git <args>` and returns its trimmed stdout. A key that
// is not set (`git config --get`'s exit 1) is "", nil.
type gitConfigRunner func(args ...string) (string, error)

// realGitConfig runs git from "/", so no repository's local configuration is
// read: what is checked is the system and global identity.
func realGitConfig(args ...string) (string, error) {
	cmd := exec.Command("git", args...)
	cmd.Dir = "/"
	out, err := cmd.Output()
	var ee *exec.ExitError
	isGet := len(args) >= 2 && args[len(args)-2] == "--get"
	if errors.As(err, &ee) && ee.ExitCode() == 1 && isGet {
		return "", nil
	}
	return strings.TrimSpace(string(out)), err
}

// gitIdentity is the identity for agent name with email (CCD_GIT_EMAIL, may
// be ""), or ok false when name is not an agent slug.
func gitIdentity(name, email string) (userName, userEmail string, ok bool) {
	name = strings.TrimSpace(name)
	if !gitAgentName.MatchString(name) {
		return "", "", false
	}
	email = strings.TrimSpace(email)
	if !gitEmailShape.MatchString(email) {
		email = name + "@" + gitFallbackDomain
	}
	return name + " (muster agent)", email, true
}

// seedGitIdentity sets the global user.name and user.email that are not set
// yet (see the header). No agent name sets nothing; an unusable one sets
// nothing and says so; a failing git is an error.
func seedGitIdentity(name, email string, git gitConfigRunner, stderr io.Writer) error {
	if strings.TrimSpace(name) == "" {
		// A muster that predates the variable: nothing to make one from.
		return nil
	}
	userName, userEmail, ok := gitIdentity(name, email)
	if !ok {
		fmt.Fprintf(stderr, "ccd seed: %s is %q, not an agent name: git identity left as it is\n", envAgentName, name)
		return nil
	}
	for _, kv := range [][2]string{{"user.name", userName}, {"user.email", userEmail}} {
		have, err := git("config", "--get", kv[0])
		if err != nil {
			return fmt.Errorf("reading git %s: %w", kv[0], err)
		}
		if have != "" {
			fmt.Fprintf(stderr, "ccd seed: git %s is already %q: kept\n", kv[0], have)
			continue
		}
		if _, err := git("config", "--global", kv[0], kv[1]); err != nil {
			return fmt.Errorf("setting git %s: %w", kv[0], err)
		}
	}
	return nil
}
