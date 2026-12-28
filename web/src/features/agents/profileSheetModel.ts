import type {
  Agent,
  ChangeAction,
  ChangeActionMode,
  Project,
  Root,
  Skill,
  SkillSource,
} from "../../api/types.gen.ts";
import { effectiveChangeActionMode } from "../diff/changeActionsLogic.ts";

export type ProfileSkillOrigin = "scope" | "user" | "extra" | "disabled";

export interface UnifiedProfileSkill {
  key: string;
  name: string;
  origin: ProfileSkillOrigin;
  enabled: boolean;
  path?: string;
  description?: string;
  attachedPath?: string;
  unavailable?: boolean;
  disableModelInvocation?: boolean;
  diagnosticMessage?: string;
}

export interface ProjectOwnedSnapshot {
  roots: Root[];
  primaryRootId: string;
  worktreeSetup?: Record<string, string>;
  worktreeSyncLocalEnv?: boolean;
  changeActions?: ChangeAction[];
}

function baseName(rawPath: string): string {
  const trimmed = rawPath.replace(/[\\/]+$/, "");
  const index = Math.max(trimmed.lastIndexOf("/"), trimmed.lastIndexOf("\\"));
  return index >= 0 ? trimmed.slice(index + 1) : trimmed;
}

export function mergeProfileSkills({
  sources,
  attachedPaths,
  disabledNames,
  library,
}: {
  sources: readonly SkillSource[] | undefined;
  attachedPaths: readonly string[];
  disabledNames: readonly string[];
  library?: readonly Skill[];
}): UnifiedProfileSkill[] {
  const disabledSet = new Set(disabledNames.map((name) => name.toLowerCase()));
  const byKey = new Map<string, UnifiedProfileSkill>();

  for (const source of sources ?? []) {
    const origin: ProfileSkillOrigin = source.scopeRootId ? "scope" : "user";
    for (const skill of source.skills) {
      const key = skill.name.toLowerCase();
      const existing = byKey.get(key);
      // Prefer scope origin over user origin when duplicate names exist.
      if (!existing || (existing.origin === "user" && origin === "scope")) {
        const diag = (skill.diagnostics ?? [])
          .filter((d) => d.code !== "name_collision")
          .map((d) => d.message)
          .join("\n");
        byKey.set(key, {
          key,
          name: skill.name,
          origin,
          enabled: !disabledSet.has(key),
          path: skill.path,
          description: skill.description,
          disableModelInvocation: skill.disableModelInvocation || undefined,
          diagnosticMessage: diag || undefined,
        });
      }
    }
  }

  for (const path of attachedPaths) {
    const match = library?.find((item) => item.path === path);
    const name = match?.name ?? baseName(path);
    const key = name.toLowerCase();
    const existing = byKey.get(key);
    const matchDiag = (match?.diagnostics ?? [])
      .filter((d) => d.code !== "name_collision")
      .map((d) => d.message)
      .join("\n");
    byKey.set(key, {
      key,
      name: existing?.name ?? name,
      origin: "extra",
      enabled: !disabledSet.has(key),
      path,
      description: match?.description ?? existing?.description,
      attachedPath: path,
      unavailable: match ? !match.available : false,
      disableModelInvocation:
        match?.disableModelInvocation || existing?.disableModelInvocation || undefined,
      diagnosticMessage: matchDiag || existing?.diagnosticMessage || undefined,
    });
  }

  for (const name of disabledNames) {
    const key = name.toLowerCase();
    if (!byKey.has(key)) {
      byKey.set(key, {
        key,
        name,
        origin: "disabled",
        enabled: false,
      });
    }
  }

  const order: Record<ProfileSkillOrigin, number> = {
    extra: 0,
    scope: 1,
    user: 2,
    disabled: 3,
  };
  return [...byKey.values()].sort((a, b) => {
    if (a.enabled !== b.enabled) return a.enabled ? -1 : 1;
    if (order[a.origin] !== order[b.origin])
      return order[a.origin] - order[b.origin];
    return a.name.localeCompare(b.name);
  });
}

export function toggleDisabledSkillName(
  disabledNames: readonly string[],
  name: string,
  enabled: boolean,
): string[] {
  const key = name.toLowerCase();
  const without = disabledNames.filter((item) => item.toLowerCase() !== key);
  return enabled ? without : [...without, name];
}

export function normalizeWorktreeSetup(
  setup?: Record<string, string>,
): Record<string, string> {
  return Object.fromEntries(
    Object.entries(setup ?? {})
      .map(([repo, cmd]) => [repo, cmd.trim()] as const)
      .filter(([, cmd]) => cmd !== "")
      .sort(([a], [b]) => a.localeCompare(b)),
  );
}

export function normalizeChangeActionList(
  actions?: readonly ChangeAction[],
): Array<{
  id: string;
  label: string;
  prompt: string;
  mode: ChangeActionMode;
  enabled: boolean;
}> {
  return (actions ?? []).map((item) => ({
    id: item.id,
    label: item.label.trim(),
    prompt: item.prompt.trim(),
    mode: effectiveChangeActionMode(item.mode),
    enabled: !!item.enabled,
  }));
}

export function projectContentSignature(
  project: Project,
  formatPath: (raw: string) => string,
): string {
  return JSON.stringify({
    id: project.id,
    name: project.name.trim(),
    primaryRootId: project.primaryRootId,
    roots: project.roots.map((root) => ({
      id: root.id,
      path: formatPath(root.path.trim()),
    })),
    worktreeSetup: normalizeWorktreeSetup(project.worktreeSetup),
    worktreeSyncLocalEnv: project.worktreeSyncLocalEnv !== false,
    changeActions: normalizeChangeActionList(project.changeActions),
  });
}

export function snapshotProjectFields(
  source: Pick<
    Project,
    | "roots"
    | "primaryRootId"
    | "worktreeSetup"
    | "worktreeSyncLocalEnv"
    | "changeActions"
  >,
): ProjectOwnedSnapshot {
  return {
    roots: source.roots.map((root) => ({ ...root })),
    primaryRootId: source.primaryRootId,
    worktreeSetup: source.worktreeSetup
      ? { ...source.worktreeSetup }
      : undefined,
    worktreeSyncLocalEnv: source.worktreeSyncLocalEnv,
    changeActions: source.changeActions
      ? source.changeActions.map((item) => ({ ...item }))
      : undefined,
  };
}

export function applyProjectToAgent(agent: Agent, project: Project): Agent {
  if (agent.profile.projectId !== project.id) return agent;
  const copy = snapshotProjectFields(project);
  return {
    ...agent,
    profile: {
      ...agent.profile,
      ...copy,
    },
  };
}

export function countActiveSetupCommands(
  setup?: Record<string, string>,
): number {
  return Object.values(setup ?? {}).filter((cmd) => cmd.trim() !== "").length;
}
