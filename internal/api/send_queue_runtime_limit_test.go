package api

import (
	"testing"
	"time"

	"github.com/ZacxDev/muster/internal/mirror"
	"github.com/ZacxDev/muster/internal/sendqueue"
)

// TestAHeldQueueNamesTheAgentThatIsLimited: a limit with no reset time says whose answer
// ends the wait, for each runtime.
func TestAHeldQueueNamesTheAgentThatIsLimited(t *testing.T) {
	now := time.UnixMilli(1_792_000_000_000)
	for runtime, want := range map[string]string{
		"claude":   "Held — usage limit; no reset time given. Resumes once Claude Code answers a message, or tap Send now.",
		"codex":    "Held — usage limit; no reset time given. Resumes once Codex answers a message, or tap Send now.",
		"opencode": "Held — usage limit; no reset time given. Resumes once opencode answers a message, or tap Send now.",
	} {
		st := queueStateOf(mirror.AgentState{Runtime: runtime, Status: mirror.StatusIdle, Since: 7, Observed: now.Add(-time.Hour), HostLimit: &mirror.HostLimit{At: 5}})
		if d := sendqueue.Decide(sendqueue.Head{Item: sendqueue.Item{State: sendqueue.Queued}}, st, now, time.Second); d.Send || !d.Held || d.Why != want {
			t.Errorf("%s: %+v, want held, saying %q", runtime, d, want)
		}
	}
}
