import { useId } from "react";
import leverAppIcon from "../../../mobile/icon.png";

export function CloudNavIcon({
  name,
  size = 19,
}: {
  name: "agents" | "tasks" | "automations" | "devices" | "settings" | "admin";
  size?: number;
}) {
  const maskId = useId();
  switch (name) {
    case "agents":
      return (
        <svg
          width={size}
          height={size}
          viewBox="0 0 24 24"
          aria-hidden="true"
        >
          <defs>
            <mask id={maskId}>
              <rect width="24" height="24" fill="white" />
              <path
                d="M2.696 12.708a1 1 0 0 0-.058-.785 7 7 0 1 1 3.518 3.473 1 1 0 0 0-.744-.061l-2.155.63a1 1 0 0 1-1.236-1.167z"
                fill="black"
                stroke="black"
                strokeWidth="3.2"
                strokeLinejoin="round"
              />
            </mask>
          </defs>
          <path
            d="M21.304 18.708a1 1 0 0 1 .058-.785 7 7 0 1 0-3.518 3.473 1 1 0 0 1 .744-.061l2.155.63a1 1 0 0 0 1.236-1.167z"
            fill="currentColor"
            mask={`url(#${maskId})`}
          />
          <path
            d="M2.696 12.708a1 1 0 0 0-.058-.785 7 7 0 1 1 3.518 3.473 1 1 0 0 0-.744-.061l-2.155.63a1 1 0 0 1-1.236-1.167z"
            fill="currentColor"
          />
        </svg>
      );
    case "tasks":
      return (
        <svg
          width={size}
          height={size}
          viewBox="0 0 24 24"
          fill="currentColor"
          fillRule="evenodd"
          aria-hidden="true"
        >
          <path d="M6 2.5h12A3.5 3.5 0 0 1 21.5 6v12a3.5 3.5 0 0 1-3.5 3.5H6A3.5 3.5 0 0 1 2.5 18V6A3.5 3.5 0 0 1 6 2.5Zm1.5 4a1 1 0 0 0-1 1v6a1 1 0 1 0 2 0v-6a1 1 0 0 0-1-1Zm4.5 0a1 1 0 0 0-1 1v3a1 1 0 1 0 2 0v-3a1 1 0 0 0-1-1Zm4.5 0a1 1 0 0 0-1 1v8.5a1 1 0 1 0 2 0V7.5a1 1 0 0 0-1-1Z" />
        </svg>
      );
    case "automations":
      return (
        <svg
          width={size}
          height={size}
          viewBox="0 0 24 24"
          aria-hidden="true"
        >
          <defs>
            <mask id={maskId}>
              <rect width="24" height="24" fill="white" />
              <path
                d="M7.8 14.8c3.5 0 4.9-5.6 8.4-5.6a2.8 2.8 0 0 1 0 5.6c-3.5 0-4.9-5.6-8.4-5.6a2.8 2.8 0 1 0 0 5.6"
                fill="none"
                stroke="black"
                strokeWidth="2"
                strokeLinecap="round"
                strokeLinejoin="round"
              />
            </mask>
          </defs>
          <circle
            cx="12"
            cy="12"
            r="9.5"
            fill="currentColor"
            mask={`url(#${maskId})`}
          />
        </svg>
      );
    case "devices":
      return (
        <svg
          width={size}
          height={size}
          viewBox="0 0 24 24"
          fill="currentColor"
          aria-hidden="true"
        >
          <path d="M4.5 4A2.5 2.5 0 0 0 2 6.5v8A2.5 2.5 0 0 0 4.5 17h6.25a.75.75 0 0 0 .75-.75V9.5A2.5 2.5 0 0 1 14 7h6.5a.5.5 0 0 0 .5-.5A2.5 2.5 0 0 0 18.5 4h-14Z" />
          <path d="M2.25 18.5a.75.75 0 0 0 0 1.5h8.5a.75.75 0 0 0 0-1.5h-8.5Z" />
          <rect x="13" y="8.5" width="9" height="12" rx="2.25" />
        </svg>
      );
    case "settings":
      return (
        <svg
          width={size}
          height={size}
          viewBox="0 0 24 24"
          fill="currentColor"
          fillRule="evenodd"
          aria-hidden="true"
        >
          <path d="M9.671 4.136a2.34 2.34 0 0 1 4.659 0 2.34 2.34 0 0 0 3.319 1.915 2.34 2.34 0 0 1 2.33 4.033 2.34 2.34 0 0 0 0 3.831 2.34 2.34 0 0 1-2.33 4.033 2.34 2.34 0 0 0-3.319 1.915 2.34 2.34 0 0 1-4.659 0 2.34 2.34 0 0 0-3.32-1.915 2.34 2.34 0 0 1-2.33-4.033 2.34 2.34 0 0 0 0-3.831A2.34 2.34 0 0 1 6.35 6.051a2.34 2.34 0 0 0 3.319-1.915ZM12 8.6a3.4 3.4 0 1 0 0 6.8 3.4 3.4 0 0 0 0-6.8Z" />
        </svg>
      );
    case "admin":
      return (
        <svg
          width={size}
          height={size}
          viewBox="0 0 24 24"
          fill="currentColor"
          fillRule="evenodd"
          aria-hidden="true"
        >
          <path d="M12.716 2.275a1.5 1.5 0 0 0-1.432 0L4.784 5.83A1.5 1.5 0 0 0 4 7.145v4.316c0 4.682 2.94 8.704 7.367 10.305a1.85 1.85 0 0 0 1.266 0C17.06 20.165 20 16.143 20 11.46V7.145a1.5 1.5 0 0 0-.784-1.315l-6.5-3.555Zm2.814 7.455a.9.9 0 0 0-1.272-1.272l-3.158 3.158-1.358-1.358a.9.9 0 1 0-1.272 1.272l1.994 1.994a.9.9 0 0 0 1.272 0l3.794-3.794Z" />
        </svg>
      );
  }
}

export function LeverMark({ size = 56 }: { size?: number }) {
  const radius = Math.round(size * 0.225);
  return (
    <img
      src={leverAppIcon}
      alt="Lever"
      width={size}
      height={size}
      draggable={false}
      style={{ borderRadius: radius }}
      className="shrink-0 object-cover shadow-sm select-none"
    />
  );
}
