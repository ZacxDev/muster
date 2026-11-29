// Package usageping is muster's anonymous usage heartbeat (docs/usage-ping.md):
// once a day, muster-server and muster-mirror each send one small JSON object
// to a collector, so the project can tell how many installs run, on which
// version and in which kind of deployment. It is ON by default and turned off
// by one setting (muster-server: MUSTER_USAGE_PING=off; muster-mirror:
// MUSTER_MIRROR_USAGE_PING=off or -usage-ping=false) or by DO_NOT_TRACK=1.
//
// 🔴 THE PAYLOAD IS THE WHOLE DISCLOSURE, AND IT IS PINNED. Payload's fields are
// every byte that leaves the machine besides the request itself: a random
// install id (NewInstallID: random bytes, derived from nothing on the
// machine), the binary's kind and version, the deployment mode, OS and
// architecture, and — muster-server only — two counts BANDED to 0 / 1 / 2-5 /
// 6+ (Band). No name, hostname, path, address or text. TestPayloadKeysArePinned
// fixes the JSON key set as a literal, so a new field is a deliberate change
// to that test and to docs/usage-ping.md, never an accident.
//
// 🔴 IT CAN NEVER HURT THE PROCESS THAT SENDS IT. One request a day with a short
// timeout, no retry, nothing waits on it (Pinger.Run is a background loop),
// and a failure is logged once per process at most. The collector is
// cmd/muster-ping-collector in this repository, so what it keeps can be read.
package usageping

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"math/big"
	"net/http"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ZacxDev/muster/internal/noredirect"
)

// DefaultEndpoint is where the heartbeat goes unless the binary's endpoint
// setting names another (a self-hosted collector, a test stub).
const DefaultEndpoint = "https://ping.musterchief.com/v1/ping"

// The binary kinds.
const (
	KindServer = "server"
	KindMirror = "mirror"
)

// The deployment modes (Deploy).
const (
	DeployCompose    = "compose"
	DeployKubernetes = "kubernetes"
	DeployBinary     = "binary"
)

// DoNotTrackEnv is the cross-tool opt-out (consoledonottrack.com) both
// binaries honour: set to anything but 0/false, the heartbeat is off, whatever
// the binary's own setting says (Decide).
const DoNotTrackEnv = "DO_NOT_TRACK"

// kubernetesEnv is set in every Kubernetes pod by the kubelet.
const kubernetesEnv = "KUBERNETES_SERVICE_HOST"

// Interval is how often a binary sends: once a day.
const Interval = 24 * time.Hour

// MaxBody is the largest request body the collector accepts. A real payload
// is about 200 bytes.
const MaxBody = 1024

// sendTimeout bounds the one request a day.
const sendTimeout = 10 * time.Second

// Payload is the heartbeat, exactly as it is sent.
type Payload struct {
	InstallID string `json:"install_id"`
	Kind      string `json:"kind"`
	Version   string `json:"version"`
	Deploy    string `json:"deploy"`
	OS        string `json:"os"`
	Arch      string `json:"arch"`
	// Hosts and Agents are muster-server's banded counts (Band): the
	// connected muster-mirror hosts, and the agent sessions (Claude Code or
	// opencode windows) on them. Omitted for muster-mirror.
	Hosts  string `json:"hosts,omitempty"`
	Agents string `json:"agents,omitempty"`
}

var (
	installIDRe = regexp.MustCompile(`^[0-9a-f]{32}$`)
	versionRe   = regexp.MustCompile(`^[0-9A-Za-z][0-9A-Za-z.+_-]{0,63}$`)
	platformRe  = regexp.MustCompile(`^[a-z0-9_]{1,16}$`)
)

// bands is every value Band returns, in order.
var bands = []string{"0", "1", "2-5", "6+"}

// Bands is every band, in order: what the collector's stats count by.
func Bands() []string { return append([]string(nil), bands...) }

// Band is n as one of four bands: "0", "1", "2-5" or "6+". A negative n (no
// count) reads as "0".
func Band(n int) string {
	switch {
	case n <= 0:
		return "0"
	case n == 1:
		return "1"
	case n <= 5:
		return "2-5"
	}
	return "6+"
}

func validBand(s string) bool {
	for _, b := range bands {
		if s == b {
			return true
		}
	}
	return false
}

// Validate is the ONE schema both sides use: the sender checks what it is
// about to send, and the collector refuses anything else.
func (p Payload) Validate() error {
	switch {
	case !installIDRe.MatchString(p.InstallID):
		return errors.New("install_id must be 32 lowercase hex characters")
	case p.Kind != KindServer && p.Kind != KindMirror:
		return errors.New("kind must be server or mirror")
	case !versionRe.MatchString(p.Version):
		return errors.New("version must be 1-64 of [0-9A-Za-z.+_-]")
	case p.Deploy != DeployCompose && p.Deploy != DeployKubernetes && p.Deploy != DeployBinary:
		return errors.New("deploy must be compose, kubernetes or binary")
	case !platformRe.MatchString(p.OS) || !platformRe.MatchString(p.Arch):
		return errors.New("os and arch must be 1-16 of [a-z0-9_]")
	}
	if p.Kind == KindServer {
		if !validBand(p.Hosts) || !validBand(p.Agents) {
			return errors.New("a server's hosts and agents must each be 0, 1, 2-5 or 6+")
		}
	} else if p.Hosts != "" || p.Agents != "" {
		return errors.New("a mirror sends no hosts or agents")
	}
	return nil
}

// NewInstallID is a fresh install id: 16 random bytes, hex. It is derived
// from nothing on the machine, so it identifies an install and nothing else.
func NewInstallID() string {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		// crypto/rand does not fail on a supported platform (Go 1.24+ it
		// cannot); a fixed id would merge installs, so refuse loudly.
		panic("usageping: crypto/rand: " + err.Error())
	}
	return hex.EncodeToString(b[:])
}

// ValidInstallID reports whether s is an id NewInstallID could have made.
func ValidInstallID(s string) bool { return installIDRe.MatchString(s) }

// ParseSwitch reads a binary's own on/off setting. Empty is "not set" (set
// false): the default, on unless DO_NOT_TRACK says otherwise.
func ParseSwitch(v string) (on, set bool, err error) {
	switch strings.ToLower(strings.TrimSpace(v)) {
	case "":
		return true, false, nil
	case "on", "1", "true", "yes":
		return true, true, nil
	case "off", "0", "false", "no":
		return false, true, nil
	}
	return false, false, fmt.Errorf("%q is not on or off", v)
}

// doNotTrack reports whether a DO_NOT_TRACK value asks not to be tracked:
// anything but empty, 0 or false.
func doNotTrack(v string) bool {
	switch strings.ToLower(strings.TrimSpace(v)) {
	case "", "0", "false":
		return false
	}
	return true
}

// Decision is whether a binary sends, and why not.
type Decision struct {
	On bool
	// Why is the reason it is off ("" when on), naming the setting:
	// "<switchName>=off" or "DO_NOT_TRACK is set".
	Why string
}

// Decide is the ONE rule for whether a binary sends, from its own setting's
// name and value and DO_NOT_TRACK's value:
//
//   - its setting off: off.
//   - DO_NOT_TRACK set: off, ALWAYS — even beside an explicit on. The
//     cross-tool opt-out is the person's, and no muster setting overrides it.
//   - otherwise (unset or on): on.
//
// A malformed setting is an error; each binary decides what that does.
func Decide(switchName, switchValue, dntValue string) (Decision, error) {
	on, set, err := ParseSwitch(switchValue)
	if err != nil {
		return Decision{}, fmt.Errorf("%s=%w", switchName, err)
	}
	return decide(set && !on, switchName+"=off", dntValue), nil
}

// DecideFlag is Decide for a command-line flag given explicitly (muster-mirror's
// -usage-ping): false is off, true is on — unless DO_NOT_TRACK is set, which
// turns it off whatever the flag says.
func DecideFlag(flagName string, flagOn bool, dntValue string) Decision {
	return decide(!flagOn, flagName+"=false", dntValue)
}

func decide(switchedOff bool, switchWhy, dntValue string) Decision {
	switch {
	case switchedOff:
		return Decision{Why: switchWhy}
	case doNotTrack(dntValue):
		return Decision{Why: DoNotTrackEnv + " is set"}
	}
	return Decision{On: true}
}

// Deploy is the deployment mode, detected cheaply from the environment:
// kubernetes when the kubelet's KUBERNETES_SERVICE_HOST is set, compose when
// the caller read its Compose marker (muster-server's MUSTER_DEPLOY_MODE,
// which deploy/docker-compose.yml sets to compose), else binary (a package,
// an archive, `go run`, anything else).
func Deploy(getenv func(string) string, composeMarked bool) string {
	switch {
	case getenv(kubernetesEnv) != "":
		return DeployKubernetes
	case composeMarked:
		return DeployCompose
	}
	return DeployBinary
}

// State is what a binary keeps between restarts.
type State struct {
	InstallID string
	// LastSent is when the last heartbeat was attempted; zero for never.
	LastSent time.Time
}

// Store keeps State: muster-server in its database (PG), muster-mirror in a
// file in its config directory (File).
type Store interface {
	// Load returns the State, creating and keeping a new install id the
	// first time.
	Load(ctx context.Context) (State, error)
	// MarkSent records an attempt at t.
	MarkSent(ctx context.Context, t time.Time) error
}

// Pinger sends the heartbeat about once a day.
type Pinger struct {
	// Endpoint is the collector's URL; "" is DefaultEndpoint.
	Endpoint string
	Store    Store
	// Build fills in everything but the install id.
	Build func(ctx context.Context) Payload
	// Client is the HTTP client; nil is one with a short timeout.
	Client *http.Client
	// Logger gets at most one line per process: the first failure.
	Logger *log.Logger
	// Now and Delay are the clock and the wait before the first send of a
	// process (Run); nil is the real clock and 1-10 minutes, at random.
	Now   func() time.Time
	Delay func() time.Duration

	logOnce sync.Once
}

// errTestBinary refuses a send from a test binary to the real collector.
var errTestBinary = errors.New("usageping: a test binary never sends to " + DefaultEndpoint)

func (p *Pinger) endpoint() string {
	if p.Endpoint == "" {
		return DefaultEndpoint
	}
	return p.Endpoint
}

func (p *Pinger) now() time.Time {
	if p.Now != nil {
		return p.Now()
	}
	return time.Now()
}

func (p *Pinger) delay() time.Duration {
	if p.Delay != nil {
		return p.Delay()
	}
	return time.Minute + jitter(9*time.Minute)
}

// jitter is a random duration in [0, max).
func jitter(max time.Duration) time.Duration {
	n, err := rand.Int(rand.Reader, big.NewInt(int64(max)))
	if err != nil {
		return 0
	}
	return time.Duration(n.Int64())
}

// Run sends until ctx ends: shortly after start (Delay), or — when the last
// attempt was less than a day ago — a day after it, then once a day. A
// restart therefore never sends more than once a day per install, and a
// fresh install is counted the day it starts.
func (p *Pinger) Run(ctx context.Context) {
	// 🔴 NOTHING IS TOUCHED BEFORE THERE IS A REASON TO: a test binary aimed
	// at the real collector, or a process already stopping, returns before
	// the Store is read — reading it CREATES the install id (a file in the
	// user's real config directory, for muster-mirror). A test that drove the
	// mirror's startup with a cancelled context once wrote the operator's own
	// ~/.config/muster-mirror/usage-ping.json this way.
	if (testing.Testing() && p.endpoint() == DefaultEndpoint) || ctx.Err() != nil {
		return
	}
	wait := p.delay()
	if st, err := p.Store.Load(ctx); err == nil && !st.LastSent.IsZero() {
		if until := st.LastSent.Add(Interval).Sub(p.now()); until > wait {
			wait = until
		}
	}
	for {
		t := time.NewTimer(wait)
		select {
		case <-ctx.Done():
			t.Stop()
			return
		case <-t.C:
		}
		if err := p.SendOnce(ctx); err != nil && ctx.Err() == nil {
			p.logOnce.Do(func() {
				if p.Logger != nil {
					p.Logger.Printf("usage ping: not sent (retried in a day; docs/usage-ping.md): %v", err)
				}
			})
		}
		wait = Interval
	}
}

// SendOnce records the attempt, then sends one heartbeat. The attempt is
// recorded FIRST, so a process that crashes or restarts in a loop still sends
// at most once a day.
func (p *Pinger) SendOnce(ctx context.Context) error {
	if testing.Testing() && p.endpoint() == DefaultEndpoint {
		return errTestBinary
	}
	st, err := p.Store.Load(ctx)
	if err != nil {
		return fmt.Errorf("read the install id: %w", err)
	}
	if err := p.Store.MarkSent(ctx, p.now()); err != nil {
		return fmt.Errorf("record the attempt: %w", err)
	}
	pl := p.Build(ctx)
	pl.InstallID = st.InstallID
	if err := pl.Validate(); err != nil {
		return fmt.Errorf("payload: %w", err)
	}
	body, err := json.Marshal(pl)
	if err != nil {
		return err
	}
	rctx, cancel := context.WithTimeout(ctx, sendTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(rctx, http.MethodPost, p.endpoint(), bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	c := p.Client
	if c == nil {
		// A redirect is refused: the heartbeat goes to the endpoint named,
		// never on to wherever an answer points.
		c = noredirect.Client(&http.Client{Timeout: sendTimeout})
	}
	resp, err := c.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
	if resp.StatusCode/100 != 2 {
		return fmt.Errorf("the collector answered %s", resp.Status)
	}
	return nil
}
