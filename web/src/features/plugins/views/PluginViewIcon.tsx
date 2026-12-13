import { useEffect, useRef } from "react";
import { useQuery } from "@tanstack/react-query";
import {
  Activity,
  BarChart3,
  BookOpen,
  Bookmark,
  Bot,
  Box,
  Brain,
  Calendar,
  Clock,
  Code,
  Compass,
  Cpu,
  Database,
  FileText,
  Flame,
  Folder,
  GitBranch,
  Globe,
  Heart,
  Home,
  Inbox,
  Kanban,
  Key,
  Layers,
  LayoutDashboard,
  LayoutGrid,
  Lightbulb,
  Link,
  List,
  ListTodo,
  Mail,
  Map,
  MessageSquare,
  Music,
  Newspaper,
  NotebookText,
  Package,
  Palette,
  PanelRight,
  Play,
  Plus,
  Puzzle,
  Radar,
  Rocket,
  Rss,
  ScrollText,
  Search,
  Server,
  Settings,
  Shield,
  SlidersHorizontal,
  Sparkles,
  Star,
  Table,
  Tag,
  Terminal,
  Users,
  Workflow,
  Wrench,
  Zap,
  type LucideIcon,
} from "lucide-react";
import { clientApi } from "@/api/client";

const lucideIcons: Record<string, LucideIcon> = {
  activity: Activity,
  "bar-chart-3": BarChart3,
  "chart-bar": BarChart3,
  "book-open": BookOpen,
  bookmark: Bookmark,
  bot: Bot,
  box: Box,
  brain: Brain,
  calendar: Calendar,
  clock: Clock,
  code: Code,
  compass: Compass,
  cpu: Cpu,
  database: Database,
  "file-text": FileText,
  flame: Flame,
  folder: Folder,
  "git-branch": GitBranch,
  globe: Globe,
  heart: Heart,
  home: Home,
  inbox: Inbox,
  kanban: Kanban,
  key: Key,
  layers: Layers,
  "layout-dashboard": LayoutDashboard,
  "layout-grid": LayoutGrid,
  lightbulb: Lightbulb,
  link: Link,
  list: List,
  "list-todo": ListTodo,
  mail: Mail,
  map: Map,
  "message-square": MessageSquare,
  music: Music,
  newspaper: Newspaper,
  "notebook-text": NotebookText,
  package: Package,
  palette: Palette,
  "panel-right": PanelRight,
  play: Play,
  plus: Plus,
  puzzle: Puzzle,
  radar: Radar,
  rocket: Rocket,
  rss: Rss,
  "scroll-text": ScrollText,
  search: Search,
  server: Server,
  settings: Settings,
  shield: Shield,
  "sliders-horizontal": SlidersHorizontal,
  sparkles: Sparkles,
  star: Star,
  table: Table,
  tag: Tag,
  terminal: Terminal,
  users: Users,
  workflow: Workflow,
  wrench: Wrench,
  zap: Zap,
};

function isSvgIconPath(icon?: string): boolean {
  return !!icon && icon.toLowerCase().endsWith(".svg");
}

function CustomSvgIcon({
  pluginId,
  viewId,
  revision,
  size,
}: {
  pluginId: string;
  viewId: string;
  revision: number;
  size: number;
}) {
  const hostRef = useRef<HTMLSpanElement>(null);
  const query = useQuery({
    queryKey: ["plugin-view-icon", pluginId, viewId, revision],
    queryFn: ({ client, signal }) =>
      clientApi<{ svg: string }>(
        client,
        `/plugins/${encodeURIComponent(pluginId)}/views/${encodeURIComponent(viewId)}/icon`,
        undefined,
        "GET",
        signal,
      ),
    staleTime: Infinity,
    retry: false,
  });

  useEffect(() => {
    const host = hostRef.current;
    if (!host) return;
    host.textContent = "";
    const markup = query.data?.svg;
    if (!markup) return;
    const parsed = new DOMParser().parseFromString(markup, "image/svg+xml");
    const svg = parsed.documentElement;
    if (!svg || svg.nodeName.toLowerCase() !== "svg") return;
    const imported = document.importNode(svg, true);
    imported.setAttribute("width", String(size));
    imported.setAttribute("height", String(size));
    imported.setAttribute("aria-hidden", "true");
    host.appendChild(imported);
  }, [query.data?.svg, size]);

  if (!query.data?.svg) {
    return <Puzzle width={size} height={size} aria-hidden="true" />;
  }
  return (
    <span
      ref={hostRef}
      className="plugin-view-icon"
      style={{ width: size, height: size }}
      aria-hidden="true"
    />
  );
}

export function PluginViewIcon({
  pluginId,
  viewId,
  revision = 0,
  icon,
  size = 18,
}: {
  pluginId: string;
  viewId: string;
  revision?: number;
  icon?: string;
  size?: number;
}) {
  if (isSvgIconPath(icon)) {
    return (
      <CustomSvgIcon
        pluginId={pluginId}
        viewId={viewId}
        revision={revision}
        size={size}
      />
    );
  }
  const Icon = (icon && lucideIcons[icon]) || Puzzle;
  return <Icon width={size} height={size} aria-hidden="true" />;
}
