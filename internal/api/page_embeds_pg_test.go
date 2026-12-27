package api

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"image"
	"image/color"
	"image/png"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ZacxDev/muster/internal/agents"
	"github.com/ZacxDev/muster/internal/authz"
	"github.com/ZacxDev/muster/internal/imagecost"
	"github.com/ZacxDev/muster/internal/pages"
	"github.com/ZacxDev/muster/internal/uploads"
)

// EMBEDS OF OTHER PAGES, END TO END (page_embeds.go; docs/pages.md "Linking
// another page"): who is shown what, through the real server, renderer and
// row-level security. Every title, summary and word is invented.

// embedPNG is a small picture, each colour its own.
func embedPNG(t *testing.T, c color.Color) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, 40, 30))
	for i := range 40 * 30 {
		img.Set(i%40, i/40, c)
	}
	var b bytes.Buffer
	if err := png.Encode(&b, img); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

// secretPage is a page of a's with a title, a summary and a picture of its
// own, none of which its bare name holds.
func (f *pageFixture) secretPage(t *testing.T, a agents.Agent) int64 {
	t.Helper()
	pic := base64.StdEncoding.EncodeToString(embedPNG(t, color.RGBA{200, 40, 10, 255}))
	b, _ := json.Marshal([]map[string]string{{"type": "markdown", "text": "# Marigold\n\n![x](data:image/png;base64," + pic + ")"}})
	out := f.tool(t, a, pageCreateTool, map[string]any{"title": "Zanzibar plan", "summary": "Quokka budget", "blocks": json.RawMessage(b)})
	id := pnum(out["page_id"])
	if id <= 0 {
		t.Fatalf("page_create: %v", out)
	}
	return id
}

// secrets is what a drawn embed of a secretPage holds.
var secrets = []string{"Zanzibar", "Quokka", "data:image/jpeg"}

func holdsAll(s string, words ...string) bool {
	for _, w := range words {
		if !strings.Contains(s, w) {
			return false
		}
	}
	return true
}

func holdsAny(s string, words ...string) string {
	for _, w := range words {
		if strings.Contains(s, w) {
			return w
		}
	}
	return ""
}

// write publishes markdown (and more, blocks' JSON) as page id's next version.
func (f *pageFixture) write(t *testing.T, a agents.Agent, id int64, text, more string) {
	t.Helper()
	b, _ := json.Marshal(text)
	if out := f.tool(t, a, pageUpdateTool, map[string]any{"page_id": id, "blocks": json.RawMessage(`[{"type":"markdown","text":` + string(b) + `}` + more + `]`)}); out["error"] != nil {
		t.Fatalf("page_update: %v", out)
	}
}

const htmlBlock = `,{"type":"html","html":"<script>1</script>"}`

func pageBlock(id int64) string {
	return `,{"type":"page","page":` + strconv.FormatInt(id, 10) + `}`
}

// ownerDoc is the WHOLE content document page id's reader (f.session) is
// served, and shared the one a stranger is served through token.
func (f *pageFixture) ownerDoc(t *testing.T, id int64) string {
	t.Helper()
	p, err := f.pages.Page(authz.System(context.Background()), id)
	if err != nil {
		t.Fatal(err)
	}
	w := f.get(t, pagePath(id)+"/versions/"+strconv.Itoa(p.CurrentVersion)+"/content", f.ownerHdr())
	if w.Code != http.StatusOK {
		t.Fatalf("the owner's content: %d", w.Code)
	}
	return w.Body.String()
}

func (f *pageFixture) sharedDoc(t *testing.T, token string) string {
	t.Helper()
	w := f.get(t, pages.LinkPath(token)+"/content", nil)
	if w.Code != http.StatusOK {
		t.Fatalf("the link's content: %d", w.Code)
	}
	return w.Body.String()
}

func (f *pageFixture) shareLink(t *testing.T, owner, id int64) pages.Link {
	t.Helper()
	l, _, err := f.pages.ShareLink(f.as(owner, authz.ViaSession), id, "you", false)
	if err != nil {
		t.Fatal(err)
	}
	return l
}

// TestAShareLinkDrawsOnlyPagesThatAreSharedToo is the sharing rule, over the
// WHOLE served document: a page with a live share link is drawn in full and
// opens through it; a private one, one shared only by a link whose address
// muster does not keep, a revoked one, a deleted one, one that never was, a
// colleague's, another agent's and a dead share link are ONE document, byte
// for byte, holding nothing of the page, its author's link words included.
func TestAShareLinkDrawsOnlyPagesThatAreSharedToo(t *testing.T) {
	f := newPageFixture(t).keyed(t)
	parent := f.create(t, f.agent, "Index", `[{"type":"markdown","text":"soon"}]`)
	link := f.shareLink(t, f.owner, parent)

	live := f.secretPage(t, f.agent)
	liveLink := f.shareLink(t, f.owner, live)
	hashOnly := f.secretPage(t, f.agent)
	f.liveLink(t, f.owner, hashOnly)
	revoked := f.secretPage(t, f.agent)
	dead := f.shareLink(t, f.owner, revoked)
	if _, err := f.pages.RevokeShareLink(f.as(f.owner, authz.ViaSession), revoked); err != nil {
		t.Fatal(err)
	}
	deleted := f.secretPage(t, f.agent)
	f.shareLink(t, f.owner, deleted)
	if _, err := f.pages.Delete(f.as(f.owner, authz.ViaSession), deleted); err != nil {
		t.Fatal(err)
	}
	theirs := f.secretPage(t, f.otherAgent)
	f.shareLink(t, f.other, theirs)
	colleague := f.secretPage(t, f.agent2)
	f.shareLink(t, f.owner, colleague)

	doc := func(addr string) string {
		// Alone, in a line, bare under the server's own address, and with a
		// query: every shape a link has.
		f.write(t, f.agent, parent, "[Kumquat]("+addr+")\n\nin [Kumquat]("+addr+") line\n\n"+pagesPublicURL+addr+"\n\n[Kumquat]("+addr+"?v=1)", "")
		return regexp.MustCompile(`version:\d+`).ReplaceAllString(f.sharedDoc(t, link.Token), "version:N")
	}
	full := doc(pageViewPath(live))
	if !holdsAll(full, secrets...) || strings.Count(full, pages.LinkPath(liveLink.Token)) != 4 {
		t.Fatalf("CONTROL: a shared page is not drawn in full four times through its own link: %s", pageContentBlocks(t, full))
	}
	if w := holdsAny(full, "/pages/", "Kumquat"); w != "" {
		t.Errorf("a shared page's embed holds %q", w)
	}
	want := doc(pageViewPath(private(f, t)))
	if strings.Count(want, "Private page") != 4 {
		t.Fatalf("a private page is not four private boxes: %s", pageContentBlocks(t, want))
	}
	for name, addr := range map[string]string{"shared by a hash-only link": pageViewPath(hashOnly), "revoked": pageViewPath(revoked), "deleted": pageViewPath(deleted),
		"never there": pageViewPath(1 << 40), "another person's": pageViewPath(theirs), "another agent's": pageViewPath(colleague), "a dead share link": pages.LinkPath(dead.Token)} {
		got := doc(addr)
		if w := holdsAny(got, append([]string{addr, "/pages/", "/s/", "Kumquat", "Marigold"}, secrets...)...); w != "" {
			t.Errorf("%s: the served document holds %q", name, w)
		}
		if got != want {
			t.Errorf("%s: the document differs from a private page's:\n%s\n%s", name, pageContentBlocks(t, got), pageContentBlocks(t, want))
		}
	}

	// Every other way to spell a private page's address that the renderer
	// links: none is served, the page's id included.
	id := strconv.FormatInt(hashOnly, 10)
	abs := pagesPublicURL + "/pages/"
	for _, text := range []string{"<" + abs + id + "/view>", `"` + abs + id + `/view"`, "[Kumquat](/pages/00" + id + "/view)", "[Kumquat](/pages/+" + id + "/view)", "[Kumquat](/pages//" + id + "/view)",
		"[Kumquat](/pages/./" + id + "/view)", "[Kumquat](" + strings.Replace(abs, "/pages/", "./pages/", 1) + id + "/view)", "[Kumquat](" + strings.Replace(abs, "://", "://a@", 1) + id + "/view)",
		"[Kumquat](/pages/" + id + "/view#%zz)", "[Kumquat](/pages/" + id + "/versions/1/content)", "[Kumquat](/pages/x" + id + ")"} {
		f.write(t, f.agent, parent, "see "+text+" now", "")
		if got := pageContentBlocks(t, f.sharedDoc(t, link.Token)); !strings.Contains(got, "Private page") || holdsAny(got, "Kumquat", "href=", "pages/") != "" {
			t.Errorf("%s: %s", text, got)
		}
	}

	// The page block: the same rule, the same one box.
	f.write(t, f.agent, parent, "x", pageBlock(live))
	if got := f.sharedDoc(t, link.Token); !holdsAll(got, secrets...) || strings.Contains(got, "/pages/") {
		t.Errorf("a block of a shared page: %s", pageContentBlocks(t, got))
	}
	f.write(t, f.agent, parent, "x", pageBlock(hashOnly))
	if got := f.sharedDoc(t, link.Token); holdsAny(got, append([]string{"/pages/"}, secrets...)...) != "" || !strings.Contains(got, "Private page") {
		t.Errorf("a block of a private page: %s", pageContentBlocks(t, got))
	}
}

func private(f *pageFixture, t *testing.T) int64 { return f.secretPage(t, f.agent) }

// TestARevokeHoldsFromTheNextRequest: an embed through a share link is gone on
// the request after the other page's link is revoked, its picture already
// made and kept included; and the picture is at no address of the parent's.
func TestARevokeHoldsFromTheNextRequest(t *testing.T) {
	f := newPageFixture(t).keyed(t)
	withPersonalTokens(f)
	tok := pageBearer(mintPersonalToken(t, f.connFixture, f.owner))
	target := f.create(t, f.agent, "Zanzibar plan", `[{"type":"markdown","text":"soon"}]`)
	_, out := f.attachOverAPI(t, target, "image/png", embedPNG(t, color.RGBA{1, 200, 30, 255}), tok)
	ref, _ := out["ref"].(string)
	f.write(t, f.agent, target, "![x]("+ref+")", "")
	parent := f.create(t, f.agent, "Index", `[{"type":"markdown","text":"soon"}]`)
	f.write(t, f.agent, parent, "[a]("+pageViewPath(target)+")", "")
	link := f.shareLink(t, f.owner, parent)
	f.shareLink(t, f.owner, target)
	asset := pages.LinkPath(link.Token) + "/assets/" + strings.TrimPrefix(ref, "asset:")

	if got := f.sharedDoc(t, link.Token); !holdsAll(got, "Zanzibar", "data:image/jpeg") || strings.Contains(got, ref) {
		t.Fatalf("CONTROL: while it is shared: %s", pageContentBlocks(t, got))
	}
	before := f.get(t, asset, nil).Code
	if _, err := f.pages.RevokeShareLink(f.as(f.owner, authz.ViaSession), target); err != nil {
		t.Fatal(err)
	}
	if got := f.sharedDoc(t, link.Token); holdsAny(got, "Zanzibar", "data:image/jpeg", pageViewPath(target)) != "" || !strings.Contains(got, "Private page") {
		t.Errorf("after the revoke: %s", pageContentBlocks(t, got))
	}
	if after := f.get(t, asset, nil).Code; before != http.StatusNotFound || after != http.StatusNotFound {
		t.Errorf("the other page's asset through this page's link: %d, then %d; want 404 both times", before, after)
	}
}

// TestAnAgentReadsNoOtherAgentsPageThroughItsOwnShareLink: an agent holds its
// page's share link and can fetch what it serves, so a link to another
// agent's page is private there, shared or not; the owner's own view still
// draws it, and says people with the link cannot see it. A share link the
// author wrote is drawn: they hold it. The owner's acting chief, which
// page_get lets read that page, may show it, and one turned off may not.
func TestAnAgentReadsNoOtherAgentsPageThroughItsOwnShareLink(t *testing.T) {
	f := newPageFixture(t).keyed(t)
	target := f.secretPage(t, f.agent2)
	tl := f.shareLink(t, f.owner, target)
	parent := f.create(t, f.agent, "Index", `[{"type":"markdown","text":"soon"}]`)
	f.write(t, f.agent, parent, "[a]("+pageViewPath(target)+")", "")
	link := f.shareLink(t, f.owner, parent)
	if got := f.sharedDoc(t, link.Token); holdsAny(got, append([]string{tl.Token, "/pages/"}, secrets...)...) != "" || !strings.Contains(got, "Private page") {
		t.Errorf("another agent's shared page, through this agent's link: %s", pageContentBlocks(t, got))
	}
	if got := f.ownerDoc(t, parent); !holdsAll(got, append([]string{"People with the link can’t see this"}, secrets...)...) {
		t.Errorf("the owner's own view: %s", pageContentBlocks(t, got))
	}
	f.write(t, f.agent, parent, "[a]("+pagesPublicURL+pages.LinkPath(tl.Token)+")", "")
	if got := f.sharedDoc(t, link.Token); !holdsAll(got, append([]string{pages.LinkPath(tl.Token)}, secrets...)...) {
		t.Errorf("the share link its author wrote: %s", pageContentBlocks(t, got))
	}

	chief := f.newPageChief(t, f.owner, "")
	digest := f.create(t, chief, "Digest", `[{"type":"markdown","text":"soon"}]`)
	f.write(t, chief, digest, "[a]("+pageViewPath(target)+")", pageBlock(target))
	dl := f.shareLink(t, f.owner, digest)
	if got := f.sharedDoc(t, dl.Token); !holdsAll(got, append([]string{pages.LinkPath(tl.Token)}, secrets...)...) {
		t.Errorf("the chief's digest: %s", pageContentBlocks(t, got))
	}
	f.srv.ext.ChiefPrefs = &memChiefPrefs{choice: map[int64]bool{f.owner: false}}
	if got := f.sharedDoc(t, dl.Token); holdsAny(got, append([]string{tl.Token}, secrets...)...) != "" {
		t.Errorf("a chief turned off: %s", pageContentBlocks(t, got))
	}
}

// TestAScriptedPageHoldsNothingOfAPageItsAuthorMayNotRead is the cross-agent
// rule in the owner's own view: beside an html block, another agent's page is
// the link as its author wrote it — the very same document as for a page that
// does not exist — and a block is "Open page". Without the html block, and
// for a page of the author's own, it is drawn (both directions).
func TestAScriptedPageHoldsNothingOfAPageItsAuthorMayNotRead(t *testing.T) {
	f := newPageFixture(t).keyed(t)
	colleague, mine := f.secretPage(t, f.agent2), f.secretPage(t, f.agent)
	tl := f.shareLink(t, f.owner, colleague)
	parent := f.create(t, f.agent, "Index", `[{"type":"markdown","text":"soon"}]`)
	link := f.shareLink(t, f.owner, parent)
	doc := func(id int64, more string) string {
		f.write(t, f.agent, parent, "[Kumquat]("+pageViewPath(id)+")", more)
		return f.ownerDoc(t, parent)
	}
	const missing = int64(1) << 40
	same := func(s string, id int64) string {
		return regexp.MustCompile(`version:\d+`).ReplaceAllString(strings.ReplaceAll(s, pageViewPath(id), "/pages/N/view"), "version:N")
	}
	got := doc(colleague, htmlBlock)
	if w := holdsAny(got, append([]string{tl.Token}, secrets...)...); w != "" {
		t.Errorf("beside an html block, another agent's page left %q: %s", w, pageContentBlocks(t, got))
	}
	if b := pageContentBlocks(t, got); !strings.Contains(b, `<a href="`+pageViewPath(colleague)+`"`) || !strings.Contains(b, ">Kumquat</a>") || strings.Contains(b, "mp-embed") {
		t.Errorf("it is not the link its author wrote: %s", b)
	}
	if none := doc(missing, htmlBlock); same(got, colleague) != same(none, missing) {
		t.Errorf("a script can tell another agent's page from no page:\n%s\n%s", pageContentBlocks(t, got), pageContentBlocks(t, none))
	}
	if got := doc(colleague, ""); !holdsAll(got, secrets...) {
		t.Errorf("CONTROL: with no html block: %s", pageContentBlocks(t, got))
	}
	if got := doc(mine, htmlBlock); !holdsAll(got, secrets...) {
		t.Errorf("the author's own page, beside an html block: %s", pageContentBlocks(t, got))
	}
	// Its share link, which the author wrote: still only the link, in either view.
	f.write(t, f.agent, parent, "[Kumquat]("+pages.LinkPath(tl.Token)+")", htmlBlock)
	for name, got := range map[string]string{"owner": f.ownerDoc(t, parent), "share link": f.sharedDoc(t, link.Token)} {
		if b := pageContentBlocks(t, got); holdsAny(got, secrets...) != "" || !strings.Contains(b, `<a href="`+pages.LinkPath(tl.Token)+`"`) {
			t.Errorf("%s: another agent's share link beside an html block: %s", name, b)
		}
	}

	// A block naming it can only come from the owner's own publish or a chief
	// (the store refuses the agent's): "Open page", before that page is
	// deleted and after.
	withPersonalTokens(f)
	tok := pageBearer(mintPersonalToken(t, f.connFixture, f.owner))
	if w, _ := f.publish(t, parent, `{"blocks":[{"type":"html","html":"<b>x</b>"}`+pageBlock(colleague)+`]}`, tok); w.Code != http.StatusCreated {
		t.Fatalf("publish: %d %s", w.Code, w.Body)
	}
	if got := f.ownerDoc(t, parent); holdsAny(got, secrets...) != "" || !strings.Contains(pageContentBlocks(t, got), `<a href="`+pageViewPath(colleague)+`" target="_blank" rel="noopener">Open page</a>`) {
		t.Errorf("the block: %s", pageContentBlocks(t, got))
	}
	if got := f.sharedDoc(t, link.Token); holdsAny(got, append([]string{pageViewPath(colleague), tl.Token}, secrets...)...) != "" || !strings.Contains(got, "Private page") {
		t.Errorf("the block, through the share link: %s", pageContentBlocks(t, got))
	}
	before := f.ownerDoc(t, parent)
	if _, err := f.pages.Delete(f.as(f.owner, authz.ViaSession), colleague); err != nil {
		t.Fatal(err)
	}
	if after := f.ownerDoc(t, parent); after != before {
		t.Errorf("a script can tell that a page it may not read was deleted:\n%s\n%s", pageContentBlocks(t, before), pageContentBlocks(t, after))
	}
	// Beside no script, the block of a deleted page says so.
	gone := f.secretPage(t, f.agent)
	f.write(t, f.agent, parent, "x", pageBlock(gone))
	if _, err := f.pages.Delete(f.as(f.owner, authz.ViaSession), gone); err != nil {
		t.Fatal(err)
	}
	if got := f.ownerDoc(t, parent); !strings.Contains(got, "This page is no longer available") {
		t.Errorf("the block of a deleted page: %s", pageContentBlocks(t, got))
	}

	// The chief may read it (page_get), so its scripted page may show it.
	chief, again := f.newPageChief(t, f.owner, ""), f.secretPage(t, f.agent2)
	digest := f.create(t, chief, "Digest", `[{"type":"markdown","text":"soon"}]`)
	f.write(t, chief, digest, "[a]("+pageViewPath(again)+")", htmlBlock+pageBlock(again))
	if got := f.ownerDoc(t, digest); !holdsAll(got, secrets...) {
		t.Errorf("the chief's scripted page: %s", pageContentBlocks(t, got))
	}
	f.srv.ext.ChiefPrefs = &memChiefPrefs{choice: map[int64]bool{f.owner: false}}
	if got := f.ownerDoc(t, digest); holdsAny(got, secrets...) != "" {
		t.Errorf("the scripted page of a chief turned off: %s", pageContentBlocks(t, got))
	}
}

// TestTheOwnersViewSaysWhatTheLinkHides: only while the page has a live link,
// and only on the ones a stranger cannot see; the view opens the owner's own
// view of the page, and never holds a share link's address.
func TestTheOwnersViewSaysWhatTheLinkHides(t *testing.T) {
	const note = "People with the link can’t see this"
	f := newPageFixture(t).keyed(t)
	target := f.secretPage(t, f.agent)
	parent := f.create(t, f.agent, "Index", `[{"type":"markdown","text":"soon"}]`)
	f.write(t, f.agent, parent, "[a]("+pageViewPath(target)+")\n\n[gone](/pages/1099511627776/view)", "")
	if got := pageContentBlocks(t, f.ownerDoc(t, parent)); strings.Contains(got, note) || !holdsAll(got, "Zanzibar", `href="`+pageViewPath(target)+`"`, ">gone</a>") {
		t.Errorf("a page with no link: %s", got)
	}
	f.liveLink(t, f.owner, parent)
	if got := pageContentBlocks(t, f.ownerDoc(t, parent)); strings.Count(got, note) != 1 {
		t.Errorf("a page with a live link, embedding a private page: %s", got)
	}
	tl := f.shareLink(t, f.owner, target)
	if got := pageContentBlocks(t, f.ownerDoc(t, parent)); strings.Contains(got, note) || strings.Contains(got, tl.Token) {
		t.Errorf("once that page is shared too: %s", got)
	}
}

// TestTheChiefsExceptionIsItsOwnersAlone: a scripted page of a chief may show
// another agent's page to the chief's owner, and not to a member reading a
// page the TEAM's chief made: there, that page is the link as it was written,
// though the member can read it and the team's chief could too.
func TestTheChiefsExceptionIsItsOwnersAlone(t *testing.T) {
	f := newTeamPageFixture(t)
	scripted := func(ctx context.Context, chief agents.Agent, target int64) int64 {
		t.Helper()
		out := f.toolAs(t, ctx, callerOfAgent(chief), pageCreateTool, map[string]any{"title": "Digest",
			"blocks": json.RawMessage(`[{"type":"markdown","text":"[Kumquat](` + pageViewPath(target) + `)"}` + htmlBlock + `]`)})
		id := pnum(out["page_id"])
		if id <= 0 {
			t.Fatalf("page_create: %v", out)
		}
		return id
	}

	// The team's chief, and a page another of the team's agents made.
	team := f.asTeam(f.teamA)
	chief, err := agents.NewPG(f.pool).Create(team, agents.Agent{Name: agents.ChiefNameFor(f.teamA), DisplayName: ChiefDisplayName,
		Namespace: "devpod-chief-" + strconv.FormatInt(f.teamA, 10), Status: agents.StatusRunning})
	if err != nil {
		t.Fatal(err)
	}
	target := f.teamPage(t, "Offsite plan")
	digest := scripted(team, chief, target)
	p, err := f.pages.Page(team, digest)
	if err != nil {
		t.Fatal(err)
	}
	if !f.srv.pageMadeByChief(team, p) {
		t.Fatal("CONTROL: the team's own reading of the page is not its acting chief's, so nothing below is about the exception")
	}
	for name, uid := range map[string]int64{"a viewer": f.viewer, "an operator": f.creator} {
		f.session = uid
		if got := pageContentBlocks(t, f.ownerDoc(t, target)); !strings.Contains(got, "Which day, really?") {
			t.Fatalf("CONTROL: %s cannot read the page it names: %s", name, got)
		}
		got := pageContentBlocks(t, f.ownerDoc(t, digest))
		if holdsAny(got, "Offsite plan", "mp-embed") != "" || !strings.Contains(got, `<a href="`+pageViewPath(target)+`"`) || !strings.Contains(got, ">Kumquat</a>") {
			t.Errorf("%s has the chief's exception on a team's page: %s", name, got)
		}
	}

	// The owner case: a person's own chief, on their own page.
	mine := f.newPageChief(t, f.viewer, "")
	worker := f.newAgent(t, f.viewer, "tew-"+lettersSuffix())
	own := scripted(f.as(f.viewer, authz.ViaAgent), mine, f.secretPage(t, worker))
	f.session = f.viewer
	if got := pageContentBlocks(t, f.ownerDoc(t, own)); !holdsAll(got, secrets...) || strings.Contains(got, "Kumquat") {
		t.Errorf("the chief's own owner has lost the exception: %s", got)
	}
}

// TestATeamPageDrawsEachReaderWhatTheyMayRead: a member of the team sees the
// team's own page and a page of their own drawn, and the private box for a
// page of someone who is not them — the same one as for no page at all.
func TestATeamPageDrawsEachReaderWhatTheyMayRead(t *testing.T) {
	f := newTeamPageFixture(t)
	target := f.teamPage(t, "Offsite plan")
	worker := f.newAgent(t, f.viewer, "tew-"+lettersSuffix())
	theirs := f.secretPage(t, worker)
	out := f.teamTool(t, pageCreateTool, map[string]any{"title": "Index", "blocks": json.RawMessage(`[{"type":"markdown","text":"[Kumquat](` + pageViewPath(target) +
		`)\n\n[Durian](` + pageViewPath(theirs) + `)\n\n[Durian](/pages/1099511627776/view)"}]`)})
	parent := pnum(out["page_id"])
	if parent <= 0 {
		t.Fatalf("page_create: %v", out)
	}
	for name, c := range map[string]struct {
		uid     int64
		private int
	}{"the member whose page it is": {f.viewer, 1}, "another member": {f.creator, 2}} {
		f.session = c.uid
		got := pageContentBlocks(t, f.ownerDoc(t, parent))
		if !strings.Contains(got, "Offsite plan v2") || strings.Count(got, "Private page") != c.private || strings.Contains(got, "Durian") {
			t.Errorf("%s: want the team's page and %d private boxes: %s", name, c.private, got)
		}
		if has := strings.Contains(got, "Zanzibar"); has != (c.uid == f.viewer) || (!has && strings.Contains(got, pageViewPath(theirs))) {
			t.Errorf("%s: their page drawn: %v: %s", name, has, got)
		}
	}
	// A member's own page that links the team's by its share link: they see
	// the team's page, in their own view of it; a stranger, for whom a team's
	// share link opens nothing, the private box.
	tl, _, err := f.pages.ShareLink(f.asTeam(f.teamA), target, "you", false)
	if err != nil {
		t.Fatal(err)
	}
	f.write(t, worker, theirs, "[Kumquat]("+pages.LinkPath(tl.Token)+")", "")
	l := f.shareLink(t, f.viewer, theirs)
	f.session = f.viewer
	if got := pageContentBlocks(t, f.ownerDoc(t, theirs)); !holdsAll(got, "Offsite plan v2", `href="`+pageViewPath(target)+`"`, "People with the link can’t see this") {
		t.Errorf("a member's page linking the team's share link: %s", got)
	}
	if got := f.sharedDoc(t, l.Token); holdsAny(got, "Offsite", "Kumquat", tl.Token) != "" || !strings.Contains(got, "Private page") {
		t.Errorf("the same, to a stranger: %s", pageContentBlocks(t, got))
	}
}

// TestSomeoneElsesShareLinkIsDrawnAsItsHolderSeesIt: a live share link of
// another person's page is drawn through that link, in both views, and its
// page's id is not; once revoked it is a plain link, or the private box.
func TestSomeoneElsesShareLinkIsDrawnAsItsHolderSeesIt(t *testing.T) {
	f := newPageFixture(t).keyed(t)
	theirs := f.secretPage(t, f.otherAgent)
	tl := f.shareLink(t, f.other, theirs)
	parent := f.create(t, f.agent, "Index", `[{"type":"markdown","text":"soon"}]`)
	f.write(t, f.agent, parent, "[Kumquat]("+pages.LinkPath(tl.Token)+")\n\n[Durian]("+pageViewPath(theirs)+")", "")
	link := f.shareLink(t, f.owner, parent)
	for name, got := range map[string]string{"owner": f.ownerDoc(t, parent), "share link": f.sharedDoc(t, link.Token)} {
		if b := pageContentBlocks(t, got); !holdsAll(b, append([]string{`href="` + pages.LinkPath(tl.Token) + `"`}, secrets...)...) || strings.Count(b, "Zanzibar") != 1 {
			t.Errorf("%s: want the share link drawn, and the id beside it not: %s", name, b)
		}
	}
	if _, err := f.pages.RevokeShareLink(f.as(f.other, authz.ViaSession), theirs); err != nil {
		t.Fatal(err)
	}
	if b := pageContentBlocks(t, f.ownerDoc(t, parent)); holdsAny(b, secrets...) != "" || !strings.Contains(b, ">Kumquat</a>") {
		t.Errorf("revoked, the owner's view: %s", b)
	}
	if b := pageContentBlocks(t, f.sharedDoc(t, link.Token)); holdsAny(b, append([]string{"Kumquat", tl.Token}, secrets...)...) != "" || strings.Count(b, "Private page") != 2 {
		t.Errorf("revoked, through the share link: %s", b)
	}
}

// TestAPageBlockNamesOnlyAPageItsWriterMade: at publish, a page that does not
// exist, another agent's and another person's are refused in one sentence
// that says nothing of them; the page itself in its own; the owner's token
// reaches the owner's pages, and the chief what it reads.
func TestAPageBlockNamesOnlyAPageItsWriterMade(t *testing.T) {
	f := newPageFixture(t)
	parent := f.create(t, f.agent, "Index", `[{"type":"markdown","text":"soon"}]`)
	mine, colleague, theirs := f.secretPage(t, f.agent), f.secretPage(t, f.agent2), f.secretPage(t, f.otherAgent)
	update := func(a agents.Agent, page, id int64) any {
		return f.tool(t, a, pageUpdateTool, map[string]any{"page_id": page, "blocks": json.RawMessage(`[{"type":"markdown","text":"x"}` + pageBlock(id) + `]`)})["error"]
	}
	refused := func(id int64) string {
		return "block 2 (page): there is no page " + strconv.FormatInt(id, 10) + " you can embed: name a page you made"
	}
	for name, id := range map[string]int64{"missing": 1 << 40, "another agent's": colleague, "another person's": theirs} {
		if got := update(f.agent, parent, id); got != refused(id) {
			t.Errorf("%s: %v, want %q", name, got, refused(id))
		}
		out := f.tool(t, f.agent, pageCreateTool, map[string]any{"title": "New", "blocks": json.RawMessage(`[{"type":"markdown","text":"x"}` + pageBlock(id) + `]`)})
		if out["error"] != refused(id) {
			t.Errorf("%s, in a new page: %v", name, out)
		}
	}
	if got := update(f.agent, parent, parent); got != "block 2 (page): a page cannot embed itself" {
		t.Errorf("itself: %v", got)
	}
	if got := update(f.agent, parent, mine); got != nil {
		t.Errorf("CONTROL: a page it made: %v", got)
	}
	chief := f.newPageChief(t, f.owner, "")
	digest := f.create(t, chief, "Digest", `[{"type":"markdown","text":"soon"}]`)
	if got := update(chief, digest, colleague); got != nil {
		t.Errorf("the chief, a page it can read: %v", got)
	}
	if got := update(chief, digest, theirs); got != refused(theirs) {
		t.Errorf("the chief, another person's page: %v", got)
	}
	withPersonalTokens(f)
	tok := pageBearer(mintPersonalToken(t, f.connFixture, f.owner))
	if w, a := f.publish(t, parent, `{"blocks":[{"type":"markdown","text":"x"}`+pageBlock(theirs)+`]}`, tok); w.Code != http.StatusBadRequest || a.Error != refused(theirs) {
		t.Errorf("the owner's token, another person's page: %d %q", w.Code, a.Error)
	}
}

// TestAPagesCover: one of the page's own images, by its ref: kept when left
// out, removed by "", the picture an embed shows before any in the page;
// refused for another page's asset, a file that is no image and on a new
// page; kept with the version that names it, and not sent with the page.
func TestAPagesCover(t *testing.T) {
	f := newPageFixture(t).keyed(t)
	withPersonalTokens(f)
	tok := pageBearer(mintPersonalToken(t, f.connFixture, f.owner))
	attach := func(id int64, ct string, data []byte) string {
		code, out := f.attachOverAPI(t, id, ct, data, tok)
		if code != http.StatusCreated {
			t.Fatalf("attach: %d %v", code, out)
		}
		return out["ref"].(string)
	}
	page, elsewhere := f.secretPage(t, f.agent), f.create(t, f.agent, "Elsewhere", `[{"type":"markdown","text":"x"}]`)
	blue := attach(page, "image/png", embedPNG(t, color.RGBA{0, 0, 220, 255}))
	code, foreign := attach(page, "text/javascript", []byte("1;\n")), attach(elsewhere, "image/png", embedPNG(t, color.Black))
	update := func(cover any) map[string]any {
		in := map[string]any{"page_id": page, "blocks": json.RawMessage(`[{"type":"markdown","text":"words"}]`)}
		if cover != nil {
			in["cover"] = cover
		}
		return f.tool(t, f.agent, pageUpdateTool, in)
	}
	for name, c := range map[string]struct{ cover, want string }{
		"another page's asset": {foreign, foreign + " is not an asset of this page: attach the file to this page with page_asset_upload first, and use the ref it returns"},
		"not an image":         {code, "the cover " + code + " is not an image"},
		"not a ref":            {"https://example.com/x.png", `cover "https://example.com/x.png" is not an asset reference (asset:<id>, one of the page's own images)`},
	} {
		if out := update(c.cover); out["error"] != c.want {
			t.Errorf("%s: %v, want %q", name, out, c.want)
		}
	}
	if out := f.tool(t, f.agent, pageCreateTool, map[string]any{"title": "New", "cover": blue, "blocks": json.RawMessage(`[{"type":"markdown","text":"x"}]`)}); out["error"] != pageCoverOnCreate {
		t.Errorf("on a new page: %v", out)
	}

	parent := f.create(t, f.agent, "Index", `[{"type":"markdown","text":"soon"}]`)
	f.write(t, f.agent, parent, "[a]("+pageViewPath(page)+")", "")
	picture := func() string {
		m := regexp.MustCompile(`class="mp-embed-img" src="([^"]+)"`).FindStringSubmatch(pageContentBlocks(t, f.ownerDoc(t, parent)))
		if m == nil {
			return ""
		}
		return m[1]
	}
	first := picture()
	if out := update(blue); out["cover"] != blue || out["error"] != nil {
		t.Fatalf("set: %v", out)
	}
	set := picture()
	if first == "" || set == "" || set == first {
		t.Errorf("the embed's picture did not change to the cover: %.60q, %.60q", first, set)
	}
	if out := update(nil); out["cover"] != blue || picture() != set {
		t.Errorf("left out, it is kept: %v", out)
	}
	if out := f.tool(t, f.agent, pageGetTool, map[string]any{"page_id": page}); out["cover"] != blue {
		t.Errorf("page_get: %v", out["cover"])
	}
	if got := f.ownerDoc(t, page); strings.Contains(got, strings.TrimPrefix(blue, "asset:")) {
		t.Error("the page itself loads its cover")
	}
	if w, _ := f.publish(t, page, `{"blocks":[{"type":"markdown","text":"y"}],"cover":""}`, tok); w.Code != http.StatusCreated || strings.Contains(w.Body.String(), `"cover"`) {
		t.Errorf("removed over the API: %d %s", w.Code, w.Body)
	}
	if got := picture(); got != "" {
		t.Errorf("with no cover and no picture in it, the embed still has one: %.60q", got)
	}
	id, _ := strings.CutPrefix(blue, "asset:")
	if _, err := f.pages.DeleteAsset(f.as(f.owner, authz.ViaSession), pages.Creator{AgentID: f.agent.ID}, page, id); err == nil {
		t.Error("a cover an older version names was deleted")
	}
}

// TestAnEmbedWithNoSummaryUsesTheFirstWords, in embeds alone: the link's own
// preview still says nothing of the page's content. And page_list gives the
// summary a page has.
func TestAnEmbedWithNoSummaryUsesTheFirstWords(t *testing.T) {
	f := newPageFixture(t).keyed(t)
	private := f.secretPage(t, f.agent)
	target := f.create(t, f.agent, "Launch", `[{"type":"markdown","text":"# Launch\n\nAbout [Q3 layoffs](`+pageViewPath(private)+`).\n\nMarigold ships Monday."}]`)
	parent := f.create(t, f.agent, "Index", `[{"type":"markdown","text":"soon"}]`)
	f.write(t, f.agent, parent, "[a]("+pageViewPath(target)+")", "")
	link, tl := f.shareLink(t, f.owner, parent), f.shareLink(t, f.owner, target)
	for name, got := range map[string]string{"owner": f.ownerDoc(t, parent), "share link": f.sharedDoc(t, link.Token)} {
		if !strings.Contains(got, "Marigold ships Monday.") || strings.Contains(got, "layoffs") {
			t.Errorf("%s: %s", name, pageContentBlocks(t, got))
		}
	}
	if got := previewOf(f.get(t, pages.LinkPath(tl.Token), nil).Body.String()); got["og:description"] != "A shared page" {
		t.Errorf("its link preview: %q", got["og:description"])
	}
	rows := pageRows(t, f.tool(t, f.agent, pageListTool, map[string]any{}))
	if rows[private]["summary"] != "Quokka budget" || rows[target]["summary"] != "" {
		t.Errorf("page_list's summaries: %v, %v", rows[private]["summary"], rows[target]["summary"])
	}
}

// countingPages counts the reads a document's embeds make.
type countingPages struct {
	pages.Store
	mu sync.Mutex
	n  map[string]int
	// waiting, when set, hears of each read of the pages.
	waiting chan struct{}
}

func (c *countingPages) count(what string, by int) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.n[what] += by
}

func (c *countingPages) EmbedTargets(ctx context.Context, ids []int64) (map[int64]pages.EmbedTarget, error) {
	c.count("targets", 1)
	if c.waiting != nil {
		defer func() { c.waiting <- struct{}{} }()
	}
	return c.Store.EmbedTargets(ctx, ids)
}
func (c *countingPages) EmbedSources(ctx context.Context, ids []int64, each func(pages.EmbedSource)) error {
	c.count("sources", len(ids))
	return c.Store.EmbedSources(ctx, ids, each)
}
func (c *countingPages) LinksByTokens(ctx context.Context, tokens []string) (map[string]pages.Link, error) {
	c.count("links", 1)
	return c.Store.LinksByTokens(ctx, tokens)
}

// TestAPageOfManyLinksReadsOnce: 25 links to 5 pages are 20 embeds and 5
// links, read in one query each for the links, the pages and what they show,
// the last not again on the next view; a page with none reads nothing.
func TestAPageOfManyLinksReadsOnce(t *testing.T) {
	f := newPageFixture(t).keyed(t)
	parent := f.create(t, f.agent, "Index", `[{"type":"markdown","text":"soon"}]`)
	count := &countingPages{Store: f.pages, n: map[string]int{}}
	f.srv.ext.Pages = count
	f.ownerDoc(t, parent)
	if len(count.n) != 0 {
		t.Errorf("a page that links none: %v", count.n)
	}
	var text strings.Builder
	var ids []int64
	for range 5 {
		ids = append(ids, f.secretPage(t, f.agent))
	}
	for i := range 25 {
		text.WriteString("- see [Kumquat](" + pageViewPath(ids[i%5]) + ") now\n")
	}
	f.write(t, f.agent, parent, text.String(), "")
	for view, sources := range []int{5, 5} {
		got := pageContentBlocks(t, f.ownerDoc(t, parent))
		if strings.Count(got, `class="mp-embed-chip"`) != 20 || strings.Count(got, ">Kumquat</a>") != 5 {
			t.Fatalf("want 20 embeds and 5 links: %s", got)
		}
		if n := count.n; n["targets"] != view+1 || n["links"] != view+1 || n["sources"] != sources {
			t.Errorf("view %d: %v, want one read of the links and the pages a view, and the 5 pages' content once in all", view+1, n)
		}
	}
}

// TestAPictureThatCannotBeReadIsNotTriedAtEveryView: the page's content is read
// once, and again only when pageEmbedRetry has passed, when the picture is back.
func TestAPictureThatCannotBeReadIsNotTriedAtEveryView(t *testing.T) {
	f := newPageFixture(t).keyed(t)
	withPersonalTokens(f)
	tok := pageBearer(mintPersonalToken(t, f.connFixture, f.owner))
	target := f.create(t, f.agent, "Zanzibar plan", `[{"type":"markdown","text":"soon"}]`)
	pic := embedPNG(t, color.RGBA{1, 200, 30, 255})
	_, out := f.attachOverAPI(t, target, "image/png", pic, tok)
	id := strings.TrimPrefix(out["ref"].(string), "asset:")
	f.write(t, f.agent, target, "![x](asset:"+id+")", "")
	parent := f.create(t, f.agent, "Index", `[{"type":"markdown","text":"soon"}]`)
	f.write(t, f.agent, parent, "[a]("+pageViewPath(target)+")", "")
	key := uploads.PageObjectKeyFor(target, id)
	if err := f.objects.Delete(context.Background(), key); err != nil {
		t.Fatal(err)
	}
	count := &countingPages{Store: f.pages, n: map[string]int{}}
	f.srv.ext.Pages = count
	f.srv.pushInFlight.Wait() // the creates' notifications read the clock
	now := time.Now()
	f.srv.now = func() time.Time { return now }
	for range 3 {
		if got := f.ownerDoc(t, parent); !strings.Contains(got, "Zanzibar") || strings.Contains(got, "data:image/jpeg") {
			t.Fatalf("CONTROL: the embed without its picture: %s", pageContentBlocks(t, got))
		}
	}
	if count.n["sources"] != 1 {
		t.Errorf("3 views read the page's content %d times, want once", count.n["sources"])
	}
	f.objects.Seed(key, pic)
	now = now.Add(pageEmbedRetry)
	if got := f.ownerDoc(t, parent); !strings.Contains(got, "data:image/jpeg") || count.n["sources"] != 2 {
		t.Errorf("a minute later: %d reads: %s", count.n["sources"], pageContentBlocks(t, got))
	}
}

// TestACrowdAtOneLinkReadsAPageOnce: requests that come while one of them has
// the turn read no page's content; those that then get it look at what was
// kept first, and one whose wait ends before that draws without.
func TestACrowdAtOneLinkReadsAPageOnce(t *testing.T) {
	f := newPageFixture(t).keyed(t)
	target := f.secretPage(t, f.agent)
	parent := f.create(t, f.agent, "Index", `[{"type":"markdown","text":"soon"}]`)
	f.write(t, f.agent, parent, "[a]("+pageViewPath(target)+")", "")
	count := &countingPages{Store: f.pages, n: map[string]int{}, waiting: make(chan struct{}, 8)}
	f.srv.ext.Pages = count
	leave, ok := f.srv.pageState.embeds.turns.take(context.Background(), pageEmbedTurns, time.Minute)
	if !ok {
		t.Fatal("no turn")
	}
	defer func(d time.Duration) { pageEmbedWait = d }(pageEmbedWait)
	pageEmbedWait = time.Millisecond
	if got := f.ownerDoc(t, parent); !strings.Contains(got, "Zanzibar") || strings.Contains(got, "data:image/jpeg") || count.n["sources"] != 0 {
		t.Errorf("while another has the turn: %d reads: %s", count.n["sources"], pageContentBlocks(t, got))
	}
	<-count.waiting
	pageEmbedWait = time.Minute
	docs := make(chan string, 4)
	for range 4 {
		go func() { docs <- f.ownerDoc(t, parent) }()
	}
	for range 4 {
		<-count.waiting // each has asked which pages it draws, and has none kept
	}
	leave()
	for range 4 {
		if got := <-docs; !strings.Contains(got, "data:image/jpeg") {
			t.Errorf("one of the crowd: %s", pageContentBlocks(t, got))
		}
	}
	if count.n["sources"] != 1 {
		t.Errorf("4 requests at once read the page's content %d times, want once", count.n["sources"])
	}
}

// TestAThumbnailTakesTheServersOneDecode: while another image is decoded (an
// admin's logo, say), an embed's is not: the page is drawn without it.
func TestAThumbnailTakesTheServersOneDecode(t *testing.T) {
	f := newPageFixture(t).keyed(t)
	target := f.secretPage(t, f.agent)
	parent := f.create(t, f.agent, "Index", `[{"type":"markdown","text":"soon"}]`)
	f.write(t, f.agent, parent, "[a]("+pageViewPath(target)+")", "")
	f.srv.pushInFlight.Wait() // the creates' notifications read the clock
	now := time.Now()
	f.srv.now = func() time.Time { return now }
	defer func(d time.Duration) { pageEmbedWait = d }(pageEmbedWait)
	pageEmbedWait = 200 * time.Millisecond
	imagecost.Turn.Lock()
	got := f.ownerDoc(t, parent)
	imagecost.Turn.Unlock()
	if !strings.Contains(got, "Zanzibar") || strings.Contains(got, "data:image/jpeg") {
		t.Errorf("while another image is decoded: %s", pageContentBlocks(t, got))
	}
	pageEmbedWait = time.Minute
	now = now.Add(pageEmbedRetry)
	if got := f.ownerDoc(t, parent); !strings.Contains(got, "data:image/jpeg") {
		t.Errorf("CONTROL: once it is done: %s", pageContentBlocks(t, got))
	}
}
