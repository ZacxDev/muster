package server

import (
	"context"
	"log"
	"net/url"
	"runtime"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/ZacxDev/muster/internal/api"
	"github.com/ZacxDev/muster/internal/features"
	"github.com/ZacxDev/muster/internal/mirror"
	"github.com/ZacxDev/muster/internal/usageping"
)

// THE ANONYMOUS USAGE PING (internal/usageping; docs/usage-ping.md), as this
// binary runs it: ON by default, with a database to keep its random install id
// in; MUSTER_USAGE_PING=off or DO_NOT_TRACK turns it off. usagePingProblem is
// the ONE answer to "does this server send", read by the builder, the feature
// registry and the banner alike, so the three cannot disagree.

// usagePingProblem is why this server sends no heartbeat, or "".
func usagePingProblem(c config, haveDB bool) string {
	switch {
	case !c.UsagePing.On && c.UsagePing.Why != "":
		return c.UsagePing.Why
	case !c.UsagePing.On:
		// A config loadConfig did not build (a test's literal): undecided
		// reads as off, never as on.
		return envUsagePing + " is off"
	case !haveDB:
		return "there is no database (" + envDatabase + ") to keep its random install id in"
	}
	return ""
}

// usagePingTarget is the collector's host, for the banner and the registry:
// the host only, never a path or query a self-hosted URL might carry.
func usagePingTarget(c config) string {
	raw := c.UsagePingURL
	if raw == "" {
		raw = usageping.DefaultEndpoint
	}
	if u, err := url.Parse(raw); err == nil && u.Host != "" {
		return u.Host
	}
	return "the configured collector"
}

// usagePingStore is where the install id is kept: the database, or nil
// (no database, so no heartbeat).
func usagePingStore(pool *pgxpool.Pool) usageping.Store {
	if pool == nil {
		return nil
	}
	return usageping.NewPG(pool)
}

// buildUsagePinger is the heartbeat's loop, or nil when it is off. store is
// usagePingStore's; hub is the mirror's hub (nil without mirrored sessions):
// its counts are the payload's two bands.
func buildUsagePinger(c config, store usageping.Store, hub *mirror.Hub, logger *log.Logger) *usageping.Pinger {
	if usagePingProblem(c, store != nil) != "" {
		return nil
	}
	return &usageping.Pinger{
		Endpoint: c.UsagePingURL,
		Store:    store,
		Logger:   logger,
		Build:    func(context.Context) usageping.Payload { return serverUsagePayload(c, hub) },
	}
}

// serverUsagePayload is this server's heartbeat, but for the install id.
func serverUsagePayload(c config, hub *mirror.Hub) usageping.Payload {
	hosts, agents := 0, 0
	if hub != nil {
		hosts, agents = hub.UsageCounts()
	}
	return usageping.Payload{Kind: usageping.KindServer, Version: api.BuildVersion, Deploy: c.UsagePingDeploy,
		OS: runtime.GOOS, Arch: runtime.GOARCH, Hosts: usageping.Band(hosts), Agents: usageping.Band(agents)}
}

// usagePingStatus is the usage-ping feature's state.
func usagePingStatus(c config, haveDB bool) features.Status {
	if why := usagePingProblem(c, haveDB); why != "" {
		return features.Status{State: features.Off, Reason: why}
	}
	return features.Status{State: features.On, Reason: "once a day to " + usagePingTarget(c) +
		": a random install id, the version, deploy mode, OS and banded host and agent counts; " +
		envUsagePing + "=off turns it off (docs/usage-ping.md)"}
}

// usagePingBannerLine is the boot banner's `usage ping:` line.
func usagePingBannerLine(c config, haveDB bool) string {
	if why := usagePingProblem(c, haveDB); why != "" {
		return "usage ping: OFF (" + why + ") — nothing is sent (docs/usage-ping.md)"
	}
	return "usage ping: ON — once a day, an anonymous heartbeat to " + usagePingTarget(c) +
		" (a random install id, version, deploy mode " + c.UsagePingDeploy + ", OS/arch, banded host and agent counts; " +
		"no names, addresses or content). Turn it off with " + envUsagePing + "=off or " + usageping.DoNotTrackEnv +
		"=1 (docs/usage-ping.md)"
}
