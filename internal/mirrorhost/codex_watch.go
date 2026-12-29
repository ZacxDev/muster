package mirrorhost

import (
	"context"
	"path/filepath"
	"time"

	"github.com/fsnotify/fsnotify"

	"github.com/ZacxDev/muster/internal/mirror"
)

// A CODEX WINDOW'S STATE WITHOUT THE WAIT. Its status is read by the listing, which
// runs every Refresh (5 s), so a turn that began, ended or stopped for an approval
// reached muster up to that long after. codexWatch follows the session files the
// listing's Codex windows show and asks for a listing when one of them moves the
// state.
//
// 🔴 A LISTING IS NOT CHEAP AND A WORKING CODEX WRITES ALL THE TIME, so a write alone
// asks for none. What was appended is read (CodexSource, which the next listing
// would read anyway), and only these ask:
//
//   - a turn began or ended;
//   - a call has had no answer for codexCallWait: it may be waiting on the person,
//     which only the pane's title says. Once per call;
//   - that call was answered;
//   - the turn posted a question.
//
// So a turn of a hundred quick commands asks for two. The Refresh stays as the
// backstop, and is all there is where the files cannot be watched.

// CodexSourcer is a Backend with a CodexSource (Tmux).
type CodexSourcer interface{ CodexSource() *CodexSource }

// CodexSource implements CodexSourcer.
func (t Tmux) CodexSource() *CodexSource { return t.Codex }

const (
	// codexSettle gathers the records of one moment into one read.
	codexSettle = 100 * time.Millisecond
	// codexCallWait is how long a call goes unanswered before the title is read.
	codexCallWait = 800 * time.Millisecond
)

// codexTurn is what a session file says that a listing would show.
type codexTurn struct {
	busy bool
	call string // the newest call with no answer
	open int    // the questions nothing answered
}

// turn reads what was appended to the session file at path; ok false when no listing
// has read it yet, or it cannot be read.
func (s *CodexSource) turn(path string) (codexTurn, bool) {
	if s == nil {
		return codexTurn{}, false
	}
	meta, err := s.meta(path)
	if err != nil {
		return codexTurn{}, false
	}
	s.mu.Lock()
	c := s.files[path]
	s.mu.Unlock()
	if c == nil {
		return codexTurn{}, false
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.read(path, meta) != nil {
		return codexTurn{}, false
	}
	t := codexTurn{busy: c.w.State().Busy, open: len(c.w.Questions())}
	if run := c.w.Running(); len(run) > 0 {
		t.call = run[len(run)-1].ToolID
	}
	return t, true
}

type codexWatch struct {
	src      *CodexSource
	onChange func()
	// files is what want last said: each file, and whether the listing that names it
	// found a turn running.
	files chan map[string]bool
}

func newCodexWatch(src *CodexSource, onChange func()) *codexWatch {
	return &codexWatch{src: src, onChange: onChange, files: make(chan map[string]bool, 1)}
}

// want sets the session files followed: those raw's Codex windows show. It never
// blocks.
func (w *codexWatch) want(raw []WindowInfo) {
	files := map[string]bool{}
	for _, wi := range raw {
		if a := wi.Agent; a != nil && a.Runtime == mirror.RuntimeCodex && a.Transcript != "" && a.Codex != nil {
			files[a.Transcript] = a.Codex.Turn == mirror.StatusBusy
		}
	}
	for {
		select {
		case w.files <- files:
			return
		default:
		}
		select {
		case <-w.files:
		default:
		}
	}
}

// start runs the watch until ctx ends or stop is called.
func (w *codexWatch) start(ctx context.Context) (stop func()) {
	ctx, cancel := context.WithCancel(ctx)
	done := make(chan struct{})
	go func() {
		defer close(done)
		w.run(ctx)
	}()
	return func() {
		cancel()
		<-done
	}
}

// followed is one session file: its state as last asked about.
type followed struct {
	last  codexTurn
	since time.Time // when last.call was first seen
	asked bool      // a listing was asked for because last.call went unanswered
}

func (w *codexWatch) run(ctx context.Context) {
	fw, err := fsnotify.NewWatcher()
	if err != nil {
		return // the Refresh is all that is left, as before
	}
	defer fw.Close()
	files := map[string]*followed{}
	dirty := map[string]bool{}
	timer := time.NewTimer(time.Hour)
	defer timer.Stop()
	at := time.Time{}
	wake := func(d time.Duration) {
		if t := time.Now().Add(d); at.IsZero() || t.Before(at) {
			at = t
			timer.Reset(d)
		}
	}
	for {
		select {
		case <-ctx.Done():
			return
		case want := <-w.files:
			for f := range files {
				if _, ok := want[f]; !ok {
					_ = fw.Remove(f)
					delete(files, f)
				}
			}
			for f, busy := range want {
				if files[f] == nil && fw.Add(f) == nil {
					t, ok := w.src.turn(f)
					files[f] = &followed{last: t, since: time.Now()}
					// A short turn that ended between the listing and now was seen by
					// neither, and an idle file is not written again.
					if ok && t.busy != busy {
						w.onChange()
					}
				}
			}
		case ev, ok := <-fw.Events:
			if !ok {
				return
			}
			f := filepath.Clean(ev.Name)
			if files[f] == nil {
				continue
			}
			if ev.Op&(fsnotify.Remove|fsnotify.Rename) != 0 {
				delete(files, f) // the next listing says what the window shows now
				continue
			}
			dirty[f] = true
			wake(codexSettle)
		case <-fw.Errors:
			// Events were lost: read every file.
			for f := range files {
				dirty[f] = true
			}
			wake(codexSettle)
		case <-timer.C:
			at = time.Time{}
			ask := false
			now := time.Now()
			for f, st := range files {
				if dirty[f] {
					if t, ok := w.src.turn(f); ok {
						ask = ask || t.busy != st.last.busy || t.open != st.last.open || (st.asked && t.call != st.last.call)
						if t.call != st.last.call {
							st.since, st.asked = now, false
						}
						st.last = t
					}
				}
				if st.last.call != "" && !st.asked {
					if left := codexCallWait - now.Sub(st.since); left > 0 {
						wake(left)
					} else {
						st.asked, ask = true, true
					}
				}
			}
			clear(dirty)
			if ask {
				w.onChange()
			}
		}
	}
}
