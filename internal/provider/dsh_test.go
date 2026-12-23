package provider

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	acp "github.com/coder/acp-go-sdk"
	"go.yaml.in/yaml/v3"

	"lever/internal/model"
)

func TestDSHFallbackPatchAlignsCustomDefaultModel(t *testing.T) {
	probe := &dshConfigProbe{
		hasBridge:        true,
		hasACPAppStartup: true,
		bridge: map[string]yaml.Node{
			"provider":            {Kind: yaml.ScalarNode, Tag: "!!str", Value: "deepseek-official"},
			"model":               {Kind: yaml.ScalarNode, Tag: "!!str", Value: "deepseek-v4-flash"},
			"sessionListPageSize": {Kind: yaml.ScalarNode, Tag: "!!int", Value: "17"},
		},
	}
	probe.defaults.Provider = "arkcli-agent-plan"
	probe.defaults.Model = "doubao-seed-evolving"

	row := dshFallbackPatchRow(probe)
	if row == nil || row["id"] != "acp" {
		t.Fatalf("expected acp fallback row, got %#v", row)
	}
	cfg, ok := row["config"].(map[string]yaml.Node)
	if !ok {
		t.Fatalf("expected yaml node map, got %T", row["config"])
	}
	if cfg["provider"].Value != "arkcli-agent-plan" || cfg["model"].Value != "doubao-seed-evolving" || cfg["sessionListPageSize"].Value != "17" {
		t.Fatalf("unexpected fallback config: %+v", cfg)
	}
	// Original probe map must not be mutated.
	if probe.bridge["provider"].Value != "deepseek-official" || probe.bridge["model"].Value != "deepseek-v4-flash" {
		t.Fatalf("probe bridge mutated: %+v", probe.bridge)
	}

	// Already aligned routes need no fallback patch.
	probe.defaults.Provider = "deepseek-official"
	probe.defaults.Model = "deepseek-v4-flash"
	if got := dshFallbackPatchRow(probe); got != nil {
		t.Fatalf("expected nil fallback row for aligned route, got %#v", got)
	}
}

func TestWriteDSHBridgePatchIncludesBridgeAndOptionalPermission(t *testing.T) {
	probe := &dshConfigProbe{
		hasBridge:        true,
		hasACPAppStartup: true,
		bridge: map[string]yaml.Node{
			"provider":            {Kind: yaml.ScalarNode, Tag: "!!str", Value: "deepseek-official"},
			"model":               {Kind: yaml.ScalarNode, Tag: "!!str", Value: "deepseek-v4-flash"},
			"sessionListPageSize": {Kind: yaml.ScalarNode, Tag: "!!int", Value: "25"},
		},
	}
	probe.defaults.Provider = "arkcli-agent-plan"
	probe.defaults.Model = "doubao-seed-evolving"

	patchPath, cleanup, err := writeDSHBridgePatch(dshBridgeConfig(probe), dshPreset(dshWorkspaceWrite))
	if err != nil {
		t.Fatalf("writeDSHBridgePatch failed: %v", err)
	}
	dir := filepath.Dir(patchPath)
	raw, err := os.ReadFile(patchPath)
	if err != nil {
		cleanup()
		t.Fatalf("read patch: %v", err)
	}
	var rows []struct {
		ID       string `yaml:"id"`
		Disabled bool   `yaml:"disabled"`
		Insert   []struct {
			ID     string         `yaml:"id"`
			Name   string         `yaml:"name"`
			Inject []string       `yaml:"inject"`
			Config map[string]any `yaml:"config"`
		} `yaml:"insert"`
	}
	if err := yaml.Unmarshal(raw, &rows); err != nil {
		cleanup()
		t.Fatalf("unmarshal patch: %v\n%s", err, raw)
	}
	if len(rows) != 2 || rows[0].ID != "acp" || !rows[0].Disabled || len(rows[1].Insert) != 2 {
		cleanup()
		t.Fatalf("unexpected patch rows: %+v", rows)
	}
	bridgeRow := rows[1].Insert[0]
	if bridgeRow.ID != "lever-dsh-acp" || !strings.HasPrefix(bridgeRow.Name, "file://") || !slices.Equal(bridgeRow.Inject, []string{"acpAppStartup"}) {
		cleanup()
		t.Fatalf("unexpected bridge row: %+v", bridgeRow)
	}
	if bridgeRow.Config["provider"] != "arkcli-agent-plan" || bridgeRow.Config["model"] != "doubao-seed-evolving" || bridgeRow.Config["sessionListPageSize"] != 25 {
		cleanup()
		t.Fatalf("unexpected bridge config: %+v", bridgeRow.Config)
	}
	if _, err := os.Stat(filepath.Join(dir, "bridge.mjs")); err != nil {
		cleanup()
		t.Fatalf("missing bridge.mjs: %v", err)
	}
	permRow := rows[1].Insert[1]
	if permRow.ID != "lever-dsh-permission" || permRow.Config["preset"] != dshWorkspaceWrite {
		cleanup()
		t.Fatalf("unexpected permission row: %+v", permRow)
	}
	cleanup()
	if _, err := os.Stat(dir); !os.IsNotExist(err) {
		t.Fatalf("expected temp dir to be removed, stat err=%v", err)
	}
}

func TestACPStateCatalogParsesPerModelMetaAndFiltersEmptyEffort(t *testing.T) {
	modelCat := acp.SessionConfigOptionCategoryModel
	thoughtCat := acp.SessionConfigOptionCategoryThoughtLevel
	state := acpState{
		ConfigOptions: []acp.SessionConfigOption{
			{
				Select: &acp.SessionConfigOptionSelect{
					Id:           "model",
					Category:     &modelCat,
					CurrentValue: `["arkcli-agent-plan","doubao-seed-evolving"]`,
					Options: acp.SessionConfigSelectOptions{
						Grouped: &acp.SessionConfigSelectOptionsGrouped{
							{
								Group: "deepseek-official",
								Name:  "DeepSeek",
								Options: []acp.SessionConfigSelectOption{
									{
										Value: `["deepseek-official","deepseek-flash"]`,
										Name:  "DeepSeek-V4.1-Flash",
										Meta: map[string]any{
											"images":        true,
											"contextWindow": float64(1048576),
											"efforts":       []any{"off", "low", "high", "max"},
											"defaultEffort": "high",
										},
									},
									{
										Value: `["deepseek-official","deepseek-v4-pro"]`,
										Name:  "DeepSeek-V4-Pro",
										Meta: map[string]any{
											"images":        false,
											"contextWindow": float64(1048576),
											"efforts":       []any{"off", "low", "high", "max"},
											"defaultEffort": "high",
										},
									},
								},
							},
							{
								Group: "arkcli-agent-plan",
								Name:  "Ark Agent Plan",
								Options: []acp.SessionConfigSelectOption{
									{
										Value: `["arkcli-agent-plan","doubao-seed-evolving"]`,
										Name:  "doubao-seed-evolving",
										Meta: map[string]any{
											"images":        true,
											"contextWindow": float64(1048576),
											"efforts":       []any{"low", "high", "max"},
											"defaultEffort": "",
										},
									},
									{
										Value: `["arkcli-agent-plan","plain-model"]`,
										Name:  "Plain",
										Meta: map[string]any{
											"images":        false,
											"efforts":       []any{},
											"defaultEffort": "",
										},
									},
								},
							},
						},
					},
				},
			},
			{
				Select: &acp.SessionConfigOptionSelect{
					Id:           "reasoning_effort",
					Category:     &thoughtCat,
					CurrentValue: "max",
					Options: acp.SessionConfigSelectOptions{
						Ungrouped: &acp.SessionConfigSelectOptionsUngrouped{
							{Value: "", Name: "Provider default"},
							{Value: "low", Name: "Low"},
							{Value: "high", Name: "High"},
							{Value: "max", Name: "Max"},
						},
					},
				},
			},
		},
	}

	catalog := state.catalog()
	addDSHFlashAlias(&catalog)

	byID := map[string]model.ModelInfo{}
	for _, m := range catalog.Models {
		byID[m.ID] = m
	}

	doubao := byID[`["arkcli-agent-plan","doubao-seed-evolving"]`]
	if !doubao.Default || doubao.Images == nil || !*doubao.Images || !slices.Equal(doubao.Efforts, []string{"low", "high", "max"}) || doubao.DefaultEffort != "max" {
		t.Fatalf("unexpected doubao model: %+v", doubao)
	}
	pro := byID[`["deepseek-official","deepseek-v4-pro"]`]
	if pro.Default || pro.Images == nil || *pro.Images || !slices.Equal(pro.Efforts, []string{"off", "low", "high", "max"}) || pro.DefaultEffort != "high" {
		t.Fatalf("unexpected pro model: %+v", pro)
	}
	plain := byID[`["arkcli-agent-plan","plain-model"]`]
	if plain.Images == nil || *plain.Images || len(plain.Efforts) != 0 || plain.DefaultEffort != "" {
		t.Fatalf("unexpected plain model: %+v", plain)
	}
	legacy := byID[dshLegacyFlashModel]
	if legacy.Default || legacy.Images == nil || !*legacy.Images || !slices.Equal(legacy.Efforts, []string{"off", "low", "high", "max"}) {
		t.Fatalf("unexpected legacy flash alias: %+v", legacy)
	}
	if w := state.activeModelContextWindow(); w != 1048576 {
		t.Fatalf("activeModelContextWindow() = %d, want 1048576", w)
	}
	if img := state.activeModelImages(); img == nil || !*img {
		t.Fatalf("activeModelImages() = %v, want true", img)
	}
}

func TestDSHBridgeProtocolStreamingSteeringAndPerModelImages(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node not available in PATH")
	}
	bridgePath, err := filepath.Abs("dsh_bridge.mjs")
	if err != nil {
		t.Fatalf("abs path: %v", err)
	}

	harness := `
import { PassThrough } from "node:stream";
import { pathToFileURL } from "node:url";

const bridgeMod = await import(pathToFileURL(process.argv[1]).href);

// Redirect process.stdin/stdout by monkey-patching listeners on stdin and stdout.write
const stdinPipe = new PassThrough();
const outLines = [];
const origWrite = process.stdout.write.bind(process.stdout);
let lineBuf = "";
const waiters = new Map();
const notifications = [];

function recordOut(chunk) {
  lineBuf += typeof chunk === "string" ? chunk : chunk.toString("utf8");
  for (;;) {
    const idx = lineBuf.indexOf("\n");
    if (idx < 0) break;
    const line = lineBuf.slice(0, idx).trim();
    lineBuf = lineBuf.slice(idx + 1);
    if (!line) continue;
    const msg = JSON.parse(line);
    outLines.push(msg);
    if (msg.id !== undefined && msg.method === undefined) {
      const w = waiters.get(msg.id);
      if (w) {
        waiters.delete(msg.id);
        w(msg);
      }
    } else if (msg.method === "session/update") {
      notifications.push(msg.params.update);
    }
  }
  return true;
}

Object.defineProperty(process, "stdin", { value: stdinPipe, configurable: true });
process.stdout.write = recordOut;

const listeners = new Map();
function emit(ev, ...args) {
  for (const fn of listeners.get(ev) ?? []) fn(...args);
}

const savedImages = [];
const steeredMessages = [];
let activeAgent;
let releaseTurn;

const models = {
  "deepseek-official": [
    { id: "deepseek-flash", name: "DeepSeek-V4.1-Flash", inputModalities: ["text", "image"], context: { contextWindow: 1048576 }, reasoning: { efforts: [{ id: "low", name: "Low" }, { id: "high", name: "High" }], defaultEffort: "high" } },
    { id: "deepseek-v4-pro", name: "DeepSeek-V4-Pro", inputModalities: ["text"], context: { contextWindow: 1048576 }, reasoning: { efforts: [{ id: "high", name: "High" }], defaultEffort: "high" } },
  ],
  "arkcli-agent-plan": [
    { id: "doubao-seed-evolving", name: "doubao-seed-evolving", inputModalities: ["text", "image"], context: { contextWindow: 1048576 }, reasoning: { efforts: [{ id: "low", name: "Low" }, { id: "high", name: "High" }, { id: "max", name: "Max" }] } },
  ],
};

const llm = {
  listProviders: () => [
    { id: "deepseek-official", name: "DeepSeek" },
    { id: "arkcli-agent-plan", name: "Ark Agent Plan" },
  ],
  listModels: async (pid) => models[pid] ?? [],
  resolveModelInfo: async (pid, mid) => {
    const found = (models[pid] ?? []).find((m) => m.id === mid);
    if (!found) throw new Error("unknown model " + pid + "/" + mid);
    return found;
  },
  resolveCallConfig: async (sel) => {
    await llm.resolveModelInfo(sel.provider, sel.model);
    return sel;
  },
};

const sessions = {
  map: new Map(),
  get: (id) => sessions.map.get(id),
  flush: async () => {},
};

const agents = {
  map: new Map(),
  get: (id) => agents.map.get(id),
  create: async ({ sessionId, meta, setup }) => {
    const session = {
      id: sessionId,
      seq: 0,
      header: { id: sessionId, cwd: meta.cwd },
      requestContext: () => ({ contextWindow: 1048576 }),
      requestHeader: () => undefined,
    };
    sessions.map.set(sessionId, session);
    let idleResolve = () => {};
    let idlePromise = Promise.resolve();
    const agent = {
      id: "agent-" + sessionId,
      session,
      status: "idle",
      whenIdle: () => idlePromise,
      followup: (message) => {
        agent.status = "running";
        idlePromise = new Promise((res) => { idleResolve = res; });
        const turn = 1;
        emit("agent/inbox/claimed", { agent, message, turn });
        emit("session/event", session, { type: "turn/start", data: { turn } });
        // Attempt 1: stream then abandon (retry)
        emit("agent/assistant-stream", { agent, frame: { type: "start", attemptId: "a1", turn, step: 1 } });
        emit("agent/assistant-stream", { agent, frame: { type: "end", attemptId: "a1", outcome: { kind: "abandoned" } } });
        // Attempt 2: real-time reasoning + text deltas, then commit with a tiny trailing suffix
        emit("agent/assistant-stream", { agent, frame: { type: "start", attemptId: "a2", turn, step: 1 } });
        emit("agent/assistant-stream", { agent, frame: { type: "chunk", attemptId: "a2", chunk: { type: "reasoning-delta", index: 0, text: "Think " } } });
        emit("agent/assistant-stream", { agent, frame: { type: "chunk", attemptId: "a2", chunk: { type: "reasoning-delta", index: 0, text: "live" } } });
        emit("agent/assistant-stream", { agent, frame: { type: "chunk", attemptId: "a2", chunk: { type: "text-delta", index: 1, text: "Hello " } } });
        emit("agent/assistant-stream", { agent, frame: { type: "chunk", attemptId: "a2", chunk: { type: "text-delta", index: 1, text: "world" } } });
        releaseTurn = () => {
          session.seq++;
          emit("session/event", session, {
            type: "assistant/message",
            data: {
              turn,
              step: 1,
              usage: { totalTokens: 42 },
              message: {
                id: "committed-msg-1",
                content: [
                  { type: "reasoning", text: "Think live" },
                  { type: "text", text: "Hello world!" },
                ],
              },
            },
          });
          emit("agent/assistant-stream", { agent, frame: { type: "end", attemptId: "a2", outcome: { kind: "committed" } } });
          emit("session/event", session, { type: "turn/end", data: { turn, reason: { kind: "completed" } } });
          agent.status = "idle";
          emit("agent/status", { agent, status: "idle" });
          idleResolve();
        };
      },
      steer: (message) => {
        steeredMessages.push(message);
      },
      cancel: () => {},
    };
    activeAgent = agent;
    agents.map.set(agent.id, agent);
    await setup({ plugin: async () => {} }, agent);
    return { agent, dispose: async () => { agents.map.delete(agent.id); sessions.map.delete(sessionId); } };
  },
};

const services = {
  agents,
  llm,
  sessions,
  sessionPersistence: { list: async () => [], stat: async () => undefined },
  attachments: {
    imageLimits: { mediaTypes: ["image/png", "image/jpeg", "image/webp", "image/gif"] },
    saveImages: async (imgs) => {
      savedImages.push(...imgs);
      return imgs.map((_, i) => ({ id: "img-" + i }));
    },
  },
  tokenMeter: { measure: () => ({ totalTokens: 123 }) },
  agentDefaultModel: { currentSelection: () => ({ provider: "arkcli-agent-plan", model: "doubao-seed-evolving", reasoningEffort: "max" }) },
  loader: {
    await: async () => {},
    import: async (name) => {
      switch (name) {
        case "@deepseek-ai/dsh-brand": return { brandString: (s) => s };
        case "@deepseek-ai/dsh-llm": return { ReasoningEffortId: (s) => s, createUserMessage: ({ content, source }) => ({ id: "u-" + Math.random(), content, source }), errorChain: (e) => e?.message ?? String(e) };
        case "@deepseek-ai/dsh-agent": return { installModelSelection: () => {} };
        case "@deepseek-ai/dsh-attachment": return { isImageAdmissionError: () => false };
        case "@deepseek-ai/dsh-mcp-client": return { Config: (c) => c };
        default: throw new Error("unexpected import: " + name);
      }
    },
  },
};

const ctx = {
  ...services,
  get: (k) => services[k],
  on: (ev, fn) => {
    if (!listeners.has(ev)) listeners.set(ev, []);
    listeners.get(ev).push(fn);
  },
  effect: () => {},
  logger: { warn: () => {} },
};

bridgeMod.apply(ctx, { provider: "deepseek-official", model: "deepseek-v4-flash" });

let nextId = 1;
function call(method, params) {
  const id = nextId++;
  const p = new Promise((res) => waiters.set(id, res));
  stdinPipe.write(JSON.stringify({ jsonrpc: "2.0", id, method, params }) + "\n");
  return p;
}

const init = await call("initialize", { protocolVersion: 1 });
const created = await call("session/new", { cwd: "/tmp", mcpServers: [] });
const sid = created.result.sessionId;
const idleSteer = await call("_session/steering", { sessionId: sid, prompt: [{ type: "text", text: "too early" }] });

// Start prompt with an image on multimodal doubao-seed-evolving
const png = "iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAQAAAC1HAwCAAAAC0lEQVR42mP8/x8AAwMCAO+jRZkAAAAASUVORK5CYII=";
const promptPromise = call("session/prompt", {
  sessionId: sid,
  prompt: [{ type: "text", text: "describe" }, { type: "image", mimeType: "image/png", data: png }],
});
await new Promise((r) => setTimeout(r, 20));

// Steer while active turn is running!
const liveSteer = await call("_session/steering", {
  sessionId: sid,
  prompt: [{ type: "text", text: "focus on tests" }],
  _meta: { steering: { idleBehavior: "promptRequired" } },
});

releaseTurn();
const promptDone = await promptPromise;

// After turn ends, steer must return promptRequired again
const postSteer = await call("_session/steering", {
  sessionId: sid,
  prompt: [{ type: "text", text: "too late" }],
});

// Switch to text-only deepseek-v4-pro and reject image prompt
await call("session/set_config_option", {
  sessionId: sid,
  configId: "model",
  value: "[\"deepseek-official\",\"deepseek-v4-pro\"]",
});
const proImgErr = await call("session/prompt", {
  sessionId: sid,
  prompt: [{ type: "image", mimeType: "image/png", data: png }],
});

await call("session/close", { sessionId: sid });

origWrite(JSON.stringify({
  init: init.result,
  idleSteer: idleSteer.result,
  liveSteer: liveSteer.result,
  postSteer: postSteer.result,
  promptDone: promptDone.result,
  proImgErr: proImgErr.error,
  savedImagesCount: savedImages.length,
  steeredCount: steeredMessages.length,
  steeredText: steeredMessages[0]?.content?.[0]?.text,
  notifications,
}));
`
	cmd := exec.Command(node, "--input-type=module", "-e", harness, bridgePath)
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		t.Fatalf("node harness failed: %v\nstderr:\n%s\nstdout:\n%s", err, stderr.String(), stdout.String())
	}

	var got struct {
		Init struct {
			AgentCapabilities struct {
				PromptCapabilities struct {
					Image bool `json:"image"`
				} `json:"promptCapabilities"`
			} `json:"agentCapabilities"`
			Meta map[string]any `json:"_meta"`
		} `json:"init"`
		IdleSteer        struct{ Outcome string } `json:"idleSteer"`
		LiveSteer        struct{ Outcome string } `json:"liveSteer"`
		PostSteer        struct{ Outcome string } `json:"postSteer"`
		PromptDone       struct{ StopReason string } `json:"promptDone"`
		ProImgErr        struct {
			Code    int    `json:"code"`
			Message string `json:"message"`
		} `json:"proImgErr"`
		SavedImagesCount int              `json:"savedImagesCount"`
		SteeredCount     int              `json:"steeredCount"`
		SteeredText      string           `json:"steeredText"`
		Notifications    []map[string]any `json:"notifications"`
	}
	if err := json.Unmarshal(stdout.Bytes(), &got); err != nil {
		t.Fatalf("unmarshal harness output: %v\n%s", err, stdout.String())
	}

	if !got.Init.AgentCapabilities.PromptCapabilities.Image {
		t.Fatalf("expected promptCapabilities.image=true, got %+v", got.Init)
	}
	steering := obj(got.Init.Meta["steering"])
	if steering["supported"] != true {
		t.Fatalf("expected _meta.steering.supported=true, got %+v", got.Init.Meta)
	}
	if got.IdleSteer.Outcome != "promptRequired" {
		t.Fatalf("idle steer outcome = %q, want promptRequired", got.IdleSteer.Outcome)
	}
	if got.LiveSteer.Outcome != "injected" || got.SteeredCount != 1 || got.SteeredText != "focus on tests" {
		t.Fatalf("live steer mismatch: %+v steeredCount=%d text=%q", got.LiveSteer, got.SteeredCount, got.SteeredText)
	}
	if got.PostSteer.Outcome != "promptRequired" {
		t.Fatalf("post-turn steer outcome = %q, want promptRequired", got.PostSteer.Outcome)
	}
	if got.PromptDone.StopReason != "end_turn" || got.SavedImagesCount != 1 {
		t.Fatalf("unexpected prompt outcome: %+v savedImages=%d", got.PromptDone, got.SavedImagesCount)
	}
	if got.ProImgErr.Code != -32602 || !strings.Contains(got.ProImgErr.Message, "does not declare image input") {
		t.Fatalf("expected text-only model image rejection, got %+v", got.ProImgErr)
	}

	// Verify live streaming chunks arrived in order and committed assistant/message
	// deduplicated already-sent prefixes while preserving the trailing "!" and usage.
	var thoughts, texts strings.Builder
	var messageIDs []string
	var sawUsage bool
	for _, n := range got.Notifications {
		switch n["sessionUpdate"] {
		case "agent_thought_chunk":
			thoughts.WriteString(str(obj(n["content"])["text"]))
			messageIDs = append(messageIDs, str(n["messageId"]))
		case "agent_message_chunk":
			texts.WriteString(str(obj(n["content"])["text"]))
			messageIDs = append(messageIDs, str(n["messageId"]))
		case "usage_update":
			sawUsage = true
		}
	}
	if thoughts.String() != "Think live" {
		t.Fatalf("streamed thoughts = %q, want %q", thoughts.String(), "Think live")
	}
	if texts.String() != "Hello world!" {
		t.Fatalf("streamed texts = %q, want %q", texts.String(), "Hello world!")
	}
	if !sawUsage {
		t.Fatalf("expected usage_update notification, got %+v", got.Notifications)
	}
	for _, id := range messageIDs {
		if id != "a2" {
			t.Fatalf("expected consistent attempt messageId \"a2\", got %v", messageIDs)
		}
	}
}

func TestDSHBridgeLiveDiscoverIfInstalled(t *testing.T) {
	if os.Getenv("LEVER_TEST_LIVE_DSH") == "" {
		t.Skip("set LEVER_TEST_LIVE_DSH=1 to probe local dsh")
	}
	cfg := model.Provider{
		ID:       "dsh",
		Name:     "DeepSeek Harness",
		Type:     "acp",
		PluginID: "lever.dsh",
		Command:  "dsh",
		Args:     []string{"--profile", "acp"},
	}
	cwd, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	catalog, err := Discover(context.Background(), cfg, cwd)
	if err != nil {
		t.Fatalf("Discover(dsh) failed: %v", err)
	}
	if !catalog.Capabilities.Steering {
		t.Fatalf("expected Steering=true, got %+v", catalog.Capabilities)
	}
	if !catalog.Capabilities.Images {
		t.Fatalf("expected Images=true, got %+v", catalog.Capabilities)
	}
	if len(catalog.Models) == 0 {
		t.Fatalf("expected models from local dsh, got empty")
	}
	var sawTrue, sawFalse bool
	for _, m := range catalog.Models {
		if m.Images != nil && *m.Images {
			sawTrue = true
		}
		if m.Images != nil && !*m.Images {
			sawFalse = true
		}
		for _, e := range m.Efforts {
			if e == "" {
				t.Fatalf("model %s has empty effort entry: %+v", m.ID, m.Efforts)
			}
		}
	}
	if !sawTrue {
		t.Fatalf("expected at least one multimodal model with Images=true: %+v", catalog.Models)
	}
	t.Logf("Discovered %d models (multimodal=%v textOnly=%v steering=%v images=%v)", len(catalog.Models), sawTrue, sawFalse, catalog.Capabilities.Steering, catalog.Capabilities.Images)
}
