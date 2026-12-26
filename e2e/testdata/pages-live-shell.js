(function(){"use strict";
var SRC="/s/T/live?since=1",PINNED=false,KEY="muster-live-y:"+location.pathname+location.search,port=null,pend=[],note=document.querySelector("[data-live-note]"),noteT=0;
function say(t,btn){
 if(!note)return;note.textContent=t;clearTimeout(noteT);
 if(btn){var b=document.createElement("button");b.type="button";b.textContent="Reload";b.setAttribute("data-live-reload","");b.addEventListener("click",reload);note.appendChild(b);}
 else noteT=setTimeout(function(){note.hidden=true;},4000);
 note.hidden=false;
}
function reload(){try{sessionStorage.setItem(KEY,String(window.__musterY?window.__musterY():0));}catch(e){}location.reload();}
function toFrame(m){if(port)port.postMessage(m);else pend.push(m);}
var kept=null;try{kept=sessionStorage.getItem(KEY);sessionStorage.removeItem(KEY);}catch(e){}
if(kept!==null)say("Updated");
window.__musterLive=function(p){
 port=p;var y=Number(kept);
 if(kept!==null&&isFinite(y)&&y>0)p.postMessage({muster:1,op:"scrollTo",y:y});
 for(var i=0;i<pend.length;i++)p.postMessage(pend[i]);pend=[];
};
if(typeof EventSource!=="function")return;
var es=new EventSource(SRC);
es.addEventListener("version",function(){
 if(PINNED)return;
 if(window.__musterDirty){say("This page was updated.",true);return;}
 reload();
});
es.addEventListener("data",function(e){
 var d=null;try{d=JSON.parse(e.data);}catch(x){return;}
 if(!d||typeof d!=="object"||typeof d.key!=="string")return;
 toFrame({muster:1,op:"data",key:d.key,value:d.value===undefined?null:d.value});
});
})();
