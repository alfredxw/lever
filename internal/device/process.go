package device

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"
)

// DefaultFrameLimit is the default maximum byte length for a single
// newline-delimited protocol frame read from a managed subprocess.
const DefaultFrameLimit = 256 << 20

// ErrFrameTooLong reports that a subprocess emitted a single line exceeding
// the configured frame ceiling.
var ErrFrameTooLong = errors.New("protocol frame exceeds maximum size")

// StripControlPlaneEnv removes Lever control-plane, execution-capability, and
// relay environment variables before launching provider, plugin, or terminal
// subprocesses while keeping ordinary user toolchains and settings intact.
func StripControlPlaneEnv(env []string) []string {
	out := make([]string, 0, len(env))
	for _, entry := range env {
		key, _, _ := strings.Cut(entry, "=")
		upper := strings.ToUpper(key)
		switch upper {
		case "LEVER_EXECUTION_TOKEN",
			"LEVER_AGENT_URL",
			"LEVER_MCP_TOKEN",
			"LEVER_MCP_TOKEN_FILE",
			"LEVER_MCP_URL",
			"LEVER_MCP_BRIDGE_URL",
			"LEVER_MCP_BRIDGE_HEADERS",
			"LEVER_DATA_DIR",
			"LEVER_PUSH_CONFIG":
			continue
		}
		if strings.HasPrefix(upper, "LEVER_RELAY_") {
			continue
		}
		out = append(out, entry)
	}
	return out
}

// ReadLine reads one newline-delimited line from r, stripping any trailing
// \r\n or \n. If limit > 0 and the line payload (excluding the line ending)
// exceeds limit bytes, ReadLine returns an error wrapping ErrFrameTooLong
// without buffering unbounded input. On clean EOF with no unread bytes, it
// returns nil, io.EOF.
func ReadLine(r *bufio.Reader, limit int) ([]byte, error) {
	var line []byte
	for {
		frag, err := r.ReadSlice('\n')
		if err == nil {
			if len(line) == 0 {
				trimmed := trimLineEnding(frag)
				if limit > 0 && len(trimmed) > limit {
					return nil, fmt.Errorf("%w (%d bytes)", ErrFrameTooLong, limit)
				}
				return bytes.Clone(trimmed), nil
			}
			if limit > 0 && len(line)+len(frag) > limit+2 {
				return nil, fmt.Errorf("%w (%d bytes)", ErrFrameTooLong, limit)
			}
			line = append(line, frag...)
			trimmed := trimLineEnding(line)
			if limit > 0 && len(trimmed) > limit {
				return nil, fmt.Errorf("%w (%d bytes)", ErrFrameTooLong, limit)
			}
			return trimmed, nil
		}
		if errors.Is(err, bufio.ErrBufferFull) {
			// Allow up to limit+1 bytes before '\n' so a limit-byte payload
			// whose '\r' landed at the end of this chunk still succeeds.
			if limit > 0 && len(line)+len(frag) > limit+1 {
				return nil, fmt.Errorf("%w (%d bytes)", ErrFrameTooLong, limit)
			}
			line = append(line, frag...)
			continue
		}
		if errors.Is(err, io.EOF) {
			if len(line) == 0 && len(frag) == 0 {
				return nil, io.EOF
			}
			if len(line) == 0 {
				trimmed := trimLineEnding(frag)
				if limit > 0 && len(trimmed) > limit {
					return nil, fmt.Errorf("%w (%d bytes)", ErrFrameTooLong, limit)
				}
				return bytes.Clone(trimmed), nil
			}
			if limit > 0 && len(line)+len(frag) > limit+2 {
				return nil, fmt.Errorf("%w (%d bytes)", ErrFrameTooLong, limit)
			}
			line = append(line, frag...)
			trimmed := trimLineEnding(line)
			if limit > 0 && len(trimmed) > limit {
				return nil, fmt.Errorf("%w (%d bytes)", ErrFrameTooLong, limit)
			}
			return trimmed, nil
		}
		return nil, err
	}
}

func trimLineEnding(b []byte) []byte {
	b = bytes.TrimSuffix(b, []byte{'\n'})
	b = bytes.TrimSuffix(b, []byte{'\r'})
	return b
}

type cachedSearchPath struct {
	fingerprint string
	pathValue   string
	expiresAt   time.Time
}

type cachedExecutable struct {
	fingerprint string
	path        string
	expiresAt   time.Time
}

const envCacheTTL = 15 * time.Second

var (
	envCacheMu        sync.RWMutex
	searchPathCache   cachedSearchPath
	executableCache   = map[string]cachedExecutable{}
)

func searchPathFingerprint(home, localAppData, rawPath string) string {
	return rawPath + "\x00" + home + "\x00" + localAppData + "\x00" + os.Getenv("NVM_DIR")
}

func augmentedSearchPath() (pathValue, fingerprint string) {
	home, _ := os.UserHomeDir()
	localAppData := ""
	if runtime.GOOS == "windows" {
		localAppData = strings.TrimSpace(os.Getenv("LOCALAPPDATA"))
		if localAppData == "" && home != "" {
			localAppData = filepath.Join(home, "AppData", "Local")
		}
	}
	rawPath := os.Getenv("PATH")
	fp := searchPathFingerprint(home, localAppData, rawPath)
	now := time.Now()

	envCacheMu.RLock()
	if searchPathCache.fingerprint == fp && now.Before(searchPathCache.expiresAt) {
		val := searchPathCache.pathValue
		envCacheMu.RUnlock()
		return val, fp
	}
	envCacheMu.RUnlock()

	paths := []string{filepath.Join(home, ".local", "bin"), "/opt/homebrew/bin", "/usr/local/bin"}
	if runtime.GOOS == "windows" && localAppData != "" {
		paths = append(paths, filepath.Join(localAppData, "Programs", "Cua", "cua-driver", "bin"))
	}
	paths = append(paths, nvmBinDirs(home)...)
	paths = append(paths, filepath.SplitList(rawPath)...)
	paths = dedupePaths(paths)
	joined := joinSearchPath(paths)

	envCacheMu.Lock()
	searchPathCache = cachedSearchPath{
		fingerprint: fp,
		pathValue:   joined,
		expiresAt:   now.Add(envCacheTTL),
	}
	envCacheMu.Unlock()
	return joined, fp
}

func Environment() []string {
	joinedPath, _ := augmentedSearchPath()
	rawEnv := os.Environ()
	env := make([]string, 0, len(rawEnv)+1)
	for _, v := range rawEnv {
		if !strings.HasPrefix(strings.ToUpper(v), "PATH=") {
			env = append(env, v)
		}
	}
	return append(env, "PATH="+joinedPath)
}

func hasWindowsExecutableExt(path string) bool {
	switch strings.ToLower(filepath.Ext(path)) {
	case ".exe", ".cmd", ".bat", ".com":
		return true
	default:
		return false
	}
}

func isResolvedExecutable(path string, st os.FileInfo, suffix string) bool {
	if runtime.GOOS == "windows" {
		return hasWindowsExecutableExt(path)
	}
	return st.Mode()&0111 != 0 || suffix != ""
}

func Executable(name string) (string, error) {
	switch name {
	case "codex", "claude", "pi", "dsh":
		if path := os.Getenv("LEVER_" + strings.ToUpper(name) + "_PATH"); path != "" {
			return exec.LookPath(path)
		}
	}
	if filepath.IsAbs(name) || strings.ContainsAny(name, `/\`) {
		return exec.LookPath(name)
	}
	// Resolve against the same PATH passed to the child, including user installs.
	joinedPath, fp := augmentedSearchPath()
	now := time.Now()
	envCacheMu.RLock()
	if hit, ok := executableCache[name]; ok && hit.fingerprint == fp && now.Before(hit.expiresAt) {
		envCacheMu.RUnlock()
		if st, err := os.Stat(hit.path); err == nil && !st.IsDir() && isResolvedExecutable(hit.path, st, filepath.Ext(hit.path)) {
			return hit.path, nil
		}
	} else {
		envCacheMu.RUnlock()
	}
	for _, dir := range filepath.SplitList(joinedPath) {
		for _, suffix := range []string{"", ".exe", ".cmd", ".bat"} {
			p := filepath.Join(dir, name+suffix)
			if st, err := os.Stat(p); err == nil && !st.IsDir() && isResolvedExecutable(p, st, suffix) {
				envCacheMu.Lock()
				if len(executableCache) > 256 {
					clear(executableCache)
				}
				executableCache[name] = cachedExecutable{
					fingerprint: fp,
					path:        p,
					expiresAt:   now.Add(envCacheTTL),
				}
				envCacheMu.Unlock()
				return p, nil
			}
		}
	}
	return "", exec.ErrNotFound
}

func Command(path string, args ...string) *exec.Cmd {
	var extraEnv, dropEnv []string
	var prependPath string

	if npm, ok := resolveNPMScript(path); ok {
		if nativeBin, codexEnv, codexPathDir, ok := resolveNativeCodex(path, npm, runtime.GOOS, runtime.GOARCH); ok {
			path = nativeBin
			extraEnv = codexEnv
			dropEnv = []string{"CODEX_MANAGED_BY_NPM", "CODEX_MANAGED_BY_PNPM", "CODEX_MANAGED_BY_BUN", "CODEX_MANAGED_PACKAGE_ROOT"}
			prependPath = codexPathDir
		} else if nativeBin, ok := resolveNativeLarkCLI(npm, args, runtime.GOOS); ok {
			path = nativeBin
		}
	}

	var pkg string
	switch strings.ToLower(filepath.Base(path)) {
	case "codex.cmd":
		pkg = "@openai/codex/bin/codex.js"
	case "claude.cmd", "claude.bat":
		if candidate := readPNPMLauncherTarget(path); candidate != "" {
			path = candidate
		}
		if strings.HasSuffix(strings.ToLower(filepath.Base(path)), ".cmd") || strings.HasSuffix(strings.ToLower(filepath.Base(path)), ".bat") {
			nativeExe := filepath.Join(filepath.Dir(path), "node_modules", "@anthropic-ai", "claude-code", "bin", "claude.exe")
			if st, err := os.Stat(nativeExe); err == nil && !st.IsDir() {
				path = nativeExe
			} else {
				pkg = "@anthropic-ai/claude-code/cli.js"
			}
		}
	case "lark-cli.cmd":
		pkg = "@larksuite/cli/scripts/run.js"
	case "pi.cmd":
		pkg = "@earendil-works/pi-coding-agent/dist/cli.js"
		if _, err := os.Stat(filepath.Join(filepath.Dir(path), "node_modules", filepath.FromSlash(pkg))); errors.Is(err, os.ErrNotExist) {
			pkg = "@mariozechner/pi-coding-agent/dist/cli.js"
		}
	}
	if pkg != "" {
		script := filepath.Join(filepath.Dir(path), "node_modules", filepath.FromSlash(pkg))
		node, err := Executable("node")
		if err == nil {
			args = append([]string{script}, args...)
			path = node
		}
	}
	path, args = resolveShebang(path, args)
	cmd := exec.Command(path, args...)
	cmd.Env = Environment()
	if len(extraEnv) > 0 || len(dropEnv) > 0 || prependPath != "" {
		cmd.Env = applyExtraEnv(cmd.Env, extraEnv, dropEnv, prependPath)
	}
	configure(cmd)
	return cmd
}

// OwnProcess binds a started command to an OS process-tree handle (process
// group on Unix, Job Object on Windows) so kill terminates cmd and descendant
// processes spawned after attachment. Callers must invoke release after cmd
// exits to avoid leaking OS handles.
func OwnProcess(cmd *exec.Cmd) (kill func() error, release func(), err error) {
	if cmd == nil || cmd.Process == nil {
		return nil, nil, errors.New("process has not started")
	}
	return ownProcess(cmd)
}

// TerminateCommand kills cmd and its OS process group / job object when running.
func TerminateCommand(cmd *exec.Cmd) {
	if cmd == nil || cmd.Process == nil {
		return
	}
	if kill, release, err := ownProcess(cmd); err == nil {
		defer release()
		_ = kill()
		return
	}
	_ = cmd.Process.Kill()
}

type tailBuffer struct {
	mu   sync.Mutex
	data []byte
}

func (b *tailBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.data = append(b.data, p...)
	if len(b.data) > 8192 {
		b.data = b.data[len(b.data)-8192:]
	}
	return len(p), nil
}
func (b *tailBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return strings.TrimSpace(string(b.data))
}

type Process struct {
	Cmd     *exec.Cmd
	Frames  chan json.RawMessage
	Done    chan struct{}
	in      io.WriteCloser
	mu      sync.Mutex
	err     error
	stderr  tailBuffer
	closing chan struct{}
	once    sync.Once
	kill    func() error
	release func()
}

func Start(cmd *exec.Cmd) (*Process, error) {
	return StartFrames(cmd, DefaultFrameLimit)
}

// StartFrames reads newline-delimited messages up to the protocol's frame limit.
func StartFrames(cmd *exec.Cmd, limit int) (*Process, error) {
	return start(cmd, nil, limit)
}

// StartProtocol shares process-tree ownership with the native adapters while
// letting a protocol SDK own framing and request dispatch.
func StartProtocol(cmd *exec.Cmd, connect func(io.Writer, io.Reader) <-chan struct{}) (*Process, error) {
	return start(cmd, connect, DefaultFrameLimit)
}

func start(cmd *exec.Cmd, connect func(io.Writer, io.Reader) <-chan struct{}, frameLimit int) (*Process, error) {
	if frameLimit <= 0 {
		frameLimit = DefaultFrameLimit
	}
	p := &Process{Cmd: cmd, Frames: make(chan json.RawMessage, 64), Done: make(chan struct{}), closing: make(chan struct{})}
	var err error
	p.in, err = cmd.StdinPipe()
	if err != nil {
		return nil, err
	}
	out, err := cmd.StdoutPipe()
	if err != nil {
		_ = p.in.Close()
		return nil, err
	}
	if cmd.Stderr == nil {
		cmd.Stderr = &p.stderr
	}
	if err = cmd.Start(); err != nil {
		_ = p.in.Close()
		_ = out.Close()
		return nil, err
	}
	p.kill, p.release, err = ownProcess(cmd)
	if err != nil {
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
		return nil, err
	}
	var protocolDone <-chan struct{}
	if connect != nil {
		protocolDone = connect(p.in, out)
	}
	go func() {
		defer close(p.Frames)
		defer close(p.Done)
		if protocolDone != nil {
			<-protocolDone
			p.err = cmd.Wait()
			return
		}
		reader := bufio.NewReaderSize(out, min(65536, max(frameLimit, 4096)))
		var readErr error
		for {
			line, err := ReadLine(reader, frameLimit)
			if err != nil {
				if !errors.Is(err, io.EOF) {
					readErr = err
				}
				break
			}
			if len(bytes.TrimSpace(line)) == 0 {
				continue
			}
			select {
			case p.Frames <- line:
			case <-p.closing:
			}
		}
		if readErr != nil {
			_ = p.kill()
		}
		p.err = errors.Join(readErr, cmd.Wait())
	}()
	return p, nil
}

func (p *Process) Send(v any) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	return json.NewEncoder(p.in).Encode(v)
}
func (p *Process) Error() error {
	<-p.Done
	if detail := p.stderr.String(); p.err != nil && detail != "" {
		return &OutputError{Err: p.err, Stderr: detail}
	}
	return p.err
}

func (p *Process) Watch(ctx context.Context, interrupt func()) {
	go func() {
		select {
		case <-p.Done:
			return
		case <-ctx.Done():
			// A wedged runtime may stop reading stdin. Protocol interruption must
			// not prevent the independent deadline from killing our process tree.
			go interrupt()
		}
		select {
		case <-p.Done:
		case <-time.After(4 * time.Second):
			_ = p.kill()
		}
	}()
}

func (p *Process) Close() {
	p.close(false)
}

// Terminate stops the owned process tree before releasing its files.
func (p *Process) Terminate() {
	p.close(true)
}

func (p *Process) close(immediate bool) {
	p.once.Do(func() {
		close(p.closing)
		if immediate {
			_ = p.kill()
		}
		_ = p.in.Close()
		select {
		case <-p.Done:
		case <-time.After(4 * time.Second):
			_ = p.kill()
			<-p.Done
		}
		// Descendant tools can outlive a CLI's own stdout. Release its owned
		// process group/job as well; never scan other processes by name.
		_ = p.kill()
		p.release()
	})
}

func Output(ctx context.Context, name string, args ...string) ([]byte, error) {
	return OutputEnv(ctx, name, nil, args...)
}

type OutputError struct {
	Err    error
	Stderr string
}

func (e *OutputError) Error() string { return e.Err.Error() + ": " + e.Stderr }
func (e *OutputError) Unwrap() error { return e.Err }

func OutputEnv(ctx context.Context, name string, env []string, args ...string) ([]byte, error) {
	return output(ctx, name, env, nil, args...)
}

func OutputEnvWithInput(ctx context.Context, name string, env []string, input io.Reader, args ...string) ([]byte, error) {
	return output(ctx, name, env, input, args...)
}

func OutputWithInput(ctx context.Context, name string, input io.Reader, args ...string) ([]byte, error) {
	return output(ctx, name, nil, input, args...)
}

func output(ctx context.Context, name string, env []string, input io.Reader, args ...string) ([]byte, error) {
	path, err := Executable(name)
	if err != nil {
		return nil, err
	}
	cmd := Command(path, args...)
	cmd.Env = append(cmd.Env, env...)
	cmd.Stdin = input
	return OutputCommand(ctx, cmd)
}

// OutputCommand captures stdout and cancels the whole process group on timeout.
func OutputCommand(ctx context.Context, cmd *exec.Cmd) ([]byte, error) {
	var out bytes.Buffer
	err := WriteCommandOutput(ctx, cmd, &out)
	if err != nil && err == ctx.Err() {
		return nil, err
	}
	return out.Bytes(), err
}

// WriteCommandOutput streams large results while preserving process-tree cancellation.
func WriteCommandOutput(ctx context.Context, cmd *exec.Cmd, out io.Writer) error {
	var stderr tailBuffer
	cmd.Stdout = out
	cmd.Stderr = &stderr
	if err := cmd.Start(); err != nil {
		return err
	}
	kill, release, err := ownProcess(cmd)
	if err != nil {
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
		return err
	}
	defer release()
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	select {
	case err := <-done:
		if detail := stderr.String(); err != nil && detail != "" {
			err = &OutputError{Err: err, Stderr: detail}
		}
		return err
	case <-ctx.Done():
		_ = kill()
		<-done
		return ctx.Err()
	}
}
