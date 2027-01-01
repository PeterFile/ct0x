import { t } from "../../i18n/workspace";
import { useEffect, useRef, useState } from "react";
import { Icon } from "../../Icon";
import { AlertBanner } from "../../ui/Alert";
import { Badge } from "../../ui/Badge";
import { Button } from "../../ui/Button";
import { Check } from "../../ui/FormControls";
import { Dialog } from "../../ui/Dialog";
import { DropdownMenu } from "../../ui/DropdownMenu";
import { SegmentedControl } from "../../ui/SegmentedControl";
import { Input } from "../../ui/Input";
import { PageHeader } from "../../ui/PageHeader";
import { Data } from "../../ui/ReadState";
import { Select } from "../../ui/Select";
import { Switch } from "../../ui/Switch";
import { formatDateTime, timestamp } from "../../ui/format";
import "./remote-access.css";

type Device = { id: string; name: string; kind?: "mobile" | "computer"; connected?: boolean; last_seen?: string; workspace?: boolean };
type DeviceAction = "remove" | "disconnect" | "repair";
type Overlay = { kind: "pair" | "enable" | "public" | "disable" | "allow_terminal"; trigger: HTMLElement }
  | { kind: DeviceAction; device: Device; trigger: HTMLElement };
type Invitation = { invitation_id: string; qr: string; expires_at: string };
type PublicAccess = {
  enabled: boolean; restart_pending?: boolean; bootstrap?: string; stun?: string; error?: string;
  relay?: boolean; epoch?: string; direct?: string;
};
type Status = {
  enabled: boolean;
  public?: PublicAccess;
  terminal_control?: boolean;
  interface: string;
  interfaces: { name: string; address: string }[];
  devices: Device[];
  invitation_id?: string;
  expires_at?: string;
  pending?: Device;
  error?: string;
};
type Command =
  | { action: "enable"; interface: string }
  | { action: "enable_auto"; interface: string; acknowledge: true }
  | { action: "enable_public"; bootstrap: string; stun: string; acknowledge: true }
  | { action: "allow_relay"; relay: string; epoch: string; acknowledge: true }
  | { action: "disable_relay"; epoch: string }
  | { action: "disable_public" }
  | { action: "disable" | "invite" | "allow_terminal" | "deny_terminal" }
  | { action: "cancel"; invitation_id: string }
  | { action: "approve" | "approve_workspace" | "reject"; invitation_id: string; id: string }
  | { action: "remove" | "disconnect"; id: string };

class SettingsFailure extends Error {}
class HostOnly extends SettingsFailure {}

function problem(message?: string) {
  switch (message) {
    case "无法使用系统安全存储中的主机密钥，请检查钥匙串并重试":
      return t("请解锁主机的系统钥匙串后重试。");
    case "所选接口没有可用的公网 IPv6 或 IPv4 地址，请检查网络或改用引导节点":
      return t("此网络暂不支持自动直连。请更换网络或手动配置。");
    case "配对申请已失效或不匹配，请重新扫码":
      return t("配对申请已失效，请重新扫码。");
    case "无法读取设备登记，请检查主机数据目录":
      return t("无法读取已配对设备。请在主机上检查数据目录。");
    case "远程访问已暂停，关闭设置未保存，重启前请再次关闭":
    case "公网访问已暂停，关闭设置未保存，重启前请再次关闭":
      return t("未能保存关闭设置，重启前请再次关闭。");
    case "已关闭公网访问，但无法清除系统安全存储中的旧配置":
      return t("在外访问已关闭，请检查系统安全存储中残留的连接设置。");
    case "该设备未登记或已移除":
      return t("此设备已移除，如需访问请重新配对。");
    default:
      return t("无法完成操作。请检查主机的网络和访问设置后重试。");
  }
}

async function settings(command?: Command, signal?: AbortSignal) {
  const response = await fetch("/api/v1/remote", {
    method: command ? "POST" : "GET", mode: "same-origin", redirect: "error", cache: "no-store", signal,
    headers: { "X-CT0X-Settings": "1", ...(command && { "Content-Type": "application/json" }) },
    body: command && JSON.stringify(command),
  });
  if (!response.ok) {
    if (response.status === 401 || response.status === 403) throw new HostOnly(t("请在主机上管理远程访问。"));
    const body = await response.json().catch(() => null);
    throw new SettingsFailure(problem(body?.error?.message));
  }
  return response;
}

function ConfirmDevice({ device, disabled, pendingScope, terminal, decide }: {
  pendingScope: boolean; terminal: boolean;
  device: Device; disabled: boolean; decide: (action: "approve" | "approve_workspace" | "reject") => void;
}) {
  const [matched, setMatched] = useState(false);
  const [access, setAccess] = useState<"approve" | "approve_workspace">("approve");
  const blocked = disabled || pendingScope || !/^[a-f0-9]{64}$/.test(device.id);
  return <div className="ws-stack">
    <h3>{t("确认配对 ·")} <bdi>{device.name}</bdi></h3>
    <p>{t("请核对另一台设备上显示的名称和完整公钥指纹。同名设备也可能来自他人。")}</p>
    <code dir="ltr">{device.id}</code>
    <Check name="matched" label={t("两端名称和指纹一致")} checked={matched} disabled={blocked} onChange={setMatched} />
    {pendingScope && <p role="alert">{t("尚未确认工作区的共享范围，暂不能批准配对。")}</p>}
    <SegmentedControl label={t("访问权限")} value={access} onChange={setAccess} items={[
      { value: "approve", label: t("仅查看"), disabled: blocked },
      { value: "approve_workspace", label: t("允许操作"), disabled: blocked },
    ]} />
    <p>{t("可查看会话和运行状态，包括私聊记录。")}</p>
    {access === "approve_workspace" && <>
      <p>{t("还可发送消息、上传附件、查看变更和终端输出、管理任务、批准单次命令。任务和消息可能消耗主机的模型额度。")}</p>
      {terminal && <AlertBanner variant="warning" title={t("远程终端已开启。允许操作后，该设备还能接管终端并在此主机上执行命令。")} />}
    </>}
    <div className="button-row">
      <Button variant="secondary" disabled={disabled} onClick={() => decide("reject")}>{t("拒绝")}</Button>
      <Button disabled={blocked || !matched} onClick={() => decide(access)}>
        {access === "approve" ? t("允许只读访问") : t("允许操作工作区")}
      </Button>
    </div>
  </div>;
}

function PairedDevice({ device, locked, pairing, select }: {
  device: Device; locked: boolean; pairing: boolean; select: (panel: Overlay) => void;
}) {
  const trigger = useRef<HTMLButtonElement>(null);
  const show = (kind: DeviceAction) => select({ kind, device, trigger: trigger.current! });
  const label = t("管理 {0}", device.name);
  return <article className="remote-access-row">
    <Icon name="remote" size={20} />
    <div>
      <h3><bdi>{device.name}</bdi></h3>
      <p>{device.kind === "mobile" ? t("移动设备") : device.kind === "computer" ? t("电脑") : t("客户端")}
        {" · "}{device.connected ? t("已连接") : device.last_seen ? <>{t("最近连接　")}{timestamp(device.last_seen)}</> : t("尚未连接")}
      </p>
    </div>
    <span>{device.workspace ? t("允许操作") : t("仅查看")}</span>
    <DropdownMenu portal disabled={locked} menuLabel={label}
      trigger={<Button ref={trigger} variant="icon" aria-label={label}><Icon name="more" size={16} /></Button>}
      groups={[
        { items: [
          ...(device.connected ? [{ id: "disconnect", label: t("断开连接"), opensDialog: true, onSelect: () => show("disconnect") }] : []),
          { id: "repair", label: t("重新配对并修改权限"), disabled: pairing,
            description: pairing ? t("请先完成或取消当前邀请。") : undefined, opensDialog: true, onSelect: () => show("repair") },
        ] },
        { items: [{ id: "remove", label: t("移除设备"), tone: "danger", opensDialog: true, onSelect: () => show("remove") }] },
      ]} />
  </article>;
}

function LocalNetwork({ interfaces, locked, refresh, change }: {
  interfaces: Status["interfaces"]; locked: boolean; refresh: () => void; change: (command: Command) => void;
}) {
  const [selected, setSelected] = useState("");
  const network = interfaces.length === 1 ? interfaces[0].name : selected;
  const ready = interfaces.some(item => item.name === network);
  return <div className="ws-stack">
    <p>{t("请让两台设备连接同一个可信网络。开启后，已配对设备可重新连接，主机重启后仍会尝试开启。")}</p>
    {!interfaces.length ? <>
      <p>{t("未找到可用的局域网接口，请连接可信网络后刷新。")}</p>
      <Button variant="secondary" onClick={refresh}>{t("刷新")}</Button>
    </> : <>
      <label htmlFor="remote-network">{t("请选择可信网络")}</label>
      <Select id="remote-network" value={ready ? network : ""} disabled={locked} onChange={event => setSelected(event.currentTarget.value)}>
        <option disabled value="">{t("请选择可信网络")}</option>
        {interfaces.map(item => <option key={item.name} value={item.name}>{item.name}　{item.address}</option>)}
      </Select>
      <Button disabled={!ready || locked} onClick={() => change({ action: "enable", interface: network })}>{t("开启局域网访问")}</Button>
    </>}
  </div>;
}

function validEndpoint(value: string) {
  const match = /^((?:\d{1,3}\.){3}\d{1,3}):([1-9]\d{0,4})$/.exec(value);
  return match && Number(match[2]) <= 65535 && match[1].split(".").every(part => Number(part) <= 255 && String(Number(part)) === part);
}

function validNode(address: string) {
  return address.startsWith("tcp://") && validEndpoint(address.slice(6));
}

type PublicProps = {
  config: PublicAccess; network: string; busy: boolean; canEnable: boolean; change: (command: Command) => void;
};

function RelayConnection({ config, busy, canEnable, change }: PublicProps) {
  const [draft, setDraft] = useState<{ relay: string; acknowledge: boolean }>();
  const relay = draft?.relay.trim() ?? "";
  const valid = validNode(relay);
  const { epoch, restart_pending: paused } = config;
  return <section className="ws-stack remote-public" aria-label={t("自管中继")}>
    <div className="remote-access-row">
      <div>
        <h2>{t("自管中继")} <Badge size="sm" dot tone={!config.relay ? "neutral" : paused || config.error ? "warning" : "success"}>
          {paused ? t("已暂停") : config.relay ? t("已允许") : t("未允许")}
        </Badge></h2>
        {paused ? <p>{t("公网访问已暂停，下次启动时会自动尝试恢复自管中继。恢复后可能产生流量费用。")}</p> :
          config.relay ? <p>{t("优先使用局域网和可用的公网直连。直连尚未建立时只通过指定节点转发，不使用第三方中继。")}</p> :
          <p>{t("引导节点只协助建立直连。若要在直连尚未建立时转发业务，请单独指定并授权自己的节点。")}</p>}
      </div>
      {config.relay ? <Button variant="secondary" size="sm" disabled={busy}
        onClick={() => change(epoch ? { action: "disable_relay", epoch } : { action: "disable_public" })}>{t("撤销中继并关闭公网")}</Button> :
        !draft && <Button variant="secondary" size="sm" disabled={!canEnable}
          onClick={() => setDraft({ relay: "", acknowledge: false })}>{t("设置自管中继")}</Button>}
    </div>
    {config.relay && <>
      {config.error && <AlertBanner variant="warning" title={problem(config.error)} />}
      {config.bootstrap && <div>{t("自管中继地址")}<code dir="ltr">{config.bootstrap}</code></div>}
    </>}
    {draft && <Input label={t("自管中继地址")} placeholder={t("tcp://公网IPv4:端口")} value={draft.relay}
      autoComplete="off" autoCapitalize="none" spellCheck={false} disabled={!canEnable}
      onValueChange={value => setDraft({ relay: value, acknowledge: false })}
      error={draft.acknowledge && !valid ? t("请按 tcp://公网IPv4:端口 填写自管中继地址。") : undefined} />}
    {draft && <p>{t("授权后将断开现有公网连接，停用原引导节点和 STUN。直连尚未建立时可能使用指定节点，不使用第三方中继。")}</p>}
    {(draft || config.relay) && <>
      <p>{t("业务内容端到端加密。中继可看到双方的公网 IP、端口、连接时间和流量大小。节点和流量费用由你承担。")}</p>
      <p>{t("请让已配对设备回到局域网更新配置。撤销中继会关闭公网访问，不恢复原引导节点，局域网访问不受影响。")}</p>
    </>}
    {draft && epoch && <>
      <Check name="relay" checked={draft.acknowledge} disabled={!canEnable}
        onChange={acknowledge => setDraft({ ...draft, acknowledge })} label={t("我确认该节点由我管理，同意转发加密业务并承担费用")} />
      <div className="button-row">
        <Button variant="ghost" disabled={busy} onClick={() => setDraft(undefined)}>{t("取消")}</Button>
        <Button disabled={!canEnable || !draft.acknowledge || !valid} onClick={() => {
          setDraft({ ...draft, acknowledge: false });
          change({ action: "allow_relay", relay, epoch, acknowledge: true });
        }}>{t("允许自管中继")}</Button>
      </div>
    </>}
  </section>;
}

function DirectConnection({ config, network, busy, canEnable, change }: PublicProps) {
  const [draft, setDraft] = useState<{ auto: boolean; bootstrap: string; stun: string; acknowledge: boolean }>();
  const bootstrap = draft?.bootstrap.trim() ?? "";
  const stun = draft?.stun.trim() ? draft.stun.split(",").map(value => value.trim()) : [];
  const validBootstrap = validNode(bootstrap);
  const validStun = stun.length <= 2 && stun.every(validEndpoint);
  const paused = config.restart_pending;
  const waiting = config.enabled && config.direct && config.error;
  const configured = config.enabled || paused;
  return <section className="ws-stack remote-public" aria-label={t("公网直连")}>
    <div className="remote-access-row">
      <div>
        <h2>{t("公网直连")} <Badge size="sm" dot tone={paused || config.error ? "warning" : config.enabled ? "success" : "neutral"}>
          {paused ? t("已暂停") : waiting ? t("等待恢复") : config.enabled ? t("已开启") : t("已关闭")}
        </Badge></h2>
        {paused ? <p>{t("公网直连当前未运行，下次启动时会自动尝试开启。取消后不影响局域网设置和已配对的设备。")}</p> :
          <p>{t("已配对设备优先使用局域网，离开后尝试直连。网络受限时可能无法连接，不会自动使用中继。")}</p>}
        {!configured && !canEnable && !busy && <p>{t("请先开启局域网访问并确认网络可用。")}</p>}
      </div>
      {configured ? <Button variant="secondary" size="sm" disabled={busy}
        onClick={() => change({ action: "disable_public" })}>{paused ? t("取消公网自动开启") : t("关闭公网直连")}</Button> :
        !draft && <Button variant="secondary" size="sm" disabled={!canEnable}
          onClick={() => setDraft({ auto: true, bootstrap: "", stun: "", acknowledge: false })}>{t("设置公网直连")}</Button>}
    </div>
    {config.error && <AlertBanner variant="warning" title={problem(config.error)} />}
    {config.enabled && config.direct && !waiting && <>
      <div>{t("自动直连地址")}<code dir="ltr">{config.direct}</code></div>
      <p>{t("请先在局域网打开客户端同步地址。地址变化后需重新同步。要改用引导节点或自管中继，请先关闭公网直连。")}</p>
    </>}
    {config.enabled && !config.direct && config.bootstrap && <>
      <div>{t("引导节点")}<code dir="ltr">{config.bootstrap}</code></div>
      {config.stun && <div>{t("自管 STUN")}<code dir="ltr">{config.stun}</code></div>}
      <p>{t("开启或更换节点后，请让已配对设备回到局域网更新配置。更换引导节点需先关闭公网直连。")}</p>
    </>}
    {draft && <div className="remote-access-row">
      <div>
        <h3>{t("自动直连")} <Badge size="sm" tone="accent">{t("推荐")}</Badge></h3>
        <p>{t("无需填写节点。所选网络接口需有公网 IPv6 或直接分配的公网 IPv4，路由器和防火墙需允许入站连接。")}</p>
      </div>
      <Button size="sm" variant={draft.auto ? "secondary" : "primary"} disabled={!canEnable}
        onClick={() => setDraft({ ...draft, auto: !draft.auto, acknowledge: false })}>
        {draft.auto ? t("改用引导节点") : t("使用自动直连")}
      </Button>
    </div>}
    {draft?.auto && <>
      <p>{t("网络接口")} · <bdi>{network}</bdi></p>
      <p>{t("主机只在所选接口开放一个公网端口，仅允许已配对设备通过证书验证后访问。离开局域网前，请先打开客户端同步直连地址。")}</p>
      <Check name="direct" checked={draft.acknowledge} disabled={!canEnable}
        onChange={acknowledge => setDraft({ ...draft, acknowledge })} label={t("我同意在所选接口开放公网直连端口")} />
      <div className="button-row">
        <Button variant="ghost" disabled={busy} onClick={() => setDraft(undefined)}>{t("取消")}</Button>
        <Button disabled={!canEnable || !draft.acknowledge} onClick={() => {
          setDraft({ ...draft, acknowledge: false });
          change({ action: "enable_auto", interface: network, acknowledge: true });
        }}>{t("开启自动直连")}</Button>
      </div>
    </>}
    {draft && !draft.auto && <>
      <h3>{t("手动配置 EasyTier")}</h3>
      <p>{t("开启或更换节点后，请让已配对设备回到局域网更新配置。")}</p>
      <Input label={t("引导节点")} placeholder={t("tcp://公网IPv4:端口")} value={draft.bootstrap} autoComplete="off" autoCapitalize="none"
        spellCheck={false} disabled={!canEnable} onValueChange={value => setDraft({ ...draft, bootstrap: value, acknowledge: false })}
        error={draft.acknowledge && !validBootstrap ? t("请按 tcp://公网IPv4:端口 填写引导节点。") : undefined} />
      <Input label={t("自管 STUN（可选）")} placeholder={t("公网IPv4:端口")} value={draft.stun} autoComplete="off" spellCheck={false}
        disabled={!canEnable} onValueChange={value => setDraft({ ...draft, stun: value, acknowledge: false })}
        hint={t("可填一到两个 TCP STUN 地址，用英文逗号分隔。")}
        error={draft.acknowledge && !validStun ? t("请按 公网IPv4:端口 填写，最多两个，用英文逗号分隔。") : undefined} />
      <p>{t("引导节点和 STUN 服务协助设备发现彼此，第三方运营者可看到双方的公网 IP、端口和连接时间。请只填写可信节点。")}</p>
      <Check name="node" checked={draft.acknowledge} disabled={!canEnable}
        onChange={acknowledge => setDraft({ ...draft, acknowledge })} label={t("我已了解并同意共享上述网络信息")} />
      <div className="button-row">
        <Button variant="ghost" disabled={busy} onClick={() => setDraft(undefined)}>{t("取消")}</Button>
        <Button disabled={!canEnable || !draft.acknowledge || !validBootstrap || !validStun} onClick={() => {
          setDraft({ ...draft, acknowledge: false });
          change({ action: "enable_public", bootstrap, stun: stun.join(","), acknowledge: true });
        }}>{t("开启公网直连")}</Button>
      </div>
    </>}
  </section>;
}

function PublicConnection(props: PublicProps) {
  const { config } = props;
  const enabled = config.enabled && !config.restart_pending;
  if (config.relay && (enabled || config.restart_pending)) return <RelayConnection {...props} />;
  return <>
    <DirectConnection {...props} />
    {enabled && !config.direct && config.bootstrap && config.epoch?.trim() && <RelayConnection key={config.epoch} {...props} />}
  </>;
}

export function RemoteAccess({ teamWorkspace = false }: { teamWorkspace?: boolean | null }) {
  const [status, setStatus] = useState<Status>();
  const [panel, setPanel] = useState<Overlay>();
  const [invitation, setInvitation] = useState<Invitation>();
  const [expired, setExpired] = useState("");
  const [failure, setFailure] = useState("");
  const [readError, setReadError] = useState("");
  const [phase, setPhase] = useState<"writing" | "checking">();
  const [revision, setRevision] = useState(0);
  const read = useRef<AbortController | undefined>(undefined);
  const add = useRef<HTMLButtonElement>(null);
  const terminal = useRef<HTMLDivElement>(null);
  const writing = phase === "writing";
  const busy = !!phase;
  const refresh = () => setRevision(value => value + 1);
  const dismiss = () => setPanel(undefined);

  function denied(error: HostOnly) {
    setStatus(undefined);
    setInvitation(undefined);
    setReadError(error.message);
    setFailure("");
    dismiss();
  }

  useEffect(() => {
    if (writing) return;
    let timer: ReturnType<typeof setTimeout>;
    async function load() {
      clearTimeout(timer);
      read.current?.abort();
      if (document.hidden) return;
      const controller = new AbortController();
      read.current = controller;
      try {
        const response = await settings(undefined, controller.signal);
        const next: Status = await response.json();
        if (controller.signal.aborted) return;
        if (typeof next.enabled !== "boolean" || !Array.isArray(next.devices) || !Array.isArray(next.interfaces)) throw new TypeError();
        setStatus(next);
        setReadError("");
        setInvitation(old => next.enabled && !next.pending && old?.invitation_id === next.invitation_id ? old : undefined);
        if (next.enabled) timer = setTimeout(load, next.invitation_id ? 1000 : 5000);
      } catch (error) {
        if (controller.signal.aborted) return;
        if (error instanceof HostOnly) denied(error);
        else setReadError(t("无法连接主机，请重新读取后核对。"));
      } finally {
        if (!controller.signal.aborted) setPhase(undefined);
      }
    }
    void load();
    document.addEventListener("visibilitychange", load);
    return () => {
      document.removeEventListener("visibilitychange", load);
      clearTimeout(timer);
      read.current?.abort();
    };
  }, [writing, revision]);

  const active = status?.invitation_id;
  const expires = status?.expires_at;
  useEffect(() => {
    if (!active || !expires) return;
    const timer = setTimeout(() => {
      setExpired(active);
      setInvitation(undefined);
      refresh();
    }, Math.max(0, Date.parse(expires) - Date.now()));
    return () => clearTimeout(timer);
  }, [active, expires]);

  async function change(command: Command) {
    if (busy) return;
    read.current?.abort();
    setPhase("writing");
    setFailure("");
    if (command.action === "invite") setExpired("");
    try {
      const response = await settings(command);
      if (command.action === "invite") {
        const next: Invitation = await response.json();
        if (!next.qr?.startsWith("data:image/png;base64,") || !next.invitation_id || !(Date.parse(next.expires_at) > Date.now())) {
          throw new SettingsFailure(t("二维码无效，请取消邀请后重新添加。"));
        }
        setInvitation(next);
      } else if ("invitation_id" in command || command.action === "disable") {
        setInvitation(undefined);
        dismiss();
      } else if (command.action === "remove" && panel?.kind === "repair") {
        setPanel({ kind: "pair", trigger: add.current! });
      } else if (panel?.kind !== "pair" && panel?.kind !== "public") dismiss();
    } catch (error) {
      if (error instanceof HostOnly) denied(error);
      else setFailure(error instanceof SettingsFailure ? error.message : t("操作结果未知，请核对主机状态。"));
    } finally {
      setPhase("checking");
      refresh();
    }
  }

  const devices = status?.devices ?? [];
  const operators = devices.filter(device => device.workspace);
  const pending = status?.pending;
  const locked = busy || !!readError;
  const waiting = status?.enabled && !!status.error;
  const current = active && active !== expired;
  const outside = status?.public;
  const canConfigure = !!status?.enabled && !waiting && !locked && devices.length > 0;
  const showOutside = outside && (outside.enabled || outside.restart_pending || outside.error || devices.length > 0);
  const showTerminal = status?.terminal_control || status?.terminal_control === false && !!operators.length;
  const error = failure && <AlertBanner variant="danger" title={failure} />;
  const team = teamWorkspace && <AlertBanner variant="warning" title={t("这是团队专用主机")} announce={false}>
    {t("获准设备按权限共享整个工作区，包括全部 Bot、频道和私聊记录。可操作设备还能管理任务和处理单次审批。请勿在此保存个人资料。")}
  </AlertBanner>;
  const controls = panel && { open: true, trigger: panel.trigger, busy: writing, onDismiss: dismiss, bodyClassName: "ws-stack remote-access-dialog" };
  const dialogError = <>
    {error}
    {readError && <AlertBanner variant="danger" title={readError} action={{ label: t("重新读取"), onClick: refresh }} />}
  </>;

  function confirm() {
    if (!panel || !status) return;
    if (panel.kind === "disable") return {
      title: t("关闭远程访问"), label: t("确认关闭"), danger: true,
      text: t("关闭后将同时关闭公网访问，断开所有远程连接，保留已配对的设备。"),
      action: () => change({ action: "disable" }), disabled: busy,
    };
    if (panel.kind === "allow_terminal") return {
      title: t("允许远程控制终端"), label: t("允许控制"), danger: false,
      text: t("以下设备可在主机上执行命令。此权限也适用于之后获准操作工作区的设备。关闭后已启动的程序可能继续运行。"),
      action: () => change({ action: "allow_terminal" }), disabled: !canConfigure || !operators.length,
    };
    if (!("device" in panel)) return;
    const { device, kind } = panel;
    const paired = devices.find(item => item.id === device.id);
    if (kind === "disconnect") return {
      title: t("断开与「{0}」的连接？", device.name), label: t("断开连接"), danger: false,
      text: t("将结束当前连接并收回终端控制。配对和权限保留，设备可能自动重连。若要阻止访问，请移除设备。"),
      action: () => change({ action: "disconnect", id: device.id }), disabled: locked || !paired?.connected,
    };
    return {
      title: kind === "repair" ? t("重新配对「{0}」？", device.name) : t("移除「{0}」？", device.name),
      text: kind === "repair" ? t("继续将撤销旧授权，立即断开连接。请用该设备重新扫码并确认新权限，取消配对也不会恢复旧授权。")
        : t("移除后将立即断开这台设备的连接。再次访问需要重新扫码，设备上已有的副本不会被删除。"),
      label: kind === "repair" ? t("撤销并重新配对") : t("确认移除"), danger: true,
      action: () => change({ action: "remove", id: device.id }), disabled: locked || !paired || kind === "repair" && !!active,
    };
  }

  const confirmation = confirm();
  return <div className="workspace-page ws-stack remote-access">
    <PageHeader className="page-heading" title={t("设备与访问")} actions={<Button ref={add} leadingIcon={<Icon name="plus" size={16} />}
      disabled={!status || locked || !!waiting && !current} onClick={event => setPanel({ kind: "pair", trigger: event.currentTarget })}>
      {current ? t("继续配对") : t("添加设备")}
    </Button>} />
    {panel?.kind !== "pair" && team}
    {!panel && error}
    <Data data={status} error={panel ? "" : readError} label={t("设备与访问")} retry={refresh}>
      {status && <>
        <section aria-label={t("此设备")}>
          <h2>{t("此设备")}</h2>
          {status.error && <AlertBanner variant="warning" title={waiting ? t("本地连接已暂停，请检查主机的网络。") : problem(status.error)} />}
          <div className="remote-access-row">
            <Icon name="providers" size={20} />
            <div>
              <h3>{t("这台电脑")}</h3>
              <p>{waiting ? t("等待恢复") : status.enabled ? t("可通过局域网访问") : t("远程访问已关闭")}</p>
            </div>
            {!status.enabled && !!devices.length && <Button size="sm" variant="secondary" disabled={locked}
              onClick={event => setPanel({ kind: "enable", trigger: event.currentTarget })}>{t("开启访问")}</Button>}
          </div>
        </section>
        <section aria-label={t("已配对设备")}>
          <h2>{t("已配对设备")}</h2>
          {current ? <p role="status">{pending ? t("有一台设备等待确认，请继续配对。") : t("正在等待扫码。关闭配对窗口不会取消邀请。")}</p> :
            !devices.length && !status.error && <p>{t("选择「添加设备」，在同一个可信网络中扫码或导入二维码图片。")}</p>}
          {!panel && expired && !current && <p role="status">{t("邀请已过期，请重新添加设备。")}</p>}
          {devices.map(device => <PairedDevice key={device.id} device={device} locked={locked} pairing={!!active} select={setPanel} />)}
        </section>
        {(showOutside || showTerminal) && <section aria-label={t("访问权限")}>
          <h2>{t("访问权限")}</h2>
          {showOutside && <div className="remote-access-row">
            <div>
              <h3>{t("在外访问")}</h3>
              <p>{outside.restart_pending ? t("已暂停，下次启动时会尝试恢复。") : outside.error ? problem(outside.error) :
                outside.enabled ? outside.relay ? t("已允许自管中继，可能产生流量费用。") : t("已开启公网直连。") :
                t("默认只允许通过局域网访问。")}</p>
            </div>
            <Button variant="secondary" size="sm" disabled={busy} onClick={event => setPanel({ kind: "public", trigger: event.currentTarget })}>
              {t("管理在外访问")}
            </Button>
          </div>}
          {showTerminal && <div className="remote-access-row" ref={terminal}>
            <div>
              <h3>{t("允许远程控制终端")}</h3>
              {!!operators.length && <p>{operators.map((d, index) => <span key={d.id}>{index > 0 && " · "}<bdi>{d.name}</bdi></span>)}
                {" "}{t("可在开启后接管终端并执行命令。")}</p>}
              <p>{t("关闭会立即收回控制，已启动的程序可能继续运行。主机重启后需重新授权。")}</p>
            </div>
            <Switch aria-label={t("允许远程控制终端")} checked={status.terminal_control === true}
              disabled={busy || !status.terminal_control && !canConfigure}
              onCheckedChange={on => on ? setPanel({ kind: "allow_terminal", trigger: terminal.current!.querySelector("button")! }) : change({ action: "deny_terminal" })} />
          </div>}
        </section>}
        {(status.enabled || status.interface) && <div className="remote-access-row remote-access-stop">
          <div><p>{t("断开所有设备并关闭在外访问，保留配对。")}</p></div>
          <Button variant="ghost" className="danger-ghost" size="sm" disabled={busy}
            onClick={event => setPanel({ kind: "disable", trigger: event.currentTarget })}>
            {status.enabled ? t("关闭远程访问") : t("取消重启后自动开启")}
          </Button>
        </div>}
        {panel && controls && (panel.kind === "pair" || panel.kind === "enable") && <Dialog {...controls} icon={false}
          title={panel.kind === "pair" ? t("添加设备") : t("开启局域网访问")}>
          {dialogError}
          {team}
          {!status.enabled ? <LocalNetwork interfaces={status.interfaces} locked={locked} refresh={refresh} change={change} /> :
            current ? <>
              {pending ? <ConfirmDevice key={JSON.stringify([active, pending.id, teamWorkspace, status.terminal_control, !!readError, revision])}
                device={pending} disabled={locked || !!waiting} pendingScope={teamWorkspace === null} terminal={!!status.terminal_control}
                decide={action => change({ action, id: pending.id, invitation_id: active })} /> :
                <div className="remote-access-code ws-stack">
                  {invitation?.invitation_id === active ? <>
                    <img src={invitation.qr} alt={t("设备配对二维码")} />
                    <p>{t("在同一局域网的另一台设备上打开 ct0x，扫码或导入二维码图片。请勿分享图片，配对后请删除。")}</p>
                    <a download="ct0x-pair.png" href={invitation.qr}>{t("保存二维码图片")}</a>
                  </> : <p>{t("已有邀请正在等待扫码。如需显示新二维码，请先取消当前邀请。")}</p>}
                  <Button variant="secondary" disabled={busy} onClick={() => change({ action: "cancel", invitation_id: active })}>{t("取消邀请")}</Button>
                </div>}
              {expires && <p>{t("本次邀请仅可使用一次，有效期至 {0}。", formatDateTime(expires))}</p>}
            </> : <>
              {expired && <p role="status">{t("邀请已过期，请重新添加设备。")}</p>}
              <p>{waiting ? t("本地连接已暂停，请检查主机的网络。") : t("请先确认两台设备在同一个可信网络中。扫码后，还需在这台电脑上确认设备和访问权限。")}</p>
              <Button disabled={locked || waiting || !!active} onClick={() => change({ action: "invite" })}>{t("生成一次性二维码")}</Button>
            </>}
        </Dialog>}
        {panel?.kind === "public" && controls && outside && <Dialog {...controls} icon={false} title={t("在外访问")}>
          {dialogError}
          <PublicConnection key={outside.enabled || outside.restart_pending ? "configured" : status.enabled ? "setup-" + status.interface : "disabled"}
            config={outside} network={status.interface} busy={busy} canEnable={canConfigure} change={change} />
        </Dialog>}
        {confirmation && controls && <Dialog {...controls} title={confirmation.title} tone={confirmation.danger ? "danger" : "default"}
          footer={<>
            <Button variant="ghost" disabled={writing} onClick={dismiss}>{t("取消")}</Button>
            <Button variant={confirmation.danger ? "destructive" : "primary"} disabled={confirmation.disabled}
              onClick={confirmation.action}>{confirmation.label}</Button>
          </>}>
          {dialogError}
          <p>{confirmation.text}</p>
          {panel?.kind === "allow_terminal" && <ul>{operators.map(d => <li key={d.id}><bdi>{d.name}</bdi></li>)}</ul>}
        </Dialog>}
      </>}
    </Data>
  </div>;
}
