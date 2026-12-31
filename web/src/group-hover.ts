import plugin from "tailwindcss/plugin";

// A universal descendant after :hover makes Chromium recalculate styles for
// every node in a message as it crosses the pointer. Anchor the rule to the
// element that uses the utility instead.
export default plugin(({ matchVariant }) => {
  matchVariant(
    "group-hover",
    (_, { modifier }) => {
      const group = modifier
        ? `.group\\/${modifier.replace(/[^\w-]/g, "\\$&")}`
        : ".group";
      return `@media (hover: hover) { :where(${group}):hover & }`;
    },
    { values: { DEFAULT: "" } },
  );
});
