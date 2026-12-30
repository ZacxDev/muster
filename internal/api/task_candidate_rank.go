package api

import (
	"context"
	"math"
	"sort"
	"strings"
	"unicode"

	"github.com/ZacxDev/muster/internal/focus"
	"github.com/ZacxDev/muster/internal/mirror"
	"github.com/ZacxDev/muster/internal/notes"
)

// THE ORDER OF THE SESSIONS A TASK OR A MESSAGE COULD GO TO (candidates): the
// ones whose work shares the most words with it first, then the most recently
// active. The chief's turn shows only the first few (plugins.MaxCandidates), and
// by recency alone the session that did this work last week is not among them.
//
// 🔴 IT ORDERS THE LIST AND CHOOSES NO SESSION. Where a list was shown, every
// session judge allows can be named, on it or not, and no score is shown to the
// chief: a text stuffed with one session's words moves that session up, and the
// chief still has to judge it. For a message it also decides whether there is a
// list at all (rankScore.meaningful), and with none no pick is taken (judgedRoute).

const (
	// A word of the task's title counts twice one of its body, and a word of what
	// a session is on now, its repository or a linked task counts more than one
	// only its older focuses hold.
	rankTitleWord = 2.0
	rankBodyWord  = 1.0
	// A word of a MESSAGE's subject only breaks ties: a chat plugin's subject is a
	// header, where the messages came from and how many.
	rankHeaderWord = 0.25
	rankNow        = 1.0
	rankPast       = 0.6
	// rankIdentifier is each identifier of the task (a host, a version) that the
	// session hint found in a session's recent focus.
	rankIdentifier = 5.0
	// rankMinWords is how many telling words a session must share with a plugin
	// message to be listed for it.
	rankMinWords = 2
	// rankTasks is how many of a session's linked tasks are read.
	rankTasks = 10
)

// rankCommon is words that say nothing about what a task is about. Words common
// among the sessions themselves are discounted by how many hold them.
var rankCommon = func() map[string]bool {
	m := map[string]bool{}
	for _, w := range strings.Fields(`the and for with that this from have has had was were are not but you your our can could
		should would will shall may might must into onto over under about after before then than them they their there here
		when where which what who why how all any each every some more most other same such only own out off too very just
		also new old one two first last way make made use used using need needs want wants get got add added please set work
		working task thing things like it its is in on of to as at by be do does did done or if so we us an no yes up`) {
		m[rankStem(w)] = true
	}
	return m
}()

// rankStem folds a plural onto its singular ("keys", "key").
func rankStem(w string) string {
	if len(w) > 3 && strings.HasSuffix(w, "s") && !strings.HasSuffix(w, "ss") {
		return w[:len(w)-1]
	}
	return w
}

// rankWords is text's words as the ranking compares them: lower-cased runs of
// letters and digits, three characters or more, without the common ones.
func rankWords(text string) map[string]bool {
	out := map[string]bool{}
	for _, w := range strings.FieldsFunc(strings.ToLower(text), func(r rune) bool { return !unicode.IsLetter(r) && !unicode.IsDigit(r) }) {
		if w = rankStem(w); len([]rune(w)) >= 3 && !rankCommon[w] {
			out[w] = true
		}
	}
	return out
}

// rankDoc is one session's words: what it is on now (with its repository and
// linked tasks), what it was on, and how many of the item's identifiers its
// focus carries.
type rankDoc struct {
	now, past   string
	identifiers int
}

// rankScore is what one session shares with an item.
type rankScore struct {
	score float64
	// words is how many different words of the item's BODY it shares that few
	// sessions hold (rankFew): what meaningful reads.
	words       int
	identifiers int
}

// meaningful is whether the session shares enough to be worth showing for a
// plugin message: an identifier, or rankMinWords words that say something, all of
// them the body's. 🔴 THE SUBJECT COUNTS FOR NOTHING HERE. "chat #cluster-keys: 1
// message" shares two words with a session on keys whatever was said in it.
func (r rankScore) meaningful() bool { return r.identifiers > 0 || r.words >= rankMinWords }

// rankFew is whether a word held of n sessions hold tells them apart.
func rankFew(held, n int) bool { return held <= 2 || held*4 <= n }

// rankScores is how much each of docs shares with an item of title (a word of it
// worth titleWord) and body: the sum over the item's words each holds, a word
// worth less the more of docs hold it.
func rankScores(title string, titleWord float64, body string, docs []rankDoc) []rankScore {
	words, said := map[string]float64{}, rankWords(body)
	for w := range said {
		words[w] = rankBodyWord
	}
	for w := range rankWords(title) {
		words[w] = max(words[w], titleWord)
	}
	now, past := make([]map[string]bool, len(docs)), make([]map[string]bool, len(docs))
	held := map[string]int{}
	for i, d := range docs {
		now[i], past[i] = rankWords(d.now), rankWords(d.past)
		for w := range words {
			if now[i][w] || past[i][w] {
				held[w]++
			}
		}
	}
	out := make([]rankScore, len(docs))
	for i, d := range docs {
		out[i] = rankScore{score: rankIdentifier * float64(d.identifiers), identifiers: d.identifiers}
		for w, weight := range words {
			rare := math.Log(float64(len(docs)+1) / (float64(held[w]) + 0.5))
			switch {
			case now[i][w]:
				out[i].score += weight * rankNow * rare
			case past[i][w]:
				out[i].score += weight * rankPast * rare
			default:
				continue
			}
			if said[w] && rankFew(held[w], len(docs)) {
				out[i].words++
			}
		}
	}
	return out
}

// rankedSession is a session with what it shares with the item.
type rankedSession struct {
	rankScore
	session mirror.SessionView
}

// rankFor is sessions (most recently active first) in the order the chief is
// shown them for it, a task or a message. matched is how many of its identifiers
// the hint found in each session's focus. What cannot be read ranks on the rest.
func (s *Server) rankFor(ctx context.Context, it routedItem, sessions []mirror.SessionView, fi focusIndex, matched map[string]int) []rankedSession {
	keys := make([]string, 0, len(sessions))
	for _, e := range sessions {
		keys = append(keys, e.SessionKey())
	}
	var linked map[string][]notes.TaskLink
	if s.ext.Notes != nil {
		var err error
		if linked, err = s.ext.Notes.TasksForSessions(ctx, keys, rankTasks, fleetLinkedRoles...); err != nil {
			s.logger.Printf("routes: %s: the sessions' linked tasks: %v", it.name(), err)
		}
	}
	var past map[focus.Subject][]focus.TitleAt
	if s.ext.Focus != nil {
		var err error
		if past, err = s.ext.Focus.RecentTitles(ctx, focus.Live{Mirrors: keys}, s.now().Add(-focus.DefaultHistoryRetention), focus.PaletteTitleRows); err != nil {
			s.logger.Printf("routes: %s: the sessions' earlier focuses: %v", it.name(), err)
		}
	}
	docs := make([]rankDoc, len(sessions))
	for i, e := range sessions {
		sub := focus.MirrorSubject(e.SessionKey())
		var now, was strings.Builder
		now.WriteString(fi[sub].Title + "\n" + fi[sub].Description + "\n" + focus.RepoOf(e.GitHubRepo, e.Repo, nil) + "\n" + fi.mirrorName(e).Text)
		for _, l := range linked[e.SessionKey()] {
			if l.NoteID != it.task.ID {
				now.WriteString("\n" + l.Title)
			}
		}
		for _, t := range past[sub] {
			was.WriteString(t.Title + "\n")
		}
		docs[i] = rankDoc{now: now.String(), past: was.String(), identifiers: matched[e.SessionKey()]}
	}
	title, titleWord, body := it.msg.Subject, rankHeaderWord, it.msg.Body
	if it.isTask() {
		title, titleWord, body = it.task.Title, rankTitleWord, it.task.Body
	}
	out := make([]rankedSession, len(sessions))
	for i, sc := range rankScores(title, titleWord, body, docs) {
		out[i] = rankedSession{sc, sessions[i]}
	}
	sort.SliceStable(out, func(a, b int) bool { return out[a].score > out[b].score })
	return out
}
