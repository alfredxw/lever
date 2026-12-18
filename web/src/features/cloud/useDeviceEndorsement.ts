import { useCallback, useEffect, useMemo, useRef, useState } from "react";
import {
  keepPreviousData,
  useMutation,
  useQuery,
  useQueryClient,
} from "@tanstack/react-query";
import { useTranslation } from "react-i18next";
import { toast } from "sonner";
import { api } from "@/api/client";
import { isDesktopApp, Notifications } from "@/api/desktop";
import {
  CLOUD_STATUS_QUERY_KEY,
  isWebCloudPlatform,
  pendingCloudEndorsementDevices,
  type CloudDeviceView,
  type CloudStatus,
} from "./cloudStatusModel";

const DESKTOP_NOTICE_PREFIX = "cloud-device-endorse:";

export function deviceEndorseNoticeId(deviceId: string): string {
  return `${DESKTOP_NOTICE_PREFIX}${deviceId}`;
}

export interface UseDeviceEndorsementResult {
  cloud: CloudStatus | undefined;
  pendingDevices: CloudDeviceView[];
  currentDeviceName: string;
  showTopStrip: boolean;
  showRailHandoff: boolean;
  dialogOpen: boolean;
  selectedDevice: CloudDeviceView | null;
  selectedDeviceId: string | null;
  selectDevice: (deviceId: string) => void;
  openDialog: (deviceId?: string) => void;
  closeDialog: () => void;
  deferAll: () => void;
  endorseDevice: (
    device: CloudDeviceView,
    options?: { persistent?: boolean },
  ) => Promise<void>;
  rejectDevice: (device: CloudDeviceView) => Promise<void>;
  endorsing: boolean;
  rejecting: boolean;
}

export function useDeviceEndorsement({
  enabled,
}: {
  enabled: boolean;
}): UseDeviceEndorsementResult {
  const { t } = useTranslation();
  const qc = useQueryClient();

  const [dialogOpen, setDialogOpen] = useState(false);
  const [selectedDeviceId, setSelectedDeviceId] = useState<string | null>(null);
  const [deferredIds, setDeferredIds] = useState<ReadonlySet<string>>(
    () => new Set(),
  );

  // Track which pending IDs were already sent to the OS notification center
  // during this session, and avoid firing notifications for already-stale items
  // until live sync settles — wait: on initial desktop launch while minimized,
  // notifying once for an active pending request is desirable and deduplicated
  // by `NotificationsService.markSeen`.
  const activeNotifiedIdsRef = useRef<Set<string>>(new Set());
  const localActionInFlightRef = useRef(false);

  const cloudQuery = useQuery({
    queryKey: CLOUD_STATUS_QUERY_KEY,
    enabled,
    queryFn: () =>
      api<CloudStatus>("/remote", {
        action: "cloud_status",
        cloud: { scope: "summary" },
      }),
    placeholderData: keepPreviousData,
    refetchInterval: (query) => {
      if (dialogOpen) return 6_000;
      const data = query.state.data;
      if (pendingCloudEndorsementDevices(data).length > 0) return 10_000;
      return 30_000;
    },
    staleTime: 8_000,
    retry: false,
  });

  const cloud = cloudQuery.data;

  const pendingDevices = useMemo(
    () => (enabled ? pendingCloudEndorsementDevices(cloud) : []),
    [cloud, enabled],
  );

  const currentDeviceName = useMemo(() => {
    const self = cloud?.devices?.find((d) => d.current);
    return self?.name?.trim() || t("deviceEndorse.thisDeviceFallback");
  }, [cloud?.devices, t]);

  // Prune deferred IDs that are no longer pending.
  useEffect(() => {
    setDeferredIds((prev) => {
      if (prev.size === 0) return prev;
      const liveIds = new Set(pendingDevices.map((d) => d.id));
      let changed = false;
      const next = new Set<string>();
      for (const id of prev) {
        if (liveIds.has(id)) next.add(id);
        else changed = true;
      }
      return changed ? next : prev;
    });
  }, [pendingDevices]);

  // Keep selectedDeviceId valid, and close cleanly if resolved elsewhere.
  useEffect(() => {
    if (!dialogOpen) return;
    if (pendingDevices.length === 0) {
      setDialogOpen(false);
      setSelectedDeviceId(null);
      if (!localActionInFlightRef.current) {
        toast.info(t("deviceEndorse.toastResolvedElsewhere"));
      }
      return;
    }
    if (
      !selectedDeviceId ||
      !pendingDevices.some((d) => d.id === selectedDeviceId)
    ) {
      setSelectedDeviceId(pendingDevices[0].id);
    }
  }, [dialogOpen, pendingDevices, selectedDeviceId, t]);

  // Desktop background system notifications (window unfocused/hidden only —
  // NotificationsService.show suppresses when main window is active & focused).
  useEffect(() => {
    if (!enabled || !isDesktopApp()) return;
    const liveIds = new Set(pendingDevices.map((d) => d.id));

    for (const dev of pendingDevices) {
      if (activeNotifiedIdsRef.current.has(dev.id)) continue;
      activeNotifiedIdsRef.current.add(dev.id);
      const body = dev.safetyCode
        ? t("deviceEndorse.notifBodyWithCode", {
            name: dev.name,
            code: dev.safetyCode,
          })
        : t("deviceEndorse.notifBody", { name: dev.name });
      void Notifications.show(
        deviceEndorseNoticeId(dev.id),
        { kind: "device-endorse", requestId: dev.id },
        t("deviceEndorse.notifTitle"),
        body,
      ).catch(() => {});
    }

    for (const seenId of Array.from(activeNotifiedIdsRef.current)) {
      if (!liveIds.has(seenId)) {
        activeNotifiedIdsRef.current.delete(seenId);
        void Notifications.dismiss(deviceEndorseNoticeId(seenId)).catch(
          () => {},
        );
      }
    }
  }, [enabled, pendingDevices, t]);

  const invalidateCloud = useCallback(() => {
    void qc.invalidateQueries({ queryKey: ["remote"] });
    void qc.invalidateQueries({ queryKey: ["nodes"] });
  }, [qc]);

  const endorseMutation = useMutation({
    mutationFn: async ({
      device,
      persistent,
    }: {
      device: CloudDeviceView;
      persistent?: boolean;
    }) => {
      const isWeb = isWebCloudPlatform(device.platform);
      return api<Record<string, unknown>>("/remote", {
        action: "cloud_endorse",
        cloud: {
          targetDeviceId: device.id,
          ...(isWeb && persistent ? { persistent: true } : {}),
        },
      });
    },
  });

  const rejectMutation = useMutation({
    mutationFn: async (device: CloudDeviceView) =>
      api<Record<string, unknown>>("/remote", {
        action: "cloud_revoke_device",
        cloud: { targetDeviceId: device.id },
      }),
  });

  const endorseDevice = useCallback(
    async (device: CloudDeviceView, options?: { persistent?: boolean }) => {
      localActionInFlightRef.current = true;
      try {
        await endorseMutation.mutateAsync({
          device,
          persistent: options?.persistent,
        });
        if (isDesktopApp()) {
          void Notifications.dismiss(deviceEndorseNoticeId(device.id)).catch(
            () => {},
          );
        }
        const remaining = pendingDevices.filter(
          (d) => d.id !== device.id,
        ).length;
        const isWeb = isWebCloudPlatform(device.platform);
        const duration = isWeb
          ? options?.persistent
            ? t("deviceEndorse.durationPermanent")
            : t("deviceEndorse.duration7d")
          : t("deviceEndorse.durationNative");
        toast.success(
          remaining > 0
            ? t("deviceEndorse.toastApprovedMore", {
                name: device.name,
                duration,
                remaining,
              })
            : t("deviceEndorse.toastApproved", {
                name: device.name,
                duration,
              }),
        );
        invalidateCloud();
      } catch (err) {
        toast.error(err instanceof Error ? err.message : String(err));
        throw err;
      } finally {
        window.setTimeout(() => {
          localActionInFlightRef.current = false;
        }, 400);
      }
    },
    [endorseMutation, invalidateCloud, pendingDevices, t],
  );

  const rejectDevice = useCallback(
    async (device: CloudDeviceView) => {
      localActionInFlightRef.current = true;
      try {
        await rejectMutation.mutateAsync(device);
        if (isDesktopApp()) {
          void Notifications.dismiss(deviceEndorseNoticeId(device.id)).catch(
            () => {},
          );
        }
        const remaining = pendingDevices.filter(
          (d) => d.id !== device.id,
        ).length;
        toast.success(
          remaining > 0
            ? t("deviceEndorse.toastRejectedMore", {
                name: device.name,
                remaining,
              })
            : t("deviceEndorse.toastRejected", { name: device.name }),
        );
        invalidateCloud();
      } catch (err) {
        toast.error(err instanceof Error ? err.message : String(err));
        throw err;
      } finally {
        window.setTimeout(() => {
          localActionInFlightRef.current = false;
        }, 400);
      }
    },
    [invalidateCloud, pendingDevices, rejectMutation, t],
  );

  const openDialog = useCallback(
    (deviceId?: string) => {
      if (deviceId) {
        setSelectedDeviceId(deviceId);
      } else if (pendingDevices.length > 0) {
        setSelectedDeviceId(pendingDevices[0].id);
      }
      setDialogOpen(true);
      void qc.invalidateQueries({ queryKey: CLOUD_STATUS_QUERY_KEY });
    },
    [pendingDevices, qc],
  );

  const closeDialog = useCallback(() => {
    setDialogOpen(false);
  }, []);

  const deferAll = useCallback(() => {
    setDialogOpen(false);
    setDeferredIds(new Set(pendingDevices.map((d) => d.id)));
  }, [pendingDevices]);

  const hasUndeferred = useMemo(
    () => pendingDevices.some((d) => !deferredIds.has(d.id)),
    [deferredIds, pendingDevices],
  );

  const selectedDevice = useMemo(() => {
    if (!pendingDevices.length) return null;
    return (
      pendingDevices.find((d) => d.id === selectedDeviceId) ?? pendingDevices[0]
    );
  }, [pendingDevices, selectedDeviceId]);

  return {
    cloud,
    pendingDevices,
    currentDeviceName,
    showTopStrip: pendingDevices.length > 0 && hasUndeferred,
    showRailHandoff: pendingDevices.length > 0 && !hasUndeferred,
    dialogOpen,
    selectedDevice,
    selectedDeviceId: selectedDevice?.id ?? null,
    selectDevice: setSelectedDeviceId,
    openDialog,
    closeDialog,
    deferAll,
    endorseDevice,
    rejectDevice,
    endorsing: endorseMutation.isPending,
    rejecting: rejectMutation.isPending,
  };
}
