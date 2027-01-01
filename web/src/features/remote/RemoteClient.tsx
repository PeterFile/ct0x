import { errorMessage, t } from "../../i18n/remote";
import { useLocale } from "../../i18n";
import { LanguagePicker } from "../../shell/GeneralSettings";
import { useCallback, useEffect, useRef, useState } from "react";
import { ApiError, request } from "../../api/client";
import { validId } from "../../api/directChats";
import { flushClientState } from "../../api/clientState";
import { Icon } from "../../Icon";
import { Button } from "../../ui/Button";
import { EmptyState } from "../../ui/EmptyState";
import { Input } from "../../ui/Input";
import { ReadOnlyWorkspace } from "./ReadOnlyWorkspace";
import { RemoteWorkspace } from "./RemoteWorkspace";
import { useForeground } from "./useForeground";
import "./remote.css";

type Host = { id: string; name: string };
type Status = {
  active?: string; hosts: Host[]; pending?: Host; error?: string; camera: boolean;
  path?: "lan" | "direct" | "relay" | "connecting" | "unreachable"; path_error?: string;
};
type Action = "scan" | "import" | "switch" | "cancel";
const control = "/_client/control/";

type Access = { workspace: boolean; team_workspace?: boolean; team_host_id?: string; team_groups?: boolean; team_group_authors?: boolean; team_name?: string };

async function readAccess(signal: AbortSignal): Promise<Access> {
  try {
    const access = await request<Access>("/api/v1/remote-access", { signal });
    if ((access.team_workspace && access.workspace ? !validId(access.team_host_id) : access.team_host_id !== undefined) ||
        access.team_groups && (!access.workspace || !access.team_workspace || !access.team_host_id)) {
      throw new ApiError(409, { code: "conflict", message: "无法确认团队主机身份，请重新连接。" });
    }
    return access;
  } catch (error) {
    if (error instanceof ApiError && error.status === 404) return { workspace: false };
    throw error;
  }
}

function pathLabel(status: Status, checking: boolean) {
  if (status.path === "unreachable") return t("主机不可达");
  if (checking || status.path === "connecting") return t("正在重连");
  if (status.path === "lan") return t("局域网");
  if (status.path_error) return t("路径待确认");
  if (status.path === "direct") return t("公网直连");
  if (status.path === "relay") return t("自管中继");
  return t("路径待确认");
}

function Connection({ status, checking }: { status: Status; checking: boolean }) {
  if (!status.path) return null;
  const reason = status.path_error ? errorMessage(status.path_error) : (status.path === "unreachable" ? t("请检查主机是否在线，或回到局域网更新配置。") : "");
  return <>
    <span className="client-path" role="status">{pathLabel(status, checking)}</span>
    {reason && <span className="client-path-detail">{reason}</span>}
  </>;
}

function Workspace({ host, status, checking, onHosts }: {
  host: string; status: Status; checking: boolean; onHosts: () => void;
}) {
  const { data, error, refresh } = useForeground(readAccess, 0, true);
  const team = data?.team_groups && data.team_host_id
    ? { id: data.team_host_id, authors: data.team_group_authors, label: [data.team_name, host].filter(Boolean).join(" · ") } : undefined;
  const renderHost = (offline: boolean) => <div className="client-host">
    <Icon name="providers" size={14} /><span>{host}</span>
    <Connection status={status} checking={checking || offline || !!error} />
    {data?.team_workspace && <span className="client-team">
      <strong>{t("团队专用主机")}</strong>
      {team && data.team_name && <span>{data.team_name}</span>}
      {data.workspace ? t("获准设备共享整个工作区，包括所有 Bot 和私聊记录。本设备可管理任务和处理单次审批。")
        : t("获准设备共享整个工作区，包括所有私聊记录。本设备仅可查看。")}
    </span>}
  </div>;
  if (!data) return <main className="client-center">
    <EmptyState title={error || t("正在连接主机…")} variant={error ? "error" : undefined}
      description={status.path && <Connection status={status} checking={checking || !!error} />}
      primaryAction={error ? { label: t("重试"), onClick: refresh } : undefined}
      secondaryAction={{ label: t("切换主机"), onClick: onHosts }} />
  </main>;
  return data.workspace === true ? <RemoteWorkspace key={data.team_host_id} teamHostID={data.team_host_id} team={team}
    suspended={checking || !!error || status.path === "unreachable" || status.path === "connecting"}
    renderHost={renderHost} onHosts={onHosts} verify={refresh} />
    : <ReadOnlyWorkspace renderHost={renderHost} onHosts={onHosts} />;
}

export function RemoteClient() {
  useLocale();
  const [settings, setSettings] = useState(false);
  const [busy, setBusy] = useState<Action>();
  const [switching, setSwitching] = useState(false);
  const [failure, setFailure] = useState("");
  const [name, setName] = useState("");
  const image = useRef<HTMLInputElement>(null);
  const initial = useRef<string | null>(null);
  const visibility = useRef(Promise.resolve(true));
  const [checking, setChecking] = useState(false);
  const readStatus = useCallback(async (signal: AbortSignal): Promise<Status> => {
    const resumed = await visibility.current;
    if (signal.aborted) throw signal.reason;
    const status = await request<Status>(control + "status", { signal });
    if (!signal.aborted) {
      initial.current ??= status.active ?? "";
      setChecking(false);
    }
    if (initial.current !== (status.active ?? "")) {
      throw new ApiError(409, { code: "conflict", message: "已切换主机，请重新打开客户端。" });
    }
    if (!resumed && status.path) return { ...status, path: "connecting", path_error: "无法恢复网络连接，请重新打开客户端。" };
    return status;
  }, []);
  const { data, error, refresh } = useForeground(readStatus, status =>
    status.pending || switching ? 1000 : status.active && status.path ? 3000 : 0, true);
  const current = data?.hosts?.find(h => h.id === data.active);
  const tracksPath = data && !!current && !!data.path;

  useEffect(() => {
    if (tracksPath === false) return;
    function notify() {
      const visible = !document.hidden;
      if (visible && !tracksPath) return;
      if (!visible) setChecking(true);
      visibility.current = visibility.current.then(async () => {
        const response = await fetch(control + "visibility", {
          method: "POST", mode: "same-origin", redirect: "error", keepalive: true,
          headers: { "Content-Type": "application/json" }, body: JSON.stringify({ visible }),
        }).catch(() => null);
        return !!response?.ok;
      });
    }
    notify();
    document.addEventListener("visibilitychange", notify, true);
    return () => document.removeEventListener("visibilitychange", notify, true);
  }, [tracksPath]);

  useEffect(() => {
    if (data?.error) setSwitching(false);
  }, [data]);

  async function send(action: Action, body?: File | { name: string } | { id: string }) {
    if (busy) return;
    setBusy(action);
    setFailure("");
    try {
      if (action !== "cancel") await flushClientState();
      const response = await fetch(control + action, {
        method: "POST", redirect: "error", mode: "same-origin",
        headers: body instanceof File ? { "Content-Type": body.type, "X-Device-Name": encodeURIComponent(name.trim()) }
          : { "Content-Type": "application/json" },
        body: body instanceof File ? body : JSON.stringify(body),
      });
      if (!response.ok) {
        const envelope = await response.json().catch(() => null);
        throw new ApiError(response.status, envelope?.error ?? { code: "unavailable", message: "无法完成配对操作。" });
      }
      refresh();
      if (action === "switch") setSwitching(true);
    } catch (err) {
      setFailure(err instanceof ApiError ? err.message : "无法连接本机客户端，请重新打开。");
    }
    setBusy(undefined);
  }

  if (!data) return <main className="client-center">
    <EmptyState title={error ? t("无法读取主机列表") : t("正在读取主机…")} description={error} variant={error ? "error" : undefined}
      primaryAction={error ? { label: t("重试"), onClick: refresh } : undefined} />
  </main>;
  if (current && !settings && !data.pending && !busy) {
    return <Workspace key={current.id} host={current.name} status={data} checking={checking || !!error}
      onHosts={() => setSettings(true)} />;
  }
  const disabled = !!busy || !name.trim();
  const problem = failure || error || data.error;
  return <main className="client-center">
    <section className="client-pair" aria-label={t("局域网配对")}>
      <div className="client-brand"><Icon name="providers" size={18} />ct0x</div>
      {data.pending ? <>
        <h1>{t("请在主机上确认")}</h1>
        <p>{t("核对设备名称和完整的公钥指纹。两端一致时，再在主机上允许访问。")}</p>
        <div className="client-fingerprint"><strong>{data.pending.name}</strong><code>{data.pending.id}</code></div>
        <Button variant="outline" disabled={!!busy} onClick={() => void send("cancel")}>{t("取消配对")}</Button>
      </> : switching || busy === "switch" ? <h1 role="status">{t("正在切换主机…")}</h1> : <>
        <h1>{t("连接主机")}</h1>
        <LanguagePicker persist={!!current} />
        {!!data.hosts?.length && <div className="client-hosts">
          {data.hosts.map(host => <Button key={host.id} variant="link" className="client-row" disabled={!!busy}
            onClick={() => host === current ? setSettings(false) : void send("switch", { id: host.id })}>
            <Icon name={host === current ? "check" : "providers"} size={16} /><span>{host.name}</span>
            {host === current && data.path ? <Connection status={data} checking={checking || !!error} /> : <Icon name="chevronRight" size={15} />}
          </Button>)}
        </div>}
        <p>{t("在同一局域网的主机上打开「设备与访问」，选择「添加设备」。配对后可按主机授权收发消息、管理任务、审批和查看终端。主机另行允许后才能接管终端并执行命令。")}</p>
        <Input id="device-name" label={t("本机名称")} placeholder={t("例如，随身平板")} maxLength={64} autoComplete="off"
          value={name} disabled={!!busy} onValueChange={setName} />
        <div className="client-actions">
          {data.camera && <Button disabled={disabled} loading={busy === "scan"} onClick={() => void send("scan", { name: name.trim() })}>{t("扫码配对")}</Button>}
          <Button disabled={disabled} loading={busy === "import"} variant={data.camera ? "outline" : "primary"}
            onClick={() => image.current?.click()}>{t("导入二维码图片")}</Button>
          <input hidden type="file" ref={image} aria-label={t("选择二维码图片")} accept="image/png,image/jpeg" disabled={disabled}
            onChange={event => {
              const file = event.currentTarget.files?.[0];
              event.currentTarget.value = "";
              if (file) void send("import", file);
            }} />
        </div>
      </>}
      {problem && <p role="alert">{errorMessage(problem)}</p>}
    </section>
  </main>;
}
