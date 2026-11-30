//go:build muster_client_only || windows

package main

// builtinRoles is empty in the client-only build and on Windows: `muster
// server`, `muster host` and the argv[0] names answer with roleAbsent
// (roles.go). See roles_full.go for why each build leaves the roles out.
func builtinRoles() map[string]roleMain { return nil }
