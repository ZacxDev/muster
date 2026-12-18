package api

import (
	"context"
	"errors"
	"net/http"
	"strconv"
	"strings"

	"github.com/ZacxDev/muster/internal/plugins"
)

// THE `threads` CAPABILITY AND ITS `trusted_senders` PROPERTY, OWNER SIDE
// (docs/plugins.md "Capabilities"; internal/plugins threads.go): the create
// form's two boxes and a live plugin's Turn on / Turn off buttons. Neither
// opens a /plugin/v1 route: each changes what muster does with the plugin's
// messages (thread routing, the unrouted sweep and the mail resume for
// threads; the deployment's sender lists for trusted_senders).
//
// The `post_metrics` capability's Turn on / Turn off rides the same toggle
// (card only, no create-form box): it opens the two post-metrics routes and
// has muster schedule engagement reads of the plugin's sent posts
// (plugin_post_metrics.go).

// pluginThreadsStore is the store's threads toggle (plugins.PGStore
// SetThreadCapability). Not on plugins.Store, so the many fakes of it need
// nothing: a store without it serves no toggle (404) and draws none.
type pluginThreadsStore interface {
	SetThreadCapability(ctx context.Context, id int64, c plugins.Capability, on bool) (plugins.Plugin, bool, error)
}

func (s *Server) pluginThreads() pluginThreadsStore {
	ts, _ := s.ext.Plugins.(pluginThreadsStore)
	return ts
}

// pluginThreadToggles is each toggle's path segment, capability and words,
// as the card draws them (pluginThreadsToggleHTML). Each route is registered
// by name in registerPluginRoutes (plugins.go), never from this list.
var pluginThreadToggles = []struct {
	path  string
	cap   plugins.Capability
	words string
}{
	{"threads", plugins.CapThreads, "Threads"},
	{"trusted-senders", plugins.CapTrustedSenders, "Trusted senders"},
	{"post-metrics", plugins.CapPostMetrics, "Post metrics"},
}

// handlePluginThreadsToggle is POST /plugins/{id}/threads {on: "1" turns it
// on, anything else off}: Threads (plugins.CapThreads) for one of the owner's
// LIVE plugins (pluginThreadCapabilityToggle).
func (s *Server) handlePluginThreadsToggle(w http.ResponseWriter, r *http.Request) {
	s.pluginThreadCapabilityToggle(w, r, plugins.CapThreads, "Threads")
}

// handlePluginTrustedSendersToggle is POST /plugins/{id}/trusted-senders
// {on}: Trusted senders (plugins.CapTrustedSenders), as
// handlePluginThreadsToggle.
func (s *Server) handlePluginTrustedSendersToggle(w http.ResponseWriter, r *http.Request) {
	s.pluginThreadCapabilityToggle(w, r, plugins.CapTrustedSenders, "Trusted senders")
}

// handlePluginPostMetricsToggle is POST /plugins/{id}/post-metrics {on}:
// Post metrics (plugins.CapPostMetrics: muster schedules engagement reads of
// the plugin's sent posts, and opens its two post-metrics routes), as
// handlePluginThreadsToggle.
func (s *Server) handlePluginPostMetricsToggle(w http.ResponseWriter, r *http.Request) {
	s.pluginThreadCapabilityToggle(w, r, plugins.CapPostMetrics, "Post metrics")
}

// pluginThreadCapabilityToggle turns c on or off for one of the owner's LIVE
// plugins, keeping its token. Gated as draft-checks is — a signed-in session
// and a same-origin form (requireOperatorWrite, and admit's central origin
// check). Another owner's plugin, a revoked one or none is 404, as revoke's;
// a set the mint's rule refuses (threads without messages, trusted_senders
// without threads) is 400 saying why. Audited plugin.capability.changed
// (setCapabilityTx).
func (s *Server) pluginThreadCapabilityToggle(w http.ResponseWriter, r *http.Request, c plugins.Capability, words string) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	ts := s.pluginThreads()
	if err != nil || id <= 0 || ts == nil {
		s.renderPluginsPage(w, r, http.StatusNotFound, "", "No such plugin.")
		return
	}
	on := r.PostFormValue("on") == "1"
	_, changed, err := ts.SetThreadCapability(r.Context(), id, c, on)
	switch {
	case err == nil:
	case errors.Is(err, plugins.ErrNotFound):
		s.renderPluginsPage(w, r, http.StatusNotFound, "", "No such plugin.")
		return
	case errors.Is(err, plugins.ErrInvalid):
		s.renderPluginsPage(w, r, http.StatusBadRequest, "", strings.TrimPrefix(err.Error(), plugins.ErrInvalid.Error()+": "))
		return
	default:
		s.logger.Printf("plugins: %s %v for plugin %d: %v", c, on, id, err)
		s.renderPluginsPage(w, r, http.StatusInternalServerError, "", words+" could not be changed.")
		return
	}
	if changed {
		s.logger.Printf("plugins: plugin %d: %s turned %v by its owner", id, c, on)
	}
	http.Redirect(w, r, pluginsPath, http.StatusSeeOther)
}

// pluginThreadsToggleHTML is a live messages plugin's Threads control and, once
// it has threads, its Trusted senders control, on its /plugins card: each one
// form posting the other state. Trusted senders is drawn as a Turn off whenever
// the plugin has it, so it can always be withdrawn.
func (s *Server) pluginThreadsToggleHTML(p plugins.Plugin) string {
	if s.pluginThreads() == nil || !p.Has(plugins.CapMessages) {
		return ""
	}
	var b strings.Builder
	for _, t := range pluginThreadToggles {
		has := p.Has(t.cap)
		if t.cap == plugins.CapTrustedSenders && !has && !p.Has(plugins.CapThreads) {
			continue
		}
		on, label := "1", "Turn on "+t.words
		if has {
			on, label = "0", "Turn off "+t.words
		}
		b.WriteString(`<form method="POST" action="` + pluginsPath + `/` + strconv.FormatInt(p.ID, 10) + `/` + t.path + `" data-plugin-` + t.path + `>
<input type="hidden" name="on" value="` + on + `"><button type="submit" class="` + flowsQuietButton + `">` + label + `</button></form>`)
	}
	return b.String()
}

// pluginThreadsField is the create form's threads and trusted_senders choices
// (pluginCreateInput adds each ticked one; the mint's rule refuses
// trusted_senders without threads, and threads without messages).
const pluginThreadsField = `<label class="flex min-h-[44px] items-center gap-2 text-sm text-fg" data-testid="plugin-threads"><input type="checkbox" name="threads" value="1"> Threads: a reply on a thread one of your sessions started goes back to that session <span class="text-xs text-fg2">for agent-to-agent mail; you can change it later on the plugin's card</span></label>
<label class="flex min-h-[44px] items-center gap-2 text-sm text-fg" data-testid="plugin-trusted-senders"><input type="checkbox" name="trusted_senders" value="1"> Trusted senders: a sender this plugin verifies may be named in the server's sender lists (pull-request reviews, fleet reports) <span class="text-xs text-fg2">needs Threads; only for a plugin whose senders cannot be claimed by anyone</span></label>
`
