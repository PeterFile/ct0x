import { useState } from "react";
import { Icon } from "../../Icon";
import { accountProviders, accountsPath, type AccountProvider, type ProviderAccount } from "../../api/accounts";
import { ProviderIcon } from "../operations/ProviderIcon";
import { Data, Form, id, useRead, type PanelContext, type Write } from "../operations/shared";
import { AccountUsage, QuotaSettings } from "./QuotaSettings";
import { RoutingSettings, type RoutingView } from "./RoutingSettings";
import "./accounts.css";

type Panel = { kind: "add"; provider: AccountProvider } | { kind: "login" | "manage" | "remove"; account: string };
type Patch = Partial<Pick<ProviderAccount, "label" | "priority" | "default" | "paused">> & { reauth?: true };

function Login({ account, check, busy }: { account: ProviderAccount; check: () => void; busy: boolean }) {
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
    <p>在运行工作台的电脑上打开终端，执行以下命令{account.provider_id === "pi" ? "，进入 Pi 后输入 /login" : ""}。完成登录后再检查凭据。</p>
    <code>{account.login_command}</code>
    <div className="button-row">
      <button type="button" onClick={copy}><Icon name="copy" size={14} />复制命令</button>
      <button type="button" className="primary" disabled={busy} onClick={check}>已登录，检查凭据</button>
      {notice && <small role="status">{notice}</small>}
    </div>
  </div>;
}

export default function Accounts({ context, write }: { context: PanelContext; write: Write }) {
  const result = useRead<ProviderAccount[]>(context, accountsPath);
  const [routing, setRouting] = useState<RoutingView>();
  const [panel, setPanel] = useState<Panel>();
  const busy = write.busy || result.loading;

  async function add(provider: AccountProvider, label: string) {
    const account = await write.send<ProviderAccount>(accountsPath, "POST", { provider_id: provider, label }, "已添加账号，请在本机登录。");
    if (account) setPanel({ kind: "login", account: account.id });
  }

  async function update(account: ProviderAccount, patch: Patch, message: string) {
    const saved = await write.send<ProviderAccount>(accountsPath + "/" + id(account.id), "PATCH",
      { revision: account.revision, ...patch }, value => patch.reauth && !value.auth_present ? "暂未检测到凭据，请检查登录结果。" : message);
    if (saved && (!patch.reauth || saved.auth_present)) setPanel(undefined);
  }

  async function remove(account: ProviderAccount) {
    const removed = await write.send(accountsPath + "/" + id(account.id), "DELETE",
      { revision: account.revision }, "已从工作台移除账号。");
    if (removed) setPanel(undefined);
  }

  return <Data {...result} label="账号列表">
    <QuotaSettings write={write} />
    <RoutingSettings context={context} accounts={result.data ?? []} write={write} view={routing} change={setRouting} />
    <div className="account-heading">
      <p>未指定默认账号时，沿用各服务商在本机的登录配置。</p>
      <button type="button" className="button-link" disabled={busy} onClick={result.retry}>刷新列表</button>
    </div>
    {(Object.keys(accountProviders) as AccountProvider[]).map(provider => {
      const name = accountProviders[provider];
      const group = (result.data ?? []).filter(a => a.provider_id === provider).sort((a, b) => a.priority - b.priority);
      const adding = panel?.kind === "add" && panel.provider === provider;
      return <section key={provider} aria-label={name} className="account-group">
        <header className="account-heading">
          <ProviderIcon identity={"agent:" + provider} fallback="providers" />
          <div>
            <h3>{name}</h3>
            <small>{group.length} 个账号 · 默认使用{group.find(a => a.default)?.label ?? "本机配置"}</small>
          </div>
          <button type="button" aria-label={"添加 " + name + " 账号"} aria-expanded={adding} disabled={busy}
            onClick={() => setPanel(adding ? undefined : { kind: "add", provider })}>
            <Icon name="plus" size={14} />添加账号
          </button>
        </header>
        <AccountUsage provider={provider} write={write} />
        {adding && <div className="account-editor">
          <Form onSubmit={data => add(provider, String(data.get("label")).trim())}>
            <label>账号别名<input name="label" autoFocus required pattern="(?=.*\S).{1,64}" title="请输入 1 至 64 个字符" placeholder="例如：工作账号" /></label>
            <div className="button-row">
              <button type="submit" className="primary" disabled={busy}>添加并查看登录命令</button>
              <button type="button" disabled={busy} onClick={() => setPanel(undefined)}>取消</button>
            </div>
          </Form>
        </div>}
        {group.map(account => {
          const mode = panel && panel.kind !== "add" && panel.account === account.id ? panel.kind : undefined;
          const manage = mode === "manage" || mode === "remove";
          return <article key={account.id} className="account-row" aria-label={account.label}>
            <div className="account-heading">
              <div>
                <h4>{account.label}{account.default && <span>默认</span>}</h4>
                <small>{account.paused ? "已暂停" : account.auth_present ? "已检测到凭据" : "未检测到凭据"} · 顺序 {account.priority}</small>
              </div>
              <div className="button-row">
                <button type="button" disabled={busy} aria-expanded={mode === "login"}
                  onClick={() => setPanel(mode === "login" ? undefined : { kind: "login", account: account.id })}>
                  {account.auth_present ? "重新登录" : "登录"}
                </button>
                <button type="button" disabled={busy} aria-expanded={manage}
                  onClick={() => setPanel(manage ? undefined : { kind: "manage", account: account.id })}>管理</button>
              </div>
            </div>
            <AccountUsage provider={provider} account={account} write={write} />
            {mode === "login" && <Login account={account} busy={busy}
              check={() => update(account, { reauth: true }, "已检测到凭据，登录配置已更新。")} />}
            {mode === "manage" && <div className="account-editor" key={account.revision}>
              <Form onSubmit={data => update(account, { label: String(data.get("label")).trim(), priority: Number(data.get("priority")) }, "已保存账号设置。")}>
                <div className="account-fields">
                  <label>账号别名<input name="label" defaultValue={account.label} required pattern="(?=.*\S).{1,64}" title="请输入 1 至 64 个字符" /></label>
                  <label>备用顺序<select name="priority" defaultValue={account.priority}>
                    {group.map(({ priority }) => <option key={priority} value={priority}>第 {priority} 位</option>)}
                  </select></label>
                  <button type="submit" className="primary" disabled={busy}>保存</button>
                </div>
              </Form>
              <div className="button-row">
                <button type="button" disabled={busy || (!account.default && (account.paused || !account.auth_present))}
                  onClick={() => update(account, { default: !account.default }, account.default ? "已恢复本机默认配置。" : "已设为默认账号。")}>
                  {account.default ? "恢复本机默认" : "设为默认"}
                </button>
                <button type="button" disabled={busy}
                  onClick={() => update(account, { paused: !account.paused }, account.paused ? "已恢复使用。" : "已暂停账号。")}>
                  {account.paused ? "恢复使用" : "暂停使用"}
                </button>
                <button type="button" disabled={busy} className="danger" onClick={() => setPanel({ kind: "remove", account: account.id })}>移除账号</button>
              </div>
              {account.default && <small>暂停默认账号后，将恢复本机默认配置。</small>}
              {!account.auth_present && !account.default && <small>登录并检查凭据后可设为默认账号。</small>}
            </div>}
            {mode === "remove" && <div className="account-editor">
              <p>确认从工作台移除“{account.label}”？本机登录文件会保留。{account.default && "将恢复本机默认配置。"}</p>
              <div className="button-row">
                <button type="button" disabled={busy} className="danger-solid" onClick={() => remove(account)}>确认移除</button>
                <button type="button" disabled={busy} onClick={() => setPanel({ kind: "manage", account: account.id })}>取消</button>
              </div>
            </div>}
            {!!account.assignments?.length && <details className="account-assignments">
              <summary>{account.assignments.filter(item => item.kind === "member").length} 位成员使用此账号</summary>
              {account.assignments.map(item => <div key={item.kind + item.owner_id}>
                {item.kind === "profile" ? "模板" : item.channel} · {item.name} · {item.fixed ? "固定使用" : "跟随默认"}
                {item.kind === "member" && <button type="button" className="button-link" disabled={busy || !!routing?.draft}
                  aria-label={`设置${item.name}的自动切换`} onClick={() => {
                    setRouting({ owner: item.owner_id });
                    document.getElementById("routing-toggle")?.focus();
                  }}>自动切换</button>}
              </div>)}
            </details>}
          </article>;
        })}
      </section>;
    })}
  </Data>;
}
