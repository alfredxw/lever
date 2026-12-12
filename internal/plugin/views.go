package plugin

import (
	"bytes"
	"context"
	"encoding/json"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"lever/internal/device"
	"lever/internal/model"
	"lever/internal/workspace"
)

const (
	ViewBackendActionDriver     = "action-stdio-v1"
	ViewSurfacePrimary          = "primary"
	ViewSurfaceWorkspaceTab     = "workspaceTab"
	MaxViewActionTimeoutSeconds = 600

	maxViewIconBytes         = 32 << 10
	maxViewActionOutputBytes = 4 << 20
	defaultViewActionTimeout = 60 * time.Second
)

var lucideIconName = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,63}$`)

var allowedViewPermissions = map[string]bool{
	"storage:plugin":   true,
	"agents:read":      true,
	"chat:read":        true,
	"chat:compose":     true,
	"chat:send":        true,
	"tasks:read":       true,
	"tasks:write":      true,
	"notes:read":       true,
	"notes:write":      true,
	"ui:navigate":      true,
	"events:subscribe": true,
}

func IsAllowedViewPermission(permission string) bool {
	return allowedViewPermissions[permission]
}

func ValidateViewIcon(icon string) (isFile bool, err error) {
	if icon == "" {
		return false, nil
	}
	if strings.HasSuffix(strings.ToLower(icon), ".svg") {
		if !filepath.IsLocal(icon) {
			return false, errors.New("View SVG icon must be a package-relative path")
		}
		return true, nil
	}
	if !lucideIconName.MatchString(icon) {
		return false, fmt.Errorf("Invalid view icon name: %s", icon)
	}
	return false, nil
}

func ValidateConnectOrigin(raw string) error {
	if raw == "" || len(raw) > 256 || strings.ContainsAny(raw, " \t\r\n;,'\"") {
		return fmt.Errorf("Invalid connect origin: %s", raw)
	}
	var scheme, hostPart string
	switch {
	case strings.HasPrefix(raw, "https://"):
		scheme, hostPart = "https", strings.TrimPrefix(raw, "https://")
	case strings.HasPrefix(raw, "http://"):
		scheme, hostPart = "http", strings.TrimPrefix(raw, "http://")
	default:
		return fmt.Errorf("Connect origin must be an http(s) origin: %s", raw)
	}
	wildcard := strings.HasPrefix(hostPart, "*.")
	if wildcard {
		hostPart = strings.TrimPrefix(hostPart, "*.")
	}
	if hostPart == "" || strings.Contains(hostPart, "*") {
		return fmt.Errorf("Connect origin must be an http(s) origin (optional leading *. subdomain wildcard): %s", raw)
	}
	u, err := url.Parse(scheme + "://" + hostPart)
	if err != nil || u.Host == "" || u.User != nil || u.Path != "" || u.RawQuery != "" || u.Fragment != "" {
		return fmt.Errorf("Connect origin must be an explicit http(s) origin without path or credentials: %s", raw)
	}
	hostname := u.Hostname()
	if hostname == "" || strings.HasPrefix(hostname, ".") || strings.HasSuffix(hostname, ".") || (wildcard && net.ParseIP(hostname) != nil) {
		return fmt.Errorf("Invalid connect origin host: %s", raw)
	}
	expected := scheme + "://" + u.Host
	if wildcard {
		expected = scheme + "://*." + u.Host
	}
	if raw != expected {
		return fmt.Errorf("Connect origin must be in canonical scheme://[*.]host[:port] form: %s", raw)
	}
	return nil
}

func PackageFile(directory, rel string) (string, error) {
	if directory == "" || !filepath.IsLocal(rel) {
		return "", errors.New("Select a file inside the plugin package")
	}
	path, err := filepath.EvalSymlinks(filepath.Join(directory, rel))
	if err != nil {
		return "", err
	}
	info, err := os.Stat(path)
	if err != nil || !info.Mode().IsRegular() || !workspace.Contains(directory, path) {
		return "", errors.New("The path must be a regular file inside the plugin package")
	}
	return path, nil
}

func ViewStaticRoot(directory, entry string) (root string, entryFile string, err error) {
	path, err := PackageFile(directory, entry)
	if err != nil {
		return "", "", err
	}
	return filepath.Dir(path), filepath.Base(path), nil
}

var allowedSVGElements = map[string]bool{
	"svg":      true,
	"g":        true,
	"path":     true,
	"circle":   true,
	"ellipse":  true,
	"rect":     true,
	"line":     true,
	"polyline": true,
	"polygon":  true,
}

var allowedSVGAttrs = map[string]bool{
	"viewbox":         true,
	"d":               true,
	"cx":              true,
	"cy":              true,
	"r":               true,
	"rx":              true,
	"ry":              true,
	"x":               true,
	"y":               true,
	"x1":              true,
	"y1":              true,
	"x2":              true,
	"y2":              true,
	"width":           true,
	"height":          true,
	"points":          true,
	"fill":            true,
	"stroke":          true,
	"stroke-width":    true,
	"stroke-linecap":  true,
	"stroke-linejoin": true,
	"fill-rule":       true,
	"clip-rule":       true,
	"opacity":         true,
	"transform":       true,
}

var safeTransformPattern = regexp.MustCompile(`^[a-zA-Z0-9.,()\s+-]+$`)

// SanitizeMonochromeSVG parses and re-emits a strict, script-free monochrome
// SVG icon using currentColor so plugin icons match Lever's neutral design.
func SanitizeMonochromeSVG(raw []byte) (string, error) {
	if len(raw) == 0 || len(raw) > maxViewIconBytes {
		return "", errors.New("View SVG icon must be between 1 byte and 32 KiB")
	}
	dec := xml.NewDecoder(bytes.NewReader(raw))
	dec.Strict = true
	var out bytes.Buffer
	enc := xml.NewEncoder(&out)
	depth := 0
	sawRoot := false
	for {
		tok, err := dec.Token()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return "", errors.New("View SVG icon is not valid XML")
		}
		switch t := tok.(type) {
		case xml.StartElement:
			name := strings.ToLower(t.Name.Local)
			if depth == 0 {
				if sawRoot || name != "svg" {
					return "", errors.New("View icon root element must be <svg>")
				}
				sawRoot = true
			} else if name == "svg" {
				return "", errors.New("Nested <svg> elements are not allowed in view icons")
			}
			if !allowedSVGElements[name] {
				return "", fmt.Errorf("Disallowed SVG element in view icon: %s", t.Name.Local)
			}
			attrs := make([]xml.Attr, 0, len(t.Attr)+2)
			hasViewBox := false
			hasFill := false
			hasStroke := false
			if name == "svg" {
				attrs = append(attrs,
					xml.Attr{Name: xml.Name{Local: "xmlns"}, Value: "http://www.w3.org/2000/svg"},
					xml.Attr{Name: xml.Name{Local: "aria-hidden"}, Value: "true"},
				)
			}
			for _, attr := range t.Attr {
				if attr.Name.Space != "" && attr.Name.Space != "http://www.w3.org/2000/svg" {
					continue
				}
				key := strings.ToLower(attr.Name.Local)
				if key == "xmlns" || key == "width" && name == "svg" || key == "height" && name == "svg" {
					continue
				}
				if !allowedSVGAttrs[key] {
					continue
				}
				val := strings.TrimSpace(attr.Value)
				lowerVal := strings.ToLower(val)
				if strings.Contains(lowerVal, "url(") || strings.Contains(lowerVal, "javascript:") || strings.Contains(lowerVal, "expression(") {
					return "", fmt.Errorf("Disallowed SVG attribute value in %s", key)
				}
				switch key {
				case "viewbox":
					if name != "svg" {
						continue
					}
					hasViewBox = true
					attrs = append(attrs, xml.Attr{Name: xml.Name{Local: "viewBox"}, Value: val})
					continue
				case "fill":
					hasFill = true
					if lowerVal != "none" && lowerVal != "currentcolor" {
						val = "currentColor"
					} else if lowerVal == "currentcolor" {
						val = "currentColor"
					}
				case "stroke":
					hasStroke = true
					if lowerVal != "none" && lowerVal != "currentcolor" {
						val = "currentColor"
					} else if lowerVal == "currentcolor" {
						val = "currentColor"
					}
				case "transform":
					if !safeTransformPattern.MatchString(val) {
						return "", errors.New("Invalid transform attribute in view SVG icon")
					}
				}
				attrs = append(attrs, xml.Attr{Name: xml.Name{Local: key}, Value: val})
			}
			if name == "svg" {
				if !hasViewBox {
					attrs = append(attrs, xml.Attr{Name: xml.Name{Local: "viewBox"}, Value: "0 0 24 24"})
				}
				if !hasFill && !hasStroke {
					attrs = append(attrs,
						xml.Attr{Name: xml.Name{Local: "fill"}, Value: "none"},
						xml.Attr{Name: xml.Name{Local: "stroke"}, Value: "currentColor"},
					)
				}
			}
			if err := enc.EncodeToken(xml.StartElement{Name: xml.Name{Local: name}, Attr: attrs}); err != nil {
				return "", err
			}
			depth++
		case xml.EndElement:
			if depth == 0 {
				return "", errors.New("Unexpected closing tag in view SVG icon")
			}
			name := strings.ToLower(t.Name.Local)
			if err := enc.EncodeToken(xml.EndElement{Name: xml.Name{Local: name}}); err != nil {
				return "", err
			}
			depth--
		case xml.CharData:
			if strings.TrimSpace(string(t)) != "" {
				return "", errors.New("Text nodes are not allowed in view SVG icons")
			}
		case xml.Directive, xml.ProcInst, xml.Comment:
			// Strip comments, XML declarations, and DOCTYPE directives.
		}
	}
	if !sawRoot || depth != 0 {
		return "", errors.New("View SVG icon is incomplete")
	}
	if err := enc.Flush(); err != nil {
		return "", err
	}
	return out.String(), nil
}

func ReadViewIconSVG(directory, icon string) (string, error) {
	path, err := PackageFile(directory, icon)
	if err != nil {
		return "", err
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return "", err
	}
	return SanitizeMonochromeSVG(raw)
}

type ViewActionError struct {
	Status  int
	Code    string
	Message string
}

func (e *ViewActionError) Error() string { return e.Message }

// StdioViewAction invokes a package-relative executable for action-stdio-v1.
// Request JSON is delivered over stdin; a single JSON response arrives on stdout.
type StdioViewAction struct {
	Directory string
	PluginID  string
	InstallID string
	ViewID    string
	Command   string
	DataDir   string
	CacheDir  string
	Timeout   time.Duration
}

type viewActionStdioRequest struct {
	ProtocolVersion int                      `json:"protocolVersion"`
	PluginID        string                   `json:"pluginId"`
	InstallID       string                   `json:"installId"`
	ViewID          string                   `json:"viewId"`
	Action          string                   `json:"action"`
	Params          json.RawMessage          `json:"params,omitempty"`
	Context         *model.PluginViewContext `json:"context,omitempty"`
}

type viewActionStdioResponse struct {
	Data  json.RawMessage `json:"data,omitempty"`
	Error *struct {
		Code    string `json:"code"`
		Message string `json:"message"`
		Status  int    `json:"status"`
	} `json:"error,omitempty"`
}

func (s StdioViewAction) Invoke(ctx context.Context, action string, req model.PluginViewActionRequest) (model.PluginViewActionResponse, error) {
	var zero model.PluginViewActionResponse
	if !identifier.MatchString(action) {
		return zero, &ViewActionError{Status: http.StatusBadRequest, Code: "invalid_action", Message: "Invalid view action name"}
	}
	path, err := PackageExecutable(s.Directory, s.Command)
	if err != nil {
		return zero, &ViewActionError{Status: http.StatusBadGateway, Code: "adapter", Message: err.Error()}
	}
	params := req.Params
	if len(bytes.TrimSpace(params)) == 0 {
		params = json.RawMessage(`{}`)
	}
	input, err := json.Marshal(viewActionStdioRequest{
		ProtocolVersion: 1,
		PluginID:        s.PluginID,
		InstallID:       s.InstallID,
		ViewID:          s.ViewID,
		Action:          action,
		Params:          params,
		Context:         req.Context,
	})
	if err != nil {
		return zero, err
	}
	timeoutCtx := ctx
	var cancelTimeout context.CancelFunc
	if _, hasDeadline := ctx.Deadline(); !hasDeadline {
		timeout := defaultViewActionTimeout
		if s.Timeout > 0 {
			timeout = s.Timeout
			if maxTimeout := time.Duration(MaxViewActionTimeoutSeconds) * time.Second; timeout > maxTimeout {
				timeout = maxTimeout
			}
		}
		timeoutCtx, cancelTimeout = context.WithTimeout(ctx, timeout)
		defer cancelTimeout()
	}
	runCtx, cancel := context.WithCancel(timeoutCtx)
	defer cancel()

	cmd := device.Command(path)
	cmd.Dir = s.Directory
	cmd.Stdin = bytes.NewReader(input)
	cmd.Env = append(SanitizeEnv(cmd.Env), "LEVER_PLUGIN_DIR="+s.Directory)
	if s.DataDir != "" {
		if err := os.MkdirAll(s.DataDir, 0700); err != nil {
			return zero, err
		}
		cmd.Env = append(cmd.Env, "LEVER_PLUGIN_DATA_DIR="+s.DataDir)
	}
	if s.CacheDir != "" {
		if err := os.MkdirAll(s.CacheDir, 0700); err != nil {
			return zero, err
		}
		cmd.Env = append(cmd.Env, "LEVER_PLUGIN_CACHE_DIR="+s.CacheDir)
	}

	out := &boundedBuffer{limit: maxViewActionOutputBytes, onOverflow: cancel}
	err = device.WriteCommandOutput(runCtx, cmd, out)
	if out.overflowed {
		return zero, &ViewActionError{Status: http.StatusBadGateway, Code: "response", Message: "The view action output exceeded 4 MiB"}
	}
	if err != nil {
		if timeoutCtx.Err() != nil {
			return zero, &ViewActionError{Status: http.StatusGatewayTimeout, Code: "timeout", Message: "The view action timed out"}
		}
		var outErr *device.OutputError
		if errors.As(err, &outErr) {
			if parsed := parseViewActionError(outErr.Stderr); parsed != nil {
				return zero, parsed
			}
			if message := summarizePluginError(outErr.Stderr); message != "" {
				return zero, &ViewActionError{Status: http.StatusBadGateway, Code: "plugin", Message: message}
			}
		}
		return zero, &ViewActionError{Status: http.StatusBadGateway, Code: "response", Message: fmt.Sprintf("Run view action %s: %v", action, err)}
	}

	raw := out.buf.Bytes()
	var env viewActionStdioResponse
	decoder := json.NewDecoder(bytes.NewReader(raw))
	if err := decoder.Decode(&env); err != nil {
		return zero, &ViewActionError{Status: http.StatusBadGateway, Code: "response", Message: "The view action returned invalid JSON"}
	}
	if err := decoder.Decode(new(any)); !errors.Is(err, io.EOF) {
		return zero, &ViewActionError{Status: http.StatusBadGateway, Code: "response", Message: "The view action must output a single JSON object"}
	}
	if env.Error != nil && (env.Error.Message != "" || env.Error.Code != "") {
		return zero, buildViewActionError(env.Error.Status, env.Error.Code, env.Error.Message)
	}
	if len(bytes.TrimSpace(env.Data)) == 0 {
		env.Data = json.RawMessage(`null`)
	}
	return model.PluginViewActionResponse{Data: env.Data}, nil
}

func parseViewActionError(stderr string) *ViewActionError {
	trimmed := strings.TrimSpace(stderr)
	if !strings.HasPrefix(trimmed, "{") {
		return nil
	}
	var env viewActionStdioResponse
	if json.Unmarshal([]byte(trimmed), &env) != nil || env.Error == nil {
		return nil
	}
	return buildViewActionError(env.Error.Status, env.Error.Code, env.Error.Message)
}

func buildViewActionError(status int, code, message string) *ViewActionError {
	if status < 400 || status > 599 {
		status = http.StatusBadGateway
	}
	if code == "" {
		code = "plugin"
	}
	if message == "" {
		message = "View action failed"
	}
	return &ViewActionError{Status: status, Code: code, Message: message}
}
