import { QueryClientProvider } from "@tanstack/react-query";
import { createRoot } from "react-dom/client";
import { Toaster } from "sonner";
import { queryClient } from "@/api/client";
import { TooltipProvider } from "@/components/ui/tooltip";
import { PreferencesProvider } from "@/features/settings/Preferences";
import "@/i18n";
import "@/index.css";
import "@/desktop.css";
import "@/features/nodes/node-workspace.css";
import "@/hub/hub.css";
import { CloudWorkbenchApp } from "./CloudWorkbenchApp";

createRoot(document.getElementById("root")!).render(
  <QueryClientProvider client={queryClient}>
    <PreferencesProvider>
      <TooltipProvider>
        <CloudWorkbenchApp />
        <Toaster
          position="top-right"
          offset={{ top: 52, right: 16 }}
          toastOptions={{ className: "notification-surface" }}
        />
      </TooltipProvider>
    </PreferencesProvider>
  </QueryClientProvider>,
);
