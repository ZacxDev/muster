package api

import (
	"bytes"
	"context"
	"encoding/json"
	"image"
	"image/color"
	"image/jpeg"
	"math/rand/v2"
	"net/http"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/ZacxDev/muster/internal/agents"
	"github.com/ZacxDev/muster/internal/authz"
	"github.com/ZacxDev/muster/internal/imagecost"
	"github.com/ZacxDev/muster/internal/pages"
	"github.com/ZacxDev/muster/internal/uploads"
)

// LARGE EMBEDS, END TO END (page_embeds.go inside, embedReading;
// docs/pages.md "A large one"): who is shown what of the pages the other page
// names, through the real server, renderer and row-level security. Every
// title and word is invented.

func largeBlock(id int64) string {
	return strings.TrimSuffix(pageBlock(id), "}") + `,"size":"large"}`
}

// content publishes blocks (JSON objects, without the brackets) as page id's
// next version.
func (f *pageFixture) content(t *testing.T, a agents.Agent, id int64, blocks string) {
	t.Helper()
	if out := f.tool(t, a, pageUpdateTool, map[string]any{"page_id": id, "blocks": json.RawMessage("[" + blocks + "]")}); out["error"] != nil {
		t.Fatalf("page_update: %v", out)
	}
}

// naming is blocks that name page id in every way a page can: a link in words,
// one alone, a table's, a callout's, a review's, a chat's, a page block (when
// block), an html block's link, and the address of a session's card. Each
// link's words are Kumquat.
func naming(id int64, block bool) string {
	to := pageViewPath(id)
	link := "[Kumquat](" + to + ")"
	s := `{"type":"markdown","text":"Marigold ` + link + ` x\n\n` + link + `\n\n| a |\n|---|\n| ` + link + ` |"},` +
		`{"type":"callout","tone":"info","text":"` + link + `"},` +
		`{"type":"review","id":"rev","items":[{"id":"a","title":"One","body":"` + link + `"}]},` +
		`{"type":"chat","id":"cht","header":"` + link + `","messages":[{"from":"us","text":"hi"}]},` +
		`{"type":"session","session":{"name":"S","state":"idle","url":"` + to + `"}}`
	if block {
		s += pageBlock(id)
	}
	return s
}

const kumquatHTML = `,{"type":"html","html":"<p>Tamarind <a href='PAGE'>Kumquat</a> <a href='//muster.example.testPAGE'>Kumquat</a> <a href='../..PAGE'>Kumquat</a></p>"}`

// TestALargeEmbedDecidesItsLinksAgain is the sharing rule one page further in,
// over the whole document a stranger is served: a shared page, large in a
// shared page, that names a private one in every way it can shows private
// boxes and holds nothing of it; once that page is shared too, each opens its
// own link. The owner sees them, told which one the link hides.
func TestALargeEmbedDecidesItsLinksAgain(t *testing.T) {
	f := newPageFixture(t).keyed(t)
	secret := f.secretPage(t, f.agent)
	target := f.create(t, f.agent, "Launch", `[{"type":"markdown","text":"soon"}]`)
	f.content(t, f.agent, target, naming(secret, true)+strings.ReplaceAll(kumquatHTML, "PAGE", pageViewPath(secret)))
	parent := f.create(t, f.agent, "Index", `[{"type":"markdown","text":"soon"}]`)
	f.write(t, f.agent, parent, "x", largeBlock(target))
	link, tl := f.shareLink(t, f.owner, parent), f.shareLink(t, f.owner, target)

	got := f.sharedDoc(t, link.Token)
	b := pageContentBlocks(t, got)
	if !holdsAll(b, `aria-label="Launch" data-muster-large`, "Marigold", "Tamarind", `href="`+pages.LinkPath(tl.Token)+`"`) {
		t.Fatalf("CONTROL: the shared page is not drawn large: %s", b)
	}
	if w := holdsAny(got, append([]string{"/pages/", "Kumquat"}, secrets...)...); w != "" {
		t.Errorf("a private page the shared one names left %q: %s", w, b)
	}
	if n := strings.Count(b, "Private page"); n != 7 {
		t.Errorf("%d private boxes, want one for each of the 6 links and the block: %s", n, b)
	}

	owner := pageContentBlocks(t, f.ownerDoc(t, parent))
	if !holdsAll(owner, "Zanzibar", `href="`+pageViewPath(secret)+`"`) || strings.Contains(owner, "Kumquat") || strings.Count(owner, "People with the link can’t see this") < 7 {
		t.Errorf("the owner's view: %s", owner)
	}

	sl := f.shareLink(t, f.owner, secret)
	got = f.sharedDoc(t, link.Token)
	if b := pageContentBlocks(t, got); strings.Count(b, `href="`+pages.LinkPath(sl.Token)+`"`) != 7 || holdsAny(got, "/pages/", "Kumquat", "Private page") != "" {
		t.Errorf("once it is shared too: %s", b)
	}
	if owner := pageContentBlocks(t, f.ownerDoc(t, parent)); strings.Contains(owner, "People with the link") {
		t.Errorf("the owner is still told it is hidden: %s", owner)
	}

	// 🔴 A revoke of either holds from the next request, what was kept included.
	if _, err := f.pages.RevokeShareLink(f.as(f.owner, authz.ViaSession), secret); err != nil {
		t.Fatal(err)
	}
	if got := f.sharedDoc(t, link.Token); holdsAny(got, append([]string{sl.Token, "Kumquat"}, secrets...)...) != "" || !strings.Contains(got, "Marigold") {
		t.Errorf("after the inner page's link is revoked: %s", pageContentBlocks(t, got))
	}
	if _, err := f.pages.RevokeShareLink(f.as(f.owner, authz.ViaSession), target); err != nil {
		t.Fatal(err)
	}
	if got := f.sharedDoc(t, link.Token); holdsAny(got, "Marigold", "Launch", tl.Token) != "" || strings.Count(pageContentBlocks(t, got), "Private page") != 1 {
		t.Errorf("after the large page's own link is revoked: %s", pageContentBlocks(t, got))
	}
}

// TestALargeEmbedAStrangerMayNotSeeIsTheOneBox: private, revoked, deleted and
// another agent's are one document, byte for byte, and the very one a block
// that asks for nothing is.
func TestALargeEmbedAStrangerMayNotSeeIsTheOneBox(t *testing.T) {
	f := newPageFixture(t).keyed(t)
	withPersonalTokens(f)
	tok := pageBearer(mintPersonalToken(t, f.connFixture, f.owner))
	parent := f.create(t, f.agent, "Index", `[{"type":"markdown","text":"soon"}]`)
	link := f.shareLink(t, f.owner, parent)
	revoked, deleted, colleague := f.secretPage(t, f.agent), f.secretPage(t, f.agent), f.secretPage(t, f.agent2)
	f.shareLink(t, f.owner, revoked)
	f.shareLink(t, f.owner, deleted)
	f.shareLink(t, f.owner, colleague)
	if _, err := f.pages.RevokeShareLink(f.as(f.owner, authz.ViaSession), revoked); err != nil {
		t.Fatal(err)
	}
	doc := func(id int64, block func(int64) string, then func()) string {
		if w, _ := f.publish(t, parent, `{"blocks":[{"type":"markdown","text":"x"}`+block(id)+`]}`, tok); w.Code != http.StatusCreated {
			t.Fatalf("publish: %d %s", w.Code, w.Body)
		}
		then()
		return regexp.MustCompile(`version:\d+`).ReplaceAllString(f.sharedDoc(t, link.Token), "version:N")
	}
	nothing := func() {}
	count := &countingPages{Store: f.pages, n: map[string]int{}}
	f.srv.ext.Pages = count
	want := doc(f.secretPage(t, f.agent), pageBlock, nothing)
	if b := pageContentBlocks(t, want); !strings.Contains(b, `<section class="mp-block mp-embed mp-embed-medium mp-embed-off"><svg `) || strings.Count(b, "<span>Private page</span></section>") != 1 {
		t.Fatalf("CONTROL: today's box: %s", b)
	}
	for name, got := range map[string]string{"private": doc(f.secretPage(t, f.agent), largeBlock, nothing), "revoked": doc(revoked, largeBlock, nothing),
		"another agent's": doc(colleague, largeBlock, nothing), "deleted": doc(deleted, largeBlock, func() {
			if _, err := f.pages.Delete(f.as(f.owner, authz.ViaSession), deleted); err != nil {
				t.Fatal(err)
			}
		})} {
		if got != want {
			t.Errorf("%s: the document differs from a medium private box's:\n%s\n%s", name, pageContentBlocks(t, got), pageContentBlocks(t, want))
		}
	}
	if n := count.n["sources"]; n != 0 {
		t.Errorf("the content of pages that are not drawn was read %d times: a stranger could time it", n)
	}
}

// TestALargeEmbedKeepsTheAuthorRule, one page further in: the chief's page
// shows an agent's page large, and what THAT agent may not read — a third
// agent's page — is private through a share link, whoever made the page
// around it; and beside an html block of the page around it, only the link as
// it was written, the same whether the page exists or not. An agent's own
// scripted page never holds another agent's content.
func TestALargeEmbedKeepsTheAuthorRule(t *testing.T) {
	f := newPageFixture(t).keyed(t)
	third := f.secretPage(t, f.agent2)
	thirdLink := f.shareLink(t, f.owner, third)
	target := f.create(t, f.agent, "Launch", `[{"type":"markdown","text":"soon"}]`)
	f.content(t, f.agent, target, naming(third, false))
	f.shareLink(t, f.owner, target)
	chief := f.newPageChief(t, f.owner, "")
	digest := f.create(t, chief, "Digest", `[{"type":"markdown","text":"soon"}]`)
	f.write(t, chief, digest, "x", largeBlock(target))
	link := f.shareLink(t, f.owner, digest)

	got := f.sharedDoc(t, link.Token)
	if !strings.Contains(got, "Marigold") || holdsAny(got, append([]string{thirdLink.Token, "Kumquat", "/pages/"}, secrets...)...) != "" {
		t.Errorf("through the share link: %s", pageContentBlocks(t, got))
	}
	if got := pageContentBlocks(t, f.ownerDoc(t, digest)); !holdsAll(got, "Marigold", "Zanzibar") {
		t.Errorf("CONTROL: the owner, with no script on either page: %s", got)
	}

	f.write(t, chief, digest, "x", largeBlock(target)+htmlBlock)
	scripted := func(id int64) string {
		f.content(t, f.agent, target, naming(id, false))
		b := pageContentBlocks(t, f.ownerDoc(t, digest))
		return strings.ReplaceAll(b, pageViewPath(id), "/pages/N/view")
	}
	there := scripted(third)
	if !holdsAll(there, "Marigold", `<a href="/pages/N/view"`, ">Kumquat</a>") || holdsAny(there, append([]string{thirdLink.Token, "mp-embed-chip"}, secrets...)...) != "" {
		t.Errorf("beside an html block: %s", there)
	}
	if none := scripted(1 << 40); none != there {
		t.Errorf("a script can tell another agent's page from no page:\n%s\n%s", there, none)
	}

	// The large page's own html block counts as it does in its own view.
	f.write(t, chief, digest, "x", largeBlock(target))
	f.content(t, f.agent, target, naming(third, false)+htmlBlock)
	if got := pageContentBlocks(t, f.ownerDoc(t, digest)); holdsAny(got, secrets...) != "" || !strings.Contains(got, ">Kumquat</a>") {
		t.Errorf("a page with an html block shows more through another than in its own view: %s", got)
	}

	// Another agent's page beside an html block, which only its owner could
	// put there: "Open page", and none of its content.
	withPersonalTokens(f)
	tok := pageBearer(mintPersonalToken(t, f.connFixture, f.owner))
	mine := f.create(t, f.agent2, "Mine", `[{"type":"markdown","text":"soon"}]`)
	if w, _ := f.publish(t, mine, `{"blocks":[{"type":"html","html":"<b>x</b>"}`+largeBlock(target)+`]}`, tok); w.Code != http.StatusCreated {
		t.Fatalf("publish: %d %s", w.Code, w.Body)
	}
	if got := f.ownerDoc(t, mine); strings.Contains(got, "Marigold") || !strings.Contains(pageContentBlocks(t, got), `rel="noopener">Open page</a></p>`) {
		t.Errorf("another agent's page, large beside a script: %s", pageContentBlocks(t, got))
	}
}

// TestAMemberReadsALargeEmbedAsThemselves: on a team's page each member sees
// the team's own page large, and in it a member's private page only when it is
// theirs.
func TestAMemberReadsALargeEmbedAsThemselves(t *testing.T) {
	f := newTeamPageFixture(t)
	worker := f.newAgent(t, f.viewer, "tew-"+lettersSuffix())
	theirs := f.secretPage(t, worker)
	made := func(title, blocks string) int64 {
		out := f.teamTool(t, pageCreateTool, map[string]any{"title": title, "blocks": json.RawMessage("[" + blocks + "]")})
		id := pnum(out["page_id"])
		if id <= 0 {
			t.Fatalf("page_create: %v", out)
		}
		return id
	}
	target := made("Offsite plan", naming(theirs, false))
	parent := made("Index", `{"type":"markdown","text":"x"}`+largeBlock(target))
	for name, c := range map[string]struct {
		uid  int64
		sees bool
	}{"the member whose page it is": {f.viewer, true}, "another member": {f.creator, false}} {
		f.session = c.uid
		got := pageContentBlocks(t, f.ownerDoc(t, parent))
		if !strings.Contains(got, "Marigold") || strings.Contains(got, "Kumquat") || strings.Contains(got, "Zanzibar") != c.sees || strings.Contains(got, "Private page") == c.sees {
			t.Errorf("%s: %s", name, got)
		}
	}
}

// TestAMembersLinkInsidePastTheTwentyIsPrivate: on a team's page with 20 other
// references, a large page's link to a page only one member may read is private
// to another, its words and address included, as in that page's own view.
func TestAMembersLinkInsidePastTheTwentyIsPrivate(t *testing.T) {
	f := newTeamPageFixture(t)
	worker := f.newAgent(t, f.viewer, "tew-"+lettersSuffix())
	theirs := f.secretPage(t, worker)
	made := func(title, blocks string) int64 {
		out := f.teamTool(t, pageCreateTool, map[string]any{"title": title, "blocks": json.RawMessage("[" + blocks + "]")})
		id := pnum(out["page_id"])
		if id <= 0 {
			t.Fatalf("page_create: %v", out)
		}
		return id
	}
	other := made("Offsite plan", `{"type":"markdown","text":"x"}`)
	target := made("Launch", `{"type":"markdown","text":"Marigold [Kumquat](`+pageViewPath(theirs)+`) x"}`)
	twenty, _ := json.Marshal(strings.Repeat("- see [Durian]("+pageViewPath(other)+") now\n", 20))
	parent := made("Index", `{"type":"markdown","text":"x"}`+largeBlock(target)+`,{"type":"markdown","text":`+string(twenty)+`}`)
	for name, c := range map[string]struct {
		uid  int64
		sees bool
	}{"the member whose page it is": {f.viewer, true}, "another member": {f.creator, false}} {
		f.session = c.uid
		own := pageContentBlocks(t, f.ownerDoc(t, target))
		if strings.Contains(own, "Private page") == c.sees {
			t.Fatalf("CONTROL: %s, the large page's own view: %s", name, own)
		}
		got := pageContentBlocks(t, f.ownerDoc(t, parent))
		if !strings.Contains(got, "Marigold") || strings.Contains(got, "Kumquat") != c.sees || strings.Contains(got, pageViewPath(theirs)) != c.sees || strings.Contains(got, "Private page") == c.sees {
			t.Errorf("%s: %s", name, got)
		}
	}
}

// TestALargeEmbedAnswersNothing: a component of the page inside is no
// component of the page around it, for a script or a stranger that names it.
func TestALargeEmbedAnswersNothing(t *testing.T) {
	f := newPageFixture(t).keyed(t)
	target := f.create(t, f.agent, "Launch", `[{"type":"question","id":"inner","label":"Which day?"}]`)
	parent := f.create(t, f.agent, "Index", `[{"type":"question","id":"outer","label":"And here?"}]`)
	f.content(t, f.agent, parent, `{"type":"question","id":"outer","label":"And here?"}`+largeBlock(target))
	link := f.shareLink(t, f.owner, parent)
	f.shareLink(t, f.owner, target)
	if got := pageContentBlocks(t, f.sharedDoc(t, link.Token)); !strings.Contains(got, "Which day?") || strings.Contains(got, "inner") || strings.Count(got, "data-muster-component") != 1 {
		t.Errorf("the document: %s", got)
	}
	if w := f.submit(t, link.Token, "outer", `{"answer":"x"}`); w.Code != http.StatusCreated && w.Code != http.StatusOK {
		t.Fatalf("CONTROL: the page's own question: %d %s", w.Code, w.Body)
	}
	if w := f.submit(t, link.Token, "inner", `{"answer":"x"}`); w.Code < 400 || w.Code >= 500 {
		t.Errorf("the inner page's question, sent through the outer: %d %s", w.Code, w.Body)
	}
}

// TestPagesThatShowEachOther: each large in the other, neither goes round.
func TestPagesThatShowEachOther(t *testing.T) {
	f := newPageFixture(t).keyed(t)
	a, b := f.create(t, f.agent, "Alder", `[{"type":"markdown","text":"soon"}]`), f.create(t, f.agent, "Birch", `[{"type":"markdown","text":"soon"}]`)
	f.write(t, f.agent, a, "from alder", largeBlock(b))
	f.write(t, f.agent, b, "from birch", largeBlock(a))
	al := f.shareLink(t, f.owner, a)
	f.shareLink(t, f.owner, b)
	for name, got := range map[string]string{"owner": f.ownerDoc(t, a), "share link": f.sharedDoc(t, al.Token)} {
		got = pageContentBlocks(t, got)
		if strings.Count(got, `<p class="my-1">from alder</p>`) != 1 || strings.Count(got, `<p class="my-1">from birch</p>`) != 1 || strings.Count(got, "data-muster-large>") != 1 || strings.Count(got, "mp-embed-small") != 1 {
			t.Errorf("%s: %s", name, got)
		}
	}
}

// photo is a JPEG of w by h whose noise no encoder makes small.
func photo(t *testing.T, w, h int, seed uint64) []byte {
	t.Helper()
	rnd := rand.New(rand.NewPCG(seed, seed))
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for i := range w * h {
		v := rnd.Uint32()
		img.Set(i%w, i/w, color.RGBA{uint8(v), uint8(v >> 8), uint8(v >> 16), 255})
	}
	var b bytes.Buffer
	if err := jpeg.Encode(&b, img, &jpeg.Options{Quality: 60}); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

// TestALargeEmbedsPictures: an asset of the other page is drawn from bytes the
// server made, upright and at its size, through the share link and in the
// owner's view; its reference is not in the document and its file is at no
// address of the page around it.
func TestALargeEmbedsPictures(t *testing.T) {
	f := newPageFixture(t).keyed(t)
	withPersonalTokens(f)
	tok := pageBearer(mintPersonalToken(t, f.connFixture, f.owner))
	target := f.create(t, f.agent, "Launch", `[{"type":"markdown","text":"soon"}]`)
	_, out := f.attachOverAPI(t, target, "image/jpeg", photo(t, 1500, 1000, 1), tok)
	ref, _ := out["ref"].(string)
	id := strings.TrimPrefix(ref, "asset:")
	f.write(t, f.agent, target, "![Map]("+ref+")", "")
	parent := f.create(t, f.agent, "Index", `[{"type":"markdown","text":"soon"}]`)
	f.write(t, f.agent, parent, "x", largeBlock(target))
	link := f.shareLink(t, f.owner, parent)
	f.shareLink(t, f.owner, target)
	pic := regexp.MustCompile(`<img src="data:image/jpeg;base64,([A-Za-z0-9+/=]+)" alt="Map" width="(\d+)" height="(\d+)">`)
	for name, got := range map[string]string{"owner": f.ownerDoc(t, parent), "share link": f.sharedDoc(t, link.Token)} {
		m := pic.FindStringSubmatch(pageContentBlocks(t, got))
		if m == nil {
			t.Fatalf("%s: no picture: %.2000s", name, pageContentBlocks(t, got))
		}
		if len(m[1]) > 131072 || m[2] == "1500" || len(m[2]) != 3 {
			t.Errorf("%s: a picture of %d bytes, %s by %s: want at most 128 KiB, 960 wide or less", name, len(m[1]), m[2], m[3])
		}
		if strings.Contains(got, id) {
			t.Errorf("%s: the document names the other page's file", name)
		}
	}
	if w := f.get(t, pages.LinkPath(link.Token)+"/assets/"+id, nil); w.Code != http.StatusNotFound {
		t.Errorf("the other page's file through this page's link: %d, want 404", w.Code)
	}
}

// TestALargeEmbedIsReadOnce: a version's content is read for its first view
// and not again; one whose file is missing says so in its place, and is tried
// again a minute later; and a new version is another.
func TestALargeEmbedIsReadOnce(t *testing.T) {
	f := newPageFixture(t).keyed(t)
	withPersonalTokens(f)
	tok := pageBearer(mintPersonalToken(t, f.connFixture, f.owner))
	target := f.create(t, f.agent, "Launch", `[{"type":"markdown","text":"soon"}]`)
	pic := embedPNG(t, color.RGBA{1, 200, 30, 255})
	_, out := f.attachOverAPI(t, target, "image/png", pic, tok)
	id := strings.TrimPrefix(out["ref"].(string), "asset:")
	f.write(t, f.agent, target, "Marigold ![Map](asset:"+id+")", "")
	parent := f.create(t, f.agent, "Index", `[{"type":"markdown","text":"soon"}]`)
	f.write(t, f.agent, parent, "x", largeBlock(target))
	key := uploads.PageObjectKeyFor(target, id)
	if err := f.objects.Delete(context.Background(), key); err != nil {
		t.Fatal(err)
	}
	count := &countingPages{Store: f.pages, n: map[string]int{}}
	f.srv.ext.Pages = count
	f.srv.pushInFlight.Wait() // the creates' notifications read the clock
	now := time.Now()
	f.srv.now = func() time.Time { return now }
	view := func() string { return pageContentBlocks(t, f.ownerDoc(t, parent)) }
	for range 3 {
		if got := view(); !holdsAll(got, "Marigold", "Open the page to see this picture") {
			t.Fatalf("without its picture: %s", got)
		}
	}
	// Two readings of the page: its content, and its card's picture and words.
	if count.n["sources"] != 2 {
		t.Errorf("3 views read the page's content %d times, want 2", count.n["sources"])
	}
	f.objects.Seed(key, pic)
	now = now.Add(pageEmbedRetry)
	if got := view(); !strings.Contains(got, `alt="Map" width="40" height="30">`) || strings.Contains(got, "Open the page to see") {
		t.Errorf("a minute later: %s", got)
	}
	was := count.n["sources"]
	view()
	if count.n["sources"] != was {
		t.Errorf("a view with all of it kept read the page again")
	}
	f.write(t, f.agent, target, "Dahlia", "")
	if got := view(); !strings.Contains(got, "Dahlia") || strings.Contains(got, "Marigold") {
		t.Errorf("after a new version: %s", got)
	}
}

// TestALargeEmbedWaitsItsTurn: while another document is reading pages it is
// the medium card, and nothing is read for it; while another image is decoded
// its words are there and its picture's place says where to see it; and once
// both are over it is whole.
func TestALargeEmbedWaitsItsTurn(t *testing.T) {
	f := newPageFixture(t).keyed(t)
	target := f.secretPage(t, f.agent)
	parent := f.create(t, f.agent, "Index", `[{"type":"markdown","text":"soon"}]`)
	f.write(t, f.agent, parent, "x", largeBlock(target))
	count := &countingPages{Store: f.pages, n: map[string]int{}}
	f.srv.ext.Pages = count
	defer func(d time.Duration) { pageEmbedWait = d }(pageEmbedWait)
	view := func() string { return pageContentBlocks(t, f.ownerDoc(t, parent)) }

	pageEmbedWait = 5 * time.Millisecond
	leave, ok := f.srv.pageState.embeds.turns.take(context.Background(), pageEmbedTurns, time.Minute)
	if !ok {
		t.Fatal("no turn")
	}
	if got := view(); !holdsAll(got, "mp-embed-medium", "Zanzibar") || strings.Contains(got, "Marigold") || count.n["sources"] != 0 {
		t.Errorf("while another has the turn: %d reads: %s", count.n["sources"], got)
	}
	leave()

	pageEmbedWait = 2 * time.Second
	imagecost.Turn.Lock()
	got := view()
	imagecost.Turn.Unlock()
	if !holdsAll(got, "Marigold", "Open the page to see this picture") {
		t.Errorf("while another image is decoded: %s", got)
	}
	pageEmbedWait = time.Minute
	if got := view(); !holdsAll(got, "Marigold", "data:image/jpeg") && !holdsAll(got, "Marigold", "data:image/png") || strings.Contains(got, "Open the page to see") {
		t.Errorf("CONTROL: once it is done: %s", got)
	}
}

// TestTheLargestDocumentLargeEmbedsMake holds the budgets together: three
// pages, each past what is shown of one, with more pictures than are drawn,
// each a noisy photo, add at most 3 × 128 KiB of content and 1.5 MiB of
// pictures to a page (before the document's own escaping).
func TestTheLargestDocumentLargeEmbedsMake(t *testing.T) {
	f := newPageFixture(t).keyed(t)
	withPersonalTokens(f)
	tok := pageBearer(mintPersonalToken(t, f.connFixture, f.owner))
	defer func(d time.Duration) { pageEmbedWait = d }(pageEmbedWait)
	pageEmbedWait = time.Minute
	more := ""
	for i := range 3 {
		id := f.create(t, f.agent, "Launch", `[{"type":"markdown","text":"soon"}]`)
		var text strings.Builder
		for k := range 9 {
			_, out := f.attachOverAPI(t, id, "image/jpeg", photo(t, 640, 800, uint64(10*i+k)), tok)
			ref, _ := out["ref"].(string)
			text.WriteString("![Map](" + ref + ")\n\n")
		}
		md, _ := json.Marshal(text.String())
		words, _ := json.Marshal("| a | b | c |\n|---|---|---|\n" + strings.Repeat("| **a** | `b` | & |\n", 3000))
		block := `,{"type":"markdown","text":` + string(words) + `}`
		f.content(t, f.agent, id, `{"type":"markdown","text":`+string(md)+`}`+strings.Repeat(block, 6))
		more += largeBlock(id)
	}
	parent := f.create(t, f.agent, "Index", `[{"type":"markdown","text":"soon"}]`)
	f.write(t, f.agent, parent, "x", more)
	start := time.Now()
	doc := f.ownerDoc(t, parent)
	first := time.Since(start)
	start = time.Now()
	f.ownerDoc(t, parent)
	b := pageContentBlocks(t, doc)
	pics := 0
	for _, m := range regexp.MustCompile(`<img src="(data:[^"]+)"`).FindAllStringSubmatch(b, -1) {
		pics += len(m[1])
	}
	t.Logf("the document is %d KiB, its content %d KiB, pictures %d KiB; first view %v, second %v", len(doc)>>10, len(b)>>10, pics>>10, first, time.Since(start))
	if strings.Count(b, "data-muster-large>") != 3 || strings.Count(b, "This is the first part.") != 3 || !strings.Contains(b, "Open the page to see this picture") {
		t.Fatalf("CONTROL: the three are not large, cut and past the pictures: %.500s", b)
	}
	if pics > 1536<<10 || pics < 1<<20 {
		t.Errorf("%d bytes of pictures, want at most 1.5 MiB (and over 1 MiB, or this is no worst case)", pics)
	}
	if words := len(b) - pics; words > 400<<10 || words < 300<<10 {
		t.Errorf("%d bytes of content beside the pictures, want at most 3 × 128 KiB and their frames", words)
	}
}
