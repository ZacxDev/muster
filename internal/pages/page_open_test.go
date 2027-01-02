package pages

import (
	"strings"
	"testing"

	"github.com/ZacxDev/muster/internal/siteroutes"
)

// The route set a page's shell opens paths of. In the server it is derived
// from the route registration (internal/api site_routes.go); this package
// cannot load that, so its tests install a fixed set.
func init() { siteroutes.Set([]string{"agents", "attention", "pages", "s", "tasks"}) }

// TestTheShellOpensOnlyHTTPAndMustersRoutes pins the shell's open check WHOLE
// (a guard on its words would survive a rewording that changes what it
// accepts): an http(s) URL, or a /path whose first segment is in the route
// set, resolved against the shell's own origin; nothing else. The browser
// suite runs the same function over a table of addresses (pages.spec.ts,
// window.__musterPageHref). It also checks the set is the installed one, the
// script carries it, and the port's listener sends "open" to it.
func TestTheShellOpensOnlyHTTPAndMustersRoutes(t *testing.T) {
	const want = `var ROUTES=["agents","attention","pages","s","tasks"];
function pageHref(h){
 if(typeof h!=="string"||h.length>4096||/[\u0000-\u0020\u007f]/.test(h))return null;
 if(/^https?:\/\//i.test(h)){var u;try{u=new URL(h);}catch(e){return null;}return u.protocol==="http:"||u.protocol==="https:"?u.href:null;}
 if(h.charAt(0)!=="/"||h.length<2||h.charAt(1)==="/"||h.charAt(1)==="\\")return null;
 if(ROUTES.indexOf(h.slice(1).split(/[\/?#]/)[0])<0)return null;
 var v;try{v=new URL(h,location.origin);}catch(e){return null;}
 return v.origin===location.origin?v.href:null;
}
function pageOpen(h){var u=pageHref(h);if(u)window.open(u,"_blank","noopener,noreferrer");}
window.__musterPageHref=pageHref;`
	if got := pageOpenJS(); got != want {
		t.Errorf("the shell's open check changed:\n got  %s\n want %s", got, want)
	}
	shell := ShellScript("/s/T", false, false)
	if !strings.Contains(shell, want) {
		t.Error("the shell's script does not carry the open check")
	}
	if !strings.Contains(shell, `else if(m.op==="open")pageOpen(m.href);else if(m.op==="dictate"){if(fm)fm.on(m);}else if(m.op==="dirty"){window.__musterDirty=true;}else relay(m);`) {
		t.Error(`the shell's port listener does not send "open" to pageOpen`)
	}
}

// TestTheSDKSendsALinksClickToTheShell: the frame's half — a trusted click
// (or a middle click) on an http(s) or /path anchor is held back and sent as
// {op:"open"} on the private port; nothing else is.
func TestTheSDKSendsALinksClickToTheShell(t *testing.T) {
	sdk := sdkScript(Version{Title: "x", Version: 1}, "", nil)
	for _, want := range []string{
		`if(ev.isTrusted!==true||!port||ev.defaultPrevented)return;`,
		`if(ev.type==="auxclick"&&ev.button!==1)return;`,
		`var h=R(GA,a,["href"]);if(typeof h!=="string"||!/^(https?:\/\/|\/)/i.test(h))return;`,
		`ev.preventDefault();R(PM,port,[{muster:1,op:"open",href:h}]);`,
		`R(AEL,W,["click",linkOpen]);R(AEL,W,["auxclick",linkOpen]);`,
	} {
		if !strings.Contains(sdk, want) {
			t.Errorf("the SDK lacks %s", want)
		}
	}
}
