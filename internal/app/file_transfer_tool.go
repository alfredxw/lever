package app

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"path/filepath"
	"strings"

	"lever/internal/model"
)

// RemoteFileTransferer bridges App MCP tools to paired Hub/LAN devices without
// introducing an import cycle between internal/app and internal/remote.
type RemoteFileTransferer interface {
	ListTransferNodes() []model.TransferNodeSummary
	TransferFile(ctx context.Context, req model.FileTransferRequest) (model.FileTransferResult, error)
}

func (a *App) SetRemoteFileTransferer(ft RemoteFileTransferer) {
	a.mu.Lock()
	a.remoteTransfer = ft
	a.mu.Unlock()
}

func (a *App) remoteFileTransferer() RemoteFileTransferer {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.remoteTransfer
}

type FileTransferInput struct {
	Action     string `json:"action"`
	Node       string `json:"node,omitempty"`
	SourcePath string `json:"sourcePath,omitempty"`
	DestPath   string `json:"destPath,omitempty"`
	Overwrite  bool   `json:"overwrite,omitempty"`
}

type FileTransferOutput struct {
	Nodes  []model.TransferNodeSummary `json:"nodes,omitempty"`
	Result *model.FileTransferResult   `json:"result,omitempty"`
}

func isHomePrefixedPath(p string) bool {
	return p == "~" || strings.HasPrefix(p, "~/") || strings.HasPrefix(p, `~\`)
}

func primaryScopeRootPath(scope model.Scope) string {
	for _, r := range scope.Roots {
		if r.ID == scope.PrimaryRootID && strings.TrimSpace(r.Path) != "" {
			return r.Path
		}
	}
	for _, r := range scope.Roots {
		if strings.TrimSpace(r.Path) != "" {
			return r.Path
		}
	}
	return ""
}

func (a *App) authorizeFileTransferTool(ctx context.Context, owner *execution, title, detail string) error {
	if owner.ctx.Err() != nil {
		return owner.ctx.Err()
	}
	owner.mu.Lock()
	writeToolsDisabled := owner.run.DisableWriteTools
	owner.mu.Unlock()
	if writeToolsDisabled {
		return errors.New("cross-device file transfer is disabled in read-only mode")
	}
	mode, err := a.delegationPermissionMode(ctx, owner)
	if err != nil {
		return err
	}
	if mode == "read_only" {
		return errors.New("cross-device file transfer is disabled in read-only mode")
	}
	if mode == "ask" {
		ans, err := owner.Ask(ctx, model.Request{
			ID:     ID(),
			Kind:   "approval",
			Title:  title,
			Detail: detail,
			Options: []model.RequestOption{
				{ID: "allow", Name: "Allow", Allow: true},
				{ID: "deny", Name: "Deny", Allow: false},
			},
			AllowOnce: &model.Answer{Allow: true, OptionID: "allow"},
		})
		if err != nil {
			return err
		}
		if !ans.Allow {
			return errors.New("file transfer denied by user")
		}
	}
	return nil
}

func (a *App) FileTransferCLI(ctx context.Context, authHeader string, in FileTransferInput) (FileTransferOutput, error) {
	owner := a.activeExecutionByToken(authHeader)
	if owner == nil {
		return FileTransferOutput{}, &Error{Status: http.StatusUnauthorized, Message: "Invalid or expired execution capability"}
	}
	if a.isOperatorIsolatedExecution(ctx, owner) {
		return FileTransferOutput{}, &Error{Status: http.StatusForbidden, Message: "Cross-device file transfer is unavailable in external or shared sessions"}
	}
	ft := a.remoteFileTransferer()
	if ft == nil {
		return FileTransferOutput{}, invalid("cross-device file transfer is unavailable on this host")
	}
	action := strings.ToLower(strings.TrimSpace(in.Action))
	switch action {
	case "list":
		return FileTransferOutput{Nodes: ft.ListTransferNodes()}, nil
	case "send":
		node := strings.TrimSpace(in.Node)
		src := strings.TrimSpace(in.SourcePath)
		if node == "" || src == "" {
			return FileTransferOutput{}, invalid("send requires both node and sourcePath")
		}
		owner.mu.Lock()
		scope := owner.session.Scope
		owner.mu.Unlock()
		if !filepath.IsAbs(src) && !isHomePrefixedPath(src) {
			root := primaryScopeRootPath(scope)
			if root == "" {
				return FileTransferOutput{}, invalid("relative sourcePath requires an Agent workspace directory")
			}
			src = filepath.Join(root, src)
		}
		if err := a.authorizeFileTransferTool(
			ctx,
			owner,
			fmt.Sprintf("Send %s to %s", filepath.Base(src), node),
			fmt.Sprintf("Source: %s\nDestination device: %s\nDestination path: %s", src, node, in.DestPath),
		); err != nil {
			return FileTransferOutput{}, err
		}
		res, err := ft.TransferFile(ctx, model.FileTransferRequest{
			SourceNode: "local",
			SourcePath: src,
			DestNode:   node,
			DestPath:   in.DestPath,
			Overwrite:  in.Overwrite,
		})
		if err != nil {
			return FileTransferOutput{}, err
		}
		return FileTransferOutput{Result: &res}, nil
	case "fetch":
		node := strings.TrimSpace(in.Node)
		src := strings.TrimSpace(in.SourcePath)
		if node == "" || src == "" {
			return FileTransferOutput{}, invalid("fetch requires both node and sourcePath")
		}
		owner.mu.Lock()
		scope := owner.session.Scope
		owner.mu.Unlock()
		dest := strings.TrimSpace(in.DestPath)
		if dest == "" {
			root := primaryScopeRootPath(scope)
			if root == "" {
				return FileTransferOutput{}, invalid("fetch without destPath requires an Agent workspace directory")
			}
			dest = filepath.Join(root, filepath.Base(src))
		} else if !filepath.IsAbs(dest) && !isHomePrefixedPath(dest) {
			root := primaryScopeRootPath(scope)
			if root == "" {
				return FileTransferOutput{}, invalid("relative destPath requires an Agent workspace directory")
			}
			dest = filepath.Join(root, dest)
		}
		if err := a.authorizeFileTransferTool(
			ctx,
			owner,
			fmt.Sprintf("Fetch %s from %s", filepath.Base(src), node),
			fmt.Sprintf("Source device: %s\nSource path: %s\nLocal destination: %s", node, src, dest),
		); err != nil {
			return FileTransferOutput{}, err
		}
		res, err := ft.TransferFile(ctx, model.FileTransferRequest{
			SourceNode: node,
			SourcePath: src,
			DestNode:   "local",
			DestPath:   dest,
			Overwrite:  in.Overwrite,
		})
		if err != nil {
			return FileTransferOutput{}, err
		}
		return FileTransferOutput{Result: &res}, nil
	default:
		return FileTransferOutput{}, invalid("action must be 'list', 'send', or 'fetch'")
	}
}
