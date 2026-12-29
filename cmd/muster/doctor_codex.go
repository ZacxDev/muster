package main

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

// DOCTOR'S CODEX CHECKS (docs/cli.md#muster-doctor).
//
// 🔴 SOMEBODY WITHOUT CODEX SEES NONE OF THEM: no line, not even a SKIP. And having
// Codex is not asking for it in muster: with no entry for muster's tools the check is
// a SKIP with the entry to add; an entry that does not work is a FAIL.
//
// Codex's configuration is read by Codex itself (`codex mcp list --json`), so its
// profiles, project files and CODEX_HOME are Codex's to resolve. Nothing of what it
// prints is shown but the entry's name.

// codexChecks is the checks, in the order they run and print.
var codexChecks = []string{"codex", "codex-mcp"}

// codexConfigFile is Codex's own config file.
func (d *doctorRun) codexConfigFile() string {
	if v := strings.TrimSpace(d.a.getenv("CODEX_HOME")); v != "" {
		return filepath.Join(expandHome(v, d.a.homeDir), "config.toml")
	}
	return filepath.Join(d.a.homeDir, ".codex", "config.toml")
}

// codexMCPEntry is the entry to add to Codex's config.toml, as INSTALL.md and
// docs/mirroring.md have it, with this machine's address and secret file. The
// secret itself is in neither: the helper reads it when Codex connects.
func codexMCPEntry(listen, secretFile string) string {
	helper := `printf '{"Authorization":"Bearer %s"}' "$(cat ` + shSingleQuote(secretFile) + `)"`
	return "[mcp_servers.muster]\n" +
		"url = \"http://" + listen + "/mcp\"\n" +
		"http_headers = { \"X-Muster-Client\" = \"codex\" }\n" +
		"http_headers_helper = " + strconv.Quote(helper) + "\n" +
		"tool_timeout_sec = 660"
}

func (d *doctorRun) checkCodex(ctx context.Context) {
	bin, err := d.sys.lookPath("codex")
	if err != nil {
		return
	}
	if !d.skipped("codex") {
		vctx, cancel := context.WithTimeout(ctx, 10*time.Second)
		out, err := d.sys.run(vctx, bin, "--version")
		cancel()
		if v := strings.TrimSpace(out); err != nil || v == "" {
			d.add("codex", statusSkip, "Codex is at "+bin+", but `codex --version` failed", "run `codex --version` yourself and fix what it says")
		} else {
			d.add("codex", statusPass, v+" is installed", "")
		}
	}
	if !d.skipped("codex-mcp") {
		d.checkCodexMCP(ctx, bin)
	}
}

// codexMCPServers is the MCP servers Codex says it is configured with.
func (d *doctorRun) codexMCPServers(ctx context.Context, bin string) ([]mcpEntry, error) {
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	out, err := d.sys.run(ctx, bin, "mcp", "list", "--json")
	if err != nil {
		return nil, err
	}
	var list []struct {
		Name      string `json:"name"`
		Enabled   *bool  `json:"enabled"`
		Transport struct {
			URL      string            `json:"url"`
			Bearer   *string           `json:"bearer_token_env_var"`
			Fixed    map[string]string `json:"http_headers"`
			FromEnv  map[string]string `json:"env_http_headers"`
			FromTool *string           `json:"http_headers_helper"`
		} `json:"transport"`
	}
	if err := json.Unmarshal([]byte(out), &list); err != nil {
		return nil, err
	}
	var entries []mcpEntry
	for _, s := range list {
		e := mcpEntry{where: s.Name, url: s.Transport.URL, headers: s.Transport.Fixed, off: s.Enabled != nil && !*s.Enabled,
			secret: s.Transport.Bearer != nil || s.Transport.FromTool != nil}
		for _, hs := range []map[string]string{s.Transport.Fixed, s.Transport.FromEnv} {
			for k := range hs {
				e.secret = e.secret || strings.EqualFold(k, "Authorization")
			}
		}
		entries = append(entries, e)
	}
	return entries, nil
}

// checkCodexMCP: Codex has an entry for muster's tools that names its sessions and
// sends the secret, and this machine's muster-mirror gives such a caller tools.
func (d *doctorRun) checkCodexMCP(ctx context.Context, bin string) {
	const name = "codex-mcp"
	listen := d.mcpListen()
	if listen == "" {
		d.add(name, statusSkip, "this machine's muster-mirror serves no MCP endpoint (see mcp-endpoint)", "")
		return
	}
	file := d.codexConfigFile()
	fix := "put this in " + file + ", then start Codex again:\n" + codexMCPEntry(listen, d.mcpSecretFile())
	entries, err := d.codexMCPServers(ctx, bin)
	if err != nil {
		d.add(name, statusSkip, "`codex mcp list --json` did not say which MCP servers Codex has", "run it yourself and fix what it says; for muster's tools, "+fix)
		return
	}
	problem := ""
	for _, e := range entries {
		if !mcpURLMatches(e.url, listen) {
			continue
		}
		if why := mcpEntryProblem(e, "Codex", "codex"); why != "" {
			problem = "Codex's MCP server " + strconv.Quote(e.where) + " is muster's, but it " + why
			continue
		}
		if fi, err := os.Stat(file); err == nil && fi.Mode().Perm()&0o077 != 0 && fixedSecret(e) {
			d.add(name, statusFail, "Codex's MCP server "+strconv.Quote(e.where)+" has muster's secret written in "+file+", which others on this machine can read",
				"`chmod 600 "+shSingleQuote(file)+"`, or "+fix)
			return
		}
		probe := d.sys.mcpTools
		if probe == nil {
			probe = probeMCPEndpoint
		}
		n, err := probe(ctx, listen, d.mcpSecretFile(), "codex")
		switch {
		case err != nil:
			d.add(name, statusFail, "Codex is set up for muster's tools, but this machine's muster-mirror did not give them: "+err.Error(),
				"check that muster-mirror is running and connected (mirror-service, this-host), then run doctor again")
		case n == 0:
			d.add(name, statusFail, "Codex is set up for muster's tools, but this machine's muster-mirror does not know Codex yet, so it offers none",
				"update muster on this machine and restart muster-mirror")
		default:
			d.add(name, statusPass, "Codex has muster's tools (its MCP server "+strconv.Quote(e.where)+")", "")
		}
		return
	}
	if problem != "" {
		d.add(name, statusFail, problem, "replace that entry: "+fix)
		return
	}
	d.add(name, statusSkip, "Codex is not set up to use muster's tools, so its sessions cannot ask you questions or read your tasks", fix)
}

// fixedSecret reports whether e's own text holds an Authorization header.
func fixedSecret(e mcpEntry) bool {
	for k := range e.headers {
		if strings.EqualFold(k, "Authorization") {
			return true
		}
	}
	return false
}
