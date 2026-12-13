import { useEffect, useMemo, useState } from "react";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import {
  ChevronRight,
  Folder,
  FolderOpen,
  FolderPlus,
  Loader2,
  RefreshCw,
  Search,
} from "lucide-react";
import { toast } from "sonner";
import type { FileEntry } from "@/api/types.gen";
import { Button } from "@/components/ui/button";
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from "@/components/ui/dialog";
import { Input } from "@/components/ui/input";
import { useHost } from "@/api/hostContext";
import { nodeApi } from "./nodes";

export interface RemoteBrowseRoot {
  id: string;
  path: string;
}

export function joinRemoteAbsPath(base: string, rel: string): string {
  const cleanBase = base.replace(/[/\\]+$/, "") || "/";
  const cleanRel = rel.trim().replace(/^[/\\]+|[/\\]+$/g, "");
  if (!cleanRel || cleanRel === ".") return cleanBase;
  return cleanBase === "/" ? `/${cleanRel}` : `${cleanBase}/${cleanRel}`;
}

function matchPathToRoot(
  absPath: string,
  roots: RemoteBrowseRoot[],
): { rootId: string; relPath: string } | null {
  const clean = absPath.trim().replace(/\/+$/, "");
  if (!clean) return null;
  let best: { rootId: string; relPath: string; len: number } | null = null;
  for (const r of roots) {
    const base = r.path.replace(/\/+$/, "") || "/";
    if (clean === base) {
      if (!best || base.length > best.len) {
        best = { rootId: r.id, relPath: "", len: base.length };
      }
    } else if (base === "/" || clean.startsWith(base + "/")) {
      const rel = base === "/" ? clean.slice(1) : clean.slice(base.length + 1);
      if (!best || base.length > best.len) {
        best = { rootId: r.id, relPath: rel, len: base.length };
      }
    }
  }
  return best ? { rootId: best.rootId, relPath: best.relPath } : null;
}

export function RemoteFolderBrowser({
  nodeId,
  initialPath,
  onPathChange,
  compact = false,
}: {
  nodeId: string;
  initialPath?: string;
  onPathChange?: (absPath: string) => void;
  compact?: boolean;
}) {
  const host = useHost();
  const qc = useQueryClient();
  const browseApi = <T,>(
    path: string,
    body?: unknown,
    method?: string,
    signal?: AbortSignal,
  ) =>
    host.peer?.nodeId === nodeId
      ? host.api<T>(path, body, method, signal)
      : nodeApi<T>(nodeId, path, body, method, signal);
  const [selectedRootId, setSelectedRootId] = useState("");
  const [relPath, setRelPath] = useState("");
  const [filter, setFilter] = useState("");
  const [creatingFolder, setCreatingFolder] = useState(false);
  const [newFolderName, setNewFolderName] = useState("");
  const [initializedFromPath, setInitializedFromPath] = useState(false);

  const rootsQuery = useQuery({
    queryKey: ["node", nodeId, "browse-roots"],
    queryFn: ({ signal }) =>
      browseApi<RemoteBrowseRoot[]>("/fs/browse", undefined, "GET", signal),
  });

  const roots = rootsQuery.data ?? [];

  useEffect(() => {
    if (!roots.length) return;
    if (!initializedFromPath && initialPath) {
      const matched = matchPathToRoot(initialPath, roots);
      if (matched) {
        setSelectedRootId(matched.rootId);
        setRelPath(matched.relPath);
        setInitializedFromPath(true);
        return;
      }
    }
    if (!selectedRootId || !roots.some((r) => r.id === selectedRootId)) {
      setSelectedRootId(roots[0].id);
      setRelPath("");
      setInitializedFromPath(true);
    }
  }, [roots, initialPath, initializedFromPath, selectedRootId]);

  const activeRoot = useMemo(
    () => roots.find((r) => r.id === selectedRootId) ?? roots[0],
    [roots, selectedRootId],
  );

  const currentAbsPath = useMemo(() => {
    if (!activeRoot) return "";
    return joinRemoteAbsPath(activeRoot.path, relPath);
  }, [activeRoot, relPath]);

  useEffect(() => {
    if (currentAbsPath) {
      onPathChange?.(currentAbsPath);
    }
  }, [currentAbsPath, onPathChange]);

  const entriesQuery = useQuery({
    queryKey: ["node", nodeId, "fs-browse", activeRoot?.id ?? "", relPath],
    enabled: !!activeRoot?.id,
    queryFn: ({ signal }) => {
      const qs = new URLSearchParams({
        root: activeRoot!.id,
        path: relPath || ".",
      });
      return browseApi<FileEntry[]>(
        `/fs/browse?${qs.toString()}`,
        undefined,
        "GET",
        signal,
      );
    },
  });

  const directories = useMemo(() => {
    const q = filter.trim().toLowerCase();
    return (entriesQuery.data ?? [])
      .filter((entry) => entry.directory)
      .filter((entry) => !q || entry.name.toLowerCase().includes(q))
      .sort((a, b) => {
        const aHidden = a.name.startsWith(".");
        const bHidden = b.name.startsWith(".");
        if (aHidden !== bHidden) return aHidden ? 1 : -1;
        return a.name.localeCompare(b.name);
      });
  }, [entriesQuery.data, filter]);

  const mkdirMutation = useMutation({
    mutationFn: async (name: string) => {
      if (!activeRoot) throw new Error("未选择根目录");
      return browseApi<{ name: string; path: string; relative: string }>(
        "/fs/mkdir",
        {
          rootId: activeRoot.id,
          path: relPath,
          name,
        },
        "POST",
      );
    },
    onSuccess: (created) => {
      void qc.invalidateQueries({
        queryKey: ["node", nodeId, "fs-browse", activeRoot?.id ?? "", relPath],
      });
      setNewFolderName("");
      setCreatingFolder(false);
      setRelPath(created.relative);
      setFilter("");
      toast.success(`已创建目录 ${created.name}`);
    },
    onError: (err) => {
      toast.error(err instanceof Error ? err.message : "创建目录失败");
    },
  });

  const segments = useMemo(
    () => (relPath ? relPath.split("/").filter(Boolean) : []),
    [relPath],
  );

  if (rootsQuery.isLoading) {
    return (
      <div className="flex h-40 items-center justify-center gap-2 rounded-xl border border-border bg-muted/20 text-xs text-muted-foreground">
        <Loader2 className="size-3.5 animate-spin" />
        <span>正在读取远端目录…</span>
      </div>
    );
  }

  if (rootsQuery.error) {
    return (
      <div className="rounded-xl border border-destructive/30 bg-destructive/5 p-3 text-xs text-destructive">
        读取远端目录失败：{String(rootsQuery.error)}
      </div>
    );
  }

  if (!roots.length) {
    return (
      <div className="rounded-xl border border-border bg-muted/20 p-4 text-xs text-muted-foreground">
        该远端主机尚未开放可浏览目录。请检查其管理权限或在远端「远程与设备 → 允许目录」中添加根目录。
      </div>
    );
  }

  return (
    <div className="flex flex-col gap-2.5 rounded-xl border border-border bg-background p-3">
      {/* Allowed root switcher */}
      {roots.length > 1 && (
        <div className="flex flex-wrap items-center gap-1.5">
          <span className="text-[11px] text-muted-foreground">根目录：</span>
          {roots.map((root) => {
            const active = root.id === activeRoot?.id;
            return (
              <Button
                key={root.id}
                type="button"
                size="xs"
                variant={active ? "secondary" : "ghost"}
                className="font-mono text-[11px]"
                onClick={() => {
                  setSelectedRootId(root.id);
                  setRelPath("");
                  setFilter("");
                }}
              >
                {root.path}
              </Button>
            );
          })}
        </div>
      )}

      {/* Breadcrumbs + actions */}
      <div className="flex flex-wrap items-center justify-between gap-2 rounded-lg border border-border bg-muted/30 px-2.5 py-1.5">
        <div className="flex min-w-0 flex-1 flex-wrap items-center gap-0.5 text-xs">
          <button
            type="button"
            className="flex items-center gap-1 rounded px-1.5 py-0.5 font-mono text-[11.5px] font-medium text-foreground transition-colors hover:bg-muted"
            onClick={() => {
              setRelPath("");
              setFilter("");
            }}
          >
            <FolderOpen className="size-3.5 shrink-0 text-muted-foreground" />
            <span className="truncate">{activeRoot?.path}</span>
          </button>
          {segments.map((seg, idx) => {
            const targetRel = segments.slice(0, idx + 1).join("/");
            const isLast = idx === segments.length - 1;
            return (
              <span key={targetRel} className="flex items-center gap-0.5">
                <ChevronRight className="size-3 shrink-0 text-muted-foreground" />
                <button
                  type="button"
                  className={`rounded px-1.5 py-0.5 font-mono text-[11.5px] transition-colors hover:bg-muted ${
                    isLast
                      ? "font-medium text-foreground"
                      : "text-muted-foreground"
                  }`}
                  onClick={() => {
                    setRelPath(targetRel);
                    setFilter("");
                  }}
                >
                  {seg}
                </button>
              </span>
            );
          })}
        </div>
        <div className="flex shrink-0 items-center gap-1">
          <Button
            type="button"
            size="icon-xs"
            variant="ghost"
            title="新建文件夹"
            aria-label="新建文件夹"
            onClick={() => setCreatingFolder((v) => !v)}
          >
            <FolderPlus className="size-3.5" />
          </Button>
          <Button
            type="button"
            size="icon-xs"
            variant="ghost"
            title="刷新目录"
            aria-label="刷新目录"
            onClick={() => void entriesQuery.refetch()}
          >
            <RefreshCw
              className={`size-3.5 ${entriesQuery.isFetching ? "animate-spin" : ""}`}
            />
          </Button>
        </div>
      </div>

      {/* Inline mkdir form */}
      {creatingFolder && (
        <div className="flex items-center gap-2">
          <Input
            placeholder="输入新文件夹名称"
            className="h-8 font-mono text-xs"
            value={newFolderName}
            disabled={mkdirMutation.isPending}
            onChange={(e) => setNewFolderName(e.target.value)}
            onKeyDown={(e) => {
              if (e.key === "Enter") {
                e.preventDefault();
                if (newFolderName.trim()) {
                  mkdirMutation.mutate(newFolderName.trim());
                }
              } else if (e.key === "Escape") {
                setCreatingFolder(false);
                setNewFolderName("");
              }
            }}
          />
          <Button
            type="button"
            size="sm"
            disabled={!newFolderName.trim() || mkdirMutation.isPending}
            onClick={() => mkdirMutation.mutate(newFolderName.trim())}
          >
            {mkdirMutation.isPending ? (
              <Loader2 className="animate-spin" data-icon="inline-start" />
            ) : null}
            创建
          </Button>
          <Button
            type="button"
            size="sm"
            variant="ghost"
            onClick={() => {
              setCreatingFolder(false);
              setNewFolderName("");
            }}
          >
            取消
          </Button>
        </div>
      )}

      {/* Search filter */}
      <div className="relative">
        <Search className="pointer-events-none absolute top-1/2 left-2.5 size-3.5 -translate-y-1/2 text-muted-foreground" />
        <Input
          placeholder="筛选当前目录下的子文件夹…"
          className="h-8 pl-8 text-xs"
          value={filter}
          onChange={(e) => setFilter(e.target.value)}
        />
      </div>

      {/* Directory list */}
      <div
        className={`flex flex-col overflow-y-auto rounded-lg border border-border/80 ${
          compact ? "max-h-48" : "max-h-64"
        }`}
      >
        {segments.length > 0 && (
          <button
            type="button"
            className="flex items-center gap-2 border-b border-border/60 px-2.5 py-1.5 text-left text-xs text-muted-foreground transition-colors hover:bg-muted/60 hover:text-foreground"
            onClick={() => {
              setRelPath(segments.slice(0, -1).join("/"));
              setFilter("");
            }}
          >
            <Folder className="size-3.5 shrink-0" />
            <span className="font-mono">..</span>
            <span className="text-[11px]">返回上一级</span>
          </button>
        )}

        {entriesQuery.isLoading ? (
          <div className="flex items-center justify-center gap-2 py-8 text-xs text-muted-foreground">
            <Loader2 className="size-3.5 animate-spin" />
            <span>正在加载目录…</span>
          </div>
        ) : entriesQuery.error ? (
          <div className="p-3 text-xs text-destructive">
            {String(entriesQuery.error)}
          </div>
        ) : directories.length === 0 ? (
          <div className="py-6 text-center text-xs text-muted-foreground">
            {filter.trim() ? "没有匹配的子目录" : "当前目录下没有子目录"}
          </div>
        ) : (
          directories.map((dir) => {
            const nextRel = relPath ? `${relPath}/${dir.name}` : dir.name;
            return (
              <button
                key={dir.path || nextRel}
                type="button"
                className="flex items-center justify-between gap-2 px-2.5 py-1.5 text-left text-xs transition-colors hover:bg-muted/60"
                onClick={() => {
                  setRelPath(nextRel);
                  setFilter("");
                }}
              >
                <span className="flex min-w-0 items-center gap-2">
                  <Folder className="size-3.5 shrink-0 text-muted-foreground" />
                  <span className="truncate font-mono">{dir.name}</span>
                </span>
                <ChevronRight className="size-3.5 shrink-0 text-muted-foreground/60" />
              </button>
            );
          })
        )}
      </div>

      {/* Selected absolute path readout */}
      <div className="flex items-center justify-between gap-2 text-[11.5px] text-muted-foreground">
        <span className="shrink-0">当前路径：</span>
        <code className="min-w-0 flex-1 truncate rounded bg-muted px-2 py-0.5 font-mono text-foreground">
          {currentAbsPath}
        </code>
      </div>
    </div>
  );
}

export function RemoteFolderPickerDialog({
  open,
  onOpenChange,
  nodeId,
  nodeName,
  initialPath,
  onConfirm,
}: {
  open: boolean;
  onOpenChange: (open: boolean) => void;
  nodeId: string;
  nodeName?: string;
  initialPath?: string;
  onConfirm: (absPath: string) => void;
}) {
  const [pickedPath, setPickedPath] = useState(initialPath ?? "");

  useEffect(() => {
    if (open) {
      setPickedPath(initialPath ?? "");
    }
  }, [open, initialPath]);

  return (
    <Dialog open={open} onOpenChange={onOpenChange}>
      <DialogContent className="sm:max-w-lg">
        <DialogHeader>
          <DialogTitle>
            选择远端目录{nodeName ? `（${nodeName}）` : ""}
          </DialogTitle>
          <DialogDescription>
            浏览该设备上已开放的工作目录，可点击子目录进入或直接新建文件夹。
          </DialogDescription>
        </DialogHeader>
        {open && (
          <RemoteFolderBrowser
            nodeId={nodeId}
            initialPath={initialPath}
            onPathChange={setPickedPath}
          />
        )}
        <DialogFooter>
          <Button
            type="button"
            variant="outline"
            onClick={() => onOpenChange(false)}
          >
            取消
          </Button>
          <Button
            type="button"
            disabled={!pickedPath}
            onClick={() => {
              if (!pickedPath) return;
              onConfirm(pickedPath);
              onOpenChange(false);
            }}
          >
            选择此目录
          </Button>
        </DialogFooter>
      </DialogContent>
    </Dialog>
  );
}
