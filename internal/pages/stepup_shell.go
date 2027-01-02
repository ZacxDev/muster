package pages

// "CONFIRM IT'S YOU" IN THE OWNER'S VIEW (docs/pages.md "An item that starts an
// agent"). The dialog and its script are the app's own (internal/ui
// stepup_confirm.go), drawn in the SHELL: muster's realm, which nothing in the
// frame can reach. They are drawn only for a version with an item that starts
// an agent, on the owner's own view.

// StepUpChrome is the dialog's markup, and its script (window.musterStepUp),
// which runs under the shell's nonce.
type StepUpChrome struct{ Dialog, Script string }

// shellAsks reports whether v's shell draws the dialog: the owner's own view of
// a version with no html block, on its own. Framed in a session's panel
// (Embed) it does not: that frame takes no form, so the password could not be
// sent from it.
func shellAsks(v ShellView) bool {
	return v.StepUp != nil && v.Owner != nil && v.Owner.ScriptFree && !v.Embed
}

// shellFetchJS is the shell's one way of posting: a request at a time, in order,
// and done(ok, answer). A 403 that carries X-Muster-Step-Up saved nothing: the
// dialog is asked, and the SAME request sent once more when it is confirmed. A
// second refusal is the answer.
//
// While it is asked, a new version of the page waits for the owner's Reload
// (window.__musterDirty, liveJS): a reload under the dialog would drop the Save.
const shellFetchJS = `function fetchJSON(path,opts,done,asked){
 queue=queue.then(function(){return fetch(path,opts).then(function(r){
  return r.json().catch(function(){return {error:"muster answered "+r.status};}).then(function(j){
   if(r.ok)return done(true,j);
   var why=(j&&j.error)||("muster answered "+r.status),su=window.musterStepUp;
   if(!OWNER||asked||r.status!==403||!r.headers.get("X-Muster-Step-Up"))return done(false,why);
   if(!su)return done(false,"Open this page on its own to confirm it's you, then save again. Nothing was saved.");
   window.__musterDirty=true;su.stale();
   su.ask("",function(){fetchJSON(path,opts,done,true);},function(){done(false,"Not confirmed. Nothing was saved and nothing was started.");});
  });},
  function(){done(false,"muster could not be reached");});});
}`

// stepUpCSS is the dialog's look in the shell, which loads no stylesheet: its
// class names are the app's, and mean nothing here.
const stepUpCSS = `#term-confirm{box-sizing:border-box;width:calc(100% - 2rem);max-width:24rem;padding:24px 20px;border:1px solid var(--line);border-radius:16px;background:var(--s1);color:var(--fg)}
#term-confirm::backdrop{background:rgb(0 0 0/.6)}#term-confirm [hidden]{display:none!important}
#term-confirm form{display:flex;flex-direction:column;gap:16px}#term-confirm h2,#term-confirm p{margin:0}#term-confirm h2{font-size:16px}#term-confirm p{font-size:14px;color:var(--fg2)}
#term-confirm button{box-sizing:border-box;width:100%;min-height:44px;padding:8px 12px;border:1px solid var(--edge);border-radius:8px;background:var(--bg);color:var(--fg);font:inherit;font-weight:600;cursor:pointer}
#term-confirm button[aria-disabled=true]{opacity:.6;cursor:wait}#term-confirm #term-confirm-passkey,#term-confirm button.bg-accent{border-color:var(--accent);background:var(--accent);color:var(--on-accent)}
#term-confirm summary{display:flex;align-items:center;justify-content:center;min-height:44px;font-size:14px;cursor:pointer;list-style:none}#term-confirm summary svg{width:16px;height:16px}
#term-confirm details>div{display:flex;flex-direction:column;gap:12px}#term-confirm input{box-sizing:border-box;width:100%;min-height:44px;padding:8px 12px;border:1px solid var(--edge);border-radius:8px;background:var(--bg);color:var(--fg);font:inherit;font-size:16px}
#term-confirm button:focus-visible,#term-confirm input:focus-visible,#term-confirm summary:focus-visible{outline:2px solid var(--accent);outline-offset:2px}`
