// The peer API is shared by the pinned LAN listener and authenticated Hub tunnel.
// Only these business routes can be addressed through either transport.
package remote

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"runtime/debug"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
	"lever/internal/app"
	"lever/internal/eventstream"
	"lever/internal/model"
	"lever/internal/provider"
	"lever/internal/realtime"
	p "lever/internal/remoteproto"
	"lever/internal/store"
	"lever/internal/workspace"
)

type peerActor struct {
	scope        model.SharedScope
	user, device string
	draining     bool
	hubFanout    bool
	lan          *p.Grant
}

type peerPolicy struct {
	level    p.AccessLevel
	readOnly bool
}

func (h *Host) peerPolicy(ctx context.Context, a peerActor) (peerPolicy, error) {
	var out peerPolicy
	if a.lan != nil && a.lan.Via != "" {
		gateway, ok := authorizedIngress(ctx, *a.lan)
		if !ok {
			return out, sql.ErrNoRows
		}
		return h.peerPolicy(ctx, gateway)
	}
	// A direct grant remains revocable even while an event stream is open.
	var direct, lan bool
	var epoch int64
	var trustedKey []byte
	allowFanout := a.hubFanout && a.lan == nil
	nowUnix := time.Now().Unix()
	err := h.App.Store.ReadDB().QueryRowContext(ctx, `SELECT x.level,x.read_only,m.origin='',m.lan,m.policy,t.pub
		FROM remote_memberships m JOIN remote_access x USING(hub,space)
		LEFT JOIN remote_trusted_controllers t ON (t.hub,t.space,t.controller)=(m.hub,m.space,?3) AND (t.expires_at=0 OR t.expires_at>?6)
		WHERE m.hub=?1 AND m.space=?2 AND json_extract(m.credential,'$.userId')=?4
		AND json_extract(m.credential,'$.role') IN ('workstation','executor')
		AND (m.origin='' OR json_extract(m.credential,'$.spaceKind')='personal')
		AND (x.confirm=0 OR t.controller IS NOT NULL OR ?5)`, a.scope.HubID, a.scope.SpaceID, a.device, a.user, allowFanout, nowUnix).Scan(&out.level, &out.readOnly, &direct, &lan, &epoch, &trustedKey)
	if err != nil {
		return out, err
	}
	if g := a.lan; g != nil {
		if !lan || epoch != g.Policy || ((direct || g.Expires <= nowUnix) && !bytes.Equal(g.Controller.PublicKey, trustedKey)) {
			return out, sql.ErrNoRows
		}
	}
	return out, nil
}

func (h *Host) descriptor(ctx context.Context, m p.Membership) (p.NodeDescriptor, error) {
	features := []string{p.FeatureSSHIngress, p.FeaturePeer, p.FeatureFiles, p.FeatureHostFiles, p.FeatureWorkspaceAssets, p.FeatureManage, p.FeatureRemoteBrowser, p.FeatureTerminal, p.FeatureTerminalV2, p.FeatureTerminalV3, p.FeatureDelegate, p.FeatureGit, p.FeaturePushNotices, p.FeatureChatControls, p.FeatureHealth, p.FeatureAgentSkills, p.FeatureDelegationTargets, p.FeatureMailbox, p.FeatureLiveRuns, p.FeatureUsage, p.FeatureModelRefresh, p.FeatureSubagentModel, p.FeatureBackgroundTopicModel, p.FeatureSyncV2}
	n := p.NodeDescriptor{NodeID: h.App.Store.DeviceID, Platform: runtime.GOOS, Online: true, CanControl: m.Role.Controls(), ProtocolVersion: p.Version, MinCompatibleProtocol: p.Version}
	n.Name, _ = os.Hostname()
	if id := h.directScopeID(); id != "" && m.Hub.ID == id && m.SpaceID == id {
		if cloudName := h.cloudDeviceName(); cloudName != "" {
			n.Name = cloudName
		}
		if h.cloudDraining() {
			n.Draining = true
		}
	}
	n.LeverVersion = h.App.Version
	if n.LeverVersion == "" {
		if build, ok := debug.ReadBuildInfo(); ok {
			n.LeverVersion = build.Main.Version
		}
	}
	var confirm bool
	var direct bool
	var lanEnabled bool
	err := h.App.Store.ReadDB().QueryRowContext(ctx, `SELECT coalesce(x.level,'none'),coalesce(x.read_only,0),coalesce(x.confirm,0),m.origin='',m.lan FROM remote_memberships m LEFT JOIN remote_access x USING(hub,space) WHERE m.hub=? AND m.space=?`, m.Hub.ID, m.SpaceID).Scan(&n.AccessLevel, &n.ReadOnlyFS, &confirm, &direct, &lanEnabled)
	if pub, pubErr := h.App.Store.RemotePublicKey(); pubErr == nil {
		n.PublicKey = pub
	} else if err == nil {
		err = pubErr
	}
	if err == nil && lanEnabled {
		h.mu.Lock()
		n.LANAddrs = slices.Clone(h.lanAddrs)
		h.mu.Unlock()
	}
	if !direct && confirm {
		n.RequireApproval = true
	}
	if !m.Role.Executes() {
		n.AccessLevel = p.AccessNone
	}
	if m.Role.Executes() && n.AccessLevel.Allows(p.AccessWorkspace) {
		features = append(features, p.FeatureWorks, p.FeatureAutomations)
	}
	if h.desktop.systemPort != 0 && direct && n.AccessLevel == p.AccessAdmin && ctx.Value(ingressKey{}) == nil {
		features = append(features, p.FeatureDesktop)
	}
	n.Features = features
	var delegation bool
	if err == nil && m.Role.Executes() {
		err = h.App.Store.ReadDB().QueryRowContext(ctx, "SELECT allow_delegation FROM remote_memberships WHERE hub=? AND space=?", m.Hub.ID, m.SpaceID).Scan(&delegation)
	}
	if err == nil && n.AccessLevel == p.AccessAdmin {
		n.BrowseRoots, err = store.List[p.BrowseRootInfo](ctx, h.App.Store.ReadDB(), "SELECT json_object('id',id,'name',name) FROM remote_browse_roots ORDER BY name,id")
	}
	n.DelegationEnabled = &delegation
	return n, err
}

type peerRequest struct {
	host   *Host
	actor  peerActor
	policy peerPolicy
}
type peerEndpoint func(*peerRequest, http.ResponseWriter, *http.Request) (any, error)
type actorContextKey struct{}

func (h *Host) peerRoutes() http.Handler {
	mux := http.NewServeMux()
	handle := func(pattern string, level p.AccessLevel, resource string, endpoint peerEndpoint) {
		mux.HandleFunc(pattern, func(w http.ResponseWriter, r *http.Request) {
			a, ok := r.Context().Value(actorContextKey{}).(peerActor)
			if !ok {
				http.Error(w, "paired device required", 403)
				return
			}
			policy, err := h.peerPolicy(r.Context(), a)
			if err != nil || !policy.level.Allows(level) {
				http.Error(w, "target device has not granted access", 403)
				return
			}
			req := &peerRequest{host: h, actor: a, policy: policy}
			if resource != "" {
				if _, err = req.target(r.Context(), resource, r.PathValue("id")); err != nil {
					peerError(w, err)
					return
				}
			}
			if a.draining && r.Method != "GET" && (r.URL.Path == "/peer/v1/messages" || r.URL.Path == "/peer/v1/comparisons" || r.URL.Path == "/peer/v1/delegations" || strings.HasSuffix(r.URL.Path, "/notifications/act") || r.PathValue("action") == "retry" || r.PathValue("action") == "resume") {
				http.Error(w, "device is draining", 409)
				return
			}
			w.Header().Set("Cache-Control", "no-store")
			result, err := endpoint(req, w, r)
			if err != nil {
				peerError(w, err)
				return
			}
			if result != nil {
				w.Header().Set("Content-Type", "application/json")
				writeLANJSON(w, r, result)
			}
		})
	}
	handle("GET /peer/v1/ssh-shares", p.AccessAdmin, "", (*peerRequest).sshShares)
	handle("GET /peer/v1/ssh-shares/{id}/connect", p.AccessAdmin, "", (*peerRequest).connectSSHShare)
	handle("POST /peer/v1/ssh-ingress/grant", p.AccessAdmin, "", (*peerRequest).issueSSHGrant)
	handle("GET /peer/v1/ssh-ingress/{id}", p.AccessAdmin, "", (*peerRequest).sshIngress)
	handle("GET /peer/v1/delegation-targets", p.AccessChat, "", (*peerRequest).delegationTargets)
	handle("GET /peer/v1/delegation/remote-targets", p.AccessChat, "", (*peerRequest).remoteDelegationTargets)
	handle("GET /peer/v1/settings/delegation", p.AccessChat, "", (*peerRequest).delegationSettings)
	handle("PUT /peer/v1/settings/delegation", p.AccessAdmin, "", (*peerRequest).saveDelegationSettings)
	handle("GET /peer/v1/settings/permissions", p.AccessChat, "", (*peerRequest).permissionSettings)
	handle("PUT /peer/v1/settings/permissions", p.AccessAdmin, "", (*peerRequest).savePermissionSettings)
	handle("GET /peer/v1/settings/auto-retry", p.AccessChat, "", (*peerRequest).autoRetrySettings)
	handle("PUT /peer/v1/settings/auto-retry", p.AccessAdmin, "", (*peerRequest).saveAutoRetrySettings)
	handle("GET /peer/v1/settings/guardrails", p.AccessChat, "", (*peerRequest).guardrailSettings)
	handle("PUT /peer/v1/settings/guardrails", p.AccessAdmin, "", (*peerRequest).saveGuardrailSettings)
	handle("GET /peer/v1/settings/keep-awake", p.AccessChat, "", (*peerRequest).keepAwakeSettings)
	handle("PUT /peer/v1/settings/keep-awake", p.AccessAdmin, "", (*peerRequest).saveKeepAwakeSettings)
	handle("GET /peer/v1/settings/terminal", p.AccessChat, "", (*peerRequest).terminalSettings)
	handle("PUT /peer/v1/settings/terminal", p.AccessAdmin, "", (*peerRequest).saveTerminalSettings)
	handle("GET /peer/v1/settings/change-actions", p.AccessChat, "", (*peerRequest).changeActionSettings)
	handle("PUT /peer/v1/settings/change-actions", p.AccessAdmin, "", (*peerRequest).saveChangeActionSettings)
	handle("GET /peer/v1/settings/text-generation", p.AccessChat, "", (*peerRequest).textGenerationSettings)
	handle("PUT /peer/v1/settings/text-generation", p.AccessAdmin, "", (*peerRequest).saveTextGenerationSettings)
	handle("GET /peer/v1/settings/secrets", p.AccessAdmin, "", (*peerRequest).secretProviders)
	handle("PUT /peer/v1/settings/secrets", p.AccessAdmin, "", (*peerRequest).saveSecretProviders)
	handle("POST /peer/v1/settings/secrets/1password/test", p.AccessAdmin, "", (*peerRequest).testOnePasswordProvider)
	handle("POST /peer/v1/secrets/ephemeral", p.AccessChat, "", (*peerRequest).createEphemeralSecret)
	handle("DELETE /peer/v1/secrets/ephemeral/{secretId}", p.AccessChat, "", (*peerRequest).revokeStagedSecret)
	handle("DELETE /peer/v1/sessions/{id}/secrets/{secretId}", p.AccessChat, "session", (*peerRequest).revokeSessionSecret)
	handle("GET /peer/v1/health", p.AccessChat, "", func(*peerRequest, http.ResponseWriter, *http.Request) (any, error) { return true, nil })
	handle("GET /peer/v1/realtime", p.AccessChat, "", (*peerRequest).serveRealtime)
	handle("GET /peer/v1/push", p.AccessChat, "", (*peerRequest).getPush)
	handle("PUT /peer/v1/push", p.AccessChat, "", (*peerRequest).putPush)
	handle("PATCH /peer/v1/push", p.AccessChat, "", (*peerRequest).patchPush)
	handle("DELETE /peer/v1/push", p.AccessChat, "", (*peerRequest).deletePush)
	handle("POST /peer/v1/push/test", p.AccessChat, "", (*peerRequest).testPush)
	handle("PUT /peer/v1/push/live-activity", p.AccessChat, "", (*peerRequest).putLiveActivity)
	handle("DELETE /peer/v1/push/live-activity", p.AccessChat, "", (*peerRequest).deleteLiveActivity)
	handle("PUT /peer/v1/push/live-activity-start", p.AccessChat, "", (*peerRequest).putLiveActivityStart)
	handle("DELETE /peer/v1/push/live-activity-start", p.AccessChat, "", (*peerRequest).deleteLiveActivityStart)
	handle("GET /peer/v1/overview", p.AccessChat, "", (*peerRequest).overview)
	handle("GET /peer/v1/agents/{id}/topics", p.AccessChat, "agent", (*peerRequest).agentTopics)
	handle("GET /peer/v1/chats/{id}", p.AccessChat, "chat", (*peerRequest).chat)
	handle("PUT /peer/v1/chats/{id}/title", p.AccessChat, "chat", (*peerRequest).renameChat)
	handle("GET /peer/v1/chats/{id}/delegations", p.AccessChat, "chat", (*peerRequest).chatDelegations)
	handle("GET /peer/v1/chats/{id}/topics/page", p.AccessChat, "chat", (*peerRequest).topics)
	handle("GET /peer/v1/sessions/{id}/context", p.AccessChat, "session", (*peerRequest).sessionContext)
	handle("GET /peer/v1/sessions/{id}/runs", p.AccessChat, "session", (*peerRequest).runs)
	handle("GET /peer/v1/sessions/{id}/inherited-runs", p.AccessChat, "session", (*peerRequest).inheritedRuns)
	handle("POST /peer/v1/sessions/{id}/fork", p.AccessChat, "session", (*peerRequest).forkSession)
	handle("POST /peer/v1/sessions/{id}/context-reset", p.AccessChat, "session", (*peerRequest).contextReset)
	handle("POST /peer/v1/sessions/{id}/context-reset/undo", p.AccessChat, "session", (*peerRequest).undoContextReset)
	handle("POST /peer/v1/sessions/{id}/delegations/stop", p.AccessChat, "session", (*peerRequest).stopSessionDelegations)
	handle("GET /peer/v1/runs/{id}", p.AccessChat, "run", (*peerRequest).run)
	handle("GET /peer/v1/runs/{id}/requests", p.AccessChat, "run", (*peerRequest).runRequests)
	handle("GET /peer/v1/runs/{id}/details/{entry}", p.AccessChat, "run", func(q *peerRequest, _ http.ResponseWriter, r *http.Request) (any, error) {
		return q.host.App.Store.LookupRunToolOutput(r.Context(), r.PathValue("id"), r.PathValue("entry"))
	})
	handle("POST /peer/v1/delegations", p.AccessChat, "", (*peerRequest).delegate)
	handle("POST /peer/v1/delegations/{id}/stop", p.AccessChat, "delegation", (*peerRequest).stopDelegation)
	handle("POST /peer/v1/delegations/remote/{id}/stop", p.AccessChat, "remote_delegation", (*peerRequest).stopRemoteDelegation)
	handle("POST /peer/v1/delegations/remote/{id}/answer", p.AccessChat, "remote_delegation", (*peerRequest).answerRemoteDelegation)
	handle("GET /peer/v1/delegations/remote/{id}/runs", p.AccessChat, "remote_delegation", (*peerRequest).remoteDelegationRuns)
	handle("GET /peer/v1/events", p.AccessChat, "", (*peerRequest).events)
	handle("POST /peer/v1/messages", p.AccessChat, "", (*peerRequest).message)
	handle("GET /peer/v1/agents/{id}/comparison-info", p.AccessChat, "agent", (*peerRequest).comparisonScopeInfo)
	handle("POST /peer/v1/comparisons", p.AccessChat, "", (*peerRequest).createComparison)
	handle("GET /peer/v1/comparisons/{id}", p.AccessChat, "comparison", (*peerRequest).comparison)
	handle("GET /peer/v1/comparisons/{id}/adopt-preflight", p.AccessChat, "comparison", (*peerRequest).comparisonAdoptPreflight)
	handle("POST /peer/v1/comparisons/{id}/adopt", p.AccessWorkspace, "comparison", (*peerRequest).adoptComparison)
	handle("POST /peer/v1/comparisons/{id}/discard", p.AccessWorkspace, "comparison", (*peerRequest).discardComparison)
	handle("GET /peer/v1/commands/{id}", p.AccessChat, "", (*peerRequest).receipt)
	handle("POST /peer/v1/runs/{id}/queue", p.AccessChat, "run", (*peerRequest).queueAction)
	handle("POST /peer/v1/runs/{id}/cancel-retry", p.AccessChat, "run", (*peerRequest).cancelAutoRetry)
	handle("POST /peer/v1/runs/{id}/notifications/act", p.AccessChat, "run", (*peerRequest).actOnRunNotifications)
	handle("POST /peer/v1/runs/{id}/channel-reply/retry", p.AccessChat, "run", (*peerRequest).retryChannelReply)
	handle("POST /peer/v1/runs/{id}/{action}", p.AccessChat, "run", (*peerRequest).runAction)
	handle("GET /peer/v1/channels/summary", p.AccessChat, "", (*peerRequest).channelsSummary)
	handle("POST /peer/v1/channels/{bindingId}/reconnect", p.AccessAdmin, "", (*peerRequest).reconnectChannel)
	handle("POST /peer/v1/requests/{id}/answer", p.AccessChat, "request", (*peerRequest).answer)
	handle("POST /peer/v1/requests/{id}/cancel-timeout", p.AccessChat, "request", (*peerRequest).cancelRequestTimeout)
	handle("POST /peer/v1/requests/{id}/clarify", p.AccessChat, "request", (*peerRequest).clarifyRequest)
	handle("POST /peer/v1/sessions/{id}/queue/resume", p.AccessChat, "session", (*peerRequest).resumeQueue)
	handle("PUT /peer/v1/sessions/{id}/evidences", p.AccessChat, "session", (*peerRequest).upsertSessionEvidence)
	handle("DELETE /peer/v1/sessions/{id}/evidences", p.AccessChat, "session", (*peerRequest).removeSessionEvidence)
	handle("GET /peer/v1/pr/alerts", p.AccessWorkspace, "", (*peerRequest).listPRAlerts)
	handle("POST /peer/v1/pr/alerts/{id}/dismiss", p.AccessWorkspace, "", (*peerRequest).dismissPRAlert)
	handle("GET /peer/v1/sessions/{id}/pr", p.AccessWorkspace, "session", (*peerRequest).inspectSessionPR)
	handle("POST /peer/v1/sessions/{id}/pr/watch", p.AccessWorkspace, "session", (*peerRequest).bindSessionPRWatch)
	handle("DELETE /peer/v1/sessions/{id}/pr/watch", p.AccessWorkspace, "session", (*peerRequest).unbindSessionPRWatch)
	handle("POST /peer/v1/sessions/{id}/pr/send-fix", p.AccessWorkspace, "session", (*peerRequest).sendSessionPRFix)
	handle("POST /peer/v1/sessions/{id}/pr/checks/operate", p.AccessWorkspace, "session", (*peerRequest).operateSessionPRCheck)
	handle("POST /peer/v1/sessions/read", p.AccessChat, "", (*peerRequest).read)
	handle("POST /peer/v1/sessions/cleared", p.AccessChat, "", (*peerRequest).cleared)
	handle("POST /peer/v1/sessions/pinned", p.AccessChat, "", (*peerRequest).pinned)
	handle("POST /peer/v1/sync/mutations", p.AccessChat, "", (*peerRequest).syncMutations)
	handle("PUT /peer/v1/settings/starred-models", p.AccessChat, "", (*peerRequest).saveStarredModels)
	handle("GET /peer/v1/avatars/{id}", p.AccessChat, "", (*peerRequest).openAvatar)
	handle("POST /peer/v1/avatars", p.AccessAdmin, "", (*peerRequest).uploadAvatar)
	handle("POST /peer/v1/chats/{id}/attachments", p.AccessWorkspace, "chat", (*peerRequest).upload)
	handle("POST /peer/v1/agents/{id}/attachments", p.AccessWorkspace, "agent", (*peerRequest).upload)
	handle("POST /peer/v1/chats/{id}/attachment-uploads", p.AccessWorkspace, "chat", (*peerRequest).beginAttachmentUpload)
	handle("POST /peer/v1/agents/{id}/attachment-uploads", p.AccessWorkspace, "agent", (*peerRequest).beginAttachmentUpload)
	handle("PUT /peer/v1/attachment-uploads/{id}", p.AccessWorkspace, "attachment_upload", (*peerRequest).writeAttachmentUploadChunk)
	handle("POST /peer/v1/attachment-uploads/{id}/complete", p.AccessWorkspace, "attachment_complete", (*peerRequest).commitAttachmentUpload)
	handle("DELETE /peer/v1/attachment-uploads/{id}", p.AccessWorkspace, "attachment_upload", (*peerRequest).abortAttachmentUpload)
	handle("GET /peer/v1/visualizations", p.AccessWorkspace, "", (*peerRequest).visualizationPreview)
	handle("GET /peer/v1/visualizations/fs/{scopeKey}/{asset...}", p.AccessWorkspace, "", (*peerRequest).visualizationPreviewAsset)
	handle("GET /peer/v1/runs/{id}/preview", p.AccessWorkspace, "run", (*peerRequest).runPreview)
	handle("GET /peer/v1/runs/{id}/preview/fs/{rootKey}/{asset...}", p.AccessWorkspace, "run", (*peerRequest).runPreviewAsset)
	handle("GET /peer/v1/runs/{id}/preview/viz/{rootKey}/{asset...}", p.AccessWorkspace, "run", (*peerRequest).runPreviewAsset)
	handle("GET /peer/v1/attachments/{id}", p.AccessWorkspace, "attachment", (*peerRequest).attachment)
	handle("DELETE /peer/v1/attachments/{id}", p.AccessWorkspace, "attachment", (*peerRequest).deleteAttachment)
	handle("GET /peer/v1/attachments/{id}/preview", p.AccessWorkspace, "attachment", (*peerRequest).attachment)
	handle("GET /peer/v1/attachments/{id}/preview/fs/{asset...}", p.AccessWorkspace, "attachment", (*peerRequest).attachmentPreviewAsset)
	handle("GET /peer/v1/agents/{id}/composer", p.AccessChat, "agent", (*peerRequest).composer)
	handle("GET /peer/v1/agents/{id}/working-copies", p.AccessChat, "agent", (*peerRequest).agentWorkingCopies)
	handle("PUT /peer/v1/agents/{id}/selection", p.AccessChat, "agent", (*peerRequest).saveAgentSelection)
	handle("GET /peer/v1/agents/{id}/changes", p.AccessChat, "agent", (*peerRequest).changes)
	handle("GET /peer/v1/agents/{id}/files", p.AccessWorkspace, "agent", (*peerRequest).files)
	handle("GET /peer/v1/agents/{id}/files/search", p.AccessWorkspace, "agent", (*peerRequest).searchFiles)
	handle("GET /peer/v1/agents/{id}/watch", p.AccessWorkspace, "agent", (*peerRequest).watchWorkspace)
	handle("POST /peer/v1/agents/{id}/files", p.AccessWorkspace, "agent", (*peerRequest).changeFile)
	handle("POST /peer/v1/agents/{id}/files/operation", p.AccessWorkspace, "agent", (*peerRequest).changeFile)
	handle("GET /peer/v1/agents/{id}/file", p.AccessWorkspace, "agent", (*peerRequest).file)
	handle("GET /peer/v1/agents/{id}/file-preview/{scopeKey}/{asset...}", p.AccessWorkspace, "agent", (*peerRequest).filePreviewAsset)
	handle("PUT /peer/v1/agents/{id}/file", p.AccessWorkspace, "agent", (*peerRequest).file)
	handle("GET /peer/v1/host-files", p.AccessWorkspace, "", (*peerRequest).hostFiles)
	handle("GET /peer/v1/host-file", p.AccessWorkspace, "", (*peerRequest).hostFile)
	handle("GET /peer/v1/host-file-preview/{rootKey}/{asset...}", p.AccessWorkspace, "", (*peerRequest).hostFilePreviewAsset)
	handle("GET /peer/v1/projects", p.AccessWorkspace, "", (*peerRequest).adminInfo)
	for _, route := range []string{"providers", "providers/{id}/models", "skills", "mcp-servers", "automation/environment", "text-generators", "fs/browse"} {
		handle("GET /peer/v1/"+route, p.AccessAdmin, "", (*peerRequest).adminInfo)
	}
	handle("POST /peer/v1/projects", p.AccessAdmin, "", (*peerRequest).createProject)
	handle("GET /peer/v1/projects/{id}/working-copies", p.AccessAdmin, "", (*peerRequest).projectWorkingCopies)
	handle("PATCH /peer/v1/mcp-servers/{id}/enabled", p.AccessAdmin, "", (*peerRequest).setMCPServerEnabled)
	handle("PATCH /peer/v1/mcp-servers/{id}/scope", p.AccessAdmin, "", (*peerRequest).setMCPServerScope)
	handle("PATCH /peer/v1/mcp-servers/{id}/tool-loading", p.AccessAdmin, "", (*peerRequest).setMCPServerToolLoading)
	handle("PATCH /peer/v1/mcp-servers/{id}/disabled-tools", p.AccessAdmin, "", (*peerRequest).setMCPServerDisabledTools)
	handle("POST /peer/v1/mcp-servers/{id}/probe", p.AccessAdmin, "", (*peerRequest).probeMCPServer)
	handle("POST /peer/v1/mcp-servers/{id}/reconnect", p.AccessAdmin, "", (*peerRequest).reconnectMCPServer)
	handle("DELETE /peer/v1/mcp-servers/{id}/oauth", p.AccessAdmin, "", (*peerRequest).logoutMCPOAuth)
	handle("POST /peer/v1/fs/mkdir", p.AccessAdmin, "", (*peerRequest).mkdirInBrowseRoot)
	handle("POST /peer/v1/admin/lan-ticket", p.AccessAdmin, "", (*peerRequest).issueAdminLANTicket)
	handle("POST /peer/v1/admin/lan-disable", p.AccessAdmin, "", (*peerRequest).disableAdminLAN)
	handle("GET /peer/v1/agents/archived", p.AccessAdmin, "", (*peerRequest).archivedAgents)
	handle("GET /peer/v1/agents/{id}/memory", p.AccessAdmin, "agent", (*peerRequest).getAgentMemory)
	handle("PUT /peer/v1/agents/{id}/memory", p.AccessAdmin, "agent", (*peerRequest).saveAgentMemory)
	handle("POST /peer/v1/agents/{id}/memory/suggestions/{suggestionId}", p.AccessAdmin, "agent", (*peerRequest).resolveAgentMemorySuggestion)
	handle("POST /peer/v1/agents/{id}/memory/ignored/remove", p.AccessAdmin, "agent", (*peerRequest).removeAgentMemoryIgnored)
	handle("POST /peer/v1/agents/{id}/memory/auto-update", p.AccessAdmin, "agent", (*peerRequest).actOnAgentMemoryAutoUpdate)
	handle("GET /peer/v1/agents/{id}/terminals", p.AccessAdmin, "agent", (*peerRequest).listTerminals)
	handle("GET /peer/v1/agents/{id}/terminals/{terminalId}/snapshot", p.AccessAdmin, "agent", (*peerRequest).terminalSnapshot)
	handle("GET /peer/v1/agents/{id}/terminal", p.AccessAdmin, "agent", (*peerRequest).terminal)
	handle("DELETE /peer/v1/agents/{id}/terminal", p.AccessAdmin, "agent", (*peerRequest).closeTerminal)
	handle("GET /peer/v1/ports", p.AccessWorkspace, "", (*peerRequest).listPorts)
	handle("POST /peer/v1/ports/{port}/probe", p.AccessWorkspace, "", (*peerRequest).probePort)
	handle("GET /peer/v1/ports/{port}/connect", p.AccessWorkspace, "", (*peerRequest).connectPort)
	handle("GET /peer/v1/remote-desktop/stream", p.AccessAdmin, "", (*peerRequest).desktopStream)
	handle("GET /peer/v1/remote-desktop/system", p.AccessAdmin, "", (*peerRequest).desktopSystem)
	handle("GET /peer/v1/remote-desktop", p.AccessAdmin, "", (*peerRequest).desktopStatus)
	handle("POST /peer/v1/remote-desktop/prepare", p.AccessAdmin, "", (*peerRequest).desktopPrepare)
	handle("POST /peer/v1/remote-desktop/ice", p.AccessAdmin, "", (*peerRequest).desktopRefreshICE)
	handle("POST /peer/v1/remote-desktop/offer", p.AccessAdmin, "", (*peerRequest).desktopOffer)
	handle("POST /peer/v1/remote-desktop/close", p.AccessAdmin, "", (*peerRequest).desktopClose)

	handle("GET /peer/v1/preview/connect", p.AccessWorkspace, "", (*peerRequest).connectPreview)
	handle("GET /peer/v1/browser/status", p.AccessAdmin, "", (*peerRequest).browserStatus)
	handle("POST /peer/v1/browser/sessions/ensure", p.AccessAdmin, "", (*peerRequest).ensureBrowserSession)
	handle("GET /peer/v1/browser/screenshot", p.AccessAdmin, "", (*peerRequest).browserScreenshot)
	handle("GET /peer/v1/browser/stream", p.AccessAdmin, "", (*peerRequest).browserStream)
	handle("PUT /peer/v1/automation/browser-cli", p.AccessAdmin, "", (*peerRequest).setBrowserCLI)
	handle("PUT /peer/v1/automation/browser-cli/token", p.AccessAdmin, "", (*peerRequest).setBrowserToken)
	handle("POST /peer/v1/automation/open-chrome", p.AccessAdmin, "", (*peerRequest).openChromeBrowser)
	handle("GET /peer/v1/automation/ego/setup", p.AccessAdmin, "", (*peerRequest).egoLiteSetupStatus)
	handle("POST /peer/v1/automation/ego/setup", p.AccessAdmin, "", (*peerRequest).runEgoLiteSetup)
	handle("GET /peer/v1/script/decisions", p.AccessAdmin, "", (*peerRequest).listScriptDecisions)
	handle("POST /peer/v1/script/decisions/{id}/answer", p.AccessAdmin, "", (*peerRequest).answerScriptDecision)
	handle("POST /peer/v1/script/decisions/{id}/withdraw", p.AccessAdmin, "", (*peerRequest).withdrawScriptDecision)
	handle("GET /peer/v1/search/messages", p.AccessChat, "", (*peerRequest).searchMessages)
	handle("GET /peer/v1/search/conversation", p.AccessChat, "", (*peerRequest).findConversation)
	handle("GET /peer/v1/system/metrics", p.AccessChat, "", (*peerRequest).systemMetrics)
	handle("GET /peer/v1/usage/overview", p.AccessChat, "", (*peerRequest).usageOverview)
	handle("GET /peer/v1/transfer/read", p.AccessAdmin, "", (*peerRequest).transferRead)
	handle("POST /peer/v1/transfer/write", p.AccessAdmin, "", (*peerRequest).transferWrite)
	handle("POST /peer/v1/agents", p.AccessAdmin, "", (*peerRequest).saveAgent)
	handle("PUT /peer/v1/agents/{id}", p.AccessAdmin, "", (*peerRequest).saveAgent)
	handle("PATCH /peer/v1/agents/{id}", p.AccessAdmin, "", (*peerRequest).saveAgent)
	handle("/peer/v1/tasks/", p.AccessWorkspace, "", (*peerRequest).works)
	handle("POST /peer/v1/tasks/note-assets", p.AccessWorkspace, "", (*peerRequest).noteAsset)
	handle("/peer/v1/settings/task-reminders", p.AccessWorkspace, "", (*peerRequest).works)
	handle("/peer/v1/settings/task-dispatch", p.AccessWorkspace, "", (*peerRequest).works)
	for _, route := range []string{"git-roots", "git-summary", "diff", "branches", "commits"} {
		handle("GET /peer/v1/agents/{id}/"+route, p.AccessWorkspace, "agent", (*peerRequest).git)
	}
	return mux
}

func (h *Host) servePeer(w http.ResponseWriter, r *http.Request, a peerActor) {
	if !a.draining {
		if id := h.directScopeID(); id != "" && a.scope.HubID == id && a.scope.SpaceID == id && h.cloudDraining() {
			a.draining = true
		}
	}
	h.peerOnce.Do(func() { h.peerMux = h.peerRoutes() })
	h.peerMux.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), actorContextKey{}, a)))
}

func peerError(w http.ResponseWriter, err error) {
	var ae *app.Error
	switch {
	case errors.Is(err, workspace.ErrFileConflict), errors.Is(err, workspace.ErrDirectory):
		status, code := http.StatusConflict, "file_conflict"
		if errors.Is(err, workspace.ErrDirectory) {
			status, code = http.StatusBadRequest, "file_is_directory"
		}
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		w.WriteHeader(status)
		_ = json.NewEncoder(w).Encode(map[string]string{
			"error": err.Error(),
			"code":  code,
		})
	case errors.Is(err, workspace.ErrCloudOnly):
		http.Error(w, err.Error(), http.StatusConflict)
	case errors.As(err, &ae):
		http.Error(w, ae.Message, ae.Status)
	case errors.Is(err, sql.ErrNoRows), errors.Is(err, os.ErrNotExist):
		http.NotFound(w, nil)
	case errors.Is(err, os.ErrPermission):
		http.Error(w, "target device has not granted access", 403)
	default:
		http.Error(w, "owner could not complete the request", 500)
	}
}

func sanitizePeerAgent(agent *model.Agent, level p.AccessLevel) {
	agent.Profile.WorktreeSetup = nil
	if level != p.AccessAdmin {
		agent.Profile.Instructions = ""
		agent.Profile.Skills = nil
		agent.Profile.DisabledSkills = nil
		agent.Profile.MemoryEnabled = nil
		agent.Profile.MemoryIsolateExternal = nil
		agent.Profile.DisableNativeMemory = false
	}
	if !level.Allows(p.AccessWorkspace) {
		agent.Profile.Scope = model.Scope{}
	}
}

func (q *peerRequest) target(ctx context.Context, kind, id string) (string, error) {
	query := "SELECT chat_id FROM peer_chats WHERE hub=?1 AND space=?2 AND chat_id=?3"
	switch kind {
	case "agent":
		query = "SELECT agent_id FROM peer_agents WHERE hub=?1 AND space=?2 AND agent_id=?3"
	case "attachment":
		query = `SELECT v.chat_id FROM peer_chats v JOIN attachments a USING(chat_id) WHERE v.hub=?1 AND v.space=?2 AND a.id=?3
			UNION ALL SELECT v.agent_id FROM peer_agents v JOIN draft_attachments a USING(agent_id) WHERE v.hub=?1 AND v.space=?2 AND a.id=?3`
	case "attachment_upload", "attachment_complete":
		chatID, agentID, ok := q.host.App.AttachmentUploadTarget(id)
		if !ok && kind == "attachment_complete" {
			// Only complete can replay a published result. Authorize its current owner.
			return q.target(ctx, "attachment", id)
		}
		if !ok {
			return "", sql.ErrNoRows
		}
		if agentID != "" {
			return q.target(ctx, "agent", agentID)
		}
		return q.target(ctx, "chat", chatID)
	case "session", "run", "request":
		query = "SELECT v.chat_id FROM peer_chats v JOIN " + kind + "s r USING(chat_id) WHERE v.hub=?1 AND v.space=?2 AND r.id=?3"
	case "comparison":
		query = "SELECT v.chat_id FROM peer_chats v JOIN comparisons c USING(chat_id) WHERE v.hub=?1 AND v.space=?2 AND c.id=?3"
	case "delegation":
		query = "SELECT v.chat_id FROM peer_chats v JOIN runs r USING(chat_id) JOIN delegations d ON d.parent_run_id=r.id WHERE v.hub=?1 AND v.space=?2 AND d.id=?3"
	case "remote_delegation":
		query = "SELECT v.chat_id FROM peer_chats v JOIN runs r USING(chat_id) JOIN remote_delegation_runs dr ON dr.parent_run_id=r.id WHERE v.hub=?1 AND v.space=?2 AND dr.id=?3"
	}
	var result string
	err := q.host.App.Store.ReadDB().QueryRowContext(ctx, query, q.actor.scope.HubID, q.actor.scope.SpaceID, id).Scan(&result)
	return result, err
}

type NodeOverview = p.NodeOverview

func (q *peerRequest) overview(_ http.ResponseWriter, r *http.Request) (any, error) {
	ctx := r.Context()
	scope := q.actor.scope
	st := q.host.App.Store
	m, err := store.Get[p.Membership](ctx, st.ReadDB(), "SELECT credential FROM remote_memberships WHERE hub=? AND space=?", scope.HubID, scope.SpaceID)
	if err != nil {
		return nil, err
	}
	n, err := q.host.descriptor(ctx, m)
	if err != nil {
		return nil, err
	}
	n.Draining = q.actor.draining
	out := NodeOverview{Node: n}
	if ds, dsErr := q.host.App.DelegationSettings(ctx); dsErr == nil {
		out.DelegationSettings = &ds
	}
	if ps, psErr := q.host.App.PermissionSettings(ctx); psErr == nil {
		out.PermissionSettings = &ps
	}
	if cas, casErr := q.host.App.ChangeActionSettings(ctx); casErr == nil {
		out.ChangeActionSettings = &cas
	}
	tx, err := st.ReadDB().BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	args := []any{scope.HubID, scope.SpaceID}
	visible := "(SELECT chat_id FROM peer_chats WHERE hub=? AND space=?)"

	cursor, err := st.CurrentCursorTx(ctx, tx)
	if err != nil {
		return nil, err
	}

	reqEpoch := strings.TrimSpace(r.URL.Query().Get("epoch"))
	var reqAfter int64
	if rawAfter := strings.TrimSpace(r.URL.Query().Get("after")); rawAfter != "" {
		if parsed, parseErr := strconv.ParseInt(rawAfter, 10, 64); parseErr == nil && parsed > 0 {
			reqAfter = parsed
		}
	}

	handledIncremental := false
	if reqAfter > 0 && reqEpoch != "" && reqEpoch == cursor.Epoch && reqAfter <= cursor.Sequence {
		if reqAfter == cursor.Sequence {
			out.Incremental = true
			out.NoChanges = true
			out.Agents = []model.Agent{}
			out.Chats = []model.Chat{}
			out.Conversations = []model.Conversation{}
			handledIncremental = true
		} else {
			delta, deltaErr := store.QuerySyncChangesSinceTx(ctx, tx, reqAfter)
			if deltaErr == nil && delta.OK && !delta.VisibilityReset {
				if delta.AttentionDirty {
					attChats, attErr := store.List[string](ctx, tx, "SELECT DISTINCT json_quote(r.chat_id) FROM automation_runs ar JOIN runs r ON r.id=ar.run_id WHERE r.chat_id IN "+visible, args...)
					if attErr != nil {
						return nil, attErr
					}
					for _, cid := range attChats {
						if cid != "" {
							delta.ChangedChatIDs[cid] = struct{}{}
						}
					}
				}
				if !delta.AgentsDirty && len(delta.ChangedChatIDs) == 0 {
					out.Incremental = true
					out.NoChanges = true
					out.Agents = []model.Agent{}
					out.Chats = []model.Chat{}
					out.Conversations = []model.Conversation{}
					handledIncremental = true
				} else if !delta.ChatDirty && !delta.AgentsDirty && !delta.AttentionDirty {
					// Cursor-only updates preserve membership. Omit the ID lists
					// so clients merge just the affected sessions by ID.
					out.Incremental = true
					out.Agents = []model.Agent{}
					out.Chats = []model.Chat{}
					out.Conversations, err = store.List[model.Conversation](ctx, tx, store.ConversationQuery+
						" WHERE s.activity IS NOT NULL AND c.id IN "+visible+
						" AND s.id IN (SELECT entity_id FROM sync_changes WHERE kind='session' AND seq>?)", append(args, reqAfter)...)
					if err != nil {
						return nil, err
					}
					handledIncremental = true
				} else if len(delta.ChangedChatIDs) <= 40 {
					out.Incremental = true
					if delta.AgentsDirty {
						out.Agents, err = store.List[model.Agent](ctx, tx, "SELECT data FROM agents WHERE id IN (SELECT agent_id FROM peer_agents WHERE hub=? AND space=?) ORDER BY COALESCE(json_extract(data,'$.createdAt'),''), id", args...)
						if err != nil {
							return nil, err
						}
						if out.Agents == nil {
							out.Agents = []model.Agent{}
						}
						for i := range out.Agents {
							sanitizePeerAgent(&out.Agents[i], q.policy.level)
						}
						out.AgentGroups = p.MapPtr(loadPeerAgentGroupsTx(ctx, tx, out.Agents))
						if q.policy.level.Allows(p.AccessWorkspace) {
							if projects, pErr := loadPeerProjectsTx(ctx, tx, st.Dir); pErr == nil {
								out.Projects = p.SlicePtr(projects)
							}
						}
						allAgentIDs := make([]string, 0, len(out.Agents))
						for _, a := range out.Agents {
							allAgentIDs = append(allAgentIDs, a.ID)
						}
						out.AllAgentIDs = p.SlicePtr(allAgentIDs)
					} else {
						out.Agents = []model.Agent{}
					}
					allChatIDs, idErr := store.List[string](ctx, tx, "SELECT json_quote(id) FROM chats WHERE id IN "+visible, args...)
					if idErr != nil {
						return nil, idErr
					}
					allConvIDs, convIDErr := store.List[string](ctx, tx, "SELECT json_quote(s.id) FROM sessions s JOIN chats c ON c.id=s.chat_id WHERE s.activity IS NOT NULL AND c.id IN "+visible, args...)
					if convIDErr != nil {
						return nil, convIDErr
					}
					out.AllChatIDs = p.SlicePtr(allChatIDs)
					out.AllConversationIDs = p.SlicePtr(allConvIDs)
					if len(delta.ChangedChatIDs) > 0 {
						placeholders := make([]string, 0, len(delta.ChangedChatIDs))
						chatArgs := append([]any{}, args...)
						for cid := range delta.ChangedChatIDs {
							placeholders = append(placeholders, "?")
							chatArgs = append(chatArgs, cid)
						}
						inClause := "(" + strings.Join(placeholders, ",") + ")"
						out.Chats, err = store.List[model.Chat](ctx, tx, "SELECT "+store.ChatDisplayData+" FROM chats WHERE id IN "+visible+" AND id IN "+inClause+" ORDER BY json_extract(data,'$.updatedAt') DESC", chatArgs...)
						if err != nil {
							return nil, err
						}
						out.Conversations, err = store.List[model.Conversation](ctx, tx, store.ConversationQuery+" WHERE s.activity IS NOT NULL AND c.id IN "+visible+" AND c.id IN "+inClause, chatArgs...)
						if err != nil {
							return nil, err
						}
					}
					if out.Chats == nil {
						out.Chats = []model.Chat{}
					}
					if out.Conversations == nil {
						out.Conversations = []model.Conversation{}
					}
					handledIncremental = true
				}
			}
		}
	}

	if !handledIncremental {
		if reqAfter > 0 || reqEpoch != "" {
			out.Reset = true
		}
		out.Agents, err = store.List[model.Agent](ctx, tx, "SELECT data FROM agents WHERE id IN (SELECT agent_id FROM peer_agents WHERE hub=? AND space=?) ORDER BY COALESCE(json_extract(data,'$.createdAt'),''), id", args...)
		if err != nil {
			return nil, err
		}
		if out.Agents == nil {
			out.Agents = []model.Agent{}
		}
		for i := range out.Agents {
			sanitizePeerAgent(&out.Agents[i], q.policy.level)
		}
		out.AgentGroups = p.MapPtr(loadPeerAgentGroupsTx(ctx, tx, out.Agents))
		if q.policy.level.Allows(p.AccessWorkspace) {
			if projects, pErr := loadPeerProjectsTx(ctx, tx, st.Dir); pErr == nil {
				out.Projects = p.SlicePtr(projects)
			}
		}
		out.Chats, err = store.List[model.Chat](ctx, tx, "SELECT "+store.ChatDisplayData+" FROM chats WHERE id IN "+visible+" ORDER BY json_extract(data,'$.updatedAt') DESC", args...)
		if err != nil {
			return nil, err
		}
		if out.Chats == nil {
			out.Chats = []model.Chat{}
		}
		out.Conversations, err = store.List[model.Conversation](ctx, tx, store.ConversationQuery+" WHERE s.activity IS NOT NULL AND c.id IN "+visible, args...)
		if err != nil {
			return nil, err
		}
		if out.Conversations == nil {
			out.Conversations = []model.Conversation{}
		}
	}
	if !q.policy.level.Allows(p.AccessWorkspace) {
		for i := range out.Conversations {
			out.Conversations[i].PrimaryRootID, out.Conversations[i].UsesAgentScope = "", false
		}
	}
	if r.URL.Query().Get("progress") == "1" {
		active, err := store.List[p.Record](ctx, tx, `SELECT json_object('kind','run','id',r.id,'chatId',r.chat_id,
            'agentId',r.agent_id,'sessionId',r.session_id,'createdAt',json_extract(r.data,'$.createdAt'),'startedAt',json_extract(r.data,'$.startedAt'),'status',r.status,
            'pendingCount',(SELECT count(*) FROM requests WHERE run_id=r.id AND status='pending'),
            'stepCount',(SELECT count(*) FROM json_each(r.data,'$.items') WHERE value->>'kind' NOT IN ('text','user')))
            FROM runs r WHERE (
                r.status IN ('starting','running','waiting_user','cancelling','unknown','queued')
                OR (r.status='paused' AND NOT EXISTS(
                    SELECT 1 FROM sessions s WHERE s.id=r.session_id
                      AND NOT (coalesce(json_extract(s.activity,'$.pinnedAt'),0) > 0)
                      AND coalesce(json_extract(s.activity,'$.clearedSequence'),0) > 0
                      AND coalesce(json_extract(s.activity,'$.clearedSequence'),0) >= coalesce(json_extract(s.activity,'$.unreadSequence'),0)
                ))
            )
            AND coalesce(json_extract(r.data,'$.superseded'),0)=0 AND r.chat_id IN `+visible+` ORDER BY r.sequence DESC`, args...)
		if err != nil {
			return nil, err
		}
		out.ActiveRuns = p.SlicePtr(active)
	}
	// Desktop directories need live sessions without the per-run step counts.
	if r.URL.Query().Get("progress") == "1" || r.URL.Query().Get("runs") == "1" {
		runs, err := store.List[model.Run](ctx, tx, `SELECT `+store.RunWithOverviewFields+` FROM runs r
            LEFT JOIN channel_deliveries d ON d.run_id=r.id AND d.part='answer'
            WHERE (
                r.status IN ('starting','running','waiting_user','cancelling','unknown','queued')
                OR (r.status='paused' AND NOT EXISTS(
                    SELECT 1 FROM sessions s WHERE s.id=r.session_id
                      AND NOT (coalesce(json_extract(s.activity,'$.pinnedAt'),0) > 0)
                      AND coalesce(json_extract(s.activity,'$.clearedSequence'),0) > 0
                      AND coalesce(json_extract(s.activity,'$.clearedSequence'),0) >= coalesce(json_extract(s.activity,'$.unreadSequence'),0)
                ))
            )
            AND coalesce(json_extract(r.data,'$.superseded'),0)=0 AND r.chat_id IN `+visible+` ORDER BY r.sequence ASC`, args...)
		if err != nil {
			return nil, err
		}
		allowWorkspace := q.policy.level.Allows(p.AccessWorkspace)
		for i := range runs {
			peerRun(&runs[i], allowWorkspace)
			runs[i].Items = nil
		}
		out.Runs = p.SlicePtr(runs)
	}
	if r.URL.Query().Get("progress") == "1" || r.URL.Query().Get("requests") == "1" {
		requests, err := store.List[model.Request](ctx, tx, "SELECT data FROM requests WHERE status='pending' AND chat_id IN "+visible+" ORDER BY rowid", args...)
		if err != nil {
			return nil, err
		}
		out.Requests = p.SlicePtr(requests)
	}
	if len(out.Conversations) > 0 {
		if protected, pErr := app.ProtectedAttentionSessionsTx(ctx, tx); pErr == nil {
			app.ApplyProtectedAttention(out.Conversations, protected)
		} else {
			return nil, pErr
		}
		if err := store.ApplyConversationSyncSeqTx(ctx, tx, out.Conversations); err != nil {
			return nil, err
		}
	}
	if lastMutID, mErr := store.ClientLastMutationIDTx(ctx, tx, scope.HubID, scope.SpaceID, q.actor.device); mErr == nil {
		out.LastMutationID = lastMutID
	}
	out.Cursor = cursor.Sequence
	out.SyncCursor = &cursor
	out.TagResources()
	return out, nil
}

func peerPage(r *http.Request) (int64, int, error) {
	q := r.URL.Query()
	var before int64
	limit := 40
	var err error
	if q.Has("before") {
		before, err = strconv.ParseInt(q.Get("before"), 10, 64)
		if err != nil || before < 0 {
			return 0, 0, &app.Error{Status: 400, Message: "invalid page cursor"}
		}
	}
	if q.Has("limit") {
		limit, err = strconv.Atoi(q.Get("limit"))
		if err != nil || limit < 1 || limit > p.MaxHistoryPageSize {
			return 0, 0, &app.Error{Status: 400, Message: "page size must be between 1 and " + strconv.Itoa(p.MaxHistoryPageSize)}
		}
	}
	return before, limit, nil
}
func peerRunFinishedOrPaused(r *model.Run) bool {
	if r.FinishedAt != "" || r.Status == "paused" {
		return true
	}
	switch r.Status {
	case "completed", "failed", "interrupted", "cancelled":
		return true
	default:
		return false
	}
}

func peerRunDiffSummary(r *model.Run) *model.RunDiffSummary {
	if !peerRunFinishedOrPaused(r) {
		return nil
	}
	var summary model.RunDiffSummary
	addFiles := func(files []model.DiffFile) {
		for _, f := range files {
			if f.Path == "" {
				continue
			}
			summary.Files++
			summary.Additions += f.Additions
			summary.Deletions += f.Deletions
		}
	}
	if native := r.TurnDiff; native != nil {
		if native.Reported && native.Error == "" {
			addFiles(native.Files)
		}
	} else {
		for _, change := range r.Changes {
			if change.Error == "" {
				addFiles(change.Files)
			}
		}
	}
	if summary.Files == 0 {
		return nil
	}
	return &summary
}

func peerRun(r *model.Run, includeWorkspace bool) {
	if summary := peerRunDiffSummary(r); summary != nil {
		r.Diff = summary
	} else if !peerRunFinishedOrPaused(r) {
		r.Diff = nil
	}
	r.ChannelPrompt = ""
	r.ChannelContext = ""
	r.TurnDiff = nil
	r.Changes = nil
	r.NativeTurnID = nil
	if !includeWorkspace {
		r.ScopePaths = nil
	}
}
func mutatedRunIDsSinceTx(ctx context.Context, tx store.Queryer, afterSeq int64, chatID string) (map[string]bool, bool) {
	if afterSeq <= 0 {
		return nil, false
	}
	var minSeq int64
	if err := tx.QueryRowContext(ctx, "SELECT COALESCE(MIN(sequence), 0) FROM events").Scan(&minSeq); err != nil {
		return nil, true
	}
	if minSeq > 0 && afterSeq < minSeq-1 {
		// Events since afterSeq were pruned; keep full window so no mutated runs are missed.
		return nil, true
	}
	rows, err := tx.QueryContext(ctx, `SELECT DISTINCT COALESCE(json_extract(data,'$.runId'),'')
		FROM events
		WHERE sequence > ?1
		  AND COALESCE(json_extract(data,'$.runId'),'') <> ''
		  AND (?2 = '' OR COALESCE(json_extract(data,'$.chatId'),'') IN ('', ?2))`, afterSeq, chatID)
	if err != nil {
		return nil, true
	}
	defer rows.Close()
	mutated := map[string]bool{}
	for rows.Next() {
		var rid string
		if err := rows.Scan(&rid); err != nil {
			return nil, true
		}
		if rid != "" {
			mutated[rid] = true
		}
	}
	if err := rows.Err(); err != nil {
		return nil, true
	}
	return mutated, false
}

func filterRunsAfter(runs []model.Run, afterSeq int64, mutatedOpts ...map[string]bool) []model.Run {
	if afterSeq <= 0 || len(runs) == 0 {
		return runs
	}
	var mutated map[string]bool
	if len(mutatedOpts) > 0 {
		mutated = mutatedOpts[0]
	}
	out := make([]model.Run, 0, len(runs))
	for _, r := range runs {
		if r.Sequence > afterSeq || mutated[r.ID] || r.Status == "starting" || r.Status == "running" || r.Status == "waiting_user" || r.Status == "cancelling" || r.Status == "unknown" || r.Status == "queued" || r.Status == "paused" {
			out = append(out, r)
		}
	}
	return out
}
func projectPeerSteps(run *model.Run, mode string) {
	if mode == "lazy" || mode == "collapsed" {
		run.DeferCompletedSteps()
	}
}

func (q *peerRequest) agentTopics(_ http.ResponseWriter, r *http.Request) (any, error) {
	b, l, e := peerPage(r)
	if e != nil {
		return nil, e
	}
	afterSeq, _ := strconv.ParseInt(r.URL.Query().Get("after"), 10, 64)
	steps := r.URL.Query().Get("steps")
	lazySteps := steps == "lazy" || steps == "collapsed"
	lazy := lazySteps || r.URL.Query().Get("toolOutput") == "lazy"
	allowWorkspace := q.policy.level.Allows(p.AccessWorkspace)
	scope := q.actor.scope
	page, e := q.host.App.Store.AgentTopicsPageWithOptions(r.Context(), r.PathValue("id"), b, l, store.PageOptions{
		ThroughID:            r.URL.Query().Get("through"),
		After:                afterSeq,
		LazyToolOutputs:      lazy,
		LazySteps:            lazySteps,
		IncludeTopicPreviews: true,
		IncludeMain:          r.URL.Query().Get("includeMain") == "1",
		PeerScope:            &scope,
	})
	if e != nil {
		return nil, e
	}
	for i := range page.Runs {
		peerRun(&page.Runs[i], allowWorkspace)
		projectPeerSteps(&page.Runs[i], steps)
	}
	for sid, preview := range page.TopicPreviews {
		for i := range preview {
			peerRun(&preview[i], allowWorkspace)
			projectPeerSteps(&preview[i], steps)
		}
		page.TopicPreviews[sid] = preview
	}
	for i := range page.Sessions {
		peerSession(&page.Sessions[i], allowWorkspace)
	}
	if page.Delegations != nil {
		page.Requests = q.appendDelegatedChildRequests(r.Context(), page.Requests, *page.Delegations)
	}
	return page, nil
}
func (q *peerRequest) chat(_ http.ResponseWriter, r *http.Request) (any, error) {
	b, l, e := peerPage(r)
	if e != nil {
		return nil, e
	}
	ctx := r.Context()
	query := r.URL.Query()
	hasBefore := query.Has("before")
	through := query.Get("through")
	afterSeq, _ := strconv.ParseInt(query.Get("after"), 10, 64)
	if afterSeq < 0 {
		afterSeq = 0
	}
	forwardPage := through != "" || (afterSeq > 0 && !hasBefore)
	deltaMode := !forwardPage && hasBefore && b == 0 && afterSeq > 0
	steps := query.Get("steps")
	allowWorkspace := q.policy.level.Allows(p.AccessWorkspace)
	lazySteps := steps == "lazy" || steps == "collapsed"
	opts := store.PageOptions{
		LazyToolOutputs: lazySteps || query.Get("toolOutput") == "lazy",
		LazySteps:       lazySteps,
	}
	if forwardPage {
		opts.ThroughID = through
		opts.After = afterSeq
	}

	tx, err := q.host.App.Store.ReadDB().BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()

	page, e := q.host.App.Store.ChatPageTx(ctx, tx, r.PathValue("id"), b, l, opts)
	if e != nil {
		return nil, e
	}
	windowRunIDs := make([]string, 0, len(page.Runs))
	var windowMinSeq int64
	for _, run := range page.Runs {
		windowRunIDs = append(windowRunIDs, run.ID)
		if run.Sequence > 0 && (windowMinSeq == 0 || run.Sequence < windowMinSeq) {
			windowMinSeq = run.Sequence
		}
	}
	if deltaMode {
		mutated, keepAll := mutatedRunIDsSinceTx(ctx, tx, afterSeq, page.Chat.ID)
		if !keepAll {
			page.Runs = filterRunsAfter(page.Runs, afterSeq, mutated)
		}
	}
	for i := range page.Runs {
		peerRun(&page.Runs[i], allowWorkspace)
		projectPeerSteps(&page.Runs[i], steps)
	}
	for i := range page.Sessions {
		peerSession(&page.Sessions[i], allowWorkspace)
	}
	page.Requests, e = q.pageRequestsQuery(ctx, tx, page.Chat.ID, "", page.Runs)
	if e != nil {
		return nil, e
	}
	var delegations *model.ChatDelegations
	if d, dErr := q.scopedChatDelegationsTx(ctx, tx, page.Chat.ID); dErr == nil {
		delegations = &d
		page.Requests = q.appendDelegatedChildRequestsQuery(ctx, tx, page.Requests, d)
	}
	queued, e := store.List[model.Run](ctx, tx, `SELECT `+store.RunWithWaitingOn+` FROM runs r
		LEFT JOIN channel_deliveries d ON d.run_id=r.id AND d.part='answer'
		WHERE r.chat_id=? AND r.status='queued' AND coalesce(json_extract(r.data,'$.superseded'),0)=0 ORDER BY r.sequence ASC`, page.Chat.ID)
	if e != nil {
		return nil, e
	}
	for i := range queued {
		peerRun(&queued[i], allowWorkspace)
	}
	return struct {
		model.ChatView
		QueuedRuns        []model.Run            `json:"queuedRuns,omitempty"`
		Delegations       *model.ChatDelegations `json:"delegations,omitempty"`
		WindowRunIDs      []string               `json:"windowRunIds,omitempty"`
		WindowMinSequence int64                  `json:"windowMinSequence,omitempty"`
	}{page, queued, delegations, windowRunIDs, windowMinSeq}, nil
}
func (q *peerRequest) pageRequestsQuery(ctx context.Context, db store.Queryer, chat, session string, runs []model.Run) ([]model.Request, error) {
	ids := make([]string, 0, len(runs))
	for _, run := range runs {
		ids = append(ids, run.ID)
	}
	return store.List[model.Request](ctx, db, `SELECT q.data FROM requests q
		JOIN runs r ON r.id=q.run_id WHERE (?1='' OR q.chat_id=?1) AND (?2='' OR r.session_id=?2)
		AND (q.status='pending' OR q.run_id IN (SELECT value FROM json_each(?3))) ORDER BY q.rowid`, chat, session, store.JSON(ids))
}
func (q *peerRequest) topics(_ http.ResponseWriter, r *http.Request) (any, error) {
	b, l, e := peerPage(r)
	if e != nil {
		return nil, e
	}
	return q.host.App.Store.ChatTopicsPage(r.Context(), r.PathValue("id"), b, l)
}
func (q *peerRequest) runs(_ http.ResponseWriter, r *http.Request) (any, error) {
	b, l, e := peerPage(r)
	if e != nil {
		return nil, e
	}
	ctx := r.Context()
	query := r.URL.Query()
	hasBefore := query.Has("before")
	through := query.Get("through")
	afterSeq, _ := strconv.ParseInt(query.Get("after"), 10, 64)
	if afterSeq < 0 {
		afterSeq = 0
	}
	forwardPage := through != "" || (afterSeq > 0 && !hasBefore)
	deltaMode := !forwardPage && hasBefore && b == 0 && afterSeq > 0
	steps := query.Get("steps")
	allowWorkspace := q.policy.level.Allows(p.AccessWorkspace)
	sessionID := r.PathValue("id")
	lazySteps := steps == "lazy" || steps == "collapsed"
	opts := store.PageOptions{
		LazyToolOutputs: lazySteps || query.Get("toolOutput") == "lazy",
		LazySteps:       lazySteps,
	}
	if forwardPage {
		opts.ThroughID = through
		opts.After = afterSeq
	}

	tx, err := q.host.App.Store.ReadDB().BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()

	page, e := q.host.App.Store.SessionRunPageTx(ctx, tx, sessionID, b, l, opts)
	if e != nil {
		return nil, e
	}
	windowRunIDs := make([]string, 0, len(page.Runs))
	var windowMinSeq int64
	for _, run := range page.Runs {
		windowRunIDs = append(windowRunIDs, run.ID)
		if run.Sequence > 0 && (windowMinSeq == 0 || run.Sequence < windowMinSeq) {
			windowMinSeq = run.Sequence
		}
	}
	var sess *model.Session
	chatID := ""
	if s, sErr := store.Get[model.Session](ctx, tx, "SELECT data FROM sessions WHERE id=?", sessionID); sErr == nil {
		chatID = s.ChatID
		if s.Kind == "main" && strings.TrimSpace(s.Title) == "" && s.ChatID != "" {
			var chatTitle string
			if tErr := tx.QueryRowContext(ctx, "SELECT COALESCE(json_extract(data,'$.title'),'') FROM chats WHERE id=?", s.ChatID).Scan(&chatTitle); tErr == nil && chatTitle != "" {
				s.Title = chatTitle
			}
		}
		peerSession(&s, allowWorkspace)
		sess = &s
	}
	if chatID == "" && len(page.Runs) > 0 {
		chatID = page.Runs[0].ChatID
	}
	if deltaMode {
		mutated, keepAll := mutatedRunIDsSinceTx(ctx, tx, afterSeq, chatID)
		if !keepAll {
			page.Runs = filterRunsAfter(page.Runs, afterSeq, mutated)
		}
	}
	for i := range page.Runs {
		peerRun(&page.Runs[i], allowWorkspace)
		projectPeerSteps(&page.Runs[i], steps)
	}
	queued, err := store.List[model.Run](ctx, tx, `SELECT `+store.RunWithWaitingOn+` FROM runs r
		LEFT JOIN channel_deliveries d ON d.run_id=r.id AND d.part='answer'
		WHERE r.session_id=? AND r.status='queued' AND coalesce(json_extract(r.data,'$.superseded'),0)=0 ORDER BY r.sequence ASC`, sessionID)
	if err != nil {
		return nil, err
	}
	for i := range queued {
		peerRun(&queued[i], allowWorkspace)
	}
	requests, err := q.pageRequestsQuery(ctx, tx, "", sessionID, page.Runs)
	var delegations *model.ChatDelegations
	if err == nil && chatID != "" {
		if d, dErr := q.scopedChatDelegationsTx(ctx, tx, chatID); dErr == nil {
			delegations = &d
			requests = q.appendDelegatedChildRequestsQuery(ctx, tx, requests, d)
		}
	}
	page.Requests = requests
	return struct {
		model.SessionRuns
		Session           *model.Session         `json:"session,omitempty"`
		QueuedRuns        []model.Run            `json:"queuedRuns,omitempty"`
		Delegations       *model.ChatDelegations `json:"delegations,omitempty"`
		WindowRunIDs      []string               `json:"windowRunIds,omitempty"`
		WindowMinSequence int64                  `json:"windowMinSequence,omitempty"`
	}{page, sess, queued, delegations, windowRunIDs, windowMinSeq}, err
}
func (q *peerRequest) inheritedRuns(_ http.ResponseWriter, r *http.Request) (any, error) {
	allowWorkspace := q.policy.level.Allows(p.AccessWorkspace)
	limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
	v, err := q.host.App.Store.InheritedRuns(r.Context(), r.PathValue("id"), limit)
	if err != nil {
		return nil, err
	}
	for i := range v.Runs {
		peerRun(&v.Runs[i], allowWorkspace)
		projectPeerSteps(&v.Runs[i], "lazy")
	}
	return v, nil
}
func (q *peerRequest) forkSession(w http.ResponseWriter, r *http.Request) (any, error) {
	var in model.ForkSessionInput
	if err := peerBody(w, r, &in); err != nil {
		return nil, err
	}
	v, err := q.host.App.ForkSession(r.Context(), r.PathValue("id"), in)
	if err != nil {
		return nil, err
	}
	allowWorkspace := q.policy.level.Allows(p.AccessWorkspace)
	peerSession(&v.Session, allowWorkspace)
	if v.Root != nil {
		peerRun(v.Root, allowWorkspace)
	}
	return v, nil
}
func (q *peerRequest) contextReset(w http.ResponseWriter, r *http.Request) (any, error) {
	var in model.ContextResetInput
	if err := peerBody(w, r, &in); err != nil {
		return nil, err
	}
	v, err := q.host.App.ResetSessionContext(r.Context(), r.PathValue("id"), in)
	if err != nil {
		return nil, err
	}
	peerSession(&v.Session, q.policy.level.Allows(p.AccessWorkspace))
	return v, nil
}
func (q *peerRequest) undoContextReset(w http.ResponseWriter, r *http.Request) (any, error) {
	var in struct {
		ResetID string `json:"resetId,omitempty"`
	}
	if err := peerBody(w, r, &in); err != nil {
		return nil, err
	}
	sess, err := q.host.App.UndoSessionContextReset(r.Context(), r.PathValue("id"), in.ResetID)
	if err != nil {
		return nil, err
	}
	peerSession(&sess, q.policy.level.Allows(p.AccessWorkspace))
	return sess, nil
}

func peerSession(s *model.Session, allowWorkspace bool) {
	s.NativeID = ""
	for i := range s.ContextResets {
		s.ContextResets[i].PreviousNativeID = ""
	}
	if !allowWorkspace {
		s.Scope = model.Scope{}
	}
}
func peerBody(w http.ResponseWriter, r *http.Request, v any) error {
	limit := int64(p.MaxFrame)
	if (r.Method == "PUT" && strings.HasSuffix(r.URL.Path, "/file")) || (r.Method == "POST" && strings.HasSuffix(r.URL.Path, "/avatars")) {
		limit = p.MaxPeerBody
	}
	d := json.NewDecoder(http.MaxBytesReader(w, r.Body, limit))
	d.DisallowUnknownFields()
	if err := d.Decode(v); err != nil {
		return &app.Error{Status: 400, Message: err.Error()}
	}
	if err := d.Decode(new(any)); err != io.EOF {
		return &app.Error{Status: 400, Message: "unexpected trailing JSON"}
	}
	return nil
}

func peerOptionalBody(w http.ResponseWriter, r *http.Request, v any) error {
	if r.Body == nil || r.Body == http.NoBody {
		return nil
	}
	raw, err := io.ReadAll(http.MaxBytesReader(w, r.Body, int64(p.MaxFrame)))
	if err != nil {
		return &app.Error{Status: 400, Message: err.Error()}
	}
	if len(bytes.TrimSpace(raw)) == 0 {
		return nil
	}
	d := json.NewDecoder(bytes.NewReader(raw))
	d.DisallowUnknownFields()
	if err := d.Decode(v); err != nil {
		return &app.Error{Status: 400, Message: err.Error()}
	}
	if err := d.Decode(new(any)); err != io.EOF {
		return &app.Error{Status: 400, Message: "unexpected trailing JSON"}
	}
	return nil
}
func (q *peerRequest) apply(r *http.Request, i p.Intent) (p.Receipt, error) {
	if _, err := uuid.Parse(i.ID); err != nil {
		return p.Receipt{}, &app.Error{Status: 400, Message: "commandId must be a UUID"}
	}
	i.DeviceID = q.host.App.Store.DeviceID
	i.ActorUserID = q.actor.user
	i.OriginDeviceID = q.actor.device
	q.host.configMu.RLock()
	defer q.host.configMu.RUnlock()
	policy, err := q.host.peerPolicy(r.Context(), q.actor)
	if err != nil {
		return p.Receipt{}, os.ErrPermission
	}
	if len(i.AttachmentIDs) > 0 && !policy.level.Allows(p.AccessWorkspace) {
		return p.Receipt{}, os.ErrPermission
	}
	kind, id := "chat", i.ChatID
	if id == "" {
		kind, id = "agent", i.AgentID
	}
	if _, err := q.target(r.Context(), kind, id); err != nil {
		return p.Receipt{}, err
	}
	if i.EditRunID != "" {
		if _, err := q.target(r.Context(), "run", i.EditRunID); err != nil {
			return p.Receipt{}, err
		}
	}
	if i.ReplaceRunID != "" {
		if _, err := q.target(r.Context(), "run", i.ReplaceRunID); err != nil {
			return p.Receipt{}, err
		}
	}
	for _, depID := range i.AfterRunIDs {
		if _, err := q.target(r.Context(), "run", depID); err != nil {
			return p.Receipt{}, err
		}
	}
	if r.URL.Path == "/peer/v1/delegations" {
		ctx := r.Context()
		if previous, e := q.host.App.RemoteReceipt(ctx, model.SharedScope{HubID: q.host.App.Store.DeviceID, SpaceID: app.PeerCommandSpace}, i); !errors.Is(e, sql.ErrNoRows) {
			return previous, e
		}
		if previous, e := q.reviewReceipt(ctx, i.ID, &i); !errors.Is(e, sql.ErrNoRows) {
			return previous, e
		}
		auto, e := q.host.delegationPermitted(ctx, q.actor.scope, i)
		if e != nil {
			return p.Receipt{}, e
		}
		if !auto {
			eligible, e := q.host.delegationAllowed(ctx, q.actor.scope, i, true)
			if e != nil {
				return p.Receipt{}, e
			}
			if !eligible {
				return p.Receipt{}, os.ErrPermission
			}
			pending := p.Receipt{ID: i.ID, Status: "pending"}
			_, e = q.host.App.Store.DB.ExecContext(ctx, "INSERT INTO peer_delegation_reviews(hub,space,id,intent,grant,receipt) VALUES(?,?,?,?,?,?)", q.actor.scope.HubID, q.actor.scope.SpaceID, i.ID, store.JSON(i), store.JSON(q.actor.lan), store.JSON(pending))
			return pending, e
		}
	}
	return q.host.App.ApplyPeer(r.Context(), q.actor.scope, i)
}
func (q *peerRequest) message(w http.ResponseWriter, r *http.Request) (any, error) {
	var in model.SendInput
	if err := peerBody(w, r, &in); err != nil {
		return nil, err
	}
	if cmdName, _ := provider.Command(in.Text, len(in.AttachmentIDs) != 0, len(in.References) != 0); strings.EqualFold(cmdName, "remember") && !q.policy.level.Allows(p.AccessAdmin) {
		return nil, os.ErrPermission
	}
	var refs []p.Reference
	if len(in.References) > 0 {
		refs = make([]p.Reference, 0, len(in.References))
		for _, ref := range in.References {
			var sec *p.SecretReference
			if ref.Secret != nil {
				sec = &p.SecretReference{
					ID:        ref.Secret.ID,
					Source:    ref.Secret.Source,
					Hint:      ref.Secret.Hint,
					Provider:  ref.Secret.Provider,
					ExpiresAt: ref.Secret.ExpiresAt,
					Revoked:   ref.Secret.Revoked,
				}
			}
			refs = append(refs, p.Reference{
				Kind:         ref.Kind,
				Name:         ref.Name,
				ID:           ref.ID,
				DeviceID:     ref.DeviceID,
				DeviceName:   ref.DeviceName,
				Path:         ref.Path,
				Provider:     ref.Provider,
				Description:  ref.Description,
				ArgumentHint: ref.ArgumentHint,
				Secret:       sec,
				Start:        ref.Start,
				End:          ref.End,
			})
		}
	}
	var sel *p.ModelSelection
	if in.Selection != nil {
		sel = &p.ModelSelection{
			Provider:   in.Selection.Provider,
			Model:      in.Selection.Model,
			Effort:     in.Selection.Effort,
			Fast:       in.Selection.Fast,
			Speed:      in.Selection.Speed,
			Permission: in.Selection.Permission,
		}
	}
	var quote *p.MessageQuote
	if in.Quote != nil {
		quote = &p.MessageQuote{
			RunID:  in.Quote.RunID,
			Role:   in.Quote.Role,
			Author: in.Quote.Author,
			Text:   in.Quote.Text,
		}
	}
	return q.apply(r, p.Intent{
		ID:                   in.CommandID,
		Kind:                 "send",
		AgentID:              in.AgentID,
		ChatID:               in.ChatID,
		SessionID:            in.SessionID,
		Operation:            in.Operation,
		Delivery:             in.Delivery,
		SteerRunID:           in.SteerRunID,
		AfterRunIDs:          in.AfterRunIDs,
		EditRunID:            in.EditRunID,
		ReplaceRunID:         in.ReplaceRunID,
		HandoffFromSessionID: in.HandoffFromSessionID,
		ReferenceSource:      in.ReferenceSource,
		Quiet:                in.Quiet,
		Text:                 in.Text,
		Selection:            sel,
		AttachmentIDs:        in.AttachmentIDs,
		References:           refs,
		Quote:                quote,
		WorkingCopyID:        in.WorkingCopyID,
	})
}
func (q *peerRequest) createComparison(w http.ResponseWriter, r *http.Request) (any, error) {
	var in model.ComparisonInput
	if err := peerBody(w, r, &in); err != nil {
		return nil, err
	}
	if _, err := uuid.Parse(in.CommandID); err != nil {
		return nil, &app.Error{Status: 400, Message: "commandId must be a UUID"}
	}
	q.host.configMu.RLock()
	defer q.host.configMu.RUnlock()
	policy, err := q.host.peerPolicy(r.Context(), q.actor)
	if err != nil {
		return nil, os.ErrPermission
	}
	if len(in.AttachmentIDs) > 0 && !policy.level.Allows(p.AccessWorkspace) {
		return nil, os.ErrPermission
	}
	if strings.EqualFold(strings.TrimSpace(in.Mode), model.ComparisonModeWorktree) && !policy.level.Allows(p.AccessWorkspace) {
		return nil, os.ErrPermission
	}
	kind, id := "chat", in.ChatID
	if id == "" {
		kind, id = "agent", in.AgentID
	}
	if _, err := q.target(r.Context(), kind, id); err != nil {
		return nil, err
	}
	checkedAgents := map[string]bool{}
	for _, agentID := range in.AgentIDs {
		if checkedAgents[agentID] {
			continue
		}
		checkedAgents[agentID] = true
		if _, err := q.target(r.Context(), "agent", agentID); err != nil {
			return nil, err
		}
	}
	for _, contender := range in.Contenders {
		if checkedAgents[contender.AgentID] {
			continue
		}
		checkedAgents[contender.AgentID] = true
		if _, err := q.target(r.Context(), "agent", contender.AgentID); err != nil {
			return nil, err
		}
	}
	return q.host.App.SendComparison(r.Context(), in)
}
func (q *peerRequest) comparisonScopeInfo(_ http.ResponseWriter, r *http.Request) (any, error) {
	if !q.policy.level.Allows(p.AccessWorkspace) {
		return model.ComparisonScopeInfo{}, nil
	}
	return q.host.App.ComparisonScopeInfo(r.Context(), r.PathValue("id"), r.URL.Query().Get("chatId"))
}
func (q *peerRequest) comparison(_ http.ResponseWriter, r *http.Request) (any, error) {
	ctx := r.Context()
	id := r.PathValue("id")
	allowWorkspace := q.policy.level.Allows(p.AccessWorkspace)
	lazySteps := r.URL.Query().Get("steps") == "lazy"
	results, err := q.host.App.ComparisonResultsLazy(ctx, id, lazySteps)
	if err != nil {
		return nil, err
	}
	visible := make([]model.ComparisonResult, 0, len(results))
	runIDs := make([]string, 0, len(results))
	for _, item := range results {
		if _, err := q.target(ctx, "agent", item.Session.AgentID); err != nil {
			continue
		}
		peerSession(&item.Session, allowWorkspace)
		peerRun(&item.Run, allowWorkspace)
		if lazySteps {
			item.Run.DeferCompletedSteps()
		}
		runIDs = append(runIDs, item.Run.ID)
		visible = append(visible, item)
	}
	requests, err := store.List[model.Request](ctx, q.host.App.Store.ReadDB(), `SELECT data FROM requests
		WHERE run_id IN (SELECT value FROM json_each(?)) ORDER BY rowid`, store.JSON(runIDs))
	if err != nil {
		return nil, err
	}
	if requests == nil {
		requests = []model.Request{}
	}
	return p.PeerComparison{Results: visible, Requests: requests}, nil
}
func (q *peerRequest) comparisonAdoptPreflight(_ http.ResponseWriter, r *http.Request) (any, error) {
	if !q.policy.level.Allows(p.AccessWorkspace) {
		return nil, os.ErrPermission
	}
	return q.host.App.PreflightAdoptComparison(r.Context(), r.PathValue("id"), r.URL.Query().Get("sessionId"))
}
func (q *peerRequest) adoptComparison(w http.ResponseWriter, r *http.Request) (any, error) {
	var in model.ComparisonAdoptInput
	if err := peerBody(w, r, &in); err != nil {
		return nil, err
	}
	return q.host.App.AdoptComparison(r.Context(), r.PathValue("id"), in)
}
func (q *peerRequest) discardComparison(_ http.ResponseWriter, r *http.Request) (any, error) {
	return q.host.App.DiscardComparison(r.Context(), r.PathValue("id"))
}
func (q *peerRequest) receipt(_ http.ResponseWriter, r *http.Request) (any, error) {
	scope := q.actor.scope
	receipt, err := store.Get[p.Receipt](r.Context(), q.host.App.Store.ReadDB(), `SELECT r.receipt FROM remote_commands r JOIN peer_chats v ON v.chat_id=json_extract(r.receipt,'$.chatId') WHERE v.hub=? AND v.space=? AND r.id=? AND r.hub=? AND r.space=?`, scope.HubID, scope.SpaceID, r.PathValue("id"), q.host.App.Store.DeviceID, app.PeerCommandSpace)
	if errors.Is(err, sql.ErrNoRows) {
		return q.reviewReceipt(r.Context(), r.PathValue("id"), nil)
	}
	return receipt, err
}
func (q *peerRequest) command(w http.ResponseWriter, r *http.Request, resource, kind string) (any, error) {
	var in struct {
		CommandID     string              `json:"commandId"`
		Allow         *bool               `json:"allow"`
		Permission    string              `json:"permission"`
		Provider      string              `json:"provider"`
		OptionID      string              `json:"optionId"`
		AttachmentIDs map[string][]string `json:"attachmentIds,omitempty"`
		Answers       map[string][]string `json:"answers"`
		NativeTurnID  string              `json:"nativeTurnId"`
	}
	if err := peerBody(w, r, &in); err != nil {
		return nil, err
	}
	id := r.PathValue("id")
	chat, err := q.target(r.Context(), resource, id)
	if err != nil {
		return nil, err
	}
	i := p.Intent{ID: in.CommandID, Kind: kind, ChatID: chat}
	switch resource {
	case "run":
		i.RunID = id
		if kind == "allow_run" {
			i.AllowApprovals = in.Allow
		}
		if kind == "set_permission" {
			i.Permission = in.Permission
		}
		if kind == "retry" {
			i.Provider = in.Provider
		}
	case "session":
		i.SessionID = id
	case "request":
		i.RequestID = id
		if kind == "answer" {
			i.Answer = &p.Answer{Allow: in.Allow != nil && *in.Allow, OptionID: in.OptionID, Answers: in.Answers, AttachmentIDs: in.AttachmentIDs}
		}
	}
	return q.apply(r, i)
}
func (q *peerRequest) queueAction(w http.ResponseWriter, r *http.Request) (any, error) {
	var in struct {
		CommandID  string `json:"commandId"`
		Action     string `json:"action"`
		SteerRunID string `json:"steerRunId"`
	}
	if err := peerBody(w, r, &in); err != nil {
		return nil, err
	}
	if q.actor.draining && (in.Action == "send" || in.Action == "run_now") {
		return nil, &app.Error{Status: 409, Message: "device is draining"}
	}
	id := r.PathValue("id")
	chat, err := q.target(r.Context(), "run", id)
	if err != nil {
		return nil, err
	}
	return q.apply(r, p.Intent{
		ID:         in.CommandID,
		Kind:       "queue_action",
		ChatID:     chat,
		RunID:      id,
		Operation:  in.Action,
		SteerRunID: in.SteerRunID,
	})
}
func (q *peerRequest) cancelAutoRetry(_ http.ResponseWriter, r *http.Request) (any, error) {
	if q.policy.readOnly {
		return nil, os.ErrPermission
	}
	run, err := q.host.App.CancelAutoRetry(r.Context(), r.PathValue("id"))
	if err != nil {
		return nil, err
	}
	peerRun(&run, q.policy.level.Allows(p.AccessWorkspace))
	return run, nil
}
func (q *peerRequest) actOnRunNotifications(w http.ResponseWriter, r *http.Request) (any, error) {
	if q.actor.draining || q.policy.readOnly {
		return nil, os.ErrPermission
	}
	var in model.NotificationActInput
	if err := peerBody(w, r, &in); err != nil {
		return nil, err
	}
	res, err := q.host.App.ActOnRunNotifications(r.Context(), r.PathValue("id"), in)
	if err != nil {
		return nil, err
	}
	includeWorkspace := q.policy.level.Allows(p.AccessWorkspace)
	peerRun(&res.Run, includeWorkspace)
	peerRun(&res.SourceRun, includeWorkspace)
	return res, nil
}
func (q *peerRequest) autoRetrySettings(_ http.ResponseWriter, r *http.Request) (any, error) {
	return q.host.App.AutoRetrySettings(r.Context())
}
func (q *peerRequest) saveAutoRetrySettings(w http.ResponseWriter, r *http.Request) (any, error) {
	if q.policy.readOnly {
		return nil, os.ErrPermission
	}
	var in model.AutoRetrySettings
	if err := peerBody(w, r, &in); err != nil {
		return nil, err
	}
	return q.host.App.SaveAutoRetrySettings(r.Context(), in)
}
func (q *peerRequest) guardrailSettings(_ http.ResponseWriter, r *http.Request) (any, error) {
	return q.host.App.GuardrailSettings(r.Context())
}
func (q *peerRequest) saveGuardrailSettings(w http.ResponseWriter, r *http.Request) (any, error) {
	if q.policy.readOnly {
		return nil, os.ErrPermission
	}
	var in model.GuardrailSettings
	if err := peerBody(w, r, &in); err != nil {
		return nil, err
	}
	return q.host.App.SaveGuardrailSettings(r.Context(), in)
}
func (q *peerRequest) keepAwakeSettings(_ http.ResponseWriter, r *http.Request) (any, error) {
	return q.host.App.KeepAwakeSettings(r.Context())
}
func (q *peerRequest) saveKeepAwakeSettings(w http.ResponseWriter, r *http.Request) (any, error) {
	if q.policy.readOnly {
		return nil, os.ErrPermission
	}
	var in model.KeepAwakeSettings
	if err := peerBody(w, r, &in); err != nil {
		return nil, err
	}
	return q.host.App.SaveKeepAwakeSettings(r.Context(), in)
}
func (q *peerRequest) terminalSettings(_ http.ResponseWriter, r *http.Request) (any, error) {
	return q.host.App.TerminalSettings(r.Context())
}
func (q *peerRequest) saveTerminalSettings(w http.ResponseWriter, r *http.Request) (any, error) {
	if q.policy.readOnly {
		return nil, os.ErrPermission
	}
	var in model.TerminalSettings
	if err := peerBody(w, r, &in); err != nil {
		return nil, err
	}
	return q.host.App.SaveTerminalSettings(r.Context(), in)
}
func (q *peerRequest) listScriptDecisions(_ http.ResponseWriter, r *http.Request) (any, error) {
	return q.host.App.ListScriptDecisions(r.Context(), r.URL.Query().Get("status"))
}
func (q *peerRequest) answerScriptDecision(w http.ResponseWriter, r *http.Request) (any, error) {
	if q.policy.readOnly {
		return nil, os.ErrPermission
	}
	var in model.ScriptDecisionAnswer
	if err := peerBody(w, r, &in); err != nil {
		return nil, err
	}
	return q.host.App.AnswerScriptDecision(r.Context(), r.PathValue("id"), in)
}
func (q *peerRequest) withdrawScriptDecision(_ http.ResponseWriter, r *http.Request) (any, error) {
	if q.policy.readOnly {
		return nil, os.ErrPermission
	}
	return q.host.App.WithdrawScriptDecision(r.Context(), r.PathValue("id"))
}
func (q *peerRequest) runAction(w http.ResponseWriter, r *http.Request) (any, error) {
	kind, ok := map[string]string{"pause": "pause", "retry": "retry", "resume": "resume", "stop": "stop", "finish-waiting": "finish_waiting", "resolve": "resolve_unknown", "approvals": "allow_run", "permission": "set_permission"}[r.PathValue("action")]
	if !ok {
		return nil, sql.ErrNoRows
	}
	return q.command(w, r, "run", kind)
}
func (q *peerRequest) retryChannelReply(w http.ResponseWriter, r *http.Request) (any, error) {
	if q.actor.draining || q.policy.readOnly {
		return nil, os.ErrPermission
	}
	var in model.ChannelRetryInput
	if err := peerOptionalBody(w, r, &in); err != nil {
		return nil, err
	}
	if err := q.host.App.RetryChannelReply(r.Context(), r.PathValue("id"), in.ConfirmUnknown); err != nil {
		return nil, err
	}
	return map[string]bool{"queued": true}, nil
}
func (q *peerRequest) channelsSummary(_ http.ResponseWriter, r *http.Request) (any, error) {
	items := q.host.App.ChannelSummaries(r.Context())
	if !q.policy.level.Allows(p.AccessAdmin) {
		for i := range items {
			items[i].Error = ""
			items[i].Instances = nil
		}
	}
	return items, nil
}
func (q *peerRequest) reconnectChannel(_ http.ResponseWriter, r *http.Request) (any, error) {
	if q.actor.draining || q.policy.readOnly {
		return nil, os.ErrPermission
	}
	if err := q.host.App.ReconnectChannelBinding(r.Context(), r.PathValue("bindingId")); err != nil {
		return nil, err
	}
	return map[string]bool{"reconnecting": true}, nil
}
func (q *peerRequest) answer(w http.ResponseWriter, r *http.Request) (any, error) {
	return q.command(w, r, "request", "answer")
}
func (q *peerRequest) cancelRequestTimeout(w http.ResponseWriter, r *http.Request) (any, error) {
	return q.command(w, r, "request", "cancel_request_timeout")
}
func (q *peerRequest) clarifyRequest(w http.ResponseWriter, r *http.Request) (any, error) {
	if q.actor.draining || q.policy.readOnly {
		return nil, os.ErrPermission
	}
	var in struct {
		Question string `json:"question"`
	}
	if err := peerBody(w, r, &in); err != nil {
		return nil, err
	}
	return q.host.App.ClarifyRequest(r.Context(), r.PathValue("id"), in.Question)
}
func (q *peerRequest) resumeQueue(w http.ResponseWriter, r *http.Request) (any, error) {
	return q.command(w, r, "session", "resume_queue")
}
func (q *peerRequest) upsertSessionEvidence(w http.ResponseWriter, r *http.Request) (any, error) {
	if q.actor.draining || q.policy.readOnly {
		return nil, os.ErrPermission
	}
	var in model.SessionEvidenceInput
	if err := peerBody(w, r, &in); err != nil {
		return nil, err
	}
	return q.host.App.UpsertSessionEvidence(r.Context(), r.PathValue("id"), in, "manual", true)
}
func (q *peerRequest) removeSessionEvidence(w http.ResponseWriter, r *http.Request) (any, error) {
	if q.actor.draining || q.policy.readOnly {
		return nil, os.ErrPermission
	}
	return q.host.App.RemoveSessionEvidence(r.Context(), r.PathValue("id"), r.URL.Query().Get("key"))
}
func (q *peerRequest) listPRAlerts(_ http.ResponseWriter, r *http.Request) (any, error) {
	alerts, err := q.host.App.ListOpenPRAlerts(r.Context())
	if err != nil {
		return nil, err
	}
	visible := make([]model.PRWatchAlert, 0, len(alerts))
	for _, al := range alerts {
		if _, err := q.target(r.Context(), "session", al.SessionID); err == nil {
			visible = append(visible, al)
		}
	}
	return visible, nil
}
func (q *peerRequest) dismissPRAlert(_ http.ResponseWriter, r *http.Request) (any, error) {
	if q.actor.draining || q.policy.readOnly {
		return nil, os.ErrPermission
	}
	alertID := r.PathValue("id")
	al, err := q.host.App.GetPRWatchAlert(r.Context(), alertID)
	if err != nil {
		return nil, err
	}
	if _, err := q.target(r.Context(), "session", al.SessionID); err != nil {
		return nil, sql.ErrNoRows
	}
	return map[string]bool{"ok": true}, q.host.App.DismissPRWatchAlert(r.Context(), alertID)
}
func (q *peerRequest) inspectSessionPR(_ http.ResponseWriter, r *http.Request) (any, error) {
	refresh := r.URL.Query().Get("refresh") == "1"
	if refresh && (q.policy.readOnly || q.actor.draining) {
		return nil, os.ErrPermission
	}
	return q.host.App.InspectSessionPR(r.Context(), r.PathValue("id"), refresh)
}
func (q *peerRequest) bindSessionPRWatch(w http.ResponseWriter, r *http.Request) (any, error) {
	if q.actor.draining || q.policy.readOnly {
		return nil, os.ErrPermission
	}
	var in model.BindPRWatchInput
	if err := peerOptionalBody(w, r, &in); err != nil {
		return nil, err
	}
	return q.host.App.BindSessionPRWatch(r.Context(), r.PathValue("id"), in)
}
func (q *peerRequest) unbindSessionPRWatch(_ http.ResponseWriter, r *http.Request) (any, error) {
	if q.actor.draining || q.policy.readOnly {
		return nil, os.ErrPermission
	}
	return map[string]bool{"ok": true}, q.host.App.UnbindSessionPRWatch(r.Context(), r.PathValue("id"))
}
func (q *peerRequest) sendSessionPRFix(w http.ResponseWriter, r *http.Request) (any, error) {
	if q.actor.draining || q.policy.readOnly {
		return nil, os.ErrPermission
	}
	var in struct {
		AlertID string `json:"alertId,omitempty"`
	}
	if err := peerOptionalBody(w, r, &in); err != nil {
		return nil, err
	}
	return q.host.App.SendPRFixToSession(r.Context(), r.PathValue("id"), in.AlertID)
}
func (q *peerRequest) operateSessionPRCheck(w http.ResponseWriter, r *http.Request) (any, error) {
	if q.actor.draining || q.policy.readOnly {
		return nil, os.ErrPermission
	}
	var in model.OperatePRCheckInput
	if err := peerBody(w, r, &in); err != nil {
		return nil, err
	}
	return q.host.App.OperateSessionPRCheck(r.Context(), r.PathValue("id"), in)
}
func (q *peerRequest) renameChat(w http.ResponseWriter, r *http.Request) (any, error) {
	if q.policy.readOnly {
		return nil, os.ErrPermission
	}
	var in struct {
		Title   string `json:"title"`
		TopicID string `json:"topicId,omitempty"`
	}
	if err := peerBody(w, r, &in); err != nil {
		return nil, err
	}
	if in.TopicID != "" {
		if _, err := q.target(r.Context(), "session", in.TopicID); err != nil {
			return nil, err
		}
	}
	if err := q.host.App.RenameConversation(r.Context(), r.PathValue("id"), in.TopicID, in.Title); err != nil {
		return nil, err
	}
	return true, nil
}
func (q *peerRequest) verifySessions(ctx context.Context, sessionIDs []string) error {
	if len(sessionIDs) == 0 {
		return nil
	}
	unique := make([]string, 0, len(sessionIDs))
	seen := make(map[string]struct{}, len(sessionIDs))
	for _, id := range sessionIDs {
		if id == "" {
			return sql.ErrNoRows
		}
		if _, ok := seen[id]; !ok {
			seen[id] = struct{}{}
			unique = append(unique, id)
		}
	}
	if len(unique) == 1 {
		_, err := q.target(ctx, "session", unique[0])
		return err
	}
	var count int
	err := q.host.App.Store.ReadDB().QueryRowContext(ctx,
		`SELECT COUNT(DISTINCT s.id) FROM peer_chats v JOIN sessions s USING(chat_id)
		 WHERE v.hub=?1 AND v.space=?2 AND s.id IN (SELECT value FROM json_each(?3))`,
		q.actor.scope.HubID, q.actor.scope.SpaceID, store.JSON(unique),
	).Scan(&count)
	if err != nil {
		return err
	}
	if count != len(unique) {
		return sql.ErrNoRows
	}
	return nil
}

func (q *peerRequest) read(w http.ResponseWriter, r *http.Request) (any, error) {
	var in struct {
		Items []model.ReadMark `json:"items"`
	}
	if e := peerBody(w, r, &in); e != nil {
		return nil, e
	}
	if len(in.Items) > 500 {
		return nil, &app.Error{Status: 400, Message: "too many read cursors"}
	}
	ids := make([]string, len(in.Items))
	for idx, mark := range in.Items {
		ids[idx] = mark.SessionID
	}
	if e := q.verifySessions(r.Context(), ids); e != nil {
		return nil, e
	}
	return true, q.host.App.MarkSessionsRead(r.Context(), in.Items)
}

func (q *peerRequest) cleared(w http.ResponseWriter, r *http.Request) (any, error) {
	var in struct {
		Items []model.ClearMark `json:"items"`
	}
	if e := peerBody(w, r, &in); e != nil {
		return nil, e
	}
	if len(in.Items) > 500 {
		return nil, &app.Error{Status: 400, Message: "too many cleared cursors"}
	}
	ids := make([]string, len(in.Items))
	for idx, mark := range in.Items {
		ids[idx] = mark.SessionID
	}
	if e := q.verifySessions(r.Context(), ids); e != nil {
		return nil, e
	}
	result, err := q.host.App.MarkSessionsClearedDetailed(r.Context(), in.Items)
	if err != nil || len(result.Rejected) != 0 {
		return result, err
	}
	return true, nil
}

func (q *peerRequest) saveStarredModels(w http.ResponseWriter, r *http.Request) (any, error) {
	var in map[string][]string
	if e := peerBody(w, r, &in); e != nil {
		return nil, e
	}
	return q.host.saveStarredModels(r.Context(), in)
}

func (q *peerRequest) pinned(w http.ResponseWriter, r *http.Request) (any, error) {
	var in struct {
		Items []model.PinMark `json:"items"`
	}
	if e := peerBody(w, r, &in); e != nil {
		return nil, e
	}
	if len(in.Items) > 500 {
		return nil, &app.Error{Status: 400, Message: "too many pin updates"}
	}
	ids := make([]string, len(in.Items))
	for idx, mark := range in.Items {
		ids[idx] = mark.SessionID
	}
	if e := q.verifySessions(r.Context(), ids); e != nil {
		return nil, e
	}
	return true, q.host.App.MarkSessionsPinned(r.Context(), in.Items)
}

func (q *peerRequest) syncMutations(w http.ResponseWriter, r *http.Request) (any, error) {
	var in model.SyncMutationsRequest
	if e := peerBody(w, r, &in); e != nil {
		return nil, e
	}
	controllerID := strings.TrimSpace(q.actor.device)
	if controllerID == "" {
		controllerID = strings.TrimSpace(in.ClientID)
	}
	return q.host.App.ApplySyncMutations(
		r.Context(),
		q.actor.scope,
		controllerID,
		in.Mutations,
		func(ctx context.Context, tx *sql.Tx, sessionID string) (bool, error) {
			var visible bool
			err := tx.QueryRowContext(ctx,
				`SELECT EXISTS(SELECT 1 FROM peer_chats v JOIN sessions s USING(chat_id) WHERE v.hub=?1 AND v.space=?2 AND s.id=?3)`,
				q.actor.scope.HubID, q.actor.scope.SpaceID, sessionID,
			).Scan(&visible)
			return visible, err
		},
	)
}

func (h *Host) peerEventVisible(ctx context.Context, scope model.SharedScope, allowWorks bool, chat string, e *model.Event) (bool, error) {
	if e.ChatID == "" {
		if chat != "" {
			return false, nil
		}
		if realtime.IsRemoteOverviewEvent(e.Type) {
			e.NodeID = h.App.Store.DeviceID
			return true, nil
		}
		if allowWorks && realtime.IsRemoteWorksEvent(e.Type) {
			if e.Type == "agent-memory" && e.AgentID != "" {
				var visible string
				err := h.App.Store.ReadDB().QueryRowContext(ctx,
					"SELECT agent_id FROM peer_agents WHERE hub=?1 AND space=?2 AND agent_id=?3",
					scope.HubID, scope.SpaceID, e.AgentID).Scan(&visible)
				if errors.Is(err, sql.ErrNoRows) {
					return false, nil
				}
				if err != nil {
					return false, err
				}
			}
			e.NodeID = h.App.Store.DeviceID
			return true, nil
		}
		return false, nil
	}
	if chat != "" && e.ChatID != chat {
		return false, nil
	}
	e.NodeID = h.App.Store.DeviceID
	var visible string
	err := h.App.Store.ReadDB().QueryRowContext(ctx,
		"SELECT chat_id FROM peer_chats WHERE hub=?1 AND space=?2 AND chat_id=?3",
		scope.HubID, scope.SpaceID, e.ChatID).Scan(&visible)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	return err == nil, err
}

func projectPeerEvent(e *model.Event, allowWorkspace bool) {
	if e.Run != nil {
		run := *e.Run
		peerRun(&run, allowWorkspace)
		e.Run = &run
	}
	if e.Conversation != nil && !allowWorkspace {
		conversation := *e.Conversation
		conversation.PrimaryRootID, conversation.UsesAgentScope = "", false
		e.Conversation = &conversation
	}
}

func (q *peerRequest) events(w http.ResponseWriter, r *http.Request) (any, error) {
	chat := r.URL.Query().Get("chat")
	ctx := r.Context()
	if chat != "" {
		if _, err := q.target(ctx, "chat", chat); err != nil {
			return nil, err
		}
	}
	_ = http.NewResponseController(w).SetWriteDeadline(time.Time{})
	// Works events are opt-in so older clients keep their chat-only stream.
	allowWorkspace := q.policy.level.Allows(p.AccessWorkspace)
	allowAdmin := q.policy.level.Allows(p.AccessAdmin)
	works := r.URL.Query().Get("scope") == "all" && allowWorkspace
	const streamAuthCacheTTL = 500 * time.Millisecond
	const maxStreamVisibilityCache = 256
	type cachedVisibility struct {
		visible bool
		until   time.Time
		version uint64
	}
	var (
		authCachedUntil time.Time
		authCachedVer   uint64
		chatVisCache    = make(map[string]cachedVisibility, 8)
		agentVisCache   = make(map[string]cachedVisibility, 8)
	)
	eventstream.Serve(w, r, q.host.App.Store, func() bool {
		now := time.Now()
		ver := q.host.policyVersion.Load()
		if ver == authCachedVer && now.Before(authCachedUntil) {
			return true
		}
		policy, err := q.host.peerPolicy(ctx, q.actor)
		if err != nil || policy != q.policy {
			authCachedUntil = time.Time{}
			return false
		}
		until := now.Add(streamAuthCacheTTL)
		if q.actor.lan != nil && q.actor.lan.Expires > 0 {
			if exp := time.Unix(q.actor.lan.Expires, 0); exp.Before(until) {
				until = exp
			}
		}
		authCachedVer = ver
		authCachedUntil = until
		return true
	}, eventstream.View{
		Visible: func(e *model.Event) (bool, error) {
			now := time.Now()
			ver := q.host.policyVersion.Load()
			if e.ChatID == "" {
				if chat != "" {
					return false, nil
				}
				if realtime.IsRemoteOverviewEvent(e.Type) {
					e.NodeID = q.host.App.Store.DeviceID
					return true, nil
				}
				allowWorksEvent := works || (allowAdmin && (e.Type == "agent-memory" || e.Type == "script-decision"))
				if allowWorksEvent && realtime.IsRemoteWorksEvent(e.Type) {
					if e.Type == "agent-memory" && e.AgentID != "" {
						if c, ok := agentVisCache[e.AgentID]; ok && c.version == ver && now.Before(c.until) {
							if c.visible {
								e.NodeID = q.host.App.Store.DeviceID
							}
							return c.visible, nil
						}
						var visible string
						err := q.host.App.Store.ReadDB().QueryRowContext(ctx,
							"SELECT agent_id FROM peer_agents WHERE hub=?1 AND space=?2 AND agent_id=?3",
							q.actor.scope.HubID, q.actor.scope.SpaceID, e.AgentID).Scan(&visible)
						if errors.Is(err, sql.ErrNoRows) {
							if len(agentVisCache) >= maxStreamVisibilityCache {
								clear(agentVisCache)
							}
							agentVisCache[e.AgentID] = cachedVisibility{visible: false, until: now.Add(streamAuthCacheTTL), version: ver}
							return false, nil
						}
						if err != nil {
							return false, err
						}
						if len(agentVisCache) >= maxStreamVisibilityCache {
							clear(agentVisCache)
						}
						agentVisCache[e.AgentID] = cachedVisibility{visible: true, until: now.Add(streamAuthCacheTTL), version: ver}
					}
					e.NodeID = q.host.App.Store.DeviceID
					return true, nil
				}
				return false, nil
			}
			if chat != "" && e.ChatID != chat {
				return false, nil
			}
			if c, ok := chatVisCache[e.ChatID]; ok && c.version == ver && now.Before(c.until) {
				if c.visible {
					e.NodeID = q.host.App.Store.DeviceID
				}
				return c.visible, nil
			}
			ok, err := q.host.peerEventVisible(ctx, q.actor.scope, works, chat, e)
			if err == nil {
				if len(chatVisCache) >= maxStreamVisibilityCache {
					clear(chatVisCache)
				}
				chatVisCache[e.ChatID] = cachedVisibility{visible: ok, until: now.Add(streamAuthCacheTTL), version: ver}
			}
			return ok, err
		},
		Project: func(e *model.Event) {
			projectPeerEvent(e, allowWorkspace)
		},
	})
	return nil, nil
}

// Chat exposes the scoped model choices needed by the composer. Provider
// configuration and credentials are available only to local management.
func (q *peerRequest) composer(w http.ResponseWriter, r *http.Request) (any, error) {
	refreshParam := r.URL.Query().Get("refresh")
	refresh := refreshParam == "true" || refreshParam == "1"
	if refresh {
		_ = http.NewResponseController(w).SetWriteDeadline(time.Time{})
	}
	return q.host.composerMeta(
		r.Context(),
		p.Grant{HubID: q.actor.scope.HubID, SpaceID: q.actor.scope.SpaceID, Controller: p.Identity{ID: q.actor.device}},
		r.PathValue("id"),
		"",
		"",
		r.URL.Query().Get("provider"),
		refresh,
	)
}

func (q *peerRequest) saveAgentSelection(w http.ResponseWriter, r *http.Request) (any, error) {
	var sel model.Selection
	if err := peerBody(w, r, &sel); err != nil {
		return nil, err
	}
	agent, err := q.host.App.SaveAgentSelection(r.Context(), r.PathValue("id"), sel)
	if err != nil {
		return nil, err
	}
	sanitizePeerAgent(&agent, q.policy.level)
	return agent, nil
}

func sanitizePeerWorkingCopies(copies []model.WorkingCopy, allowWorkspace bool) []model.WorkingCopy {
	if copies == nil {
		return []model.WorkingCopy{}
	}
	if allowWorkspace {
		return copies
	}
	out := make([]model.WorkingCopy, len(copies))
	for i, wc := range copies {
		wc.Scope = model.Scope{}
		if len(wc.Checkouts) > 0 {
			checkouts := make([]model.CopyCheckout, len(wc.Checkouts))
			for j, c := range wc.Checkouts {
				c.Path = ""
				c.GitDir = ""
				c.SyncedFiles = nil
				if c.Source != "" {
					c.Source = filepath.Base(c.Source)
				}
				checkouts[j] = c
			}
			wc.Checkouts = checkouts
		}
		out[i] = wc
	}
	return out
}

func (q *peerRequest) agentWorkingCopies(_ http.ResponseWriter, r *http.Request) (any, error) {
	copies, err := q.host.App.WorkingCopies(r.Context(), r.PathValue("id"))
	if err != nil {
		return nil, err
	}
	return sanitizePeerWorkingCopies(copies, q.policy.level.Allows(p.AccessWorkspace)), nil
}

func (q *peerRequest) projectWorkingCopies(_ http.ResponseWriter, r *http.Request) (any, error) {
	copies, err := q.host.App.ProjectWorkingCopies(r.Context(), r.PathValue("id"))
	if err != nil {
		return nil, err
	}
	return sanitizePeerWorkingCopies(copies, q.policy.level.Allows(p.AccessWorkspace)), nil
}

// loadPeerProjectsTx loads peer-allowed projects inside the overview read
// transaction, filtering out disallowed roots and stripping WorktreeSetup.
func loadPeerProjectsTx(ctx context.Context, tx store.Queryer, storeDir string) ([]model.Project, error) {
	dataDir, err := workspace.Canonical(storeDir)
	if err != nil {
		return nil, err
	}
	projects, err := store.List[model.Project](ctx, tx, "SELECT data FROM projects ORDER BY COALESCE(json_extract(data,'$.createdAt'),''), id")
	if err != nil {
		return nil, err
	}
	out := make([]model.Project, 0, len(projects))
	for _, proj := range projects {
		allowed := true
		for _, root := range proj.Roots {
			if !workspace.PeerAllowsRoot(root.Path, dataDir) {
				allowed = false
				break
			}
		}
		if !allowed {
			continue
		}
		proj.WorktreeSetup = nil
		out = append(out, proj)
	}
	return out, nil
}

// loadPeerAgentGroupsTx computes available (non-archived, ready) directory groups
// per Agent strictly from SQLite inside the overview read transaction, avoiding
// any Git subprocess overhead or leaking host paths.
func loadPeerAgentGroupsTx(ctx context.Context, tx store.Queryer, agents []model.Agent) map[string][]p.Group {
	if len(agents) == 0 {
		return nil
	}
	projectGroupsCache := map[string][]p.Group{}
	loadOwnerGroups := func(project bool, ownerID string) []p.Group {
		if project {
			if cached, ok := projectGroupsCache[ownerID]; ok {
				return cached
			}
		}
		copyTable, wtTable, col := "working_copies", "worktrees", "agent_id"
		if project {
			copyTable, wtTable, col = "project_working_copies", "project_worktrees", "project_id"
		}
		groups, err := store.List[model.DirectoryGroup](ctx, tx, "SELECT data FROM "+copyTable+" WHERE "+col+"=? ORDER BY rowid DESC", ownerID)
		if err != nil || len(groups) == 0 {
			if project {
				projectGroupsCache[ownerID] = nil
			}
			return nil
		}
		checkouts, err := store.List[model.CopyCheckout](ctx, tx, "SELECT data FROM "+wtTable+" WHERE "+col+"=?", ownerID)
		if err != nil {
			if project {
				projectGroupsCache[ownerID] = nil
			}
			return nil
		}
		byID := make(map[string]model.CopyCheckout, len(checkouts))
		for _, c := range checkouts {
			byID[c.ID] = c
		}
		var ready []p.Group
		for _, g := range groups {
			if g.Archived || g.ComparisonID != "" || len(g.WorktreeIDs) == 0 {
				continue
			}
			ok := true
			for _, wtID := range g.WorktreeIDs {
				c, exists := byID[wtID]
				if !exists || !c.Ready || c.Error != "" {
					ok = false
					break
				}
			}
			if !ok {
				continue
			}
			ready = append(ready, p.Group{ID: g.ID, Name: g.Name, State: "ready"})
		}
		if project {
			projectGroupsCache[ownerID] = ready
		}
		return ready
	}

	var out map[string][]p.Group
	for _, a := range agents {
		var groups []p.Group
		if a.Profile.ProjectID != "" {
			var exists bool
			if err := tx.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM projects WHERE id=?)", a.Profile.ProjectID).Scan(&exists); err == nil && exists {
				groups = loadOwnerGroups(true, a.Profile.ProjectID)
			} else {
				groups = loadOwnerGroups(false, a.ID)
			}
		} else {
			groups = loadOwnerGroups(false, a.ID)
		}
		if len(groups) > 0 {
			if out == nil {
				out = make(map[string][]p.Group, len(agents))
			}
			out[a.ID] = groups
		}
	}
	return out
}
