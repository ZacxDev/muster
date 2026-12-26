package ui

import (
	"strings"
	"testing"
)

// TestRefusedWordsAreMadeInOnePlace: a refused message's words — on its
// bubble and beside its buttons — come from the one helper
// (pendingFailedWordsJS), which leaves a reason that already says "Not sent"
// as it is. Before, both sites put "Not sent: " in front of every reason, and
// the server's own reasons begin with it, so a bubble read "Not sent: Not
// sent: muster-mirror could not find Claude Code's input box…". What the
// words read in a browser is e2e/tests/optimistic-send.spec.ts's.
func TestRefusedWordsAreMadeInOnePlace(t *testing.T) {
	js := mirrorComposerJS
	if !strings.Contains(js, "var failedWords = "+pendingFailedWordsJS+";") {
		t.Fatal("the composer's script does not define failedWords from pendingFailedWordsJS")
	}
	if n := strings.Count(js, "failedWords(p.reason)"); n != 2 {
		t.Errorf("failedWords(p.reason) is called %d times, want 2 (the bubble, and the line beside its buttons)", n)
	}
	// Every "Not sent" the script says is the helper's: no site joins it to a
	// reason on its own.
	if n, in := strings.Count(js, `"Not sent`), strings.Count(pendingFailedWordsJS, `"Not sent`); n != in || in != 3 {
		t.Errorf(`the script says "Not sent %d times and the helper %d; want 3 and 3 (all of them the helper's)`, n, in)
	}
	want := `function (reason) {
    if (!reason) return "Not sent";
    if (reason.indexOf("Not sent") === 0) return reason;
    return "Not sent: " + reason;
  }`
	if pendingFailedWordsJS != want {
		t.Errorf("pendingFailedWordsJS =\n%s\nwant\n%s", pendingFailedWordsJS, want)
	}
}
