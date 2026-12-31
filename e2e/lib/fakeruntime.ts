// The server a spec's fake agent runtime runs on.
import http from 'node:http';

// createFakeRuntime is http.createServer for a runtime muster sends turns to,
// with idle connections kept open.
//
// 🔴 NODE CLOSES A CONNECTION LEFT IDLE FOR ITS keepAliveTimeout (5 s), AND A
// TURN SENT AS IT CLOSES IS LOST. muster keeps its connection to a runtime and
// sends the next turn on it; a turn is a POST, which Go does not send again by
// itself. The turn failed with "connection reset by peer" or "broken pipe", and
// a spec waiting for its answer failed with it. Forced with the gap between two
// turns swept across the timeout: 288 of 4000 failed, and 0 of 4000 with it
// off. The real runtime (cmd/ccd) sets no idle timeout, so 0 is also what a
// spec should run against.
export function createFakeRuntime(handler: http.RequestListener): http.Server {
  return http.createServer({ keepAliveTimeout: 0 }, handler);
}
