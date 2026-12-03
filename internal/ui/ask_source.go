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

// AskWorkChipHover and AskWorkChipLeave open a work chip's popover when a
// MOUSE rests on it for a moment (a desktop's hover; a tap or a key opens it
// as any popover button does) — a pointer only passing over it opens nothing.
// They only ever open: the chip's own click is popovertargetaction="show", so
// a hover then a click never closes it again, and Escape, a click outside and
// the sheet's Close close it. Touch and pen never take this path.
const (
	AskWorkChipHover = `if(event.pointerType==='mouse'&&window.matchMedia&&matchMedia('(hover: hover)').matches){var c=this;clearTimeout(c._askHover);c._askHover=setTimeout(function(){var p=document.getElementById(c.getAttribute('popovertarget'));try{if(p&&!p.matches(':popover-open'))p.showPopover();}catch(e){}},` + askWorkHoverMS + `);}`
	AskWorkChipLeave = `clearTimeout(this._askHover);`
	askWorkHoverMS   = "350"
)
