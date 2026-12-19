package api

import (
	"strings"
	"testing"
	"time"

	"github.com/ZacxDev/muster/internal/plugins"
)

// sentTextDraft is a sent post with body (synthetic fixture).
func sentTextDraft(id int64, body string) plugins.Draft {
	venue, kind := plugins.VenueX, plugins.TargetPost
	at := time.Date(2030, 1, 2, 3, 4, 5, 0, time.UTC)
	return plugins.Draft{ID: id, Venue: &venue, TargetKind: &kind, Body: body, Status: plugins.DraftSent, CreatedAt: at}
}

// TestSentPostTextIsDrawnAsWritten: a post that already went out is a RECORD,
// so its owner reads it as written — accents, ¿, a blank line, real line
// breaks, HTML escaped — on the Activity card, in its detail and on the
// Content tab's Posted card. It was drawn through textscreen.VisibleEscape
// (the approval card's spelling): "p\u{e1}gina", "\u{bf}Conoces", "\n\n".
func TestSentPostTextIsDrawnAsWritten(t *testing.T) {
	body := "Tu página de experta <b>ya</b> está lista.\n\n¿Conoces a alguien?\nPostúlate"
	d := sentTextDraft(91, body)
	row := sentEntryHTML(d, false, "", d.CreatedAt)
	posted := postedCardHTML(d)

	wantDetail := "<p class=\"whitespace-pre-wrap break-words text-sm text-fg\" data-timeline-body>" +
		"Tu página de experta &lt;b&gt;ya&lt;/b&gt; está lista.\n\n¿Conoces a alguien?\nPostúlate</p>"
	if !strings.Contains(row, wantDetail) {
		t.Errorf("the activity detail is not the text as written; want %q in:\n%s", wantDetail, row)
	}
	wantLine := "data-timeline-line>Tu página de experta &lt;b&gt;ya&lt;/b&gt; está lista.\n\n¿Conoces a alguien?\nPostúlate</span>"
	if !strings.Contains(row, wantLine) {
		t.Errorf("the activity card's lines are not the text as written; want %q in:\n%s", wantLine, row)
	}
	wantPosted := "data-content-body>Tu página de experta &lt;b&gt;ya&lt;/b&gt; está lista.\n\n¿Conoces a alguien?\nPostúlate</span>"
	if !strings.Contains(posted, wantPosted) {
		t.Errorf("the Posted card is not the text as written; want %q in:\n%s", wantPosted, posted)
	}
	for name, h := range map[string]string{"activity": row, "posted": posted} {
		for _, bad := range []string{`\u{`, `\n`, "<b>", "data-timeline-hidden-note", "data-content-hidden-note", "data-sent-spelled"} {
			if strings.Contains(h, bad) {
				t.Errorf("the %s render carries %q:\n%s", name, bad, h)
			}
		}
	}
}

// TestSentPostWithAHiddenCharacterSaysSo: a sent post holding a zero-width
// space never writes it raw; it says in plain words that it holds a hidden
// character, flags it where it sits, and keeps the spelled-out form behind
// an ⓘ — on the Activity card and on the Posted card.
func TestSentPostWithAHiddenCharacterSaysSo(t *testing.T) {
	d := sentTextDraft(92, "Hola\u200bmundo, qué tal")
	row := sentEntryHTML(d, false, "", d.CreatedAt)
	posted := postedCardHTML(d)
	flag := `Hola<mark class="` // the flag sits between the two words
	for name, h := range map[string]string{"activity": row, "posted": posted} {
		if strings.ContainsRune(h, 0x200B) {
			t.Errorf("the %s render writes the zero-width space raw:\n%s", name, h)
		}
		for _, want := range []string{
			flag, `data-stepup-hidden="U+200B"`, `>U+200B</mark>mundo, qué tal`,
			"This post contains hidden characters. Each is marked where it sits, and was part of what was sent. ⓘ shows the text spelled out.",
			`data-sent-spelled>Hola\u{200b}mundo, qu\u{e9} tal</code>`,
		} {
			if !strings.Contains(h, want) {
				t.Errorf("the %s render lacks %q:\n%s", name, want, h)
			}
		}
	}
	if !strings.Contains(row, `data-timeline-hint>This post contains hidden characters. Open it to see where.</span>`) || strings.Contains(row, "data-timeline-line") {
		t.Errorf("the activity card's face does not say it holds a hidden character in place of its text:\n%s", row)
	}
	if !strings.Contains(row, "data-timeline-hidden-note") || !strings.Contains(posted, "data-content-hidden-note") {
		t.Errorf("a render lacks its hidden-character note:\nactivity:\n%s\nposted:\n%s", row, posted)
	}
}
