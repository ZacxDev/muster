package api

import (
	"bytes"
	"errors"
	"io"
	"net/http"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/ZacxDev/muster/internal/dbtest"
	"github.com/ZacxDev/muster/internal/plugins"
	"github.com/ZacxDev/muster/internal/uploads"
)

// TestABoundMediumIsKeptOutsideTheExpiringUploadsPrefix: the owner's bind
// writes the medium under plugin-content/<entry>/, NOT under uploads/ — the
// bucket's uploads/ lifecycle rule (8 days) deleted every medium of a set
// bound longer ago than that before its posts went out (then a 502 at the
// plugin's read, and nothing posted). The literal
// prefix is pinned, not read back from the constant under test.
func TestABoundMediumIsKeptOutsideTheExpiringUploadsPrefix(t *testing.T) {
	w := newContentWorld(t)
	cs := w.createSet(t, 24, 1, entry("d-001", "A post."))
	img := webp(21)
	w.bindMedia(t, cs.Entries[0].ID, 0, img)
	e, _, err := w.ps.ContentEntry(w.ctx, cs.Entries[0].ID)
	if err != nil || len(e.Media) != 1 {
		t.Fatalf("the bound entry: %+v (%v)", e.Media, err)
	}
	key := e.Media[0].Key
	want := "plugin-content/" + strconv.FormatInt(e.ID, 10) + "/"
	if !strings.HasPrefix(key, want) || strings.HasPrefix(key, "uploads/") {
		t.Fatalf("the medium is stored at %q; want it under %q, outside uploads/", key, want)
	}
	if !w.objects.Has(key) {
		t.Fatalf("the object %s is not in the store (%v)", key, w.objects.Keys())
	}
}

// TestALegacyUploadsPrefixMediumStillBindsAndServes: rows written before the
// move name keys under uploads/plugin-content/, and those objects still exist
// for current sets. Such a key still passes the binding's check, and is
// served to the set's plugin and to the owner. A key under neither prefix is
// refused (the control that the check checks anything).
func TestALegacyUploadsPrefixMediumStillBindsAndServes(t *testing.T) {
	w := newContentWorld(t)
	cs := w.createSet(t, 24, 1, entry("d-001", "A post."))
	id := cs.Entries[0].ID
	img := webp(22)
	bind := func(key string) error {
		_, _, err := w.ps.BindContentMedia(w.ctx, id, []plugins.ContentMedia{{SHA256: sumHex(img), ContentType: "image/webp",
			Size: int64(len(img)), Key: key}})
		return err
	}
	if err := bind("pages/" + strconv.FormatInt(id, 10) + "/AAAAAAAAAAAAAAAAAAAAAA"); !errors.Is(err, plugins.ErrInvalid) {
		t.Fatalf("a key outside both prefixes: %v; want ErrInvalid", err)
	}
	legacy := "uploads/plugin-content/" + strconv.FormatInt(id, 10) + "/BBBBBBBBBBBBBBBBBBBBBB"
	w.objects.Seed(legacy, img)
	if err := bind(legacy); err != nil {
		t.Fatalf("a legacy uploads/plugin-content/ key: %v", err)
	}
	dbtest.OwnerExec(t, dbtest.DSN(t), `UPDATE plugin_content_entries SET media_bound_at = media_bound_at - interval '25 hours' WHERE id = `+
		strconv.FormatInt(id, 10))
	w.approveSet(t, cs.ID)
	res := w.do("GET", plugins.ContentMediaPath(id, 1), "", bearerTok(w.tok)).Result()
	b, _ := io.ReadAll(res.Body)
	if res.StatusCode != http.StatusOK || !bytes.Equal(b, img) {
		t.Fatalf("the plugin's read of a legacy-key medium: %d, %d bytes", res.StatusCode, len(b))
	}
	res = w.do("GET", contentMediaLink(id, 0), "", func(r *http.Request) { r.Header.Set("Cookie", sessionCookieFor(w.srv)) }).Result()
	b, _ = io.ReadAll(res.Body)
	if res.StatusCode != http.StatusOK || !bytes.Equal(b, img) {
		t.Fatalf("the owner's view of a legacy-key medium: %d, %d bytes", res.StatusCode, len(b))
	}
}

// TestTheContentMediaSweepDeletesOnlyWhatNoPostCanNeed: no lifecycle rule
// expires content media any more, so the sweep is what deletes them. It
// deletes (and marks) a vetoed entry's, a posted entry's, a suspended or
// rejected set's, and — at a time past its set's expiry — every entry's; it
// leaves a scheduled entry's and one consumed by a draft that has not gone out (a
// failed draft is retried by reading them again). A legacy uploads/ key is
// deleted like a new one. A delete that fails leaves the entry unmarked, and
// the next pass deletes and marks it. A purged entry is not served (the
// plugin's 409, the owner's 404, never the store's 502), and is never bound
// again.
func TestTheContentMediaSweepDeletesOnlyWhatNoPostCanNeed(t *testing.T) {
	w := newContentWorld(t)
	dsn := dbtest.DSN(t)
	cs := w.createSet(t, 24, 5, entry("d-001", "Scheduled."), entry("d-002", "Vetoed."), entry("d-003", "Posted."),
		entry("d-004", "Consumed, not sent."), entry("d-005", "Legacy key, vetoed."))
	byKey := map[string]int64{}
	for _, e := range cs.Entries {
		byKey[e.Key] = e.ID
	}
	for i, k := range []string{"d-001", "d-002", "d-003", "d-004"} {
		w.bindMedia(t, byKey[k], 25*time.Hour, webp(byte(30+i)))
	}
	legacy := "uploads/plugin-content/" + strconv.FormatInt(byKey["d-005"], 10) + "/CCCCCCCCCCCCCCCCCCCCCC"
	w.objects.Seed(legacy, webp(35))
	if _, _, err := w.ps.BindContentMedia(w.ctx, byKey["d-005"], []plugins.ContentMedia{{SHA256: sumHex(webp(35)),
		ContentType: "image/webp", Size: int64(len(webp(35))), Key: legacy}}); err != nil {
		t.Fatal(err)
	}
	w.approveSet(t, cs.ID)
	for _, k := range []string{"d-002", "d-005"} {
		if _, err := w.ps.VetoContentEntry(w.ctx, byKey[k], ""); err != nil {
			t.Fatal(err)
		}
	}
	// Consumed by drafts with no row (consumed_draft_id has no foreign key):
	// d-003 carries the post's reference, d-004 does not.
	dbtest.OwnerExec(t, dsn, `UPDATE plugin_content_entries SET consumed_draft_id = 900003, consumed_at = now(), external_ref = 'post-3' WHERE id = `+
		strconv.FormatInt(byKey["d-003"], 10))
	dbtest.OwnerExec(t, dsn, `UPDATE plugin_content_entries SET consumed_draft_id = 900004, consumed_at = now() WHERE id = `+
		strconv.FormatInt(byKey["d-004"], 10))

	// A second set, suspended (final) after its entry's media were bound.
	sus := w.createSet(t, 24, 1, entry("s-001", "Suspended."))
	w.bindMedia(t, sus.Entries[0].ID, 0, webp(36))
	w.approveSet(t, sus.ID)
	if _, err := w.ps.SuspendContentSet(w.ctx, sus.ID); err != nil {
		t.Fatal(err)
	}
	byKey["s-001"] = sus.Entries[0].ID
	// A third, rejected with its entry's media bound. (Written as the table's
	// owner: DecideContentSet cannot reject a pending set whose media were
	// bound — its new binding trips content_set_guard — but the row state is
	// a valid one and the sweep must handle it.)
	rej := w.createSet(t, 24, 1, entry("r-001", "Rejected."))
	w.bindMedia(t, rej.Entries[0].ID, 0, webp(38))
	dbtest.OwnerExec(t, dsn, `UPDATE plugin_content_sets SET status = 'rejected', decided_at = now() WHERE id = `+strconv.FormatInt(rej.ID, 10))
	byKey["r-001"] = rej.Entries[0].ID

	keysOf := func(k string) []string {
		e, _, err := w.ps.ContentEntry(w.ctx, byKey[k])
		if err != nil || len(e.Media) == 0 {
			t.Fatalf("entry %s: %+v (%v)", k, e.Media, err)
		}
		var out []string
		for _, m := range e.Media {
			out = append(out, m.Key)
		}
		return out
	}
	keys := map[string][]string{}
	for k := range byKey {
		keys[k] = keysOf(k)
	}
	purged := func(k string) bool {
		e, _, err := w.ps.ContentEntry(w.ctx, byKey[k])
		if err != nil {
			t.Fatal(err)
		}
		return e.MediaPurgedAt != nil
	}
	stored := func(k string) bool {
		for _, key := range keys[k] {
			if !w.objects.Has(key) {
				return false
			}
		}
		return true
	}

	// A store that refuses deletes: nothing is marked, nothing is gone.
	w.objects.FailDelete = errors.New("AccessDenied")
	if n := w.srv.sweepContentMedia(w.ctx, time.Now()); n != 0 {
		t.Fatalf("a pass whose deletes all failed marked %d entries", n)
	}
	for k := range byKey {
		if purged(k) || !stored(k) {
			t.Fatalf("entry %s after a failed pass: purged=%v stored=%v", k, purged(k), stored(k))
		}
	}
	w.objects.FailDelete = nil

	if n := w.srv.sweepContentMedia(w.ctx, time.Now()); n != 5 {
		t.Errorf("the pass marked %d entries; want 5 (vetoed, legacy vetoed, posted, suspended, rejected)", n)
	}
	for k, want := range map[string]bool{"d-001": false, "d-002": true, "d-003": true, "d-004": false, "d-005": true, "s-001": true, "r-001": true} {
		if purged(k) != want || stored(k) == want {
			t.Errorf("entry %s: purged=%v stored=%v; want purged=%v", k, purged(k), stored(k), want)
		}
	}
	if n := w.srv.sweepContentMedia(w.ctx, time.Now()); n != 0 {
		t.Errorf("a second pass marked %d entries; want 0", n)
	}

	// The purged entry is not served, and not bound again.
	if res := w.do("GET", contentMediaLink(byKey["d-003"], 0), "", func(r *http.Request) { r.Header.Set("Cookie", sessionCookieFor(w.srv)) }).Result(); res.StatusCode != http.StatusNotFound {
		t.Errorf("the owner's view of a purged medium: %d; want 404", res.StatusCode)
	}
	if res := w.do("GET", plugins.ContentMediaPath(byKey["d-003"], 1), "", bearerTok(w.tok)).Result(); res.StatusCode != http.StatusConflict {
		t.Errorf("the plugin's read of a purged medium: %d; want 409", res.StatusCode)
	}

	// Past the set's expiry nothing can be posted: the rest go too.
	if n := w.srv.sweepContentMedia(w.ctx, time.Now().Add((plugins.MaxContentSetDays+1)*24*time.Hour)); n != 2 {
		t.Errorf("the pass past the set's expiry marked %d entries; want 2", n)
	}
	for _, k := range []string{"d-001", "d-004"} {
		if !purged(k) || stored(k) {
			t.Errorf("entry %s past its set's expiry: purged=%v stored=%v", k, purged(k), stored(k))
		}
	}
	// d-001 is neither vetoed nor consumed and its set is still "approved":
	// only the purge stops a new binding (whose objects nothing would delete).
	if _, _, err := w.ps.BindContentMedia(w.ctx, byKey["d-001"], []plugins.ContentMedia{{SHA256: sumHex(webp(37)), ContentType: "image/webp",
		Size: int64(len(webp(37))), Key: "plugin-content/" + strconv.FormatInt(byKey["d-001"], 10) + "/DDDDDDDDDDDDDDDDDDDDDD"}}); !errors.Is(err, plugins.ErrContentState) {
		t.Errorf("binding a purged entry again: %v; want ErrContentState", err)
	}
	for _, key := range w.objects.Keys() {
		if strings.HasPrefix(key, uploads.ContentMediaPrefix) || strings.HasPrefix(key, uploads.LegacyContentMediaPrefix) {
			t.Errorf("content media left in the store: %s", key)
		}
	}
}
