package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/spf13/cobra"
)

// `token request` and `token collect` (docs/auth.md, "A narrow key approved
// on your phone"): a machine asks for a narrow personal key with its OWN
// mirror token, the owner approves it on their paired phone, and the machine
// collects the key once.
//
// 🔴 THE CREDENTIAL IS THIS MACHINE'S MIRROR TOKEN (mmt_), NEVER A PERSONAL
// TOKEN OR THE SHARED HOOK SECRET: the server's request route opens for a
// person's mirror host token alone (internal/api token_request.go). It is the
// configured token when that is a mirror token (--token / MUSTER_TOKEN), and
// otherwise muster-mirror's own, read from its settings file (--mirror-env)
// and sent ONLY to that file's MUSTER_MIRROR_URL — never to another server
// this CLI is configured for (doctor's rule for the same token).
//
// 🔴 THE KEY IS PRINTED ON STDOUT ONLY, as JSON, or with --save-env written to a
// 0600 file and not printed at all. It is never on stderr, in an error, or in
// argv. The request's secret is not a key (it collects one key, once, with the
// same mirror token, within minutes), and is printed on stdout without --wait,
// so a later `token collect` can use it.

const (
	tokenRequestsRoute = "/mirror/token-requests"
	tokenCollectRoute  = "/mirror/token-requests/{id}/collect"
	// mirrorTokenPrefix is a mirror host token's prefix (mirror.TokenPrefix;
	// TestTheTokenRequestSpellingsMatchTheServer pins the two).
	mirrorTokenPrefix = "mmt_"
	// tokenRequestWaitMax bounds --wait: the card's own window and the collect's.
	tokenRequestWaitMax = 21 * time.Minute
	// headerMirrorClaudeSession names the calling Claude Code session, for the
	// card's label only (api.TokenRequestSessionHeader).
	headerMirrorClaudeSession = "X-Muster-Claude-Session"
)

// tokenRequestPollEvery is how often --wait asks whether the card is answered
// (a variable so the tests need not wait).
var tokenRequestPollEvery = 3 * time.Second

// mirrorCred is the mirror token a request is made with, and its server.
type mirrorCred struct {
	url, token string
}

// mirrorCredential finds this machine's mirror token: the configured one when
// it is a mirror token, else muster-mirror's from its settings file.
func (a *app) mirrorCredential(mirrorEnv string) (mirrorCred, error) {
	if c, err := a.api(); err == nil && strings.HasPrefix(c.cfg.token, mirrorTokenPrefix) && c.cfg.apiURL != "" {
		return mirrorCred{url: c.cfg.apiURL, token: c.cfg.token}, nil
	}
	env := expandHome(mirrorEnv, a.homeDir)
	vals, err := parseEnvFile(env)
	if err != nil {
		return mirrorCred{}, wrapf(exitUsage, err, "reading %s", mirrorEnv)
	}
	server := strings.TrimSuffix(strings.TrimSpace(vals["MUSTER_MIRROR_URL"]), "/")
	if len(vals) == 0 || server == "" {
		return mirrorCred{}, failf(exitUsage, "no mirror token: this machine's muster-mirror settings (%s) name no MUSTER_MIRROR_URL, and the configured token is not a mirror token (%s…). "+
			"Run this on a machine muster mirrors, or pass --mirror-env", mirrorEnv, mirrorTokenPrefix)
	}
	tok := strings.TrimSpace(vals["MUSTER_MIRROR_TOKEN"])
	if tok == "" {
		path := filepath.Join(filepath.Dir(env), "token")
		if f := vals["MUSTER_MIRROR_TOKEN_FILE"]; f != "" {
			path = expandHome(f, a.homeDir)
		}
		raw, err := os.ReadFile(path)
		if err != nil {
			return mirrorCred{}, wrapf(exitUsage, err, "reading muster-mirror's token file %s", path)
		}
		tok = strings.TrimSpace(string(raw))
	}
	if !strings.HasPrefix(tok, mirrorTokenPrefix) {
		return mirrorCred{}, failf(exitUsage, "muster-mirror's token (from %s) is not a mirror token (%s…)", mirrorEnv, mirrorTokenPrefix)
	}
	return mirrorCred{url: server, token: tok}, nil
}

// mirrorClient is the shared client (its redirect policy, its version-skew
// probe, its status classification) pointed at c's server with c's token.
func (a *app) mirrorClient(c mirrorCred) *client {
	cl := newClient(config{apiURL: c.url, token: c.token}, a.newHTTP(a.flagTimeout), a.stderr)
	cl.progName = a.progName
	return cl
}

// mirrorPost POSTs body to path through cl and returns the JSON answer. A
// refusal is a cliError whose words name the mirror token, never its value:
// 401/403 exit 3, 404 exit 4, 409, 410 (refused, expired, collected) and 429
// exit 5.
func (a *app) mirrorPost(ctx context.Context, cl *client, path string, headers map[string]string, body any) (map[string]any, error) {
	cl.warnSkew(ctx)
	raw, err := cl.do(ctx, request{method: http.MethodPost, path: path, headers: headers, body: body, cred: credHook})
	var ce *cliError
	if errors.As(err, &ce) {
		switch {
		case ce.code == exitAuth:
			ce.msg = "POST " + path + ": the server refused this machine's mirror token (" + mirrorTokenPrefix + "…; only a person's mirror host token can request a key). The value is never printed."
		case ce.status == http.StatusGone || ce.status == http.StatusTooManyRequests:
			ce.code = exitConflict
		}
		return nil, ce
	}
	if err != nil {
		return nil, err
	}
	var out map[string]any
	if json.Unmarshal(raw, &out) != nil {
		return nil, failf(exitNonJSON, "POST %s: the answer is not a JSON object", path)
	}
	return out, nil
}

func newTokenRequestCmd(a *app) *cobra.Command {
	var scope, name, saveEnv, mirrorEnv, readOfficer, queueOfficer string
	var wait bool
	cmd := &cobra.Command{
		Use:   "request",
		Short: "POST " + tokenRequestsRoute + " — ask for a narrow key that your owner approves on their phone",
		Long: `Ask muster for a personal access key of a narrow scope, with THIS
MACHINE's mirror token. Four scopes can be requested:

  task-delivery  add files and comments to your own tasks and set their status
  owner-asks     ask you questions (and read back and withdraw its own), and
                 create and update its own pages: what a scheduled job that
                 alerts you holds
  officer-relay  read ONE of your built-in officers' items, contacts and
                 approved templates (--read-officer), and queue relay.* items
                 for ONE other (--queue-officer): what a scheduled job that
                 triages an officer's inbox holds. Both officers are required
                 for this scope, must differ and must exist, and no other
                 scope takes them
  officer-items-read
                 read ONE of your built-in officers' items (--read-officer)
                 and nothing else: what a scheduled job that reports an
                 officer's latest work holds. --read-officer is required,
                 must exist, and --queue-officer is refused

Nothing is minted yet: your owner gets a confirmation card on their paired
phone ("<machine> asks for a key that can only …. Allow?") and confirms it with
the phone's step-up key, or with a passkey on the card in muster.

The credential is the configured token when it is a mirror token (` + mirrorTokenPrefix + `…),
otherwise muster-mirror's own token from --mirror-env, sent only to that file's
MUSTER_MIRROR_URL. A personal token or the shared hook token cannot request.

Without --wait it prints the request (its id and the secret that collects it)
and exits 13: nothing is approved yet. Collect it later with
` + "`token collect <id>`" + `, the secret on stdin.

🔴 The card is open for 10 minutes: your owner must confirm it within 10
minutes of the request, or it expires (exit 5) and you ask again. With --wait
it polls until then (and, once confirmed, through the 10-minute collect
window), then collects the
key ONCE and prints it on stdout as JSON ({"token": …}); with --save-env PATH
it writes MUSTER_TOKEN=<key> to PATH (mode 0600) instead and prints nothing
secret. A refused or expired request exits 5.`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			if strings.TrimSpace(scope) == "" {
				return failf(exitUsage, "--scope is required (task-delivery, owner-asks, officer-relay or officer-items-read)")
			}
			body := map[string]string{"scope": scope, "name": name}
			if readOfficer != "" {
				// Only when named: the server refuses officers on any other
				// scope, an officer-relay request without both, and a queue
				// officer on an officer-items-read request.
				body["read_officer"] = readOfficer
			}
			if queueOfficer != "" {
				body["queue_officer"] = queueOfficer
			}
			c, err := a.mirrorCredential(mirrorEnv)
			if err != nil {
				return err
			}
			headers := map[string]string{}
			if sid := sessionIDFrom(a.getenv); sid != "" {
				headers[headerMirrorClaudeSession] = sid
			}
			cl := a.mirrorClient(c)
			out, err := a.mirrorPost(cmd.Context(), cl, tokenRequestsRoute, headers, body)
			if err != nil {
				return err
			}
			idf, _ := out["id"].(float64)
			secret, _ := out["secret"].(string)
			if idf <= 0 || secret == "" {
				return failf(exitNonJSON, "token request: the server's answer carries no request id and secret")
			}
			if !wait {
				raw, _ := json.Marshal(out)
				if err := a.emit(raw); err != nil {
					return err
				}
				return failf(exitAwaitingConfirmation, "nothing is approved yet: your owner's phone has the card; collect the key with `token collect %d` (the secret on stdin)", int64(idf))
			}
			fmt.Fprintf(a.stderr, "waiting for your owner to confirm on their phone (request %d)…\n", int64(idf))
			return a.collectToken(cmd.Context(), cl, int64(idf), secret, true, saveEnv)
		},
	}
	cmd.Flags().StringVar(&scope, "scope", "", "the key's scope: task-delivery, owner-asks, officer-relay or officer-items-read (the only ones that can be requested)")
	cmd.Flags().StringVar(&readOfficer, "read-officer", "", "officer-relay and officer-items-read only: the officer whose items (and, for officer-relay, contacts and approved templates) the key reads (e.g. inbox:zavria)")
	cmd.Flags().StringVar(&queueOfficer, "queue-officer", "", "officer-relay only: the officer the key queues relay.* items for (e.g. inbox-judge:zavria)")
	cmd.Flags().StringVar(&name, "name", "", "the key's name on the access keys page (default: task delivery on <machine>)")
	cmd.Flags().BoolVar(&wait, "wait", false, "wait for the owner's answer, then collect the key")
	cmd.Flags().StringVar(&saveEnv, "save-env", "", "write MUSTER_TOKEN=<key> to this file (mode 0600) instead of printing the key")
	cmd.Flags().StringVar(&mirrorEnv, "mirror-env", defaultMirrorEnv, "muster-mirror's settings file: where this machine's mirror token is")
	return cmd
}

func newTokenCollectCmd(a *app) *cobra.Command {
	var saveEnv, mirrorEnv string
	var wait bool
	cmd := &cobra.Command{
		Use:   "collect <id>",
		Short: "POST " + tokenCollectRoute + " — collect a requested key once it is approved (the secret on stdin)",
		Long: `Collect the key of request <id> (from ` + "`token request`" + `), with the request's
secret on stdin and this machine's mirror token (the same one that asked).
A key is handed out ONCE: a second collect gets nothing. Not approved yet:
exit 13 (or, with --wait, wait for it). Refused or expired: exit 5.`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			id, err := strconv.ParseInt(strings.TrimSpace(args[0]), 10, 64)
			if err != nil || id <= 0 {
				return failf(exitUsage, "request id %q is not a positive integer", args[0])
			}
			raw, err := io.ReadAll(io.LimitReader(cmd.InOrStdin(), 4<<10))
			secret := strings.TrimSpace(string(raw))
			if err != nil || secret == "" {
				return failf(exitUsage, "the request's secret goes on stdin (it is printed by `token request`)")
			}
			c, err := a.mirrorCredential(mirrorEnv)
			if err != nil {
				return err
			}
			return a.collectToken(cmd.Context(), a.mirrorClient(c), id, secret, wait, saveEnv)
		},
	}
	cmd.Flags().BoolVar(&wait, "wait", false, "wait for the owner's answer")
	cmd.Flags().StringVar(&saveEnv, "save-env", "", "write MUSTER_TOKEN=<key> to this file (mode 0600) instead of printing the key")
	cmd.Flags().StringVar(&mirrorEnv, "mirror-env", defaultMirrorEnv, "muster-mirror's settings file: where this machine's mirror token is")
	return cmd
}

// collectToken collects request id's key, polling while it is pending when
// wait, and prints it (or writes it to saveEnv).
func (a *app) collectToken(ctx context.Context, cl *client, id int64, secret string, wait bool, saveEnv string) error {
	path, err := expandPath(tokenCollectRoute, map[string]string{"id": strconv.FormatInt(id, 10)})
	if err != nil {
		return err
	}
	deadline := time.Now().Add(tokenRequestWaitMax)
	for {
		out, err := a.mirrorPost(ctx, cl, path, nil, map[string]string{"secret": secret})
		if err != nil {
			return err
		}
		switch st, _ := out["status"].(string); st {
		case "collected":
			return a.emitCollected(out, saveEnv)
		case "pending":
			if !wait {
				raw, _ := json.Marshal(out)
				if err := a.emit(raw); err != nil {
					return err
				}
				return failf(exitAwaitingConfirmation, "not approved yet: your owner's phone has the card")
			}
			if time.Now().After(deadline) {
				return failf(exitAborted, "stopped waiting for request %d; collect it with `token collect %d` while it is still open", id, id)
			}
			select {
			case <-ctx.Done():
				return wrapf(exitAborted, ctx.Err(), "stopped waiting for request %d", id)
			case <-time.After(tokenRequestPollEvery):
			}
		default:
			return failf(exitNonJSON, "token collect: the server answered status %q", st)
		}
	}
}

// emitCollected prints the collected key as JSON on stdout, or writes it to
// saveEnv (0600) and prints only where it went.
func (a *app) emitCollected(out map[string]any, saveEnv string) error {
	tok, _ := out["token"].(string)
	if tok == "" {
		return failf(exitNonJSON, "token collect: the server's answer carries no key")
	}
	if saveEnv == "" {
		raw, _ := json.Marshal(out)
		return a.emit(raw)
	}
	p := expandHome(saveEnv, a.homeDir)
	if err := writePrivateFile(p, []byte("MUSTER_TOKEN="+tok+"\n")); err != nil {
		// The key was minted and is lost: say so, without it.
		return wrapf(exitUsage, err, "the key was collected but could not be written to %s; revoke it on the access keys page (id %v) and request another", saveEnv, out["token_id"])
	}
	delete(out, "token")
	out["saved"] = p
	raw, _ := json.Marshal(out)
	return a.emit(raw)
}

// writePrivateFile writes b to path, readable by its owner only: a new file is
// created 0600, and an existing one is narrowed to 0600 before it is written.
func writePrivateFile(path string, b []byte) error {
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o600)
	if err != nil {
		return err
	}
	if err := f.Chmod(0o600); err != nil {
		_ = f.Close()
		return err
	}
	if _, err := f.Write(b); err != nil {
		_ = f.Close()
		return err
	}
	return f.Close()
}
