package pages

import (
	"encoding/json"
	"html"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/ZacxDev/muster/internal/fence"
)

// ---------------------------------------------------------------------------
// A REVIEW ITEM WHOSE APPROVE STARTS AN AGENT (docs/pages.md "An item that
// starts an agent"; internal/api/page_start.go starts it).
//
// 🔴 WHAT IS SHOWN IS WHAT STARTS. The item carries the start itself (the
// host, the repository, the brief), and muster draws it from there, in its
// own words and as plain text: the author's title and body can describe the
// start but never stand in for it. A version never changes once published, so
// the version answered names the exact text.
//
// 🔴 NEVER BESIDE AN AUTHOR'S SCRIPT. A version with such an item holds no
// html block (validateStarts), so the only script in its frame is muster's,
// and a Save is the owner's own press.
// ---------------------------------------------------------------------------

// ReviewStart is what an item's Approve starts: one Claude Code agent on Host,
// in Repo, told Brief word for word.
type ReviewStart struct {
	Host  string `json:"host"`
	Repo  string `json:"repo"`
	Brief string `json:"brief"`
}

// ReviewStarted is what muster records on a decision whose Approve started an
// agent. 🔴 THE SERVER'S ALONE: a submit that carries it is refused
// (checkReviewDecisions takes no such field).
type ReviewStarted struct {
	// ConfirmedAt is when the start was asked for, on the owner's fresh sign-in.
	ConfirmedAt time.Time `json:"confirmed_at"`
	// State is one of the Start… words below. Where a response is read, a
	// StartStarting is what it came to since (internal/api startsNow).
	State string `json:"state"`
	// Dispatch is the host dispatch's id; Host and Repo where it runs, and
	// BriefSHA256 the SHA-256 of the brief it was given, in hex.
	Dispatch    int64  `json:"dispatch_id"`
	Host        string `json:"host"`
	Repo        string `json:"repo"`
	BriefSHA256 string `json:"brief_sha256"`
}

const (
	StartStarted = "started"
	// StartStarting: the host has not answered yet.
	StartStarting = "starting"
	// StartUnsure: it ended with no window seen, which proves nothing.
	StartUnsure = "unsure"
	// StartNot: the host refused it, or was never asked.
	StartNot = "not_started"
)

// A brief's bounds: what fits a host's first message whole, beside muster's own
// words (mirror.MaxSpawnPrompt), so it is never cut.
const (
	MaxStartBriefBytes = 4 << 10
	MaxStartBriefLines = 200
)

// StartBriefMarker begins the marker of the block a brief is handed over in.
const StartBriefMarker = "page-brief"

var (
	startHostPattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,62}$`)
	startRepoPattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9-]{0,38}/[A-Za-z0-9._-]{1,100}$`)
)

// validateStart checks item i's start and writes its brief as it will be shown
// and told: trimmed, its line ends \n, a tab one space.
func validateStart(b *Block, i int, it *GalleryItem) error {
	st := it.Start
	if st == nil {
		return nil
	}
	if !contains(b.ReviewDecisions(), DecisionApprove) {
		return invalid("item %d (%s): start is what Approve starts, so the review's decisions must offer approve", i+1, it.ID)
	}
	st.Host, st.Repo = strings.TrimSpace(st.Host), strings.TrimSpace(st.Repo)
	st.Brief = strings.TrimSpace(strings.NewReplacer("\r\n", "\n", "\t", " ").Replace(st.Brief))
	switch {
	case !startHostPattern.MatchString(st.Host):
		return invalid("item %d (%s): start.host is the name of one of your machines", i+1, it.ID)
	case !startRepoPattern.MatchString(st.Repo):
		return invalid("item %d (%s): start.repo is owner/name", i+1, it.ID)
	case st.Brief == "":
		return invalid("item %d (%s): start.brief is what the agent is told, and it is empty", i+1, it.ID)
	case len(st.Brief) > MaxStartBriefBytes:
		return invalid("item %d (%s): start.brief holds at most %d KiB", i+1, it.ID, MaxStartBriefBytes>>10)
	case strings.Count(st.Brief, "\n") >= MaxStartBriefLines:
		return invalid("item %d (%s): start.brief has at most %d lines", i+1, it.ID, MaxStartBriefLines)
	case fence.CleanText(st.Brief) != st.Brief:
		// 🔴 What the agent is given is CleanText of this: any difference
		// would start something else than what was shown.
		return invalid("item %d (%s): start.brief holds a control, invisible or text-direction character, or one that could not be read", i+1, it.ID)
	}
	// 🔴 And it is wrapped the way it will be for the agent, and taken back out:
	// a text that does not come back byte for byte is refused here, whatever
	// bent it. The start asks the same of the message it sends.
	if _, ok := fence.Verbatim("", StartBriefMarker, st.Brief); !ok {
		return invalid("item %d (%s): start.brief cannot be handed to an agent word for word", i+1, it.ID)
	}
	for _, l := range strings.Split(st.Brief, "\n") {
		if !plainLine(l) {
			return invalid("item %d (%s): start.brief holds a control, invisible or text-direction character", i+1, it.ID)
		}
		if assetRefPattern.MatchString(l) {
			return invalid("item %d (%s): start.brief holds an asset reference; it is plain words", i+1, it.ID)
		}
	}
	return nil
}

// HasStarts reports whether blocks hold a review item that starts an agent.
func HasStarts(blocks []Block) bool {
	for _, b := range blocks {
		if b.Type != BlockReview {
			continue
		}
		for _, it := range b.Items {
			if it.Start != nil {
				return true
			}
		}
	}
	return false
}

// validateStarts refuses a version that starts agents and holds an author's
// script.
func validateStarts(blocks []Block) error {
	if HasStarts(blocks) && HasHTML(blocks) {
		return invalid("a page with an item that starts an agent holds no html block: its script could press the buttons")
	}
	return nil
}

// ApprovedStarts is the items of component's review that data (CheckSubmit's)
// approves and that start an agent, in the items' order.
func ApprovedStarts(blocks []Block, component string, data []byte) []ReviewItem {
	b, ok := Find(blocks, component)
	if !ok || b.Type != BlockReview {
		return nil
	}
	yes := map[string]bool{}
	for _, d := range decisionsOf(data) {
		yes[d.ID] = d.Decision == DecisionApprove
	}
	var out []ReviewItem
	for _, it := range b.Items {
		if it.Start != nil && yes[it.ID] {
			out = append(out, it)
		}
	}
	return out
}

// WithStarts is data (CheckSubmit's) as it is stored: started recorded on the
// decisions it names, without the decisions in left (approvals that were to
// start something and did not), and without what only the Save needed (New,
// Lands).
// Where one left out was ranked, its group's ranks close up, in their order: a
// stored group's are always 1 to k.
func WithStarts(b Block, data []byte, started map[string]ReviewStarted, left map[string]bool) (json.RawMessage, error) {
	out := struct {
		Decisions []ReviewDecision `json:"decisions"`
	}{Decisions: []ReviewDecision{}}
	for _, d := range decisionsOf(data) {
		if left[d.ID] {
			continue
		}
		d.New, d.Lands = false, nil
		if s, ok := started[d.ID]; ok {
			d.Start = &s
		}
		out.Decisions = append(out.Decisions, d)
	}
	group := map[string]string{}
	for _, it := range b.Items {
		group[it.ID] = it.Group
	}
	ranks := map[string][]int{}
	for _, d := range out.Decisions {
		if d.Rank > 0 {
			ranks[group[d.ID]] = append(ranks[group[d.ID]], d.Rank)
		}
	}
	for g := range ranks {
		slices.Sort(ranks[g])
	}
	for i, d := range out.Decisions {
		if d.Rank > 0 {
			out.Decisions[i].Rank = slices.Index(ranks[group[d.ID]], d.Rank) + 1
		}
	}
	return json.Marshal(out)
}

func decisionsOf(data []byte) []ReviewDecision {
	var in struct {
		Decisions []ReviewDecision `json:"decisions"`
	}
	_ = json.Unmarshal(data, &in)
	return in.Decisions
}

// NewApprovals is the items whose Approve in data was pressed since they were
// last saved (reviewJS): what this Save may start. The others ride along, as
// every Save sends every decision, and start nothing.
func NewApprovals(data []byte) map[string]bool {
	out := map[string]bool{}
	for _, d := range decisionsOf(data) {
		out[d.ID] = d.New && d.Decision == DecisionApprove
	}
	return out
}

// ReadLands is what the page said beside each new Approve in data when it was
// pressed (ReviewDecision.Lands), for those that say.
func ReadLands(data []byte) map[string]bool {
	out := map[string]bool{}
	for _, d := range decisionsOf(data) {
		if d.New && d.Lands != nil {
			out[d.ID] = *d.Lands
		}
	}
	return out
}

// MapStarts is stored data with f applied to each recorded start.
func MapStarts(data []byte, f func(*ReviewStarted)) []byte {
	ds := decisionsOf(data)
	for i := range ds {
		if ds[i].Start != nil {
			f(ds[i].Start)
		}
	}
	out, err := json.Marshal(map[string]any{"decisions": ds})
	if err != nil {
		return data
	}
	return out
}

// ApprovedUnstarted reports whether data approves item and records no start.
func ApprovedUnstarted(data []byte, item string) (decided, unstarted bool) {
	for _, d := range decisionsOf(data) {
		if d.ID == item {
			return true, d.Decision == DecisionApprove && d.Start == nil
		}
	}
	return false, false
}

// StartNow is what an item's start has come to, as the owner's own view says it
// beside the item. Again: nothing runs, so Approve may be pressed anew.
type StartNow struct {
	Words string
	Again bool
}

// StartKey names an item in RenderOptions.Starts.
func StartKey(component, item string) string { return component + "/" + item }

func startNowLine(n StartNow) string {
	if n.Words == "" {
		return ""
	}
	return `<p class="mp-review-starts" data-muster-start-now><strong>` + html.EscapeString(n.Words) + `</strong></p>`
}

// startLine is an item's start in one line, always drawn: also while the item
// is folded.
func startLine(st *ReviewStart) string {
	return `<p class="mp-review-starts" data-muster-starts>Approve starts an agent on <strong>` + html.EscapeString(st.Host) + `</strong>, in <strong>` +
		html.EscapeString(st.Repo) + `</strong>.</p>`
}

// startBrief is the brief as the agent is told it, as plain text, and what
// muster's own rules (internal/api pageStartRules) let it do with the result:
// lands, that the Lander may land it with no further question.
func startBrief(st *ReviewStart, lands bool) string {
	then := "You decide whether it is merged."
	if lands {
		then = "It may then send the finished work to the Lander, which checks it and can land it without asking you again."
	}
	return `<p class="mp-review-told">The agent is told this, word for word:</p><pre class="mp-review-brief" data-muster-brief>` + html.EscapeString(st.Brief) + `</pre>` +
		`<p class="mp-review-told" data-muster-adds>Muster adds its usual rules: the agent works on its own branch and opens a pull request. ` + then + `</p>`
}
