import type { HostRuntime } from "@/api/hostContext";
import type { Run, SendInput } from "@/api/types.gen";
import type { AttentionItem } from "./attentionModel";

export function buildRejectTuningPrompt(params: {
  item: AttentionItem;
  feedback: string;
  zh: boolean;
}): string {
  const { item, feedback, zh } = params;
  const sourceInfo = item.automationPlan
    ? zh
      ? `自动化「${item.automationPlan.name}」（ID: ${item.automationPlan.id}）`
      : `Automation "${item.automationPlan.name}" (ID: ${item.automationPlan.id})`
    : item.sourceLabel || item.domain;

  if (zh) {
    return [
      `用户在统一待处理收件箱中拒绝了以下条目，并希望据此调优后续行为：`,
      `- 标题：${item.title}`,
      `- 来源：${sourceInfo}`,
      `- 用户反馈：「${feedback}」`,
      ``,
      `请你自主判断最合适的调整方式：`,
      `1. 如果属于长期品味、过滤标准或关注范围偏好，请使用 \`lever memory append\` / \`lever memory replace\` 更新你的共享 MEMORY.md；`,
      `2. 如果涉及自动化频率、触发条件、范围或通知策略，请直接使用 \`lever automations update\` 调整对应自动化计划；`,
      `3. 完成后请用一两句话简短说明你更新了什么，无需展开长篇解释。`,
    ].join("\n");
  }

  return [
    `The user rejected the following item in the unified Pending inbox and left tuning feedback:`,
    `- Title: ${item.title}`,
    `- Source: ${sourceInfo}`,
    `- Feedback: "${feedback}"`,
    ``,
    `Please decide the cleanest way to apply this preference:`,
    `1. If this is an ongoing taste/filtering preference, update your shared MEMORY.md using \`lever memory append\` / \`lever memory replace\`.`,
    `2. If this changes schedule, scope, or notification behavior for an automation, update it directly using \`lever automations update\`.`,
    `3. Reply briefly in 1–2 sentences confirming what you updated.`,
  ].join("\n");
}

export async function dispatchRejectTuningTurn(params: {
  host: HostRuntime;
  item: AttentionItem;
  feedback: string;
  fallbackAgentId?: string;
  zh: boolean;
}): Promise<{
  sent: boolean;
  chatId?: string;
  sessionId?: string;
  agentId?: string;
}> {
  const { host, item, feedback, fallbackAgentId, zh } = params;
  const trimmed = feedback.trim();
  if (!trimmed) return { sent: false };

  const targetAgentId = item.agentId || fallbackAgentId;
  if (!item.chatId && !targetAgentId) return { sent: false };

  const text = buildRejectTuningPrompt({ item, feedback: trimmed, zh });
  const isReply = Boolean(item.chatId && item.sessionId && item.topicId);
  const input: SendInput = {
    commandId: `reject-tune:${crypto.randomUUID()}`,
    chatId: item.chatId ?? "",
    ...(targetAgentId ? { agentId: targetAgentId } : {}),
    text,
    operation: isReply ? "reply" : "main",
    delivery: "queue",
    ...(isReply && item.sessionId ? { sessionId: item.sessionId } : {}),
  };

  const run = await host.api<Run>("/messages", input, "POST");
  void host.client.invalidateQueries({ queryKey: ["overview"] });
  return {
    sent: true,
    chatId: run?.chatId || item.chatId,
    sessionId: run?.sessionId || item.sessionId,
    agentId: targetAgentId,
  };
}
