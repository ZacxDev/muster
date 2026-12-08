package api

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/ZacxDev/muster/internal/attention"
	"github.com/ZacxDev/muster/internal/authz"
)

// THE STALE-NOTIFICATION SWEEP'S DEVICE DOOR (push_sweep.go, devices.go):
// POST /api/device/push/stale-tags, a paired phone's credential and nothing
// else, judged under the phone's owner — over the real stores, a real gotrue
// session and the browser listener (the phone reaches muster through the
// public edge).

// sweepAs POSTs {"tags": tags} to the device door with bearer (none when ""),
// returning the status and the stale list it answered.
func (a *actionRig) sweepAs(t *testing.T, bearer string, tags []string, extra map[string]string) (int, []string) {
	t.Helper()
	b, _ := json.Marshal(map[string]any{"tags": tags})
	w := a.callWith(a.edge, "POST", deviceStaleTagsPath, bearer, string(b), extra)
	var out struct {
		Stale *[]string `json:"stale"`
	}
	_ = json.Unmarshal(w.Body.Bytes(), &out)
	if w.Code == http.StatusOK && out.Stale == nil {
		t.Fatalf("a 200 with no stale list: %s", w.Body)
	}
	if out.Stale == nil {
		return w.Code, nil
	}
	return w.Code, *out.Stale
}

// TestAPhoneSweepsOnlyItsOwnersSettledNotifications: the paired phone's
// credential is accepted; of the tags it sends, exactly its owner's settled
// asks are named (a cancelled one, an expired one) and never its owner's open
// ask, a waiting session's tag, a non-attention tag, a bare key or a tag the
// app forgot to un-namespace. Another owner's asks are read under THIS
// phone's owner (row-level security), so their state never shows through: an
// open one and a cancelled one get the same answer. (Both read as "not
// there", which push_sweep.go judges settled, as for an ask that is gone: a
// phone only ever shows its own owner's notifications, so nothing real is
// closed by it.)
func TestAPhoneSweepsOnlyItsOwnersSettledNotifications(t *testing.T) {
	a := newActionRig(t)
	open := a.askFor(t, a.uid, "Open?")
	cancelled := a.askFor(t, a.uid, "Cancelled?")
	if _, err := a.attn.Cancel(asUser(a.uid), cancelled); err != nil {
		t.Fatal(err)
	}
	expired := a.askFor(t, a.uid, "Expired?")
	sys := authz.System(context.Background())
	if _, err := a.pool.Exec(sys, `UPDATE attention_asks SET created_at = now() - interval '2 hours', expires_at = now() - interval '1 minute' WHERE id = $1`, expired); err != nil {
		t.Fatal(err)
	}
	tag := func(id int64) string { return attentionTag(attentionAskKey(id)) }
	tags := []string{tag(open), tag(cancelled), tag(expired),
		"attention-session-0011223344556677", "task-4-done", "attention-ask-01", "attention-ask-x",
		// Not attention tags, though each names the cancelled ask.
		attentionAskKey(cancelled), "default:" + tag(cancelled)}
	code, stale := a.sweepAs(t, a.tok, tags, nil)
	if code != http.StatusOK {
		t.Fatalf("the phone's sweep: %d", code)
	}
	if got, want := strings.Join(stale, ","), tag(cancelled)+","+tag(expired); got != want {
		t.Fatalf("stale: %q, want %q", got, want)
	}

	// Another owner's asks, open and settled, under this phone.
	var other int64
	if err := a.pool.QueryRow(sys, `INSERT INTO users (role, display_name) VALUES ('member', 'someone else') RETURNING id`).Scan(&other); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_, _ = a.pool.Exec(authz.System(context.Background()), `DELETE FROM attention_asks WHERE owner_id = $1`, other)
		_, _ = a.pool.Exec(authz.System(context.Background()), `DELETE FROM users WHERE id = $1`, other)
	})
	theirsOpen := a.askFor(t, other, "Theirs, open?")
	theirsCancelled := a.askFor(t, other, "Theirs, cancelled?")
	if _, err := a.attn.Cancel(asUser(other), theirsCancelled); err != nil {
		t.Fatal(err)
	}
	_, s1 := a.sweepAs(t, a.tok, []string{tag(theirsOpen)}, nil)
	_, s2 := a.sweepAs(t, a.tok, []string{tag(theirsCancelled)}, nil)
	if len(s1) != len(s2) {
		t.Fatalf("another owner's ask's state shows through the phone's sweep: open → %v, cancelled → %v", s1, s2)
	}
	// And the other owner's asks are untouched (the sweep only reads).
	if st := a.status(t, other, theirsOpen).Status; st != attention.Open {
		t.Fatalf("another owner's open ask is %q after the sweep", st)
	}
}

// TestTheSweepsDeviceDoorTakesTheDeviceCredentialOnly: no credential, the
// shared hook token and a signed-in session's cookies are each refused with
// the device tier's refusal and judge nothing; the phone's own credential, in
// the same rig, is the control that the route answers at all.
func TestTheSweepsDeviceDoorTakesTheDeviceCredentialOnly(t *testing.T) {
	a := newActionRig(t)
	cancelled := a.askFor(t, a.uid, "Cancelled?")
	if _, err := a.attn.Cancel(asUser(a.uid), cancelled); err != nil {
		t.Fatal(err)
	}
	tags := []string{attentionTag(attentionAskKey(cancelled))}
	if code, stale := a.sweepAs(t, a.tok, tags, nil); code != http.StatusOK || len(stale) != 1 {
		t.Fatalf("CONTROL: the phone's own credential: %d %v", code, stale)
	}
	at, rt := a.login()
	session := map[string]string{"Cookie": "__Host-" + accessCookieName + "=" + at + "; __Host-" + refreshCookieName + "=" + rt,
		"Origin": "http://example.com", "Sec-Fetch-Site": "same-origin"}
	// CONTROL: the same cookies are a working session on the browser's own
	// door, so the refusal below is about THIS door, not a dead session.
	if w := a.callWith(a.edge, "POST", pushStaleTagsPath, "", `{"tags":["`+tags[0]+`"]}`, session); w.Code != http.StatusOK || !strings.Contains(w.Body.String(), tags[0]) {
		t.Fatalf("CONTROL: the session on the browser's door: %d %s", w.Code, w.Body)
	}
	for name, c := range map[string]struct {
		bearer string
		extra  map[string]string
	}{
		"no credential":     {},
		"shared hook token": {bearer: gtHook},
		"session cookie":    {extra: session},
	} {
		// Both listeners: the shared hook token is refused on the browser
		// listener by every door, so only the machine listener shows whether
		// THIS door would take it.
		for lname, h := range map[string]http.Handler{"browser listener": a.edge, "machine listener": a.mach} {
			w := a.callWith(h, "POST", deviceStaleTagsPath, c.bearer, `{"tags":["`+tags[0]+`"]}`, c.extra)
			if w.Code != http.StatusUnauthorized || !strings.Contains(w.Body.String(), DeviceTokenRefusal) {
				t.Errorf("%s on the %s: %d %s; want 401 %q", name, lname, w.Code, w.Body, DeviceTokenRefusal)
			}
			if strings.Contains(w.Body.String(), "stale") {
				t.Errorf("%s on the %s: answered a sweep: %s", name, lname, w.Body)
			}
		}
	}
}

// callWith is deviceRig.call with extra request headers.
func (r *deviceRig) callWith(h http.Handler, method, path, bearer, body string, extra map[string]string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	if bearer != "" {
		req.Header.Set("Authorization", "Bearer "+bearer)
	}
	for k, v := range extra {
		req.Header.Set(k, v)
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, req)
	return w
}
