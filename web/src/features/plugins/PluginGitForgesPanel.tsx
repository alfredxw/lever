import { GitPullRequest } from "lucide-react";
import { useTranslation } from "react-i18next";
import type { Plugin } from "@/api/types.gen";
import { Badge } from "@/components/ui/badge";

export function PluginGitForgesPanel({ plugin }: { plugin: Plugin }) {
  const { t } = useTranslation();
  const forges = plugin.manifest.contributes.gitForges ?? [];

  return (
    <div className="flex flex-col gap-4">
      <div className="plugins-info-banner">
        <div className="plugins-info-banner-copy">
          <GitPullRequest className="size-3.5 shrink-0 text-muted-foreground" />
          <span>{t("plugins.gitForges.hint")}</span>
        </div>
      </div>

      {!plugin.enabled && (
        <p className="plugins-disabled-note" role="status">
          {t("plugins.disabledHint")}
        </p>
      )}

      <section className="plugins-panel panel-surface">
        <div className="plugins-panel-head">
          <div className="flex items-center gap-2">
            <h3>{t("plugins.gitForges.heading")}</h3>
            <span className="text-xs text-muted-foreground tabular-nums">
              {t("plugins.gitForges.count", { count: forges.length })}
            </span>
          </div>
        </div>

        <div className="divide-y divide-border/60">
          {forges.map((forge) => {
            const effectiveKind = forge.kind === "github" ? "github" : "gitlab";
            return (
              <div key={forge.id} className="flex flex-col gap-2.5 px-4 py-3.5">
                <div className="flex flex-wrap items-center justify-between gap-2">
                  <div className="min-w-0">
                    <div className="flex flex-wrap items-center gap-2">
                      <span className="text-sm font-medium text-foreground">
                        {forge.name}
                      </span>
                      <Badge variant="secondary" className="text-[11px]">
                        {t(
                          effectiveKind === "github"
                            ? "plugins.gitForges.kind.github"
                            : "plugins.gitForges.kind.gitlab",
                        )}
                      </Badge>
                    </div>
                    <div className="mt-0.5 truncate text-xs text-muted-foreground">
                      <code>
                        {plugin.manifest.id}/{forge.id}
                      </code>
                      {forge.driver && (
                        <>
                          {" · "}
                          <code>
                            {forge.driver}: {forge.command}
                          </code>
                        </>
                      )}
                    </div>
                  </div>
                </div>

                {forge.hosts.length > 0 && (
                  <div className="flex flex-wrap items-center gap-1.5 text-xs">
                    {forge.hosts.map((host) => (
                      <Badge
                        key={host}
                        variant="outline"
                        className="font-mono text-[11px] text-muted-foreground"
                      >
                        {host}
                      </Badge>
                    ))}
                  </div>
                )}
              </div>
            );
          })}
        </div>
      </section>
    </div>
  );
}
