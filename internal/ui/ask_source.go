package ui

// THE ASK'S SOURCE ROW (internal/api ask_source.go): under who is asking, one
// row of chips, each a way to where the ask came from — the session or agent,
// the task, the officer's page, the session a chief's proposal is about, the
// earlier ask it follows up — and one small chip per piece of officer work it
// is about, whose popover says what that work is.
const (
	// AskSourceRowClass is the row: chips that wrap.
	AskSourceRowClass = "flex min-w-0 flex-wrap items-center gap-1.5"
	// AskSourceChipClass is a chip: a link or the work chip's button. 44px
	// tall, a thumb's target; its words cut at the chip's width.
	AskSourceChipClass = "press inline-flex min-h-[44px] max-w-full items-center gap-1 truncate rounded-full bg-s1 px-3 text-[13px] font-medium text-fg ring-1 ring-inset ring-line transition hover:bg-s2 focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-focus"
	// AskWorkChipFinalClass is added to a work chip whose work has ended: its
	// words quieter, so what still waits stands out.
	AskWorkChipFinalClass = "text-fg2"
	// AskWorkLineClass is the work popover's first line: what the work is.
	AskWorkLineClass = "break-words text-base font-semibold text-fg"
	// AskWorkNoteClass is the popover's other lines (whose, its state).
	AskWorkNoteClass = "break-words text-sm text-fg2"
	// AskWorkLinkClass is the popover's link to the work on its officer's page.
	AskWorkLinkClass = "press inline-flex min-h-[44px] items-center rounded-lg px-2 text-sm font-semibold text-accent underline-offset-2 transition hover:bg-s2 hover:underline focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-focus"
)

// A WORK CHIP'S HOVER (a desktop's mouse; a tap or a key opens its popover as
// any popover button does, and that is unchanged). The chip and its popover
// sit in one wrapper (data-ask-work-item) whose pointer handlers call
// askWorkJS once defined (window.cgAskWork):
//
//   - a mouse resting on the chip for askWorkHoverMS opens the popover as a
//     HOVER CARD: placed under the chip (above it when it does not fit), with
//     no dimming backdrop (data-hover-open; OfficerCardSheetHTML's
//     data-[hover-open]:backdrop:bg-transparent) — a pointer only passing
//     over it opens nothing;
//   - leaving the wrapper closes a hover-opened popover after
//     askWorkLeaveMS, and coming back — onto the chip or onto the popover,
//     which is the wrapper's descendant — keeps it open;
//   - a click on the chip PINS it: the hover marks and placement are cleared,
//     so it is the ordinary sheet (centred, dimmed) until it is closed, and
//     leaving no longer closes it (popovertargetaction="show": a hover then a
//     click never closes it either).
//
// Touch and pen never take the hover path.
const (
	askWorkHoverMS = "350"
	askWorkLeaveMS = "250"
	askWorkJS      = `(window.cgAskWork||(window.cgAskWork=function(el,ev,what){` +
		`var w=el.closest('[data-ask-work-item]');if(!w)return;var c=w.querySelector('[data-ask-work-chip]');var p=c&&document.getElementById(c.getAttribute('popovertarget'));if(!p)return;` +
		`var open=function(){try{return p.matches(':popover-open');}catch(e){return false;}};clearTimeout(w._askT);` +
		`if(what==='click'){if(p.hasAttribute('data-hover-open')){p.removeAttribute('data-hover-open');p.style.cssText='';}return;}` +
		`if(ev.pointerType!=='mouse'||!(window.matchMedia&&matchMedia('(hover: hover)').matches))return;` +
		`if(what==='leave'){if(open()&&p.hasAttribute('data-hover-open'))w._askT=setTimeout(function(){try{p.hidePopover();}catch(e){}},` + askWorkLeaveMS + `);return;}` +
		`if(open())return;w._askT=setTimeout(function(){if(open())return;var r=c.getBoundingClientRect(),vw=window.innerWidth,vh=window.innerHeight,wd=Math.min(448,vw-16);` +
		`p.setAttribute('data-hover-open','');p.style.cssText='position:fixed;inset:auto;margin:0;width:'+wd+'px;left:'+Math.max(8,Math.min(r.left,vw-wd-8))+'px;top:'+(r.bottom+4)+'px';` +
		`try{p.showPopover();}catch(e){return;}var h=p.offsetHeight;if(r.bottom+4+h>vh-8)p.style.top=Math.max(8,r.top-4-h)+'px';},` + askWorkHoverMS + `);` +
		`}))`
	// AskWorkItemEnter, AskWorkItemLeave and AskWorkChipClick are the
	// wrapper's and the chip's handlers.
	AskWorkItemEnter = askWorkJS + `(this,event,'enter')`
	AskWorkItemLeave = askWorkJS + `(this,event,'leave')`
	AskWorkChipClick = askWorkJS + `(this,event,'click')`
)
