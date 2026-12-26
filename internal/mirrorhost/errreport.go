package mirrorhost

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"sync"
	"time"

	"github.com/ZacxDev/muster/internal/mirror"
)

// THIS HOST'S ERRORS, REPORTED TO MUSTER'S ERROR LOG (mirror/hosterror.go;
// docs/errors.md): ReportError keeps a report, counted per (kind, where,
// message), and a connection whose welcome said muster takes them
// (Msg.ErrorReport) sends what is kept. A tunnel failure is kept until the
// next connection's welcome; at most maxKeptErrors different ones are kept,
// and the rest are counted into nothing — dropped.
//
// The chokepoints: the reconnect loop (Run: "tunnel.connect" for a
// connection that never got its welcome, "tunnel.unauthorized" for a refused
// token, "tunnel.lost" for one that ended after it), and a paste that FAILED
// rather than being refused (pasteFailed: a refusal is a guard's policy, an
// error is the host's tmux or Claude Code not doing what it was told).

// maxKeptErrors bounds the reports kept between connections.
const maxKeptErrors = 32

type errKey struct{ kind, where, msg string }

// hostErrors is the reports waiting to be sent.
type hostErrors struct {
	mu   sync.Mutex
	kept map[errKey]*mirror.HostErrorReport
	// order is the keys in the order first kept.
	order []errKey
}

// ReportError keeps err as a report of kind from where, to be sent to muster
// (now, if the live connection takes reports). Nil-safe on err.
func (c *Client) ReportError(kind, where string, err error) {
	if err == nil {
		return
	}
	k := errKey{kind, where, err.Error()}
	now := time.Now()
	c.errs.mu.Lock()
	if c.errs.kept == nil {
		c.errs.kept = map[errKey]*mirror.HostErrorReport{}
	}
	if r := c.errs.kept[k]; r != nil {
		r.Count++
		r.At = now
	} else if len(c.errs.kept) < maxKeptErrors {
		c.errs.kept[k] = &mirror.HostErrorReport{Kind: kind, Where: where, Message: k.msg, Count: 1, At: now}
		c.errs.order = append(c.errs.order, k)
	}
	c.errs.mu.Unlock()
	c.curMu.Lock()
	cur := c.cur
	c.curMu.Unlock()
	if cur != nil && cur.errorReport {
		go cur.flushErrors()
	}
}

// takeErrors is every kept report, oldest first, and forgets them.
func (c *Client) takeErrors() []mirror.HostErrorReport {
	c.errs.mu.Lock()
	defer c.errs.mu.Unlock()
	out := make([]mirror.HostErrorReport, 0, len(c.errs.order))
	for _, k := range c.errs.order {
		out = append(out, *c.errs.kept[k])
	}
	c.errs.kept, c.errs.order = nil, nil
	return out
}

// flushErrors sends every kept report on this connection, when muster takes
// them; a report that could not be sent is kept again.
func (h *hostSide) flushErrors() {
	if !h.errorReport {
		return
	}
	reports := h.c.takeErrors()
	cv := h.c.claudeVersion()
	for i, r := range reports {
		if r.ClaudeVersion == "" {
			r.ClaudeVersion = cv
		}
		if err := h.send(mirror.Msg{Type: mirror.TypeHostError, HostError: &r}); err != nil {
			for _, back := range reports[i:] {
				h.c.keepAgain(back)
			}
			return
		}
	}
}

// keepAgain puts back a report flushErrors could not send.
func (c *Client) keepAgain(r mirror.HostErrorReport) {
	k := errKey{r.Kind, r.Where, r.Message}
	c.errs.mu.Lock()
	defer c.errs.mu.Unlock()
	if c.errs.kept == nil {
		c.errs.kept = map[errKey]*mirror.HostErrorReport{}
	}
	if old := c.errs.kept[k]; old != nil {
		old.Count += r.Count
		return
	}
	if len(c.errs.kept) < maxKeptErrors {
		rr := r
		c.errs.kept[k] = &rr
		c.errs.order = append(c.errs.order, k)
	}
}

// reportTunnel is the reconnect loop's chokepoint: a connection that ended
// with err, having been welcomed or not.
func (c *Client) reportTunnel(err error, welcomed bool) {
	switch {
	case errors.Is(err, ErrUnauthorized):
		c.ReportError(mirror.HostErrorTunnelUnauthorized, "mirrorhost.(*Client).Run", err)
	case welcomed:
		c.ReportError(mirror.HostErrorTunnelLost, "mirrorhost.(*Client).Run", err)
	default:
		c.ReportError(mirror.HostErrorTunnelConnect, "mirrorhost.(*Client).Run", err)
	}
}

// pasteFailed is a paste's outcome, reported when it is an ERROR: a failure
// no guard chose (pasteRefusalOf names none). It returns err unchanged.
func (h *hostSide) pasteFailed(err error) error {
	// Not a refusal, and not the window moving on or the request ending
	// (errNotClaudeNow, a cancelled or timed-out context): those are the
	// paste's ordinary outcomes, not the host failing.
	if err != nil && pasteRefusalOf(err) == "" && !errors.Is(err, errNotClaudeNow) &&
		!errors.Is(err, context.Canceled) && !errors.Is(err, context.DeadlineExceeded) {
		h.c.ReportError(mirror.HostErrorPasteFailed, "mirrorhost.(*hostSide).paste", err)
	}
	return err
}

// claudeVersion is this host's Claude Code version (Config.ClaudeVersion),
// "" when it cannot tell.
func (c *Client) claudeVersion() string {
	if c.cfg.ClaudeVersion == nil {
		return ""
	}
	return mirror.CleanVersion(c.cfg.ClaudeVersion())
}

// claudeVersionPattern is what a Claude Code version looks like.
var claudeVersionPattern = regexp.MustCompile(`^\d+\.\d+\.\d+[0-9A-Za-z.+-]{0,30}$`)

// claudeVersionEvery is how long ClaudeVersionReader keeps an answer.
const claudeVersionEvery = time.Minute

// ClaudeVersionReader is Config.ClaudeVersion for Claude Code's config dir
// home ("" = $CLAUDE_CONFIG_DIR, else ~/.claude): the version the most
// recently updated sessions file (<home>/sessions/<pid>.json) records, read
// at most once a minute. "" when there is none.
func ClaudeVersionReader(home string) func() string {
	var mu sync.Mutex
	var at time.Time
	var v string
	return func() string {
		mu.Lock()
		defer mu.Unlock()
		if !at.IsZero() && time.Since(at) < claudeVersionEvery {
			return v
		}
		at, v = time.Now(), readClaudeVersion(ClaudeLocator{Home: home}.configDir())
		return v
	}
}

// readClaudeVersion is the version of the newest sessions file under dir.
func readClaudeVersion(dir string) string {
	files, _ := filepath.Glob(filepath.Join(dir, "sessions", "*.json"))
	best, bestAt := "", int64(-1)
	for _, f := range files {
		b, err := os.ReadFile(f)
		if err != nil || len(b) > 1<<20 {
			continue
		}
		var sf struct {
			Version   string `json:"version"`
			UpdatedAt int64  `json:"updatedAt"`
			StatusAt  int64  `json:"statusUpdatedAt"`
		}
		if json.Unmarshal(b, &sf) != nil || !claudeVersionPattern.MatchString(sf.Version) {
			continue
		}
		at := max(sf.UpdatedAt, sf.StatusAt)
		if at > bestAt {
			best, bestAt = sf.Version, at
		}
	}
	return best
}
