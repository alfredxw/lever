import type { ScheduleDraft } from "./automationSchedule";
import type { DeliveryMode, NotifyPolicy } from "./automationsQuery";

export interface AutomationStarterPreset {
  id: "inspection" | "research" | "stability" | "feedback" | "digest";
  labelKey: string;
  name: { zh: string; en: string };
  prompt: { zh: string; en: string };
  schedule: Partial<ScheduleDraft>;
  notifyPolicy: NotifyPolicy;
  deliveryMode: DeliveryMode;
}

export const AUTOMATION_STARTER_PRESETS: readonly AutomationStarterPreset[] = [
  {
    id: "inspection",
    labelKey: "automations.preset.inspection",
    name: {
      zh: "定期巡检",
      en: "Scheduled Inspection",
    },
    prompt: {
      zh: "检查最近的代码变更、PR、CI 状态或文档同步情况。若一切正常请保持静默；仅在发现需要人工判断的风险、回归或待推进项时，给出简明证据与建议动作。",
      en: "Inspect recent changes, PRs, CI health, or doc drift. Stay silent if everything is healthy; only report concrete risks or items needing human judgment with concise evidence and a recommended next step.",
    },
    schedule: {
      frequency: "weekdays",
      days: [1, 2, 3, 4, 5],
      time: "09:00",
    },
    notifyPolicy: "actionable",
    deliveryMode: "deliver",
  },
  {
    id: "research",
    labelKey: "automations.preset.research",
    name: {
      zh: "自动调研",
      en: "Periodic Research",
    },
    prompt: {
      zh: "跟踪当前项目关注的关键依赖、行业动态或竞品变化。过滤常规噪音，只整理真正影响我们路线或架构的变化，并附上简短建议。",
      en: "Track key dependencies, ecosystem updates, or relevant market changes. Filter out noise and report only material shifts with brief takeaways.",
    },
    schedule: {
      frequency: "weekly",
      days: [1],
      time: "09:30",
    },
    notifyPolicy: "actionable",
    deliveryMode: "deliver",
  },
  {
    id: "stability",
    labelKey: "automations.preset.stability",
    name: {
      zh: "线上稳定性",
      en: "Service Stability",
    },
    prompt: {
      zh: "巡检核心服务的错误率、延迟波动、告警与近期发布健康度。指标稳定时保持静默；出现异常时列出影响范围、可能根因与可行缓解方案。",
      en: "Check core service error rates, latency anomalies, alerts, and recent release health. Stay silent when healthy; if anomalous, report scope, likely cause, and mitigation options.",
    },
    schedule: {
      frequency: "interval",
      intervalAmount: "2",
      intervalUnit: "hours",
    },
    notifyPolicy: "actionable",
    deliveryMode: "deliver",
  },
  {
    id: "feedback",
    labelKey: "automations.preset.feedback",
    name: {
      zh: "需求与反馈",
      en: "Feedback & Triage",
    },
    prompt: {
      zh: "汇总近期用户反馈、工单或群聊讨论中的高频诉求与阻塞问题，按主题归类，仅把需要拍板优先级或拆解任务的事项推送给我。",
      en: "Collect recent user feedback, issue reports, or team discussions, group recurring themes, and surface only items that require prioritization or a decision.",
    },
    schedule: {
      frequency: "weekdays",
      days: [1, 2, 3, 4, 5],
      time: "10:00",
    },
    notifyPolicy: "actionable",
    deliveryMode: "deliver",
  },
  {
    id: "digest",
    labelKey: "automations.preset.digest",
    name: {
      zh: "周期收口",
      en: "Weekly Digest",
    },
    prompt: {
      zh: "梳理本周期的关键进展、已合并产出、未解决阻塞与下周期建议重点，输出一页简洁易读的汇总简报。",
      en: "Summarize key progress, shipped changes, open blockers, and suggested focus for the next cycle in a concise one-page brief.",
    },
    schedule: {
      frequency: "weekly",
      days: [5],
      time: "17:00",
    },
    notifyPolicy: "always",
    deliveryMode: "deliver",
  },
];
