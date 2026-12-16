import { createContext, useContext, type ReactNode } from "react";

export interface ComposerDockSlotValue {
  content: ReactNode;
  backdrop?: ReactNode;
}

const ComposerDockSlotContext = createContext<ComposerDockSlotValue | null>(
  null,
);

export function ComposerDockSlotProvider({
  content,
  backdrop,
  children,
}: ComposerDockSlotValue & { children: ReactNode }) {
  return (
    <ComposerDockSlotContext.Provider value={{ content, backdrop }}>
      {children}
    </ComposerDockSlotContext.Provider>
  );
}

export function ComposerDockSlot() {
  const ctx = useContext(ComposerDockSlotContext);
  if (!ctx?.content) return null;
  return <>{ctx.content}</>;
}

export function ComposerDockBackdrop() {
  const ctx = useContext(ComposerDockSlotContext);
  if (!ctx?.backdrop) return null;
  return <>{ctx.backdrop}</>;
}
