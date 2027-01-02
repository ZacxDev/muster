package api

import (
	"context"
	"strings"
	"testing"

	"github.com/ZacxDev/muster/internal/authz"
	"github.com/ZacxDev/muster/internal/focus"
)

// TestARouteIsRefusedWhereItsHostDoesNotSend: a named session of any runtime is a
// route's target exactly when the send queue takes its window (mirrorQueueOff), and is
// refused with that rule's own reason otherwise: its host's send off, or a window its
// host is not sure of. Past it the fixture has no queue store, which is refused too.
func TestARouteIsRefusedWhereItsHostDoesNotSend(t *testing.T) {
	const noStore = "this server has no send queue"
	ws := append(ocWindows(), codexSendWindows()...)
	ws[0].ID, ws[1].ID = "@31", "@32"
	ws[len(ws)-1].AgentSession = cxOther
	fm := &fakeMirror{online: true, interactive: true, v2: &fakeMirrorV2{}, windows: ws, statusReport: true}
	s, _ := viewServer(t, fm)
	ctx := authz.WithPrincipal(context.Background(), authz.Principal{UserID: 1, Role: authz.RoleAdmin, Via: authz.ViaSession})
	for _, c := range []struct {
		name, key string
		on        bool
		want      string
	}{
		{"opencode, its host sends", "opencode:" + ws[0].AgentSession, true, noStore},
		{"opencode, its host does not", "opencode:" + ws[0].AgentSession, false, "replying to opencode from muster is not turned on"},
		{"Codex, its host sends", "codex:" + codexThread, true, noStore},
		{"Codex, its host does not", "codex:" + codexThread, false, "replying to Codex from muster is not turned on"},
		{"Codex, a window its host is not sure of", "codex:" + cxOther, true, "seems to be showing a newer conversation"},
	} {
		fm.mu.Lock()
		fm.openCodeSend, fm.codexSend = c.on, c.on
		fm.mu.Unlock()
		_, msg := s.resolveRouteTarget(ctx, focus.Subject{Kind: focus.KindMirror, Key: c.key})
		if !strings.Contains(msg, RefusedQueueUnavailable) || !strings.Contains(msg, c.want) {
			t.Errorf("%s: %s", c.name, msg)
		}
	}
}
