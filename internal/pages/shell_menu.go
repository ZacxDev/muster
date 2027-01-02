package pages

import (
	"html"
	"strings"
)

// THE OWNER'S MENU BUTTON (OwnerChrome.MenuSrc): the hamburger every other
// signed-in screen has, first in the owner's header, opening the app's real
// sidebar over the page.
//
// The shell draws no sidebar of its own: its policy takes one nonce'd script,
// no stylesheet and no htmx, and stays that way (ShellCSP: frame-src 'self' is
// all this needs). The first tap loads the sidebar's own document
// (internal/ui nav_frame.go) in a frame over the whole window; from then on a
// tap only opens it again.
//
//   - THE FRAME'S OWN STATE IS THE STATE. The sidebar is open exactly while
//     its #sidebar-root says data-open="true": the shell watches that, so each
//     of the app's ways of closing it (✕, the backdrop, Escape, a swipe)
//     closes the layer, with no list of them here.
//   - 🔴 NO MESSAGE PASSES between the two. They share an origin and the shell
//     reads the frame directly; the page's frame is another origin and can
//     read neither, and neither listens to it for this.
//   - WHILE IT IS OPEN everything else in the shell is inert, the page's frame
//     included; the header stays (popOpen reads the button's aria-expanded).
//     Focus goes to the sidebar's panel (Tab then reaches its first control;
//     no ring is drawn on a control nobody chose) and comes back to the button.
//   - 🔴 IT NEVER LEAVES A BLANK LAYER. The frame is invisible, and the page
//     usable, until the sidebar in it is open. One that cannot load (signed
//     out, offline, menuWaitMs passed) is removed, and a toast says so. A
//     later load of the frame that is some other page takes the top window
//     there.
//   - 🔴 A SEND WAITING FOR THE OWNER ("Send as you?") may be under the layer:
//     closing it starts that bar's quiet window again (__musterGuard), so the
//     tap that closed the menu cannot be followed onto Send.
//
// 🔴 ONLY IN THE OWNER'S FULL VIEW: never a link's shell (no Owner), nor the
// view framed in a session's panel (Embed), which has a sidebar beside it.
// Neither carries the button, this script or the route's address.

// menuWaitMs is how long the sidebar may take to load before the shell gives
// up on it.
const menuWaitMs = "15000"

// menuIcon is the app's hamburger (internal/ui navOpenButton).
const menuIcon = `<svg viewBox="0 0 20 20" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" aria-hidden="true"><path d="M3 5h14M3 10h14M3 15h14"/></svg>`

// menuCSS: a 30px box whose ::after takes taps over 44px, as the header's
// other buttons; on a phone the logo and the session button's name give their
// room to the title (the sidebar carries the brand; the button keeps its icon,
// and its name for a screen reader). The frame's color-scheme is its document's: where the
// two differ a browser paints an opaque ground behind a transparent frame.
const menuCSS = `header .mn{position:relative;box-sizing:border-box;align-self:flex-start;flex:none;display:flex;align-items:center;justify-content:center;width:36px;height:30px;margin:5px 0 0 -6px;padding:0;
border:0;border-radius:8px;background:transparent;color:var(--fg2);cursor:pointer}header .mn svg{width:20px;height:20px}
header .mn::after{content:"";position:absolute;left:-6px;right:-2px;bottom:-5px;height:44px}
header .mn:hover,header .mn:focus-visible{color:var(--fg);background:var(--s2)}header .mn:focus-visible{outline:2px solid var(--accent);outline-offset:-2px}
header .mn[aria-busy=true]{opacity:.5}
@media (max-width:480px){header .mn~img,header .mn~.sess .sl{display:none}header .mn~.sess{width:36px;padding:0;justify-content:center}header .mn~.sess::after{left:-5px;right:-5px}}
iframe[data-page-menu-frame]{z-index:8;visibility:hidden;color-scheme:dark}iframe[data-page-menu-frame][data-shown]{visibility:visible}`

// menuDrawn is whether v's header has the menu button.
func menuDrawn(v ShellView) bool { return v.Owner != nil && !v.Embed && v.Owner.MenuSrc != "" }

// menuButton is the button.
func menuButton(src string) string {
	return `<button type="button" class="mn" data-page-menu data-src="` + html.EscapeString(src) + `" aria-label="Open menu" title="Menu" aria-expanded="false">` + menuIcon + `</button>`
}

// menuScript is the button's behaviour (the file's comment).
var menuScript = strings.ReplaceAll(`(function(){"use strict";
var btn=document.querySelector("[data-page-menu]");if(!btn)return;
var SRC=btn.getAttribute("data-src"),f=null,seen=null,open=false,poll=0,giveUp=0,gone=0;
function doc(){try{return f.contentDocument;}catch(e){return null;}}
function part(id){var d=f&&doc();return d?d.getElementById(id):null;}
function isOpen(){var r=part("sidebar-root");return !!r&&r.getAttribute("data-open")==="true";}
function rest(off){Array.prototype.forEach.call(document.body.children,function(el){
 if(el===f)return;
 if(off&&!el.inert){el.inert=true;el.setAttribute("data-menu-inert","");}
 if(!off&&el.hasAttribute("data-menu-inert")){el.inert=false;el.removeAttribute("data-menu-inert");}
});}
// The panel takes focus only once the panel is drawn (it slides in from
// visibility:hidden), so ask again until it does or something else has it.
function focusIn(n){
 var d=doc(),x=part("sidebar");if(!open||!x)return;
 if(d.activeElement&&d.activeElement!==d.body)return;
 x.tabIndex=-1;x.style.outline="none";
 f.contentWindow.focus();x.focus();
 if(d.activeElement!==x&&n>0)requestAnimationFrame(function(){focusIn(n-1);});
}
function show(){
 if(open)return;open=true;clearTimeout(gone);
 btn.setAttribute("aria-expanded","true");
 if(window.__musterHeader)window.__musterHeader(true);
 f.inert=false;f.removeAttribute("aria-hidden");f.setAttribute("data-shown","");rest(true);focusIn(60);
}
function hide(){
 if(!open)return;open=false;
 btn.setAttribute("aria-expanded","false");rest(false);
 if(window.__musterGuard)window.__musterGuard();
 var d=doc();if(d&&d.activeElement&&d.activeElement.blur)d.activeElement.blur();
 f.inert=true;f.setAttribute("aria-hidden","true");btn.focus();
 // Drawn until the panel has slid out.
 gone=setTimeout(function(){if(f)f.removeAttribute("data-shown");},250);
}
function sync(){if(isOpen())show();else hide();}
function settled(){clearInterval(poll);clearTimeout(giveUp);btn.removeAttribute("aria-busy");}
function fail(){
 settled();clearTimeout(gone);rest(false);
 if(f)f.remove();f=seen=null;open=false;btn.setAttribute("aria-expanded","false");btn.focus();
 if(window.__musterToast)window.__musterToast("The menu could not be opened. Reload this page and try again.");
}
// ready: the frame holds the sidebar this shell is watching (seen).
function ready(){return !!seen&&part("sidebar-root")===seen;}
function begin(){
 if(ready()||!isOpen())return;
 settled();seen=part("sidebar-root");
 new MutationObserver(sync).observe(seen,{attributes:true,attributeFilter:["data-open"]});
 sync();
}
function expect(){settled();btn.setAttribute("aria-busy","true");poll=setInterval(begin,50);giveUp=setTimeout(fail,MENU_WAIT);}
function load(){
 f=document.createElement("iframe");
 f.setAttribute("data-page-menu-frame","");f.setAttribute("title","Menu");f.setAttribute("aria-hidden","true");f.inert=true;
 expect();
 f.addEventListener("load",function(){
  if(!f)return;
  if(ready())return;
  if(part("sidebar-root")){expect();return;}
  var at="";try{at=f.contentWindow.location.href;}catch(e){}
  if(seen&&at&&at!=="about:blank"){location.assign(at);return;}
  fail();
 });
 f.src=SRC;document.body.appendChild(f);
}
btn.addEventListener("click",function(){
 if(window.__musterPopsClose)window.__musterPopsClose();
 if(!f)load();else if(ready()){var b=part("sidebar-open");if(b)b.click();else fail();}
});
document.addEventListener("keydown",function(e){
 if(e.key!=="Escape"||!open)return;
 e.preventDefault();var x=part("sidebar-close");if(x)x.click();else fail();
});
})();`, "MENU_WAIT", menuWaitMs)
