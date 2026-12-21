import { useEffect, useState } from "react";
import {
  PluginViewHost,
  type PluginBridgeHostActions,
} from "./PluginViewHost";
import type {
  PluginViewBadge,
  PluginViewDescriptor,
} from "./pluginViewsModel";

const MAX_KEEP_ALIVE_PRIMARY_VIEWS = 3;

export function PrimaryPluginViews({
  activeKey,
  views,
  reloadKeys,
  dark,
  host,
  onBadgeChange,
}: {
  activeKey: string | null;
  views: ReadonlyMap<string, PluginViewDescriptor>;
  reloadKeys: ReadonlyMap<string, number>;
  dark: boolean;
  host: PluginBridgeHostActions;
  onBadgeChange?: (key: string, badge: PluginViewBadge | null) => void;
}) {
  const [mountedKeys, setMountedKeys] = useState<string[]>([]);

  // Track recently visited primary views (LRU) and prune disabled/removed ones.
  useEffect(() => {
    setMountedKeys((previous) => {
      const valid = previous.filter((key) => views.has(key));
      if (!activeKey || !views.has(activeKey)) return valid;
      const next = [activeKey, ...valid.filter((key) => key !== activeKey)];
      return next.slice(0, MAX_KEEP_ALIVE_PRIMARY_VIEWS);
    });
  }, [activeKey, views]);

  return (
    <>
      {mountedKeys.map((key) => {
        const descriptor = views.get(key);
        if (!descriptor) return null;
        const visible = key === activeKey;
        return (
          <main
            key={key}
            className="workspace-frame plugin-view-workspace"
            aria-label={descriptor.view.title}
            hidden={!visible}
            aria-hidden={!visible}
            inert={!visible}
          >
            <PluginViewHost
              descriptor={descriptor}
              dark={dark}
              context={{ surface: "primary" }}
              reloadKey={reloadKeys.get(key) ?? 0}
              visible={visible}
              host={host}
              onBadgeChange={
                onBadgeChange
                  ? (badge) => onBadgeChange(key, badge)
                  : undefined
              }
            />
          </main>
        );
      })}
    </>
  );
}
