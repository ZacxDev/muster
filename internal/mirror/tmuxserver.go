package mirror

import "regexp"

// tmuxServerPattern is a TmuxServer muster keeps: tmux's server pid and its
// start time (Unix seconds), each digits only.
var tmuxServerPattern = regexp.MustCompile(`^[0-9]{1,10}:[0-9]{1,20}$`)

// CleanTmuxServer is s as muster keeps a host's Msg.TmuxServer: "" for
// anything but "<pid>:<start time>".
func CleanTmuxServer(s string) string {
	if !tmuxServerPattern.MatchString(s) {
		return ""
	}
	return s
}
