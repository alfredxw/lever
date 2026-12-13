package provider

import (
	"testing"

	"lever/internal/cliops"
)

func TestAgentCLIWorkspaceRouteAllowlist(t *testing.T) {
	for _, c := range cliops.Commands {
		for _, method := range []string{"GET", "POST", "DELETE"} {
			if allowedAgentCLIRoute(method, "/ops/"+c.Key()) != (method == c.Method()) {
				t.Errorf("%s %s", method, c.Key())
			}
		}
	}
	for _, path := range []string{"/ops/", "/ops/unknown", "/ops/run.list/extra", "/ops/../api", "/ops/settings.set/"} {
		if allowedAgentCLIRoute("POST", path) || allowedAgentCLIRoute("GET", path) {
			t.Errorf("unexpected access: %s", path)
		}
	}
}
