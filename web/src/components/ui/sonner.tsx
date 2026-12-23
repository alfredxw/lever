import { X } from "lucide-react";
import { useTranslation } from "react-i18next";
import { Toaster } from "sonner";

const toastIcons = {
  close: <X className="size-3.5" aria-hidden />,
};

export function AppToaster() {
  const { t } = useTranslation();
  return (
    <Toaster
      position="top-right"
      offset={{ top: 52, right: 16 }}
      closeButton
      icons={toastIcons}
      toastOptions={{
        className: "notification-surface",
        closeButtonAriaLabel: t("common.close"),
      }}
      containerAriaLabel={t("common.notifications")}
    />
  );
}
