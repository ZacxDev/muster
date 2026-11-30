package host

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"os/signal"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"time"

	"github.com/ZacxDev/muster/internal/atomicfile"
	"github.com/ZacxDev/muster/internal/mirror"
	"github.com/ZacxDev/muster/internal/mirrorhost"
	"github.com/ZacxDev/muster/internal/mirrorpath"
	"github.com/ZacxDev/muster/internal/noredirect"
)

// ---------------------------------------------------------------------------
// `muster host join <url>` (muster-mirror join <url>): get this machine's
// mirror token by an owner's approval in the browser (docs/mirroring.md,
// "Join a machine from the browser"; the hub's half is internal/api
// host_join.go).
//
//  1. POST <url>/mirror/join: the hub answers a short CODE, a BINDING (the
//     secret that collects the token, never printed) and where to approve.
//  2. The code and the address go to stderr, for the person.
//  3. POST <url>/mirror/join/wait with the binding, again and again (the hub
//     holds each for up to half a minute), until the owner approves or denies
//     it, or the code expires.
//  4. Approved: the token is written to the token file (0600, in a 0700
//     directory) and the host's name, as the owner approved it, is the one
//     line on stdout (`host=<name>`), for install.sh.
//
// RESUMABLE. While it waits, the attempt (its URL, code and binding) is kept
// in a 0600 file beside the token file (joinStateName). With -wait the
// command stops waiting after that long and exits 4, leaving the attempt
// alive: running it again for the same URL resumes it — the same code, no new
// one — and collects the token if it was approved meanwhile. That is how an
// agent runs it (INSTALL.md): its shell blocks return, so it can tell the
// person the code before the approval. Ctrl-C (or SIGTERM), a denial or the
// code's expiry end the attempt and remove the file; Ctrl-C also tells the
// hub, so the code stops working at once.
//
// Exit codes: 0 joined; 1 denied, expired, cancelled or failed; 2 usage; 3
// the hub cannot join machines from the browser (older, or its mirror is
// off: install.sh falls back to minting on the hub); 4 still pending after
// -wait (run it again to keep waiting).
// ---------------------------------------------------------------------------

// joinUsage is the subcommand's help.
const joinUsage = `usage: muster host join [-host NAME] [-token-file PATH] [-wait D] [-force] <muster URL>

Ask the muster at <muster URL> to let this machine join. It prints a code;
an owner of that muster types it on Account → Hosts in a browser and approves.
The host token then arrives here and is written to the token file (mode 600).
With -wait it stops waiting after that long (exit 4); run it again to resume
the same code.

Flags:
`

// The exit codes besides 0, 1 and 2.
const (
	joinExitUnsupported = 3
	joinExitPending     = 4
)

// joinStateName is the pending attempt's file, beside the token file.
const joinStateName = "join-attempt"

// joinSlack is how long past the hub's own expiry the waiting may go on (a
// slow clock, a wait already held when the code expires).
const joinSlack = 30 * time.Second

// joinClient is the one HTTP client the subcommand uses: no redirects (it
// carries a binding, and its answer carries a token).
var joinClient = noredirect.Client(&http.Client{Timeout: 60 * time.Second})

// joinRetryPause is how long a failed request waits before the next one.
var joinRetryPause = 3 * time.Second

func defaultTokenFile(getenv func(string) string) string {
	if v := strings.TrimSpace(getenv(envTokenFile)); v != "" {
		return v
	}
	return mirrorpath.DefaultTokenFile()
}

// joinState is a pending attempt, as kept between runs.
type joinState struct {
	URL        string    `json:"url"`
	Code       string    `json:"code"`
	Binding    string    `json:"binding"`
	ApproveURL string    `json:"approve_url"`
	ExpiresAt  time.Time `json:"expires_at"`
}

func readJoinState(path, base string, now time.Time) (joinState, bool) {
	b, err := os.ReadFile(path)
	if err != nil {
		return joinState{}, false
	}
	var st joinState
	if json.Unmarshal(b, &st) != nil || st.URL != base || st.Binding == "" || st.Code == "" || !now.Before(st.ExpiresAt) {
		_ = os.Remove(path)
		return joinState{}, false
	}
	return st, true
}

func runJoin(args []string, getenv func(string) string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("muster host join", flag.ContinueOnError)
	fs.SetOutput(stderr)
	fs.Usage = func() {
		fmt.Fprint(stderr, joinUsage)
		fs.PrintDefaults()
	}
	envBool := func(k string) bool { v := getenv(k); return v == "1" || strings.EqualFold(v, "true") }
	hostDefault := strings.TrimSpace(getenv(envHost))
	if hostDefault == "" {
		hostDefault = defaultHost()
	}
	host := fs.String("host", hostDefault, "the name to propose for this machine; the approving owner may change it ("+envHost+")")
	tokenFile := fs.String("token-file", defaultTokenFile(getenv), "where to write the host token, mode 600 ("+envTokenFile+"; default "+mirrorpath.TokenFileName+" in muster-mirror's config directory)")
	waitFor := fs.Duration("wait", 0, "stop waiting after this long and exit 4, keeping the code alive for the next run (0: wait until the code expires, about 10 minutes)")
	force := fs.Bool("force", false, "replace a token already in the token file")
	allowHTTP := fs.Bool("allow-http", envBool(envAllowHTTP), "TESTS ONLY: permit a plain http:// muster URL on ANOTHER machine ("+envAllowHTTP+")")
	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return 0
		}
		return 2
	}
	if fs.NArg() != 1 {
		fs.Usage()
		return 2
	}
	base := strings.TrimRight(strings.TrimSpace(fs.Arg(0)), "/")
	// The tunnel's own rule: https, or plain http to this machine only.
	if _, err := mirrorhost.ConnectURL(base, *allowHTTP); err != nil {
		fmt.Fprintf(stderr, "muster host join: %v\n", strings.TrimPrefix(err.Error(), "muster-mirror: "))
		return 2
	}
	if u, err := url.Parse(base); err != nil || u.RawQuery != "" || u.Fragment != "" {
		fmt.Fprintf(stderr, "muster host join: %q is not muster's address (use its base URL, like https://muster.example.com)\n", base)
		return 2
	}
	path := expandHome(strings.TrimSpace(*tokenFile))
	if path == "" {
		fmt.Fprintln(stderr, "muster host join: no token file: there is no user config directory here; pass -token-file")
		return 2
	}
	if b, err := os.ReadFile(path); err == nil && strings.TrimSpace(string(b)) != "" && !*force {
		fmt.Fprintf(stderr, "muster host join: %s already holds a host token. Nothing was changed. To replace it, run again with -force (or delete the file).\n", path)
		return 1
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		fmt.Fprintf(stderr, "muster host join: %v\n", err)
		return 1
	}
	statePath := filepath.Join(filepath.Dir(path), joinStateName)
	proposed := strings.TrimSpace(*host)
	if mirror.ValidHost(proposed) != nil {
		proposed = ""
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	st, resumed := readJoinState(statePath, base, time.Now())
	if !resumed {
		var started struct {
			Code       string `json:"code"`
			Binding    string `json:"binding"`
			ApproveURL string `json:"approve_url"`
			ExpiresIn  int    `json:"expires_in"`
			Error      string `json:"error"`
		}
		code, err := joinPost(ctx, base+"/mirror/join", map[string]string{"host": proposed}, &started)
		switch {
		case err != nil:
			fmt.Fprintf(stderr, "muster host join: could not reach %s: %v\n", base, err)
			return 1
		case code == http.StatusNotFound:
			fmt.Fprintf(stderr, "muster host join: %s cannot add machines from the browser (it is older than this command, or its mirror is off). "+
				"Mint a token where it runs instead: muster server mirror token create %s\n", base, or(proposed, "<this machine's name>"))
			return joinExitUnsupported
		case code != http.StatusOK || started.Code == "" || started.Binding == "":
			fmt.Fprintf(stderr, "muster host join: %s refused to start: %s\n", base, or(started.Error, http.StatusText(code)))
			return 1
		}
		expires := time.Duration(started.ExpiresIn) * time.Second
		if expires <= 0 {
			expires = 10 * time.Minute
		}
		st = joinState{URL: base, Code: started.Code, Binding: started.Binding, ApproveURL: or(started.ApproveURL, base+"/account/hosts"),
			ExpiresAt: time.Now().Add(expires)}
		b, _ := json.Marshal(st)
		if err := atomicfile.Write(statePath, b); err != nil {
			fmt.Fprintf(stderr, "muster host join: keep the attempt in %s: %v\n", statePath, err)
			return 1
		}
	}
	name := or(proposed, "this machine")
	left := time.Until(st.ExpiresAt)
	if resumed {
		fmt.Fprintf(stderr, "Still waiting for an owner to approve %s. Open\n\n    %s\n\nsigned in as an owner (Account → Hosts → Add a machine), and enter this code:\n\n    %s\n\n"+
			"The code expires in about %d minutes. Waiting (Ctrl-C to cancel)...\n", name, st.ApproveURL, st.Code, minutes(left))
	} else {
		fmt.Fprintf(stderr, "To connect %s to muster, open\n\n    %s\n\nsigned in as an owner (Account → Hosts → Add a machine), and enter this code:\n\n    %s\n\n"+
			"Check that the page shows this machine before you approve. The code works once and expires in %d minutes.\n"+
			"Waiting for the approval (Ctrl-C to cancel)...\n", name, st.ApproveURL, st.Code, minutes(left))
	}

	// Until the code expires (plus slack), or -wait if that is sooner.
	deadline, bounded := left+joinSlack, false
	if *waitFor > 0 && *waitFor < deadline {
		deadline, bounded = *waitFor, true
	}
	wctx, cancel := context.WithTimeout(ctx, deadline)
	defer cancel()
	res, werr := joinWait(wctx, base, st.Binding, stderr)
	if werr != nil {
		switch {
		case ctx.Err() != nil:
			// Ctrl-C: the hub forgets it, so the code stops working.
			joinCancel(base, st.Binding)
			_ = os.Remove(statePath)
			fmt.Fprintln(stderr, "muster host join: cancelled. Nothing was written, and the code no longer works.")
			return 1
		case errors.Is(werr, context.DeadlineExceeded) && bounded:
			fmt.Fprintf(stderr, "muster host join: not approved yet. The code %s keeps working for about %d more minutes: once an owner approves it, run `muster host join %s` again (it resumes this code, with no new one).\n",
				st.Code, minutes(time.Until(st.ExpiresAt)), base)
			return joinExitPending
		case errors.Is(werr, context.DeadlineExceeded):
			joinCancel(base, st.Binding)
			_ = os.Remove(statePath)
			fmt.Fprintf(stderr, "muster host join: nobody approved the code before it expired. Nothing was written. Run `muster host join %s` again for a new code.\n", base)
			return 1
		}
		fmt.Fprintf(stderr, "muster host join: %v\n", werr)
		return 1
	}
	_ = os.Remove(statePath)
	switch res.State {
	case "denied":
		fmt.Fprintln(stderr, "muster host join: the request was denied in the browser. Nothing was written.")
		return 1
	case "expired":
		fmt.Fprintf(stderr, "muster host join: the code expired (or was used, or the hub restarted) before this machine received a token. Nothing was written. Run `muster host join %s` again for a new code.\n", base)
		return 1
	case "approved":
	default:
		fmt.Fprintf(stderr, "muster host join: the hub answered an unknown state %q\n", res.State)
		return 1
	}
	if !mirror.TokenShapeOK(res.Token) || mirror.ValidHost(res.Host) != nil {
		fmt.Fprintln(stderr, "muster host join: the hub's approval carried no usable token; nothing was written. Run it again.")
		return 1
	}
	if err := atomicfile.Write(path, []byte(res.Token+"\n")); err != nil {
		fmt.Fprintf(stderr, "muster host join: write %s: %v (the token was NOT saved: revoke it on the hub, then run this again)\n", path, err)
		return 1
	}
	fmt.Fprintf(stderr, "\nApproved: this machine is %q in muster. Its host token is in %s (mode 600).\n"+
		"Next: run the host daemon against muster:\n\n    muster host -url %s -token-file %s -host %s\n\n"+
		"or run muster's install.sh with MUSTER_JOIN_URL=%s, which keeps this token and runs it as a service.\n",
		res.Host, path, base, path, res.Host, base)
	fmt.Fprintf(stdout, "host=%s\n", res.Host)
	return 0
}

func minutes(d time.Duration) int {
	m := int(d.Round(time.Minute) / time.Minute)
	if m < 1 {
		m = 1
	}
	return m
}

// joinCancel tells the hub to forget the attempt (best effort).
func joinCancel(base, binding string) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_, _ = joinPost(ctx, base+"/mirror/join/cancel", map[string]string{"binding": binding}, nil)
}

// joinResult is the hub's answer to a wait.
type joinResult struct {
	State string `json:"state"`
	Host  string `json:"host"`
	Token string `json:"token"`
	Error string `json:"error"`
}

// joinWait waits until the attempt is decided (or expired), retrying a failed
// request until ctx ends.
func joinWait(ctx context.Context, base, binding string, stderr io.Writer) (joinResult, error) {
	failures := 0
	for {
		var r joinResult
		began := time.Now()
		code, err := joinPost(ctx, base+"/mirror/join/wait", map[string]string{"binding": binding}, &r)
		if ctx.Err() != nil {
			return joinResult{}, ctx.Err()
		}
		switch {
		case err == nil && code == http.StatusOK && r.State != "pending":
			return r, nil
		case err == nil && code == http.StatusOK:
			failures = 0
			// The hub holds a wait; one that came back at once (a proxy that
			// does not hold) is not repeated in a tight loop.
			if time.Since(began) >= time.Second {
				continue
			}
		case err == nil && code == http.StatusTooManyRequests:
		default:
			failures++
			if failures == 1 || failures%10 == 0 {
				why := fmt.Sprint(err)
				if err == nil {
					why = http.StatusText(code)
				}
				fmt.Fprintf(stderr, "muster host join: waiting on %s failed (%s); still waiting\n", base, why)
			}
		}
		select {
		case <-ctx.Done():
			return joinResult{}, ctx.Err()
		case <-time.After(joinRetryPause):
		}
	}
}

// joinPost posts body as JSON and decodes the answer into out (when not nil).
func joinPost(ctx context.Context, target string, body any, out any) (int, error) {
	b, err := json.Marshal(body)
	if err != nil {
		return 0, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, target, bytes.NewReader(b))
	if err != nil {
		return 0, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("User-Agent", "muster-host-join/"+buildRevision+" ("+runtime.GOOS+"/"+runtime.GOARCH+")")
	resp, err := joinClient.Do(req)
	if err != nil {
		return 0, err
	}
	defer resp.Body.Close()
	if out != nil {
		_ = json.NewDecoder(io.LimitReader(resp.Body, 64<<10)).Decode(out)
	}
	return resp.StatusCode, nil
}

func or(v, d string) string {
	if v != "" {
		return v
	}
	return d
}
