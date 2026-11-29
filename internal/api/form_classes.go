package api

// Shared class strings for the server-authored forms and cards (each already
// emitted by the stylesheet: see api_tokens.go, which these are copied from).
// tailwind.config.js scans this file, so a class used only here still ships.
const (
	formInputClass  = `min-h-[44px] w-full rounded-md bg-bg px-3 py-2 text-base text-fg ring-1 ring-inset ring-edge focus:outline-none focus:ring-2 focus:ring-focus`
	formButtonClass = `press min-h-[44px] rounded-md bg-accent px-3 py-2 text-base font-semibold text-on-accent transition hover:bg-accent/90`
	formQuietButton = `press min-h-[44px] w-full rounded-md bg-bg px-3 py-2 text-sm font-semibold text-fg ring-1 ring-inset ring-edge`
	formCardClass   = `flex flex-col gap-1 rounded-md bg-bg px-3 py-2 ring-1 ring-inset ring-edge`
)
