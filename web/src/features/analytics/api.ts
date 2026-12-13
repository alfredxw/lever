import { useMutation, useQuery } from "@tanstack/react-query";
import { isDesktopApp } from "@/api/desktop";
import { localQueryClient } from "@/api/client";
import { useHost } from "@/api/hostContext";

export interface AnalyticsPreferences {
  enabled: boolean;
  noticeSeen: boolean;
  available: boolean;
}

export const ANALYTICS_QUERY_KEY = ["analytics-settings"] as const;

export const disabledAnalyticsPreferences: AnalyticsPreferences = {
  enabled: false,
  noticeSeen: true,
  available: false,
};

export type AnalyticsSurface = "desktop" | "web";
export type FrontendAnalyticsFeature =
  | "review"
  | "works"
  | "skills"
  | "plugin"
  | "automation";
export type FrontendAnalyticsSetting =
  | "theme"
  | "language"
  | "follow_up_behavior";
export type FrontendErrorKind =
  | "react_boundary"
  | "unhandled_rejection"
  | "window_error";

type FrontendEventPayload =
  | { type: "app_opened"; surface: AnalyticsSurface }
  | {
      type: "feature_used";
      surface: AnalyticsSurface;
      feature: FrontendAnalyticsFeature;
      operation: string;
    }
  | {
      type: "settings_changed";
      setting: FrontendAnalyticsSetting;
      value: string;
    }
  | {
      type: "frontend_error";
      errorKind: FrontendErrorKind;
    };

const FEATURE_DEBOUNCE_MS = 30_000;
const ERROR_DEBOUNCE_MS = 5_000;

let openedSent = false;
const lastFeatureAt = new Map<string, number>();
const lastErrorAt = new Map<string, number>();

export function currentAnalyticsSurface(): AnalyticsSurface {
  return isDesktopApp() ? "desktop" : "web";
}

function isCollectingLocally(): boolean {
  const cached =
    localQueryClient.getQueryData<AnalyticsPreferences>(ANALYTICS_QUERY_KEY);
  return Boolean(cached?.available && cached.enabled && cached.noticeSeen);
}

export async function fetchAnalyticsPreferences(): Promise<AnalyticsPreferences> {
  const response = await fetch("/api/settings/analytics", {
    credentials: "same-origin",
  });
  if (!response.ok) {
    throw new Error(`HTTP ${response.status}`);
  }
  return response.json() as Promise<AnalyticsPreferences>;
}

export async function saveAnalyticsEnabled(
  enabled: boolean,
): Promise<AnalyticsPreferences> {
  const response = await fetch("/api/settings/analytics", {
    method: "PUT",
    credentials: "same-origin",
    headers: { "Content-Type": "application/json" },
    body: JSON.stringify({ enabled }),
  });
  if (!response.ok) {
    const text = await response.text();
    let message = text || `HTTP ${response.status}`;
    try {
      const parsed = JSON.parse(text) as { error?: string };
      if (parsed.error) message = parsed.error;
    } catch {
      // Plain error text is safe to surface in UI.
    }
    throw new Error(message);
  }
  return response.json() as Promise<AnalyticsPreferences>;
}

export function useAnalyticsPreferences(enabled = true) {
  const host = useHost();
  return useQuery({
    queryKey: ANALYTICS_QUERY_KEY,
    queryFn: async () => {
      try {
        return await fetchAnalyticsPreferences();
      } catch {
        // Optional statistics must never block startup or onboarding dialogs.
        return disabledAnalyticsPreferences;
      }
    },
    enabled: enabled && !host.isRemote,
    staleTime: 60_000,
  });
}

export function useSaveAnalyticsPreferences() {
  return useMutation({
    mutationFn: saveAnalyticsEnabled,
    onSuccess: (saved) => {
      localQueryClient.setQueryData(ANALYTICS_QUERY_KEY, saved);
    },
  });
}

function postEvent(payload: FrontendEventPayload) {
  if (!isCollectingLocally()) return;
  void fetch("/api/analytics/event", {
    method: "POST",
    credentials: "same-origin",
    headers: {
      "Content-Type": "application/json",
      "X-Lever-Surface": currentAnalyticsSurface(),
    },
    body: JSON.stringify(payload),
    keepalive: true,
  }).catch(() => {});
}

export function trackAppOpened() {
  if (openedSent || !isCollectingLocally()) return;
  openedSent = true;
  postEvent({ type: "app_opened", surface: currentAnalyticsSurface() });
}

export function trackFeatureUsed(
  feature: FrontendAnalyticsFeature,
  operation: string,
) {
  if (!isCollectingLocally()) return;
  const key = `${feature}:${operation}`;
  const now = Date.now();
  const prev = lastFeatureAt.get(key) ?? 0;
  if (now - prev < FEATURE_DEBOUNCE_MS) return;
  lastFeatureAt.set(key, now);
  postEvent({
    type: "feature_used",
    surface: currentAnalyticsSurface(),
    feature,
    operation,
  });
}

export function trackSettingChanged(
  setting: FrontendAnalyticsSetting,
  value: string,
) {
  if (!isCollectingLocally()) return;
  postEvent({ type: "settings_changed", setting, value });
}

export function trackFrontendError(errorKind: FrontendErrorKind) {
  if (!isCollectingLocally()) return;
  const now = Date.now();
  const prev = lastErrorAt.get(errorKind) ?? 0;
  if (now - prev < ERROR_DEBOUNCE_MS) return;
  lastErrorAt.set(errorKind, now);
  postEvent({ type: "frontend_error", errorKind });
}
