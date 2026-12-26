package mirror

import "regexp"

// buildPattern is a muster-mirror build as Msg.Build carries it: a release
// ("0.413.0", "v0.413.0"), a pre-release or local suffix, or "dev". Bounded,
// and no character a page would have to escape.
var buildPattern = regexp.MustCompile(`^[0-9A-Za-z][0-9A-Za-z.+_-]{0,63}$`)

// CleanBuild is s as muster keeps a host's Msg.Build: "" for anything that is
// not a build string. A host's word, kept for display only.
func CleanBuild(s string) string {
	if !buildPattern.MatchString(s) {
		return ""
	}
	return s
}
