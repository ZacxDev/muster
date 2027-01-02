package db

import (
	"context"
	"strconv"
)

// settingGrant is the session share GRANT a request acts through (migration
// 0212's grant policies), "" for none. Spelled once; 0212 spells it in SQL.
const settingGrant = "muster.grant"

// shareGrantKey carries the grant id WithShareGrant named.
type shareGrantKey struct{}

// WithShareGrant is ctx acting through full-access session share grant id:
// every acquire under it sets muster.grant, which the grant policies on
// attention_asks require (0212's muster_grant_asks), so a person's grant
// reaches its session's questions ONLY on the shared session's own page —
// never on their own Attention, the MCP tools, or any other reader, which run
// without it.
//
// 🔴 ONE CALLER: internal/api's sharedGrantCtx, on /shared/{id}'s routes,
// after the grant was read as the caller's own and live. The policies check
// redeemed_by = muster.uid as well, so a grant id that is not the caller's
// reaches nothing.
func WithShareGrant(ctx context.Context, id int64) context.Context {
	return context.WithValue(ctx, shareGrantKey{}, id)
}

// grantSetting is what one acquire under ctx sets muster.grant to: the grant
// WithShareGrant named, or "" — ALWAYS written, like muster.uid, so a pooled
// connection never carries one request's grant into another's.
func grantSetting(ctx context.Context) string {
	if id, ok := ctx.Value(shareGrantKey{}).(int64); ok && id > 0 {
		return strconv.FormatInt(id, 10)
	}
	return ""
}
