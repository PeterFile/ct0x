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
import { Select } from "../../ui/Select";
import { Tabs } from "../../ui/Tabs";
import { pushView, readView, viewLink, viewParams } from "../../viewLink";
import { ProviderIcon } from "../operations/ProviderIcon";
import { id, useRead, type PanelContext, type Write } from "../operations/shared";
import { AccountUsage, QuotaSettings, useQuotaEditor } from "./QuotaSettings";
import { RoutingSettings } from "./RoutingSettings";
import "./accounts.css";

type AccountsTab = "accounts" | "routing";
type Panel = { kind: "add"; provider: string } | { kind: "manage" | "remove"; account: string } |
  { kind: "login"; account: string; warning?: string };
type Patch = Partial<Pick<ProviderAccount, "label" | "priority" | "default" | "paused">> & { reauth?: true };

function readAccountsView(): { tab: AccountsTab; owner?: string } {
  if (readView().page !== "accounts") return { tab: "accounts" };
  const params = viewParams();
  const tab: AccountsTab = params.get("tab") === "routing" ? "routing" : "accounts";
  const owner = params.get("owner") || undefined;
  return { tab, owner };
}

function linkAccountsView(tab: AccountsTab, owner?: string) {
  const view = readView();
  if (view.page !== "accounts") return;
  const params = new URLSearchParams({ page: "accounts" });
  if (tab !== "accounts") params.set("tab", tab);
  if (tab === "routing" && owner) params.set("owner", owner);
  if (view.direct) params.set("direct", view.direct);
  pushView(params);
}

function assignmentsLabel(items: NonNullable<ProviderAccount["assignments"]>) {
  const members = items.filter(item => item.kind === "member").length;
  const profiles = items.filter(item => item.kind === "profile").length;
  return t("{0}使用此账号", [members && t("{0} 位成员", members), profiles && t("{0} 个模板", profiles)].filter(Boolean).join(t("、")));
}

function Login({ account, hint, check, busy }: { account: ProviderAccount; hint?: string; check: () => void; busy: boolean }) {
  const [notice, setNotice] = useState("");
  async function copy() {
    try {
      await navigator.clipboard.writeText(account.login_command);
      setNotice(t("已复制登录命令。"));
    } catch {
      setNotice(t("无法访问剪贴板，请手动复制命令。"));
    }
  }
  if (!account.login_command) return <p role="alert">{t("账号目录不可用，请检查目录权限并刷新列表。")}</p>;
  return <div className="account-editor">
    <p>{t("在运行工作区的电脑上打开终端，执行以下命令{0}。完成登录后再检查凭据。", hint ? t("，") + hint : "")}</p>
    <code>{account.login_command}</code>
    <div className="button-row">
      <Button type="button" variant="secondary" size="sm" onClick={copy}><Icon name="copy" size={14} />{t("复制命令")}</Button>
      <Button type="button" variant="primary" size="sm" disabled={busy} onClick={() => { setNotice(""); check(); }}>{t("已登录，检查凭据")}</Button>
      {notice && <small role="status">{notice}</small>}
    </div>
  </div>;
}

export default function Accounts({ context, write }: { context: PanelContext; write: Write }) {
  const result = useRead<ProviderAccount[]>(context, accountsPath);
  const catalog = useRead<ProviderStatus[]>(context, "/api/v1/providers");
  const quotaEditor = useQuotaEditor(write);
  const quotas = quotaEditor?.state;
  const [{ tab, owner: routingOwner }, setView] = useState(readAccountsView);
  const [routingDraft, setRoutingDraft] = useState<RoutingPolicy>();
  const [panel, setPanel] = useState<Panel>();
  const [aliasError, setAliasError] = useState("");
  const removal = useRef<HTMLButtonElement | null>(null);

  useEffect(() => {
    const onPop = () => {
      if (readView().page !== "accounts") return;
      setView(readAccountsView());
      setRoutingDraft(undefined);
    };
    window.addEventListener("popstate", onPop);
    return () => window.removeEventListener("popstate", onPop);
  }, []);

  useLayoutEffect(() => {
    if (panel?.kind === "remove") return;
    if (panel?.kind === "manage") removal.current?.focus();
    removal.current = null;
  }, [panel]);

  const settled = (result.data !== undefined || !!result.error) && (catalog.data !== undefined || !!catalog.error);
  const busy = write.busy || result.loading || catalog.loading;
  const providers = catalog.data ?? [];
  const accounts = result.data ?? [];
  const supportsAccounts = providers.some(accountSpec);
  const supportsQuota = providers.some(p => p.capabilities.quota);
  const groups = new Set(providers.filter(p => accountSpec(p) || p.capabilities.quota).map(p => p.id));
  if (catalog.data || catalog.error) {
    for (const account of accounts) groups.add(account.provider_id);
  }

  function switchTab(next: AccountsTab, owner?: string) {
    const targetOwner = owner ?? routingOwner;
    setView({ tab: next, owner: targetOwner });
    if (owner !== undefined) setRoutingDraft(undefined);
    linkAccountsView(next, next === "routing" ? targetOwner : undefined);
  }

  function select(next?: Panel) {
    if (write.path === accountsPath || write.path?.startsWith(accountsPath + "/")) write.dismiss();
    setAliasError("");
    setPanel(next);
  }

  function refreshAll() {
    if (panel?.kind === "login") select({ kind: "login", account: panel.account });
    result.retry();
    catalog.retry();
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
      if (!value.auth_present) return t("暂未检测到凭据，请检查登录结果。");
    }
    const saved = await write.send<ProviderAccount>(accountsPath + "/" + id(account.id), "PATCH",
      { revision: account.revision, ...patch }, value => check(value) ? "" : message);
    if (!saved) return;
    const warning = check(saved);
    setPanel(warning ? { kind: "login", account: account.id, warning } : undefined);
  }

  async function remove(account: ProviderAccount) {
    const removed = await write.send(accountsPath + "/" + id(account.id), "DELETE",
      { revision: account.revision }, t("已从工作区移除账号。"));
    if (removed) setPanel(undefined);
  }

  if (!settled || (tab === "accounts" && supportsQuota && quotas && !quotas.data && !quotas.error)) {
    return <Data data={undefined} label={t("账号与额度")} skeleton="accounts" />;
  }

  const accountsContent = <div className="accounts-tab-body">
    {result.error && <Data {...result} label={t("账号列表")} />}
    {catalog.error && <Data {...catalog} label={t("服务商目录")} />}
    {supportsQuota && quotaEditor && <QuotaSettings providers={providers} editor={quotaEditor} />}
    {groups.size > 0 && <div className="account-heading account-list-heading">
      <span>{t("服务商账号")}</span>
      <Button type="button" variant="link" disabled={busy} onClick={refreshAll}>{t("刷新列表")}</Button>
    </div>}
    {!groups.size && !result.error && !catalog.error && <EmptyState
      announce={false}
      variant="no-results"
      title={t("当前服务商均未提供账号管理或额度查询。")}
      primaryAction={{ label: t("前往服务商"), href: viewLink(new URLSearchParams({ page: "providers" })) }}
      secondaryAction={{ label: t("刷新列表"), onClick: refreshAll, loading: busy }}
    />}
    {[...groups].map(provider => {
      const driver = providers.find(p => p.id === provider);
      const spec = accountSpec(driver);
      const name = driver?.display_name || provider;
      const group = accounts.filter(a => a.provider_id === provider).sort((a, b) => a.priority - b.priority);
      const adding = !!spec && panel?.kind === "add" && panel.provider === provider;
      const subtitle = spec
        ? (group.length > 0 && !group.some(a => a.default) ? t("默认使用本机配置") : undefined)
        : driver?.capabilities.quota ? t("仅查询本机额度") : t("未取得服务商的账号配置，仅显示已保存的账号");
      return <section key={provider} aria-label={name} className="account-group">
        <header className="account-heading">
          <ProviderIcon identity={"agent:" + provider} fallback="providers" />
          <div>
            <h3>{name}</h3>
            {subtitle && <small>{subtitle}</small>}
          </div>
          {spec && <Button type="button" variant="secondary" size="sm" aria-label={t("添加 {0} 账号", name)} aria-expanded={adding} disabled={busy}
            onClick={() => select(adding ? undefined : { kind: "add", provider })}>
            <Icon name="plus" size={14} />{t("添加账号")}
          </Button>}
        </header>
        {driver?.capabilities.quota && <AccountUsage provider={driver} write={write} />}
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
          const manage = mode === "manage" || mode === "remove";
          const warning = mode === "login" && panel?.kind === "login" && panel.warning;
          const abnormalBadge = !spec ? undefined : account.paused ? t("已暂停") : !account.auth_present && !warning ? t("未检测到凭据") : undefined;
          const metaText = [!spec && t("仅供查看"), group.length > 1 && t("顺序 {0}", account.priority)].filter(Boolean).join(" ");
          return <article key={account.id} className="account-row" aria-label={account.label}>
            <div className="account-heading" data-interactive={spec ? "true" : undefined} onClick={event => {
              if (!spec || busy || (event.target as Element).closest("button")) return;
              select(manage ? undefined : { kind: "manage", account: account.id });
            }}>
              <div>
                <h4>
                  {account.label}
                  {account.default && <small>{t("默认")}</small>}
                  {abnormalBadge && <Badge size="sm" tone="warning">{abnormalBadge}</Badge>}
                </h4>
                {metaText && <small>{metaText}</small>}
                {warning && <small className="account-warning" role="status">{warning}</small>}
              </div>
              {spec && <div className="button-row">
                <Button type="button" variant="ghost" size="sm" disabled={busy} aria-expanded={mode === "login"}
                  onClick={() => select(mode === "login" ? undefined : { kind: "login", account: account.id })}>
                  {account.auth_present ? t("重新登录") : t("登录")}
                </Button>
                <Button type="button" variant="ghost" size="sm" disabled={busy} aria-expanded={manage}
                  onClick={() => select(manage ? undefined : { kind: "manage", account: account.id })}>{t("管理")}</Button>
              </div>}
            </div>
            {spec && driver?.capabilities.quota && <AccountUsage provider={driver} account={account} write={write} />}
            {mode === "login" && <Login account={account} hint={spec?.login_hint} busy={busy}
              check={() => update(account, { reauth: true }, t("已检测到凭据，登录配置已更新。"))} />}
            {manage && <div className="account-editor" key={account.revision} hidden={mode === "remove"}>
              <Form onSubmit={data => update(account, {
                label: String(data.get("label")).trim(),
                priority: group.length > 1 ? Number(data.get("priority")) : account.priority,
              }, t("已保存账号设置。"))}>
                <div className="account-fields">
                  <Input label={t("账号别名")} name="label" defaultValue={account.label} required pattern="(?=.*\S).{1,64}" title={t("请输入 1 至 64 个字符")} />
                  {group.length > 1 && <label>{t("备用顺序")}<Select name="priority" defaultValue={account.priority}>
                    {group.map(({ priority }) => <option key={priority} value={priority}>{t("第 {0} 位", priority)}</option>)}
                  </Select></label>}
                  <Button type="submit" variant="primary" size="sm" disabled={busy}>{t("保存账号")}</Button>
                </div>
              </Form>
              <div className="button-row">
                <Button type="button" variant="secondary" size="sm" disabled={busy || (!account.default && (account.paused || !account.auth_present))}
                  onClick={() => update(account, { default: !account.default }, account.default ? t("已恢复本机配置。") : t("已设为默认账号。"))}>
                  {account.default ? t("恢复本机配置") : t("设为默认")}
                </Button>
                <Button type="button" variant="secondary" size="sm" disabled={busy}
                  onClick={() => update(account, { paused: !account.paused }, account.paused ? t("已恢复使用。") : t("已暂停账号。"))}>
                  {account.paused ? t("恢复使用") : t("暂停使用")}
                </Button>
                <Button type="button" disabled={busy} variant="destructive" size="sm" className="account-remove" onClick={event => {
                  removal.current = event.currentTarget;
                  select({ kind: "remove", account: account.id });
                }}>{t("移除账号")}</Button>
              </div>
              {account.default && <small>{t("暂停默认账号后，将恢复本机配置。")}</small>}
              {!account.auth_present && !account.default && <small>{t("登录并检查凭据后可设为默认账号。")}</small>}
            </div>}
            {mode === "remove" && <div className="account-editor" role="group" aria-label={t("从工作区移除{0}", account.label)}
              onKeyDown={event => {
                if (event.key !== "Escape" || event.nativeEvent.isComposing) return;
                event.preventDefault();
                event.stopPropagation();
                if (!busy) select({ kind: "manage", account: account.id });
              }}>
              <p>{t("确认从工作区移除“{0}”？本机登录文件会保留。", account.label)}{account.default && t("将恢复本机配置。")}</p>
              {account.assignments?.some(item => item.fixed) &&
                <small className="account-warning">{t("请先切换固定使用此账号的成员和模板。")}</small>}
              <div className="button-row">
                <Button type="button" disabled={busy} variant="destructive" size="sm" onClick={() => remove(account)}>{t("确认移除")}</Button>
                <Button type="button" variant="secondary" size="sm" autoFocus disabled={busy} onClick={() => select({ kind: "manage", account: account.id })}>{t("取消")}</Button>
              </div>
            </div>}
            {!!account.assignments?.length && <Disclosure className="account-assignments" label={assignmentsLabel(account.assignments)}>
              {account.assignments.map(item => <div className="account-assignment" key={item.kind + item.owner_id}>
                {item.kind === "profile" ? t("模板") : item.channel} {item.name} {item.fixed ? t("固定使用") : t("跟随默认")}
                {spec && item.kind === "member" && <Button type="button" variant="link" disabled={busy || !!routingDraft}
                  aria-label={t("设置{0}的自动切换", item.name)} onClick={() => switchTab("routing", item.owner_id)}>{t("自动切换")}</Button>}
              </div>)}
            </Disclosure>}
          </article>;
        })}
      </section>;
    })}
  </div>;

  if (!supportsAccounts && tab !== "routing") {
    return accountsContent;
  }

  return <Tabs
    variant="underline"
    size="sm"
    label={t("账号与额度视图")}
    value={tab}
    onValueChange={next => switchTab(next)}
    items={[
      { value: "accounts", label: t("账号与额度"), content: accountsContent },
      {
        value: "routing",
        label: t("自动切换"),
        content: <RoutingSettings
          context={context}
          accounts={accounts}
          providers={providers}
          write={write}
          owner={routingOwner}
          draft={routingDraft}
          onSelectOwner={owner => switchTab("routing", owner)}
          onDraftChange={setRoutingDraft}
        />,
      },
    ]}
  />;
}
