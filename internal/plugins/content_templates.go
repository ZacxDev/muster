package plugins

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"
)

// APPROVED MESSAGE TEMPLATES (migration 0214, docs/plugins.md "Approved
// message templates"): a content set (content_sets.go) may carry, beside or
// instead of its scheduled posts, OPENING DM TEMPLATES its owner approves
// once. The officer bound to the set's plugin then sends a DM from one by
// naming the template and the values of its slots, and muster approves that
// DM with no click when every rule of TemplateAutoApprovalRefusal holds.
//
//   - A template is a DM body with {{slot}} placeholders and, per slot, what
//     a value may be: free text of at most max_len characters in a narrow
//     alphabet (TemplateSlot.valueRefusal: no link, no handle, no markup), or
//     one of a list of values the owner wrote (one_of). It is created with its
//     set (CreateContentSet), bound by the set's set_sha256 (its body hash and
//     its slots' hash), and approved, suspended and expired WITH the set.
//   - The officer files officer_post_draft with target dm and
//     template {id, vars}: muster renders the body (RenderTemplate) — the
//     officer writes no text of its own — and files an ordinary outreach DM,
//     so every outreach guard (do-not-contact, bot, hostile, cooldown,
//     outstanding, twice-without-engagement) refuses it at the filing exactly
//     as for any DM.
//   - At its plugin's sendable check it is approved with no click only if the
//     set is approved and unexpired, the body is the template rendered with
//     the draft's stored values, the person has had NO earlier DM from the
//     owner (the OPENING stage: a conversation past it is the owner's), and
//     the set's daily cap is not reached. The approval is recorded as a
//     plugin_content_template_uses row and audited.
//
// 🔴 A DRAFT THAT FAILS ANY RULE IS AN ORDINARY PENDING DRAFT, approved on
// its exact text by the owner as ever. The rules never approve text the
// owner did not write except the slot values, and those are held to the
// slot's own rule at the filing AND again at the approval.

// Bounds of a template.
const (
	MaxContentTemplates     = 50
	MaxTemplateBodyBytes    = 4096
	MaxTemplateSlots        = 8
	MaxTemplateSlotRunes    = 60
	MaxTemplateChoices      = 20
	MaxTemplateChoiceRunes  = 120
	TemplateSlotAllowedMark = "'’.,-&!?"
	// MaxTemplateStep is the last step of a scripted opening: a template's
	// step is 1 (the first DM) to MaxTemplateStep.
	MaxTemplateStep = 3
)

// templatePlaceholderRE is one {{slot}} placeholder.
var templatePlaceholderRE = regexp.MustCompile(`\{\{([a-z][a-z0-9_]{0,31})\}\}`)

// templateLinkishRE is a value that reads as a host name or a dotted
// address ("example.com", "a.b"): refused in a free-text slot.
var templateLinkishRE = regexp.MustCompile(`[\p{L}\p{N}]\.[\p{L}\p{N}]`)

// TemplateSlot is what one slot's value may be: free text of at most MaxLen
// characters, or exactly one of OneOf. Exactly one of the two is set.
type TemplateSlot struct {
	MaxLen int      `json:"max_len,omitempty"`
	OneOf  []string `json:"one_of,omitempty"`
}

// NewContentTemplate is one template as a set is created with it.
type NewContentTemplate struct {
	Key        string                  `json:"key"`
	Venue      string                  `json:"venue"`
	TargetKind string                  `json:"target_kind"`
	Body       string                  `json:"body"`
	Slots      map[string]TemplateSlot `json:"slots"`
	// Step is which DM of a scripted opening it is, 1-MaxTemplateStep; 0
	// (left out) is 1.
	Step int `json:"step,omitempty"`
}

// ContentTemplate is one row of plugin_content_templates.
type ContentTemplate struct {
	ID         int64                   `json:"id"`
	OwnerID    int64                   `json:"-"`
	SetID      int64                   `json:"set_id"`
	Key        string                  `json:"key"`
	Venue      string                  `json:"venue"`
	TargetKind string                  `json:"target_kind"`
	Body       string                  `json:"body"`
	BodySHA256 string                  `json:"body_sha256"`
	Slots      map[string]TemplateSlot `json:"slots"`
	Step       int                     `json:"step"`
	// SuspendedAt is set while the owner has suspended this one template
	// (SuspendContentTemplate); never part of the set's binding.
	SuspendedAt *time.Time `json:"suspended_at,omitempty"`
	CreatedAt   time.Time  `json:"created_at"`
}

// TemplateUse is a draft's naming of a template: the template's id and the
// value of each of its slots.
type TemplateUse struct {
	ID   int64             `json:"id"`
	Vars map[string]string `json:"vars"`
}

// ContentTemplateObject is the audit_log `object` naming a template.
func ContentTemplateObject(id int64) string { return "plugin_content_template:" + strconv.FormatInt(id, 10) }

// TemplateVia is the approval source a template-approved draft's audit row
// names.
func TemplateVia(setID int64, key string) string {
	return "content_set " + strconv.FormatInt(setID, 10) + " template " + key
}

// SlotsSHA256 is the hash of slots as the set binds them: the SHA-256 of
// their JSON (object keys sorted, a slot's fields in order, one_of in the
// owner's order).
func SlotsSHA256(slots map[string]TemplateSlot) string {
	if slots == nil {
		slots = map[string]TemplateSlot{}
	}
	b, _ := json.Marshal(slots)
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

// templateLines are a set's template lines of its binding
// (ContentSetSHA256): nothing for a set with none — so a set without
// templates keeps the binding it had before templates existed — else the
// line "templates" (which no entry line can be: an entry line holds tabs)
// and one line per template in key order, its fields joined by a tab:
// key, venue, kind, step, body_sha256, slots_sha256.
func templateLines(ts []ContentTemplate) []string {
	if len(ts) == 0 {
		return nil
	}
	sorted := append([]ContentTemplate(nil), ts...)
	sort.Slice(sorted, func(i, j int) bool { return sorted[i].Key < sorted[j].Key })
	lines := []string{"templates"}
	for _, t := range sorted {
		lines = append(lines, strings.Join([]string{t.Key, t.Venue, t.TargetKind, strconv.Itoa(t.Step), t.BodySHA256, SlotsSHA256(t.Slots)}, "\t"))
	}
	return lines
}

// choiceRefusal is why one of a one_of slot's values may not be one.
func choiceRefusal(v string) string {
	switch {
	case v == "" || strings.TrimSpace(v) != v:
		return "is empty or starts or ends with a space"
	case utf8.RuneCountInString(v) > MaxTemplateChoiceRunes:
		return fmt.Sprintf("is longer than %d characters", MaxTemplateChoiceRunes)
	case strings.Contains(v, "{{") || strings.Contains(v, "}}"):
		return "holds {{ or }}"
	}
	for _, r := range v {
		if unicode.IsControl(r) {
			return "holds a line break or a control character"
		}
	}
	return ""
}

// validate checks a slot's own shape.
func (sl TemplateSlot) validate(name string) error {
	switch {
	case (sl.MaxLen > 0) == (len(sl.OneOf) > 0):
		return invalid("slot %s is either {max_len: 1-%d} (free text) or {one_of: [values]}, not both and not neither", name, MaxTemplateSlotRunes)
	case sl.MaxLen < 0 || sl.MaxLen > MaxTemplateSlotRunes:
		return invalid("slot %s: max_len is 1-%d", name, MaxTemplateSlotRunes)
	case len(sl.OneOf) > MaxTemplateChoices:
		return invalid("slot %s: one_of has at most %d values", name, MaxTemplateChoices)
	}
	seen := map[string]bool{}
	for _, v := range sl.OneOf {
		if why := choiceRefusal(v); why != "" {
			return invalid("slot %s: value %q %s", name, v, why)
		}
		if seen[v] {
			return invalid("slot %s: value %q is listed twice", name, v)
		}
		seen[v] = true
	}
	return nil
}

// valueRefusal is why v may not fill slot sl ("" when it may).
//
// 🔴 A FREE-TEXT VALUE IS NARROW ON PURPOSE: it is the one part of an
// auto-approved DM the owner did not write. Letters (any script), digits,
// combining marks, single spaces and the marks in TemplateSlotAllowedMark;
// no line break, no '@', '#', ':', '/', '<', '{' or any other symbol, and no
// dotted word ("example.com") — so a value cannot carry a link, a handle, a
// hashtag, markup or a second placeholder. A one_of value must be exactly one
// of the owner's.
func (sl TemplateSlot) valueRefusal(v string) string {
	if len(sl.OneOf) > 0 {
		for _, c := range sl.OneOf {
			if v == c {
				return ""
			}
		}
		return "is not one of the slot's values"
	}
	switch {
	case v == "":
		return "is empty"
	case strings.TrimSpace(v) != v:
		return "starts or ends with a space"
	case utf8.RuneCountInString(v) > sl.MaxLen:
		return fmt.Sprintf("is longer than the slot's %d characters", sl.MaxLen)
	case strings.Contains(v, "  "):
		return "holds two spaces in a row"
	case templateLinkishRE.MatchString(v):
		return "reads as a web address (a dotted word)"
	}
	for _, r := range v {
		if !(unicode.IsLetter(r) || unicode.IsDigit(r) || unicode.IsMark(r) || r == ' ' || strings.ContainsRune(TemplateSlotAllowedMark, r)) {
			return fmt.Sprintf("holds %q: a value is letters, digits, spaces and %s only", r, TemplateSlotAllowedMark)
		}
	}
	return ""
}

// templateSlotsUsed is the slot names body's placeholders name, and whether
// body holds a brace pair that is not a placeholder.
func templateSlotsUsed(body string) (map[string]bool, bool) {
	used := map[string]bool{}
	for _, m := range templatePlaceholderRE.FindAllStringSubmatch(body, -1) {
		used[m[1]] = true
	}
	rest := templatePlaceholderRE.ReplaceAllString(body, "")
	return used, strings.Contains(rest, "{{") || strings.Contains(rest, "}}")
}

// validate checks a new template's shape (its body is screened apart).
func (t NewContentTemplate) validate() error {
	switch {
	case !contentKeyRE.MatchString(t.Key):
		return invalid("template key %q is 1-64 lower-case letters, digits, '.', '_' and '-', starting with a letter or digit", t.Key)
	case !ValidVenue(t.Venue):
		return invalid("template %s: venue is 1-64 lower-case letters, digits, '.', '_' and '-'", t.Key)
	case t.TargetKind != TargetDM:
		return invalid("template %s: target_kind is dm (the only kind a template carries)", t.Key)
	case strings.TrimSpace(t.Body) == "" || len(t.Body) > MaxTemplateBodyBytes || !utf8.ValidString(t.Body):
		return invalid("template %s: body is 1-%d bytes of text", t.Key, MaxTemplateBodyBytes)
	case len(t.Slots) > MaxTemplateSlots:
		return invalid("template %s has at most %d slots", t.Key, MaxTemplateSlots)
	case t.Step < 0 || t.Step > MaxTemplateStep:
		return invalid("template %s: step is 1-%d (left out: 1)", t.Key, MaxTemplateStep)
	}
	used, stray := templateSlotsUsed(t.Body)
	if stray {
		return invalid("template %s: a placeholder is {{name}}, name 1-32 lower-case letters, digits and '_' starting with a letter; "+
			"the body holds a {{ or }} that is not one", t.Key)
	}
	for name := range used {
		if _, ok := t.Slots[name]; !ok {
			return invalid("template %s: placeholder {{%s}} has no slot: declare it in slots", t.Key, name)
		}
	}
	for name, sl := range t.Slots {
		if !used[name] {
			return invalid("template %s: slot %s is not used in the body", t.Key, name)
		}
		if err := sl.validate(name); err != nil {
			return fmt.Errorf("template %s: %w", t.Key, err)
		}
	}
	return nil
}

// widestRender is t's body with every slot at its longest value: what the
// venue's rules are checked against when the set is created.
func (t NewContentTemplate) widestRender() string {
	return templatePlaceholderRE.ReplaceAllStringFunc(t.Body, func(ph string) string {
		sl := t.Slots[templatePlaceholderRE.FindStringSubmatch(ph)[1]]
		if len(sl.OneOf) == 0 {
			return strings.Repeat("x", sl.MaxLen)
		}
		w := ""
		for _, v := range sl.OneOf {
			if utf8.RuneCountInString(v) > utf8.RuneCountInString(w) {
				w = v
			}
		}
		return w
	})
}

// RenderTemplate is t's body with vars in its slots. vars must name exactly
// t's slots, and each value must pass its slot's rule (valueRefusal);
// otherwise it is ErrInvalid naming the slot.
func RenderTemplate(t ContentTemplate, vars map[string]string) (string, error) {
	for name := range vars {
		if _, ok := t.Slots[name]; !ok {
			return "", invalid("template %s has no slot %q", t.Key, name)
		}
	}
	names := make([]string, 0, len(t.Slots))
	for name := range t.Slots {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		v, ok := vars[name]
		if !ok {
			return "", invalid("template %s: vars.%s is missing", t.Key, name)
		}
		if why := t.Slots[name].valueRefusal(v); why != "" {
			return "", invalid("template %s: vars.%s %s", t.Key, name, why)
		}
	}
	return templatePlaceholderRE.ReplaceAllStringFunc(t.Body, func(ph string) string {
		return vars[templatePlaceholderRE.FindStringSubmatch(ph)[1]]
	}), nil
}

// TemplateHistory is what the person of a template DM has had from the
// owner, as autoApproveTemplateTx reads it in the approval's transaction.
// A DM is counted per retry chain, and only when it was approved, is in
// flight, went out or may have (unconfirmed).
type TemplateHistory struct {
	// PriorDMs: the person's DMs besides this one.
	PriorDMs int
	// ChainDMs: those of PriorDMs that THIS set's templates approved.
	ChainDMs int
	// StepUsed: this set already approved a DM of this template's step to
	// the person (whatever happened to it).
	StepUsed bool
	// PrevSent: the DM of step-1 this set approved to the person went out
	// (status sent). Only read for a step above 1.
	PrevSent bool
	// AnsweredPrev: the person sent an inbound DM (an engagement of kind
	// dm_in) both dated and recorded after that DM went out. Only read for a
	// step above 1.
	AnsweredPrev bool
}

// TemplateAutoApprovalRefusal is why outbound DM d, filed from template t of
// set cs, may NOT be approved with no click at now — "" when every rule
// holds. usedToday is how many drafts cs's templates on t's venue already
// approved today (UTC, every step together); h is the person's history. THE
// RULES, in the order they are checked:
//
//  1. its plugin checked it sendable, and it is still pending;
//  2. the set is approved (not pending, rejected or suspended) and not
//     expired, and the template itself is not suspended;
//  3. the draft was filed from this template, by the set's officer, through
//     the set's plugin, on the template's venue, as a dm, naming no project;
//  4. its body is exactly the template rendered with its stored values, and
//     each value still passes its slot's rule;
//  5. the set never approved this step to this person before;
//  6. step 1: it is the person's FIRST DM. Step N > 1: the person's DMs are
//     exactly this set's steps 1..N-1, step N-1 went out, and the person
//     answered it (an inbound DM after it);
//  7. the set's per-venue daily cap is not reached.
func TemplateAutoApprovalRefusal(cs ContentSet, t ContentTemplate, d Draft, vars map[string]string, now time.Time, usedToday int, h TemplateHistory) string {
	switch {
	case d.Status != DraftPending || d.CheckState != CheckSendable:
		return "the draft is not pending with its plugin's check passed"
	case cs.Status != ContentSetApproved:
		return "content set " + strconv.FormatInt(cs.ID, 10) + " is " + cs.Status + ", not approved"
	case !now.Before(cs.ExpiresAt):
		return "content set " + strconv.FormatInt(cs.ID, 10) + " expired " + cs.ExpiresAt.UTC().Format(time.RFC3339)
	case t.SuspendedAt != nil:
		return "template " + t.Key + " is suspended"
	case t.SetID != cs.ID || d.ContentTemplateID == nil || *d.ContentTemplateID != t.ID:
		return "the draft is not filed from this template"
	case d.Officer == nil || *d.Officer != cs.Officer:
		return "the draft's officer is not the set's"
	case d.PluginID == nil || *d.PluginID != cs.PluginID:
		return "the draft's plugin is not the set's"
	case d.Project != nil && *d.Project != "":
		return "the draft names project " + *d.Project + "; a template names none"
	case d.VenueText() != t.Venue:
		return "the draft's venue " + d.VenueText() + " is not the template's " + t.Venue
	case d.Target().Kind != t.TargetKind:
		return "the draft is a " + d.Target().Kind + ", the template a " + t.TargetKind
	}
	body, err := RenderTemplate(t, vars)
	switch {
	case err != nil:
		return "its values no longer fit the template: " + strings.TrimPrefix(err.Error(), ErrInvalid.Error()+": ")
	case DraftBodySHA256(d.Body) != DraftBodySHA256(body):
		return "the draft's body is not template " + t.Key + " rendered with its values"
	case t.Step < 1 || t.Step > MaxTemplateStep:
		return "template " + t.Key + " has no step 1-" + strconv.Itoa(MaxTemplateStep)
	case h.StepUsed:
		return "step " + strconv.Itoa(t.Step) + " of this set already went to this person: a second is yours to approve"
	case t.Step == 1 && h.PriorDMs > 0:
		return "the conversation is past its opening: this person already has " + strconv.Itoa(h.PriorDMs) + " DM(s) from you, so a reply is yours to approve"
	case t.Step > 1 && (h.PriorDMs != t.Step-1 || h.ChainDMs != t.Step-1):
		return fmt.Sprintf("step %d follows exactly steps 1-%d of this set; this person has %d DM(s) from you, %d of them this set's steps, "+
			"so it is yours to approve", t.Step, t.Step-1, h.PriorDMs, h.ChainDMs)
	case t.Step > 1 && !h.PrevSent:
		return fmt.Sprintf("step %d waits for step %d to have gone out to this person", t.Step, t.Step-1)
	case t.Step > 1 && !h.AnsweredPrev:
		return fmt.Sprintf("step %d waits for this person to answer step %d", t.Step, t.Step-1)
	case usedToday >= cs.MaxPerDayPerVenue:
		return fmt.Sprintf("the set's cap of %d a day on %s is reached", cs.MaxPerDayPerVenue, t.Venue)
	}
	return ""
}

// --- the store -------------------------------------------------------------------

const contentTemplateCols = `id, owner_id, set_id, key, venue, target_kind, body, body_sha256, slots, step, suspended_at, created_at`

func scanContentTemplate(row pgx.Row) (ContentTemplate, error) {
	var t ContentTemplate
	var slots []byte
	err := row.Scan(&t.ID, &t.OwnerID, &t.SetID, &t.Key, &t.Venue, &t.TargetKind, &t.Body, &t.BodySHA256, &slots, &t.Step, &t.SuspendedAt, &t.CreatedAt)
	if err == nil {
		err = json.Unmarshal(slots, &t.Slots)
	}
	return t, err
}

// contentTemplatesOf is set id's templates in key order.
func contentTemplatesOf(ctx context.Context, q rowQuery, id int64) ([]ContentTemplate, error) {
	rows, err := q.Query(ctx, `SELECT `+contentTemplateCols+` FROM plugin_content_templates WHERE set_id = $1 ORDER BY key`, id)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(r pgx.CollectableRow) (ContentTemplate, error) { return scanContentTemplate(r) })
}

// setChildrenOf reads set cs's entries and templates.
func setChildrenOf(ctx context.Context, q rowQuery, cs *ContentSet) error {
	var err error
	if cs.Entries, err = contentEntriesOf(ctx, q, cs.ID); err != nil {
		return err
	}
	cs.Templates, err = contentTemplatesOf(ctx, q, cs.ID)
	return err
}

// prepareTemplates checks and screens a new set's templates: each body is
// screened as an outbound draft's is and stored in that form, and its widest
// rendering is held to its venue's rules.
func (s *PGStore) prepareTemplates(in []NewContentTemplate, publicLinks []string, entryKeys map[string]bool) ([]ContentTemplate, error) {
	if len(in) > MaxContentTemplates {
		return nil, invalid("a content set has at most %d templates", MaxContentTemplates)
	}
	out := make([]ContentTemplate, 0, len(in))
	keys := map[string]bool{}
	for _, nt := range in {
		if err := nt.validate(); err != nil {
			return nil, err
		}
		if keys[nt.Key] || entryKeys[nt.Key] {
			return nil, invalid("key %s is used twice in the set", nt.Key)
		}
		keys[nt.Key] = true
		body, err := ScreenOutbound(nt.Body, s.denyWords, publicLinks)
		if err != nil {
			return nil, fmt.Errorf("template %s: %w", nt.Key, err)
		}
		if used, stray := templateSlotsUsed(body); stray || len(used) != len(nt.Slots) {
			return nil, invalid("template %s: the screen changed its placeholders; write each as {{name}}", nt.Key)
		}
		nt.Body = body
		if _, err := ScreenOutbound(nt.widestRender(), s.denyWords, publicLinks); err != nil {
			return nil, fmt.Errorf("template %s, rendered with its longest values: %w", nt.Key, err)
		}
		if err := CheckVenueRules(nt.Venue, nt.TargetKind, nt.widestRender(), 0); err != nil {
			return nil, fmt.Errorf("template %s, rendered with its longest values: %w", nt.Key, err)
		}
		slots := nt.Slots
		if slots == nil {
			slots = map[string]TemplateSlot{}
		}
		step := nt.Step
		if step == 0 {
			step = 1
		}
		out = append(out, ContentTemplate{Key: nt.Key, Venue: nt.Venue, TargetKind: nt.TargetKind, Body: body,
			BodySHA256: DraftBodySHA256(body), Slots: slots, Step: step})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Key < out[j].Key })
	return out, nil
}

// insertTemplatesTx stores set cs's templates in its creating transaction.
func insertTemplatesTx(ctx context.Context, tx pgx.Tx, owner int64, cs *ContentSet, ts []ContentTemplate) error {
	for _, t := range ts {
		slots, err := json.Marshal(t.Slots)
		if err != nil {
			return err
		}
		got, err := scanContentTemplate(tx.QueryRow(ctx, `INSERT INTO plugin_content_templates (owner_id, set_id, key, venue, target_kind, body,
				body_sha256, slots, step)
			VALUES ($1, $2, $3, $4, $5, $6, $7, $8::jsonb, $9) RETURNING `+contentTemplateCols,
			owner, cs.ID, t.Key, t.Venue, t.TargetKind, t.Body, t.BodySHA256, string(slots), t.Step))
		if err != nil {
			return err
		}
		cs.Templates = append(cs.Templates, got)
	}
	return nil
}

// ContentTemplateForFiling is template id as officer files a DM from it
// through plugin pluginName of owner: it must be a template of a set of THAT
// plugin and officer, owned by owner (ErrInvalid otherwise). Whether the DM
// will be approved is not decided here. Read as ctx's principal (the
// officer's owner); a template never changes (0214's trigger), so reading it
// before the filing's transaction is reading what the filing stores.
func (s *PGStore) ContentTemplateForFiling(ctx context.Context, owner int64, pluginName, officer string, id int64) (ContentTemplate, error) {
	t, err := scanContentTemplate(s.pool.QueryRow(ctx, `SELECT `+prefixed("t", contentTemplateCols)+`
		  FROM plugin_content_templates t JOIN plugin_content_sets s ON s.id = t.set_id JOIN plugins p ON p.id = s.plugin_id
		 WHERE t.id = $1 AND s.owner_id = $2 AND p.name = $3 AND s.officer = $4 AND p.revoked_at IS NULL`, id, owner, pluginName, officer))
	if errors.Is(err, pgx.ErrNoRows) {
		return ContentTemplate{}, invalid("template %d is not a template of a content set of plugin %s and officer %s", id, pluginName, officer)
	}
	return t, err
}

// OfficerTemplate is one template officer_content_due lists.
type OfficerTemplate struct {
	TemplateID int64                   `json:"template"`
	SetID      int64                   `json:"set_id"`
	Key        string                  `json:"key"`
	Plugin     string                  `json:"plugin"`
	Venue      string                  `json:"venue"`
	Kind       string                  `json:"target_kind"`
	Body       string                  `json:"body"`
	Slots      map[string]TemplateSlot `json:"slots"`
	Step       int                     `json:"step"`
	SetExpires time.Time               `json:"set_expires_at"`
	PerDay     int                     `json:"max_per_day_per_venue"`
}

// ApprovedTemplates is officer's unsuspended templates in its owner's
// approved, unexpired sets: the ones a DM may be filed from with a chance of
// approval with no click. Read as ctx's principal (the officer's owner).
func (s *PGStore) ApprovedTemplates(ctx context.Context, officer string, now time.Time) ([]OfficerTemplate, error) {
	return s.approvedTemplates(ctx, 0, officer, now)
}

// approvedTemplates is ApprovedTemplates, of owner's own sets only when
// owner > 0.
func (s *PGStore) approvedTemplates(ctx context.Context, owner int64, officer string, now time.Time) ([]OfficerTemplate, error) {
	sets, err := s.contentSets(ctx, owner, officer, []string{ContentSetApproved}, 200)
	if err != nil {
		return nil, err
	}
	names := map[int64]string{}
	out := []OfficerTemplate{}
	for _, cs := range sets {
		if !now.Before(cs.ExpiresAt) || len(cs.Templates) == 0 {
			continue
		}
		name, ok := names[cs.PluginID]
		if !ok {
			if err := s.pool.QueryRow(ctx, `SELECT name FROM plugins WHERE id = $1`, cs.PluginID).Scan(&name); err != nil {
				return nil, err
			}
			names[cs.PluginID] = name
		}
		for _, t := range cs.Templates {
			if t.SuspendedAt != nil {
				continue
			}
			out = append(out, OfficerTemplate{TemplateID: t.ID, SetID: cs.ID, Key: t.Key, Plugin: name, Venue: t.Venue, Kind: t.TargetKind,
				Body: t.Body, Slots: t.Slots, Step: t.Step, SetExpires: cs.ExpiresAt, PerDay: cs.MaxPerDayPerVenue})
		}
	}
	return out, nil
}

// templateUsesToday is how many drafts set setID's templates on venue have
// already approved with no click today (UTC, by the database's clock): the
// count TemplateAutoApprovalRefusal receives as usedToday, and the one an
// officer-relay key reads as a template's used_today. 🔴 ONE QUERY for both,
// so the number a relay sees is the number the cap is checked against.
func templateUsesToday(ctx context.Context, q rowQuerier, owner, setID int64, venue string) (int, error) {
	var used int
	err := q.QueryRow(ctx, `SELECT count(*) FROM plugin_content_template_uses u JOIN plugin_content_templates t ON t.id = u.template_id
		WHERE t.set_id = $1 AND t.venue = $2 AND t.owner_id = $3 AND (u.used_at AT TIME ZONE 'UTC')::date = (now() AT TIME ZONE 'UTC')::date`,
		setID, venue, owner).Scan(&used)
	return used, err
}

// RelayTemplate is one template as an officer-relay key reads it: exactly
// what officer_content_due lists (OfficerTemplate), and UsedToday, how many
// drafts its set's templates on its venue already approved today (UTC) —
// the cap PerDay is checked against (templateUsesToday).
type RelayTemplate struct {
	OfficerTemplate
	UsedToday int `json:"used_today"`
}

// ApprovedTemplatesWithUse is ApprovedTemplates of owner's OWN sets (an
// explicit owner predicate: row-level security also admits the sets of the
// reader's teams, and a team's officer may share the id) with each
// template's UsedToday. Read as ctx's principal (owner).
func (s *PGStore) ApprovedTemplatesWithUse(ctx context.Context, owner int64, officer string, now time.Time) ([]RelayTemplate, error) {
	if owner <= 0 {
		return nil, errors.New("plugins: ApprovedTemplatesWithUse needs its owner")
	}
	ts, err := s.approvedTemplates(ctx, owner, officer, now)
	if err != nil {
		return nil, err
	}
	type setVenue struct {
		set   int64
		venue string
	}
	used := map[setVenue]int{}
	out := make([]RelayTemplate, 0, len(ts))
	for _, t := range ts {
		k := setVenue{t.SetID, t.Venue}
		n, ok := used[k]
		if !ok {
			if n, err = templateUsesToday(ctx, s.pool, owner, t.SetID, t.Venue); err != nil {
				return nil, err
			}
			used[k] = n
		}
		out = append(out, RelayTemplate{OfficerTemplate: t, UsedToday: n})
	}
	return out, nil
}

// templateHistoryTx reads the person's history for a DM of step `step` of
// set setID (TemplateHistory), excluding draft self.
//
// 🔴 DMs ARE COUNTED PER RETRY CHAIN (coalesce(retry_of, id)): a use names
// its chain's root, and a failed root whose successor went out is ONE DM.
// A sent DM's dm_out event is recorded from its draft, so the drafts are the
// whole outbound record.
//
// 🔴 "ANSWERED" IS AN ENGAGEMENT OF KIND dm_in OF THE SAME PERSON (the
// officer_contacts row the draft's outreach guard resolved: owner, officer,
// venue and handle) whose `at` (the plugin's time, never after it was
// recorded) AND recorded_at are both after the step's DM went out
// (finished_at of the attempt that was sent): a late report of an older DM
// does not count, and neither does a public reply, a like or a follow.
func templateHistoryTx(ctx context.Context, tx pgx.Tx, setID int64, step int, contact, self int64) (TemplateHistory, error) {
	var h TemplateHistory
	if err := tx.QueryRow(ctx, `SELECT
		  count(DISTINCT coalesce(d.retry_of, d.id)),
		  count(DISTINCT coalesce(d.retry_of, d.id)) FILTER (WHERE EXISTS (SELECT 1 FROM plugin_content_template_uses u
		      WHERE u.draft_id = coalesce(d.retry_of, d.id) AND u.set_id = $3))
		FROM plugin_reply_drafts d
		WHERE d.contact_id = $1 AND d.target_kind = 'dm' AND coalesce(d.retry_of, d.id) <> $2
		  AND d.status IN ('approved', 'sent', 'unconfirmed')`, contact, self, setID).Scan(&h.PriorDMs, &h.ChainDMs); err != nil {
		return h, err
	}
	if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM plugin_content_template_uses
		WHERE set_id = $1 AND contact_id = $2 AND step = $3)`, setID, contact, step).Scan(&h.StepUsed); err != nil {
		return h, err
	}
	if step <= 1 {
		return h, nil
	}
	var sentAt *time.Time
	if err := tx.QueryRow(ctx, `SELECT max(d.finished_at) FROM plugin_content_template_uses u
		  JOIN plugin_reply_drafts d ON coalesce(d.retry_of, d.id) = u.draft_id
		 WHERE u.set_id = $1 AND u.contact_id = $2 AND u.step = $3 AND d.status = 'sent'`, setID, contact, step-1).Scan(&sentAt); err != nil {
		return h, err
	}
	if sentAt == nil {
		return h, nil
	}
	h.PrevSent = true
	err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM officer_contact_events
		WHERE contact_id = $1 AND kind = 'dm_in' AND at > $2 AND recorded_at > $2)`, contact, *sentAt).Scan(&h.AnsweredPrev)
	return h, err
}

// SuspendContentTemplate is the owner's switch for ONE template: suspend
// (true) or resume (false) it, while the rest of its set stays as it is. A
// suspended template approves nothing (TemplateAutoApprovalRefusal, and
// 0214's use guard). Suspending a suspended template, or resuming a live
// one, answers it unchanged. It is not part of the set's binding: no
// re-approval follows. A template of a rejected or suspended set is
// ErrContentState (its set approves nothing anyway).
func (s *PGStore) SuspendContentTemplate(ctx context.Context, id int64, suspend bool) (ContentTemplate, error) {
	var t ContentTemplate
	err := s.inTx(ctx, func(tx pgx.Tx) error {
		cur, err := scanContentTemplate(tx.QueryRow(ctx, `SELECT `+contentTemplateCols+` FROM plugin_content_templates WHERE id = $1 FOR UPDATE`, id))
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrNotFound
		}
		if err != nil {
			return err
		}
		t = cur
		var status string
		if err := tx.QueryRow(ctx, `SELECT status FROM plugin_content_sets WHERE id = $1`, cur.SetID).Scan(&status); err != nil {
			return err
		}
		if status != ContentSetPending && status != ContentSetApproved {
			return ErrContentState
		}
		if (cur.SuspendedAt != nil) == suspend {
			return nil
		}
		q, action := `UPDATE plugin_content_templates SET suspended_at = now() WHERE id = $1 RETURNING `+contentTemplateCols, "plugin.content_template.suspended"
		if !suspend {
			q, action = `UPDATE plugin_content_templates SET suspended_at = NULL WHERE id = $1 RETURNING `+contentTemplateCols, "plugin.content_template.resumed"
		}
		if t, err = scanContentTemplate(tx.QueryRow(ctx, q, id)); err != nil {
			return err
		}
		return audit(ctx, tx, action, ContentTemplateObject(id), map[string]any{"set_id": t.SetID, "key": t.Key})
	})
	return t, err
}

// autoApproveTemplateTx, inside CheckDraft's transaction (in its savepoint),
// approves outbound DM d with no click when it was filed from a template and
// EVERY rule of TemplateAutoApprovalRefusal holds, recording the use in the
// same transaction. It answers the draft as it now is and, when it was not
// approved, why ("" when it was).
//
// 🔴 THE SET'S ROW IS LOCKED FIRST: two drafts racing for one day's cap are
// serialised on it, so the count each reads is the other's committed one.
// The use's UNIQUE draft_id and 0214's use guard are the second guards.
func (s *PGStore) autoApproveTemplateTx(ctx context.Context, tx pgx.Tx, d Draft) (Draft, string, error) {
	var setID int64
	if err := tx.QueryRow(ctx, `SELECT set_id FROM plugin_content_templates WHERE id = $1`, *d.ContentTemplateID).Scan(&setID); err != nil {
		return d, "", err
	}
	cs, err := scanContentSet(tx.QueryRow(ctx, `SELECT `+contentSetCols+` FROM plugin_content_sets WHERE id = $1 FOR UPDATE`, setID))
	if err != nil {
		return d, "", err
	}
	t, err := scanContentTemplate(tx.QueryRow(ctx, `SELECT `+contentTemplateCols+` FROM plugin_content_templates WHERE id = $1`, *d.ContentTemplateID))
	if err != nil {
		return d, "", err
	}
	var vars map[string]string
	if err := json.Unmarshal(d.ContentTemplateVars, &vars); err != nil {
		return d, "the draft's template values could not be read", nil
	}
	used, err := templateUsesToday(ctx, tx, cs.OwnerID, cs.ID, t.Venue)
	if err != nil {
		return d, "", err
	}
	if d.ContactID == nil {
		return d, "the draft names no person", nil
	}
	h, err := templateHistoryTx(ctx, tx, cs.ID, t.Step, *d.ContactID, d.ID)
	if err != nil {
		return d, "", err
	}
	var now time.Time
	if err := tx.QueryRow(ctx, `SELECT now()`).Scan(&now); err != nil {
		return d, "", err
	}
	if why := TemplateAutoApprovalRefusal(cs, t, d, vars, now, used, h); why != "" {
		return d, why, nil
	}
	if _, err := tx.Exec(ctx, `INSERT INTO plugin_content_template_uses (owner_id, template_id, draft_id) VALUES ($1, $2, $3)`,
		d.OwnerID, t.ID, d.ID); err != nil {
		return d, "", err
	}
	approved, err := scanDraft(tx.QueryRow(ctx, `UPDATE plugin_reply_drafts SET status = 'approved', decided_at = now(), approved_at = now(),
		approved_body_sha256 = $2, approved_media_sha256 = $3
		WHERE id = $1 AND status = 'pending' RETURNING `+draftCols, d.ID, DraftBodySHA256(d.Body), d.MediaSHA256()))
	if err != nil {
		return d, "", err
	}
	if err := audit(ctx, tx, "plugin.draft.approved", DraftObject(d.ID), map[string]any{
		"message_id": 0, "decided_via": TemplateVia(cs.ID, t.Key), "content_set_id": cs.ID, "content_template_id": t.ID,
		"set_sha256": cs.SetSHA256}); err != nil {
		return d, "", err
	}
	if err := audit(ctx, tx, "plugin.content_template.used", ContentTemplateObject(t.ID), map[string]any{
		"set_id": cs.ID, "key": t.Key, "step": t.Step, "draft_id": d.ID, "contact_id": *d.ContactID}); err != nil {
		return d, "", err
	}
	approved.ContentApproved = true
	return approved, "", nil
}
