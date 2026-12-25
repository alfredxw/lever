import type { Chat, Conversation, MessageQuote, SendInput } from "../../api/types.gen.ts";
import { preferredMainChat } from "../../components/workbench/chatHistoryModel.ts";

export type ForwardDestinationMode = "topic" | "main";

/**
 * Resolve the chosen Agent's canonical main Chat so forwarded messages always
 * land in that single canonical conversation (either as a new Topic or directly
 * in the main thread). Returns undefined when the Agent has no main Chat yet so
 * the backend atomically creates and targets it via `agentId`.
 */
export function resolveForwardChat(
  overview:
    | {
        chats: readonly Chat[];
        conversations: readonly Conversation[];
      }
    | undefined,
  agentId: string,
): Chat | undefined {
  if (!overview || !agentId) return undefined;
  return preferredMainChat(overview, agentId);
}

export function buildForwardSendInput({
  commandId,
  agentId,
  mode,
  chatId,
  text,
  quote,
}: {
  commandId: string;
  agentId: string;
  mode: ForwardDestinationMode;
  chatId?: string;
  text: string;
  quote: MessageQuote;
}): SendInput {
  const trimmed = text.trim();
  const base: SendInput = chatId
    ? {
        commandId,
        chatId,
        operation: mode,
        text: trimmed,
        quote,
      }
    : {
        commandId,
        chatId: "",
        agentId,
        operation: mode,
        text: trimmed,
        quote,
      };
  if (mode === "main") {
    return {
      ...base,
      delivery: "queue",
    };
  }
  return base;
}
