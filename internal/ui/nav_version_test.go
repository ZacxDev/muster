package ui

import (
	"regexp"
	"strings"
	"testing"
)

// moreWith is the More parts of the NavDocument drawn with feat.
func moreWith(t *testing.T, feat Features) (summary, body string) {
	t.Helper()
	src := documentSource(t, NavDocument(NavDocumentView{Title: "Account", Entry: NavAccount, Feat: feat, Main: "<h1>Account</h1>"}))
	_, summary, body, _ = moreParts(t, src)
	return summary, body
}

// TestMoreEndsWithTheVersionForEveryone: on every nav document, the foot of
// More names the running version in plain words, linking to that release's
// notes on GitHub — with no admin flag at all. A build that is not a release
// ("dev") is named with no link. No version, no foot.
func TestMoreEndsWithTheVersionForEveryone(t *testing.T) {
	for name, doc := range map[string]Features{"member": {Version: "0.413.0"}, "admin": {Version: "0.413.0", Setup: true, Admin: true}} {
		_, body := moreWith(t, doc)
		if !strings.Contains(body, `id="sidebar-version"`) || !strings.Contains(body, `data-nav-version="0.413.0"`) {
			t.Fatalf("%s: More has no version foot:\n%s", name, body)
		}
		if !strings.Contains(body, `href="https://github.com/ZacxDev/muster/releases/tag/v0.413.0"`) || !strings.Contains(body, ">muster 0.413.0</a>") {
			t.Errorf("%s: the version is not a link to its release notes:\n%s", name, body)
		}
		// The foot is More's LAST block: after the account links.
		if strings.Index(body, `id="sidebar-version"`) < strings.Index(body, `id="sidebar-prefs"`) {
			t.Errorf("%s: the version is drawn before the account links", name)
		}
	}
	_, dev := moreWith(t, Features{Version: "dev"})
	if !strings.Contains(dev, ">muster dev</span>") || strings.Contains(dev, "releases/tag") {
		t.Errorf("a dev build: want its name with no release link:\n%s", dev)
	}
	_, none := moreWith(t, Features{})
	if strings.Contains(none, `id="sidebar-version"`) {
		t.Error("no version: a foot was drawn anyway")
	}
}

// TestAnUpdateIsShownToEveryoneAndItsActionToAnAdminOnly: with a newer
// release, More says so with a link to what's new, and its header carries
// the dot — for a member too. Only UpdateAction (an admin's) draws "Update
// with an agent", and it links to the update page. With no newer release,
// neither the line, the link nor the dot.
func TestAnUpdateIsShownToEveryoneAndItsActionToAnAdminOnly(t *testing.T) {
	for _, c := range []struct {
		name   string
		f      Features
		action bool
	}{
		{"member", Features{Version: "0.413.0", UpdateLatest: "0.414.0"}, false},
		{"admin", Features{Version: "0.413.0", UpdateLatest: "0.414.0", UpdateAction: true, Setup: true}, true},
	} {
		summary, body := moreWith(t, c.f)
		if !strings.Contains(body, ">1 version behind</p>") || !strings.Contains(body, `data-update-available="0.414.0"`) {
			t.Errorf("%s: no line saying how far behind:\n%s", c.name, body)
		}
		if !strings.Contains(body, `href="https://github.com/ZacxDev/muster/releases/tag/v0.414.0"`) || !strings.Contains(body, ">What&#39;s new in 0.414.0</a>") {
			t.Errorf("%s: no link to what's new in 0.414.0:\n%s", c.name, body)
		}
		if !strings.Contains(summary, `data-nav-update-dot`) || !strings.Contains(summary, `aria-label="1 version behind"`) {
			t.Errorf("%s: More's header has no update dot:\n%s", c.name, summary)
		}
		hasAction := strings.Contains(body, `id="sidebar-version-action"`)
		if hasAction != c.action {
			t.Errorf("%s: the action drawn %v, want %v", c.name, hasAction, c.action)
		}
		if c.action && !strings.Contains(body, `href="`+UpdatePagePath+`"`) {
			t.Errorf("%s: the action does not link to %s", c.name, UpdatePagePath)
		}
	}
	summary, body := moreWith(t, Features{Version: "0.414.0", Setup: true})
	if strings.Contains(body, "Update available") || strings.Contains(body, "behind") || strings.Contains(summary, "data-nav-update-dot") || strings.Contains(body, "sidebar-version-action") {
		t.Errorf("no newer release: an update line, dot or action was drawn:\nsummary %s\nbody %s", summary, body)
	}
	// UpdateAction without a release is no action either (the field is a
	// link, drawn only beside the line it acts on).
	_, body = moreWith(t, Features{Version: "0.414.0", UpdateAction: true})
	if strings.Contains(body, "sidebar-version-action") {
		t.Error("UpdateAction with no newer release drew the action")
	}
}

// TestOlderMirrorsAreCountedInWords: 1 and 2 computers, each in its own
// words; none draws nothing.
func TestOlderMirrorsAreCountedInWords(t *testing.T) {
	for n, want := range map[int]string{1: "1 computer runs an older muster-mirror", 2: "2 computers run an older muster-mirror", 7: "7 computers run an older muster-mirror"} {
		_, body := moreWith(t, Features{Version: "0.413.0", OldMirrors: n})
		if !strings.Contains(body, want) {
			t.Errorf("%d: want %q in:\n%s", n, want, body)
		}
	}
	_, body := moreWith(t, Features{Version: "0.413.0"})
	if strings.Contains(body, "older muster-mirror") {
		t.Error("0 older mirrors: a count was drawn")
	}
}

// TestTheFootSaysHowFarBehind: the line and the dot on More's header say one
// thing, for each distance: a count when the two numbers give one, "Update
// available" with no number when they do not. Below 10 both are calm (the
// accent dot, no icon, no warning); from 10 both take the warning tone AND an
// icon AND the word "Warning" for a screen reader — 9 and 10 are the edge.
func TestTheFootSaysHowFarBehind(t *testing.T) {
	for _, c := range []struct {
		have, latest, words string
		far                 bool
	}{
		{"0.413.0", "0.414.0", "1 version behind", false},
		{"0.413.0", "0.420.0", "7 versions behind", false},
		{"0.413.0", "0.422.0", "9 versions behind", false},
		{"0.413.0", "0.423.0", "10 versions behind", true},
		{"0.413.0", "0.513.0", "100 versions behind", true},
		{"0.413.0", "0.413.2", "Update available", false},
		{"0.413.0", "0.430.1", "Update available", false},
		{"0.413.0", "1.0.0", "Update available", false},
	} {
		summary, body := moreWith(t, Features{Version: c.have, UpdateLatest: c.latest})
		line := elementByID(t, body, "sidebar-version-behind")
		line = line[:strings.Index(line, "</p>")]
		dot := regexp.MustCompile(`<span data-nav-update-dot="[^"]*"[^>]*>`).FindString(summary)
		if !strings.HasSuffix(line, c.words) {
			t.Errorf("%s to %s: the line is %s, want %q", c.have, c.latest, line, c.words)
		}
		label := c.words
		if c.far {
			label = "Warning: " + c.words
		}
		if !strings.Contains(dot, `aria-label="`+label+`"`) {
			t.Errorf("%s to %s: the dot is %s, want labelled %q", c.have, c.latest, dot, label)
		}
		for what, got := range map[string]bool{
			"the line's tone": strings.Contains(line, "text-st-warning-fg"), "the line's icon": strings.Contains(line, "<svg"),
			"the line's word": strings.Contains(line, `<span class="sr-only">Warning: </span>`),
			"the dot's tone":  strings.Contains(dot, "text-st-warning-fg"), "the dot's icon": strings.Contains(summary, navWarnIcon),
		} {
			if got != c.far {
				t.Errorf("%s to %s: %s drawn = %v, want %v", c.have, c.latest, what, got, c.far)
			}
		}
	}
}

// TestUpToDateIsSaidOnlyWhenACheckSaidSo: "Up to date" with UpToDate, and with
// neither it nor a newer release the version alone; a newer release wins.
func TestUpToDateIsSaidOnlyWhenACheckSaidSo(t *testing.T) {
	for _, c := range []struct {
		f    Features
		want bool
	}{
		{Features{Version: "0.414.0", UpToDate: true}, true},
		{Features{Version: "0.414.0"}, false},
		{Features{Version: "0.413.0", UpdateLatest: "0.414.0", UpToDate: true}, false},
	} {
		if _, body := moreWith(t, c.f); strings.Contains(body, "Up to date") != c.want {
			t.Errorf("%+v: Up to date drawn = %v, want %v", c.f, !c.want, c.want)
		}
	}
}
