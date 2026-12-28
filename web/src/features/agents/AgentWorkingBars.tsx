export function AgentWorkingBars() {
  return (
    <span className="agent-working-bars" aria-hidden="true">
      <span />
      <span />
      <span />
    </span>
  );
}

export function AgentBackgroundRing({ quiet = false }: { quiet?: boolean }) {
  return (
    <span
      className={quiet ? "agent-background-ring is-quiet" : "agent-background-ring"}
      aria-hidden="true"
    />
  );
}
