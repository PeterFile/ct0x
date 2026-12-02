import { useState } from "react";
import type { Decision, GrantInput, GrantScope, Policy, PolicyInput, PolicyTier, Scope, WorkspaceGrant } from "../../api/types";
import {
  channelPath, Check, Data, Facts, Field, Form, id, memberOptions, optional, PickList, query, Select,
  Submit, usePage, useRead, value, type PanelContext, type Write,
} from "./shared";

const tiers: [PolicyTier, string][] = [
  ["chat_only", "仅聊天"], ["read_only_collab", "只读协作"], ["authorized_write", "获准写入"],
];
const allowed = [
  ["enabled", "启用协作策略"],
  ["allow_preparation", "允许准备工作"],
  ["allow_auto_text", "允许自动文本协作"],
  ["allow_workspace_changes", "允许工作区变更"],
  ["allow_zero_member_preset", "空频道允许使用预设"],
  ["allow_zero_member_create", "空频道允许创建成员"],
] as const;
const limits = [
  ["max_admissions", "最大准入数"],
  ["max_invite_hops", "邀请层数上限"],
  ["max_members", "成员数上限"],
  ["discussion_budget", "讨论预算"],
] as const;

type ViewProps = { context: PanelContext; write: Write };

export function PolicySettings({ context, write }: ViewProps) {
  const scope = context.scope as Scope;
  const path = query(channelPath(scope) + "/policy", { thread_id: scope.thread_id });
  const policy = useRead<Policy>(context, path);
  const channelPolicy = useRead<Policy>(context, scope.thread_id ? channelPath(scope) + "/policy" : undefined);
  const decisions = usePage<Decision>(context, query("/api/v1/me/pending-decisions", {
    project_id: scope.project_id, channel_id: scope.channel_id, thread_id: scope.thread_id,
  }));
  const authorizations = decisions.data?.items.filter(item => item.kind === "authorization" && item.question.action === "authorize_work") ?? [];
  return <>
    <Data {...policy}>{policy.data && <>
      <Facts rows={[
        ["当前层级", tiers.find(([key]) => key === policy.data?.tier)?.[1]],
        ["生效范围", policy.data.thread_id ? "话题覆盖" : "频道"],
        ["策略版本", policy.data.revision],
        ["频道策略版本", channelPolicy.data?.revision],
      ]} />
      {channelPolicy.error && <p role="alert">{channelPolicy.error}</p>}
      <PolicyForm key={policy.data.id + ":" + policy.data.revision} policy={policy.data} context={context} path={path} write={write} />
    </>}</Data>
    <section aria-label="越级授权预览"><h3>越级授权预览</h3>
      <Data {...decisions}>
        {authorizations.length ? authorizations.map(item => <article key={item.id}>
          <h4>{item.question.requested_task?.title || item.question.text}</h4>
          <p>{item.question.facts || item.question.text}</p>
          <Facts rows={[
            ["策略版本", item.question.policy_revision], ["验收条件", item.question.requested_task?.acceptance],
          ]} />
          {item.question.options?.length ? <ul>{item.question.options.map((option, index) =>
            <li key={index}>{option.label}{option.effect && ` · ${option.effect}`}</li>)}</ul> : null}
        </article>) : <p>当前页没有待确认的越级授权。</p>}
        {decisions.controls}
      </Data>
    </section>
  </>;
}

function PolicyForm({ policy, context, path, write }: ViewProps & { policy: Policy; path: string }) {
  function save(data: FormData) {
    const body: PolicyInput = {
      tier: value(data, "tier") as PolicyTier,
      enabled: data.has("enabled"),
      allow_preparation: data.has("allow_preparation"),
      allow_auto_text: data.has("allow_auto_text"),
      allow_workspace_changes: data.has("allow_workspace_changes"),
      allow_zero_member_preset: data.has("allow_zero_member_preset"),
      allow_zero_member_create: data.has("allow_zero_member_create"),
      preferred_profile_id: optional(data, "preferred_profile_id"),
      default_provider_id: optional(data, "default_provider_id"),
      default_model: optional(data, "default_model"),
      coordinator_member_id: optional(data, "coordinator_member_id"),
      allowed_worker_ids: data.getAll("allowed_worker_ids").map(String),
      max_admissions: Number(value(data, "max_admissions")),
      max_invite_hops: Number(value(data, "max_invite_hops")),
      max_members: Number(value(data, "max_members")),
      discussion_budget: Number(value(data, "discussion_budget")),
    };
    return write.send<Policy>(path, "PUT", body, result => `已保存策略版本 ${result.revision}。`);
  }
  const members = memberOptions(context.members);
  const coordinator = policy.coordinator_member_id;
  const workerIds = policy.allowed_worker_ids ?? [];
  const listed = new Set(members.map(([key]) => key));
  const coordinatorOptions = coordinator && !listed.has(coordinator) ? [...members, [coordinator, coordinator] as const] : members;
  const workers = [...members, ...workerIds.filter(key => !listed.has(key)).map(key => [key, key] as const)];
  return <Form onSubmit={save}>
    <Select label="策略层级" name="tier" options={tiers} initial={policy.tier} />
    <div className="ops-actions">{allowed.map(([key, title]) => <Check key={key} name={key} label={title} initial={policy[key]} />)}</div>
    <details><summary>默认配置与容量</summary>
      <Field label="首选预设 ID" name="preferred_profile_id" initial={policy.preferred_profile_id} />
      <Field label="默认 Provider ID" name="default_provider_id" initial={policy.default_provider_id} />
      <Field label="默认模型" name="default_model" initial={policy.default_model} />
      <Select label="协调成员" name="coordinator_member_id" options={coordinatorOptions} initial={coordinator} placeholder="未指定" />
      <label>可选执行成员<select name="allowed_worker_ids" multiple defaultValue={workerIds}>
        {workers.map(([key, title]) => <option key={key} value={key}>{title}</option>)}
      </select></label>
      {limits.map(([key, title]) => <label key={key}>{title}<input name={key} type="number" min="0" required defaultValue={policy[key]} /></label>)}
    </details>
    <Submit label={context.scope?.thread_id ? "保存话题覆盖" : "保存频道策略"} busy={write.busy} />
  </Form>;
}

const access: [GrantScope, string][] = [["read_only", "只读"], ["read_write", "读写"]];

export function Grants({ context, write }: ViewProps) {
  const path = channelPath(context.scope as Scope) + "/workspace-grants";
  const page = usePage<WorkspaceGrant>(context, path);
  const [selected, setSelected] = useState<string>();
  const grant = page.data?.items.find(item => item.id === selected);
  const members = memberOptions(context.members);
  const grantMembers = grant && !members.some(([key]) => key === grant.member_id) ?
    [...members, [grant.member_id, grant.member_id] as const] : members;

  return <div className="ops-split">
    <section aria-label="已登记的目录">
      <Data {...page}>
        <PickList items={page.data?.items ?? []} selected={selected} onPick={item => setSelected(item.id)}
          render={item => `${item.root} · ${item.status === "revoked" ? "已撤销" : access.find(([key]) => key === item.scope)?.[1]}`}
          empty="当前频道没有目录授权。" />
        {page.controls}
      </Data>
      <button type="button" onClick={() => setSelected(undefined)}>新增目录授权</button>
    </section>
    <section aria-label={grant ? "目录授权详情" : "新增授权"}>
      {grant && <Facts rows={[
        ["成员", grantMembers.find(([key]) => key === grant.member_id)?.[1]],
        ["原路径", grant.root], ["解析路径", grant.resolved_root], ["物理资源", grant.resource_key],
        ["撤销时间", grant.revoked_at],
      ]} />}
      {grant?.status !== "revoked" && <Form key={JSON.stringify(grant ?? null)} onSubmit={async data => {
        const body: GrantInput = { member_id: value(data, "member_id"), root: value(data, "root"), scope: value(data, "scope") as GrantScope };
        if (!body.member_id) return;
        const result = await write.send<WorkspaceGrant>(grant ? `${path}/${id(grant.id)}` : path,
          grant ? "PATCH" : "POST", body, grant ? "授权已更新。" : "目录授权已添加。");
        if (result) setSelected(result.id);
      }}>
        <Select label="成员" name="member_id" options={grantMembers} initial={grant?.member_id ?? (grantMembers.length === 1 ? grantMembers[0][0] : undefined)} placeholder="选择成员" required />
        <Field label="目录路径" name="root" initial={grant?.root} required />
        <Select label="访问范围" name="scope" options={access} initial={grant?.scope} />
        {grantMembers.length === 0 && <p>请先添加频道成员。</p>}
        <Submit label={grant ? "保存目录授权" : "添加目录授权"} busy={write.busy || grantMembers.length === 0} />
      </Form>}
      {grant?.status === "active" && <details><summary>撤销授权</summary>
        <Form onSubmit={() => write.send(`${path}/${id(grant.id)}`, "DELETE", null, "目录授权已撤销。")}>
          <p>撤销后，该授权不可恢复。</p>
          <Submit label="确认撤销授权" busy={write.busy} />
        </Form>
      </details>}
    </section>
  </div>;
}
