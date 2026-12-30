package api

import (
	"encoding/json"
	"fmt"
	"os"
	"slices"
	"sort"
	"strings"
	"testing"

	"github.com/ZacxDev/muster/internal/plugins"
)

// THE SHORT LIST, REPLAYED (task_candidate_rank.go, plugins.MaxCandidates): an
// invented owner with sixty sessions, tasks and chat messages in plain words
// whose right session is known, and notices that belong to none
// (testdata/routing_corpus.json). It is why the list is as short as it is.
//
// ⚠ IT IS INVENTED TEXT, not anybody's sessions: it says how the ranking behaves
// on words like these, not how often a real chief will find the right session.

type replayCorpus struct {
	Sessions []replaySession `json:"sessions"`
	Items    []struct {
		Kind, Title, Body, Want string
	} `json:"items"`
	None []string `json:"none"`
}

type replaySession struct {
	Name, Repo, Title, Desc string
	Past                    []string
}

func (s replaySession) doc() rankDoc {
	return rankDoc{now: s.Title + "\n" + s.Desc + "\n" + s.Repo + "\n" + s.Name, past: strings.Join(s.Past, "\n")}
}

func loadReplay(t *testing.T) replayCorpus {
	t.Helper()
	b, err := os.ReadFile("testdata/routing_corpus.json")
	if err != nil {
		t.Fatal(err)
	}
	var c replayCorpus
	if err := json.Unmarshal(b, &c); err != nil || len(c.Sessions) != 60 || len(c.Items) != 36 || len(c.None) != 24 {
		t.Fatalf("the corpus: %d sessions, %d items, %d notices (%v)", len(c.Sessions), len(c.Items), len(c.None), err)
	}
	return c
}

// replayDecks are the three owners each item is tried on, always sixty sessions.
var replayDecks = []struct {
	name string
	// listed is how many of the eighteen the turn lists the right session for, at
	// least. A message lists only sessions that share something telling with it
	// (rankScore.meaningful), which is what keeps notices free: a session that
	// moved on, and is known by one old title alone, is often not among them.
	listed map[string]int
	of     func(c replayCorpus, want string) []replaySession
}{
	{"as written", map[string]int{"task": 18, "message": 16}, func(c replayCorpus, _ string) []replaySession { return c.Sessions }},
	// The right session has moved on: what it did is only in its past titles.
	{"moved on", map[string]int{"task": 17, "message": 11}, func(c replayCorpus, want string) []replaySession {
		out := slices.Clone(c.Sessions)
		for i, s := range out {
			if s.Name == want {
				out[i] = replaySession{Name: "Side work", Repo: s.Repo, Title: "Answering review comments", Past: append([]string{s.Title}, s.Past...)}
			}
		}
		return out
	}},
	// Half the others are near-doubles of the rest: one's title over another's
	// description, so the item's words are no longer the right session's alone.
	{"crowded", map[string]int{"task": 18, "message": 16}, func(c replayCorpus, want string) []replaySession {
		out := slices.Clone(c.Sessions)
		n := len(out)
		for i := range out {
			if i%2 == 0 && out[i].Name != want {
				a, b := c.Sessions[(i+1)%n], c.Sessions[(i+3)%n]
				out[i] = replaySession{Name: "Double " + a.Name, Repo: a.Repo, Title: a.Title, Desc: b.Desc}
			}
		}
		return out
	}},
}

// replayRank is where want comes in deck's order for an item, 0 first, and how
// many of deck would be listed for a message.
func replayRank(deck []replaySession, title, body, want string) (rank int, sc rankScore, order []int, meaningful int) {
	docs := make([]rankDoc, len(deck))
	for i, s := range deck {
		docs[i] = s.doc()
	}
	scores := rankScores(title, body, docs)
	order = make([]int, len(deck))
	at := -1
	for i, s := range deck {
		order[i] = i
		if scores[i].meaningful() {
			meaningful++
		}
		if s.Name == want {
			at = i
		}
		// The moved-on deck renames the right one.
		if s.Name == "Side work" {
			at = i
		}
	}
	sort.SliceStable(order, func(a, b int) bool { return scores[order[a]].score > scores[order[b]].score })
	if at < 0 {
		return -1, rankScore{}, order, meaningful
	}
	return slices.Index(order, at), scores[at], order, meaningful
}

// replayBlock is the bytes the sessions' block adds to a turn.
func replayBlock(deck []replaySession, order []int, message bool, shown int) int {
	c := plugins.Candidates{More: len(deck) - shown}
	for _, i := range order[:shown] {
		s := deck[i]
		c.Sessions = append(c.Sessions, plugins.Candidate{ID: fmt.Sprintf("mirror:00000000-0000-4000-8000-%012d", i), Name: s.Name, Focus: s.Title, Repo: s.Repo, Age: "12m ago"})
	}
	m := plugins.Message{ID: 1, Sender: "s", Body: "b"}
	if !message {
		id := int64(7)
		m = plugins.Message{ID: 1, TaskID: &id, Body: `{"event":"assigned"}`}
	}
	turn := func(h plugins.Hints) int {
		h.ChiefJudges = message
		return len(plugins.RenderMessage(plugins.Plugin{Label: "L"}, m, true, h, plugins.Retry{}, nil))
	}
	return turn(plugins.Hints{Candidates: c}) - turn(plugins.Hints{})
}

// TestTheShortListKeepsTheRightSession: on every deck the first
// plugins.MaxCandidates miss the right session at most once in eighteen, the turn
// lists it as often as the deck says, and the block stays small. Run with -v for the
// table docs/decisions.md quotes.
func TestTheShortListKeepsTheRightSession(t *testing.T) {
	c := loadReplay(t)
	sizes := []int{1, 3, 5, 6, plugins.MaxCandidates, 12, 40}
	for _, deck := range replayDecks {
		for _, kind := range []string{"task", "message"} {
			hits, items, listed, bytes, most := map[int]int{}, 0, 0, 0, 0
			for _, it := range c.Items {
				if it.Kind != kind {
					continue
				}
				items++
				d := deck.of(c, it.Want)
				rank, sc, order, meaningful := replayRank(d, it.Title, it.Body, it.Want)
				for _, n := range sizes {
					if rank < n {
						hits[n]++
					}
				}
				shown := plugins.MaxCandidates
				if kind == "message" {
					shown = min(shown, meaningful)
				}
				if rank < shown && (kind == "task" || sc.meaningful()) {
					listed++
				}
				if shown > 0 {
					n := replayBlock(d, order, kind == "message", shown)
					bytes, most = bytes+n, max(most, n)
				}
			}
			var row []string
			for _, n := range sizes {
				row = append(row, fmt.Sprintf("first %d: %d", n, hits[n]))
			}
			t.Logf("%-10s %-7s of %d: %s · in the turn: %d · block %d bytes on average, %d at most", deck.name, kind, items, strings.Join(row, ", "), listed, bytes/items, most)
			if hits[plugins.MaxCandidates] < items-1 {
				t.Errorf("%s: the first %d hold the right session for %d of %d %ss", deck.name, plugins.MaxCandidates, hits[plugins.MaxCandidates], items, kind)
			}
			if listed < deck.listed[kind] {
				t.Errorf("%s: the turn lists the right session for %d of %d %ss", deck.name, listed, items, kind)
			}
			if most > 2200 {
				t.Errorf("%s: a %s's block of %d bytes", deck.name, kind, most)
			}
		}
	}
}

// TestAnOrdinaryNoticeListsNoSessions: of the notices and small talk that belong
// to nobody, at most two share enough with some session to list any.
func TestAnOrdinaryNoticeListsNoSessions(t *testing.T) {
	c := loadReplay(t)
	var listed []string
	for _, n := range c.None {
		if _, _, _, meaningful := replayRank(c.Sessions, "server notices", n, ""); meaningful > 0 {
			listed = append(listed, n)
		}
	}
	t.Logf("%d of %d list a session: %q", len(listed), len(c.None), listed)
	if len(listed) > 2 {
		t.Errorf("%d of %d notices would carry a list: %q", len(listed), len(c.None), listed)
	}
}

// TestRankMeaningful: what "shares something that says anything" is, at its
// boundary: one telling word is not enough, two are, words most sessions hold
// count for nothing, and an identifier is enough alone.
func TestRankMeaningful(t *testing.T) {
	docs := []rankDoc{{now: "invoice export release"}, {now: "invoice release"}, {now: "release"}, {now: "release"}, {now: "release"}, {now: "release", identifiers: 1}}
	got := rankScores("the release", "the invoice export is broken", docs)
	for i, want := range []bool{true, false, false, false, false, true} {
		if got[i].meaningful() != want {
			t.Errorf("session %d (%q): %+v, meaningful %v, want %v", i, docs[i].now, got[i], got[i].meaningful(), want)
		}
	}
}
