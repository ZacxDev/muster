package api

import (
	"context"

	"github.com/jackc/pgx/v5"

	"github.com/ZacxDev/muster/internal/plugins"
)

// liveOfficerLink is a plugins.OfficerLink for fixtures that wire no officer
// store (newDraftToolFixture) but file an officer's outbound drafts through
// the plugin store directly. It says the officer is LIVE — the one thing
// such a fixture needs, now that a store with no link refuses to file or
// claim an officer's draft (the shadow-mode read fails closed) — and
// otherwise answers as an unwired store did: no officer to enqueue to, wait
// on or record engagement for, a reply reaching no recorded person.
type liveOfficerLink struct{}

var _ plugins.OfficerLink = liveOfficerLink{}

func (liveOfficerLink) Defined(context.Context, int64, string) (bool, error) { return false, nil }
func (liveOfficerLink) ShadowTx(context.Context, pgx.Tx, int64, string) (bool, error) {
	return false, nil
}
func (liveOfficerLink) EnqueueTx(context.Context, pgx.Tx, int64, plugins.OfficerItem) (int64, error) {
	return 0, plugins.ErrOfficerUnavailable
}
func (liveOfficerLink) WaitOnDraftTx(context.Context, pgx.Tx, int64, string, int64, string) error {
	return plugins.ErrOfficerUnavailable
}
func (liveOfficerLink) DraftEndedTx(context.Context, pgx.Tx, plugins.Draft, plugins.OutboundEnd) error {
	return nil
}
func (liveOfficerLink) EngagementTx(context.Context, pgx.Tx, int64, plugins.Engagement) (plugins.EngagementRecorded, error) {
	return plugins.EngagementRecorded{}, plugins.ErrOfficerUnavailable
}
func (liveOfficerLink) OutreachTx(_ context.Context, _ pgx.Tx, _ int64, o plugins.Outreach) (plugins.OutreachResolved, error) {
	if o.Kind == plugins.TargetReply {
		return plugins.OutreachResolved{}, nil
	}
	return plugins.OutreachResolved{}, plugins.ErrOfficerUnavailable
}
func (liveOfficerLink) ContactBlockedTx(context.Context, pgx.Tx, int64, int64) (string, error) {
	return "", nil
}
func (liveOfficerLink) OutreachSentTx(context.Context, pgx.Tx, plugins.Draft) error  { return nil }
func (liveOfficerLink) RetryTakeOverTx(context.Context, pgx.Tx, plugins.Draft) error { return nil }
