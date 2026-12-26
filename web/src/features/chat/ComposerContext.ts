import { createContext } from "react";
import type { JSONContent } from "@tiptap/core";
import type { HostId } from "@/api/hostContext";
import type { MessageQuote, Reference, Run } from "@/api/types.gen";
import type { ReferenceScope } from "@/features/files/fileSource";
import type {
  NoteDraftAsset,
  SourceNoteDraftRef,
} from "@/features/tasks/noteInputDrafts";

type OpenReference = (
  reference: Reference,
  scope: ReferenceScope,
  hostId?: HostId,
) => Promise<void>;

export type ComposerInsertion = {
  id: string;
  composer: string;
} & (
  | { kind: "reference"; reference: Reference; prefillText?: string }
  | { kind: "files"; files: File[]; prefillText?: string }
  | { kind: "reply"; content: JSONContent[] }
  | {
      kind: "draft";
      content: JSONContent[];
      sourceNoteDraft?: SourceNoteDraftRef;
      assets?: readonly NoteDraftAsset[];
    }
  | { kind: "quickAction"; text: string; mode: "fill" | "send" }
  | { kind: "quote"; quote: MessageQuote }
  | { kind: "edit"; run: Run }
);

export type SendNoteDraftToComposerPayload = {
  content: JSONContent[];
  sourceSessionId?: string;
  sourceNoteDraft?: SourceNoteDraftRef;
  assets?: readonly NoteDraftAsset[];
  hostId?: HostId;
};

export const ComposerContext = createContext<{
  addToChat?: (reference: Reference) => void;
  sendNoteToComposer?: (payload: SendNoteDraftToComposerPayload) => void;
  openReference?: OpenReference;
  openFileReference?: OpenReference;
  openRuntimeSettings: (providerId?: string) => void;
  quote: (composer: string, message: MessageQuote, hostId?: HostId) => void;
  reply?: (composer: string, content: JSONContent[], hostId?: HostId) => void;
  edit: (composer: string, run: Run, hostId?: HostId) => void;
  fillText?: (composer: string, text: string) => void;
  insertions: ReadonlyMap<string, ComposerInsertion>;
  getInsertion?: (
    hostId: HostId,
    composer: string,
  ) => ComposerInsertion | undefined;
  inserted: (composer: string, id: string, hostId?: HostId) => void;
} | null>(null);

export const ReferenceScopeContext = createContext<ReferenceScope>({});

export const KeepConversationOpen = createContext<(() => void) | undefined>(
  undefined,
);
