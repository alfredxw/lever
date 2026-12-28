package provider

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"slices"
	"strings"
	"time"

	acp "github.com/coder/acp-go-sdk"
	"github.com/google/uuid"

	"lever/internal/model"
	"lever/internal/workspace"
)

// ErrForkUnsupported indicates the runtime cannot perform a native fork for the
// requested point, so the caller should fall back to portable history handoff.
var ErrForkUnsupported = errors.New("native session fork is not supported")

type ForkInput struct {
	Provider           model.Provider
	Scope              model.Scope
	Selection          model.Selection
	SourceNativeID     string
	SourceNativeTurnID string
	IsTip              bool
	TargetAssets       string
}

type ForkResult struct {
	NativeID   string
	Deferred   bool // Native fork executes on the first turn (e.g. Claude --fork-session).
	PromptedAt bool // Forked ACP session already includes initial agent instructions.
}

// ForkMode describes how a provider executes native session forking.
type ForkMode int

const (
	ForkModeNone   ForkMode = iota
	ForkModeInline          // Fast local check/copy (Claude transcript stat, Pi JSONL branch).
	ForkModeAsync           // External subprocess RPC (Codex thread/fork, ACP/Antigravity session/fork).
)

// NativeForkMode reports whether providerType can natively fork from the given
// point and whether that fork should run inline or asynchronously in the
// background to avoid blocking topic creation.
func NativeForkMode(providerType string, isTip bool, sourceNativeID, sourceNativeTurnID string) ForkMode {
	if sourceNativeID == "" {
		return ForkModeNone
	}
	d, ok := drivers[providerType]
	if !ok || d.fork == nil {
		return ForkModeNone
	}
	switch providerType {
	case "codex":
		if !isTip && sourceNativeTurnID == "" {
			return ForkModeNone
		}
		return ForkModeAsync
	case "acp", "antigravity":
		if !isTip {
			return ForkModeNone
		}
		return ForkModeAsync
	case "claude":
		if !isTip {
			return ForkModeNone
		}
		return ForkModeInline
	case "pi":
		return ForkModeInline
	default:
		return ForkModeInline
	}
}

func Fork(ctx context.Context, in ForkInput) (ForkResult, error) {
	if in.SourceNativeID == "" {
		return ForkResult{}, ErrForkUnsupported
	}
	d, ok := drivers[in.Provider.Type]
	if !ok || d.fork == nil {
		return ForkResult{}, ErrForkUnsupported
	}
	return d.fork(ctx, in)
}

// ClaudeTranscriptExists reports whether the saved Claude Code JSONL transcript
// for sessionID is still present on disk.
func ClaudeTranscriptExists(ctx context.Context, config model.Provider, sessionID string) bool {
	if config.Type != "claude" || sessionID == "" {
		return false
	}
	_, err := findClaudeTranscriptPath(ctx, config, sessionID)
	return err == nil
}

func forkCodex(ctx context.Context, in ForkInput) (ForkResult, error) {
	if !in.IsTip && in.SourceNativeTurnID == "" {
		return ForkResult{}, ErrForkUnsupported
	}
	cwd := workspace.CWD(in.Scope)
	client, err := openNativeClient(ctx, in.Provider, cwd, nil, 15*time.Second)
	if err != nil {
		return ForkResult{}, err
	}
	defer client.close()

	callFork := func(lastTurnID string) (object, error) {
		params := object{"threadId": in.SourceNativeID}
		if cwd != "" {
			params["cwd"] = cwd
		}
		if lastTurnID != "" {
			params["lastTurnId"] = lastTurnID
		}
		archived := "session " + in.SourceNativeID + " is archived"
		restored := false
		for {
			result, err := client.call("thread/fork", params)
			if err == nil {
				return result, nil
			}
			msg := err.Error()
			if !restored && (msg == archived || strings.HasPrefix(msg, archived+".")) {
				if _, uerr := client.call("thread/unarchive", object{"threadId": in.SourceNativeID}); uerr != nil {
					return nil, uerr
				}
				restored = true
				continue
			}
			return nil, err
		}
	}

	result, err := callFork(in.SourceNativeTurnID)
	if err != nil && in.IsTip && in.SourceNativeTurnID != "" {
		// Older Codex builds support thread/fork at tip before lastTurnId existed.
		result, err = callFork("")
	}
	if err != nil {
		return ForkResult{}, err
	}
	newID := str(obj(result["thread"])["id"])
	if newID == "" || newID == in.SourceNativeID {
		return ForkResult{}, errors.New("Codex did not return a new thread ID when forking")
	}
	return ForkResult{NativeID: newID}, nil
}

func forkClaude(ctx context.Context, in ForkInput) (ForkResult, error) {
	if !in.IsTip {
		return ForkResult{}, ErrForkUnsupported
	}
	if !ClaudeTranscriptExists(ctx, in.Provider, in.SourceNativeID) {
		return ForkResult{}, ErrForkUnsupported
	}
	return ForkResult{Deferred: true}, nil
}

var forkACPTimeout = 30 * time.Second

func forkACP(ctx context.Context, in ForkInput) (ForkResult, error) {
	if !in.IsTip {
		return ForkResult{}, ErrForkUnsupported
	}
	cwd := workspace.CWD(in.Scope)
	forkCtx, cancel := context.WithTimeout(ctx, forkACPTimeout)
	defer cancel()
	c, err := openACP(forkCtx, in.Provider, cwd, nil, in.Selection.Permission)
	if err != nil {
		return ForkResult{}, err
	}
	defer c.close()
	if c.initial.AgentCapabilities.SessionCapabilities.Fork == nil {
		return ForkResult{}, ErrForkUnsupported
	}
	req := acp.UnstableForkSessionRequest{
		SessionId:             acp.SessionId(in.SourceNativeID),
		Cwd:                   cwd,
		AdditionalDirectories: additionalDirectories(in.Scope),
		McpServers:            []acp.UnstableMcpServer{},
	}
	state, err := acp.SendRequest[acpState](c.conn, forkCtx, "session/fork", req)
	if err != nil {
		return ForkResult{}, c.failure(err)
	}
	newID := string(state.SessionID)
	if newID == "" || newID == in.SourceNativeID {
		return ForkResult{}, errors.New("ACP runtime did not return a new session ID when forking")
	}
	return ForkResult{NativeID: newID, PromptedAt: true}, nil
}

type piSessionLine struct {
	Type     string  `json:"type"`
	ID       string  `json:"id"`
	ParentID *string `json:"parentId"`
	raw      map[string]json.RawMessage
}

func forkPi(_ context.Context, in ForkInput) (ForkResult, error) {
	if in.TargetAssets == "" {
		return ForkResult{}, ErrForkUnsupported
	}
	source, err := os.Open(in.SourceNativeID)
	if err != nil {
		return ForkResult{}, err
	}
	defer source.Close()

	var (
		hasHeader      bool
		entries        []piSessionLine
		byID           = map[string]piSessionLine{}
		lastNonLabelID string
	)
	reader := bufio.NewReaderSize(source, 64<<10)
	for {
		line, readErr := reader.ReadBytes('\n')
		trimmed := bytes.TrimSpace(line)
		if len(trimmed) > 0 {
			var meta piSessionLine
			if err := json.Unmarshal(trimmed, &meta); err != nil {
				return ForkResult{}, fmt.Errorf("parse Pi session line: %w", err)
			}
			if !hasHeader {
				if meta.Type != "session" {
					return ForkResult{}, errors.New("invalid Pi session header")
				}
				hasHeader = true
			} else {
				var raw map[string]json.RawMessage
				if err := json.Unmarshal(trimmed, &raw); err != nil {
					return ForkResult{}, fmt.Errorf("parse Pi session entry: %w", err)
				}
				meta.raw = raw
				entries = append(entries, meta)
				if meta.ID != "" {
					byID[meta.ID] = meta
					if meta.Type != "label" {
						lastNonLabelID = meta.ID
					}
				}
			}
		}
		if errors.Is(readErr, io.EOF) {
			break
		}
		if readErr != nil {
			return ForkResult{}, readErr
		}
	}
	if !hasHeader || len(entries) == 0 {
		return ForkResult{}, ErrForkUnsupported
	}

	leafID := in.SourceNativeTurnID
	if leafID != "" {
		if _, ok := byID[leafID]; !ok {
			return ForkResult{}, ErrForkUnsupported
		}
	} else if in.IsTip && lastNonLabelID != "" {
		leafID = lastNonLabelID
	} else {
		return ForkResult{}, ErrForkUnsupported
	}

	// Follow parentId pointers from leaf to root, mirroring Pi's createBranchedSession.
	var path []piSessionLine
	seen := map[string]bool{}
	for curID := leafID; curID != ""; {
		if seen[curID] {
			return ForkResult{}, errors.New("cycle detected in Pi session history")
		}
		seen[curID] = true
		entry, ok := byID[curID]
		if !ok {
			break
		}
		path = append(path, entry)
		if entry.ParentID == nil {
			break
		}
		curID = *entry.ParentID
	}
	if len(path) == 0 {
		return ForkResult{}, ErrForkUnsupported
	}
	slices.Reverse(path)

	if err := os.MkdirAll(in.TargetAssets, 0700); err != nil {
		return ForkResult{}, err
	}
	target, err := os.CreateTemp(in.TargetAssets, "pi-*.jsonl")
	if err != nil {
		return ForkResult{}, err
	}
	targetPath := target.Name()
	keep := false
	defer func() {
		_ = target.Close()
		if !keep {
			_ = os.Remove(targetPath)
		}
	}()
	if err := target.Chmod(0600); err != nil {
		return ForkResult{}, err
	}

	header := map[string]any{
		"type":          "session",
		"version":       3,
		"id":            uuid.NewString(),
		"timestamp":     time.Now().UTC().Format(time.RFC3339Nano),
		"cwd":           workspace.CWD(in.Scope),
		"parentSession": in.SourceNativeID,
	}
	headerBytes, err := json.Marshal(header)
	if err != nil {
		return ForkResult{}, err
	}
	if _, err := target.Write(append(headerBytes, '\n')); err != nil {
		return ForkResult{}, err
	}

	var parentID *string
	for _, entry := range path {
		if entry.Type == "label" {
			continue
		}
		if parentID == nil {
			entry.raw["parentId"] = json.RawMessage("null")
		} else {
			encoded, err := json.Marshal(*parentID)
			if err != nil {
				return ForkResult{}, err
			}
			entry.raw["parentId"] = encoded
		}
		encoded, err := json.Marshal(entry.raw)
		if err != nil {
			return ForkResult{}, err
		}
		if _, err := target.Write(append(encoded, '\n')); err != nil {
			return ForkResult{}, err
		}
		id := entry.ID
		parentID = &id
	}
	if err := target.Sync(); err != nil {
		return ForkResult{}, err
	}
	keep = true
	return ForkResult{NativeID: targetPath}, nil
}

// piLastEntryID returns the latest non-label entry ID written to a Pi JSONL session file.
func piLastEntryID(path string) string {
	if path == "" {
		return ""
	}
	var leafID string
	_ = readSharedLinesBackwards(context.Background(), path, 0, func(line []byte) bool {
		var meta struct {
			Type string `json:"type"`
			ID   string `json:"id"`
		}
		if json.Unmarshal(bytes.TrimSpace(line), &meta) != nil {
			return false
		}
		if meta.Type == "session" || meta.Type == "label" || meta.ID == "" {
			return false
		}
		leafID = meta.ID
		return true
	})
	return leafID
}
