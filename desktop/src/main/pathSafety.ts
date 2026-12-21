import { realpathSync, statSync } from "node:fs";
import { realpath, stat } from "node:fs/promises";
import { homedir } from "node:os";
import { join } from "node:path";

const URI_SCHEME_RE = /^[a-zA-Z][a-zA-Z0-9+.-]+:/;
const WIN_DRIVE_ABS_RE = /^[a-zA-Z]:[\\/]/;
const SINGLE_LETTER_COLON_RE = /^[a-zA-Z]:/;

export function isUncOrDevicePath(targetPath: string): boolean {
  return (
    targetPath.startsWith("\\\\") ||
    targetPath.startsWith("//") ||
    targetPath.startsWith("\\/") ||
    targetPath.startsWith("/\\")
  );
}

export function hasDisallowedUriScheme(targetPath: string): boolean {
  if (URI_SCHEME_RE.test(targetPath)) {
    return true;
  }
  if (
    SINGLE_LETTER_COLON_RE.test(targetPath) &&
    !WIN_DRIVE_ABS_RE.test(targetPath)
  ) {
    return true;
  }
  return false;
}

function expandHome(targetPath: string, homeDir: string): string {
  if (targetPath === "~") return homeDir;
  if (targetPath.startsWith("~/") || targetPath.startsWith("~\\")) {
    return join(homeDir, targetPath.slice(2));
  }
  return targetPath;
}

/**
 * Validates that `rawPath` is a non-empty, absolute local filesystem path
 * (after optional `~` home expansion), rejecting relative paths, UNC/network
 * share paths, device paths, and URI schemes.
 */
export function validateLocalFilesystemPath(
  rawPath: string,
  opts?: { platform?: NodeJS.Platform; homeDir?: string },
): string {
  if (typeof rawPath !== "string") {
    throw new Error("Expected a local filesystem path");
  }
  const trimmed = rawPath.trim();
  if (!trimmed || trimmed.includes("\0")) {
    throw new Error("Expected a non-empty local filesystem path");
  }
  if (isUncOrDevicePath(trimmed)) {
    throw new Error("UNC and network share paths are not allowed");
  }
  if (hasDisallowedUriScheme(trimmed)) {
    throw new Error("URI schemes are not allowed for local filesystem paths");
  }

  const platform = opts?.platform ?? process.platform;
  const expanded = expandHome(trimmed, opts?.homeDir ?? homedir());

  if (!expanded || expanded.includes("\0") || isUncOrDevicePath(expanded)) {
    throw new Error("Expected a valid local filesystem path");
  }
  if (hasDisallowedUriScheme(expanded)) {
    throw new Error("URI schemes are not allowed for local filesystem paths");
  }

  if (platform === "win32") {
    if (!WIN_DRIVE_ABS_RE.test(expanded)) {
      throw new Error("Expected an absolute local filesystem path");
    }
  } else {
    if (!expanded.startsWith("/")) {
      throw new Error("Expected an absolute local filesystem path");
    }
  }

  return expanded;
}

export async function resolveExistingLocalPath(
  rawPath: string,
  opts?: { requireDirectory?: boolean },
): Promise<string> {
  const expanded = validateLocalFilesystemPath(rawPath);
  const canonical = await realpath(expanded);
  if (isUncOrDevicePath(canonical)) {
    throw new Error("UNC and network share paths are not allowed");
  }
  const info = await stat(canonical);
  if (opts?.requireDirectory) {
    if (!info.isDirectory()) {
      throw new Error(`Not a directory: ${rawPath}`);
    }
  } else if (!info.isFile() && !info.isDirectory()) {
    throw new Error(`Unsupported local filesystem entry: ${rawPath}`);
  }
  return canonical;
}

export function resolveExistingLocalPathSync(
  rawPath: string,
  opts?: { requireDirectory?: boolean },
): string {
  const expanded = validateLocalFilesystemPath(rawPath);
  const canonical = realpathSync(expanded);
  if (isUncOrDevicePath(canonical)) {
    throw new Error("UNC and network share paths are not allowed");
  }
  const info = statSync(canonical);
  if (opts?.requireDirectory) {
    if (!info.isDirectory()) {
      throw new Error(`Not a directory: ${rawPath}`);
    }
  } else if (!info.isFile() && !info.isDirectory()) {
    throw new Error(`Unsupported local filesystem entry: ${rawPath}`);
  }
  return canonical;
}
