package plugins

import (
	"strings"
	"testing"
)

// TestASenderNameIsOneShortLineOrRefused: MessageIn.sender_name is optional;
// when sent it is one line of at most MaxSenderRunes, and anything else is
// refused by name rather than stored.
func TestASenderNameIsOneShortLineOrRefused(t *testing.T) {
	base := MessageIn{ExternalID: "x1", Body: "b"}
	for _, ok := range []string{"", "#build-chat", "Robin Vale", strings.Repeat("é", MaxSenderRunes)} {
		in := base
		in.SenderName = ok
		if err := in.Validate(); err != nil {
			t.Errorf("sender_name %q refused: %v", ok, err)
		}
	}
	for bad, want := range map[string]string{
		strings.Repeat("a", MaxSenderRunes+1): "sender_name is over 200 characters",
		"Robin\nVale":                         "sender_name is one line, with no control or invisible characters",
		"Robin\u202eVale":                     "sender_name is one line, with no control or invisible characters",
		"Robin\x00Vale":                       "sender_name must be UTF-8 text without NUL",
	} {
		in := base
		in.SenderName = bad
		if err := in.Validate(); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("sender_name %q: %v, want %q", bad, err, want)
		}
	}
}

// TestAClassIsStatusOrAbsent: MessageIn.class is a closed set: "status", or
// absent; anything else is refused by name rather than stored.
func TestAClassIsStatusOrAbsent(t *testing.T) {
	base := MessageIn{ExternalID: "x1", Body: "b"}
	for _, ok := range []string{"", "status"} {
		in := base
		in.Class = ok
		if err := in.Validate(); err != nil {
			t.Errorf("class %q refused: %v", ok, err)
		}
	}
	for _, bad := range []string{"Status", "notice", "fyi", " status", "status\n"} {
		in := base
		in.Class = bad
		if err := in.Validate(); err == nil || !strings.Contains(err.Error(), `class is "status" or absent`) {
			t.Errorf("class %q: %v, want refused by name", bad, err)
		}
	}
}
