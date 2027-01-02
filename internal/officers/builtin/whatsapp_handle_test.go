package builtin_test

import (
	"strings"
	"testing"

	"github.com/ZacxDev/muster/internal/officers/builtin"
)

// TestAWhatsAppHandleIsOneCanonicalJID: every spelling a WhatsApp plugin or
// an officer may give for one person is the same contact handle, and nothing
// that is not one person's JID is a handle. Literal expectations.
func TestAWhatsAppHandleIsOneCanonicalJID(t *testing.T) {
	const want = "15551234567@s.whatsapp.net"
	for _, in := range []string{"15551234567", "+15551234567", "15551234567@s.whatsapp.net", "15551234567@S.WhatsApp.Net",
		"15551234567@c.us", " 15551234567:12@s.whatsapp.net ", "+15551234567:3@s.whatsapp.net"} {
		got, err := builtin.NormalizeVenueHandle(builtin.VenueWhatsApp, in)
		if err != nil || got != want {
			t.Errorf("%q: %q %v, want %q", in, got, err, want)
		}
	}
	for _, c := range []struct{ in, want string }{
		{"120363012345678901@g.us", "not @g.us"},
		{"15551234567@lid", "not @lid"},
		{"status@broadcast", "not @broadcast"},
		{"+1 555 123 4567", "E.164 digits"},
		{"015551234567", "E.164 digits"},
		{"1234", "E.164 digits"},
		{"1234567890123456", "E.164 digits"},
		{"ada", "E.164 digits"},
		{"@15551234567", "not @15551234567"},
		{"15551234567:1234@s.whatsapp.net", "E.164 digits"},
	} {
		if got, err := builtin.NormalizeVenueHandle(builtin.VenueWhatsApp, c.in); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%q: %q %v, want a refusal naming %q", c.in, got, err, c.want)
		}
	}
	// Every other venue keeps its own rule (control).
	if got, err := builtin.NormalizeVenueHandle("example.social", "@Ada"); err != nil || got != "ada" {
		t.Errorf("another venue: %q %v, want ada", got, err)
	}
	if got, err := builtin.NormalizeVenueHandle("example.social", "15551234567@c.us"); err != nil || got != "15551234567@c.us" {
		t.Errorf("another venue keeps a JID-looking handle as written: %q %v", got, err)
	}
}
