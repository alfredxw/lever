package app

import (
	"context"
	"fmt"
	"os"
	"runtime"
	"slices"
	"strings"
	"time"

	"lever/internal/device"
	"lever/internal/model"
	"lever/internal/terminal"
	"lever/internal/workspace"
)

// StartWorktreeSetup starts the exact command the user saw in the creation
// dialog. The setup terminal is keyed by a worktree rather than a Topic.
func (a *App) StartWorktreeSetup(ctx context.Context, key terminal.Key, path, command string) error {
	owner, err := a.agentWorktreeOwner(ctx, a.Store.DB, key.Agent)
	if err != nil {
		return err
	}
	return a.startWorktreeSetupForOwner(ctx, owner, key, path, command)
}

func (a *App) startWorktreeSetupForOwner(ctx context.Context, owner worktreeOwner, key terminal.Key, path, command string) error {
	if !copyID.MatchString(key.Worktree) || !copyID.MatchString(key.ID) || command == "" {
		return invalid("Invalid worktree setup request")
	}
	a.mu.Lock()
	var release func()
	defer func() {
		a.mu.Unlock()
		if release != nil {
			release()
		}
	}()
	if a.closed {
		return conflict("Backend is shutting down")
	}
	checkout, err := getCheckoutForOwner(ctx, a.Store.DB, owner, key.Worktree)
	if err != nil {
		return err
	}
	if checkout.Path != path || checkout.Base == "" {
		return invalid("Setup requires a worktree created by Lever")
	}
	if !checkout.Ready {
		return conflict("The worktree is unavailable")
	}
	if a.Terminals.Knows(key) {
		return nil
	}
	if owner.archived || owner.worktreeSetup[checkout.GitDir] != command {
		return conflict("The configured worktree setup command has changed")
	}
	if !slices.ContainsFunc(owner.scope.Roots, func(root model.Root) bool {
		if !workspace.Contains(checkout.Source, root.Path) {
			return false
		}
		actual, err := workspace.CheckoutRoot(ctx, root.Path)
		if err != nil || actual != checkout.Source {
			return false
		}
		repo, err := workspace.GitDir(ctx, actual)
		return err == nil && repo == checkout.GitDir
	}) {
		return conflict("The repository is no longer in the Agent Scope")
	}
	scope := model.Scope{Roots: []model.Root{{Path: checkout.Path}}}
	if err := a.checkRemoval(scope); err != nil {
		return err
	}
	if err := a.checkCheckoutActivity(ctx, checkout.Path); err != nil {
		return err
	}
	if err := workspace.ValidateOwnedCheckout(ctx, checkout); err != nil {
		return conflict(err.Error())
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if checkout.Base != "" && checkout.Slot <= 0 {
		// Release a.mu momentarily only if slot needs DB persistence.
		a.mu.Unlock()
		checkout = a.ensureCheckoutSlot(ctx, owner, checkout)
		a.mu.Lock()
		if a.closed {
			return conflict("Backend is shutting down")
		}
		if err := a.checkRemoval(scope); err != nil {
			return err
		}
		if err := a.checkCheckoutActivity(ctx, checkout.Path); err != nil {
			return err
		}
	}
	if a.initializing == nil {
		a.initializing = make(map[string]bool)
	}
	a.initializing[checkout.Path] = true
	releaseScope := a.holdScope(scope)
	release = func() {
		a.mu.Lock()
		delete(a.initializing, checkout.Path)
		a.mu.Unlock()
		releaseScope()
	}
	extraEnv := WorktreeEnvSlice(WorktreeEnvForCheckout(checkout))
	started, err := a.Terminals.StartCommandWithEnv(key, command, checkout.Path, extraEnv, release)
	if started {
		release = nil
	}
	return err
}

// runBackgroundWorktreeSetup executes a configured repository setup command
// non-interactively inside a Lever-managed worktree while holding the scope
// lease and injecting non-secret worktree environment variables.
func (a *App) runBackgroundWorktreeSetup(ctx context.Context, owner worktreeOwner, checkout model.CopyCheckout, command string, timeout time.Duration) error {
	checkout = a.ensureCheckoutSlot(ctx, owner, checkout)
	scope := model.Scope{Roots: []model.Root{{Path: checkout.Path}}}
	a.mu.Lock()
	if a.closed {
		a.mu.Unlock()
		return context.Canceled
	}
	if a.initializing == nil {
		a.initializing = make(map[string]bool)
	}
	a.initializing[checkout.Path] = true
	releaseScope := a.holdScope(scope)
	a.mu.Unlock()

	defer func() {
		a.mu.Lock()
		delete(a.initializing, checkout.Path)
		a.mu.Unlock()
		releaseScope()
	}()

	setupCtx := ctx
	var cancel context.CancelFunc
	if timeout > 0 {
		setupCtx, cancel = context.WithTimeout(ctx, timeout)
		defer cancel()
	}

	var cmdPath string
	var args []string
	if runtime.GOOS == "windows" {
		cmdPath = os.Getenv("COMSPEC")
		if cmdPath == "" {
			cmdPath = "cmd.exe"
		}
		args = []string{"/C", command}
	} else {
		cmdPath = "/bin/sh"
		args = []string{"-lc", command}
	}
	cmd := device.Command(cmdPath, args...)
	cmd.Dir = checkout.Path
	cmd.Env = mergeEnvSlice(device.StripControlPlaneEnv(device.Environment()), WorktreeEnvForCheckout(checkout))
	out, err := device.OutputCommand(setupCtx, cmd)
	if err != nil {
		excerpt := strings.TrimSpace(string(out))
		if len(excerpt) > 400 {
			excerpt = excerpt[len(excerpt)-400:]
		}
		if excerpt != "" {
			return fmt.Errorf("Worktree setup command failed: %s", excerpt)
		}
		return fmt.Errorf("Worktree setup command failed: %w", err)
	}
	return nil
}
