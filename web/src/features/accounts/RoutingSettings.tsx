import { useId, type ReactNode, type ChangeEvent } from "react";
import { connectionCandidates, connectionModelRef } from "../ConnectionModelSelect";
import { accountSpec, providerName, type ProviderAccount } from "../../api/accounts";
import { routingPath, type MemberRouting, type ProviderFallback, type RoutingPolicy, type RoutingReport } from "../../api/routing";
import type { ProviderStatus } from "../../api/types";
import { Icon } from "../../Icon";
import { Button } from "../../ui/Button";
import { EmptyState } from "../../ui/EmptyState";
import { Select } from "../../ui/Select";
import { formatDateTime } from "../../ui/format";
import { Input } from "../../ui/Input";
import { Data } from "../../ui/ReadState";
import { Switch } from "../../ui/Switch";
import { useRead, type PanelContext, type Write } from "../operations/shared";
import "./routing.css";

export type RoutingView = { owner: string; draft?: RoutingPolicy };

type RoutingProps = {
  context: PanelContext;
  write: Write;
  accounts: ProviderAccount[];
  providers: ProviderStatus[];
  view?: RoutingView;
  change: (view?: RoutingView) => void;
};

function input(member: MemberRouting): RoutingPolicy {
  const { member_id, revision, auto_account, auto_provider, accounts, providers } = member;
  return {
    member_id, revision, auto_account, auto_provider, accounts,
    providers: providers.map(({ provider_id, account_id, model, thinking_level }) =>
      ({ provider_id, account_id, model: model ?? "", thinking_level: thinking_level ?? "" })),
  };
}

function modelAvailable(target: ProviderFallback, status?: ProviderStatus) {
  const model = status?.models?.find(m => m.id === target.model && !m.is_hidden);
  if (target.thinking_level && !model?.thinking_levels?.includes(target.thinking_level)) return false;
  return !target.model || !status?.models?.length || !!model;
}

export function RoutingSettings({ context, write, accounts, providers, view, change }: RoutingProps) {
  const result = useRead<RoutingReport>(context, view && routingPath);
  const members = result.data?.items ?? [];
  const member = view?.owner ? members.find(m => m.member_id === view.owner) : members[0];
  const policy = member && (view?.draft ?? input(member));
  const source = providers.find(p => p.id === member?.provider_id);
  const busy = write.busy || result.loading;
  const dirty = !!view?.draft && !!member;
  const ready = accounts.filter(a => !a.paused && a.auth_present && a.id !== member?.account_id &&
    accountSpec(providers.find(p => p.id === a.provider_id)));
  const primary = member?.account_id ? accounts.find(a => a.id === member.account_id)?.label ?? "账号不可用" : "本机配置";
  const same = ready.filter(a => a.provider_id === member?.provider_id);
  const other = ready.filter(a => a.provider_id !== member?.provider_id &&
    providers.some(p => p.id === a.provider_id && p.install === "installed"));
  const stale = policy && policy.revision !== member?.revision;
  const accountMissing = policy?.auto_account && (!policy.accounts.length || policy.accounts.some(id => !same.some(a => a.id === id)));
  const providerMissing = policy?.auto_provider && (!policy.providers.length || policy.providers.some(target =>
    !other.some(a => a.id === target.account_id && a.provider_id === target.provider_id) ||
    !modelAvailable(target, providers.find(p => p.id === target.provider_id))));
  const invalid = accountMissing || providerMissing;
  const select = (owner: string) => change({ owner });

  function edit(patch: Partial<RoutingPolicy>) {
    if (policy) change({ owner: policy.member_id, draft: { ...policy, ...patch } });
  }

  async function save() {
    if (!policy || stale || invalid || busy || !dirty) return;
    const body = { ...policy, accounts: policy.auto_account ? policy.accounts : [], providers: policy.auto_provider ? policy.providers : [] };
    if (await write.send<RoutingReport>(routingPath, "PUT", body, "已保存自动切换设置，下次执行时生效。")) select(policy.member_id);
  }

  return <section aria-label="成员自动切换" className="account-group routing-settings">
    <div className="account-heading">
      <div>
        <h3>成员自动切换</h3>
        <small>额度耗尽时，先试同一服务商的备用账号，再试备用服务商。</small>
      </div>
      <Button type="button" variant="secondary" id="routing-toggle" aria-expanded={!!view} disabled={dirty || write.busy}
        onClick={() => view ? change() : select("")}>{view ? "收起" : "选择成员"}</Button>
    </div>
    {view && <Data {...result} label="切换设置">
      {members.length > 0 ? <label>成员
        <Select value={member?.member_id ?? ""} disabled={busy || dirty} onChange={e => select(e.target.value)}>
          {!member && <option value="" disabled>请选择其他成员</option>}
          {members.map(m => <option key={m.member_id} value={m.member_id}>
            {m.name} {m.project} / {m.channel}{m.auto_account || m.auto_provider ? " 已开启" : ""}
          </option>)}
        </Select>
      </label> : <EmptyState compact announce={false} variant="no-results" title="暂无可设置的本机成员。" />}
      {!member && view.owner && <p role="alert">成员已不可用，请重新选择。</p>}
      {member && policy && <div className="account-editor">
        <div>
          <strong>首选　{providerName(providers, member.provider_id)} {primary} {member.model || "默认模型"}</strong>
          {member.last_switch && <p className="routing-history">最近切换　{member.last_switch} {formatDateTime(member.switched_at, "")}</p>}
        </div>
        {(accountSpec(source) || policy.auto_account) && <Switch label="自动切换备用账号" checked={policy.auto_account}
          disabled={busy} onCheckedChange={auto_account => edit({ auto_account })} />}
        {policy.auto_account && <Order label="备用账号" selected={policy.accounts} available={same}
          busy={busy} onChange={ids => edit({ accounts: ids })} />}
        <Switch label="自动切换备用服务商" checked={policy.auto_provider}
          disabled={busy} onCheckedChange={auto_provider => edit({ auto_provider })} />
        {policy.auto_provider && <>
          <small>切换后会把任务上下文发送给所选服务商，可能产生费用。请只添加信任的账号。</small>
          <Order label="备用服务商" selected={policy.providers.map(p => p.account_id)} available={other} providers={providers} busy={busy}
            onChange={ids => edit({ providers: ids.map(id => policy.providers.find(p => p.account_id === id) ??
              { provider_id: other.find(a => a.id === id)!.provider_id, account_id: id, model: "", thinking_level: "" }) })}>
            {i => <ModelFields target={policy.providers[i]} busy={busy}
              status={providers.find(p => p.id === policy.providers[i].provider_id)}
              onChange={next => edit({ providers: policy.providers.map((p, n) => n === i ? next : p) })} />}
          </Order>
        </>}
        {stale && <p role="alert">设置已更新，请取消本次修改后重新选择。</p>}
        {dirty && ((!policy.auto_account && member.accounts.length > 0) || (!policy.auto_provider && member.providers.length > 0)) &&
          <small>保存后会清空已关闭选项的备用顺序。</small>}
        <div className="button-row">
          <Button type="button" variant="primary" onClick={save} disabled={busy || !dirty || stale || invalid}>保存切换设置</Button>
          {dirty && <Button type="button" variant="secondary" disabled={write.busy} onClick={() => select(member.member_id)}>取消</Button>}
        </div>
      </div>}
    </Data>}
  </section>;
}

function Order({ label, selected, available, providers, busy, onChange, children }: {
  label: string; selected: string[]; available: ProviderAccount[]; providers?: ProviderStatus[]; busy: boolean;
  onChange: (ids: string[]) => void; children?: (index: number) => ReactNode;
}) {
  const choices = available.filter(a => !selected.includes(a.id));
  function move(index: number, step: number) {
    const copy = [...selected];
    copy.splice(index + step, 0, ...copy.splice(index, 1));
    onChange(copy);
  }
  function name(account: ProviderAccount) {
    return providers ? providerName(providers, account.provider_id) + " " + account.label : account.label;
  }
  return <div className="routing-order">
    {selected.map((id, i) => {
      const account = available.find(a => a.id === id);
      const title = account ? name(account) : "账号不可用，请移除";
      return <div key={id}>
        <div className="account-heading">
          <span>{i + 1}. {title}</span>
          <div className="button-row">
            {(["上移", "下移", "移除"] as const).map((action, n) =>
              <Button type="button" variant="icon" aria-label={action + title} data-tip={action} key={action}
                disabled={busy || n === 0 && i === 0 || n === 1 && i + 1 === selected.length}
                onClick={() => n === 2 ? onChange(selected.filter(a => a !== id)) : move(i, n === 0 ? -1 : 1)}>
                <Icon name={n === 2 ? "close" : n === 0 ? "up" : "down"} size={14} />
              </Button>)}
          </div>
        </div>
        {account && children?.(i)}
      </div>;
    })}
    {choices.length > 0 && selected.length < 16 ? <Select value="" aria-label={"添加" + label} disabled={busy}
      onChange={e => { if (choices.some(a => a.id === e.target.value)) onChange([...selected, e.target.value]); }}>
      <option value="" disabled>添加{label}…</option>
      {choices.map(a => <option value={a.id} key={a.id}>{name(a)}</option>)}
    </Select> : selected.length === 0 && <small>暂无可用{label}。请先添加账号并检查凭据。</small>}
  </div>;
}

function ModelFields({ target, status, busy, onChange }: {
  target: ProviderFallback; status?: ProviderStatus; busy: boolean; onChange: (next: ProviderFallback) => void;
}) {
  const list = useId();
  const candidates = connectionCandidates(status);
  const models = status?.models?.filter(m => !m.is_hidden) ?? [];
  const levels = models.find(m => m.id === target.model)?.thinking_levels ?? [];
  const model = { value: target.model, disabled: busy, onChange: (e: ChangeEvent<HTMLSelectElement | HTMLInputElement>) =>
    onChange({ ...target, model: e.target.value, thinking_level: "" }) };
  return <div className="routing-models">
    {status?.models?.length ? <label>备用模型
      <Select {...model}>
        <option value="">默认模型</option>
        {target.model && !models.some(m => m.id === target.model) && <option value={target.model} disabled>{target.model} 不可用</option>}
        {models.map(m => <option key={m.id} value={m.id}>{m.name || m.id}</option>)}
      </Select>
    </label> : <div>
      <Input label="备用模型" {...model} list={candidates.length ? list : undefined} maxLength={513} placeholder="留空使用默认模型" />
      {!!candidates.length && <datalist id={list}>{candidates.map(m => <option key={connectionModelRef(m)} value={connectionModelRef(m)} />)}</datalist>}
    </div>}
    {!modelAvailable(target, status) && <small>模型或推理等级已不可用，请重新选择。</small>}
    {(levels.length > 0 || target.thinking_level) && <label>推理等级
      <Select disabled={busy} value={target.thinking_level} onChange={e => onChange({ ...target, thinking_level: e.target.value })}>
        <option value="">默认等级</option>
        {target.thinking_level && !levels.includes(target.thinking_level) &&
          <option value={target.thinking_level} disabled>{target.thinking_level} 不可用</option>}
        {levels.map(level => <option key={level} value={level}>{level}</option>)}
      </Select>
    </label>}
  </div>;
}
