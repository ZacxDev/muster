package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/ZacxDev/muster/internal/opencodehost"
)

// DOCTOR'S OPENCODE CHECKS (docs/cli.md#muster-doctor): what a person sets up
// on this machine so muster can show and send to its opencode sessions.
//
// 🔴 SOMEBODY WHO DOES NOT USE OPENCODE SEES NONE OF THEM: no line, not even a
// SKIP. They run only when opencode is installed here, or something of muster's
// opencode setup is (openCodeUse).
//
// 🔴 HAVING OPENCODE IS NOT ASKING FOR IT IN MUSTER. A machine with opencode
// and none of muster's setup for it SKIPs what is missing, with the step that
// turns it on, as every optional feature does; once some of the setup is there
// (a token file, or sending on), what is missing or broken is a FAIL.
//
// They read this machine's files, run `opencode --version`, and make one GET
// (/api/info) to the loopback server the token names. No token, secret or
// config value is printed; a token is named by its fingerprint.

// openCodeChecks is the checks, in the order they run and print.
var openCodeChecks = []string{"opencode", "opencode-pair", "opencode-send", "opencode-mcp"}

const (
	envMirrorOpenCodeToken = "MUSTER_MIRROR_OPENCODE_TOKEN_FILE"
	envMirrorOpenCodeSend  = "MUSTER_MIRROR_OPENCODE_SEND"
	envMirrorInteractive   = "MUSTER_MIRROR_INTERACTIVE"

	openCodeInstallFix = "install opencode 2 with `curl -fsSL https://opencode.ai/v2/install | bash` (it goes in ~/.opencode/bin, which must be on PATH)"
	openCodePairFix    = "start opencode once so its server is running, then run `muster-mirror opencode-pair`"
)

// openCodeSetup is what of opencode is on this machine.
type openCodeSetup struct {
	// bin is the opencode binary, "" for none; offPath says it is where
	// opencode's installer puts it and not on PATH.
	bin     string
	offPath bool
	// tokenFile is where muster-mirror's opencode token goes, and paired
	// whether something is there.
	tokenFile string
	paired    bool
	// sending: the settings ask for sending to opencode.
	sending bool
}

// begun: some of muster's opencode setup is here, so the rest is wanted.
func (o openCodeSetup) begun() bool { return o.paired || o.sending }

// openCodeUse is this machine's opencode setup, and whether there is any.
func (d *doctorRun) openCodeUse() (openCodeSetup, bool) {
	_, vals := d.mirrorEnvValues()
	o := openCodeSetup{tokenFile: expandHome(strings.TrimSpace(vals[envMirrorOpenCodeToken]), d.a.homeDir), sending: settingOn(vals[envMirrorOpenCodeSend])}
	if o.tokenFile == "" {
		// muster-mirror's own default (internal/cmd/host's openCodeTokenFileDefault).
		o.tokenFile = filepath.Join(d.a.homeDir, ".muster", "opencode-token")
	}
	_, err := os.Lstat(o.tokenFile)
	o.paired = err == nil
	if p, err := d.sys.lookPath("opencode"); err == nil {
		o.bin = p
	} else if p := filepath.Join(d.a.homeDir, ".opencode", "bin", "opencode"); isExecutableFile(p) {
		o.bin, o.offPath = p, true
	}
	return o, o.bin != "" || o.begun()
}

// settingOn is muster-mirror's own reading of an on/off setting.
func settingOn(v string) bool {
	v = strings.TrimSpace(v)
	return v == "1" || strings.EqualFold(v, "true")
}

func isExecutableFile(path string) bool {
	fi, err := os.Stat(path)
	return err == nil && fi.Mode().IsRegular() && fi.Mode()&0o111 != 0
}

func (d *doctorRun) checkOpenCode(ctx context.Context) {
	o, uses := d.openCodeUse()
	if !uses {
		return
	}
	// missing is a step not done: a FAIL once the setup has begun.
	missing := func(name, detail, fix string) {
		st := statusSkip
		if o.begun() {
			st = statusFail
		}
		d.add(name, st, detail, fix)
	}
	if !d.skipped("opencode") {
		d.checkOpenCodeVersion(ctx, o, missing)
	}
	if !d.skipped("opencode-pair") {
		d.checkOpenCodePair(ctx, o, missing)
	}
	if !d.skipped("opencode-send") {
		d.checkOpenCodeSend(o)
	}
	if !d.skipped("opencode-mcp") {
		d.checkOpenCodeMCP(missing)
	}
}

type missingStep func(name, detail, fix string)

// checkOpenCodeVersion: opencode is installed, and is one muster works with.
func (d *doctorRun) checkOpenCodeVersion(ctx context.Context, o openCodeSetup, missing missingStep) {
	const name = "opencode"
	if o.bin == "" {
		missing(name, "muster is set up for opencode here, but opencode is not installed (not on PATH, nor in ~/.opencode/bin)", openCodeInstallFix)
		return
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	out, err := d.sys.run(ctx, o.bin, "--version")
	major, ok := opencodehost.MajorVersion(strings.TrimSpace(out))
	switch {
	case err != nil:
		missing(name, "opencode is at "+o.bin+", but `opencode --version` failed: "+err.Error(), "run `opencode --version` yourself and fix what it says, or "+openCodeInstallFix)
	case !ok:
		missing(name, "opencode is at "+o.bin+", but its version could not be read", openCodeInstallFix)
	case major < opencodehost.MinMajorVersion:
		missing(name, fmt.Sprintf("this is opencode %s; muster works with opencode %d or later",
			opencodehost.NormalizeVersion(strings.TrimSpace(out)), opencodehost.MinMajorVersion), "`opencode upgrade --major`, or "+openCodeInstallFix)
	default:
		where := ""
		if o.offPath {
			where = "; it is in ~/.opencode/bin, which is not on this shell's PATH"
		}
		d.add(name, statusPass, "opencode "+opencodehost.NormalizeVersion(strings.TrimSpace(out))+" is installed"+where, "")
	}
}

// checkOpenCodePair: muster-mirror holds a token for the opencode server, in a
// file only this user can read, and the server accepts it.
func (d *doctorRun) checkOpenCodePair(ctx context.Context, o openCodeSetup, missing missingStep) {
	const name = "opencode-pair"
	if !o.paired {
		missing(name, "muster is not paired with opencode on this machine (no "+o.tokenFile+"), so it cannot show its sessions",
			openCodePairFix+"; then restart muster-mirror")
		return
	}
	creds, err := opencodehost.LoadCredentials(o.tokenFile)
	if err != nil {
		fix := "remove " + o.tokenFile + "; " + openCodePairFix
		if fi, serr := os.Lstat(o.tokenFile); serr == nil && fi.Mode().IsRegular() && fi.Mode().Perm()&0o077 != 0 {
			fix = "`chmod 600 " + shSingleQuote(o.tokenFile) + "`"
		}
		d.add(name, statusFail, "muster-mirror cannot use its opencode token: "+err.Error(), fix)
		return
	}
	cl, err := creds.Client()
	if err != nil {
		d.add(name, statusFail, err.Error(), openCodePairFix)
		return
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	version, err := cl.Info(ctx)
	// Health knows a refused, expired or unreachable server from that read.
	if line := creds.Health(time.Now()); line != "" {
		fix := openCodePairFix
		if strings.HasPrefix(creds.HealthState(time.Now()), "unreachable") {
			fix = "start opencode (or `opencode service start`) and run doctor again; if it still cannot be reached, run `muster-mirror opencode-pair`"
		}
		d.add(name, statusFail, line, fix)
		return
	}
	if err != nil {
		d.add(name, statusFail, "the opencode server did not answer as expected: "+err.Error(), "`opencode service restart`, then run doctor again")
		return
	}
	d.add(name, statusPass, fmt.Sprintf("paired: the opencode server (%s) accepts muster-mirror's token %s", version, creds.Fingerprint()), "")
}

// checkOpenCodeSend: whether muster may send messages to opencode here.
func (d *doctorRun) checkOpenCodeSend(o openCodeSetup) {
	const name = "opencode-send"
	_, vals := d.mirrorEnvValues()
	if vals == nil {
		d.add(name, statusSkip, "this machine has no muster-mirror settings ("+d.mirrorEnv+"): it is not connected", "connect it: INSTALL.md, \"Install muster on this machine\"")
		return
	}
	interactive := settingOn(vals[envMirrorInteractive])
	restart := " and restart muster-mirror with " + mirrorRestartHint(d.sys.goos, vals["MUSTER_MIRROR_URL"])
	switch {
	case o.sending && interactive:
		d.add(name, statusPass, "on: you can send messages to opencode from muster ("+envMirrorOpenCodeSend+" in "+d.mirrorEnv+")", "")
	case o.sending:
		d.add(name, statusFail, "sending to opencode is asked for, but this machine is view-only in muster, so nothing is sent",
			"set "+envMirrorInteractive+"=1 in "+d.mirrorEnv+restart)
	default:
		add := envMirrorOpenCodeSend + "=1"
		if !interactive {
			add += " and " + envMirrorInteractive + "=1"
		}
		d.add(name, statusSkip, "off in "+d.mirrorEnv+": muster shows opencode sessions but cannot send to them", "to turn it on, set "+add+" in "+d.mirrorEnv+restart)
	}
}

// openCodeMCPEntry is one MCP server of an opencode config.
type openCodeMCPEntry struct {
	URL      string            `json:"url"`
	Headers  map[string]string `json:"headers"`
	Disabled bool              `json:"disabled"`
	Enabled  *bool             `json:"enabled"` // opencode 1's spelling
}

// openCodeConfigFiles is where opencode reads its config for a session in dir:
// its user config, then the project's.
func (d *doctorRun) openCodeConfigFiles(dir string) []string {
	base := d.a.getenv("XDG_CONFIG_HOME")
	if base == "" {
		base = filepath.Join(d.a.homeDir, ".config")
	}
	dirs := []string{filepath.Join(base, "opencode")}
	if dir != "" {
		dirs = append(dirs, dir, filepath.Join(dir, ".opencode"))
	}
	var out []string
	for _, p := range dirs {
		out = append(out, filepath.Join(p, "opencode.json"), filepath.Join(p, "opencode.jsonc"))
	}
	return out
}

// openCodeMCPServers is the MCP servers an opencode config names: mcp.servers,
// or opencode 1's shape, directly under mcp.
func openCodeMCPServers(raw []byte) ([]openCodeMCPEntry, error) {
	var cfg struct {
		MCP map[string]json.RawMessage `json:"mcp"`
	}
	if err := json.Unmarshal(stripJSONC(raw), &cfg); err != nil {
		return nil, err
	}
	servers := map[string]json.RawMessage{}
	for k, v := range cfg.MCP {
		if k != "servers" {
			servers[k] = v
		}
	}
	if nested, ok := cfg.MCP["servers"]; ok {
		if err := json.Unmarshal(nested, &servers); err != nil {
			return nil, err
		}
	}
	var out []openCodeMCPEntry
	for _, v := range servers {
		var e openCodeMCPEntry
		if json.Unmarshal(v, &e) == nil && e.URL != "" {
			out = append(out, e)
		}
	}
	return out, nil
}

// checkOpenCodeMCP: opencode is configured to use muster's tools, through
// muster-mirror's endpoint, as an opencode session must (docs/attention.md,
// "Mirrored opencode sessions").
func (d *doctorRun) checkOpenCodeMCP(missing missingStep) {
	const name = "opencode-mcp"
	listen := d.mcpListen()
	if listen == "" {
		d.add(name, statusSkip, "this machine's muster-mirror serves no MCP endpoint (see mcp-endpoint)", "")
		return
	}
	getwd := d.sys.getwd
	if getwd == nil {
		getwd = os.Getwd
	}
	dir, _ := getwd()
	files := d.openCodeConfigFiles(dir)
	fix := "add this under mcp.servers in " + files[0] + " (or the .jsonc you already have): " +
		`"muster": {"type": "remote", "url": "http://` + listen + `/mcp", "oauth": false, "headers": {"Authorization": "Bearer {file:` +
		d.mcpSecretFile() + `}", "X-Muster-Client": "opencode"}}; then run ` + "`opencode service restart`"
	problem, unreadable := "", ""
	for _, f := range files {
		raw, err := os.ReadFile(f)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		var servers []openCodeMCPEntry
		if err == nil {
			servers, err = openCodeMCPServers(raw)
		}
		if err != nil {
			unreadable = f
			continue
		}
		for _, e := range servers {
			if !mcpURLMatches(e.URL, listen) {
				continue
			}
			why := d.openCodeMCPProblem(e)
			if why == "" {
				d.add(name, statusPass, "opencode has muster's tools ("+f+")", "")
				return
			}
			problem = "opencode's entry for muster's tools in " + f + " " + why
		}
	}
	switch {
	case problem != "":
		d.add(name, statusFail, problem, "replace that entry; "+fix)
	case unreadable != "":
		missing(name, "opencode's config "+unreadable+" could not be read", "check the file; then "+fix)
	default:
		missing(name, "opencode is not set up to use muster's tools, so its sessions cannot ask you questions or read your tasks", fix)
	}
}

var openCodeFileRef = regexp.MustCompile(`\{file:([^}]+)\}`)

// openCodeMCPProblem is why e, which names muster's endpoint, does not work;
// "" when nothing here says so. It never quotes a header: one can hold the
// secret itself.
func (d *doctorRun) openCodeMCPProblem(e openCodeMCPEntry) string {
	var auth, client string
	for k, v := range e.Headers {
		switch {
		case strings.EqualFold(k, "Authorization"):
			auth = v
		case strings.EqualFold(k, "X-Muster-Client"):
			client = v
		}
	}
	switch {
	case e.Disabled || e.Enabled != nil && !*e.Enabled:
		return "is turned off"
	case client != "opencode":
		return "lacks the header X-Muster-Client: opencode, so muster cannot tell which session is calling"
	case auth == "":
		return "sends no secret (its Authorization header is missing), so every call is refused"
	}
	if m := openCodeFileRef.FindStringSubmatch(auth); m != nil {
		// A relative path is opencode's to resolve, not checked here.
		if p := expandHome(strings.TrimSpace(m[1]), d.a.homeDir); filepath.IsAbs(p) {
			if fi, err := os.Stat(p); err != nil || fi.Size() == 0 {
				return "reads its secret from " + p + ", which is missing or empty"
			}
		}
	}
	return ""
}

// stripJSONC is JSON with comments and trailing commas (opencode's config
// format) as plain JSON. What is in a string is left alone.
func stripJSONC(in []byte) []byte {
	out := make([]byte, 0, len(in))
	for i := 0; i < len(in); i++ {
		switch c := in[i]; {
		case c == '"':
			start := i
			for i++; i < len(in) && in[i] != '"'; i++ {
				if in[i] == '\\' {
					i++
				}
			}
			out = append(out, in[start:min(i+1, len(in))]...)
		case c == '/' && i+1 < len(in) && in[i+1] == '/':
			for i < len(in) && in[i] != '\n' {
				i++
			}
			out = append(out, '\n')
		case c == '/' && i+1 < len(in) && in[i+1] == '*':
			for i += 2; i+1 < len(in) && !(in[i] == '*' && in[i+1] == '/'); i++ {
			}
			i++
			out = append(out, ' ')
		case c == '}' || c == ']':
			j := len(out) - 1
			for j >= 0 && (out[j] == ' ' || out[j] == '\t' || out[j] == '\n' || out[j] == '\r') {
				j--
			}
			if j >= 0 && out[j] == ',' {
				out[j] = ' '
			}
			out = append(out, c)
		default:
			out = append(out, c)
		}
	}
	return out
}
