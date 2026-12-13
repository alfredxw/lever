import { Component, useEffect, type ReactNode } from "react";
import { useTranslation } from "react-i18next";
import { ErrorNotice } from "@/components/common";
import { Button } from "@/components/ui/button";
import { trackFeatureUsed, trackFrontendError } from "./api";
import { useHost } from "@/api/hostContext";

export function useGlobalAnalyticsSignals(page: string, enabled = true) {
  const host = useHost();
  useEffect(() => {
    if (!enabled || host.isRemote) return;
    const onError = () => trackFrontendError("window_error");
    const onRejection = () => trackFrontendError("unhandled_rejection");
    window.addEventListener("error", onError);
    window.addEventListener("unhandledrejection", onRejection);
    return () => {
      window.removeEventListener("error", onError);
      window.removeEventListener("unhandledrejection", onRejection);
    };
  }, [enabled, host.isRemote]);

  useEffect(() => {
    if (!enabled || host.isRemote) return;
    switch (page) {
      case "skills":
        trackFeatureUsed("skills", "browse");
        break;
      case "plugins":
        trackFeatureUsed("plugin", "browse");
        break;
      case "automations":
        trackFeatureUsed("automation", "browse");
        break;
      case "tasks":
        trackFeatureUsed("works", "board");
        break;
    }
  }, [enabled, page]);
}

function ErrorBoundaryFallback({ error }: { error: Error }) {
  const { t } = useTranslation();
  return (
    <div className="flex min-h-screen flex-col items-center justify-center gap-4 bg-background p-8 text-foreground">
      <div className="w-full max-w-md space-y-3">
        <ErrorNotice error={error} />
        <Button
          type="button"
          variant="outline"
          onClick={() => window.location.reload()}
        >
          {t("common.reload", { defaultValue: "Reload" })}
        </Button>
      </div>
    </div>
  );
}

export class AnalyticsErrorBoundary extends Component<
  { children: ReactNode },
  { error: Error | null }
> {
  state: { error: Error | null } = { error: null };

  static getDerivedStateFromError(error: Error) {
    return { error };
  }

  componentDidCatch() {
    trackFrontendError("react_boundary");
  }

  render() {
    if (this.state.error) {
      return <ErrorBoundaryFallback error={this.state.error} />;
    }
    return this.props.children;
  }
}
