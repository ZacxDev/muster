package errlog

import (
	"regexp"
	"strings"
)

// SCRUBBING: what an error's text may be once it LEAVES the install — `muster
// errors export`, and opt-in reporting. THE ONE FUNCTION, Scrub, both call.
//
// 🔴 AN ALLOW-LIST, NOT A LIST OF THINGS TO REMOVE. A message is the redacted
// text Normalise has already stripped of URLs, addresses, paths, ids and
// numbers; Scrub then keeps a word ONLY when it is known to be safe — one of
// muster's, Go's or the browser's error words (scrubVocabulary), a placeholder
// Normalise wrote, or punctuation — and replaces every other word with
// ScrubMark. So a host name, a user name, a session name, a database, a
// product name nobody listed, a Windows path, a compressed IPv6 address, an
// error's quoted input: none of them is a word of the vocabulary, so none
// survives, without a pattern for each. A word joined by '.', '=', '-', '_',
// '/', '\', '@' or ':' inside is never a vocabulary word (a dotted name, a
// key=value, a path), so it is replaced whole.
//
// 🔴 AND THE WORD AFTER A NAMING WORD IS REPLACED EVEN WHEN IT IS IN THE
// VOCABULARY: a user called "admin", a session called "main" or a database
// called "test" are names there (scrubNamers: "user", "session", "lookup", …).
//
// The cost is that an unusual but harmless word also becomes ScrubMark. That
// is the trade: the local error log keeps the full redacted text for the
// install's own admin; only what leaves is scrubbed.

// ScrubMark replaces every word Scrub does not keep.
const ScrubMark = "<x>"

// scrubVocabulary is every word Scrub keeps, lower case: the words of Go's
// standard library errors, Postgres's, tmux's, the browser's and muster's own.
var scrubVocabulary = func() map[string]bool {
	m := map[string]bool{}
	// Every naming word is a word of the vocabulary too: it is the NEXT word
	// that is replaced.
	for w := range scrubNamers {
		m[w] = true
	}
	for _, w := range strings.Fields(`
a an the and or not no nor of to in on at by for from with without into onto as is are was were be been being
has have had do does did can can't cannot could couldn't would should will won't isn't aren't wasn't doesn't don't didn't
it its this that these those there here than then which what when where who whom whose how why all any some none each every
other another one two only also again still yet more most less least too very just already
error errors err failed fail failure fails failing panic panicked recovered fatal warning invalid unknown unexpected
unsupported unavailable unreachable unauthorized forbidden refused reset denied exceeded expired closed closing close
canceled cancelled timeout timed out deadline context exceeded broken pipe peer connection connections connect connected
connecting dial dialing dialed read reading write writing wrote accept listen listening bind address addresses network
tcp udp unix ip ipv4 ipv6 dns lookup resolve resolving resolution name names server servers client clients misbehaving
temporary temporarily permanent such file files directory directories dir path paths permission permissions exist exists
existed found missing empty full too large long short many few bytes byte size limit limits quota eof i/o io
handshake tls certificate certificates x509 signed authority valid expired verify verification chain trust trusted
get post put patch delete head options http https status code response request requests body header headers method route routes redirect redirects proxy
gateway bad internal service ok created accepted conflict gone teapot payload entity
json xml yaml decode decoding encode encoding encoded unmarshal marshal parse parsing parsed syntax token tokens
character characters literal value values field fields type types struct map slice array string strings number numbers int
integer float bool boolean object objects key keys index indexes range length capacity bounds nil null undefined pointer
dereference memory segmentation violation signal runtime goroutine goroutines deadlock deadlocked asleep stack overflow
assignment entry concurrent iteration send channel channels closed sending receive receiving
sql database databases relation column columns table tables row rows constraint violates unique duplicate foreign primary
key value transaction transactions rollback commit committed serialization serialize lock locked locks waiting statement
authentication password passwords role roles user users owner privilege privileges policy policies schema migration
migrations migrate pool pooled acquire acquired idle query queries prepared conn
tmux pane panes window windows session sessions client running run runs started start starting stop stopped stopping
exit exited status killed kill command commands process processes executable executables pid
can't find no server picker question questions answer answers typed typing paste pasted pasting keys key screen
terminal attach attached detach detached view views stream streams watch watching tunnel host hosts mirror
token tokens hook hooks scope scopes credential credentials secret secrets account accounts login logout sign signed
agent agents chief officer officers task tasks job jobs queue queued plugin plugins page pages upload uploads
claude code opencode muster git github repository repositories branch branches commit worktree
typeerror referenceerror syntaxerror rangeerror evalerror urierror aggregateerror domexception aborterror notallowederror
networkerror securityerror quotaexceedederror invalidstateerror notfounderror unhandledrejection
properties property reading setting function defined constructor iterable callable position unterminated
fetch fetched load loaded loading resource resources operation aborted abort aborting promise rejected rejection
something went wrong while during after before over under because since until unless
answered returned return returns got want wanted expected expecting received gave give given use used using
has does be new old same different instead unknown nothing else more less one
`) {
		m[w] = true
	}
	return m
}()

// scrubNamers are the words whose NEXT word is a name, replaced whatever it
// is: a user, a session, a host, a database, a file, a lookup's target.
var scrubNamers = map[string]bool{
	"user": true, "users": true, "username": true, "login": true, "role": true, "owner": true, "account": true,
	"session": true, "host": true, "hostname": true, "lookup": true, "database": true, "db": true, "dbname": true,
	"schema": true, "relation": true, "table": true, "column": true, "open": true, "stat": true, "named": true,
	"repository": true, "repo": true, "branch": true, "project": true, "team": true, "email": true,
}

// scrubPlaceholder is a placeholder Normalise writes, optionally with a short
// unit after it ("<n>s", "<n>ms").
var scrubPlaceholder = regexp.MustCompile(`^(?:<(?:n|hex|id|addr|path|url|email|x)>)+(?:ms|s|m|h|kb|mb|gb|b|x|th|st|nd|rd)?$`)

// scrubEdge is the punctuation a word may carry at either end and keep.
const scrubEdge = "()[]{}\"'`,;:!?.…"

// Scrub is message as it may leave the install: Normalise'd, then every word
// that is not a known-safe word replaced by ScrubMark (see the file comment).
// It is meant for text that has already been redacted (the store's).
func Scrub(message string) string {
	words := strings.Fields(Normalise(RedactMessage(message)))
	out := make([]string, 0, len(words))
	nameNext := false
	for _, w := range words {
		core := strings.Trim(w, scrubEdge)
		if core == "" { // punctuation alone (a quoted value Normalise emptied): the name, if one was due
			out = append(out, w)
			nameNext = false
			continue
		}
		lead := w[:strings.Index(w, core)]
		trail := w[len(lead)+len(core):]
		lower := strings.ToLower(core)
		keep := scrubPlaceholder.MatchString(lower) || (scrubVocabulary[lower] && !nameNext) || core == "«redacted»" || core == "-" || core == "->" || core == "="
		if !keep {
			core = ScrubMark
		}
		out = append(out, lead+core+trail)
		// A naming word names the NEXT word, unless it ends its clause.
		nameNext = scrubNamers[lower] && !strings.ContainsAny(trail, ",;.)") && keep
		if strings.HasSuffix(trail, ":") && scrubNamers[lower] {
			nameNext = true
		}
	}
	return strings.Join(out, " ")
}
