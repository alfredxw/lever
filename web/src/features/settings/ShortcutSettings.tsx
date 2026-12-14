import { useMemo, useState } from "react";
import { useTranslation } from "react-i18next";
import { Pencil, RotateCcw, Search, X } from "lucide-react";
import { toast } from "sonner";
import { Button } from "@/components/ui/button";
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
  DialogTrigger,
} from "@/components/ui/dialog";
import {
  Empty,
  EmptyHeader,
  EmptyTitle,
} from "@/components/ui/empty";
import {
  InputGroup,
  InputGroupAddon,
  InputGroupButton,
  InputGroupInput,
} from "@/components/ui/input-group";
import { ToggleGroup, ToggleGroupItem } from "@/components/ui/toggle-group";
import { cn } from "@/lib/utils";
import { usePreferences } from "./Preferences";
import { SettingsGroup, SettingsRow } from "./SettingsControls";
import {
  availableShortcuts,
  binding,
  closeWindowShortcut,
  defaultShortcut,
  fileFindShortcut,
  fileSaveShortcut,
  formatShortcut,
  isDesktop,
  isMac,
  pressedShortcut,
  quitShortcut,
  reservedShortcut,
  shortcutConflicts,
  shortcutGroupOrder,
  shortcutSpecMap,
  shortcutWhen,
  shortcutWhenPreset,
  tabNumberRange,
  webInterceptWarning,
  whenPresets,
  type ShortcutGroupId,
  type ShortcutOverrides,
  type ShortcutWhenOverrides,
  type WhenPreset,
  type WorkspaceShortcut,
} from "./shortcuts";

type ShortcutRow = {
  label: string;
  keys: string;
  rawKey?: string;
  command?: WorkspaceShortcut;
  terminalRelated?: boolean;
};

type ShortcutFilter = "all" | "modified" | "unassigned" | "terminal";
const filterOptions: readonly ShortcutFilter[] = [
  "all",
  "modified",
  "unassigned",
  "terminal",
];

const groupTitleKeys: Record<ShortcutGroupId, string> = {
  search: "settings.shortcutGroup.search",
  composer: "settings.shortcutGroup.composer",
  workspace: "settings.shortcutGroup.workspace",
  tabs: "settings.shortcutGroup.tabs",
  navigation: "settings.shortcutGroup.navigation",
};

export function shortcutGroups(
  overrides: ShortcutOverrides,
  whenOverrides?: ShortcutWhenOverrides,
) {
  const availableSet = new Set(availableShortcuts);
  function row(command: WorkspaceShortcut): ShortcutRow {
    const shortcut = binding(overrides, command, whenOverrides);
    const spec = shortcutSpecMap[command];
    return {
      label: `settings.shortcut.${command}`,
      keys: shortcut ? formatShortcut(shortcut) : "",
      rawKey: shortcut,
      command,
      terminalRelated: spec.terminalRelated,
    };
  }
  const dynamicGroups = shortcutGroupOrder
    .map((groupId) => {
      const rows = availableShortcuts
        .filter(
          (command) =>
            availableSet.has(command) &&
            shortcutSpecMap[command].group === groupId,
        )
        .map(row);
      if (groupId === "tabs" && isDesktop) {
        rows.push({ label: "settings.jumpTab", keys: tabNumberRange });
      }
      return { title: groupTitleKeys[groupId], rows };
    })
    .filter((group) => group.rows.length > 0);

  return [
    ...dynamicGroups,
    {
      title: "settings.files",
      rows: [
        { label: "settings.findFile", keys: formatShortcut(fileFindShortcut) },
        { label: "settings.saveFile", keys: formatShortcut(fileSaveShortcut) },
      ],
    },
    ...(isDesktop
      ? [
          {
            title: "settings.windowShortcuts",
            rows: [
              {
                label: "settings.closeWindow",
                keys: formatShortcut(closeWindowShortcut),
              },
              ...(isMac
                ? [
                    {
                      label: "settings.quitApp",
                      keys: formatShortcut(quitShortcut),
                    },
                  ]
                : []),
            ],
          },
        ]
      : []),
  ] satisfies { title: string; rows: ShortcutRow[] }[];
}

function isCommandModified(
  command: WorkspaceShortcut,
  overrides: ShortcutOverrides,
  whenOverrides: ShortcutWhenOverrides,
) {
  return (
    Object.hasOwn(overrides, command) ||
    shortcutWhenPreset(whenOverrides, command) !== "default"
  );
}

function contextTagKey(
  command: WorkspaceShortcut,
  whenOverrides: ShortcutWhenOverrides,
) {
  const preset = shortcutWhenPreset(whenOverrides, command);
  if (preset !== "default") return `settings.whenPreset.${preset}`;
  return `settings.whenTag.${shortcutSpecMap[command].contextTag}`;
}

export function ShortcutSettings({
  groups,
}: {
  groups: ReturnType<typeof shortcutGroups>;
}) {
  const { t } = useTranslation();
  const {
    preferences: { shortcutOverrides, shortcutWhenOverrides },
    updatePreferences,
  } = usePreferences();
  const [search, setSearch] = useState("");
  const [filter, setFilter] = useState<ShortcutFilter>("all");

  const modifiedCount = useMemo(
    () =>
      availableShortcuts.filter((command) =>
        isCommandModified(command, shortcutOverrides, shortcutWhenOverrides),
      ).length,
    [shortcutOverrides, shortcutWhenOverrides],
  );

  const sharedCommands = useMemo(() => {
    const counts = new Map<string, number>();
    for (const command of availableShortcuts) {
      const bound = binding(shortcutOverrides, command, shortcutWhenOverrides);
      if (!bound) continue;
      counts.set(bound, (counts.get(bound) ?? 0) + 1);
    }
    return new Set(
      availableShortcuts.filter((command) => {
        const bound = binding(shortcutOverrides, command, shortcutWhenOverrides);
        return Boolean(bound && (counts.get(bound) ?? 0) > 1);
      }),
    );
  }, [shortcutOverrides, shortcutWhenOverrides]);

  const query = search.trim().toLocaleLowerCase();
  const filteredGroups = useMemo(
    () =>
      groups
        .map((group) => {
          const groupTitle = t(group.title);
          const rows = group.rows.filter((row) => {
            const { command } = row;
            if (filter === "modified") {
              if (
                !command ||
                !isCommandModified(
                  command,
                  shortcutOverrides,
                  shortcutWhenOverrides,
                )
              )
                return false;
            } else if (filter === "unassigned") {
              if (!command || row.rawKey) return false;
            } else if (filter === "terminal") {
              if (!row.terminalRelated) return false;
            }
            if (!query) return true;
            const label = t(row.label);
            const tag = command
              ? t(contextTagKey(command, shortcutWhenOverrides))
              : "";
            const whenExpr = command
              ? shortcutWhen(command, shortcutWhenOverrides)
              : "";
            const desc =
              command && shortcutSpecMap[command].descriptionKey
                ? t(shortcutSpecMap[command].descriptionKey!)
                : "";
            return [
              groupTitle,
              label,
              desc,
              tag,
              whenExpr,
              command ?? "",
              row.rawKey ?? "",
              row.keys,
            ].some((value) => value.toLocaleLowerCase().includes(query));
          });
          return { ...group, rows };
        })
        .filter((group) => group.rows.length > 0),
    [groups, filter, query, shortcutOverrides, shortcutWhenOverrides, t],
  );

  function resetOne(command: WorkspaceShortcut) {
    const nextOverrides = { ...shortcutOverrides };
    const nextWhen = { ...shortcutWhenOverrides };
    delete nextOverrides[command];
    delete nextWhen[command];
    try {
      updatePreferences({
        shortcutOverrides: nextOverrides,
        shortcutWhenOverrides: nextWhen,
      });
    } catch (error) {
      toast.error(String(error));
    }
  }

  function resetAll() {
    try {
      updatePreferences({
        shortcutOverrides: {},
        shortcutWhenOverrides: {},
      });
      toast.success(t("settings.shortcutsResetAllDone"));
    } catch (error) {
      toast.error(String(error));
    }
  }

  return (
    <div className="flex flex-col gap-6">
      <div className="flex flex-wrap items-center gap-2.5">
        <InputGroup className="min-w-52 flex-1">
          <InputGroupAddon>
            <Search aria-hidden="true" />
          </InputGroupAddon>
          <InputGroupInput
            value={search}
            onChange={(event) => setSearch(event.target.value)}
            placeholder={t("settings.shortcutsSearchPlaceholder")}
            aria-label={t("settings.shortcutsSearchPlaceholder")}
          />
          {search && (
            <InputGroupAddon align="inline-end">
              <InputGroupButton
                variant="ghost"
                size="icon-xs"
                aria-label={t("settings.shortcutsClearSearch")}
                onClick={() => setSearch("")}
              >
                <X aria-hidden="true" />
              </InputGroupButton>
            </InputGroupAddon>
          )}
        </InputGroup>
        <ToggleGroup
          type="single"
          variant="segmented"
          size="sm"
          value={filter}
          aria-label={t("settings.shortcutsFilter")}
          onValueChange={(value) => {
            if (value) setFilter(value as ShortcutFilter);
          }}
        >
          {filterOptions.map((option) => (
            <ToggleGroupItem key={option} value={option}>
              {t(`settings.shortcutsFilter.${option}`)}
            </ToggleGroupItem>
          ))}
        </ToggleGroup>
        {modifiedCount > 0 && (
          <Button
            type="button"
            variant="outline"
            size="sm"
            onClick={resetAll}
          >
            <RotateCcw data-icon="inline-start" aria-hidden="true" />
            <span>
              {t("settings.shortcutsResetAll", { count: modifiedCount })}
            </span>
          </Button>
        )}
      </div>

      {!isDesktop && (
        <p className="rounded-xl border border-(--status-attention)/25 bg-(--status-attention)/8 px-3.5 py-2.5 text-xs leading-relaxed text-foreground">
          {t("settings.shortcutsWebNotice")}
        </p>
      )}

      {filteredGroups.length === 0 ? (
        <Empty className="panel-surface py-10">
          <EmptyHeader>
            <EmptyTitle>{t("settings.shortcutsEmpty")}</EmptyTitle>
          </EmptyHeader>
        </Empty>
      ) : (
        filteredGroups.map(({ title, rows }) => (
          <SettingsGroup key={title} title={t(title)}>
            {rows.map(({ label, keys, rawKey, command }: ShortcutRow) => {
              if (!command) {
                return (
                  <SettingsRow key={label} title={t(label)}>
                    <kbd>{keys}</kbd>
                  </SettingsRow>
                );
              }
              const spec = shortcutSpecMap[command];
              const modified = isCommandModified(
                command,
                shortcutOverrides,
                shortcutWhenOverrides,
              );
              const shared = sharedCommands.has(command);
              const webWarn = webInterceptWarning(rawKey);
              const whenExpr = shortcutWhen(command, shortcutWhenOverrides);
              const tagText = t(contextTagKey(command, shortcutWhenOverrides));
              const descText = spec.descriptionKey
                ? t(spec.descriptionKey)
                : undefined;

              return (
                <SettingsRow
                  key={command}
                  title={
                    <span className="flex flex-wrap items-center gap-1.5">
                      <span>{t(label)}</span>
                      {modified && (
                        <span
                          className="size-1.5 rounded-full bg-foreground/55"
                          title={t("settings.shortcutModified")}
                          aria-label={t("settings.shortcutModified")}
                        />
                      )}
                      <span className="inline-flex h-4.5 items-center rounded-[5px] bg-control-hover px-1.5 text-[11px] font-medium text-muted-foreground">
                        {tagText}
                      </span>
                      {shared && (
                        <span
                          className="inline-flex h-4.5 items-center rounded-[5px] bg-(--status-positive)/12 px-1.5 text-[11px] font-medium text-(--status-positive)"
                          title={t("settings.shortcutSharedDisjointHint")}
                        >
                          {t("settings.shortcutSharedDisjoint")}
                        </span>
                      )}
                      {webWarn && (
                        <span className="inline-flex h-4.5 items-center rounded-[5px] bg-(--status-attention)/12 px-1.5 text-[11px] font-medium text-(--status-attention)">
                          {t("settings.shortcutWebIntercept")}
                        </span>
                      )}
                    </span>
                  }
                  description={
                    <span className="flex flex-wrap items-baseline gap-x-1.5 gap-y-0.5">
                      {descText && <span>{descText} ·</span>}
                      <code className="font-mono text-[11px] opacity-85">
                        when: {whenExpr}
                      </code>
                    </span>
                  }
                >
                  {modified && (
                    <Button
                      type="button"
                      variant="ghost"
                      size="xs"
                      className="text-muted-foreground hover:text-foreground"
                      onClick={() => resetOne(command)}
                    >
                      {t("settings.resetShortcut")}
                    </Button>
                  )}
                  <EditShortcut
                    command={command}
                    label={t(label)}
                    keys={keys}
                  />
                </SettingsRow>
              );
            })}
          </SettingsGroup>
        ))
      )}
    </div>
  );
}

function EditShortcut({
  command,
  label,
  keys,
}: {
  command: WorkspaceShortcut;
  label: string;
  keys: string;
}) {
  const { t } = useTranslation();
  const {
    preferences: { shortcutOverrides, shortcutWhenOverrides },
    updatePreferences,
  } = usePreferences();
  const [open, setOpen] = useState(false);
  const [draftKey, setDraftKey] = useState<string | null>(null);
  const [draftPreset, setDraftPreset] = useState<WhenPreset>("default");

  const fallbackDefault = defaultShortcut(command) ?? null;

  function openDialog(next: boolean) {
    if (next) {
      const current = binding(shortcutOverrides, command, shortcutWhenOverrides);
      setDraftKey(current ?? null);
      setDraftPreset(shortcutWhenPreset(shortcutWhenOverrides, command));
    }
    setOpen(next);
  }

  const draftWhen = shortcutWhen(command, shortcutWhenOverrides, draftPreset);
  const validation = useMemo(() => {
    if (!draftKey) return { ok: true as const, kind: null as null, text: "" };
    if (reservedShortcut(draftKey, command)) {
      return {
        ok: false as const,
        kind: "error" as const,
        text: t("settings.shortcutReserved"),
      };
    }
    const { blocking, disjoint } = shortcutConflicts(
      command,
      draftKey,
      draftWhen,
      shortcutOverrides,
      shortcutWhenOverrides,
    );
    if (blocking.length > 0) {
      return {
        ok: false as const,
        kind: "error" as const,
        text: t("settings.shortcutConflictContextual", {
          command: t(`settings.shortcut.${blocking[0]}`),
        }),
      };
    }
    if (disjoint.length > 0) {
      return {
        ok: true as const,
        kind: "ok" as const,
        text: t("settings.shortcutDisjointAllowed", {
          command: t(`settings.shortcut.${disjoint[0]}`),
        }),
      };
    }
    if (webInterceptWarning(draftKey)) {
      return {
        ok: true as const,
        kind: "warn" as const,
        text: t("settings.shortcutWebInterceptDetail", {
          keys: formatShortcut(draftKey),
        }),
      };
    }
    return { ok: true as const, kind: null as null, text: "" };
  }, [
    command,
    draftKey,
    draftWhen,
    shortcutOverrides,
    shortcutWhenOverrides,
    t,
  ]);

  function save() {
    if (!validation.ok) return;
    const nextOverrides: ShortcutOverrides = { ...shortcutOverrides };
    if (draftKey === fallbackDefault) {
      delete nextOverrides[command];
    } else {
      nextOverrides[command] = draftKey;
    }
    const nextWhen: ShortcutWhenOverrides = { ...shortcutWhenOverrides };
    if (draftPreset === "default") {
      delete nextWhen[command];
    } else {
      nextWhen[command] = draftPreset;
    }
    try {
      updatePreferences({
        shortcutOverrides: nextOverrides,
        shortcutWhenOverrides: nextWhen,
      });
      setOpen(false);
    } catch (error) {
      toast.error(String(error));
    }
  }

  const displayKeys = keys || t("settings.shortcutUnassigned");
  const isAtDefault =
    draftKey === fallbackDefault && draftPreset === "default";

  return (
    <Dialog open={open} onOpenChange={openDialog}>
      <DialogTrigger asChild>
        <Button
          type="button"
          variant="outline"
          size="sm"
          className={cn(
            !keys && "border-dashed text-muted-foreground hover:text-foreground",
          )}
          aria-label={t("settings.editShortcut", { label, keys: displayKeys })}
        >
          <span>{displayKeys}</span>
          <Pencil aria-hidden="true" className="text-muted-foreground" />
        </Button>
      </DialogTrigger>
      <DialogContent
        className="sm:max-w-[28rem]"
        onKeyDownCapture={(event) => {
          const shortcut = pressedShortcut(event.nativeEvent);
          if (!shortcut) return;
          event.preventDefault();
          event.stopPropagation();
          setDraftKey(shortcut);
        }}
      >
        <DialogHeader>
          <DialogTitle>{label}</DialogTitle>
          <DialogDescription>
            {t("settings.shortcutDefaultInfo", {
              id: command,
              keys: fallbackDefault
                ? formatShortcut(fallbackDefault)
                : t("settings.shortcutUnassigned"),
            })}
          </DialogDescription>
        </DialogHeader>

        <div className="flex flex-col gap-4">
          <div
            className="flex min-h-17 flex-col items-center justify-center gap-1 rounded-xl border border-foreground/25 bg-(--panel-background) px-4 py-3 text-center"
            aria-live="polite"
          >
            <span className="text-lg font-semibold tracking-wide text-foreground">
              {draftKey
                ? formatShortcut(draftKey)
                : t("settings.shortcutUnassigned")}
            </span>
            <span className="text-xs text-muted-foreground">
              {t("settings.pressShortcut")}
            </span>
          </div>

          <div className="flex flex-col gap-1.5">
            <span className="text-xs font-medium text-foreground">
              {t("settings.whenScopeLabel")}
            </span>
            <ToggleGroup
              type="single"
              variant="outline"
              size="sm"
              spacing={1}
              className="flex-wrap"
              value={draftPreset}
              aria-label={t("settings.whenScopeLabel")}
              onValueChange={(value) => {
                if (value) setDraftPreset(value as WhenPreset);
              }}
            >
              {whenPresets.map((preset) => (
                <ToggleGroupItem key={preset} value={preset}>
                  {t(`settings.whenPreset.${preset}`)}
                </ToggleGroupItem>
              ))}
            </ToggleGroup>
            <code className="rounded-md border bg-(--panel-background) px-2.5 py-1.5 font-mono text-[11px] text-muted-foreground">
              when: {draftWhen}
            </code>
          </div>

          {validation.kind && (
            <p
              role={validation.kind === "error" ? "alert" : "status"}
              className={cn(
                "rounded-lg px-3 py-2 text-xs leading-relaxed",
                validation.kind === "error" &&
                  "bg-destructive/10 text-destructive",
                validation.kind === "ok" &&
                  "bg-(--status-positive)/10 text-(--status-positive)",
                validation.kind === "warn" &&
                  "bg-(--status-attention)/10 text-(--status-attention)",
              )}
            >
              {validation.text}
            </p>
          )}
        </div>

        <DialogFooter className="flex-row flex-wrap items-center justify-between gap-2 sm:justify-between">
          <div className="flex items-center gap-2">
            {draftKey && (
              <Button
                type="button"
                variant="outline"
                size="sm"
                className="text-destructive hover:text-destructive"
                onClick={() => setDraftKey(null)}
              >
                {t("settings.unassignShortcut")}
              </Button>
            )}
            {!isAtDefault && (
              <Button
                type="button"
                variant="outline"
                size="sm"
                onClick={() => {
                  setDraftKey(fallbackDefault);
                  setDraftPreset("default");
                }}
              >
                {t("settings.resetShortcut")}
              </Button>
            )}
          </div>
          <div className="flex items-center gap-2">
            <Button
              type="button"
              variant="outline"
              size="sm"
              onClick={() => setOpen(false)}
            >
              {t("common.cancel")}
            </Button>
            <Button
              type="button"
              size="sm"
              disabled={!validation.ok}
              onClick={save}
            >
              {t("common.save")}
            </Button>
          </div>
        </DialogFooter>
      </DialogContent>
    </Dialog>
  );
}
