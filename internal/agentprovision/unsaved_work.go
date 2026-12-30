package agentprovision

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"strings"

	"github.com/ZacxDev/muster/internal/agents"
	"github.com/ZacxDev/muster/internal/provision"
)

// WHAT A STOP WOULD LOSE. A claude-code agent's volume is /data: its checkout,
// with whatever is uncommitted in it, and its conversations survive a Stop.
// Everything else in its container does not — and an agent can make a clone or
// a git worktree in /tmp or its home directory and work there. Before muster
// puts an agent to sleep by itself (internal/api agent_sleep.go) it asks here,
// and leaves such an agent awake.

// unsavedWorkScript prints, one a line and at most 5, the git checkouts under
// the directories $@ — on the container's own filesystem only (-xdev: the
// volume is another) — that hold uncommitted changes, or commits no remote has.
//
//   - Only a checkout of a repository with a remote somewhere else: a
//     repository a test suite made for itself (no remote, or a path) is
//     scratch, and would keep every agent that runs such tests awake.
//   - A linked worktree's commits live in its main repository, so only its
//     files are looked at.
//   - One git cannot read is printed: unknown is unsaved.
var unsavedWorkScript = gitRunsNoRepoCommands + `for root in "$@" "$HOME"; do
	[ -d "$root" ] && find "$root" -xdev -maxdepth 8 -name .git -prune -print 2>/dev/null
done | sort -u | while IFS= read -r g; do
	d=${g%/.git}
	git -C "$d" config --get-regexp '^remote\..*\.url$' 2>/dev/null | grep -v ' file://' | grep -qE '://|@' || continue
	files=$(git -C "$d" status --porcelain 2>/dev/null) || { echo "$d"; continue; }
	if [ -n "$files" ]; then echo "$d"; continue; fi
	[ -d "$g" ] || continue
	commits=$(git -C "$d" log -n 1 --format=%h --branches HEAD --not --remotes 2>/dev/null) || { echo "$d"; continue; }
	if [ -n "$commits" ]; then echo "$d"; fi
done | head -n 5`

// unsavedWorkRoots is where, besides its home directory, an agent can write
// outside its volume.
var unsavedWorkRoots = []string{"/tmp", "/var/tmp"}

// UnsavedWork is the directories of ag's running container that hold git work
// a Stop would lose, "" for none; an error when it could not be asked.
func (a *Adapter) UnsavedWork(ctx context.Context, ag agents.Agent) (string, error) {
	cmd := append([]string{"sh", "-c", unsavedWorkScript, "sh"}, unsavedWorkRoots...)
	var out bytes.Buffer
	if err := provision.Exec(ctx, a.driver, agents.RefOf(ag), cmd, nil, &out, io.Discard); err != nil {
		return "", fmt.Errorf("agentprovision: look for unsaved work in %s: %w", ag.Name, err)
	}
	return strings.Join(strings.FieldsFunc(out.String(), func(r rune) bool { return r == '\n' }), ", "), nil
}
