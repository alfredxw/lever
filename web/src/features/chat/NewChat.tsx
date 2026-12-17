import { useTranslation } from "react-i18next";
import type { Agent } from "@/api/types.gen";
import {
  ComposerDockBackdrop,
  ComposerDockSlot,
} from "./ComposerDockSlot";
import { Composer } from "./Composer";
import { draftChatId } from "./composerDraft";
import { ImagePreview, ImagePreviewProvider } from "./ImagePreview";

export { draftChatId };

type NewChatProps = {
  agent: Agent;
  agents: Agent[];
  defaultToMain?: boolean;
  visible: boolean;
  onSent: (chatId: string, sessionId?: string) => void;
};

export function NewChatComposer({
  agent,
  agents,
  visible,
  defaultToMain,
  autoFocus,
  onSent,
}: NewChatProps & { autoFocus?: boolean }) {
  return (
    <div className="chat-composer-wrap">
      <Composer
        agentId={agent.id}
        agents={agents}
        chatId={draftChatId(agent.id)}
        autoFocus={autoFocus}
        visible={visible}
        draftAgentId={agent.id}
        defaultToMain={defaultToMain}
        newSessionOnly={!defaultToMain}
        profile={agent.profile}
        archived={agent.archived}
        onSent={(result) =>
          onSent(
            result.chatId,
            "sessionId" in result ? result.sessionId : undefined,
          )
        }
      />
    </div>
  );
}

export function NewChat(props: NewChatProps) {
  const { t } = useTranslation();
  return (
    <ImagePreviewProvider>
      <div className="chat-panel new-chat-panel">
        <ComposerDockBackdrop />
        <div className="new-chat-input">
          <h2 className="new-chat-welcome-title">
            {t("chat.welcome", { name: props.agent.name })}
          </h2>
          <div className="new-chat-dock-wrap">
            <div className="new-chat-dock-slot">
              <ComposerDockSlot />
            </div>
            <NewChatComposer {...props} autoFocus />
          </div>
        </div>
        <ImagePreview />
      </div>
    </ImagePreviewProvider>
  );
}
