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
	CreatedAt  time.Time               `json:"created_at"`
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
// key, venue, kind, body_sha256, slots_sha256.
func templateLines(ts []ContentTemplate) []string {
	if len(ts) == 0 {
		return nil
	}
	sorted := append([]ContentTemplate(nil), ts...)
	sort.Slice(sorted, func(i, j int) bool { return sorted[i].Key < sorted[j].Key })
	lines := []string{"templates"}
	for _, t := range sorted {
		lines = append(lines, strings.Join([]string{t.Key, t.Venue, t.TargetKind, t.BodySHA256, SlotsSHA256(t.Slots)}, "\t"))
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

// TemplateAutoApprovalRefusal is why outbound DM d, filed from template t of
// set cs, may NOT be approved with no click at now — "" when every rule
// holds. usedToday is how many drafts cs's templates on t's venue already
// approved today (UTC); priorDMs is how many DMs the owner already sent, or
// has approved or in flight, to d's person besides d. THE RULES, in the order
// they are checked:
//
//  1. its plugin checked it sendable, and it is still pending;
//  2. the set is approved (not pending, rejected or suspended) and not
//     expired;
//  3. the draft was filed from this template, by the set's officer, through
//     the set's plugin, on the template's venue, as a dm, naming no project;
//  4. its body is exactly the template rendered with its stored values, and
//     each value still passes its slot's rule;
//  5. it is the person's FIRST DM (the opening stage);
//  6. the set's per-venue daily cap is not reached.
func TemplateAutoApprovalRefusal(cs ContentSet, t ContentTemplate, d Draft, vars map[string]string, now time.Time, usedToday, priorDMs int) string {
	switch {
	case d.Status != DraftPending || d.CheckState != CheckSendable:
		return "the draft is not pending with its plugin's check passed"
	case cs.Status != ContentSetApproved:
		return "content set " + strconv.FormatInt(cs.ID, 10) + " is " + cs.Status + ", not approved"
	case !now.Before(cs.ExpiresAt):
		return "content set " + strconv.FormatInt(cs.ID, 10) + " expired " + cs.ExpiresAt.UTC().Format(time.RFC3339)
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
	case priorDMs > 0:
		return "the conversation is past its opening: this person already has " + strconv.Itoa(priorDMs) + " DM(s) from you, so a reply is yours to approve"
	case usedToday >= cs.MaxPerDayPerVenue:
		return fmt.Sprintf("the set's cap of %d a day on %s is reached", cs.MaxPerDayPerVenue, t.Venue)
	}
	return ""
}

// --- the store -------------------------------------------------------------------

const contentTemplateCols = `id, owner_id, set_id, key, venue, target_kind, body, body_sha256, slots, created_at`

func scanContentTemplate(row pgx.Row) (ContentTemplate, error) {
	var t ContentTemplate
	var slots []byte
	err := row.Scan(&t.ID, &t.OwnerID, &t.SetID, &t.Key, &t.Venue, &t.TargetKind, &t.Body, &t.BodySHA256, &slots, &t.CreatedAt)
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
		out = append(out, ContentTemplate{Key: nt.Key, Venue: nt.Venue, TargetKind: nt.TargetKind, Body: body,
			BodySHA256: DraftBodySHA256(body), Slots: slots})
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
				body_sha256, slots)
			VALUES ($1, $2, $3, $4, $5, $6, $7, $8::jsonb) RETURNING `+contentTemplateCols,
			owner, cs.ID, t.Key, t.Venue, t.TargetKind, t.Body, t.BodySHA256, string(slots)))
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
	SetExpires time.Time               `json:"set_expires_at"`
	PerDay     int                     `json:"max_per_day_per_venue"`
}

// ApprovedTemplates is officer's templates in its owner's approved,
// unexpired sets: the ones a DM may be filed from with a chance of approval
// with no click. Read as ctx's principal (the officer's owner).
func (s *PGStore) ApprovedTemplates(ctx context.Context, officer string, now time.Time) ([]OfficerTemplate, error) {
	sets, err := s.ContentSets(ctx, officer, []string{ContentSetApproved}, 200)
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
			out = append(out, OfficerTemplate{TemplateID: t.ID, SetID: cs.ID, Key: t.Key, Plugin: name, Venue: t.Venue, Kind: t.TargetKind,
				Body: t.Body, Slots: t.Slots, SetExpires: cs.ExpiresAt, PerDay: cs.MaxPerDayPerVenue})
		}
	}
	return out, nil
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
	var used int
	if err := tx.QueryRow(ctx, `SELECT count(*) FROM plugin_content_template_uses u JOIN plugin_content_templates t ON t.id = u.template_id
		WHERE t.set_id = $1 AND t.venue = $2 AND (u.used_at AT TIME ZONE 'UTC')::date = (now() AT TIME ZONE 'UTC')::date`,
		cs.ID, t.Venue).Scan(&used); err != nil {
		return d, "", err
	}
	// The person's earlier DMs: every other DM draft to them that was
	// approved, is in flight or went out (unconfirmed counts: it may have).
	// A sent DM's dm_out event is recorded from its draft, so the drafts are
	// the whole record.
	prior := 0
	if d.ContactID != nil {
		if err := tx.QueryRow(ctx, `SELECT count(*) FROM plugin_reply_drafts
			WHERE contact_id = $1 AND target_kind = 'dm' AND id <> $2 AND status IN ('approved', 'sent', 'unconfirmed')`,
			*d.ContactID, d.ID).Scan(&prior); err != nil {
			return d, "", err
		}
	} else {
		return d, "the draft names no person", nil
	}
	var now time.Time
	if err := tx.QueryRow(ctx, `SELECT now()`).Scan(&now); err != nil {
		return d, "", err
	}
	if why := TemplateAutoApprovalRefusal(cs, t, d, vars, now, used, prior); why != "" {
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
		"set_id": cs.ID, "key": t.Key, "draft_id": d.ID, "contact_id": *d.ContactID}); err != nil {
		return d, "", err
	}
	approved.ContentApproved = true
	return approved, "", nil
}
