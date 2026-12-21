package plugin

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"maps"
	"os"
	"sync"
	"time"

	"github.com/google/uuid"

	"lever/internal/channelcore"
	"lever/internal/device"
	"lever/internal/model"
)

// StdioBotDriver runs external bot-stdio-v1 channel plugins over NDJSON frames.
// Credentials are transmitted strictly over stdin frames, never via argv or env.
type StdioBotDriver struct {
	Directory string
	Command   string
	DataDir   string
}

func (d StdioBotDriver) Verify(ctx context.Context, creds map[string]string) (BotIdentity, error) {
	execPath, err := PackageExecutable(d.Directory, d.Command)
	if err != nil {
		return BotIdentity{}, err
	}
	cmd := device.Command(execPath)
	cmd.Dir = d.Directory
	cmd.Stderr = io.Discard
	cmd.Env = SanitizeEnv(cmd.Env)
	if d.DataDir != "" {
		if err := os.MkdirAll(d.DataDir, 0700); err == nil {
			cmd.Env = append(cmd.Env, "LEVER_CHANNEL_DATA="+d.DataDir)
		}
	}
	proc, err := device.StartFrames(cmd, 512<<10)
	if err != nil {
		return BotIdentity{}, err
	}
	defer proc.Terminate()
	stop := context.AfterFunc(ctx, proc.Terminate)
	defer stop()

	reqID := uuid.NewString()
	if err := proc.Send(stdioBotRequest{
		ID:          reqID,
		Method:      "verify",
		Credentials: creds,
	}); err != nil {
		return BotIdentity{}, err
	}
	vctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	for {
		select {
		case <-vctx.Done():
			return BotIdentity{}, errors.New("channel plugin did not respond to verify")
		case frame, ok := <-proc.Frames:
			if !ok {
				return BotIdentity{}, errors.New("channel plugin exited before verifying credentials")
			}
			var msg stdioBotFrame
			if err := json.Unmarshal(frame, &msg); err != nil {
				continue
			}
			if msg.ID != reqID {
				continue
			}
			if msg.Status != "ok" {
				if msg.Error != "" {
					return BotIdentity{}, errors.New(msg.Error)
				}
				return BotIdentity{}, errors.New("credential verification failed")
			}
			if msg.Bot != nil {
				return *msg.Bot, nil
			}
			return BotIdentity{}, nil
		}
	}
}

func (d StdioBotDriver) NewInstance(creds map[string]string) (BotChannelInstance, error) {
	cloned := make(map[string]string, len(creds))
	maps.Copy(cloned, creds)
	return &stdioBotInstance{
		driver: d,
		creds:  cloned,
	}, nil
}

type stdioBotRequest struct {
	ID          string             `json:"id"`
	Method      string             `json:"method"`
	Credentials map[string]string  `json:"credentials,omitempty"`
	Deliver     *BotDeliverRequest `json:"deliver,omitempty"`
	ChatID      string             `json:"chatId,omitempty"`
	MessageID   string             `json:"messageId,omitempty"`
	Text        string             `json:"text,omitempty"`
	Emoji       string             `json:"emoji,omitempty"`
}

type stdioBotFrame struct {
	ID           string               `json:"id,omitempty"`
	Event        string               `json:"event,omitempty"`
	State        string               `json:"state,omitempty"`
	Status       string               `json:"status,omitempty"` // "ok" | "failed" | "unknown"
	Error        string               `json:"error,omitempty"`
	Retryable    bool                 `json:"retryable,omitempty"`
	RetryAfterMs int64                `json:"retryAfterMs,omitempty"`
	Bot          *BotIdentity         `json:"bot,omitempty"`
	Message      *BotInboundMessage   `json:"message,omitempty"`
	Receipt      *BotDeliverReceipt   `json:"receipt,omitempty"`
	Chats        []model.BotKnownChat `json:"chats,omitempty"`
}

type stdioBotCall struct {
	req   stdioBotRequest
	reply chan stdioBotFrame
}

type stdioBotSession struct {
	ctx       context.Context
	requests  chan stdioBotCall
	cancelReq chan string
}

type stdioBotInstance struct {
	driver StdioBotDriver
	creds  map[string]string

	mu   sync.RWMutex
	sess *stdioBotSession
}

func (i *stdioBotInstance) Listen(ctx context.Context, onState func(state string, identity *BotIdentity), onMessage func(context.Context, BotInboundMessage) error) error {
	execPath, err := PackageExecutable(i.driver.Directory, i.driver.Command)
	if err != nil {
		return channelcore.MarkTerminal("error", err)
	}
	cmd := device.Command(execPath)
	cmd.Dir = i.driver.Directory
	cmd.Stderr = io.Discard
	cmd.Env = SanitizeEnv(cmd.Env)
	if i.driver.DataDir != "" {
		if err := os.MkdirAll(i.driver.DataDir, 0700); err == nil {
			cmd.Env = append(cmd.Env, "LEVER_CHANNEL_DATA="+i.driver.DataDir)
		}
	}
	proc, err := device.StartFrames(cmd, 512<<10)
	if err != nil {
		return err
	}
	genCtx, genCancel := context.WithCancel(ctx)
	stop := context.AfterFunc(genCtx, proc.Terminate)
	sess := &stdioBotSession{
		ctx:       genCtx,
		requests:  make(chan stdioBotCall, 16),
		cancelReq: make(chan string, 64),
	}
	i.mu.Lock()
	i.sess = sess
	i.mu.Unlock()

	var wg sync.WaitGroup
	messages := make(chan BotInboundMessage, 256)
	defer func() {
		stop()
		genCancel()
		i.mu.Lock()
		if i.sess == sess {
			i.sess = nil
		}
		i.mu.Unlock()
		proc.Terminate()
		wg.Wait()
	}()

	wg.Add(1)
	go func() {
		defer wg.Done()
		for {
			select {
			case <-genCtx.Done():
				return
			case msg := <-messages:
				if err := onMessage(genCtx, msg); err != nil && genCtx.Err() == nil {
					slog.Warn("bot-stdio-v1 inbound handler failed", "message", msg.ID, "error", err)
				}
			}
		}
	}()

	if err := proc.Send(stdioBotRequest{
		ID:          uuid.NewString(),
		Method:      "start",
		Credentials: i.creds,
	}); err != nil {
		return err
	}

	pending := map[string]chan stdioBotFrame{}
	for {
		select {
		case <-genCtx.Done():
			return genCtx.Err()
		case id := <-sess.cancelReq:
			delete(pending, id)
		case call := <-sess.requests:
			if len(pending) >= 64 {
				call.reply <- stdioBotFrame{Status: "failed", Error: "plugin overloaded", Retryable: true}
				continue
			}
			if err := proc.Send(call.req); err != nil {
				call.reply <- stdioBotFrame{Status: "failed", Error: err.Error(), Retryable: true}
				return err
			}
			pending[call.req.ID] = call.reply
		case frame, ok := <-proc.Frames:
			if !ok {
				return io.EOF
			}
			var ev stdioBotFrame
			if err := json.Unmarshal(frame, &ev); err != nil {
				return errors.New("invalid bot-stdio-v1 frame")
			}
			if ev.Event == "" && ev.ID != "" {
				if ch := pending[ev.ID]; ch != nil {
					ch <- ev
					delete(pending, ev.ID)
				}
				continue
			}
			switch ev.Event {
			case "state":
				if onState != nil {
					onState(ev.State, ev.Bot)
				}
				switch ev.State {
				case "auth_failed", "conflict", "dependency":
					msg := ev.Error
					if msg == "" {
						msg = ev.State
					}
					return channelcore.MarkTerminal(ev.State, errors.New(msg))
				}
			case "message":
				if ev.Message != nil {
					select {
					case messages <- *ev.Message:
					default:
						slog.Warn("bot-stdio-v1 inbox saturated; dropping message", "message", ev.Message.ID)
					}
				}
			}
		}
	}
}

func (i *stdioBotInstance) rpc(ctx context.Context, req stdioBotRequest) (stdioBotFrame, error) {
	i.mu.RLock()
	sess := i.sess
	i.mu.RUnlock()
	if sess == nil {
		return stdioBotFrame{}, &BotDeliverError{Err: errors.New("channel is offline"), Retryable: true}
	}
	req.ID = uuid.NewString()
	call := stdioBotCall{req: req, reply: make(chan stdioBotFrame, 1)}
	rctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	select {
	case <-rctx.Done():
		return stdioBotFrame{}, &BotDeliverError{Err: rctx.Err(), Retryable: true}
	case <-sess.ctx.Done():
		return stdioBotFrame{}, &BotDeliverError{Err: errors.New("channel disconnected"), Retryable: true}
	case sess.requests <- call:
	}
	select {
	case <-rctx.Done():
		select {
		case sess.cancelReq <- req.ID:
		default:
		}
		return stdioBotFrame{}, &BotDeliverError{Err: ChannelDeliveryUnknown, Unknown: true}
	case <-sess.ctx.Done():
		return stdioBotFrame{}, &BotDeliverError{Err: ChannelDeliveryUnknown, Unknown: true}
	case resp := <-call.reply:
		return resp, nil
	}
}

func (i *stdioBotInstance) Deliver(ctx context.Context, req BotDeliverRequest) (BotDeliverReceipt, error) {
	resp, err := i.rpc(ctx, stdioBotRequest{Method: "deliver", Deliver: &req})
	if err != nil {
		return BotDeliverReceipt{}, err
	}
	switch resp.Status {
	case "ok":
		if resp.Receipt != nil {
			return *resp.Receipt, nil
		}
		return BotDeliverReceipt{}, nil
	case "unknown":
		return BotDeliverReceipt{}, &BotDeliverError{Err: ChannelDeliveryUnknown, Unknown: true}
	default:
		msg := resp.Error
		if msg == "" {
			msg = "delivery failed"
		}
		retryAfter := time.Duration(resp.RetryAfterMs) * time.Millisecond
		if retryAfter < 0 {
			retryAfter = 0
		} else if retryAfter > 5*time.Minute {
			retryAfter = 5 * time.Minute
		}
		return BotDeliverReceipt{}, &BotDeliverError{
			Err:        errors.New(msg),
			Retryable:  resp.Retryable,
			RetryAfter: retryAfter,
		}
	}
}

func (i *stdioBotInstance) EditMessage(ctx context.Context, chatID, messageID, text string) error {
	resp, err := i.rpc(ctx, stdioBotRequest{Method: "edit_message", ChatID: chatID, MessageID: messageID, Text: text})
	if err != nil {
		return err
	}
	if resp.Status != "ok" {
		msg := resp.Error
		if msg == "" {
			msg = "edit message failed"
		}
		retryAfter := time.Duration(resp.RetryAfterMs) * time.Millisecond
		if retryAfter < 0 {
			retryAfter = 0
		} else if retryAfter > 5*time.Minute {
			retryAfter = 5 * time.Minute
		}
		return &BotDeliverError{Err: errors.New(msg), Retryable: resp.Retryable, RetryAfter: retryAfter}
	}
	return nil
}

func (i *stdioBotInstance) AddReaction(ctx context.Context, chatID, messageID, emoji string) error {
	resp, err := i.rpc(ctx, stdioBotRequest{Method: "react", ChatID: chatID, MessageID: messageID, Emoji: emoji})
	if err != nil {
		return err
	}
	if resp.Status != "ok" {
		return errors.New(resp.Error)
	}
	return nil
}

func (i *stdioBotInstance) RemoveReaction(ctx context.Context, chatID, messageID, emoji string) error {
	resp, err := i.rpc(ctx, stdioBotRequest{Method: "unreact", ChatID: chatID, MessageID: messageID, Emoji: emoji})
	if err != nil {
		return err
	}
	if resp.Status != "ok" {
		return errors.New(resp.Error)
	}
	return nil
}

func (i *stdioBotInstance) ListChats(ctx context.Context) ([]model.BotKnownChat, error) {
	resp, err := i.rpc(ctx, stdioBotRequest{Method: "list_chats"})
	if err != nil {
		return nil, err
	}
	if resp.Status != "ok" {
		return nil, errors.New(resp.Error)
	}
	if resp.Chats == nil {
		return []model.BotKnownChat{}, nil
	}
	return resp.Chats, nil
}
