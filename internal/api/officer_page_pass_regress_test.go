package api

import (
	"context"
	"go/ast"
	"go/parser"
	"go/token"
	"io"
	"log"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/ZacxDev/muster/internal/attention"
	"github.com/ZacxDev/muster/internal/mirror"
	"github.com/ZacxDev/muster/internal/officers"
	"github.com/ZacxDev/muster/internal/officers/builtin"
)

// THE OFFICER PAGE PASS — the regression half: every test in this file
// compiles against origin/main's functions and is RED there (the matrix is
// in the PR). Pinned literal words and structure, never derived from the code
// under test.

// TestTheSpendStripIsCompact (item 4): with a limit, one line "$X of $Y
// today" and its share over one bar; with none, the amount alone; and none
// of the old card's scattered parts — no "Spending details" disclosure, no
// limit line under the bar. Red at origin/main: the bar carried its own
// Spending details.
func TestTheSpendStripIsCompact(t *testing.T) {
	out := officerSpendHTML(officerSpend{read: true, spent: 4, budget: 10, reset: "00:00 UTC"})
	for _, want := range []string{`data-spend-level="under"`, `>$4.00 of $10 today</p>`, `>40%</span>`, `role="progressbar"`} {
		if !strings.Contains(out, want) {
			t.Errorf("the strip lacks %q:\n%s", want, out)
		}
	}
	for _, bad := range []string{"Spending details", "data-spend-details", "Its daily limit is", "<details"} {
		if strings.Contains(out, bad) {
			t.Errorf("the compact strip still draws %q:\n%s", bad, out)
		}
	}
	none := officerSpendHTML(officerSpend{read: true, spent: 3.4})
	if visible := strings.TrimSpace(visibleText(none)); visible != "$3.40 spent today" {
		t.Errorf("with no limit the strip says %q, want just the amount", visible)
	}
	if strings.Contains(none, `role="progressbar"`) {
		t.Errorf("with no limit a bar is drawn:\n%s", none)
	}
}

// TestTheInstructionsRenderAsSafeMarkdown (item 3): the preview and the
// whole text are RENDERED (bold is <strong>, a list a list) and the cue is
// "Read or change them"; a <script>, an <img onerror> and a javascript: link
// in the charter are text, never markup. Red at origin/main: the preview
// was the raw text ("**Be brief.**").
func TestTheInstructionsRenderAsSafeMarkdown(t *testing.T) {
	text := "**Be brief.**\n\n- Check the backups\n- Report once\n\n<script>alert(1)</script>\n<img src=x onerror=alert(2)>\n[click](javascript:alert(3))"
	out := charterSectionHTML(officerScope{Owner: 1, Manage: true}, declaredOfficerView{ID: "example:officer"}, builtin.Charter{Text: text, Version: 2, SharedBy: 1}, true, nil, nil, time.Now())
	preview := regexp.MustCompile(`(?s)<div class="[^"]*" data-charter-preview>(.*?)</div><details`).FindStringSubmatch(out)
	if preview == nil {
		t.Fatalf("no preview block before the disclosure:\n%s", out)
	}
	if !strings.Contains(preview[1], "<strong") || !strings.Contains(preview[1], "Be brief.</strong>") || strings.Contains(preview[1], "**") {
		t.Errorf("the preview is not rendered markdown: %s", preview[1])
	}
	whole := regexp.MustCompile(`(?s)data-charter-text>(.*?)</div><form`).FindStringSubmatch(out)
	if whole == nil {
		t.Fatalf("no rendered whole text before the editor:\n%s", out)
	}
	if !strings.Contains(whole[1], "<li") || !strings.Contains(whole[1], "Check the backups") {
		t.Errorf("the whole text's list is not a list: %s", whole[1])
	}
	for _, bad := range []string{"<script", "<img", `href="javascript`} {
		// The textarea holds the source as escaped text; outside it nothing
		// of the charter may be live markup.
		if strings.Contains(strings.Split(out, "<textarea")[0], bad) {
			t.Errorf("the rendered charter carries live %q:\n%s", bad, out)
		}
	}
	if !strings.Contains(whole[1], "&lt;script&gt;alert(1)&lt;/script&gt;") {
		t.Errorf("the script is not drawn as text: %s", whole[1])
	}
	if !strings.Contains(out, `>Read or change them</span>`) {
		t.Errorf("no Read or change them cue:\n%s", out)
	}
}

// TestEachInstanceIsACard (item 6): one card per instance — a host officer's
// copies, none started, each its own card saying "Not started" — with the
// copy count, and the names only behind the ⓘ. Red at origin/main: none
// started was one line ("2 copies, not started…"), no card per copy.
func TestEachInstanceIsACard(t *testing.T) {
	s := New(nil, AuthConfig{UIPassword: testUIPassword, HookToken: testHookToken}, log.New(io.Discard, "", 0))
	names := []string{"officer-example-officer-a1b2-1", "officer-example-officer-a1b2-r1"}
	out := s.officerInstances(context.Background(), officerScope{Owner: 1, Manage: true}, declaredOfficerView{ID: "example:officer", RunsOn: officers.RuntimeHost, Instances: names})
	cards := regexp.MustCompile(`<li class="min-w-0" data-instance="([^"]+)" data-instance-state="([^"]+)"><div class="[^"]*"><span[^>]*><span[^>]*data-instance-label>([^<]+)</span>`).FindAllStringSubmatch(out, -1)
	if len(cards) != 2 {
		t.Fatalf("%d instance cards, want 2:\n%s", len(cards), out)
	}
	for i, want := range [][3]string{{names[0], "not-started", "Copy 1"}, {names[1], "not-started", "Routine copy 1"}} {
		if cards[i][1] != want[0] || cards[i][2] != want[1] || cards[i][3] != want[2] {
			t.Errorf("card %d = %q, want %q", i, cards[i][1:], want)
		}
	}
	if strings.Count(out, `data-instance-status>Not started: it starts when there is work</span>`) != 2 {
		t.Errorf("each card does not say not started:\n%s", out)
	}
	if !strings.Contains(out, `data-instances-count>2 copies</p>`) {
		t.Errorf("no copy count:\n%s", out)
	}
	sheet := regexp.MustCompile(`(?s)id="officer-instances-info.*?</dialog>|(?s)id="officer-instances-info.*?data-instances-count`).FindString(out)
	top := strings.Replace(out, sheet, "", 1)
	for _, n := range names {
		if strings.Contains(regexp.MustCompile(`<[^>]*>`).ReplaceAllString(top, ""), n) {
			t.Errorf("%s is in the top layer", n)
		}
	}
}

// TestOnePhraseNeedsYou (item 10): an Officers list row whose waiting thing
// could not be named says "1 needs you" / "3 need you" — never "decisions" —
// and nothing with none; an escalated item reads "needs you", never "handed
// to you". Red at origin/main: "1 decision", "3 decisions", "handed to you".
func TestOnePhraseNeedsYou(t *testing.T) {
	one := listNeedsHTML(listExtra{needs: 1, needsKnown: true}, "/officers/example:officer")
	three := listNeedsHTML(listExtra{needs: 3, needsKnown: true}, "/officers/backup:check")
	for out, want := range map[string]string{one: `data-officer-needs-link>1 needs you</a>`, three: `data-officer-needs-link>3 need you</a>`} {
		if !strings.Contains(out, want) {
			t.Errorf("the row's needs-you line lacks %q:\n%s", want, out)
		}
		if strings.Contains(out, "decision") {
			t.Errorf("the row's needs-you line still says decisions:\n%s", out)
		}
	}
	if none := listNeedsHTML(listExtra{needsKnown: true}, "/officers/example:officer"); none != "" {
		t.Errorf("with nothing waiting: %q", none)
	}
	if got := itemOutcomeWords(officers.StatusEscalated, "escalated"); got != "needs you" {
		t.Errorf("an escalated item reads %q, want needs you", got)
	}
}

// TestTheUnclaimedNoticeStoresNoAge (item 11): the notice muster files
// carries NO relative age — "N minutes ago" froze at the moment it was
// written; the card draws its live age from its CreatedAt. Red at
// origin/main: "started on <host> 10 minutes ago".
func TestTheUnclaimedNoticeStoresNoAge(t *testing.T) {
	r := newHostOfficerRig(t, false)
	att := newMemAttention()
	r.s.ext.Attention = att
	ctx := context.Background()
	notIn := readyHost(false, hostOffRepo)
	notIn.Login = mirror.LoginNo
	r.m.setHost(hostOffHost, func(v *mirror.HostView) { v.SpawnReady = notIn })
	r.hq.AddItem(offB, "triage.look", "svc:stuck-2")
	r.rec.Check(ctx, offB, true)
	h := r.waitSpawned(t)
	stuck := listed(h)
	stuck.ClaudeSession = ""
	r.m.list(hostOffHost, stuck)
	r.advance(DefaultOfficerUnclaimedAfter + time.Second)
	r.s.sweepUnclaimedInstances(ctx)
	open := att.open()
	if len(open) != 1 || open[0].Kind != attention.KindNotice {
		t.Fatalf("no unclaimed notice: %+v", open)
	}
	q := open[0].Question
	want := "Officer " + offB + ": instance " + h.Instance + " started on " + hostOffHost + " (window agents:" + h.Window + ") and has not claimed its item. "
	if !strings.HasPrefix(q, want) {
		t.Errorf("the stored notice\n%q\ndoes not begin\n%q", q, want)
	}
	if regexp.MustCompile(`\d+ (minute|min|hour|h|day)s? ago|just now`).MatchString(q) {
		t.Errorf("the stored notice carries a relative age: %q", q)
	}
}

// agentColumnPages is every function that writes a nav page in the agent
// page's column (navAgentColumn), and why. A page joining or leaving without
// a line here fails TestTheAgentColumnPagesAreEnumerated.
var agentColumnPages = map[string]string{
	"renderOfficerDetail": "an officer's page: as wide as its instances' agent pages (operator decision: one layout for both)",
	"handleOfficersPage":  "the Officers list: as wide as an officer's page, its rows across the column (operator walkthrough: the list's layout follows the officer page's)",
}

// TestTheAgentColumnPagesAreEnumerated (item 1) holds the set of functions
// passing navAgentColumn to writeNavDocument to agentColumnPages, both ways.
// Red at origin/main: the officer page drew the default column.
func TestTheAgentColumnPagesAreEnumerated(t *testing.T) {
	got := map[string]bool{}
	calls := 0
	fset := token.NewFileSet()
	pkgs, err := parser.ParseDir(fset, ".", nil, 0)
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range pkgs {
		for name, f := range p.Files {
			if strings.HasSuffix(name, "_test.go") {
				continue
			}
			for _, d := range f.Decls {
				fd, ok := d.(*ast.FuncDecl)
				if !ok || fd.Body == nil {
					continue
				}
				ast.Inspect(fd.Body, func(n ast.Node) bool {
					c, ok := n.(*ast.CallExpr)
					if !ok {
						return true
					}
					if sel, ok := c.Fun.(*ast.SelectorExpr); !ok || sel.Sel.Name != "writeNavDocument" {
						return true
					}
					calls++
					for _, a := range c.Args {
						if id, ok := a.(*ast.Ident); ok && id.Name == "navAgentColumn" {
							got[fd.Name.Name] = true
						}
					}
					return true
				})
			}
		}
	}
	if calls < 20 {
		t.Fatalf("CONTROL: the scan saw %d writeNavDocument calls — it is not reading this package", calls)
	}
	for fn := range got {
		if _, ok := agentColumnPages[fn]; !ok {
			t.Errorf("%s draws its page in the agent column and agentColumnPages has no line for it", fn)
		}
	}
	for fn := range agentColumnPages {
		if !got[fn] {
			t.Errorf("agentColumnPages names %s, which does not pass navAgentColumn", fn)
		}
	}
}
