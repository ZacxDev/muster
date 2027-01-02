package api

import (
	"context"
	"net/http"
	"sort"
	"time"

	"github.com/ZacxDev/muster/internal/mirror"
)

// DoctorPath is the server half of `muster doctor` (cmd/muster/doctor.go): the
// facts only the server can state about itself, as one JSON document.
const DoctorPath = "/api/doctor"

// DoctorReport is GET /api/doctor's body.
//
// 🔴 EVERY FIELD IS READ FROM THE SAME STATE THE FEATURE ITSELF READS, NOT FROM
// THE CONFIGURATION THAT WAS MEANT TO PRODUCE IT. Push is "the push routes
// would serve" (pushServed), dictation is "a microphone would be drawn"
// (dictatePath), and each host's Online is the tunnel hub's — so a doctor that says PASS and a phone
// that shows the feature cannot disagree about whether it exists.
//
// ⚠ IT CARRIES NO SECRET AND NO PER-USER CONTENT: booleans and
// the viewing principal's own host names. The route is still behind the armed
// hook token (or a personal token). An unarmed server cannot boot
// (internal/cmd/server), and one built without that check answers this route
// the armed server's 401, like every hook-tier route.
type DoctorReport struct {
	// AuthMode is "password" or "gotrue".
	AuthMode string `json:"auth_mode"`
	// BrowserPort is the browser listener's port (MUSTER_BROWSER_PORT) in
	// gotrue mode, the only port a browser signs in on there; absent in
	// password mode, where every listener serves browsers.
	BrowserPort int `json:"browser_port,omitempty"`
	// HookTokenArmed: MUSTER_HOOK_TOKEN is set and usable (HookArmingRefusal
	// is empty). Stated even though a hook-token caller only gets here on an
	// armed server, because a PERSONAL token is admitted either way and must
	// not read as proof the shared machine tier is closed.
	HookTokenArmed bool `json:"hook_token_armed"`
	// Push: the Web Push routes serve (the VAPID triple and a database).
	Push bool `json:"push"`
	// Dictation: a message box draws a microphone (MUSTER_STT_TOKEN set).
	// Whether the service actually transcribes is the client's check: it
	// sends a sample through POST /transcribe.
	Dictation bool `json:"dictation"`
	// Database names the login the server reached Postgres with at boot
	// (Extensions.DatabaseSource): "DATABASE_URL", or "DATABASE_URL_FILE
	// (fallback)". Absent with no database, and from a server that predates it.
	Database string       `json:"database,omitempty"`
	Mirror   DoctorMirror `json:"mirror"`
	// Features is every feature in the registry (features.go): its state, why,
	// and how to turn it on — variable NAMES, never values. Empty, not null,
	// when no registry is installed.
	Features []FeatureView `json:"features"`
	// Officers is each of the principal's officers and what keeps its
	// runtime from starting an instance (doctor_officers.go). Empty, not
	// null, with none; absent from a server that predates it.
	Officers []DoctorOfficer `json:"officers"`
	// ErrorReports is whether this server sends its error log to an intake,
	// and how that last went (error_reports.go). Absent from a server that
	// predates it.
	ErrorReports DoctorErrorReports `json:"error_reports"`
}

// DoctorMirror is the mirror plugin as the viewing principal sees it.
type DoctorMirror struct {
	// Enabled: MUSTER_MIRROR=1 with a database (the plugin is wired).
	Enabled bool `json:"enabled"`
	// Hosts is every host the principal holds a live token for, plus any host
	// the hub lists that has none (a token revoked while it was connected),
	// sorted by name. Empty, not null, when there are none.
	Hosts []DoctorHost `json:"hosts"`
	// HostsError is why the token list could not be read ("" when it was).
	HostsError string `json:"hosts_error,omitempty"`
}

// DoctorHost is one mirrored host.
type DoctorHost struct {
	Host string `json:"host"`
	// Token: the principal holds an unrevoked mirror token for it.
	Token bool `json:"token"`
	// Online: its muster-mirror is connected now (the hub's view).
	Online bool `json:"online"`
	// Interactive: it advertised -interactive.
	Interactive bool `json:"interactive"`
}

// MirrorHostPath is a machine's OWN view of itself, on its mirror token: is
// the hub holding a live tunnel from it? `muster doctor` on a joining machine
// asks it (its `this-host` check), because that machine holds no hook token
// and its user service reads `active` while it retries a refused token.
const MirrorHostPath = "/mirror/host"

// MirrorHostReport is GET /mirror/host's body.
type MirrorHostReport struct {
	// Host is the host the presented token was minted for.
	Host string `json:"host"`
	// Online: the tunnel hub holds a live connection from that host now.
	Online bool `json:"online"`
	// Interactive: that connection advertised -interactive.
	Interactive bool `json:"interactive"`
	// OtherToken: a connection under this host name is live, but it was made
	// with ANOTHER token of the same owner — a second machine minted under the
	// same name. Online is false then: this machine is not the one connected.
	OtherToken bool `json:"other_token,omitempty"`
	// Held: THIS machine is a team host's HELD second connection (team
	// sharing 2b.2, mirror/teamhold.go), told by the attempt code the request
	// presents: another connection is live for the team host under the same
	// token, and a manager must confirm this one on /teams/<id>/hosts by that
	// code. Online is false then, though the token matches.
	Held bool `json:"held,omitempty"`
	// HeldUnknown: a team host is live, machines are held for it, and this
	// request's attempt code is neither held nor the live connection's (or it
	// sent none): this machine may be a held one, so the doctor must not say
	// "connected" (#688 round 1, Y1).
	HeldUnknown bool `json:"held_unknown,omitempty"`
}

// mirrorHeldReader is the mirror plugin's held-attempt check
// (mirror.Service.HeldHere), asserted so a fake without it reports no hold.
type mirrorHeldReader interface {
	HeldHere(ctx context.Context, host string, r *http.Request) (held, unknown bool)
}

func (s *Server) registerDoctorRoutes(mux Mux) {
	mux.HandleFunc("GET "+DoctorPath, s.requireArmedHookToken(s.handleDoctor))
	// requireMirrorHostToken answers 404 without the mirror plugin, 401 for a
	// token that is not live, and admits the token's OWNER (ViaMirrorHost):
	// the answer names only the token's own host.
	mux.HandleFunc("GET "+MirrorHostPath, s.requireMirrorHostToken(s.handleMirrorHost))
}

func (s *Server) handleMirrorHost(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	t, _ := r.Context().Value(mirrorHostCtxKey{}).(mirror.Token)
	rep := MirrorHostReport{Host: t.Host}
	if s.ext.Mirror != nil {
		// Matched on the TOKEN, not only the name: two machines minted under
		// one name share a hub entry, and only the token says whose it is.
		id, tracked := s.ext.Mirror.HostToken(r.Context(), t.Host)
		for _, hv := range s.ext.Mirror.Hosts(r.Context()) {
			if hv.Host != t.Host || !hv.Online {
				continue
			}
			if tracked && id == t.ID {
				rep.Online, rep.Interactive = true, hv.Interactive
			} else {
				rep.OtherToken = true
			}
		}
		// 🔴 A HELD team host machine shares the live one's token, so the
		// token match above says Online for it: it is not.
		if hr, ok := s.ext.Mirror.(mirrorHeldReader); ok && rep.Online {
			switch held, unknown := hr.HeldHere(r.Context(), t.Host, r); {
			case held:
				rep.Online, rep.Interactive, rep.Held = false, false, true
			case unknown:
				rep.HeldUnknown = true
			}
		}
	}
	s.writeJSON(w, http.StatusOK, rep)
}

func (s *Server) handleDoctor(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
	defer cancel()
	rep := DoctorReport{
		AuthMode:       "password",
		HookTokenArmed: s.auth.HookArmingRefusal() == "",
		Push:           s.pushServed(),
		Dictation:      s.dictatePath() != "",
		Database:       s.ext.DatabaseSource,
		Mirror:         DoctorMirror{Hosts: []DoctorHost{}},
		Features:       FeatureViews(s.features),
	}
	if s.auth.goTrueMode() {
		rep.AuthMode = "gotrue"
		rep.BrowserPort = s.auth.BrowserPort
	}
	if s.ext.Mirror != nil {
		rep.Mirror.Enabled = true
		rep.Mirror.Hosts, rep.Mirror.HostsError = s.doctorHosts(ctx)
	}
	rep.Officers = s.doctorOfficers(ctx, adminOwner(r))
	rep.ErrorReports = s.doctorErrorReports()
	s.writeJSON(w, http.StatusOK, rep)
}

// doctorHosts joins the hosts the principal holds live tokens for with the
// hosts the hub lists, so a host that never connected is reported (offline)
// rather than absent.
func (s *Server) doctorHosts(ctx context.Context) ([]DoctorHost, string) {
	byHost := map[string]*DoctorHost{}
	var order []string
	add := func(h string) *DoctorHost {
		if d, ok := byHost[h]; ok {
			return d
		}
		byHost[h] = &DoctorHost{Host: h}
		order = append(order, h)
		return byHost[h]
	}
	why := ""
	live, err := s.ext.Mirror.LiveTokenHosts(ctx)
	if err != nil {
		s.logger.Printf("doctor: mirror tokens: %v", err)
		why = "the mirror token list could not be read"
	}
	for _, h := range live {
		add(h).Token = true
	}
	for _, hv := range s.ext.Mirror.Hosts(ctx) {
		d := add(hv.Host)
		d.Online = hv.Online
		d.Interactive = hv.Interactive
	}
	sort.Strings(order)
	out := make([]DoctorHost, 0, len(order))
	for _, h := range order {
		out = append(out, *byHost[h])
	}
	return out, why
}
