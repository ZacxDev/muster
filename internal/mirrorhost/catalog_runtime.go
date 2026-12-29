package mirrorhost

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/ZacxDev/muster/internal/mirror"
	"github.com/ZacxDev/muster/internal/opencodehost"
)

// THE `/` MENU OF A WINDOW THAT IS NOT CLAUDE CODE'S: its runtime lists its own
// commands (commandLister), and one that lists none answers an empty catalog.
// Claude Code's files (CatalogScanner) are read only for a window no other
// runtime claims.

// commandLister is a Runtime that lists the slash commands of a window ap
// shows. mirror.RuntimeSpec.HostMenu says which do (a test pins the two).
type commandLister interface {
	commands(ctx context.Context, h *hostSide, ap AgentPane) ([]mirror.CatalogEntry, error)
}

// runtimeCatalogTimeout bounds the whole read, inside muster's wait for a
// catalog (mirror's catalogTimeout, 3 s).
const runtimeCatalogTimeout = 2500 * time.Millisecond

// runtimeCatalog is the catalog of the window m names, read NOW, when a
// runtime other than Claude Code runs in it; ours is false for any other
// window. It names its runtime, which is how muster knows whose it is.
func (h *hostSide) runtimeCatalog(m mirror.Msg) (c *mirror.Catalog, ours bool, err error) {
	ctx, cancel := context.WithTimeout(h.ctx, runtimeCatalogTimeout)
	defer cancel()
	w, err := h.window(ctx, m.Session, m.Window)
	if err != nil || w.Claude != nil || w.Agent == nil {
		return nil, false, nil
	}
	c = &mirror.Catalog{Runtime: w.Agent.Runtime}
	rt, _ := runtimeNamed(w.Agent.Runtime)
	l, ok := rt.(commandLister)
	if !ok {
		return c, true, nil
	}
	if c.Commands, err = l.commands(ctx, h, *w.Agent); err != nil {
		return nil, true, err
	}
	*c = mirror.NormalizeCatalog(*c)
	return c, true, nil
}

// commands is the opencode server's list for the directory of the session ap
// shows.
func (openCodeRuntime) commands(ctx context.Context, h *hostSide, ap AgentPane) ([]mirror.CatalogEntry, error) {
	src, ok := h.openCodeSource()
	if !ok || ap.Gen == "" {
		return nil, errNoOpenCodeViewNow
	}
	cl, err := src.client()
	if err != nil {
		return nil, err
	}
	cmds, err := sessionCommands(ctx, cl, ap.Gen)
	if errors.Is(err, opencodehost.ErrUnauthorized) {
		return nil, errOpenCodeRefused
	}
	if err != nil {
		return nil, fmt.Errorf("read opencode's commands: %w", err)
	}
	out := make([]mirror.CatalogEntry, 0, len(cmds))
	for _, c := range cmds {
		out = append(out, mirror.CatalogEntry{Name: c.Name, Description: c.Description, Source: mirror.SourceRuntime, Kind: mirror.KindCommand})
	}
	return out, nil
}

// sessionCommands is the slash commands of session's own directory: what the
// menu offers and what a send runs, so the two cannot differ.
func sessionCommands(ctx context.Context, cl *opencodehost.Client, session string) ([]opencodehost.Command, error) {
	sess, err := cl.GetSession(ctx, session)
	if err != nil {
		return nil, err
	}
	return cl.Commands(ctx, sess.Location.Directory)
}
