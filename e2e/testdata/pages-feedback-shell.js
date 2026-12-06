(function(){"use strict";
var pill=document.querySelector("[data-feedback-pill]"),box=document.getElementById("page-feedback");if(!pill||!box)return;
var ta=box.querySelector("[data-feedback-text]"),send=box.querySelector("[data-feedback-send]"),x=box.querySelector("[data-feedback-close]"),
st=box.querySelector("[data-feedback-status]"),cnt=box.querySelector("[data-feedback-count]"),POST="/pages/7/versions/2/feedback",MAX=4000,busy=false,
mic=box.querySelector("[data-dictate]"),SL=send.textContent,vs=null;
function runes(s){var n=0;for(var i=0;i<s.length;i++){var c=s.charCodeAt(i);if(c<0xD800||c>0xDBFF||i+1>=s.length)n++;else{n++;i++;}}return n;}
function rec(){return !!mic&&mic.getAttribute("data-state")==="recording";}
function sync(){var n=runes(ta.value),r=rec()||vs!==null;cnt.textContent=n>MAX-400?(n+" / "+MAX):"";send.textContent=r?"Transcribe \u0026 send":SL;
send.disabled=busy||vs!==null||(!r&&(!ta.value.trim()||n>MAX));}
function press(){if(rec()&&vs===null){vs=ta.value;sync();try{ta.setSelectionRange(vs.length,vs.length);}catch(e){}mic.click();return;}post();}
if(mic)new MutationObserver(function(){if(vs!==null&&mic.getAttribute("data-state")==="idle"){var was=vs;vs=null;sync();if(ta.value!==was&&ta.value.trim())post();return;}sync();})
.observe(mic,{attributes:true,attributeFilter:["data-state"]});
function say(m,state){st.textContent=m||"";box.setAttribute("data-feedback-state",state||"");}
function open(){pill.hidden=true;box.hidden=false;pill.setAttribute("aria-expanded","true");sync();try{ta.focus();}catch(e){}}
function shut(){var rec=box.querySelector("[data-dictate][data-state=recording]");if(rec)rec.click();
box.hidden=true;pill.hidden=false;pill.setAttribute("aria-expanded","false");try{pill.focus();}catch(e){}}
function post(){var text=ta.value;if(busy||!text.trim()||runes(text)>MAX)return;busy=true;sync();say("Sending…","sending");
fetch(POST,{method:"POST",credentials:"same-origin",referrerPolicy:"same-origin",headers:{"Content-Type":"application/json"},body:JSON.stringify({text:text})})
.then(function(r){return r.json().catch(function(){return {};}).then(function(j){return {ok:r.ok,j:j||{}};});})
.then(function(res){if(res.ok){if(ta.value===text)ta.value="";say(String(res.j.message||""),String(res.j.delivery||"sent"));}
else say(String(res.j.error||"It could not be sent. Check the connection and try again."),"error");},function(){say("It could not be sent. Check the connection and try again.","error");})
.then(function(){busy=false;sync();});}
pill.addEventListener("click",open);x.addEventListener("click",shut);send.addEventListener("click",press);
ta.addEventListener("input",sync);
box.addEventListener("keydown",function(e){if(e.key==="Escape"){e.preventDefault();shut();}
else if(e.key==="Enter"&&(e.ctrlKey||e.metaKey)&&e.target===ta){e.preventDefault();press();}});
})();
