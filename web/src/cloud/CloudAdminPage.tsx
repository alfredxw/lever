import { useCallback, useEffect, useMemo, useRef, useState } from "react";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { useTranslation } from "react-i18next";
import { cn } from "cn";
import { toast } from "sonner";
import {
  AlertTriangle,
  Ban,
  BarChart3,
  History,
  Laptop,
  Lock,
  RefreshCw,
  Search,
  Server,
  SlidersHorizontal,
  Smartphone,
  Sparkles,
  Unplug,
  Users,
  X,
} from "lucide-react";

import { SecondarySidebar } from "@/components/workbench/SecondarySidebar";
import { AccountAvatar } from "@/features/cloud/AccountAvatar";
import { formatCloudBytes } from "@/features/cloud/cloudStatusModel";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Checkbox } from "@/components/ui/checkbox";
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from "@/components/ui/dialog";
import { Input } from "@/components/ui/input";
import { Switch } from "@/components/ui/switch";
import { ToggleGroup, ToggleGroupItem } from "@/components/ui/toggle-group";

import {
  batchGrantAdminPlan,
  batchResetAdminUsage,
  disconnectAdminUserRelays,
  fetchAdminAuditLogs,
  fetchAdminOverview,
  fetchAdminPlans,
  fetchAdminReferrals,
  fetchAdminUserDetail,
  fetchAdminUsers,
  resetAdminUserUsage,
  setAdminAccountStatus,
  updateAdminPlanDefaults,
  updateAdminUserEntitlement,
  type AdminPlanConfig,
  type AdminUserRow,
} from "./cloudAdminApi";

type AdminSection = "overview" | "users" | "plans" | "audit";
type DurationPreset = "permanent" | "30d" | "90d" | "1y" | "custom";

const GIB = 1024 * 1024 * 1024;

function addDaysISO(days: number): string {
  const d = new Date();
  d.setUTCDate(d.getUTCDate() + days);
  return d.toISOString().slice(0, 10);
}

function formatDateYMD(iso?: string | null): string {
  if (!iso) return "";
  return iso.slice(0, 10);
}

function formatDateTimeShort(iso?: string | null): string {
  if (!iso) return "—";
  const d = new Date(iso);
  if (Number.isNaN(d.getTime())) return iso;
  return d.toLocaleString(undefined, {
    month: "2-digit",
    day: "2-digit",
    hour: "2-digit",
    minute: "2-digit",
  });
}

function isExpiringSoon(iso?: string | null): boolean {
  if (!iso) return false;
  const end = new Date(iso).getTime();
  if (Number.isNaN(end)) return false;
  const diffDays = Math.ceil((end - Date.now()) / 86_400_000);
  return diffDays >= 0 && diffDays <= 14;
}

function userUsedBytes(u: Pick<AdminUserRow, "usedBytesIn" | "usedBytesOut">): number {
  return (u.usedBytesIn ?? 0) + (u.usedBytesOut ?? 0);
}

function userUsagePct(u: Pick<AdminUserRow, "usedBytesIn" | "usedBytesOut" | "monthlyRelayBytes">): number {
  if (!u.monthlyRelayBytes || u.monthlyRelayBytes <= 0) return 0;
  return Math.round((userUsedBytes(u) / u.monthlyRelayBytes) * 100);
}

function bytesToGiBInput(bytes?: number | null): string {
  if (bytes == null || bytes < 0) return "";
  if (bytes === 0) return "0";
  const gib = bytes / GIB;
  return Number.isInteger(gib) ? String(gib) : gib.toFixed(1);
}

function resolvePeriodEnd(dur: DurationPreset, customDate: string): string | null {
  if (dur === "permanent") return null;
  if (dur === "30d") return addDaysISO(30);
  if (dur === "90d") return addDaysISO(90);
  if (dur === "1y") return addDaysISO(365);
  return customDate.trim() || null;
}

function PlanBadge({
  plan,
  provider,
}: {
  plan: string;
  provider?: string;
}) {
  const { t } = useTranslation();
  const normalized = plan.toLowerCase();
  const colorCls =
    normalized === "max"
      ? "bg-[#6c52a3]/12 text-[#6c52a3] dark:bg-[#b79aee]/15 dark:text-[#b79aee]"
      : normalized === "pro"
        ? "bg-[#3d5ea8]/12 text-[#3d5ea8] dark:bg-[#87a8f0]/15 dark:text-[#87a8f0]"
        : "bg-control-hover text-foreground/80";
  const srcLabel =
    provider === "stripe"
      ? ` · ${t("cloudAdmin.sourceStripe")}`
      : provider === "referral"
        ? ` · ${t("cloudAdmin.sourceReferral")}`
        : provider === "manual"
          ? ` · ${t("cloudAdmin.sourceManual")}`
          : "";
  return (
    <Badge
      variant="secondary"
      className={cn("h-5 rounded-[5px] px-1.5 text-[11px] font-medium", colorCls)}
    >
      {normalized.toUpperCase()}
      {srcLabel}
    </Badge>
  );
}

function UsageBar({ pct }: { pct: number }) {
  const clamped = Math.min(100, Math.max(0, pct));
  const fillCls =
    pct >= 100
      ? "bg-destructive"
      : pct >= 85
        ? "bg-(--status-attention)"
        : "bg-foreground/72";
  return (
    <div className="h-1 w-full overflow-hidden rounded-full bg-control-selected">
      <div
        className={cn("h-full rounded-full transition-all", fillCls)}
        style={{ width: `${clamped}%` }}
      />
    </div>
  );
}

function DeviceKindIcon({ platform, role }: { platform: string; role: string }) {
  if (platform === "ios" || platform === "android") {
    return <Smartphone className="size-3.5 shrink-0 text-muted-foreground" />;
  }
  if (role === "executor" || platform === "linux") {
    return <Server className="size-3.5 shrink-0 text-muted-foreground" />;
  }
  return <Laptop className="size-3.5 shrink-0 text-muted-foreground" />;
}

export interface CloudAdminPageProps {
  controlPlaneUrl: string;
  currentAccountId: string;
  getAccessToken: () => Promise<string>;
  sidebarOpen: boolean;
  onSidebarOpenChange: (open: boolean) => void;
}

export default function CloudAdminPage({
  controlPlaneUrl,
  currentAccountId,
  getAccessToken,
  sidebarOpen,
  onSidebarOpenChange,
}: CloudAdminPageProps) {
  const { t } = useTranslation();
  const qc = useQueryClient();

  const [section, setSection] = useState<AdminSection>("users");

  // Users table controls
  const [searchInput, setSearchInput] = useState("");
  const [debouncedSearch, setDebouncedSearch] = useState("");
  const [planFilter, setPlanFilter] = useState<"all" | "free" | "pro" | "max">("all");
  const [sourceFilter, setSourceFilter] = useState<"all" | "attention" | "manual" | "stripe" | "suspended">("all");
  const [sortField, setSortField] = useState<"usage" | "hosts" | "created">("usage");
  const [sortDir, setSortDir] = useState<"desc" | "asc">("desc");
  const [page, setPage] = useState(1);
  const [pageSize, setPageSize] = useState<12 | 25 | 50>(12);
  const [selectedIds, setSelectedIds] = useState<Set<string>>(() => new Set());
  const searchInputRef = useRef<HTMLInputElement>(null);

  // Audit pagination
  const [auditPage, setAuditPage] = useState(1);

  // Inspector drawer state
  const [drawerUserId, setDrawerUserId] = useState<string | null>(null);
  const [draftPlan, setDraftPlan] = useState<"free" | "pro" | "max">("free");
  const [draftDur, setDraftDur] = useState<DurationPreset>("permanent");
  const [draftCustomDate, setDraftCustomDate] = useState<string>(() => addDaysISO(90));
  const [draftOverrideOn, setDraftOverrideOn] = useState(false);
  const [draftOvGiB, setDraftOvGiB] = useState("");
  const [draftOvHosts, setDraftOvHosts] = useState("");
  const [draftOvDevices, setDraftOvDevices] = useState("");
  const [draftReason, setDraftReason] = useState("");
  const [draftStripeConfirmed, setDraftStripeConfirmed] = useState(false);

  // Single / batch grant dialog state
  const [grantDialogMode, setGrantDialogMode] = useState<"single" | "batch" | null>(null);
  const [modalSearch, setModalSearch] = useState("");
  const [debouncedModalSearch, setDebouncedModalSearch] = useState("");
  const [modalPickedUser, setModalPickedUser] = useState<AdminUserRow | null>(null);
  const [modalPlan, setModalPlan] = useState<"pro" | "max">("pro");
  const [modalDur, setModalDur] = useState<Exclude<DurationPreset, "custom">>("permanent");
  const [modalReason, setModalReason] = useState("");
  const [modalStripeConfirmed, setModalStripeConfirmed] = useState(false);

  // Plan editor local drafts keyed by plan id
  const [planDrafts, setPlanDrafts] = useState<
    Record<string, { gib: string; hosts: string; devices: string }>
  >({});

  useEffect(() => {
    const id = window.setTimeout(() => {
      setDebouncedSearch(searchInput.trim());
      setPage(1);
    }, 200);
    return () => window.clearTimeout(id);
  }, [searchInput]);

  useEffect(() => {
    const id = window.setTimeout(() => {
      setDebouncedModalSearch(modalSearch.trim());
    }, 180);
    return () => window.clearTimeout(id);
  }, [modalSearch]);

  // Keyboard shortcuts: "/" focuses search, Escape closes drawer
  useEffect(() => {
    const onKeyDown = (e: KeyboardEvent) => {
      if (e.key === "Escape" && !grantDialogMode && drawerUserId) {
        setDrawerUserId(null);
      } else if (
        e.key === "/" &&
        section === "users" &&
        !grantDialogMode &&
        !(e.target instanceof HTMLInputElement || e.target instanceof HTMLTextAreaElement)
      ) {
        e.preventDefault();
        searchInputRef.current?.focus();
      }
    };
    window.addEventListener("keydown", onKeyDown);
    return () => window.removeEventListener("keydown", onKeyDown);
  }, [section, drawerUserId, grantDialogMode]);

  const invalidateAdmin = useCallback(() => {
    void qc.invalidateQueries({ queryKey: ["cloud-admin"] });
    void qc.invalidateQueries({ queryKey: ["cloud-web:me"] });
  }, [qc]);

  const overviewQuery = useQuery({
    queryKey: ["cloud-admin", "overview", controlPlaneUrl],
    queryFn: async () => {
      const tok = await getAccessToken();
      return fetchAdminOverview(controlPlaneUrl, tok);
    },
    staleTime: 20_000,
  });

  const referralsOverviewQuery = useQuery({
    queryKey: ["cloud-admin", "referrals", controlPlaneUrl],
    enabled: section === "overview",
    queryFn: async () => {
      const tok = await getAccessToken();
      return fetchAdminReferrals(controlPlaneUrl, tok);
    },
    staleTime: 30_000,
  });

  const usersQuery = useQuery({
    queryKey: [
      "cloud-admin",
      "users",
      controlPlaneUrl,
      debouncedSearch,
      planFilter,
      sourceFilter,
      sortField,
      sortDir,
      page,
      pageSize,
    ],
    enabled: section === "users",
    queryFn: async () => {
      const tok = await getAccessToken();
      return fetchAdminUsers(controlPlaneUrl, tok, {
        q: debouncedSearch,
        plan: planFilter,
        filter: sourceFilter,
        sort: sortField,
        dir: sortDir,
        page,
        pageSize,
      });
    },
    placeholderData: (prev) => prev,
  });

  const userDetailQuery = useQuery({
    queryKey: ["cloud-admin", "user-detail", controlPlaneUrl, drawerUserId],
    enabled: Boolean(drawerUserId) && section === "users",
    queryFn: async () => {
      const tok = await getAccessToken();
      return fetchAdminUserDetail(controlPlaneUrl, tok, drawerUserId!);
    },
  });

  const plansQuery = useQuery({
    queryKey: ["cloud-admin", "plans", controlPlaneUrl],
    enabled: section === "plans" || Boolean(drawerUserId) || Boolean(grantDialogMode),
    queryFn: async () => {
      const tok = await getAccessToken();
      return fetchAdminPlans(controlPlaneUrl, tok);
    },
    staleTime: 30_000,
  });

  const auditQuery = useQuery({
    queryKey: ["cloud-admin", "audit", controlPlaneUrl, auditPage],
    enabled: section === "audit" || section === "overview",
    queryFn: async () => {
      const tok = await getAccessToken();
      return fetchAdminAuditLogs(controlPlaneUrl, tok, auditPage, 25);
    },
    placeholderData: (prev) => prev,
  });

  const modalSearchQuery = useQuery({
    queryKey: ["cloud-admin", "modal-search", controlPlaneUrl, debouncedModalSearch],
    enabled: grantDialogMode === "single",
    queryFn: async () => {
      const tok = await getAccessToken();
      return fetchAdminUsers(controlPlaneUrl, tok, {
        q: debouncedModalSearch,
        page: 1,
        pageSize: 6,
      });
    },
  });

  // Sync drawer editor fields when detail loads
  const hydratedUserIdRef = useRef<string | null>(null);
  useEffect(() => {
    const u = userDetailQuery.data?.user;
    if (!u) return;
    if (hydratedUserIdRef.current === `${u.id}:${u.plan}:${u.currentPeriodEnd ?? ""}:${u.hasOverride}`) {
      return;
    }
    hydratedUserIdRef.current = `${u.id}:${u.plan}:${u.currentPeriodEnd ?? ""}:${u.hasOverride}`;
    const p = (u.plan === "pro" || u.plan === "max" ? u.plan : "free") as "free" | "pro" | "max";
    setDraftPlan(p);
    setDraftDur(u.currentPeriodEnd ? "custom" : "permanent");
    setDraftCustomDate(formatDateYMD(u.currentPeriodEnd) || addDaysISO(90));
    setDraftOverrideOn(Boolean(u.hasOverride));
    setDraftOvGiB(bytesToGiBInput(u.overrideMonthlyRelayBytes));
    setDraftOvHosts(u.overrideMaxOnlineHosts != null ? String(u.overrideMaxOnlineHosts) : "");
    setDraftOvDevices(u.overrideMaxDevices != null ? String(u.overrideMaxDevices) : "");
    setDraftReason(u.grantNote ?? "");
    setDraftStripeConfirmed(false);
  }, [userDetailQuery.data]);

  // Sync plan drafts when plans load
  useEffect(() => {
    const list = plansQuery.data?.plans;
    if (!list) return;
    setPlanDrafts((prev) => {
      const next = { ...prev };
      for (const pl of list) {
        if (!next[pl.plan]) {
          next[pl.plan] = {
            gib: bytesToGiBInput(pl.monthlyRelayBytes),
            hosts: String(pl.maxOnlineHosts),
            devices: String(pl.maxDevices),
          };
        }
      }
      return next;
    });
  }, [plansQuery.data]);

  const plansById = useMemo(() => {
    const map: Record<string, AdminPlanConfig> = {};
    for (const p of plansQuery.data?.plans ?? []) {
      map[p.plan] = p;
    }
    return map;
  }, [plansQuery.data]);

  const saveEntitlementMutation = useMutation({
    mutationFn: async (args: {
      accountId: string;
      displayName: string;
      plan: string;
      currentPeriodEnd?: string | null;
      overrideMonthlyRelayBytes?: number | null;
      overrideMaxOnlineHosts?: number | null;
      overrideMaxDevices?: number | null;
      reason?: string;
      confirmStripeOverride?: boolean;
    }) => {
      const tok = await getAccessToken();
      return updateAdminUserEntitlement(controlPlaneUrl, tok, args.accountId, {
        plan: args.plan,
        currentPeriodEnd: args.currentPeriodEnd,
        overrideMonthlyRelayBytes: args.overrideMonthlyRelayBytes,
        overrideMaxOnlineHosts: args.overrideMaxOnlineHosts,
        overrideMaxDevices: args.overrideMaxDevices,
        reason: args.reason,
        confirmStripeOverride: args.confirmStripeOverride,
      });
    },
    onSuccess: (_data, vars) => {
      hydratedUserIdRef.current = null;
      toast.success(t("cloudAdmin.toastSaved", { name: vars.displayName }));
      invalidateAdmin();
    },
    onError: (err) => {
      toast.error(err instanceof Error ? err.message : String(err));
    },
  });

  const batchGrantMutation = useMutation({
    mutationFn: async (args: {
      accountIds: string[];
      plan: string;
      currentPeriodEnd?: string | null;
      reason?: string;
    }) => {
      const tok = await getAccessToken();
      return batchGrantAdminPlan(controlPlaneUrl, tok, args);
    },
    onSuccess: (res, vars) => {
      setSelectedIds(new Set());
      setGrantDialogMode(null);
      if (res.skippedStripe > 0) {
        toast.success(
          t("cloudAdmin.toastBatchGrantedSkipped", {
            plan: vars.plan.toUpperCase(),
            count: res.updated,
            skipped: res.skippedStripe,
          }),
        );
      } else {
        toast.success(
          t("cloudAdmin.toastBatchGranted", {
            plan: vars.plan.toUpperCase(),
            count: res.updated,
          }),
        );
      }
      invalidateAdmin();
    },
    onError: (err) => {
      toast.error(err instanceof Error ? err.message : String(err));
    },
  });

  const resetUsageMutation = useMutation({
    mutationFn: async (args: { accountId: string; displayName: string }) => {
      const tok = await getAccessToken();
      return resetAdminUserUsage(controlPlaneUrl, tok, args.accountId);
    },
    onSuccess: (_data, vars) => {
      toast.success(t("cloudAdmin.toastResetUsage", { name: vars.displayName }));
      invalidateAdmin();
    },
    onError: (err) => toast.error(err instanceof Error ? err.message : String(err)),
  });

  const batchResetUsageMutation = useMutation({
    mutationFn: async (accountIds: string[]) => {
      const tok = await getAccessToken();
      return batchResetAdminUsage(controlPlaneUrl, tok, accountIds);
    },
    onSuccess: (res) => {
      setSelectedIds(new Set());
      toast.success(t("cloudAdmin.toastBatchReset", { count: res.updated }));
      invalidateAdmin();
    },
    onError: (err) => toast.error(err instanceof Error ? err.message : String(err)),
  });

  const setStatusMutation = useMutation({
    mutationFn: async (args: {
      accountId: string;
      displayName: string;
      status: "active" | "suspended";
      reason?: string;
    }) => {
      const tok = await getAccessToken();
      return setAdminAccountStatus(
        controlPlaneUrl,
        tok,
        args.accountId,
        args.status,
        args.reason,
      );
    },
    onSuccess: (_data, vars) => {
      toast.success(
        vars.status === "suspended"
          ? t("cloudAdmin.toastSuspended", { name: vars.displayName })
          : t("cloudAdmin.toastRestored", { name: vars.displayName }),
      );
      invalidateAdmin();
    },
    onError: (err) => toast.error(err instanceof Error ? err.message : String(err)),
  });

  const disconnectMutation = useMutation({
    mutationFn: async (args: { accountId: string; displayName: string }) => {
      const tok = await getAccessToken();
      return disconnectAdminUserRelays(controlPlaneUrl, tok, args.accountId);
    },
    onSuccess: (_data, vars) => {
      toast.success(t("cloudAdmin.toastDisconnected", { name: vars.displayName }));
      invalidateAdmin();
    },
    onError: (err) => toast.error(err instanceof Error ? err.message : String(err)),
  });

  const savePlanMutation = useMutation({
    mutationFn: async (args: {
      plan: string;
      maxOnlineHosts: number;
      maxDevices: number;
      monthlyRelayBytes: number;
    }) => {
      const tok = await getAccessToken();
      return updateAdminPlanDefaults(controlPlaneUrl, tok, args.plan, {
        maxOnlineHosts: args.maxOnlineHosts,
        maxDevices: args.maxDevices,
        monthlyRelayBytes: args.monthlyRelayBytes,
      });
    },
    onSuccess: (_data, vars) => {
      toast.success(
        t("cloudAdmin.toastPlanSaved", { plan: vars.plan.toUpperCase() }),
      );
      invalidateAdmin();
    },
    onError: (err) => toast.error(err instanceof Error ? err.message : String(err)),
  });

  const summary = usersQuery.data?.summary ?? overviewQuery.data?.summary;
  const monthKey = usersQuery.data?.monthKey ?? overviewQuery.data?.monthKey ?? "";
  const primaryRelay = overviewQuery.data?.relays?.[0];

  const pageRows = usersQuery.data?.users ?? [];
  const totalUsersMatched = usersQuery.data?.total ?? 0;
  const totalPages = Math.max(1, Math.ceil(totalUsersMatched / pageSize));
  const allPageSelected =
    pageRows.length > 0 && pageRows.every((u) => selectedIds.has(u.id));

  const openGrantDialog = (mode: "single" | "batch") => {
    setGrantDialogMode(mode);
    setModalSearch("");
    setModalPickedUser(null);
    setModalPlan("pro");
    setModalDur("permanent");
    setModalReason("");
    setModalStripeConfirmed(false);
  };

  const toggleSort = (col: "usage" | "hosts" | "created") => {
    if (sortField === col) {
      setSortDir((d) => (d === "desc" ? "asc" : "desc"));
    } else {
      setSortField(col);
      setSortDir("desc");
    }
    setPage(1);
  };

  const jumpToUserDrawer = (accountId: string) => {
    setSection("users");
    hydratedUserIdRef.current = null;
    setDrawerUserId(accountId);
  };

  const drawerUser = userDetailQuery.data?.user;
  const drawerDevices = userDetailQuery.data?.devices ?? [];
  const drawerIsStripe =
    drawerUser?.provider === "stripe" &&
    (drawerUser.subStatus === "active" || drawerUser.subStatus === "trialing");
  const drawerPlanDefaults = plansById[draftPlan];

  const stageTitle =
    section === "overview"
      ? t("cloudAdmin.tabOverview")
      : section === "users"
        ? t("cloudAdmin.tabUsers")
        : section === "plans"
          ? t("cloudAdmin.tabPlans")
          : t("cloudAdmin.tabAudit");

  const stageSubtitle =
    section === "overview"
      ? t("cloudAdmin.overviewSubtitle", { month: monthKey })
      : section === "users"
        ? t("cloudAdmin.usersSubtitle", { total: summary?.totalUsers ?? 0 })
        : section === "plans"
          ? t("cloudAdmin.plansSubtitle")
          : t("cloudAdmin.auditSubtitle", { total: auditQuery.data?.total ?? 0 });

  const renderMetricStrip = () => {
    if (!summary) return null;
    const proPct =
      summary.totalUsers > 0
        ? Math.round((summary.proUsers / summary.totalUsers) * 100)
        : 0;
    return (
      <div className="grid grid-cols-1 overflow-hidden rounded-lg border border-(--surface-border) bg-card sm:grid-cols-2 lg:grid-cols-4">
        <div className="flex flex-col gap-0.5 border-b border-(--surface-border) px-4 py-3.5 sm:border-r lg:border-b-0">
          <span className="text-[11.5px] font-medium text-muted-foreground">
            {t("cloudAdmin.kpiTotalUsers")}
          </span>
          <span className="text-[22px] font-semibold tracking-tight tabular-nums">
            {summary.totalUsers}
          </span>
          <span className="text-[11.5px] text-muted-foreground tabular-nums">
            {t("cloudAdmin.kpiTotalUsersSub", {
              free: Math.max(0, summary.totalUsers - summary.proUsers),
              pro: summary.proUsers,
            })}
          </span>
        </div>

        <div className="flex flex-col gap-0.5 border-b border-(--surface-border) px-4 py-3.5 lg:border-r lg:border-b-0">
          <span className="text-[11.5px] font-medium text-muted-foreground">
            {t("cloudAdmin.kpiProRatio")}
          </span>
          <div className="flex items-baseline gap-2">
            <span className="text-[22px] font-semibold tracking-tight tabular-nums">
              {summary.proUsers}
            </span>
            <Badge
              variant="secondary"
              className="h-5 rounded-[5px] bg-[#3d5ea8]/12 px-1.5 text-[11px] font-medium text-[#3d5ea8] tabular-nums dark:bg-[#87a8f0]/15 dark:text-[#87a8f0]"
            >
              {proPct}%
            </Badge>
          </div>
          <span className="text-[11.5px] text-muted-foreground tabular-nums">
            {t("cloudAdmin.kpiProSub", {
              stripe: summary.stripeProUsers,
              manual: summary.manualProUsers,
            })}
          </span>
        </div>

        <div className="flex flex-col gap-0.5 border-b border-(--surface-border) px-4 py-3.5 sm:border-r sm:border-b-0">
          <span className="text-[11.5px] font-medium text-muted-foreground">
            {t("cloudAdmin.kpiOnlineHosts")}
          </span>
          <span className="text-[22px] font-semibold tracking-tight tabular-nums">
            {summary.onlineHosts}
          </span>
          <span className="text-[11.5px] text-muted-foreground">
            {t("cloudAdmin.kpiOnlineHostsSub", {
              relay: primaryRelay?.id ?? "tokyo-1",
            })}
          </span>
        </div>

        <div className="flex flex-col gap-0.5 px-4 py-3.5">
          <span className="text-[11.5px] font-medium text-muted-foreground">
            {t("cloudAdmin.kpiMonthlyTraffic", { month: monthKey })}
          </span>
          <span className="text-[22px] font-semibold tracking-tight tabular-nums">
            {formatCloudBytes(summary.totalUsedBytes)}
          </span>
          <span className="text-[11.5px] text-muted-foreground tabular-nums">
            {t("cloudAdmin.kpiMonthlyTrafficSub", {
              count: summary.highTrafficUsers,
            })}
          </span>
        </div>
      </div>
    );
  };

  return (
    <div className="workspace-frame relative">
      {/* Agents-style Collapsible Secondary Sidebar: Function Navigation */}
      <SecondarySidebar
        id="cloud-admin-sidebar"
        open={sidebarOpen}
        onOpenChange={onSidebarOpenChange}
        label={
          sidebarOpen ? t("cloudWeb.hideSidebar") : t("cloudWeb.showSidebar")
        }
      >
        <div className="sidebar-heading">
          <div className="flex items-center gap-1.5 min-w-0">
            <h1 className="truncate">{t("cloudAdmin.sidebarTitle")}</h1>
            <Badge
              variant="secondary"
              className="h-[18px] rounded-[5px] px-1.5 text-[10px] font-medium"
            >
              {t("cloudAdmin.sidebarBadge")}
            </Badge>
          </div>
          <Button
            type="button"
            variant="ghost"
            size="icon-sm"
            aria-label={t("cloudWeb.refreshDevicesAria")}
            onClick={invalidateAdmin}
          >
            <RefreshCw className="size-3.5" />
          </Button>
        </div>

        <div className="flex flex-1 flex-col gap-4 overflow-y-auto px-2 py-2">
          <div className="flex flex-col gap-0.5">
            <div className="px-2 py-1 text-[11px] font-medium text-muted-foreground/80">
              {t("cloudAdmin.groupOperations")}
            </div>
            <button
              type="button"
              onClick={() => {
                setSection("overview");
                setDrawerUserId(null);
              }}
              className={cn(
                "flex h-8 w-full items-center justify-between gap-2 rounded-md px-2 text-left text-[13px] font-medium transition-colors",
                section === "overview"
                  ? "bg-control-selected text-foreground"
                  : "text-foreground/80 hover:bg-control-hover hover:text-foreground focus-visible:bg-control-focus",
              )}
            >
              <span className="flex items-center gap-2 truncate">
                <BarChart3 className="size-3.5 shrink-0 text-muted-foreground" />
                <span className="truncate">{t("cloudAdmin.tabOverview")}</span>
              </span>
            </button>

            <button
              type="button"
              onClick={() => setSection("users")}
              className={cn(
                "flex h-8 w-full items-center justify-between gap-2 rounded-md px-2 text-left text-[13px] font-medium transition-colors",
                section === "users"
                  ? "bg-control-selected text-foreground"
                  : "text-foreground/80 hover:bg-control-hover hover:text-foreground focus-visible:bg-control-focus",
              )}
            >
              <span className="flex items-center gap-2 truncate">
                <Users className="size-3.5 shrink-0 text-muted-foreground" />
                <span className="truncate">{t("cloudAdmin.tabUsers")}</span>
              </span>
              {summary && (
                <span className="text-[11px] font-medium text-muted-foreground tabular-nums">
                  {summary.totalUsers}
                </span>
              )}
            </button>

            <button
              type="button"
              onClick={() => {
                setSection("plans");
                setDrawerUserId(null);
              }}
              className={cn(
                "flex h-8 w-full items-center justify-between gap-2 rounded-md px-2 text-left text-[13px] font-medium transition-colors",
                section === "plans"
                  ? "bg-control-selected text-foreground"
                  : "text-foreground/80 hover:bg-control-hover hover:text-foreground focus-visible:bg-control-focus",
              )}
            >
              <span className="flex items-center gap-2 truncate">
                <SlidersHorizontal className="size-3.5 shrink-0 text-muted-foreground" />
                <span className="truncate">{t("cloudAdmin.tabPlans")}</span>
              </span>
            </button>
          </div>

          <div className="flex flex-col gap-0.5">
            <div className="px-2 py-1 text-[11px] font-medium text-muted-foreground/80">
              {t("cloudAdmin.groupGovernance")}
            </div>
            <button
              type="button"
              onClick={() => {
                setSection("audit");
                setDrawerUserId(null);
              }}
              className={cn(
                "flex h-8 w-full items-center justify-between gap-2 rounded-md px-2 text-left text-[13px] font-medium transition-colors",
                section === "audit"
                  ? "bg-control-selected text-foreground"
                  : "text-foreground/80 hover:bg-control-hover hover:text-foreground focus-visible:bg-control-focus",
              )}
            >
              <span className="flex items-center gap-2 truncate">
                <History className="size-3.5 shrink-0 text-muted-foreground" />
                <span className="truncate">{t("cloudAdmin.tabAudit")}</span>
              </span>
              {auditQuery.data && (
                <span className="text-[11px] font-medium text-muted-foreground tabular-nums">
                  {auditQuery.data.total}
                </span>
              )}
            </button>
          </div>
        </div>

        <div className="flex flex-col gap-1.5 border-t border-(--surface-border) px-3 py-2.5 text-[11.5px] text-muted-foreground">
          <div className="flex items-center justify-between gap-2">
            <span className="inline-flex items-center gap-1.5 truncate">
              <span
                className={cn(
                  "size-1.5 shrink-0 rounded-full",
                  primaryRelay?.healthy !== false
                    ? "bg-(--status-positive)"
                    : "bg-(--status-attention)",
                )}
              />
              <span className="truncate">{primaryRelay?.id ?? "tokyo-1"}</span>
            </span>
            <span className="shrink-0 tabular-nums">
              {t("cloudAdmin.onlineHostsShort", {
                count: summary?.onlineHosts ?? 0,
              })}
            </span>
          </div>
          <div className="flex items-center gap-1.5 text-[11px] text-muted-foreground/80">
            <Lock className="size-3 shrink-0" />
            <span className="truncate">{t("cloudAdmin.zeroKnowledgeFoot")}</span>
          </div>
        </div>
      </SecondarySidebar>

      {/* Main Content Stage */}
      <main className="workbench relative flex min-w-0 flex-1 flex-col overflow-hidden bg-background">
        <header className="flex h-12 shrink-0 items-center justify-between gap-3 border-b border-(--surface-border) px-5">
          <div className="flex min-w-0 items-baseline gap-2.5">
            <h2 className="truncate text-[14px] font-semibold tracking-tight text-foreground">
              {stageTitle}
            </h2>
            <span className="hidden truncate text-xs text-muted-foreground sm:inline">
              {stageSubtitle}
            </span>
          </div>
          <Button
            type="button"
            size="sm"
            onClick={() => openGrantDialog("single")}
          >
            <Sparkles data-icon="inline-start" />
            {t("cloudAdmin.grantProBtn")}
          </Button>
        </header>

        <div
          className={cn(
            "flex-1 overflow-y-auto px-5 py-5 transition-[padding] duration-200",
            drawerUserId && section === "users" && "xl:pr-[464px]",
          )}
        >
          <div className="mx-auto flex w-full max-w-[1220px] flex-col gap-4">
            {/* USERS VIEW */}
            {section === "users" && (
              <>
                {renderMetricStrip()}

                {/* Search & Faceted Filters */}
                <div className="flex flex-wrap items-center justify-between gap-2">
                  <div className="flex flex-wrap items-center gap-2">
                    <div className="relative w-64 max-w-full">
                      <Search className="pointer-events-none absolute top-1/2 left-2.5 size-3.5 -translate-y-1/2 text-muted-foreground" />
                      <Input
                        ref={searchInputRef}
                        value={searchInput}
                        onChange={(e) => setSearchInput(e.target.value)}
                        placeholder={t("cloudAdmin.searchPlaceholder")}
                        className="h-8 pl-8 text-[12.5px]"
                      />
                    </div>

                    <ToggleGroup
                      type="single"
                      variant="segmented"
                      size="sm"
                      required
                      value={planFilter}
                      onValueChange={(v) => {
                        if (v) {
                          setPlanFilter(v as typeof planFilter);
                          setPage(1);
                        }
                      }}
                    >
                      <ToggleGroupItem value="all">
                        {t("cloudAdmin.filterAllPlans")}
                      </ToggleGroupItem>
                      <ToggleGroupItem value="free">Free</ToggleGroupItem>
                      <ToggleGroupItem value="pro">Pro</ToggleGroupItem>
                      <ToggleGroupItem value="max">Max</ToggleGroupItem>
                    </ToggleGroup>

                    <ToggleGroup
                      type="single"
                      variant="segmented"
                      size="sm"
                      required
                      value={sourceFilter}
                      onValueChange={(v) => {
                        if (v) {
                          setSourceFilter(v as typeof sourceFilter);
                          setPage(1);
                        }
                      }}
                    >
                      <ToggleGroupItem value="all">
                        {t("cloudAdmin.filterAllSources")}
                      </ToggleGroupItem>
                      <ToggleGroupItem value="attention">
                        {t("cloudAdmin.filterAttention", {
                          count: summary?.alertUsers ?? 0,
                        })}
                      </ToggleGroupItem>
                      <ToggleGroupItem value="manual">
                        {t("cloudAdmin.filterManual")}
                      </ToggleGroupItem>
                      <ToggleGroupItem value="stripe">
                        {t("cloudAdmin.filterStripe")}
                      </ToggleGroupItem>
                      <ToggleGroupItem value="suspended">
                        {t("cloudAdmin.filterSuspended")}
                      </ToggleGroupItem>
                    </ToggleGroup>
                  </div>

                  <span className="text-xs text-muted-foreground tabular-nums">
                    {t("cloudAdmin.matchedCount", { count: totalUsersMatched })}
                  </span>
                </div>

                {/* Contextual Batch Action Bar */}
                {selectedIds.size > 0 && (
                  <div className="flex flex-wrap items-center justify-between gap-2 rounded-lg bg-primary px-3.5 py-2 text-[12.5px] text-primary-foreground">
                    <div className="flex items-center gap-2.5">
                      <strong className="tabular-nums">
                        {t("cloudAdmin.batchSelected", {
                          count: selectedIds.size,
                        })}
                      </strong>
                      <span className="text-xs opacity-75">
                        {t("cloudAdmin.batchHint")}
                      </span>
                    </div>
                    <div className="flex items-center gap-1.5">
                      <Button
                        type="button"
                        size="xs"
                        variant="secondary"
                        onClick={() => openGrantDialog("batch")}
                      >
                        <Sparkles data-icon="inline-start" />
                        {t("cloudAdmin.batchGrantPro")}
                      </Button>
                      <Button
                        type="button"
                        size="xs"
                        variant="secondary"
                        disabled={batchResetUsageMutation.isPending}
                        onClick={() =>
                          batchResetUsageMutation.mutate(Array.from(selectedIds))
                        }
                      >
                        <RefreshCw data-icon="inline-start" />
                        {t("cloudAdmin.batchResetUsage")}
                      </Button>
                      <Button
                        type="button"
                        size="xs"
                        variant="ghost"
                        className="text-primary-foreground hover:bg-primary-foreground/15 hover:text-primary-foreground"
                        onClick={() => setSelectedIds(new Set())}
                      >
                        {t("cloudAdmin.batchClear")}
                      </Button>
                    </div>
                  </div>
                )}

                {/* High-Density Paginated Ops Table */}
                <div className="panel-surface overflow-hidden">
                  <div className="overflow-x-auto">
                    <table className="w-full border-collapse text-left text-[13px]">
                      <thead>
                        <tr className="h-9 border-b border-(--surface-border) bg-(--panel-background) text-[11.5px] font-medium text-muted-foreground">
                          <th className="w-10 px-3 text-center">
                            <Checkbox
                              checked={allPageSelected}
                              onCheckedChange={(checked) => {
                                setSelectedIds((prev) => {
                                  const next = new Set(prev);
                                  for (const u of pageRows) {
                                    if (checked) next.add(u.id);
                                    else next.delete(u.id);
                                  }
                                  return next;
                                });
                              }}
                              aria-label="Select page"
                            />
                          </th>
                          <th className="px-3 font-medium">
                            {t("cloudAdmin.colAccount")}
                          </th>
                          <th className="px-3 font-medium">
                            {t("cloudAdmin.colPlan")}
                          </th>
                          <th className="px-3 font-medium">
                            <button
                              type="button"
                              className={cn(
                                "inline-flex items-center gap-1 whitespace-nowrap hover:text-foreground",
                                sortField === "usage" && "font-semibold text-foreground",
                              )}
                              onClick={() => toggleSort("usage")}
                            >
                              {t("cloudAdmin.colUsage")}
                              {sortField === "usage"
                                ? sortDir === "desc"
                                  ? " ↓"
                                  : " ↑"
                                : ""}
                            </button>
                          </th>
                          <th className="px-3 font-medium">
                            <button
                              type="button"
                              className={cn(
                                "inline-flex items-center gap-1 whitespace-nowrap hover:text-foreground",
                                sortField === "hosts" && "font-semibold text-foreground",
                              )}
                              onClick={() => toggleSort("hosts")}
                            >
                              {t("cloudAdmin.colHostsDevices")}
                              {sortField === "hosts"
                                ? sortDir === "desc"
                                  ? " ↓"
                                  : " ↑"
                                : ""}
                            </button>
                          </th>
                          <th className="px-3 font-medium">
                            <button
                              type="button"
                              className={cn(
                                "inline-flex items-center gap-1 whitespace-nowrap hover:text-foreground",
                                sortField === "created" && "font-semibold text-foreground",
                              )}
                              onClick={() => toggleSort("created")}
                            >
                              {t("cloudAdmin.colStatus")}
                              {sortField === "created"
                                ? sortDir === "desc"
                                  ? " ↓"
                                  : " ↑"
                                : ""}
                            </button>
                          </th>
                          <th className="px-3 text-right font-medium">
                            {t("cloudAdmin.colActions")}
                          </th>
                        </tr>
                      </thead>
                      <tbody>
                        {pageRows.length === 0 ? (
                          <tr>
                            <td
                              colSpan={7}
                              className="py-10 text-center text-xs text-muted-foreground"
                            >
                              {usersQuery.isLoading
                                ? "…"
                                : t("cloudAdmin.emptyUsers")}
                            </td>
                          </tr>
                        ) : (
                          pageRows.map((u) => {
                            const used = userUsedBytes(u);
                            const pct = userUsagePct(u);
                            const expiring =
                              u.provider === "manual" &&
                              isExpiringSoon(u.currentPeriodEnd);
                            const selected = drawerUserId === u.id;
                            const checked = selectedIds.has(u.id);
                            const label = u.displayName?.trim() || u.email;
                            return (
                              <tr
                                key={u.id}
                                onClick={() => {
                                  hydratedUserIdRef.current = null;
                                  setDrawerUserId(u.id);
                                }}
                                className={cn(
                                  "cursor-pointer border-b border-(--surface-border) transition-colors last:border-b-0",
                                  selected
                                    ? "bg-control-selected"
                                    : "hover:bg-control-hover",
                                )}
                              >
                                <td
                                  className="px-3 text-center"
                                  onClick={(e) => e.stopPropagation()}
                                >
                                  <Checkbox
                                    checked={checked}
                                    onCheckedChange={(v) => {
                                      setSelectedIds((prev) => {
                                        const next = new Set(prev);
                                        if (v) next.add(u.id);
                                        else next.delete(u.id);
                                        return next;
                                      });
                                    }}
                                    aria-label={label}
                                  />
                                </td>
                                <td className="px-3 py-2.5">
                                  <div className="flex min-w-[200px] items-center gap-2.5">
                                    <AccountAvatar
                                      displayName={u.displayName}
                                      email={u.email}
                                      avatar={u.avatar}
                                      size="sm"
                                      statusState={
                                        u.status === "suspended"
                                          ? "error"
                                          : u.onlineHosts > 0
                                            ? "online"
                                            : "offline"
                                      }
                                    />
                                    <div className="min-w-0">
                                      <div className="flex items-center gap-1.5">
                                        <span className="truncate font-medium text-foreground">
                                          {label}
                                        </span>
                                        {u.hasOverride && (
                                          <Badge
                                            variant="secondary"
                                            className="h-[17px] rounded-[4px] bg-(--status-attention)/12 px-1 text-[10px] text-(--status-attention)"
                                          >
                                            {t("cloudAdmin.badgeOverride")}
                                          </Badge>
                                        )}
                                      </div>
                                      <div className="truncate text-xs text-muted-foreground">
                                        {u.email}
                                      </div>
                                    </div>
                                  </div>
                                </td>
                                <td className="px-3 py-2.5">
                                  <div className="flex flex-col items-start gap-0.5">
                                    <PlanBadge plan={u.plan} provider={u.provider} />
                                    <span
                                      className={cn(
                                        "whitespace-nowrap text-[11px] tabular-nums",
                                        expiring
                                          ? "text-(--status-attention)"
                                          : "text-muted-foreground",
                                      )}
                                    >
                                      {u.plan === "free"
                                        ? t("cloudAdmin.expiryFree")
                                        : u.currentPeriodEnd
                                          ? expiring
                                            ? t("cloudAdmin.expirySoon", {
                                                date: formatDateYMD(
                                                  u.currentPeriodEnd,
                                                ),
                                              })
                                            : t("cloudAdmin.expiryUntil", {
                                                date: formatDateYMD(
                                                  u.currentPeriodEnd,
                                                ),
                                              })
                                          : t("cloudAdmin.expiryPermanent")}
                                    </span>
                                  </div>
                                </td>
                                <td className="min-w-[155px] px-3 py-2.5">
                                  <div className="mb-1 flex items-baseline justify-between gap-2 text-xs tabular-nums">
                                    <span>
                                      <strong className="font-semibold text-foreground">
                                        {formatCloudBytes(used)}
                                      </strong>{" "}
                                      <span className="text-muted-foreground">
                                        /{" "}
                                        {u.monthlyRelayBytes > 0
                                          ? formatCloudBytes(u.monthlyRelayBytes)
                                          : t("cloudAdmin.unmeteredLabel")}
                                      </span>
                                    </span>
                                    {u.monthlyRelayBytes > 0 && (
                                      <span
                                        className={cn(
                                          "text-[11px]",
                                          pct >= 100
                                            ? "font-semibold text-destructive"
                                            : pct >= 85
                                              ? "font-medium text-(--status-attention)"
                                              : "text-muted-foreground",
                                        )}
                                      >
                                        {pct}%
                                      </span>
                                    )}
                                  </div>
                                  {u.monthlyRelayBytes > 0 && <UsageBar pct={pct} />}
                                </td>
                                <td className="whitespace-nowrap px-3 py-2.5 tabular-nums">
                                  <div className="text-[12.5px]">
                                    <strong className="font-semibold">
                                      {u.onlineHosts}
                                    </strong>
                                    <span className="text-muted-foreground">
                                      {" "}
                                      / {u.maxOnlineHosts}{" "}
                                      {t("cloudAdmin.hostsUnit")}
                                    </span>
                                  </div>
                                  <div className="text-[11px] text-muted-foreground">
                                    {u.deviceCount} /{" "}
                                    {u.maxDevices > 0
                                      ? `${u.maxDevices} ${t("cloudAdmin.devicesUnit")}`
                                      : t("cloudAdmin.unlimitedDevicesLabel")}
                                  </div>
                                </td>
                                <td className="whitespace-nowrap px-3 py-2.5">
                                  {u.status === "suspended" ? (
                                    <Badge variant="destructive" className="h-5 rounded-[5px] text-[11px]">
                                      {t("cloudAdmin.badgeSuspended")}
                                    </Badge>
                                  ) : (
                                    <div className="flex items-center gap-1.5 text-xs">
                                      <span
                                        className={cn(
                                          "size-1.5 rounded-full",
                                          u.onlineHosts > 0
                                            ? "bg-(--status-positive)"
                                            : "bg-muted-foreground/50",
                                        )}
                                      />
                                      <span className="text-muted-foreground">
                                        {u.onlineHosts > 0
                                          ? t("cloudAdmin.drawerOnline")
                                          : formatDateTimeShort(u.lastSeenAt)}
                                      </span>
                                    </div>
                                  )}
                                  <div className="mt-0.5 text-[11px] text-muted-foreground tabular-nums">
                                    {formatDateYMD(u.createdAt)}
                                  </div>
                                </td>
                                <td
                                  className="px-3 py-2.5 text-right"
                                  onClick={(e) => e.stopPropagation()}
                                >
                                  <div className="flex items-center justify-end gap-1">
                                    {u.plan === "free" && u.status === "active" && (
                                      <Button
                                        type="button"
                                        size="xs"
                                        variant="outline"
                                        disabled={saveEntitlementMutation.isPending}
                                        onClick={() =>
                                          saveEntitlementMutation.mutate({
                                            accountId: u.id,
                                            displayName: label,
                                            plan: "pro",
                                            currentPeriodEnd: null,
                                            reason: "Quick grant Pro",
                                          })
                                        }
                                      >
                                        {t("cloudAdmin.quickPro")}
                                      </Button>
                                    )}
                                    <Button
                                      type="button"
                                      size="xs"
                                      variant="ghost"
                                      onClick={() => {
                                        hydratedUserIdRef.current = null;
                                        setDrawerUserId(u.id);
                                      }}
                                    >
                                      {t("cloudAdmin.manage")}
                                    </Button>
                                  </div>
                                </td>
                              </tr>
                            );
                          })
                        )}
                      </tbody>
                    </table>
                  </div>

                  {/* Pagination Footer */}
                  <div className="flex flex-wrap items-center justify-between gap-3 border-t border-(--surface-border) bg-(--panel-background) px-3.5 py-2.5 text-xs text-muted-foreground">
                    <div className="flex flex-wrap items-center gap-3">
                      <span className="tabular-nums">
                        {t("cloudAdmin.paginationRange", {
                          from:
                            totalUsersMatched === 0
                              ? 0
                              : (page - 1) * pageSize + 1,
                          to: Math.min(page * pageSize, totalUsersMatched),
                          total: totalUsersMatched,
                        })}
                      </span>
                      <ToggleGroup
                        type="single"
                        variant="segmented"
                        size="sm"
                        required
                        value={String(pageSize)}
                        onValueChange={(v) => {
                          if (v) {
                            setPageSize(Number(v) as 12 | 25 | 50);
                            setPage(1);
                          }
                        }}
                      >
                        <ToggleGroupItem value="12">
                          {t("cloudAdmin.perPage", { count: 12 })}
                        </ToggleGroupItem>
                        <ToggleGroupItem value="25">
                          {t("cloudAdmin.perPage", { count: 25 })}
                        </ToggleGroupItem>
                        <ToggleGroupItem value="50">
                          {t("cloudAdmin.perPage", { count: 50 })}
                        </ToggleGroupItem>
                      </ToggleGroup>
                    </div>
                    <div className="flex items-center gap-1 tabular-nums">
                      <Button
                        type="button"
                        size="xs"
                        variant="ghost"
                        disabled={page <= 1}
                        onClick={() => setPage((p) => Math.max(1, p - 1))}
                      >
                        {t("cloudAdmin.prevPage")}
                      </Button>
                      <span className="px-2 text-xs text-foreground">
                        {page} / {totalPages}
                      </span>
                      <Button
                        type="button"
                        size="xs"
                        variant="ghost"
                        disabled={page >= totalPages}
                        onClick={() => setPage((p) => Math.min(totalPages, p + 1))}
                      >
                        {t("cloudAdmin.nextPage")}
                      </Button>
                    </div>
                  </div>
                </div>
              </>
            )}

            {/* OVERVIEW VIEW */}
            {section === "overview" && (
              <>
                {renderMetricStrip()}
                <div className="grid grid-cols-1 gap-4 lg:grid-cols-[1.2fr_1fr]">
                  <div className="panel-surface overflow-hidden">
                    <div className="flex items-center justify-between border-b border-(--surface-border) px-4 py-3">
                      <h3 className="text-[13.5px] font-semibold">
                        {t("cloudAdmin.overviewTopUsers")}
                      </h3>
                      <Button
                        type="button"
                        size="xs"
                        variant="ghost"
                        onClick={() => setSection("users")}
                      >
                        {t("cloudAdmin.overviewViewAll")} →
                      </Button>
                    </div>
                    <div className="flex flex-col gap-2 px-4 py-3">
                      {(overviewQuery.data?.topUsers ?? []).map((u) => {
                        const used = userUsedBytes(u);
                        const pct = userUsagePct(u);
                        return (
                          <button
                            key={u.id}
                            type="button"
                            onClick={() => jumpToUserDrawer(u.id)}
                            className="flex flex-col gap-1.5 rounded-md px-2 py-1.5 text-left transition-colors hover:bg-control-hover"
                          >
                            <div className="flex items-center justify-between gap-2 text-xs">
                              <span className="flex min-w-0 items-center gap-1.5">
                                <strong className="truncate font-medium text-foreground">
                                  {u.displayName || u.email}
                                </strong>
                                <span className="truncate text-[11px] text-muted-foreground">
                                  {u.email}
                                </span>
                              </span>
                              <span className="shrink-0 tabular-nums">
                                <strong className="font-semibold">
                                  {formatCloudBytes(used)}
                                </strong>{" "}
                                <span className="text-muted-foreground">
                                  /{" "}
                                  {u.monthlyRelayBytes > 0
                                    ? formatCloudBytes(u.monthlyRelayBytes)
                                    : t("cloudAdmin.unmeteredLabel")}
                                </span>
                              </span>
                            </div>
                            {u.monthlyRelayBytes > 0 && <UsageBar pct={pct} />}
                          </button>
                        );
                      })}
                    </div>
                  </div>

                  <div className="flex flex-col gap-4">
                    {referralsOverviewQuery.data && (
                      <div className="panel-surface px-4 py-3">
                        <div className="flex items-center justify-between gap-2">
                          <h3 className="text-[13.5px] font-semibold">
                            {t("cloudAdmin.referralsTitle")}
                          </h3>
                          <Badge variant="secondary" className="text-[11px] tabular-nums">
                            +{referralsOverviewQuery.data.rewardDaysPerReferral}d Pro
                          </Badge>
                        </div>
                        <p className="mt-1.5 text-xs text-muted-foreground tabular-nums">
                          {t("cloudAdmin.referralsSummary", {
                            total: referralsOverviewQuery.data.totalReferrals,
                            rewarded: referralsOverviewQuery.data.rewardedReferrals,
                            pending: referralsOverviewQuery.data.pendingReferrals,
                            rejected: referralsOverviewQuery.data.rejectedReferrals,
                            days: referralsOverviewQuery.data.totalRewardDaysGranted,
                          })}
                        </p>
                      </div>
                    )}
                    <div className="panel-surface overflow-hidden">
                      <div className="flex items-center justify-between border-b border-(--surface-border) px-4 py-3">
                        <h3 className="text-[13.5px] font-semibold">
                          {t("cloudAdmin.overviewExpiring", {
                            count: overviewQuery.data?.expiringGrants.length ?? 0,
                          })}
                        </h3>
                        <span className="text-[11px] text-muted-foreground">
                          {t("cloudAdmin.overviewExpiringWindow")}
                        </span>
                      </div>
                      {(overviewQuery.data?.expiringGrants ?? []).length === 0 ? (
                        <div className="px-4 py-5 text-xs text-muted-foreground">
                          {t("cloudAdmin.overviewExpiringEmpty")}
                        </div>
                      ) : (
                        overviewQuery.data?.expiringGrants.map((u) => (
                          <div
                            key={u.id}
                            className="flex items-center justify-between gap-3 border-b border-(--surface-border) px-4 py-2.5 text-xs last:border-b-0"
                          >
                            <div className="min-w-0">
                              <div className="truncate font-medium">
                                {u.displayName || u.email}
                              </div>
                              <div className="truncate text-[11px] text-(--status-attention) tabular-nums">
                                {t("cloudAdmin.expirySoon", {
                                  date: formatDateYMD(u.currentPeriodEnd),
                                })}
                                {u.grantNote ? ` · ${u.grantNote}` : ""}
                              </div>
                            </div>
                            <Button
                              type="button"
                              size="xs"
                              variant="outline"
                              onClick={() => jumpToUserDrawer(u.id)}
                            >
                              {t("cloudAdmin.overviewRenew")}
                            </Button>
                          </div>
                        ))
                      )}
                    </div>

                    <div className="panel-surface overflow-hidden">
                      <div className="flex items-center justify-between border-b border-(--surface-border) px-4 py-3">
                        <h3 className="text-[13.5px] font-semibold">
                          {t("cloudAdmin.overviewNearQuota", {
                            count: overviewQuery.data?.overQuotaUsers.length ?? 0,
                          })}
                        </h3>
                        <span className="text-[11px] text-muted-foreground">
                          {t("cloudAdmin.overviewNearQuotaWindow")}
                        </span>
                      </div>
                      {(overviewQuery.data?.overQuotaUsers ?? []).length === 0 ? (
                        <div className="px-4 py-5 text-xs text-muted-foreground">
                          {t("cloudAdmin.overviewNearQuotaEmpty")}
                        </div>
                      ) : (
                        overviewQuery.data?.overQuotaUsers.slice(0, 5).map((u) => {
                          const pct = userUsagePct(u);
                          return (
                            <div
                              key={u.id}
                              className="flex items-center justify-between gap-3 border-b border-(--surface-border) px-4 py-2.5 text-xs last:border-b-0"
                            >
                              <div className="min-w-0">
                                <div className="flex items-center gap-1.5">
                                  <span className="truncate font-medium">
                                    {u.displayName || u.email}
                                  </span>
                                  <PlanBadge plan={u.plan} />
                                </div>
                                <div className="text-[11px] text-muted-foreground tabular-nums">
                                  {formatCloudBytes(userUsedBytes(u))} ({pct}%)
                                </div>
                              </div>
                              <Button
                                type="button"
                                size="xs"
                                variant="outline"
                                onClick={() => jumpToUserDrawer(u.id)}
                              >
                                {t("cloudAdmin.manage")}
                              </Button>
                            </div>
                          );
                        })
                      )}
                    </div>
                  </div>
                </div>
              </>
            )}

            {/* PLANS VIEW */}
            {section === "plans" && (
              <>
                <div className="grid grid-cols-1 gap-4 md:grid-cols-3">
                  {(plansQuery.data?.plans ?? []).map((pl) => {
                    const draft = planDrafts[pl.plan] ?? {
                      gib: bytesToGiBInput(pl.monthlyRelayBytes),
                      hosts: String(pl.maxOnlineHosts),
                      devices: String(pl.maxDevices),
                    };
                    return (
                      <div
                        key={pl.plan}
                        className="panel-surface flex flex-col gap-3.5 p-4"
                      >
                        <div className="flex items-center justify-between">
                          <div className="flex items-center gap-2">
                            <strong className="text-[15px] font-semibold">
                              {pl.plan.toUpperCase()}
                            </strong>
                            <Badge variant="secondary" className="tabular-nums">
                              {t("cloudAdmin.plansAccountsCount", {
                                count: pl.userCount,
                              })}
                            </Badge>
                          </div>
                        </div>

                        <div className="flex flex-col gap-1">
                          <div className="flex items-center justify-between">
                            <label className="text-xs font-medium text-muted-foreground">
                              {t("cloudAdmin.fieldRelayGiB")}
                            </label>
                            <span className="text-[11px] text-muted-foreground">
                              {t("cloudAdmin.fieldRelayGiBHint")}
                            </span>
                          </div>
                          <Input
                            type="number"
                            min={0}
                            className="h-8 tabular-nums"
                            value={draft.gib}
                            onChange={(e) =>
                              setPlanDrafts((prev) => ({
                                ...prev,
                                [pl.plan]: { ...draft, gib: e.target.value },
                              }))
                            }
                          />
                        </div>

                        <div className="flex flex-col gap-1">
                          <label className="text-xs font-medium text-muted-foreground">
                            {t("cloudAdmin.fieldOnlineHosts")}
                          </label>
                          <Input
                            type="number"
                            min={1}
                            className="h-8 tabular-nums"
                            value={draft.hosts}
                            onChange={(e) =>
                              setPlanDrafts((prev) => ({
                                ...prev,
                                [pl.plan]: { ...draft, hosts: e.target.value },
                              }))
                            }
                          />
                        </div>

                        <div className="flex flex-col gap-1">
                          <div className="flex items-center justify-between">
                            <label className="text-xs font-medium text-muted-foreground">
                              {t("cloudAdmin.fieldMaxDevices")}
                            </label>
                            <span className="text-[11px] text-muted-foreground">
                              {t("cloudAdmin.fieldMaxDevicesHint")}
                            </span>
                          </div>
                          <Input
                            type="number"
                            min={0}
                            className="h-8 tabular-nums"
                            value={draft.devices}
                            onChange={(e) =>
                              setPlanDrafts((prev) => ({
                                ...prev,
                                [pl.plan]: { ...draft, devices: e.target.value },
                              }))
                            }
                          />
                        </div>

                        <Button
                          type="button"
                          size="sm"
                          disabled={savePlanMutation.isPending}
                          onClick={() => {
                            const gib = Number(draft.gib);
                            const hosts = Number(draft.hosts);
                            const devices = Number(draft.devices);
                            if (
                              !Number.isFinite(gib) ||
                              gib < 0 ||
                              !Number.isFinite(hosts) ||
                              hosts < 1 ||
                              !Number.isFinite(devices) ||
                              devices < 0
                            ) {
                              toast.error("Invalid quota values");
                              return;
                            }
                            savePlanMutation.mutate({
                              plan: pl.plan,
                              monthlyRelayBytes: gib === 0 ? 0 : Math.round(gib * GIB),
                              maxOnlineHosts: Math.round(hosts),
                              maxDevices: Math.round(devices),
                            });
                          }}
                        >
                          {t("cloudAdmin.plansSave", {
                            plan: pl.plan.toUpperCase(),
                          })}
                        </Button>
                      </div>
                    );
                  })}
                </div>

                <div className="flex items-start gap-2.5 rounded-lg border border-(--surface-border) bg-(--panel-background) px-3.5 py-2.5 text-xs text-muted-foreground">
                  <Lock className="mt-0.5 size-3.5 shrink-0" />
                  <span>{t("cloudAdmin.plansSingleNodeNote")}</span>
                </div>
              </>
            )}

            {/* AUDIT LOG VIEW */}
            {section === "audit" && (
              <div className="panel-surface overflow-hidden">
                <div className="overflow-x-auto">
                  <table className="w-full border-collapse text-left text-[13px]">
                    <thead>
                      <tr className="h-9 border-b border-(--surface-border) bg-(--panel-background) text-[11.5px] font-medium text-muted-foreground">
                        <th className="px-3.5 font-medium">
                          {t("cloudAdmin.auditColTime")}
                        </th>
                        <th className="px-3.5 font-medium">
                          {t("cloudAdmin.auditColAction")}
                        </th>
                        <th className="px-3.5 font-medium">
                          {t("cloudAdmin.auditColTarget")}
                        </th>
                        <th className="px-3.5 font-medium">
                          {t("cloudAdmin.auditColSummary")}
                        </th>
                        <th className="px-3.5 font-medium">
                          {t("cloudAdmin.auditColReason")}
                        </th>
                      </tr>
                    </thead>
                    <tbody>
                      {(auditQuery.data?.logs ?? []).length === 0 ? (
                        <tr>
                          <td
                            colSpan={5}
                            className="py-10 text-center text-xs text-muted-foreground"
                          >
                            {t("cloudAdmin.auditEmpty")}
                          </td>
                        </tr>
                      ) : (
                        auditQuery.data?.logs.map((l) => (
                          <tr
                            key={l.id}
                            className="border-b border-(--surface-border) last:border-b-0"
                          >
                            <td className="whitespace-nowrap px-3.5 py-2.5 text-xs text-muted-foreground tabular-nums">
                              {formatDateTimeShort(l.createdAt)}
                            </td>
                            <td className="px-3.5 py-2.5">
                              <Badge
                                variant="secondary"
                                className="rounded-[5px] font-mono text-[11px]"
                              >
                                {l.action}
                              </Badge>
                            </td>
                            <td className="px-3.5 py-2.5 font-medium">
                              {l.targetEmail}
                            </td>
                            <td className="px-3.5 py-2.5 text-[12.5px]">
                              {l.summary}
                            </td>
                            <td className="px-3.5 py-2.5 text-xs text-muted-foreground">
                              {l.reason || "—"}
                            </td>
                          </tr>
                        ))
                      )}
                    </tbody>
                  </table>
                </div>
                {auditQuery.data && auditQuery.data.total > 25 && (
                  <div className="flex items-center justify-end gap-1 border-t border-(--surface-border) bg-(--panel-background) px-3.5 py-2 text-xs tabular-nums">
                    <Button
                      type="button"
                      size="xs"
                      variant="ghost"
                      disabled={auditPage <= 1}
                      onClick={() => setAuditPage((p) => Math.max(1, p - 1))}
                    >
                      {t("cloudAdmin.prevPage")}
                    </Button>
                    <span className="px-2">
                      {auditPage} / {Math.ceil(auditQuery.data.total / 25)}
                    </span>
                    <Button
                      type="button"
                      size="xs"
                      variant="ghost"
                      disabled={auditPage * 25 >= auditQuery.data.total}
                      onClick={() => setAuditPage((p) => p + 1)}
                    >
                      {t("cloudAdmin.nextPage")}
                    </Button>
                  </div>
                )}
              </div>
            )}
          </div>
        </div>

        {/* Scoped Right Inspector Drawer */}
        <aside
          aria-label="Account inspector"
          className={cn(
            "absolute top-12 right-0 bottom-0 z-30 flex w-[444px] max-w-full flex-col border-l border-(--surface-border) bg-popover shadow-xl transition-transform duration-200",
            drawerUserId && section === "users"
              ? "translate-x-0"
              : "pointer-events-none translate-x-full",
          )}
        >
          {drawerUser && (
            <>
              <div className="flex shrink-0 items-start justify-between gap-3 border-b border-(--surface-border) px-4 py-3.5">
                <div className="flex min-w-0 items-center gap-2.5">
                  <AccountAvatar
                    displayName={drawerUser.displayName}
                    email={drawerUser.email}
                    avatar={drawerUser.avatar}
                    size="md"
                  />
                  <div className="min-w-0">
                    <div className="flex flex-wrap items-center gap-1.5">
                      <strong className="truncate text-[14px] font-semibold">
                        {drawerUser.displayName || drawerUser.email}
                      </strong>
                      <PlanBadge
                        plan={drawerUser.plan}
                        provider={drawerUser.provider}
                      />
                    </div>
                    <div className="truncate text-xs text-muted-foreground">
                      {drawerUser.email}
                    </div>
                  </div>
                </div>
                <Button
                  type="button"
                  size="icon-sm"
                  variant="ghost"
                  aria-label={t("cloudAdmin.close")}
                  onClick={() => setDrawerUserId(null)}
                >
                  <X className="size-4" />
                </Button>
              </div>

              <div className="flex flex-1 flex-col gap-4 overflow-y-auto px-4 py-4">
                {drawerIsStripe && (
                  <div className="flex items-start gap-2 rounded-lg bg-(--status-attention)/12 px-3 py-2.5 text-xs leading-relaxed text-(--status-attention)">
                    <AlertTriangle className="mt-0.5 size-4 shrink-0" />
                    <span>
                      {t("cloudAdmin.drawerStripeWarning", {
                        customer: drawerUser.externalCustomerId || "Stripe",
                      })}
                    </span>
                  </div>
                )}

                {/* Monthly usage card */}
                <div className="flex flex-col gap-2 rounded-lg border border-(--surface-border) bg-(--panel-background) px-3.5 py-3">
                  <div className="flex items-center justify-between text-xs">
                    <span className="text-muted-foreground">
                      {t("cloudAdmin.drawerMonthlyUsage")}
                    </span>
                    <span className="tabular-nums">
                      <strong className="font-semibold text-foreground">
                        {formatCloudBytes(userUsedBytes(drawerUser))}
                      </strong>{" "}
                      /{" "}
                      {drawerUser.monthlyRelayBytes > 0
                        ? `${formatCloudBytes(drawerUser.monthlyRelayBytes)} (${userUsagePct(drawerUser)}%)`
                        : t("cloudAdmin.unmeteredLabel")}
                    </span>
                  </div>
                  {drawerUser.monthlyRelayBytes > 0 && (
                    <UsageBar pct={userUsagePct(drawerUser)} />
                  )}
                  <div className="flex items-center justify-between pt-0.5">
                    <span className="text-[11.5px] text-muted-foreground tabular-nums">
                      {drawerUser.onlineHosts}/{drawerUser.maxOnlineHosts}{" "}
                      {t("cloudAdmin.hostsUnit")} · {drawerUser.deviceCount}/
                      {drawerUser.maxDevices > 0
                        ? `${drawerUser.maxDevices} ${t("cloudAdmin.devicesUnit")}`
                        : t("cloudAdmin.unlimitedDevicesLabel")}
                    </span>
                    <Button
                      type="button"
                      size="xs"
                      variant="ghost"
                      disabled={
                        userUsedBytes(drawerUser) === 0 ||
                        resetUsageMutation.isPending
                      }
                      onClick={() =>
                        resetUsageMutation.mutate({
                          accountId: drawerUser.id,
                          displayName: drawerUser.displayName || drawerUser.email,
                        })
                      }
                    >
                      {t("cloudAdmin.drawerResetUsage")}
                    </Button>
                  </div>
                </div>

                {/* Plan & Duration */}
                <div className="flex flex-col gap-2">
                  <span className="text-xs font-semibold text-muted-foreground">
                    {t("cloudAdmin.drawerPlanSection")}
                  </span>
                  <ToggleGroup
                    type="single"
                    variant="segmented"
                    required
                    className="w-full"
                    value={draftPlan}
                    onValueChange={(v) => {
                      if (v) setDraftPlan(v as "free" | "pro" | "max");
                    }}
                  >
                    <ToggleGroupItem value="free" className="flex-1">
                      Free
                    </ToggleGroupItem>
                    <ToggleGroupItem value="pro" className="flex-1">
                      Pro
                    </ToggleGroupItem>
                    <ToggleGroupItem value="max" className="flex-1">
                      Max
                    </ToggleGroupItem>
                  </ToggleGroup>

                  {draftPlan !== "free" && (
                    <>
                      <ToggleGroup
                        type="single"
                        variant="segmented"
                        size="sm"
                        required
                        className="w-full"
                        value={draftDur}
                        onValueChange={(v) => {
                          if (v) setDraftDur(v as DurationPreset);
                        }}
                      >
                        <ToggleGroupItem value="permanent" className="flex-1">
                          {t("cloudAdmin.durPermanent")}
                        </ToggleGroupItem>
                        <ToggleGroupItem value="30d" className="flex-1">
                          {t("cloudAdmin.dur30d")}
                        </ToggleGroupItem>
                        <ToggleGroupItem value="90d" className="flex-1">
                          {t("cloudAdmin.dur90d")}
                        </ToggleGroupItem>
                        <ToggleGroupItem value="1y" className="flex-1">
                          {t("cloudAdmin.dur1y")}
                        </ToggleGroupItem>
                        <ToggleGroupItem value="custom" className="flex-1">
                          {t("cloudAdmin.durCustom")}
                        </ToggleGroupItem>
                      </ToggleGroup>
                      {draftDur === "custom" && (
                        <Input
                          type="date"
                          className="h-8 tabular-nums"
                          value={draftCustomDate}
                          onChange={(e) => setDraftCustomDate(e.target.value)}
                        />
                      )}
                    </>
                  )}
                </div>

                {/* Custom Quota Override */}
                <div className="flex flex-col gap-2">
                  <div className="flex items-center justify-between">
                    <span className="text-xs font-semibold text-muted-foreground">
                      {t("cloudAdmin.drawerOverrideTitle")}
                    </span>
                    <Switch
                      checked={draftOverrideOn}
                      onCheckedChange={setDraftOverrideOn}
                    />
                  </div>
                  {draftOverrideOn && (
                    <div className="grid grid-cols-3 gap-2">
                      <div className="flex flex-col gap-1">
                        <label className="text-[11.5px] text-muted-foreground">
                          {t("cloudAdmin.fieldRelayGiB")}
                        </label>
                        <Input
                          type="number"
                          min={0}
                          className="h-8 tabular-nums"
                          placeholder={bytesToGiBInput(
                            drawerPlanDefaults?.monthlyRelayBytes,
                          )}
                          value={draftOvGiB}
                          onChange={(e) => setDraftOvGiB(e.target.value)}
                        />
                      </div>
                      <div className="flex flex-col gap-1">
                        <label className="text-[11.5px] text-muted-foreground">
                          {t("cloudAdmin.fieldOnlineHosts")}
                        </label>
                        <Input
                          type="number"
                          min={1}
                          className="h-8 tabular-nums"
                          placeholder={
                            drawerPlanDefaults
                              ? String(drawerPlanDefaults.maxOnlineHosts)
                              : ""
                          }
                          value={draftOvHosts}
                          onChange={(e) => setDraftOvHosts(e.target.value)}
                        />
                      </div>
                      <div className="flex flex-col gap-1">
                        <label className="text-[11.5px] text-muted-foreground">
                          {t("cloudAdmin.fieldMaxDevices")}
                        </label>
                        <Input
                          type="number"
                          min={0}
                          className="h-8 tabular-nums"
                          placeholder={
                            drawerPlanDefaults
                              ? String(drawerPlanDefaults.maxDevices)
                              : ""
                          }
                          value={draftOvDevices}
                          onChange={(e) => setDraftOvDevices(e.target.value)}
                        />
                      </div>
                    </div>
                  )}
                </div>

                {/* Reason */}
                <div className="flex flex-col gap-1">
                  <label className="text-xs font-medium text-muted-foreground">
                    {t("cloudAdmin.drawerReasonLabel")}
                  </label>
                  <Input
                    className="h-8 text-[12.5px]"
                    placeholder={t("cloudAdmin.drawerReasonPlaceholder")}
                    value={draftReason}
                    onChange={(e) => setDraftReason(e.target.value)}
                  />
                </div>

                {/* Devices Metadata */}
                <div className="flex flex-col gap-2">
                  <div className="flex items-center justify-between">
                    <span className="text-xs font-semibold text-muted-foreground">
                      {t("cloudAdmin.drawerDevicesTitle", {
                        count: drawerDevices.length,
                      })}
                    </span>
                    <Button
                      type="button"
                      size="xs"
                      variant="ghost"
                      disabled={disconnectMutation.isPending}
                      onClick={() =>
                        disconnectMutation.mutate({
                          accountId: drawerUser.id,
                          displayName: drawerUser.displayName || drawerUser.email,
                        })
                      }
                    >
                      <Unplug data-icon="inline-start" />
                      {t("cloudAdmin.drawerRefreshTunnels")}
                    </Button>
                  </div>
                  <div className="overflow-hidden rounded-lg border border-(--surface-border) bg-(--panel-background)">
                    {drawerDevices.length === 0 ? (
                      <div className="px-3 py-3 text-xs text-muted-foreground">
                        {t("cloudAdmin.drawerNoDevices")}
                      </div>
                    ) : (
                      drawerDevices.map((d) => (
                        <div
                          key={d.id}
                          className="flex items-center justify-between gap-2 border-b border-(--surface-border) px-3 py-2 text-xs last:border-b-0"
                        >
                          <span className="flex min-w-0 items-center gap-2">
                            <DeviceKindIcon
                              platform={d.platform}
                              role={d.role}
                            />
                            <span className="truncate font-medium">
                              {d.name}
                            </span>
                            {d.isRoot && (
                              <Badge
                                variant="secondary"
                                className="h-4 rounded-[4px] px-1 text-[10px]"
                              >
                                Root
                              </Badge>
                            )}
                          </span>
                          <span className="flex shrink-0 items-center gap-1.5 text-[11px] text-muted-foreground">
                            <span
                              className={cn(
                                "size-1.5 rounded-full",
                                d.online
                                  ? "bg-(--status-positive)"
                                  : "bg-muted-foreground/50",
                              )}
                            />
                            {d.online
                              ? t("cloudAdmin.drawerOnline")
                              : formatDateTimeShort(d.lastSeenAt)}
                          </span>
                        </div>
                      ))
                    )}
                  </div>
                </div>

                {/* Risk Actions */}
                <div className="flex items-center justify-between border-t border-(--surface-border) pt-3">
                  <span className="truncate text-xs text-muted-foreground">
                    {t("cloudAdmin.drawerRiskLabel")} ·{" "}
                    <span className="font-mono text-[11px]">
                      {drawerUser.id.slice(0, 8)}
                    </span>
                  </span>
                  <Button
                    type="button"
                    size="xs"
                    variant={
                      drawerUser.status === "suspended"
                        ? "outline"
                        : "destructive"
                    }
                    disabled={
                      drawerUser.id === currentAccountId ||
                      setStatusMutation.isPending
                    }
                    onClick={() =>
                      setStatusMutation.mutate({
                        accountId: drawerUser.id,
                        displayName: drawerUser.displayName || drawerUser.email,
                        status:
                          drawerUser.status === "suspended"
                            ? "active"
                            : "suspended",
                        reason: draftReason || undefined,
                      })
                    }
                  >
                    <Ban data-icon="inline-start" />
                    {drawerUser.status === "suspended"
                      ? t("cloudAdmin.restoreBtn")
                      : t("cloudAdmin.suspendBtn")}
                  </Button>
                </div>
              </div>

              <div className="flex shrink-0 items-center justify-between gap-2 border-t border-(--surface-border) bg-(--panel-background) px-4 py-3">
                <div>
                  {drawerIsStripe ? (
                    <label className="inline-flex cursor-pointer items-center gap-1.5 text-[11.5px] font-medium text-(--status-attention)">
                      <Checkbox
                        checked={draftStripeConfirmed}
                        onCheckedChange={(v) =>
                          setDraftStripeConfirmed(Boolean(v))
                        }
                      />
                      <span>{t("cloudAdmin.confirmStripeLabel")}</span>
                    </label>
                  ) : (
                    <span className="text-[11.5px] text-muted-foreground">
                      {t("cloudAdmin.saveInstantHint")}
                    </span>
                  )}
                </div>
                <div className="flex items-center gap-2">
                  <Button
                    type="button"
                    size="sm"
                    variant="ghost"
                    onClick={() => setDrawerUserId(null)}
                  >
                    {t("cloudAdmin.close")}
                  </Button>
                  <Button
                    type="button"
                    size="sm"
                    disabled={
                      saveEntitlementMutation.isPending ||
                      (drawerIsStripe && !draftStripeConfirmed)
                    }
                    onClick={() => {
                      const periodEnd =
                        draftPlan === "free"
                          ? null
                          : resolvePeriodEnd(draftDur, draftCustomDate);
                      const ovBytes =
                        draftOverrideOn && draftOvGiB.trim() !== ""
                          ? Math.round(Number(draftOvGiB) * GIB)
                          : null;
                      const ovHosts =
                        draftOverrideOn && draftOvHosts.trim() !== ""
                          ? Math.round(Number(draftOvHosts))
                          : null;
                      const ovDevices =
                        draftOverrideOn && draftOvDevices.trim() !== ""
                          ? Math.round(Number(draftOvDevices))
                          : null;
                      saveEntitlementMutation.mutate({
                        accountId: drawerUser.id,
                        displayName: drawerUser.displayName || drawerUser.email,
                        plan: draftPlan,
                        currentPeriodEnd: periodEnd,
                        overrideMonthlyRelayBytes: ovBytes,
                        overrideMaxOnlineHosts: ovHosts,
                        overrideMaxDevices: ovDevices,
                        reason: draftReason,
                        confirmStripeOverride: draftStripeConfirmed,
                      });
                    }}
                  >
                    {t("cloudAdmin.saveChanges")}
                  </Button>
                </div>
              </div>
            </>
          )}
        </aside>
      </main>

      {/* Single / Batch Grant Dialog */}
      <Dialog
        open={grantDialogMode !== null}
        onOpenChange={(open) => {
          if (!open) setGrantDialogMode(null);
        }}
      >
        <DialogContent className="sm:max-w-[460px]">
          <DialogHeader>
            <DialogTitle>
              {grantDialogMode === "batch"
                ? t("cloudAdmin.modalBatchTitle", { count: selectedIds.size })
                : t("cloudAdmin.modalSingleTitle")}
            </DialogTitle>
            <DialogDescription>
              {grantDialogMode === "batch"
                ? t("cloudAdmin.modalBatchDesc")
                : t("cloudAdmin.modalSingleDesc")}
            </DialogDescription>
          </DialogHeader>

          <div className="flex flex-col gap-3.5 py-1">
            {grantDialogMode === "single" && (
              <div className="flex flex-col gap-1.5">
                <label className="text-xs font-medium text-muted-foreground">
                  {t("cloudAdmin.modalSearchEmail")}
                </label>
                <div className="relative">
                  <Search className="pointer-events-none absolute top-1/2 left-2.5 size-3.5 -translate-y-1/2 text-muted-foreground" />
                  <Input
                    value={modalSearch}
                    onChange={(e) => {
                      setModalSearch(e.target.value);
                      setModalPickedUser(null);
                      setModalStripeConfirmed(false);
                    }}
                    placeholder={t("cloudAdmin.modalSearchPlaceholder")}
                    className="pl-8"
                  />
                </div>
                {modalPickedUser ? (
                  <div className="flex items-center justify-between rounded-lg border border-(--surface-border) bg-(--panel-background) px-3 py-2 text-xs">
                    <div className="min-w-0">
                      <div className="flex items-center gap-1.5">
                        <strong className="truncate font-medium">
                          {modalPickedUser.displayName || modalPickedUser.email}
                        </strong>
                        <PlanBadge
                          plan={modalPickedUser.plan}
                          provider={modalPickedUser.provider}
                        />
                      </div>
                      <div className="truncate text-[11px] text-muted-foreground">
                        {modalPickedUser.email}
                      </div>
                    </div>
                    <Button
                      type="button"
                      size="icon-sm"
                      variant="ghost"
                      onClick={() => {
                        setModalPickedUser(null);
                        setModalStripeConfirmed(false);
                      }}
                    >
                      <X className="size-3.5" />
                    </Button>
                  </div>
                ) : (
                  <div className="max-h-40 overflow-y-auto rounded-lg border border-(--surface-border) bg-(--panel-background)">
                    {(modalSearchQuery.data?.users ?? []).length === 0 ? (
                      <div className="px-3 py-3 text-xs text-muted-foreground">
                        {t("cloudAdmin.modalNoMatch")}
                      </div>
                    ) : (
                      modalSearchQuery.data?.users.map((u) => (
                        <button
                          key={u.id}
                          type="button"
                          onClick={() => {
                            setModalPickedUser(u);
                            setModalStripeConfirmed(false);
                          }}
                          className="flex w-full items-center justify-between gap-2 border-b border-(--surface-border) px-3 py-2 text-left text-xs transition-colors last:border-b-0 hover:bg-control-hover"
                        >
                          <div className="min-w-0">
                            <div className="truncate font-medium">
                              {u.displayName || u.email}
                            </div>
                            <div className="truncate text-[11px] text-muted-foreground">
                              {u.email}
                            </div>
                          </div>
                          <PlanBadge plan={u.plan} provider={u.provider} />
                        </button>
                      ))
                    )}
                  </div>
                )}

                {modalPickedUser?.provider === "stripe" &&
                  (modalPickedUser.subStatus === "active" ||
                    modalPickedUser.subStatus === "trialing") && (
                    <div className="flex flex-col gap-2 rounded-lg bg-(--status-attention)/12 px-3 py-2 text-xs text-(--status-attention)">
                      <div className="flex items-start gap-2">
                        <AlertTriangle className="mt-0.5 size-4 shrink-0" />
                        <span>
                          {t("cloudAdmin.drawerStripeWarning", {
                            customer:
                              modalPickedUser.externalCustomerId || "Stripe",
                          })}
                        </span>
                      </div>
                      <label className="inline-flex cursor-pointer items-center gap-1.5 font-medium">
                        <Checkbox
                          checked={modalStripeConfirmed}
                          onCheckedChange={(v) =>
                            setModalStripeConfirmed(Boolean(v))
                          }
                        />
                        <span>{t("cloudAdmin.confirmStripeLabel")}</span>
                      </label>
                    </div>
                  )}
              </div>
            )}

            <div className="flex flex-col gap-1.5">
              <label className="text-xs font-medium text-muted-foreground">
                {t("cloudAdmin.modalTargetPlan")}
              </label>
              <ToggleGroup
                type="single"
                variant="segmented"
                required
                className="w-full"
                value={modalPlan}
                onValueChange={(v) => {
                  if (v) setModalPlan(v as "pro" | "max");
                }}
              >
                <ToggleGroupItem value="pro" className="flex-1">
                  Pro
                </ToggleGroupItem>
                <ToggleGroupItem value="max" className="flex-1">
                  Max
                </ToggleGroupItem>
              </ToggleGroup>
            </div>

            <div className="flex flex-col gap-1.5">
              <label className="text-xs font-medium text-muted-foreground">
                {t("cloudAdmin.modalDuration")}
              </label>
              <ToggleGroup
                type="single"
                variant="segmented"
                size="sm"
                required
                className="w-full"
                value={modalDur}
                onValueChange={(v) => {
                  if (v)
                    setModalDur(v as Exclude<DurationPreset, "custom">);
                }}
              >
                <ToggleGroupItem value="permanent" className="flex-1">
                  {t("cloudAdmin.durPermanent")}
                </ToggleGroupItem>
                <ToggleGroupItem value="30d" className="flex-1">
                  {t("cloudAdmin.dur30d")}
                </ToggleGroupItem>
                <ToggleGroupItem value="90d" className="flex-1">
                  {t("cloudAdmin.dur90d")}
                </ToggleGroupItem>
                <ToggleGroupItem value="1y" className="flex-1">
                  {t("cloudAdmin.dur1y")}
                </ToggleGroupItem>
              </ToggleGroup>
            </div>

            <div className="flex flex-col gap-1.5">
              <label className="text-xs font-medium text-muted-foreground">
                {t("cloudAdmin.drawerReasonLabel")}
              </label>
              <Input
                value={modalReason}
                onChange={(e) => setModalReason(e.target.value)}
                placeholder={t("cloudAdmin.drawerReasonPlaceholder")}
              />
            </div>
          </div>

          <DialogFooter>
            <Button
              type="button"
              variant="ghost"
              size="sm"
              onClick={() => setGrantDialogMode(null)}
            >
              {t("cloudWeb.cancel")}
            </Button>
            <Button
              type="button"
              size="sm"
              disabled={
                saveEntitlementMutation.isPending ||
                batchGrantMutation.isPending ||
                (grantDialogMode === "single" &&
                  (!modalPickedUser ||
                    (modalPickedUser.provider === "stripe" &&
                      (modalPickedUser.subStatus === "active" ||
                        modalPickedUser.subStatus === "trialing") &&
                      !modalStripeConfirmed)))
              }
              onClick={() => {
                const periodEnd = resolvePeriodEnd(modalDur, "");
                if (grantDialogMode === "batch") {
                  batchGrantMutation.mutate({
                    accountIds: Array.from(selectedIds),
                    plan: modalPlan,
                    currentPeriodEnd: periodEnd,
                    reason: modalReason,
                  });
                  return;
                }
                if (!modalPickedUser) return;
                saveEntitlementMutation.mutate(
                  {
                    accountId: modalPickedUser.id,
                    displayName:
                      modalPickedUser.displayName || modalPickedUser.email,
                    plan: modalPlan,
                    currentPeriodEnd: periodEnd,
                    reason: modalReason,
                    confirmStripeOverride: modalStripeConfirmed,
                  },
                  {
                    onSuccess: () => {
                      setGrantDialogMode(null);
                      jumpToUserDrawer(modalPickedUser.id);
                    },
                  },
                );
              }}
            >
              {t("cloudAdmin.modalConfirm")}
            </Button>
          </DialogFooter>
        </DialogContent>
      </Dialog>
    </div>
  );
}
