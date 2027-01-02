package mirror

// WHERE A WINDOW'S `/` MENU COMES FROM is its runtime's to say
// (RuntimeSpec.HostMenu, BuiltinMenu), never the page's: Claude Code's is its
// built-in commands and what its host found on disk; opencode's is the list
// its host read from the opencode server; a runtime that sets neither has no
// menu.
//
// 🔴 NO MENU SHOWS ANOTHER RUNTIME'S COMMANDS. A host names the runtime its
// catalog lists (Catalog.Runtime), and a catalog of another one is not used. A
// muster-mirror from before that field answers EVERY window with Claude Code's
// files and names no runtime, which is only ever Claude Code's catalog.

// MenuSpec is the runtime whose menu e's composer has: e's own, Claude Code's
// for an entry that names none, and one with no menu for a runtime this muster
// does not know.
func (e SessionView) MenuSpec() RuntimeSpec {
	if r, ok := e.Spec(); ok {
		return r
	}
	if !e.Claude && e.Runtime != "" {
		return RuntimeSpec{Name: e.Runtime}
	}
	r, _ := LookupRuntime(RuntimeClaude)
	return r
}

// HasMenu reports whether a window of r has a `/` menu at all.
func (r RuntimeSpec) HasMenu() bool { return r.HostMenu || len(r.BuiltinMenu) > 0 }

// Menu is the menu of a window of r: the catalog its host sent, when it is
// r's (fromHost), and r's built-in commands, normalised. A name the host
// defines shadows a built-in, as in Claude Code.
func (r RuntimeSpec) Menu(host Catalog) (menu Catalog, fromHost bool) {
	// Claude Code is not named on the wire (OnWire), here as for a window.
	fromHost = r.HostMenu && (host.Runtime == r.Name || host.Runtime == "" && !r.OnWire)
	if fromHost {
		menu = Catalog{Commands: append([]CatalogEntry(nil), host.Commands...), Truncated: host.Truncated}
	}
	menu.Commands = append(menu.Commands, r.BuiltinMenu...)
	return NormalizeCatalog(menu), fromHost
}
