package api

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ZacxDev/muster/internal/authz"
	"github.com/ZacxDev/muster/internal/pages"
	"github.com/ZacxDev/muster/internal/pages/mp4test"
	"github.com/ZacxDev/muster/internal/uploads"
)

// What a review of the preview's picture and video found (page_preview.go).

// TestThePlainCardOutlivesARollback: `preview: "title"` is the page's, not a
// version's. Making a version from before it current shows no picture and no
// video, though that version's choice had been read and drawn before; neither
// does a version published after. "" then shows them, and going back to the
// version that asked for the title card does not bring it back.
func TestThePlainCardOutlivesARollback(t *testing.T) {
	w := newPreviewWorld(t)
	id := w.create(t, w.agent, "Launch plan", summaryBlocks)
	l := w.liveLink(t, w.owner, id)
	img, vid := w.attach(t, id, "image/png", flatPNG(t, 800, 500, green)), w.attach(t, id, "video/mp4", mp4test.Video{Frames: 50}.File())
	owner := w.as(w.owner, authz.ViaSession)
	current := func(n int) {
		t.Helper()
		if _, err := w.pages.SetCurrent(owner, id, n); err != nil {
			t.Fatal(err)
		}
	}
	video := pages.LinkPath(l.Token) + pages.LinkVideoPath
	check := func(step string, plain bool) {
		t.Helper()
		tags, card := w.seen(t, l)
		play := w.pub(http.MethodGet, video, nil, nil).Code
		got := w.tool(t, w.agent, pageGetTool, map[string]any{"page_id": id})
		shows, _ := got["preview_shows"].(map[string]any)
		want := map[bool][5]any{true: {"image/png", "image/png", 404, "title", "title"}, false: {"image/jpeg", "image/jpeg", 200, "", "picture"}}[plain]
		if have := [5]any{tags["og:image:type"], card.Header().Get("Content-Type"), play, got["preview"], shows["card"]}; have != want || (tags["og:video"] == "") != plain {
			t.Errorf("%s: %v, want %v; og:video %q", step, have, want, tags["og:video"])
		}
	}
	taken(t, w.update(t, id, map[string]any{"blocks": imageBlocks(img), "preview_video": vid})) // v2
	check("control: an image and a video", false)
	taken(t, w.update(t, id, map[string]any{"preview": "title"})) // v3
	check("switched off", true)
	current(2)
	check("rolled back to before it", true)
	taken(t, w.update(t, id, map[string]any{"summary": "Pick a date."})) // v4, from v2
	check("a version after the rollback", true)
	taken(t, w.update(t, id, map[string]any{"preview": ""})) // v5
	check("switched on", false)
	current(3)
	check("rolled back to the version that switched it off", false)
}

// TestAnUpdateWithNoTitleKeepsTheOneShown: after a rollback, a version whose
// writer gives no title has the title of the version that is current — what
// every viewer reads — not the one published last, by page_update and by the
// publish API; and the page is listed by it.
func TestAnUpdateWithNoTitleKeepsTheOneShown(t *testing.T) {
	w := newPreviewWorld(t)
	owner := w.as(w.owner, authz.ViaSession)
	for name, write := range map[string]func(id int64){
		"page_update":     func(id int64) { taken(t, w.update(t, id, map[string]any{"summary": "Pick a date."})) },
		"the publish API": func(id int64) { w.publish(t, id, `{"summary":"Pick a date."}`, w.tok) },
	} {
		id := w.create(t, w.agent, "First title", summaryBlocks)
		taken(t, w.update(t, id, map[string]any{"title": "Second title", "summary": "x"}))
		if _, err := w.pages.SetCurrent(owner, id, 1); err != nil {
			t.Fatal(err)
		}
		write(id)
		v, err := w.pages.Version(owner, id, 0)
		p, perr := w.pages.Page(owner, id)
		if err := errors.Join(err, perr); err != nil {
			t.Fatal(err)
		}
		if v.Version != 3 || v.Title != "First title" || p.Title != "First title" {
			t.Errorf("%s: version %d is %q and the page %q, want version 3 and both \"First title\"", name, v.Version, v.Title, p.Title)
		}
	}
}

// TestALongPictureIsDrawn: a banner and a tall screenshot, whose short side
// would be a sliver once made small, are the card's picture, as preview_shows
// says. One whose own short side is under 64 pixels is not.
func TestALongPictureIsDrawn(t *testing.T) {
	w := newPreviewWorld(t)
	for _, c := range []struct {
		wide, high int
		want       string
	}{{2400, 90, "image/jpeg"}, {3000, 110, "image/jpeg"}, {390, 8000, "image/jpeg"}, {2400, 63, "image/png"}} {
		name := strconv.Itoa(c.wide) + " by " + strconv.Itoa(c.high)
		id := w.create(t, w.agent, "Launch "+name, summaryBlocks)
		taken(t, w.update(t, id, map[string]any{"cover": w.attach(t, id, "image/png", flatPNG(t, c.wide, c.high, green))}))
		l := w.liveLink(t, w.owner, id)
		if _, card := w.seen(t, l); card.Code != http.StatusOK || card.Header().Get("Content-Type") != c.want {
			t.Errorf("%s: %d %s, want %s", name, card.Code, card.Header().Get("Content-Type"), c.want)
		}
	}
}

// gatedObjects holds every read open until its gate is closed, and counts the
// most there were at once.
type gatedObjects struct {
	uploads.ObjectStore
	gate chan struct{}
	mu   sync.Mutex
	now  int
	most int
}

func (g *gatedObjects) Get(ctx context.Context, key string) (io.ReadCloser, int64, error) {
	g.mu.Lock()
	g.now++
	g.most = max(g.most, g.now)
	g.mu.Unlock()
	<-g.gate
	g.mu.Lock()
	g.now--
	g.mu.Unlock()
	return g.ObjectStore.Get(ctx, key)
}

func (g *gatedObjects) reading() (now, most int) {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.now, g.most
}

// TestOnlyTwoPreviewVideosAreReadAtOnce: naming a video reads the whole file,
// so of many writers at once two do and the rest wait their turn; one that has
// gone stops waiting, having read nothing; and with the turns free again every
// one is answered.
func TestOnlyTwoPreviewVideosAreReadAtOnce(t *testing.T) {
	w := newPreviewWorld(t)
	id := w.create(t, w.agent, "Launch plan", summaryBlocks)
	ref := strings.TrimPrefix(w.attach(t, id, "video/mp4", mp4test.Video{}.File()), "asset:")
	gated := &gatedObjects{ObjectStore: w.srv.ext.Uploads.Objects, gate: make(chan struct{})}
	w.srv.ext.Uploads.Objects = gated
	read := func(ctx context.Context) error {
		v, _, err := w.srv.pagePreviewVideo(ctx, pages.Creator{AgentID: w.agent.ID}, id, &ref)
		if err == nil && v.Width != 1280 {
			return errors.New("another video was read")
		}
		return err
	}
	answers := make(chan error, 6)
	for range 6 {
		go func() { answers <- read(w.as(w.owner, authz.ViaAgent)) }()
	}
	for start := time.Now(); time.Since(start) < 5*time.Second; time.Sleep(5 * time.Millisecond) {
		if now, _ := gated.reading(); now >= 2 {
			break
		}
	}
	time.Sleep(200 * time.Millisecond) // the rest, were nothing to hold them
	now, most := gated.reading()
	if now < 1 || most > 2 {
		t.Errorf("%d are read now and %d were at once, want at most 2", now, most)
	}
	if most <= 2 {
		ctx, cancel := context.WithTimeout(w.as(w.owner, authz.ViaAgent), 50*time.Millisecond)
		defer cancel()
		start := time.Now()
		if err := read(ctx); err == nil || time.Since(start) > 3*time.Second {
			t.Errorf("a writer that has gone: %v after %v", err, time.Since(start))
		}
	}
	close(gated.gate)
	for range 6 {
		if err := <-answers; err != nil {
			t.Errorf("a writer who waited: %v", err)
		}
	}
	if _, most := gated.reading(); most > 2 {
		t.Errorf("%d were read at once", most)
	}
}

// TestAVideoCutShortIsRefused though its index is whole and comes first: it is
// the commonest damaged file, a copy that did not finish.
func TestAVideoCutShortIsRefused(t *testing.T) {
	w := newPreviewWorld(t)
	id := w.create(t, w.agent, "Launch plan", summaryBlocks)
	whole := mp4test.Video{Frames: 5000}.File()
	out := w.update(t, id, map[string]any{"preview_video": w.attach(t, id, "video/mp4", whole[:len(whole)-2000])})
	if msg, _ := out["error"].(string); !strings.Contains(msg, "cannot be read as an MP4") {
		b, _ := json.Marshal(out)
		t.Errorf("a file cut short: %s", bytes.TrimSpace(b))
	}
}
