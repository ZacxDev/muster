package api

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/ZacxDev/muster/internal/officers/builtin"
	"github.com/ZacxDev/muster/internal/plugins"
)

// The whatsapp venue end to end: a person's inbound DM (reported with their
// JID in any spelling) and the officer's DM to them (in another spelling)
// meet on ONE contact; do-not-contact and the twice-without-engagement and
// cooldown guards apply; a post, a follow and a 301-character DM are refused.

// TestTheWhatsAppVenueNamesAgree: the plugins venue and the contacts venue
// are one name (they cannot import each other).
func TestTheWhatsAppVenueNamesAgree(t *testing.T) {
	names := map[string]string{"plugins": plugins.VenueWhatsApp, "builtin": builtin.VenueWhatsApp}
	for pkg, name := range names {
		if name != "whatsapp" {
			t.Errorf("%s.VenueWhatsApp = %q, want whatsapp", pkg, name)
		}
	}
}

// waWords is ordinary text of exactly n characters, ending in a full stop
// (a run of one letter would be refused by the screen as token-shaped).
func waWords(n int) string {
	return strings.Repeat("sleep well ", 40)[:n-1] + "."
}

// waEngagement posts one inbound DM on venue whatsapp from handle.
func (w *outboundWorld) waEngagement(t *testing.T, handle, ref, text string) {
	t.Helper()
	b, _ := json.Marshal(map[string]any{"kind": "engagement", "venue": plugins.VenueWhatsApp,
		"person": map[string]any{"handle": handle, "display": "Display"}, "event": map[string]any{"kind": "dm_in", "ref": ref, "text": text}})
	if rec := w.do("POST", "/plugin/v1/messages", string(b), bearerTok(w.tok)); rec.Code != http.StatusAccepted {
		t.Fatalf("whatsapp engagement from %s: %d %s", handle, rec.Code, rec.Body)
	}
}

// waDM files a whatsapp DM from the instance.
func (w *outboundWorld) waDM(handle, because, body string) (int64, string) {
	b, _ := json.Marshal(map[string]any{"plugin": outboundPluginName, "venue": plugins.VenueWhatsApp,
		"target": map[string]any{"kind": "dm", "handle": handle}, "because_ref": because, "body": body})
	return w.postDraft(string(b))
}

func TestAWhatsAppDMAndItsAnswerMeetOnOneContact(t *testing.T) {
	w := newOutboundWorld(t, true)
	const jid = "15551234567@s.whatsapp.net"
	// Inbound with a device suffix; outbound as a bare "+" number.
	w.waEngagement(t, "15551234567:7@s.whatsapp.net", "wa-1", "hi, is this the sleep coach?")
	var contacts int
	if err := w.f.pool.QueryRow(w.ctx, `SELECT count(*) FROM officer_contacts WHERE venue = 'whatsapp' AND handle = $1`, jid).Scan(&contacts); err != nil || contacts != 1 {
		t.Fatalf("the inbound DM's contact: %d (%v), want one stored as %s", contacts, err, jid)
	}
	id, out := w.waDM("+15551234567", "wa-1", "Hi, yes: happy to help.")
	if id == 0 {
		t.Fatalf("the DM to +15551234567 citing their inbound DM: %s", out)
	}
	d := w.draft(id)
	if d.TargetRef == nil || *d.TargetRef != jid {
		t.Fatalf("the draft's target: %v, want %s", d.TargetRef, jid)
	}
	var sameContact bool
	if err := w.f.pool.QueryRow(w.ctx, `SELECT d.contact_id = c.id FROM plugin_reply_drafts d, officer_contacts c
		WHERE d.id = $1 AND c.venue = 'whatsapp' AND c.handle = $2`, id, jid).Scan(&sameContact); err != nil || !sameContact {
		t.Fatalf("the DM is not on the inbound DM's contact (%v)", err)
	}
	// Twice without an answer: refused (the guard is the venue's as any).
	if rec := w.check(w.tok, id, true, ""); rec.Code != http.StatusOK {
		t.Fatal(rec.Body)
	}
	if rec := w.approve(id, bindingForm("Hi, yes: happy to help.")); rec.Code != http.StatusSeeOther {
		t.Fatal(rec.Body)
	}
	w.sendApproved(t, id)
	if id2, out := w.waDM(jid, "wa-1", "Following up."); id2 != 0 || outreachRefused(out) != "twice_without_engagement" {
		t.Errorf("a second DM with no answer: %d %s", id2, out)
	}

	// Do-not-contact, set through the owner's door on a "+" spelling,
	// refuses any spelling.
	w.waEngagement(t, "15557654321@c.us", "wa-2", "hello")
	if rec := w.do("PUT", "/api/officers/defs/"+builtinOfficerID+"/contacts/whatsapp/+15557654321/flags", `{"dnc":true}`,
		func(r *http.Request) { r.Header.Set("Authorization", "Bearer "+connTestHookToken) }); rec.Code != http.StatusOK {
		t.Fatalf("flag the contact dnc: %d %s", rec.Code, rec.Body)
	}
	if id3, out := w.waDM("15557654321@s.whatsapp.net", "wa-2", "Hi there."); id3 != 0 || outreachRefused(out) != "do_not_contact" {
		t.Errorf("a DM to a do-not-contact person: %d %s", id3, out)
	}

	// The venue's rules, at the filing.
	w.waEngagement(t, "15550001111", "wa-3", "hello")
	if id4, out := w.waDM("15550001111", "wa-3", waWords(301)); id4 != 0 || !strings.Contains(out, "a whatsapp DM is at most 300 characters") {
		t.Errorf("a 301-character DM: %d %s", id4, out)
	}
	post, _ := json.Marshal(map[string]any{"plugin": outboundPluginName, "venue": plugins.VenueWhatsApp, "target": map[string]any{"kind": "post"}, "body": "hi"})
	if id5, out := w.postDraft(string(post)); id5 != 0 || !strings.Contains(out, "whatsapp carries DMs only") {
		t.Errorf("a whatsapp post: %d %s", id5, out)
	}
	if id6, out := w.waDM("15550001111", "wa-3", waWords(300)); id6 == 0 {
		t.Errorf("control: a 300-character DM: %s", out)
	}
	// A group is never a person.
	b, _ := json.Marshal(map[string]any{"kind": "engagement", "venue": plugins.VenueWhatsApp,
		"person": map[string]any{"handle": "120363012345678901@g.us"}, "event": map[string]any{"kind": "dm_in", "ref": "wa-g", "text": "hi"}})
	if rec := w.do("POST", "/plugin/v1/messages", string(b), bearerTok(w.tok)); rec.Code == http.StatusAccepted {
		t.Errorf("a group JID's engagement was recorded: %s", rec.Body)
	}
}
