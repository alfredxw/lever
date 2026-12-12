package model

import "encoding/json"

type ViewContribution struct {
	ID             string       `json:"id"`
	Title          string       `json:"title"`
	Surface        string       `json:"surface" tstype:"'primary' | 'workspaceTab'"`
	Icon           string       `json:"icon,omitempty"`
	Entry          string       `json:"entry"`
	Backend        *ViewBackend `json:"backend,omitempty"`
	Permissions    []string     `json:"permissions,omitempty"`
	ConnectOrigins []string     `json:"connectOrigins,omitempty"`
}

type ViewBackend struct {
	Driver         string `json:"driver" tstype:"'action-stdio-v1'"`
	Command        string `json:"command"`
	TimeoutSeconds int    `json:"timeoutSeconds,omitempty"`
}

type PluginViewSession struct {
	URL          string `json:"url"`
	Origin       string `json:"origin"`
	Token        string `json:"token"`
	Nonce        string `json:"nonce"`
	ParentOrigin string `json:"parentOrigin"`
}

type PluginViewContext struct {
	Surface    string   `json:"surface" tstype:"'primary' | 'workspaceTab'"`
	AgentID    string   `json:"agentId,omitempty"`
	ChatID     string   `json:"chatId,omitempty"`
	SessionID  string   `json:"sessionId,omitempty"`
	ScopePaths []string `json:"scopePaths,omitempty"`
}

type PluginViewActionRequest struct {
	Params  json.RawMessage    `json:"params,omitempty" tstype:"unknown"`
	Context *PluginViewContext `json:"context,omitempty"`
}

type PluginViewActionResponse struct {
	Data json.RawMessage `json:"data" tstype:"unknown"`
}

type PluginStorageEntry struct {
	Key       string `json:"key"`
	Value     string `json:"value"`
	UpdatedAt int64  `json:"updatedAt"`
}
