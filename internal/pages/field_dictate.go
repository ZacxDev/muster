package pages

// DICTATION INTO A PAGE'S OWN TEXT BOXES (docs/pages.md "Dictating an
// answer"; operator ask: "dictate replies inside the pages").
//
// In the OWNER's view of a version with NO html block, every text box of
// muster's built-in components — a chat's Feedback note, a form's textarea
// field, an approval's comment, a multi-line question's answer, a review's
// "What should change?" note — gets a microphone beside it. Tap it and
// speak; tap it again and the transcript is INSERTED AT THE BOX'S CARET. Nothing is ever sent by it: the owner reads,
// edits and presses the component's own Send / Approve, which takes the path
// it always took (for such a version: at once, no "Send as you?" bar).
//
// 🔴 THE FRAME NEVER RECORDS. The content document is an opaque origin with
// microphone=() (ContentPermissionsPolicy) and connect-src 'none': it can
// neither open the microphone nor post a recording. The SHELL records — with
// the one recorder every message box uses (internal/ui dictate.go: same
// codecs, limits, error words, and POST /transcribe with the owner's session,
// DictationChrome.Script) — on a hidden control of its
// own (FieldDictateMicID, a hidden box FieldDictateInputID and its note
// FieldDictateNoteID). The frame's mic only says "toggle" over the frame's
// private port; the shell clicks its hidden control, and hands back, over the
// same port, the control's state (opening, recording, busy, idle), its note
// when it ends (why nothing was transcribed), and the transcript. The SDK
// (fieldDictateFrameJS) inserts that text into the box whose mic was tapped.
//
// 🔴 ONLY WHERE NO SCRIPT BUT MUSTER'S RUNS, AND ONLY FOR THE OWNER. The shell
// draws the hidden control and its script (fieldDictateShellJS) only when
// ShellDictates holds: the owner's view (Owner), of a version the SERVER said
// holds no html block (OwnerChrome.ScriptFree), on a server with
// speech-to-text (ShellView.Dictation, set by internal/api only when
// /transcribe exists, and never for a link's viewer nor a team member). Any
// other shell has no listener for "dictate", and the frame draws a mic only
// when the shell says {op:"dictate", on:true} — so a link's viewer, a
// stranger, and the owner's view of a page with an html block (where the
// page's own script could press a mic) have no microphone at all — and the
// content document of a version with an html block carries no mic code
// either (fieldMicJS). Nothing
// about the send changes: ScriptFree, and so the one-tap send, is decided as
// before.

// The ids of the shell's hidden field-dictation control (fieldDictateHTML).
const (
	FieldDictateMicID   = "page-field-dictate-mic"
	FieldDictateInputID = "page-field-dictate-text"
	FieldDictateNoteID  = "page-field-dictate-note"
)

// The frame's mic words. Spelled once, here, and written into the SDK.
const (
	FieldMicIdleLabel = "Dictate into this box"
	FieldMicStopLabel = "Stop and insert the transcript"
	FieldMicOpening   = "Opening the microphone… tap again to cancel"
	FieldMicBusy      = "Transcribing…"
	// FieldMicRecording is the note while recording, after "● Recording m:ss".
	FieldMicRecording = " — tap the mic again to insert the text"
	// MicSendLabel is a page box's own send button while its mic records
	// (fieldDictateFrameJS's micSend): pressed, it stops the recording,
	// inserts the transcript and sends as that button would.
	MicSendLabel = "Transcribe & send"
)

// DictationChrome is the recorder the owner's shell carries for the page's
// own text boxes (internal/api sets it on a server with speech-to-text, for
// the page's owner only).
type DictationChrome struct {
	// Script is the recorder's script (internal/ui DictateScriptJS), written
	// into the shell's own nonce'd script.
	Script string
	// FieldMic is the recorder's control and note for the page's OWN text
	// boxes: ui's dictate control for FieldDictateInputID and its note
	// FieldDictateNoteID, drawn hidden in the shell and driven by the frame's
	// mics.
	//
	// 🔴 TRUSTED MARKUP AND SCRIPT, written as they are: muster's own
	// renderer's output, never a page's words.
	FieldMic string
}

// ShellMicPermissionsPolicy is the owner's shell's Permissions-Policy when it
// draws the field microphone (ShellDictates): ContentPermissionsPolicy with
// the microphone allowed to the shell's own origin ('self') — never to the
// content frame, whose opaque origin is not 'self' and whose own header says
// microphone=().
const ShellMicPermissionsPolicy = "camera=(), microphone=(self), geolocation=(), display-capture=(), usb=(), payment=()"

// ShellDictates is THE predicate: the shell drives the page's own text
// boxes' microphones only in the owner's view of a version with no html
// block, on a server whose Dictation carries the field control and the
// recorder.
func ShellDictates(v ShellView) bool {
	return v.Owner != nil && v.Owner.ScriptFree && v.Dictation != nil && v.Dictation.FieldMic != "" && v.Dictation.Script != ""
}

// fieldDictateHTML is the shell's hidden control: the recorder's mic and note
// (dc.FieldMic, internal/ui's) and the box a transcript lands in before the
// shell hands it to the frame. Never shown: the frame's mic is the face.
func fieldDictateHTML(dc *DictationChrome) string {
	return `<div hidden data-field-dictate><textarea id="` + FieldDictateInputID + `" tabindex="-1" aria-hidden="true"></textarea>` + dc.FieldMic + `</div>
`
}

// fieldDictateShellJS wires the hidden control to the frame (Shell writes it
// into its own nonce'd script, after ShellScript): window.__musterFieldMic,
// which ShellScript's port calls — attach(port) once the frame holds its
// port (telling it {on:true}), and on(m) for the frame's {op:"dictate",
// toggle:true}, the one message it takes (a click on the hidden mic, which
// starts the recording or, while it records, stops and transcribes it). The
// control's state and note go back on every change; a transcript as it lands
// in the hidden box, which is emptied at once.
func fieldDictateShellJS() string {
	return `(function(){"use strict";
var btn=document.getElementById(` + jsString(FieldDictateMicID) + `),ta=document.getElementById(` + jsString(FieldDictateInputID) + `),
note=document.getElementById(` + jsString(FieldDictateNoteID) + `),port=null;if(!btn||!ta)return;
function tell(m){if(!port)return;m.muster=1;m.op="dictate";port.postMessage(m);}
function st(){tell({state:String(btn.getAttribute("data-state")||"idle"),note:note&&!note.hidden?String(note.textContent||""):""});}
new MutationObserver(st).observe(btn,{attributes:true,attributeFilter:["data-state"]});
if(note)new MutationObserver(st).observe(note,{attributes:true,childList:true,characterData:true,subtree:true});
ta.addEventListener("input",function(){var t=ta.value.trim();ta.value="";if(t)tell({text:t});});
window.__musterFieldMic={
 attach:function(p){port=p;tell({on:true});},
 on:function(m){
  var ks=Object.keys(m);for(var i=0;i<ks.length;i++)if(["muster","op","toggle"].indexOf(ks[i])<0)return;
  if(m.toggle!==true||btn.disabled)return;
  btn.click();
 }
};
})();`
}

// fieldMicSVG is the frame's mic glyph, and fieldMicCheckSVG the ✓ it shows
// while recording (the second tap inserts).
const (
	fieldMicSVG = `<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true" data-mic-idle>` +
		`<rect x="9" y="2" width="6" height="12" rx="3"/><path d="M5 10v1a7 7 0 0 0 14 0v-1"/><path d="M12 18v4"/></svg>`
	fieldMicCheckSVG = `<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2.5" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true" data-mic-check>` +
		`<path d="M5 12.5l4.5 4.5L19 7.5"/></svg>`
)

// fieldDictateCSS is the frame's mic row: a 44px square under its box, the
// note beside it.
const fieldDictateCSS = `.mp-dictate{display:flex;align-items:center;gap:8px;flex-wrap:wrap}
.mp-dictate .mp-mic{flex:none;display:inline-flex;align-items:center;justify-content:center;min-width:44px;min-height:44px;padding:0;border-radius:10px;
border:1px solid var(--edge);background:var(--s2);color:var(--fg2);align-self:center}
.mp-dictate .mp-mic svg{width:20px;height:20px}.mp-dictate .mp-mic [data-mic-check]{display:none}
.mp-dictate .mp-mic[data-state=recording]{border-color:var(--accent);color:var(--fg)}
.mp-dictate .mp-mic[data-state=recording] [data-mic-idle]{display:none}.mp-dictate .mp-mic[data-state=recording] [data-mic-check]{display:block}
.mp-dictate .mp-mic[data-state=busy],.mp-dictate .mp-mic[data-state=opening]{opacity:.6}
.mp-mic-note{font-size:13px;color:var(--fg2);overflow-wrap:anywhere}.mp-mic-note:empty{display:none}`

// fieldDictateFrameJS is the SDK's half (inside sdkScript's closure: port, D,
// R, PM, AEL, shown). Nothing is drawn until the shell says {on:true}; then
// every textarea of a built-in component gets a mic row after it (mics, run
// again once the blocks are in the page). One box records at a time: the
// other mics are disabled until it is idle again; a second tap stops it (or,
// while the microphone is still opening, cancels it). A tap is taken only when it
// is the person's own (isTrusted). The mic's press never takes the focus from
// the box, so its caret is where the transcript goes.
//
// TRANSCRIBE & SEND (docs/pages.md "Dictating an answer"). A box whose form
// has ONE send button of its own (micSub: sendRow's, or a chat note's Send —
// never an approval's Approve / Decline, nor a review's whole-review Save)
// relabels that button MicSendLabel while its mic records, and gives its
// own words back (a page's submit_label included) when the recording ends any
// other way. A send through that button while it records — its click, an
// Enter or Ctrl+Enter that presses it: anything the SDK's submit path takes —
// is held (micSend, called by that path before it reads the form): the button
// is disabled, the shell is told the same {toggle:true} as the mic's second
// tap, the transcript goes AFTER what the box already holds (as the message
// boxes' ↑ puts it: docs/dictation.md), and when the mic is idle again the
// form is sent through the same button (requestSubmit, so the same checks
// and the same payload) — ONLY if a transcript was inserted. No transcript (nothing heard, a failure, another
// mic taking the recorder): nothing is sent, the label comes back, and the
// mic's note says why. The mic's own second tap still only inserts.
func fieldDictateFrameJS() string {
	return `
// FIELD DICTATION (field_dictate.go): the owner's microphone on each text box.
var dOn=false,dCur=null,MICS=` + jsString(fieldMicSVG+fieldMicCheckSVG) + `,SENDL=` + jsString(MicSendLabel) + `;
function mics(){
 if(!dOn||!shown)return;
 var l=D.querySelectorAll("section[data-muster-component] textarea");
 for(var i=0;i<l.length;i++){var ta=l[i];if(!ta.id||ta.hasAttribute("data-muster-mic-on"))continue;ta.setAttribute("data-muster-mic-on","");
  var row=D.createElement("div");row.className="mp-dictate";
  var b=D.createElement("button");b.type="button";b.className="mp-mic";b.setAttribute("data-muster-mic",ta.id);b.title="Dictate";b.innerHTML=MICS;
  var n=D.createElement("span");n.className="mp-mic-note";n.setAttribute("role","status");n.setAttribute("aria-live","polite");n.setAttribute("data-muster-mic-note","");
  row.appendChild(b);row.appendChild(n);ta.parentNode.insertBefore(row,ta.nextSibling);micState({b:b,n:n},"idle","");
 }
}
function micState(c,s,note){
 c.b.setAttribute("data-state",s);c.b.setAttribute("aria-pressed",s==="recording"?"true":"false");
 c.b.setAttribute("aria-label",s==="recording"?` + jsString(FieldMicStopLabel) + `:s==="busy"?` + jsString(FieldMicBusy) + `:s==="opening"?` + jsString(FieldMicOpening) + `:` + jsString(FieldMicIdleLabel) + `);
 c.n.textContent=note||"";
}
function micLock(on){var l=D.querySelectorAll("[data-muster-mic]");for(var i=0;i<l.length;i++)if(!dCur||l[i]!==dCur.b)l[i].disabled=on;}
function micClock(s){s=Math.max(0,Math.floor(s));return Math.floor(s/60)+":"+(s%60<10?"0":"")+(s%60);}
function micTick(){if(dCur&&dCur.t0)dCur.n.textContent="● Recording "+micClock((Date.now()-dCur.t0)/1000)+` + jsString(FieldMicRecording) + `;}
function micInsert(ta,text){
 var v=ta.value,a=ta.selectionStart,b=ta.selectionEnd;if(typeof a!=="number"||typeof b!=="number"){a=b=v.length;}
 var before=v.slice(0,a),after=v.slice(b);
 if(before&&!/\s$/.test(before))text=" "+text;if(after&&!/^\s/.test(after))text=text+" ";
 var max=Number(ta.getAttribute("maxlength"))||0;if(max&&before.length+text.length+after.length>max)text=text.slice(0,Math.max(0,max-before.length-after.length));
 ta.value=before+text+after;var at=before.length+text.length;
 try{ta.focus({preventScroll:true});}catch(e){}try{ta.setSelectionRange(at,at);}catch(e){}
 ta.dispatchEvent(new Event("input",{bubbles:true}));
}
// micSub is the one send button of ta's own form (sendRow's, a chat note's
// Send), null where there is none of its own (an approval's two decisions).
function micSub(ta){var f=ta.closest?ta.closest("form[data-muster-form]"):null;return f?f.querySelector('.mp-send button[type="submit"]'):null;}
// micLabel relabels c's send button (on) or gives it its own words back.
function micLabel(c,on){
 var s=c.sub;if(!s)return;
 if(on){if(!s.hasAttribute("data-muster-mic-send")){c.lbl=s.textContent;s.textContent=SENDL;s.setAttribute("data-muster-mic-send","");}return;}
 if(s.hasAttribute("data-muster-mic-send")){s.textContent=c.lbl;s.removeAttribute("data-muster-mic-send");}
}
// micToggle is the frame's one message to the shell's recorder (the mic's
// tap and micSend both): start, or stop and transcribe.
function micToggle(){R(PM,port,[{muster:1,op:"dictate",toggle:true}]);}
// micSend takes a send through the recording box's relabeled button (the
// SDK's submit path asks first): stop, transcribe, and send at idle. True
// when it took it (the path then sends nothing now).
function micSend(sub){
 var c=dCur;if(!c||!sub||sub!==c.sub||!sub.hasAttribute("data-muster-mic-send"))return false;
 if(!c.go){c.go=true;sub.disabled=true;micToggle();}
 return true;
}
function dictate(d){
 if(d.on===true){dOn=true;mics();return;}
 var c=dCur;if(!c)return;
 if(typeof d.text==="string"&&d.text){if(c.ta.isConnected){if(c.go){var n=c.ta.value.length;try{c.ta.setSelectionRange(n,n);}catch(e){}}micInsert(c.ta,d.text.slice(0,8000));c.got=true;}return;}
 if(typeof d.state!=="string")return;
 if(d.state==="idle"){dCur=null;if(c.tick)clearInterval(c.tick);micState(c,"idle",typeof d.note==="string"?d.note.slice(0,400):"");c.b.disabled=false;micLock(false);
  micLabel(c,false);if(c.go&&c.sub){c.sub.disabled=false;var f=c.got&&c.sub.closest?c.sub.closest("form"):null;if(f)f.requestSubmit(c.sub);}return;}
 if(d.state==="recording"){if(!c.t0){c.t0=Date.now();c.tick=setInterval(micTick,250);}micState(c,"recording","");c.b.disabled=false;micTick();micLabel(c,true);return;}
 if(d.state==="busy"||d.state==="opening"){if(c.tick){clearInterval(c.tick);c.tick=0;}micState(c,d.state,d.state==="busy"?` + jsString(FieldMicBusy) + `:"");c.b.disabled=d.state==="busy";if(!c.go)micLabel(c,false);}
}
R(AEL,D,["mousedown",function(ev){var t=R(gTarget,ev,[]);if(t&&t.closest&&t.closest("[data-muster-mic]"))ev.preventDefault();}]);
R(AEL,D,["click",function(ev){
 var t=R(gTarget,ev,[]),b=t&&t.closest?t.closest("[data-muster-mic]"):null;if(!b)return;
 ev.preventDefault();if(ev.isTrusted!==true||!port||!dOn||b.disabled)return;
 if(dCur&&dCur.b!==b)return;
 if(!dCur){var ta=D.getElementById(b.getAttribute("data-muster-mic"));if(!ta)return;
  dCur={b:b,ta:ta,n:b.parentNode.querySelector("[data-muster-mic-note]"),sub:micSub(ta)};micLock(true);micState(dCur,"opening","");}
 else{var cs=b.getAttribute("data-state");if(cs!=="recording"&&cs!=="opening")return;}
 micToggle();
}]);
`
}

// fieldMicJS is the SDK's field-microphone code for version v: the whole of
// fieldDictateFrameJS on a version with no html block, and on one with an
// html block only an inert dictate() and a micSend() that takes nothing (no
// mic is ever drawn there).
func fieldMicJS(v Version) string {
	if HasHTML(v.Blocks) {
		return "function mics(){}function dictate(){}function micSend(){return false;}"
	}
	return fieldDictateFrameJS()
}
