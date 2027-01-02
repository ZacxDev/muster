package ui

// Class lists of views drawn in internal/api, kept HERE because Tailwind
// scans internal/ui (tailwind.config.js), not internal/api: a utility only an
// internal/api file wrote was never emitted, so its element went unstyled
// with a green build. TestNoClassIsWrittenWhereTailwindDoesNotLook keeps it so.
const (
	// AnswerAttemptClass is one recorded answer attempt's disclosure on the
	// answers page (answers_page.go), on a faint surface.
	AnswerAttemptClass = "rounded-md bg-s2/50 px-2 py-1"
	// BrandLogoPreviewClass is the branding page's preview of the current
	// logo (branding.go): 48px tall, never wider than 10rem.
	BrandLogoPreviewClass = "h-12 w-auto max-w-[10rem] rounded bg-bg object-contain p-1 ring-1 ring-inset ring-edge"
	// HostJoinFactsClass is a join request's facts (host_join.go): a label
	// column and a value column.
	HostJoinFactsClass = "grid grid-cols-[auto_1fr] gap-x-3 gap-y-1 text-sm"
	// StepUpTitleClass is the step-up card's heading (host_stepup_card.go).
	StepUpTitleClass = "break-words text-xl font-semibold leading-snug text-fg"
	// ProgressChartClass is a progress metric's weekly chart
	// (officer_progress.go), no wider than a reading column.
	ProgressChartClass = "h-20 w-full max-w-md text-fg"
	// CapabilityNoteClass is a note under one capability's checkbox on the
	// officer form (officers_pages.go), indented to its label.
	CapabilityNoteClass = "pl-6 text-xs text-fg2"
	// MintedTokenClass is a freshly minted plugin token (plugins.go): one tap
	// selects all of it.
	MintedTokenClass = "min-h-[44px] min-w-0 flex-1 select-all break-all rounded-md bg-s1 px-3 py-2 font-mono text-sm text-fg ring-1 ring-inset ring-edge"
	// DraftStatePillClass is a draft's state pill (plugin_drafts.go): an
	// AsksPillClass whose words may wrap.
	DraftStatePillClass = AsksPillClass + " whitespace-normal"
)
