import { t } from "../../i18n/accounts";
import { useId, type ChangeEvent, type Dispatch, type ReactNode, type SetStateAction } from "react";
import { connectionCandidates, connectionModelRef, inheritedModel } from "../ConnectionModelSelect";
import { accountSpec, providerName, type ProviderAccount } from "../../api/accounts";
import { routingPath, type MemberRouting, type ProviderFallback, type RoutingPolicy, type RoutingReport } from "../../api/routing";
import type { QuotaReport } from "../../api/quotas";
import type { ProviderStatus } from "../../api/types";
import { Icon } from "../../Icon";
import { AlertBanner } from "../../ui/Alert";
import { Button } from "../../ui/Button";
import { DropdownMenu } from "../../ui/DropdownMenu";
import { EmptyState } from "../../ui/EmptyState";
import { Input } from "../../ui/Input";
import { Data } from "../../ui/ReadState";
import { TimeHint } from "../../ui/RecordDisplay";
import { Select, type SelectGroup, type SelectOption } from "../../ui/Select";
import { Switch } from "../../ui/Switch";
import { ProviderIcon } from "../operations/ProviderIcon";
import { useRead, type PanelContext, type Write } from "../operations/shared";
import { usePendingSetting } from "./usePendingSetting";
import "./routing.css";

export function subscriptionAccounts(providers: ProviderStatus[], accounts: ProviderAccount[], report?: QuotaReport) {
  const eligible = new Map<string, Set<string>>();
  for (const provider of providers) {
    if (provider.install !== "installed" || !provider.capabilities.subscription_models || !accountSpec(provider)) continue;
    const ids = new Set<string>();
    for (const account of accounts) {
      if (account.provider_id !== provider.id || account.paused || !account.auth_present) continue;
      const quota = report?.items?.find(item => item.provider_id === provider.id && item.account_id === account.id &&
        item.auth_revision === account.auth_revision);
      if (!quota || quota.status !== "ok" || quota.stale || quota.paused || quota.ordinary_usage_allowed === false) continue;
      const windows = quota.windows?.filter(w => w.key === "five_hour" || w.key === "seven_day");
      if (windows?.length && windows.every(w => w.used_percent >= 0 && w.used_percent < 100 &&
          (!w.resets_at || Date.parse(w.resets_at) > Date.now()))) ids.add(account.id);
    }
    if (ids.size > 1) eligible.set(provider.id, ids);
  }
  return eligible;
}

type RoutingProps = {
  context: PanelContext;
  write: Write;
  accounts: ProviderAccount[];
  providers: ProviderStatus[];
  owner?: string;
  subscriptions?: Map<string, Set<string>>;
  draft?: RoutingPolicy;
  onSelectOwner?: (owner: string) => void;
  onDraftChange: Dispatch<SetStateAction<RoutingPolicy | undefined>>;
};

function input(member: MemberRouting): RoutingPolicy {
  const { member_id, revision, auto_account, auto_provider, accounts, providers } = member;
  return {
    member_id, revision, auto_account, auto_provider, accounts,
    providers: providers.map(({ provider_id, account_id, model, thinking_level }) =>
      ({ provider_id, account_id, model: model ?? "", thinking_level: thinking_level ?? "" })),
  };
}

function fallbackModel(target: ProviderFallback, status?: ProviderStatus) {
  const id = target.model || inheritedModel(status);
  return status?.models?.find(m => m.id === id && !m.is_hidden);
}

function modelAvailable(target: ProviderFallback, status?: ProviderStatus) {
  const model = fallbackModel(target, status);
  if (target.thinking_level && !model?.thinking_levels?.includes(target.thinking_level)) return false;
  return !target.model || !status?.models?.length || !!model;
}

export function RoutingSettings({ context, write, accounts, providers, owner, subscriptions, draft, onSelectOwner, onDraftChange }: RoutingProps) {
  const result = useRead<RoutingReport>(context, routingPath);
  const members = (result.data?.items ?? []).filter(item => !subscriptions || subscriptions.has(item.provider_id));
  const member = owner ? members.find(m => m.member_id === owner) : members[0];
  const policy = member && (draft?.member_id === member.member_id ? draft : input(member));
  const source = providers.find(p => p.id === member?.provider_id);
  const pending = usePendingSetting(item => item.path === routingPath && item.method === "PUT" &&
    !!member && (item.body as Partial<RoutingPolicy>)?.member_id === member.member_id);
  const busy = pending || write.busy || result.loading;
  const dirty = !!draft && !!member && draft.member_id === member.member_id;
  const ready = accounts.filter(a => !a.paused && a.auth_present && a.id !== member?.account_id &&
    accountSpec(providers.find(p => p.id === a.provider_id)));
  const primary = member?.account_id ? accounts.find(a => a.id === member.account_id)?.label ?? t("账号不可用") : t("本机配置");
  const same = ready.filter(a => a.provider_id === member?.provider_id &&
    (!subscriptions || subscriptions.get(a.provider_id)?.has(a.id)));
  const exception = subscriptions && member && (member.auto_provider ||
    member.accounts.some(id => !subscriptions.get(member.provider_id)?.has(id)));
  const other = ready.filter(a => a.provider_id !== member?.provider_id &&
    providers.some(p => p.id === a.provider_id && p.install === "installed"));
  const stale = policy && policy.revision !== member?.revision;
  const accountMissing = policy?.auto_account && (!policy.accounts.length || policy.accounts.some(id => !same.some(a => a.id === id)));
  const providerMissing = policy?.auto_provider && (!policy.providers.length || policy.providers.some(target =>
    !other.some(a => a.id === target.account_id && a.provider_id === target.provider_id) ||
    !modelAvailable(target, providers.find(p => p.id === target.provider_id))));
  const invalid = accountMissing || providerMissing;

  const groupedMembers = new Map<string, MemberRouting[]>();
  for (const item of members) {
    const groupKey = item.project || t("工作区");
    const list = groupedMembers.get(groupKey) ?? [];
    list.push(item);
    groupedMembers.set(groupKey, list);
  }
  const memberOptions: (SelectOption | SelectGroup)[] = [
    ...(!member ? [{ value: "", label: t("请选择其他成员"), disabled: true }] : []),
    ...Array.from(groupedMembers, ([project, items]): SelectGroup => ({
      label: project,
      options: items.map(m => ({
        value: m.member_id,
        label: m.channel ? `${m.name} #${m.channel}` : m.name,
        description: m.auto_account || m.auto_provider ? t("已开启") : undefined,
      })),
    })),
  ];

  function edit(patch: Partial<RoutingPolicy>) {
    if (!policy) return;
    if (!owner) onSelectOwner?.(policy.member_id);
    onDraftChange({ ...policy, ...patch });
  }

  async function save() {
    if (!policy || stale || invalid || busy || !dirty || exception) return;
    const body = { ...policy, accounts: policy.auto_account ? policy.accounts : [], providers: policy.auto_provider ? policy.providers : [] };
    if (await write.send<RoutingReport>(routingPath, "PUT", body, t("已保存自动切换设置，下次执行时生效。"))) {
      onDraftChange(current => current === policy ? undefined : current);
    }
  }

  return <section aria-label={t("成员自动切换")} className="routing-settings">
    <p className="routing-intro">{subscriptions ? t("只在所选成员额度耗尽时，使用同一服务的指定订阅账号。") : t("额度耗尽时，先试同一服务商的备用账号，再试备用服务商。")}</p>
    <Data {...result} label={t("切换设置")} skeleton="detail">
      {!onSelectOwner ? member && <strong>{member.name}</strong> : members.length > 0 ? <label>{t("成员")}
        <Select aria-label={t("成员")} value={member?.member_id ?? ""} disabled={busy || dirty}
          options={memberOptions} onChange={e => onSelectOwner(e.target.value)} />
      </label> : <EmptyState compact announce={false} variant="no-results" title={t("暂无可设置的本机成员。")} />}
      {!member && owner && <AlertBanner size="sm" variant="warning" title={t("成员不可用或你无权修改此成员。")} />}
      {pending && <p role="status">{t("正在确认是否保存。可在收件箱查看原操作。")}</p>}
      {exception && <AlertBanner size="sm" variant="warning" title={t("此成员有其他备用账号或服务。已有设置保持不变，请在成员配置中修改。")} />}
      {member && policy && !exception && <div className="account-editor">
        <dl className="routing-summary">
          <div className="routing-summary-row">
            <dt>{t("首选")}</dt>
            <dd className="routing-primary">
              <ProviderIcon identity={`agent:${member.provider_id}`} fallback="providers" />
              <strong>{providerName(providers, member.provider_id)}</strong>
              <span>{primary}</span>
              <span className="routing-model">{member.model || t("默认模型")}</span>
            </dd>
          </div>
          {member.last_switch && <div className="routing-summary-row">
            <dt>{t("最近切换")}</dt>
            <dd className="routing-history">
              <span>{member.last_switch}</span>
              {member.switched_at && <TimeHint at={member.switched_at} short />}
            </dd>
          </div>}
        </dl>
        {(accountSpec(source) || policy.auto_account) && <Switch label={t("自动切换备用账号")} checked={policy.auto_account}
          disabled={busy} onCheckedChange={auto_account => edit({ auto_account })} />}
        {policy.auto_account && <Order label={t("备用账号")} selected={policy.accounts} available={same}
          busy={busy} onChange={ids => edit({ accounts: ids })} />}
        {!subscriptions && <Switch label={t("自动切换备用服务商")} checked={policy.auto_provider}
          disabled={busy} onCheckedChange={auto_provider => edit({ auto_provider })} />}
        {policy.auto_provider && <>
          <small>{t("切换后会把任务上下文发送给所选服务商，可能产生费用。请只添加信任的账号。")}</small>
          <Order label={t("备用服务商")} selected={policy.providers.map(p => p.account_id)} available={other} providers={providers} busy={busy}
            onChange={ids => edit({ providers: ids.map(id => policy.providers.find(p => p.account_id === id) ??
              { provider_id: other.find(a => a.id === id)!.provider_id, account_id: id, model: "", thinking_level: "" }) })}>
            {i => <ModelFields target={policy.providers[i]} busy={busy}
              status={providers.find(p => p.id === policy.providers[i].provider_id)}
              onChange={next => edit({ providers: policy.providers.map((p, n) => n === i ? next : p) })} />}
          </Order>
        </>}
        {stale && <AlertBanner size="sm" variant="warning" title={t("设置已更新，请取消本次修改后重新选择。")} />}
        {dirty && ((!policy.auto_account && member.accounts.length > 0) || (!policy.auto_provider && member.providers.length > 0)) &&
          <small>{t("保存后会清空已关闭选项的备用顺序。")}</small>}
        <div className="button-row">
          <Button type="button" variant="primary" size="sm" onClick={save} disabled={busy || !dirty || stale || invalid}>{t("保存切换设置")}</Button>
          {dirty && <Button type="button" variant="secondary" size="sm" disabled={write.busy} onClick={() => onDraftChange(undefined)}>{t("取消")}</Button>}
        </div>
      </div>}
    </Data>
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
      const title = account ? name(account) : t("账号不可用，请移除");
      return <div key={id}>
        <div className="account-heading">
          <span className="routing-order-item">
            {account && providers && <ProviderIcon identity={`agent:${account.provider_id}`} fallback="providers" />}
            <span>{title}</span>
          </span>
          <div className="button-row">
            {(["上移", "下移", "移除"] as const).map((action, n) =>
              <Button type="button" variant="icon" aria-label={t(`${action}{0}`, title)} data-tip={t(action)} key={action}
                disabled={busy || n === 0 && i === 0 || n === 1 && i + 1 === selected.length}
                onClick={() => n === 2 ? onChange(selected.filter(a => a !== id)) : move(i, n === 0 ? -1 : 1)}>
                <Icon name={n === 2 ? "close" : n === 0 ? "up" : "down"} size={14} />
              </Button>)}
          </div>
        </div>
        {account && children?.(i)}
      </div>;
    })}
    {choices.length > 0 && selected.length < 16 ? <DropdownMenu
      portal={false} menuLabel={t("添加{0}", label)}
      align="start"
      disabled={busy}
      trigger={<Button type="button" variant="secondary" size="sm" disabled={busy}>
        <Icon name="plus" size={14} />{t("添加{0}", label)}
      </Button>}
      groups={[{
        items: choices.map(a => ({
          id: a.id,
          label: name(a),
          icon: providers ? <ProviderIcon identity={`agent:${a.provider_id}`} fallback="providers" /> : undefined,
          onSelect: () => onChange([...selected, a.id]),
        })),
      }]}
    /> : selected.length === 0 && <small>{t("暂无可用{0}。请先添加账号并确认登录。", label)}</small>}
  </div>;
}

function ModelFields({ target, status, busy, onChange }: {
  target: ProviderFallback; status?: ProviderStatus; busy: boolean; onChange: (next: ProviderFallback) => void;
}) {
  const list = useId();
  const candidates = connectionCandidates(status);
  const models = status?.models?.filter(m => !m.is_hidden) ?? [];
  const levels = fallbackModel(target, status)?.thinking_levels ?? [];
  const model = { value: target.model, disabled: busy, onChange: (e: ChangeEvent<HTMLSelectElement | HTMLInputElement>) =>
    onChange({ ...target, model: e.target.value, thinking_level: "" }) };
  return <div className="routing-models">
    {status?.models?.length ? <label>{t("备用模型")}
      <Select {...model}>
        <option value="">{t("默认模型")}</option>
        {target.model && !models.some(m => m.id === target.model) && <option value={target.model} disabled>{t("{0} 不可用", target.model)}</option>}
        {models.map(m => <option key={m.id} value={m.id}>{m.name || m.id}</option>)}
      </Select>
    </label> : <div>
      <Input label={t("备用模型")} {...model} list={candidates.length ? list : undefined} maxLength={513} placeholder={t("留空使用默认模型")} />
      {!!candidates.length && <datalist id={list}>{candidates.map(m => <option key={connectionModelRef(m)} value={connectionModelRef(m)} />)}</datalist>}
    </div>}
    {!modelAvailable(target, status) && <small>{t("模型或推理等级已不可用，请重新选择。")}</small>}
    {(levels.length > 0 || target.thinking_level) && <label>{t("推理等级")}
      <Select disabled={busy} value={target.thinking_level} onChange={e => onChange({ ...target, thinking_level: e.target.value })}>
        <option value="">{t("默认等级")}</option>
        {target.thinking_level && !levels.includes(target.thinking_level) &&
          <option value={target.thinking_level} disabled>{t("{0} 不可用", target.thinking_level)}</option>}
        {levels.map(level => <option key={level} value={level}>{level}</option>)}
      </Select>
    </label>}
  </div>;
}
