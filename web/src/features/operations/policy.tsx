import { useState } from "react";
import { Icon } from "../../Icon";
import type { Decision, GrantScope, Policy, PolicyTier, Scope, WorkspaceGrant } from "../../api/types";
import { useCatalog } from "../../api/queries";
import { DecisionCard } from "../inbox/Inbox";
import {
  channelPath, Data, Facts, Form, id, PickList, query, RecordView,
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
      {grants.error && <p role="alert">{grants.error}</p>}
    </>}</Data>
  </>;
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
