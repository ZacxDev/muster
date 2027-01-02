package officers

import (
	"path"
	"strings"
)

// 🔴 IN A FILE OF ITS OWN: the Lander finds the changes to its checks with it, so this
// file is one of them (lander.DefaultGatePaths).

// SensitiveMatch reports whether repository path p matches sensitive-path
// pattern pat:
//
//   - pat ending in '/' is a directory: p is anywhere under it;
//   - pat holding a '/' is matched against the whole path (path.Match: `*`
//     never crosses a '/');
//   - pat with no '/' is matched against EVERY segment of p, so `*token*`
//     catches `internal/api/api_tokens.go` and `Dockerfile*` a Dockerfile in
//     any directory.
func SensitiveMatch(pat, p string) bool {
	if strings.HasSuffix(pat, "/") {
		return strings.HasPrefix(p, pat)
	}
	if strings.Contains(pat, "/") {
		ok, _ := path.Match(pat, p)
		return ok
	}
	for _, seg := range strings.Split(p, "/") {
		if ok, _ := path.Match(pat, seg); ok {
			return true
		}
	}
	return false
}
