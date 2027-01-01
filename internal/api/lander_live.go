package api

import (
	"context"
	"crypto/sha256"
	"net/http"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/ZacxDev/muster/internal/authz"
)

// THE LANDER'S PAGE FOLLOWS THE LANDER. When something may have been written, the
// page is drawn here as its owner would load it now, and EventLanderChanged is
// sent when that is not what it was. So a pass that changed nothing says nothing.
// An open page then reads GET /lander/live (ui.LanderLiveScript).
//
// Something may have been written after every request to one of the Lander's doors
// that is no read (landerDoors), after a session asked (landerToolCall), and while
// and after each pass (landerFollowPass).
//
// 🔴 IT ONLY WATCHES. Nothing here is between an answer, a yes or a write and the
// Lander's tables, so nothing here can change, hold up or fail one
// (internal/lander risk.go guards that path; keep this off it).
//
// Another replica's writes are seen within a minute: every replica begins a pass.

// EventLanderChanged: the Lander's page shows something else now. It names
// nothing.
const EventLanderChanged = "lander.changed"

const landerLivePath = landerPath + "/live"

// landerLookLimit bounds one look at what the page shows.
const landerLookLimit = 15 * time.Second

// landerLookEvery is how often the page is looked at while a pass runs, which asks
// GitHub in between and may take minutes.
const landerLookEvery = time.Second

// landerDoors is where the Lander's routes are registered: after each request that
// may write, the page is looked at again.
type landerDoors struct {
	Mux
	s *Server
}

func (d landerDoors) HandleFunc(pattern string, h func(http.ResponseWriter, *http.Request)) {
	if strings.HasPrefix(pattern, "GET ") {
		d.Mux.HandleFunc(pattern, h)
		return
	}
	d.Mux.HandleFunc(pattern, func(w http.ResponseWriter, r *http.Request) {
		defer d.s.landerWrote()
		h(w, r)
	})
}

// landerFollowPass looks at the page while a pass runs, and once more when it has
// ended: call what it returns then.
func (s *Server) landerFollowPass() (ended func()) {
	quit, done := make(chan struct{}), make(chan struct{})
	safeGoThen(s.logger, "lander news during a pass", func() {
		t := time.NewTicker(landerLookEvery)
		defer t.Stop()
		for {
			select {
			case <-quit:
				return
			case <-t.C:
				s.landerWrote()
			}
		}
	}, func() { close(done) })
	return func() {
		close(quit)
		<-done
		s.landerWrote()
	}
}

// landerNews is what the page last showed, and the one look under way.
type landerNews struct {
	mu             sync.Mutex
	looking, again bool
	// last is only the looking goroutine's.
	last [sha256.Size]byte
}

// landerWrote looks at the page again, one look at a time. It does not wait for it.
func (s *Server) landerWrote() {
	if !s.landerOn() {
		return
	}
	n := &s.lander.news
	n.mu.Lock()
	defer n.mu.Unlock()
	n.again = true
	if n.looking {
		return
	}
	n.looking = true
	s.pushInFlight.Add(1)
	safeGoDone(s.logger, "lander news", &s.pushInFlight, func() {
		ended := false
		defer func() {
			if !ended { // a panic: the next write looks again
				n.mu.Lock()
				n.looking = false
				n.mu.Unlock()
			}
		}()
		for {
			n.mu.Lock()
			if !n.again {
				n.looking, ended = false, true
				n.mu.Unlock()
				return
			}
			n.again = false
			n.mu.Unlock()
			s.landerLook()
		}
	})
}

// landerAgoText is the words of a relative time, which the page moves on by
// itself.
var landerAgoText = regexp.MustCompile(`(<time [^>]*>)[^<]*`)

func (s *Server) landerLook() {
	ctx, cancel := context.WithTimeout(s.landerPrincipal(context.Background()), landerLookLimit)
	defer cancel()
	v, err := s.landerView(ctx)
	if err != nil {
		s.logger.Printf("lander: what its page shows could not be read, so open pages are not told: %v", err)
		return
	}
	now := sha256.Sum256(landerAgoText.ReplaceAll([]byte(landerPageHTML(v, "", s.lander.now())), []byte("$1")))
	if now == s.lander.news.last {
		return
	}
	s.lander.news.last = now
	s.broadcastTo(authz.OperatorUserID, EventLanderChanged, "")
}

// handleLanderLive is the part of the page that follows, as a full load draws
// it.
func (s *Server) handleLanderLive(w http.ResponseWriter, r *http.Request) {
	if !s.landerOn() || requestOwner(r.Context()) != authz.OperatorUserID {
		http.NotFound(w, r)
		return
	}
	v, err := s.landerView(r.Context())
	if err != nil {
		s.logger.Printf("lander: page: %v", err)
		http.Error(w, "this could not be read", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	_, _ = w.Write([]byte(landerPageHTML(v, "", s.lander.now())))
}
