import { useState } from "react";
import { useTranslation } from "react-i18next";
import { Check, ChevronDown, ChevronUp, Copy, Gift, Link2, Terminal } from "lucide-react";
import { toast } from "sonner";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import {
  buildReferralInstallPrompt,
  type CloudReferralSummary,
} from "@/features/cloud/cloudStatusModel";
import { copyTextToClipboard } from "@/lib/clipboard";

export function CloudReferralCard({
  summary,
  loading = false,
  onClaim,
  isClaiming = false,
}: {
  summary?: CloudReferralSummary;
  loading?: boolean;
  onClaim: (code: string) => Promise<void>;
  isClaiming?: boolean;
}) {
  const { t, i18n } = useTranslation();
  const [claimCode, setClaimCode] = useState("");
  const [copiedKind, setCopiedKind] = useState<"code" | "link" | "prompt" | null>(null);
  const [historyOpen, setHistoryOpen] = useState(false);

  const rewardDays = summary?.rewardDays ?? 14;

  const markCopied = (kind: "code" | "link" | "prompt") => {
    setCopiedKind(kind);
    window.setTimeout(() => {
      setCopiedKind((prev) => (prev === kind ? null : prev));
    }, 1800);
  };

  const handleCopyCode = async () => {
    if (!summary?.code) return;
    await copyTextToClipboard(summary.code);
    markCopied("code");
    toast.success(t("cloudReferral.copiedCode"));
  };

  const handleCopyLink = async () => {
    if (!summary?.inviteUrl) return;
    await copyTextToClipboard(summary.inviteUrl);
    markCopied("link");
    toast.success(t("cloudReferral.copiedLink"));
  };

  const handleCopyPrompt = async () => {
    if (!summary?.code || !summary?.inviteUrl) return;
    const prompt = buildReferralInstallPrompt(
      summary.code,
      summary.inviteUrl,
      i18n.language,
      rewardDays,
    );
    await copyTextToClipboard(prompt);
    markCopied("prompt");
    toast.success(t("cloudReferral.copiedPrompt"));
  };

  const handleSubmitClaim = async (e: React.FormEvent) => {
    e.preventDefault();
    const trimmed = claimCode.trim();
    if (!trimmed || isClaiming) return;
    try {
      await onClaim(trimmed);
      setClaimCode("");
    } catch {
      /* handled by caller toast */
    }
  };

  const statusLabel = (status: string, days: number) => {
    switch (status) {
      case "rewarded":
        return t("cloudReferral.statusRewarded", { days: days || rewardDays });
      case "pending_host":
        return t("cloudReferral.statusPendingHost");
      case "expired":
        return t("cloudReferral.statusExpired");
      case "rejected":
        return t("cloudReferral.statusRejected");
      default:
        return status;
    }
  };

  return (
    <div className="panel-surface overflow-hidden">
      <div className="flex flex-wrap items-start justify-between gap-3 px-5 py-4">
        <div className="min-w-0 flex-1 space-y-1">
          <div className="flex flex-wrap items-center gap-2 text-[14px] font-medium text-foreground">
            <Gift className="size-4 shrink-0 text-muted-foreground" aria-hidden="true" />
            <span>{t("cloudReferral.title", { days: rewardDays })}</span>
            {summary && (summary.rewardedCount > 0 || summary.pendingCount > 0) && (
              <Badge variant="secondary" className="h-[19px] px-1.5 text-[10.5px] font-medium tabular-nums">
                {t("cloudReferral.earnedSummary", {
                  count: summary.rewardedCount,
                  days: summary.totalRewardDays,
                })}
              </Badge>
            )}
          </div>
          <p className="text-xs leading-relaxed text-muted-foreground">
            {t("cloudReferral.subtitle", { days: rewardDays })}
          </p>
        </div>
      </div>

      <div className="border-t border-(--surface-border) px-5 py-3.5 space-y-3">
        <div className="flex flex-wrap items-center gap-2">
          <button
            type="button"
            disabled={!summary?.code || loading}
            onClick={() => void handleCopyCode()}
            className="inline-flex h-8 items-center gap-2 rounded-md border border-(--surface-border) bg-(--panel-background) px-3 font-mono text-[13px] font-semibold tracking-wider text-foreground transition-colors hover:bg-(--control-hover) disabled:opacity-50"
            title={t("cloudReferral.copyCode")}
          >
            <span className="tabular-nums">{summary?.code || "••••••••"}</span>
            {copiedKind === "code" ? (
              <Check className="size-3.5 text-muted-foreground" />
            ) : (
              <Copy className="size-3.5 text-muted-foreground" />
            )}
          </button>

          <Button
            type="button"
            size="sm"
            variant="outline"
            disabled={!summary?.inviteUrl || loading}
            onClick={() => void handleCopyLink()}
          >
            {copiedKind === "link" ? (
              <Check data-icon="inline-start" />
            ) : (
              <Link2 data-icon="inline-start" />
            )}
            {t("cloudReferral.copyLink")}
          </Button>

          <Button
            type="button"
            size="sm"
            variant="outline"
            disabled={!summary?.code || loading}
            onClick={() => void handleCopyPrompt()}
          >
            {copiedKind === "prompt" ? (
              <Check data-icon="inline-start" />
            ) : (
              <Terminal data-icon="inline-start" />
            )}
            {t("cloudReferral.copyAgentPrompt")}
          </Button>
        </div>

        {summary?.referredBy && (
          <div className="flex flex-wrap items-center justify-between gap-2 rounded-md bg-(--panel-background) px-3 py-2 text-xs text-muted-foreground">
            <span>
              {t("cloudReferral.referredByRow", {
                code: summary.referredBy.code,
                email: summary.referredBy.referrerEmail,
              })}
            </span>
            <Badge variant="secondary" className="text-[10.5px] font-medium">
              {statusLabel(summary.referredBy.status, summary.referredBy.rewardDays)}
            </Badge>
          </div>
        )}

        {summary?.canClaim && (
          <form
            className="flex flex-wrap items-center gap-2 pt-0.5"
            onSubmit={(e) => void handleSubmitClaim(e)}
          >
            <Input
              value={claimCode}
              onChange={(e) => setClaimCode(e.target.value.toUpperCase())}
              placeholder={t("cloudReferral.claimPlaceholder")}
              className="h-8 max-w-[220px] font-mono text-xs uppercase tracking-wider"
              maxLength={16}
              disabled={isClaiming}
            />
            <Button
              type="submit"
              size="sm"
              variant="secondary"
              disabled={!claimCode.trim() || isClaiming}
            >
              {isClaiming ? t("cloudReferral.claiming") : t("cloudReferral.claimBtn")}
            </Button>
            <span className="text-[11.5px] text-muted-foreground">
              {t("cloudReferral.claimHint", { days: summary.claimWindowDays })}
            </span>
          </form>
        )}

        {summary && summary.items.length > 0 && (
          <div className="pt-0.5">
            <button
              type="button"
              onClick={() => setHistoryOpen((v) => !v)}
              className="inline-flex items-center gap-1 text-xs font-medium text-muted-foreground transition-colors hover:text-foreground"
            >
              {historyOpen ? (
                <ChevronUp className="size-3.5" />
              ) : (
                <ChevronDown className="size-3.5" />
              )}
              <span>
                {t("cloudReferral.historyToggle", {
                  count: summary.items.length,
                })}
              </span>
            </button>
            {historyOpen && (
              <div className="mt-2 divide-y divide-(--surface-border) rounded-md border border-(--surface-border)">
                {summary.items.map((item) => (
                  <div
                    key={item.id}
                    className="flex items-center justify-between gap-2 px-3 py-2 text-xs"
                  >
                    <span className="truncate text-foreground">
                      {item.refereeEmail}
                    </span>
                    <Badge
                      variant={item.status === "rewarded" ? "secondary" : "outline"}
                      className="shrink-0 text-[10.5px] font-medium tabular-nums"
                    >
                      {statusLabel(item.status, item.rewardDays)}
                    </Badge>
                  </div>
                ))}
              </div>
            )}
          </div>
        )}
      </div>
    </div>
  );
}
