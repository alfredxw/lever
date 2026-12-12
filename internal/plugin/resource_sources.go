package plugin

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"regexp"
	"strings"

	"lever/internal/device"
	"lever/internal/model"
)

const ResourceSourceStdioDriver = "resource-stdio-v1"
const maxResourceOutputBytes = 1 << 20

var resourceItemPattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._:@-]{0,191}$`)

// ResourceSourceAdapter exposes read-only search and document reads for a plugin.
type ResourceSourceAdapter interface {
	Info(ctx context.Context) (ready bool, reason string, stats map[string]any)
	Query(ctx context.Context, in model.ResourceQueryInput) (model.ResourceQueryResult, error)
	Read(ctx context.Context, itemID string, offset, limit int) (model.ResourceDocument, error)
}

func FormatResourceSourceID(pluginID, contributionID string) string {
	return pluginID + "/" + contributionID
}

func FormatResourceID(pluginID, contributionID, itemID string) string {
	return pluginID + "/" + contributionID + "/" + itemID
}

func ValidResourceItemID(itemID string) bool {
	return resourceItemPattern.MatchString(itemID) && !strings.Contains(itemID, "..")
}

func ParseResourceSourceID(source string) (pluginID, contributionID string, ok bool) {
	parts := strings.Split(strings.TrimSpace(source), "/")
	if len(parts) != 2 || !identifier.MatchString(parts[0]) || !identifier.MatchString(parts[1]) {
		return "", "", false
	}
	return parts[0], parts[1], true
}

func ParseResourceID(fullID string) (pluginID, contributionID, itemID string, ok bool) {
	parts := strings.Split(strings.TrimSpace(fullID), "/")
	if len(parts) != 3 || !identifier.MatchString(parts[0]) || !identifier.MatchString(parts[1]) || !ValidResourceItemID(parts[2]) {
		return "", "", "", false
	}
	return parts[0], parts[1], parts[2], true
}

// StdioResourceSource runs a package-relative executable for read-only resource queries.
type StdioResourceSource struct {
	PluginID       string
	Directory      string
	ContributionID string
	Command        string
	DataDir        string
	CacheDir       string
}

type resourceStdioRequest struct {
	ProtocolVersion int            `json:"protocolVersion"`
	Source          string         `json:"source"`
	Action          string         `json:"action"` // "info" | "query" | "read"
	Query           string         `json:"query,omitempty"`
	Params          map[string]any `json:"params,omitempty"`
	ItemID          string         `json:"itemId,omitempty"`
	Limit           int            `json:"limit,omitempty"`
	Offset          int            `json:"offset,omitempty"`
}

func (s StdioResourceSource) invoke(ctx context.Context, req resourceStdioRequest, dst any) error {
	path, err := PackageExecutable(s.Directory, s.Command)
	if err != nil {
		return err
	}
	req.ProtocolVersion = 1
	req.Source = s.ContributionID
	input, err := json.Marshal(req)
	if err != nil {
		return err
	}
	cmd := device.Command(path)
	cmd.Dir = s.Directory
	cmd.Stdin = bytes.NewReader(input)
	cmd.Env = append(SanitizeEnv(cmd.Env), "LEVER_PLUGIN_DIR="+s.Directory)
	if s.DataDir != "" {
		if err := os.MkdirAll(s.DataDir, 0700); err != nil {
			return err
		}
		cmd.Env = append(cmd.Env, "LEVER_PLUGIN_DATA_DIR="+s.DataDir)
	}
	if s.CacheDir != "" {
		if err := os.MkdirAll(s.CacheDir, 0700); err != nil {
			return err
		}
		cmd.Env = append(cmd.Env, "LEVER_PLUGIN_CACHE_DIR="+s.CacheDir)
	}
	runCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	out := &boundedBuffer{limit: maxResourceOutputBytes, onOverflow: cancel}
	err = device.WriteCommandOutput(runCtx, cmd, out)
	if out.overflowed {
		return errors.New("The resource source output exceeded 1 MiB")
	}
	if err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		var outErr *device.OutputError
		if errors.As(err, &outErr) {
			if message := summarizePluginError(outErr.Stderr); message != "" {
				return errors.New(message)
			}
		}
		return fmt.Errorf("Run resource source %s: %w", s.ContributionID, err)
	}
	decoder := json.NewDecoder(bytes.NewReader(out.buf.Bytes()))
	if err := decoder.Decode(dst); err != nil {
		return errors.New("The resource source returned invalid JSON")
	}
	if err := decoder.Decode(new(any)); !errors.Is(err, io.EOF) {
		return errors.New("The resource source must output a single JSON object")
	}
	return nil
}

func (s StdioResourceSource) Info(ctx context.Context) (bool, string, map[string]any) {
	var res struct {
		Ready  bool           `json:"ready"`
		Reason string         `json:"reason,omitempty"`
		Stats  map[string]any `json:"stats,omitempty"`
	}
	if err := s.invoke(ctx, resourceStdioRequest{Action: "info"}, &res); err != nil {
		return false, err.Error(), nil
	}
	return res.Ready, res.Reason, res.Stats
}

func (s StdioResourceSource) Query(ctx context.Context, in model.ResourceQueryInput) (model.ResourceQueryResult, error) {
	var res model.ResourceQueryResult
	if err := s.invoke(ctx, resourceStdioRequest{
		Action: "query",
		Query:  in.Query,
		Params: in.Params,
		Limit:  in.Limit,
		Offset: in.Offset,
	}, &res); err != nil {
		return model.ResourceQueryResult{}, err
	}
	sourceID := FormatResourceSourceID(s.PluginID, s.ContributionID)
	res.Source = sourceID
	if res.Items == nil {
		res.Items = []model.ResourceItem{}
	}
	filtered := res.Items[:0]
	for _, item := range res.Items {
		itemID := strings.TrimSpace(item.ItemID)
		if itemID == "" {
			if _, _, parsed, ok := ParseResourceID(item.ID); ok {
				itemID = parsed
			} else {
				itemID = strings.TrimSpace(item.ID)
			}
		}
		if !ValidResourceItemID(itemID) {
			continue
		}
		item.ItemID = itemID
		item.Source = sourceID
		item.ID = FormatResourceID(s.PluginID, s.ContributionID, itemID)
		filtered = append(filtered, item)
	}
	res.Items = filtered
	return res, nil
}

func (s StdioResourceSource) Read(ctx context.Context, itemID string, offset, limit int) (model.ResourceDocument, error) {
	if !ValidResourceItemID(itemID) {
		return model.ResourceDocument{}, errors.New("Invalid resource item ID")
	}
	var doc model.ResourceDocument
	if err := s.invoke(ctx, resourceStdioRequest{
		Action: "read",
		ItemID: itemID,
		Offset: offset,
		Limit:  limit,
	}, &doc); err != nil {
		return model.ResourceDocument{}, err
	}
	sourceID := FormatResourceSourceID(s.PluginID, s.ContributionID)
	doc.Source = sourceID
	doc.ID = FormatResourceID(s.PluginID, s.ContributionID, itemID)
	return doc, nil
}
