(function(){"use strict";
var R=Reflect.apply,W=window,D=document,PARENT=W.parent,gd=function(p,k){var x=p&&Object.getOwnPropertyDescriptor(p,k);return x&&x.get;},
 PM=MessagePort.prototype.postMessage,RAF=W.requestAnimationFrame,AEL=EventTarget.prototype.addEventListener,SIP=Event.prototype.stopImmediatePropagation,
 DE=EventTarget.prototype.dispatchEvent,EV=W.Event,P=W.Promise,ST=W.setTimeout,BL=W.Blob,COU=URL.createObjectURL,
 PT=P.prototype.then,BT=BL.prototype.text,BAB=BL.prototype.arrayBuffer,FRD=W.FileReader,FRU=FRD&&FRD.prototype.readAsDataURL,
 QSA=Document.prototype.querySelectorAll,CLO=Element.prototype.closest,SA=Element.prototype.setAttribute,RA=Element.prototype.removeAttribute,GA=Element.prototype.getAttribute,ML=HTMLMediaElement.prototype.load,
 gTag=gd(Element.prototype,"tagName"),gPar=gd(Node.prototype,"parentNode"),
 gSrc=gd(MessageEvent.prototype,"source"),gData=gd(MessageEvent.prototype,"data"),gPorts=gd(MessageEvent.prototype,"ports"),
 gTarget=gd(Event.prototype,"target"),gFocus=gd(Document.prototype,"activeElement"),gTop=gd(Element.prototype,"scrollTop"),gRS=gd(Document.prototype,"readyState"),
 SE=D.scrollingElement||D.documentElement,
 BLOCKS="\u003csection class=\"mp-block mp-chat\" data-muster-component=\"ana\" data-muster-kind=\"chat\" data-muster-decisions=\"approve feedback dont_reply\" aria-label=\"Conversation\"\u003e\u003col class=\"mp-chat-log\" role=\"list\"\u003e\u003cli class=\"mp-chat-msg mp-chat-them\" data-muster-message=\"0\" data-muster-from=\"them\"\u003e\u003cdiv class=\"mp-chat-bubble\" dir=\"auto\"\u003e\u003cspan class=\"mp-sr\"\u003eThey wrote: \u003c/span\u003e\u003cp class=\"mp-chat-text\"\u003ehola\u003c/p\u003e\u003c/div\u003e\u003c/li\u003e\u003cli class=\"mp-chat-msg mp-chat-us mp-chat-draft\" data-muster-draft\u003e\u003cdiv class=\"mp-chat-bubble\" dir=\"auto\"\u003e\u003cspan class=\"mp-chat-tag\"\u003eDraft reply\u003c/span\u003e\u003cp class=\"mp-chat-text\"\u003ehola Ana\u003c/p\u003e\u003c/div\u003e\u003c/li\u003e\u003c/ol\u003e\u003cform data-muster-form class=\"mp-chat-decide\"\u003e\u003cdiv class=\"mp-buttons\" role=\"group\" aria-label=\"Decide\"\u003e\u003cbutton type=\"submit\" name=\"decision\" value=\"approve\"\u003eApprove\u003c/button\u003e\u003cbutton type=\"button\" class=\"mp-secondary\" data-muster-chat-feedback aria-expanded=\"false\" aria-controls=\"ana-f\"\u003eFeedback\u003c/button\u003e\u003cbutton type=\"submit\" class=\"mp-secondary\" name=\"decision\" value=\"dont_reply\"\u003eDon\u0026#39;t reply\u003c/button\u003e\u003c/div\u003e\u003cdiv class=\"mp-chat-feedback\" id=\"ana-f\" hidden\u003e\u003clabel for=\"ana-t\"\u003eYour feedback or question\u003c/label\u003e\u003ctextarea id=\"ana-t\" name=\"feedback\" rows=\"3\" maxlength=\"2000\"\u003e\u003c/textarea\u003e\u003cdiv class=\"mp-send\"\u003e\u003cbutton type=\"submit\" name=\"decision\" value=\"feedback\" aria-keyshortcuts=\"Control+Enter Meta+Enter\"\u003eSend feedback\u003c/button\u003e\u003cspan class=\"mp-kbd\" aria-hidden=\"true\" data-muster-keys\u003eCtrl+Enter\u003c/span\u003e\u003c/div\u003e\u003c/div\u003e\u003cp class=\"mp-status\" role=\"status\" data-muster-status\u003e\u003c/p\u003e\u003cbutton type=\"button\" class=\"mp-secondary\" data-muster-change hidden\u003eChange\u003c/button\u003e\u003c/form\u003e\u003c/section\u003e\n\u003csection class=\"mp-block mp-form\" data-muster-component=\"notes\" data-muster-kind=\"form\"\u003e\u003cform data-muster-form\u003e\u003cfieldset\u003e\u003cdiv class=\"mp-field\"\u003e\u003clabel for=\"notes-why\"\u003eWhy\u003c/label\u003e\u003ctextarea id=\"notes-why\" name=\"why\" data-muster-field=\"textarea\" rows=\"4\" maxlength=\"8000\"\u003e\u003c/textarea\u003e\u003c/div\u003e\u003c/fieldset\u003e\u003cdiv class=\"mp-send\"\u003e\u003cbutton type=\"submit\" aria-keyshortcuts=\"Control+Enter Meta+Enter\"\u003eSend\u003c/button\u003e\u003cspan class=\"mp-kbd\" aria-hidden=\"true\" data-muster-keys\u003eCtrl+Enter\u003c/span\u003e\u003c/div\u003e\u003cp class=\"mp-status\" role=\"status\" data-muster-status\u003e\u003c/p\u003e\u003c/form\u003e\u003c/section\u003e\n\u003csection class=\"mp-block mp-question\" data-muster-component=\"q1\" data-muster-kind=\"question\"\u003e\u003cform data-muster-form\u003e\u003clabel for=\"q1-a\"\u003eAnything else?\u003c/label\u003e\u003ctextarea id=\"q1-a\" name=\"answer\" rows=\"5\" maxlength=\"4000\"\u003e\u003c/textarea\u003e\u003cdiv class=\"mp-send\"\u003e\u003cbutton type=\"submit\" aria-keyshortcuts=\"Control+Enter Meta+Enter\"\u003eAnswer\u003c/button\u003e\u003cspan class=\"mp-kbd\" aria-hidden=\"true\" data-muster-keys\u003eCtrl+Enter\u003c/span\u003e\u003c/div\u003e\u003cp class=\"mp-status\" role=\"status\" data-muster-status\u003e\u003c/p\u003e\u003c/form\u003e\u003c/section\u003e\n\u003csection class=\"mp-block mp-approval\" data-muster-component=\"ship\" data-muster-kind=\"approval\"\u003e\u003cform data-muster-form\u003e\u003cp class=\"mp-label\"\u003eShip it?\u003c/p\u003e\u003clabel for=\"ship-c\"\u003eComment (optional)\u003c/label\u003e\u003ctextarea id=\"ship-c\" name=\"comment\" rows=\"3\" maxlength=\"4000\"\u003e\u003c/textarea\u003e\u003cdiv class=\"mp-buttons\"\u003e\u003cbutton type=\"submit\" name=\"decision\" value=\"approve\"\u003eApprove\u003c/button\u003e\u003cbutton type=\"submit\" name=\"decision\" value=\"decline\" class=\"mp-secondary\"\u003eDecline\u003c/button\u003e\u003c/div\u003e\u003cp class=\"mp-status\" role=\"status\" data-muster-status\u003e\u003c/p\u003e\u003cbutton type=\"button\" class=\"mp-secondary\" data-muster-change hidden\u003eChange\u003c/button\u003e\u003c/form\u003e\u003c/section\u003e\n",ASSETS=[],TYPES={},SIZES={},PH="data:image/gif;base64,R0lGODlhAQABAIAAAAAAAP///yH5BAEAAAAALAAAAAABAAEAAAIBRAA7#muster-asset-",urls=Object.create(null),
 blobs=Object.create(null),texts=Object.create(null),datas=Object.create(null),streamed=Object.create(null),settled=Object.create(null),waits=Object.create(null),loading=false,port=null,shown=false,waitedDCL=false,queued=false,seq=0,waiting=Object.create(null),tries=0;
// onBack is what the shell's "back" closes (a gallery's open viewer), null
// when nothing is open: the shell pops the history entry viewer(true) pushed.
var onBack=null;
// LIVE DATA (live.go): the page's keyed data, as the shell's live stream
// delivers it ("data" on the port), and the page's subscriptions to it.
// scrollY: where the shell asks the page to be once it is shown (a reload
// for a new version keeps the reader's place). dirty: the reader has typed
// into the page, so a new version waits for their Reload.
var DATA=Object.create(null),SUBS=Object.create(null),scrollY=-1,dirty=false;
function dataIn(k,v){
 if(v===null||v===undefined)delete DATA[k];else DATA[k]=v;
 var l=(SUBS[k]||[]).concat(SUBS["*"]||[]);
 for(var i=0;i<l.length;i++){try{l[i](DATA[k]===undefined?null:DATA[k],k);}catch(e){(function(x){R(ST,W,[function(){throw x;},0]);})(e);}}
}
function scrollToY(){if(scrollY>=0&&shown){try{SE.scrollTop=scrollY;}catch(e){}scrollY=-1;}}
// swKey: the shell has a page switcher, so Ctrl+K (⌘K) is handed on to it.
var swKey=false;
function later(){R(ST,W,[show,0]);}
// RENDER FIRST, FILL IN (asset.go). The page goes in at once, each asset:<id>
// in its markup a placeholder (PH+id: a 1x1 transparent image, drawn as a
// box by data-muster-asset, contentCSS); load asks the shell for each asset
// the version refers to (the frame has no network: the shell fetches it) and,
// as each Blob arrives, fill puts a blob: URL of it in every src or poster
// still holding its placeholder. One that fails keeps the placeholder,
// marked failed. A page's own script reading one before it arrives sees the
// placeholder; the element's own load (or loadedmetadata) follows the swap.
function ph(a){return PH+a;}
function els(a){return R(QSA,D,['[src="'+ph(a)+'"],[poster="'+ph(a)+'"]']);}
function mark(a,state){var l=els(a);for(var i=0;i<l.length;i++)R(SA,l[i],["data-muster-asset",state]);}
function fill(a){
 var u=urls[a],l=els(a);if(!u)return;
 for(var i=0;i<l.length;i++){var e=l[i],t=R(gTag,e,[]);
  if(R(GA,e,["poster"])===ph(a))R(SA,e,["poster",u]);
  if(R(GA,e,["src"])===ph(a))R(SA,e,["src",u]);
  R(RA,e,["data-muster-asset"]);
  if(t==="SOURCE"){var p=R(gPar,e,[]);if(p instanceof HTMLMediaElement)R(ML,p,[]);}}
}
// AN ASSET THE PAGE'S CODE USES (asset.go, docs/pages.md "Assets"). The
// frame has no network, so nothing here loads by URL from muster: each asset
// comes from the shell as a Blob, and
//  - a script element whose src is asset:<id> (a JavaScript asset) becomes
//    an INLINE script of its text, and a stylesheet link whose href is
//    asset:<id> (a CSS asset) a style element of its text, each in its
//    place, so they run in
//    document order with the page's own (the content policy's
//    'unsafe-inline', which a page's script has anyway: no source is added);
//  - a font asset the page's styles name (url(asset:<id>)) becomes a data:
//    URL (font-src data:);
//  - show() waits for those (the scripts and stylesheets the page's markup
//    names, and every font) before the page goes in; images and video fill
//    in after, as before;
//  - muster.asset(id) is {url, type, size} (a blob: URL, or a stream's),
//    and muster.assetBytes(id) its bytes as an ArrayBuffer (a model, a
//    WebAssembly module, JSON).
//  - a video or audio asset is asked for as a STREAM: the shell answers a
//    stream's URL when the frame may play one (page_asset_stream.go), and
//    the Blob otherwise; a stream that will not play is fetched whole.
function kind(a){var t=TYPES[a]||"";return t==="text/javascript"?"script":t==="text/css"?"style":t.indexOf("font/")===0?"font":t.indexOf("video/")===0||t.indexOf("audio/")===0?"media":"";}
function code(a){var k=kind(a);return k==="font"||(k==="script"||k==="style")&&BLOCKS.indexOf("asset:"+a)>=0;}
function ready(){for(var i=0;i<ASSETS.length;i++)if(code(ASSETS[i])&&!settled[ASSETS[i]])return false;return true;}
function settle(a){
 settled[a]=true;var w=waits[a]||[];delete waits[a];for(var i=0;i<w.length;i++)w[i]();
 if(!shown){if(ready())later();return;}
 if(urls[a])fill(a);else mark(a,"failed");
}
function got(a,x,done){
 if(x instanceof BL){
  blobs[a]=x;try{urls[a]=R(COU,URL,[x]);}catch(e){}
  var k=kind(a);
  if(k==="script"||k==="style"){R(PT,R(BT,x,[]),[function(t){texts[a]=t;done();},done]);return;}
  if(k==="font"&&FRD){var fr=new FRD();fr.onload=function(){datas[a]=String(fr.result);done();};fr.onerror=done;R(FRU,fr,[x]);return;}
 }else if(x&&typeof x.stream==="string"){urls[a]=x.stream;streamed[a]=true;}
 done();
}
function load(){
 if(loading)return;loading=true;
 ASSETS.forEach(function(a){send("asset",a,kind(a)==="media",function(ok,x){
  if(ok)got(a,x,function(){settle(a);});else settle(a);
 });});
}
// whole is a streamed asset fetched whole after its stream would not play:
// every element still playing the stream's URL is given the Blob's.
function whole(a){
 if(!streamed[a])return;streamed[a]=false;var old=urls[a];
 send("asset",a,false,function(ok,x){
  if(!(ok&&x instanceof BL)){delete urls[a];mark(a,"failed");return;}
  blobs[a]=x;try{urls[a]=R(COU,URL,[x]);}catch(e){return;}
  var l=R(QSA,D,['[src="'+old+'"]']);
  for(var i=0;i<l.length;i++){var e=l[i];R(SA,e,["src",urls[a]]);
   if(R(gTag,e,[])==="SOURCE"){var p=R(gPar,e,[]);if(p instanceof HTMLMediaElement)R(ML,p,[]);}}
 });
}
R(AEL,D,["error",function(ev){
 var e=R(gTarget,ev,[]);if(!(e instanceof HTMLMediaElement||e instanceof HTMLSourceElement))return;
 var src=R(GA,e,["src"]);for(var a in streamed)if(streamed[a]&&urls[a]===src){whole(a);return;}
},true]);
// aid is an asset's id as the page's script names it: asset:<id> (which the
// markup swap made PH+id before the script ran), or the bare id. Only an
// asset the version refers to as asset:<id> is one of its assets.
function aid(x){x=String(x);if(x.indexOf(PH)===0)x=x.slice(PH.length);return x.replace(/^asset:/,"");}
function when(a,cb){if(settled[a])cb();else(waits[a]=waits[a]||[]).push(cb);}
// cssText is a stylesheet asset's text with each asset:<id> it names as the
// asset's address: a font's data: URL, anything else's blob: URL.
function cssText(t){ASSETS.forEach(function(b){var u=datas[b]||(streamed[b]?"":urls[b]);if(u)t=t.split("asset:"+b).join(u);});return t;}
// inline puts each script and stylesheet asset of fragment f in its place,
// as an inline script or style element of its text.
function inline(f){
 ASSETS.forEach(function(a){
  var k=kind(a);if(k!=="script"&&k!=="style")return;
  var l=f.querySelectorAll(k==="script"?'script[src="'+ph(a)+'"]':'link[href="'+ph(a)+'"]');
  for(var i=0;i<l.length;i++){var o=l[i],n;
   if(typeof texts[a]!=="string"){R(SA,o,["data-muster-asset","failed"]);if(k==="script")R(RA,o,["src"]);continue;}
   if(k==="script"){n=D.createElement("script");
    for(var j=0;j<o.attributes.length;j++){var at=o.attributes[j].name;if(at!=="src"&&at!=="async"&&at!=="defer"&&at!=="integrity")n.setAttribute(at,o.attributes[j].value);}
    n.text=texts[a]+"\n//# sourceURL=asset-"+a+".js";}
   else{n=D.createElement("style");if(o.hasAttribute("media"))n.setAttribute("media",o.getAttribute("media"));n.textContent=cssText(texts[a]);}
   o.parentNode.replaceChild(n,o);}
 });
}
function show(){
 if(shown)return;var m=D.querySelector("main.mp");
 if(!m||R(gRS,D,[])==="loading"){if(!waitedDCL){waitedDCL=true;R(AEL,D,["DOMContentLoaded",later]);}return;}
 if(port&&!ready())return;
 ASSETS.forEach(function(a){BLOCKS=BLOCKS.split("asset:"+a).join(datas[a]||ph(a));});
 shown=true;var r=D.createRange();r.selectNodeContents(m);var fr=r.createContextualFragment(BLOCKS);inline(fr);m.appendChild(fr);
 ASSETS.forEach(function(a){if(kind(a)==="script"||kind(a)==="style"||datas[a])return;if(urls[a])fill(a);else if(settled[a])mark(a,"failed");else mark(a,"loading");});
 gal();rev();chat();large();toc();keyHints();mics();
 R(DE,D,[new EV("DOMContentLoaded",{bubbles:true})]);
 if(R(gRS,D,[])==="complete")R(DE,W,[new EV("load")]);
 scrollToY();
}
function report(){queued=false;if(port)R(PM,port,[{muster:1,op:"scroll",y:R(gTop,SE,[])}]);}
function answer(ev){
 var d=R(gData,ev,[]);if(!d||d.muster!==1)return;
 if(d.op==="back"&&d.id===undefined){var b=onBack;onBack=null;if(b)b();return;}
 if(d.op==="keys"&&d.id===undefined){swKey=d.switcher===true;return;}
 if(d.op==="dictate"&&d.id===undefined){dictate(d);return;}
 if(d.op==="data"&&d.id===undefined&&typeof d.key==="string"){dataIn(d.key,d.value);return;}
 if(d.op==="scrollTo"&&d.id===undefined&&typeof d.y==="number"&&isFinite(d.y)&&d.y>=0){scrollY=d.y;scrollToY();return;}
 if(typeof d.id!=="string")return;
 var cb=waiting[d.id];if(!cb)return;delete waiting[d.id];
 if(d.ok===true)cb(true,d.result);else cb(false,typeof d.error==="string"?d.error:"Not sent.");
}
R(AEL,W,["message",function(ev){
 if(R(gSrc,ev,[])!==PARENT)return;var ps=R(gPorts,ev,[]);if(!ps||!ps.length)return;
 R(SIP,ev,[]);var d=R(gData,ev,[]);
 if(!port&&ps.length===1&&d&&d.muster===1&&d.op==="port"){port=ps[0];port.onmessage=answer;report();show();load();}
},true]);
// Only the browser's own scroll of the document reports: not a dispatched
// "scroll" (isTrusted is unforgeable), not an inner element's.
R(AEL,W,["scroll",function(ev){if(ev.isTrusted!==true||R(gTarget,ev,[])!==D)return;if(port&&!queued){queued=true;R(RAF,W,[report]);}},{capture:true,passive:true}]);
function hello(){
 if(port)return;
 if(++tries>50){var m=D.querySelector("main.mp");if(m)m.textContent="This page could not be loaded. Reload it.";return;}
 PARENT.postMessage({muster:1,op:"hello"},"*");R(ST,W,[hello,200]);
}
if(PARENT===W)show();else hello();
// A LINK'S CLICK GOES TO THE SHELL (pageOpenJS): the sandbox gives this
// document no window of its own, so a trusted click (any button but the
// context menu's; a modified one too) on an anchor whose href is http(s) or a
// /path is held back here and sent; the shell decides whether to open it.
// Anything else (an in-page #link, a relative name) is the browser's, as ever.
function linkOpen(ev){
 if(ev.isTrusted!==true||!port||ev.defaultPrevented)return;
 if(ev.type==="auxclick"&&ev.button!==1)return;
 var a=null;try{a=R(CLO,R(gTarget,ev,[]),["a[href]"]);}catch(x){}if(!a)return;
 var h=R(GA,a,["href"]);if(typeof h!=="string"||!/^(https?:\/\/|\/)/i.test(h))return;
 ev.preventDefault();R(PM,port,[{muster:1,op:"open",href:h}]);
}
R(AEL,W,["click",linkOpen]);R(AEL,W,["auxclick",linkOpen]);
// The reader typed into the page: told once, so a new version waits for
// their Reload rather than taking what they typed (the shell's live stream).
R(AEL,D,["input",function(ev){if(ev.isTrusted===true&&!dirty&&port){dirty=true;R(PM,port,[{muster:1,op:"dirty"}]);}},true]);
// send posts one message, an object literal with its own op, and calls
// done(ok, x) with the shell's answer.
function send(op,component,value,done){
 if(!port)return done(false,"open this page through its link");
 var id="m"+(++seq);waiting[id]=done;
 R(PM,port,[op==="asset"?{muster:1,id:id,op:"asset",asset:component,stream:value===true}:op==="upload"?{muster:1,id:id,op:"upload",component:component,files:value}:
  op==="keep"?{muster:1,id:id,op:"keep",key:component,value:value}:op==="recall"?{muster:1,id:id,op:"recall",key:component}:{muster:1,id:id,op:"submit",component:component,data:value}]);
 R(ST,W,[function(){var c=waiting[id];if(c){delete waiting[id];c(false,"No answer came back. Try again.");}},1800000]);
}
// viewer tells the shell a full-size viewer opened (it pushes a history
// entry, so Back closes it: the shell answers "back") or closed (it pops it).
function viewer(open){if(port)R(PM,port,[{muster:1,op:"viewer",open:open===true}]);}
function promise(op,component,value){return new P(function(res,rej){send(op,component,value,function(ok,x){if(ok)res(x);else rej(new Error(x));});});}
function name(o){return o&&typeof o.component==="string"?o.component:"custom";}
W.muster=Object.freeze({
 page:Object.freeze({title:"Dictation",version:1}),
 submit:function(data,o){return promise("submit",name(o),data===undefined?null:data);},
 upload:function(file,o){
  if(!(file instanceof Blob))return P.reject(new TypeError("muster.upload takes a File"));
  return promise("upload",name(o),[{file:file,name:String(file.name||"file")}]);
 },
 // One of the version's assets, once loaded: {url, type, size}. The url is
 // a blob: URL (a stream's, for a streamed video), for an <img>, a <video>,
 // an import() of a module, a Worker where the policy allows one.
 asset:function(id){return new P(function(res,rej){
  id=aid(id);if(!TYPES[id])return rej(new Error("no such asset in this version: "+id));
  if(!port)return rej(new Error("open this page through its link"));
  when(id,function(){if(urls[id])res(Object.freeze({url:urls[id],type:TYPES[id],size:SIZES[id]}));else rej(new Error("the asset could not be loaded"));});
 });},
 // Its bytes, as an ArrayBuffer: a model to parse, a WebAssembly module, a
 // JSON or CSV file (a streamed video's are fetched whole for this).
 assetBytes:function(id){return new P(function(res,rej){
  id=aid(id);if(!TYPES[id])return rej(new Error("no such asset in this version: "+id));
  if(!port)return rej(new Error("open this page through its link"));
  when(id,function(){
   if(blobs[id])return R(PT,R(BAB,blobs[id],[]),[res,rej]);
   send("asset",id,false,function(ok,x){if(ok&&x instanceof BL){blobs[id]=x;R(PT,R(BAB,x,[]),[res,rej]);}else rej(new Error("the asset could not be loaded"));});
  });
 });},
 // The page's live data (docs/pages.md "Live updates"): get, keys, and
 // subscribe(key or "*", fn(value, key)) → unsubscribe. A subscriber is
 // called at once (in a task) with each value there is, then on each change;
 // a deleted key arrives as null.
 data:Object.freeze({
  get:function(k){var v=DATA[String(k)];return v===undefined?null:v;},
  keys:function(){return Object.keys(DATA).sort();},
  subscribe:function(k,fn){
   if(typeof fn!=="function")throw new TypeError("muster.data.subscribe takes a key and a function");
   k=String(k);(SUBS[k]=SUBS[k]||[]).push(fn);
   (k==="*"?Object.keys(DATA):(DATA[k]!==undefined?[k]:[])).forEach(function(x){var v=DATA[x];R(ST,W,[function(){fn(v,x);},0]);});
   return function(){var l=SUBS[k]||[],j=l.indexOf(fn);if(j>=0)l.splice(j,1);};
  }
 })
});
function collect(kind,form,submitter){
 if(kind==="question")return {answer:form.elements.answer.value};
 if(kind==="choice"){var c=[];form.querySelectorAll("input[name=choice]").forEach(function(i){if(i.checked)c.push(i.value);});return {choices:c};}
 if(kind==="approval"){var d={decision:submitter&&submitter.value||""};if(form.elements.comment&&form.elements.comment.value)d.comment=form.elements.comment.value;return d;}
 if(kind==="chat"){var cd={decision:submitter&&submitter.value||""};if(cd.decision==="feedback")cd.feedback=form.elements.feedback?form.elements.feedback.value:"";return cd;}
 var f={};form.querySelectorAll("[data-muster-field]").forEach(function(el){
  var t=el.getAttribute("data-muster-field");
  if(t==="checkbox")f[el.name]=el.checked;else if(el.value!=="")f[el.name]=el.value;
 });
 return {fields:f};
}
R(AEL,D,["submit",function(ev){
 var form=ev.target,sec=form.closest&&form.closest("[data-muster-component]");
 if(!sec)return;
 ev.preventDefault();
 // The recording box's "Transcribe & send" (field_dictate.go micSend): held
 // until the transcript is in, then sent through this same path.
 if(micSend(ev.submitter))return;
 var id=sec.getAttribute("data-muster-component"),kind=sec.getAttribute("data-muster-kind");
 // A DECIDED chat or approval sends nothing more until its Change (decided):
 // its buttons are hidden and held too, but a press that still reaches here
 // (a page's own requestSubmit, a stale event) must not record the same
 // decision twice.
 if(decides(kind)&&sec.hasAttribute("data-muster-decided"))return;
 var status=form.querySelector("[data-muster-status]"),btns=form.querySelectorAll("button");
 function say(t,bad){if(status){status.textContent=t;status.className="mp-status"+(bad?" mp-bad":" mp-good");}}
 var value;
 if(kind==="upload"){
  var fl=form.elements.file.files,files=[],i;
  for(i=0;fl&&i<fl.length;i++)files.push({file:fl[i],name:String(fl[i].name||"file")});
  if(!files.length){say("Choose a file first.",true);return;}
  value=files;
 }else value=collect(kind,form,ev.submitter);
 // A chat's Feedback needs its note (chat.go): nothing is sent without one.
 if(kind==="chat"&&value.decision==="feedback"&&!String(value.feedback||"").trim()){say("Write your feedback first.",true);if(form.elements.feedback)form.elements.feedback.focus();return;}
 var sub=ev.submitter;
 btns.forEach(function(b){b.disabled=true;});say("Sending…");
 // The pressed decision itself reads "Sending…" until the answer: the status
 // line under the buttons can be below the fold on a phone.
 var pend=decides(kind)&&sub&&sub.closest&&sub.closest(".mp-buttons")?sub:null,plbl="";
 if(pend){plbl=pend.textContent;pend.textContent="Sending…";pend.setAttribute("aria-busy","true");}
 // Every file goes in one send (the owner confirms them together; the shell
 // sends them in turn and stops at the first refusal).
 send(kind==="upload"?"upload":"submit",id,value,function(ok,x){
  if(pend){pend.textContent=plbl;pend.removeAttribute("aria-busy");}
  btns.forEach(function(b){b.disabled=false;});
  if(ok){say("Sent. Thank you.");form.reset();if(decides(kind))decided(sec,sub,kind);next(sec);}else say(x||"It could not be sent.",true);
 });
}]);
// THE DECIDED STATE (docs/pages.md#chat, #approval). A chat's or an
// approval's decision, once sent, SETTLES: the status names it ("Sent:
// Approve & send."), the decision buttons are hidden and held, and a Change
// button stands in their place. Nothing is sent again until Change is pressed
// (the submit path above refuses a decided component), so a repeat tap — the
// same decision, seconds later — records nothing; Change gives the buttons
// back, and the next press records another response, as ever.
function decides(kind){return kind==="chat"||kind==="approval";}
function decided(sec,sub,kind){
 var d=sub&&sub.value||"",form=sec.querySelector("form[data-muster-form]");if(!form)return;
 var w=kind==="chat"?chatWord(sec,sub):(sub?sub.textContent:"");
 sec.setAttribute("data-muster-decided",d);
 var st=form.querySelector("[data-muster-status]");if(st){st.textContent="Sent: "+w+".";st.className="mp-status mp-good mp-sent";}
 if(kind==="chat")chatSent(sec,sub);
 var bt=form.querySelectorAll("button"),ch=form.querySelector("[data-muster-change]"),row=form.querySelector(".mp-buttons");
 for(var j=0;j<bt.length;j++)if(bt[j]!==ch)bt[j].disabled=true;
 if(row)row.hidden=true;
 if(ch){ch.hidden=false;ch.disabled=false;}
}
R(AEL,D,["click",function(ev){
 var t=R(gTarget,ev,[]),ch=t&&t.closest?t.closest("[data-muster-change]"):null;if(!ch||ev.isTrusted!==true)return;
 var sec=ch.closest("section[data-muster-component]"),form=sec&&sec.querySelector("form[data-muster-form]");if(!form)return;
 sec.removeAttribute("data-muster-decided");ch.hidden=true;
 var row=form.querySelector(".mp-buttons");if(row)row.hidden=false;
 var bt=form.querySelectorAll("button");for(var j=0;j<bt.length;j++)if(bt[j]!==ch)bt[j].disabled=false;
 var st=form.querySelector("[data-muster-status]");if(st){st.textContent="";st.className="mp-status";}
 var f=row&&row.querySelector("button");if(f)f.focus();
}]);
// THE KEYBOARD (docs/pages.md "Answering by keyboard"). Tab walks every
// control of the built-in components in document order (native elements:
// each option's input, Approve and Decline, the fields, a gallery's Pick
// buttons, the submit), Space picks or presses what has focus (natively), and
// Ctrl+Enter (⌘+Enter) anywhere in a component presses ITS submit, as a click
// of it would: a trusted keydown only, never a repeat. An approval has no one
// submit: Ctrl+Enter on Approve or Decline is that decision, anywhere else in
// it asks for one. A repeating Enter in a component (other than in a
// multi-line answer, where it is a new line) does nothing: a held key never
// sends twice, nor sends the component focus moved on to (next).
R(AEL,D,["keydown",function(ev){
 if(ev.isTrusted!==true||ev.key!=="Enter")return;
 var t=R(gTarget,ev,[]),sec=t&&t.closest?t.closest("section[data-muster-component]"):null;if(!sec)return;
 if(ev.repeat){if(t.tagName!=="TEXTAREA"||ev.ctrlKey||ev.metaKey)ev.preventDefault();return;}
 if(!(ev.ctrlKey||ev.metaKey)||ev.shiftKey||ev.altKey)return;
 ev.preventDefault();
 var kind=sec.getAttribute("data-muster-kind");
 if(kind==="gallery"||kind==="review"){var sb=sec.querySelector("[data-muster-save]");if(sb&&!sb.disabled)sb.click();return;}
 var form=sec.querySelector("form[data-muster-form]");if(!form)return;
 // A decided chat or approval takes no key until its Change (decided): its
 // "Sent: …" stays as it is.
 if(decides(kind)&&sec.hasAttribute("data-muster-decided"))return;
 // An approval and a chat have no one submit: the decision that has the
 // keyboard, or in a chat's note its Send (never Approve).
 var pick=kind==="approval"||kind==="chat",sub=pick?(t.getAttribute("name")==="decision"&&t.type==="submit"?t:null):form.querySelector('button[type="submit"]');
 if(!sub&&kind==="chat"&&t.getAttribute("name")==="feedback")sub=form.querySelector('button[name="decision"][value="feedback"]');
 if(!sub){
  if(pick){var st=form.querySelector("[data-muster-status]");if(st){st.textContent=kind==="chat"?"Choose a decision.":"Choose Approve or Decline.";st.className="mp-status mp-bad";}}
  return;
 }
 if(!sub.disabled)form.requestSubmit(sub);
}]);
// THE PAGE SWITCHER'S SHORTCUT (the owner's view: pages.SwitcherShortcut).
// While the keyboard is in the page, a trusted Ctrl+K (⌘K) — not a repeat,
// not in a text box, a select or editable text, and not one the page's own
// script already took (defaultPrevented), where it is the page's — is handed
// to the shell, which opens its switcher; only once the shell said it has one
// (swKey), so a link's viewer keeps the browser's own Ctrl+K.
R(AEL,W,["keydown",function(ev){
 if(ev.isTrusted!==true||!swKey||!port||ev.defaultPrevented||ev.repeat||!(ev.ctrlKey||ev.metaKey)||ev.altKey||ev.shiftKey||(ev.key!=="k"&&ev.key!=="K"))return;
 var t=R(gTarget,ev,[]);if(t&&(t.isContentEditable||t.tagName==="SELECT"||texty(t)))return;
 ev.preventDefault();R(PM,port,[{muster:1,op:"switcher"}]);
}]);
// keyHints writes the submit hints as a Mac spells the shortcut.
function keyHints(){
 if(!/Mac|iPhone|iPad|iPod/.test(W.navigator.platform||""))return;
 var l=D.querySelectorAll("[data-muster-keys]");for(var i=0;i<l.length;i++)l[i].textContent="⌘+Enter";
}
// next moves on after sec was sent: the first component AFTER it, in
// document order, that can still be answered and has not been sent in this
// view, is scrolled into view and its first control focused. None: nothing.
// (The frame does not know what was answered before it loaded.)
var sentHere=[];
function answerable(s){
 var k=s.getAttribute("data-muster-kind");if(k==="gallery"||k==="review")return !!s.querySelector("[data-muster-save]");
 return !!s.querySelector('form[data-muster-form] button[type="submit"]');
}
function next(sec){
 if(sentHere.indexOf(sec)<0)sentHere.push(sec);
 var l=D.querySelectorAll("section[data-muster-component]"),after=false;
 for(var i=0;i<l.length;i++){
  var s=l[i];if(s===sec){after=true;continue;}
  if(!after||sentHere.indexOf(s)>=0||!answerable(s))continue;
  var sk=s.getAttribute("data-muster-kind"),c=s.querySelector(sk==="gallery"?".mp-gallery-pick,[data-muster-save]":sk==="review"?"[data-muster-decide],[data-muster-save]":
   'input:not([disabled]):not([type="hidden"]),select:not([disabled]),textarea:not([disabled]),button:not([disabled])');
  if(!c)continue;
  try{s.scrollIntoView({block:"center"});}catch(e){}
  landEl=c;landAt=Date.now();
  c.focus({preventScroll:true});return;
 }
}
// THE LANDING WINDOW (audit round 1, 🟡-1): for landMs after next() moved
// focus to a control, THAT control is not pressed and sends nothing — a
// second press of the key (or tap) that sent the last ask must not answer
// this one too (an approval's Approve takes focus). A trusted keydown or
// press on it inside the window starts it again, as the shell's bar does.
// Tab still moves, and typing that changes it (a text box's input) ends the
// window: only Enter
// or Space on it, or an Enter that would send from it, is held back; a click
// on it, and a submit it makes (its press, an implicit submission, a
// Ctrl+Enter while it has focus), is cancelled. Every other control is as it
// always is.
var landEl=null,landAt=0;
function landing(t){
 if(!landEl||!t||t!==landEl)return false;
 if(Date.now()-landAt>=500){landEl=null;return false;}
 return true;
}
function texty(t){var n=t.tagName;return n==="TEXTAREA"||(n==="INPUT"&&!/^(checkbox|radio|button|submit|reset|file|image)$/.test(t.type));}
R(AEL,W,["keydown",function(ev){
 var t=R(gTarget,ev,[]);if(ev.isTrusted!==true||!landing(t))return;
 // In a text box every key but an Enter that would send types as ever (a
 // new line in a multi-line one included); what ends the window is the box
 // CHANGING (its input event, below), never a bare Ctrl, Shift, Meta or Alt
 // — so a second Ctrl+Enter still lands in the window (audit round 2, 🟡-A).
 if(texty(t)&&(ev.key!=="Enter"||(t.tagName==="TEXTAREA"&&!(ev.ctrlKey||ev.metaKey))))return;
 landAt=Date.now();
 if(ev.key==="Enter"||ev.key===" "){ev.preventDefault();R(SIP,ev,[]);}
},true]);
R(AEL,W,["keyup",function(ev){var t=R(gTarget,ev,[]);if(ev.key===" "&&landing(t)&&!texty(t)){ev.preventDefault();R(SIP,ev,[]);}},true]);
R(AEL,W,["input",function(ev){if(ev.isTrusted===true&&landEl&&R(gTarget,ev,[])===landEl)landEl=null;},true]);
R(AEL,W,["pointerdown",function(ev){if(ev.isTrusted===true&&landing(R(gTarget,ev,[])))landAt=Date.now();},true]);
R(AEL,W,["click",function(ev){if(landing(R(gTarget,ev,[]))){ev.preventDefault();R(SIP,ev,[]);}},true]);
R(AEL,W,["submit",function(ev){if(landing(ev.submitter)||landing(R(gFocus,D,[]))){ev.preventDefault();R(SIP,ev,[]);}},true]);
function gal(){}
function rev(){}
// THE CHAT (chat.go).
function chat(){
 var bs=D.querySelectorAll("[data-muster-chat-lang-btn]"),i;
 for(i=0;i<bs.length;i++)(function(b){b.addEventListener("click",function(){chatShow(b.getAttribute("data-muster-chat-lang-btn"),true);});})(bs[i]);
 var fs=D.querySelectorAll('section[data-muster-kind="chat"] [data-muster-chat-feedback]');
 for(i=0;i<fs.length;i++)(function(b){b.addEventListener("click",function(){chatNote(b,null);});})(fs[i]);
 if(bs.length)send("recall","variant",null,function(ok,x){if(ok&&typeof x==="string")chatShow(x,false);});
}
// chatShow shows language x in every chat (a language no button names is
// ignored); keep, when the viewer chose it, remembers it for the page and
// shows it in the page's reviews.
function chatShow(x,keep){
 var bs=D.querySelectorAll("[data-muster-chat-lang-btn]"),j,ok=false;
 for(j=0;j<bs.length;j++)if(bs[j].getAttribute("data-muster-chat-lang-btn")===x)ok=true;
 if(!ok)return;
 for(j=0;j<bs.length;j++)bs[j].setAttribute("aria-pressed",bs[j].getAttribute("data-muster-chat-lang-btn")===x?"true":"false");
 var ps=D.querySelectorAll("[data-muster-chat-lang]");for(j=0;j<ps.length;j++)ps[j].hidden=ps[j].getAttribute("data-muster-chat-lang")!==x;
 if(keep){send("keep","variant",x,function(){});if(typeof revShow==="function")revShow(x,false);}
}
// chatNote unfolds (on true), folds (false) or toggles (null) the note of
// the chat whose Feedback is b; unfolded, the note takes the keyboard.
function chatNote(b,on){
 var sec=b.closest("section"),p=sec&&sec.querySelector(".mp-chat-feedback");if(!p)return;
 if(on===null)on=p.hidden;p.hidden=!on;b.setAttribute("aria-expanded",on?"true":"false");
 if(on){var ta=p.querySelector("textarea");if(ta)ta.focus();}
}
// chatWord is the decision sub sent, in the chat's own words: Feedback's
// button's label for the note's Send.
function chatWord(sec,sub){
 var d=sub&&sub.value||"",fb=sec.querySelector("[data-muster-chat-feedback]");
 return d==="feedback"?(fb?fb.textContent:"Feedback"):(sub?sub.textContent:"");
}
function chatSent(sec,sub){
 var fb=sec.querySelector("[data-muster-chat-feedback]");
 if(fb&&sub&&sub.value==="feedback")chatNote(fb,false);
}
function large(){}

// FIELD DICTATION (field_dictate.go): the owner's microphone on each text box.
var dOn=false,dCur=null,MICS="\u003csvg viewBox=\"0 0 24 24\" fill=\"none\" stroke=\"currentColor\" stroke-width=\"2\" stroke-linecap=\"round\" stroke-linejoin=\"round\" aria-hidden=\"true\" data-mic-idle\u003e\u003crect x=\"9\" y=\"2\" width=\"6\" height=\"12\" rx=\"3\"/\u003e\u003cpath d=\"M5 10v1a7 7 0 0 0 14 0v-1\"/\u003e\u003cpath d=\"M12 18v4\"/\u003e\u003c/svg\u003e\u003csvg viewBox=\"0 0 24 24\" fill=\"none\" stroke=\"currentColor\" stroke-width=\"2.5\" stroke-linecap=\"round\" stroke-linejoin=\"round\" aria-hidden=\"true\" data-mic-check\u003e\u003cpath d=\"M5 12.5l4.5 4.5L19 7.5\"/\u003e\u003c/svg\u003e",SENDL="Transcribe \u0026 send";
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
 c.b.setAttribute("aria-label",s==="recording"?"Stop and insert the transcript":s==="busy"?"Transcribing…":s==="opening"?"Opening the microphone… tap again to cancel":"Dictate into this box");
 c.n.textContent=note||"";
}
function micLock(on){var l=D.querySelectorAll("[data-muster-mic]");for(var i=0;i<l.length;i++)if(!dCur||l[i]!==dCur.b)l[i].disabled=on;}
function micClock(s){s=Math.max(0,Math.floor(s));return Math.floor(s/60)+":"+(s%60<10?"0":"")+(s%60);}
function micTick(){if(dCur&&dCur.t0)dCur.n.textContent="● Recording "+micClock((Date.now()-dCur.t0)/1000)+" — tap the mic again to insert the text";}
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
 if(d.state==="busy"||d.state==="opening"){if(c.tick){clearInterval(c.tick);c.tick=0;}micState(c,d.state,d.state==="busy"?"Transcribing…":"");c.b.disabled=d.state==="busy";if(!c.go)micLabel(c,false);}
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

// THE JUMP LIST (docs/pages.md "On this page"). A page with three or more
// headings — a markdown block's ## (never one inside a review's body) and a
// review's group headings — gets a list of them at the top of its content,
// each link an in-document anchor that scrolls to its heading (and gives it
// the keyboard). On a phone it is one folded row. Drawn once, after the
// blocks are in the page.
function toc(){
 var m=D.querySelector("main.mp");if(!m)return;
 var hs=m.querySelectorAll("section.mp-markdown h2,.mp-review-group");if(hs.length<3)return;
 var nav=D.createElement("nav");nav.className="mp-toc";nav.setAttribute("aria-label","On this page");nav.setAttribute("data-muster-toc","");
 var dt=D.createElement("details");dt.open=!(W.matchMedia&&W.matchMedia("(max-width: 640px)").matches);
 var sm=D.createElement("summary");sm.textContent="On this page";dt.appendChild(sm);
 var ol=D.createElement("ol");
 for(var i=0;i<hs.length;i++)(function(h,k){
  if(!h.id)h.id="mp-h-"+k;h.setAttribute("tabindex","-1");
  var li=D.createElement("li"),a=D.createElement("a");a.href="#"+h.id;a.textContent=h.textContent;a.setAttribute("data-muster-toc-link","");
  a.addEventListener("click",function(e){e.preventDefault();try{h.scrollIntoView({block:"start"});}catch(x){}h.focus({preventScroll:true});});
  li.appendChild(a);ol.appendChild(li);
 })(hs[i],i+1);
 dt.appendChild(ol);nav.appendChild(dt);m.insertBefore(nav,m.firstChild);
}
})();
