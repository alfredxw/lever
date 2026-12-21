import { readFileSync, unlinkSync, writeFileSync } from 'node:fs';

export default async function register(pi) {
  const { LEVER_MCP_URL, LEVER_PI_BRIDGE, LEVER_PI_READY } = process.env;
  if (!LEVER_PI_BRIDGE) return;

  const credential = Symbol.for('lever.pi.mcpCredential');
  let LEVER_MCP_TOKEN = globalThis[credential];
  const tokenFile = process.env.LEVER_MCP_TOKEN_FILE;
  if (tokenFile) {
    delete process.env.LEVER_MCP_TOKEN_FILE;
    try {
      const raw = readFileSync(tokenFile, 'utf8').trim();
      if (raw) LEVER_MCP_TOKEN = raw;
    } catch (err) {
      console.error(`lever-pi: failed to read MCP token file: ${err?.message ?? err}`);
    } finally {
      try {
        unlinkSync(tokenFile);
      } catch {
        // Already removed or inaccessible.
      }
    }
  }
  if (!LEVER_MCP_TOKEN && process.env.LEVER_MCP_TOKEN) {
    LEVER_MCP_TOKEN = process.env.LEVER_MCP_TOKEN;
  }
  if (LEVER_MCP_TOKEN) {
    globalThis[credential] = LEVER_MCP_TOKEN;
  }
  delete process.env.LEVER_MCP_TOKEN;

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

  const current = '2026-07-28';
  const legacy = '2025-06-18';
  const meta = {
    'io.modelcontextprotocol/protocolVersion': current,
    'io.modelcontextprotocol/clientInfo': { name: 'lever-pi', version: '1' },
    'io.modelcontextprotocol/clientCapabilities': {},
  };

  // The stateless gateway validates annotated tool arguments against HTTP headers.
  const addParamHeaders = (headers, schema, args) => {
    for (const [key, prop] of Object.entries(schema?.properties ?? {})) {
      if (!Object.hasOwn(args, key) || args[key] == null) continue;
      const value = args[key];
      if (typeof value === 'object') {
        addParamHeaders(headers, prop, value);
        continue;
      }
      const name = prop?.['x-mcp-header'];
      if (!name) continue;
      const text = String(value);
      headers[`Mcp-Param-${name}`] = /[^ -~]|^ | $|^=\?base64\?.*\?=$/.test(text)
        ? `=?base64?${Buffer.from(text).toString('base64')}?=` : text;
    }
  };

  const rpcCall = async ({ url, version }, method, params, signal, schema) => {
    const id = nextID++;
    const headers = {
      'Content-Type': 'application/json',
      'Accept': 'application/json, text/event-stream',
      'Authorization': `Bearer ${LEVER_MCP_TOKEN}`,
      'MCP-Protocol-Version': version,
    };
    if (version === current) {
      headers['Mcp-Method'] = method;
      params = { ...params, _meta: meta };
      if (method === 'tools/call') {
        headers['Mcp-Name'] = params.name;
        addParamHeaders(headers, schema, params.arguments);
      }
    }
    const res = await fetch(url, {
      method: 'POST', headers,
      body: JSON.stringify({ jsonrpc: '2.0', id, method, params }),
      signal,
    });
    const text = await res.text();
    // Only discovery may fall back. Never replay a tool call.
    const discoveryError = method === 'server/discover' && res.status === 400;
    if (discoveryError && /^Bad Request: Unsupported protocol version/i.test(text)) {
      return { supportedVersions: text.match(/\d{4}-\d{2}-\d{2}/g) ?? [legacy] };
    }
    const contentType = res.headers.get('content-type');
    if (!res.ok && !(discoveryError && contentType?.includes('application/json'))) {
      throw new Error(text.trim() || `MCP HTTP ${res.status}`);
    }
    const payload = parseResponsePayload(text, contentType, id);
    if (payload?.error) {
      if (method === 'server/discover' && [-32601, -32022].includes(payload.error.code)) {
        return { supportedVersions: payload.error.data?.supported ?? [legacy] };
      }
      throw new Error(payload.error.message || JSON.stringify(payload.error));
    }
    if (!res.ok) throw new Error(`MCP HTTP ${res.status}`);
    return payload?.result ?? {};
  };

  const registerTools = async (prefix, url) => {
    const endpoint = { url, version: current };
    const { supportedVersions } = await rpcCall(endpoint, 'server/discover', {});
    const versions = Array.isArray(supportedVersions) ? supportedVersions : [];
    endpoint.version = [current, '2025-11-25', legacy].find(v => versions.includes(v));
    if (!endpoint.version) throw new Error('No compatible MCP protocol version');

    const tools = [];
    let cursor = undefined;
    for (let page = 0; page < 50; page++) {
      const params = cursor ? { cursor } : {};
      const result = await rpcCall(endpoint, 'tools/list', params);
      if (Array.isArray(result?.tools)) {
        tools.push(...result.tools);
      }
      if (!result?.nextCursor) break;
      cursor = result.nextCursor;
    }

    for (const tool of tools) {
      pi.registerTool({
        name: `mcp__${prefix}__${tool.name}`,
        label: tool.name,
        description: tool.description,
        parameters: tool.inputSchema,
        async execute(_id, args, signal) {
          const result = await rpcCall(
            endpoint,
            'tools/call',
            { name: tool.name, arguments: args ?? {} },
            signal,
            tool.inputSchema,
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
    await registerTools('lever', LEVER_MCP_URL);
  }
  for (const srv of gateways) {
    if (!srv?.id || srv.id === 'lever' || !srv.url) continue;
    try {
      await registerTools(srv.id, srv.url);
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
