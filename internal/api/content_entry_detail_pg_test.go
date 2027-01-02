package api

import (
	"context"
	"io"
	"net/http"
	"strconv"
	"strings"
	"testing"

	"github.com/ZacxDev/muster/internal/authz"
)

// A CONTENT ENTRY'S DETAIL (GET /plugins/content-entries/{id},
// content_entry_detail.go): its owner reads the WHOLE post text and every
// image, as a page (no script) and as the sheet the officer page's card
// loads (htmx: the fragment, no document); another owner's entry is the
// same 404 as an id that does not exist.
func TestTheContentEntryDetailIsTheOwnersAndShowsAll(t *testing.T) {
	w := newContentSetsWorld(t)
	e := w.bind(t, 0, outPNGBytes)
	get := func(id int64, htmx bool) *http.Response {
		return w.do("GET", contentEntriesPath+"/"+strconv.FormatInt(id, 10), "", func(r *http.Request) {
			r.Header.Set("Cookie", sessionCookieFor(w.srv))
			if htmx {
				r.Header.Set("HX-Request", "true")
			}
		}).Result()
	}
	read := func(res *http.Response) string {
		b, _ := io.ReadAll(res.Body)
		return string(b)
	}
	for _, htmx := range []bool{false, true} {
		res := get(e.ID, htmx)
		body := read(res)
		if res.StatusCode != http.StatusOK {
			t.Fatalf("htmx %v: the owner's entry: %d\n%.1500s", htmx, res.StatusCode, body)
		}
		for _, want := range []string{"Hola, a first post.", `src="` + contentMediaLink(e.ID, 0) + `"`, `data-content-detail="` + strconv.FormatInt(e.ID, 10) + `"`} {
			if !strings.Contains(body, want) {
				t.Errorf("htmx %v: the detail lacks %q:\n%.3000s", htmx, want, body)
			}
		}
		if doc := strings.Contains(body, "<html"); doc == htmx {
			t.Errorf("htmx %v: a whole document %v; want the page without htmx, the fragment with it", htmx, doc)
		}
	}
	// The second entry has no media: it says so.
	if body := read(get(w.set.Entries[1].ID, false)); !strings.Contains(body, "Adiós, a second post.") || !strings.Contains(body, "data-content-media-later") {
		t.Errorf("the entry with no media:\n%.2000s", body)
	}
	// Another owner's entry: the same 404 as no entry at all.
	sys := authz.System(context.Background())
	var plugin, set, other int64
	if err := w.f.pool.QueryRow(sys, `SELECT id FROM plugins WHERE owner_id = $1 AND name = 'example-other'`, w.other).Scan(&plugin); err != nil {
		t.Fatal(err)
	}
	if err := w.f.pool.QueryRow(sys, `INSERT INTO plugin_content_sets (owner_id, plugin_id, officer, title, set_sha256, expires_at)
		VALUES ($1, $2, 'marketing:other', 'Theirs', repeat('a', 64), now() + interval '1 day') RETURNING id`, w.other, plugin).Scan(&set); err != nil {
		t.Fatal(err)
	}
	if err := w.f.pool.QueryRow(sys, `INSERT INTO plugin_content_entries (owner_id, set_id, key, venue, target_kind, body, body_sha256, post_on, tz)
		VALUES ($1, $2, 'd-1', 'example.social', 'post', 'their secret words', encode(sha256('their secret words'), 'hex'), '2000-01-01', 'UTC')
		RETURNING id`, w.other, set).Scan(&other); err != nil {
		t.Fatal(err)
	}
	for _, htmx := range []bool{false, true} {
		res := get(other, htmx)
		body := read(res)
		if res.StatusCode != http.StatusNotFound || strings.Contains(body, "their secret words") {
			t.Errorf("htmx %v: another owner's entry: %d, its text drawn %v; want 404 and nothing of it", htmx, res.StatusCode, strings.Contains(body, "their secret words"))
		}
	}
	if res := get(other+100000, false); res.StatusCode != http.StatusNotFound {
		t.Errorf("an entry that does not exist: %d", res.StatusCode)
	}
}
