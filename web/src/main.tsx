import i18n from "@/i18n";
import { useTranslation } from "react-i18next";
import { isDesktopApp, desktopRuntime } from "@/api/desktop";
import React, { lazy, Suspense } from "react";
import ReactDOM from "react-dom/client";
import { QueryClientProvider } from "@tanstack/react-query";
import { Toaster } from "sonner";
import { queryClient, pair } from "@/api/client";
import { ErrorNotice, Loading } from "@/components/common";
import { events } from "@/api/desktop";
import { DesktopApp } from "./DesktopApp";
import { AnalyticsErrorBoundary } from "@/features/analytics/useAnalyticsSignals";
import { PreferencesProvider } from "@/features/settings/Preferences";
import { StandaloneHtmlPreview } from "@/features/chat/HtmlPreview";
import { TrayPopoverApp } from "@/features/tray/TrayPopoverApp";
import "./index.css";
import "./desktop.css";

const PopoutHtmlApp = lazy(() =>
  import("@/features/popout/PopoutHtmlApp").then((m) => ({
    default: m.PopoutHtmlApp,
  })),
);
const PopoutMediaApp = lazy(() =>
  import("@/features/popout/PopoutMediaApp").then((m) => ({
    default: m.PopoutMediaApp,
  })),
);
const PopoutNoteApp = lazy(() =>
  import("@/features/popout/PopoutNoteApp").then((m) => ({
    default: m.PopoutNoteApp,
  })),
);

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
  const { t } = useTranslation();
  return (
    <Toaster
      position="top-right"
      offset={{ top: 52, right: 16 }}
      toastOptions={{ className: "notification-surface" }}
      containerAriaLabel={t("common.notifications")}
    />
  );
}

const root = ReactDOM.createRoot(document.getElementById("root")!);
const previewPage = location.pathname.startsWith("/view/");
const popoutHtmlPage = location.pathname === "/popout/html";
const popoutMediaPage = location.pathname === "/popout/media";
const popoutNotePage = location.pathname === "/popout/note";
const trayPage = location.pathname === "/tray" || location.pathname.startsWith("/tray/");
(previewPage ? Promise.resolve() : pair())
  .then(() =>
    root.render(
      <React.StrictMode>
        <QueryClientProvider client={queryClient}>
          {previewPage ? (
            <StandaloneHtmlPreview />
          ) : popoutHtmlPage ? (
            <>
              <Suspense fallback={<Loading />}>
                <PopoutHtmlApp />
              </Suspense>
              <Notifications />
            </>
          ) : popoutMediaPage ? (
            <>
              <Suspense fallback={<Loading />}>
                <PopoutMediaApp />
              </Suspense>
              <Notifications />
            </>
          ) : popoutNotePage ? (
            <>
              <Suspense fallback={<Loading />}>
                <PopoutNoteApp />
              </Suspense>
              <Notifications />
            </>
          ) : trayPage ? (
            <TrayPopoverApp />
          ) : (
            <>
              <AnalyticsErrorBoundary>
                <PreferencesProvider>
                  <DesktopApp />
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
