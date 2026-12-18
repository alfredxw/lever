import { useEffect, useState } from "react";
import { QRCodeSVG } from "qrcode.react";
import { Loader2, QrCode, Server } from "lucide-react";
import { localApi } from "@/api/client";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from "@/components/ui/dialog";
import type { CloudRelayController, RelayStatus } from "./CloudRelaySection";

type Invitation = { link: string; expires: number };

export function RelayQuickSetup({
  controller,
  hosts,
}: {
  controller: CloudRelayController;
  hosts: string[];
}) {
  const [open, setOpen] = useState(false);
  const [host, setHost] = useState("");
  const [address, setAddress] = useState("");
  const [busy, setBusy] = useState("");
  const [error, setError] = useState("");
  const [invite, setInvite] = useState<Invitation>();
  const [endpoint, setEndpoint] = useState("");
  const enabled = controller.relay?.enabled;
  useEffect(() => {
    if (!invite) return;
    const timer = window.setTimeout(
      () => {
        setInvite(undefined);
        setError("二维码已过期，请重新生成。");
      },
      Math.max(0, invite.expires * 1000 - Date.now()),
    );
    return () => window.clearTimeout(timer);
  }, [invite]);

  async function issue() {
    setBusy("正在生成二维码…");
    setError("");
    setInvite(undefined);
    try {
      setInvite(
        await localApi<Invitation>("/remote", { action: "relay_invite" }),
      );
    } catch (e) {
      setError(String(e instanceof Error ? e.message : e));
    } finally {
      setBusy("");
    }
  }
  async function deploy() {
    setBusy("正在安装并验证中继连接…");
    setError("");
    try {
      const status = await localApi<RelayStatus>("/remote", {
        action: "relay_deploy",
        sshHost: host.trim(),
        relayAddress: address.trim(),
      });
      controller.setRelayEndpoint(status.endpoint ?? "");
      controller.setRelaySecret("");
      controller.setRelayTlsPin(status.tlsPin ?? "");
      controller.setRelayQuicPort(String(status.quicPort || ""));
      controller.setRelayExpanded(true);
      controller.invalidateAll();
      setEndpoint(status.endpoint ?? "");
      await issue();
    } catch (e) {
      setError(String(e instanceof Error ? e.message : e));
      setBusy("");
    }
  }
  const pairing = Boolean(endpoint);
  return (
    <>
      <Button
        size="sm"
        variant="outline"
        onClick={() => {
          setOpen(true);
          setError("");
          setInvite(undefined);
          setEndpoint(enabled ? (controller.relay?.endpoint ?? "") : "");
          if (enabled) void issue();
        }}
      >
        {enabled ? <QrCode /> : <Server />}
        {enabled ? "手机扫码接入" : "SSH 快速部署"}
      </Button>
      <Dialog
        open={open}
        onOpenChange={(v) => {
          if (!busy) {
            setOpen(v);
            if (!v) setInvite(undefined);
          }
        }}
      >
        <DialogContent className="sm:max-w-md">
          <DialogHeader>
            <DialogTitle>
              {pairing ? "手机扫码接入" : "通过 SSH 部署独立中继"}
            </DialogTitle>
            <DialogDescription className="break-all">
              {pairing
                ? endpoint
                : "使用已配置密钥的 SSH 主机。需要 Linux、systemd 和 root 或免密 sudo 权限。"}
            </DialogDescription>
          </DialogHeader>
          {pairing ? (
            invite && (
              <div className="flex flex-col items-center gap-3">
                <QRCodeSVG
                  className="max-w-full h-auto rounded-lg"
                  value={invite.link}
                  size={256}
                  marginSize={4}
                />
                <p className="text-center text-sm">
                  用手机上的 Lever 扫码，同时配置中继并配对这台电脑。
                </p>
                <p className="text-xs text-muted-foreground">
                  仅限本人使用，10 分钟内有效，一次使用后失效。
                </p>
              </div>
            )
          ) : (
            <div className="grid gap-3">
              <label className="grid gap-1.5 text-sm">
                SSH 主机
                <Input
                  list="relay-ssh-hosts"
                  value={host}
                  disabled={!!busy}
                  placeholder="user@server 或 SSH 别名"
                  onChange={(e) => {
                    setHost(e.target.value);
                    setAddress("");
                  }}
                />
                <datalist id="relay-ssh-hosts">
                  {hosts.map((h) => (
                    <option key={h} value={h} />
                  ))}
                </datalist>
              </label>
              <label className="grid gap-1.5 text-sm">
                公网地址（可选）
                <Input
                  value={address}
                  disabled={!!busy}
                  placeholder="默认使用 SSH 主机对应的 IP 或域名"
                  onChange={(e) => setAddress(e.target.value)}
                />
              </label>
              <p className="text-xs leading-relaxed text-muted-foreground">
                从 GitHub 下载并校验中继程序，安装为开机启动的系统服务。优先使用
                8443，已占用时尝试 9443、10443。不会修改防火墙或现有反向代理。
              </p>
            </div>
          )}
          {busy && (
            <div role="status" className="flex items-center gap-2 text-sm">
              <Loader2 className="size-4 animate-spin" />
              {busy}
            </div>
          )}
          {error && (
            <p role="alert" className="break-words text-sm text-destructive">
              {error}
            </p>
          )}
          <DialogFooter>
            {pairing ? (
              <>
                <Button
                  variant="outline"
                  disabled={!!busy}
                  onClick={() => void issue()}
                >
                  重新生成
                </Button>
                <Button
                  disabled={!!busy}
                  onClick={() => {
                    setOpen(false);
                    setInvite(undefined);
                  }}
                >
                  完成
                </Button>
              </>
            ) : (
              <Button
                disabled={!host.trim() || !!busy}
                onClick={() => void deploy()}
              >
                部署并连接
              </Button>
            )}
          </DialogFooter>
        </DialogContent>
      </Dialog>
    </>
  );
}
