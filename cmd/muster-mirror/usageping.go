package main

import (
	"context"
	"log"
	"runtime"

	"github.com/ZacxDev/muster/internal/mirrorpath"
	"github.com/ZacxDev/muster/internal/usageping"
)

// THE ANONYMOUS USAGE PING (internal/usageping; docs/usage-ping.md), as
// muster-mirror runs it: ON by default; -usage-ping=false,
// MUSTER_MIRROR_USAGE_PING=off or DO_NOT_TRACK=1 turns it off. Its install id
// is a random one kept in this user's muster-mirror config directory
// (mirrorpath.DefaultUsagePingFile), never derived from the host.

// usagePingDNT and usagePingDefaultURL, for the flags' help.
const (
	usagePingDNT        = usageping.DoNotTrackEnv
	usagePingDefaultURL = usageping.DefaultEndpoint
)

// usagePingDecision is whether this daemon sends, from the flag (when given
// on the command line) or else its variable and DO_NOT_TRACK. A malformed
// variable turns it OFF, logged: never fatal, and never on by mistake.
func usagePingDecision(flagSet, flagOn bool, getenv func(string) string) usageping.Decision {
	if flagSet {
		if flagOn {
			return usageping.Decision{On: true}
		}
		return usageping.Decision{Why: "-usage-ping=false"}
	}
	d, err := usageping.Decide(envUsagePing, getenv(envUsagePing), getenv(usageping.DoNotTrackEnv))
	if err != nil {
		return usageping.Decision{Why: err.Error() + ", which is not on or off"}
	}
	return d
}

// usagePinger is this daemon's heartbeat loop, or nil (and why) when off.
func usagePinger(d usageping.Decision, endpoint, stateFile string, getenv func(string) string, logger *log.Logger) (*usageping.Pinger, string) {
	switch {
	case !d.On:
		return nil, d.Why
	case e2eBackend != nil:
		return nil, "this is a browser-test build"
	case stateFile == "":
		return nil, "there is no user config directory to keep its random install id in"
	}
	deploy := usageping.Deploy(getenv, false)
	return &usageping.Pinger{
		Endpoint: endpoint,
		Store:    &usageping.File{Path: stateFile},
		Logger:   logger,
		Build: func(context.Context) usageping.Payload {
			return usageping.Payload{Kind: usageping.KindMirror, Version: buildRevision, Deploy: deploy, OS: runtime.GOOS, Arch: runtime.GOARCH}
		},
	}, ""
}

// startUsagePing logs the heartbeat's state and, when on, runs it in the
// background until ctx ends.
func startUsagePing(ctx context.Context, d usageping.Decision, endpoint string, getenv func(string) string, logger *log.Logger) {
	p, why := usagePinger(d, endpoint, mirrorpath.DefaultUsagePingFile(), getenv, logger)
	if p == nil {
		logger.Printf("muster-mirror: usage ping OFF (%s): nothing is sent (docs/usage-ping.md)", why)
		return
	}
	logger.Printf("muster-mirror: usage ping ON — once a day, an anonymous heartbeat (a random install id, version, OS/arch; "+
		"no names, addresses or content); turn it off with -usage-ping=false, %s=off or %s=1 (docs/usage-ping.md)", envUsagePing, usageping.DoNotTrackEnv)
	go p.Run(ctx)
}
