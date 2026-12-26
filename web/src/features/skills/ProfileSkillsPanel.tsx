import { useMemo, useState } from "react";
import { useQuery } from "@tanstack/react-query";
import { Command } from "cmdk";
import {
  ChevronDown,
  ChevronRight,
  FileText,
  Folder,
  FolderOpen,
  Plus,
  Search,
  X,
} from "lucide-react";
import { useTranslation } from "react-i18next";
import { toast } from "sonner";
import type { Skill } from "@/api/types.gen";
import { ErrorNotice, Loading } from "@/components/common";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import {
  InputGroup,
  InputGroupAddon,
  InputGroupInput,
} from "@/components/ui/input-group";
import {
  Popover,
  PopoverContent,
  PopoverTrigger,
} from "@/components/ui/popover";
import { Switch } from "@/components/ui/switch";
import { ToggleGroup, ToggleGroupItem } from "@/components/ui/toggle-group";
import {
  mergeProfileSkills,
  toggleDisabledSkillName,
} from "@/features/agents/profileSheetModel";
import { directoryName, displayPath } from "@/lib/paths";
import { cn } from "@/lib/utils";
import { SkillDialog } from "./SkillDialog";
import { skillGroup, skillsQuery, type useSkillSources } from "./skillsQuery";
import "./skills.css";

type SkillFilter = "all" | "enabled" | "extra" | "disabled";

const COLLAPSED_SKILL_LIMIT = 10;
const COLLAPSE_SKILL_THRESHOLD = 12;

export function ProfileSkillsPanel({
  sectionId,
  attachedPaths,
  disabledNames,
  sources,
  supported,
  skillContext,
  homeDir,
  disabled,
  onAttachedChange,
  onDisabledChange,
}: {
  sectionId?: string;
  attachedPaths: string[];
  disabledNames: string[];
  sources: ReturnType<typeof useSkillSources>;
  supported: boolean;
  skillContext?: boolean;
  homeDir: string;
  disabled?: boolean;
  onAttachedChange: (paths: string[]) => void;
  onDisabledChange: (names: string[]) => void;
}) {
  const { t } = useTranslation();
  const [search, setSearch] = useState("");
  const [filter, setFilter] = useState<SkillFilter>("all");
  const [expanded, setExpanded] = useState(false);
  const [sourcesOpen, setSourcesOpen] = useState(false);
  const [pickerOpen, setPickerOpen] = useState(false);
  const [addingDirectory, setAddingDirectory] = useState(false);

  const library = useQuery({
    ...skillsQuery,
    enabled: pickerOpen || attachedPaths.length > 0,
  });

  const unified = useMemo(
    () =>
      mergeProfileSkills({
        sources: sources.data,
        attachedPaths,
        disabledNames,
        library: library.data,
      }),
    [sources.data, attachedPaths, disabledNames, library.data],
  );

  const enabledCount = unified.filter((item) => item.enabled).length;
  const disabledCount = unified.length - enabledCount;
  const extraCount = attachedPaths.length;
  const sourceCount = sources.data?.length ?? 0;

  const filtered = useMemo(() => {
    const q = search.trim().toLowerCase();
    return unified.filter((item) => {
      if (filter === "enabled" && !item.enabled) return false;
      if (filter === "disabled" && item.enabled) return false;
      if (filter === "extra" && !item.attachedPath) return false;
      if (!q) return true;
      const originLabel = t(`skills.originShort.${item.origin}`).toLowerCase();
      return (
        item.name.toLowerCase().includes(q) ||
        originLabel.includes(q) ||
        (item.description ?? "").toLowerCase().includes(q) ||
        (item.path ?? "").toLowerCase().includes(q)
      );
    });
  }, [unified, filter, search, t]);

  const searching = search.trim().length > 0;
  const collapsible = !searching && filtered.length > COLLAPSE_SKILL_THRESHOLD;
  const visibleSkills =
    collapsible && !expanded
      ? filtered.slice(0, COLLAPSED_SKILL_LIMIT)
      : filtered;
  const hiddenCount = filtered.length - visibleSkills.length;

  const attachedNames = new Set(attachedPaths.map(directoryName));
  const pickerChoices =
    library.data?.filter(
      (skill) =>
        skill.available && !attachedNames.has(directoryName(skill.path)),
    ) ?? [];

  const attachSkill = (skill: Skill) => {
    const name = directoryName(skill.path);
    if (attachedNames.has(name)) {
      toast.info(t("skills.alreadyAttached", { name }));
      return;
    }
    onAttachedChange([...attachedPaths, skill.path]);
    setPickerOpen(false);
  };

  const sourceGroups = [
    {
      title: t("skills.userSources"),
      list: sources.data?.filter((item) => !item.scopeRootId),
    },
    {
      title: t("skills.scopeSources"),
      list: sources.data?.filter((item) => item.scopeRootId),
    },
  ];

  return (
    <section
      id={sectionId}
      className="profile-section"
      aria-labelledby={sectionId ? `${sectionId}-heading` : undefined}
    >
      <div className="profile-section-head">
        <div className="profile-section-title-group">
          <h3
            id={sectionId ? `${sectionId}-heading` : undefined}
            className="profile-section-title"
          >
            {t("profile.skills")}
          </h3>
          {supported && !sources.isPending && (
            <span className="profile-section-sub tabular-nums">
              {extraCount > 0
                ? t("skills.summaryLine", {
                    enabled: enabledCount,
                    extra: extraCount,
                    disabled: disabledCount,
                  })
                : t("skills.summaryLineCompact", {
                    enabled: enabledCount,
                    disabled: disabledCount,
                  })}
            </span>
          )}
        </div>
        {supported && (
          <Button
            type="button"
            variant="ghost"
            size="sm"
            aria-expanded={sourcesOpen}
            className="profile-sources-btn"
            onClick={() => setSourcesOpen((prev) => !prev)}
          >
            <span>{t("skills.discoveryDirs", { count: sourceCount })}</span>
            <ChevronRight
              className={cn(
                "size-3.5 transition-transform duration-150",
                sourcesOpen && "rotate-90",
              )}
            />
          </Button>
        )}
      </div>

      <div className="profile-panel panel-surface">
        {!supported ? (
          <div className="profile-panel-block">
            <p className="profile-note">{t("skills.unsupported")}</p>
          </div>
        ) : (
          <>
            <div className="profile-skills-toolbar">
              <InputGroup className="profile-skills-search">
                <InputGroupAddon>
                  <Search className="size-3.5" />
                </InputGroupAddon>
                <InputGroupInput
                  aria-label={t("skills.search")}
                  placeholder={t("skills.filterPlaceholder")}
                  value={search}
                  onChange={(event) => setSearch(event.target.value)}
                />
              </InputGroup>
              <ToggleGroup
                type="single"
                variant="segmented"
                size="sm"
                value={filter}
                aria-label={t("skills.statusFilter")}
                onValueChange={(value) => {
                  if (
                    value === "all" ||
                    value === "enabled" ||
                    value === "extra" ||
                    value === "disabled"
                  ) {
                    setFilter(value);
                    setExpanded(false);
                  }
                }}
              >
                <ToggleGroupItem value="all">
                  {t("skills.filterAll")}
                </ToggleGroupItem>
                <ToggleGroupItem value="enabled">
                  {t("skills.filterEnabled")}
                </ToggleGroupItem>
                <ToggleGroupItem value="extra">
                  {t("skills.filterExtra")}
                </ToggleGroupItem>
                <ToggleGroupItem value="disabled">
                  {t("skills.filterDisabled")}
                </ToggleGroupItem>
              </ToggleGroup>
              <Popover open={pickerOpen} onOpenChange={setPickerOpen}>
                <PopoverTrigger asChild>
                  <Button
                    type="button"
                    variant="outline"
                    size="sm"
                    disabled={disabled}
                  >
                    <Plus data-icon="inline-start" />
                    {t("profile.addSkill")}
                  </Button>
                </PopoverTrigger>
                <PopoverContent
                  align="end"
                  className="skills-picker"
                  aria-label={t("profile.addSkill")}
                  onCloseAutoFocus={(event) =>
                    addingDirectory && event.preventDefault()
                  }
                >
                  <Command label={t("skills.search")} loop>
                    <InputGroup>
                      <InputGroupAddon>
                        <Search />
                      </InputGroupAddon>
                      <Command.Input asChild>
                        <InputGroupInput
                          aria-label={t("skills.search")}
                          placeholder={t("skills.search")}
                        />
                      </Command.Input>
                    </InputGroup>
                    {library.isPending ? (
                      <Loading />
                    ) : library.error ? (
                      <ErrorNotice
                        error={library.error}
                        retry={() => void library.refetch()}
                      />
                    ) : (
                      <Command.List>
                        <Command.Empty>{t("skills.noMatching")}</Command.Empty>
                        {pickerChoices.map((skill) => (
                          <Command.Item
                            key={skill.id}
                            value={skill.id}
                            keywords={[
                              skill.name,
                              skill.description,
                              skill.path,
                            ]}
                            title={displayPath(skill.path, homeDir)}
                            onSelect={() => attachSkill(skill)}
                          >
                            <FileText className="size-4 shrink-0 text-muted-foreground" />
                            <span className="min-w-0 flex-1 truncate">
                              {skill.name}
                            </span>
                            <small className="shrink-0 text-muted-foreground">
                              {t(skillGroup(skill))}
                            </small>
                          </Command.Item>
                        ))}
                      </Command.List>
                    )}
                  </Command>
                  <Button
                    type="button"
                    variant="ghost"
                    size="sm"
                    className="mt-1 w-full justify-start"
                    onClick={() => {
                      setPickerOpen(false);
                      setAddingDirectory(true);
                    }}
                  >
                    <FolderOpen />
                    {t("skills.addDirectory")}
                  </Button>
                </PopoverContent>
              </Popover>
            </div>

            {sourcesOpen && (
              <div className="profile-skills-sources">
                {sources.error ? (
                  <ErrorNotice
                    error={sources.error}
                    retry={() => void sources.refetch()}
                  />
                ) : sources.isPending ? (
                  <Loading />
                ) : (
                  <div className="profile-skills-sources-grid">
                    {sourceGroups.map(({ title, list }) => (
                      <section
                        key={title}
                        aria-label={title}
                        className="grid gap-1 text-xs"
                      >
                        <h4 className="font-medium text-foreground">{title}</h4>
                        {!list?.length ? (
                          <p className="text-muted-foreground">
                            {t("skills.noSources")}
                          </p>
                        ) : (
                          <ul className="grid gap-1">
                            {list.map((source) => (
                              <li
                                key={source.path}
                                className="flex min-w-0 items-center gap-1.5 text-muted-foreground"
                              >
                                <Folder className="size-3 shrink-0" />
                                <span
                                  className="min-w-0 flex-1 truncate font-mono text-[11px]"
                                  title={source.path}
                                >
                                  {displayPath(source.path, homeDir)}
                                </span>
                                <span
                                  className="shrink-0 tabular-nums"
                                  aria-label={t("skills.sourceCount", {
                                    count: source.skills.length,
                                  })}
                                >
                                  {source.skills.length}
                                </span>
                              </li>
                            ))}
                          </ul>
                        )}
                      </section>
                    ))}
                  </div>
                )}
              </div>
            )}

            {sources.error ? (
              <div className="profile-panel-block">
                <ErrorNotice
                  error={sources.error}
                  retry={() => void sources.refetch()}
                />
              </div>
            ) : sources.isPending && unified.length === 0 ? (
              <div className="profile-panel-block">
                <Loading />
              </div>
            ) : unified.length === 0 ? (
              <div className="profile-panel-block">
                <p className="profile-note">{t("skills.emptyAll")}</p>
              </div>
            ) : filtered.length === 0 ? (
              <div className="profile-panel-block">
                <p className="profile-note">{t("skills.noMatching")}</p>
              </div>
            ) : (
              <div className="profile-skills-grid">
                {visibleSkills.map((item) => (
                  <div
                    key={item.key}
                    className={cn(
                      "profile-skill-cell",
                      !item.enabled && "is-disabled",
                    )}
                  >
                    <div className="profile-skill-meta">
                      <span
                        className="profile-skill-name font-mono"
                        title={
                          [
                            item.name,
                            item.description,
                            item.path ? displayPath(item.path, homeDir) : "",
                          ]
                            .filter(Boolean)
                            .join(" · ")
                        }
                      >
                        {item.name}
                      </span>
                      <Badge
                        variant={item.origin === "extra" ? "outline" : "secondary"}
                        className="h-[18px] px-1.5 text-[10px]"
                      >
                        {t(`skills.originShort.${item.origin}`)}
                      </Badge>
                      {item.disableModelInvocation && (
                        <Badge
                          variant="outline"
                          className="h-[18px] px-1.5 text-[10px] text-muted-foreground"
                        >
                          {t("skills.manualOnly")}
                        </Badge>
                      )}
                      {item.diagnosticMessage && (
                        <Badge
                          variant="outline"
                          className="h-[18px] px-1.5 text-[10px] text-(--status-attention)"
                          title={item.diagnosticMessage}
                        >
                          {t("skills.diagnosticBadge")}
                        </Badge>
                      )}
                      {item.unavailable && (
                        <span className="truncate text-[10.5px] text-muted-foreground">
                          {t("skills.unavailable")}
                        </span>
                      )}
                    </div>
                    <div className="flex shrink-0 items-center gap-1">
                      {item.attachedPath && (
                        <Button
                          type="button"
                          variant="ghost"
                          size="icon-xs"
                          disabled={disabled}
                          className="text-muted-foreground hover:text-destructive"
                          aria-label={t("profile.removeSkill")}
                          title={t("profile.removeSkill")}
                          onClick={() =>
                            onAttachedChange(
                              attachedPaths.filter(
                                (p) => p !== item.attachedPath,
                              ),
                            )
                          }
                        >
                          <X className="size-3" />
                        </Button>
                      )}
                      <Switch
                        size="sm"
                        checked={item.enabled}
                        disabled={disabled}
                        aria-label={
                          item.enabled
                            ? t("skills.toggleSkill", { name: item.name })
                            : t("skills.enable", { name: item.name })
                        }
                        onCheckedChange={(checked) =>
                          onDisabledChange(
                            toggleDisabledSkillName(
                              disabledNames,
                              item.name,
                              checked,
                            ),
                          )
                        }
                      />
                    </div>
                  </div>
                ))}
              </div>
            )}

            <div className="profile-panel-foot">
              <span className="profile-note">
                {t(skillContext ? "skills.contextHint" : "skills.unifiedHint")}
              </span>
              {collapsible && (
                <Button
                  type="button"
                  variant="ghost"
                  size="xs"
                  aria-expanded={expanded}
                  className="text-muted-foreground tabular-nums"
                  onClick={() => setExpanded((prev) => !prev)}
                >
                  <span>
                    {expanded
                      ? t("skills.collapseList")
                      : t("skills.showMore", { count: hiddenCount })}
                  </span>
                  <ChevronDown
                    className={cn(
                      "size-3.5 transition-transform duration-150",
                      expanded && "rotate-180",
                    )}
                  />
                </Button>
              )}
            </div>
          </>
        )}
      </div>

      {addingDirectory && (
        <SkillDialog
          mode="directory"
          homeDir={homeDir}
          onClose={() => setAddingDirectory(false)}
          onSaved={(skill) => {
            attachSkill(skill);
            setAddingDirectory(false);
          }}
        />
      )}
    </section>
  );
}
