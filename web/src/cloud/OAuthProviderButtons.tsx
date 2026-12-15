import { Loader2 } from "lucide-react";
import { useTranslation } from "react-i18next";
import { Button } from "@/components/ui/button";
import i18n from "@/i18n";
import { cn } from "@/lib/utils";

export interface OAuthProviderDescriptor {
  id: string;
  name: string;
  webFlow: boolean;
  nativeIos?: boolean;
}

export function OAuthProviderIcon({
  provider,
  className = "size-4",
}: {
  provider: string;
  className?: string;
}) {
  switch (provider) {
    case "google":
      return (
        <svg viewBox="0 0 24 24" className={className} aria-hidden="true">
          <path
            fill="#4285F4"
            d="M23.49 12.27c0-.79-.07-1.54-.2-2.27H12v4.3h6.45a5.52 5.52 0 0 1-2.39 3.62v3h3.87c2.26-2.08 3.56-5.15 3.56-8.65Z"
          />
          <path
            fill="#34A853"
            d="M12 24c3.24 0 5.95-1.07 7.93-2.91l-3.87-3c-1.07.72-2.45 1.14-4.06 1.14-3.12 0-5.77-2.11-6.72-4.95H1.28v3.1A12 12 0 0 0 12 24Z"
          />
          <path
            fill="#FBBC05"
            d="M5.28 14.28A7.2 7.2 0 0 1 4.9 12c0-.79.14-1.56.38-2.28v-3.1H1.28A12 12 0 0 0 0 12c0 1.94.46 3.77 1.28 5.38l4-3.1Z"
          />
          <path
            fill="#EA4335"
            d="M12 4.77c1.76 0 3.34.61 4.58 1.8l3.44-3.44C17.95 1.19 15.24 0 12 0A12 12 0 0 0 1.28 6.62l4 3.1C6.23 6.88 8.88 4.77 12 4.77Z"
          />
        </svg>
      );
    case "github":
      return (
        <svg viewBox="0 0 24 24" fill="currentColor" className={className} aria-hidden="true">
          <path
            fillRule="evenodd"
            clipRule="evenodd"
            d="M12 .5C5.65.5.5 5.65.5 12c0 5.08 3.29 9.39 7.86 10.91.58.11.79-.25.79-.55 0-.27-.01-1.17-.02-2.12-3.2.7-3.88-1.36-3.88-1.36-.52-1.33-1.28-1.69-1.28-1.69-1.05-.71.08-.7.08-.7 1.16.08 1.77 1.19 1.77 1.19 1.03 1.76 2.7 1.25 3.36.96.1-.75.4-1.25.73-1.54-2.55-.29-5.24-1.28-5.24-5.68 0-1.25.45-2.28 1.18-3.08-.12-.29-.51-1.46.11-3.04 0 0 .97-.31 3.16 1.18a10.9 10.9 0 0 1 5.76 0c2.19-1.49 3.16-1.18 3.16-1.18.62 1.58.23 2.75.11 3.04.74.8 1.18 1.83 1.18 3.08 0 4.41-2.69 5.39-5.26 5.67.41.36.78 1.06.78 2.13 0 1.54-.01 2.78-.01 3.16 0 .31.21.67.8.55A11.51 11.51 0 0 0 23.5 12C23.5 5.65 18.35.5 12 .5Z"
          />
        </svg>
      );
    case "apple":
      return (
        <svg viewBox="0 0 24 24" fill="currentColor" className={className} aria-hidden="true">
          <path d="M16.37 12.66c-.02-2.23 1.82-3.31 1.9-3.36-1.04-1.52-2.66-1.72-3.23-1.75-1.36-.14-2.68.81-3.38.81-.7 0-1.77-.79-2.92-.77-1.5.02-2.89.88-3.66 2.22-1.57 2.72-.4 6.74 1.12 8.94.75 1.08 1.64 2.29 2.81 2.25 1.13-.05 1.56-.73 2.93-.73 1.36 0 1.75.73 2.94.7 1.22-.02 1.99-1.1 2.73-2.18.87-1.26 1.22-2.49 1.24-2.55-.03-.01-2.45-.94-2.48-3.58Zm-2.24-6.56c.62-.76 1.04-1.8.93-2.85-.9.04-1.99.6-2.63 1.35-.57.66-1.08 1.72-.94 2.74 1 .08 2.02-.5 2.64-1.24Z" />
        </svg>
      );
    default:
      return null;
  }
}

export function oauthProviderLabel(provider: string): string {
  switch (provider) {
    case "google":
      return "Google";
    case "github":
      return "GitHub";
    case "apple":
      return "Apple";
    case "email":
      return i18n.t("cloudAccount.emailProviderLabel");
    default:
      return provider;
  }
}

export function OAuthProviderButtons({
  providers,
  activeProvider,
  disabled,
  layout = "stack",
  labelPrefix,
  labelSuffix,
  onSelect,
}: {
  providers: OAuthProviderDescriptor[];
  activeProvider?: string | null;
  disabled?: boolean;
  layout?: "stack" | "row";
  labelPrefix?: string;
  labelSuffix?: string;
  onSelect: (provider: string) => void;
}) {
  const { t } = useTranslation();
  const webProviders = providers.filter((p) => p.webFlow);
  if (webProviders.length === 0) return null;

  return (
    <div
      className={cn(
        layout === "row"
          ? "flex flex-wrap items-center gap-2"
          : "flex flex-col gap-2",
      )}
    >
      {webProviders.map((p) => {
        const loading = activeProvider === p.id;
        const providerName = p.name || oauthProviderLabel(p.id);
        const label =
          labelPrefix !== undefined || labelSuffix !== undefined
            ? [labelPrefix, providerName, labelSuffix].filter(Boolean).join(" ")
            : t("cloudWeb.oauthContinueWith", { provider: providerName });
        return (
          <Button
            key={p.id}
            type="button"
            variant="outline"
            size={layout === "row" ? "sm" : "default"}
            disabled={disabled || Boolean(activeProvider)}
            className={cn(
              layout === "row"
                ? "min-w-[136px] flex-1 justify-center gap-2"
                : "w-full justify-center gap-2",
            )}
            onClick={() => onSelect(p.id)}
          >
            {loading ? (
              <Loader2 className="size-4 animate-spin" aria-hidden="true" />
            ) : (
              <OAuthProviderIcon provider={p.id} className="size-4 shrink-0" />
            )}
            <span>{label}</span>
          </Button>
        );
      })}
    </div>
  );
}
