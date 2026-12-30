package app

import (
	"testing"

	"lever/internal/model"
	"lever/internal/provider"
)

func TestCachedCatalogCommandRefsDuringDiscovery(t *testing.T) {
	config := model.Provider{ID: "test", Type: "antigravity"}
	key := catalogKey{config.ID, provider.ConfigurationDirectory(config), t.TempDir()}
	entry := &catalogEntry{loading: &catalogLoad{done: make(chan struct{})}}
	a := &App{catalogs: map[catalogKey]*catalogEntry{key: entry}}

	if refs := a.cachedCatalogCommandRefs(config, key.cwd); len(refs) != 0 {
		t.Fatalf("initial discovery returned commands: %v", refs)
	}
	if !a.mu.TryLock() {
		t.Fatal("suggestions left the app locked")
	}
	entry.value = &model.Catalog{Commands: []model.NativeCommand{{Name: "review"}}}
	a.mu.Unlock()

	// During a refresh the previous commands are still usable.
	refs := a.cachedCatalogCommandRefs(config, key.cwd)
	if len(refs) != 1 || refs[0].Name != "review" || refs[0].Provider != config.ID {
		t.Fatalf("cached commands during refresh: %v", refs)
	}
}
