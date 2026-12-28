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
	"sync/atomic"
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

const (
	defaultIODrainTimeout    = 2 * time.Second
	defaultCloseDrainTimeout = 250 * time.Millisecond
	defaultStdinCloseGrace   = 500 * time.Millisecond
	defaultTermGrace         = 1500 * time.Millisecond
)

// ManagedOptions configures process-tree ownership for StartManaged and
// WriteCommandOutputWithOptions.
type ManagedOptions struct {
	// PreserveDescendants keeps descendants running when the leader exits
	// cleanly with exit code 0 (e.g. launching a background browser daemon).
	// Cancellation, errors, or explicit Stop/Kill still terminate the tree.
	PreserveDescendants bool
	// TrackInLedger records the process group in the Host crash-orphan ledger
	// while it runs so Unix orphans left by an abrupt Host crash can be reaped
	// on next startup.
	TrackInLedger bool
	// LedgerKind tags the ledger entry (for example "provider" or "mcp").
	LedgerKind string
}

// ManagedCmd owns a running command together with its OS process tree
// (Unix process group or Windows Job Object attached before the child runs).
type ManagedCmd struct {
	Cmd        *exec.Cmd
	tree       *processTree
	exited     chan struct{}
	done       chan struct{}
	waitErr    error
	stopped    atomic.Bool
	reapTree   bool
	unregister func()
}

// StartManaged prepares OS process-tree containment before starting cmd
// (Setpgid on Unix; CREATE_SUSPENDED + Job Object + NtResumeProcess on Windows)
// and tracks the command until exit and cleanup complete.
func StartManaged(cmd *exec.Cmd, opts ...ManagedOptions) (*ManagedCmd, error) {
	if cmd == nil {
		return nil, errors.New("command is nil")
	}
	var opt ManagedOptions
	if len(opts) > 0 {
		opt = opts[0]
	}
	if cmd.WaitDelay == 0 {
		cmd.WaitDelay = defaultIODrainTimeout
	}
	tree, err := prepareProcessTree(cmd)
	if err != nil {
		return nil, err
	}
	if err := cmd.Start(); err != nil {
		tree.release()
		return nil, err
	}
	if err := tree.attachAndResume(cmd); err != nil {
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
		tree.release()
		return nil, err
	}
	var unregister func()
	if opt.TrackInLedger {
		unregister = registerLedgerProcess(cmd.Process.Pid, opt.LedgerKind)
	}
	m := &ManagedCmd{
		Cmd:        cmd,
		tree:       tree,
		exited:     make(chan struct{}),
		done:       make(chan struct{}),
		reapTree:   !opt.PreserveDescendants,
		unregister: unregister,
	}
	go func() {
		defer close(m.done)
		err := cmd.Wait()
		if errors.Is(err, exec.ErrWaitDelay) && cmd.ProcessState != nil && cmd.ProcessState.Success() {
			err = nil
		}
		m.waitErr = err
		close(m.exited)
		reap := m.reapTree || m.stopped.Load() || err != nil
		m.tree.finish(reap)
		if m.unregister != nil {
			m.unregister()
		}
	}()
	return m, nil
}

// Done closes after the leader exits, process-tree cleanup completes, and any
// crash-orphan ledger entry has been removed.
func (m *ManagedCmd) Done() <-chan struct{} { return m.done }

// Wait blocks until the managed command and its process-tree cleanup finish.
func (m *ManagedCmd) Wait() error {
	<-m.done
	return m.waitErr
}

// Stop terminates the owned process tree. When grace > 0 on platforms with a
// graceful termination signal (Unix SIGTERM), Stop gives the tree up to grace
// to exit cleanly before escalating to a forced kill.
func (m *ManagedCmd) Stop(grace time.Duration) {
	if m == nil {
		return
	}
	m.stopped.Store(true)
	select {
	case <-m.exited:
		<-m.done
		return
	default:
	}
	if supportsGracefulSignal() && grace > 0 {
		_ = m.tree.terminate()
		timer := time.NewTimer(grace)
		select {
		case <-m.exited:
			timer.Stop()
		case <-timer.C:
			_ = m.tree.kill()
		}
	} else {
		_ = m.tree.kill()
	}
	<-m.done
}

// Kill immediately terminates the owned process tree without a grace window.
func (m *ManagedCmd) Kill() {
	m.Stop(0)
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

type activityReader struct {
	file       *os.File
	reading    atomic.Bool
	lastReadAt atomic.Int64
}

func newActivityReader(f *os.File) *activityReader {
	r := &activityReader{file: f}
	r.lastReadAt.Store(time.Now().UnixNano())
	return r
}

func (r *activityReader) Read(p []byte) (int, error) {
	r.reading.Store(true)
	n, err := r.file.Read(p)
	r.reading.Store(false)
	if n > 0 {
		r.lastReadAt.Store(time.Now().UnixNano())
	}
	return n, err
}

func (r *activityReader) Close() error {
	return r.file.Close()
}

type Process struct {
	Cmd             *exec.Cmd
	Frames          chan json.RawMessage
	Done            chan struct{}
	in              io.WriteCloser
	inClosed        bool
	mu              sync.Mutex
	err             error
	stderr          tailBuffer
	exited          chan struct{}
	closing         chan struct{}
	once            sync.Once
	tree            *processTree
	stdinCloseGrace time.Duration
	termGrace       time.Duration
	ioDrainTimeout  time.Duration
	closeDrain      time.Duration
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
	if cmd == nil {
		return nil, errors.New("command is nil")
	}
	if frameLimit <= 0 {
		frameLimit = DefaultFrameLimit
	}
	inRead, inWrite, err := os.Pipe()
	if err != nil {
		return nil, err
	}
	outRead, outWrite, err := os.Pipe()
	if err != nil {
		_ = inRead.Close()
		_ = inWrite.Close()
		return nil, err
	}
	cmd.Stdin = inRead
	cmd.Stdout = outWrite
	p := &Process{
		Cmd:             cmd,
		Frames:          make(chan json.RawMessage, 64),
		Done:            make(chan struct{}),
		in:              inWrite,
		exited:          make(chan struct{}),
		closing:         make(chan struct{}),
		stdinCloseGrace: defaultStdinCloseGrace,
		termGrace:       defaultTermGrace,
		ioDrainTimeout:  defaultIODrainTimeout,
		closeDrain:      defaultCloseDrainTimeout,
	}
	if cmd.Stderr == nil {
		cmd.Stderr = &p.stderr
	}
	if cmd.WaitDelay == 0 {
		cmd.WaitDelay = p.ioDrainTimeout
	}
	tree, err := prepareProcessTree(cmd)
	if err != nil {
		_ = inRead.Close()
		_ = inWrite.Close()
		_ = outRead.Close()
		_ = outWrite.Close()
		return nil, err
	}
	p.tree = tree
	if err = cmd.Start(); err != nil {
		tree.release()
		_ = inRead.Close()
		_ = inWrite.Close()
		_ = outRead.Close()
		_ = outWrite.Close()
		return nil, err
	}
	// Close child ends in the parent immediately so EOF reflects child lifetime.
	_ = inRead.Close()
	_ = outWrite.Close()

	if err = tree.attachAndResume(cmd); err != nil {
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
		tree.release()
		_ = inWrite.Close()
		_ = outRead.Close()
		return nil, err
	}
	unregisterLedger := registerLedgerProcess(cmd.Process.Pid, "provider")
	outTrack := newActivityReader(outRead)

	var protocolDone <-chan struct{}
	if connect != nil {
		protocolDone = connect(p.in, outTrack)
	}

	readerDone := make(chan struct{})
	var readErr error
	go func() {
		defer close(readerDone)
		defer close(p.Frames)
		if protocolDone != nil {
			<-protocolDone
			return
		}
		reader := bufio.NewReaderSize(outTrack, min(65536, max(frameLimit, 4096)))
		for {
			line, err := ReadLine(reader, frameLimit)
			if err != nil {
				if !errors.Is(err, io.EOF) && !errors.Is(err, os.ErrClosed) {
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
			_ = p.tree.kill()
		}
	}()

	go func() {
		defer close(p.Done)
		waitErr := cmd.Wait()
		if errors.Is(waitErr, exec.ErrWaitDelay) && cmd.ProcessState != nil && cmd.ProcessState.Success() {
			waitErr = nil
		}
		close(p.exited)
		// Reap any lingering in-group/job descendants immediately after leader
		// exit and lock the handle so subsequent Close() calls never signal a
		// reused PID.
		p.tree.finish(true)
		if unregisterLedger != nil {
			unregisterLedger()
		}
		_ = p.closeStdin()
		drainReader(readerDone, p.closing, outTrack, p.ioDrainTimeout, p.closeDrain)
		p.err = errors.Join(readErr, waitErr)
	}()
	return p, nil
}

func drainReader(readerDone, closing <-chan struct{}, out *activityReader, ioDrain, closeDrain time.Duration) {
	defer func() { _ = out.Close() }()
	select {
	case <-readerDone:
		return
	default:
	}
	select {
	case <-closing:
		timer := time.NewTimer(closeDrain)
		defer timer.Stop()
		select {
		case <-readerDone:
		case <-timer.C:
			_ = out.Close()
			<-readerDone
		}
		return
	default:
	}

	exitedAt := time.Now()
	poll := time.NewTicker(50 * time.Millisecond)
	defer poll.Stop()
	for {
		select {
		case <-readerDone:
			return
		case <-closing:
			timer := time.NewTimer(closeDrain)
			select {
			case <-readerDone:
				timer.Stop()
			case <-timer.C:
				_ = out.Close()
				<-readerDone
			}
			return
		case now := <-poll.C:
			if !out.reading.Load() {
				continue
			}
			last := time.Unix(0, out.lastReadAt.Load())
			if last.Before(exitedAt) {
				last = exitedAt
			}
			if now.Sub(last) >= ioDrain {
				_ = out.Close()
				<-readerDone
				return
			}
		}
	}
}

func (p *Process) closeStdin() error {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.inClosed || p.in == nil {
		return nil
	}
	p.inClosed = true
	return p.in.Close()
}

// Alive reports whether the process has not yet finished exiting and draining.
func (p *Process) Alive() bool {
	if p == nil {
		return false
	}
	select {
	case <-p.Done:
		return false
	default:
		return true
	}
}

func (p *Process) Send(v any) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.inClosed {
		return os.ErrClosed
	}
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
			if interrupt != nil {
				go interrupt()
			}
		}
		select {
		case <-p.Done:
		case <-time.After(4 * time.Second):
			p.Terminate()
		}
	}()
}

// Close gracefully stops the process: closes stdin, allows brief clean exit,
// sends SIGTERM to the Unix process group, and escalates to SIGKILL / Job
// termination only if the leader does not exit in time.
func (p *Process) Close() {
	p.close(false)
}

// Terminate stops the owned process tree immediately without waiting for a
// graceful exit window.
func (p *Process) Terminate() {
	p.close(true)
}

func (p *Process) close(immediate bool) {
	if p == nil {
		return
	}
	p.once.Do(func() {
		close(p.closing)
		_ = p.closeStdin()
		select {
		case <-p.exited:
			<-p.Done
			return
		default:
		}
		if immediate {
			_ = p.tree.kill()
			<-p.Done
			return
		}
		if p.stdinCloseGrace > 0 {
			timer := time.NewTimer(p.stdinCloseGrace)
			select {
			case <-p.exited:
				timer.Stop()
				<-p.Done
				return
			case <-timer.C:
			}
		}
		if supportsGracefulSignal() {
			_ = p.tree.terminate()
		}
		if p.termGrace > 0 {
			timer := time.NewTimer(p.termGrace)
			select {
			case <-p.exited:
				timer.Stop()
				<-p.Done
				return
			case <-timer.C:
			}
		}
		_ = p.tree.kill()
		<-p.Done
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

// OutputCommand captures stdout and terminates the process tree on exit or timeout.
func OutputCommand(ctx context.Context, cmd *exec.Cmd) ([]byte, error) {
	var out bytes.Buffer
	err := WriteCommandOutputWithOptions(ctx, cmd, &out, ManagedOptions{})
	if err != nil && errors.Is(err, ctx.Err()) {
		return nil, err
	}
	return out.Bytes(), err
}

// OutputCommandPreserveDescendants captures stdout while allowing descendants
// spawned by a clean exit (such as background browser daemons) to outlive cmd
// on both Unix and Windows. Timeout or cancellation still terminates the tree.
func OutputCommandPreserveDescendants(ctx context.Context, cmd *exec.Cmd) ([]byte, error) {
	var out bytes.Buffer
	err := WriteCommandOutputWithOptions(ctx, cmd, &out, ManagedOptions{PreserveDescendants: true})
	if err != nil && errors.Is(err, ctx.Err()) {
		return nil, err
	}
	return out.Bytes(), err
}

// WriteCommandOutput streams large results while preserving process-tree cleanup.
func WriteCommandOutput(ctx context.Context, cmd *exec.Cmd, out io.Writer) error {
	return WriteCommandOutputWithOptions(ctx, cmd, out, ManagedOptions{})
}

// WriteCommandOutputWithOptions runs cmd with process-tree ownership and
// streams stdout into out.
func WriteCommandOutputWithOptions(ctx context.Context, cmd *exec.Cmd, out io.Writer, opts ManagedOptions) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	var stderr tailBuffer
	cmd.Stdout = out
	cmd.Stderr = &stderr
	managed, err := StartManaged(cmd, opts)
	if err != nil {
		return err
	}
	select {
	case <-managed.Done():
		err := managed.Wait()
		if detail := stderr.String(); err != nil && detail != "" {
			err = &OutputError{Err: err, Stderr: detail}
		}
		return err
	case <-ctx.Done():
		managed.Stop(defaultTermGrace)
		return ctx.Err()
	}
}
