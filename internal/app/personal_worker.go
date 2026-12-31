package app

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"lever/internal/channelcore"
	"lever/internal/device"
	"lever/internal/model"
	"lever/internal/plugin"
	"lever/internal/plugin/builtin/larkx"
	"lever/internal/store"
)

const personalReconnectGraceSeconds = 300

type personalWorker struct {
	ctx           context.Context
	cancel        context.CancelFunc
	install, name string
	builtinLarkx  bool
	session       string
	state, qr     string
	started       int64
	requests      chan personalCall
	cancelReq     chan string
	supervisor    *channelcore.Supervisor
	procMu        sync.Mutex
	process       *device.Process
}

func (worker *personalWorker) currentProcess() *device.Process {
	worker.procMu.Lock()
	defer worker.procMu.Unlock()
	return worker.process
}

type personalCall struct {
	request personalRequest
	reply   chan personalResponse
}

type personalRequest struct {
	ID                 string                                `json:"id"`
	Method             string                                `json:"method"`
	Message            string                                `json:"message,omitempty"`
	Chat               string                                `json:"chat,omitempty"`
	User               string                                `json:"user,omitempty"`
	Thread             string                                `json:"thread,omitempty"`
	ReplyTo            string                                `json:"replyTo,omitempty"`
	InThread           bool                                  `json:"inThread,omitempty"`
	Reaction           string                                `json:"reaction,omitempty"`
	Text               string                                `json:"text,omitempty"`
	Signature          string                                `json:"signature,omitempty"`
	Mentions           []model.PersonalChannelMention        `json:"mentions,omitempty"`
	Query              string                                `json:"query,omitempty"`
	NoQuote            bool                                  `json:"noQuote,omitempty"`
	Limit              int                                   `json:"limit,omitempty"`
	IncludeThreadMedia bool                                  `json:"includeThreadMedia,omitempty"`
	Archive            *model.PersonalChannelArchiveSettings `json:"archive,omitempty"`
}

type personalAttachment struct {
	Path string `json:"path"`
	Name string `json:"name"`
}

type personalResponse struct {
	ID, Status, Text, RemoteID, Chat, Error string
	Attachments                             []personalAttachment
	Chats                                   []model.PersonalChannelChatItem
	Items                                   []model.PersonalChannelSearchItem
}

type personalEvent struct {
	personalResponse
	Event, Account, Region, QR, Phase string
	Message                           personalMessage
}

func (a *App) startPersonalLocked(p model.Plugin, config personalConfig, login bool) {
	ctx, cancel := context.WithCancel(a.ctx)
	worker := &personalWorker{
		ctx:          ctx,
		cancel:       cancel,
		install:      p.ID,
		name:         p.Manifest.Name,
		builtinLarkx: isBuiltinLarkx(p),
		session:      config.Session,
		state:        "connecting",
		started:      time.Now().Unix(),
		requests:     make(chan personalCall),
		cancelReq:    make(chan string, 64),
	}
	a.personal[p.ID] = worker

	runOnce := func(runCtx context.Context, isLogin bool, markHealthy func()) error {
		action := "listen"
		if isLogin {
			action = "login"
		}
		var err error
		directory := p.Directory
		cleanup := func() {}
		if worker.builtinLarkx {
			directory, err = a.newPackageDir()
			if err == nil {
				cleanup = func() { os.RemoveAll(directory) }
				err = larkx.Unpack(directory)
			}
		}
		defer cleanup()
		if err != nil {
			return err
		}
		// Reload latest config so archive/region changes apply across supervised restarts.
		a.mu.Lock()
		latestP, latestCfg, cfgErr := a.personalConfig(runCtx, p.ID)
		if cfgErr == nil {
			p, config = latestP, latestCfg
		}
		a.mu.Unlock()
		// Cancellation and process publication must be atomic with respect
		// to stopPersonalLocked, which may remove the archive immediately.
		worker.procMu.Lock()
		if err := runCtx.Err(); err != nil {
			worker.procMu.Unlock()
			return err
		}
		proc, err := a.launchPersonal(p, config, directory, action)
		worker.process = proc
		worker.procMu.Unlock()
		if err != nil {
			return err
		}
		defer func() {
			proc.Terminate()
			worker.procMu.Lock()
			worker.process = nil
			worker.procMu.Unlock()
		}()
		return a.personalProcess(runCtx, worker, proc, isLogin, markHealthy)
	}

	worker.supervisor = channelcore.NewSupervisor(func(state string, err error) {
		a.mu.Lock()
		if a.personal[p.ID] == worker && ctx.Err() == nil {
			worker.qr = ""
			if state != "" {
				worker.state = state
			}
		}
		a.mu.Unlock()
		if err != nil && ctx.Err() == nil {
			slog.Warn("personal channel adapter restarting", "plugin", p.ID, "state", state, "error", err)
		}
	})
	a.wg.Go(func() {
		channelcore.WatchSleepJump(ctx, 5*time.Second, 20*time.Second, worker.supervisor.Wake)
	})
	a.wg.Go(func() {
		defer cancel()
		isLoginAttempt := login
		err := worker.supervisor.Run(ctx, func(genCtx context.Context, markHealthy func()) error {
			curLogin := isLoginAttempt
			runErr := runOnce(genCtx, curLogin, markHealthy)
			a.mu.Lock()
			st := worker.state
			stillOwned := a.personal[p.ID] == worker
			a.mu.Unlock()
			if !stillOwned || ctx.Err() != nil {
				return ctx.Err()
			}
			switch st {
			case "expired", "dependency", "unsupported", "signedOut":
				return channelcore.MarkTerminal(st, runErr)
			}
			if curLogin {
				// If QR login succeeded and persisted an account, future reconnects run in listen mode;
				// if QR login failed before signing in, do not loop QR logins automatically.
				cfg, cerr := store.Get[personalConfig](ctx, a.Store.ReadDB(), "SELECT data FROM channel_connections WHERE kind=?", p.ID)
				if cerr == nil && cfg.Account != "" {
					isLoginAttempt = false
					return runErr
				}
				return channelcore.MarkTerminal("error", runErr)
			}
			return runErr
		})
		a.mu.Lock()
		defer a.mu.Unlock()
		if a.personal[p.ID] != worker {
			return
		}
		worker.qr = ""
		if worker.state != "expired" && worker.state != "dependency" && worker.state != "unsupported" && worker.state != "signedOut" && ctx.Err() == nil {
			worker.state = "error"
			if err != nil {
				slog.Warn("personal channel adapter stopped", "plugin", p.ID, "error", err)
			}
		}
	})
}

func (a *App) launchPersonal(p model.Plugin, config personalConfig, directory, action string) (*device.Process, error) {
	path, err := plugin.PackageExecutable(directory, p.Manifest.Contributes.Channels[0].Command)
	if err != nil {
		return nil, err
	}
	home, err := filepath.Abs(a.personalHome(p.ID, config.Session))
	if err != nil {
		return nil, err
	}
	if err := os.MkdirAll(home, 0700); err != nil {
		return nil, err
	}
	prunePersonalMedia(filepath.Join(home, "media"), 5*time.Minute)
	cmd := device.Command(path, action, config.Region)
	cmd.Dir, cmd.Stderr = directory, io.Discard
	cmd.Env = append(plugin.SanitizeEnv(cmd.Env), "LEVER_CHANNEL_HOME="+home, "LEVER_CHANNEL_CACHE="+filepath.Join(filepath.Dir(home), "runtime"))
	if isBuiltinLarkx(p) {
		archiveDir, err := filepath.Abs(a.personalArchiveDir(p.ID, config.Session))
		if err != nil {
			return nil, err
		}
		if err := larkx.WriteArchiveConfig(archiveDir, config.effectiveArchiveSettings()); err != nil {
			return nil, err
		}
		cmd.Env = append(cmd.Env, "LEVER_CHANNEL_ARCHIVE="+archiveDir)
	}
	return device.StartFrames(cmd, 512<<10)
}

func (worker *personalWorker) call(ctx context.Context, request personalRequest) personalResponse {
	if ctx == nil {
		ctx = worker.ctx
	}
	callCtx, cancel := context.WithTimeout(ctx, 45*time.Second)
	defer cancel()
	if worker.ctx != nil && worker.ctx != ctx {
		stopParent := context.AfterFunc(worker.ctx, cancel)
		defer stopParent()
	}
	if callCtx.Err() != nil {
		return personalResponse{Status: "failed"}
	}
	request.ID = ID()
	call := personalCall{request, make(chan personalResponse, 1)}
	select {
	case <-callCtx.Done():
		return personalResponse{Status: "failed"}
	case worker.requests <- call:
	}
	select {
	case <-callCtx.Done():
		// Notify personalProcess to remove the timed-out entry from pending so
		// long-running workers never leak slots and hit the 64-entry cap.
		if worker.cancelReq != nil {
			select {
			case worker.cancelReq <- request.ID:
			default:
			}
		}
		return personalResponse{Status: "unknown"}
	case reply := <-call.reply:
		return reply
	}
}

func (a *App) personalProcess(ctx context.Context, worker *personalWorker, proc *device.Process, login bool, markHealthy func()) error {
	stop := context.AfterFunc(ctx, proc.Terminate)
	messages := make(chan personalMessage, 256)
	genCtx, genCancel := context.WithCancel(ctx)
	pending := map[string]chan personalResponse{}
	var group sync.WaitGroup
	defer func() {
		stop()
		for id, reply := range pending {
			select {
			case reply <- personalResponse{Status: "unknown"}:
			default:
			}
			delete(pending, id)
		}
		genCancel()
		proc.Terminate()
		group.Wait()
	}()
	group.Add(2)
	go func() {
		defer group.Done()
		for {
			select {
			case <-genCtx.Done():
				return
			case message := <-messages:
				a.receivePersonal(worker, message)
			}
		}
	}()
	go func() {
		defer group.Done()
		a.personalDeliveries(genCtx, worker)
	}()
	for {
		select {
		case <-genCtx.Done():
			return genCtx.Err()
		case id := <-worker.cancelReq:
			delete(pending, id)
		case call := <-worker.requests:
			if len(pending) >= 64 {
				select {
				case call.reply <- personalResponse{Status: "failed"}:
				default:
				}
				return errors.New("channel stopped answering")
			}
			if err := proc.Send(call.request); err != nil {
				select {
				case call.reply <- personalResponse{Status: "failed"}:
				default:
				}
				return err
			}
			pending[call.request.ID] = call.reply
		case frame, ok := <-proc.Frames:
			if !ok {
				return io.EOF
			}
			var event personalEvent
			if err := json.Unmarshal(frame, &event); err != nil {
				return errors.New("invalid channel frame")
			}
			if reply := pending[event.ID]; reply != nil && event.Event == "" {
				reply <- event.personalResponse
				delete(pending, event.ID)
			} else if event.Event == "message" {
				select {
				case messages <- event.Message:
				default:
					slog.Warn("personal channel inbox saturated; dropping message", "plugin", worker.install, "message", event.Message.ID)
				}
			} else if !a.personalState(worker, event, login, markHealthy) {
				return errors.New("channel identity or state rejected")
			}
		}
	}
}

func (a *App) personalState(worker *personalWorker, event personalEvent, login bool, markHealthy func()) bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.personal[worker.install] != worker {
		return false
	}
	switch event.Event {
	case "qr":
		if !login || worker.state == "online" || len(event.QR) > 4096 {
			return false
		}
		worker.state, worker.qr = "pairing", event.QR
	case "online":
		_, config, err := a.personalConfig(worker.ctx, worker.install)
		if err != nil || !isValidPersonalID(worker.builtinLarkx, event.Account) || event.Region != config.Region || config.Session != worker.session ||
			(config.Account == "" && !login) || (config.Account != "" && config.Account != event.Account) {
			return false
		}
		if config.Account == "" {
			config.Account, config.Listening = event.Account, true
			if a.savePersonal(worker.ctx, worker.install, config, "") != nil {
				return false
			}
		}
		worker.state, worker.qr = "online", ""
		if markHealthy != nil {
			markHealthy()
		}
	case "connecting", "expired", "dependency", "signedOut", "error":
		worker.state, worker.qr = event.Event, ""
		if event.Event == "connecting" && event.Phase == "preparing" {
			worker.state = "preparing"
		}
		if event.Event == "dependency" && event.Phase == "unsupported" {
			worker.state = "unsupported"
		}
	default:
		return false
	}
	return true
}

func (a *App) receivePersonal(worker *personalWorker, message personalMessage) {
	if message.Created < worker.started-personalReconnectGraceSeconds || message.Created > time.Now().Add(time.Minute).Unix() {
		return
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.personal[worker.install] != worker || worker.state != "online" {
		return
	}
	_, config, err := a.personalConfig(worker.ctx, worker.install)
	route, command, body, matched := config.matchFor(worker.builtinLarkx, message)
	if err != nil || !matched {
		return
	}
	binding := personalBinding(worker.install, config)
	commandID := "personal:" + hash([3]string{binding, message.Chat, message.ID})
	var seen bool
	err = a.Store.DB.QueryRowContext(worker.ctx, "SELECT EXISTS(SELECT 1 FROM runs WHERE command_id=?)", commandID).Scan(&seen)
	if err != nil || seen {
		return
	}
	if claimed, derr := channelcore.ClaimInbound(worker.ctx, a.Store, worker.install, binding, message.Chat+":"+message.ID, channelcore.DefaultInboundDedupTTL); derr == nil && !claimed {
		return
	}
	agent, err := store.Get[model.Agent](worker.ctx, a.Store.DB, "SELECT data FROM agents WHERE id=?", route.AgentID)
	if err != nil || agent.Archived {
		return
	}
	selection, err := a.personalSelection(worker.ctx, route, agent.Profile)
	if err != nil {
		slog.Warn("personal channel model unavailable", "plugin", worker.install, "agent", agent.ID, "error", err)
		return
	}
	resolved := config.resolveRoute(route)
	thread, conversation := message.Thread, message.Thread
	switch {
	case thread != "":
	case message.Kind == "dm":
		conversation = "dm"
	case resolved.ReplyMode == model.PersonalChannelReplyThread:
		thread, conversation = message.ID, message.ID
	default:
		conversation = "chat"
	}
	rawBody := body
	if body == "" {
		body = "请根据引用或当前上下文回答；意图不明确时请询问。"
	}
	includeThreadMedia := false
	if message.Thread != "" && message.Thread != message.ID {
		var seenThread bool
		if err := a.Store.DB.QueryRowContext(worker.ctx,
			"SELECT EXISTS(SELECT 1 FROM personal_channel_turns WHERE binding=? AND chat=? AND conversation=?)",
			binding, message.Chat, message.Thread).Scan(&seenThread); err == nil && !seenThread {
			includeThreadMedia = true
		}
	}
	signature := ""
	if resolved.ReplyMode != model.PersonalChannelReplyLever {
		signature = strings.ReplaceAll(resolved.Signature, "{agent}", agent.Name)
	}
	turn := personalTurn{
		install:      worker.install,
		binding:      binding,
		channelName:  worker.name,
		remoteChat:   message.Chat,
		chatName:     sanitizePersonalChatName(message.ChatName),
		kind:         message.Kind,
		conversation: conversation,
		thread:       thread,
		parent:       message.Parent,
		command:      command,
		signature:    signature,
		prompt:       composePersonalPrompt(worker.builtinLarkx, worker.name, config.Region, message.Kind, thread != "", resolved.ReplyMode, command, resolved.Prompt),
		reaction:     resolved.Reaction,
		rawBody:      rawBody,
		chatMode:     resolved.ChatMode,
		replyMode:    resolved.ReplyMode,
		needsContext: resolved.ContextLimit > 0 || message.Parent != "" || message.Thread != "" || message.HasImages,
	}
	origin := channelInput{binding, message.ID, message.Text}
	run, err := a.sendLocked(worker.ctx, model.SendInput{CommandID: commandID, AgentID: agent.ID, Operation: "main", Text: body, Delivery: "queue", Selection: &selection},
		sendOrigin{channel: &origin, personal: &turn})
	if err != nil {
		slog.Warn("personal channel turn not accepted", "plugin", worker.install, "error", err)
		return
	}
	if resolved.Reaction != "" {
		reaction := resolved.Reaction
		a.wg.Go(func() {
			response := worker.call(worker.ctx, personalRequest{Method: "react", Chat: message.Chat, Message: message.ID, Reaction: reaction})
			status := response.Status
			if status != "ok" && status != "failed" {
				status = "unknown"
			}
			err := a.Store.Write(a.ctx, func(tx *sql.Tx) error {
				_, err := tx.Exec("UPDATE personal_channel_turns SET reaction_status=? WHERE run_id=? AND reaction_status='pending'", status, run.ID)
				return err
			})
			if err != nil && a.ctx.Err() == nil {
				slog.Warn("could not record personal channel reaction", "run", run.ID, "error", err)
			}
		})
	}
	if turn.needsContext {
		contextLimit := resolved.ContextLimit
		mediaDir := filepath.Join(a.personalHome(worker.install, worker.session), "media")
		a.wg.Go(func() {
			response := worker.call(worker.ctx, personalRequest{
				Method:             "context",
				Message:            message.ID,
				Chat:               message.Chat,
				Limit:              contextLimit,
				IncludeThreadMedia: includeThreadMedia,
			})
			extra := ""
			var attachments []personalAttachment
			if response.Status == "ok" {
				if len(response.Text) <= 128<<10 {
					extra = strings.TrimSpace(response.Text)
				}
				attachments = response.Attachments
			}
			a.finishPersonalContext(run, extra, mediaDir, attachments)
		})
	}
}

func prunePersonalMedia(dir string, maxAge time.Duration) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return
	}
	cutoff := time.Now().Add(-maxAge)
	for _, entry := range entries {
		info, err := entry.Info()
		if err != nil || info.IsDir() || !info.ModTime().Before(cutoff) {
			continue
		}
		_ = os.Remove(filepath.Join(dir, entry.Name()))
	}
}

func isPersonalMediaFile(name string) bool {
	return name != "" && name != "." && name != ".." &&
		!strings.ContainsAny(name, `/\:`+"\x00\r\n") &&
		filepath.Base(name) == name && filepath.IsLocal(name)
}

func (a *App) importPersonalAttachments(mediaDir, chatID string, staged []personalAttachment) []model.Attachment {
	if len(staged) == 0 {
		return nil
	}
	root, err := os.OpenRoot(mediaDir)
	if err != nil {
		return nil
	}
	defer func() {
		for _, item := range staged {
			if isPersonalMediaFile(item.Path) {
				_ = root.Remove(item.Path)
			}
		}
		_ = root.Close()
	}()
	var files []model.Attachment
	var total int64
	seen := map[string]bool{}
	for _, item := range staged {
		if len(files) >= MaxAttachments || !isPersonalMediaFile(item.Path) || seen[item.Path] {
			continue
		}
		seen[item.Path] = true
		if linfo, err := root.Lstat(item.Path); err != nil || !linfo.Mode().IsRegular() {
			continue
		}
		src, err := root.Open(item.Path)
		if err != nil {
			continue
		}
		info, statErr := src.Stat()
		if statErr != nil || !info.Mode().IsRegular() || info.Size() <= 0 || info.Size() > maxAttachmentImageBytes || total+info.Size() > MaxTotalImageAttachmentBytes {
			_ = src.Close()
			continue
		}
		name := item.Name
		if name == "" {
			name = item.Path
		}
		file, err := newAttachment(chatID, name)
		if err != nil {
			file, err = newAttachment(chatID, fmt.Sprintf("image-%d%s", len(files)+1, filepath.Ext(item.Path)))
		}
		if err != nil {
			_ = src.Close()
			continue
		}
		file, err = a.writeAttachment(file, io.LimitReader(src, maxAttachmentImageBytes+1))
		_ = src.Close()
		if err != nil {
			continue
		}
		if !isImage(file) || file.Size <= 0 || total+file.Size > MaxTotalImageAttachmentBytes {
			_ = a.removeAttachmentFile(file)
			continue
		}
		total += file.Size
		files = append(files, file)
	}
	return files
}

func (a *App) finishPersonalContext(run model.Run, extra, mediaDir string, staged []personalAttachment) {
	files := a.importPersonalAttachments(mediaDir, run.ChatID, staged)
	cleanupFiles := func() {
		for _, file := range files {
			_ = a.removeAttachmentFile(file)
		}
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.closed {
		cleanupFiles()
		return
	}
	attached := false
	err := a.Store.Write(a.ctx, func(tx *sql.Tx) error {
		attached = false
		if extra != "" || len(files) > 0 {
			current, err := store.Get[model.Run](a.ctx, tx, "SELECT data FROM runs WHERE id=?", run.ID)
			if err != nil && !errors.Is(err, sql.ErrNoRows) {
				return err
			}
			if err == nil && current.Status == "queued" {
				if extra != "" {
					current.ChannelContext = extra
				}
				if len(files) > 0 && len(current.Attachments) == 0 {
					for _, file := range files {
						if err := insertAttachment(a.ctx, tx, file); err != nil {
							return err
						}
					}
					current.Attachments = append(current.Attachments, files...)
					if err := linkRunAttachments(tx, current); err != nil {
						return err
					}
					attached = true
				}
				if err := store.SaveRun(tx, current); err != nil {
					return err
				}
			}
		}
		_, err := tx.Exec("UPDATE personal_channel_turns SET context_ready=1 WHERE run_id=?", run.ID)
		return err
	})
	if err != nil || !attached {
		cleanupFiles()
	}
	if err == nil {
		err = a.advanceQueueLocked(run.SessionID)
	}
	if err != nil {
		slog.Warn("could not prepare personal channel turn", "run", run.ID, "error", err)
	}
}

func (a *App) personalDeliveries(ctx context.Context, worker *personalWorker) {
	changed, unsubscribe := a.Store.Subscribe()
	defer unsubscribe()
	tick := time.NewTicker(5 * time.Second)
	defer tick.Stop()
	for ctx.Err() == nil {
		a.mu.Lock()
		var delivery channelDelivery
		var err error
		retryWait := time.Duration(0)
		if a.personal[worker.install] == worker && worker.state == "online" {
			_, config, lookup := a.personalConfig(ctx, worker.install)
			if lookup == nil {
				binding := personalBinding(worker.install, config)
				delivery, err = a.claimChannelDeliveryLocked(ctx, binding)
				if err == nil && delivery.run.ID == "" && binding != "" {
					retryWait = a.nextChannelDeliveryDelay(ctx, binding)
				}
			}
		}
		a.mu.Unlock()
		if err != nil && ctx.Err() == nil {
			slog.Error("claim personal channel delivery", "error", err)
		}
		if delivery.run.ID != "" {
			a.deliverPersonal(ctx, worker, delivery)
			continue
		}
		if retryWait > 0 && retryWait < 5*time.Second {
			timer := time.NewTimer(retryWait)
			select {
			case <-ctx.Done():
				timer.Stop()
				return
			case <-changed:
				timer.Stop()
			case <-timer.C:
			}
			continue
		}
		select {
		case <-ctx.Done():
			return
		case <-changed:
		case <-tick.C:
		}
	}
}

func (a *App) deliverPersonal(genCtx context.Context, worker *personalWorker, delivery channelDelivery) {
	request := personalRequest{Method: "reply", Message: delivery.messageID, Text: channelReply(delivery)}
	var signature, replyMode string
	err := a.Store.ReadDB().QueryRowContext(genCtx, "SELECT chat,thread,signature,reply_mode FROM personal_channel_turns WHERE run_id=?", delivery.run.ID).Scan(&request.Chat, &request.Thread, &signature, &replyMode)
	status, answer := "failed", ""
	nextAttempts := delivery.attempts
	nextRetryAt := int64(0)
	retry := false
	if err != nil {
		if genCtx.Err() != nil {
			// No handoff was attempted. Leave the retry budget intact for reconnect.
			status = "pending"
		} else if !errors.Is(err, sql.ErrNoRows) {
			slog.Warn("load personal channel delivery", "run", delivery.run.ID, "error", err)
			retry = true
		}
	} else {
		if replyMode == string(model.PersonalChannelReplyPlain) && request.Thread == "" {
			request.NoQuote = true
		}
		if worker.builtinLarkx {
			request.Signature = signature
		} else if signature != "" {
			request.Text += "\n\n—— " + signature
		}
		result := worker.call(genCtx, request)
		switch {
		case result.Status == "ok" && isValidPersonalID(worker.builtinLarkx, result.RemoteID):
			status, answer = "sent", result.RemoteID
		case result.Status == "failed":
			retry = true
		default:
			status = "unknown"
		}
	}
	if retry {
		if delay, ok := channelRetryDelay(delivery.attempts); ok {
			status = "pending"
			nextAttempts++
			nextRetryAt = time.Now().Add(delay).UnixMilli()
		}
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	err = a.Store.Write(ctx, func(tx *sql.Tx) error {
		if answer != "" {
			if _, err := tx.ExecContext(ctx, "UPDATE personal_channel_turns SET answer_id=? WHERE run_id=?", answer, delivery.run.ID); err != nil {
				return err
			}
		}
		return setChannelDeliveryRetry(ctx, tx, delivery.run, delivery.part, status, nextAttempts, nextRetryAt)
	})
	if err != nil {
		slog.Error("save personal channel receipt", "run", delivery.run.ID, "error", err)
	}
}
