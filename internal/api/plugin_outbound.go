package api

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/ZacxDev/muster/internal/agents"
	"github.com/ZacxDev/muster/internal/attention"
	"github.com/ZacxDev/muster/internal/connectors"
	"github.com/ZacxDev/muster/internal/officers"
	"github.com/ZacxDev/muster/internal/officers/builtin"
	"github.com/ZacxDev/muster/internal/plugins"
	"github.com/ZacxDev/muster/internal/ui"
	"github.com/ZacxDev/muster/internal/uploads"
)

// A PLUGIN BOUND TO AN OFFICER, MUSTER'S HALF (internal/plugins outbound.go
// holds the rules; docs/plugins.md "A plugin bound to an officer"):
//
//   - the binding (deliver_to): the /plugins card's form, the admin REST door
//     and `muster plugins deliver-to`, all one store call (SetDeliverTo);
//   - the media upload at the pre-approval check, into the object store;
//   - the owner's view of each medium on the Reply drafts card;
//   - officer_post_draft, a builtin officer's tool;
//   - what a result means for the officer's item.

// officerPluginLink is plugins.OfficerLink over the builtin officer store;
// now is the officer runtime's clock (the one leases are written by).
type officerPluginLink struct {
	store *builtin.Store
	now   func() time.Time
}

var _ plugins.OfficerLink = officerPluginLink{}

// clock is the link's clock: the officer runtime's (linkPluginsToOfficers),
// or time.Now when none was given.
func (l officerPluginLink) clock() time.Time {
	if l.now != nil {
		return l.now()
	}
	return time.Now()
}

func (l officerPluginLink) Defined(ctx context.Context, owner int64, officer string) (bool, error) {
	return l.store.Defined(ctx, owner, officer)
}

func (l officerPluginLink) ShadowTx(ctx context.Context, tx pgx.Tx, owner int64, officer string) (bool, error) {
	return l.store.ShadowTx(ctx, tx, owner, officer)
}

func (l officerPluginLink) EnqueueTx(ctx context.Context, tx pgx.Tx, owner int64, it plugins.OfficerItem) (int64, error) {
	id, err := l.store.EnqueueTx(ctx, tx, owner, builtin.NewItem{Officer: it.Officer, Kind: it.Kind, SubjectKey: it.SubjectKey,
		Payload: it.Payload}, l.clock())
	if errors.Is(err, builtin.ErrNotFound) {
		return 0, plugins.ErrOfficerUnavailable
	}
	return id, err
}

func (l officerPluginLink) WaitOnDraftTx(ctx context.Context, tx pgx.Tx, owner int64, officer string, item int64, instance string) error {
	err := l.store.WaitOnDraftTx(ctx, tx, owner, officer, item, instance, l.now())
	if errors.Is(err, builtin.ErrNotHeld) {
		return plugins.ErrItemNotHeld
	}
	return err
}

// OutreachTx implements plugins.OfficerLink: THE outreach gate
// (builtin.OutreachGuardTx), inside the filing's transaction. A refusal is
// returned as the *builtin.OutreachRefusal it is (officerPostDraft words it).
func (l officerPluginLink) OutreachTx(ctx context.Context, tx pgx.Tx, owner int64, o plugins.Outreach) (plugins.OutreachResolved, error) {
	c, err := l.store.OutreachGuardTx(ctx, tx, owner, builtin.Outreach{Officer: o.Officer, Venue: o.Venue, Kind: o.Kind, Handle: o.Handle,
		TargetRef: o.TargetRef, BecauseRef: o.BecauseRef}, l.now())
	if errors.Is(err, builtin.ErrInvalid) {
		return plugins.OutreachResolved{}, fmt.Errorf("%w: %s", plugins.ErrInvalid, strings.TrimPrefix(err.Error(), builtin.ErrInvalid.Error()+": "))
	}
	if err != nil || c.ID == 0 {
		return plugins.OutreachResolved{}, err
	}
	id := c.ID
	return plugins.OutreachResolved{Contact: &id, Handle: c.Handle}, nil
}

// ContactBlockedTx implements plugins.OfficerLink.
func (l officerPluginLink) ContactBlockedTx(ctx context.Context, tx pgx.Tx, owner, contact int64) (string, error) {
	return l.store.ContactBlockedTx(ctx, tx, owner, contact)
}

// OutreachSentTx implements plugins.OfficerLink: outreach draft d reached its
// person (its result's transaction).
func (l officerPluginLink) OutreachSentTx(ctx context.Context, tx pgx.Tx, d plugins.Draft) error {
	if d.ContactID == nil {
		return nil
	}
	ref := d.ExternalRef
	if ref == "" {
		ref = d.Target().Ref
	}
	return l.store.OutreachSentTx(ctx, tx, d.OwnerID, *d.ContactID, d.ID, d.Target().Kind, ref, l.now())
}

// linkPluginsToOfficers wires the plugin store to the builtin officer store
// (EnableOfficerStore): a plugin can then be bound to an officer.
func (s *Server) linkPluginsToOfficers(store *builtin.Store) {
	if ps, ok := s.ext.Plugins.(*plugins.PGStore); ok && store != nil {
		ps.WithOfficerLink(officerPluginLink{store: store, now: func() time.Time {
			if s.officerRT != nil {
				return s.officerRT.clock()
			}
			return time.Now()
		}})
		// A retry chain (an officer's outbound draft, plugin_draft_retry.go)
		// that the sweep ended unsent at its expiry: its owner is told once.
		ps.WithRetryEnded(s.retryEndedBySweep)
	}
}

// --- the binding ----------------------------------------------------------------

// pluginDeliverToAPIPath is the admin REST door's route.
const pluginDeliverToAPIPath = "/api/plugins/{id}/deliver-to"

// setDeliverTo is the one binding change every door makes: 200 with the
// plugin, or the refusal's status and sentence.
func (s *Server) setDeliverTo(ctx context.Context, id int64, deliverTo string) (plugins.Plugin, int, string) {
	p, changed, err := s.ext.Plugins.SetDeliverTo(ctx, id, strings.TrimSpace(deliverTo))
	switch {
	case err == nil:
		if changed {
			s.logger.Printf("plugins: plugin %d deliver_to is now %q", id, deliverTo)
		}
		return p, http.StatusOK, ""
	case errors.Is(err, plugins.ErrNotFound):
		return p, http.StatusNotFound, "No such live plugin."
	case errors.Is(err, plugins.ErrOfficerUnavailable):
		return p, http.StatusBadRequest, "That officer is not defined in the built-in store for this plugin's owner " +
			"(muster officer def put), or the built-in store is off (MUSTER_OFFICERS unset)."
	case errors.Is(err, plugins.ErrInvalid):
		return p, http.StatusBadRequest, strings.TrimPrefix(err.Error(), plugins.ErrInvalid.Error()+": ")
	}
	s.logger.Printf("plugins: plugin %d deliver_to: %v", id, err)
	return p, http.StatusInternalServerError, "The binding could not be changed."
}

// handlePluginDeliverToForm is POST /plugins/{id}/deliver-to {deliver_to}:
// the /plugins card's form (revoke's gate). It answers the page again.
func (s *Server) handlePluginDeliverToForm(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil || id <= 0 {
		s.renderPluginsPage(w, r, http.StatusNotFound, "", "No such live plugin.")
		return
	}
	if _, code, why := s.setDeliverTo(r.Context(), id, r.FormValue("deliver_to")); code != http.StatusOK {
		s.renderPluginsPage(w, r, code, "", why)
		return
	}
	http.Redirect(w, r, pluginsPath, http.StatusSeeOther)
}

// handlePluginDeliverToAPI is PUT /api/plugins/{id}/deliver-to
// {"deliver_to": "officer:<id>" | ""}: `muster plugins deliver-to`, behind
// the hook tier, acting as the caller.
func (s *Server) handlePluginDeliverToAPI(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil || id <= 0 {
		s.writeJSON(w, http.StatusNotFound, map[string]any{"error": "no such plugin"})
		return
	}
	var in struct {
		DeliverTo *string `json:"deliver_to"`
	}
	dec := json.NewDecoder(io.LimitReader(r.Body, 4096))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&in); err != nil || in.DeliverTo == nil {
		s.writeJSON(w, http.StatusBadRequest, map[string]any{"error": `the body is {"deliver_to": "officer:<id>" or ""}`})
		return
	}
	p, code, why := s.setDeliverTo(r.Context(), id, *in.DeliverTo)
	if code != http.StatusOK {
		s.writeJSON(w, code, map[string]any{"error": why})
		return
	}
	s.writeJSON(w, http.StatusOK, map[string]any{"plugin_id": p.ID, "plugin_name": p.Name, "deliver_to": p.DeliverTo})
}

// --- the media upload -------------------------------------------------------------

// MediaSHA256Header is the upload's declared SHA-256.
const MediaSHA256Header = "X-Content-SHA256"

// handlePluginDraftMedia is POST /plugin/v1/drafts/{id}/media?ref=<ref>
// (CapDraftChecks): one ref's bytes for an outbound draft awaiting its check,
// the raw body typed by Content-Type and hashed by X-Content-SHA256. muster
// sniffs and hashes the bytes itself and refuses any disagreement; it writes
// them to the object store under a random key, then records them (the store
// refuses a second, different upload for a ref, and the object is removed).
func (s *Server) handlePluginDraftMedia(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil || id <= 0 {
		s.writeJSON(w, http.StatusNotFound, map[string]any{"error": "no such outbound draft of this plugin's"})
		return
	}
	if s.ext.Uploads == nil || s.ext.Uploads.Objects == nil {
		s.writeJSON(w, http.StatusServiceUnavailable, map[string]any{"error": "this server has no object store (MUSTER_UPLOAD_* unset), so it cannot take media"})
		return
	}
	ref := r.URL.Query().Get("ref")
	ctype := strings.TrimSpace(strings.ToLower(strings.Split(r.Header.Get("Content-Type"), ";")[0]))
	want := strings.TrimSpace(r.Header.Get(MediaSHA256Header))
	max, ok := plugins.MediaTypes[ctype]
	switch {
	case !plugins.ValidMediaRef(ref):
		s.writeJSON(w, http.StatusBadRequest, map[string]any{"error": "ref is the draft's media ref, <angle>/<id>"})
		return
	case !ok:
		s.writeJSON(w, http.StatusBadRequest, map[string]any{"error": "Content-Type is image/png, image/jpeg, image/webp or video/mp4"})
		return
	case !bodySHA256Shape.MatchString(want):
		s.writeJSON(w, http.StatusBadRequest, map[string]any{"error": MediaSHA256Header + " is the body's SHA-256, 64 lower-case hex digits"})
		return
	}
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, max+1))
	var tooBig *http.MaxBytesError
	if errors.As(err, &tooBig) || int64(len(body)) > max {
		s.writeJSON(w, http.StatusRequestEntityTooLarge, map[string]any{"error": fmt.Sprintf("a %s medium is at most %d bytes", ctype, max)})
		return
	}
	if err != nil {
		s.writeJSON(w, http.StatusBadRequest, map[string]any{"error": "the body did not arrive whole"})
		return
	}
	sum := sha256.Sum256(body)
	switch got := hex.EncodeToString(sum[:]); {
	case len(body) == 0:
		s.writeJSON(w, http.StatusBadRequest, map[string]any{"error": "the body is empty"})
		return
	case got != want:
		s.writeJSON(w, http.StatusBadRequest, map[string]any{"error": "the body's SHA-256 is " + got + ", not the " + MediaSHA256Header + " sent"})
		return
	case uploads.Sniff(body) != ctype:
		s.writeJSON(w, http.StatusBadRequest, map[string]any{"error": "the bytes are " + uploads.Sniff(body) + ", not the Content-Type sent"})
		return
	}
	p := pluginFromContext(r.Context())
	// A task media ref (officer_task_media.go): the bytes must be the task's
	// file's own, by SHA-256 — never other bytes under its ref.
	if why := s.taskMediaUploadRefusal(r.Context(), p.ID, id, ref, want); why != "" {
		s.writeJSON(w, http.StatusConflict, map[string]any{"error": why})
		return
	}
	key, err := mediaObjectKey(id)
	if err != nil {
		s.writeJSON(w, http.StatusInternalServerError, map[string]any{"error": "the medium could not be stored"})
		return
	}
	if err := s.ext.Uploads.Objects.Put(r.Context(), key, bytes.NewReader(body), int64(len(body)), ctype); err != nil {
		s.logger.Printf("plugins: plugin %d draft %d media %s: object store: %v", p.ID, id, ref, err)
		s.writeJSON(w, http.StatusBadGateway, map[string]any{"error": "the object store did not take the medium"})
		return
	}
	width, height, _ := plugins.ImageSize(body) // 0, 0 for a video or a WebP: only a venue that needs them refuses
	var duration time.Duration
	if ctype == "video/mp4" {
		width, height, duration, _ = plugins.VideoInfo(body) // 0s when unreadable: only a venue that needs them refuses
	}
	m, fresh, err := s.ext.Plugins.UploadDraftMedia(r.Context(), p.ID, id, plugins.DraftMedia{Ref: ref, SHA256: want,
		ContentType: ctype, Size: int64(len(body)), Key: key, Width: width, Height: height, Duration: duration})
	if err != nil || !fresh {
		// not recorded (refused, or these bytes were already stored): the new
		// object is nobody's
		if derr := s.ext.Uploads.Objects.Delete(context.WithoutCancel(r.Context()), key); derr != nil {
			s.logger.Printf("plugins: draft %d media %s: remove the unrecorded object: %v", id, ref, derr)
		}
	}
	switch {
	case err == nil:
		code := http.StatusOK
		if fresh {
			code = http.StatusCreated
		}
		s.draftStatusMoved(messagesOwner(p), id)
		s.writeJSON(w, code, map[string]any{"draft_id": id, "ref": m.Ref, "sha256": m.SHA256, "content_type": m.ContentType, "size": m.Size})
	case errors.Is(err, plugins.ErrInvalid):
		s.writeJSON(w, http.StatusBadRequest, map[string]any{"error": strings.TrimPrefix(err.Error(), plugins.ErrInvalid.Error()+": ")})
	case errors.Is(err, plugins.ErrNotFound):
		s.writeJSON(w, http.StatusNotFound, map[string]any{"error": "no such outbound draft of this plugin's"})
	case errors.Is(err, plugins.ErrMediaConflict):
		s.writeJSON(w, http.StatusConflict, map[string]any{"error": "other bytes are already stored for this ref; a ref's bytes are fixed once uploaded"})
	case errors.Is(err, plugins.ErrDraftState):
		s.writeJSON(w, http.StatusConflict, map[string]any{"error": "the draft is not awaiting its check, so its media are fixed"})
	default:
		s.logger.Printf("plugins: plugin %d draft %d media %s: %v", p.ID, id, ref, err)
		s.writeJSON(w, http.StatusInternalServerError, map[string]any{"error": "the medium could not be recorded"})
	}
}

// mediaObjectKey is a fresh object key for one of draft id's media: the
// fixed prefix, the draft's number and a random id — nothing a plugin sent.
func mediaObjectKey(id int64) (string, error) {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", err
	}
	return plugins.MediaKeyPrefix + strconv.FormatInt(id, 10) + "/" + base64.RawURLEncoding.EncodeToString(b[:]), nil
}

// handleDraftMediaServe is GET /plugins/drafts/{id}/media/{n}: the owner's
// view of an outbound draft's n-th medium (0-based, the refs' order) on its
// card. Row-level security decides whose; the bytes are served inert
// (uploads.SetServeHeaders) with range support, so a video plays and seeks.
func (s *Server) handleDraftMediaServe(w http.ResponseWriter, r *http.Request) {
	id, err1 := strconv.ParseInt(r.PathValue("id"), 10, 64)
	n, err2 := strconv.Atoi(r.PathValue("n"))
	if err1 != nil || err2 != nil || id <= 0 || n < 0 || s.ext.Uploads == nil || s.ext.Uploads.Objects == nil {
		http.NotFound(w, r)
		return
	}
	c, err := s.ext.Plugins.DraftCard(r.Context(), id)
	if err != nil || !c.Draft.IsOutbound() || n >= len(c.Draft.MediaRefs) {
		http.NotFound(w, r)
		return
	}
	m, ok := c.Draft.MediaFor(c.Draft.MediaRefs[n])
	if !ok {
		http.NotFound(w, r)
		return
	}
	body, _, err := s.ext.Uploads.Objects.Get(r.Context(), m.Key)
	if err != nil {
		s.logger.Printf("plugins: draft %d medium %d: %v", id, n, err)
		http.Error(w, "the medium could not be read right now", http.StatusBadGateway)
		return
	}
	defer body.Close()
	data, err := io.ReadAll(io.LimitReader(body, plugins.MaxVideoBytes+1))
	if err != nil {
		http.Error(w, "the medium could not be read right now", http.StatusBadGateway)
		return
	}
	uploads.SetServeHeaders(w.Header(), m.ContentType, m.Ref, -1)
	http.ServeContent(w, r, "", time.Time{}, bytes.NewReader(data))
}

// draftMediaLink is the card's link to an outbound draft's n-th medium.
func draftMediaLink(id int64, n int) string {
	return pluginsPath + "/drafts/" + strconv.FormatInt(id, 10) + "/media/" + strconv.Itoa(n)
}

// --- the card ---------------------------------------------------------------------

// outboundApproveFields are the approve form's hidden fields for an outbound
// draft: the body's and media's SHA-256 values the card showed, which the
// approval binds (plugins.DraftDecision).
func outboundApproveFields(d plugins.Draft) string {
	return `<input type="hidden" name="body_sha256" value="` + plugins.DraftBodySHA256(d.Body) + `">` +
		`<input type="hidden" name="media_sha256" value="` + html.EscapeString(strings.Join(d.MediaSHA256(), ",")) + `">`
}

// formMediaSHA256 is the approve form's media_sha256: nil when the field is
// absent, else its comma-separated values ([] for "").
func formMediaSHA256(r *http.Request) []string {
	if _, ok := r.PostForm["media_sha256"]; !ok {
		return nil
	}
	v := strings.TrimSpace(r.PostForm.Get("media_sha256"))
	if v == "" {
		return []string{}
	}
	return strings.Split(v, ",")
}

// --- officer_post_draft -------------------------------------------------------------

// postDraftToolDef is officer_post_draft's definition.
func postDraftToolDef() agents.ToolDef {
	return agents.ToolDef{Type: "function", Name: officers.ToolPostDraft,
		Description: "Ask to post something outside — a new post, a reply on an upstream thread, a DM to a person, a follow of a person, or a like — through the plugin bound to your officer. " +
			"NOTHING IS SENT by this call: it files a draft. The plugin checks it and uploads the media, your owner reads the exact text and sees every image and video, " +
			"and only an approval lets the plugin post exactly that, once. Write the body exactly as it should appear. " +
			"Public links are allowed, and a link to one of your officer's standing-read repositories (github.com/<owner>/<repo>) may name the project; " +
			"anywhere else the deployment's own names are refused, as are internal host names, IP addresses and secrets. " +
			"Give item_id when the draft is for an item you hold: the item then WAITS ON THE DRAFT and leaves your hands (no holder), so do not complete or release it. " +
			"muster completes it with the post's reference once it is posted; if the plugin refuses the draft, your owner rejects it, or it expires, muster closes it and " +
			"queues a draft.refused item saying why (your owner's reason, the plugin's, or muster's), which is where you redraft: " +
			"its refused_draft quotes the exact body you filed and the payload of the item it was for, so redraft from it with officer_post_draft and that item's id. " +
			"If the plugin took it and never reported a result, it may have been posted: muster escalates the item to your owner and you must not redraft it. " +
			"OUTREACH (dm, follow, like, and a reply to a person's recorded engagement) reaches a PERSON and is refused unless: they are not on the do-not-contact list " +
			"and not marked a bot or hostile; a dm, follow or like cites because_ref — the ref of a recorded engagement OF THAT PERSON that motivates it (never a like; " +
			"a dm answers something they said; a follow may answer their follow); no other outreach to them is still out; they engaged since you last reached them; and, " +
			"inside the cooldown, it answers an engagement newer than your last outreach. A dm is approved on its exact text. A follow or a like has NO body: give a " +
			"one-line reason instead; it goes on your owner's outreach batch card for the day, where they tick what goes out. " +
			"A REPLY SHOWS WHAT IT ANSWERS: with a reply, pass context — the parent post or message exactly as you read it upstream " +
			"(an X status or a Reddit comment from your relay's read: its author, its whole text, when it was written and its URL) — " +
			"so your owner sees what you are replying to above your draft. muster fetches nothing: a reply filed without context " +
			"reaches your owner with a card saying the post it answers was not provided.",
		Parameters: objSchema(map[string]any{
			"plugin": strProp("The name of the plugin bound to your officer."),
			"venue":  strProp("Where it goes, as the plugin names it: 1-64 lower-case letters, digits, '.', '_' and '-'."),
			"target": objSchema(map[string]any{
				"kind": map[string]any{"type": "string", "enum": plugins.TargetKinds},
				"ref": strProp("For a reply: the upstream reference of what it answers (an item's thread). For a like: what to like. Omit for a post, a dm and a follow. " +
					"Send an X id as a JSON string (\"ref\": \"2122495152350453825\"): a number above 2^53-1 is refused, since your client may have rounded it."),
				"handle": strProp("For a dm or a follow: the person's handle (as their engagement item names it). Omit otherwise."),
			}, "kind"),
			"body": strProp("The exact text to post or send, at most 16 KiB. Required for a post, a reply and a dm; omit for a follow and a like. " +
				fmt.Sprintf("On venue %s each post is at most %d characters as X counts them (a link %d, CJK and emoji 2): a reply is one post; a post becomes a thread "+
					"at each line that is exactly %s (at most %d parts, none empty, media[i] on part i+1). A reddit reply carries no media. "+
					"On venue %s a post is a caption of at most %d characters with at most %d hashtags and 1-%d JPEG images (4:5 to 1.91:1). "+
					"On venue %s a post carries up to %d JPEG or PNG images. ",
					plugins.VenueX, plugins.XMaxWeight, plugins.XURLWeight, plugins.XThreadSeparator, plugins.XMaxThreadParts,
					plugins.VenueInstagram, plugins.InstagramMaxCaption, plugins.InstagramMaxHashtags, plugins.MaxMediaRefsWidest,
					plugins.VenueFacebook, plugins.MaxMediaRefsWidest) +
				"A body that breaks its venue's rules is refused when filed, naming the part."),
			"because_ref": strProp("For a dm, a follow and a like (optional for a reply): the ref of the person's recorded engagement that motivates it. " +
				"Send an X id as a JSON string (\"because_ref\": \"2122495152350453825\"): a number above 2^53-1 is refused, since your client may have rounded it."),
			"contact": strProp("For a like or a reply whose target is not one of the person's recorded engagements: the person's handle."),
			"reason":  strProp("Your one-line reason (at most 200 characters): required for a follow and a like, shown on your owner's outreach batch."),
			"media": map[string]any{"type": "array", "items": map[string]any{"type": "string"}, "maxItems": plugins.MaxMediaRefsWidest,
				"description": fmt.Sprintf("Optional: media refs as <angle>/<id>, which the plugin resolves on its machine — or, for an image or video attached to a task YOU filed, task-<task id>/<attachment id> (its task.done item lists them), which muster serves to the plugin. At most %d (%d on venues %s and %s).",
					plugins.MaxMediaRefs, plugins.MaxMediaRefsWidest, plugins.VenueInstagram, plugins.VenueFacebook)},
			"item_id": strProp("Optional: the id of an item you hold that this draft is for."),
			"content_entry": intProp("Optional, a post only: the content_entry officer_content_due listed, when this post IS that entry "+
				"(its body exactly as listed). It is then approved with no click if every rule of its owner-approved set holds.", 1, 1<<53),
			"template": objSchema(map[string]any{
				"id": intProp("The template's id (template), as officer_content_due lists it.", 1, 1<<53),
				"vars": map[string]any{"type": "object", "additionalProperties": map[string]any{"type": "string"},
					"description": "A value for EVERY slot of the template, by slot name. A max_len slot takes plain text of at most that many characters: " +
						"letters, digits, single spaces and ' . , - & ! ? only (no link, handle, hashtag or other symbol); a one_of slot takes exactly one of its values."},
			}, "id", "vars"),
			"project": strProp("Optional: the project this draft belongs to, as your plugin names it — 1-64 lower-case letters, digits and '-', " +
				"starting with a letter or digit (\"example-launch\"). The plugin is told it with the draft; anything else is refused. Omit it for none."),
			"context": replyContextSchema(map[string]any{
				"author": strProp(fmt.Sprintf("Who wrote it, as the venue names them (\"@ada\", \"u/ada\"), at most %d characters.", plugins.MaxReplyContextAuthorRunes)),
				"text": strProp(fmt.Sprintf("Its WHOLE text, exactly as you read it, at most %d bytes. It is shown to your owner as the outside party's words, "+
					"never as yours.", plugins.MaxReplyContextTextBytes)),
				"written_at": strProp("When it was written, RFC 3339 (\"2026-11-22T14:05:00Z\"), as the read gave it."),
				"url":        strProp("Its absolute http(s) URL upstream (the status or comment link), as the read gave it."),
			}, "text"),
		}, "plugin", "venue", "target")}
}

// replyContextSchema is officer_post_draft's `context` property over props:
// an object, text required, described.
func replyContextSchema(props map[string]any, required ...string) map[string]any {
	sc := objSchema(props, required...)
	sc["description"] = "For a reply (optional; refused on any other kind): the post or message it answers, as you read it upstream. " +
		"Your owner's card shows it above your draft as the outside party's words."
	return sc
}

// officerOutboundGranted reports whether builtin officer o's type grants
// outbound_drafts (read now, as its owner): THE gate on officer_post_draft
// beside officers.ToolOffered, for the listing and the dispatch.
func (s *Server) officerOutboundGranted(ctx context.Context, o officers.Officer) bool {
	if s.officerStore == nil || !o.IsBuiltin() || s.ext.Plugins == nil {
		return false
	}
	ok, err := s.officerStore.TypeGrants(s.officerPrincipal(ctx, o.Owner), o.Owner, o.ID, builtin.CapOutboundDrafts)
	if err != nil {
		s.logger.Printf("officers: %s: read its type's outbound_drafts grant: %v", o.ID, err)
		return false
	}
	return ok
}

// officerPublicLinks are the links officer o's outbound drafts may carry even
// when they spell one of the deployment's own names (textscreen.StripPublicLinks):
// `github.com/<owner>/<repo>` for each of its standing-read repositories —
// the repositories the deployment itself declares public
// (officers.Officer.StandingReadRepos, THE rule for that).
func officerPublicLinks(o officers.Officer) []string {
	var out []string
	for _, r := range o.StandingReadRepos() {
		out = append(out, connectors.GitHubGitHost+"/"+r)
	}
	return out
}

// officerPostDraft is officer_post_draft for instance a of officer o.
func (s *Server) officerPostDraft(ctx context.Context, a agents.Agent, o officers.Officer, c officers.Backend, arguments string) string {
	if !s.officerOutboundGranted(ctx, o) {
		return toolErr("%s is not one of officer %s's tools: its type does not grant %s", officers.ToolPostDraft, o.ID, builtin.CapOutboundDrafts)
	}
	var in struct {
		Plugin string                 `json:"plugin"`
		Venue  string                 `json:"venue"`
		Target plugins.OutboundTarget `json:"target"`
		Body   string                 `json:"body"`
		Media  []string               `json:"media"`
		ItemID officers.ItemID        `json:"item_id"`
		// outreach (plugins outreach.go). A string, or a small whole JSON
		// number (plugins.DecodeRef), as target.ref is.
		BecauseRef json.RawMessage `json:"because_ref"`
		Contact    string          `json:"contact"`
		Reason     string          `json:"reason"`
		// A reply's context (plugins reply_context.go): what it answers.
		Context json.RawMessage `json:"context"`
		// The content entry a post is filed for (content_sets.go).
		ContentEntry int64 `json:"content_entry"`
		// The content template a dm is filed from (content_templates.go).
		Template *plugins.TemplateUse `json:"template"`
		// The project the draft belongs to (plugins NewOutbound.Project).
		Project string `json:"project"`
	}
	if err := json.Unmarshal([]byte(orEmptyJSON(arguments)), &in); err != nil {
		return toolErr("arguments are {plugin, venue, target: {kind, ref?, handle?}, body?, media?, item_id?, because_ref?, contact?, reason?, context?, content_entry?, template?, project?}: %v", err)
	}
	becauseRef, err := plugins.DecodeRef("because_ref", in.BecauseRef)
	if err != nil {
		return toolErr("%v", err)
	}
	replyContext, err := plugins.DecodeReplyContext(in.Context)
	if err != nil {
		return toolErr("%s", strings.TrimPrefix(err.Error(), plugins.ErrInvalid.Error()+": "))
	}
	// A task's file named as a medium (task-<task>/<attachment>) must be an
	// image or video on a task THIS officer filed (officer_task_media.go).
	if why := s.officerTaskMediaRefusal(s.officerPrincipal(ctx, o.Owner), o, in.Media); why != "" {
		return toolErr("%s", why)
	}
	n := plugins.NewOutbound{Officer: o.ID, Plugin: in.Plugin, Venue: in.Venue, Target: in.Target, Body: in.Body, Media: in.Media,
		PublicLinks: officerPublicLinks(o), BecauseRef: becauseRef, Contact: in.Contact, Reason: in.Reason, Context: replyContext,
		ContentEntry: in.ContentEntry, Template: in.Template, Project: in.Project}
	if named := strings.TrimSpace(string(in.ItemID)); named != "" {
		// Whether this instance holds it is decided in the filing's
		// transaction, under the item's row lock (plugins.FileOutbound).
		item, err := strconv.ParseInt(named, 10, 64)
		if err != nil || item <= 0 {
			return toolErr("you hold no live claim on item %s: claim it first, or leave item_id out", named)
		}
		n.ItemID = &item
	}
	d, err := s.ext.Plugins.FileOutbound(s.officerPrincipal(ctx, o.Owner), a.ID, o.Owner, a.Name, n)
	var refusal *builtin.OutreachRefusal
	switch {
	case err == nil:
	case errors.As(err, &refusal):
		// 🔴 AN OUTREACH GUARD REFUSED IT (builtin.OutreachGuardTx): nothing was
		// filed. The code is stable; the sentence is the officer's.
		return toolJSON(map[string]any{"error": "outreach refused: " + refusal.Msg, "refused": refusal.Code})
	case errors.Is(err, plugins.ErrItemNotHeld):
		return toolErr("you hold no live claim on item %s: claim it first, or leave item_id out", in.ItemID)
	case errors.Is(err, plugins.ErrNotFound):
		return toolErr("plugin %q is not a live plugin of your owner's bound to officer %s", in.Plugin, o.ID)
	case errors.Is(err, plugins.ErrInvalid), errors.Is(err, plugins.ErrTooManyPendingDrafts):
		return toolErr("%s", strings.TrimPrefix(strings.TrimPrefix(err.Error(), plugins.ErrInvalid.Error()+": "), "plugins: "))
	default:
		s.logger.Printf("officers: %s %s: %v", a.Name, officers.ToolPostDraft, err)
		return toolErr("the draft could not be filed")
	}
	s.logger.Printf("officers: %s filed outbound draft %d (%s %s on %s)", a.Name, d.ID, d.Target().Kind, d.VenueText(), in.Plugin)
	s.draftStatusMoved(o.Owner, d.ID)
	if d.Status == plugins.DraftShadow {
		// 🔴 SHADOW MODE: recorded, never checked, approved or sent.
		return toolJSON(map[string]any{"draft_id": d.ID, "status": d.Status,
			"note": "your officer is in SHADOW mode: this draft is recorded as what you would have sent, and NOTHING is sent or shown " +
				"to your owner for approval. Do not say it was sent. An item you named does not wait on it: finish it yourself."})
	}
	out := map[string]any{"draft_id": d.ID, "status": d.Status, "check": d.CheckState,
		"note": "filed, NOT sent: the plugin checks it and uploads its media, then your owner decides. Do not say it was posted."}
	if n.ItemID != nil {
		out["item"] = fmt.Sprintf("item %d now waits on this draft with no holder: do not complete or release it. muster completes it when the post goes out, "+
			"or closes it and queues a draft.refused item if the draft is refused, rejected or expires.", *n.ItemID)
	}
	if d.ContentEntryID != nil {
		out["content_entry"] = *d.ContentEntryID
		out["content_set"] = "filed for a content entry: once its plugin checks it and uploads its media, muster approves it with no click " +
			"if every rule of its approved set holds; otherwise it waits for your owner like any draft."
	}
	if d.ContentTemplateID != nil {
		out["template"] = *d.ContentTemplateID
		out["body"] = d.Body
		out["content_set"] = "filed from an approved template: once its plugin checks it, muster approves it with no click if its set and the " +
			"template are live, it is the right step for this person (step 1: their first DM; step N: they answered your step N-1), that step " +
			"never went to them before, and the set's daily cap allows; otherwise it waits for your owner like any draft. " +
			"A conversation past the set's steps is your owner's: hand it over."
	}
	if plugins.IsBatchKind(d.Target().Kind) {
		out["batch"] = plugins.BatchID(o.Owner, o.ID, d.CreatedAt.UTC().Format("2006-01-02"))
		out["note"] = "filed, NOT sent: it goes on your owner's outreach batch for the day, where they tick what goes out. " +
			"An entry they do not tick is rejected \"not selected\" and its item is closed: do not redraft it."
	}
	return toolJSON(out)
}

// --- the result, for the officer -----------------------------------------------------

// Who settled an outbound draft unsent, as outboundSettled's caller knows it
// (never inferred from the row: a check refusal and an owner rejection are
// both status rejected).
const (
	// settledByPlugin: a failed send, or a refused check (draftRefused).
	settledByPlugin = "plugin"
	// settledByOwner: the owner rejected it, or withdrew an unclaimed
	// approval (decideDraftAs).
	settledByOwner = "owner"
)

// OwnerRejectedNoReason is a draft.refused item's detail for an owner
// rejection that gave no reason.
const OwnerRejectedNoReason = "rejected by the owner, no reason given"

// settledByMuster: muster ended it by its own rules — it expired, or the
// claim withdrew it for a broken binding (plugins.OutboundEnd).
const settledByMuster = "muster"

// ExpiredDetail is the detail of the draft.refused item for an outbound
// draft that EXPIRED: nobody approved and sent it within plugins.DraftTTL.
const ExpiredDetail = "not sent within 7 days of being written: it expired undecided, or approved but never collected by its plugin"

// draftEndFor is builtin.DraftEnd for OUTBOUND draft d of officer, ended
// unsent — how: plugins.OutboundEnd's values, or "" for a decision (by:
// settledByPlugin or settledByOwner, with detail). THE ONE PLACE an
// outbound draft's unsent end is worded and the officer's follow-up built,
// for every path that ends one: outboundSettled (a plugin's refusal or
// failed send, the owner's rejection) and officerPluginLink.DraftEndedTx
// (the sweep's expiry and lapsed lease, the claim's broken binding, Checks
// replies turned off).
//
//   - a REFUSED, REJECTED, EXPIRED, BINDING-BROKEN or CHECKS-OFF draft can
//     be redrafted:
//     a draft.refused item for the officer, bounded by maxOpenRefusedItems —
//     past the bound it is HELD and delivered later, never dropped;
//   - an UNCONFIRMED draft cannot: its plugin collected it and never said
//     whether it posted it, so it MAY be live. No follow-up is queued (a
//     redraft would be a blind re-post) and the item is escalated to the
//     officer's owner, who checks the venue and answers.
//
// retryAt, when the plugin's refusal named one (parseRetryAt), is carried in
// the follow-up's payload as `retry_at` (RFC 3339, UTC): the owner's Re-file
// offers it first.
func draftEndFor(d plugins.Draft, officer string, how plugins.OutboundEnd, by, detail string, retryAt *time.Time) builtin.DraftEnd {
	id := strconv.FormatInt(d.ID, 10)
	e := builtin.DraftEnd{Officer: officer, Draft: d.ID, Max: maxOpenRefusedItems, ClaimedAt: d.ClaimedAt}
	if d.OfficerItemID != nil {
		e.Item = *d.OfficerItemID
	}
	switch how {
	case plugins.OutboundUnconfirmed:
		e.Ended = "Draft " + id + " may have been posted: its plugin collected it and reported no result before its lease lapsed, " +
			"so it is unconfirmed. muster will not offer it again and the officer is not asked to redraft it, which could post it twice. " +
			"Check " + d.VenueText() + " for it."
		return e
	case plugins.OutboundExpired:
		e.Ended, by, detail = "draft "+id+" expired, not posted.", settledByMuster, ExpiredDetail
	case plugins.OutboundBindingBroken:
		e.Ended, by, detail = "draft "+id+" was withdrawn at its claim, not posted: "+plugins.BindingBrokenDetail+".", settledByMuster, plugins.BindingBrokenDetail
	case plugins.OutboundChecksOff:
		e.Ended, by, detail = "draft "+id+" was refused unchecked, not posted: "+plugins.ChecksOffDetail+".", settledByMuster, plugins.ChecksOffDetail
	case plugins.OutboundContactBlocked:
		// The person was marked after the approval: the draft is not to be
		// redrafted either, so the item is finished quietly.
		e.Ended = "draft " + id + " was withdrawn at its claim, not sent: its person may no longer be contacted."
		e.Quiet = true
		return e
	case plugins.OutboundShadowed:
		// Its officer is in shadow mode: nothing to redraft, the item is
		// finished quietly.
		e.Ended = "draft " + id + " was held at its claim, not sent: its officer is in shadow mode (it would have been sent)."
		e.Quiet = true
		return e
	case "":
		ended := "rejected by the owner"
		if by == settledByPlugin {
			ended = "refused by the plugin"
		}
		e.Ended = "draft " + id + " was " + ended + ", not posted."
	}
	fields := map[string]any{"draft_id": d.ID, "item_id": d.OfficerItemID, "venue": d.VenueText(),
		"target": d.Target(), "media": d.MediaRefs, "status": d.Status, "by": by, "detail": detail}
	if d.Project != nil {
		// The project it was for (0198): a redraft names the same one. No key
		// for a draft filed without one.
		fields["project"] = *d.Project
	}
	if d.Body != "" {
		// 🔴 WHAT IT WROTE, so it can redraft without asking its owner for its
		// own text (an item with no body sent the officer back to its owner to
		// ask what it had written). The officer's copy of the item carries it
		// FENCED, never raw (builtin.RefusedDraftCopy). The item the draft was
		// for is added by the store, in the transaction that ends the draft
		// (builtin.DraftEndedTx).
		body := d.Body
		// DEFENSIVE ONLY, not a reachable path: every filing path already
		// refuses a body over MaxDraftBytes (plugins drafts.go and
		// muster_reply.go), so a stored draft never exceeds it. The cut only
		// keeps this copy bounded should that ever change.
		if len(body) > plugins.MaxDraftBytes {
			body = strings.ToValidUTF8(body[:plugins.MaxDraftBytes], "")
		}
		fields["body"] = body
	}
	if retryAt != nil {
		fields["retry_at"] = retryAt.UTC().Format(time.RFC3339)
	}
	payload, _ := json.Marshal(fields)
	e.FollowUp = &builtin.NewItem{Officer: officer, Kind: draftRefusedKind, SubjectKey: "draft:" + id, Payload: payload}
	if by == settledByOwner {
		// The owner rejected it: their redraft request is their own item, so it
		// bypasses a spent daily budget (officers.OriginOwner).
		e.FollowUp.Origin = officers.OriginOwner
	}
	return e
}

// endForRequester is draftEndFor's end e of an owner's rejection whose wake
// was just filed for the mirrored session that enqueued its item
// (wakeOfficerDraftDecided's report): no follow-up and no escalation — the
// item is finished no_action saying the decision was sent to that session, and
// that it comes back here should it not be delivered (wakeNotDelivered) — and
// none of the owner's reason in it: that is the session's alone.
func endForRequester(e builtin.DraftEnd) builtin.DraftEnd {
	e.FollowUp, e.Quiet = nil, true
	e.Ended += " The owner's decision was sent to the session that enqueued this item, which decides what happens next: there is nothing to redraft." +
		" Should muster be unable to deliver it, it comes back to this officer as a " + draftRefusedKind + " item."
	return e
}

// endForPluginRefusal is draftEndFor's end e of a plugin's pre-approval
// refusal whose wake was just filed for the mirrored session that enqueued its
// item (wakeOfficerDraftRefused's report): as endForRequester, no follow-up and
// no escalation, the item finished no_action saying where the refusal went.
func endForPluginRefusal(e builtin.DraftEnd) builtin.DraftEnd {
	e.FollowUp, e.Quiet = nil, true
	e.Ended += " The plugin's refusal was sent to the session that enqueued this item, which decides what happens next: there is nothing to redraft." +
		" Should muster be unable to deliver it, it comes back to this officer as a " + draftRefusedKind + " item."
	return e
}

// ownerRejectionDetail is the detail of the draft.refused item an owner's
// rejection of d gives its officer: the owner's reason, or that they gave none.
func ownerRejectionDetail(d plugins.Draft) string {
	if d.DecisionReason != nil && strings.TrimSpace(*d.DecisionReason) != "" {
		return *d.DecisionReason
	}
	return OwnerRejectedNoReason
}

// outboundSettled is what follows a fresh result, refusal or rejection of
// OUTBOUND draft d, for its officer: a send reported ok completes the item it
// was filed for (done, with the post's reference — the item waits on the
// draft, builtin.WaitOnDraftTx); anything that ended it unsent (by: the
// plugin's failed send or refused check, or the owner's rejection) queues a
// draft.refused item saying why — the plugin's detail, or the owner's reason
// — so the officer can write a better one, and closes the item the draft was
// for, naming that follow-up (draftEndFor, builtin.DraftEnded). held: the
// officer already had maxOpenRefusedItems claimable draft.refused items, so
// the follow-up is HELD until one of them is finished (the officer sweep
// delivers it, promoteHeldRefusals) — the caller's push says so. Best effort:
// the draft's own state is already recorded.
func (s *Server) outboundSettled(ctx context.Context, owner int64, d plugins.Draft, by string, retryAt *time.Time) (held bool) {
	return s.outboundSettledTo(ctx, owner, d, by, retryAt, false)
}

// outboundSettledTo is outboundSettled, with its one exception: toRequester —
// the owner's rejection of d was just filed, fresh, as a wake for the mirrored
// session that enqueued its item (decideDraftAs, from wakeDraftDecided's
// report, never a prediction of it) — and the rejection is that session's
// alone (endForRequester): no follow-up, the item finished quietly.
func (s *Server) outboundSettledTo(ctx context.Context, owner int64, d plugins.Draft, by string, retryAt *time.Time, toRequester bool) (held bool) {
	if s.officerStore == nil || d.Officer == nil || !d.IsOutbound() {
		return false
	}
	officer, now := *d.Officer, time.Now()
	ctx = context.WithoutCancel(ctx)
	if d.Status == plugins.DraftSent {
		if d.OfficerItemID != nil {
			// A LATE result (the draft was unconfirmed, its item escalated to
			// the owner asking whether it was posted) settles it too, and the
			// owner's now-answered escalation asks are withdrawn.
			summary := "posted " + d.ExternalRef + " (draft " + strconv.FormatInt(d.ID, 10) + ")"
			if d.Project != nil {
				// Which project's account it went out from (0198).
				summary = "posted " + d.ExternalRef + " (draft " + strconv.FormatInt(d.ID, 10) + ", project " + *d.Project + ")"
			}
			var claimed time.Time
			if d.ClaimedAt != nil {
				claimed = *d.ClaimedAt
			}
			settled, withdraw, err := s.officerStore.DraftPosted(ctx, owner, officer, *d.OfficerItemID, d.ID, claimed, summary, now)
			if err != nil || !settled {
				s.logger.Printf("plugins: draft %d sent; item %d of %s left as it is (%v)", d.ID, *d.OfficerItemID, officer, err)
			}
			s.withdrawEscalation(ctx, d.ID, withdraw)
		}
		return false
	}
	var detail string
	switch by {
	case settledByOwner:
		if d.Status != plugins.DraftRejected {
			return false
		}
		detail = ownerRejectionDetail(d)
	case settledByPlugin:
		if d.Status != plugins.DraftFailed && !d.RefusedByCheck() {
			return false
		}
		detail = plugins.RefusalText(d.Detail)
	default:
		return false
	}
	// 🔴 BOUNDED, IN ONE TRANSACTION (builtin.DraftEndedTx): a plugin that
	// refuses every draft would otherwise turn each refusal into a new item
	// and each item into a new draft, with no human in the loop. At most
	// maxOpenRefusedItems are claimable at once, counted and filed under one
	// lock so two settling at once cannot both pass the count. Past it the
	// follow-up is STILL filed, HELD (not claimable) until one of them is
	// finished — never dropped (operator decision) — and the item the draft
	// was for is finished naming it.
	e := draftEndFor(d, officer, "", by, detail, retryAt)
	if by == settledByOwner && toRequester {
		// 🔴 THE OWNER'S REJECTION OF WORK A SESSION ASKED FOR IS THAT
		// SESSION'S (operator decision): its wake — already filed — carries the
		// decision and the reason (session_wake_requests.go); the officer is
		// not asked to redraft, and the item is closed. Not delivered, it comes
		// back to the officer (wakeNotDelivered).
		e = endForRequester(e)
	}
	if by == settledByPlugin && d.RefusedByCheck() && s.wakeOfficerDraftRefused(ctx, d, retryAt) {
		// 🔴 SO IS THE PLUGIN'S REFUSAL (operator decision 2026-11-23): its
		// wake, filed fresh just now, carries the plugin's reason; the officer
		// is not asked to redraft, and the item is closed. Not delivered, it
		// comes back to the officer (wakeNotDelivered). No wake (no session
		// asked, its host does not mirror here, a store error): the officer's
		// draft.refused item, as before.
		e = endForPluginRefusal(e)
	}
	res, err := s.officerStore.DraftEnded(ctx, owner, e, now)
	if err != nil {
		s.logger.Printf("plugins: draft %d ended unsent (by %s); %s and its item left as they are: %v", d.ID, by, officer, err)
		return false
	}
	s.logger.Printf("plugins: draft %d ended unsent (by %s); %s item %d for %s (held: %v), its item %q",
		d.ID, by, draftRefusedKind, res.FollowUp, officer, res.Held, res.Item)
	s.withdrawEscalation(ctx, d.ID, res.Withdraw)
	return res.Held
}

// promoteHeldRefusals delivers the HELD draft.refused items (filed past the
// bound) of every officer that now has fewer than maxOpenRefusedItems
// claimable ones (builtin.Store.PromoteHeld): the officer sweep's first step.
func (s *Server) promoteHeldRefusals(sys context.Context) {
	got, err := s.officerStore.PromoteHeld(sys, draftRefusedKind, maxOpenRefusedItems, s.officerNow())
	for _, p := range got {
		s.logger.Printf("officers: %s: held %s item %d delivered (user %d)", p.Officer, draftRefusedKind, p.Item, p.Owner)
	}
	if err != nil {
		s.logger.Printf("officers: the held %s items could not be delivered: %v", draftRefusedKind, err)
	}
}

// withdrawEscalation withdraws the raised escalation asks of an item draft
// d's LATE result settled (its unconfirmed end had escalated it to the
// owner, asking whether it was posted; now muster knows).
func (s *Server) withdrawEscalation(ctx context.Context, d int64, asks []builtin.OpenEscalation) {
	for _, w := range asks {
		if _, err := s.cancelAsk(s.attentionPrincipal(ctx, w.Recipient), w.AttentionID); err != nil && !errors.Is(err, attention.ErrNotOpen) {
			s.logger.Printf("plugins: draft %d's late result: withdraw user %d's escalation ask %d: %v", d, w.Recipient, w.AttentionID, err)
		}
	}
}

// RetryTakeOverTx implements plugins.OfficerLink (builtin.RetryTakeOverTx),
// its refusal as plugins.ErrRedrafted.
func (l officerPluginLink) RetryTakeOverTx(ctx context.Context, tx pgx.Tx, d plugins.Draft) error {
	var item int64
	if d.OfficerItemID != nil {
		item = *d.OfficerItemID
	}
	err := l.store.RetryTakeOverTx(ctx, tx, d.OwnerID, d.ChainRoot(), item, d.ID, l.clock())
	if errors.Is(err, builtin.ErrRedrafted) {
		return plugins.ErrRedrafted
	}
	return err
}

// DraftEndedTx implements plugins.OfficerLink: outbound draft d ended unsent
// by muster's own hand (how), inside the transaction that ended it.
func (l officerPluginLink) DraftEndedTx(ctx context.Context, tx pgx.Tx, d plugins.Draft, how plugins.OutboundEnd) error {
	if d.Officer == nil || !d.IsOutbound() {
		return nil
	}
	_, err := l.store.DraftEndedTx(ctx, tx, d.OwnerID, draftEndFor(d, *d.Officer, how, "", "", nil), l.now())
	return err
}

// draftRefusedKind is the kind of the item an officer gets for its outbound
// draft that ended unsent: the store's one spelling, which its refusal
// reads (builtin.RefusalsAwaitingOwner) also use.
const draftRefusedKind = builtin.DraftRefusedKind

// maxOpenRefusedItems bounds the draft.refused items one officer may have
// claimable at once (draftEndFor); more are held, not dropped.
const maxOpenRefusedItems = 3

// outboundAttentionText is an outbound draft's Attention line.
func outboundAttentionText(c plugins.DraftCard) string {
	d := c.Draft
	t := d.Target()
	what := "new post"
	switch t.Kind {
	case plugins.TargetReply:
		what = "reply"
	case plugins.TargetDM:
		what = "DM"
	case plugins.TargetFollow:
		what = "follow"
	case plugins.TargetLike:
		what = "like"
	}
	who := ""
	if d.Officer != nil {
		who = " by " + officerWords(c)
	}
	// In words (the jargon audit's U-25): "New post on X by Marketing for
	// Acme", not "Outbound new post on x by officer marketing:acme".
	return strings.ToUpper(what[:1]) + what[1:] + " on " + venueName(d.VenueText()) + who
}

// venueName is a venue's key as a card names it: its first letter
// upper-cased ("x" → "X", "bluesky" → "Bluesky").
func venueName(v string) string {
	if v == "" {
		return "its plugin"
	}
	return strings.ToUpper(v[:1]) + v[1:]
}

// officerWords is how a card names the officer that filed draft card c: its
// display name (DraftCard.OfficerDisplay), else "your officer" — never its id,
// which is a details-layer fact (the top layer carries no ids).
func officerWords(c plugins.DraftCard) string {
	if n := strings.TrimSpace(c.OfficerDisplay); n != "" {
		return n
	}
	return "your officer"
}

// officerDisplayName is owner's officer id's display name: its declared
// type's name (the name its page heads it with), "" when it has none (a
// MUSTER_OFFICERS officer, or one muster does not know).
func (s *Server) officerDisplayName(owner int64, id string) string {
	if st, ok := s.officerRT.declaredView(owner, id); ok {
		return strings.TrimSpace(st.row.TypeName)
	}
	return ""
}

// withRetryOpen sets each card's RetryOpen: true for a failed outbound
// draft that sent nothing, unexpired (draftRetryBase), whose officer has not
// taken up its chain's hand-back — builtin.RetryRedrafted, THE rule
// plugins.PGStore.RetryDraft enforces under its locks (RetryTakeOverTx).
// Fails closed: a read error leaves it false.
func (s *Server) withRetryOpen(ctx context.Context, cards []plugins.DraftCard) {
	now := time.Now()
	for i := range cards {
		d := cards[i].Draft
		if !draftRetryBase(d, now) {
			continue
		}
		taken, err := s.officerTookDraftBack(ctx, d)
		if err != nil {
			s.logger.Printf("plugins: draft %d: whether its officer took up its hand-back: %v", d.ID, err)
			continue
		}
		cards[i].RetryOpen = !taken
	}
}

// officerTookDraftBack reports whether d's officer has taken up its chain's
// hand-back; false for a draft of no officer (nothing was handed back).
func (s *Server) officerTookDraftBack(ctx context.Context, d plugins.Draft) (bool, error) {
	if s.officerStore == nil || d.Officer == nil {
		return false, nil
	}
	var item int64
	if d.OfficerItemID != nil {
		item = *d.OfficerItemID
	}
	return s.officerStore.RetryRedraftedNow(ctx, d.OwnerID, d.ChainRoot(), item)
}

// withDraftOfficerNames sets each officer card's OfficerDisplay
// (officerDisplayName). In memory: no query.
func (s *Server) withDraftOfficerNames(cards []plugins.DraftCard) {
	for i := range cards {
		if d := cards[i].Draft; d.Officer != nil {
			cards[i].OfficerDisplay = s.officerDisplayName(d.OwnerID, *d.Officer)
		}
	}
}

// pluginDeliverToFieldHTML is the create form's "Send to" choice, drawn only
// while the built-in officer store is on (a binding needs it): your chief or
// one of your built-in officers, BY NAME — never a typed "officer:<id>" (the
// jargon audit's F062). The value submitted is the binding as before.
func (s *Server) pluginDeliverToFieldHTML(r *http.Request) string {
	if s.officerStore == nil {
		return ""
	}
	return `<label for="plugin-deliver-to" class="text-sm font-medium text-fg">Send to <span class="text-xs text-fg2">who gets its messages</span></label>
<select id="plugin-deliver-to" name="deliver_to" class="` + flowsInputClass + `" data-testid="plugin-deliver-to">` + s.deliverToOptionsHTML(r, "") + `</select>
`
}

// deliverToOptionsHTML is the "Send to" choice's options: your chief (""),
// then each of the caller's built-in officers by name, cur selected — and cur
// itself when it is not among them (a binding made elsewhere stays shown).
func (s *Server) deliverToOptionsHTML(r *http.Request, cur string) string {
	opt := func(v, label string) string {
		sel := ""
		if v == cur {
			sel = " selected"
		}
		return `<option value="` + html.EscapeString(v) + `"` + sel + `>` + html.EscapeString(label) + `</option>`
	}
	var b strings.Builder
	b.WriteString(opt("", "Your chief"))
	seen := cur == ""
	if s.officerStore != nil {
		defs, err := s.officerStore.ListDefs(r.Context(), requestOwner(r.Context()))
		if err != nil {
			s.logger.Printf("plugins: list officers for Send to: %v", err)
		}
		for _, d := range defs {
			v := plugins.DeliverToOfficerPrefix + d.Officer
			seen = seen || v == cur
			b.WriteString(opt(v, ui.OfficerPlainName("", d.Officer)))
		}
	}
	if !seen {
		b.WriteString(opt(cur, deliverToName(cur)))
	}
	return b.String()
}

// deliverToName is a plugin's binding in words: "your chief" for none, an
// officer by name (ui.OfficerPlainName) — never "officer:<id>" (F064).
func deliverToName(deliverTo string) string {
	if deliverTo == "" {
		return "your chief"
	}
	return ui.OfficerPlainName("", strings.TrimPrefix(deliverTo, plugins.DeliverToOfficerPrefix))
}

// pluginDeliverToFormHTML is a live messages plugin's card form to change
// its binding ("" clears it), drawn while the built-in store is on or the
// plugin is bound.
func (s *Server) pluginDeliverToFormHTML(r *http.Request, p plugins.Plugin) string {
	if !p.Has(plugins.CapMessages) || (s.officerStore == nil && p.DeliverTo == nil) {
		return ""
	}
	cur := ""
	if p.DeliverTo != nil {
		cur = *p.DeliverTo
	}
	shown := deliverToName(cur)
	// 🔴 THE BINDING IS SAID IN TEXT, not only as the field's value: a
	// field's value is not the page's text, so after a save the card read
	// as unbound (the blind probe's "Deliver to looks empty").
	return `<span class="text-xs text-fg2" data-plugin-delivers-to>Delivers to <span class="text-fg">` + html.EscapeString(shown) + `</span></span>
<form method="POST" action="` + pluginsPath + `/` + strconv.FormatInt(p.ID, 10) + `/deliver-to" class="flex flex-wrap items-center gap-2" data-plugin-deliver-to>
<label class="text-xs text-fg2">Send to <select name="deliver_to" class="` + flowsInputClass + `">` + s.deliverToOptionsHTML(r, cur) + `</select></label>
<button type="submit" class="` + flowsQuietButton + `">Save</button></form>`
}
