package mirrorhost

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"

	"github.com/ZacxDev/muster/internal/mirror"
	"github.com/ZacxDev/muster/internal/pages"
	"github.com/ZacxDev/muster/internal/workspacefile"
)

// A PAGE'S BLOCKS FROM A FILE ON THIS HOST (docs/pages.md "Blocks from a
// file"). page_create and page_update take blocks_path in place of blocks on
// a mirrored session's door: a large page (a review of hundreds of items) is
// written to a file and named, rather than inlined in the call. muster-server
// cannot read this host's disk, so the proxy reads it before the call is
// forwarded, exactly as page_asset_upload's path (mcpproxy_pageasset.go):
// resolved against the CALLING session's working directory, after symlinks
// (workspacefile.ResolveStat: a path outside it, a hidden file and a symlink
// out are refused), at most pages.MaxBlocksInputBytes, and JSON. The call then
// goes on with `blocks` holding the file's contents and no blocks_path, and
// muster checks those blocks like any others.
//
// Any refusal — both or neither given (muster refuses neither itself), a path
// outside, a missing file, a file over the cap, one that is not JSON — is the
// call's TOOL error, and the call is not forwarded.

// pageBlocksFile is body with page_create's or page_update's blocks_path read
// into blocks, or the refusal; body unchanged for any other call, or one
// naming no blocks_path.
func (p *MCPProxy) pageBlocksFile(body []byte, root func() (string, string), openCode bool) ([]byte, string) {
	call, ok := parseCall(body)
	if !ok || (call.name != mirror.MCPPageCreateTool && call.name != mirror.MCPPageUpdateTool) {
		return body, ""
	}
	raw, named := call.args["blocks_path"]
	if !named || string(raw) == "null" {
		return body, ""
	}
	var path string
	if json.Unmarshal(raw, &path) != nil || strings.TrimSpace(path) == "" {
		return nil, "blocks_path must be the file's path, a string"
	}
	if b, given := call.args["blocks"]; given && string(b) != "null" {
		return nil, "give blocks or blocks_path, not both"
	}
	if openCode {
		return nil, "blocks_path from an opencode session is not supported (only a Claude Code session's files are read); send blocks"
	}
	dir, why := root()
	if why != "" {
		return nil, why
	}
	data, err := readBlocksFile(dir, path)
	if err != nil {
		p.logf("muster-mirror: mcp: page blocks file refused: %v", err)
		return nil, "blocks_path " + quoteShort(path) + ": " + err.Error()
	}
	delete(call.args, "blocks_path")
	call.args["blocks"] = data
	return call.body(), ""
}

// callerRoot is the working directory of the Claude Code session calling r
// (bound to sid), or why it cannot be read.
func (p *MCPProxy) callerRoot(r *http.Request, sid string) (string, string) {
	c, _, err := p.callerClaude(r.Context(), r)
	if err != nil {
		return "", err.Error()
	}
	if sid != "" && c.Gen != sid {
		return "", "the calling session changed while the call was bound; call again"
	}
	root, ok := p.cwdOf(c.PID)
	if !ok || root == "" {
		return "", fmt.Sprintf("cannot read the working directory of this session's Claude Code process (%d), so the file cannot be found", c.PID)
	}
	return root, ""
}

// readBlocksFile is file p, resolved inside root, as a JSON value of at most
// pages.MaxBlocksInputBytes: the size is checked on the file it opened (never
// read past the cap), and a file swapped between the check and the open is
// refused.
func readBlocksFile(root, p string) (json.RawMessage, error) {
	real, st, err := workspacefile.ResolveStat(root, p)
	if err != nil {
		return nil, err
	}
	if over := blocksFileTooLarge(st.Size()); over != nil {
		return nil, over
	}
	f, err := os.Open(real)
	if err != nil {
		return nil, fmt.Errorf("cannot read it: %v", err)
	}
	defer f.Close()
	if fst, err := f.Stat(); err != nil || !os.SameFile(st, fst) {
		return nil, fmt.Errorf("it changed while it was being read; call again")
	}
	data, err := io.ReadAll(io.LimitReader(f, int64(pages.MaxBlocksInputBytes)+1))
	if err != nil {
		return nil, fmt.Errorf("cannot read it: %v", err)
	}
	if over := blocksFileTooLarge(int64(len(data))); over != nil {
		return nil, over
	}
	if !json.Valid(data) {
		return nil, fmt.Errorf("it is not JSON: write the blocks array as JSON, as blocks would carry it")
	}
	return json.RawMessage(data), nil
}

// blocksFileTooLarge is the refusal of a blocks file of size bytes, or nil.
func blocksFileTooLarge(size int64) error {
	if size <= int64(pages.MaxBlocksInputBytes) {
		return nil
	}
	return fmt.Errorf("the file is %d KiB; blocks_path takes at most %d KiB (a version holds at most %d KiB of blocks as stored)",
		(size+1023)>>10, pages.MaxBlocksInputBytes>>10, pages.MaxVersionBytes>>10)
}
