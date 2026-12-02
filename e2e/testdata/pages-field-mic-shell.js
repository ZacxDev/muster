(function(){"use strict";
var btn=document.getElementById("page-field-dictate-mic"),ta=document.getElementById("page-field-dictate-text"),
note=document.getElementById("page-field-dictate-note"),port=null;if(!btn||!ta)return;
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
})();
