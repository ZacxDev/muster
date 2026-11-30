package server

// memoBase is a configuration that validates with nothing optional set: the
// shared base of the config tests. (The name is historical: it was first the
// base of the memo relay's config tests; the relay has been removed.)
func memoBase() config {
	return config{Database: "postgres://x/y", Standalone: true, AgentProvisioner: provisionerNone, AgentGateway: gatewayNone,
		HookToken: fixtureHookToken}
}
