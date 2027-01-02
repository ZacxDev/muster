package server

import (
	"fmt"
	"log"
	"net/url"
	"strings"

	"github.com/ZacxDev/muster/internal/api"
	"github.com/ZacxDev/muster/internal/errlog"
	"github.com/ZacxDev/muster/internal/features"
	"github.com/ZacxDev/muster/internal/loopback"
)

// OPT-IN ERROR REPORTS (internal/errlog report.go; docs/errors.md), as this
// binary runs them: OFF unless MUSTER_ERROR_REPORT_URL is set.
// errorReportProblem is the ONE answer to "does this server send its error
// log anywhere", read by the builder and the banner alike, so the two cannot
// disagree.

// errorReportConfig reads the two settings: both empty is off; a URL needs
// the token, and must be https (or http to this machine's loopback, which
// never leaves it); a token alone is refused, since it does nothing.
func errorReportConfig(getenv func(string) string) (rawURL, token string, err error) {
	rawURL, token = strings.TrimSpace(getenv(envErrorReportURL)), strings.TrimSpace(getenv(envErrorReportToken))
	switch {
	case rawURL == "" && token == "":
		return "", "", nil
	case rawURL == "":
		return "", "", fmt.Errorf("%s is set but %s is not: set both to send error reports, or neither", envErrorReportToken, envErrorReportURL)
	case token == "":
		return "", "", fmt.Errorf("%s is set but %s is not: the intake's error-report access key is required", envErrorReportURL, envErrorReportToken)
	}
	u, perr := url.Parse(rawURL)
	if perr != nil || u.Host == "" || (u.Scheme != "https" && !(u.Scheme == "http" && loopback.Host(u.Hostname()))) {
		return "", "", fmt.Errorf("invalid %s: want an https URL (http only to this machine)", envErrorReportURL)
	}
	return rawURL, token, nil
}

// errorReportProblem is why this server sends no error reports, or "".
func errorReportProblem(c config, haveDB bool) string {
	switch {
	case c.ErrorReportURL == "":
		return envErrorReportURL + " is not set"
	case !haveDB:
		return "there is no database (" + envDatabase + ") to keep its error log in"
	}
	return ""
}

// errorReportTarget is the intake's host: never its path or the token.
func errorReportTarget(c config) string {
	if u, err := url.Parse(c.ErrorReportURL); err == nil && u.Host != "" {
		return u.Host
	}
	return "the configured intake"
}

// buildErrorReporter is the reporter, or nil when reporting is off: THE
// off-by-default guard (TestNoErrorReportIsSentUnlessTheURLIsSet).
func buildErrorReporter(c config, store errlog.Store, state errlog.StateStore, logger *log.Logger) *errlog.Reporter {
	if errorReportProblem(c, store != nil && state != nil) != "" {
		return nil
	}
	return &errlog.Reporter{URL: c.ErrorReportURL, Token: c.ErrorReportToken, Version: api.BuildVersion, Store: store, State: state,
		Logf: logger.Printf}
}

// errorReportStatus is the error-reports feature's state.
func errorReportStatus(c config, haveDB bool) features.Status {
	if why := errorReportProblem(c, haveDB); why != "" {
		return features.Status{State: features.Off, Reason: why}
	}
	return features.Status{State: features.On, Reason: "every 15 minutes to " + errorReportTarget(c) +
		": each new error's kind, code location, counts, versions and its normalised message, and a random install id (docs/errors.md)"}
}

// errorReportBannerLine is the boot banner's `error reports:` line.
func errorReportBannerLine(c config, haveDB bool) string {
	if why := errorReportProblem(c, haveDB); why != "" {
		return "error reports: OFF (" + why + ") — the error log stays on this server (docs/errors.md)"
	}
	return "error reports: ON — new error groups to " + errorReportTarget(c) +
		" (each error's kind, code location, counts, versions and its message with ids, paths and addresses removed, and a random install id; " +
		"no names, addresses or content). Unset " + envErrorReportURL + " to turn it off (docs/errors.md)"
}
