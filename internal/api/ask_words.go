package api

import (
	"github.com/ZacxDev/muster/internal/askattempt"
	"github.com/ZacxDev/muster/internal/asklog"
	"github.com/ZacxDev/muster/internal/mirror"
)

// askWords is what muster says of an ask that a window of one runtime names
// (mirror.RuntimeSpec.PendingNamesAsk), and the names its logs know that runtime by.
type askWords struct {
	// agent is who asks, on the card.
	agent string
	// noRelay: the host does not pass answers on. cardNoForms: it cannot send the
	// whole question.
	noRelay, cardNoForms string
	// answered and the rest are how an answer went: taken; no longer waited on; not
	// delivered; delivered with no word back; not an answer it takes.
	answered, gone, unreach, unknown, refused string
	// reason goes before the agent's own words for why it asks, "" for nothing.
	reason string
	// permissionNote and questionNote are what the terminal does meanwhile, "" for
	// the card's usual line: that it shows this question too.
	permissionNote, questionNote string
	// inTerminal and questionInTerminal: why what the terminal shows is answered
	// there (RuntimeSpec.WaitsUnnamed).
	inTerminal, questionInTerminal string
	// folder, sandboxed and unsandboxed: what a command's row says beside its buttons.
	folder, sandboxed, unsandboxed string

	attempt                                string // askattempt's runtime
	logRuntime, logQuestion, logPermission string // asklog's
}

// terminal is the card's line on the terminal for an ask of kind.
func (w askWords) terminal(kind string) string {
	if kind == mirror.PendingPermission {
		return w.permissionNote
	}
	return w.questionNote
}

// The words that are the same for every runtime.
const (
	// openCodeTerminalText: the ask is not one muster answers (a multi-select, a
	// free-text form, too many options, a host that cannot name it).
	openCodeTerminalText = "muster can't answer this one from here: answer it in the terminal."
	// openCodeViewText: a question muster answers in the session's view, not with a
	// button here; askViewCommandText the same for a command.
	openCodeViewText   = "Open the session to answer it: its view shows the whole question."
	askViewCommandText = "Open the session to answer it: its view shows the whole command."
	// openCodeOfflineText: the host is offline.
	openCodeOfflineText = "The host is offline: answer it in the terminal."
)

var runtimeAskWords = map[string]askWords{
	mirror.RuntimeOpenCode: {
		agent:       "opencode",
		noRelay:     "This host's muster-mirror is read-only (not -interactive), so this can't be answered from here: answer it in the terminal.",
		cardNoForms: "This host's muster-mirror can't show this opencode question here — update it, or answer in the terminal.",
		answered:    "Answered here: opencode took the answer.",
		gone:        "opencode is no longer waiting on that (it was answered in the terminal, or the turn ended). Nothing was answered here.",
		unreach:     "muster could not reach the opencode server on that host, so nothing was answered: answer it in the terminal.",
		unknown:     "muster sent the answer but did not hear back: it may have been answered. Check the terminal before answering again.",
		refused:     "opencode refused that answer: the question can't take that value. Nothing was answered, and it is still waiting: answer it in the terminal.",
		attempt:     askattempt.RuntimeOpenCode,
		logRuntime:  asklog.RuntimeOpenCode, logQuestion: asklog.KindOpenCodeQuestion, logPermission: asklog.KindOpenCodePermission,
	},
	mirror.RuntimeCodex: {
		agent:       "Codex",
		noRelay:     "This host's muster-mirror is read-only (not -interactive), so this can't be answered from here: answer it in the terminal.",
		cardNoForms: "muster can't show this whole, so it can't be answered here.",
		answered:    "Answered here: Codex has your answer.",
		gone:        "Codex is no longer waiting on that here (its terminal asks now, it was answered there, or the turn ended). Nothing was answered here.",
		unreach:     "muster could not reach that Codex, so nothing was answered: answer it in the terminal.",
		unknown:     "muster passed the answer on but did not hear back: Codex may have it. Check the terminal before answering again.",
		refused:     "That answer was not sent: it is not one this question takes, or it looks like it holds a password or a key. It is still waiting.",
		reason:      "Codex says: ",
		permissionNote: "Codex's terminal is waiting for your answer here. " +
			"Press any key there (not Esc, which stops the turn) and it asks in the terminal instead.",
		questionNote: "Codex reads your answer when it next takes a message. Its terminal may show this question too.",
		inTerminal:   "Codex is asking this in its terminal now, and only the terminal can answer it.",
		questionInTerminal: "muster has no form for an answer to this question. " +
			"Write your answer as a message to this session: in its terminal, or here if this computer lets muster reply to Codex.",
		folder:      "Folder, as Codex gives it: ",
		sandboxed:   "Codex doesn't ask to leave its sandbox for it.",
		unsandboxed: "It would run outside Codex's sandbox, with everything the user it runs as can reach.",
		attempt:     askattempt.RuntimeCodex,
		logRuntime:  asklog.RuntimeCodex, logQuestion: asklog.KindCodexQuestion, logPermission: asklog.KindCodexPermission,
	},
}

// askWordsOf is the words of runtime's asks.
func askWordsOf(runtime string) askWords { return runtimeAskWords[runtime] }
