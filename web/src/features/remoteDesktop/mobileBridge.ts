type Bridge = { postMessage: (value: string) => void };
export const native = window as Window & {
  webkit?: { messageHandlers: { desktop: Bridge } };
  LeverDesktop?: Bridge;
  desktopAction?: (action: string, value: unknown) => void;
  desktopReply?: (request: number, result: unknown, error?: string) => void;
};
export function post(payload: object) {
  (native.webkit?.messageHandlers.desktop ?? native.LeverDesktop)?.postMessage(
    JSON.stringify(payload),
  );
}
