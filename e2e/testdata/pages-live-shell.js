(function(){"use strict";
var SRC="/s/T/live?since=1",PINNED=false,KEY="muster-live-y:"+location.pathname+location.search,AT=KEY+":at",GAP=30000,port=null,pend=[],note=document.querySelector("[data-live-note]"),noteT=0,es=null,tries=0,retryT=0,reloadT=0;
function say(t,btn){
 if(!note)return;note.textContent=t;clearTimeout(noteT);
 if(btn){var b=document.createElement("button");b.type="button";b.textContent="Reload";b.setAttribute("data-live-reload","");b.addEventListener("click",reload);note.appendChild(b);}
 else noteT=setTimeout(function(){note.hidden=true;},4000);
 note.hidden=false;
}
function reload(){try{sessionStorage.setItem(KEY,String(window.__musterY?window.__musterY():0));sessionStorage.setItem(AT,String(Date.now()));}catch(e){}location.reload();}
function reloadSoon(){
 if(reloadT)return;var last=0;try{last=Number(sessionStorage.getItem(AT))||0;}catch(e){}
 var wait=last+GAP-Date.now();if(wait<=0)return reload();
 reloadT=setTimeout(function(){reloadT=0;reload();},wait);
}
function toFrame(m){if(port)port.postMessage(m);else pend.push(m);}
var kept=null;try{kept=sessionStorage.getItem(KEY);sessionStorage.removeItem(KEY);}catch(e){}
if(kept!==null)say("Updated");
window.__musterLive=function(p){
 port=p;var y=Number(kept);
 if(kept!==null&&isFinite(y)&&y>0)p.postMessage({muster:1,op:"scrollTo",y:y});
 for(var i=0;i<pend.length;i++)p.postMessage(pend[i]);pend=[];
};
if(typeof EventSource!=="function")return;
function open(){
 if(es||document.visibilityState==="hidden")return;
 clearTimeout(retryT);retryT=0;es=new EventSource(SRC);
 es.addEventListener("open",function(){tries=0;});
 es.addEventListener("version",function(){
  if(PINNED)return;
  if(window.__musterDirty){say("This page was updated.",true);return;}
  reloadSoon();
 });
 es.addEventListener("data",function(e){
  var d=null;try{d=JSON.parse(e.data);}catch(x){return;}
  if(!d||typeof d!=="object"||typeof d.key!=="string")return;
  toFrame({muster:1,op:"data",key:d.key,value:d.value===undefined?null:d.value});
 });
 es.addEventListener("error",function(){
  if(!es||es.readyState!==2)return;
  es=null;var d=Math.min(300000,5000*Math.pow(2,tries++));
  retryT=setTimeout(open,d/2+Math.random()*d/2);
 });
}
function shut(){clearTimeout(retryT);retryT=0;if(es){es.close();es=null;}}
document.addEventListener("visibilitychange",function(){if(document.visibilityState==="hidden")shut();else open();});
open();
})();
