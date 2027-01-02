package plugins

import (
	"strings"
	"testing"
)

// TestTheWhatsAppVenueCarriesShortDMsOnly: on venue whatsapp a DM of at most
// 300 characters (code points: 300 "é" are 600 bytes and pass) is accepted;
// a 301st character, any media, and every other kind are refused with their
// literal reasons. Another venue's DM of the same length is not limited
// (control).
func TestTheWhatsAppVenueCarriesShortDMsOnly(t *testing.T) {
	for _, body := range []string{"Hi Ada, thanks for asking.", strings.Repeat("a", 300), strings.Repeat("é", 300)} {
		if err := CheckVenueRules(VenueWhatsApp, TargetDM, body, 0); err != nil {
			t.Errorf("a %d-character whatsapp DM: %v", len([]rune(body)), err)
		}
	}
	for _, c := range []struct {
		kind, body string
		media      int
		want       string
	}{
		{TargetDM, strings.Repeat("a", 301), 0, "a whatsapp DM is at most 300 characters; this one is 301: shorten it"},
		{TargetDM, strings.Repeat("é", 301), 0, "a whatsapp DM is at most 300 characters; this one is 301: shorten it"},
		{TargetDM, "hi", 1, "a whatsapp DM carries no media"},
		{TargetPost, "hi", 0, "whatsapp carries DMs only: a post is refused (no posts, replies, follows or likes)"},
		{TargetReply, "hi", 0, "whatsapp carries DMs only: a reply is refused (no posts, replies, follows or likes)"},
		{TargetFollow, "", 0, "whatsapp carries DMs only: a follow is refused (no posts, replies, follows or likes)"},
		{TargetLike, "", 0, "whatsapp carries DMs only: a like is refused (no posts, replies, follows or likes)"},
	} {
		err := CheckVenueRules(VenueWhatsApp, c.kind, c.body, c.media)
		if err == nil || strings.TrimPrefix(err.Error(), ErrInvalid.Error()+": ") != c.want {
			t.Errorf("%s (%d chars, %d media): %v, want %q", c.kind, len([]rune(c.body)), c.media, err, c.want)
		}
	}
	if err := CheckVenueRules("example.social", TargetDM, strings.Repeat("a", 301), 0); err != nil {
		t.Errorf("control: a 301-character DM on another venue: %v", err)
	}
}
