package provider

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"

	acp "github.com/coder/acp-go-sdk"
	"lever/internal/model"
	"lever/internal/sqlitedb"
)

var antigravitySessionID = regexp.MustCompile(`^[\w-]+$`)
var errAntigravityProvider = errors.New("Antigravity stopped this turn because of a provider error. See its response for details.")
var errAntigravityUnauthenticated = errors.New("Antigravity returned UNAUTHENTICATED (HTTP 401).")

// Error steps can also contain HTTP headers, response bodies and stack traces.
// Extract only the HTTP code and Google RPC status from the two native formats.
const antigravityErrorPayload = "substr(step_payload, 1, 16384)"

// A protobuf length byte directly before the status may itself be printable.
const googleRPCErrorStatus = `(CANCELLED|UNKNOWN|INVALID_ARGUMENT|DEADLINE_EXCEEDED|NOT_FOUND|ALREADY_EXISTS|PERMISSION_DENIED|RESOURCE_EXHAUSTED|FAILED_PRECONDITION|ABORTED|OUT_OF_RANGE|UNIMPLEMENTED|INTERNAL|UNAVAILABLE|DATA_LOSS|UNAUTHENTICATED)`

var antigravityStatusError = regexp.MustCompile(googleRPCErrorStatus + ` \(code ([45][0-9]{2})\):`)
var antigravityAPIError = regexp.MustCompile(`Error ([45][0-9]{2}), Message: [^\x00]*?, Status: ` + googleRPCErrorStatus + `\b`)

func antigravityStepError(payload []byte, fallback error) error {
	var status, code []byte
	if m := antigravityStatusError.FindSubmatch(payload); m != nil {
		status, code = m[1], m[2]
	} else if m := antigravityAPIError.FindSubmatch(payload); m != nil {
		status, code = m[2], m[1]
	} else {
		return fallback
	}
	if string(status) == "UNAUTHENTICATED" && string(code) == "401" {
		return errAntigravityUnauthenticated
	}
	return fmt.Errorf("Antigravity returned %s (HTTP %s).", status, code)
}

type antigravitySessionDB struct {
	profile, dataDir, path string
}

func openAntigravitySessionDB(ctx context.Context, config model.Provider, native string) *antigravitySessionDB {
	if !antigravitySessionID.MatchString(native) {
		return nil
	}
	var profile, dataDir string
	executable, err := Executable(ctx, config)
	if err != nil {
		executable = config.Command
	}
	if IsAntigravityCLI(config, executable) {
		profile = os.Getenv("ANTIGRAVITY_CLI_CONFIG_DIR")
		if profile == "" {
			gemini := os.Getenv("GEMINI_HOME")
			if gemini == "" {
				home, err := os.UserHomeDir()
				if err != nil {
					return nil
				}
				gemini = filepath.Join(home, ".gemini")
			}
			if !filepath.IsAbs(gemini) {
				return nil
			}
			profile = filepath.Join(gemini, "antigravity-cli")
		}
		if !filepath.IsAbs(profile) {
			return nil
		}
		dataDir = profile
	} else {
		dir, err := antigravityDir(ctx)
		if err != nil {
			return nil
		}
		profile = antigravityProfileDir(dir, config.ID)
		dataDir = filepath.Join(profile, "antigravity-acp")
	}
	return &antigravitySessionDB{
		profile: profile,
		dataDir: dataDir,
		path:    filepath.Join(dataDir, "conversations", native+".db"),
	}
}

// AntigravityArtifactDir returns the native artifact directory (brain/<native>)
// for an Antigravity session, or "" if it cannot be resolved.
func AntigravityArtifactDir(ctx context.Context, config model.Provider, native string) string {
	db := openAntigravitySessionDB(ctx, config, native)
	if db == nil {
		return ""
	}
	profile, err := os.OpenRoot(db.profile)
	if err != nil {
		return ""
	}
	defer profile.Close()
	relative, err := filepath.Rel(db.profile, db.dataDir)
	if err != nil {
		return ""
	}
	directory, err := openManagedSubdir(profile, relative, "brain", native)
	if err != nil {
		return ""
	}
	defer directory.Close()
	return directory.Name()
}

func (s *antigravitySessionDB) regular() os.FileInfo {
	if s == nil {
		return nil
	}
	for _, parent := range []string{s.profile, s.dataDir, filepath.Dir(s.path)} {
		info, err := os.Lstat(parent)
		if err != nil || !info.IsDir() {
			return nil
		}
	}
	info, err := os.Lstat(s.path)
	if err != nil || !info.Mode().IsRegular() {
		return nil
	}
	return info
}

func (s *antigravitySessionDB) open() (*sql.DB, error) {
	return sqlitedb.OpenExternalReadOnly(s.path, 500*time.Millisecond)
}

func (s *antigravitySessionDB) conversationID() string {
	if s == nil {
		return ""
	}
	id, ok := strings.CutSuffix(filepath.Base(s.path), ".db")
	if !ok || !antigravitySessionID.MatchString(id) {
		return ""
	}
	return id
}

func (s *antigravitySessionDB) forConversation(id string) *antigravitySessionDB {
	if s == nil || !antigravitySessionID.MatchString(id) {
		return nil
	}
	return &antigravitySessionDB{
		profile: s.profile,
		dataDir: s.dataDir,
		path:    filepath.Join(s.dataDir, "conversations", id+".db"),
	}
}

func (s *antigravitySessionDB) watchBackground() func(context.Context) antigravityProbeState {
	if s == nil {
		return nil
	}
	before := s.regular()
	if before == nil {
		if _, err := os.Lstat(s.path); !errors.Is(err, os.ErrNotExist) {
			return nil
		}
	}
	parentID := s.conversationID()
	return func(ctx context.Context) antigravityProbeState {
		after := s.regular()
		if after == nil || (before != nil && !os.SameFile(before, after)) {
			return antigravityProbeIdle
		}
		if parentID != "" {
			if root, err := os.OpenRoot(s.dataDir); err == nil {
				unread := hasUnreadAntigravityWake(root, parentID)
				_ = root.Close()
				if unread {
					return antigravityProbePending
				}
			}
		}
		return s.probeSteps(ctx, false)
	}
}

func (s *antigravitySessionDB) probeSteps(ctx context.Context, checkBackgroundSteps bool) antigravityProbeState {
	db, err := s.open()
	if err != nil {
		return antigravityProbeIdle
	}
	defer db.Close()
	readCtx, cancel := context.WithTimeout(ctx, antigravitySettleTimeout)
	defer cancel()
	var latestIdx, stepType, status int
	var payload []byte
	err = db.QueryRowContext(readCtx,
		"SELECT idx, step_type, status, CASE WHEN step_type = 101 THEN substr(step_payload, 1, 1024) END FROM steps ORDER BY idx DESC LIMIT 1",
	).Scan(&latestIdx, &stepType, &status, &payload)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return antigravityProbeIdle
		}
		// Minimal schemas (older trajectories or tests) may omit step_payload.
		if err = db.QueryRowContext(readCtx, "SELECT idx, step_type, status FROM steps ORDER BY idx DESC LIMIT 1").Scan(&latestIdx, &stepType, &status); err != nil {
			return antigravityProbeIdle
		}
	}
	if state := classifyAntigravityStepPayload(stepType, status, payload); state != antigravityProbeIdle {
		return state
	}
	if !checkBackgroundSteps {
		return antigravityProbeIdle
	}
	return probeAntigravityBackgroundSteps(readCtx, db, latestIdx)
}

func probeAntigravityBackgroundSteps(ctx context.Context, db *sql.DB, latestIdx int) antigravityProbeState {
	rows, err := db.QueryContext(ctx,
		"SELECT step_type, status, CASE WHEN length(metadata) <= 262144 THEN metadata END FROM steps WHERE status IN (2, 8) AND idx < ? ORDER BY idx DESC LIMIT 64",
		latestIdx,
	)
	hasMetadata := true
	if err != nil {
		hasMetadata = false
		rows, err = db.QueryContext(ctx,
			"SELECT step_type, status FROM steps WHERE status IN (2, 8) AND idx < ? ORDER BY idx DESC LIMIT 64",
			latestIdx,
		)
		if err != nil {
			return antigravityProbeIdle
		}
	}
	defer rows.Close()
	for rows.Next() {
		var stepType, status int
		var metadata []byte
		if hasMetadata {
			if err := rows.Scan(&stepType, &status, &metadata); err != nil {
				return antigravityProbeIdle
			}
		} else if err := rows.Scan(&stepType, &status); err != nil {
			return antigravityProbeIdle
		}
		if status == 8 || stepType != 132 {
			return antigravityProbeGenerating
		}
		if !hasMetadata || len(metadata) == 0 {
			return antigravityProbeGenerating
		}
		name, argsJSON, ok := antigravityStepToolCall(metadata)
		if !ok || antigravityArgsIsDaemon(argsJSON) {
			continue
		}
		if antigravityStepOutlivesTurn(name) {
			return antigravityProbeGenerating
		}
	}
	return antigravityProbeIdle
}

// antigravityStepToolCallInfo extracts the tool call ID, name, and JSON
// arguments from a native step's protobuf metadata
// (metadata.tool_call = field 4: id = 1, name = 2, arguments = 3).
func antigravityStepToolCallInfo(metadata []byte) (id, name, argsJSON string, ok bool) {
	toolCall, found := protoFieldBytes(metadata, 4)
	if !found {
		return "", "", "", false
	}
	nameBytes, hasName := protoFieldBytes(toolCall, 2)
	if !hasName {
		return "", "", "", false
	}
	idBytes, _ := protoFieldBytes(toolCall, 1)
	argsBytes, _ := protoFieldBytes(toolCall, 3)
	return string(idBytes), string(nameBytes), string(argsBytes), true
}

func antigravityStepToolCall(metadata []byte) (name, argsJSON string, ok bool) {
	_, name, argsJSON, ok = antigravityStepToolCallInfo(metadata)
	return name, argsJSON, ok
}

type antigravityCommandStatus struct {
	done           bool
	terminalStatus string
	hasLog         bool
	logSize        int64
	logModTime     time.Time
	outputPreview  string
}

const antigravityTaskLogPreviewBytes = 3072

func readBoundedTailFile(f *os.File, size int64, maxBytes int64) string {
	if f == nil || size <= 0 || maxBytes <= 0 {
		return ""
	}
	start := int64(0)
	if size > maxBytes {
		start = size - maxBytes
	}
	buf := make([]byte, size-start)
	n, err := f.ReadAt(buf, start)
	if err != nil && !errors.Is(err, io.EOF) {
		return ""
	}
	buf = buf[:n]
	if start > 0 {
		for len(buf) > 0 && !utf8.RuneStart(buf[0]) {
			buf = buf[1:]
		}
		if nl := bytes.IndexByte(buf, '\n'); nl >= 0 && nl+1 < len(buf) {
			buf = buf[nl+1:]
		}
	}
	return strings.TrimSpace(stripVTControl(string(buf)))
}

type antigravityCommandProbe func(context.Context, []string) map[string]antigravityCommandStatus

func antigravityNativeTerminalStatus(status int) string {
	switch status {
	case 3:
		return "completed"
	case 6:
		return "interrupted"
	case 4, 7:
		return "failed"
	default:
		return "unknown"
	}
}

func (s *antigravitySessionDB) watchCommands(parent string) antigravityCommandProbe {
	if s == nil || !antigravitySessionID.MatchString(parent) {
		return nil
	}
	before := s.regular()
	startStep := -1
	if before != nil {
		if idx, ok := s.latestStepIndex(); ok {
			startStep = idx
		}
	} else if _, err := os.Lstat(s.path); !errors.Is(err, os.ErrNotExist) {
		return nil
	}
	stepByCall := map[string]int{}
	return func(ctx context.Context, callIDs []string) map[string]antigravityCommandStatus {
		if len(callIDs) == 0 {
			return nil
		}
		after := s.regular()
		if after == nil || (before != nil && !os.SameFile(before, after)) {
			return nil
		}
		db, err := s.open()
		if err != nil {
			return nil
		}
		defer db.Close()
		readCtx, cancel := context.WithTimeout(ctx, antigravitySettleTimeout)
		defer cancel()

		missing := false
		for _, id := range callIDs {
			if _, ok := stepByCall[id]; !ok {
				missing = true
				break
			}
		}
		statusByIdx := map[int]int{}
		if missing {
			rows, err := db.QueryContext(readCtx,
				"SELECT idx, status, CASE WHEN length(metadata) <= 262144 THEN metadata END FROM steps WHERE idx > ? AND step_type = 132 ORDER BY idx DESC LIMIT 512",
				startStep,
			)
			if err == nil {
				for rows.Next() {
					var idx, status int
					var metadata []byte
					if err := rows.Scan(&idx, &status, &metadata); err != nil {
						break
					}
					if callID, _, _, ok := antigravityStepToolCallInfo(metadata); ok && callID != "" {
						if _, known := stepByCall[callID]; !known {
							stepByCall[callID] = idx
						}
						statusByIdx[idx] = status
					}
				}
				_ = rows.Close()
			}
		}

		var root, tasksDir *os.Root
		defer func() {
			if tasksDir != nil {
				_ = tasksDir.Close()
			}
			if root != nil {
				_ = root.Close()
			}
		}()
		openTasksDir := func() *os.Root {
			if tasksDir != nil {
				return tasksDir
			}
			if root != nil {
				return nil
			}
			r, err := os.OpenRoot(s.dataDir)
			if err != nil {
				return nil
			}
			root = r
			d, err := openManagedSubdir(root, "brain", parent, ".system_generated", "tasks")
			if err != nil {
				return nil
			}
			tasksDir = d
			return tasksDir
		}

		out := make(map[string]antigravityCommandStatus, len(callIDs))
		for _, id := range callIDs {
			idx, ok := stepByCall[id]
			if !ok {
				continue
			}
			status, haveStatus := statusByIdx[idx]
			if !haveStatus {
				if err := db.QueryRowContext(readCtx, "SELECT status FROM steps WHERE idx = ?", idx).Scan(&status); err != nil {
					continue
				}
			}
			if status != 1 && status != 2 && status != 8 {
				out[id] = antigravityCommandStatus{
					done:           true,
					terminalStatus: antigravityNativeTerminalStatus(status),
				}
				continue
			}
			st := antigravityCommandStatus{}
			if dir := openTasksDir(); dir != nil {
				logName := fmt.Sprintf("task-%d.log", idx)
				if info, err := dir.Lstat(logName); err == nil && info.Mode().IsRegular() {
					st.hasLog = true
					st.logSize = info.Size()
					st.logModTime = info.ModTime()
					if info.Size() > 0 {
						if f, err := dir.Open(logName); err == nil {
							st.outputPreview = readBoundedTailFile(f, info.Size(), antigravityTaskLogPreviewBytes)
							_ = f.Close()
						}
					}
				}
			}
			out[id] = st
		}
		return out
	}
}

func protoFieldBytes(data []byte, target uint64) ([]byte, bool) {
	for len(data) > 0 {
		tag, n := binary.Uvarint(data)
		if n <= 0 {
			return nil, false
		}
		data = data[n:]
		fieldNum := tag >> 3
		wireType := tag & 7
		switch wireType {
		case 0: // varint
			_, m := binary.Uvarint(data)
			if m <= 0 {
				return nil, false
			}
			data = data[m:]
		case 1: // 64-bit
			if len(data) < 8 {
				return nil, false
			}
			data = data[8:]
		case 2: // length-delimited
			length, m := binary.Uvarint(data)
			if m <= 0 || length > uint64(len(data)-m) {
				return nil, false
			}
			val := data[m : m+int(length)]
			if fieldNum == target {
				return val, true
			}
			data = data[m+int(length):]
		case 5: // 32-bit
			if len(data) < 4 {
				return nil, false
			}
			data = data[4:]
		default:
			return nil, false
		}
	}
	return nil, false
}

func antigravityArgsIsDaemon(argsJSON string) bool {
	if strings.TrimSpace(argsJSON) == "" {
		return false
	}
	var args struct {
		IsDaemon      bool `json:"IsDaemon"`
		IsDaemonSnake bool `json:"is_daemon"`
	}
	return json.Unmarshal([]byte(argsJSON), &args) == nil && (args.IsDaemon || args.IsDaemonSnake)
}

func antigravityStepOutlivesTurn(toolName string) bool {
	switch strings.ToLower(strings.TrimSpace(toolName)) {
	case "run_command", "bash", "shell", "execute_command",
		"schedule", "invoke_subagent", "start_subagent", "run_workflow", "swarm":
		return true
	default:
		return false
	}
}

func classifyAntigravityStep(stepType, status int) antigravityProbeState {
	return classifyAntigravityStepPayload(stepType, status, nil)
}

func classifyAntigravityStepPayload(stepType, status int, payload []byte) antigravityProbeState {
	switch stepType {
	case 14: // USER_INPUT
		return antigravityProbePending
	case 101: // SYSTEM_MESSAGE (background command/subagent/timer wakeup)
		if bytes.Contains(payload, []byte("priority=MESSAGE_PRIORITY_LOW")) {
			return antigravityProbeIdle
		}
		return antigravityProbePending
	case 132: // Tool step awaiting a planner response (unless canceled)
		if status == 6 {
			return antigravityProbeIdle
		}
		return antigravityProbePending
	}
	if status == 2 || status == 8 { // RUNNING or GENERATING
		return antigravityProbeGenerating
	}
	return antigravityProbeIdle
}

// The official agent can report an upstream error as text followed by end_turn.
// Check new native trajectory steps to distinguish that from success.
// Read only this session's own regular database, and never echo its raw payload.
func watchAntigravityOutcome(ctx context.Context, config model.Provider, native string) func(acp.StopReason) error {
	return watchAntigravityOutcomeDB(ctx, openAntigravitySessionDB(ctx, config, native))
}

func watchAntigravityOutcomeDB(ctx context.Context, sessionDB *antigravitySessionDB) func(acp.StopReason) error {
	check := func(reason acp.StopReason) error {
		if reason == acp.StopReasonRefusal {
			return errors.New("Antigravity refused the turn or exhausted the account quota")
		}
		return nil
	}
	if sessionDB == nil {
		return check
	}
	read := func(query string, arg int, dest ...any) error {
		db, err := sessionDB.open()
		if err != nil {
			return err
		}
		defer db.Close()
		readCtx, cancel := context.WithTimeout(ctx, time.Second)
		defer cancel()
		return db.QueryRowContext(readCtx, query, arg).Scan(dest...)
	}
	before, index := sessionDB.regular(), -1
	if before != nil {
		if err := read("SELECT COALESCE(MAX(idx), ?) FROM steps", -1, &index); err != nil {
			return check
		}
	} else if _, err := os.Lstat(sessionDB.path); !errors.Is(err, os.ErrNotExist) {
		return check
	}
	return func(reason acp.StopReason) error {
		fallback := check(reason)
		if reason == acp.StopReasonCancelled {
			return fallback
		}
		after := sessionDB.regular()
		if after == nil || (before != nil && !os.SameFile(before, after)) {
			return fallback
		}
		const latest = " FROM steps WHERE idx > ? ORDER BY idx DESC LIMIT 1"
		var step, last int
		var payload []byte
		err := read("SELECT idx, step_type, CASE WHEN step_type = 17 THEN "+antigravityErrorPayload+" END"+latest, index, &last, &step, &payload)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			// Older trajectories may record the error type without a payload column.
			err = read("SELECT step_type"+latest, index, &step)
		}
		if err == nil && step == 17 {
			if fallback == nil {
				fallback = errAntigravityProvider
			}
			failure := antigravityStepError(payload, fallback)
			if failure == errAntigravityUnauthenticated && (reason == acp.StopReasonEndTurn || reason == acp.StopReasonRefusal) {
				return &antigravityAuthCheckpoint{store: sessionDB, file: after, before: index, last: last}
			}
			return failure
		}
		return fallback
	}
}
