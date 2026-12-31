// Command muster-server is muster's HTTP service: the task board, the agent
// surfaces, the connectors and the machine API, over the Postgres
// database internal/db migrates.
//
// 🔴 IT EXISTS BECAUSE EVERYTHING BELOW IT DID NOT LINK INTO ANYTHING. Before
// this file, `go list -deps ./cmd/...` resolved four packages of this module —
// cmd/muster, cmd/muster-migrate, internal/db and internal/taskstatus — and
// internal/api appeared in ZERO of them. Sixteen of the module's twenty
// packages, including every HTTP handler and every view, were reachable only
// from _test.go files: they compiled, they were tested, and no process could
// ever execute them. The README said so in one place ("there is no server") and
// contradicted itself in another; a reader who saw a non-empty RegisterRoutes
// concluded a running service. TestTheHTTPLayerLinksIntoABinary and
// TestTheServerListensAndServesHealth are what stop that inference being
// available again — the first pins the link graph, the second drives a real
// listener.
//
// Configuration is read from the environment, once, in config.go — which is the
// only place a MUSTER_* name is spelled in this binary.
//
// 🔴 EVERY api DEPENDENCY NOW HAS AN IMPLEMENTATION IN THIS MODULE, AND EACH IS
// STILL OFF BY DEFAULT. This paragraph read "THREE api DEPENDENCIES ARE
// DELIBERATELY LEFT NIL: Provisioner, PrivilegeApply and the ProfileReapplier a
// provisioner may also satisfy." internal/agentprovision now satisfies
// Provisioner AND ProfileReapplier and internal/agentgateway satisfies Gateway;
// PrivilegeApply was removed with the privilege subsystem. What survives is the
// SHAPE of the argument — a fake is worse than a nil — and the defaults:
// MUSTER_AGENT_PROVISIONER and MUSTER_AGENT_GATEWAY both ship off, so an unchanged deployment gets the same nils it always had. The
// full statement — what, why, the closing condition and who checks it — is in
// doc_seams.go, beside the code it affects, and the boot banner says which tiers
// are in force out loud on every start.
package server

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"github.com/ZacxDev/muster/internal/officers"
	"github.com/ZacxDev/muster/internal/officers/builtin"
	"github.com/ZacxDev/muster/internal/telemetry"
	"github.com/ZacxDev/muster/internal/users"
	"log"
	"net"
	"net/http"
	"os"
	"os/signal"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/ZacxDev/muster/internal/agentgateway"
	"github.com/ZacxDev/muster/internal/agentkickoff"
	"github.com/ZacxDev/muster/internal/agentoutcome"
	"github.com/ZacxDev/muster/internal/agentprovision"
	"github.com/ZacxDev/muster/internal/agents"
	"github.com/ZacxDev/muster/internal/agentspec"
	"github.com/ZacxDev/muster/internal/agentstatus"
	"github.com/ZacxDev/muster/internal/api"
	"github.com/ZacxDev/muster/internal/apitokens"
	"github.com/ZacxDev/muster/internal/askattempt"
	"github.com/ZacxDev/muster/internal/asklog"
	"github.com/ZacxDev/muster/internal/askq"
	"github.com/ZacxDev/muster/internal/attention"
	"github.com/ZacxDev/muster/internal/authz"
	"github.com/ZacxDev/muster/internal/branding"
	"github.com/ZacxDev/muster/internal/ccpool"
	"github.com/ZacxDev/muster/internal/ccusage"
	"github.com/ZacxDev/muster/internal/chiefnudge"
	"github.com/ZacxDev/muster/internal/chiefpref"
	"github.com/ZacxDev/muster/internal/chiefusage"
	"github.com/ZacxDev/muster/internal/clientaddr"
	"github.com/ZacxDev/muster/internal/connectors"
	"github.com/ZacxDev/muster/internal/consumerusage"
	"github.com/ZacxDev/muster/internal/credentials"
	"github.com/ZacxDev/muster/internal/db"
	"github.com/ZacxDev/muster/internal/demoseed"
	"github.com/ZacxDev/muster/internal/devices"
	"github.com/ZacxDev/muster/internal/errlog"
	"github.com/ZacxDev/muster/internal/fleet"
	"github.com/ZacxDev/muster/internal/flows"
	"github.com/ZacxDev/muster/internal/focus"
	"github.com/ZacxDev/muster/internal/github"
	"github.com/ZacxDev/muster/internal/githubapp"
	"github.com/ZacxDev/muster/internal/gotrue"
	"github.com/ZacxDev/muster/internal/hostjobs"
	"github.com/ZacxDev/muster/internal/jobs"
	"github.com/ZacxDev/muster/internal/limitpark"
	"github.com/ZacxDev/muster/internal/llmproxy"
	"github.com/ZacxDev/muster/internal/managed"
	"github.com/ZacxDev/muster/internal/metrics"
	"github.com/ZacxDev/muster/internal/mirror"
	"github.com/ZacxDev/muster/internal/morning"
	"github.com/ZacxDev/muster/internal/notes"
	"github.com/ZacxDev/muster/internal/notifypref"
	"github.com/ZacxDev/muster/internal/pages"
	"github.com/ZacxDev/muster/internal/pins"
	"github.com/ZacxDev/muster/internal/plugins"
	"github.com/ZacxDev/muster/internal/push"
	"github.com/ZacxDev/muster/internal/recents"
	"github.com/ZacxDev/muster/internal/router"
	"github.com/ZacxDev/muster/internal/sendqueue"
	"github.com/ZacxDev/muster/internal/sessionshare"
	"github.com/ZacxDev/muster/internal/sessionstate"
	"github.com/ZacxDev/muster/internal/sessiontags"
	"github.com/ZacxDev/muster/internal/sessionwake"
	"github.com/ZacxDev/muster/internal/signinreq"
	"github.com/ZacxDev/muster/internal/sse"
	"github.com/ZacxDev/muster/internal/stepup"
	"github.com/ZacxDev/muster/internal/suggest"
	"github.com/ZacxDev/muster/internal/ui"
	"github.com/ZacxDev/muster/internal/updatecheck"
	"github.com/ZacxDev/muster/internal/updatelock"
	"github.com/ZacxDev/muster/internal/uploads"
	"github.com/ZacxDev/muster/internal/usageping"
	"github.com/ZacxDev/muster/internal/waitdone"
)

const (
	// sseBuffer is the per-subscriber event buffer of the broadcast bus.
	sseBuffer = 16

	// retentionInterval is the daily prune of the task-side domains.
	retentionInterval = 24 * time.Hour

	// readHeaderTimeout bounds how long a client may take to send its headers.
	// Without it a slow-loris holds a connection open indefinitely.
	readHeaderTimeout = 10 * time.Second

	// shutdownDrainTimeout bounds the in-flight-request drain on SIGTERM.
	shutdownDrainTimeout = 10 * time.Second

	// pushDrainTimeout bounds the wait for outstanding notification fan-outs
	// AFTER the HTTP drain. It is a FRESH budget rather than the drain's
	// leftovers: reusing an expired context would make this step a silent no-op
	// in exactly the case it matters, which is the failure shape the permission
	// router's own exit path records against reusing a drain context.
	pushDrainTimeout = 5 * time.Second

	// askSuggestDrainTimeout bounds the wait for asks' suggestion generations
	// (and the re-push each starts) at shutdown, before the push drain.
	askSuggestDrainTimeout = 3 * time.Second

	// kickoffDrainTimeout bounds the wait for the kickoff deliverer to RECORD the
	// turns SIGTERM cancelled (agentkickoff.Deliverer.Done). A cancelled turn returns
	// at once and its record is one UPDATE, so this is slack, not a turn budget.
	// 10 + 5 + 10 = 25 s, inside Kubernetes' default 30 s
	// terminationGracePeriodSeconds — past that the kubelet SIGKILLs and nothing
	// is recorded at all.
	kickoffDrainTimeout = 10 * time.Second

	// terminalDrainTimeout bounds the wait for open agent terminals to end and
	// RELEASE their tmux clients (api.Server.EndTerminals). It runs CONCURRENTLY
	// with the HTTP drain, so it adds nothing to the 25 s above while it is no
	// longer than shutdownDrainTimeout. It is the release's own budget: a
	// terminal ends at once on cancel, and the release is one short exec.
	terminalDrainTimeout = agentprovision.TerminalReleaseTimeout
)

// Main is the server role: what the muster-server binary's main() did, with
// argv[1:] passed in rather than read from os.Args. `muster server …`, the
// cmd/muster-server shim and a binary invoked as muster-server all call it
// with the same arguments, so every subcommand and flag means the same thing
// under each name. It returns the process's exit code.
func Main(args []string) int {
	// `muster server version`: the version this server reports on /health
	// (internal/api.BuildVersion, stamped at build time). Needs no database
	// and no configuration, so a build can check its own stamp.
	if len(args) == 1 && args[0] == "version" {
		fmt.Fprintf(os.Stdout, "muster-server %s\n", api.BuildVersion)
		return 0
	}
	// `muster-server compose-init` (secretfiles.go): the one-shot of the
	// Compose files from before the server generated its own secrets. Kept, as
	// it was, so an older docker-compose.yml runs a newer image.
	if len(args) > 0 && args[0] == "compose-init" {
		return runComposeInit(args[1:], osGetenv, os.Stdout, os.Stderr)
	}
	// Every _FILE twin resolved (secretfiles.go), for every command below: the
	// mirror-token admin and the account commands need DATABASE_URL as much as
	// the server does. With MUSTER_STATE_DIR, a generated secret's _FILE
	// defaults to its file there (bootsecrets.go), for every command alike.
	envWithPaths := osGetenv
	if dir := strings.TrimSpace(osGetenv(envStateDir)); dir != "" {
		envWithPaths = bootSecretPaths(osGetenv, dir)
	}
	getenv, err := withSecretFiles(envWithPaths)
	if err != nil {
		fmt.Fprintf(os.Stderr, "config: %v\n", err)
		return 1
	}
	if len(args) > 0 && args[0] == "show-secret" {
		return runShowSecret(args[1:], envWithPaths, os.Stdout, os.Stderr)
	}
	// `muster-server healthcheck` (selfcmds.go): no database, no configuration.
	// Before the account-command catch-all below, which would otherwise read it
	// as an unknown account command.
	if isHealthcheck(args) {
		return runHealthcheck(context.Background(), getenv, os.Stdout, os.Stderr)
	}
	// `muster-server mirror …` is the operator's mirror-token admin, run where
	// the server's DATABASE_URL is (e.g. `kubectl exec` into the muster pod).
	if len(args) > 0 && args[0] == "mirror" {
		return runMirrorCLI(context.Background(), args[1:], getenv, os.Stdout, os.Stderr)
	}
	// `muster server host-token …`: the same admin under the name the one
	// binary gives it (docs/design/three-components.md); `mirror token …`
	// stays.
	if len(args) > 0 && args[0] == "host-token" {
		return runMirrorCLI(context.Background(), append([]string{"token"}, args[1:]...), getenv, os.Stdout, os.Stderr)
	}
	// `muster server db rls-off|rls-on` (db_cmd.go): muster-migrate's
	// row-level-security rollback, against the server's own DATABASE_URL.
	if len(args) > 0 && args[0] == "db" {
		return runDBCommand(args[1:], getenv, os.Stdout, os.Stderr)
	}
	// `muster-server vapid generate`: mint muster's Web Push keypair. Needs no
	// database and no configuration.
	if len(args) > 0 && args[0] == "vapid" {
		return runVAPIDCLI(args[1:], os.Stdout, os.Stderr)
	}
	// `muster server demo-seed reset|ensure|ask` (internal/demoseed,
	// docs/demo.md): a public demo's invented content, run by an operator's
	// CronJob from this image. It refuses any database not named …_demo,
	// before it connects. Its ask runs
	// the agents' tools in-process (demoseed_cmd.go), so it reads the server's
	// whole configuration, the VAPID keys among it.
	if len(args) > 0 && args[0] == "demo-seed" {
		return demoseed.Main(args[1:], getenv, os.Stdout, os.Stderr, demoSeedTools(getenv, os.Stderr))
	}
	logger := log.New(os.Stdout, "", log.LstdFlags|log.LUTC)

	// One-shot account commands (`muster-server invite --claim-admin`,
	// `muster-server user disable <id>`): run and exit. See accounts_cmd.go.
	if len(args) > 0 {
		return runAccountCommand(context.Background(), args, getenv, os.Stdout, os.Stderr)
	}

	// The server's own secrets (bootsecrets.go): with MUSTER_STATE_DIR, each
	// missing one is generated once, after the whole configuration is checked
	// against the result and before anything reads it. A refusal writes nothing.
	getenv, generated, err := ensureBootSecrets(osGetenv)
	if err != nil {
		logger.Fatalf("config: %v", err)
	}
	if line := generated.logLine(); line != "" {
		logger.Print(line)
	}

	cfg, err := loadConfig(getenv)
	if err != nil {
		logger.Fatalf("config: %v", err)
	}
	if err := cfg.validate(); err != nil {
		logger.Fatalf("config: %v", err)
	}
	// DATABASE_URL_FILE beside DATABASE_URL: the login to fall back on
	// (dbconnect.go, connectDatabase).
	if cfg.DatabaseFallback, err = databaseFallback(osGetenv, os.ReadFile); err != nil {
		logger.Fatalf("config: %v", err)
	}

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	// Tracing (internal/telemetry): on only when an OTLP endpoint is set.
	// BEFORE buildApp: the pool's query tracer and the handler's server spans
	// are decided when they are built.
	flushTraces, tracingErr := telemetry.Setup(ctx, osGetenv, telemetry.Options{Service: "muster-server", Version: api.BuildVersion, Logger: logger})
	if tracingErr != nil {
		logger.Printf("telemetry: tracing stays off: %v", tracingErr)
	}
	defer func() { _ = flushTraces(context.Background()) }()
	db.SetQueryTracer(telemetry.QueryTracer())

	app, err := buildApp(ctx, cfg, logger)
	if err != nil {
		logger.Fatalf("startup: %v", err)
	}
	defer app.Close()
	// A boot step that failed without stopping the server is the error
	// log's (it exists only now, with the database).
	if tracingErr != nil {
		errlog.Report(errlog.Event{Source: errlog.SourceServer, Kind: "boot.telemetry", Message: tracingErr.Error(), Location: "telemetry.Setup"})
	}

	if err := app.Run(ctx, nil); err != nil {
		logger.Fatalf("http server error: %v", err)
	}
	logger.Print("shutdown complete")
	return 0
}

// app is the assembled service: every store, the HTTP server, and the teardown
// for whatever was opened to build it.
type app struct {
	cfg    config
	logger *log.Logger
	srv    *api.Server
	http   *http.Server
	// errorLog is the error log's recorder and errorStore its table
	// (internal/errlog): with a database, always. nil without one.
	errorLog   *errlog.Recorder
	errorStore errlog.Store
	// errorReporter sends the error log to an intake (errorreport.go): nil
	// — the default — unless MUSTER_ERROR_REPORT_URL is set.
	errorReporter *errlog.Reporter
	// connect is the second listener that serves ONLY the agent-facing connector
	// surface (api.OnlyConnectSurface); nil unless MUSTER_CONNECT_PORT is set.
	connect *http.Server
	// browser is the listener gotrue mode serves browser sessions on
	// (api.BrowserListener); nil unless MUSTER_BROWSER_PORT is set.
	browser *http.Server
	// metrics is the listener that serves /metrics and nothing else
	// (api.MetricsHandler); nil unless MUSTER_METRICS_PORT is set. /metrics is
	// on no other listener.
	metrics *http.Server
	// pagesPublic is the listener that serves share links and nothing else
	// (api.PagesPublicSurface); nil unless MUSTER_PAGES_PUBLIC_LISTEN is set.
	pagesPublic *http.Server
	pool        *pgxpool.Pool
	// officers is the officer runtime's wake loop; nil when MUSTER_OFFICERS
	// declares none.
	officers *officers.Reconciler
	// officerPools pushes the declared officers' pools to their HQ
	// (api.Server.OfficerPoolsReporter); nil without officers.
	officerPools interface{ Run(context.Context) }
	// gw is the agent gateway, nil when none is built; kept so a booted test
	// can read the account it marks for an agent (AccountOf).
	gw *agentgateway.Gateway
	// kickoff delivers dispatched agents' first turns; nil when no gateway is
	// built. See buildKickoffDeliverer.
	kickoff *agentkickoff.Deliverer
	// status promotes provisioning agents to running once their instance is
	// ready; nil when no provisioner is configured. See buildStatusPromoter.
	status *agentstatus.Promoter
	// ccUsage is the Claude account usage poller (nil: MUSTER_CC_USAGE_POLL off).
	ccUsage *ccusage.Poller
	// chiefReapplied is closed when the boot re-apply of a running Compose
	// chief is done; nil without the Compose chief runtime.
	chiefReapplied <-chan struct{}
	// askSweepEvery and jobReapEvery override the question-store sweep and job
	// reaper intervals; zero (production) means the default. Tests set them on
	// their own app — see askSweepInterval for why they are not package vars.
	askSweepEvery time.Duration
	jobReapEvery  time.Duration
	// pluginsBound is whether a live plugin was bound to an officer at boot
	// (pluginsBoundAtBoot): with no agent gateway, whether anything delivers
	// a plugin message (the plugins feature's state).
	pluginsBound bool
	// usagePing is the anonymous daily heartbeat (usageping.go); nil when it
	// is off (MUSTER_USAGE_PING=off, DO_NOT_TRACK, or no database).
	usagePing *usageping.Pinger
	// updateCheck asks GitHub for the latest release (updatecheck.go); nil
	// when it is off.
	updateCheck *updatecheck.Checker
}

// buildApp wires the whole service from cfg WITHOUT binding a port.
//
// 🔴 THE SPLIT BETWEEN THIS AND Run IS WHAT MAKES "IT SERVES" TESTABLE RATHER
// THAN ASSERTED. A main() that assembles and listens in one function can only be
// checked by reading it, and reading it is exactly what produced the claim this
// binary exists to correct.
//
// ⚠ A config with no DSN is accepted here and refused by config.validate. See
// the note there; the assembly path and the deployment policy are separate
// claims and the boot test needs the first without the second.
// buildPushService is muster's own Web Push over pool: the store carries the
// ONE allowlist (the browser push services plus MUSTER_PUSH_EXTRA_HOSTS),
// which the service re-checks at every send.
func buildPushService(cfg config, pool *pgxpool.Pool, logger *log.Logger) *push.Service {
	return push.NewService(push.NewPG(pool).WithAllowlist(cfg.pushAllowlist()), push.NewWebpushPusher(cfg.vapid()),
		cfg.vapid(), logger)
}

func buildApp(ctx context.Context, cfg config, logger *log.Logger) (*app, error) {
	if logger == nil {
		logger = log.Default()
	}

	bus := sse.New(sseBuffer)

	// Frontend RUM. An empty MUSTER_FARO_URL disables it entirely (no script
	// tags rendered), which is the local and test default. The API key is
	// client-public by design — it gates the public Faro collect endpoint only.
	//
	// With MUSTER_FARO_UPSTREAM the page posts to muster's own relay route
	// (same-origin; api.FaroRelayPath) and the relay forwards to the receiver,
	// so no LAN address and no key reach the browser.
	ui.SetFaroConfig(cfg.faroSettings(api.BuildVersion))
	// The update pill's "Update <this build> → <new>".
	ui.SetBuildVersion(api.BuildVersion)
	// The operator's own hosts: their icons by name. Checked
	// by loadConfig; installed here, before any page is rendered.
	if err := ui.SetHostPreferences(cfg.HostPrefs); err != nil {
		return nil, fmt.Errorf("host preferences: %w", err)
	}
	// Without this the page's connect-src stays 'self' and every telemetry send
	// is blocked by CSP, silently, in the browser only. The relay is 'self'
	// already, so it needs none.
	if cfg.FaroUpstream == "" {
		api.SetTelemetryConnectSrc(cfg.FaroURL)
	}

	metrics.BuildInfo.WithLabelValues(api.BuildVersion).Set(1)

	a := &app{cfg: cfg, logger: logger}

	// MUSTER_CHECKOUT_WAIT_TIMEOUT. Written only when set, so a test that builds
	// an app with the default never writes the package variable a running
	// deliverer reads.
	if cfg.CheckoutWaitTimeout > 0 {
		agents.SetCheckoutWaitTimeout(cfg.CheckoutWaitTimeout)
	}

	// The permission router client. nil when unconfigured, and every method on a
	// nil client answers router.ErrNotConfigured rather than a zero value — see
	// that package's header for why the distinction is load-bearing.
	port := router.NewPort(router.Config{
		BaseURL: cfg.RouterURL,
		Token:   cfg.RouterToken,
		Actor:   cfg.RouterActor,

		ActorHeader: cfg.RouterActorHeader,
		TokenHeader: cfg.RouterTokenHeader,
	})

	ext := api.Extensions{
		LegacyProvenanceHeaderPrefix: cfg.LegacyProvenancePrefix,
		TagAutoDispatch:              cfg.TagAutoDispatch,
		PluginAutostart:              cfg.PluginAutostart,
		AgentsIdleAfter:              cfg.AgentsIdleAfter,
		// Every door that sets an agent's model checks it against OpenRouter's
		// catalogue (internal/api model_validate.go) — the cache the dispatch
		// form's model picker already reads.
		ModelCatalog: api.OpenRouterCatalog(),
		// 🔴 THE SAME FIELD THE DRIVER GETS, AND THAT IS THE WHOLE POINT.
		// k8sDriverConfig hands cfg.AgentNamespacePrefix to the driver as
		// k8s.Config.NamespacePrefix (where the instance goes); this hands the same
		// field to the row-writing path (what agents.namespace records). They used
		// to be a config field and a hardcoded constant, which disagreed in
		// production and told nobody. api.Extensions.defects refuses to serve if
		// this line is ever dropped, because an empty prefix beside a wired
		// Provisioner reproduces that defect exactly.
		AgentNamespacePrefix: cfg.AgentNamespacePrefix,
		PublicURL:            cfg.PublicURL,
		PagesPublicURL:       cfg.PagesPublicURL,
		PluginOrigins:        cfg.PluginOrigins,
		ClientAddr:           cfg.clientAddrPolicy(),
	}

	if cfg.Database != "" {
		pool, source, err := connectDatabase(ctx, cfg, logger)
		if err != nil {
			return nil, fmt.Errorf("db connect: %w", err)
		}
		a.pool = pool
		ext.DatabaseSource = source
		if cfg.NoMigrate {
			if err := db.CheckCurrent(ctx, pool); err != nil {
				a.Close()
				return nil, err
			}
		} else if err := db.Migrate(ctx, pool, logger); err != nil {
			a.Close()
			return nil, fmt.Errorf("db migrate: %w", err)
		}

		// 🔴 THE NOTES STORE IS WRAPPED, NOT RAW. notes.WithStatusLogging is the
		// one choke point that logs every task-status transition (id, old, new,
		// writer) and raises a WARNING on a lifecycle downgrade — the shape that
		// silently ate a task's completion upstream with no trace in any log.
		// Unwrapping it here re-opens that blind spot for every writer at once.
		ext.Notes = notes.WithStatusLogging(notes.NewPG(pool), logger)
		ext.Agents = agents.NewPG(pool)
		// A started agent's outcome (migration 0088, internal/agentoutcome):
		// done / failed / stuck, pushed once per change; RunAgentWatchdog sweeps it.
		ext.Outcomes = agentoutcome.NewPG(pool)
		ext.AgentWatchdog = cfg.AgentStuck
		ext.AgentSleep = cfg.AgentSleep
		// The request Principal's role comes from users.role (accounts PR 3b);
		// without this store only user 1 would be admin, by fallback.
		ext.Users = users.NewPG(pool)
		// Personal API tokens (accounts PR 6): mst_… on the machine tier.
		ext.APITokens = apitokens.NewPG(pool)
		// Paired phones (migration 0039): the Android app's mdv_ credential on
		// /api/device/*, and Account → Devices.
		ext.Devices = devices.NewPG(pool)
		// Sign in with the muster app (migration 0174): a phone that is signed
		// in approves a browser's sign-in by scanning its QR code.
		ext.SignInRequests = signinreq.NewPG(pool)
		ext.AllowPINKeys = cfg.AndroidAllowPINKeys
		ext.NotifyLinkHosts = cfg.notifyLinkHosts()
		// Browser flows (migration 0012): the owner-scoped job queue and the
		// per-host runner tokens. Always on with a database: with no runner
		// token minted, nothing ever claims a job and each one expires.
		ext.Flows = flows.NewPG(pool).WithAgentDenyWords(cfg.FlowAgentDenyWords)
		// The per-user pins the session switcher sets (migration 0017).
		ext.Pins = pins.NewPG(pool)
		// The per-user session tags (internal/sessiontags): ⋯ → Tags…, the headers, the search.
		ext.SessionTags = sessiontags.NewPG(pool)
		// The per-user recently viewed entries (migration 0018): the switcher's Recent.
		ext.Recents = recents.NewPG(pool)
		// The Asks page's Done of a waiting window (migration 0243).
		ext.WaitDone = waitdone.NewPG(pool)
		// The server-side send queue (migration 0019); RunSendQueue delivers it.
		ext.SendQueue = sendqueue.NewPG(pool)
		ext.SendQueueIdle = cfg.SendQueueIdle
		// Session focus (migration 0020). Its summarizer is wired below, once
		// the credential plane that decides whose OpenRouter key it spends exists.
		ext.Focus = focus.NewPG(pool)
		// The attention queue's explicit asks (migration 0023); RunAttentionSweep expires them.
		ext.Attention = attention.NewPG(pool)
		// Shareable pages (migration 0116): off unless MUSTER_PAGES=1.
		if cfg.Pages {
			ps := pages.NewPG(pool)
			// A page's one reusable link keeps its token sealed under a key
			// derived from the connector key (internal/pages seal.go). Without
			// that key, every link is hash-only and its address is shown once.
			if len(cfg.ConnectorEncKey) > 0 {
				if _, err := ps.WithLinkKey(cfg.ConnectorEncKey); err != nil {
					a.Close()
					return nil, fmt.Errorf("page link store: %w", err)
				}
			}
			ext.Pages = ps
		}
		// A mirrored session's share links (migration 0211): served only
		// beside the mirror plugin (api.Server.sessionSharesOn).
		ext.SessionShares = sessionshare.NewPG(pool)
		// The ask log (migration 0089): off unless MUSTER_ASK_LOG=1.
		if cfg.AskLog.On {
			ext.AskLog = &api.AskLog{Store: asklog.NewPG(pool), TextTTL: cfg.AskLog.TextTTL, JevAtCapture: cfg.AskLog.JevAtCapture}
		}
		// The machine job API (migration 0037). A job's turn runs inside the
		// process that started it; the queue is the table, so what a dead
		// process left queued is run by the reaper's pass (startBackgroundLoops
		// → RunJobReaper, which also dispatches), and what it left running is
		// failed only once it is past its own deadline. NOT here at boot:
		// during a rolling update the old pod is still running its jobs while
		// this one boots.
		ext.Jobs = jobs.NewPG(pool)

		if cfg.connectorStoreConfigured() {
			cs, err := connectors.NewPG(pool, cfg.ConnectorEncKey)
			if err != nil {
				a.Close()
				return nil, fmt.Errorf("connector store: %w", err)
			}
			ext.Connectors = cs
		}

		// The GitHub App, when configured, is muster's GitHub identity: every
		// connected-repository check reads its installation repositories
		// (api/github_source.go), and it backs the `github`
		// connector — presented through the SAME connector store, so the agent's
		// status route, the request card, the approve route and the proxy all see
		// one connector (connectors.WithVirtual). validateConnectors refuses an App
		// without a connector store; buildApp only skips the wrap.
		if cfg.GitHubAppID != 0 {
			gapp, err := githubapp.New(githubapp.Config{AppID: cfg.GitHubAppID, PrivateKey: cfg.GitHubAppKey,
				Accounts: cfg.GitHubAppAccounts, Access: cfg.GitHubAppAccess, Logger: logger})
			if err != nil {
				a.Close()
				return nil, fmt.Errorf("github app: %w", err)
			}
			// MUSTER_TEAMS_ON_GITHUB_APP: every id must be a team, read before
			// the App is lent to it (checkTeamsOnGitHubApp).
			appTeams, err := checkTeamsOnGitHubApp(ctx, users.NewPG(pool), cfg.TeamsOnGitHubApp)
			if err != nil {
				a.Close()
				return nil, err
			}
			if len(appTeams) > 0 {
				logger.Printf("team GitHub App: ON — %s: these teams' agents may use the deployment's GitHub App "+
					"(a manager approves each repository once): %s", envTeamsOnGitHubApp, teamListLine(appTeams))
			}
			ext.GitHubApp = gapp
			ext.GitHubAppTeams = cfg.TeamsOnGitHubApp
			// The fleet reader's pull-request states (internal/api fleet_read.go):
			// the App's own server-side read, behind the reader's two-minute cache.
			ext.FleetPRStates = gapp
			if ext.Connectors != nil {
				// Admins, and the listed teams' own agents: the App is the
				// deployment's (connectors.WithVirtual). ONE predicate,
				// githubapp.Admits, which api's githubApp also applies.
				ext.Connectors = connectors.WithVirtual(ext.Connectors, gapp, githubapp.Admits(cfg.TeamsOnGitHubApp))
			}
			// Backgrounded: a boot that blocks on a third party is a boot that
			// party's outage can stop. Its outcome is logged and
			// recorded as the App's problem (the request and agent cards show it).
			go checkGitHubApp(ctx, gapp, logger)
		}

		// The kube-read connector (officer_kube_read, internal/kuberead) is
		// presented through the same store when an officer declares `kube`,
		// so its instances' requests for it are filed and approved by hand
		// like any connector grant. It holds no credential and has no HTTP
		// face: the proxy refuses it. Wrapped OVER the App's (VirtualOf
		// looks through both).
		if ext.Connectors != nil && declaresKube(cfg.Officers) {
			ext.Connectors = connectors.WithVirtual(ext.Connectors, connectors.KubeReadVirtual(), authz.IsAdmin)
		}
		// The internal_http connectors (MUSTER_INTERNAL_HTTP_CONNECTORS): each
		// presented through the same store, to admins' agents only, so a
		// request for one is filed and approved by hand like any connector
		// grant. Only internal_http_request reaches them; the proxy refuses them.
		if ext.Connectors != nil {
			ext.Connectors = withInternalHTTP(ext.Connectors, cfg.InternalHTTP, logger)
		}
	}

	// 🔴 THE ASSIGNMENT IS TWO STEPS, AND THE nil-CHECK IS NOT PEDANTRY. Assigning
	// a typed nil pointer to an interface field produces a NON-nil interface
	// holding a nil pointer, so `s.ext.Provisioner == nil` in
	// api.requireLifecycleProvisioner would be FALSE and every lifecycle route
	// would sail past the wrapper into a nil-pointer method call — a panic in a
	// goroutine instead of a 503 at the door. buildProvisioner returns a concrete
	// *agentprovision.Adapter precisely so this is checkable here rather than
	// invisible behind an interface return.
	//
	// ⚠ AND IT IS NOW TWO ASSIGNMENTS FROM ONE CALL, FOR THE SAME REASON: a nil
	// *agentgateway.Gateway assigned into ext.Gateway would make
	// api.requireGatewayProvisioner's nil check false and turn a 503 into a
	// nil-pointer dereference inside a chat handler.
	// The claude-code kind's account pool, over the same database. nil when that
	// kind is not enabled — and a claude-code deployment with no database is
	// refused here (buildClaudePool), before any agent tier is built.
	var marks ccpool.Store
	if a.pool != nil {
		marks = ccpool.NewPG(a.pool)
	}
	//
	// 🔴 THE CREDENTIAL PLANE IS BUILT ONCE AND HANDED TO ALL THREE CONSUMERS —
	// the pool (as its account Source), the dispatch form (kindSet) and the pod
	// builder (agentprovision, through credResolver) — so "whose credentials"
	// is one decision, not three that could disagree. Members' credentials live
	// in the per-owner store, sealed under a key derived from the connector key;
	// with no such key there is no store, and every member has no credential
	// (their kinds are refused; the environment is never lent to them).
	var personal credentials.Personal
	var roles credentials.RoleReader
	var credStore *credentials.PGStore
	if a.pool != nil {
		roles = users.NewPG(a.pool)
		if len(cfg.ConnectorEncKey) > 0 {
			cs, err := credentials.NewPG(a.pool, cfg.ConnectorEncKey)
			if err != nil {
				a.Close()
				return nil, fmt.Errorf("credential store: %w", err)
			}
			credStore, personal = cs, cs
		}
	}
	// MUSTER_TEAMS_ON_SERVER_POOL: every id must be a team, read before the
	// plane lends the pool to it (checkTeamsOnServerPool).
	var namer teamNamer
	if a.pool != nil {
		namer = users.NewPG(a.pool)
	}
	poolTeams, err := checkTeamsOnServerPool(context.Background(), namer, cfg.TeamsOnServerPool)
	if err != nil {
		a.Close()
		return nil, err
	}
	if len(poolTeams) > 0 {
		logger.Printf("team server pool: ON — %s: these teams' Claude Code agents run on the server's Claude pool: %s",
			envTeamsOnServerPool, teamListLine(poolTeams))
	}
	plane, err := buildCredentialPlane(cfg, personal, roles, logger)
	if err != nil {
		a.Close()
		return nil, fmt.Errorf("credential plane: %w", err)
	}
	if credStore != nil {
		ext.Credentials = credentialPage{PGStore: credStore, plane: plane}
	}
	// The Claude account usage poller (internal/ccusage): the environment
	// pool, as its owner (plane.EnvPoolOwner, the owner its marks are kept
	// under), read through the plane (the one place tokens come
	// from), every MUSTER_CC_USAGE_POLL_INTERVAL. Off unless MUSTER_CC_USAGE_POLL.
	if reason := cfg.ccUsageRefusal(a.pool != nil); reason != "" {
		a.Close()
		return nil, errors.New(reason)
	}
	if cfg.CCUsage.On {
		a.ccUsage = &ccusage.Poller{Source: plane, Store: ccusage.NewPG(a.pool),
			Fetch:    ccusage.HTTPFetcher{Client: &http.Client{Timeout: 15 * time.Second}},
			Interval: cfg.CCUsage.Interval, Logger: logger}
		ext.CCUsageInterval = cfg.CCUsage.Interval
	}
	// The focus summarizer: ScaleDown through OpenRouter, on the OWNER's
	// OpenRouter key exactly as that owner's gateway pods get it (the plane: the
	// environment's for an admin, the member's own otherwise, none refused).
	if ext.Focus != nil {
		ext.FocusSummarizer = focusSummarizer(cfg, plane)
		ext.FocusRetention = cfg.FocusRetention
	}
	// An officer type's charter summary (internal/api charter_summary.go):
	// the same client, model and per-owner key as focus, wherever there is a
	// database for the officer store to keep it in — unless
	// MUSTER_CHARTER_SUMMARY=off.
	if a.pool != nil && !cfg.CharterSummaryOff {
		ext.CharterSummarizer = focusSummarizer(cfg, plane)
		if e2eCharterSummarizer != nil {
			// 🔴 ONLY A `-tags e2eterm` BUILD: the browser suite's fake model.
			if cs := e2eCharterSummarizer(cfg.FocusModel); cs != nil {
				ext.CharterSummarizer = cs
			}
		}
	}
	// Suggested replies: the same per-owner OpenRouter key as focus, through
	// the same plane — no new credential. MUSTER_SUGGEST=off kills them
	// everywhere. With a database each user's own toggle governs, OFF until
	// they turn it on (suggest.DefaultDisabled). With no database nobody can
	// choose, so they are off unless MUSTER_SUGGEST=on turns them on for
	// everyone (On; it changes nothing when there is a database).
	ext.Suggest = &suggest.Engine{Off: cfg.SuggestOff, On: cfg.SuggestOn, Logger: logger,
		Gen: &suggest.OpenRouter{Key: plane.OpenRouterKey, Missing: credentials.IsNoCredential, Model: cfg.SuggestModel}}
	if e2eSuggestGen != nil {
		// 🔴 ONLY A `-tags e2eterm` BUILD: the browser suite's fake model.
		if g := e2eSuggestGen(cfg.SuggestModel); g != nil {
			ext.Suggest.Gen = g
		}
	}
	if a.pool != nil {
		ext.Suggest.Prefs = suggest.NewPGPrefs(a.pool)
		// The counts and the auto-pause survive a restart (migration 0049).
		ext.Suggest.Usage = suggest.NewPGUsage(a.pool)
	}
	// An ask's headline summary (migration 0220; internal/api
	// ask_headline.go): the same per-owner OpenRouter key, its own (small)
	// model, and only for an owner who turned suggested replies on — the
	// question's text leaves muster for OpenRouter just as a suggestion's
	// input does. MUSTER_ASK_HEADLINES=off kills it everywhere.
	ext.AskHeadlines = &suggest.Headliner{Off: cfg.AskHeadlinesOff, Logger: logger, OptedIn: ext.Suggest.OwnerOptedIn,
		Gen: &suggest.OpenRouter{Key: plane.OpenRouterKey, Missing: credentials.IsNoCredential, Model: cfg.AskHeadlineModel}}
	if a.pool != nil {
		// The chief's per-user on/off toggle (migration 0060). Off by default
		// for a user with no chief agent; see internal/api chief_toggle.go.
		ext.ChiefPrefs = chiefpref.NewPG(a.pool)
		// THE CHIEF ON A HOST (MUSTER_CHIEF_RUNTIME=host; api chief_host.go,
		// migration 0207): the machine each user chose and its spawn record.
		// Unset, ext.ChiefHost stays nil and nothing of the host chief is
		// offered anywhere: the opt-in is this one field.
		if cfg.chiefOnHost() {
			ext.ChiefHost = chiefpref.NewPG(a.pool)
			how := envChiefRuntime + "=" + chiefRuntimeHost
			if cfg.ChiefRuntimeDefaulted {
				how += ", the default with no " + envAgentProvisioner + "; " + envChiefRuntime + "=" + chiefRuntimeNone + " turns it off"
			}
			logger.Printf("chief runtime: HOST (%s) — each user chooses one of their machines under Account → Chief, "+
				"and muster starts their chief there as a tmux window, as that machine's user", how)
		}
		// Each user's notification preferences (migration 0094): off for
		// everyone until they turn one on; see internal/api notify_prefs.go.
		ext.NotifyPrefs = notifypref.NewPG(a.pool)
		// Each Claude account's latest utilization (migration 0108), read by
		// GET /api/cc-accounts/usage and Account → Credentials; written only
		// by the poller (MUSTER_CC_USAGE_POLL), below.
		ext.CCUsage = ccusage.NewPG(a.pool)
		// The instance's logo and name (migration 0105): nothing set until an
		// admin uploads on Account → Server appearance; see internal/api branding.go.
		ext.Branding = branding.NewPG(a.pool)
		// Session state's episodes (migration 0073): off unless
		// MUSTER_SESSION_STATE=1, and then independent of the chief's nudges.
		if cfg.SessionState {
			ext.Episodes = sessionstate.NewPG(a.pool)
		}
		// Managed sessions (migration 0272): off unless
		// MUSTER_MANAGED_SESSIONS=1. A day is counted in the zone the owner's
		// browser names, else the morning report's.
		if cfg.ManagedSessions {
			ext.Managed, ext.ManagedZone = managed.NewPG(a.pool), cfg.MorningReportAt.Loc.String()
		}
		// The fleet digest's marks (migration 0148): the "since you last
		// looked" baseline and the Fleet side chat (internal/api fleet_digest.go).
		ext.Fleet = fleet.NewPG(a.pool)
		// The fleet digest (MUSTER_FLEET_DIGEST=1): the card, its routes and
		// fleet_list's fleet fields. Off by default; it needs a database.
		ext.FleetDigest = cfg.FleetDigest
		// A decision wakes the mirrored session it is for (migration 0177,
		// internal/api session_wake.go): through the send queue, when
		// mirroring and the queue are on.
		ext.SessionWakes = sessionwake.NewPG(a.pool)
		// The morning report (MUSTER_MORNING_REPORT=1, migration 0161): one
		// report per owner per day, and its push only with
		// MUSTER_MORNING_REPORT_PUSH=1. Off by default; it needs a database.
		if cfg.MorningReport {
			ext.MorningReport = &api.MorningReport{Store: morning.NewPG(a.pool), Schedule: cfg.MorningReportAt, Push: cfg.MorningReportPush}
		}
		// The chief's stall nudges (migration 0064): off unless
		// MUSTER_CHIEF_NUDGES=1, and then shadow for every owner not listed live.
		if cfg.ChiefNudges {
			ext.ChiefNudges = chiefnudge.NewPG(a.pool)
			// The stall classifier runs on the owner's OpenRouter key, resolved
			// exactly as the focus summarizer's (the credential plane).
			ext.ChiefNudge = &api.ChiefNudges{Idle: cfg.ChiefNudgeIdle, HourlyCap: cfg.ChiefNudgeHourlyCap, Live: cfg.ChiefNudgeLiveOwners,
				NeedsYouLive: cfg.ChiefNudgeNeedsYouLiveOwners, ChiefChatQuotesLive: cfg.ChiefNudgeChiefChatQuotesLiveOwners,
				AskThreshold: cfg.ChiefNudgeAskThreshold,
				Classifier:   &chiefnudge.Classifier{Key: plane.OpenRouterKey, Missing: credentials.IsNoCredential}}
		}
	}
	// The chief's automatic primary rollover (chief_primary_rollover.go): on by
	// default, MUSTER_CHIEF_PRIMARY_ROLLOVER_TOKENS=0 turns it off. Its sweep
	// returns at once without the stores it needs.
	ext.ChiefPrimaryRolloverTokens = cfg.ChiefPrimaryRolloverTokens
	ccPool, err := buildClaudePool(cfg, plane, marks)
	if err != nil {
		a.Close()
		return nil, fmt.Errorf("claude account pool: %w", err)
	}
	ext.Kinds = kindSet{kinds: cfg.agentKinds(), pool: ccPool, plane: plane}
	// The usage poller reads the pool's cooldown for each account, keeps
	// reading an account that is cooling, and clears its rate-limit mark when
	// the live reading shows the account usable again (ccusage.LiveUsable).
	if a.ccUsage != nil {
		if ccPool == nil {
			a.Close()
			return nil, errors.New(envCCUsagePoll + " needs the claude-code account pool, whose rate-limit marks it reads and clears; there is none")
		}
		a.ccUsage.Cooling = ccPool.Cooldown
		a.ccUsage.ClearCooling = ccPool.ClearRateLimit
	}
	prov, gw, err := buildAgentPlaneWith(cfg, ext.Agents, ccPool, plane, logger)
	if err != nil {
		a.Close()
		// "agent plane", not "agent provisioner": this call builds ALL THREE tiers,
		// so a gateway construction failure once booted under a prefix naming the
		// other subsystem — which sends the reader to the provisioner's
		// configuration.
		return nil, fmt.Errorf("agent plane: %w", err)
	}
	if prov != nil && cfg.chiefCompose() {
		ext.ComposeChief = &api.ComposeChief{Credential: composeChiefCredential(cfg, plane), OpenRouterKey: plane.OpenRouterKey,
			Spec: composeSpec(cfg.ChiefSpecDir), StartIfLive: prov.StartIfLive}
	}
	if prov != nil {
		ext.Provisioner = prov
		// The job API's sha checkout and result_path read exec through the
		// same adapter (internal/api jobs.go).
		ext.JobWorkspace = prov
		// The job-lane bypass veto (wireGitHubGrantVeto): after the connector
		// store is built, or boot is refused.
		// A team's chief is told its owner is a team (agentspec.TeamChiefSection).
		if a.pool != nil {
			prov.UseTeamOwner(teamOwnerLookup(users.NewPG(a.pool)))
		}
		if err := wireGitHubGrantVeto(cfg, prov, ext.Connectors); err != nil {
			a.Close()
			return nil, err
		}
		// A job whose pull ref lags its pull request asks GitHub's API for the
		// head (jobPullHeads): through the App when there is one.
		var heads pullStateReader
		if gapp, ok := ext.GitHubApp.(*githubapp.App); ok && gapp != nil {
			heads = gapp
		}
		prov.UsePullHeads(jobPullHeads(heads, github.APIBaseURL))
		// The App's bot as the pods' git author, and which pods reach nothing
		// public (wireAgentPodFacts).
		var bot botIdentity
		if gapp, ok := ext.GitHubApp.(*githubapp.App); ok && gapp != nil {
			bot = gapp
		}
		wireAgentPodFacts(ctx, &ext, prov, bot, logger)
	}
	if gw != nil {
		ext.Gateway = gw
	}
	// The limit-park board (internal/limitpark): only with the usage poller,
	// whose live readings are what make a pane's usage-limit menu stale. The
	// gateway records every usage-limit failure there (a stale menu refusal
	// marks nothing), and the officer runtime restarts an instance whose pane
	// is stuck on one.
	if a.ccUsage != nil && ccPool != nil && gw != nil {
		board := limitpark.New(ccPool.MarksOwner, nil)
		board.Logger = logger
		a.ccUsage.Reading = board.NoteReading
		gw.UseLimitParks(board)
		ext.LimitParks = board
	}
	// The claude-code account failover (internal/ccfailover): with the pool, the
	// lifecycle adapter and the gateway that reports the failures it acts on.
	if f, err := buildAccountFailover(cfg, ccPool, ext.Agents, prov, a.pool, logger); err != nil {
		a.Close()
		return nil, fmt.Errorf("account failover: %w", err)
	} else if f != nil {
		ext.AccountFailover = f
		if gw != nil {
			gw.UseFailover(f)
		}
	}
	// The runtimes a chief session may be started on (MUSTER_CHIEF_SESSION_RUNTIMES;
	// internal/api/session_runtime.go). Empty: the picker is not drawn.
	ext.SessionRuntimes = cfg.ChiefSessionRuntimes
	// The Android app's Digital Asset Links (MUSTER_ANDROID_PACKAGE and
	// MUSTER_ANDROID_CERT_SHA256): nil, /.well-known/assetlinks.json is 404.
	// No database needed: it is configuration, not data. validate has already
	// refused a bad pair.
	assetLinks, err := cfg.assetLinks()
	if err != nil {
		return nil, err
	}
	ext.AssetLinks = assetLinks
	if len(assetLinks) > 0 {
		// The QR sign-in's hand-off to the app names the same package.
		ext.AndroidPackage = cfg.AndroidPackage
	}
	// The Android shell's sign-in origins (MUSTER_ANDROID_SSO_ORIGINS): empty,
	// GET /api/device/web answers `[]`. validate has already refused a bad one.
	ssoOrigins, err := cfg.ssoOrigins()
	if err != nil {
		return nil, err
	}
	ext.SSOOrigins = ssoOrigins
	ext.SessionLiveness = buildSessionLiveness(cfg, port, logger)
	// 🔴 THE ZERO POLICY IS PRODUCTION'S. Only a binary built with the e2e tag
	// sets this hook (e2econnect.go), so a deployable binary cannot be configured
	// to proxy to loopback or over plain HTTP — there is no variable for it.
	if e2eConnectorPolicy != nil {
		ext.ConnectorPolicy = *e2eConnectorPolicy
	}
	// MUSTER_DIAL_DENY_PRIVATE: the postgres connector's dial guard (nil: off).
	ext.DialGuard = cfg.dialGuard()

	// The mirrored-agents plugin: only with MUSTER_MIRROR=1 AND a database (its
	// tokens and rows live there; config.validate already refuses a deployment
	// with no database). Its agents-changed nudge is installed once srv exists.
	// The step-up window (internal/stepup) is process-wide and read by both
	// internal/api and the plugin below, so it is set before either exists.
	// loadConfig already bounded it (and a config built without loadConfig —
	// a test's — leaves it zero, which keeps stepup.DefaultWindow).
	if cfg.StepUpWindow != 0 {
		if err := stepup.SetWindow(cfg.StepUpWindow); err != nil {
			return nil, err
		}
	}
	// The sliding window's cap, after the window (SetMaxAge refuses one
	// shorter than it). Zero keeps stepup.MaxAge's default.
	if cfg.StepUpMaxAge != 0 {
		if err := stepup.SetMaxAge(cfg.StepUpMaxAge); err != nil {
			return nil, err
		}
	}
	// The live heartbeat (internal/ui/live.go) is process-wide too: every
	// stream's server beats at it and every page derives its staleness bounds
	// from it. Zero keeps the default.
	if cfg.LiveHeartbeat != 0 {
		if err := ui.SetLiveHeartbeat(cfg.LiveHeartbeat); err != nil {
			return nil, err
		}
	}
	// The plugin interface: only with MUSTER_PLUGINS=1 AND a database (its
	// tokens and messages are rows). A message is handed to the owner's chief
	// through the agent gateway; with none, messages are stored and stay queued.
	if cfg.pluginsEnabled() {
		// A reply draft is screened with the browser-flow agent screen's list of
		// the deployment's own names (MUSTER_FLOW_AGENT_DENY_WORDS): the same
		// "agent text bound for an outside party" (internal/plugins/drafts.go).
		pluginStore := plugins.NewPG(a.pool).WithAgentDenyWords(cfg.FlowAgentDenyWords)
		ext.Plugins = pluginStore
		// A claude-code chief's CLAUDE.md renders its owner's APPROVED plugin
		// instruction sections (chief_extension; docs/plugins.md#chief-instructions).
		if prov != nil {
			prov.UseChiefPluginSections(chiefSectionsLookup(pluginStore))
		}
		// Session routing (MUSTER_SESSION_ROUTING=1): the same store's routes
		// half, and the allowlist whose routed answers relay without approval.
		if cfg.sessionRoutingEnabled() {
			ext.Routes = pluginStore
			ext.Routing = sessionRouting(cfg)
			// Pull-request routing (MUSTER_PR_MAIL_SENDERS): a review mail from a
			// listed, verified sender goes to the session that authored its PR.
			if len(cfg.PRMailSenders) > 0 {
				ext.PRMail = &api.PRMail{Senders: cfg.PRMailSenders}
				ext.PRSessions = pluginStore
				// A review of a pull request already merged or closed is settled
				// by muster (api/pr_closed.go) — only with the GitHub App, its
				// one source of a pull request's state.
				if gapp, ok := ext.GitHubApp.(*githubapp.App); ok {
					ext.ClosedPRs = &api.ClosedPRs{States: gapp, Store: pluginStore}
				}
			}
			// Resuming an ended session for its mail (MUSTER_MAIL_RESUME_ALLOW):
			// off unless senders are listed; the kill switch is read by the
			// feature itself, so the banner can say it is set.
			if cfg.MailResumeAllow.Owners() > 0 {
				ext.MailResume = &api.MailResume{Allow: cfg.MailResumeAllow, Off: cfg.MailResumeOff}
				ext.MailResumes = pluginStore
			}
		}
		// A fleet-report request (MUSTER_FLEET_REPORT_SENDERS): muster answers a
		// listed, verified sender's request itself. Not gated on session
		// routing: it routes nothing.
		if len(cfg.FleetReportSenders) > 0 {
			ext.FleetReport = &api.FleetReport{Senders: cfg.FleetReportSenders, Paths: cfg.FleetReportPaths, Replies: pluginStore}
		}
		// Task routing (MUSTER_TASK_ROUTING=1): a plugin may hand a task it files
		// to the chief; a non-empty MUSTER_CHIEF_DISPATCH_OWNERS also lets the chief
		// start an agent on one, for the listed owners only. The caps are counted
		// from the same store's audit rows.
		if cfg.TaskRouting {
			ext.TaskRouting = &api.TaskRouting{DispatchOwners: cfg.ChiefDispatchOwners, DispatchModels: cfg.ChiefDispatchModels}
			// The officer lane's caps (MUSTER_OFFICER_DISPATCH_LIVE / _PER_DAY;
			// zero keeps the defaults): counted in the same ledger, apart from
			// the chief's.
			pluginStore.WithOfficerLaneCaps(plugins.LaneCaps{Live: cfg.OfficerDispatchLive, PerDay: cfg.OfficerDispatchPerDay})
			ext.ChiefDispatch = pluginStore
		}
		// The namespaces POST /plugin/v1/tasks files tasks by; validated at boot
		// (config.validate), so this cannot fail on a config that got here.
		if err := notes.SetPluginTaskNamespaces(cfg.PluginTaskNamespaces); err != nil {
			return nil, err
		}
		if gw != nil {
			ext.PluginGateway = gw
		}
	}
	// Session routing WITHOUT the plugin interface (MUSTER_SESSION_ROUTING=1, a
	// database, MUSTER_PLUGINS unset): the plugin store's routes half alone, so
	// the chief can route the owner's own request (route_to_session's text) or a
	// task. ext.Plugins stays nil, so nothing that carries a plugin message is
	// routed: api.messageRoutingOn is false.
	if cfg.sessionRoutingEnabled() && a.pool != nil && ext.Routes == nil {
		ext.Routes = plugins.NewPG(a.pool).WithAgentDenyWords(cfg.FlowAgentDenyWords)
		ext.Routing = sessionRouting(cfg)
	}
	// The chief's token telemetry (internal/chiefusage; the usage page): with
	// a database, always — it records numbers and tags only, owner-scoped.
	if a.pool != nil {
		ext.ChiefUsage = chiefusage.NewPG(a.pool)
		// The answer-attempt log (internal/askattempt; the Answers page): with
		// a database, always — shapes and reason codes, never question or
		// answer text; a failure's pane snapshot redacted and capped.
		ext.AskAttempts = askattempt.NewPG(a.pool)
		// The error log (internal/errlog; the Errors page, docs/errors.md):
		// with a database, always, on this server only. Its recorder is the
		// process's default too, for the chokepoints with no server at hand
		// (a goroutine's or a loop's recovered panic).
		errPG := errlog.NewPG(a.pool)
		a.errorLog, a.errorStore = errlog.NewRecorder(api.BuildVersion, logger.Printf), errPG
		errlog.SetDefault(a.errorLog)
		ext.ErrorLog, ext.ErrorStore = a.errorLog, a.errorStore
		// Opt-in reporting (errorreport.go): nil unless MUSTER_ERROR_REPORT_URL
		// is set. And this server as an intake for other installs' reports:
		// with a database, always (a key of the error-report scope opens it).
		a.errorReporter = buildErrorReporter(cfg, errPG, errlog.NewPGState(errPG), logger)
		ext.ErrorReporter, ext.ErrorIntake = a.errorReporter, errlog.NewPGIntake(errPG)
	}
	var mirrorSvc *mirror.Service
	if cfg.Mirror && a.pool != nil {
		mirrorSvc = mirror.NewService(mirror.NewPG(a.pool), logger)
		ext.Mirror = mirrorSvc
		// The chief's Cairn arc read (MUSTER_FLEET_CAIRN=1): read on each
		// session's own host, so the server holds no Cairn credential.
		ext.FleetCairn = cfg.FleetCairn
		// The mirrored sessions' MCP door (POST /mirror/mcp) checks the same tokens.
		ext.MirrorTokens = mirror.NewPG(a.pool)
	}

	// muster-native Web Push: only with the VAPID triple AND a database (the
	// subscriptions are rows; config.validate refuses a partial triple).
	if cfg.pushConfigured() && a.pool != nil {
		ext.Push = buildPushService(cfg, a.pool, logger)
		// Every push sent is recorded (push_log, migration 0255).
		ext.PushLog = push.NewLogPG(a.pool)
	}

	// Dictation: the message box's microphone, only with MUSTER_STT_TOKEN.
	transcriber, err := buildTranscriber(cfg)
	if err != nil {
		a.Close()
		return nil, fmt.Errorf("dictation: %w", err)
	}
	ext.Transcriber = transcriber

	// File attachments: only with the whole MUSTER_S3_* set, a signing key, a
	// public URL and a database. A partial set is OFF and said so in the
	// banner (logUploadsBanner) — never a refusal to boot.
	ext.Uploads = buildUploads(cfg, a.pool, logger)
	if ext.Uploads != nil {
		checkUploadBucket(ext.Uploads, ext.Pages != nil, logger)
	}
	// Shareable pages keep their files under pages/, which the access key's
	// policy must reach too: proven at boot, or the boot is refused.
	if err := probePagesStore(ctx, ext.Pages != nil, ext.Uploads); err != nil {
		a.Close()
		return nil, err
	}
	// Approved content sets keep their media under plugin-content/ (outside
	// the uploads/ rule's expiry): a lifecycle rule READ from the bucket that
	// expires them refuses the boot; an unreachable store or a key that cannot
	// write there is only a warning (checkContentMediaStore).
	if err := checkContentMediaStore(ctx, ext.Plugins != nil, ext.Uploads, logger); err != nil {
		a.Close()
		return nil, err
	}
	ext.PagesUploadBytes = cfg.PagesUploadBytes
	applyPageAssetCaps(cfg)

	srv := api.New(bus, cfg.authConfig(), logger)
	srv.UseExtensions(ext)
	// The usage pusher (MUSTER_CC_USAGE_PUSH_URL): after each poll cycle the
	// readings, exactly as GET /api/cc-accounts/usage answers the admin, are
	// PUT to the dashboard. parseCCUsagePush refused it without the poller.
	if a.ccUsage != nil && cfg.CCUsage.Push.URL != "" {
		push := cfg.CCUsage.Push
		a.ccUsage.AfterPass = (&ccusage.Pusher{URL: push.URL, Token: push.Token, Logger: logger,
			Client: &http.Client{Timeout: ccusage.PushTimeout},
			Body: func(ctx context.Context, now time.Time) ([]byte, error) {
				// The owner the pass just read (the poller reads the plane's
				// EnvPoolOwner: ccusage.PoolOwned).
				owner, ok := plane.EnvPoolOwner(ctx)
				if !ok {
					return nil, errors.New("the server pool has no owner to read (no enabled admin could be read)")
				}
				return srv.CCUsagePushBody(ctx, owner, push.Instance, now)
			}}).PushAfterPass
	}
	if cfg.goTrueConfigured() && a.pool != nil {
		srv.UseGoTrue(goTrueAuth(cfg, a.pool))
	}
	// Single sign-on (validateOIDC: gotrue mode, the database and the
	// connector key are already required).
	if cfg.OIDC.on() && a.pool != nil {
		w, err := oidcWiring(ctx, cfg, a.pool, logger)
		if err != nil {
			return nil, err
		}
		srv.UseOIDC(w)
	}
	if mirrorSvc != nil {
		// No agent name: a mirrored session is not an agent. The nudge makes the
		// host OWNER's open sidebars re-fetch — and only that owner's: an SSE
		// event reaches its owner's streams alone (accounts PR 3b), so a nudge
		// with no owner would reach nobody.
		mirrorSvc.SetNotify(srv.BroadcastAgentsChangedFor)
		// A window starting (or stopping) to wait on the person changes no
		// card, so the attention queue hears it through its own hook.
		mirrorSvc.SetWaitingNotify(srv.AttentionMirrorChanged)
		// A turn ending (busy → idle) changes no card and no waiting set: the
		// ask log hears every status change through its own hook — and so does
		// a pushed idle stop, ended the moment the owner takes the window back
		// (the hub has one slot; MirrorStatusChanged runs both).
		mirrorSvc.SetStatusNotify(srv.MirrorStatusChanged)
		// A host's own errors, reported over its tunnel, to the error log
		// (internal/api errors.go).
		mirrorSvc.SetHostErrorNotify(srv.MirrorHostError)
		// The host-dispatch reconciler's two inputs (host_dispatch_reconcile.go):
		// every agent-spawned frame, late or not, and every applied listing.
		mirrorSvc.SetSpawnReplyNotify(srv.HostDispatchSpawnReply)
		mirrorSvc.SetListingNotify(srv.HostDispatchListing)
		// And its outcome half (host_dispatch_outcome.go): an opencode
		// dispatch's final reply, and a later turn re-arming a done one.
		mirrorSvc.SetOutcomesNotify(srv.HostDispatchOutcomes)
		// Scheduled host jobs (internal/api hostjobs.go): with a database,
		// each host's declared jobs and each run's result.
		if a.pool != nil {
			srv.EnableHostJobs(hostjobs.NewPG(a.pool))
			mirrorSvc.SetJobsNotify(srv.HostJobsReported)
			mirrorSvc.SetJobResultNotify(srv.HostJobResult)
		}
	}
	// The Lander (lander.go): the merge queue, when it is configured.
	if err := enableLander(cfg, srv, a.pool); err != nil {
		a.Close()
		return nil, err
	}
	// The anonymous usage ping (usageping.go): nil when it is off. Started by
	// startBackgroundLoops.
	var hub *mirror.Hub
	if mirrorSvc != nil {
		hub = mirrorSvc.Hub()
	}
	a.usagePing = buildUsagePinger(cfg, usagePingStore(a.pool), hub, logger)
	// The update check (updatecheck.go): nil when it is off. The UI shows
	// the running version either way; only a check's answer can say a newer
	// one is out. Started by startBackgroundLoops.
	a.updateCheck = buildUpdateChecker(cfg, logger)
	if a.updateCheck != nil {
		srv.UseUpdates(a.updateCheck)
	}
	srv.UseDeployMode(cfg.UsagePingDeploy)
	// One update at a time, server-wide (internal/updatelock): in the audit
	// log with a database; else this process's own.
	if a.pool != nil {
		srv.UseUpdateLock(updatelock.NewPG(a.pool))
	}
	if port.Configured() {
		srv.UseRouter(port)
	}
	// The claude-code approval relay's gate: its OWN field, so a standalone
	// deployment can arm it without UseRouter / session liveness.
	if g := approvalGateFor(cfg); g != nil {
		srv.UseApprovalGate(g)
	}
	if cfg.TaskReapAfter > 0 {
		srv.SetTaskReapAfter(cfg.TaskReapAfter)
	}
	srv.SetAgentReapStoppedAfter(cfg.AgentReapStoppedAfter)
	// The browser telemetry relay (faro_relay.go): off (404) without an upstream.
	srv.SetFaroRelay(cfg.FaroUpstream, cfg.FaroKey)
	if a.pool != nil {
		// Readiness pings the database, so a pod whose Postgres is unreachable is
		// pulled from rotation rather than serving 500s. It runs AFTER the wiring
		// check handleReady performs first; both must pass.
		pool := a.pool
		srv.SetReadyCheck(func(ctx context.Context) error { return db.Ping(ctx, pool) })
	}
	a.srv = srv
	// The officer runtime (docs/officers.md): its wake loop is started by
	// startBackgroundLoops. Refused at boot, like any contradictory
	// configuration, when officers are declared without what they need.
	// The built-in officer store (internal/officers/builtin): on whenever
	// there is a database: the admin API (`muster officer`), the Attention
	// sweep, and officers DECLARED IN THE DATABASE (migration 0136), which the
	// runtime below runs beside MUSTER_OFFICERS' with no restart. Before 0136
	// it needed MUSTER_OFFICERS set; an officer can now be created with none.
	// A host officer spawn's team lending (team sharing phase 3:
	// /officers/spawns, the chief's officer_spawn_share), wherever spawns can
	// be kept.
	if a.pool != nil {
		srv.EnableHostSpawnLending(officers.NewPGHostSpawnStore(a.pool))
	}
	var officerStore *builtin.Store
	if a.pool != nil {
		officerStore = builtin.NewStore(a.pool)
		srv.EnableOfficerStore(officerStore)
	}
	if len(cfg.Officers) > 0 || officerStore != nil {
		ocfg := officersConfig(cfg, prov)
		if a.pool != nil {
			// The LLM proxy's daily budget lives here (migration 0075); an
			// officer that declares `llm` with no database is refused.
			ocfg.LLMStore = llmproxy.NewPGStore(a.pool)
			// The judgement session cap's count lives here too (migration
			// 0082), shared by every replica; a cap with no database is
			// refused.
			ocfg.Sessions = officers.NewPGSessionStore(a.pool)
			// The auto-restart's record (migration 0170): its daily cap,
			// backoff and held notices survive a rollout.
			ocfg.Restarts = officers.NewPGRestartStore(a.pool)
			// A draft officer's review-loop announcements (migration 0119):
			// shared by replicas, kept across a restart.
			ocfg.PRLoops = officers.NewPGPRLoopStore(a.pool)
			// A draft officer's public branches and their items (migration
			// 0138): the only proof a public branch is the officer's.
			ocfg.PublicBranches = officers.NewPGPublicBranchStore(a.pool)
			// A draft officer's creates the open cap held back (migration
			// 0169): the sweep opens them after a restart, on either replica.
			ocfg.PRQueue = officers.NewPGPRQueueStore(a.pool)
			// Which items an officer instance held while a pending connector
			// grant refused it (migration 0148): an approval days later, after
			// a restart or on the other replica, still re-runs them.
			ocfg.ConnectorBlocks = officers.NewPGConnectorBlockStore(a.pool)
			// A builtin officer's type, charter, switch and queue live here
			// too (migration 0118); one declared with no database is refused.
			ocfg.Builtin = officerStore
			// A host officer's spawned sessions (migration 0125,
			// docs/design/officers-on-hosts.md); one declared with no database
			// is refused.
			ocfg.HostSpawns = officers.NewPGHostSpawnStore(a.pool)
		}
		if a.officers, err = srv.EnableOfficers(ocfg); err != nil {
			a.Close()
			return nil, fmt.Errorf("%s: %w", envOfficers, err)
		}
		// The declared pools push (docs/officers.md "Pools to HQ"): run with
		// the background loops, its first push at once.
		if p := srv.OfficerPoolsReporter(); p != nil {
			a.officerPools = p
		}
		// A declared cluster with no allowlist reads nothing (fail closed):
		// say so at startup, so a missing setting is not a silent "off".
		for _, line := range officers.KubeReadDisabled(cfg.Officers) {
			logger.Printf("officers: %s", line)
		}
	}
	// The consumer usage push (MUSTER_CC_CONSUMER_USAGE, docs/officers.md
	// "Consumer usage to HQ"): this muster's non-officer instances' Claude
	// usage, to the pool push's HQ with its token and label. Refused at boot,
	// as parseCCConsumerUsage refused a contradictory configuration, when the
	// server cannot do it.
	if cc := cfg.CCUsage.Consumer; cc.Consumer != "" {
		if _, err := srv.EnableConsumerUsage(api.ConsumerUsageConfig{Consumer: cc.Consumer, Instance: cfg.CCUsage.Push.Instance,
			URL: cc.URL, Token: cfg.CCUsage.Push.Token, HTTPClient: &http.Client{Timeout: ccusage.PushTimeout},
			InstallBeforeStop: beforeStopOn(prov)}); err != nil {
			a.Close()
			return nil, fmt.Errorf("%s: %w", envCCConsumerUsage, err)
		}
	}

	// The Compose chief on the OpenRouter key reaches its model through the
	// LLM proxy (api.EnableChiefLLM): the admin's chief alone, the model
	// pinned, no muster budget (the key's own credit limit is the cap).
	//
	// 🔴 ON COMPOSE THE PROXY ASKS ext.ComposeChief ON EVERY REQUEST: it serves the chief
	// only when composeChiefCredential says OpenRouter (never a chief on its
	// subscription token), on the key the credential plane gives the owner.
	// Without ext.ComposeChief it would serve on ChiefLLM.Key whatever the rule
	// said, so that is a boot refusal.
	//
	// On Kubernetes, MUSTER_CHIEF_LLM=openrouter (chiefllm.go): the admin's
	// chief on MUSTER_AGENT_OPENROUTER_KEY (validateChiefLLM refused boot
	// without it); the spec builder puts that chief's pod on the route by the
	// same rule (chiefLLMRoute).
	if cfg.chiefOnLLMProxy() {
		if cfg.chiefCompose() && ext.ComposeChief == nil {
			a.Close()
			return nil, fmt.Errorf("%s=%s: the Compose chief's credential rule is not wired (no agent provisioner), "+
				"so the LLM proxy could not ask it", envChiefRuntime, chiefRuntimeCompose)
		}
		upstream := chiefLLMUpstream
		if cfg.LLMTestUpstream != "" {
			logger.Printf("llm proxy: 🔴 the chief's upstream is OVERRIDDEN to %s by %s — TEST ONLY: every chief "+
				"request, and the OpenRouter key muster attaches to it, goes there", cfg.LLMTestUpstream, envTestLLMUpstream)
			upstream = cfg.LLMTestUpstream
		}
		// Off Compose the proxy asks the spec builder's own predicate over
		// the same rule (chiefLLMRoute) on every request, so it serves exactly
		// the chief whose pod is built on the route.
		rule := chiefLLMRoute(cfg, plane)
		routed := func(ctx context.Context, ag agents.Agent) (bool, error) {
			return agentprovision.ChiefLLMRouted(ctx, ag, rule)
		}
		if err := srv.EnableChiefLLM(api.ChiefLLM{Model: cfg.ChiefLLMModel, Key: cfg.AgentOpenRouterKey, Upstream: upstream,
			Routed: routed, ClaudeToken: cfg.ChiefClaudeToken != ""}); err != nil {
			a.Close()
			if cfg.chiefCompose() {
				return nil, fmt.Errorf("%s=%s: %w", envChiefRuntime, chiefRuntimeCompose, err)
			}
			return nil, fmt.Errorf("%s=%s: %w", envChiefLLM, chiefLLMOpenRouter, err)
		}
	}

	// The chief's OpenRouter sessions' spend door (chiefsessions.go,
	// api.EnableChiefSessionsLLM): their own key, the daily and per-session
	// caps, and the spend book in the database. Without a database the
	// budget could not survive a restart, so that is a boot refusal.
	if cs := cfg.ChiefSessions; cs.On {
		if a.pool == nil {
			a.Close()
			return nil, fmt.Errorf("%s=1: the chief sessions' budget is kept in the database, and this server has none",
				envChiefSessionsOpenRouter)
		}
		if err := srv.EnableChiefSessionsLLM(api.ChiefSessionsLLM{Key: cs.Key, DailyUSD: cs.DailyUSD, SessionUSD: cs.SessionUSD,
			Store: chiefusage.NewPG(a.pool), FallbackModel: cs.FallbackModel}); err != nil {
			a.Close()
			return nil, fmt.Errorf("%s=1: %w", envChiefSessionsOpenRouter, err)
		}
	}

	if cfg.CodexContainers.On {
		if err := enableCodexContainers(srv, cfg.CodexContainers, cfg.AgentCCBypassTasks, a.pool); err != nil {
			a.Close()
			return nil, err
		}
	}

	// Chat inside a preview (previewchat.go): the minted key, the per-preview
	// cap and the chats live in the database; it needs the viewer plugins.
	if cfg.PreviewChat.On {
		if err := enablePreviewChat(srv, cfg, a.pool, logger); err != nil {
			a.Close()
			return nil, err
		}
	}

	// 🔴 A CLAUDE-CODE AGENT ON THE LLM PROXY MARKS NO SHARED CLAUDE ACCOUNT AND
	// IS FAILED OVER FROM NONE (api.Server.NoClaudeAccount: an officer pool's
	// instance on the proxy, or the chief on the route above): its row still
	// names an account, but the proxy passes an upstream provider's 429 back as
	// it is. Installed here, on the concrete gateway, once: after srv is built
	// and both of its inputs (EnableOfficers, EnableChiefLLM) are set.
	if gw != nil {
		gw.UseNoAccount(srv.NoClaudeAccount)
		// The one rule for whose stale usage-limit menu refusal marks nothing:
		// the agents the wake loop restarts off one (api.Server.LimitRestartable).
		gw.UseLimitRestartable(srv.LimitRestartable)
		a.gw = gw
	}

	// 🔴 THE DELIVERER COMES FROM THE SAME prov AND gw THE ADAPTER'S
	// deliverability was computed from, so "a dispatch is accepted" and "something
	// delivers it" cannot disagree. startBackgroundLoops runs it. It is built after
	// srv so its changes reach open agent pages and sidebars through srv's broadcast.
	if a.kickoff, err = buildKickoffDeliverer(cfg, ext.Agents, prov, gw, srv.BroadcastAgentChanged, srv.OfficerTurnContext, kickoffOutcomes(srv), srv.KickoffTurnTools, logger); err != nil {
		a.Close()
		return nil, fmt.Errorf("kickoff deliverer: %w", err)
	}
	if a.status, err = buildStatusPromoter(cfg, ext.Agents, prov, srv.BroadcastAgentChanged, logger); err != nil {
		a.Close()
		return nil, fmt.Errorf("status promoter: %w", err)
	}

	// The feature registry (features.go): evaluated once, from what was wired.
	if ps, ok := ext.Plugins.(*plugins.PGStore); ok && ext.PluginGateway == nil {
		a.pluginsBound = pluginsBoundAtBoot(ctx, ps, logger)
	}
	feats, err := a.buildFeatures(ext, port)
	if err != nil {
		a.Close()
		return nil, err
	}
	srv.UseFeatures(feats)

	handler := srv.Handler()
	a.http = &http.Server{
		Addr:              net.JoinHostPort("", strconv.Itoa(cfg.Port)),
		Handler:           handler,
		ReadHeaderTimeout: readHeaderTimeout,
	}
	if cfg.ConnectPort != 0 {
		a.connect = &http.Server{
			Addr:              net.JoinHostPort("", strconv.Itoa(cfg.ConnectPort)),
			Handler:           api.OnlyConnectSurface(handler),
			ReadHeaderTimeout: readHeaderTimeout,
		}
	}
	if cfg.BrowserPort != 0 {
		a.browser = &http.Server{
			Addr:              net.JoinHostPort("", strconv.Itoa(cfg.BrowserPort)),
			Handler:           api.BrowserListener(handler),
			ReadHeaderTimeout: readHeaderTimeout,
		}
	}
	if cfg.PagesPublicListen != "" {
		a.pagesPublic = api.NewPagesPublicServer(cfg.PagesPublicListen, handler, cfg.ClientAddr.Header(), readHeaderTimeout)
	}
	if cfg.MetricsPort != 0 {
		a.metrics = &http.Server{
			Addr:              net.JoinHostPort("", strconv.Itoa(cfg.MetricsPort)),
			Handler:           api.MetricsHandler(),
			ReadHeaderTimeout: readHeaderTimeout,
		}
	}

	a.logBanner(ext, port)
	a.logFeatures(feats)
	// 🔴 A RUNNING COMPOSE CHIEF IS RE-APPLIED ON THE CURRENT CONFIG: its spec
	// (the CLI's credential) is built only when it starts, and a .env change
	// restarts muster, not the chief's container (api.ReapplyComposeChiefAtBoot;
	// audit #469 F3). In the background: a boot never waits on it.
	if ext.ComposeChief != nil {
		a.chiefReapplied = srv.ReapplyComposeChiefAtBoot(ctx)
	}
	return a, nil
}

// installSessionOn is prov's session-source installer for the officer
// runtime, or nil when there is no provisioner (EnableOfficers then refuses).
// officersConfig is the officer runtime's configuration from the environment:
// the declared officers, the provisioner's session source and the officer
// image pull Secret. EnableOfficers' database-backed stores are added by the
// caller.
func officersConfig(cfg config, prov *agentprovision.Adapter) api.OfficersConfig {
	return api.OfficersConfig{Officers: cfg.Officers, InstallSession: installSessionOn(prov),
		ImagePullSecret: cfg.OfficerImagePullSecret, AutoRestart: cfg.OfficerAutoRestart,
		// From the provisioner's own spec config: the network an officer's pod
		// is built with. No provisioner, no pod officers (EnableOfficers
		// refuses them): false, the fail-closed answer.
		InstancesReachPublic: prov != nil && prov.OfficerReachesPublicAddresses(),
		// The same spec config: whether a locked pod reaches muster's
		// connect surface, where a chat's file is fetched instead
		// (officer_chat_files.go). No provisioner: false, fail closed.
		InstancesReachConnect: prov != nil && prov.OfficerReachesConnectSurface()}
}

func installSessionOn(prov *agentprovision.Adapter) func(func(agents.Agent) (agentspec.ClaudeCodeSession, bool)) {
	if prov == nil {
		return nil
	}
	return prov.UseClaudeCodeSession
}

// beforeStopOn is prov's pre-stop hook installer for the consumer usage
// collector, or nil when there is no provisioner (EnableConsumerUsage then
// refuses).
func beforeStopOn(prov *agentprovision.Adapter) func(func(context.Context, agents.Agent)) {
	if prov == nil {
		return nil
	}
	return prov.UseBeforeStop
}

// askSweepInterval is how often the question store's expiry runs:
// a.askSweepEvery when set (a test shortens it), else askq.SweepEvery.
//
// 🔴 A FIELD ON THE APP, NOT A PACKAGE VARIABLE. It used to be a package var a
// test overwrote, and the supervised loops of an EARLIER test's app (api.Supervise
// goroutines, not joined when Run returns) read it with no happens-before edge
// to that write: `go test -race` failed main CI on it. Each app now owns its
// interval, so no test can reach another test's loops through it.
func (a *app) askSweepInterval() time.Duration {
	if a.askSweepEvery > 0 {
		return a.askSweepEvery
	}
	return askq.SweepEvery
}

// jobReapInterval is how often the job reaper runs after its boot pass:
// a.jobReapEvery when set (a test shortens it), else api.JobReapInterval. A
// field for the reason askSweepInterval gives.
func (a *app) jobReapInterval() time.Duration {
	if a.jobReapEvery > 0 {
		return a.jobReapEvery
	}
	return api.JobReapInterval
}

// approvalGateFor builds the gate the claude-code approval relay files through:
// a client for MUSTER_APPROVAL_GATE_URL + _TOKEN, asserting RouterActor, or nil
// when they are unset (the relay then answers 503 and prompts fall back to the
// agent's terminal).
//
// 🔴 THERE IS NO FALLBACK TO A CONFIGURED PERMISSION ROUTER'S CLIENT. One existed
// and was deleted (#48 audit round 0): no deployment runs router mode, the
// operator chose standalone, and a second source would be a second credential
// path into the gate for no consumer. A router deployment that wants approvals
// sets these two variables like any other.
//
// 🔴 THE RESULT IS HANDED TO THE SERVER ONLY AS THE RELAY'S api.GatePort
// (Server.UseApprovalGate). It is never passed to UseRouter or
// buildSessionLiveness, so the gate turns on no router behaviour —
// TestTheApprovalGateDoesNotTurnOnRouterBehaviour pins that.
//
// ⚠ A nil api.GatePort, never a typed nil: an unconfigured router.Port inside the
// interface would make the relay call a client that answers ErrNotConfigured on
// every request (a 502 per prompt) instead of the honest 503.
func approvalGateFor(cfg config) api.GatePort {
	if cfg.ApprovalGateURL == "" || cfg.ApprovalGateToken == "" {
		return nil
	}
	if p := router.NewPort(router.Config{
		BaseURL: cfg.ApprovalGateURL, Token: cfg.ApprovalGateToken, Actor: cfg.RouterActor,
		ActorHeader: cfg.RouterActorHeader, TokenHeader: cfg.RouterTokenHeader,
	}); p.Configured() {
		return p
	}
	return nil
}

// sessionRouting is session routing's configuration from cfg: the relay
// allowlist. buildApp wires it when MUSTER_SESSION_ROUTING=1 with a database,
// with or without the plugin interface.
func sessionRouting(cfg config) *api.Routing {
	return &api.Routing{Allow: cfg.RouteRelayAllow}
}

// buildSessionLiveness decides what answers "does this session still have a
// transcript".
//
// 🔴 THE THREE-WAY CHOICE HERE IS THE MOST CONSEQUENTIAL LINE OF WIRING IN THIS
// BINARY, AND IT IS THE ONE api.Extensions.defects EXISTS TO POLICE.
//
//   - A CONFIGURED ROUTER answers it for real. Use it.
//   - NO ROUTER, AND THE OPERATOR SAID SO (MUSTER_STANDALONE=1): answer "no
//     session has a transcript", which in a deployment with no session store is
//     TRUE. The page renders "no transcript recorded" and is correct.
//   - NO ROUTER, AND NOBODY SAID ANYTHING: return nil, which makes the server
//     report NOT READY for as long as a notes store is wired. That is the whole
//     point. "There is no router" and "I forgot to configure the router" are the
//     same observable, and the second renders a confident falsehood over live
//     transcripts on every surface with nothing logged and nothing 404ing. It is
//     refused at the readiness door instead of guessed at.
//
// 🔴 AN UNCONFIGURED router.Port MUST NEVER REACH THIS FIELD. It satisfies the
// interface and every call on it returns ErrNotConfigured — and a failed
// liveness read is an ERROR, not a false, by design (see session_liveness.go).
// Assigning one would therefore fail every board read outright rather than
// degrade, which is a different and much louder bug than the one above, but it
// is still a bug this wiring must not create. `port.Configured()` is the guard.
func buildSessionLiveness(cfg config, port router.Port, logger *log.Logger) api.SessionLivenessProbe {
	if port.Configured() {
		return port
	}
	if cfg.Standalone {
		return standaloneSessionLiveness{}
	}
	return nil
}

// standaloneSessionLiveness is the probe for a deployment that has no session
// store at all.
//
// 🔴 IT IS A DECLARATION, NOT A STUB, AND THE DIFFERENCE IS WHETHER THE PAGE
// LIES. It reports that no session id has a transcript, WITHOUT an error —
// which is an accurate statement about a deployment where transcripts are not
// recorded anywhere. Reaching it requires an operator to set
// MUSTER_STANDALONE=1, i.e. to assert that fact; nothing infers it.
//
// ⚠ IT MUST NOT BE USED TO SILENCE A READINESS FAILURE ON A DEPLOYMENT THAT
// DOES HAVE A ROUTER. buildSessionLiveness prefers a configured router over
// this unconditionally, and config.validate refuses the contradictory pair, so
// the only way to reach it is a deployment where the assertion holds.
type standaloneSessionLiveness struct{}

func (standaloneSessionLiveness) SessionsExisting(context.Context, []string) (map[string]bool, error) {
	return map[string]bool{}, nil
}

// Run binds the port and serves until ctx is cancelled, then drains.
//
// ready, when non-nil, is called with the bound address once the listener is
// up and before the first request is accepted. It exists so a test can drive
// the REAL listen path on an ephemeral port instead of asserting that a call to
// ListenAndServe appears in the source.
func (a *app) Run(ctx context.Context, ready func(net.Addr)) error {
	ln, err := net.Listen("tcp", a.http.Addr)
	if err != nil {
		return fmt.Errorf("listen %s: %w", a.http.Addr, err)
	}
	var connectLn, browserLn, metricsLn, pagesPublicLn net.Listener
	if a.connect != nil {
		if connectLn, err = net.Listen("tcp", a.connect.Addr); err != nil {
			ln.Close()
			return fmt.Errorf("listen %s (%s): %w", a.connect.Addr, envConnectPort, err)
		}
	}
	if a.browser != nil {
		if browserLn, err = net.Listen("tcp", a.browser.Addr); err != nil {
			ln.Close()
			if connectLn != nil {
				connectLn.Close()
			}
			return fmt.Errorf("listen %s (%s): %w", a.browser.Addr, envBrowserPort, err)
		}
	}
	if a.metrics != nil {
		if metricsLn, err = net.Listen("tcp", a.metrics.Addr); err != nil {
			for _, l := range []net.Listener{ln, connectLn, browserLn} {
				if l != nil {
					l.Close()
				}
			}
			return fmt.Errorf("listen %s (%s): %w", a.metrics.Addr, envMetricsPort, err)
		}
	}
	if a.pagesPublic != nil {
		if pagesPublicLn, err = net.Listen("tcp", a.pagesPublic.Addr); err != nil {
			for _, l := range []net.Listener{ln, connectLn, browserLn, metricsLn} {
				if l != nil {
					l.Close()
				}
			}
			return fmt.Errorf("listen %s (%s): %w", a.pagesPublic.Addr, envPagesPublicListen, err)
		}
	}
	if ready != nil {
		ready(ln.Addr())
	}

	a.startBackgroundLoops(ctx)

	serveErr := make(chan error, 5)
	go func() {
		a.logger.Printf("muster %s listening on %s (auth tiers reported above)", api.BuildVersion, ln.Addr())
		serveErr <- a.http.Serve(ln)
	}()
	if connectLn != nil {
		go func() {
			a.logger.Printf("muster connector surface listening on %s (only %v)", connectLn.Addr(), api.ConnectSurfacePrefixes)
			serveErr <- a.connect.Serve(connectLn)
		}()
	}
	if browserLn != nil {
		go func() {
			a.logger.Printf("muster browser listener on %s (%s)", browserLn.Addr(), envBrowserPort)
			serveErr <- a.browser.Serve(browserLn)
		}()
	}
	if metricsLn != nil {
		go func() {
			a.logger.Printf("muster metrics listener on %s (%s; /metrics only)", metricsLn.Addr(), envMetricsPort)
			serveErr <- a.metrics.Serve(metricsLn)
		}()
	}
	if pagesPublicLn != nil {
		go func() {
			a.logger.Printf("muster public pages listener on %s (%s; share links only, written under %s)",
				pagesPublicLn.Addr(), envPagesPublicListen, a.cfg.PagesPublicURL)
			serveErr <- a.pagesPublic.Serve(pagesPublicLn)
		}()
	}

	select {
	case err := <-serveErr:
		if err != nil && !errors.Is(err, http.ErrServerClosed) {
			return err
		}
		return nil
	case <-ctx.Done():
		a.logger.Print("shutdown signal received, draining...")
		a.shutdown()
		return nil
	}
}

// startBackgroundLoops starts the task-side singleton loops.
//
// 🔴 THEY RUN UNGUARDED, AND THAT IS A STATED LIMIT RATHER THAN AN OVERSIGHT.
// api.Server.SetTaskLeaderGate takes a cross-process gate and a nil gate means
// "unguarded" — the single-process path. This module has no lease
// implementation (internal/db carries none), so there is nothing to hand it.
// The consequence is bounded and named in doc_seams.go: at replicas: 1 the
// loops are correct; at replicas > 1, or across the overlap window of a rolling
// update, each prune and each reap runs once PER POD. Both are idempotent
// row-level sweeps, so the cost is duplicated work rather than duplicated
// effect — but it is not zero, and it is why this deployment is
// single-replica until the gate exists.
func (a *app) startBackgroundLoops(ctx context.Context) {
	// The error log's writer (internal/errlog): the one goroutine that writes
	// what the chokepoints queued.
	if a.errorLog != nil {
		a.loop(ctx, "a.errorLog.Run", func(ctx context.Context) { a.errorLog.Run(ctx, a.errorStore) })
	}
	// Opt-in error reports (errorreport.go): only when MUSTER_ERROR_REPORT_URL
	// is set.
	if a.errorReporter != nil {
		a.loop(ctx, "a.errorReporter.Run", func(ctx context.Context) { a.errorReporter.Run(ctx, nil) })
	}
	// 🔴 THE KICKOFF DELIVERER IS STARTED BEFORE THE pool GUARD, AND THE ORDER IS
	// NOT INCIDENTAL. It exists only when the adapter was told a kickoff is
	// deliverable, which already implies a store (buildAgentPlane refuses a
	// provisioner without one); gating it on a second condition would be one more
	// way for "accepted" and "delivered" to come apart. It needs no leader: each
	// delivery takes a per-agent claim (agents.Store.ClaimKickoff) and re-reads the
	// row under it, so replicas cannot both pay one turn.
	if a.kickoff != nil {
		a.loop(ctx, "a.kickoff.Run", func(ctx context.Context) { a.kickoff.Run(ctx, agentkickoff.DefaultInterval) })
	}
	// Same reasoning, and it needs no leader either: each promotion is a write
	// conditional on the row not having moved (agents.Store.MarkRunning), so two
	// replicas promoting one row apply it once.
	if a.status != nil {
		a.loop(ctx, "a.status.Run", func(ctx context.Context) { a.status.Run(ctx, agentstatus.DefaultInterval) })
	}
	// The usage poller is unguarded at replicas > 1: two pods each read every
	// account once per interval (two calls instead of one), and the last
	// write of a row wins — both are readings of the same account.
	if a.ccUsage != nil {
		a.loop(ctx, "a.ccUsage.Run", func(ctx context.Context) { a.ccUsage.Run(ctx) })
	}
	// The officer wake loop. Unguarded at replicas > 1 like the loops below:
	// two pods would both start an instance, which is one Create winning on
	// the unique agent name and one logged failure, and both stop one, which
	// is idempotent (docs/officers.md).
	if a.officers != nil {
		a.loop(ctx, "a.officers.Run", func(ctx context.Context) { a.officers.Run(ctx) })
		// The connector-block sweep: a pass now (boot) and every
		// api.ConnectorBlockSweepInterval, settling the blocks on grants
		// already decided. Unguarded at replicas > 1: one grant's settling is
		// serialised in-process, and HQ answers a repeated re-run with the
		// item that carries the work, so two pods cost a request, never an
		// item.
		a.loop(ctx, "a.srv.RunConnectorBlockSweep", func(ctx context.Context) { a.srv.RunConnectorBlockSweep(ctx, api.ConnectorBlockSweepInterval) })
	}
	// The built-in officer store's Attention sweep (held draft.refused items
	// delivered, asks back onto items, escalation notices out). Unguarded at
	// replicas > 1: every write it makes is conditional on the row it read (a
	// held item still held, under the bound's lock; an ask still open, a
	// notice still unraised), so two pods settle each once and the loser of a
	// notice race withdraws its copy.
	if a.srv != nil && a.srv.OfficerStoreOn() {
		a.loop(ctx, "a.srv.RunOfficerAttentionSweep", func(ctx context.Context) { a.srv.RunOfficerAttentionSweep(ctx, api.DefaultOfficerAttentionSweep) })
		// Schedules: unguarded at replicas > 1 — a fire is a compare-and-set
		// on next_fire_at, so of two pods exactly one fires each due time.
		a.loop(ctx, "a.srv.RunOfficerScheduler", func(ctx context.Context) { a.srv.RunOfficerScheduler(ctx, builtin.DefaultScheduleInterval) })
		// Charter summaries: unguarded at replicas > 1 — a pass claims each
		// charter version before it calls the model, so two pods summarise
		// it once.
		a.loop(ctx, "a.srv.RunCharterSummaries", func(ctx context.Context) { a.srv.RunCharterSummaries(ctx, 0) })
	}
	// The officers' declared pools, to each officer's HQ: at once (boot), then
	// every 10 minutes. Unguarded at replicas > 1: each pod pushes the same
	// set, and HQ replaces it.
	if a.officerPools != nil {
		a.loop(ctx, "a.officerPools.Run", func(ctx context.Context) { a.officerPools.Run(ctx) })
	}
	// The AskUserQuestion store's expiry (askq.Store.RunSweep): an open
	// question with no result seen in askq.MaxOpen ends as expired (and leaves
	// the attention queue) without waiting for a page to ask. In memory, no
	// database.
	if a.srv != nil {
		a.loop(ctx, "a.srv.RunAskSweep", func(ctx context.Context) { a.srv.RunAskSweep(ctx, a.askSweepInterval()) })
	}
	// The machine job API's reaper: a pass now (boot) and every
	// a.jobReapInterval(), failing only jobs past their own deadline, so it is safe
	// while the other pod of a rolling update still runs jobs, then running
	// each free agent's oldest queued job (a job a crash left queued). Before the pool
	// guard because it keys on the job store, not the pool: it returns at once
	// when there is none.
	if a.srv != nil {
		a.loop(ctx, "a.srv.RunJobReaper", func(ctx context.Context) { a.srv.RunJobReaper(ctx, a.jobReapInterval()) })
	}
	// Suggested replies' text leaves memory past its TTL (suggest.CacheTTL).
	// In memory, no database.
	if a.srv != nil {
		a.loop(ctx, "a.srv.RunSuggestSweep", func(ctx context.Context) { a.srv.RunSuggestSweep(ctx) })
	}
	// The update check (updatecheck.go): one plain request every 6 hours,
	// nothing waits on it (nil when off). In memory, no database.
	if a.updateCheck != nil {
		a.loop(ctx, "a.updateCheck.Run", func(ctx context.Context) { a.updateCheck.Run(ctx) })
	}
	if a.pool == nil {
		return
	}
	// The anonymous usage ping: one request a day, nothing waits on it
	// (nil when off). Unguarded at replicas > 1: each pod reads the one
	// install id and its last attempt, and the collector keeps one row per
	// install per day.
	if a.usagePing != nil {
		a.loop(ctx, "a.usagePing.Run", func(ctx context.Context) { a.usagePing.Run(ctx) })
	}
	a.loop(ctx, "a.srv.RunTaskRetention", func(ctx context.Context) { a.srv.RunTaskRetention(ctx, retentionInterval) })
	// Approved content sets' media no post can need any more (vetoed, posted,
	// or the set rejected, suspended or expired) are deleted: no lifecycle
	// rule may expire them (returns at once without plugins or attachments).
	// Unguarded at replicas > 1: a delete twice is a no-op and the mark is
	// conditional on the binding it listed.
	a.loop(ctx, "a.srv.RunContentMediaSweep", func(ctx context.Context) { a.srv.RunContentMediaSweep(ctx, api.ContentMediaSweepInterval) })
	// 🔴 ITS OWN LOOP, ON ITS OWN INTERVAL, NOT THE DAILY ONE. A ticker's first
	// tick lands a full interval in, so on a 24h ticker a pod had to survive a
	// day to reap even once — upstream, across 11 pod lifetimes, only 2 did, and
	// the reaper had effectively never run. api.TaskReapInterval carries the
	// measurement.
	a.loop(ctx, "a.srv.RunTaskReap", func(ctx context.Context) { a.srv.RunTaskReap(ctx, api.TaskReapInterval) })
	// The send queue's dispatcher. ONE replica: its startup recovery fails any
	// message a previous process left mid-send, which would be a peer's live
	// send with two (the mirror hub is single-replica state already).
	a.loop(ctx, "a.srv.RunSendQueue", func(ctx context.Context) { a.srv.RunSendQueue(ctx, sendqueue.DefaultInterval) })
	// Session focus's periodic refresh (MUSTER_FOCUS_INTERVAL; 0 = off), and
	// its retention sweep, which runs whether or not the refresh does.
	if a.cfg.FocusInterval > 0 {
		a.loop(ctx, "a.srv.RunFocusRefresh", func(ctx context.Context) { a.srv.RunFocusRefresh(ctx, a.cfg.FocusInterval) })
	}
	a.loop(ctx, "a.srv.RunFocusRetention", func(ctx context.Context) { a.srv.RunFocusRetention(ctx) })
	// Session routing's deadline: due routes are timed out and handed back.
	a.loop(ctx, "a.srv.RunRouteTimeouts", func(ctx context.Context) { a.srv.RunRouteTimeouts(ctx, api.RouteSweepInterval) })
	// The attention queue: lapsed asks expire and leave the owner's devices.
	a.loop(ctx, "a.srv.RunAttentionSweep", func(ctx context.Context) { a.srv.RunAttentionSweep(ctx, 0) })
	// The silent signal to paired phones whose summary changed.
	a.loop(ctx, "a.srv.RunPhoneSignals", func(ctx context.Context) { a.srv.RunPhoneSignals(ctx) })
	// The ask log's retention (MUSTER_ASK_LOG=1; returns at once when off).
	a.loop(ctx, "a.srv.RunAskLogSweep", func(ctx context.Context) { a.srv.RunAskLogSweep(ctx, api.AskLogSweepInterval) })
	// Single sign-on's role re-check: each link about daily (returns at once
	// when single sign-on is off).
	a.loop(ctx, "a.srv.RunOIDCRecheck", func(ctx context.Context) { a.srv.RunOIDCRecheck(ctx, api.OIDCRecheckInterval) })
	// Guest accounts whose full-access links have all ended are removed (returns
	// at once without GoTrue). Unguarded at replicas > 1: each removal locks and
	// re-checks the guest's row, so two pods remove it once.
	a.loop(ctx, "a.srv.RunGuestCleanup", func(ctx context.Context) { a.srv.RunGuestCleanup(ctx, api.GuestCleanupInterval) })
	// Host dispatches whose host was not seen for a day end (and free their slot).
	a.loop(ctx, "a.srv.RunHostDispatchSweep", func(ctx context.Context) { a.srv.RunHostDispatchSweep(ctx, api.HostDispatchSweepInterval) })
	// The chief on a host (MUSTER_CHIEF_RUNTIME=host; returns at once when
	// off): its window, started again when gone, with no restart loop.
	a.loop(ctx, "a.srv.RunHostChiefSweep", func(ctx context.Context) { a.srv.RunHostChiefSweep(ctx, api.HostChiefSweepInterval) })
	// Scheduled host jobs: due crons fired, overdue results called lost
	// (returns at once while jobs are off). A fire is a compare-and-set on
	// the job's next fire, so it is never fired twice; but a host is
	// connected to ONE muster process (the mirror hub is in memory), so with
	// more than one replica a pod not holding the host's connection would
	// record it offline. The mirror, and so this, needs one replica.
	a.loop(ctx, "a.srv.RunHostJobScheduler", func(ctx context.Context) { a.srv.RunHostJobScheduler(ctx, api.HostJobScheduleInterval) })
	// The Lander's queue (returns at once while it is off). Every replica runs
	// it; one leads, fenced by its table's epoch (internal/lander Store).
	a.loop(ctx, "a.srv.RunLander", func(ctx context.Context) { a.srv.RunLander(ctx, api.LanderInterval) })
	// Task claims whose session ended (its window gone from a reporting host)
	// are released (returns at once without a mirror).
	a.loop(ctx, "a.srv.RunClaimSweep", func(ctx context.Context) { a.srv.RunClaimSweep(ctx, api.ClaimSweepInterval) })
	// The chief's stall nudges (MUSTER_CHIEF_NUDGES=1; returns at once when off).
	a.loop(ctx, "a.srv.RunChiefNudgeSweep", func(ctx context.Context) { a.srv.RunChiefNudgeSweep(ctx, api.ChiefNudgeInterval) })
	// Managed sessions (MUSTER_MANAGED_SESSIONS=1; returns at once when off).
	// Unguarded at replicas > 1: each round is recorded under its session's row
	// lock, where every limit and an earlier check's wait are asked again, and its
	// message is one unique row. Two pods can each ask the chief once; one counts.
	a.loop(ctx, "a.srv.RunManagedSweep", func(ctx context.Context) { a.srv.RunManagedSweep(ctx, api.ManagedSweepInterval) })
	// The chief's automatic primary rollover (returns at once when off: no
	// threshold, gateway or chat store). Unguarded at replicas > 1 like the
	// sweeps around it: the switch is the store's one transaction under the
	// primary row's lock (ErrFreshPrimaryBusy), so two pods roll a chief once.
	a.loop(ctx, "a.srv.RunChiefPrimaryRollover", func(ctx context.Context) {
		a.srv.RunChiefPrimaryRollover(ctx, api.ChiefPrimaryRolloverInterval)
	})
	// The morning report (MUSTER_MORNING_REPORT=1; returns at once when off).
	// Unguarded at replicas > 1: a day's report is one row per owner (the
	// primary key) and its push one conditional claim, so two pods send once.
	a.loop(ctx, "a.srv.RunMorningReportSweep", func(ctx context.Context) { a.srv.RunMorningReportSweep(ctx, api.MorningReportInterval) })
	// The outcome watchdog: a started agent gone quiet is called stuck, once
	// (returns at once with no outcome store). Unguarded at replicas > 1 like
	// the sweeps above: each verdict is a conditional write, so two pods apply —
	// and push — it once.
	// Idle agents sleep, and wake for the next message; starts that found every
	// slot working go ahead (returns at once with no provisioner). Unguarded at
	// replicas > 1: a sleep, a wake and each waiting row is claimed by one
	// conditional write.
	a.loop(ctx, "a.srv.RunAgentSleep", func(ctx context.Context) { a.srv.RunAgentSleep(ctx) })
	a.loop(ctx, "a.srv.RunAgentWatchdog", func(ctx context.Context) { a.srv.RunAgentWatchdog(ctx, a.cfg.AgentWatchdogInterval) })
	// Session state: every session's state and its episodes
	// (MUSTER_SESSION_STATE=1; returns at once when off).
	a.loop(ctx, "a.srv.RunSessionStateSweep", func(ctx context.Context) { a.srv.RunSessionStateSweep(ctx, api.SessionStateInterval) })
}

// loop starts one background loop under api.Supervise: a panic in it is logged
// and counted, and the loop is restarted after a backoff, instead of killing
// the process (a bare `go` has no recover: one panicking pass — a principal
// built for an owner it must not act as — took every request down with it).
// TestEveryBackgroundLoopIsSupervised pins startBackgroundLoops to it.
func (a *app) loop(ctx context.Context, name string, run func(context.Context)) {
	api.Supervise(ctx, a.logger, name, run)
}

// shutdown drains in-flight requests and the kickoff deliverer, then waits for
// outstanding push fan-outs.
//
// 🔴 THE ORDER IS FIXED: HTTP AND THE DELIVERER FIRST, FAN-OUTS LAST. A fan-out
// is registered on the goroutine that triggers it (see api.Server.pushInFlight)
// — an HTTP handler, or the deliverer's card-change broadcast — so waiting for
// fan-outs before either has stopped would wait on a set that is still growing.
func (a *app) shutdown() {
	// FIRST: this process takes no more machine jobs from the table
	// (api.StopJobs). During a rolling update the other pod is accepting them,
	// and a job taken now would be failed below, or started and abandoned.
	a.srv.StopJobs()
	// Streams end FIRST, by one explicit call, before EITHER server's Shutdown.
	// Shutdown waits for active connections and an SSE stream never goes idle,
	// so an open stream would otherwise hold the drain to its deadline — see
	// api.EndStreams; that covers event streams relayed by the /connect/ proxy,
	// on BOTH listeners, too. It is a call here rather than a RegisterOnShutdown
	// hook per server so that no listener's drain depends on another's having
	// begun first: one hook on the main server alone covered the connect
	// listener only because a.http happens to be drained first.
	// Pinned by TestShutdownDoesNotWaitOutAnOpenEventStream and
	// TestShutdownEndsAProxiedEventStreamOnBothListeners; that ONLY streams end,
	// by TestShutdownEndsStreamsButLetsAnOrdinaryRequestFinish and
	// TestShutdownLetsAnOrdinaryProxiedRequestFinish.
	a.srv.EndStreams()
	// Terminals next, and CONCURRENTLY with the HTTP drain: their sockets are
	// hijacked, so Shutdown neither ends nor waits for them, and each one's
	// release (a second exec into its pod) must run before the process exits or
	// its tmux client stays attached in the pod.
	terminalsEnded := make(chan bool, 1)
	go func() { terminalsEnded <- a.srv.EndTerminals(terminalDrainTimeout) }()
	drainCtx, cancel := context.WithTimeout(context.Background(), shutdownDrainTimeout)
	defer cancel()
	if err := a.http.Shutdown(drainCtx); err != nil {
		a.logger.Printf("drain did not complete within %s: %v", shutdownDrainTimeout, err)
	}
	if a.connect != nil {
		if err := a.connect.Shutdown(drainCtx); err != nil {
			a.logger.Printf("connect listener drain did not complete within %s: %v", shutdownDrainTimeout, err)
		}
	}
	if a.browser != nil {
		if err := a.browser.Shutdown(drainCtx); err != nil {
			a.logger.Printf("browser listener drain did not complete within %s: %v", shutdownDrainTimeout, err)
		}
	}
	if a.metrics != nil {
		if err := a.metrics.Shutdown(drainCtx); err != nil {
			a.logger.Printf("metrics listener drain did not complete within %s: %v", shutdownDrainTimeout, err)
		}
	}
	if a.pagesPublic != nil {
		if err := a.pagesPublic.Shutdown(drainCtx); err != nil {
			a.logger.Printf("public pages listener drain did not complete within %s: %v", shutdownDrainTimeout, err)
		}
	}
	// The machine jobs this process accepted and will now never finish: fail
	// them, theirs only (api.FailOwnJobs), bounded. AFTER the HTTP drain, so no
	// submission lands behind it. A crash skips this; the deadline reaper is
	// the backstop.
	a.srv.FailOwnJobs(api.JobShutdownTimeout)
	if !<-terminalsEnded {
		a.logger.Printf("agent terminals did not finish releasing within %s; exiting anyway "+
			"(their tmux clients may stay attached in the agents' pods until those restart)", terminalDrainTimeout)
	}
	// The deliverer registers fan-outs too (its card-change broadcast), so it is
	// waited for BEFORE the fan-out set, for the same reason HTTP is.
	// Plugin deliveries record a cut-off turn the same way (EndStreams has
	// already cancelled them), under the same bound and concurrently.
	pluginsDone := make(chan struct{})
	go func() {
		defer close(pluginsDone)
		a.srv.WaitForPluginDeliveries()
		// An answer delivered into an agent's session, the same way.
		a.srv.WaitForAttentionDeliveries()
		// An officer re-prompt, the same way: cancelled by EndStreams, it
		// releases the instance's session claim before the process exits. The
		// wake loop is joined FIRST (its ctx is the signal's, already
		// cancelled), so no pass can start a re-prompt during the wait.
		if a.officers != nil {
			select {
			case <-a.officers.Done():
			case <-time.After(kickoffDrainTimeout):
				a.logger.Printf("officers: the wake loop did not stop within %s", kickoffDrainTimeout)
			}
		}
		a.srv.WaitForOfficerReprompts()
	}()
	a.waitForKickoffs(kickoffDrainTimeout)
	select {
	case <-pluginsDone:
	case <-time.After(kickoffDrainTimeout):
		a.logger.Printf("plugin deliveries did not record their outcome within %s; exiting anyway", kickoffDrainTimeout)
	}

	// An ask's suggested replies, still being generated, re-push the ask when
	// they land: give them a short bound to do so BEFORE the push drain below,
	// so a re-push they start is waited for there. One still running past it
	// is abandoned — the ask keeps its first notification and simply has no
	// chips (a model call that outlives a rollout is not worth holding it).
	sugDone := make(chan struct{})
	go func() {
		a.srv.WaitForAskSuggestions()
		close(sugDone)
	}()
	select {
	case <-sugDone:
	case <-time.After(askSuggestDrainTimeout):
		a.logger.Printf("ask suggestions did not finish within %s; exiting without them", askSuggestDrainTimeout)
	}

	done := make(chan struct{})
	go func() {
		a.srv.WaitForPushes()
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(pushDrainTimeout):
		a.logger.Printf("notification fan-outs did not finish within %s; exiting anyway", pushDrainTimeout)
	}
}

// waitForKickoffs waits, bounded, for the kickoff deliverer to finish.
//
// 🔴 WITHOUT IT A FIRST TURN CANCELLED BY A REDEPLOY WAS LOST WITHOUT A TRACE.
// The deliverer's ctx is the signal context, so SIGTERM cancels an in-flight
// turn AFTER its row was stamped kicked_off; the deliverer then records the
// failure on a detached budget — but Run returned here, main's deferred Close
// shut the pool, and the process exited while that record was still in flight.
// The row then read as a delivered kickoff with no error: no "kickoff owed"
// badge (stamped) and no "kickoff failed" badge (nothing recorded). Pinned by
// TestShutdownWaitsForACancelledKickoffToBeRecorded.
//
// ⚠ IT IS AFTER THE HTTP DRAIN, NOT BEFORE: the two are independent, and the
// deliverer began stopping when ctx was cancelled, so by the time the drain is
// done its record has usually landed and this returns immediately.
func (a *app) waitForKickoffs(timeout time.Duration) {
	if a.kickoff == nil {
		return
	}
	select {
	case <-a.kickoff.Done():
	case <-time.After(timeout):
		a.logger.Printf("kickoff deliverer did not finish recording within %s; exiting anyway "+
			"(a cancelled first turn may be left stamped with no kickoff_error)", timeout)
	}
}

// Close releases what buildApp opened. Safe to call more than once.
func (a *app) Close() {
	if a.pool != nil {
		a.pool.Close()
		a.pool = nil
	}
}

// logBanner states every posture this server booted in, unconditionally and in
// BOTH directions.
//
// 🔴 A SILENT HEALTHY STATE AND A SILENT REFUSING STATE ARE OTHERWISE
// BYTE-IDENTICAL IN THE LOG. An operator debugging a 503 needs to know whether
// the door was ever armed, and "no line about it" answers neither question. Each
// line below is printed whether the thing is on or off.
// displayOrDefault is a variable's value as the banner prints it: as set, or
// "unset (the default)".
func displayOrDefault(v string) string {
	if v == "" {
		return "unset (the default)"
	}
	return v
}

func (a *app) logBanner(ext api.Extensions, port router.Port) {
	l := a.logger

	// The anonymous usage ping (usageping.go), in both directions, and how
	// to turn it off.
	l.Print(usagePingBannerLine(a.cfg, a.pool != nil))
	// The update check (updatecheck.go), in both directions.
	l.Print(updateCheckBannerLine(a.cfg))
	// Opt-in error reports (errorreport.go): ON and where to, or OFF.
	l.Print(errorReportBannerLine(a.cfg, a.pool != nil))

	// The dial guard (internal/safedial), in both directions. It reads the
	// WIRED guard (ext.DialGuard, set from config.dialGuard), not the variable.
	if ext.DialGuard != nil {
		l.Printf("dial guard: ON (%s=1) — postgres connectors refuse a database that is, or resolves to, a "+
			"loopback, private, link-local, CGNAT, unspecified or multicast address (checked at connect time); "+
			"the HTTP connector proxy refuses those always", envDialDenyPrivate)
	} else {
		l.Printf("dial guard: OFF — %s is unset, so a postgres connector may name a loopback or private address "+
			"(the HTTP connector proxy refuses those always)", envDialDenyPrivate)
	}

	// The Idle section (internal/ui/idle_section.go), in both
	// directions: the threshold in force, or OFF.
	if a.cfg.AgentsIdleAfter > 0 {
		l.Printf("sidebar: idle group ON — entries with no activity for more than %s (%s) are drawn under a collapsed \"Idle\" group (%s=%s)",
			ui.IdleSectionAfterLabel(a.cfg.AgentsIdleAfter), a.cfg.AgentsIdleAfter, envAgentsIdleAfter, displayOrDefault(a.cfg.AgentsIdleAfterRaw))
	} else {
		l.Printf("sidebar: idle group OFF (%s=0) — every entry is drawn in the one list", envAgentsIdleAfter)
	}

	// The outcome watchdog (internal/api agent_watchdog.go), in both
	// directions: its thresholds and sweep, or OFF with no outcome store.
	if ext.Outcomes != nil {
		l.Printf("agent watchdog: ON — a started agent is stuck after %s with no first reply (%s), or %s silent once it "+
			"replied (%s); swept every %s (%s)", a.cfg.AgentStuck.NoReply, envAgentStuckNoReply, a.cfg.AgentStuck.Silent,
			envAgentStuckSilent, a.cfg.AgentWatchdogInterval, envAgentWatchdogInterval)
	} else {
		l.Printf("agent watchdog: OFF — no database, so no agent's outcome is tracked (%s, %s and %s are not read)",
			envAgentStuckNoReply, envAgentStuckSilent, envAgentWatchdogInterval)
	}

	// Idle agents sleep (internal/api agent_sleep.go), in both directions.
	switch {
	case ext.Provisioner == nil || ext.Outcomes == nil:
		l.Printf("agent sleep: OFF — no provisioner or no database, so there is no agent to put to sleep (%s is not read)", envAgentSleepAfter)
	case a.cfg.AgentSleep.On():
		l.Printf("agent sleep: ON — an idle agent is stopped after %s once done, %s once failed, %s otherwise, and started again by the "+
			"next message to it (%s; 0 or off turns it off)", a.cfg.AgentSleep.Done, a.cfg.AgentSleep.Failed, a.cfg.AgentSleep.Idle, envAgentSleepAfter)
	default:
		l.Printf("agent sleep: OFF (%s) — an idle agent keeps running until it is stopped", envAgentSleepAfter)
	}

	// The officer runtime (docs/officers.md), in both directions. Each
	// declared officer also gets its own `officers: <id> on: …` line from
	// api.Server.EnableOfficers. It reports the CONFIG: a declared officer the
	// server could not enable refuses the boot (newApp), so the two agree.
	if len(a.cfg.Officers) > 0 {
		var hq, bi, onHost int
		for _, o := range a.cfg.Officers {
			if o.IsBuiltin() {
				bi++
			} else {
				hq++
			}
			if o.OnHost() {
				onHost++
			}
		}
		l.Printf("officers: ON — %d declared in %s (%d on HQ, %d on the built-in backend; %d in pods, %d on hosts); woken by polling their backends",
			len(a.cfg.Officers), envOfficers, hq, bi, len(a.cfg.Officers)-onHost, onHost)
	} else if a.srv != nil && a.srv.OfficerStoreOn() {
		l.Printf("officers: ON — %s declares none; officers declared in the database (`muster officer create`) run with no restart", envOfficers)
	} else if a.cfg.OfficersSet {
		l.Printf("officers: ON — empty roster (%s declares none)", envOfficers)
	} else {
		l.Printf("officers: OFF (%s declares none, and there is no database to declare one in)", envOfficers)
	}
	l.Print(landerBanner(a.cfg))
	// The bounded auto-restart of an officer instance in error
	// (internal/officers autorestart.go), in both directions.
	if p := a.cfg.OfficerAutoRestart; p.On() {
		l.Printf("officers: auto-restart ON — an instance in error with work waiting is stopped and started after %s in error (%s), "+
			"doubling per restart that UTC day, at most %d per officer per UTC day (%s); a bad configuration or credential is never restarted",
			p.After, envOfficerAutoRestartAfter, p.MaxPerDay, envOfficerAutoRestartMaxPerDay)
	} else {
		l.Printf("officers: auto-restart OFF (%s or %s is off) — an instance in error holds its slot until an operator stops and starts it",
			envOfficerAutoRestartAfter, envOfficerAutoRestartMaxPerDay)
	}

	// Officer charter summaries (internal/api charter_summary.go), in both
	// directions: the WIRED summarizer, not the variable.
	switch {
	case a.cfg.CharterSummaryOff:
		l.Printf("officers: charter summaries OFF (%s=off) — no summary is written and no model is called for one", envCharterSummary)
	case ext.CharterSummarizer != nil:
		l.Printf("officers: charter summaries ON — each officer type's charter is summarised in the background on its "+
			"owner's own OpenRouter key (model %s, %s); %s=off turns them off", displayOrDefault(a.cfg.FocusModel), envFocusModel, envCharterSummary)
	default:
		l.Printf("officers: charter summaries OFF — no database to keep them in (%s is not read)", envCharterSummary)
	}

	switch {
	case a.srv != nil && a.srv.OfficerStoreOn():
		l.Printf("officers: built-in store ON — admin API at /api/officers (`muster officer`), Attention sweep every %s, schedules every %s (UTC cron)",
			api.DefaultOfficerAttentionSweep, builtin.DefaultScheduleInterval)
	case a.cfg.OfficersSet:
		l.Printf("officers: built-in store OFF — %s is set but there is no database (%s)", envOfficers, envDatabase)
	}

	if a.pool != nil {
		l.Printf("persistence: Postgres (%s set); task and agent stores wired", envDatabase)
	} else {
		l.Printf("persistence: NONE (%s unset) — every data surface is empty. This is not a "+
			"supported deployment; config.validate refuses it in main()", envDatabase)
	}

	a.logAuthBanner()

	if api.AuthMode(a.cfg.AuthMode) == api.AuthModeGoTrue {
		l.Printf("human web tier: GOTRUE (%s=gotrue) — per-user sign-in; %s is NOT used for "+
			"sign-in and the shared-password cookie is ignored", envAuthMode, envUIPassword)
	} else if reason := a.cfg.browserAuthRefusal(); reason != "" {
		l.Printf("human web tier: REFUSED (fail-closed) — %s. Every browser surface answers "+
			"503 and /login says which variable is missing", reason)
	} else {
		l.Printf("human web tier: CONFIGURED — %s is set and long enough; the browser surface "+
			"gates on a session cookie this server signs", envUIPassword)
	}

	// 🔴 THE COOKIE FLAG IS A SEPARATE LINE FROM THE TIER ABOVE, BECAUSE IT IS A
	// SEPARATE FAILURE. "Human web tier: CONFIGURED" is about whether login
	// works; this is about whether the cookie login hands out is safe to carry
	// over the wire. It defaults FALSE — deliberately, because the common path
	// here is a plain-HTTP LAN port where a Secure cookie is never sent and login
	// would appear to succeed and then not stick — so a TLS deployment that never
	// sets it ships a session cookie with no Secure attribute, and nothing on
	// this banner said so. That is exactly the "silent healthy state and silent
	// refusing state are byte-identical" case this function's own header is about.
	if a.cfg.SecureCookies {
		l.Printf("session cookie: SECURE — %s is on (or unset, with an https public URL), so the cookie is sent over HTTPS only. "+
			"A plain-HTTP LAN port will NOT be able to log in against this process. The one exception is "+
			"a page this machine serves itself over http://localhost, 127.0.0.1 or [::1]: it gets the cookie "+
			"without Secure, so every browser keeps it, and that traffic never leaves the loopback interface",
			envSecureCookies)
	} else {
		gotrueNote := ""
		if api.AuthMode(a.cfg.AuthMode) == api.AuthModeGoTrue {
			gotrueNote = " (this is the PASSWORD-mode cookie, unused here: gotrue mode's " +
				"cookies are always Secure — see the auth mode line)"
		}
		l.Printf("session cookie: NOT Secure — %s is off, or unset with no https public URL, which is "+
			"correct for a plain-HTTP LAN port. ⚠ If this deployment is reached over TLS, "+
			"give it its https public URL: without it the session cookie travels with no Secure attribute and any "+
			"plain-HTTP request to the same host carries it%s", envSecureCookies, gotrueNote)
	}
	if a.cfg.authConfig().HostPrefixedCookies() {
		l.Printf("cookie names: __Host- PREFIXED — %s is https and the cookies are Secure, so a page on "+
			"any other host (a sibling subdomain included) cannot set a cookie muster reads. Cookies under the old "+
			"unprefixed names are not read and are expired. A sign-in from a plain-http loopback page is refused "+
			"with a pointer to %s", envPublicURL, envPublicURL)
	} else {
		l.Printf("cookie names: UNPREFIXED — %s is not https, or (password mode) the secure-cookie setting is off. Nothing stops "+
			"a same-site page setting cookies muster reads, so a %s entry sharing muster's registrable domain "+
			"refuses to boot", envPublicURL, envPluginOrigins)
	}

	if a.cfg.HookToken != "" {
		l.Printf("machine hook tier: ENFORCED — %s is set and required on the hook endpoints", envHookToken)
	} else {
		l.Printf("machine hook tier: CLOSED — %s is unset, so every hook endpoint refuses every caller "+
			"(only a server built without config validation can get here)", envHookToken)
	}
	if a.cfg.MetricsPort != 0 {
		l.Printf("metrics: ON — /metrics is served on its own listener, %s=%d, and on no other port",
			envMetricsPort, a.cfg.MetricsPort)
	} else {
		l.Printf("metrics: OFF — %s is unset, so /metrics is served on no port", envMetricsPort)
	}
	if a.cfg.PagesPublicListen != "" {
		l.Printf("public pages listener: ON — %s=%s serves share links and nothing else, and links are written under %s=%s; "+
			"making that port reachable from outside is the operator's step", envPagesPublicListen, a.cfg.PagesPublicListen,
			envPagesPublicURL, a.cfg.PagesPublicURL)
	} else {
		l.Printf("public pages listener: OFF — %s and %s are unset, so share links are served only on muster's own listeners, "+
			"under %s", envPagesPublicListen, envPagesPublicURL, envPublicURL)
	}

	if reason := a.cfg.serviceWriteRefusal(); reason != "" {
		l.Printf("service-to-service tier: DISABLED (fail-closed) — %s. Those routes answer 503 "+
			"until it is armed; the other tiers are unaffected", reason)
	} else {
		l.Printf("service-to-service tier: CONFIGURED — %s is set and differs from every other "+
			"door's secret. ⚠ NOT YET KNOWN TO BE USABLE: a caller must also assert a legal "+
			"actor name or it is refused 403", envServiceToken)
	}

	switch {
	case port.Configured():
		// ⚠ IT NAMES THE VARIABLE AS WELL AS ITS VALUE, AND THE VARIABLE IS THE
		// PART THAT WAS MISSING. This branch printed the URL alone, so an operator
		// grepping the banner for MUSTER_ROUTER_URL found it in the failure
		// directions and NOT in the working one — the search that answers "did
		// this process see my variable at all" returned nothing precisely when
		// the answer was yes. Found by the both-directions ledger, not by review.
		l.Printf("permission router: CONFIGURED — %s=%s, actor %q — session liveness, event "+
			"publish, notifications and the directory picker are live (the "+
			"claude-code approval relay is NOT: see the approval relay gate line)",
			envRouterURL, a.cfg.RouterURL, a.cfg.RouterActor)
	case a.cfg.Standalone:
		l.Printf("permission router: NONE, DECLARED (%s=1) — session transcript links will all "+
			"read \"no transcript recorded\", which is TRUE here because nothing records "+
			"transcripts. Notifications and the directory picker degrade "+
			"and say so where a human can see it", envStandalone)
	// 🔴 THE PARTIAL CASE IS ITS OWN LINE, BECAUSE THE TWO-BRANCH VERSION NAMED
	// THE WRONG VARIABLE. router.New returns nil when base, token OR actor is
	// empty, so `port.Configured()` is false for all three — and the default
	// branch reported "MUSTER_ROUTER_URL is unset" at an operator who had set it
	// and forgotten the token. Measured live: URL set, token absent, banner
	// blamed the URL. It sends the reader to re-check the one variable that was
	// right, which is worse than saying nothing.
	case a.cfg.RouterURL != "":
		// ⚠ THE SUBJECT OF THE SECOND CLAUSE IS router.New, NOT THE ENVIRONMENT
		// VARIABLE. It read "MUSTER_ROUTER_URL builds nothing without them",
		// which names the variable as the builder — and this line's entire job is
		// to stop the reader blaming the variable that is already set correctly.
		// router.New is the function whose predicate the doc comment on
		// missingRouterCredential quotes, so it is the name a reader can go and
		// check.
		l.Printf("permission router: PARTIALLY CONFIGURED, THEREFORE NOT CONFIGURED — %s is "+
			"set (%s) but %s. A router client needs all three; router.New builds nothing "+
			"without them, so this server behaves exactly as if no router were configured "+
			"and will NOT report ready while a notes store is wired",
			envRouterURL, a.cfg.RouterURL, missingRouterCredential(a.cfg))
	default:
		l.Printf("permission router: NONE, UNDECLARED — %s is unset and %s is not 1. This "+
			"server will NOT report ready while a notes store is wired, on purpose: /readyz "+
			"answers 503 and logs the reason (a \"readyz: not ready\" line)", envRouterURL, envStandalone)
	}

	// The claude-code approval relay's gate, on its own line: it is configurable
	// apart from the router (and beside MUSTER_STANDALONE), so "router: NONE" does
	// not answer whether prompts reach the operator's phone.
	if approvalGateFor(a.cfg) != nil {
		l.Printf("approval relay gate: DEDICATED — %s=%s (%s set), actor %q. Used ONLY by "+
			"/agent/approvals to file and poll agent-permission cards, which the router's "+
			"auto-approve may decide (auto-approve-ALL, or a window on the pod's own "+
			"project muster-agent/<name>); it turns on no router "+
			"behaviour (session liveness, events, notifications are unchanged)",
			envApprovalGateURL, a.cfg.ApprovalGateURL, envApprovalGateToken, a.cfg.RouterActor)
	} else {
		l.Printf("approval relay gate: NONE — %s/%s are unset, so /agent/approvals answers 503 "+
			"and every claude-code permission prompt falls back to the agent's own terminal "+
			"(a configured permission router is NOT used for this)", envApprovalGateURL, envApprovalGateToken)
	}

	// Push, on its own line: "is anyone's phone going to buzz" must be
	// answerable from the boot log.
	if ext.Push != nil {
		l.Printf("web push: ENABLED — %s/%s/%s are set (subject %q); devices subscribe on the session "+
			"tier and each notification reaches only its owner's devices", envVAPIDPublicKey, envVAPIDPrivateKey,
			envVAPIDSubject, a.cfg.VAPIDSubject)
		if hosts := a.cfg.pushAllowlist().ExtraHosts(); len(hosts) > 0 {
			l.Printf("web push: %s adds %d operator push host(s) to the browser push services, by exact name "+
				"(https, default port, redirects refused): %s", envPushExtraHosts, len(hosts), strings.Join(hosts, ", "))
		} else {
			l.Printf("web push: %s is unset, so only the browser push services are accepted", envPushExtraHosts)
		}
		if hosts := a.cfg.notifyLinkHosts(); len(hosts) > 0 {
			l.Printf("web push: an agent's notify_owner link may open a muster path or https on %d host(s) of %s, by exact name: %s",
				len(hosts), envNotifyLinkHosts, strings.Join(hosts, ", "))
		} else {
			l.Printf("web push: %s is unset, so an agent's notify_owner link may open a muster path only", envNotifyLinkHosts)
		}
	} else {
		l.Printf("web push: OFF — %s/%s/%s are unset (or there is no database), so no Enable button is drawn, "+
			"%s answers 503 and nothing is sent (%s and %s are not read; no agent is offered notify_owner). Mint a keypair with `muster-server vapid generate`",
			envVAPIDPublicKey, envVAPIDPrivateKey, envVAPIDSubject, "/api/push/vapid-public-key", envPushExtraHosts, envNotifyLinkHosts)
	}

	// The Android app's pairing policy, in both directions: whether a phone with
	// no strong biometric gets actions at all is a security decision.
	if a.cfg.AndroidAllowPINKeys {
		l.Printf("android pairing: %s is SET, so a phone with no strong biometric may pair with a biometric-or-PIN "+
			"step-up key (anyone who knows its PIN can use it)", envAndroidAllowPINKeys)
	} else {
		l.Printf("android pairing: %s is unset, so a phone with no strong biometric pairs read-only "+
			"(a biometric-or-PIN step-up key is refused)", envAndroidAllowPINKeys)
	}
	// The Android app's passkeys, in both directions: off, the app's
	// sign-in and "Confirm it's you" can offer a passkey that Android refuses.
	if len(ext.AssetLinks) > 0 {
		l.Printf("android passkeys: %s serves %s=%s with certificate(s) %s=%s",
			api.AssetLinksPath, envAndroidPackage, a.cfg.AndroidPackage, envAndroidCertSHA256, a.cfg.AndroidCertSHA256)
	} else {
		l.Printf("android passkeys: OFF — %s and %s are unset, so %s is 404 and Android refuses the app's passkeys for this site",
			envAndroidPackage, envAndroidCertSHA256, api.AssetLinksPath)
	}
	// The Android shell's sign-in origins, in both directions: off, a sign-on
	// proxy's redirect leaves the app's WebView and its sign-in never returns.
	if len(ext.SSOOrigins) > 0 {
		l.Printf("android sign-in origins: ON — %s serves %d origin(s) from %s that the app may load in its "+
			"WebView: %s", api.DeviceWebPath, len(ext.SSOOrigins), envAndroidSSOOrigins, strings.Join(ext.SSOOrigins, ", "))
	} else {
		l.Printf("android sign-in origins: OFF — %s is unset, so %s answers none and the app opens every other "+
			"origin outside its WebView", envAndroidSSOOrigins, api.DeviceWebPath)
	}
	// Single sign-on, in both directions: on, who may come in and as what.
	if a.cfg.OIDC.on() {
		claim := a.cfg.OIDC.RolesClaim
		if claim == "" {
			claim = "roles"
		}
		l.Printf("single sign-on: ON — %s=%s (%s=%s, label %q from %s), callback %s; a sign-in needs %q in the "+
			"userinfo claim %q (%s, %s), makes a MEMBER on a first sign-in by an email no account has, and is "+
			"re-checked about daily (%s set)",
			envOIDCIssuer, a.cfg.OIDC.Issuer, envOIDCClientID, a.cfg.OIDC.ClientID, a.cfg.oidcLabel(), envOIDCLabel,
			a.cfg.oidcRedirectURL(), a.cfg.OIDC.RequiredRole, claim, envOIDCRequiredRole, envOIDCRolesClaim, envOIDCClientSecret)
	} else {
		l.Printf("single sign-on: OFF — %s is unset (%s, %s, %s, %s, %s), so the sign-in page offers no provider",
			envOIDCIssuer, envOIDCClientID, envOIDCClientSecret, envOIDCRequiredRole, envOIDCRolesClaim, envOIDCLabel)
	}

	if ext.Connectors != nil {
		listener := "no dedicated listener (" + envConnectPort + " unset): the connector routes are on the main port only"
		if a.cfg.ConnectPort != 0 {
			listener = fmt.Sprintf("%s=%d serves ONLY the agent-facing connector surface", envConnectPort, a.cfg.ConnectPort)
		}
		agentsTold := envAgentConnectURL + " is unset, so agents are not told where the proxy is and isolated agents get no network allowance to it"
		if a.cfg.AgentConnectURL != "" {
			agentsTold = fmt.Sprintf("%s=%s is handed to agents as MUSTER_CONNECT_URL", envAgentConnectURL, a.cfg.AgentConnectURL)
		}
		l.Printf("connector store: ENABLED — %s is set; secrets are sealed with AES-256-GCM and agents use them "+
			"only through the proxy. %s; %s", envConnectorEncKey, listener, agentsTold)
	} else if ext.Credentials != nil && a.cfg.AgentConnectURL == "" {
		l.Printf("connector store: MEMBERS' CREDENTIALS ONLY — %s is set, so each member's own Claude and OpenRouter "+
			"credentials are stored (Account → Credentials); %s. Until then every connector route answers 503 and "+
			"the Connectors tab is hidden", envConnectorEncKey, agentConnectorsOff())
	} else {
		l.Printf("connector store: DISABLED — %s is unset, so every connector route answers 503, the "+
			"Connectors tab is hidden, and %s / %s have no effect", envConnectorEncKey, envConnectPort, envAgentConnectURL)
	}

	if ext.Mirror != nil {
		l.Printf("mirrored sessions: ENABLED (%s=1) — hosts running muster-mirror dial GET %s with a "+
			"per-host mirror token (mint one with `muster-server mirror token create <host>`), and their "+
			"tmux sessions are shown (in memory, to the token owner only) as Mirrored cards whose terminal attaches through that tunnel. "+
			"Typing into one needs a sign-in, or a step-up action, from the last %s in that same browser session (%s), "+
			"and a sign-in from the last %s whatever it did since (%s)",
			envMirror, mirror.ConnectPath, stepup.WindowText(), envStepUpWindow, stepup.HumanDuration(stepup.MaxAge()), envStepUpMaxAge)
	} else {
		l.Printf("mirrored sessions: OFF — %s is unset (or there is no database), so GET %s answers 404, "+
			"no mirrored session is listed and the plugin's UI is not drawn", envMirror, mirror.ConnectPath)
	}

	switch {
	case ext.Plugins != nil && ext.PluginGateway != nil:
		l.Printf("plugins: ENABLED (%s=1) — owners mint plugin tokens on /plugins; a plugin POSTs messages to "+
			"/plugin/v1/messages and each is handed to its owner's chief as a fenced turn", envPlugins)
	case ext.Plugins != nil && ext.ChiefHost != nil:
		l.Printf("plugins: ENABLED (%s=1) with the chief on a host (%s=%s): each message is pasted into its owner's chief's window "+
			"while the host reports it idle, and stays queued otherwise", envPlugins, envChiefRuntime, chiefRuntimeHost)
	case ext.Plugins != nil:
		l.Printf("plugins: ENABLED (%s=1) with NO agent gateway (%s): a plugin bound to an officer (Deliver to officer:<id>) is "+
			"delivered to it; an unbound plugin's messages are stored and stay queued, since no chief can be reached", envPlugins, envAgentGateway)
	default:
		l.Printf("plugins: OFF — %s is unset (or there is no database), so every /plugin/* route and /plugins "+
			"answer 404", envPlugins)
	}
	switch {
	case ext.Routing != nil && ext.Plugins == nil:
		l.Printf("session routing: ON (%s=1) WITHOUT plugins — the chief may hand one of its owner's mirrored sessions an "+
			"idea the owner typed in its chat (route_to_session's text, on a turn the owner typed: owner_asked) or one of the "+
			"owner's tasks; a plugin message is never routed (%s is off); a route unanswered after %s (%s for the owner's "+
			"request) goes back to the chief", envSessionRouting, envPlugins, api.RouteTimeout, api.RequestRouteTimeout)
	case ext.Routing != nil:
		l.Printf("session routing: ON (%s=1) — the chief may hand one of its owner's sessions a plugin message, a task or an "+
			"idea the owner typed in its chat (route_to_session); a mirrored window gets it through the send queue, its row marked and gated on its ROUTE "+
			"instead of a sign-in (see internal/api/session_routes.go); %d owner(s) have plugin-bound senders whose verified "+
			"answers relay without approval (%s); a route unanswered after %s (%s for a pull-request review muster routes "+
			"itself, %s; %s for a message its plugin marks human_conversation) goes back to the chief, unless its plugin "+
			"reports a reply sent directly, stamped with that message, first (POST /plugin/v1/messages/{id}/owner-answered)",
			envSessionRouting, ext.Routing.Allow.Owners(), envRouteRelayAllow, api.RouteTimeout, api.PRRouteTimeout, envPRMailSenders,
			api.ConversationRouteTimeout)
	case a.cfg.SessionRouting:
		l.Printf("session routing: INERT — %s=1 but there is no database, so nothing is routed", envSessionRouting)
	default:
		l.Printf("session routing: OFF — %s is unset, so the chief has no route_to_session and POST /api/routes/{id}/reply "+
			"answers 404 (%s is not read)", envSessionRouting, envRouteRelayAllow)
	}
	switch {
	case ext.PRMail != nil:
		l.Printf("pull-request routing: ON (%s) — %d sender(s) whose review mail, VERIFIED by a trusted-senders plugin, goes to the mirrored "+
			"session that created or pushed its pull request, as its host's hook reported it (POST /api/pr-sessions)",
			envPRMailSenders, len(ext.PRMail.Senders))
		if ext.ClosedPRs != nil {
			l.Printf("pull-request routing: a review of a pull request the GitHub App reports already merged or closed is settled by " +
				"muster (no paste, no hand-back, no ask); a pull request it cannot read is handled as open")
		} else {
			l.Printf("pull-request routing: no GitHub App (%s unset), so a review of a merged or closed pull request is handled as any other", envGitHubAppID)
		}
	case len(a.cfg.PRMailSenders) > 0:
		l.Printf("pull-request routing: INERT — %s is set but session routing (%s=1, with the plugin interface) is off, so "+
			"POST /api/pr-sessions answers 404 and nothing is routed", envPRMailSenders, envSessionRouting)
	default:
		l.Printf("pull-request routing: OFF — %s is unset, so POST /api/pr-sessions answers 404 and review mail goes to the chief", envPRMailSenders)
	}
	switch {
	case ext.FleetReport != nil:
		l.Printf("fleet-report requests: ON (%s) — %d sender(s) whose fleet_report_request, VERIFIED by a trusted-senders plugin, muster answers "+
			"itself, with an already-approved reply listing the owner's sessions in the requested window (focus titles, "+
			"repos, pull requests; no host labels, window titles unqualified, never transcripts), only those working under %d "+
			"prefix(es) (%s)",
			envFleetReportSenders, len(ext.FleetReport.Senders), len(ext.FleetReport.Paths), envFleetReportPaths)
	case len(a.cfg.FleetReportSenders) > 0:
		l.Printf("fleet-report requests: INERT — %s is set but the plugin interface is off, so nothing is answered", envFleetReportSenders)
	default:
		l.Printf("fleet-report requests: OFF — %s is unset, so a fleet_report_request goes to the chief as any other mail", envFleetReportSenders)
	}
	switch {
	case ext.MailResume != nil && ext.MailResume.Off:
		l.Printf("mail resume: OFF by its kill switch (%s=1) — %s lists %d owner(s), but mail for a session no window shows goes to the chief",
			envMailResumeOff, envMailResumeAllow, ext.MailResume.Allow.Owners())
	case ext.MailResume != nil:
		l.Printf("mail resume: ON (%s) — for %d owner(s), VERIFIED mail from a listed sender for a session no window shows asks "+
			"that session's host to resume it (claude --resume, a host with -resume-spawn only), at most %d per session and %d per host an hour, "+
			"then routes it there; %s=1 turns it off", envMailResumeAllow, ext.MailResume.Allow.Owners(),
			api.MailResumePerSessionPerHour, api.MailResumePerHostPerHour, envMailResumeOff)
	case a.cfg.MailResumeAllow.Owners() > 0:
		l.Printf("mail resume: INERT — %s is set but session routing (%s=1, with the plugin interface) is off, so nothing is resumed (%s is not read)",
			envMailResumeAllow, envSessionRouting, envMailResumeOff)
	default:
		l.Printf("mail resume: OFF — %s is unset, so mail for a session no window shows goes to the chief (%s is not read)", envMailResumeAllow, envMailResumeOff)
	}
	switch {
	case ext.TaskRouting != nil && len(ext.TaskRouting.DispatchOwners) > 0:
		l.Printf("task routing: ON with DISPATCH (%s=1) — a plugin may hand a task to the chief (route_to_chief); "+
			"the chief may start an agent on an open, ungated task for %d opted-in owner(s) (%s), at most %d live and %d a day, once per task",
			envTaskRouting, len(ext.TaskRouting.DispatchOwners), envChiefDispatchOwners,
			plugins.MaxChiefLiveAgents, plugins.MaxChiefDispatchesPerDay)
	case ext.TaskRouting != nil:
		l.Printf("task routing: ON (%s=1) — a plugin may hand a task to the chief (route_to_chief), which routes it with "+
			"task_route_attention / task_forward; %s is empty, so the chief starts no agent", envTaskRouting, envChiefDispatchOwners)
	case a.cfg.TaskRouting:
		l.Printf("task routing: INERT — %s=1 but the plugin interface is off, so nothing is routed", envTaskRouting)
	default:
		l.Printf("task routing: OFF — %s is unset, so route_to_chief is ignored and the chief has no task-routing tools", envTaskRouting)
	}
	if ext.TaskRouting != nil && ext.ChiefDispatch != nil {
		live, day := a.cfg.OfficerDispatchLive, a.cfg.OfficerDispatchPerDay
		if live <= 0 {
			live = plugins.DefaultOfficerLaneLive
		}
		if day <= 0 {
			day = plugins.DefaultOfficerLanePerDay
		}
		l.Printf("officer lane: an officer's task starts only from its owner's approval card, in its own lane: at most %d live and %d a day "+
			"per owner (%s, %s), apart from the chief's", live, day, envOfficerDispatchLive, envOfficerDispatchPerDay)
	}
	switch {
	case ext.ChiefNudge != nil && chiefNudgesProblem(a.cfg, ext) != "":
		// The registry's verdict, from the same predicate (features.go).
		l.Printf("chief nudges: MISCONFIGURED — %s; nothing is judged or sent", chiefNudgesProblem(a.cfg, ext))
	case ext.ChiefNudge != nil && len(ext.ChiefNudge.Live) > 0:
		l.Printf("chief nudges: ON (%s=1) — every %s the chief judges each owner's sessions idle %s or more (a stall classifier "+
			"first, ask score %.2f defaults to an ask); LIVE for %d owner(s) (%s), shadow for everyone else; needs-you nudges "+
			"LIVE for %d of them (%s), shadow for the rest; nudges quoting the Chief chat LIVE for %d of them (%s), shadow "+
			"for the rest; at most %d nudges an hour",
			envChiefNudges, api.ChiefNudgeInterval, ext.ChiefNudge.Idle, ext.ChiefNudge.AskThreshold,
			len(ext.ChiefNudge.Live), envChiefNudgeLiveOwners, needsYouLiveCount(ext.ChiefNudge), envChiefNudgeNeedsYouLiveOwners,
			chiefChatQuotesLiveCount(ext.ChiefNudge), envChiefNudgeChiefChatQuotesLiveOwners, ext.ChiefNudge.HourlyCap)
	case ext.ChiefNudge != nil:
		l.Printf("chief nudges: ON in SHADOW (%s=1) — every %s the chief judges each owner's sessions idle %s or more (a stall "+
			"classifier first, ask score %.2f defaults to an ask) and the decision is recorded; nothing is sent (%s is empty, "+
			"so %s and %s do nothing)",
			envChiefNudges, api.ChiefNudgeInterval, ext.ChiefNudge.Idle, ext.ChiefNudge.AskThreshold, envChiefNudgeLiveOwners,
			envChiefNudgeNeedsYouLiveOwners, envChiefNudgeChiefChatQuotesLiveOwners)
	case a.cfg.ChiefNudges:
		l.Printf("chief nudges: INERT — %s=1 but there is no database", envChiefNudges)
	default:
		l.Printf("chief nudges: OFF — %s is unset", envChiefNudges)
	}
	switch why := managedSessionsProblem(a.cfg, ext); {
	case !a.cfg.ManagedSessions:
		l.Printf("managed sessions: OFF — %s is unset", envManagedSessions)
	case why != "":
		l.Printf("managed sessions: MISCONFIGURED — %s; nothing is sent", why)
	default:
		l.Printf("managed sessions: ON (%s=1) — every %s the sessions their owners asked their chief to keep going are looked at, and a saved prompt sent to one that is due",
			envManagedSessions, api.ManagedSweepInterval)
	}
	switch {
	case ext.ChiefPrimaryRolloverTokens > 0 && ext.Gateway != nil && ext.ChiefUsage != nil:
		l.Printf("chief primary rollover: ON (%s=%d) — every %s a chief whose primary chat's latest recorded context is over "+
			"that many tokens is given a fresh primary once it is idle",
			envChiefPrimaryRolloverTokens, ext.ChiefPrimaryRolloverTokens, api.ChiefPrimaryRolloverInterval)
	case ext.ChiefPrimaryRolloverTokens > 0:
		l.Printf("chief primary rollover: INERT — %s=%d but there is no agent gateway or no database to read the chief's usage from",
			envChiefPrimaryRolloverTokens, ext.ChiefPrimaryRolloverTokens)
	default:
		l.Printf("chief primary rollover: OFF — %s=0", envChiefPrimaryRolloverTokens)
	}
	switch {
	case ext.Pages != nil:
		quota := ext.PagesUploadBytes
		if quota <= 0 {
			quota = pages.DefaultUploadBytesPerPage
		}
		reuse := "each page keeps one reusable link, its token sealed under " + envConnectorEncKey
		if !ext.Pages.LinksReusable() {
			reuse = "links are hash-only, each address shown once (" + envConnectorEncKey + " is unset)"
		}
		l.Printf("shareable pages: ON (%s=1) — agents publish pages for their owner, and ask before a share link goes live unless the owner "+
			"lets their agents share without asking (a per-owner Account setting); %s; "+
			"links are served at %s<token>, sandboxed (an opaque origin, no page network); a page's files are kept under %s "+
			"until it is deleted, %d bytes per page at most (%s); a page's author assets at most %d bytes each (%s), %d bytes (%s) and %d (%s) "+
			"per page", envPages, reuse, pages.SharePrefix, uploads.PagePrefix, quota, envPagesUploadBytes,
			pages.MaxAssetBytes, envPagesAssetMaxBytes, pages.MaxAssetBytesPerPage, envPagesAssetsMaxBytes, pages.MaxAssetsPerPage, envPagesAssetsMaxCount)
	case a.cfg.Pages:
		l.Printf("shareable pages: INERT — %s=1 but there is no database", envPages)
	default:
		l.Printf("shareable pages: OFF — %s is unset", envPages)
	}
	switch {
	case ext.AskLog != nil:
		classify := "off (" + envAskLogClassify + " is unset): the classifier's columns stay empty"
		if ext.AskLog.JevAtCapture {
			classify = "ON (" + envAskLogClassify + "=1): a kept plain-text question is classified, one call per turn end the stall sweep has not classified"
		}
		l.Printf("ask log: ON (%s=1) — every question an agent asks its owner is recorded with its answer (asks), redacted, "+
			"owner-only; question and answer text cleared after %s (%s), rows deleted after %s; classification at capture %s",
			envAskLog, ext.AskLog.TextTTL, envAskLogTextTTL, asklog.RowTTL, classify)
	case a.cfg.AskLog.On:
		l.Printf("ask log: INERT — %s=1 but there is no database", envAskLog)
	default:
		l.Printf("ask log: OFF — %s is unset; nothing agents ask is recorded", envAskLog)
	}
	// The poller is refused at boot without its pool and database
	// (ccUsageRefusal), so ON here is ON for real.
	if ext.CCUsageInterval > 0 {
		l.Printf("claude account usage: ON (%s=1) — every %s each of the admin's pooled Claude accounts is read with its own "+
			"token, from %s when the token may use it, else from a one-token probe of %s (one output token of quota per read; "+
			"never an account the pool marks cooling); numbers only, in cc_account_usage, served at %s", envCCUsagePoll,
			ext.CCUsageInterval, ccusage.Endpoint, ccusage.ProbeURL, api.CCAccountUsagePath)
		if a.cfg.CCUsage.Push.URL != "" {
			l.Printf("claude account usage push: ON (%s) — after each poll cycle the readings are PUT to the configured URL "+
				"as source_instance %q (expects 204; a failure is logged and counted, and the next cycle pushes again)",
				envCCUsagePushURL, a.cfg.CCUsage.Push.Instance)
		} else {
			l.Printf("claude account usage push: OFF — %s is unset", envCCUsagePushURL)
		}
		if c := a.cfg.CCUsage.Consumer; c.Consumer != "" {
			l.Printf("claude consumer usage push: ON (%s=%s) — this muster's non-officer instances' usage per session and hour is PUT to the "+
				"pool push's HQ route %s as instance %q", envCCConsumerUsage, c.Consumer, consumerusage.ConsumerUsageSuffix, a.cfg.CCUsage.Push.Instance)
		} else {
			l.Printf("claude consumer usage push: OFF — %s is unset", envCCConsumerUsage)
		}
	} else {
		l.Printf("claude account usage: OFF — %s is unset; no account's utilization is read", envCCUsagePoll)
	}
	switch {
	case ext.Episodes != nil:
		l.Printf("session state: ON (%s=1) — every %s each owner's sessions are given a state and every stop an episode "+
			"(session_episodes); each stop is pushed ONCE, with no session text (a waiting window after a %s hold, unless it ended inside it; an idle stop on the chief's decision), "+
			"shown in the Asks page's Stalled / waiting section, and a live chief ask raises no notice", envSessionState, api.SessionStateInterval, api.EpisodeWaitingGrace)
	case a.cfg.SessionState:
		l.Printf("session state: INERT — %s=1 but there is no database", envSessionState)
	default:
		l.Printf("session state: OFF — %s is unset", envSessionState)
	}
	// 🔴 WHAT THE PULL-REQUEST GROUPS NEED IS SAID ON THE LINE (audit round 1
	// 🟡3): their pull requests are session_prs' (wired only with session
	// routing and PR mail) and their states the GitHub App's, so without either
	// Waiting on CI and Done stay empty however the card looks.
	fleetPRs := "pull-request groups ON (session_prs and the GitHub App; states read only for an owner the App admits)"
	switch {
	case ext.PRSessions == nil:
		fleetPRs = "pull-request groups EMPTY: they need session routing + PR mail (" + envSessionRouting + "=1, " + envPRMailSenders + ") for session_prs"
	case ext.FleetPRStates == nil:
		fleetPRs = "pull-request groups EMPTY: every state is unknown with no GitHub App"
	}
	switch {
	case ext.FleetDigest && ext.Episodes != nil:
		l.Printf("fleet digest: ON (%s=1) — the chief panel shows the fleet digest card (each of the owner's own sessions grouped by "+
			"what it needs, no model, no chief turn) and fleet_list carries state, episode, prs and the owner facts; %s", envFleetDigest, fleetPRs)
	case ext.FleetDigest:
		l.Printf("fleet digest: ON (%s=1) — but %s is unset, so the card says there are no states and fleet_list carries none", envFleetDigest, envSessionState)
	case a.cfg.FleetDigest:
		l.Printf("fleet digest: INERT — %s=1 but there is no database", envFleetDigest)
	default:
		l.Printf("fleet digest: OFF — %s is unset", envFleetDigest)
	}
	switch {
	case ext.FleetCairn:
		l.Printf("fleet cairn: ON (%s=1) — the chief is offered session_arc and session_cairn_search and session_context carries a session's arc, read on "+
			"the session's own host by its muster-mirror (which needs MUSTER_MIRROR_CAIRN=1 there); this server holds no Cairn credential", envFleetCairn)
	case a.cfg.FleetCairn:
		l.Printf("fleet cairn: INERT — %s=1 but the mirror is off (%s, and a database)", envFleetCairn, envMirror)
	default:
		l.Printf("fleet cairn: OFF — %s is unset", envFleetCairn)
	}
	switch {
	case ext.MorningReport != nil:
		sc := ext.MorningReport.Schedule
		l.Printf("morning report: ON (%s=1) — one report a day at %02d:%02d %s, %s; "+
			"plan usage %s", envMorningReport, sc.Hour, sc.Minute, morningZoneLine(sc.Loc), morningPushLine(ext.MorningReport.Push), morningPlanUsageLine(ext))
	case a.cfg.MorningReport:
		l.Printf("morning report: INERT — %s=1 but there is no database", envMorningReport)
	default:
		l.Printf("morning report: OFF — %s is unset", envMorningReport)
	}
	if len(a.cfg.ChiefDispatchOwners) > 0 && (ext.TaskRouting == nil) {
		l.Printf("chief dispatch: INERT — %s is set but task routing is off (%s)", envChiefDispatchOwners, envTaskRouting)
	}
	if a.cfg.ChiefSessionRuntimeGatewayIgnored {
		l.Printf("WARNING — %s names %q, which is no longer a chief session runtime (the gateway runtime beside the "+
			"chief was removed); it is ignored — drop it from the deployment", envChiefSessionRuntimes, retiredSessionRuntime)
	}
	if rts := ext.SessionRuntimes; len(rts) > 0 {
		l.Printf("chief session runtimes: ON (%s=%s) — a chief chat session may be started on %s, with a model of its own",
			envChiefSessionRuntimes, strings.Join(rts, ","), strings.Join(rts, " or "))
		if why := a.cfg.opencodeSessionsInert(); why != "" {
			l.Printf("chief session runtimes: opencode is NOT offered — %s; the picker shows Claude Code only", why)
		} else if slices.Contains(rts, agents.SessionRuntimeOpencode) {
			l.Printf("chief session runtimes: opencode is offered to the admin's chief — any OpenRouter model, through the "+
				"chief sessions' spend door (%s); the chief's image must carry opencode (ccd says so on /healthz)", envChiefSessionsKey)
		}
	} else {
		l.Printf("chief session runtimes: OFF — %s is unset, so every chief session is on the chief's own runtime and no picker is drawn",
			envChiefSessionRuntimes)
	}
	switch nss := a.cfg.PluginTaskNamespaces; {
	case len(nss) > 0 && ext.Plugins != nil:
		l.Printf("plugin tasks: ON — POST /plugin/v1/tasks files one task per key in namespace(s) %s (%s)",
			strings.Join(nss, ", "), envPluginTaskNamespaces)
	case len(nss) > 0:
		l.Printf("plugin tasks: INERT — %s is set but the plugin interface is off, so nothing reads it",
			envPluginTaskNamespaces)
	default:
		l.Printf("plugin tasks: OFF — %s is unset, so POST /plugin/v1/tasks answers 503 when plugins are on",
			envPluginTaskNamespaces)
	}
	if pats := a.cfg.PluginOrigins; len(pats) > 0 {
		names := make([]string, len(pats))
		for i, p := range pats {
			names[i] = p.String()
		}
		l.Printf("plugin origins: ON (%s=%s) — a request whose Host is under one is refused 421 on every listener",
			envPluginOrigins, strings.Join(names, ","))
	} else {
		l.Printf("plugin origins: OFF — %s is unset, so no Host is refused as a plugin's", envPluginOrigins)
	}
	addrPolicy := a.cfg.clientAddrPolicy()
	if addrPolicy == nil { // a config not from loadConfig: the strict default, named
		addrPolicy, _ = clientaddr.New(clientaddr.Config{TrustedVar: envTrustedProxies, HeaderVar: envClientIPHeader})
	}
	direct := envDirectClients + " unset (no declaration that clients connect straight to muster)"
	if a.cfg.DirectClients {
		direct = envDirectClients + "=1 (declared: clients connect straight to muster, no proxy in front)"
	}
	l.Printf("%s; %s", addrPolicy.Describe(), direct)
	if w := a.cfg.directClientsWarning(); w != "" {
		l.Printf("%s", w)
	}

	// The agent door to browser flows. The deployment's own names are
	// configuration, and their ABSENCE is a state an operator must be told
	// about: the screen then runs on its generic patterns alone. Non-fatal —
	// the owner's approval of the visible text is the control either way.
	if n := len(a.cfg.FlowAgentDenyWords); n > 0 {
		l.Printf("browser-flow agent screen: %d deployment name(s) from %s are refused in agent-composed "+
			"flow text, on top of the generic patterns (a heuristic; the owner's approval on /flows is the gate)",
			n, envFlowAgentDenyWords)
	} else {
		l.Printf("WARNING — browser-flow agent screen: %s is UNSET, so agent-composed flow text is screened by "+
			"the GENERIC patterns only (addresses, host names, token shapes) and NOT for this deployment's own "+
			"cluster/host/project names. Set it to a comma-separated list. The owner's approval on /flows is "+
			"still required for every run", envFlowAgentDenyWords)
	}
	a.logSTTBanner(ext)
	a.logUploadsBanner(ext)

	if ext.GitHubApp != nil {
		agentsSee := "the `github` connector is backed by it for ADMINS' agents: each approved agent's requests to " +
			"its own repository carry a 1-hour installation token limited to that repository (" +
			envGitHubAppAccess + "=" + string(ext.GitHubApp.Access()) + ": " + ext.GitHubApp.Access().Scope() +
			"), other repositories go out anonymously, and an agent with NO repository (a chief) gets no github access"
		if ext.Connectors == nil {
			agentsSee = "NO connector store, so agents cannot use it"
		}
		l.Printf("github app: ON — %s=%d (its JWT signed with the key in %s) is the admins' GitHub identity (their "+
			"connected-repository checks list its installation repositories; members have none); only "+
			"installations on %s=%s are used; %s",
			envGitHubAppID, a.cfg.GitHubAppID, envGitHubAppKey, envGitHubAppAccounts,
			githubAppAccountList(a.cfg.GitHubAppAccounts), agentsSee)
	} else {
		l.Printf("github app: OFF — %s/%s/%s are unset, so muster has no GitHub identity (no repository is "+
			"connected for dispatch), %s does not apply, and a `github` connector needs a stored token (which "+
			"that setting does not limit)", envGitHubAppID, envGitHubAppKey, envGitHubAppAccounts, envGitHubAppAccess)
	}
	if a.cfg.CheckoutWaitTimeout > 0 {
		l.Printf("checkout wait: %s=%s — a claude-code agent's first turn waits that long for its repository "+
			"checkout (the github approval) before the agent is marked error", envCheckoutWaitTimeout, a.cfg.CheckoutWaitTimeout)
	} else {
		l.Printf("checkout wait: the default %s — a claude-code agent's first turn waits that long for its "+
			"repository checkout (the github approval) before the agent is marked error (%s unset)",
			agents.DefaultCheckoutWaitTimeout, envCheckoutWaitTimeout)
	}

	// 🔴 THE SEAM, ANNOUNCED ON EVERY BOOT. See doc_seams.go.
	//
	// 🔴 THIS LINE USED TO SAY THE ROUTES "REFUSE", AND THAT WAS MEASURED FALSE
	// FOR NINE OF THEM. They answered 200 and did nothing: a dispatch rendered a
	// card over a row that sat `provisioning` for ever, a delete removed the card
	// and left the row, and the log stream sent `: connected` and closed, which
	// reads as "no logs". The refusal is real now and has a NAME — the sentence
	// cites the wrappers BY NAME so the claim can be checked against a symbol
	// rather than believed. Do not soften this back into an unqualified
	// "refuses"; that word is what stopped anyone looking.
	//
	// 🔴 AND IT NAMES TWO WRAPPERS, NOT ONE, BECAUSE THERE ARE TWO NILS. api's
	// combined Provisioner was split into Provisioner (lifecycle) and Gateway
	// (chat), each with its own wrapper, so that a deployment can wire one and have
	// the other keep refusing honestly. A banner that still named one wrapper would
	// be citing a symbol that does not exist — the exact "check it against a symbol"
	// property this line was rewritten to have.
	//
	// 🔴 AND IT IS NOW TWO SENTENCES ABOUT TWO NILS, WHICH IS THE STATE THE SPLIT
	// MADE REACHABLE. A single line describing "agent provisioning" as one thing
	// was true only while both halves were always unwired together. With a
	// lifecycle adapter wired and no gateway, a one-line banner has to pick which
	// half to describe — and either choice is a false claim about the other.
	switch {
	case ext.Provisioner == nil && ext.Gateway == nil:
		// ⚠ THE LINE NOW NAMES THE VARIABLE THAT TURNS IT ON, which is the other
		// half of the both-directions rule bannerLedger enforces: an operator
		// reading "UNWIRED" needs the name they can set, and it was previously
		// findable only by reading this file.
		//
		// ⚠ AND IT NAMES THE RUNTIME-CONFIG BUNDLE TOO, WHICH BRINGS THIS ARM'S
		// COUNT OF "none of these is a misconfiguration" VARIABLES TO FIVE. The pair is
		// REFUSED at boot in this state — config.validateProvisioner will not accept a
		// bundle with no named scheme, because there is then no credential derivation to
		// complete it with — so the only reachable value here is unset. That is exactly
		// why it has to be named: an operator who created the ConfigMap and projected
		// both keys but left MUSTER_AGENT_GATEWAY unset never reaches this line at all
		// (boot refuses), while one who does reach it is told the pair is inert rather
		// than left to infer it from its absence.
		// 🔴 AND IT NAMES *BOTH* VARIABLES, BECAUSE THIS BRANCH IS BOTH TIERS OFF.
		// There are two knobs now and this arm is the only place a reader sees the
		// fully-off state; naming one of them would send an operator who wants chat
		// to set the provisioner variable and conclude, correctly, that it did not
		// turn chat on.
		l.Printf("agent provisioning: UNWIRED (%s=%s, %s=%s) — no api.Provisioner and no "+
			"api.Gateway is wired, so every agent-control route (dispatch, "+
			"start, stop, destroy, logs, chat) is registered and answers 503 at request time "+
			"through api.requireLifecycleProvisioner or api.requireGatewayProvisioner, "+
			"after its own auth check and with provisionerUnwired:true in the body. "+
			"%s HAS NO EFFECT in this state — it is still "+
			"parsed and range-checked at boot, so a malformed value refuses to start, but "+
			"nothing is provisioned so no Service carries a gateway port. The agent "+
			"runtime-config bundle (%s, %s) is UNSET and must be: with no runtime named there "+
			"is no credential derivation to complete it with, so boot refuses the pair. None "+
			"of the four is a misconfiguration; see internal/cmd/server/doc_seams.go",
			envAgentProvisioner, a.cfg.agentProvisioner(), envAgentGateway, a.cfg.agentGateway(),
			envAgentGatewayPort,
			envAgentRuntimeConfig, envAgentRuntimeInstall)
	default:
		// 🔴 THE GATEWAY PORT IS REPORTED ON THE *LIFECYCLE* LINE, NOT ONLY ON THE CHAT
		// ONE, AND THAT IS WHERE IT BELONGS RATHER THAN WHERE IT IS CONVENIENT.
		// agentspec.Build declares the port UNCONDITIONALLY — see its constant's note —
		// so with a provisioner wired it shapes the Service and the `muster.dev/port`
		// annotation of every instance created from here on, whether or not chat is on.
		//
		// 🔴 IT WAS A SILENT STATE AND THE FIRST DRAFT EXEMPTED IT FROM THE BANNER
		// ENTIRELY, with a reason claiming "with no gateway named, nothing in this
		// process resolves an endpoint at all, so the CHAT: UNWIRED line has nothing to
		// say about the port". That is true about RESOLUTION and irrelevant to the
		// hazard, which is at CREATE time. Reachable, with no exotic input: an operator
		// sets MUSTER_AGENT_GATEWAY_PORT to the runtime's SKILLS port — one higher than
		// the gateway's, so an ordinary typo — while chat is off. Nothing says
		// anything. Every agent provisioned in that window gets a Service on the wrong
		// port, and arming chat later does NOT fix them, because Driver.Endpoint reads
		// the create-time annotation and not the current configuration. An exemption
		// documenting that would have been the silencer bannerExempt exists to prevent,
		// so the variable is ledgered and announced in both directions instead.
		//
		// 🔴 THE SERVICE SENTENCE IS QUALIFIED BY *DRIVER*, AND UNQUALIFIED IT WAS FALSE
		// FOR A SUPPORTED DEPLOYMENT. It read "Every instance created from here on gets a
		// Service on gateway port N … recorded in its pod-template annotation" and was
		// printed on BOTH driver arms — but provision.Noop creates no Service, no pod and
		// no annotation, and resolves from DefaultNoopEndpointTemplate instead. `noop` is
		// a deliberately-kept deployment and the banner fixture renders this very line
		// with it. The ledger guard cannot catch that: it checks the variable is NAMED in
		// both arms and that the two lines DIFFER — a words check over a state claim.
		//
		// ⚠ AND THE ANNOTATION PATH IS NOT RESTATED HERE ANY MORE. It said "pod-template
		// annotation", which is wrong — it is on the DEPLOYMENT. That fact now lives in
		// exactly one place, k8s.AnnotationPort's own comment, because it was open-coded
		// in six places and wrong in all six.
		// 🔴 AND THE NON-k8s ARM'S "instead" WAS FALSE IN THE SAME CLASS, ONE DRAFT
		// LATER. It read "…and an address resolves from the driver's own endpoint
		// template instead", which reads as "this variable is inert on noop". It is
		// not: provision.Noop.Endpoint passes spec.PortNumber(DefaultPortName) into
		// ResolveEndpoint and the template supplies only the HOST, so the port this
		// line prints is the port a turn would dial. Measured at three points —
		// 18789 -> http://probe.noop.invalid:18789, 29999 -> :29999, and port 0 is a
		// hard ErrNoEndpoint. So removing one false driver claim from this line left a
		// weaker one in the same place; the sentence now says what is true of noop.
		svcNote := "no Service and no port annotation is created by this driver — the " +
			"address is this driver's own template HOST with that port, so the value still " +
			"decides what a chat turn would dial"
		if a.cfg.agentProvisioner() == provisionerK8s {
			svcNote = "every instance created from here on gets a Service on that port, " +
				"recorded on the Deployment at CREATE time (see k8s.AnnotationPort) — " +
				"changing the variable later does not move an existing instance"
		}
		l.Printf("agent provisioning: LIFECYCLE %s (%s=%s) — dispatch, start, stop, destroy "+
			"and the log routes go through api.requireLifecycleProvisioner. Gateway port %d "+
			"(%s): %s",
			wiredWord(ext.Provisioner == nil), envAgentProvisioner, a.cfg.agentProvisioner(),
			a.cfg.agentGatewayPort(), envAgentGatewayPort, svcNote)
		// Agent kinds. The claude-code arm names ACCOUNTS, never a token: those are
		// subscription credentials and a boot log is read by whoever reads logs.
		if a.cfg.confinedKindsEnabled() {
			line := fmt.Sprintf("agent kinds: %s (%s).", strings.Join(a.cfg.agentKinds(), ", "), envAgentKinds)
			if a.cfg.claudeCodeEnabled() {
				line += fmt.Sprintf(" %s: image %s (%s), Claude accounts [%s] (%s; tokens from %s<NAME>, "+
					"never logged), per-agent PVC at /data, no ServiceAccount token, turn budget %s.",
					agents.KindClaudeCode, a.cfg.AgentCCImage, envAgentCCImage, strings.Join(a.cfg.AgentCCAccountNames, ", "),
					envAgentCCAccounts, envAgentCCTokenPrefix, agents.ClaudeCodeTurnTimeout)
				// 🔴 The job-lane permission bypass is announced in both states, as
				// CONFIGURATION: a pod gets it only when its spec is applied
				// (dispatch, Start, ReapplyProfiles), so a running agent keeps the
				// mode it was started with until then.
				if len(a.cfg.AgentCCBypassPools) > 0 {
					line += fmt.Sprintf(" Job-lane permission bypass CONFIGURED for worker pools [%s] (%s): applied "+
						"when an agent's spec is applied (dispatch, Start, reapply), never to an agent holding an "+
						"approved GitHub grant; running agents keep the mode they were started with until then.",
						strings.Join(a.cfg.AgentCCBypassPools, ", "), envAgentCCBypassPools)
				} else {
					line += fmt.Sprintf(" No worker pool is configured for job-lane permission bypass (%s unset); "+
						"a running agent keeps its mode until its spec is re-applied (Start or reapply), and leaving "+
						"bypass means destroying and recreating the agent.", envAgentCCBypassPools)
				}
				// The task agents' session bypass, in both states, as
				// CONFIGURATION (applied when a spec is applied).
				if a.cfg.AgentCCBypassTasks && a.cfg.chiefCompose() {
					// agentspec.TaskBypassEligible is false in the Compose
					// container, so the setting changes nothing there.
					line += fmt.Sprintf(" Task agent bypass: INERT — %s=1 has no effect in the Compose container "+
						"(its agents keep their pre-allowed tools).", envAgentCCBypassTasks)
				} else if a.cfg.AgentCCBypassTasks {
					line += fmt.Sprintf(" Task agent bypass: ON (%s=1) — every unpooled, non-chief, non-officer agent "+
						"runs every tool with no permission prompt and keeps public egress, GitHub grant or not; an "+
						"injected command could send its Claude token, %s or a connector token to any public host. "+
						"Applied when an agent's spec is applied (dispatch, Start, reapply); running agents keep the "+
						"mode they were started with until then, and leaving the bypass means destroying and "+
						"recreating the agent.", envAgentCCBypassTasks, agentspec.EnvToken)
				} else {
					line += fmt.Sprintf(" Task agent bypass: OFF (%s unset): task agents keep permission prompts.",
						envAgentCCBypassTasks)
				}
				// Private-repository pools, in both states: which pools clone and fetch
				// with a deploy key (names of the pool, repository and Secret only —
				// the key is never read by this process).
				if len(a.cfg.AgentCCPoolDeployKeys) > 0 {
					pools := make([]string, 0, len(a.cfg.AgentCCPoolDeployKeys))
					for p, k := range a.cfg.AgentCCPoolDeployKeys {
						pools = append(pools, p+"="+k.Repo+" (Secret "+k.Secret+")")
					}
					slices.Sort(pools)
					line += fmt.Sprintf(" Read-only deploy keys CONFIGURED for worker pools [%s] (%s): those pools' "+
						"workers clone, and their jobs fetch, that one repository through a key holder (a second container, "+
						"another uid) that alone mounts the key, and their jobs get none of its agent configuration; a "+
						"worker gets the holder when its spec is applied (dispatch, Start, reapply).",
						strings.Join(pools, ", "), envAgentCCPoolDeployKeys)
				} else {
					line += fmt.Sprintf(" No worker pool has a deploy key (%s unset): every pool clones and fetches "+
						"anonymously, so pools serve public repositories only.", envAgentCCPoolDeployKeys)
				}
				// Egress-locked pools: listed in MUSTER_AGENT_CC_EGRESS_LOCKED_POOLS
				// or given a deploy key. muster removes their egress and labels
				// them; the operator's cluster policy is their only allow.
				if pools := a.cfg.egressLockedPools(); len(pools) > 0 {
					line += fmt.Sprintf(" Egress LOCKED for worker pools [%s] (%s, and every deploy-key pool): their "+
						"NetworkPolicy allows no DNS and no public address, and their pods carry %s=%s and %s=<pool>, so "+
						"the operator's cluster policy selecting that label is their ONLY egress allow (none = nothing "+
						"public); applied when a worker's spec is applied.", strings.Join(pools, ", "),
						envAgentCCEgressLockedPools, agentspec.LabelEgress, agentspec.EgressLocked, agentspec.LabelPool)
				}
			}
			l.Print(line)
			// The confined kind's network line (claude-code is the one confined kind).
			label := agents.KindClaudeCode
			// ⚠ "WRITTEN", NOT "ENFORCED". This process writes a NetworkPolicy object;
			// the cluster's network plugin is what enforces one, and nothing here can
			// observe that. The line says what a NEW or RE-APPLIED agent gets — an
			// agent created by an older build keeps running without a policy until
			// it is next applied, which for an operator means stop then start. It
			// also names the RBAC rule, because on this configuration DESTROYING ANY
			// agent needs it (doc_seams.go entry 5).
			if a.cfg.agentNetworkPolicy() {
				l.Printf("%s network: a NetworkPolicy is WRITTEN per agent before its pod, and the agent is "+
					"refused if it cannot be — ingress only from pods labelled [%s] (%s) in namespace %s (%s), "+
					"egress only DNS and TCP %d to public IPv4 addresses. An OFFICER instance (its session "+
					"runs with permissions bypassed) gets that policy WITHOUT the public rule and WITHOUT the DNS "+
					"rule — egress the connect port only — so name-filtered DNS and the Anthropic API must be "+
					"allowed by a cluster-side FQDN policy (docs/officers.md); an officer started by an older "+
					"build keeps its old rules until it is "+
					"stopped and started. Enforcement is the cluster network "+
					"plugin's, not this server's. That selector is what a policy written FROM NOW ON gets: an "+
					"agent created before this build has NO policy, and an existing policy keeps its old "+
					"selector, until that agent is stopped and started. This server's ServiceAccount needs "+
					"%s on networkpolicies.networking.k8s.io — to create a %s agent, and to DESTROY ANY agent",
					label, a.cfg.AgentNetpolFromLabels, envAgentNetpolFromLabels,
					a.cfg.AgentNetpolFromNS, envAgentNetpolFromNS, agentspec.ClaudeCodePublicEgressPort,
					strings.Join(networkPolicyVerbs(), "/"), label)
				// Officer egress, in both states: what an officer's lock admits
				// on top of the connect port (officers only; agentspec.
				// claudeCodeNetworkFor).
				l.Print(officerEgressBannerLine(a.cfg))
			} else {
				l.Printf("%s network: NOT CONFINED — %s=%s writes no NetworkPolicy (%s and %s apply to the %s "+
					"driver only)",
					label, envAgentProvisioner, a.cfg.agentProvisioner(),
					envAgentNetpolFromNS, envAgentNetpolFromLabels, provisionerK8s)
			}
		} else {
			l.Printf("agent kinds: %s only (%s unset or naming only it)", agents.KindGateway, envAgentKinds)
		}
		// 🔴 THE CHAT HALF GETS ITS OWN LINE AND NAMES ITS OWN WRAPPER, because
		// with lifecycle wired this is the half an operator will be surprised by.
		// A dispatched agent exists, its pod runs, its logs stream — and its first
		// turn never happens, because nothing can hand it the note. The line says
		// where that shows up (agents.kickoff_error) so the reader is not left to
		// infer it from a card that looks healthy.
		if ext.Gateway == nil {
			// ⚠ THE SENTENCE "no api.Gateway implementation exists in this module" WAS
			// TRUE AND IS NOT ANY MORE — internal/agentgateway is one. What makes this
			// branch reachable now is a deployment that did not NAME a runtime, so the
			// line says that instead: an operator reading UNWIRED needs the variable
			// they can set, which is the property bannerLedger enforces in both
			// directions.
			// 🔴 THIS LINE USED TO SAY A KICKOFF DISPATCH "CREATES THE INSTANCE AND
			// CANNOT DELIVER THE FIRST MESSAGE", AND THAT IS NO LONGER WHAT HAPPENS —
			// recorded here rather than silently reworded, because the old sentence is
			// what an operator debugging an older pod will remember. Such a dispatch is
			// now REFUSED before anything is built
			// (agentprovision.KickoffRefusalReason): the promise cannot be kept on this
			// configuration, so it is not made. Both field names stay, because both are
			// still where something is written — pending_note by the create handler, and
			// kickoff_error by a START, which is deliberately NOT refused (see
			// agentprovision.Adapter.Start on why refusing it would remove capability
			// that works).
			l.Printf("agent provisioning CHAT: UNWIRED (%s=%s) — no agent runtime is named, so "+
				"nothing is wired to api.Extensions.Gateway and the two chat routes answer 503 "+
				"through api.requireGatewayProvisioner with %s:true. A dispatch with a kickoff is "+
				"therefore REFUSED and provisions NOTHING — the row goes to `error` carrying the "+
				"reason and the remedy, the note stays in agents.pending_note, and the refusal "+
				"names %s as the variable to set. A START is still allowed and still records an "+
				"owed first turn in agents.kickoff_error. 🔴 AND NO AGENT RUNTIME-CONFIG BUNDLE IS "+
				"INSTALLED (%s and %s are unset, and boot requires them unset in this state): a "+
				"provisioned instance then runs the image's own entrypoint with NO configuration, "+
				"which is MEASURED to exit 78 with `Missing config` and crashloop reporting 0/1. So "+
				"this combination provisions pods that never serve — name a runtime to install one. "+
				"See internal/cmd/server/doc_seams.go entry 1",
				envAgentGateway, a.cfg.agentGateway(), api.ProvisionerUnwiredField, envAgentGateway,
				envAgentRuntimeConfig, envAgentRuntimeInstall)
		} else {
			// 🔴 IT NAMES THE RUNTIME, NOT JUST "WIRED", BECAUSE THE RUNTIME IS WHAT
			// DECIDES THE BEARER DERIVATION AND THE MODEL SENTINEL. Those are wire
			// contracts with the agent IMAGE, and both fail as a 401 or a 400 from
			// inside a turn — the two failures an operator is most likely to read as a
			// credential or model problem.
			//
			// 🔴 AND THE NAME IS READ OFF THE CONSTRUCTED GATEWAY, NOT OFF THE CONFIG.
			// An earlier revision printed a.cfg.agentGateway() while its own comment
			// claimed the line said "which formula this process is using" — a readback
			// of the REQUEST, not of the object, so a buildGatewayWith that mapped a value
			// to the wrong Runtime would print the value the operator set and be wrong.
			// The type assertion is what makes this the object's own answer.
			//
			// ⚠ AND IT IS UNPINNED, STRUCTURALLY, WHICH IS WORTH SAYING SO A LATER
			// SIMPLIFICATION DOES NOT SILENTLY REVERT IT. With exactly one legal
			// non-none scheme the config value and the object's answer CANNOT disagree,
			// so deleting this assertion leaves the whole suite green — measured. It
			// becomes pinnable the moment a second Runtime exists — AND SO DOES THE
			// MAPPING, which an earlier wording said was already "covered by" the
			// gw.Runtime() assertion in
			// TestNamingARuntimeWiresAGatewayAndNotNamingOneWiresNothing. That assertion
			// is real but cannot distinguish a correct mapping from a wrong one while
			// only one scheme is legal: it conceded the unpinnability in its first half
			// and asserted coverage in its second. Both tests are owed by whoever adds
			// the second Runtime. ⚠ The name is on ONE line deliberately: splitting it
			// across a line break made internal/modulegate's citation gate read a test
			// that does not exist — the gate was right, and it caught this.
			scheme := a.cfg.agentGateway()
			if r, ok := ext.Gateway.(interface{ Runtime() string }); ok {
				scheme = r.Runtime()
			}
			// 🔴 "WIRED" IS NOT "REACHABLE", AND SAYING ONLY THE FIRST IS THE FALSEHOOD
			// THIS LINE SHIPPED IN REVIEW. BOTH of the blockers that sentence was about
			// are closed now, and the line is rewritten rather than deleted because what
			// replaces them is weaker evidence, not no gap:
			//
			//   - THE ADDRESS. It read "agentspec.Build declares no port and no endpoint,
			//     so this driver resolves no address … every such turn fails with
			//     <ErrNoEndpoint>". agentspec.Build now declares the gateway port
			//     (agentspec.DefaultGatewayPort, overridable by
			//     MUSTER_AGENT_GATEWAY_PORT), the kubernetes driver renders the Service,
			//     and Endpoint() resolves —
			//     TestAnAgentThisBinaryProvisionsResolvesAnEndpoint drives that through
			//     the real driver over a fake clientset.
			//   - THE CREDENTIAL. doc_seams entry 1 blocker (2): the bearer is
			//     sha256("gw-" + $HOOKS_TOKEN), read from the agent CONTAINER's own
			//     environment, and agentspec shipped the row's token only as
			//     MUSTER_HOOK_TOKEN. It now ships under agentspec.EnvGatewayToken too,
			//     and TestTheProvisionedContainerCanDeriveTheBearerMusterSends
			//     reproduces the container's derivation over the built spec and requires
			//     the two bearers to match.
			//
			// 🔴 SO WHY THE LINE STILL REFUSES TO SAY "REACHABLE": the container half of
			// that derivation is a shell command in the agent image's OWN deployment, in
			// another repository this module cannot read, and no turn has ever been made
			// against an instance THIS binary created. Two tests agreeing about bytes is
			// not a runtime accepting them — the Makefile's test-liveenv target is what
			// closes that, and it needs a reachable runtime. "NOT VERIFIED REACHABLE" is
			// the honest word and it is deliberately not the old one: claiming the fix
			// landed is a different claim from claiming it works.
			l.Printf("agent provisioning CHAT: WIRED %s=%s (%s=%s) — the two chat routes no longer "+
				"refuse at api.requireGatewayProvisioner. 🔴 WIRED IS NOT VERIFIED REACHABLE: both "+
				"in-repo blockers are closed — the spec declares port %d so the driver renders a "+
				"Service and resolves an address, and the row's token now ships as %s, the variable "+
				"this bearer is derived from — but the container half of that derivation lives in "+
				"the agent image's own deployment, which nothing here can read, so the first turn "+
				"against an agent this binary provisioned is still the measurement. A dispatch with a "+
				"kickoff is ACCEPTED: the kickoff deliverer (internal/agentkickoff, every %s) hands "+
				"each owned agent's pending note to its instance through this gateway once the "+
				"instance is ready, and records a failed or EMPTY first turn in agents.kickoff_error. "+
				"The agent runtime-config bundle IS INSTALLED: %s (%d bytes) is placed at %s, %s (%d bytes) "+
				"REPLACES the image's entrypoint as the container's command, and the derived "+
				"credential travels as %s. 🔴 THAT SCRIPT IS THE OPERATOR'S AND NOTHING HERE CAN "+
				"CHECK IT: if it does not install the file and re-exec the real entrypoint, the "+
				"instance does not serve — the startup probe is what reports that. "+
				"See internal/cmd/server/doc_seams.go entry 1",
				envAgentGateway, scheme, envAgentGatewayModel, a.cfg.AgentGatewayModel,
				a.cfg.agentGatewayPort(), agentspec.EnvGatewayToken, agentkickoff.DefaultInterval,
				envAgentRuntimeConfig, len(a.cfg.AgentRuntimeConfig), agentspec.RuntimeConfigPath,
				envAgentRuntimeInstall, len(a.cfg.AgentRuntimeInstall), agentspec.EnvGatewayBearer)
		}
	}
}

// wiredWord renders a nil-ness as the banner's vocabulary.
//
// ⚠ IT TAKES "IS IT NIL" RATHER THAN "IS IT WIRED" SO THE CALL SITE READS AS THE
// CHECK IT PERFORMS. The inverted form (`wiredWord(ext.Provisioner != nil)`) is
// one keystroke from its own opposite and the banner would then confidently
// report the state the server is not in — which is the failure this whole
// function exists to prevent.
func wiredWord(isNil bool) string {
	if isNil {
		return "UNWIRED"
	}
	return "WIRED"
}

// missingRouterCredential names the router variable(s) that are empty when the
// URL is set but router.New still built nothing.
//
// 🔴 IT NAMES WHAT IS ACTUALLY EMPTY RATHER THAN THE FIRST PLAUSIBLE CAUSE.
// router.New's predicate is `base == "" || token == "" || actor == ""`, and the
// banner that this replaces collapsed all three into one sentence blaming the
// URL. The whole value of the line is that the reader goes and sets the right
// variable, so the predicate here has to be the SAME one router.New applies —
// which is why it reads the fields rather than re-deriving a reason.
//
// ⚠ THE ACTOR ARM IS REACHABLE ONLY FROM A CONFIG THAT DID NOT COME FROM
// loadConfig, WHICH DEFAULTS IT TO defaultRouterActor. buildApp takes a config
// value, so a caller constructing one directly (every wiring test does) can
// still present an empty actor — and a banner that could not say so would be
// silent about the one case that reaches it.
func missingRouterCredential(c config) string {
	var missing []string
	if c.RouterToken == "" {
		missing = append(missing, envRouterToken)
	}
	if c.RouterActor == "" {
		missing = append(missing, envRouterActor)
	}
	switch len(missing) {
	case 0:
		// Not reachable through the branch that calls this — it is guarded by a
		// non-empty URL and a non-Configured port — but a silent "" here would
		// read as a complete sentence with the reason missing.
		return "the router client was not built even though every variable is set, " +
			"which should be impossible and is worth reporting"
	case 1:
		return missing[0] + " is unset"
	default:
		return strings.Join(missing, " and ") + " are unset"
	}
}

// authConfig is the ONE place this binary's config becomes an api.AuthConfig.
//
// 🔴 A SECOND CONSTRUCTION SITE IS HOW THE BOOT BANNER STOPS DESCRIBING THE
// SERVER. buildApp and every refusal line below read the same value, so a field
// added to api.AuthConfig and wired in one place but not the other cannot make
// the banner report a posture the server is not in.
func (c config) authConfig() api.AuthConfig {
	return api.AuthConfig{
		HookToken:     c.HookToken,
		ServiceToken:  c.ServiceToken,
		UIPassword:    c.UIPassword,
		SecureCookies: c.SecureCookies,
		Mode:          api.AuthMode(c.AuthMode),
		PublicURL:     c.PublicURL,
		BrowserPort:   c.BrowserPort,
	}
}

// goTrueAuth builds the GoTrue wiring from cfg over pool.
func goTrueAuth(cfg config, pool *pgxpool.Pool) api.GoTrueAuth {
	secret := []byte(cfg.GoTrueSecret)
	store := users.NewPG(pool)
	return api.GoTrueAuth{
		Client:   &gotrue.Client{BaseURL: cfg.GoTrueURL, Secret: secret, Issuer: gotrueIssuer},
		Verifier: gotrue.Verifier{Secret: secret, Issuer: gotrueIssuer, Audience: gotrueAudience, Skew: goTrueSkew()},
		Users:    store,
		Accounts: store,
	}
}

// browserAuthRefusal reports why the human web tier will refuse, or "".
func (c config) browserAuthRefusal() string { return c.authConfig().BrowserAuthRefusal() }

// serviceWriteRefusal reports why the service-to-service tier will refuse, or "".
func (c config) serviceWriteRefusal() string { return c.authConfig().ServiceWriteRefusal() }

// checkGitHubApp lists the App's installations once at boot and logs the
// outcome. A failure (a 401 from a wrong key or a skewed clock) is also recorded
// as the App's problem, which the connector request card and the agent cards
// show, so it is not only in this log.
func checkGitHubApp(ctx context.Context, app *githubapp.App, logger *log.Logger) {
	cctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	logins, err := app.Check(cctx)
	if err != nil {
		logger.Printf("github app: the boot check FAILED: %v", err)
		errlog.Report(errlog.Event{Source: errlog.SourceServer, Kind: "boot.github_app", Message: err.Error(), Location: "githubapp.(*App).Check"})
		return
	}
	if r := app.Renames(); len(r) > 0 {
		logger.Printf("github app: RENAMED allowlisted account(s), still used by id: %s — update %s",
			strings.Join(r, ", "), envGitHubAppAccounts)
	}
	if len(logins) == 0 {
		logger.Printf("github app: App %d authenticates but is installed on NO allowlisted account: install it (with "+
			"the repositories agents should reach) on an account in %s before approving any agent's github request",
			app.AppID(), envGitHubAppAccounts)
		return
	}
	logger.Printf("github app: App %d authenticates and is installed on %s", app.AppID(), strings.Join(logins, ", "))
}

// githubAppAccountList prints the allowlist as configured: login:id, ...
func githubAppAccountList(accs []githubapp.Account) string {
	parts := make([]string, 0, len(accs))
	for _, a := range accs {
		parts = append(parts, a.Login+":"+strconv.FormatInt(a.ID, 10))
	}
	return strings.Join(parts, ",")
}

// chiefChatQuotesLiveCount is how many owners' Chief-chat quotes can be live:
// those in BOTH MUSTER_CHIEF_NUDGE_LIVE_OWNERS and
// MUSTER_CHIEF_NUDGE_CHIEF_CHAT_QUOTES_LIVE_OWNERS (a needs-you one needs the
// needs-you list as well; one listed only in the Chief-chat list is shadow,
// and is not counted).
func chiefChatQuotesLiveCount(c *api.ChiefNudges) int {
	n := 0
	for id := range c.ChiefChatQuotesLive {
		if c.Live[id] {
			n++
		}
	}
	return n
}

// needsYouLiveCount is how many owners' needs-you nudges are live: those in
// BOTH MUSTER_CHIEF_NUDGE_LIVE_OWNERS and
// MUSTER_CHIEF_NUDGE_NEEDS_YOU_LIVE_OWNERS (one listed only in the second is
// shadow, and is not counted).
func needsYouLiveCount(c *api.ChiefNudges) int {
	n := 0
	for id := range c.NeedsYouLive {
		if c.Live[id] {
			n++
		}
	}
	return n
}

// withInternalHTTP presents each internal_http connector through store, to
// admins' agents ONLY (authz.IsAdmin: the service is the deployment's, and it
// reaches inside the network), logging one boot line per connector.
func withInternalHTTP(store connectors.Store, list []*connectors.InternalHTTP, logger *log.Logger) connectors.Store {
	for _, ih := range list {
		ih.Logger = logger
		store = connectors.WithVirtual(store, ih, authz.IsAdmin)
		logger.Printf("internal_http connector %s: %s %s under %s (cap %d bytes, timeout %s; admins' agents, approved "+
			"per agent)", ih.Name(), ih.MethodsText(), ih.BaseURL(), ih.PathPrefix(), ih.MaxResponseBytes(), ih.Timeout())
	}
	return store
}

// declaresKube reports whether any declared officer has a `kube` block.
func declaresKube(list []officers.Officer) bool {
	for _, o := range list {
		if o.Kube != nil {
			return true
		}
	}
	return false
}

// focusSummarizer is the focus summarizer for cfg: ScaleDown's client on
// OpenRouter, spending each owner's key from plane, with MUSTER_FOCUS_MODEL's
// model (cfg.FocusModel).
func focusSummarizer(cfg config, plane *credentials.Plane) *focus.ScaleDown {
	return &focus.ScaleDown{Key: plane.OpenRouterKey, Missing: credentials.IsNoCredential, Model: cfg.FocusModel}
}

// morningZoneLine is the banner's words for the morning report's zone: the
// IANA name MUSTER_MORNING_REPORT_TZ set, or — unset — the server's local zone
// with its current UTC offset, since time.Local's own name may be just "Local".
func morningZoneLine(loc *time.Location) string {
	if loc == time.Local {
		return fmt.Sprintf("in the server's local zone, now %s (%s unset)", time.Now().Format("MST, UTC-07:00"), envMorningReportTZ)
	}
	return fmt.Sprintf("%s (%s)", loc, envMorningReportTZ)
}

// morningPushLine says, on the morning report's boot line, whether the report
// is pushed (MUSTER_MORNING_REPORT_PUSH) or only stored for the hub and
// /morning.
func morningPushLine(push bool) string {
	if push {
		return "pushed only on a day something happened (" + envMorningReportPush + "=1)"
	}
	return "NOT PUSHED: it is at /morning (" + envMorningReportPush + " is unset)"
}

// morningPlanUsageLine says, on the morning report's boot line, whether its
// plan-usage part has readings to show.
func morningPlanUsageLine(ext api.Extensions) string {
	if ext.CCUsage == nil || ext.CCUsageInterval == 0 {
		return "NOT TRACKED (" + envCCUsagePoll + " is unset; the report says so)"
	}
	return "from the usage poll"
}

// applyPageAssetCaps sets the page asset caps in force from cfg (each 0 or
// unset leaves its default): before the server serves a request.
func applyPageAssetCaps(cfg config) {
	pages.MaxAssetBytes, pages.MaxAssetBytesPerPage, pages.MaxAssetsPerPage =
		cmp.Or(cfg.PagesAssetMaxBytes, pages.DefaultMaxAssetBytes),
		cmp.Or(cfg.PagesAssetsMaxBytes, pages.DefaultMaxAssetBytesPerPage),
		cmp.Or(cfg.PagesAssetsMaxCount, pages.DefaultMaxAssetsPerPage)
}
