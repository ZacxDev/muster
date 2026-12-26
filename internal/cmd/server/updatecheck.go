package server

import (
	"log"
	"net/url"

	"github.com/ZacxDev/muster/internal/features"
	"github.com/ZacxDev/muster/internal/updatecheck"
	"github.com/ZacxDev/muster/internal/usageping"
)

// THE UPDATE CHECK (internal/updatecheck; docs/upgrading.md), as this binary
// runs it: ON by default; MUSTER_UPDATE_CHECK=off or DO_NOT_TRACK turns it
// off. updateCheckProblem is the ONE answer to "does this server ask", read by
// the builder, the feature registry and the banner alike, so the three cannot
// disagree.

// updateCheckProblem is why this server does not ask GitHub for the latest
// release, or "".
func updateCheckProblem(c config) string {
	switch {
	case !c.UpdateCheck.On && c.UpdateCheck.Why != "":
		return c.UpdateCheck.Why
	case !c.UpdateCheck.On:
		// A config loadConfig did not build (a test's literal): undecided
		// reads as off, never as on.
		return envUpdateCheck + " is off"
	}
	return ""
}

// updateCheckTarget is the host asked, for the banner and the registry.
func updateCheckTarget(c config) string {
	raw := c.UpdateCheckURL
	if raw == "" {
		raw = updatecheck.LatestURL
	}
	if u, err := url.Parse(raw); err == nil && u.Host != "" {
		return u.Host
	}
	return "the configured address"
}

// buildUpdateChecker is the check's loop, or nil when it is off.
func buildUpdateChecker(c config, logger *log.Logger) *updatecheck.Checker {
	if updateCheckProblem(c) != "" {
		return nil
	}
	return &updatecheck.Checker{URL: c.UpdateCheckURL, Logger: logger}
}

// updateCheckStatus is the update-check feature's state.
func updateCheckStatus(c config) features.Status {
	if why := updateCheckProblem(c); why != "" {
		return features.Status{State: features.Off, Reason: why + ": muster still shows its own version, and never says a newer one is out"}
	}
	return features.Status{State: features.On, Reason: "every 6 hours, a plain request to " + updateCheckTarget(c) +
		" for the latest release (nothing about this install is sent); " + envUpdateCheck + "=off turns it off (docs/upgrading.md)"}
}

// updateCheckBannerLine is the boot banner's `update check:` line.
func updateCheckBannerLine(c config) string {
	if why := updateCheckProblem(c); why != "" {
		return "update check: OFF (" + why + ") — muster never asks whether a newer release is out (docs/upgrading.md)"
	}
	return "update check: ON — every 6 hours, and once shortly after start, a plain request to " + updateCheckTarget(c) +
		" for muster's latest release; nothing about this install is sent. Turn it off with " + envUpdateCheck + "=off or " +
		usageping.DoNotTrackEnv + "=1 (docs/upgrading.md)"
}
