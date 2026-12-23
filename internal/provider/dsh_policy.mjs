export const name = "lever-dsh-permission";
export const inject = ["permissionPresets"];

export function apply(ctx, config) {
  const preset = config?.preset;
  if (!preset || !ctx.permissionPresets.names.includes(preset)) return;

  ctx.on("agent/created", ({ agent }) => {
    const session = agent?.session;
    if (!session || session.header?.parentSession !== undefined) return;
    if (ctx.permissionPresets.current(session) !== preset) {
      ctx.permissionPresets.set(session, preset);
    }
  });
}
