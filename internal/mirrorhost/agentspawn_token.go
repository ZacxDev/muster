package mirrorhost

import (
	"errors"
	"regexp"
	"strings"

	"github.com/ZacxDev/muster/internal/mirror"
)

// A HAND-OFF SESSION'S CONTENT-AUTHOR TOKEN (internal/plugins
// content_policy_host.go; docs/plugins.md "Auto-approval policies").
//
// muster sends mirror.AgentSpawnReq.ContentToken only for an officer's
// hand-off to a host the owner's content policy trusts. A claude spawn hands
// it to the launched session exactly as it hands over the MCP secret
// (agentspawn_mcp.go): written to a 0600 O_EXCL file beside the prompt file
// in the 0700 prompt directory, then read by the constant prefix
// contentTokenPrefix into mirror.ContentTokenEnv and deleted before the
// wrapper continues. 🔴 IT IS NEVER AN ARGV WORD (only its file's path is),
// NEVER WRITTEN TO A LOG, AND THE FILE IS GONE ONCE CLAUDE STARTS.
//
// ⚠ It is then in the session's environment, and its children's — readable,
// like the mirror's own token, by any process of the machine's user (the
// same-host limit the owner accepts by naming this host as trusted).

// contentTokenPrefix reads $1 (the token file) into mirror.ContentTokenEnv,
// deletes it, exports it and shifts, before the claude wrapper it is
// prepended to runs with its own $1 (the prompt file). A failed read exits 95.
const contentTokenPrefix = mirror.ContentTokenEnv + `=$(cat -- "$1") || exit 95; rm -f -- "$1"; export ` + mirror.ContentTokenEnv + `; shift; `

// contentTokenRE is a token's shape as muster mints it: its prefix and 43
// base64url characters (32 random bytes). Anything else is refused, never
// written.
var contentTokenRE = regexp.MustCompile(`^mca_[A-Za-z0-9_-]{43}$`)

func validContentToken(tok string) bool { return contentTokenRE.MatchString(tok) }

// withContentTokenFile is claude argv (spawnArgv's: shell -l -c <wrapper>
// shell <promptFile> …) with the token file handed first: the wrapper becomes
// contentTokenPrefix+wrapper and tokenFile its first positional parameter.
// An argv that is not a claude wrapper's is refused (never an opencode one).
func withContentTokenFile(argv []string, tokenFile string) ([]string, error) {
	if len(argv) < 6 || argv[1] != "-l" || argv[2] != "-c" {
		return nil, errors.New("not a claude spawn's argv")
	}
	// An officer's env prefix (officerContext) stays first: it moves no
	// positional parameter, so the token's read still finds $1.
	env, wrapper := "", argv[3]
	for _, p := range []string{officerLeanEnvPrefix, officerEnvPrefix} {
		if rest, ok := strings.CutPrefix(wrapper, p); ok {
			env, wrapper = p, rest
			break
		}
	}
	if wrapper != claudeWrapper && wrapper != claudeMCPWrapper {
		return nil, errors.New("not a claude spawn's argv")
	}
	out := make([]string, 0, len(argv)+1)
	out = append(out, argv[0], argv[1], argv[2], env+contentTokenPrefix+wrapper, argv[4], tokenFile)
	return append(out, argv[5:]...), nil
}
