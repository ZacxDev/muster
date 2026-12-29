package api

import (
	"net/http"
	"testing"

	"github.com/ZacxDev/muster/internal/mirror"
)

// TestAnOpenCodeWindowsMenuIsOpenCodesOwn: an opencode window's menu is the
// list its host read from opencode, with none of Claude Code's built-ins; a
// host that sends Claude Code's files for it (one that predates this), or
// nothing, gives an empty menu and a note that does not speak of built-ins.
func TestAnOpenCodeWindowsMenuIsOpenCodesOwn(t *testing.T) {
	list := mirror.Catalog{Runtime: "opencode", Commands: []mirror.CatalogEntry{
		{Name: "review", Description: "review changes", Source: "runtime", Kind: "command"}}}
	files := mirror.Catalog{Commands: []mirror.CatalogEntry{{Name: "handoff", Source: "user", Kind: "skill"}}}
	for _, c := range []struct {
		name   string
		cat    mirror.Catalog
		err    error
		online bool
		want   int
		note   string
	}{
		{"opencode's list", list, nil, true, 1, ""},
		{"an older host's Claude Code files", files, nil, true, 0,
			"No commands to show: this host's muster-mirror does not report its skills or commands — upgrade it."},
		{"a host that failed", mirror.Catalog{}, mirror.ErrCatalogTimeout, true, 0, "No commands to show: the host did not send its skills or commands."},
		{"an offline host", list, nil, false, 0, "No commands to show: the host is offline."},
	} {
		f := &fakeMirror{online: c.online, interactive: true, v2: &fakeMirrorV2{}, windows: ocWindows(), statusReport: true, openCodeSend: true}
		s, ts := viewServer(t, f)
		s.ext.Mirror = &catalogMirror{fakeMirror: f, cat: c.cat, err: c.err}
		code, m, body := menuOf(t, s, ts, completePath("ws", "main")+"&window=%401")
		if code != http.StatusOK || len(m.Commands) != c.want || m.Host != (c.want > 0) || m.Note != c.note {
			t.Errorf("%s: %d %s; want %d commands and the note %q", c.name, code, body, c.want, c.note)
		}
		if c.want == 1 && m.Commands[0] != list.Commands[0] {
			t.Errorf("%s: the command %+v", c.name, m.Commands[0])
		}
	}
}
