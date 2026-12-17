package focus

// TITLE HYSTERESIS (docs/focus.md#when-a-new-title-replaces-the-old-one): the
// focus title says what a session is working on NOW — its stable name is a
// separate thing (names.go) — but one summary is not enough to move it. A new
// title replaces the stored one only when TWO CONSECUTIVE accepted summaries
// both differ from it; the description moves on every accepted summary.
//
// "Differs" is Diverged — the drift rule's word overlap (DriftMaxOverlap) — so
// a reworded title on the same job ("Billing export fix" vs "Fixing the
// billing export") is NOT a change and keeps the stored title byte for byte,
// while a title about another job is.
//
// 🔴 HOW IT FITS THE REST:
//   - focus history (agent_focus_history) is written from what is STORED, so
//     a title held back for one pass never reaches it: history titles are
//     exactly the titles that were shown;
//   - DriftOffer reads that history, so a one-pass detour cannot count toward
//     its DriftMinTitles diverged rows — it needs the title to have moved and
//     stayed moved, which is what this rule already requires;
//   - the auto name freezes from the title as stored (Write.Nameable), so a
//     held candidate never freezes a name.
//
// The pending candidate lives in the Refresher's memory (like its refused
// and checked records): a restart forgets it, which costs a real topic change
// one more pass before it shows. No migration.

// HoldTitle is the title a refresh stores, given the stored title (""
// = none), the pending candidate from the previous accepted summary ("" =
// none) and this summary's candidate title — and the pending candidate to
// remember for the next one:
//   - no stored title, one the title rules would refuse now (a legacy
//     title: not FeedableTitle, or CheckTitle fails), or an opener title
//     (isOpener: "Awaiting user instructions" — no content word, so nothing
//     could ever Diverge from it): the candidate, at once;
//   - a candidate that has not Diverged from the stored title: the stored
//     title, and the pending candidate is cleared (this pass agreed);
//   - a diverged candidate after a diverged pending one: the candidate (the
//     second consecutive pass that differs), pending cleared;
//   - a diverged candidate with none pending: the stored title, and the
//     candidate becomes pending.
func HoldTitle(stored, pending, candidate string) (title, nextPending string) {
	switch {
	case stored == "" || !FeedableTitle(stored) || CheckTitle(stored) != nil || isOpener(stored):
		return candidate, ""
	case !Diverged(stored, candidate):
		return stored, ""
	case pending != "":
		return candidate, ""
	}
	return stored, candidate
}
