package api

import (
	"strings"
	"testing"
	"time"

	"github.com/ZacxDev/muster/internal/plugins"
	"github.com/ZacxDev/muster/internal/textscreen"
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
		for _, bad := range []string{`\u{`, `\n`, "<b>", "<mark", "data-sent-hidden-note", "data-sent-lookalike-note", "data-sent-spelled"} {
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
	if !strings.Contains(row, "data-sent-hidden-note") || !strings.Contains(posted, "data-sent-hidden-note") {
		t.Errorf("a render lacks its hidden-character note:\nactivity:\n%s\nposted:\n%s", row, posted)
	}
}

// TestSentPostEmojiTheScreenAcceptsAreNotFlagged: an emoji sequence the
// posting screen accepts — a skin tone and a joiner (👩🏽‍💻, 👨🏿‍🦰), a
// variation selector (↔️, 〰️) — is drawn as itself: no flag, no note, no
// hint. The flags follow the screen's rule (textscreen.HiddenInPostAt), not
// the Asks cards' (ui.HiddenRune), which flags all four.
func TestSentPostEmojiTheScreenAcceptsAreNotFlagged(t *testing.T) {
	body := "Equipo \U0001F469\U0001F3FD\u200D\U0001F4BB y \U0001F468\U0001F3FF\u200D\U0001F9B0, ida \u2194\uFE0F vuelta \u3030\uFE0F listo"
	if why := textscreen.HiddenCharRefusalInPost(body); why != "" {
		t.Fatalf("fixture: the posting screen refuses it: %s", why)
	}
	d := sentTextDraft(93, body)
	row := sentEntryHTML(d, false, "", d.CreatedAt)
	posted := postedCardHTML(d)
	for name, h := range map[string]string{"activity": row, "posted": posted} {
		if !strings.Contains(h, ">"+body+"</") {
			t.Errorf("the %s render does not draw the text as written:\n%s", name, h)
		}
		for _, bad := range []string{"<mark", "data-stepup-hidden", "data-sent-hidden-note", "data-sent-lookalike-note", "data-timeline-hint", "data-sent-spelled"} {
			if strings.Contains(h, bad) {
				t.Errorf("the %s render carries %q:\n%s", name, bad, h)
			}
		}
	}
}

// TestSentPostLookalikeWordIsHighlighted: "Pаypal" with a Cyrillic а is
// highlighted on a sent post and its note says so; "página", "¿Conoces",
// "Ünïcödé" and "café" are ordinary text.
func TestSentPostLookalikeWordIsHighlighted(t *testing.T) {
	d := sentTextDraft(94, "Entra en P\u0430ypal hoy. página ¿Conoces Ünïcödé café")
	row := sentEntryHTML(d, false, "", d.CreatedAt)
	posted := postedCardHTML(d)
	for name, h := range map[string]string{"activity": row, "posted": posted} {
		for _, want := range []string{
			"Entra en <mark class=\"",
			"data-stepup-lookalike>P\u0430ypal</mark> hoy. página ¿Conoces Ünïcödé café",
			"data-sent-lookalike-note>Some words in this post use letters that only look like the usual ones. They are highlighted. ⓘ shows the text spelled out.<",
			`data-sent-spelled>Entra en P\u{430}ypal hoy.`,
		} {
			if !strings.Contains(h, want) {
				t.Errorf("the %s render lacks %q:\n%s", name, want, h)
			}
		}
		if n := strings.Count(h, "data-stepup-lookalike>"); n != 1 {
			t.Errorf("the %s render highlights %d words, want 1:\n%s", name, n, h)
		}
		if strings.Contains(h, "data-sent-hidden-note") {
			t.Errorf("the %s render says it has hidden characters:\n%s", name, h)
		}
	}
	if !strings.Contains(row, "data-timeline-hint>Some words in this post use look-alike letters. Open it to see which.</span>") {
		t.Errorf("the activity card's face does not say it has a look-alike word:\n%s", row)
	}
}

// TestSentPostCRLFIsALineBreakNotAHiddenCharacter: a "\r\n" body is drawn
// with a line break, and — no flag being drawn — carries no note.
func TestSentPostCRLFIsALineBreakNotAHiddenCharacter(t *testing.T) {
	d := sentTextDraft(95, "Hola\r\nmundo")
	row := sentEntryHTML(d, false, "", d.CreatedAt)
	posted := postedCardHTML(d)
	if !strings.Contains(row, "data-timeline-body>Hola\nmundo</p>") || !strings.Contains(posted, "data-content-body>Hola\nmundo</span>") {
		t.Errorf("the line break is not drawn as one:\nactivity:\n%s\nposted:\n%s", row, posted)
	}
	for name, h := range map[string]string{"activity": row, "posted": posted} {
		for _, bad := range []string{"\r", "<mark", "data-sent-hidden-note", "data-timeline-hint", "data-sent-spelled"} {
			if strings.Contains(h, bad) {
				t.Errorf("the %s render carries %q:\n%s", name, bad, h)
			}
		}
	}
}
