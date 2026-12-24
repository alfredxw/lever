import { CaptureTools } from "./CaptureTools";
import { useEffect, useLayoutEffect, useMemo, useRef, useState } from "react";
import { createPortal } from "react-dom";
import {
  ArrowLeft,
  ArrowRight,
  Camera,
  Download,
  ExternalLink,
  Globe,
  Maximize2,
  Minus,
  MoreVertical,
  PictureInPicture2,
  Plus,
  RefreshCw,
  RotateCcw,
  RotateCw,
  MousePointer2,
  Smartphone,
  X,
} from "lucide-react";
import { useQuery } from "@tanstack/react-query";
import { isDesktopApp } from "@/api/desktop";
import { useTranslation } from "react-i18next";
import { toast } from "sonner";
import {
  Browser,
  events,
  type BrowserElement,
  type BrowserProfile,
  type BrowserState,
} from "@/api/desktop";
import type { WorkspaceTab } from "@/components/workbench/useWorkspaces";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from "@/components/ui/dialog";
import {
  DropdownMenu,
  DropdownMenuContent,
  DropdownMenuItem,
  DropdownMenuLabel,
  DropdownMenuSub,
  DropdownMenuSubContent,
  DropdownMenuSubTrigger,
  DropdownMenuRadioGroup,
  DropdownMenuRadioItem,
  DropdownMenuSeparator,
  DropdownMenuTrigger,
} from "@/components/ui/dropdown-menu";
import { useHost } from "@/api/hostContext";
import type { DiscoveredPort } from "@/api/types.gen";
import { usePreferences } from "@/features/settings/Preferences";
import { useEventCallback } from "@/hooks/useEventCallback";
import { browserAddress } from "./browserAddress";
import { BrowserImportDialog } from "./BrowserImportDialog";
import {
  findBrowserProfile,
  resolveBrowserProfiles,
  resolveDefaultBrowserProfileId,
} from "./browserProfiles";
import { trackBrowserSurface } from "./browserSurface";
import LiveBrowserPanel from "./LiveBrowserPanel";
import RemotePreviewPanel from "./RemotePreviewPanel";
import "./browser.css";

type BrowserTab = Extract<WorkspaceTab, { kind: "browser" }>;
export type BrowserContext = { element: BrowserElement } | { file: File };
const zoomLevels = [0.5, 0.67, 0.75, 0.9, 1, 1.1, 1.25, 1.5, 1.75, 2, 2.5, 3];

type BrowserPanelProps = {
  tab: BrowserTab;
  agent: string;
  visible: boolean;
  floating: boolean;
  onFloat: (value: boolean) => void;
  onLocation: (url: string, title: string) => void;
  onProfileChange?: (profileId: string) => void;
  onFocus: () => void;
  onAdd?: (context: BrowserContext) => void;
};

function isLoopbackUrl(raw?: string): boolean {
  if (!raw) return false;
  try {
    const u = new URL(raw);
    const h = u.hostname.toLowerCase();
    return h === "localhost" || h === "127.0.0.1" || h === "::1" || h === "[::1]";
  } catch {
    return /^https?:\/\/(localhost|127\.0\.0\.1|\[::1\])/i.test(raw);
  }
}

export default function BrowserPanel(props: BrowserPanelProps) {
  const host = useHost();
  const preferPreview = isLoopbackUrl(props.tab.url);
  const canUseLive = host.capabilities.browser;
  const [surface, setSurface] = useState<"live" | "preview">(() =>
    !preferPreview && canUseLive ? "live" : "preview",
  );
  if (!isDesktopApp() || host.isRemote) {
    if (canUseLive && surface === "live") {
      return (
        <LiveBrowserPanel
          sessionId={props.tab.sourceConversation}
          visible={props.visible || props.floating}
          onLocation={props.onLocation}
          onFocus={props.onFocus}
          onAdd={props.onAdd}
          onSwitchToPreview={() => setSurface("preview")}
        />
      );
    }
    return (
      <RemotePreviewPanel
        initialUrl={props.tab.url ?? ""}
        visible={props.visible || props.floating}
        onLocation={props.onLocation}
        onFocus={props.onFocus}
        onAdd={props.onAdd}
      />
    );
  }
  return <DesktopBrowserPanel {...props} />;
}

function DesktopBrowserPanel({
  tab,
  agent,
  visible,
  floating,
  onFloat,
  onLocation,
  onProfileChange,
  onFocus,
  onAdd,
}: BrowserPanelProps) {
  const { t } = useTranslation();
  const host = useHost();
  const { preferences, updatePreferences } = usePreferences();
  const desktop = isDesktopApp();
  const [marking, setMarking] = useState(false);
  const slot = useRef<HTMLDivElement>(null);
  const input = useRef<HTMLInputElement>(null);
  const initialURL = useRef(tab.url ?? "");
  const [state, setState] = useState<BrowserState>();
  const [fault, setFault] = useState("");
  const [draft, setDraft] = useState<string | null>(null);
  const [picked, setPicked] = useState<BrowserElement | null>(null);
  const picking = useRef(0);
  const [pickActive, setPickActive] = useState(false);
  const [clear, setClear] = useState<"clearCookies" | "clearCache">();
  const [importOpen, setImportOpen] = useState(false);
  const [device, setDevice] = useState(false);
  const [size, setSize] = useState([390, 844]);
  const [menu, setMenu] = useState(false);
  const [menuImage, setMenuImage] = useState("");
  const menuGeneration = useRef(0);
  const captureGeneration = useRef(0);
  const shown = visible || floating;
  const [retry, setRetry] = useState(0);

  const allProfiles = useMemo(
    () => resolveBrowserProfiles(preferences.browserProfiles),
    [preferences.browserProfiles],
  );
  const defaultProfileId = useMemo(
    () =>
      resolveDefaultBrowserProfileId(
        preferences.browserProfiles,
        preferences.browserDefaultProfileId,
      ),
    [preferences.browserProfiles, preferences.browserDefaultProfileId],
  );
  const effectiveProfileId = useMemo(() => {
    if (tab.profileId && findBrowserProfile(allProfiles, tab.profileId)) {
      return tab.profileId;
    }
    return defaultProfileId;
  }, [tab.profileId, allProfiles, defaultProfileId]);
  const initialProfileRef = useRef(effectiveProfileId);
  const activeProfile =
    findBrowserProfile(allProfiles, state?.profileId ?? effectiveProfileId) ??
    allProfiles[0];
  function profileLabel(profile: BrowserProfile | undefined): string {
    if (!profile || profile.id === "default") return t("browser.profileDefault");
    if (profile.id === "incognito") return t("browser.profileIncognito");
    return profile.name;
  }
  const activeProfileLabel = profileLabel(activeProfile);

  const address = state?.url || tab.url || "";
  const loaded = !!state?.url && !state.error;
  const ports = useQuery({
    queryKey: ["discovered-ports", host.id],
    queryFn: ({ signal }) => host.api<DiscoveredPort[]>("/ports", undefined, undefined, signal),
    enabled: shown && desktop && (menu || !address),
    staleTime: 10_000,
    retry: false,
  });
  const httpPorts = (ports.data ?? []).filter((p) => p.http).slice(0, 6);
  const update = useEventCallback((next: BrowserState) => {
    setState(next);
    if (next.url)
      onLocation(
        next.url,
        next.title ||
          (browserAddress(next.url) && new URL(next.url).host) ||
          next.url,
      );
  });
  const focused = useEventCallback(onFocus);
  const cancel = useEventCallback(() => {
    picking.current++;
    setPickActive(false);
    if (pickActive) void Browser.cancelPick(tab.id).catch(() => {});
  });
  useEffect(() => {
    if (!desktop) return;
    let live = true;
    let received = false;
    const off = events.leverBrowserChanged.on((next) => {
      if (next.id === tab.id && live) {
        received = true;
        update(next);
      }
    });
    const offPress = events.leverBrowserPressed.on((id) => {
      if (id === tab.id) focused();
    });
    setFault("");
    void Browser.open(
      agent,
      tab.id,
      initialURL.current,
      initialProfileRef.current,
    ).then(
      (next) => {
        if (live && !received) update(next);
      },
      (error) => {
        if (live) setFault(String(error));
      },
    );
    return () => {
      live = false;
      off();
      offPress();
    };
  }, [agent, desktop, tab.id, retry, focused, update]);

  useEffect(() => {
    if (!desktop || !state) return;
    if (state.profileId && state.profileId !== effectiveProfileId) {
      void Browser.command(tab.id, "setProfile", effectiveProfileId).catch(
        (reason) => toast.error(String(reason)),
      );
    }
  }, [desktop, state, tab.id, effectiveProfileId]);
  const addToDraft = useEventCallback((context: BrowserContext) => {
    if (shown) onAdd?.(context);
  });
  useLayoutEffect(
    () => () => {
      captureGeneration.current++;
    },
    [shown, tab.id],
  );
  useLayoutEffect(() => {
    if (
      !shown ||
      !desktop ||
      !loaded ||
      !slot.current ||
      marking ||
      menu ||
      clear ||
      importOpen
    )
      return;
    return trackBrowserSurface(tab.id, slot.current, device ? size : undefined);
  }, [desktop, shown, loaded, tab.id, marking, menu, clear, importOpen, floating, device, size]);
  useEffect(() => {
    if (!shown || !desktop) return;
    return () => {
      cancel();
    };
  }, [shown, desktop, tab.id, cancel]);
  useEffect(() => {
    if (shown && !address) input.current?.focus();
  }, [shown, address]);
  const error = (reason: unknown) => toast.error(String(reason));
  const command = (action: string, value = "") =>
    Browser.command(tab.id, action, value).catch(error);
  function navigate(target?: string) {
    const url = browserAddress(target ?? draft ?? address);
    if (!url) {
      toast.error(t("browser.invalid"));
      input.current?.focus();
      return;
    }
    if (!desktop) {
      window.open(url, "_blank", "noopener,noreferrer");
      onLocation(url, new URL(url).host);
    } else {
      setPicked(null);
      void command("navigate", url);
    }
    setDraft(null);
    input.current?.blur();
  }
  async function selectElement() {
    if (pickActive) {
      cancel();
      return;
    }
    const generation = ++picking.current;
    setPickActive(true);
    setPicked(null);
    try {
      const element = await Browser.pick(tab.id);
      if (picking.current === generation) setPicked(element);
    } catch (reason) {
      if (picking.current === generation) error(reason);
    } finally {
      if (picking.current === generation) setPickActive(false);
    }
  }
  async function capture() {
    const generation = captureGeneration.current;
    try {
      const png = await Browser.screenshot(tab.id);
      if (captureGeneration.current !== generation) return;
      const bytes = Uint8Array.from(atob(png), (char) => char.charCodeAt(0));
      const file = new File([bytes], "screenshot.png", { type: "image/png" });
      addToDraft({ file });
    } catch (reason) {
      error(reason);
    }
  }
  function changeMenu(open: boolean) {
    const generation = ++menuGeneration.current;
    setMenuImage("");
    if (open && loaded) {
      void ports.refetch();
      let opened = false;
      const openNow = () => {
        if (opened || menuGeneration.current !== generation) return;
        opened = true;
        setMenu(true);
      };
      const timer = window.setTimeout(openNow, 120);
      void Browser.screenshot(tab.id)
        .then((data) => {
          if (menuGeneration.current === generation) {
            setMenuImage("data:image/png;base64," + data);
          }
        })
        .catch(() => {})
        .finally(() => {
          window.clearTimeout(timer);
          openNow();
        });
      return;
    }
    setMenu(open);
    if (open) void ports.refetch();
  }
  function icon(
    label: string,
    Icon: typeof Globe,
    action: () => void,
    disabled = false,
    className?: string,
    pressed?: boolean,
  ) {
    return (
      <Button
        type="button"
        size="icon-sm"
        variant={pressed ? "secondary" : "ghost"}
        aria-label={label}
        title={label}
        disabled={disabled}
        className={className}
        aria-pressed={pressed}
        onClick={action}
      >
        <Icon />
      </Button>
    );
  }
  const zoom = state?.zoom ?? 1;
  const screen = (
    <section
      className={floating ? "browser-panel browser-float" : "browser-panel"}
      aria-label={t("workspace.browser")}
    >
      <form
        className="browser-toolbar"
        onSubmit={(event) => {
          event.preventDefault();
          navigate();
        }}
      >
        {desktop && (
          <>
            {icon(
              t("browser.back"),
              ArrowLeft,
              () => void command("back"),
              !state?.back,
              "browser-history",
            )}
            {icon(
              t("browser.forward"),
              ArrowRight,
              () => void command("forward"),
              !state?.forward,
              "browser-history",
            )}
            {icon(
              t(state?.loading ? "browser.stop" : "browser.reload"),
              state?.loading ? X : RotateCw,
              () => void command(state?.loading ? "stop" : "reload"),
              !address,
              "browser-history",
            )}
          </>
        )}
        <Input
          ref={input}
          className="browser-address"
          value={draft ?? address}
          spellCheck={false}
          autoComplete="off"
          aria-label={t("browser.address")}
          placeholder={t("browser.address")}
          onFocus={(event) => {
            event.currentTarget.select();
          }}
          onChange={(event) => setDraft(event.target.value)}
          onKeyDown={(event) => {
            if (event.key === "Escape") {
              setDraft(null);
              event.currentTarget.blur();
            }
            if (
              event.key === "Enter" &&
              (event.nativeEvent.isComposing ||
                event.nativeEvent.keyCode === 229)
            )
              event.preventDefault();
          }}
        />
        {!desktop ? (
          <Button
            size="icon-sm"
            variant="ghost"
            aria-label={t("browser.external")}
            title={t("browser.external")}
            type="submit"
          >
            <ExternalLink />
          </Button>
        ) : (
          <>
            {icon(
              t(pickActive ? "browser.cancelPick" : "browser.pick"),
              MousePointer2,
              () => void selectElement(),
              !loaded || !onAdd,
              undefined,
              pickActive,
            )}
            {shown && onAdd && (
              <CaptureTools
                key={tab.id}
                disabled={!loaded || pickActive}
                overlay={setMarking}
                frame={async () => {
                  const img = new Image();
                  img.src =
                    "data:image/png;base64," +
                    (await Browser.screenshot(tab.id));
                  await img.decode();
                  return img;
                }}
                add={(file) => addToDraft({ file })}
              />
            )}
            {icon(
              t("browser.capture"),
              Camera,
              () => void capture(),
              !loaded || !onAdd,
              "browser-secondary",
            )}
            {icon(
              t(floating ? "browser.dock" : "browser.float"),
              floating ? Maximize2 : PictureInPicture2,
              () => onFloat(!floating),
              !loaded,
              "browser-secondary",
              floating,
            )}
            <DropdownMenu open={menu} onOpenChange={changeMenu}>
              <DropdownMenuTrigger asChild>
                <Button
                  type="button"
                  size="icon-sm"
                  variant="ghost"
                  title={t("browser.more")}
                  aria-label={t("browser.more")}
                >
                  <MoreVertical />
                </Button>
              </DropdownMenuTrigger>
              <DropdownMenuContent align="end" className="min-w-52">
                <div
                  className="browser-overflow"
                  data-narrow={
                    (slot.current?.parentElement &&
                      slot.current.parentElement.clientWidth < 440) ||
                    undefined
                  }
                >
                  <DropdownMenuItem
                    disabled={!state?.back}
                    onSelect={() => void command("back")}
                  >
                    {t("browser.back")}
                  </DropdownMenuItem>
                  <DropdownMenuItem
                    disabled={!state?.forward}
                    onSelect={() => void command("forward")}
                  >
                    {t("browser.forward")}
                  </DropdownMenuItem>
                  <DropdownMenuItem
                    disabled={!address}
                    onSelect={() =>
                      void command(state?.loading ? "stop" : "reload")
                    }
                  >
                    {t(state?.loading ? "browser.stop" : "browser.reload")}
                  </DropdownMenuItem>
                  <DropdownMenuItem
                    disabled={!loaded || !onAdd}
                    onSelect={() => void capture()}
                  >
                    {t("browser.capture")}
                  </DropdownMenuItem>
                  <DropdownMenuItem
                    disabled={!loaded}
                    onSelect={() => onFloat(!floating)}
                  >
                    {t(floating ? "browser.dock" : "browser.float")}
                  </DropdownMenuItem>
                  <DropdownMenuSeparator />
                </div>
                <DropdownMenuSub>
                  <DropdownMenuSubTrigger>
                    <span>{t("browser.ports")}</span>
                    {ports.data && ports.data.length > 0 && (
                      <span className="ml-auto pl-2 text-xs text-muted-foreground tabular-nums">
                        {ports.data.length}
                      </span>
                    )}
                  </DropdownMenuSubTrigger>
                  <DropdownMenuSubContent className="w-64">
                    <DropdownMenuLabel className="flex items-center justify-between text-xs">
                      <span>{t("browser.discoveredPorts")}</span>
                      <Button
                        type="button"
                        variant="ghost"
                        size="icon-xs"
                        aria-label={t("browser.reload")}
                        onClick={(event) => {
                          event.preventDefault();
                          event.stopPropagation();
                          void ports.refetch();
                        }}
                      >
                        <RefreshCw
                          size={12}
                          className={
                            ports.isFetching
                              ? "motion-safe:animate-spin"
                              : undefined
                          }
                        />
                      </Button>
                    </DropdownMenuLabel>
                    <DropdownMenuSeparator />
                    {!ports.data?.length ? (
                      <div className="px-2 py-3 text-center text-xs text-muted-foreground">
                        {t("browser.noPorts")}
                      </div>
                    ) : (
                      ports.data.map((p) => (
                        <DropdownMenuItem
                          key={p.port}
                          onSelect={() => navigate(p.url)}
                          className="flex items-center justify-between gap-2 text-xs"
                        >
                          <span className="truncate font-medium tabular-nums">
                            :{p.port} {p.title || p.process || "HTTP"}
                          </span>
                          <span className="shrink-0 text-[11px] text-muted-foreground">
                            {p.http ? "HTTP" : "TCP"}
                          </span>
                        </DropdownMenuItem>
                      ))
                    )}
                  </DropdownMenuSubContent>
                </DropdownMenuSub>
                <DropdownMenuSeparator />
                <DropdownMenuItem
                  disabled={!address}
                  onSelect={() => void command("hardReload")}
                >
                  {t("browser.hardReload")}
                </DropdownMenuItem>
                <DropdownMenuItem
                  disabled={!loaded}
                  onSelect={() => void command("inspect")}
                >
                  {t("browser.inspect")}
                </DropdownMenuItem>
                <DropdownMenuItem
                  disabled={!loaded}
                  onSelect={() => void command("window")}
                >
                  {t("browser.window")}
                </DropdownMenuItem>
                <DropdownMenuItem
                  disabled={!loaded}
                  onSelect={() => setDevice(!device)}
                >
                  {t(device ? "browser.hideDevice" : "browser.device")}
                </DropdownMenuItem>
                {state?.appearance && (
                  <DropdownMenuSub>
                    <DropdownMenuSubTrigger disabled={!loaded}>
                      {t("settings.appearance")}
                    </DropdownMenuSubTrigger>
                    <DropdownMenuSubContent>
                      <DropdownMenuRadioGroup
                        value={state.appearance}
                        onValueChange={(value) =>
                          void command("appearance", value)
                        }
                      >
                        {(["system", "light", "dark"] as const).map((value) => (
                          <DropdownMenuRadioItem key={value} value={value}>
                            {t(`settings.${value}`)}
                          </DropdownMenuRadioItem>
                        ))}
                      </DropdownMenuRadioGroup>
                    </DropdownMenuSubContent>
                  </DropdownMenuSub>
                )}
                <DropdownMenuSeparator />
                <div className="flex items-center gap-1 px-1.5 text-control">
                  <span className="mr-auto">{t("browser.zoom")}</span>
                  {icon(
                    t("browser.zoomOut"),
                    Minus,
                    () =>
                      void command(
                        "zoom",
                        String(
                          zoomLevels.filter((level) => level < zoom).at(-1),
                        ),
                      ),
                    !loaded || zoom <= 0.5,
                  )}
                  <span className="tabular-nums">
                    {Math.round(zoom * 100)}%
                  </span>
                  {icon(
                    t("browser.zoomIn"),
                    Plus,
                    () =>
                      void command(
                        "zoom",
                        String(zoomLevels.find((level) => level > zoom)),
                      ),
                    !loaded || zoom >= 3,
                  )}
                  {icon(
                    t("browser.resetZoom"),
                    RotateCcw,
                    () => void command("zoom", "1"),
                    !loaded || zoom === 1,
                  )}
                </div>
                <DropdownMenuSeparator />
                <DropdownMenuSub>
                  <DropdownMenuSubTrigger disabled={!state}>
                    <span className="truncate">
                      {t("browser.profileNamed", { name: activeProfileLabel })}
                    </span>
                  </DropdownMenuSubTrigger>
                  <DropdownMenuSubContent className="min-w-44">
                    <DropdownMenuRadioGroup
                      value={effectiveProfileId}
                      onValueChange={(value) => {
                        onProfileChange?.(value);
                        void command("setProfile", value);
                      }}
                    >
                      {allProfiles.map((profile) => (
                        <DropdownMenuRadioItem
                          key={profile.id}
                          value={profile.id}
                        >
                          <span className="truncate">
                            {profileLabel(profile)}
                          </span>
                        </DropdownMenuRadioItem>
                      ))}
                    </DropdownMenuRadioGroup>
                  </DropdownMenuSubContent>
                </DropdownMenuSub>
                <DropdownMenuItem onSelect={() => setImportOpen(true)}>
                  <Download className="mr-2 size-3.5" aria-hidden="true" />
                  {t("browser.import.menuAction")}
                </DropdownMenuItem>
                {(["clearCookies", "clearCache"] as const).map((kind) => (
                  <DropdownMenuItem
                    key={kind}
                    disabled={!state}
                    onSelect={() => setClear(kind)}
                  >
                    {t(`browser.${kind}`)}
                  </DropdownMenuItem>
                ))}
              </DropdownMenuContent>
            </DropdownMenu>
          </>
        )}
      </form>
      {device && (
        <div className="browser-device">
          <Smartphone size={15} />
          <select
            aria-label={t("browser.devicePreset")}
            value={size.join("x")}
            onChange={(event) =>
              setSize(event.target.value.split("x").map(Number))
            }
          >
            {!["390x844", "768x1024", "1280x800"].includes(size.join("x")) && (
              <option value={size.join("x")}>{t("browser.custom")}</option>
            )}
            <option value="390x844">{t("browser.phone")}</option>
            <option value="768x1024">{t("browser.tablet")}</option>
            <option value="1280x800">{t("browser.laptop")}</option>
          </select>
          {size.map((value, index) => (
            <Input
              key={index + ":" + value}
              type="number"
              min={120}
              max={4096}
              aria-label={t(index ? "browser.height" : "browser.width")}
              defaultValue={value}
              onBlur={(event) => {
                const number = Number(event.target.value);
                if (Number.isInteger(number) && number >= 120 && number <= 4096)
                  setSize(
                    size.map((old, axis) => (axis === index ? number : old)),
                  );
                else event.target.value = String(value);
              }}
            />
          ))}
          {icon(t("browser.rotate"), RotateCw, () =>
            setSize([size[1], size[0]]),
          )}
          {icon(t("browser.hideDevice"), X, () => setDevice(false))}
        </div>
      )}
      {picked && (
        <div className="browser-selection">
          <MousePointer2 size={15} />
          <span title={picked.selector}>
            {picked.tag} {picked.text}
          </span>
          <Button
            size="sm"
            disabled={!onAdd}
            onClick={() => {
              onAdd?.({ element: picked });
              setPicked(null);
            }}
          >
            {t("files.addToChat")}
          </Button>
          {icon(t("common.cancel"), X, () => setPicked(null))}
        </div>
      )}
      <div className="browser-canvas">
        <div
          ref={slot}
          className="browser-surface"
          style={
            device
              ? {
                  aspectRatio: size.join(" / "),
                  width: `min(100%, ${size[0]}px, calc(100cqh * ${size[0] / size[1]}))`,
                  height: "auto",
                  alignSelf: "start",
                }
              : undefined
          }
        >
          {menuImage && <img src={menuImage} alt="" />}
          {(!desktop || !address || state?.error || fault) && (
            <div className="browser-empty">
              <Globe size={24} />
              <p>
                {fault ||
                  state?.error ||
                  t(desktop ? "browser.address" : "browser.webHint")}
              </p>
              {desktop && !address && !fault && !state?.error && httpPorts.length > 0 && (
                <div className="mt-1 flex max-w-md flex-wrap justify-center gap-1.5">
                  {httpPorts.map((p) => (
                    <Button
                      key={p.port}
                      type="button"
                      variant="outline"
                      size="sm"
                      className="h-7 max-w-[220px] gap-1.5 px-2.5 text-xs font-normal tabular-nums"
                      onClick={() => navigate(p.url)}
                      title={p.url}
                    >
                      <span className="truncate">
                        :{p.port} {p.title || p.process || "HTTP"}
                      </span>
                    </Button>
                  ))}
                </div>
              )}
              {(fault || state?.error) && (
                <Button
                  variant="outline"
                  size="sm"
                  onClick={() =>
                    fault ? setRetry(retry + 1) : void command("reload")
                  }
                >
                  {t("browser.reload")}
                </Button>
              )}
            </div>
          )}
        </div>
      </div>
      <Dialog
        open={!!clear}
        onOpenChange={(open) => {
          if (!open) setClear(undefined);
        }}
      >
        <DialogContent>
          <DialogHeader>
            <DialogTitle>{clear && t(`browser.${clear}`)}</DialogTitle>
            <DialogDescription>
              {t("browser.clearProfileScope", { name: activeProfileLabel })}
            </DialogDescription>
          </DialogHeader>
          <DialogFooter>
            <Button variant="outline" onClick={() => setClear(undefined)}>
              {t("common.cancel")}
            </Button>
            <Button
              onClick={() => {
                if (clear) void command(clear);
                setClear(undefined);
              }}
            >
              {t("browser.clear")}
            </Button>
          </DialogFooter>
        </DialogContent>
      </Dialog>
      <BrowserImportDialog
        open={importOpen}
        onOpenChange={setImportOpen}
        currentUrl={address || undefined}
        userProfiles={preferences.browserProfiles}
        onCreateProfile={(profile) => {
          updatePreferences({
            browserProfiles: [...preferences.browserProfiles, profile],
          });
        }}
        onImported={({ targetProfileId, shouldReload }) => {
          if (!shouldReload) return;
          if (targetProfileId !== effectiveProfileId) {
            onProfileChange?.(targetProfileId);
            void command("setProfile", targetProfileId);
          } else if (address) {
            void command("reload");
          }
        }}
      />
    </section>
  );
  return floating ? createPortal(screen, document.body) : screen;
}
