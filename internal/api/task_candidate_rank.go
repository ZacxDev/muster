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

// THE ORDER OF THE SESSIONS A TASK COULD GO TO (taskCandidates): the ones whose
// work shares the most words with the task first, then the most recently active.
// An owner with sixty windows sees only so many of them in one turn, and by
// recency alone the session that did this work last week is not among them.
//
// 🔴 IT ORDERS THE LIST AND CHOOSES NOTHING. Every session judgeTask allows can
// be named, listed or not, and no score is shown to the chief or read by the
// server: a task that stuffs its text with one session's words moves that
// session up the list, and the chief still has to judge it.

const (
	// A word of the task's title counts twice one of its body, and a word of what
	// a session is on now, its repository or a linked task counts more than one
	// only its older focuses hold.
	rankTitleWord = 2.0
	rankBodyWord  = 1.0
	rankNow       = 1.0
	rankPast      = 0.6
	// rankIdentifier is each identifier of the task (a host, a version) that the
	// session hint found in a session's recent focus.
	rankIdentifier = 5.0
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
// linked tasks), what it was on, and how many of the task's identifiers its
// focus carries.
type rankDoc struct {
	now, past   string
	identifiers int
}

// rankScores is how much each of docs shares with a task of title and body: the
// sum over the task's words each holds, a word worth less the more of docs hold
// it.
func rankScores(title, body string, docs []rankDoc) []float64 {
	words := map[string]float64{}
	for w := range rankWords(body) {
		words[w] = rankBodyWord
	}
	for w := range rankWords(title) {
		words[w] = rankTitleWord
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
	out := make([]float64, len(docs))
	for i, d := range docs {
		out[i] = rankIdentifier * float64(d.identifiers)
		for w, weight := range words {
			rare := math.Log(float64(len(docs)+1) / (float64(held[w]) + 0.5))
			switch {
			case now[i][w]:
				out[i] += weight * rankNow * rare
			case past[i][w]:
				out[i] += weight * rankPast * rare
			}
		}
	}
	return out
}

// rankForTask is sessions (most recently active first) in the order the chief is
// shown them for task n. matched is each session's identifiers the hint found.
// What cannot be read ranks on the rest.
func (s *Server) rankForTask(ctx context.Context, n notes.Note, sessions []mirror.SessionView, fi focusIndex,
	linked map[string][]notes.TaskLink, matched map[string][]string) []mirror.SessionView {
	keys := make([]string, 0, len(sessions))
	for _, e := range sessions {
		keys = append(keys, e.SessionKey())
	}
	var past map[focus.Subject][]focus.TitleAt
	if s.ext.Focus != nil {
		var err error
		if past, err = s.ext.Focus.RecentTitles(ctx, focus.Live{Mirrors: keys}, s.now().Add(-focus.DefaultHistoryRetention), focus.PaletteTitleRows); err != nil {
			s.logger.Printf("routes: task %d: the sessions' earlier focuses: %v", n.ID, err)
		}
	}
	docs := make([]rankDoc, len(sessions))
	for i, e := range sessions {
		sub := focus.MirrorSubject(e.SessionKey())
		var now, was strings.Builder
		now.WriteString(fi[sub].Title + "\n" + fi[sub].Description + "\n" + focus.RepoOf(e.GitHubRepo, e.Repo, nil) + "\n" + fi.mirrorName(e).Text)
		for _, l := range linked[e.SessionKey()] {
			if l.NoteID != n.ID {
				now.WriteString("\n" + l.Title)
			}
		}
		for _, t := range past[sub] {
			was.WriteString(t.Title + "\n")
		}
		docs[i] = rankDoc{now: now.String(), past: was.String(), identifiers: len(matched[e.SessionKey()])}
	}
	scores := rankScores(n.Title, n.Body, docs)
	order := make([]int, len(sessions))
	for i := range order {
		order[i] = i
	}
	sort.SliceStable(order, func(a, b int) bool { return scores[order[a]] > scores[order[b]] })
	out := make([]mirror.SessionView, len(sessions))
	for i, at := range order {
		out[i] = sessions[at]
	}
	return out
}
