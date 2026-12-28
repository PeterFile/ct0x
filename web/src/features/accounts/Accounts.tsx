import { useLayoutEffect, useRef, useState } from "react";
import { Icon } from "../../Icon";
import { accountSpec, accountsPath, type ProviderAccount } from "../../api/accounts";
import type { ProviderStatus } from "../../api/types";
import { Badge } from "../../ui/Badge";
import { Button } from "../../ui/Button";
import { Disclosure } from "../../ui/Accordion";
import { EmptyState } from "../../ui/EmptyState";
import { Form } from "../../ui/FormControls";
import { Input } from "../../ui/Input";
import { Data } from "../../ui/ReadState";
import { Select } from "../../ui/Select";
import { ProviderIcon } from "../operations/ProviderIcon";
import { id, useRead, type PanelContext, type Write } from "../operations/shared";
import { AccountUsage, QuotaSettings } from "./QuotaSettings";
import { RoutingSettings, type RoutingView } from "./RoutingSettings";
import "./accounts.css";

type Panel = { kind: "add"; provider: string } | { kind: "manage" | "remove"; account: string } |
  { kind: "login"; account: string; warning?: string };
type Patch = Partial<Pick<ProviderAccount, "label" | "priority" | "default" | "paused">> & { reauth?: true };

function assignmentsLabel(items: NonNullable<ProviderAccount["assignments"]>) {
  const members = items.filter(item => item.kind === "member").length;
  const profiles = items.filter(item => item.kind === "profile").length;
  return [members && `${members} 位成员`, profiles && `${profiles} 个模板`].filter(Boolean).join("、") + "使用此账号";
}

function Login({ account, hint, check, busy }: { account: ProviderAccount; hint?: string; check: () => void; busy: boolean }) {
  const [notice, setNotice] = useState("");
  async function copy() {
    try {
      await navigator.clipboard.writeText(account.login_command);
      setNotice("已复制登录命令。");
    } catch {
      setNotice("无法访问剪贴板，请手动复制命令。");
    }
  }
  if (!account.login_command) return <p role="alert">账号目录不可用，请检查目录权限并刷新列表。</p>;
  return <div className="account-editor">
    <p>在运行工作台的电脑上打开终端，执行以下命令{hint && "，" + hint}。完成登录后再检查凭据。</p>
    <code>{account.login_command}</code>
    <div className="button-row">
      <Button type="button" variant="secondary" onClick={copy}><Icon name="copy" size={14} />复制命令</Button>
      <Button type="button" variant="primary" disabled={busy} onClick={() => { setNotice(""); check(); }}>已登录，检查凭据</Button>
      {notice && <small role="status">{notice}</small>}
    </div>
  </div>;
}

export default function Accounts({ context, write }: { context: PanelContext; write: Write }) {
  const result = useRead<ProviderAccount[]>(context, accountsPath);
  const catalog = useRead<ProviderStatus[]>(context, "/api/v1/providers");
  const [routing, setRouting] = useState<RoutingView>();
  const [panel, setPanel] = useState<Panel>();
  const removal = useRef<HTMLButtonElement | null>(null);
  useLayoutEffect(() => {
    if (panel?.kind === "remove") return;
    if (panel?.kind === "manage") removal.current?.focus();
    removal.current = null;
  }, [panel]);
  const busy = write.busy || result.loading || catalog.loading;
  const providers = catalog.data ?? [];
  const accounts = result.data ?? [];
  const supportsAccounts = providers.some(accountSpec);
  const groups = new Set(providers.filter(p => accountSpec(p) || p.capabilities.quota).map(p => p.id));
  if (catalog.data || catalog.error) {
    for (const account of accounts) groups.add(account.provider_id);
  }

  function select(next?: Panel) {
    if (write.path === accountsPath || write.path?.startsWith(accountsPath + "/")) write.dismiss();
    setPanel(next);
  }

  async function add(provider: string, label: string) {
    const account = await write.send<ProviderAccount>(accountsPath, "POST", { provider_id: provider, label }, "已添加账号，请在本机登录。");
    if (account) setPanel({ kind: "login", account: account.id });
  }

  async function update(account: ProviderAccount, patch: Patch, message: string) {
    function check(value: ProviderAccount) {
      if (!patch.reauth) return;
      if (value.id !== account.id || value.provider_id !== account.provider_id) return "检查结果与当前账号不符，请刷新列表核对。";
      if (!value.auth_present) return "暂未检测到凭据，请检查登录结果。";
    }
    const saved = await write.send<ProviderAccount>(accountsPath + "/" + id(account.id), "PATCH",
      { revision: account.revision, ...patch }, value => check(value) ? "" : message);
    if (!saved) return;
    const warning = check(saved);
    setPanel(warning ? { kind: "login", account: account.id, warning } : undefined);
  }

  async function remove(account: ProviderAccount) {
    const removed = await write.send(accountsPath + "/" + id(account.id), "DELETE",
      { revision: account.revision }, "已从工作台移除账号。");
    if (removed) setPanel(undefined);
  }

  return <Data {...result} label="账号列表">
    <Data {...catalog} label="服务商目录">
      {providers.some(p => p.capabilities.quota) && <QuotaSettings providers={providers} write={write} />}
      {supportsAccounts && <RoutingSettings context={context} accounts={accounts} providers={providers} write={write} view={routing} change={setRouting} />}
      <div className="account-heading account-list-heading">
        <span>账号列表{accounts.length > 0 && ` ${accounts.length}`}</span>
        <Button type="button" variant="link" disabled={busy} onClick={() => {
          if (panel?.kind === "login") select({ kind: "login", account: panel.account });
          result.retry();
          catalog.retry();
        }}>刷新列表</Button>
      </div>
      {!groups.size && <EmptyState compact announce={false} variant="no-results" title="当前服务商均未提供账号管理或额度查询。" />}
    </Data>
    {[...groups].map(provider => {
      const driver = providers.find(p => p.id === provider);
      const spec = accountSpec(driver);
      const name = driver?.display_name || provider;
      const group = accounts.filter(a => a.provider_id === provider).sort((a, b) => a.priority - b.priority);
      const adding = !!spec && panel?.kind === "add" && panel.provider === provider;
      return <section key={provider} aria-label={name} className="account-group">
        <header className="account-heading">
          <ProviderIcon identity={"agent:" + provider} fallback="providers" />
          <div>
            <h3>{name}</h3>
            <small>{spec ? `${group.length} 个账号 默认使用${group.find(a => a.default)?.label ?? "本机登录配置"}` :
              driver?.capabilities.quota ? "仅支持查询本机额度" : "未取得服务商的账号配置，仅显示已保存的账号"}</small>
          </div>
          {spec && <Button type="button" variant="secondary" aria-label={"添加 " + name + " 账号"} aria-expanded={adding} disabled={busy}
            onClick={() => select(adding ? undefined : { kind: "add", provider })}>
            <Icon name="plus" size={14} />添加账号
          </Button>}
        </header>
        {driver?.capabilities.quota && <AccountUsage provider={driver} write={write} />}
        {adding && <div className="account-editor">
          <Form onSubmit={data => add(provider, String(data.get("label")).trim())}>
            <Input label="账号别名" name="label" autoFocus required pattern="(?=.*\S).{1,64}" title="请输入 1 至 64 个字符" placeholder="例如：工作账号" />
            <div className="button-row">
              <Button type="submit" variant="primary" disabled={busy}>添加并查看登录命令</Button>
              <Button type="button" variant="secondary" disabled={busy} onClick={() => select()}>取消</Button>
            </div>
          </Form>
        </div>}
        {group.map(account => {
          const mode = spec && panel && panel.kind !== "add" && panel.account === account.id ? panel.kind : undefined;
          const manage = mode === "manage" || mode === "remove";
          const warning = mode === "login" && panel?.kind === "login" && panel.warning;
          return <article key={account.id} className="account-row" aria-label={account.label}>
            <div className="account-heading">
              <div>
                <h4>{account.label}{account.default && <Badge size="sm" tone="accent">默认</Badge>}</h4>
                <small>{[!spec ? "仅供查看" : account.paused ? "已暂停" : warning ? "" :
                  account.auth_present ? "已检测到凭据" : "未检测到凭据", `顺序 ${account.priority}`].filter(Boolean).join(" ")}</small>
                {warning && <small className="account-warning" role="status">{warning}</small>}
              </div>
              {spec && <div className="button-row">
                <Button type="button" variant="ghost" size="sm" disabled={busy} aria-expanded={mode === "login"}
                  onClick={() => select(mode === "login" ? undefined : { kind: "login", account: account.id })}>
                  {account.auth_present ? "重新登录" : "登录"}
                </Button>
                <Button type="button" variant="ghost" size="sm" disabled={busy} aria-expanded={manage}
                  onClick={() => select(manage ? undefined : { kind: "manage", account: account.id })}>管理</Button>
              </div>}
            </div>
            {spec && driver?.capabilities.quota && <AccountUsage provider={driver} account={account} write={write} />}
            {mode === "login" && <Login account={account} hint={spec?.login_hint} busy={busy}
              check={() => update(account, { reauth: true }, "已检测到凭据，登录配置已更新。")} />}
            {manage && <div className="account-editor" key={account.revision} hidden={mode === "remove"}>
              <Form onSubmit={data => update(account, { label: String(data.get("label")).trim(), priority: Number(data.get("priority")) }, "已保存账号设置。")}>
                <div className="account-fields">
                  <Input label="账号别名" name="label" defaultValue={account.label} required pattern="(?=.*\S).{1,64}" title="请输入 1 至 64 个字符" />
                  <label>备用顺序<Select name="priority" defaultValue={account.priority}>
                    {group.map(({ priority }) => <option key={priority} value={priority}>第 {priority} 位</option>)}
                  </Select></label>
                  <Button type="submit" variant="primary" disabled={busy}>保存</Button>
                </div>
              </Form>
              <div className="button-row">
                <Button type="button" variant="secondary" disabled={busy || (!account.default && (account.paused || !account.auth_present))}
                  onClick={() => update(account, { default: !account.default }, account.default ? "已恢复本机默认配置。" : "已设为默认账号。")}>
                  {account.default ? "恢复本机默认" : "设为默认"}
                </Button>
                <Button type="button" variant="secondary" disabled={busy}
                  onClick={() => update(account, { paused: !account.paused }, account.paused ? "已恢复使用。" : "已暂停账号。")}>
                  {account.paused ? "恢复使用" : "暂停使用"}
                </Button>
                <Button type="button" disabled={busy} variant="destructive" className="account-remove" onClick={event => {
                  removal.current = event.currentTarget;
                  select({ kind: "remove", account: account.id });
                }}>移除账号</Button>
              </div>
              {account.default && <small>暂停默认账号后，将恢复本机默认配置。</small>}
              {!account.auth_present && !account.default && <small>登录并检查凭据后可设为默认账号。</small>}
            </div>}
            {mode === "remove" && <div className="account-editor" role="group" aria-label={`从工作台移除${account.label}`}
              onKeyDown={event => {
                if (event.key !== "Escape" || event.nativeEvent.isComposing) return;
                event.preventDefault();
                event.stopPropagation();
                if (!busy) select({ kind: "manage", account: account.id });
              }}>
              <p>确认从工作台移除“{account.label}”？本机登录文件会保留。{account.default && "将恢复本机默认配置。"}</p>
              {account.assignments?.some(item => item.fixed) &&
                <small className="account-warning">请先切换固定使用此账号的成员和模板。</small>}
              <div className="button-row">
                <Button type="button" disabled={busy} variant="destructive" onClick={() => remove(account)}>确认移除</Button>
                <Button type="button" variant="secondary" autoFocus disabled={busy} onClick={() => select({ kind: "manage", account: account.id })}>取消</Button>
              </div>
            </div>}
            {!!account.assignments?.length && <Disclosure className="account-assignments" label={assignmentsLabel(account.assignments)}>
              {account.assignments.map(item => <div className="account-assignment" key={item.kind + item.owner_id}>
                {item.kind === "profile" ? "模板" : item.channel} {item.name} {item.fixed ? "固定使用" : "跟随默认"}
                {spec && item.kind === "member" && <Button type="button" variant="link" disabled={busy || !!routing?.draft}
                  aria-label={`设置${item.name}的自动切换`} onClick={() => {
                    setRouting({ owner: item.owner_id });
                    document.getElementById("routing-toggle")?.focus();
                  }}>自动切换</Button>}
              </div>)}
            </Disclosure>}
          </article>;
        })}
      </section>;
    })}
  </Data>;
}
