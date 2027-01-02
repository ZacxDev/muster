package mirrorhost

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/ZacxDev/muster/internal/askattach"
)

// AN ASK'S FILES ARE ON THIS HOST (docs/attention.md "Attachments and
// context"; internal/askattach). A mirrored session's attention_ask may name
// files by path — `attachments: ["shot.png"]`
// — and muster-server cannot read this host's disk. So the proxy takes them
// out of the call before it is forwarded: each path is resolved against the
// CALLING session's working directory (callerRoot), sent to muster's upload store
// (POST askattach.MirrorPath, this host's mirror token, the calling session),
// and the call goes on with `attachment_ids` — the uploads' ids — in their
// place. muster then files the ask with them, after checking each is an upload
// of the same owner (internal/api ask_media.go).
//
// 🔴 CONFINED TO THAT DIRECTORY, AFTER SYMLINKS (workspacefile.Resolve, the
// rule `ccd ask-image` applies in a pod): `..`, an absolute path elsewhere —
// another session's directory included — and a symlink that leads out are
// refused, before a byte is read. Any refusal — a path outside, a missing
// file, too many, too large, a type an ask cannot carry, a working directory
// that cannot be read, muster refusing the upload — is the call's TOOL error,
// and the call is NOT forwarded: no ask is filed without the files it named.

// askToolName is the ask call whose attachments the proxy uploads; the
// other is task_attach (attachTools): files onto a dispatched session's task,
// uploaded the same way and checked the same way by muster (task_attach.go).
const askToolName = "attention_ask"

// attachTools are the calls whose `attachments` paths the proxy uploads.
var attachTools = map[string]bool{askToolName: true, "task_attach": true}

// askUploadTimeout bounds one file's upload.
const askUploadTimeout = 2 * time.Minute

// uploadAskAttachments is body with attention_ask's attachments uploaded and
// replaced by attachment_ids (any ids the call already named kept first) — and
// the uploads THIS call made — or the refusal; body unchanged for any other
// call, or an attention_ask naming no attachments. c is its bound caller. 🔴 A refusal after some files
// were uploaded revokes those uploads (revokeAskUploads), best effort.
func (p *MCPProxy) uploadAskAttachments(r *http.Request, body []byte, c mcpCaller) ([]byte, askUploads, string) {
	call, ok := parseCall(body)
	if !ok || !attachTools[call.name] {
		return body, askUploads{}, ""
	}
	raw, named := call.args["attachments"]
	if !named || string(raw) == "null" {
		return body, askUploads{}, ""
	}
	var paths []string
	if json.Unmarshal(raw, &paths) != nil {
		return nil, askUploads{}, "attachments must be a list of file paths"
	}
	if len(paths) == 0 {
		delete(call.args, "attachments")
		return call.body(), askUploads{}, ""
	}
	var ids []string
	if rawIDs, ok := call.args["attachment_ids"]; ok && string(rawIDs) != "null" {
		if json.Unmarshal(rawIDs, &ids) != nil {
			return nil, askUploads{}, "attachment_ids must be a list of upload ids"
		}
	}
	if len(paths)+len(ids) > askattach.MaxCount {
		return nil, askUploads{}, fmt.Sprintf("at most %d attachments (%d named)", askattach.MaxCount, len(paths)+len(ids))
	}
	root, why := p.callerRoot(r, c)
	if why != "" {
		return nil, askUploads{}, why
	}
	made := askUploads{caller: c}
	t := askattach.Target{Base: strings.TrimRight(p.URL, "/"), Path: askattach.MirrorPath, Header: made.header(p.Token)}
	for _, path := range paths {
		ctx, cancel := context.WithTimeout(r.Context(), askUploadTimeout)
		rec, err := askattach.Upload(ctx, p.Client, t, root, path)
		cancel()
		if err != nil {
			p.logf("muster-mirror: mcp: attention_ask attachment refused: %v", err)
			p.revokeAskUploads(made)
			return nil, askUploads{}, "attachment " + quoteShort(path) + ": " + err.Error()
		}
		ids = append(ids, rec.ID)
		made.ids = append(made.ids, rec.ID)
	}
	delete(call.args, "attachments")
	enc, _ := json.Marshal(ids)
	call.args["attachment_ids"] = enc
	return call.body(), made, ""
}

// askUploads are the files one forwarded attention_ask call uploaded, and the
// caller it uploaded them for: what revokeAskUploads takes back when the ask is
// not filed.
type askUploads struct {
	caller mcpCaller
	ids    []string
}

// header is how an upload or a take-back names u's session to muster: this
// host's token, and the session as its forwarded call names it.
func (u askUploads) header(token string) http.Header {
	h := http.Header{"Authorization": {"Bearer " + token}}
	u.caller.header(h)
	return h
}

// askUploadsKey carries a forwarded call's askUploads on its request (send).
type askUploadsKey struct{}

// askRevokeTimeout bounds the whole best-effort revocation.
const askRevokeTimeout = 10 * time.Second

// revokeAskUploads takes back each of u's uploads — DELETE
// askattach.MirrorPath/{id} with this host's token — best effort: a failure is
// logged and the bucket's lifecycle rule takes the bytes in the end.
func (p *MCPProxy) revokeAskUploads(u askUploads) {
	if len(u.ids) == 0 {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), askRevokeTimeout)
	defer cancel()
	for _, id := range u.ids {
		req, err := http.NewRequestWithContext(ctx, http.MethodDelete, strings.TrimRight(p.URL, "/")+askattach.MirrorPath+"/"+url.PathEscape(id), nil)
		if err != nil {
			continue
		}
		req.Header = u.header(p.Token)
		resp, err := p.do(req)
		if err != nil {
			p.logf("muster-mirror: mcp: revoking an unfiled ask's upload: %v", err)
			continue
		}
		_ = resp.Body.Close()
		if resp.StatusCode != http.StatusNoContent && resp.StatusCode != http.StatusOK {
			p.logf("muster-mirror: mcp: revoking an unfiled ask's upload: muster answered %d", resp.StatusCode)
		}
	}
}

// revokeIfRefused reads a forwarded attention_ask's reply whole when the call
// uploaded files (req carries askUploads), and revokes them when muster did
// not file the ask: an HTTP failure, a JSON-RPC error, or a tool error. The
// reply's body is handed back unchanged for the caller to relay.
func (p *MCPProxy) revokeIfRefused(req *http.Request, resp *http.Response) {
	u, _ := req.Context().Value(askUploadsKey{}).(askUploads)
	if len(u.ids) == 0 {
		return
	}
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, mcpMaxBody))
	_ = resp.Body.Close()
	resp.Body = io.NopCloser(bytes.NewReader(raw))
	var rep struct {
		Error  json.RawMessage `json:"error"`
		Result struct {
			IsError bool `json:"isError"`
		} `json:"result"`
	}
	// A streamed reply (text/event-stream) carries its JSON on a data: line.
	body := raw
	if i := bytes.Index(raw, []byte("data:")); i >= 0 && strings.HasPrefix(strings.TrimSpace(resp.Header.Get("Content-Type")), "text/event-stream") {
		body = bytes.TrimSpace(raw[i+len("data:"):])
	}
	filed := resp.StatusCode == http.StatusOK && json.Unmarshal(bytes.TrimSpace(body), &rep) == nil && (len(rep.Error) == 0 || string(rep.Error) == "null") && !rep.Result.IsError
	if !filed {
		p.revokeAskUploads(u)
	}
}

// cwdOf is process pid's working directory (Cwd, else this host's processes).
func (p *MCPProxy) cwdOf(pid int) (string, bool) {
	if pid <= 0 {
		return "", false
	}
	if p.Cwd != nil {
		return p.Cwd(pid)
	}
	return cwdOf(hostProcs(), pid)
}

// quoteShort is a path as a refusal names it: quoted, at most 200 bytes.
func quoteShort(s string) string {
	if len(s) > 200 {
		s = s[:200] + "…"
	}
	return fmt.Sprintf("%q", s)
}
