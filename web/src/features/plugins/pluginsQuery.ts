import { queryOptions } from "@tanstack/react-query";
import { clientApi } from "@/api/client";
import type {
  Plugin,
  PluginMarketCatalog,
  UpdateSettings,
} from "@/api/types.gen";

export const pluginsQuery = queryOptions({
  queryKey: ["plugins"],
  queryFn: ({ client, signal }) =>
    clientApi<Plugin[]>(client, "/plugins", undefined, "GET", signal),
});

export const pluginUpdateSettingsQuery = queryOptions({
  queryKey: ["plugin-update-settings"],
  queryFn: ({ client, signal }) =>
    clientApi<UpdateSettings>(
      client,
      "/plugin-update-settings",
      undefined,
      "GET",
      signal,
    ),
});

export const pluginMarketQuery = queryOptions({
  queryKey: ["plugin-market"],
  queryFn: ({ client, signal }) =>
    clientApi<PluginMarketCatalog>(
      client,
      "/plugin-market",
      undefined,
      "GET",
      signal,
    ),
  staleTime: 60_000,
});
