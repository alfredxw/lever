package builtin_test

import (
	"testing"

	"lever/internal/plugin"
	"lever/internal/plugin/builtin"
	"lever/internal/provider"
)

func TestBuiltinBotChannelPluginsMatchDrivers(t *testing.T) {
	plugins, err := builtin.Plugins()
	if err != nil {
		t.Fatalf("builtin.Plugins(): %v", err)
	}
	drivers := builtin.BotChannelDrivers()
	covered := map[string]bool{}
	for _, p := range plugins {
		for _, ch := range p.Manifest.Contributes.Channels {
			if ch.Driver != plugin.BotChannelStdioDriver {
				continue
			}
			if drivers[p.ID] == nil {
				t.Errorf("builtin bot channel plugin %q has no registered driver", p.ID)
			}
			covered[p.ID] = true
		}
	}
	for id := range drivers {
		if !covered[id] {
			t.Errorf("registered bot channel driver %q has no builtin plugin manifest", id)
		}
	}
}

func TestBuiltinProviderPluginsMatchDrivers(t *testing.T) {
	plugins, err := builtin.Plugins()
	if err != nil {
		t.Fatalf("builtin.Plugins(): %v", err)
	}

	registered := map[string]bool{}
	for _, typ := range provider.Types() {
		registered[typ.ID] = true
	}

	covered := map[string]bool{}
	for _, p := range plugins {
		for _, contrib := range p.Manifest.Contributes.Providers {
			if !registered[contrib.Driver] {
				t.Errorf("builtin plugin %q contribution %q references unregistered driver %q", p.ID, contrib.ID, contrib.Driver)
			}
			covered[contrib.Driver] = true
		}
	}

	for id := range registered {
		if !covered[id] {
			t.Errorf("registered driver %q has no builtin provider plugin manifest", id)
		}
	}
}
