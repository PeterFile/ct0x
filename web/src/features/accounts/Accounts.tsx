import { t } from "../../i18n/accounts";
import { useEffect, useLayoutEffect, useRef, useState } from "react";
import { Icon } from "../../Icon";
import { accountSpec, accountsPath, type ProviderAccount } from "../../api/accounts";
import type { RoutingPolicy } from "../../api/routing";
import type { ProviderStatus } from "../../api/types";
import { Badge } from "../../ui/Badge";
import { Button } from "../../ui/Button";
import { Disclosure } from "../../ui/Accordion";
import { EmptyState } from "../../ui/EmptyState";
import { Form } from "../../ui/FormControls";
import { Input } from "../../ui/Input";
import { Data } from "../../ui/ReadState";
import { Dialog } from "../../ui/Dialog";
import { DropdownMenu, type DropdownMenuItem } from "../../ui/DropdownMenu";
import { SettingsHeader } from "../../shell/SettingsHeader";
import { AlertBanner } from "../../ui/Alert";
import { ProviderCatalog } from "../operations/ProviderCatalog";
import { usePendingSetting } from "./usePendingSetting";
import { DefaultModelSelect } from "./DefaultModelSelect";
import { linkModelView, readModelView, type ModelView } from "./modelView";
import { ProviderIcon } from "../operations/ProviderIcon";
import { id, useRead, type PanelContext, type Write } from "../operations/shared";
import { AccountUsage, quotaRefresh, QuotaSettings, useQuotaEditor } from "./QuotaSettings";
import { RoutingSettings, subscriptionAccounts } from "./RoutingSettings";
import "./accounts.css";

type Panel = { kind: "add"; provider: string } | { kind: "manage"; account: string } |
  { kind: "login"; account: string; warning?: string };
type Patch = Partial<Pick<ProviderAccount, "label" | "default" | "paused">> & { reauth?: true };

function assignmentsLabel(items: NonNullable<ProviderAccount["assignments"]>) {
  const members = items.filter(item => item.kind === "member").length;
  const profiles = items.filter(item => item.kind === "profile").length;
  return t("{0}使用此账号", [members && t("{0} 位成员", members), profiles && t("{0} 个模板", profiles)].filter(Boolean).join(t("、")));
}

function Login({ account, check, busy }: { account: ProviderAccount; check: () => void; busy: boolean }) {
  const [notice, setNotice] = useState("");
  async function copy() {
    try {
      await navigator.clipboard.writeText(account.login_command);
      setNotice(t("已复制登录命令。"));
    } catch {
      setNotice(t("复制失败，请允许浏览器访问剪贴板后重试。"));
    }
  }
  if (!account.login_command) return <p role="alert">{t("暂时无法登录，请检查本机权限后重试。")}</p>;
  return <div className="account-editor">
    <p>{t("请在运行工作区的电脑上登录此账号，然后检查登录状态。")}</p>
    <div className="button-row">
      <Button type="button" variant="secondary" size="sm" onClick={copy}><Icon name="copy" size={14} />{t("复制命令")}</Button>
      <Button type="button" variant="primary" size="sm" disabled={busy} onClick={() => { setNotice(""); check(); }}>{t("检查登录状态")}</Button>
      {notice && <small role="status">{notice}</small>}
    </div>
  </div>;
}

export default function Accounts({ context, write }: { context: PanelContext; write: Write }) {
  const pendingAccount = usePendingSetting(item => item.path === accountsPath && item.method === "POST" ||
    item.path.startsWith(accountsPath + "/") && (item.method === "PATCH" || item.method === "DELETE"));
  const result = useRead<ProviderAccount[]>(context, accountsPath, "retain");
  const catalog = useRead<ProviderStatus[]>(context, "/api/v1/providers", "retain");
  const quotaEditor = useQuotaEditor(write);
  const quotas = quotaEditor?.state;
  const [view, setView] = useState(readModelView);
  const home = view.kind === "home";
  const selected = view.kind === "home" ? view.account : undefined;
  const trigger = useRef<HTMLElement | null>(null);
  const selectedAccount = useRef<HTMLElement | null>(null);
  const [routingDraft, setRoutingDraft] = useState<RoutingPolicy>();
  const [panel, setPanel] = useState<Panel>();
  const [connection, setConnection] = useState<{ provider: string; warning: string }>();
  const [removal, setRemoval] = useState<ProviderAccount>();
  const [aliasError, setAliasError] = useState("");

  useEffect(() => {
    const onPop = () => {
      setView(readModelView());
      setRoutingDraft(undefined);
    };
    window.addEventListener("popstate", onPop);
    return () => window.removeEventListener("popstate", onPop);
  }, []);

  const settled = (result.data !== undefined || !!result.error) && (catalog.data !== undefined || !!catalog.error);
  const busy = pendingAccount || write.busy || result.loading || catalog.loading || !!result.error || !!catalog.error;
  const providers = catalog.data ?? [];
  const accounts = result.data ?? [];
  const supportsQuota = providers.some(p => p.capabilities.quota);
  const groups = new Set(providers.filter(p => p.install === "installed" && (p.transport !== "pty" || p.pty_agent) ||
    p.capabilities.quota && quotas?.data?.items?.some(q => q.provider_id === p.id && q.status === "ok")).map(p => p.id));
  if (catalog.data || catalog.error) {
    for (const account of accounts) groups.add(account.provider_id);
  }

  useLayoutEffect(() => {
    const row = selectedAccount.current;
    if (selected && row) {
      row.focus({ preventScroll: true });
      row.scrollIntoView?.({ block: "nearest" });
    }
  }, [selected, settled, !!quotas?.data]);

  function navigate(next: ModelView, replace = false) {
    if (home) trigger.current = document.activeElement instanceof HTMLElement ? document.activeElement : null;
    setView(next);
    linkModelView(next, replace);
  }

  function openService(provider?: string) {
    navigate({ kind: "service", provider, q: "" });
  }

  function close() {
    setRoutingDraft(undefined);
    navigate({ kind: "home" });
  }

  function select(next?: Panel) {
    if (write.path === accountsPath || write.path?.startsWith(accountsPath + "/")) write.dismiss();
    setAliasError("");
    setPanel(next);
  }

  async function add(provider: string, rawLabel: string) {
    const label = rawLabel.trim();
    if (!label || label.length > 64) {
      setAliasError(t("请输入 1 至 64 个字符"));
      return;
    }
    setAliasError("");
    const account = await write.send<ProviderAccount>(accountsPath, "POST", { provider_id: provider, label }, t("已添加账号，请在本机登录。"));
    if (account) setPanel({ kind: "login", account: account.id });
  }

  async function update(account: ProviderAccount, patch: Patch, message: string) {
    function check(value: ProviderAccount) {
      if (!patch.reauth) return;
      if (value.id !== account.id || value.provider_id !== account.provider_id) return t("检查结果与当前账号不符，请刷新列表核对。");
      if (!value.auth_present) return t("尚未确认登录，请检查账号后重试。");
    }
    const saved = await write.send<ProviderAccount>(accountsPath + "/" + id(account.id), "PATCH",
      { revision: account.revision, ...patch }, {
        accountProvider: account.provider_id, target: account.label, action: t("保存账号"), receipt: value => check(value) ? "" : message,
      });
    if (!saved) return;
    const warning = check(saved);
    setPanel(warning ? { kind: "login", account: account.id, warning } : undefined);
  }

  async function remove(account: ProviderAccount) {
    const removed = await write.send(accountsPath + "/" + id(account.id), "DELETE",
      { revision: account.revision }, {
        accountProvider: account.provider_id, target: account.label, action: t("移除账号"), receipt: t("已从工作区移除账号。"),
      });
    if (removed) setRemoval(undefined);
  }

  async function testConnection(provider: ProviderStatus) {
    setConnection(undefined);
    const statuses = await write.send<ProviderStatus[]>("/api/v1/providers/reprobe", "POST", null, {
      target: provider.display_name, action: t("测试连接"), receipt: "",
    });
    if (!statuses) return;
    const status = statuses.find(item => item.id === provider.id);
    const warning = !status || status.install !== "installed" ? t("未找到可用程序，请检查安装。") :
      status.account === "logged_out" ? t("请先在本机登录。") :
      status.connectivity === "limited" ? t("服务受限，请检查账号额度。") :
      status.connectivity === "unavailable" ? t("连接失败，请检查网络或服务配置。") :
      status.connectivity === "available" ? "" : t("尚未确认连接，请检查服务配置后重试。");
    setConnection({ provider: provider.id, warning });
  }

  const subscriptions = subscriptionAccounts(providers, accounts, quotas?.error ? undefined : quotas?.data);
  const loading = !settled || supportsQuota && quotas && !quotas.data && !quotas.error;
  const removing = removal && accounts.find(item => item.id === removal.id);
  const allowedRemoval = removing && accountSpec(providers.find(p => p.id === removing.provider_id));
  const content = <div className="model-accounts">
    {result.error && <Data {...result} label={t("账号列表")} />}
    {catalog.error && home && <Data {...catalog} label={t("服务商目录")} />}
    {catalog.data && <DefaultModelSelect providers={providers} />}
    <h2>{t("已连接服务及账号")}</h2>
    {pendingAccount && <p role="status">{t("正在确认账号变更。可在收件箱查看原操作。")}</p>}
    {!groups.size && !result.error && !catalog.error &&
      <EmptyState align="start" size="sm" announce={false} title={t("尚未连接服务。")} description={t("添加服务后，可以选择模型和管理账号。")} />}
    {selected && !result.error && !accounts.some(account => account.id === selected) &&
      <p role="status">{t("此账号已不可用或你没有查看权限。")}</p>}
    {[...groups].map(provider => {
      const driver = providers.find(p => p.id === provider);
      const spec = accountSpec(driver);
      const name = driver?.display_name || t("已停用的服务");
      const group = accounts.filter(a => a.provider_id === provider).sort((a, b) => a.priority - b.priority);
      const adding = !!spec && panel?.kind === "add" && panel.provider === provider;
      const subtitle = !driver ? t("未取得服务商的账号配置，仅显示已保存的账号") :
        driver.install !== "installed" ? t("未找到可用程序，请检查安装。") :
        driver.account === "logged_out" ? t("请先在本机登录。") :
        driver.connectivity === "limited" ? t("服务受限，请检查账号额度。") :
        driver.connectivity === "unavailable" ? t("连接失败，请检查网络或服务配置。") :
        group.length && !group.some(a => a.default) ? t("默认使用本机配置") : driver.connection?.account_provider;
      return <section key={provider} aria-label={name} className="account-group">
        <header className="account-heading">
          <ProviderIcon identity={"agent:" + provider} fallback="providers" />
          <div>
            <h3>{name}</h3>
            {subtitle && <small>{subtitle}</small>}
          </div>
          {driver && <div className="button-row">
            {spec && <Button type="button" variant="secondary" size="sm" aria-label={t("添加 {0} 账号", name)}
              aria-expanded={adding} disabled={busy} onClick={() => select(adding ? undefined : { kind: "add", provider })}>
              <Icon name="plus" size={14} />{t("添加账号")}
            </Button>}
            <DropdownMenu menuLabel={t("管理{0}", name)}
              trigger={<Button type="button" variant="icon" aria-label={t("管理{0}", name)}><Icon name="more" size={16} /></Button>}
              groups={[{ items: [
                { id: "configure", label: t("连接设置"), onSelect: () => openService(provider) },
                ...quotaRefresh(driver, undefined, write, quotas),
                { id: "test", label: t("测试连接"), disabled: busy, onSelect: () => void testConnection(driver) },
              ] }]} />
          </div>}
        </header>
        {connection?.provider === provider && (connection.warning ?
          <AlertBanner size="sm" variant="warning" title={connection.warning}
            action={{ label: t("连接设置"), onClick: () => openService(provider) }} /> :
          <p role="status">{t("服务可用。")}</p>)}
        {driver?.capabilities.quota && <AccountUsage inMenu provider={driver} write={write} />}
        {adding && <div className="account-editor">
          <Form onSubmit={data => add(provider, String(data.get("label") ?? ""))}>
            <Input label={t("账号别名")} name="label" autoFocus required pattern="(?=.*\S).{1,64}" title={t("请输入 1 至 64 个字符")}
              placeholder={t("例如：工作账号")} error={aliasError || undefined}
              onValueChange={() => { if (aliasError) setAliasError(""); }} />
            <div className="button-row">
              <Button type="submit" variant="primary" size="sm" disabled={busy}>{t("添加账号")}</Button>
              <Button type="button" variant="secondary" size="sm" disabled={busy} onClick={() => select()}>{t("取消")}</Button>
            </div>
          </Form>
        </div>}
        {group.map(account => {
          const mode = spec && panel && panel.kind !== "add" && panel.account === account.id ? panel.kind : undefined;
          const manage = mode === "manage";
          const warning = mode === "login" && panel?.kind === "login" && panel.warning;
          const abnormalBadge = !spec ? undefined : account.paused ? t("已暂停") : !account.auth_present && !warning ? t("需要登录") : undefined;
          const actions: DropdownMenuItem[] = [];
          if (context.onAccountUsage) actions.push({ id: "usage", label: t("查看用量"), onSelect: () => context.onAccountUsage?.(account.id) });
          if (spec && driver) actions.push(...quotaRefresh(driver, account, write, quotas));
          if (spec) actions.push(
            { id: "login", label: account.auth_present ? t("重新登录") : t("登录"),
              onSelect: () => select(mode === "login" ? undefined : { kind: "login", account: account.id }) },
            { id: "manage", label: t("编辑别名"), onSelect: () => select({ kind: "manage", account: account.id }) },
            { id: "default", label: account.default ? t("恢复本机配置") : t("设为默认"),
              disabled: !account.default && (account.paused || !account.auth_present),
              description: !account.default && !account.auth_present ? t("确认登录后可设为默认账号。") : undefined,
              onSelect: () => void update(account, { default: !account.default }, account.default ? t("已恢复本机配置。") : t("已设为默认账号。")) },
            { id: "pause", label: account.paused ? t("恢复使用") : t("暂停使用"),
              description: account.default && !account.paused ? t("暂停默认账号后，将恢复本机配置。") : undefined,
              onSelect: () => void update(account, { paused: !account.paused }, account.paused ? t("已恢复使用。") : t("已暂停账号。")) },
          );
          return <article key={account.id} className="account-row" aria-label={account.label}
            ref={selected === account.id ? selectedAccount : undefined} tabIndex={-1}>
            <div className="account-heading">
              <div>
                <h4>
                  {account.label}
                  {account.default && <small>{t("默认")}</small>}
                  {abnormalBadge && <Badge size="sm" tone="warning">{abnormalBadge}</Badge>}
                </h4>
                {!spec && <small>{t("仅供查看")}</small>}
                {warning && <small className="account-warning" role="status">{warning}</small>}
              </div>
              {actions.length > 0 && <DropdownMenu disabled={busy} menuLabel={t("管理{0}", account.label)}
                trigger={<Button type="button" variant="icon" disabled={busy} aria-label={t("管理{0}", account.label)}
                  onClick={event => { trigger.current = event.currentTarget; }}
                  onKeyDown={event => { trigger.current = event.currentTarget; }}><Icon name="more" size={16} /></Button>}
                groups={[{ items: actions }, { items: spec ? [{
                  id: "remove", label: t("移除账号"), tone: "danger", opensDialog: true,
                  onSelect: () => { write.dismiss(); setRemoval(account); },
                }] : [] }]} />}
            </div>
            {spec && driver?.capabilities.quota && <AccountUsage inMenu provider={driver} account={account} write={write} />}
            {mode === "login" && <Login account={account} busy={busy}
              check={() => update(account, { reauth: true }, t("已在本机找到登录信息，账号设置已更新。"))} />}
            {manage && <div className="account-editor" key={account.revision}>
              <Form onSubmit={data => update(account, { label: String(data.get("label")).trim() }, t("已保存账号设置。"))}>
                <div className="account-fields">
                  <Input label={t("账号别名")} name="label" autoFocus defaultValue={account.label} required pattern="(?=.*\S).{1,64}" title={t("请输入 1 至 64 个字符")} />
                  <Button type="submit" variant="primary" size="sm" disabled={busy}>{t("保存账号")}</Button>
                  <Button type="button" variant="secondary" size="sm" disabled={busy} onClick={() => select()}>{t("取消")}</Button>
                </div>
              </Form>
            </div>}
            {!!account.assignments?.length && <Disclosure className="account-assignments" label={assignmentsLabel(account.assignments)}>
              {account.assignments.map(item => <div className="account-assignment" key={item.kind + item.owner_id}>
                {item.kind === "profile" ? t("模板") : item.channel} {item.name} {item.fixed ? t("固定使用") : t("跟随默认")}
                {spec && item.kind === "member" && <Button type="button" variant="link" disabled={busy || !!routingDraft}
                  aria-label={t("设置{0}的自动切换", item.name)} onClick={() => navigate({ kind: "routing", owner: item.owner_id })}>{t("自动切换")}</Button>}
              </div>)}
            </Disclosure>}
          </article>;
        })}
      </section>;
    })}
    {(supportsQuota && quotaEditor || subscriptions.size > 0) && <section className="account-preferences">
      <h2>{t("使用偏好")}</h2>
      {supportsQuota && quotaEditor && <QuotaSettings providers={providers} editor={quotaEditor} />}
      {subscriptions.size > 0 && <Button type="button" variant="link" onClick={() => navigate({ kind: "routing", subscriptions: true })}>
        {t("按成员设置自动切换")}
      </Button>}
    </section>}
  </div>;

  return <>
    <SettingsHeader title={t("模型与账号")} actions={<Button type="button" variant="primary" onClick={() => openService()}>
      <Icon name="plus" size={15} />{t("添加服务")}
    </Button>} />
    {home && !removing && write.feedback}
    {loading ? <Data data={undefined} label={t("模型与账号")} skeleton="accounts" /> : content}
    {view.kind === "service" && <Dialog open title={t("添加服务")} trigger={trigger.current} onDismiss={close} icon={false}>
      <ProviderCatalog context={context} write={write} statuses={catalog} view={view} navigate={navigate}
        onAdd={provider => { close(); select({ kind: "add", provider }); }} />
    </Dialog>}
    {view.kind === "routing" && <Dialog open title={t("成员自动切换")} trigger={trigger.current} onDismiss={close}
      closeLabel={t("关闭切换设置")} icon={false}>
      {write.feedback}
      {loading ? <Data data={undefined} label={t("账号列表")} skeleton="rows" /> :
        result.error || catalog.error ? <Data {...(result.error ? result : catalog)} label={t("账号列表")} /> :
        <RoutingSettings context={context} accounts={accounts} providers={providers} write={write} owner={view.owner}
          subscriptions={view.subscriptions ? subscriptions : undefined} draft={routingDraft} onDraftChange={setRoutingDraft} onSelectOwner={owner => navigate({ ...view, owner }, true)} />}
    </Dialog>}
    {removing && <Dialog tone="danger" open title={t("从工作区移除{0}", removing.label)}
      busy={write.busy} trigger={trigger.current} onDismiss={() => setRemoval(undefined)} footer={<>
        <Button type="button" variant="secondary" autoFocus disabled={write.busy} onClick={() => setRemoval(undefined)}>{t("取消")}</Button>
        <Button type="button" variant="destructive" disabled={busy || !allowedRemoval || removing.revision !== removal?.revision || removing.assignments?.some(item => item.fixed)}
          onClick={() => void remove(removing)}>{t("确认移除")}</Button>
      </>}>
      <p>{t("确认从工作区移除“{0}”？本机登录文件会保留。", removing.label)}{removing.default && t("将恢复本机配置。")}</p>
      {removing.revision !== removal?.revision && <p role="alert">{t("账号已更新，请重新确认。")}</p>}
      {removing.assignments?.map(item => <p key={item.kind + item.owner_id}>
        {item.kind === "profile" ? t("模板") : item.channel} {item.name} {item.fixed ? t("固定使用") : t("跟随默认")}
      </p>)}
      {removing.assignments?.some(item => item.fixed) &&
        <p className="account-warning">{t("请先切换固定使用此账号的成员和模板。")}</p>}
      {write.feedback}
    </Dialog>}
  </>;
}
