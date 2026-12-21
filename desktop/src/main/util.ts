import { app, shell, type Session } from "electron";
import { randomBytes } from "node:crypto";
import {
  existsSync,
  mkdirSync,
  readFileSync,
  renameSync,
  unlinkSync,
  writeFileSync,
} from "node:fs";
import { homedir } from "node:os";
import { basename, dirname, extname, join } from "node:path";
import { isTrustedOriginURL } from "../shared/validation";

const TRUSTED_PERMISSIONS = new Set([
  "clipboard-sanitized-write",
  "clipboard-read",
  "fullscreen",
]);

const configuredTrustedSessions = new WeakSet<Session>();

export function openExternalSafe(rawUrl: string): void {
  try {
    const parsed = new URL(rawUrl);
    if (
      (parsed.protocol === "http:" || parsed.protocol === "https:") &&
      parsed.hostname &&
      parsed.username === "" &&
      parsed.password === ""
    ) {
      void shell.openExternal(parsed.toString()).catch(() => {});
    }
  } catch {
    // Ignore invalid URLs.
  }
}

export function expandHomePath(targetPath: string): string {
  const trimmed = targetPath.trim();
  if (trimmed === "~") {
    return homedir();
  }
  if (trimmed.startsWith("~/") || trimmed.startsWith("~\\")) {
    return join(homedir(), trimmed.slice(2));
  }
  return trimmed;
}

export function readJsonFile<T>(filePath: string): T | null {
  try {
    return JSON.parse(readFileSync(filePath, "utf8")) as T;
  } catch {
    return null;
  }
}

export function writeJsonFileAtomic(filePath: string, value: unknown): void {
  mkdirSync(dirname(filePath), { recursive: true, mode: 0o700 });
  const suffix = randomBytes(4).toString("hex");
  const tmp = `${filePath}.${process.pid}.${suffix}.tmp`;
  try {
    writeFileSync(tmp, `${JSON.stringify(value, null, 2)}\n`, {
      encoding: "utf8",
      mode: 0o600,
    });
    renameSync(tmp, filePath);
  } catch (err) {
    try {
      unlinkSync(tmp);
    } catch {
      // Ignore cleanup error.
    }
    throw err;
  }
}

export function uniqueDownloadPath(dir: string, suggestedName: string): string {
  const rawName = basename(suggestedName || "download") || "download";
  const ext = extname(rawName);
  const stem = ext ? rawName.slice(0, -ext.length) : rawName;
  let candidate = join(dir, rawName);
  let index = 2;
  while (existsSync(candidate) && index < 10_000) {
    candidate = join(dir, `${stem} (${index})${ext}`);
    index += 1;
  }
  return candidate;
}

export function installTrustedSessionGuards(
  sess: Session,
  trustedOrigin: string | (() => string),
): void {
  if (configuredTrustedSessions.has(sess)) return;
  configuredTrustedSessions.add(sess);

  const resolveOrigin =
    typeof trustedOrigin === "function" ? trustedOrigin : () => trustedOrigin;

  sess.setPermissionRequestHandler((wc, permission, callback, details) => {
    const originUrl = details?.requestingUrl || wc.getURL();
    callback(
      TRUSTED_PERMISSIONS.has(permission) &&
        isTrustedOriginURL(originUrl, resolveOrigin()),
    );
  });

  sess.setPermissionCheckHandler((wc, permission, requestingOrigin) => {
    const originUrl = requestingOrigin || wc?.getURL() || "";
    return (
      TRUSTED_PERMISSIONS.has(permission) &&
      isTrustedOriginURL(originUrl, resolveOrigin())
    );
  });

  sess.on("will-download", (_event, item, wc) => {
    const sourceUrl = wc?.getURL() || item.getURL();
    if (!isTrustedOriginURL(sourceUrl, resolveOrigin())) {
      item.cancel();
      return;
    }
    try {
      const downloadsDir = app.getPath("downloads");
      mkdirSync(downloadsDir, { recursive: true });
      item.setSavePath(uniqueDownloadPath(downloadsDir, item.getFilename()));
    } catch {
      // Fall back to Electron's default save dialog if Downloads is inaccessible.
    }
  });
}
