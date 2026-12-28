// Package cliops describes the workspace operations shared by the CLI, relay and host.
// Routes are fixed at build time. Callers supply identifiers, never API paths.
package cliops

import "strings"

type Command struct {
	Name     string
	Required string
	Optional string
	// Empty routes use a CLI-specific projection. POST alone denotes a custom write.
	Route string
}

func (c Command) Key() string { return strings.ReplaceAll(c.Name, " ", ".") }
func (c Command) Method() string {
	if c.Route == "" || strings.HasPrefix(c.Route, "GET ") {
		return "GET"
	}
	return "POST"
}
func Find(key string) (Command, bool) {
	for _, c := range Commands {
		if c.Key() == key {
			return c, true
		}
	}
	return Command{}, false
}

const Settings = "delegation permissions questions auto-retry guardrails keep-awake change-actions starred-models"

var Commands = []Command{
	{"status", "", "", ""},
	{"whoami", "", "", ""},
	{"capabilities", "", "", ""},
	{"doctor", "", "agent provider footprints", ""},
	{"diagnostics footprints", "", "limit output", ""},
	{"stats", "", "period since scope tz refresh by", ""},
	{"search", "query", "agent chat kind scope", ""},
	{"run list", "", "agent chat session status since limit before", ""},
	{"run result", "id", "output", ""},
	{"run tree", "id", "", ""},
	{"run retry", "id", "command-id", "POST /api/runs/{id}/retry"},
	{"run cancel-retry", "id", "", "POST /api/runs/{id}/cancel-retry"},
	{"queue list", "", "agent chat session limit before", ""},
	{"queue remove", "id", "", "POST /api/runs/{id}/queue"},
	{"queue run-now", "id", "", "POST /api/runs/{id}/queue"},
	{"queue send", "id", "steer-run", "POST /api/runs/{id}/queue"},
	{"queue resume", "session", "", "POST /api/sessions/{id}/queue/resume"},
	{"request list", "", "agent chat run", ""},
	{"request get", "id", "", ""},
	{"inbox list", "", "", ""},
	{"decision answer", "id json", "", "POST /api/script/decisions/{id}/answer"},
	{"delegation list", "", "agent chat run limit before", ""},
	{"delegation get", "id", "", ""},
	{"delegation stop", "id", "", "POST /api/delegations/{id}/stop"},
	{"delegation remote-answer", "id json", "", "POST /api/delegations/remote/{id}/answer"},
	{"delegation remote-stop", "id", "", "POST /api/delegations/remote/{id}/stop"},
	{"chat get", "id", "before limit", "GET /api/chats/{id}"},
	{"chat rename", "id title", "", "PUT /api/chats/{id}/title"},
	{"topic page", "chat", "before limit", "GET /api/chats/{id}/topics/page"},
	{"topic get", "id", "", "GET /api/sessions/{id}"},
	{"topic rename", "chat id title", "", "PUT /api/chats/{id}/title"},
	{"session list", "chat", "before limit", ""},
	{"session get", "id", "", "GET /api/sessions/{id}"},
	{"session inherited", "id", "limit", "GET /api/sessions/{id}/inherited-runs"},
	{"session history", "id", "before limit", "GET /api/sessions/{id}/runs"},
	{"session fork", "id", "run working-copy", "POST /api/sessions/{id}/fork"},
	{"session read", "id sequence", "", "POST /api/sessions/read"},
	{"session clear", "id sequence", "", "POST /api/sessions/cleared"},
	{"session pin", "id", "", "POST /api/sessions/pinned"},
	{"session unpin", "id", "", "POST /api/sessions/pinned"},
	{"notes search", "query", "", ""},
	{"notes archive", "id", "directory", "PATCH /api/tasks/notes/{id}"},
	{"notes delete", "id", "directory", "PATCH /api/tasks/notes/{id}"},
	{"notes restore", "id", "directory", "PATCH /api/tasks/notes/{id}"},
	{"notes move", "id project", "", "POST"},
	{"memory get", "agent", "", "GET /api/agents/{id}/memory"},
	{"memory set", "agent json", "", "PUT /api/agents/{id}/memory"},
	{"memory review", "agent id action", "text", "POST /api/agents/{id}/memory/suggestions/{suggestionId}"},
	{"memory unignore", "agent json", "", "POST /api/agents/{id}/memory/ignored/remove"},
	{"memory auto-update", "agent json", "", "POST /api/agents/{id}/memory/auto-update"},
	{"providers discover", "", "", "GET /api/provider-candidates"},
	{"providers types", "", "", "GET /api/provider-types"},
	{"providers get", "id", "", ""},
	{"providers capabilities", "id", "", ""},
	{"providers test", "id", "", ""},
	{"providers usage", "id", "refresh", "GET /api/providers/{id}/usage"},
	{"providers add", "json", "", "POST /api/providers"},
	{"providers update", "id json", "", "POST /api/providers"},
	{"providers enable", "id", "", "POST"},
	{"providers disable", "id", "", "POST"},
	{"providers remove", "id", "", "DELETE /api/providers/{id}"},
	{"skills list", "", "", "GET /api/skills"},
	{"skills get", "id", "", ""},
	{"skills install", "directory", "", "POST /api/skills"},
	{"skills remove", "id", "", "DELETE /api/skills/{id}"},
	{"skills enable", "agent name", "", "POST"},
	{"skills disable", "agent name", "", "POST"},
	{"skills attach", "agent directory", "", "POST"},
	{"skills detach", "agent directory", "", "POST"},
	{"skills subscriptions", "", "", "GET /api/skill-subscriptions"},
	{"skills subscribe", "json", "", "POST /api/skill-subscriptions"},
	{"skills check", "id", "", "POST /api/skill-subscriptions/{id}/check"},
	{"skills unsubscribe", "id", "", "DELETE /api/skill-subscriptions/{id}"},
	{"skills update", "id", "", "POST /api/skill-subscriptions/{id}/sync"},
	{"mcp list", "", "", "GET /api/mcp-servers"},
	{"mcp discover", "", "", "GET /api/mcp-servers/discover"},
	{"mcp add", "json", "", "POST /api/mcp-servers"},
	{"mcp update", "id json", "", "PUT /api/mcp-servers/{id}"},
	{"mcp enable", "id", "", "PATCH /api/mcp-servers/{id}/enabled"},
	{"mcp disable", "id", "", "PATCH /api/mcp-servers/{id}/enabled"},
	{"mcp test", "id", "", "POST /api/mcp-servers/{id}/probe"},
	{"mcp remove", "id", "", "DELETE /api/mcp-servers/{id}"},
	{"plugins list", "", "", "GET /api/plugins"},
	{"plugins preview", "json", "", "POST /api/plugins/preview"},
	{"plugins preview-update", "id json", "", "POST /api/plugins/{id}/preview"},
	{"plugins apply", "preview", "", "POST /api/plugin-previews/{preview}/apply"},
	{"plugins discard", "preview", "", "DELETE /api/plugin-previews/{preview}"},
	{"plugins install", "json", "", "POST /api/plugins"},
	{"plugins enable", "id", "", "PUT /api/plugins/{id}"},
	{"plugins disable", "id", "", "PUT /api/plugins/{id}"},
	{"plugins check", "id", "", "GET /api/plugins/{id}/update"},
	{"plugins update", "id", "", "POST /api/plugins/{id}/auto-update"},
	{"plugins reload", "id", "", "POST /api/plugins/{id}/reload"},
	{"plugins remove", "id", "", "DELETE /api/plugins/{id}"},
	{"settings list", "", "", ""},
	{"settings get", "key", "", "GET /api/settings/{key}"},
	{"settings set", "key json", "", "PUT /api/settings/{key}"},
}
