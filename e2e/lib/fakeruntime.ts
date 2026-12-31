// The server a spec's fake agent runtime runs on.
import http from 'node:http';

// createFakeRuntime is http.createServer for a runtime muster sends turns to,
// with idle connections kept open.
//
// Node closes a connection left idle for its keepAliveTimeout (5 s), and a turn
// sent on it at that moment is lost: a turn is a POST, which is not sent again.
// That was a fault of muster's too, with the gateway kind's runtime, itself a
// Node server; muster now drops an idle connection first (internal/runtimehttp,
// whose test is TestATurnAfterAnIdleGapIsNotLostToTheRuntimesClose). A spec is
// not where that is tested, so its fake never hangs up on a turn.
export function createFakeRuntime(handler: http.RequestListener): http.Server {
  return http.createServer({ keepAliveTimeout: 0 }, handler);
}
