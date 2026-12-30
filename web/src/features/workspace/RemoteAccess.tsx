import { t } from "../../i18n/workspace";
import { useEffect, useRef, useState } from "react";
import { Icon } from "../../Icon";
import { AlertBanner } from "../../ui/Alert";
import { Badge } from "../../ui/Badge";
import { Button } from "../../ui/Button";
import { Input } from "../../ui/Input";
import { PageHeader } from "../../ui/PageHeader";
import { Data } from "../../ui/ReadState";
import { Select } from "../../ui/Select";
import { Switch } from "../../ui/Switch";
import { formatDateTime, timestamp } from "../../ui/format";
import "./remote-access.css";

type Device = { id: string; name: string; last_seen?: string; workspace?: boolean };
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
  | { action: "remove"; id: string };

async function settings(command?: Command, signal?: AbortSignal) {
  const response = await fetch("/api/v1/remote", {
    method: command ? "POST" : "GET", mode: "same-origin", redirect: "error", cache: "no-store", signal,
    headers: { "X-CT0X-Settings": "1", ...(command && { "Content-Type": "application/json" }) },
    body: command && JSON.stringify(command),
  });
  if (!response.ok) {
    const problem = await response.json().catch(() => null);
    throw new Error(problem?.error?.message || t("请在主机上管理远程访问。"));
  }
  return response;
}

function ConfirmDevice({ device, disabled, pendingScope, decide }: {
  pendingScope: boolean;
  device: Device; disabled: boolean; decide: (action: "approve" | "approve_workspace" | "reject") => void;
}) {
  const [matched, setMatched] = useState(false);
  const blocked = disabled || pendingScope || !matched || !/^[a-f0-9]{64}$/.test(device.id);
  return <div className="ws-stack">
    <h2>{t("确认配对 ·")} <bdi>{device.name}</bdi></h2>
    <p>{t("请核对另一台设备上显示的名称和完整公钥指纹。同名设备也可能来自他人。")}</p>
    <code dir="ltr">{device.id}</code>
    <p>{t("只读设备可查看会话和运行状态。允许操作工作区后，设备还可发送消息、上传附件、查看变更、管理任务和批准单次命令。任务和消息可能使用主机的模型额度。获准操作工作区的设备还能查看终端输出。主机另行开启远程控制后，接管终端的设备可以在主机上执行命令。")}</p>
    <label className="remote-access-match"><input type="checkbox" checked={matched} disabled={disabled || pendingScope}
      onChange={event => setMatched(event.currentTarget.checked)} />{t("两端名称和指纹一致")}</label>
    <div className="button-row">
      <Button variant="secondary" disabled={disabled} onClick={() => decide("reject")}>{t("拒绝")}</Button>
      <Button variant="outline" disabled={blocked} onClick={() => decide("approve")}>{t("允许只读访问")}</Button>
      <Button disabled={blocked} onClick={() => decide("approve_workspace")}>{t("允许操作工作区")}</Button>
    </div>
  </div>;
}

function PairedDevice({ device, busy, remove }: { device: Device; busy: boolean; remove: () => void }) {
  const [confirm, setConfirm] = useState(false);
  return <article className="remote-access-row">
    <div>
      <h3><bdi>{device.name}</bdi> <Badge size="sm">{device.workspace ? t("可操作工作区") : t("只读")}</Badge></h3>
      <p>{t("最近连接　")}{timestamp(device.last_seen, t("尚未连接")) ?? t("尚未连接")}</p>
      <code dir="ltr">{device.id}</code>
      {confirm && <p>{t("移除后将立即断开这台设备的连接。再次访问需要重新扫码，设备上已有的副本不会被删除。")}</p>}
    </div>
    {confirm ? <div className="button-row">
      <Button size="sm" variant="ghost" disabled={busy} onClick={() => setConfirm(false)}>{t("取消")}</Button>
      <Button size="sm" variant="destructive" disabled={busy} onClick={remove}>{t("确认移除")}</Button>
    </div> : <Button size="sm" variant="secondary" disabled={busy} aria-label={t("移除 {0}", device.name)}
      onClick={() => setConfirm(true)}>{t("移除")}</Button>}
  </article>;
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
      {config.error && <AlertBanner variant="warning" title={config.error} />}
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
      <label className="remote-access-match"><input type="checkbox" checked={draft.acknowledge} disabled={!canEnable}
        onChange={event => setDraft({ ...draft, acknowledge: event.currentTarget.checked })} />{t("我确认该节点由我管理，同意转发加密业务并承担费用")}</label>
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
          onClick={() => setDraft({ auto: false, bootstrap: "", stun: "", acknowledge: false })}>{t("设置公网直连")}</Button>}
    </div>
    {config.error && <AlertBanner variant="warning" title={config.error} />}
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
      <p>{t("主机只在所选接口开放一个公网端口，仅允许已配对设备通过证书验证后访问。离开局域网前，请先打开客户端同步直连地址。")}</p>
      <label className="remote-access-match"><input type="checkbox" checked={draft.acknowledge} disabled={!canEnable}
        onChange={event => setDraft({ ...draft, acknowledge: event.currentTarget.checked })} />{t("我同意在所选接口开放公网直连端口")}</label>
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
      <label className="remote-access-match"><input type="checkbox" checked={draft.acknowledge} disabled={!canEnable}
        onChange={event => setDraft({ ...draft, acknowledge: event.currentTarget.checked })} />{t("我已了解并同意共享上述网络信息")}</label>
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
  const [selected, setSelected] = useState("");
  const [invitation, setInvitation] = useState<Invitation>();
  const [expired, setExpired] = useState("");
  const [failure, setFailure] = useState("");
  const [readError, setReadError] = useState("");
  const [busy, setBusy] = useState(false);
  const [revision, setRevision] = useState(0);
  const read = useRef<AbortController | undefined>(undefined);
  const refresh = () => setRevision(value => value + 1);

  useEffect(() => {
    if (busy) return;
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
        setStatus(next);
        setReadError("");
        setInvitation(old => next.enabled && !next.pending && old?.invitation_id === next.invitation_id ? old : undefined);
        if (next.enabled) timer = setTimeout(load, next.invitation_id ? 1000 : 5000);
      } catch {
        if (!controller.signal.aborted) setReadError(t("无法连接主机，请重新读取后核对。"));
      }
    }
    void load();
    document.addEventListener("visibilitychange", load);
    return () => {
      document.removeEventListener("visibilitychange", load);
      clearTimeout(timer);
      read.current?.abort();
    };
  }, [busy, revision]);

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
    read.current?.abort();
    setBusy(true);
    setFailure("");
    if (command.action === "invite") setExpired("");
    try {
      const response = await settings(command);
      if (command.action === "invite") {
        const next: Invitation = await response.json();
        if (!next.qr?.startsWith("data:image/png;base64,") || !next.invitation_id || !(Date.parse(next.expires_at) > Date.now())) {
          throw new Error(t("二维码无效，请取消邀请后重新添加。"));
        }
        setInvitation(next);
      } else if ("invitation_id" in command || command.action === "disable") setInvitation(undefined);
    } catch (error) {
      setFailure(error instanceof Error && !(error instanceof TypeError || error instanceof SyntaxError) ?
        error.message : t("操作结果未知，请核对主机状态。"));
    } finally {
      setBusy(false);
      refresh();
    }
  }

  const interfaces = status?.interfaces ?? [];
  const network = selected || (interfaces.length === 1 ? interfaces[0].name : "");
  const ready = interfaces.some(item => item.name === network);
  const devices = status?.devices ?? [];
  const pending = status?.pending;
  const locked = busy || !!readError;
  const waiting = status?.enabled && !!status.error;
  return <div className="workspace-page ws-stack remote-access">
    <PageHeader className="page-heading" title={<h1><Icon name="remote" size={22} />{t("远程访问")}</h1>}
      actions={<Button size="sm" variant="ghost" leadingIcon={<Icon name="refresh" size={14} />}
        disabled={busy} onClick={refresh}>{t("刷新")}</Button>} />
    {teamWorkspace && <AlertBanner variant="warning" title={t("这是团队专用主机")} announce={false}>
      {t("获准设备按权限共享整个工作区，包括全部 Bot、频道和私聊记录。可操作设备还能管理任务和处理单次审批。请勿在此保存个人资料。")}
    </AlertBanner>}
    {failure && <AlertBanner variant="danger" title={failure} />}
    <Data data={status} error={readError} label={t("远程访问")} retry={refresh}>
      {status && <>
        {status.error && <AlertBanner variant="warning" title={status.error} />}
        <div className="remote-access-row">
          <div>
            <h2>{t("局域网访问")} <Badge size="sm" dot tone={waiting ? "warning" : status.enabled ? "success" : "neutral"}>
              {waiting ? t("等待恢复") : status.enabled ? t("已开启") : t("已关闭")}
            </Badge></h2>
            <p>{t("配对时选择只读或允许操作工作区。更改权限需要移除设备并重新配对。")}</p>
            {status.enabled && <p>{t("关闭后将同时关闭公网访问，断开所有远程连接，保留已配对的设备。")}</p>}
          </div>
          <Switch aria-label={t("局域网访问")} checked={status.enabled} disabled={busy || !status.enabled && (!ready || !!readError)}
            onCheckedChange={on => change(on ? { action: "enable", interface: network } : { action: "disable" })} />
        </div>
        <div className="remote-access-row">
          <div>
            <h2>{t("允许远程控制终端")}</h2>
            <p>{t("默认仅可旁观。开启后，获准操作工作区的设备可以主动接管终端，在主机上输入并执行命令。关闭会立即收回远程控制，已启动的程序继续运行。主机重启后需重新开启。")}</p>
          </div>
          <Switch aria-label={t("允许远程控制终端")} checked={status.terminal_control === true}
            disabled={busy || !status.terminal_control && (!status.enabled || locked || waiting || status.terminal_control === undefined)}
            onCheckedChange={on => change({ action: on ? "allow_terminal" : "deny_terminal" })} />
        </div>
        {!status.enabled && status.interface && <Button variant="secondary" disabled={busy}
          onClick={() => change({ action: "disable" })}>{t("取消重启后自动开启")}</Button>}
        <div className="remote-access-row">
          <label htmlFor="remote-network">{t("网络接口")}</label>
          {status.enabled ? <span>{status.interface}　{interfaces.find(item => item.name === status.interface)?.address}</span> :
            !interfaces.length ? <p>{t("未找到可用的局域网接口，请连接可信网络后刷新。")}</p> :
            <Select id="remote-network" value={ready ? network : ""} disabled={locked} onChange={event => setSelected(event.currentTarget.value)}>
              <option disabled value="">{t("请选择可信网络")}</option>
              {interfaces.map(item => <option key={item.name} value={item.name}>{item.name}　{item.address}</option>)}
            </Select>}
        </div>
        {status.enabled && <section className="remote-access-pair ws-stack" aria-label={t("设备配对")}>
          {active && active !== expired ? <>
            {pending && teamWorkspace === null && <p>{t("尚未确认工作区的共享范围，暂不能批准配对。")}</p>}
            {pending ? <ConfirmDevice key={active + pending.id} device={pending} disabled={locked || !!waiting} pendingScope={teamWorkspace === null}
              decide={action => change({ action, id: pending.id, invitation_id: active })} /> :
              <div className="remote-access-code">
                {invitation?.invitation_id === active && <img src={invitation.qr} alt={t("设备配对二维码")} />}
                <div className="ws-stack">
                  <h2>{t("添加设备")}</h2>
                  {invitation?.invitation_id === active ? <>
                    <p>{t("在同一局域网的另一台设备上打开 ct0x，扫码或导入二维码图片。请勿分享图片，配对后请删除。")}</p>
                    <a download="ct0x-pair.png" href={invitation.qr}>{t("保存二维码图片")}</a>
                  </> : <p>{t("已有邀请正在等待扫码。如需显示新二维码，请先取消当前邀请。")}</p>}
                  <Button variant="secondary" size="sm" disabled={busy}
                    onClick={() => change({ action: "cancel", invitation_id: active })}>{t("取消邀请")}</Button>
                </div>
              </div>}
            {expires && <p>{t("本次邀请仅可使用一次，有效期至 {0}。", formatDateTime(expires))}</p>}
          </> : <>
            {expired && <p role="status">{t("邀请已过期，请重新添加设备。")}</p>}
            <Button leadingIcon={<Icon name="plus" size={16} />} disabled={locked || waiting || !!active}
              onClick={() => change({ action: "invite" })}>{t("添加设备")}</Button>
          </>}
        </section>}
        {status.public && <PublicConnection key={status.public.enabled || status.public.restart_pending ? "configured" : status.enabled ? "setup-" + status.interface : "disabled"}
          config={status.public} network={status.interface}
          busy={busy} canEnable={status.enabled && !waiting && !locked} change={change} />}
        <section className="ws-stack" aria-label={t("已配对设备")}>
          <h2>{t("已配对设备")}</h2>
          {!devices.length && <p>{t("暂无已配对设备")}</p>}
          {devices.map(device => <PairedDevice key={device.id} device={device} busy={locked}
            remove={() => change({ action: "remove", id: device.id })} />)}
        </section>
      </>}
    </Data>
  </div>;
}
