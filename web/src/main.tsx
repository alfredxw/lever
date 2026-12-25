import i18n from "@/i18n";
import { isDesktopApp, desktopRuntime } from "@/api/desktop";
import React, { type ComponentType } from "react";
import ReactDOM from "react-dom/client";
import { QueryClientProvider } from "@tanstack/react-query";
import { AppToaster } from "@/components/ui/sonner";
import { queryClient, pair } from "@/api/client";
import { ErrorNotice } from "@/components/common";
import { events } from "@/api/desktop";
import { AnalyticsErrorBoundary } from "@/features/analytics/useAnalyticsSignals";
import { PreferencesProvider } from "@/features/settings/Preferences";
import "./index.css";
import "./desktop.css";

const previewPage = location.pathname.startsWith("/view/");
const popoutHtmlPage = location.pathname === "/popout/html";
const popoutMediaPage = location.pathname === "/popout/media";
const popoutNotePage = location.pathname === "/popout/note";
const trayPage =
  location.pathname === "/tray" || location.pathname.startsWith("/tray/");

// Kick off the active route's chunk immediately in parallel with pair() so
// main-window boot has zero extra waterfall while tray/popout windows avoid
// downloading or evaluating the full DesktopApp workbench bundle.
const routePreload: Promise<ComponentType> = previewPage
  ? import("@/features/chat/HtmlPreview").then((m) => m.StandaloneHtmlPreview)
  : popoutHtmlPage
    ? import("@/features/popout/PopoutHtmlApp").then((m) => m.PopoutHtmlApp)
    : popoutMediaPage
      ? import("@/features/popout/PopoutMediaApp").then((m) => m.PopoutMediaApp)
      : popoutNotePage
        ? import("@/features/popout/PopoutNoteApp").then((m) => m.PopoutNoteApp)
        : trayPage
          ? import("@/features/tray/TrayPopoverApp").then((m) => m.TrayPopoverApp)
          : import("./DesktopApp").then((m) => m.DesktopApp);

const desktop = isDesktopApp() ? desktopRuntime() : undefined;
const platform = desktop?.platform;
if (platform) document.documentElement.dataset.desktopPlatform = platform;
if (desktop)
  events.leverDesktopFrame.on(({ height, left, right }) => {
    const root = document.documentElement;
    root.style.setProperty("--desktop-titlebar-frame-height", height + "px");
    root.style.setProperty("--desktop-titlebar-inset-left", left + "px");
    root.style.setProperty("--desktop-titlebar-inset-right", right + "px");
    root.dispatchEvent(new Event("lever-frame"));
  });

function Notifications() {
  return <AppToaster />;
}

const root = ReactDOM.createRoot(document.getElementById("root")!);
Promise.all([previewPage ? Promise.resolve() : pair(), routePreload])
  .then(([, RouteApp]) =>
    root.render(
      <React.StrictMode>
        <QueryClientProvider client={queryClient}>
          {previewPage || trayPage ? (
            <RouteApp />
          ) : popoutHtmlPage || popoutMediaPage || popoutNotePage ? (
            <>
              <RouteApp />
              <Notifications />
            </>
          ) : (
            <>
              <AnalyticsErrorBoundary>
                <PreferencesProvider>
                  <RouteApp />
                </PreferencesProvider>
              </AnalyticsErrorBoundary>
              <Notifications />
            </>
          )}
        </QueryClientProvider>
      </React.StrictMode>,
    ),
  )
  .catch((error) =>
    root.render(
      <div className="p-8">
        <ErrorNotice error={error} />
        <p>{i18n.t("error.pair")}</p>
      </div>,
    ),
  );
