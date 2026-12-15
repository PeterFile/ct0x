import { useState } from "react";
import { Icon } from "../../Icon";
import type { Decision, GrantScope, Policy, PolicyInput, PolicyTier, Scope, WorkspaceGrant } from "../../api/types";
import { useCatalog } from "../../api/queries";
import { DecisionCard } from "../inbox/Inbox";
import {
  channelPath, Data, Facts, Form, id, memberOptions, PickList, query, RecordView, Select,
  Submit, usePage, useRead, type PanelContext, type Write,
} from "./shared";

const tiers: [PolicyTier, string][] = [
  ["chat_only", "仅聊天"], ["read_only_collab", "只读协作"], ["authorized_write", "获准写入"],
];
type ViewProps = { context: PanelContext; write: Write };

export function PolicySettings({ context, write }: ViewProps) {
  const [receipt, setReceipt] = useState<Decision>();
  const [decisionRevision, refreshDecisions] = useState(0);
  const scope = context.scope as Scope;
  const base = channelPath(scope);
  const path = base + "/policy";
  const grants = useCatalog<WorkspaceGrant>(base + "/workspace-grants", context.revision, context.request);
  const policy = useRead<Policy>(context, path);
  const decisions = usePage<Decision>({ ...context, revision: context.revision + decisionRevision }, query("/api/v1/me/pending-decisions", {
    project_id: scope.project_id, channel_id: scope.channel_id,
  }));
  const authorizations = decisions.data?.items.filter(item => item.status === "open" && item.kind === "authorization" &&
    item.question.action === "authorize_work" && item.id !== receipt?.id) ?? [];
  const preview = context.previewDecision;
  if (preview && preview.id !== receipt?.id && !authorizations.some(item => item.id === preview.id)) {
    authorizations.unshift(preview);
  }
  authorizations.sort((a, b) => Number(b.id === context.focusedDecision) - Number(a.id === context.focusedDecision));
  if (receipt) authorizations.unshift(receipt);
  return <>
    <section aria-label="越级授权预览" className={authorizations.length ? undefined : "ops-inactive-preview"}>
      <h3>越级授权预览</h3>
      <Data data={decisions.data ?? (authorizations.length ? authorizations : undefined)} error={decisions.error}>
        {authorizations.length ? authorizations.map(item => <DecisionCard key={`${item.id}:${item.version}`}
          decision={item} members={context.members} focused={item.id === context.focusedDecision} request={context.request}
          onAnswer={result => {
            if (result) setReceipt(result);
            refreshDecisions(previous => previous + 1);
            context.onDecisionChange?.();
          }} />) : <p>当前页没有待确认的越级授权。</p>}
        {decisions.controls}
      </Data>
    </section>
    {grants.data && <WorkspaceAccess grants={grants.data} context={context} write={write} />}
    <Data {...policy}>{policy.data && <>
      <div className="ops-policy-summary">
        <small>协作授权限定平台可安排的任务和工作目录。各 CLI 的原生工具按本机配置读写文件、执行命令。独立工作副本不提供操作系统级隔离。</small>
        <Facts rows={[
          ["当前层级", tiers.find(([key]) => key === policy.data?.tier)?.[1]],
          ["生效范围", "频道"],
          ["策略版本", policy.data.revision],
        ]} />
      </div>
      <PolicyForm key={path + ":" + policy.data.revision} policy={policy.data}
        grants={grants.data} grantsError={grants.error} context={context} path={path} write={write} />
    </>}</Data>
  </>;
}

function PolicyForm({ policy, context, path, write, grants, grantsError }: ViewProps & {
  policy: Policy; path: string;
  grants?: WorkspaceGrant[]; grantsError?: string;
}) {
  const [investigation, setInvestigation] = useState<{ configured: boolean; memberId: string; grantIds?: string[]; keywords?: string }>(() => ({
    configured: !!policy.investigation,
    memberId: policy.investigation?.member_id ?? "",
    grantIds: policy.investigation?.read_grant_ids,
  }));
  const investigationMembers = memberOptions(context.members.filter(member =>
    member.project_id === context.scope?.project_id && member.channel_id === context.scope?.channel_id &&
    !member.task_id));
  const hasInvestigator = investigationMembers.some(([key]) => key === investigation.memberId);
  const readableGrants = grants?.filter(grant => grant.member_id === investigation.memberId && grant.status === "active") ?? [];
  const readableIds = new Set(readableGrants.map(grant => grant.id));
  const staleGrants = investigation.grantIds?.some(key => !readableIds.has(key));

  function save() {
    const body: PolicyInput = {
      tier: policy.tier,
      enabled: policy.enabled,
      allow_preparation: policy.allow_preparation,
      allow_auto_text: policy.allow_auto_text,
      allow_workspace_changes: policy.allow_workspace_changes,
      allow_zero_member_preset: policy.allow_zero_member_preset,
      allow_zero_member_create: policy.allow_zero_member_create,
      preferred_profile_id: policy.preferred_profile_id,
      default_provider_id: policy.default_provider_id,
      default_model: policy.default_model,
      allowed_worker_ids: policy.allowed_worker_ids,
      max_admissions: policy.max_admissions,
      max_invite_hops: policy.max_invite_hops,
      max_members: policy.max_members,
      discussion_budget: policy.discussion_budget,
      investigation: investigation.configured ? {
        keywords: investigation.keywords?.split("\n").map(keyword => keyword.trim()).filter(Boolean) ?? policy.investigation?.keywords ?? [],
        member_id: investigation.memberId,
        read_grant_ids: investigation.grantIds,
      } : undefined,
    };
    return write.send<Policy>(path, "PUT", body, result => `已保存策略版本 ${result.revision}。`);
  }
  return <Form onSubmit={save}>
    <label className="ops-check"><input type="checkbox" checked={investigation.configured} onChange={event => {
      const configured = event.currentTarget.checked;
      setInvestigation(previous => ({ ...previous, configured }));
    }} />配置只读调查规则</label>
    {investigation.configured && <>
      <label>调查条件（每行一个）<textarea required value={investigation.keywords ?? policy.investigation?.keywords.join("\n") ?? ""}
        onChange={event => {
          const keywords = event.currentTarget.value;
          setInvestigation(previous => ({ ...previous, keywords }));
        }} /></label>
      <Select label="调查成员" name="investigation_member" options={investigationMembers} selected={investigation.memberId}
        placeholder="选择调查成员" required={!investigation.memberId}
        onChange={memberId => setInvestigation(previous => ({ ...previous, memberId, grantIds: undefined }))} />
      {investigation.memberId && !hasInvestigator && <p role="alert">已选的调查成员不可用，请重新选择。</p>}
      {grants && staleGrants && <div className="ops-actions">
        <p role="alert">调查所需的工作区访问已失效。</p>
        <button type="button" onClick={() => setInvestigation(previous => ({
          ...previous, grantIds: previous.grantIds?.filter(key => readableIds.has(key)),
        }))}>移除失效授权</button>
      </div>}
    </>}
    {grantsError && <p role="alert">{grantsError}</p>}
    <Submit label="保存频道策略" busy={write.busy} />
  </Form>;
}

const access: [GrantScope, string][] = [["read_only", "只读"], ["read_write", "读写"]];

function WorkspaceAccess({ context, write, grants }: ViewProps & { grants: WorkspaceGrant[] }) {
  const [selected, setSelected] = useState<string | null>();
  const active = grants.filter(grant => grant.status === "active");
  const grant = active.find(item => item.id === selected);
  if (!active.length) return null;
  return <details>
    <summary><Icon name="folder" size={18} />工作区访问</summary>
    <RecordView listLabel="生效中的访问权限" detailLabel="撤销访问" selected={grant?.id} onSelect={setSelected}
      list={<PickList items={active} selected={grant?.id} onPick={item => setSelected(item.id)} icon="folder" empty="暂无工作区访问权限"
        render={item => <>
          {context.members.find(member => member.id === item.member_id)?.name ?? "已退出成员"} · {access.find(([key]) => key === item.scope)?.[1]}
          <small>{item.root} · {item.task_only ? "仅限已确认的任务" : "既有授权"}</small>
        </>} />}>
      {grant && <Form onSubmit={() => write.send(channelPath(context.scope as Scope) + "/workspace-grants/" + id(grant.id),
        "DELETE", null, "工作区访问已撤销。")}>
        <p>撤销后，使用该权限的任务将无法继续访问项目。未决写入仍需对账。</p>
        <Submit label="确认撤销访问" busy={write.busy} tone="danger" />
      </Form>}
    </RecordView>
  </details>;
}
