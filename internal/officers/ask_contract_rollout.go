package officers

import "time"

// ---------------------------------------------------------------------------
// THE ASK CONTRACT'S ROLLOUT, PER OFFICER (migration 0251)
//
// An officer starts in WARN: an ask that breaks the contract is accepted, its
// problems are recorded on the ask and shown to the officer in the tool's
// answer. It moves to REFUSE — every such ask refused with AskRefusal — on
// whichever comes first:
//
//   - 3 clean days: three days in a row ON WHICH IT ASKED, each with no
//     problem in any of its asks (a day with no ask neither counts nor breaks
//     the run; one problem starts it again);
//   - its warn_until: 14 days after release (after creation, for an officer
//     created later).
//
// NextAskContractState is the one rule, a pure function of the stored state,
// the clock and the ask being checked; the store applies it under a row lock
// (internal/officers/builtin AskContractGate). Days are UTC.
// ---------------------------------------------------------------------------

// The modes.
const (
	AskContractWarn   = "warn"
	AskContractRefuse = "refuse"
)

// AskContractCleanDays is how many clean asking days move an officer from
// warn to refuse.
const AskContractCleanDays = 3

// AskContractState is one officer's rollout state (officer_defs.ask_contract*).
type AskContractState struct {
	Mode      string
	WarnUntil time.Time
	// CleanDays is how many FINISHED asking days in a row had no problem.
	CleanDays int
	// Day is the UTC date ("2006-01-02") of the asking day still open, ""
	// for none; DayDirty whether an ask on it had a problem.
	Day      string
	DayDirty bool
}

// NextAskContractState is st after an ask checked at now (violated: it had a
// problem), and the mode that ask is judged under. A refusing officer stays
// refusing. A day that ended is counted first (clean: one more; dirty: back
// to 0); then 3 clean days or now at or past WarnUntil (when set) flip the
// officer to refuse, and the ask is judged under refuse — it is not counted.
// Otherwise the ask is counted on today's day and judged under warn.
func NextAskContractState(st AskContractState, now time.Time, violated bool) (AskContractState, string) {
	if st.Mode == AskContractRefuse {
		return st, AskContractRefuse
	}
	st.Mode = AskContractWarn
	today := now.UTC().Format(time.DateOnly)
	// a day ENDED only when today is later (a clock read that moved back
	// never closes the open day)
	if st.Day != "" && st.Day < today {
		if st.DayDirty {
			st.CleanDays = 0
		} else {
			st.CleanDays++
		}
		st.Day, st.DayDirty = "", false
	}
	if st.CleanDays >= AskContractCleanDays || (!st.WarnUntil.IsZero() && !now.Before(st.WarnUntil)) {
		st.Mode = AskContractRefuse
		return st, AskContractRefuse
	}
	if st.Day == "" {
		st.Day = today
	}
	st.DayDirty = st.DayDirty || violated
	return st, AskContractWarn
}
