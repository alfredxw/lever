package model

// PluginSource represents a configured plugin registry or discovery feed.
type PluginSource struct {
	ID           string `json:"id"`
	Name         string `json:"name"`
	Kind         string `json:"kind" tstype:"'official' | 'git' | 'https' | 'github-topic'"`
	Spec         string `json:"spec"`
	Ref          string `json:"ref,omitempty"`
	Builtin      bool   `json:"builtin,omitempty"`
	Enabled      bool   `json:"enabled"`
	AuthMode     string `json:"authMode" tstype:"'none' | 'git' | 'token' | 'optional-token'"`
	HasToken     bool   `json:"hasToken,omitempty"`
	PublicKey    string `json:"publicKey,omitempty"`
	SignedState  string `json:"signedState,omitempty" tstype:"'' | 'verified' | 'unsigned' | 'invalid'"`
	LastSyncedAt string `json:"lastSyncedAt,omitempty"`
	LastError    string `json:"lastError,omitempty"`
	ErrorKind    string `json:"errorKind,omitempty" tstype:"'' | 'rate_limit' | 'auth' | 'network' | 'invalid'"`
	PluginCount  int    `json:"pluginCount"`
}

// PluginCatalogItem describes a discoverable plugin returned by a PluginSource.
// Installing or updating an item always runs through PreviewPlugin before apply.
type PluginCatalogItem struct {
	SourceID      string   `json:"sourceId"`
	SourceName    string   `json:"sourceName"`
	SourceKind    string   `json:"sourceKind" tstype:"'official' | 'git' | 'https' | 'github-topic'"`
	ID            string   `json:"id"`
	Name          string   `json:"name"`
	Version       string   `json:"version"`
	Description   string   `json:"description,omitempty"`
	Author        string   `json:"author,omitempty"`
	Homepage      string   `json:"homepage,omitempty"`
	Tags          []string `json:"tags,omitempty"`
	Capabilities  []string `json:"capabilities"`
	PrimaryKind   string   `json:"primaryKind"`
	RepoURL       string   `json:"repoUrl"`
	Path          string   `json:"path,omitempty"`
	Ref           string   `json:"ref,omitempty"`
	Commit        string   `json:"commit,omitempty"`
	Tree          string   `json:"tree,omitempty"`
	Stars         *int     `json:"stars,omitempty"`
	UpdatedAt     string   `json:"updatedAt,omitempty"`
	Featured      bool     `json:"featured,omitempty"`
	Trust         string   `json:"trust" tstype:"'official' | 'intranet' | 'verified' | 'community'"`
	Permissions   []string `json:"permissions,omitempty"`
	HasLocalExec  bool     `json:"hasLocalExec,omitempty"`
	ReadmeSummary string   `json:"readmeSummary,omitempty"`
}

// PluginMarketSettings controls discovery caching and mirror acceleration.
type PluginMarketSettings struct {
	ChinaMirror  bool   `json:"chinaMirror"`
	SyncInterval string `json:"syncInterval" tstype:"'1h' | '6h' | '24h' | 'manual'"`
}

// PluginMarketCatalog is the unified response for the plugin marketplace view.
type PluginMarketCatalog struct {
	Sources  []PluginSource       `json:"sources"`
	Items    []PluginCatalogItem  `json:"items"`
	Settings PluginMarketSettings `json:"settings"`
}

// PluginSourceInput creates a new custom plugin source.
type PluginSourceInput struct {
	Spec      string `json:"spec"`
	Name      string `json:"name,omitempty"`
	Ref       string `json:"ref,omitempty"`
	Token     string `json:"token,omitempty"`
	PublicKey string `json:"publicKey,omitempty"`
}

// PluginSourceUpdateInput updates an existing plugin source.
type PluginSourceUpdateInput struct {
	Name      *string `json:"name,omitempty"`
	Enabled   *bool   `json:"enabled,omitempty"`
	Ref       *string `json:"ref,omitempty"`
	Token     *string `json:"token,omitempty"`
	PublicKey *string `json:"publicKey,omitempty"`
}
