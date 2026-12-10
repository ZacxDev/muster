package ui

import (
	"io"
	"strconv"
	"strings"
	"time"

	g "maragu.dev/gomponents"
	. "maragu.dev/gomponents/html"
)

// The Connectors tab: the secure connector store's operator surface — pending
// agent requests (approve / deny, or ENTER the credential when the connector does
// not exist yet), the connector list (rotate, delete, the shared approvals and
// their revoke, per-agent grants and their revoke) and the recent audit trail.
//
// 🔴 NO VIEW HERE CAN RENDER A SECRET, BECAUSE NO VIEW TYPE HAS A FIELD FOR ONE.
// The secret is write-only: it travels from the operator's form to the store and
// is never read back into a page — not even a masked fragment of it. What the
// operator sees again is when it was created and last rotated.
//
// ⚠ THE CREDENTIAL FORM LIVES IN #connector-editor, WHICH NOTHING REFRESHES.
// The request list polls and listens for SSE; a form inside it would be wiped
// mid-typing by the next refresh, secret and all. So a request card's "Enter
// credential" button LOADS the form into the editor, and only a submit, a cancel,
// or another editor button replaces it.

// ConnectorView is one connector's public description, with its grants.
type ConnectorView struct {
	Name       string
	Platform   string
	Hosts      []string
	Scheme     string
	HeaderName string
	Username   string
	CreatedAt  time.Time
	RotatedAt  *time.Time
	LastUsedAt *time.Time
	Grants     []ConnectorGrantView
	// Shared is the owner's live standing grants on this connector (migration
	// 0043): approvals that every agent's matching request gets automatically.
	Shared []ConnectorSharedView
	// Managed, when non-empty, says the connector is provided by the server's
	// configuration (a virtual connector: the GitHub App) and why it has no
	// Rotate or Delete — the card shows it in their place.
	Managed string
	// Problem is a managed connector's current operator-facing failure, if any.
	Problem string
}

// ConnectorGrantView is one agent's live grant on a connector.
type ConnectorGrantView struct {
	ID          int64
	AgentName   string
	Status      string // pending | approved
	LastUsedAt  *time.Time
	RequestedAt time.Time
	// DecidedFrom, when non-empty, is the mirrored session ("<host>/<session>")
	// the operator approved it from over MCP (connector_request_decide,
	// migration 0035) rather than on this tab. The host is proven by its mirror
	// token; the session is the one the caller named.
	DecidedFrom string
	// StandingID, when non-zero, is the standing grant (shared approval) that
	// approved it automatically: no one decided this request by hand.
	StandingID int64
	// ExpiresAt, when set, is when the approval stops working (migration
	// 0229); Expired says it already has, and the row then reads "expired".
	ExpiresAt *time.Time
	Expired   bool
}

// ConnectorSharedView is one shared approval (a standing grant).
type ConnectorSharedView struct {
	ID int64
	// Repo is the one repository a GitHub App approval is shared for; "" for a
	// stored credential, shared for the connector.
	Repo      string
	CreatedAt time.Time
	// Agents is how many live grants it approved automatically.
	Agents int
}

// ConnectorRequestView is one pending request.
type ConnectorRequestView struct {
	ID          int64
	AgentName   string
	Connector   string
	Reason      string
	RequestedAt time.Time
	// Exists is false when the agent asked for a connector nobody has configured:
	// the operator's answer is then the form that creates it.
	Exists bool
	// Problem, when non-empty, is why the connector cannot currently serve this
	// agent (a virtual connector's operator-facing failure, e.g. the GitHub App's
	// credentials refused): approving still records the decision, but the agent's
	// requests will fail until it is fixed.
	Problem string
	// Shares, when non-empty, says what approving it shares with the owner's
	// other agents (a standing grant, migration 0043).
	Shares string
	// Grants, when non-empty, is the sentence saying what approving it grants — for the GitHub
	// App, every repository the token may be minted for (an officer's own
	// `repo` and each of its `read_repos`, each marked READ ONLY): the same
	// text connector_requests_list returns as approving_grants.
	Grants string
	// RequestedTTL is the time to live the agent asked for (0: none): what an
	// approval with the card's expiry left at its default applies.
	RequestedTTL time.Duration
}

// ConnectorAuditView is one audit line.
type ConnectorAuditView struct {
	At        time.Time
	Kind      string
	AgentName string
	Connector string
	Method    string
	Host      string
	Path      string
	Status    int
	Detail    string
}

// ConnectorPresetView is a preset offered in the form.
type ConnectorPresetView struct {
	Key, Label, Help, SecretLabel string
	Hosts                         []string
}

// ConnectorFormView is the create / enter-credential form.
type ConnectorFormView struct {
	// RequestID, when set, approves that pending request in the same submit.
	RequestID int64
	AgentName string
	Name      string
	Preset    string // a preset key, or "custom"
	Presets   []ConnectorPresetView
	Hosts     string
	Scheme    string
	Header    string
	Username  string
	Error     string
	// The postgres preset's fields (PostgresPresetKey): the database host,
	// port, name, sslmode, whether TLS is required, and the statement timeout.
	// The user is Username.
	PGHost       string
	PGPort       string
	PGDatabase   string
	PGSSLMode    string
	PGRequireTLS bool
	PGTimeoutMS  string
}

// PostgresPresetKey is the postgres connector preset's key
// (connectors.PostgresPreset): the form asks for the database settings
// instead of naming fixed hosts.
const PostgresPresetKey = "postgres"

// pgSSLModes are the sslmode choices, in display order (connectors.PGSSLModes).
var pgSSLModes = []string{"require", "verify-full", "verify-ca", "prefer", "disable"}

// ConnectorsContent is the whole /ui/connectors partial.
type ConnectorsContent struct {
	// Unconfigured, when non-empty, is why this server has no connector store;
	// the panel says so instead of rendering empty lists.
	Unconfigured string
	Notice       string
	Error        string
	Requests     []ConnectorRequestView
	Connectors   []ConnectorView
	Audit        []ConnectorAuditView
	// EditorForm, when set, is rendered into #connector-editor — a submit that
	// failed validation comes back with its fields (never its secret) and the
	// error, rather than losing what the operator typed.
	EditorForm *ConnectorFormView
	// StepUpHTML is the "Confirm it's you" dialog and form script (internal/api
	// stepUpFormsHTML), drawn with the panel: a request card's Approve needs a
	// fresh sign-in, and its form (data-step-up-form) asks before it posts.
	StepUpHTML string
}

// ConnectorsPanel is the tab's static shell; it lazy-loads /ui/connectors.
func ConnectorsPanel(active bool) g.Node {
	return Div(
		ID(panelID("connectors")),
		g.Attr("role", "tabpanel"),
		// destructiveSwap=true: the panel is its own innerHTML target.
		Class(panelClass(active, true)),
		hx("hx-get", "/ui/connectors"),
		hx("hx-trigger", "load"),
		hx("hx-target", "#"+panelID("connectors")),
		hx("hx-swap", "innerHTML"),
		hx("hx-on::after-swap", connectorsFollowHashJS),
	)
}

// connectorsFollowHashJS brings the card a push's link names into view
// (/connectors#connector-request-<id>, ConnectorRequestAnchor): the cards
// arrive in a lazy swap, after the browser has looked for the fragment and
// found nothing. 🔴 ONCE, on the panel's first swap (data-hash-followed):
// every later swap (a decision, a refresh) leaves the page where the reader
// put it — a script that scrolled on each swap would be the "the page scrolls
// by itself" defect panelClass guards against.
const connectorsFollowHashJS = "if(this.dataset.hashFollowed)return;this.dataset.hashFollowed='1';" +
	"try{var h=decodeURIComponent(location.hash.slice(1)),c=h&&document.getElementById(h);" +
	"if(c&&this.contains(c))c.scrollIntoView({block:'center'})}catch(e){}"

// RenderConnectors writes the /ui/connectors partial.
func RenderConnectors(w io.Writer, c ConnectorsContent) error { return Connectors(c).Render(w) }

// RenderConnectorRequests writes the /ui/connector-requests partial.
func RenderConnectorRequests(w io.Writer, list []ConnectorRequestView) error {
	return ConnectorRequests(list).Render(w)
}

// RenderConnectorForm writes the create / enter-credential form.
func RenderConnectorForm(w io.Writer, f ConnectorFormView) error { return ConnectorForm(f).Render(w) }

// RenderConnectorRotateForm writes the rotate form for one connector.
func RenderConnectorRotateForm(w io.Writer, name, errMsg string) error {
	return ConnectorRotateForm(name, errMsg).Render(w)
}

const (
	btnPrimary   = "press min-h-[44px] inline-flex items-center justify-center rounded-lg bg-accent px-3 py-1.5 text-xs font-semibold text-on-accent transition hover:bg-accent/90"
	btnSecondary = "press min-h-[44px] inline-flex items-center justify-center rounded-lg bg-s2 px-3 py-1.5 text-xs font-medium text-fg ring-1 ring-inset ring-edge transition hover:bg-s3"
	btnDanger    = "press min-h-[44px] inline-flex items-center justify-center rounded-lg px-3 py-1.5 text-xs font-medium text-fg2 ring-1 ring-inset ring-edge transition hover:bg-s2 hover:text-st-error-fg"
	fieldCls     = "w-full rounded-lg border-0 bg-bg px-2.5 py-2 text-sm text-fg ring-1 ring-inset ring-edge focus:outline-none focus:ring-2 focus:ring-focus"
)

// panelTarget is what every mutating control swaps: the whole panel content.
func panelTarget() []g.Node {
	return []g.Node{hx("hx-target", "#"+panelID("connectors")), hx("hx-swap", "innerHTML")}
}

// Connectors renders the panel content.
func Connectors(c ConnectorsContent) g.Node {
	if c.Unconfigured != "" {
		return Section(
			ID("connectors-unconfigured"),
			Class("rounded-2xl border border-line bg-s1/50 p-4 ring-1 ring-line"),
			H2(Class("text-sm font-semibold text-fg"), g.Text("Connectors are not enabled")),
			P(Class("mt-2 text-xs text-muted"), g.Text(c.Unconfigured)),
		)
	}
	return Div(
		ID("connectors-content"),
		// The board's full width (every page's default, contentWidth); the
		// requests, the editor, the connectors and their activity are cards
		// in the card grid's columns (NavCardGridClass) below.
		Class("grid w-full min-w-0 items-start gap-4 lg:grid-cols-2 2xl:grid-cols-3 min-[2560px]:grid-cols-4"),
		g.If(c.Notice != "", P(ID("connectors-notice"), Class("col-span-full rounded-xl bg-st-done-bg px-3 py-2 text-xs text-st-done-fg ring-1 ring-inset ring-st-done-fg/40"), g.Text(c.Notice))),
		g.If(c.Error != "", P(ID("connectors-error"), g.Attr("role", "alert"), Class("col-span-full rounded-xl bg-st-error-bg px-3 py-2 text-xs text-st-error-fg ring-1 ring-inset ring-st-error-fg/40"), g.Text(c.Error))),
		Div(
			ID("connector-requests"),
			Class("empty:hidden"),
			hx("hx-get", "/ui/connector-requests"),
			hx("hx-trigger", "sse:connector.changed from:body, every 20s"),
			// 🔴 EXPLICIT, NOT INHERITED: the panel above carries
			// hx-target="#panel-connectors", and htmx inherits it — so without
			// this, a refresh of the request list (empty once the last request is
			// decided) replaced the WHOLE PANEL with nothing.
			hx("hx-target", "this"),
			hx("hx-swap", "innerHTML"),
			ConnectorRequests(c.Requests),
		),
		editor(c.EditorForm),
		connectorList(c.Connectors),
		connectorAudit(c.Audit),
		g.If(c.StepUpHTML != "", g.Raw(c.StepUpHTML)),
	)
}

func editor(f *ConnectorFormView) g.Node {
	if f == nil {
		return Div(ID("connector-editor"), Class("empty:hidden"))
	}
	return Div(ID("connector-editor"), Class("empty:hidden"), ConnectorForm(*f))
}

// ConnectorRequests renders the pending-request cards (empty when none).
func ConnectorRequests(list []ConnectorRequestView) g.Node {
	if len(list) == 0 {
		return g.Text("")
	}
	return Section(
		Class("rounded-2xl border border-st-warning-fg/40 bg-st-warning-bg p-4 ring-1 ring-st-warning-fg/40"),
		Div(
			Class("mb-3 flex items-center gap-2"),
			Span(Class("text-base"), g.Text("🔌")),
			H2(Class("text-sm font-semibold text-st-warning-fg"), g.Text("Connector requests")),
			Span(Class("rounded-full bg-st-warning-bg px-2 py-0.5 text-xs font-semibold text-st-warning-fg"), g.Text(strconv.Itoa(len(list)))),
		),
		Div(Class("flex flex-col gap-2"), g.Map(list, connectorRequestCard)),
	)
}

// ConnectorRequestAnchor is a connector request's card id on the Connectors
// page: what its push's link names after the "#", so a tap lands on the card
// the request is approved or denied on (internal/api connectorRequestLink).
func ConnectorRequestAnchor(grantID int64) string {
	return "connector-request-" + strconv.FormatInt(grantID, 10)
}

func connectorRequestCard(r ConnectorRequestView) g.Node {
	ids := strconv.FormatInt(r.ID, 10)
	var actions g.Node
	if r.Exists {
		actions = Form(
			Class("mt-3 flex flex-wrap items-center gap-2"),
			// An approval needs a fresh sign-in (internal/api
			// connectorApproveGate): the form asks "Confirm it's you" first on
			// a stale one (StepUpFormScript's htmx path). Deny does not.
			g.Attr("data-step-up-form", ""),
			hx("hx-post", "/ui/connector-requests/"+ids+"/approve"),
			g.Group(panelTarget()),
			Button(Type("submit"), Class(btnPrimary), g.Attr("data-approve", ids), g.Text(approveLabel(r))),
			approveTTLSelect(r),
			Button(Type("button"), Class(btnDanger), g.Attr("data-deny", ids),
				hx("hx-post", "/ui/connector-requests/"+ids+"/deny"), g.Group(panelTarget()), g.Text("Deny")),
		)
	} else {
		actions = Div(
			Class("mt-3 flex flex-wrap items-center gap-2"),
			Button(Type("button"), Class(btnPrimary), g.Attr("data-enter-credential", ids),
				hx("hx-get", "/ui/connectors/new?request="+ids),
				hx("hx-target", "#connector-editor"),
				hx("hx-swap", "innerHTML show:#connector-editor:top"),
				g.Text("Enter credential…")),
			Button(Type("button"), Class(btnDanger), g.Attr("data-deny", ids),
				hx("hx-post", "/ui/connector-requests/"+ids+"/deny"), g.Group(panelTarget()), g.Text("Deny")),
		)
	}
	return Div(
		ID(ConnectorRequestAnchor(r.ID)),
		Class("rounded-xl bg-s1/70 p-3 ring-1 ring-inset ring-line"),
		g.Attr("data-connector-request", r.Connector),
		Div(
			Class("flex flex-wrap items-center gap-2"),
			Span(Class("min-w-0 break-all text-sm font-semibold text-fg"), g.Text(r.AgentName)),
			Span(Class("text-muted"), g.Text("wants")),
			Span(Class("inline-flex items-center rounded-full bg-st-warning-bg px-2.5 py-1 text-xs font-semibold text-st-warning-fg ring-1 ring-inset ring-st-warning-fg/40"), g.Text(r.Connector)),
			Span(Class("flex-1")),
			cardTime(r.RequestedAt),
		),
		g.If(!r.Exists, P(Class("mt-2 text-xs text-muted"), g.Text("No connector by that name exists yet. Enter a credential to create it and approve this request in one step."))),
		g.If(r.Grants != "", P(Class("mt-2 text-xs text-muted"), g.Attr("data-request-grants", ""), g.Text(r.Grants))),
		g.If(r.Problem != "", connectorProblem(r.Problem)),
		g.If(r.Shares != "", P(Class("mt-2 text-xs text-muted"), g.Attr("data-request-shares", ""), g.Text(r.Shares))),
		g.If(r.Reason != "", P(Class("mt-2 whitespace-pre-wrap break-words text-xs leading-relaxed text-muted"), g.Text(r.Reason))),
		actions,
	)
}

// ApproveTTLChoices are the request card's expiry options, in seconds; the
// first option (no value) is "as the agent asked", or no expiry when it asked
// for none. Each lies within connectors.MinGrantTTL .. MaxGrantTTL.
var ApproveTTLChoices = []int64{3600, 8 * 3600, 86400, 7 * 86400, 30 * 86400}

// ttlChoiceWords is an expiry choice in words: whole days as days, else hours.
func ttlChoiceWords(secs int64) string {
	n, unit := secs/3600, "hour"
	if secs%86400 == 0 {
		n, unit = secs/86400, "day"
	}
	if n != 1 {
		unit += "s"
	}
	return strconv.FormatInt(n, 10) + " " + unit
}

// approveTTLSelect is the request card's expiry choice (the api package reads
// it as the form field "ttl"). An approval with an expiry is never shared.
func approveTTLSelect(r ConnectorRequestView) g.Node {
	def := "No expiry"
	if r.RequestedTTL > 0 {
		def = "Expires after " + r.RequestedTTL.String() + " (as asked)"
	}
	opts := []g.Node{Option(Value(""), g.Text(def))}
	for _, secs := range ApproveTTLChoices {
		opts = append(opts, Option(Value(strconv.FormatInt(secs, 10)), g.Text("Expires after "+ttlChoiceWords(secs)+" (not shared)")))
	}
	return Select(Name("ttl"), g.Attr("aria-label", "Expiry"), g.Attr("data-approve-ttl", strconv.FormatInt(r.ID, 10)),
		Class("rounded-lg border-0 bg-bg px-2.5 py-2 text-sm text-fg ring-1 ring-inset ring-edge focus:outline-none focus:ring-2 focus:ring-focus"),
		g.Group(opts))
}

// approveLabel is the request card's Approve button: "Approve for all agents"
// when the approval is shared (r.Shares), else "Approve".
func approveLabel(r ConnectorRequestView) string {
	if r.Shares != "" {
		return "Approve for all agents"
	}
	return "Approve"
}

// ConnectorForm is the create / enter-credential form.
func ConnectorForm(f ConnectorFormView) g.Node {
	var preset *ConnectorPresetView
	for i := range f.Presets {
		if f.Presets[i].Key == f.Preset {
			preset = &f.Presets[i]
		}
	}
	title := "Add a connector"
	if f.RequestID != 0 {
		title = "Enter a credential for " + f.Name
	}
	presetOpts := []g.Node{}
	for _, p := range f.Presets {
		presetOpts = append(presetOpts, Option(Value(p.Key), g.If(p.Key == f.Preset, Selected()), g.Text(p.Label)))
	}
	presetOpts = append(presetOpts, Option(Value("custom"), g.If(preset == nil, Selected()), g.Text("Custom platform")))
	// 🔴 EVERY preset FIELD IS READ HERE, BEHIND THE nil CHECK, NOT INSIDE g.If:
	// gomponents' g.If evaluates its node argument eagerly, so `g.If(preset !=
	// nil, …preset.Hosts…)` dereferences nil for a custom platform.
	secretLabel := "Secret (token, key or password)"
	presetHelp, presetHosts := "", ""
	if preset != nil {
		if preset.SecretLabel != "" {
			secretLabel = preset.SecretLabel
		}
		presetHelp, presetHosts = preset.Help, strings.Join(preset.Hosts, ", ")
	}
	reqID := ""
	if f.RequestID != 0 {
		reqID = strconv.FormatInt(f.RequestID, 10)
	}
	return Section(
		ID("connector-form"),
		Class("rounded-2xl border border-line bg-s1/70 p-4 ring-1 ring-line"),
		H2(Class("mb-1 break-all text-sm font-semibold text-fg"), g.Text(title)),
		g.If(f.AgentName != "", P(Class("mb-3 break-all text-xs text-muted"), g.Text("Requested by "+f.AgentName+". Submitting creates the connector and approves this request — and every request for it from any of your agents, until you revoke the shared approval."))),
		g.If(f.Error != "", P(g.Attr("role", "alert"), Class("mb-3 rounded-lg bg-st-error-bg px-3 py-2 text-xs text-st-error-fg"), g.Text(f.Error))),
		Form(
			Class("flex flex-col gap-3"),
			hx("hx-post", "/connectors"),
			g.Group(panelTarget()),
			g.Attr("autocomplete", "off"),
			Input(Type("hidden"), Name("request_id"), Value(reqID)),
			labelledFieldFor("connector-preset", "Platform",
				Select(ID("connector-preset"), Name("preset"), Class(fieldCls),
					hx("hx-get", "/ui/connectors/new"),
					hx("hx-trigger", "change"),
					hx("hx-include", "closest form"),
					hx("hx-target", "#connector-editor"),
					hx("hx-swap", "innerHTML"),
					g.Group(presetOpts)),
			),
			g.If(presetHelp != "", P(Class("text-xs leading-relaxed text-muted"), g.Text(presetHelp))),
			labelledFieldFor("connector-name", "Name",
				Input(ID("connector-name"), Name("name"), Type("text"), Value(f.Name), Required(),
					g.If(f.RequestID != 0, g.Attr("readonly", "")),
					g.Attr("pattern", "[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?"), g.Attr("spellcheck", "false"),
					g.Attr("autocapitalize", "off"), Class(fieldCls))),
			g.If(preset != nil && preset.Key != PostgresPresetKey, P(Class("break-all text-xs text-muted"), g.Text("Hosts: "+presetHosts))),
			g.If(preset != nil && preset.Key == PostgresPresetKey, postgresFields(f)),
			g.If(preset == nil, g.Group([]g.Node{
				labelledFieldFor("connector-hosts", "Allowed hosts (one per line, e.g. api.example.com)",
					Textarea(ID("connector-hosts"), Name("hosts"), Rows("2"), Required(), g.Attr("spellcheck", "false"),
						g.Attr("autocapitalize", "off"), Class(fieldCls), g.Text(f.Hosts))),
				labelledFieldFor("connector-scheme", "Authentication",
					Select(ID("connector-scheme"), Name("scheme"), Class(fieldCls),
						Option(Value("bearer"), g.If(f.Scheme == "" || f.Scheme == "bearer", Selected()), g.Text("Bearer token (Authorization: Bearer …)")),
						Option(Value("header"), g.If(f.Scheme == "header", Selected()), g.Text("Custom header")),
						Option(Value("basic"), g.If(f.Scheme == "basic", Selected()), g.Text("Basic auth (username + password)")),
					)),
				labelledFieldFor("connector-header", "Header name (custom header only)",
					Input(ID("connector-header"), Name("header_name"), Type("text"), Value(f.Header), g.Attr("spellcheck", "false"),
						g.Attr("autocapitalize", "off"), Class(fieldCls))),
				labelledFieldFor("connector-username", "Username (basic auth only)",
					Input(ID("connector-username"), Name("username"), Type("text"), Value(f.Username), g.Attr("spellcheck", "false"),
						g.Attr("autocapitalize", "off"), Class(fieldCls))),
			})),
			labelledFieldFor("connector-secret", secretLabel,
				Input(ID("connector-secret"), Name("secret"), Type("password"), Required(), g.Attr("minlength", "8"),
					g.Attr("autocomplete", "new-password"), g.Attr("spellcheck", "false"), Class(fieldCls))),
			Div(
				Class("flex flex-wrap items-center gap-2"),
				Button(Type("submit"), Class(btnPrimary), g.Attr("data-save-connector", ""), hx("hx-disabled-elt", "this"),
					g.If(f.RequestID != 0, g.Text("Save and approve")), g.If(f.RequestID == 0, g.Text("Save connector"))),
				Button(Type("button"), Class(btnDanger), g.Attr("data-cancel-editor", ""),
					hx("hx-get", "/ui/connectors"), g.Group(panelTarget()), g.Text("Cancel")),
			),
		),
	)
}

// postgresFields are the postgres preset's settings.
func postgresFields(f ConnectorFormView) g.Node {
	text := func(id, name, label, value, placeholder string) g.Node {
		return labelledFieldFor(id, label,
			Input(ID(id), Name(name), Type("text"), Value(value), g.Attr("placeholder", placeholder),
				g.Attr("spellcheck", "false"), g.Attr("autocapitalize", "off"), Class(fieldCls)))
	}
	mode := f.PGSSLMode
	if mode == "" {
		mode = "require"
	}
	var opts []g.Node
	for _, m := range pgSSLModes {
		opts = append(opts, Option(Value(m), g.If(m == mode, Selected()), g.Text(m)))
	}
	return g.Group([]g.Node{
		text("connector-pg-host", "pg_host", "Database host (a hostname or IP muster-server can reach)", f.PGHost, "db.example.svc"),
		text("connector-pg-port", "pg_port", "Port", f.PGPort, "5432"),
		text("connector-pg-database", "pg_database", "Database name", f.PGDatabase, "app"),
		text("connector-username", "username", "Database user (a read-only login role)", f.Username, "muster_ro"),
		labelledFieldFor("connector-pg-sslmode", "sslmode", Select(ID("connector-pg-sslmode"), Name("pg_sslmode"), Class(fieldCls), g.Group(opts))),
		Label(Class("flex items-center gap-2 text-xs text-muted"),
			Input(Type("checkbox"), ID("connector-pg-require-tls"), Name("pg_require_tls"), Value("on"),
				g.If(f.PGRequireTLS || f.PGHost == "", Checked())),
			g.Text("Require TLS (refuse a plaintext connection)")),
		text("connector-pg-timeout", "pg_statement_timeout_ms", "Statement timeout in ms (default 5000, at most 30000)", f.PGTimeoutMS, "5000"),
	})
}

// ConnectorRotateForm replaces a connector's secret.
func ConnectorRotateForm(name, errMsg string) g.Node {
	return Section(
		ID("connector-rotate-form"),
		Class("rounded-2xl border border-line bg-s1/70 p-4 ring-1 ring-line"),
		H2(Class("mb-3 break-all text-sm font-semibold text-fg"), g.Text("Rotate the secret of "+name)),
		g.If(errMsg != "", P(g.Attr("role", "alert"), Class("mb-3 rounded-lg bg-st-error-bg px-3 py-2 text-xs text-st-error-fg"), g.Text(errMsg))),
		Form(
			Class("flex flex-col gap-3"),
			hx("hx-post", "/connectors/"+name+"/rotate"),
			g.Group(panelTarget()),
			g.Attr("autocomplete", "off"),
			labelledFieldFor("connector-rotate-secret", "New secret",
				Input(ID("connector-rotate-secret"), Name("secret"), Type("password"), Required(), g.Attr("minlength", "8"),
					g.Attr("autocomplete", "new-password"), Class(fieldCls))),
			P(Class("text-xs text-muted"), g.Text("Every agent's grant is kept; the new secret is used from the next request.")),
			Div(
				Class("flex flex-wrap items-center gap-2"),
				Button(Type("submit"), Class(btnPrimary), hx("hx-disabled-elt", "this"), g.Text("Replace secret")),
				Button(Type("button"), Class(btnDanger), hx("hx-get", "/ui/connectors"), g.Group(panelTarget()), g.Text("Cancel")),
			),
		),
	)
}

func connectorList(list []ConnectorView) g.Node {
	return Section(
		ID("connector-list"),
		Class("rounded-2xl border border-line bg-s1/50 p-4 ring-1 ring-line"),
		Div(
			Class("mb-3 flex flex-wrap items-center gap-2"),
			Span(Class("text-base"), g.Text("🔌")),
			H2(Class("text-sm font-semibold text-fg"), g.Text("Connectors")),
			Span(Class("rounded-full bg-s3/50 px-2 py-0.5 text-xs font-semibold text-fg2"), g.Text(strconv.Itoa(len(list)))),
			Span(Class("flex-1")),
			// With none yet, adding one is the page's main action: the primary.
			Button(Type("button"), Class(map[bool]string{true: btnPrimary, false: btnSecondary}[len(list) == 0]), g.Attr("data-add-connector", ""),
				hx("hx-get", "/ui/connectors/new"), hx("hx-target", "#connector-editor"),
				hx("hx-swap", "innerHTML show:#connector-editor:top"), g.Text("Add connector")),
		),
		g.If(len(list) == 0, P(Class("text-xs text-muted"), g.Text("No connectors yet. Agents can request one by name, or add one here."))),
		g.If(len(list) > 0, Div(Class("flex flex-col gap-2"), g.Map(list, connectorCard))),
	)
}

func optTime(t *time.Time, none string) g.Node {
	if t == nil {
		return g.Text(none)
	}
	return cardTime(*t)
}

func connectorCard(c ConnectorView) g.Node {
	auth := c.Scheme
	switch c.Scheme {
	case "header":
		auth = "header " + c.HeaderName
	case "basic":
		auth = "basic (" + c.Username + ")"
	}
	return Div(
		Class("min-w-0 rounded-xl bg-bg/50 p-3 ring-1 ring-inset ring-line"),
		g.Attr("data-connector", c.Name),
		Div(
			Class("flex flex-wrap items-center gap-2"),
			Span(Class("rounded-md bg-st-review-bg px-2 py-0.5 text-xs font-semibold text-st-review-fg ring-1 ring-inset ring-st-review-fg/40"), g.Text(c.Name)),
			Span(Class("text-xs text-muted"), g.Text(c.Platform)),
		),
		P(Class("mt-1 break-all text-xs text-muted"), g.Text(strings.Join(c.Hosts, ", ")+" · "+auth)),
		P(Class("mt-1 flex flex-wrap gap-x-3 text-xs text-muted"),
			Span(g.Text("created "), cardTime(c.CreatedAt)),
			Span(g.Attr("data-last-used", ""), g.Text("last used "), optTime(c.LastUsedAt, "never")),
			Span(g.Attr("data-rotated", ""), g.Text("rotated "), optTime(c.RotatedAt, "never")),
		),
		g.If(len(c.Shared) > 0, Div(Class("mt-2 flex flex-col gap-1"), g.Map(c.Shared, func(sv ConnectorSharedView) g.Node { return connectorSharedRow(c.Name, sv) }))),
		g.If(len(c.Grants) > 0, Div(Class("mt-2 flex flex-col gap-1"), g.Map(c.Grants, connectorGrantRow))),
		g.If(len(c.Grants) == 0, P(Class("mt-2 text-xs text-muted"), g.Text("No agent holds a grant."))),
		g.If(c.Problem != "", connectorProblem(c.Problem)),
		connectorCardActions(c),
	)
}

// connectorCardActions is Rotate and Delete, or — for a connector the server's
// configuration provides (ConnectorView.Managed) — the sentence saying why
// there are none: the store refuses both for it (connectors.ErrManaged).
func connectorCardActions(c ConnectorView) g.Node {
	if c.Managed != "" {
		return P(Class("mt-2 text-xs text-muted"), g.Attr("data-connector-managed", c.Name), g.Text(c.Managed))
	}
	return Div(
		Class("mt-3 flex flex-wrap items-center gap-2"),
		Button(Type("button"), Class(btnSecondary), g.Attr("data-rotate", c.Name),
			hx("hx-get", "/ui/connectors/"+c.Name+"/rotate"), hx("hx-target", "#connector-editor"),
			hx("hx-swap", "innerHTML show:#connector-editor:top"), g.Text("Rotate")),
		Button(Type("button"), Class(btnDanger), g.Attr("data-delete", c.Name),
			hx("hx-delete", "/connectors/"+c.Name), g.Group(panelTarget()),
			hx("hx-confirm", "Delete connector "+c.Name+"? Its secret is destroyed and every agent's grant on it is removed."),
			g.Text("Delete")),
	)
}

// connectorProblem is a virtual connector's operator-facing failure, on a
// request card or a connector card. The text is the server's own (githubapp's
// wording, quoting at most GitHub's error message) and never carries a secret.
func connectorProblem(msg string) g.Node {
	return P(g.Attr("role", "alert"), g.Attr("data-connector-problem", ""),
		Class("mt-2 break-words rounded-lg bg-st-error-bg px-3 py-2 text-xs text-st-error-fg ring-1 ring-inset ring-st-error-fg/40"),
		g.Text(msg))
}

// connectorSharedRow is one shared approval, with its Revoke: revoking it stops
// the automatic approvals AND revokes every grant it gave.
func connectorSharedRow(connector string, sv ConnectorSharedView) g.Node {
	ids := strconv.FormatInt(sv.ID, 10)
	scope := "all your agents"
	if sv.Repo != "" {
		scope = "all your agents on " + sv.Repo
	}
	return Div(
		Class("flex flex-wrap items-center gap-2 rounded-lg bg-st-review-bg/40 px-2 py-1 ring-1 ring-inset ring-line"),
		g.Attr("data-shared", ids),
		Span(Class("min-w-0 break-all text-xs font-semibold text-fg"), g.Text("Shared with "+scope)),
		Span(Class("text-xs text-muted"), g.Attr("data-shared-agents", strconv.Itoa(sv.Agents)),
			g.Text(strconv.Itoa(sv.Agents)+" approved automatically · since "), cardTime(sv.CreatedAt)),
		Span(Class("flex-1")),
		Button(Type("button"), Class("press min-h-[44px] rounded-lg px-2 text-xs font-medium text-fg2 transition hover:text-st-error-fg"),
			g.Attr("data-revoke-shared", ids),
			hx("hx-delete", "/connector-standing-grants/"+ids), g.Group(panelTarget()),
			hx("hx-confirm", "Stop sharing "+connector+" with "+scope+"? Every agent's access granted through it is revoked, and the next request asks you again."),
			g.Text("Revoke shared")),
	)
}

// grantStatusText is a grant row's status: "expired" for an approval past its
// expiry (migration 0229), else the row's own status.
func grantStatusText(gv ConnectorGrantView) string {
	if gv.Expired {
		return "expired"
	}
	return gv.Status
}

// grantUntil is a grant row's "until <time> UTC", or nothing for a grant with
// no expiry or one already past it. (A function, not g.If: g.If evaluates its
// node even when the condition is false, and ExpiresAt may be nil.)
func grantUntil(gv ConnectorGrantView) g.Node {
	if gv.ExpiresAt == nil || gv.Expired {
		return nil
	}
	at := gv.ExpiresAt.UTC()
	return Span(Class("text-xs text-muted"), g.Attr("data-grant-expires", at.Format(time.RFC3339)),
		g.Text("until "+CardTimeTitle(at)+" UTC"))
}

func connectorGrantRow(gv ConnectorGrantView) g.Node {
	ids := strconv.FormatInt(gv.ID, 10)
	return Div(
		Class("flex flex-wrap items-center gap-2 rounded-lg bg-s1/60 px-2 py-1"),
		g.Attr("data-grant", gv.AgentName),
		Span(Class("min-w-0 break-all text-xs font-semibold text-fg"), g.Text(gv.AgentName)),
		Span(Class("text-xs text-muted"), g.Attr("data-grant-status", grantStatusText(gv)), g.Text(grantStatusText(gv))),
		grantUntil(gv),
		g.If(gv.DecidedFrom != "", Span(Class("min-w-0 break-all text-xs text-muted"), g.Attr("data-grant-via", gv.DecidedFrom),
			g.Attr("title", "Approved from one of your mirrored Claude Code sessions over MCP: the host is proven by its mirror token, the session is the one it named"),
			g.Text("via MCP from "+gv.DecidedFrom))),
		g.If(gv.StandingID != 0, Span(Class("text-xs text-muted"), g.Attr("data-grant-standing", strconv.FormatInt(gv.StandingID, 10)),
			g.Attr("title", "Approved automatically by a shared approval: you approved this connector for an earlier agent"),
			g.Text("shared approval"))),
		Span(Class("flex-1")),
		Button(Type("button"), Class("press min-h-[44px] rounded-lg px-2 text-xs font-medium text-fg2 transition hover:text-st-error-fg"),
			g.Attr("data-revoke", gv.AgentName),
			hx("hx-delete", "/connector-grants/"+ids), g.Group(panelTarget()),
			hx("hx-confirm", "Revoke "+gv.AgentName+"'s access?"),
			g.Text("Revoke")),
	)
}

func connectorAudit(list []ConnectorAuditView) g.Node {
	rows := make([]g.Node, 0, len(list))
	for _, e := range list {
		what := e.Detail
		if e.Kind == "proxy" {
			what = e.Method + " " + e.Host + e.Path
			if e.Status != 0 {
				what += " → " + strconv.Itoa(e.Status)
			}
		}
		rows = append(rows, Li(
			Class("flex min-w-0 flex-wrap gap-x-2 text-xs text-muted"),
			cardTime(e.At),
			Span(Class("font-semibold text-fg2"), g.Text(e.AgentName)),
			Span(g.Text(e.Connector)),
			Span(Class("min-w-0 break-all font-mono"), g.Text(what)),
		))
	}
	return Section(
		ID("connector-audit"),
		Class("rounded-2xl border border-line bg-s1/50 p-4 ring-1 ring-line"),
		H2(Class("mb-2 text-sm font-semibold text-fg"), g.Text("Recent activity")),
		g.If(len(rows) == 0, P(Class("text-xs text-muted"), g.Text("Nothing yet."))),
		g.If(len(rows) > 0, Ul(Class("flex flex-col gap-1"), g.Group(rows))),
	)
}
