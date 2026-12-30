package lander

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/ZacxDev/muster/internal/officership"
)

// ruleUnread is how long the rule may go unread before its owner is told.
const ruleUnread = time.Hour

// watchRule reads the ruleset that keeps everyone but the Lander off main, and
// tells the owner when it is missing, switched off, too weak, or not the one
// they confirmed.
//
// 🔴 GITHUB SHOWS A RULESET'S BYPASS LIST ONLY TO SOMEONE WHO MAY EDIT IT, and
// the Lander must not be able to edit its own rule. So a change to the list is
// seen as a change of the rule's edit time (in the fingerprint) and of the
// Lander's own right to pass.
func (p *pass) watchRule(ctx context.Context) error {
	now := p.Now()
	seen := RuleSeen{Fingerprint: p.st.RuleNow, Since: p.st.RuleSince, Hidden: p.st.RuleHidden}
	rs, err := p.GH.Rulesets(ctx)
	if err != nil {
		last := p.st.RuleReadAt
		if last.IsZero() {
			last = p.st.WatchedAt
		}
		if last.IsZero() || now.Sub(last) < ruleUnread {
			return fmt.Errorf("read the rule: %w", err)
		}
		seen.Why = "The rule that protects the main version could not be read for over an hour."
	} else {
		seen.ReadAt = now
		seen.Fingerprint, seen.Hidden, seen.Why = JudgeRule(rs, p.Cfg)
		switch {
		case seen.Why != "":
		case p.st.RulePin == "":
			// 🔴 THE FIRST ONE IS NOT TAKEN ON ITS LOOKS: what the Lander cannot
			// read of it (who may pass) is what matters most.
			seen.Why = RuleUnconfirmed
		case p.st.RulePin != seen.Fingerprint:
			seen.Why = RuleEdited
		}
	}
	if seen.Why != p.st.RuleWhy || seen.Since.IsZero() {
		seen.Since = now
	}
	if err := p.Store.SetRule(ctx, p.l, seen); err != nil {
		return err
	}
	if seen.Why == "" || !p.relied() {
		return nil
	}
	// Once per problem AND per edit: the fingerprint holds the rule's edit time,
	// so a second edit while the first is unconfirmed is news again.
	return p.Store.AddEvent(ctx, p.l, Event{Kind: EventRule, Key: fmt.Sprintf("%s:%d:%.16s", EventRule, seen.Since.Unix(), seen.Fingerprint), Tell: true, At: now, Count: 1,
		Detail: seen.Fingerprint, Text: seen.Why + " Until it is right, others may be able to change the main version directly. Look at it on the Lander's page."})
}

// The two problems the owner settles by confirming the rule as it is now.
const (
	RuleEdited      = "The rule that protects the main version was edited since you last confirmed it."
	RuleUnconfirmed = "You have not confirmed the rule that protects the main version yet."
)

// JudgeRule reads the rulesets that cover the branch: their fingerprint, and
// what is wrong with them as the Lander's lock, "" for nothing.
//
// hidden: GitHub did not say who may pass a rule that locks the branch.
func JudgeRule(rs []officership.Ruleset, cfg Config) (fingerprint string, hidden bool, why string) {
	var cover []officership.Ruleset
	off := false
	for _, r := range rs {
		if r.Target != "branch" || !covers(r, cfg.Base) {
			continue
		}
		cover = append(cover, r)
		off = off || r.Enforcement != "active"
	}
	slices.SortFunc(cover, func(a, b officership.Ruleset) int { return cmp.Compare(a.ID, b.ID) })
	b, _ := json.Marshal(cover) // plain values: never fails
	sum := sha256.Sum256(b)
	fingerprint = hex.EncodeToString(sum[:])
	have := map[string]bool{}
	for _, r := range cover {
		if r.Enforcement != "active" {
			continue
		}
		for t := range r.Rules {
			have[t] = true
		}
		if _, locks := r.Rules["update"]; !locks {
			continue
		}
		hidden = hidden || !r.BypassSeen
		if r.CanBypass != "always" && r.CanBypass != "exempt" {
			why = "The rule that protects the main version does not let the Lander through."
		}
		if r.BypassSeen && (len(r.Bypass) != 1 || r.Bypass[0].Type != "Integration" || r.Bypass[0].ID != cfg.AppID) {
			why = "The rule that protects the main version lets someone other than the Lander through."
		}
	}
	switch {
	case len(cover) == 0:
		return fingerprint, hidden, "No rule protects the main version."
	case !have["update"] && off:
		return fingerprint, hidden, "The rule that protects the main version is switched off."
	case !have["update"]:
		return fingerprint, hidden, "The rule on the main version does not stop others from changing it."
	case !have["deletion"] || !have["non_fast_forward"]:
		return fingerprint, hidden, "The rule on the main version does not stop its history from being rewritten or deleted."
	}
	return fingerprint, hidden, why
}

// covers reports whether r surely applies to base. 🔴 WHAT IS NOT CERTAIN IS
// READ AS NOT COVERED, on both lists, so the owner is told rather than
// reassured: an include must name the branch, and an exclude that is anything
// but another branch's plain name (a pattern, ~ALL, ~DEFAULT_BRANCH) may
// take it out again.
func covers(r officership.Ruleset, base string) bool {
	in := false
	for _, p := range r.Include {
		in = in || p == "~ALL" || p == "~DEFAULT_BRANCH" || p == "refs/heads/"+base
	}
	for _, p := range r.Exclude {
		if name, plain := strings.CutPrefix(p, "refs/heads/"); !plain || name == base || strings.ContainsAny(name, "*?[]{}\\!") {
			return false
		}
	}
	return in
}

var (
	revertPRRE  = regexp.MustCompile(`(?mi)^\s*Reverts (?:[\w.-]+/[\w.-]+)?#([0-9]{1,9})\b`)
	revertSHARE = regexp.MustCompile(`(?i)\bThis reverts commit ([0-9a-f]{7,40})\b`)
)

// Reverts is which pull requests and commits a change says it takes back: the
// line GitHub's Revert button writes, and the one `git revert` writes.
func Reverts(title, body string, messages []string) (prs []int, shas []string) {
	for _, s := range append([]string{title, body}, messages...) {
		for _, m := range revertPRRE.FindAllStringSubmatch(s, -1) {
			if n, err := strconv.Atoi(m[1]); err == nil && !slices.Contains(prs, n) {
				prs = append(prs, n)
			}
		}
		for _, m := range revertSHARE.FindAllStringSubmatch(s, -1) {
			if !slices.Contains(shas, m[1]) {
				shas = append(shas, m[1])
			}
		}
	}
	return prs, shas
}
