import { writeFileSync } from 'node:fs';

export default async function register(pi) {
  const { LEVER_MCP_URL, LEVER_PI_BRIDGE, LEVER_PI_READY } = process.env;
  if (!LEVER_PI_BRIDGE) return;

  const credential = Symbol.for('lever.pi.mcpCredential');
  const LEVER_MCP_TOKEN = process.env.LEVER_MCP_TOKEN ?? globalThis[credential];
  if (LEVER_MCP_TOKEN) {
    globalThis[credential] = LEVER_MCP_TOKEN;
    delete process.env.LEVER_MCP_TOKEN;
  }

  const gatewaysKey = Symbol.for('lever.pi.mcpGateways');
  const rawGateways = process.env.LEVER_PI_MCP_GATEWAYS ?? globalThis[gatewaysKey];
  if (rawGateways) {
    globalThis[gatewaysKey] = rawGateways;
    delete process.env.LEVER_PI_MCP_GATEWAYS;
  }

  let gateways = [];
  if (rawGateways) {
    try {
      const parsed = JSON.parse(rawGateways);
      if (Array.isArray(parsed)) gateways = parsed;
    } catch (err) {
      console.error(`lever-pi: failed to parse MCP gateways: ${err?.message ?? err}`);
    }
  }

  const hasLever = Boolean(LEVER_MCP_URL && LEVER_MCP_TOKEN);
  const hasGateways = Boolean(gateways.length > 0 && LEVER_MCP_TOKEN);
  if (!hasLever && !hasGateways) return;

  if (pi.registerMcpServer) {
    for (const srv of gateways) {
      if (!srv?.id || srv.id === 'lever' || !srv.url) continue;
      pi.registerMcpServer(srv.id, {
        type: 'stdio',
        command: LEVER_PI_BRIDGE,
        args: ['--mcp-stdio'],
        env: { LEVER_MCP_URL: srv.url, LEVER_MCP_TOKEN },
        exposure: 'direct',
      });
    }
    if (hasLever) {
      pi.registerMcpServer('lever', {
        type: 'stdio',
        command: LEVER_PI_BRIDGE,
        args: ['--mcp-stdio'],
        env: { LEVER_MCP_URL, LEVER_MCP_TOKEN },
        exposure: 'direct',
      });
    }
    writeFileSync(LEVER_PI_READY, 'ready', { mode: 0o600 });
    return;
  }

  let nextID = 1;
  const parseResponsePayload = (text, contentType, expectedID) => {
    const ct = (contentType || '').toLowerCase();
    if (ct.includes('text/event-stream')) {
      const blocks = text.split(/\r?\n\r?\n/);
      let lastParsed = null;
      for (const block of blocks) {
        const dataLines = [];
        for (const line of block.split(/\r?\n/)) {
          if (line.startsWith('data:')) {
            dataLines.push(line.slice(5).trimStart());
          }
        }
        if (dataLines.length === 0) continue;
        const raw = dataLines.join('\n').trim();
        if (!raw) continue;
        try {
          const msg = JSON.parse(raw);
          if (msg && (msg.id === expectedID || 'result' in msg || 'error' in msg)) {
            if (msg.id === expectedID) return msg;
            lastParsed = msg;
          }
        } catch {
          // Ignore non-JSON SSE comments/keepalives.
        }
      }
      if (lastParsed) return lastParsed;
      throw new Error('Empty MCP SSE response');
    }
    return JSON.parse(text);
  };

  const rpcCall = async (url, method, params, signal) => {
    const id = nextID++;
    const res = await fetch(url, {
      method: 'POST',
      headers: {
        'Content-Type': 'application/json',
        'Accept': 'application/json, text/event-stream',
        'Authorization': `Bearer ${LEVER_MCP_TOKEN}`,
        'MCP-Protocol-Version': '2025-06-18',
      },
      body: JSON.stringify({ jsonrpc: '2.0', id, method, params: params ?? {} }),
      signal,
    });
    const text = await res.text();
    if (!res.ok) {
      throw new Error(text.trim() || `MCP HTTP ${res.status}`);
    }
    const payload = parseResponsePayload(text, res.headers.get('content-type'), id);
    if (payload?.error) {
      throw new Error(payload.error.message || JSON.stringify(payload.error));
    }
    return payload?.result ?? {};
  };

  const listAllTools = async (url) => {
    const tools = [];
    let cursor = undefined;
    for (let page = 0; page < 50; page++) {
      const params = cursor ? { cursor } : {};
      const result = await rpcCall(url, 'tools/list', params);
      if (Array.isArray(result?.tools)) {
        tools.push(...result.tools);
      }
      if (!result?.nextCursor) break;
      cursor = result.nextCursor;
    }
    return tools;
  };

  const registerTools = (prefix, endpointURL, tools) => {
    for (const tool of tools) {
      pi.registerTool({
        name: `mcp__${prefix}__${tool.name}`,
        label: tool.name,
        description: tool.description,
        parameters: tool.inputSchema,
        async execute(_id, args, signal) {
          const result = await rpcCall(
            endpointURL,
            'tools/call',
            { name: tool.name, arguments: args ?? {} },
            signal,
          );
          if (result.isError) {
            throw new Error((result.content ?? []).map(part => part.text ?? '').join('\n') || 'MCP tool call failed');
          }
          return { content: result.content ?? [], details: result.structuredContent };
        },
      });
    }
  };

  if (hasLever) {
    const tools = await listAllTools(LEVER_MCP_URL);
    registerTools('lever', LEVER_MCP_URL, tools);
  }
  for (const srv of gateways) {
    if (!srv?.id || srv.id === 'lever' || !srv.url) continue;
    try {
      const tools = await listAllTools(srv.url);
      registerTools(srv.id, srv.url, tools);
    } catch (err) {
      console.error(`lever-pi: skipping managed MCP server "${srv.id}": ${err?.message ?? err}`);
    }
  }

  const required = (process.env.LEVER_PI_REQUIRED || '').split(',').filter(Boolean);
  pi.on('session_start', () => {
    const active = pi.getActiveTools();
    if (required.every(name => active.includes(`mcp__lever__${name}`))) {
      writeFileSync(LEVER_PI_READY, 'ready', { mode: 0o600 });
    }
  });
}
