package pages

import (
	"bytes"
	"encoding/json"
	"errors"
	"html"
	"sort"
	"strconv"
	"strings"
	"unicode/utf8"
)

// ---------------------------------------------------------------------------
// THE REVIEW BLOCK (docs/pages.md#review): many items to decide one by one —
// posts to approve, rows to keep — each a collapsible row with its title, its
// markdown body (one, or one per variant: two languages) and its decision
// buttons, and ONE Save of every decision made.
//
// renderReview draws it; reviewJS is the SDK's part that runs it, in the
// content frame like the gallery's (gallery.go), and it keeps its unsaved
// decisions the same way: in the SHELL's sessionStorage over the port, under
// a key the server named (KeepKeys), so a reload keeps them, per tab and per
// page version. The variant shown is kept under ReviewVariantKey, the page's
// one key for it (not per version), so a new version shows the same language.
//
// It is muster's own markup and script, NOT an html block: a version of
// built-in blocks only (a review among them) is still script-free (HasHTML),
// so the owner's view sends without the "Send as you?" bar.
// ---------------------------------------------------------------------------

// ReviewVariantKey is the key the shell keeps a review's chosen variant under
// for the page (KeepKeys): one for every review of the page, of every
// version.
const ReviewVariantKey = "variant"

// ReviewBody is a review item's body: markdown (Text), or one markdown per
// variant of the block's (Variants, keyed by the variant's label). It is
// written as a string or an object, and stored as it was written.
type ReviewBody struct {
	Text     string
	Variants map[string]string
}

// errReviewBody is a body that is neither shape.
var errReviewBody = errors.New("an item's body is markdown (a string), or an object of markdown keyed by the block's variants")

// UnmarshalJSON reads a string or an object of strings.
func (r *ReviewBody) UnmarshalJSON(raw []byte) error {
	raw = bytes.TrimSpace(raw)
	switch {
	case len(raw) > 0 && raw[0] == '"':
		return json.Unmarshal(raw, &r.Text)
	case len(raw) > 0 && raw[0] == '{':
		m := map[string]string{}
		if err := json.Unmarshal(raw, &m); err != nil {
			return errReviewBody
		}
		r.Variants = m
		return nil
	}
	return errReviewBody
}

// MarshalJSON writes the body as it was written: an object when it has
// variants, else a string.
func (r ReviewBody) MarshalJSON() ([]byte, error) {
	if r.Variants != nil {
		return json.Marshal(r.Variants)
	}
	return json.Marshal(r.Text)
}

// For is the body shown under variant v: its own, or the one text.
func (r ReviewBody) For(v string) string {
	if r.Variants != nil {
		return r.Variants[v]
	}
	return r.Text
}

// ReviewDecisions is what b's viewer may decide of each item, in button
// order: its Decisions, or all three.
func (b Block) ReviewDecisions() []string {
	if len(b.Decisions) == 0 {
		return reviewDecisions
	}
	out := make([]string, 0, len(b.Decisions))
	for _, d := range reviewDecisions {
		if contains(b.Decisions, d) {
			out = append(out, d)
		}
	}
	return out
}

// HasReview reports whether blocks hold a review (so the content document
// carries its styles).
func HasReview(blocks []Block) bool {
	for _, b := range blocks {
		if b.Type == BlockReview {
			return true
		}
	}
	return false
}

// validateReview checks a review: 1 to MaxReviewItems items, each with an id
// (the component-id shape, unique in the block), a one-line title, a body
// (markdown; with variants, an object of every variant and no other key) and
// an optional one-line meta; 2 to MaxReviewVariants variants, or none; and
// its decisions, a subset of approve, change and drop, each once.
//
// A title or group may not hold anything shaped like an asset reference, as
// a gallery's caption may not (validateGallery): the SDK swaps the page's
// asset references in the markup for placeholders. A body and the meta are
// markdown, and draw the page's images as a markdown block does.
func validateReview(b *Block) error {
	switch {
	case len(b.Items) == 0:
		return invalid("a review needs items")
	case len(b.Items) > MaxReviewItems:
		return invalid("a review has at most %d items (this one has %d)", MaxReviewItems, len(b.Items))
	}
	if err := validateVariants(b); err != nil {
		return err
	}
	if len(b.Decisions) > 0 {
		seen := map[string]bool{}
		for _, d := range b.Decisions {
			switch {
			case !contains(reviewDecisions, d):
				return invalid("decision %q is not approve, change or drop", cutRunes(d, 40))
			case seen[d]:
				return invalid("decision %q is listed twice", d)
			}
			seen[d] = true
		}
	}
	if b.Rank && !contains(b.ReviewDecisions(), DecisionApprove) && !contains(b.ReviewDecisions(), DecisionChange) {
		return invalid("rank orders the approved and changed items, so its decisions must offer approve or change")
	}
	ids := map[string]int{}
	// began is where each group's run began, for rank's check that a group's
	// items are together.
	began := map[string]int{}
	for i := range b.Items {
		it := &b.Items[i]
		it.ID = strings.TrimSpace(it.ID)
		it.Title = strings.TrimSpace(it.Title)
		it.Group = strings.TrimSpace(it.Group)
		it.Meta = strings.TrimSpace(it.Meta)
		switch {
		case it.Asset != "" || it.Caption != "":
			return invalid("item %d: a review's item takes id, group, title, body and meta (asset and caption are a gallery's)", i+1)
		case displayItemField(*it) != "":
			return invalid("item %d: a review's item takes id, group, title, body and meta (%s is a stats or sections item's)", i+1, displayItemField(*it))
		case it.ID == "":
			return invalid("item %d needs an id", i+1)
		case !componentIDPattern.MatchString(it.ID):
			return invalid("item %d: id %q must be a letter then up to 63 letters, digits, _ or -", i+1, cutRunes(it.ID, 70))
		case it.Title == "":
			return invalid("item %d (%s) needs a title", i+1, it.ID)
		case utf8.RuneCountInString(it.Title) > MaxReviewTitleRunes:
			return invalid("item %d (%s): the title is longer than %d characters", i+1, it.ID, MaxReviewTitleRunes)
		case !plainLine(it.Title):
			return invalid("item %d (%s): the title is one line, with no control or text-direction character", i+1, it.ID)
		case assetRefPattern.MatchString(it.Title):
			return invalid("item %d (%s): the title holds an asset reference; put the image in its body", i+1, it.ID)
		case utf8.RuneCountInString(it.Group) > maxGroupRunes:
			return invalid("item %d (%s): the group is longer than %d characters", i+1, it.ID, maxGroupRunes)
		case !plainLine(it.Group):
			return invalid("item %d (%s): the group holds a control or text-direction character", i+1, it.ID)
		case assetRefPattern.MatchString(it.Group):
			return invalid("item %d (%s): the group holds an asset reference; a group is plain words", i+1, it.ID)
		case utf8.RuneCountInString(it.Meta) > maxReviewMetaRunes:
			return invalid("item %d (%s): meta is longer than %d characters", i+1, it.ID, maxReviewMetaRunes)
		case !plainLine(it.Meta):
			return invalid("item %d (%s): meta is one line, with no control or text-direction character", i+1, it.ID)
		}
		if j, dup := ids[strings.ToLower(it.ID)]; dup {
			return invalid("item %d: id %q is used twice (item %d has it)", i+1, it.ID, j)
		}
		ids[strings.ToLower(it.ID)] = i + 1
		if b.Rank {
			if j, ok := began[it.Group]; ok && b.Items[i-1].Group != it.Group {
				return invalid("item %d (%s): with rank, a group's items are together, and %s began at item %d and ended before this one (ranks are per group)", i+1, it.ID, groupWords(it.Group), j)
			}
			if _, ok := began[it.Group]; !ok {
				began[it.Group] = i + 1
			}
		}
		if err := validateReviewBody(b, i, it); err != nil {
			return err
		}
		if err := validateStart(b, i, it); err != nil {
			return err
		}
	}
	return nil
}

// validateVariants checks a review's or a chat's variants (trimming each):
// 2 to MaxReviewVariants one-line labels of at most maxVariantRunes, none
// twice — or none at all.
func validateVariants(b *Block) error {
	if len(b.Variants) == 0 {
		return nil
	}
	if len(b.Variants) < 2 || len(b.Variants) > MaxReviewVariants {
		return invalid("a %s has 2 to %d variants, or none", b.Type, MaxReviewVariants)
	}
	seen := map[string]bool{}
	for i, v := range b.Variants {
		v = strings.TrimSpace(v)
		b.Variants[i] = v
		switch {
		case v == "":
			return invalid("variant %d is empty", i+1)
		case utf8.RuneCountInString(v) > maxVariantRunes:
			return invalid("variant %q is longer than %d characters", cutRunes(v, 40), maxVariantRunes)
		case !plainLine(v):
			return invalid("variant %d holds a control or text-direction character", i+1)
		case seen[v]:
			return invalid("variant %q is listed twice", v)
		}
		seen[v] = true
	}
	return nil
}

// validateReviewBody checks item i's body against b's variants.
func validateReviewBody(b *Block, i int, it *GalleryItem) error {
	if it.Body == nil {
		return invalid("item %d (%s) needs a body", i+1, it.ID)
	}
	check := func(what, text string) error {
		switch {
		case strings.TrimSpace(text) == "":
			return invalid("item %d (%s): the body%s is empty", i+1, it.ID, what)
		case len(text) > MaxMarkdownBytes:
			return invalid("item %d (%s): the body%s holds at most %d KiB", i+1, it.ID, what, MaxMarkdownBytes>>10)
		}
		return nil
	}
	if it.Body.Variants == nil {
		return check("", it.Body.Text)
	}
	if len(b.Variants) == 0 {
		return invalid("item %d (%s): the body is an object of variants, but the block has no variants (give variants, or a string body)", i+1, it.ID)
	}
	keys := make([]string, 0, len(it.Body.Variants))
	for k := range it.Body.Variants {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		if !contains(b.Variants, k) {
			return invalid("item %d (%s): the body has variant %q, which is not one of the block's variants (%s)", i+1, it.ID, cutRunes(k, 40), strings.Join(b.Variants, ", "))
		}
	}
	for _, v := range b.Variants {
		text, ok := it.Body.Variants[v]
		if !ok {
			return invalid("item %d (%s): the body has no %q (an object body gives every variant; a string body shows in all of them)", i+1, it.ID, v)
		}
		if err := check(" "+strconv.Quote(v), text); err != nil {
			return err
		}
	}
	return nil
}

// ReviewDecision is one item's decision as a submit sends it and as it is
// stored: the item's id, the decision, a Change's note and, in a review with
// rank, the item's place in its group (1 first; 0, left out, for none).
type ReviewDecision struct {
	ID       string `json:"id"`
	Decision string `json:"decision"`
	Note     string `json:"note,omitempty"`
	Rank     int    `json:"rank,omitempty"`
	// Start is the agent this Approve started (review_start.go): written by
	// muster, never taken from a submit.
	Start *ReviewStarted `json:"start,omitempty"`
	// New, on an item that starts an agent: its Approve was pressed since it
	// was last saved (NewApprovals). Never stored.
	New bool `json:"new,omitempty"`
	// Lands, beside New: what the page said beside the brief when Approve was
	// pressed, that the Lander may land the work (true) or that the owner
	// decides (false). nil is a page that did not say. 🔴 A CLAIM THAT CAN ONLY
	// REFUSE: the server asks its own rule, and starts nothing when the two
	// differ. Never stored.
	Lands *bool `json:"lands,omitempty"`
}

// reviewDecisionIn is a decision as a submit sends it: its rank read as it
// was written, so a 0, a 1.5, a -1 or a "2" is refused by name.
type reviewDecisionIn struct {
	ID       string          `json:"id"`
	Decision string          `json:"decision"`
	Note     string          `json:"note"`
	Rank     json.RawMessage `json:"rank"`
	New      bool            `json:"new"`
	Lands    *bool           `json:"lands"`
}

// rankable reports whether an item decided d may be ranked: one going on, an
// Approve or a Change (a Change is revised, not removed), never a Drop.
func rankable(d string) bool { return d == DecisionApprove || d == DecisionChange }

// groupWords names group g in a sentence: group "Module A", or the items
// with no group.
func groupWords(g string) string {
	if g == "" {
		return "the items with no group"
	}
	return "group " + strconv.Quote(cutRunes(g, 40))
}

// checkReviewDecisions checks a review's {decisions} — each an item of the
// block's, named by its id, once; a decision of the block's set; a note with
// a Change (required, at most MaxReviewNoteRunes) and with nothing else; at
// least one decision, and every item when the review is required; and a
// rank only in a review with rank, only on an Approve or a Change, and each
// group's ranks 1 to k (k its ranked items) with no gap and none twice —
// and returns them as stored, in the block's item order.
func checkReviewDecisions(b Block, dec *json.Decoder) (json.RawMessage, error) {
	var in struct {
		Decisions []reviewDecisionIn `json:"decisions"`
	}
	if err := dec.Decode(&in); err != nil {
		return nil, invalid("a review sends {decisions: [{id, decision, note?, rank?}]}")
	}
	index := make(map[string]int, len(b.Items))
	for i, it := range b.Items {
		index[it.ID] = i
	}
	allowed := b.ReviewDecisions()
	got := make(map[int]ReviewDecision, len(in.Decisions))
	for _, x := range in.Decisions {
		d := ReviewDecision{ID: x.ID, Decision: x.Decision, Note: x.Note, New: x.New, Lands: x.Lands}
		i, ok := index[d.ID]
		if !ok {
			return nil, invalid("%q is not an item of this review", cutRunes(d.ID, 70))
		}
		if _, twice := got[i]; twice {
			return nil, invalid("item %q is decided twice", d.ID)
		}
		if !contains(allowed, d.Decision) {
			return nil, invalid("item %q: the decision is %s", d.ID, orWords(allowed))
		}
		d.Note = strings.TrimSpace(d.Note)
		switch {
		case d.Decision == DecisionChange && d.Note == "":
			return nil, invalid("item %q: a change needs a note saying what should change", d.ID)
		case d.Decision != DecisionChange && d.Note != "":
			return nil, invalid("item %q: only a change takes a note", d.ID)
		case utf8.RuneCountInString(d.Note) > MaxReviewNoteRunes:
			return nil, invalid("item %q: the note is longer than %d characters", d.ID, MaxReviewNoteRunes)
		}
		if len(x.Rank) > 0 && string(x.Rank) != "null" {
			n, err := strconv.Atoi(string(x.Rank))
			switch {
			case !b.Rank:
				return nil, invalid("item %q: this review does not rank its items (its block has no rank: true), so a decision takes no rank", d.ID)
			case err != nil || n < 1:
				return nil, invalid("item %q: a rank is a whole number from 1, the item's place in its group", d.ID)
			case !rankable(d.Decision):
				return nil, invalid("item %q: a dropped item takes no rank; only an approved or changed item is ranked", d.ID)
			}
			d.Rank = n
		}
		if d.New && (b.Items[i].Start == nil || d.Decision != DecisionApprove) {
			return nil, invalid("item %q: new is for the Approve of an item that starts an agent", d.ID)
		}
		if d.Lands != nil && !d.New {
			return nil, invalid("item %q: lands is for a new Approve of an item that starts an agent", d.ID)
		}
		got[i] = d
	}
	if len(got) == 0 {
		return nil, invalid("decide at least one item")
	}
	if b.Required && len(got) < len(b.Items) {
		return nil, invalid("every item must be decided: %d of %d are", len(got), len(b.Items))
	}
	if err := checkReviewRanks(b, got); err != nil {
		return nil, err
	}
	out := struct {
		Decisions []ReviewDecision `json:"decisions"`
	}{Decisions: make([]ReviewDecision, 0, len(got))}
	for i := range b.Items {
		if d, ok := got[i]; ok {
			out.Decisions = append(out.Decisions, d)
		}
	}
	return json.Marshal(out)
}

// checkReviewRanks checks that each group's ranks (got, by item index) are
// 1 to k, k the group's ranked items: none twice, and none missing. A group
// is the items with one group (validateReview keeps them together under
// rank), so one group's ranks never touch another's.
func checkReviewRanks(b Block, got map[int]ReviewDecision) error {
	type group struct {
		name  string
		by    map[int]string // rank -> item id
		count int
	}
	var order []*group
	groups := map[string]*group{}
	for i, it := range b.Items {
		d, ok := got[i]
		if !ok || d.Rank == 0 {
			continue
		}
		g := groups[it.Group]
		if g == nil {
			g = &group{name: it.Group, by: map[int]string{}}
			groups[it.Group] = g
			order = append(order, g)
		}
		if other, twice := g.by[d.Rank]; twice {
			return invalid("%s: rank %d is given twice (items %q and %q); each place in a group is given once", groupWords(g.name), d.Rank, other, d.ID)
		}
		g.by[d.Rank] = d.ID
		g.count++
	}
	for _, g := range order {
		for r := 1; r <= g.count; r++ {
			if _, ok := g.by[r]; !ok {
				if g.count == 1 {
					return invalid("%s: one item is ranked, so its rank is 1", groupWords(g.name))
				}
				return invalid("%s: %d items are ranked, so their ranks are 1 to %d with no gap, and %d is missing", groupWords(g.name), g.count, g.count, r)
			}
		}
	}
	return nil
}

// orWords is a list as "a, b or c".
func orWords(l []string) string {
	if len(l) == 1 {
		return l[0]
	}
	return strings.Join(l[:len(l)-1], ", ") + " or " + l[len(l)-1]
}

// ReviewTally is a review response's decisions counted, in words: "12
// approved, 3 to change, 1 dropped" (a count of none left out), and with
// ranks how many are ranked ("…, 8 ranked"). It names no item and quotes no
// note, so a push may carry it.
func ReviewTally(data []byte) string {
	var in struct {
		Decisions []ReviewDecision `json:"decisions"`
	}
	_ = json.Unmarshal(data, &in)
	n := map[string]int{}
	ranked := 0
	for _, d := range in.Decisions {
		n[d.Decision]++
		if d.Rank > 0 {
			ranked++
		}
	}
	var parts []string
	for _, d := range reviewDecisions {
		if n[d] > 0 {
			parts = append(parts, strconv.Itoa(n[d])+" "+reviewDone[d])
		}
	}
	if len(parts) == 0 {
		return "nothing decided"
	}
	if ranked > 0 {
		parts = append(parts, strconv.Itoa(ranked)+" ranked")
	}
	return strings.Join(parts, ", ")
}

// reviewDone is each decision as a tally says it.
var reviewDone = map[string]string{DecisionApprove: "approved", DecisionChange: "to change", DecisionDrop: "dropped"}

// reviewButton is each decision's button.
var reviewButton = map[string]string{DecisionApprove: "Approve", DecisionChange: "Change", DecisionDrop: "Drop"}

// maxReviewAnswerBudget is what a review's summary (DescribeAnswer) may draw
// in all, in runes, before the rest is one "N more not shown here" line and
// DescribeAnswerCut's cut: four times any other response's (maxAnswerBudget), so a review
// of tens of items with notes is read whole on the owner's screen; past it the
// screen links the whole (DescribeAnswerWhole).
const maxReviewAnswerBudget = 4 * maxAnswerBudget

// DescribeAnswerWhole is DescribeAnswer with nothing cut for a review: every
// decision with its note, for the owner's view of one response. Any other
// response is DescribeAnswer's.
func DescribeAnswerWhole(blocks []Block, component string, data []byte) Answer {
	if b, ok := Find(blocks, component); ok && b.Type == BlockReview {
		a, _ := describeReview(b, data, true)
		return a
	}
	return DescribeAnswer(blocks, component, data)
}

// describeReview is a review response as its owner reads it: the tally, then
// what was dropped (titles only, a few lines), then each Change by its item's
// title with its note, then each group's ranked items in their rank order
// ("Ranked: Module A" — "1. Tip 3, 2. Tip 1", a Change's among them), then
// what was approved and not ranked (titles only). whole false
// bounds it to maxReviewAnswerBudget (cut reports it); true keeps every
// line. Every label and value is still cut to its own bound.
func describeReview(b Block, data []byte, whole bool) (Answer, bool) {
	var in struct {
		Decisions []ReviewDecision `json:"decisions"`
	}
	_ = json.Unmarshal(data, &in)
	title, group := map[string]string{}, map[string]string{}
	for _, it := range b.Items {
		title[it.ID], group[it.ID] = it.Title, it.Group
	}
	name := func(id string) string {
		if t := title[id]; t != "" {
			return t
		}
		return id
	}
	var dropped, approved []string
	// What each approval that starts an agent came to, by its words.
	startedOn, starts := map[string][]string{}, map[string]bool{}
	for _, it := range b.Items {
		starts[it.ID] = it.Start != nil
	}
	var changes []AnswerLine
	// ranked is each group's ranked items, in the order a group first has
	// one (the items' order).
	type place struct {
		rank int
		name string
	}
	ranked := map[string][]place{}
	var groups []string
	for _, d := range in.Decisions {
		if d.Rank > 0 && rankable(d.Decision) {
			g := group[d.ID]
			if _, ok := ranked[g]; !ok {
				groups = append(groups, g)
			}
			ranked[g] = append(ranked[g], place{d.Rank, name(d.ID)})
		}
		switch d.Decision {
		case DecisionChange:
			changes = append(changes, AnswerLine{Label: "Change: " + name(d.ID), Value: orEmpty(d.Note)})
		case DecisionDrop:
			dropped = append(dropped, name(d.ID))
		case DecisionApprove:
			switch {
			case d.Start != nil:
				l := startWords[d.Start.State]
				startedOn[l] = append(startedOn[l], name(d.ID)+" (on "+d.Start.Host+")")
			case starts[d.ID]:
				startedOn[startWords[StartNot]] = append(startedOn[startWords[StartNot]], name(d.ID))
			}
			if d.Rank == 0 {
				approved = append(approved, name(d.ID))
			}
		}
	}
	lines := []AnswerLine{{Label: "Decided", Value: ReviewTally(data)}}
	lines = append(lines, titleLines("Dropped", dropped)...)
	lines = append(lines, changes...)
	for _, g := range groups {
		ps := ranked[g]
		sort.SliceStable(ps, func(i, j int) bool { return ps[i].rank < ps[j].rank })
		names := make([]string, len(ps))
		for i, p := range ps {
			names[i] = strconv.Itoa(p.rank) + ". " + p.name
		}
		label := "Ranked"
		if g != "" {
			label += ": " + g
		}
		lines = append(lines, titleLines(label, names)...)
	}
	approvedLabel := "Approved"
	if len(groups) > 0 {
		approvedLabel = "Approved, not ranked"
	}
	lines = append(lines, titleLines(approvedLabel, approved)...)
	for _, st := range []string{StartStarted, StartStarting, StartUnsure, StartNot} {
		lines = append(lines, titleLines(startWords[st], startedOn[startWords[st]])...)
	}
	for i := range lines {
		lines[i].Label = cutRunes(lines[i].Label, MaxReviewTitleRunes+20)
		lines[i].Value = cutRunes(lines[i].Value, maxAnswerValueRunes)
	}
	a := Answer{Heading: cutRunes(orHeading(b.Label, "A review"), maxAnswerLabelRunes), Lines: lines}
	cut := false
	if !whole {
		a.Lines, cut = budgeted(lines, maxReviewAnswerBudget)
	}
	return a, cut
}

// startWords is what a start came to, as the page's screen labels it.
var startWords = map[string]string{StartStarted: "Agent started", StartStarting: "Agent asked for, no answer yet",
	StartUnsure: "May not have started: look before you start it again", StartNot: "Approved, but nothing was started"}

// titleLines is titles joined with ", " as lines of at most
// maxAnswerValueRunes each, the first labelled label, the rest "label
// (continued)": a long list is never cut by a line's own bound.
func titleLines(label string, titles []string) []AnswerLine {
	var out []AnswerLine
	var cur strings.Builder
	runes := 0
	flush := func() {
		if runes == 0 {
			return
		}
		l := label
		if len(out) > 0 {
			l += " (continued)"
		}
		out = append(out, AnswerLine{Label: l, Value: cur.String()})
		cur.Reset()
		runes = 0
	}
	for _, t := range titles {
		n := utf8.RuneCountInString(t)
		if runes > 0 && runes+2+n > maxAnswerValueRunes {
			flush()
		}
		if runes > 0 {
			cur.WriteString(", ")
			runes += 2
		}
		cur.WriteString(t)
		runes += n
	}
	flush()
	return out
}

// budgeted is lines up to budget runes (labels and values; the first line
// always), the rest one "N more not shown here" line; cut reports it.
func budgeted(lines []AnswerLine, budget int) ([]AnswerLine, bool) {
	used := 0
	for i, l := range lines {
		cost := utf8.RuneCountInString(l.Label) + utf8.RuneCountInString(l.Value)
		if i > 0 && used+cost > budget {
			return append(lines[:i:i], moreLine(len(lines)-i)), true
		}
		used += cost
	}
	return lines, false
}

// renderReview is a review's markup: its label; with variants, the switch;
// the progress and "Approve all remaining"; a heading (and its own "Approve
// all remaining") wherever an item's group differs from the one before —
// with rank, also the group's rank count and Clear ranking, and a heading of
// just those for the items with no group; per item (with rank, after its
// rank badge) a toggle (its title, and its decision once made), its body (hidden
// until expanded; one per variant, all but the first hidden), its decision
// buttons and, with Change, its note; and the sticky bar that saves. Every
// author string is escaped; a body and the meta are the page's markdown
// (markdownWithAssets). Nothing here runs: reviewJS does.
func renderReview(b Block, o RenderOptions) string {
	esc := html.EscapeString
	id := esc(b.ID)
	decs := b.ReviewDecisions()
	approve := contains(decs, DecisionApprove)
	// An item that starts an agent is approved by its own button alone, so
	// "Approve all remaining" is drawn only where it has something to approve.
	all, allIn := false, map[int]bool{}
	for i, run := 0, 0; i < len(b.Items); i++ {
		if i == 0 || b.Items[i].Group != b.Items[i-1].Group {
			run++
		}
		if approve && b.Items[i].Start == nil {
			all, allIn[run] = true, true
		}
	}
	n := strconv.Itoa(len(b.Items))
	md := func(text string) string {
		if o.Markdown != nil {
			return markdownWithAssets(text, o)
		}
		return `<pre>` + esc(text) + `</pre>`
	}
	var out strings.Builder
	out.WriteString(`<section class="mp-block mp-review" data-muster-component="` + id + `" data-muster-kind="review" data-muster-items="` + n +
		`" data-muster-decisions="` + strings.Join(decs, " ") + `"`)
	if b.Required {
		out.WriteString(` data-muster-required`)
	}
	if b.Rank {
		out.WriteString(` data-muster-rank`)
	}
	if b.Label != "" {
		out.WriteString(` aria-labelledby="` + id + `-l"><p class="mp-label" id="` + id + `-l">` + esc(b.Label) + `</p>`)
	} else {
		out.WriteString(` aria-label="Review">`)
	}
	if len(b.Variants) > 0 {
		out.WriteString(`<div class="mp-review-variants" role="group" aria-label="Show">`)
		for i, v := range b.Variants {
			pressed := "false"
			if i == 0 {
				pressed = "true"
			}
			out.WriteString(`<button type="button" class="mp-secondary" data-muster-variant="` + esc(v) + `" aria-pressed="` + pressed + `">` + esc(v) + `</button>`)
		}
		out.WriteString(`</div>`)
	}
	out.WriteString(`<div class="mp-review-top"><span data-muster-progress>0 of ` + n + ` decided</span>`)
	if all {
		out.WriteString(`<button type="button" class="mp-secondary" data-muster-approve-all>Approve all remaining</button>`)
	}
	out.WriteString(`</div>`)
	group, open, g := "", false, 0
	for i, it := range b.Items {
		if !open || it.Group != group {
			if open {
				out.WriteString(`</ul>`)
			}
			g++
			gs := strconv.Itoa(g)
			if it.Group != "" || b.Rank {
				out.WriteString(`<div class="mp-review-ghead">`)
				if it.Group != "" {
					out.WriteString(`<h3 class="mp-review-group" id="` + id + `-g` + gs + `">` + esc(it.Group) + `</h3>`)
				}
				if allIn[g] && it.Group != "" {
					out.WriteString(`<button type="button" class="mp-secondary" data-muster-approve-group="` + gs + `" aria-label="Approve all remaining in ` +
						esc(it.Group) + `">Approve all remaining</button>`)
				}
				if b.Rank {
					// The group's ranking: how many of its items that may be
					// ranked are, and its Clear (reviewJS keeps both current).
					in := ""
					if it.Group != "" {
						in = " in " + esc(it.Group)
					}
					out.WriteString(`<span class="mp-review-rankcount" data-muster-rank-count="` + gs + `">` + reviewNoneToRank + `</span>` +
						`<button type="button" class="mp-secondary" data-muster-rank-clear="` + gs + `" aria-label="Clear ranking` + in + `" disabled>Clear ranking</button>`)
				}
				out.WriteString(`</div>`)
			}
			out.WriteString(`<ul class="mp-review-list" role="list" data-muster-group="` + gs + `">`)
			group, open = it.Group, true
		}
		is := strconv.Itoa(i)
		title := esc(it.Title)
		starts := ""
		now := o.Starts[StartKey(b.ID, it.ID)]
		lands := it.Start != nil && o.StartLands != nil && o.StartLands(it.Start.Repo)
		if it.Start != nil {
			// What startBrief says of the finished work: a new Approve sends it
			// back (reviewJS), and the server holds it to its own rule.
			starts = ` data-muster-lands="` + yesNo(lands) + `" data-muster-start`
			if now.Again {
				starts += ` data-muster-start-again`
			}
		}
		out.WriteString(`<li class="mp-review-item" data-muster-item="` + is + `" data-muster-id="` + esc(it.ID) + `" data-muster-name="` + title + `"` + starts + `>`)
		if b.Rank {
			// The item's rank badge, before its title: "–" (and disabled)
			// until the item is approved or changed, then "Rank", then its
			// number (reviewJS).
			out.WriteString(`<div class="mp-review-head"><button type="button" class="mp-review-rank" data-muster-rank aria-pressed="false" aria-label="Rank ` + title +
				`: approve or change it first" disabled>–</button>`)
		}
		out.WriteString(`<button type="button" class="mp-review-toggle" aria-expanded="false" aria-controls="` + id + `-b` + is + `">` +
			`<span class="mp-review-title">` + title + `</span><span class="mp-review-said" data-muster-said></span></button>`)
		if b.Rank {
			out.WriteString(`</div>`)
		}
		if it.Start != nil {
			out.WriteString(startLine(it.Start) + startNowLine(now))
		}
		out.WriteString(`<div class="mp-review-body" id="` + id + `-b` + is + `" hidden>`)
		if it.Body != nil && it.Body.Variants != nil {
			for j, v := range b.Variants {
				hide := ""
				if j > 0 {
					hide = " hidden"
				}
				out.WriteString(`<div class="mp-review-text mp-markdown" data-muster-variant-body="` + esc(v) + `"` + hide + `>` + md(it.Body.For(v)) + `</div>`)
			}
		} else if it.Body != nil {
			out.WriteString(`<div class="mp-review-text mp-markdown">` + md(it.Body.Text) + `</div>`)
		}
		if it.Meta != "" {
			out.WriteString(`<div class="mp-review-meta mp-markdown">` + md(it.Meta) + `</div>`)
		}
		if it.Start != nil {
			out.WriteString(startBrief(it.Start, lands))
		}
		out.WriteString(`</div><div class="mp-review-decide" role="group" aria-label="Decide: ` + title + `">`)
		for _, d := range decs {
			out.WriteString(`<button type="button" class="mp-secondary" data-muster-decide="` + d + `" aria-pressed="false">` + reviewButton[d] + `</button>`)
		}
		out.WriteString(`</div>`)
		if contains(decs, DecisionChange) {
			out.WriteString(`<div class="mp-review-note" hidden><label for="` + id + `-n` + is + `">What should change?</label>` +
				`<textarea id="` + id + `-n` + is + `" rows="3" maxlength="` + strconv.Itoa(MaxReviewNoteRunes) + `" data-muster-note></textarea></div>`)
		}
		out.WriteString(`</li>`)
	}
	if open {
		out.WriteString(`</ul>`)
	}
	out.WriteString(`<div class="mp-review-bar"><span data-muster-progress>0 of ` + n + ` decided</span><span aria-hidden="true">·</span>` +
		`<button type="button" data-muster-save aria-keyshortcuts="Control+Enter Meta+Enter">` + esc(submitLabel(b, "Save decisions")) + `</button>` + keysHint +
		`<p class="mp-status" role="status" data-muster-status></p>` +
		`<p class="mp-review-kept" data-muster-kept hidden>Not kept for a reload in this tab: Save to keep these decisions.</p></div></section>`)
	return out.String()
}

// yesNo is a yes or a no as an attribute the script reads.
func yesNo(b bool) string {
	if b {
		return "yes"
	}
	return "no"
}

// reviewNoneToRank is a group's rank count while none of its items may be
// ranked (none approved or changed).
const reviewNoneToRank = "None to rank yet"

// reviewJS is the SDK's review part for version v, inside the SDK's own
// function (it uses send, landEl/landAt, next and the saved D, W, R, ST). A
// version with no review gets a rev that does nothing.
//
// 🔴 IT USES NO PROMISE AND NO .then (the SDK's rule: a page's script may
// have replaced them) and builds every message to the shell through send.
//
//   - A decision is local until Save: a press marks the item at once (a
//     second press of the same decision takes it back) and sends nothing.
//     After Approve or Drop the item folds, and the keyboard moves to the
//     NEXT undecided item, unfolded, through the SDK's landing window (a
//     press within it is held, so a double press decides one item, never
//     two). Change unfolds the note instead, and the keyboard goes there.
//   - "Approve all remaining" — the block's, and each group's — approves
//     only the items in its scope that have no decision yet, never one that
//     starts an agent (review_start.go): that is approved on its own button,
//     with its brief unfolded.
//   - Save sends {decisions} once, the decided items only; with required,
//     every item first; a Change needs its note. A second Save waits for
//     the first's answer.
//   - With rank (data-muster-rank), an approved or changed item's badge
//     ranks it in its group: a press gives it the group's next number, a
//     press of a ranked one takes its number away and the group's later
//     ones move up one — as a Drop of it, or its decision taken back, does.
//     The badge then holds a press for the landing window (a double tap
//     ranks once). A group's Clear ranking takes all of its numbers away.
//     Save sends each ranked decision's rank.
//   - The unsaved decisions, notes and ranks are kept (keep/recall,
//     KeepKeys) and recalled on load unless the viewer already pressed
//     something; recalled ranks are made 1 to k per group again.
func reviewJS(v Version) string {
	if !HasReview(v.Blocks) {
		return `function rev(){}`
	}
	return `// THE REVIEW (review.go).
var RVER=` + strconv.Itoa(v.Version) + `,revs=[],RLAB={approve:"Approved",change:"To change",drop:"Dropped"},RHAS=Object.prototype.hasOwnProperty,RNONE=` + jsString(reviewNoneToRank) + `;
function rev(){
 var l=D.querySelectorAll('section[data-muster-kind="review"]');for(var i=0;i<l.length;i++)revOne(l[i]);
 var vs=false;for(i=0;i<revs.length;i++)if(revs[i].vars.length)vs=true;
 if(vs)send("recall",` + jsString(ReviewVariantKey) + `,null,function(ok,x){if(ok&&typeof x==="string")revShow(x,false);});
}
// revShow shows variant x in every review that has it; keep, when the viewer
// chose it, remembers it for the page.
function revShow(x,keep){for(var i=0;i<revs.length;i++)revs[i].show(x);if(keep)send("keep",` + jsString(ReviewVariantKey) + `,x,function(){});}
function revOne(sec){
 var id=sec.getAttribute("data-muster-component"),req=sec.hasAttribute("data-muster-required"),key="v"+RVER+":"+id,
  DEC=(sec.getAttribute("data-muster-decisions")||"").split(" "),lis=sec.querySelectorAll("li[data-muster-item]"),items=[],dec=[],notes=[],rk=[],
  RANK=sec.hasAttribute("data-muster-rank"),heldRb=null,heldAt=0,savedSig=null,busy=false,touched=false,keepAt=0,i;
 for(i=0;i<lis.length;i++){var li=lis[i],ul=li.parentNode;items.push({li:li,id:li.getAttribute("data-muster-id")||"",name:li.getAttribute("data-muster-name")||"",st:li.hasAttribute("data-muster-start"),again:li.hasAttribute("data-muster-start-again"),la:li.getAttribute("data-muster-lands"),sv:false,
  tg:li.querySelector(".mp-review-toggle"),body:li.querySelector(".mp-review-body"),said:li.querySelector("[data-muster-said]"),
  btns:li.querySelectorAll("[data-muster-decide]"),nb:li.querySelector(".mp-review-note"),note:li.querySelector("textarea[data-muster-note]"),
  rb:li.querySelector("[data-muster-rank]"),g:ul&&ul.getAttribute?ul.getAttribute("data-muster-group")||"":""});dec.push("");notes.push("");rk.push(0);}
 var n=items.length,bar=sec.querySelector(".mp-review-bar"),saveBtn=bar&&bar.querySelector("[data-muster-save]"),status=bar&&bar.querySelector("[data-muster-status]"),
  progs=sec.querySelectorAll("[data-muster-progress]"),vbtns=sec.querySelectorAll("[data-muster-variant]"),vars=[],kept=bar&&bar.querySelector("[data-muster-kept]"),
  rcounts=sec.querySelectorAll("[data-muster-rank-count]"),rclears=sec.querySelectorAll("[data-muster-rank-clear]");
 for(i=0;i<vbtns.length;i++)vars.push(vbtns[i].getAttribute("data-muster-variant"));
 function say(t,bad){if(status){status.textContent=t;status.className="mp-status"+(t?(bad?" mp-bad":" mp-good"):"");}}
 function count(){var c=0;for(var j=0;j<n;j++)if(dec[j])c++;return c;}
 // sig is the decisions as one string, and hash a short fingerprint of it:
 // what "Saved." compares, kept in place of the saved decisions themselves.
 function sig(){var o=[];for(var j=0;j<n;j++)if(dec[j])o.push(items[j].id+"="+dec[j]+(rk[j]?"#"+rk[j]:"")+(dec[j]==="change"?":"+notes[j].trim():""));return o.join("\n");}
 function hash(s){var h=2166136261;for(var j=0;j<s.length;j++){h^=s.charCodeAt(j);h=Math.imul(h,16777619)>>>0;}return String(h);}
 function paintItem(k){
  var it=items[k],d=dec[k];it.li.setAttribute("data-muster-decision",d);
  for(var j=0;j<it.btns.length;j++){var b=it.btns[j];b.setAttribute("aria-pressed",b.getAttribute("data-muster-decide")===d?"true":"false");}
  if(it.said)it.said.textContent=d?RLAB[d]:"";
  if(it.nb)it.nb.hidden=d!=="change";
 }
 // THE RANKING (rank: true). rk[k] is item k's place in its group (0: none);
 // only an approved or changed item has one, and a group's are 1 to k.
 function canRank(k){return RANK&&(dec[k]==="approve"||dec[k]==="change");}
 // unrank takes item k's rank away and closes the gap: its group's items
 // after it move up one.
 function unrank(k){var r=rk[k],g=items[k].g;if(!r)return;rk[k]=0;for(var j=0;j<n;j++)if(items[j].g===g&&rk[j]>r)rk[j]--;}
 // renumber makes each group's ranks 1 to k again, in their order (a
 // recalled keep's, whatever it held).
 function renumber(){
  var gs={},j;for(j=0;j<n;j++){if(!canRank(j))rk[j]=0;if(rk[j]){(gs[items[j].g]=gs[items[j].g]||[]).push(j);}}
  for(var g in gs)if(RHAS.call(gs,g)){var l=gs[g];l.sort(function(a,b){return rk[a]-rk[b]||a-b;});for(j=0;j<l.length;j++)rk[l[j]]=j+1;}
 }
 function paintRanks(){
  if(!RANK)return;var j,b,c={},m={};
  for(j=0;j<n;j++){var it=items[j],ok=canRank(j),r=rk[j];b=it.rb;
   if(ok){m[it.g]=(m[it.g]||0)+1;if(r)c[it.g]=(c[it.g]||0)+1;}
   if(!b)continue;b.disabled=!ok;b.textContent=r?String(r):ok?"Rank":"–";b.setAttribute("aria-pressed",r?"true":"false");
   b.setAttribute("aria-label",r?"Rank "+r+": "+it.name+". Press to take it away":ok?"Rank "+it.name:"Rank "+it.name+": approve or change it first");}
  for(j=0;j<rcounts.length;j++){var g=rcounts[j].getAttribute("data-muster-rank-count");rcounts[j].textContent=m[g]?(c[g]||0)+" of "+m[g]+" ranked":RNONE;}
  for(j=0;j<rclears.length;j++)rclears[j].disabled=!c[rclears[j].getAttribute("data-muster-rank-clear")];
 }
 // rankTap is a press of item k's badge: the next number in its group, or,
 // ranked, its number taken away. The badge then holds a press of ITSELF
 // for the landing window (a press inside it starts it again): a double
 // press or double tap ranks once, never ranks and unranks. It is the
 // badge's own hold, not the SDK's landing window (landEl), which would
 // also swallow a Ctrl+Enter in it: Ctrl/⌘+Enter on a badge just pressed
 // still saves.
 function rankTap(k){
  var b=items[k].rb,t=Date.now();
  if(b&&b===heldRb&&t-heldAt<` + landMs + `){heldAt=t;return;}
  if(busy||!canRank(k))return;touched=true;
  if(rk[k])unrank(k);else{var m=0;for(var j=0;j<n;j++)if(items[j].g===items[k].g&&rk[j]>m)m=rk[j];rk[k]=m+1;}
  paintRanks();paint();keep();heldRb=b;heldAt=t;
 }
 function clearRanks(g){if(busy)return;touched=true;for(var j=0;j<n;j++)if(items[j].g===g)rk[j]=0;paintRanks();paint();keep();}
 function paint(){
  var t=count()+" of "+n+" decided";for(var j=0;j<progs.length;j++)progs[j].textContent=t;
  if(!busy){if(savedSig!==null&&savedSig===hash(sig()))say("Saved.");else if(savedSig!==null)say("Changed since you saved: Save again to send these decisions.");else say("");}
 }
 function keepNow(){
  var d={},m={},r={},v={},l={};for(var j=0;j<n;j++){if(dec[j])d[items[j].id]=dec[j];if(notes[j])m[items[j].id]=notes[j];if(rk[j])r[items[j].id]=rk[j];if(items[j].sv)v[items[j].id]=1;else if(items[j].st&&dec[j]==="approve")l[items[j].id]=items[j].la;}
  send("keep",key,{d:d,n:m,r:r,s:v,l:l,h:savedSig},function(ok){if(kept)kept.hidden=!!ok;});
 }
 // keep is keepNow, at most once per typing pause (a note's every key).
 function keep(later){if(!later)return keepNow();var t=++keepAt;R(ST,W,[function(){if(t===keepAt)keepNow();},300]);}
 function expand(k,on){var it=items[k];if(!it||!it.body)return;it.body.hidden=!on;it.tg.setAttribute("aria-expanded",on?"true":"false");it.li.classList.toggle("mp-open",on);}
 // undecided is the first item from k on with no decision, then from the
 // top; -1 when every item has one.
 function undecided(k){for(var j=k;j<n;j++)if(!dec[j])return j;for(j=0;j<k&&j<n;j++)if(!dec[j])return j;return -1;}
 // land moves the keyboard to el through the SDK's landing window: a press
 // on it within the window is held.
 function land(el){if(!el)return;try{el.scrollIntoView({block:"center"});}catch(e){}landEl=el;landAt=Date.now();el.focus({preventScroll:true});}
 function decide(k,d){
  if(busy||k<0||k>=n||DEC.indexOf(d)<0)return;touched=true;
  // An Approve that started nothing is made again with one press: it is new
  // in the next Save.
  if(d==="approve"&&dec[k]===d&&items[k].sv&&items[k].again){items[k].sv=items[k].again=false;savedSig=null;paint();keep();say("Approved again: Save to start it.");return;}
  // What an agent would be told is read before it is approved: the first
  // press on a folded item unfolds it.
  if(d==="approve"&&dec[k]!==d&&items[k].st&&items[k].body&&items[k].body.hidden){expand(k,true);return;}
  dec[k]=dec[k]===d?"":d;items[k].sv=false;if(!canRank(k))unrank(k);paintItem(k);paintRanks();paint();keep();
  if(!dec[k])return;
  if(d==="change"){expand(k,true);if(items[k].note)items[k].note.focus();return;}
  expand(k,false);
  var nx=undecided(k+1);
  if(nx<0){land(saveBtn);return;}
  expand(nx,true);land(items[nx].btns[0]||items[nx].tg);
 }
 // approveAll approves every item of group g (every item: g null) that has
 // no decision yet; a decided item keeps its decision.
 function approveAll(g){
  if(busy||DEC.indexOf("approve")<0)return;touched=true;
  for(var j=0;j<n;j++){if(dec[j]||items[j].st||(g!==null&&items[j].g!==g))continue;dec[j]="approve";paintItem(j);expand(j,false);}
  paintRanks();paint();keep();
 }
 function save(){
  if(busy||!saveBtn)return;
  var c=count(),j;
  if(!c){say("Decide at least one item first.",true);return;}
  if(req&&c<n){say("Decide every item first: "+(n-c)+" of "+n+" have no decision yet.",true);j=undecided(0);if(j>=0){expand(j,true);land(items[j].btns[0]);}return;}
  for(j=0;j<n;j++)if(dec[j]==="change"&&!notes[j].trim()){say("Say what should change in “"+items[j].name+"” first.",true);expand(j,true);if(items[j].note)items[j].note.focus();return;}
  busy=true;saveBtn.disabled=true;say("Sending…");
  var data=[],s=hash(sig());
  for(j=0;j<n;j++)if(dec[j]){var o={id:items[j].id,decision:dec[j]};if(dec[j]==="change")o.note=notes[j].trim();if(rk[j])o.rank=rk[j];if(items[j].st&&dec[j]==="approve"&&!items[j].sv){o.new=true;if(items[j].la)o.lands=items[j].la==="yes";}data.push(o);}
  send("submit",id,{decisions:data},function(ok,x){
   busy=false;saveBtn.disabled=false;
   if(ok){
    var left=x&&x.left&&typeof x.left==="object"?x.left:[],ag=x&&x.again&&typeof x.again==="object"?x.again:[];savedSig=left.length?null:s;
    for(j=0;j<n;j++)items[j].sv=items[j].st&&dec[j]==="approve"&&left.indexOf(items[j].id)<0;
    for(j=0;j<n;j++)items[j].again=ag.indexOf(items[j].id)>=0;
    keep();paint();if(x&&typeof x.note==="string"&&x.note)say(x.note,left.length>0);if(!left.length)next(sec);}else{paint();say(x||"It could not be sent.",true);}
  });
 }
 function show(x){
  if(vars.indexOf(x)<0)return;
  for(var j=0;j<vbtns.length;j++)vbtns[j].setAttribute("aria-pressed",vbtns[j].getAttribute("data-muster-variant")===x?"true":"false");
  var bs=sec.querySelectorAll("[data-muster-variant-body]");for(j=0;j<bs.length;j++)bs[j].hidden=bs[j].getAttribute("data-muster-variant-body")!==x;
 }
 revs.push({vars:vars,show:show});
 for(i=0;i<n;i++)(function(k){
  var it=items[k];
  if(it.tg)it.tg.addEventListener("click",function(){expand(k,!!it.body&&it.body.hidden);});
  for(var j=0;j<it.btns.length;j++)(function(b){b.addEventListener("click",function(){decide(k,b.getAttribute("data-muster-decide"));});})(it.btns[j]);
  if(it.note)it.note.addEventListener("input",function(){touched=true;notes[k]=it.note.value;paint();keep(true);});
  if(it.rb)it.rb.addEventListener("click",function(){rankTap(k);});
 })(i);
 for(i=0;i<rclears.length;i++)(function(b){b.addEventListener("click",function(){clearRanks(b.getAttribute("data-muster-rank-clear"));});})(rclears[i]);
 for(i=0;i<vbtns.length;i++)(function(b){b.addEventListener("click",function(){revShow(b.getAttribute("data-muster-variant"),true);});})(vbtns[i]);
 var all=sec.querySelector("[data-muster-approve-all]");if(all)all.addEventListener("click",function(){approveAll(null);});
 var gs=sec.querySelectorAll("[data-muster-approve-group]");
 for(i=0;i<gs.length;i++)(function(b){b.addEventListener("click",function(){approveAll(b.getAttribute("data-muster-approve-group"));});})(gs[i]);
 if(saveBtn)saveBtn.addEventListener("click",save);
 for(i=0;i<n;i++)paintItem(i);
 paintRanks();
 if(n)expand(0,true);
 send("recall",key,null,function(ok,x){
  if(touched)return;
  if(ok&&x&&typeof x==="object"){
   var d=x.d&&typeof x.d==="object"?x.d:{},m=x.n&&typeof x.n==="object"?x.n:{},r=x.r&&typeof x.r==="object"?x.r:{};
   for(var j=0;j<n;j++){var w=items[j].id;
    if(RHAS.call(d,w)&&DEC.indexOf(d[w])>=0)dec[j]=d[w];
    if(RHAS.call(m,w)&&typeof m[w]==="string")notes[j]=m[w].slice(0,` + strconv.Itoa(MaxReviewNoteRunes) + `);
    if(RANK&&RHAS.call(r,w)&&typeof r[w]==="number"&&r[w]>=1)rk[j]=Math.floor(r[w]);
    if(items[j].note)items[j].note.value=notes[j];paintItem(j);}
   renumber();paintRanks();
   savedSig=typeof x.h==="string"?x.h:null;
   // An item that starts an agent is approved anew when nothing runs for it
   // (start-again), when an older muster, which starts nothing, saved it, or
   // when it was pressed, and not saved, beside other words about the finished
   // work than the page has now (data-muster-lands).
   var was=x.s&&typeof x.s==="object"?x.s:null,rd=x.l&&typeof x.l==="object"?x.l:{};
   for(j=0;j<n;j++)if(items[j].st&&dec[j]==="approve"){
    items[j].sv=!!was&&RHAS.call(was,items[j].id);
    if((items[j].again&&items[j].sv)||(savedSig!==null&&!was)||(!items[j].sv&&(!RHAS.call(rd,items[j].id)||rd[items[j].id]!==items[j].la))){dec[j]="";items[j].sv=false;savedSig=null;rk[j]=0;paintItem(j);}}
   renumber();paintRanks();
  }
  for(var k=0;k<n;k++)expand(k,false);var u=undecided(0);expand(u<0?0:u,true);paint();
 });
}`
}

// reviewCSS is the review's styles, carried by a version with a review
// (Content): the palette's roles, as contentCSS names them.
const reviewCSS = `.mp-review .mp-label{margin:0 0 10px}
.mp-review-variants{display:flex;gap:6px;flex-wrap:wrap;margin:0 0 10px}
.mp-review-variants button{min-width:3.5rem}
.mp-review button[aria-pressed=true]{background:var(--accent);color:var(--on-accent);border-color:var(--accent)}
.mp-review-top{display:flex;align-items:center;flex-wrap:wrap;gap:6px 12px;margin:0 0 6px}
.mp-review-top [data-muster-progress],.mp-review-bar [data-muster-progress]{font-weight:600;font-variant-numeric:tabular-nums}
.mp-review-ghead{display:flex;align-items:center;flex-wrap:wrap;gap:6px 12px;margin:18px 0 8px}
.mp-review-group{margin:0;font-size:1em;font-weight:600;color:var(--fg2);flex:1;min-width:10rem}
.mp-review-list{list-style:none;margin:0;padding:0;display:flex;flex-direction:column;gap:8px}
.mp-review-item{border:1px solid var(--line);border-radius:12px;padding:6px 10px 10px;min-width:0}
.mp-review-item[data-muster-decision=approve]{border-color:var(--good)}.mp-review-item[data-muster-decision=drop]{opacity:.7}
.mp-review-toggle{display:flex;align-items:center;gap:8px;width:100%;align-self:stretch;padding:8px 2px;background:transparent;color:var(--fg);border:0;text-align:left;font-weight:600}
.mp-review-toggle::before{content:"▸";flex:none;color:var(--fg2)}.mp-review-toggle[aria-expanded=true]::before{content:"▾"}
.mp-review-title{flex:1;min-width:0;overflow-wrap:anywhere}
.mp-review-said{flex:none;font-size:13px;font-weight:500;color:var(--fg2)}.mp-review-said:empty{display:none}
.mp-review-body{padding:4px 2px 8px}.mp-review-body[hidden],.mp-review-note[hidden],[data-muster-variant-body][hidden]{display:none}
.mp-review-meta{margin-top:8px;font-size:14px;color:var(--fg2)}
.mp-review-decide{display:flex;gap:8px;flex-wrap:wrap}
.mp-review-starts{margin:0 2px 8px;font-size:14px;color:var(--fg2)}.mp-review-told{margin:12px 0 4px;font-size:14px;color:var(--fg2)}
.mp-review-brief{margin:0;padding:10px;border:1px solid var(--line);border-radius:8px;background:var(--s1);white-space:pre-wrap;overflow-wrap:anywhere;font-size:14px}
.mp-review-note{display:flex;flex-direction:column;gap:6px;margin-top:8px}
.mp-review-bar{position:sticky;bottom:0;z-index:1;display:flex;flex-wrap:wrap;align-items:center;gap:6px 10px;margin-top:14px;padding:10px 14px calc(10px + env(safe-area-inset-bottom));
background:var(--bg);border:1px solid var(--line);border-radius:12px}
.mp-review-bar .mp-status{flex-basis:100%}.mp-review-bar .mp-status:empty{display:none}
.mp-review-kept{flex-basis:100%;margin:0;font-size:14px;color:var(--fg2)}.mp-review-kept[hidden]{display:none}
.mp-review-head{display:flex;align-items:center;gap:8px}.mp-review-head .mp-review-toggle{flex:1;min-width:0;width:auto}
.mp-review-rank{flex:none;align-self:center;min-width:44px;min-height:44px;padding:0 10px;border-radius:22px;border:1px solid var(--edge);background:var(--s1);color:var(--fg);
font-weight:700;font-variant-numeric:tabular-nums;touch-action:manipulation}
.mp-review-rank:disabled{color:var(--fg2);border-color:var(--line);opacity:.6;cursor:default}
.mp-review-rankcount{font-size:14px;color:var(--fg2);font-variant-numeric:tabular-nums}
.mp-review-ghead .mp-review-rankcount:first-child{flex:1}`
