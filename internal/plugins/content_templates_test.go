package plugins

import (
	"strings"
	"testing"
	"time"
)

// Approved message templates (content_templates.go), the rules with no
// database: a template's shape, a slot value's rule, the rendering, the
// auto-approval predicate and the set's binding. Every expectation is a
// literal: none is computed by the code under test.

func ptr[T any](v T) *T { return &v }

// fixtureTemplate is template 31 of set 11: a free-text slot and a one_of slot.
func fixtureTemplate() ContentTemplate {
	return ContentTemplate{ID: 31, SetID: 11, Key: "opener", Venue: "example.social", TargetKind: TargetDM, Step: 1,
		Body: "Hi {{name}}, thanks for asking about {{topic}}.",
		Slots: map[string]TemplateSlot{"name": {MaxLen: 20}, "topic": {OneOf: []string{"sleep", "focus"}}}}
}

// TestATemplatesShapeIsChecked: each malformed template is refused with its
// own reason; the fixture's own shape is accepted.
func TestATemplatesShapeIsChecked(t *testing.T) {
	good := NewContentTemplate{Key: "opener", Venue: "example.social", TargetKind: TargetDM,
		Body: "Hi {{name}}, thanks for asking about {{topic}}.",
		Slots: map[string]TemplateSlot{"name": {MaxLen: 20}, "topic": {OneOf: []string{"sleep", "focus"}}}}
	if err := good.validate(); err != nil {
		t.Fatalf("the fixture template: %v", err)
	}
	for _, c := range []struct {
		what string
		edit func(*NewContentTemplate)
		want string
	}{
		{"a post", func(n *NewContentTemplate) { n.TargetKind = TargetPost }, "target_kind is dm"},
		{"a placeholder with no slot", func(n *NewContentTemplate) { n.Body += " {{city}}" }, "placeholder {{city}} has no slot"},
		{"a slot not in the body", func(n *NewContentTemplate) { n.Slots["city"] = TemplateSlot{MaxLen: 5} }, "slot city is not used in the body"},
		{"a stray brace", func(n *NewContentTemplate) { n.Body += " {{Bad}}" }, "holds a {{ or }} that is not one"},
		{"a slot with both rules", func(n *NewContentTemplate) { n.Slots["name"] = TemplateSlot{MaxLen: 5, OneOf: []string{"a"}} }, "not both and not neither"},
		{"a slot with neither rule", func(n *NewContentTemplate) { n.Slots["name"] = TemplateSlot{} }, "not both and not neither"},
		{"a slot too long", func(n *NewContentTemplate) { n.Slots["name"] = TemplateSlot{MaxLen: 61} }, "max_len is 1-60"},
		{"a choice with a line break", func(n *NewContentTemplate) { n.Slots["topic"] = TemplateSlot{OneOf: []string{"a\nb"}} }, "holds a line break"},
		{"a choice with a placeholder", func(n *NewContentTemplate) { n.Slots["topic"] = TemplateSlot{OneOf: []string{"{{name}}"}} }, "holds {{ or }}"},
		{"a choice listed twice", func(n *NewContentTemplate) { n.Slots["topic"] = TemplateSlot{OneOf: []string{"sleep", "sleep"}} }, "is listed twice"},
		{"step 4", func(n *NewContentTemplate) { n.Step = 4 }, "step is 1-3"},
		{"a negative step", func(n *NewContentTemplate) { n.Step = -1 }, "step is 1-3"},
	} {
		n := good
		n.Slots = map[string]TemplateSlot{}
		for k, v := range good.Slots {
			n.Slots[k] = v
		}
		c.edit(&n)
		if err := n.validate(); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: %v, want a refusal naming %q", c.what, err, c.want)
		}
	}
}

// TestRenderTemplateHoldsEachValueToItsSlot: accepted values render to the
// literal text; every value that could carry a link, a handle, markup, a
// second line or a placeholder is refused, as is a missing or unknown slot.
func TestRenderTemplateHoldsEachValueToItsSlot(t *testing.T) {
	tm := fixtureTemplate()
	for name, want := range map[string]string{
		"Ada":          "Hi Ada, thanks for asking about sleep.",
		"José":         "Hi José, thanks for asking about sleep.",
		"O'Neil-Smith": "Hi O'Neil-Smith, thanks for asking about sleep.",
		"Dr. Ng":       "Hi Dr. Ng, thanks for asking about sleep.",
	} {
		got, err := RenderTemplate(tm, map[string]string{"name": name, "topic": "sleep"})
		if err != nil || got != want {
			t.Errorf("name %q: %q %v, want %q", name, got, err, want)
		}
	}
	for _, c := range []struct {
		vars map[string]string
		want string
	}{
		{map[string]string{"name": "see example.com", "topic": "sleep"}, "reads as a web address"},
		{map[string]string{"name": "https://x", "topic": "sleep"}, `holds ':'`},
		{map[string]string{"name": "@ada", "topic": "sleep"}, `holds '@'`},
		{map[string]string{"name": "#promo", "topic": "sleep"}, `holds '#'`},
		{map[string]string{"name": "<b>Ada</b>", "topic": "sleep"}, `holds '<'`},
		{map[string]string{"name": "{{topic}}", "topic": "sleep"}, `holds '{'`},
		{map[string]string{"name": "Ada\nBuy now", "topic": "sleep"}, `holds '\n'`},
		{map[string]string{"name": "Ada  Lovelace", "topic": "sleep"}, "two spaces in a row"},
		{map[string]string{"name": " Ada", "topic": "sleep"}, "starts or ends with a space"},
		{map[string]string{"name": "", "topic": "sleep"}, "is empty"},
		{map[string]string{"name": strings.Repeat("a", 21), "topic": "sleep"}, "longer than the slot's 20 characters"},
		{map[string]string{"name": "Ada", "topic": "money"}, "vars.topic is not one of the slot's values"},
		{map[string]string{"name": "Ada"}, "vars.topic is missing"},
		{map[string]string{"name": "Ada", "topic": "sleep", "link": "x"}, `has no slot "link"`},
	} {
		if got, err := RenderTemplate(tm, c.vars); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("vars %q: %q %v, want a refusal naming %q", c.vars, got, err, c.want)
		}
	}
}

// TestTemplateAutoApprovalRefusal: each case breaks ONE rule and is refused
// with that rule's literal reason; the control meets every rule.
func TestTemplateAutoApprovalRefusal(t *testing.T) {
	now := time.Date(2030, 1, 1, 12, 0, 0, 0, time.UTC)
	tm := fixtureTemplate()
	vars := map[string]string{"name": "Ada", "topic": "sleep"}
	set := func() ContentSet {
		return ContentSet{ID: 11, PluginID: 5, Officer: "marketing:example", Status: ContentSetApproved,
			ExpiresAt: now.Add(time.Hour), MaxPerDayPerVenue: 3}
	}
	draft := func() Draft {
		return Draft{ID: 90, Status: DraftPending, CheckState: CheckSendable, ContentTemplateID: ptr(int64(31)),
			Officer: ptr("marketing:example"), PluginID: ptr(int64(5)), Venue: ptr("example.social"), TargetKind: ptr(TargetDM),
			TargetRef: ptr("ada"), Body: "Hi Ada, thanks for asking about sleep."}
	}
	if why := TemplateAutoApprovalRefusal(set(), tm, draft(), vars, now, 2, TemplateHistory{}); why != "" {
		t.Fatalf("control: refused %q", why)
	}
	for _, c := range []struct {
		what string
		cs   func(*ContentSet)
		d    func(*Draft)
		tm   func(*ContentTemplate)
		vars map[string]string
		used int
		h    TemplateHistory
		want string
	}{
		{what: "a suspended template", tm: func(t *ContentTemplate) { t.SuspendedAt = ptr(now) }, want: "template opener is suspended"},
		{what: "not yet checked", d: func(d *Draft) { d.CheckState = CheckAwaiting }, want: "the draft is not pending with its plugin's check passed"},
		{what: "already approved", d: func(d *Draft) { d.Status = DraftApproved }, want: "the draft is not pending with its plugin's check passed"},
		{what: "a pending set", cs: func(c *ContentSet) { c.Status = ContentSetPending }, want: "content set 11 is pending, not approved"},
		{what: "a suspended set", cs: func(c *ContentSet) { c.Status = ContentSetSuspended }, want: "content set 11 is suspended, not approved"},
		{what: "an expired set", cs: func(c *ContentSet) { c.ExpiresAt = now }, want: "content set 11 expired 2030-01-01T12:00:00Z"},
		{what: "another template", d: func(d *Draft) { d.ContentTemplateID = ptr(int64(32)) }, want: "the draft is not filed from this template"},
		{what: "another officer", d: func(d *Draft) { d.Officer = ptr("marketing:other") }, want: "the draft's officer is not the set's"},
		{what: "another plugin", d: func(d *Draft) { d.PluginID = ptr(int64(6)) }, want: "the draft's plugin is not the set's"},
		{what: "a project", d: func(d *Draft) { d.Project = ptr("launch") }, want: "the draft names project launch; a template names none"},
		{what: "another venue", d: func(d *Draft) { d.Venue = ptr("example.forum") }, want: "the draft's venue example.forum is not the template's example.social"},
		{what: "a reply", d: func(d *Draft) { d.TargetKind = ptr(TargetReply) }, want: "the draft is a reply, the template a dm"},
		{what: "an edited body", d: func(d *Draft) { d.Body = "Hi Ada, thanks for asking about sleep. Buy now." },
			want: "the draft's body is not template opener rendered with its values"},
		{what: "values that no longer fit", vars: map[string]string{"name": "Ada", "topic": "money"},
			want: "its values no longer fit the template: template opener: vars.topic is not one of the slot's values"},
		{what: "past the opening", h: TemplateHistory{PriorDMs: 1},
			want: "the conversation is past its opening: this person already has 1 DM(s) from you, so a reply is yours to approve"},
		{what: "step 1 again to the same person", h: TemplateHistory{StepUsed: true},
			want: "step 1 of this set already went to this person: a second is yours to approve"},
		{what: "the cap reached", used: 3, want: "the set's cap of 3 a day on example.social is reached"},
	} {
		cs, d, v, tt := set(), draft(), vars, fixtureTemplate()
		if c.cs != nil {
			c.cs(&cs)
		}
		if c.tm != nil {
			c.tm(&tt)
		}
		if c.d != nil {
			c.d(&d)
		}
		if c.vars != nil {
			v = c.vars
		}
		if why := TemplateAutoApprovalRefusal(cs, tt, d, v, now, c.used, c.h); why != c.want {
			t.Errorf("%s: %q, want %q", c.what, why, c.want)
		}
	}
}

// TestAStepAboveOneIsApprovedOnlyAfterAnAnsweredPreviousStep: step 2 (and
// 3) of a scripted opening, each case one history; literal reasons.
func TestAStepAboveOneIsApprovedOnlyAfterAnAnsweredPreviousStep(t *testing.T) {
	now := time.Date(2030, 1, 1, 12, 0, 0, 0, time.UTC)
	cs := ContentSet{ID: 11, PluginID: 5, Officer: "marketing:example", Status: ContentSetApproved, ExpiresAt: now.Add(time.Hour), MaxPerDayPerVenue: 3}
	step := func(n int) ContentTemplate { tm := fixtureTemplate(); tm.Step = n; return tm }
	d := Draft{ID: 90, Status: DraftPending, CheckState: CheckSendable, ContentTemplateID: ptr(int64(31)),
		Officer: ptr("marketing:example"), PluginID: ptr(int64(5)), Venue: ptr("example.social"), TargetKind: ptr(TargetDM),
		TargetRef: ptr("ada"), Body: "Hi Ada, thanks for asking about sleep."}
	vars := map[string]string{"name": "Ada", "topic": "sleep"}
	answered := TemplateHistory{PriorDMs: 1, ChainDMs: 1, PrevSent: true, AnsweredPrev: true}
	for _, c := range []struct {
		what string
		step int
		h    TemplateHistory
		want string
	}{
		{"step 2 after an answered step 1", 2, answered, ""},
		{"step 3 after an answered step 2", 3, TemplateHistory{PriorDMs: 2, ChainDMs: 2, PrevSent: true, AnsweredPrev: true}, ""},
		{"step 2 with no answer to step 1", 2, TemplateHistory{PriorDMs: 1, ChainDMs: 1, PrevSent: true},
			"step 2 waits for this person to answer step 1"},
		{"step 2 skipping step 1 (no DM at all)", 2, TemplateHistory{},
			"step 2 follows exactly steps 1-1 of this set; this person has 0 DM(s) from you, 0 of them this set's steps, so it is yours to approve"},
		{"step 2 when step 1 was approved but has not gone out", 2, TemplateHistory{PriorDMs: 1, ChainDMs: 1},
			"step 2 waits for step 1 to have gone out to this person"},
		{"step 2 after a DM that was not this set's step 1", 2, TemplateHistory{PriorDMs: 1, ChainDMs: 0, PrevSent: true, AnsweredPrev: true},
			"step 2 follows exactly steps 1-1 of this set; this person has 1 DM(s) from you, 0 of them this set's steps, so it is yours to approve"},
		{"step 2 after step 1 and an exact-text DM of the owner's", 2, TemplateHistory{PriorDMs: 2, ChainDMs: 1, PrevSent: true, AnsweredPrev: true},
			"step 2 follows exactly steps 1-1 of this set; this person has 2 DM(s) from you, 1 of them this set's steps, so it is yours to approve"},
		{"step 2 repeated", 2, TemplateHistory{PriorDMs: 2, ChainDMs: 2, PrevSent: true, AnsweredPrev: true, StepUsed: true},
			"step 2 of this set already went to this person: a second is yours to approve"},
		{"step 4", 4, answered, "template opener has no step 1-3"},
	} {
		if why := TemplateAutoApprovalRefusal(cs, step(c.step), d, vars, now, 0, c.h); why != c.want {
			t.Errorf("%s: %q, want %q", c.what, why, c.want)
		}
	}
}

// TestASetsBindingNamesItsTemplates: a set of posts only keeps the binding it
// had before templates existed (the documented lines, hashed by hand), and a
// template changes it — so approving a set approves its templates as shown.
func TestASetsBindingNamesItsTemplates(t *testing.T) {
	cs := ContentSet{Officer: "marketing:example", PluginID: 7, ExpiresAt: time.Date(2030, 1, 2, 3, 4, 5, 0, time.UTC), VetoHours: 72,
		MaxPerDayPerVenue: 1, Entries: []ContentEntry{{Key: "d-1", Venue: "example.forum", TargetKind: TargetPost,
			BodySHA256: DraftBodySHA256("Hello there"), PostOn: time.Date(2030, 1, 1, 0, 0, 0, 0, time.UTC), TZ: "UTC"}}}
	if got := ContentSetSHA256(cs); got != "9c643f9af46b5d15405f75dbb8938cf086df4fd199e196f03fc625741fdfaef0" {
		t.Fatalf("a set of posts only: %s, want its pre-template binding", got)
	}
	tm := fixtureTemplate()
	tm.BodySHA256 = DraftBodySHA256(tm.Body)
	cs.Templates = []ContentTemplate{tm}
	if got := SlotsSHA256(tm.Slots); got != "ec0caea06c4a5dede13787bf44e8404ef47e03dc0034e6ed87104491511b6d90" {
		t.Fatalf("SlotsSHA256 = %s", got)
	}
	if got := ContentSetSHA256(cs); got != "c5db7d273a5d121806741069262ba65ebb5002ef91bc30dec4c37bb24c4f167a" {
		t.Fatalf("a set with one template: %s", got)
	}
	// its step is bound
	tm.Step = 2
	cs.Templates = []ContentTemplate{tm}
	if got := ContentSetSHA256(cs); got != "c06410b44e20368544abf47c10e990ad5bcc37e19984b24b88ad7dc6da7e1f93" {
		t.Fatalf("the same template as step 2: %s", got)
	}
	tm.Step = 1
	// a suspension is not bound
	tm.SuspendedAt = ptr(time.Now())
	cs.Templates = []ContentTemplate{tm}
	if got := ContentSetSHA256(cs); got != "c5db7d273a5d121806741069262ba65ebb5002ef91bc30dec4c37bb24c4f167a" {
		t.Fatalf("a suspended template changed the binding: %s", got)
	}
	tm.SuspendedAt = nil
	// a widened slot is a different binding
	tm.Slots = map[string]TemplateSlot{"name": {MaxLen: 21}, "topic": {OneOf: []string{"sleep", "focus"}}}
	cs.Templates = []ContentTemplate{tm}
	if got := ContentSetSHA256(cs); got == "c5db7d273a5d121806741069262ba65ebb5002ef91bc30dec4c37bb24c4f167a" {
		t.Fatal("widening a slot left the set's binding unchanged")
	}
}
