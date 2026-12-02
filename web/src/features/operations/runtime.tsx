import { useState } from "react";
import type {
  AgentRun, Attempt, ProcessIdentity, ProviderStatus, ReconcileDetail, ReconcileHash, ReconcileInput,
  ReconcileResult, Scope, Session, UnknownAttempt, Usage,
} from "../../api/types";
import {
  channelPath, Check, Data, Facts, failure, Form, id, memberOptions, PickList, projectPath, scopedQuery,
  Select, Submit, usePage, useRead, value, type PanelContext, type Write,
} from "./shared";
import { runStates } from "./tasks";

type ViewProps = { context: PanelContext; write: Write };

const install = { missing: "未安装", installed: "已安装", incompatible: "不兼容" };
const account = { unknown: "未知", logged_in: "已登录", logged_out: "未登录", not_required: "无需登录" };
const connectivity = { unchecked: "未检测", available: "可用", unavailable: "不可用", limited: "受限" };
const capabilities = [
  ["resume", "继续会话"], ["append_input", "追加输入"], ["mcp", "MCP"],
  ["compact", "压缩"], ["usage", "用量"], ["sandbox", "沙箱"],
] as const;

export function Providers({ context, write }: ViewProps) {
  const statuses = useRead<ProviderStatus[]>(context, "/api/v1/providers");
  return <>
    <div className="ops-actions"><button type="button" disabled={write.busy} onClick={() =>
      void write.send("/api/v1/providers/reprobe", "POST", null, "已重新检测本机 Provider。")}>重新检测</button></div>
    <Data {...statuses}>
      {statuses.data?.length ? statuses.data.map(status => <article key={status.id}>
        <h3>{status.name}</h3>
        <Facts rows={[
          ["安装", install[status.install]], ["账户", account[status.account]], ["连通性", connectivity[status.connectivity]],
          ["能力", capabilities.map(([key, label]) => `${label}：${status.capabilities[key] ? "支持" : "未证实支持"}`).join(" · ")],
          ["可执行路径", status.path], ["版本", status.version], ["传输协议", status.transport],
          ["检测证据", status.evidence], ["检测时间", status.checked_at],
        ]} />
      </article>) : <p>没有 Provider 检测记录。</p>}
    </Data>
  </>;
}

const compactionStates = { idle: "未请求", requested: "已请求，等待回执", completed: "已完成", failed: "失败", replaced: "已建立替代会话" };

export function Sessions({ context, write }: ViewProps) {
  const path = channelPath(context.scope as Scope) + "/sessions";
  const sessions = usePage<Session>(context, path);
  const members = new Map(context.members.map(member => [member.id, member.name]));
  return <Data {...sessions}>
    {sessions.data?.items.length ? sessions.data.items.map(session => <article key={session.id}>
      <h3>{members.get(session.member_id) || session.member_id} · {session.provider_id}</h3>
      <Facts rows={[
        ["会话 ID", session.id], ["话题", session.thread_id], ["原生会话 ID", session.native_session_id],
        ["延续自", session.resumed_from_session_id], ["上下文版本", session.context_revision],
        ["已交付到消息序号", session.delivered_through_sequence],
        ["压缩状态", session.compaction_state === "requested" && session.compaction_error ? "终态未知" : compactionStates[session.compaction_state]], ["压缩覆盖消息", session.compacted_through_message_id],
        ["压缩覆盖序号", session.compacted_through_sequence], ["请求时间", session.compaction_requested_at],
        [session.compaction_state === "replaced" ? "替代时间" : "完成时间", session.compaction_completed_at], ["错误", session.compaction_error],
      ]} />
      {session.compaction_state === "requested" && session.compaction_error && <div className="ops-actions">
        <button type="button" disabled={write.busy} onClick={() => void write.send<Session>(
          path + "/" + id(session.id) + "/recover-compaction", "POST", null,
          "已建立替代会话。可在原话题继续，原记录与覆盖锚点已保留。",
        )}>建立替代会话并继续</button>
      </div>}
      {session.compaction_state !== "requested" && session.compaction_state !== "replaced" && <div className="ops-actions">
        <button type="button" disabled={write.busy} onClick={() => void write.send<Session>(
          path + "/" + id(session.id) + "/compact", "POST", null,
          result => `会话压缩状态：${compactionStates[result.compaction_state]}。`,
        )}>请求压缩会话</button>
      </div>}
    </article>) : <p>当前频道没有会话。</p>}
    {sessions.controls}
  </Data>;
}

const operationStates = {
  pending: "等待处理", unchanged: "未变更", done: "已完成",
  unknown: "结果未知", applied_sync_error: "已应用，同步失败",
};

export function Runs({ context, write }: ViewProps) {
  const path = "/api/v1/me/agent-runs";
  const [selected, setSelected] = useState<string>();
  const [member, setMember] = useState("");
  const endpoint = scopedQuery(path, context.scope);
  const runs = usePage<AgentRun>(context, member ? endpoint + (endpoint.includes("?") ? "&" : "?") + "member_id=" + id(member) : endpoint);
  const detail = useRead<AgentRun>(context, selected ? path + "/" + id(selected) : undefined);
  const members = new Map(context.members.map(item => [item.id, item.name]));
  return <div className="ops-split">
    <section aria-label="运行列表">
      {context.members.length > 0 && <Form onSubmit={data => { setMember(value(data, "member_id")); setSelected(undefined); }}>
        <Select label="按成员筛选" name="member_id" options={memberOptions(context.members)} placeholder="全部成员" />
        <Submit label="筛选运行" busy={false} />
      </Form>}
      <Data {...runs}>
        <PickList items={runs.data?.items ?? []} selected={selected} onPick={item => setSelected(item.id)}
          render={item => `${members.get(item.member_id) || item.member_id} · ${runStates[item.state]} · ${item.created_at}`}
          empty="没有运行记录。" />
        {runs.controls}
      </Data>
    </section>
    <section aria-label="运行详情">
      {selected ? <Data {...detail}>{detail.data && <RunDetails key={detail.data.id} run={detail.data} write={write} />}</Data> :
        <p>选择一条运行记录查看回执。</p>}
    </section>
  </div>;
}

function RunDetails({ run, write }: { run: AgentRun; write: Write }) {
  const cancelPath = projectPath(run) + "/attempts/" + id(run.attempt?.id ?? run.id) + "/cancel";
  return <>
    <Facts rows={[
      ["运行 ID", run.id], ["项目", run.project_id], ["频道", run.channel_id], ["话题", run.thread_id],
      ["状态", runStates[run.state]], ["会话", run.session_id], ["任务执行", run.attempt?.id],
      ["信任边界", run.trust === "trusted_local" ? "受信本地执行" : "Provider 沙箱"],
      ["开始时间", run.created_at], ["取消请求时间", run.cancel_requested_at],
      ["回执状态", run.receipt && runStates[run.receipt.state]], ["终态回执时间", run.receipt?.finished_at],
      ["说明", run.receipt?.reason ?? run.reason],
    ]} />
    {(run.state === "running" || run.state === "starting") && <details><summary>取消运行</summary>
      <Form onSubmit={() => write.send<Attempt>(cancelPath, "POST", null, "取消请求已提交，等待执行终态回执。")}>
        <Submit label="确认请求取消" busy={write.busy} />
      </Form>
    </details>}
    {run.state === "unknown" && <ReconcileControls key={run.attempt?.id ?? run.id}
      attempt={run.attempt ? { ...run.attempt, process: run.process } : run} write={write} />}
    {run.trigger && <article><h3>触发消息</h3><p>{run.trigger.content}</p></article>}
    {run.reply && <article><h3>已发送答复</h3><p>{run.reply.content}</p></article>}
    {run.receipt?.text && <article><h3>执行回执输出</h3><pre>{run.receipt.text}</pre></article>}
    {run.public_explanation && <article><h3>可公开说明</h3><p>{run.public_explanation}</p></article>}
    <article><h3>用量</h3>
      {run.receipt?.usage ? <UsageFacts usage={run.receipt.usage} /> : <p>回执未提供累计用量。</p>}
      <h4>首次调用</h4>
      {run.receipt?.first_call_usage ? <UsageFacts usage={run.receipt.first_call_usage} /> : <p>回执未提供首次调用用量。</p>}
    </article>
    <details><summary>本轮技能快照</summary><section>
      {run.skills?.length ? run.skills.map(skill => <article key={skill.id}><h4>{skill.name}</h4>
        <p>{skill.description}</p><Facts rows={[
          ["快照 ID", skill.id], ["SHA-256", skill.content_sha256], ["来源", skill.source_uri],
        ]} />
      </article>) : <p>没有已记录的技能快照。</p>}
    </section></details>
    <details><summary>工作区操作证据</summary><section>
      {run.reads?.map(read => <article key={read.id}><h4>{read.path}</h4>
        <Facts rows={[["类型", "读取"], ["SHA-256", read.sha256], ["字节数", read.size], ["回执时间", read.created_at]]} />
      </article>)}
      {run.operations?.map(operation => <article key={operation.id}><h4>{operation.path}</h4>
        <Facts rows={[
          ["操作 ID", operation.id], ["类型", operation.kind], ["状态", operationStates[operation.outcome]],
          ["预期哈希", operation.expected_hash], ["预像哈希", operation.preimage_hash], ["结果哈希", operation.after_hash],
          ["观测哈希", operation.observed_hash], ["错误码", operation.error_code], ["回执时间", operation.finished_at],
        ]} />
      </article>)}
      {!run.operations?.length && !run.reads?.length && <p>没有已记录的工作区操作。</p>}
    </section></details>
  </>;
}

function UsageFacts({ usage }: { usage: Usage }) {
  return <Facts rows={[
    ["输入 Token", usage.input_tokens], ["缓存读取 Token", usage.cache_read_tokens], ["输出 Token", usage.output_tokens],
    ["缓存命中率", usage.input_tokens > 0 ? new Intl.NumberFormat("zh-CN", { style: "percent", maximumFractionDigits: 1 })
      .format(usage.cache_read_tokens / usage.input_tokens) : "无输入 Token"],
  ]} />;
}

export function Reconcile({ context, write }: ViewProps) {
  const attempts = usePage<UnknownAttempt>(context, scopedQuery("/api/v1/me/unknown-attempts", context.scope));
  return <Data {...attempts}>
    {attempts.data?.items.length ? attempts.data.items.map(attempt => <article key={attempt.id}>
      <h3>执行 {attempt.id}</h3>
      <Facts rows={[
        ["项目", attempt.project_id], ["频道", attempt.channel_id], ["任务", attempt.task_id],
        ["状态", runStates[attempt.state]], ["更新时间", attempt.updated_at],
      ]} />
      <ReconcileControls attempt={attempt} write={write} />
    </article>) : <p>没有待对账的执行。</p>}
    {attempts.controls}
  </Data>;
}

type WriteEvidence = { process: ProcessIdentity; writes: ReconcileDetail[]; version: number };

function processKey(process: ProcessIdentity) {
  return JSON.stringify([process.pid, process.pgid, process.started_at, process.boot_id]);
}

function ReconcileControls({ attempt, write }: { attempt: Pick<UnknownAttempt, "id" | "project_id" | "process" | "state">; write: Write }) {
  const [evidence, setEvidence] = useState<WriteEvidence>();
  const [completed, setCompleted] = useState<ReconcileResult>();
  const current = evidence && attempt.process && processKey(evidence.process) === processKey(attempt.process) ? evidence : undefined;
  const path = projectPath(attempt) + "/attempts/" + id(attempt.id) + "/reconcile";

  async function reconcile(body: ReconcileInput) {
    const result = await write.send<ReconcileResult>(path, "POST", body,
      receipt => `对账回执：${runStates[receipt.attempt.state]}，审计 ID ${receipt.audit_id}。`, error => {
        const { status, problem } = failure(error);
        if (status === 428) {
          const writes = problem?.writes;
          setEvidence(previous => writes?.length ? { process: body.process, writes, version: (previous?.version ?? 0) + 1 } : undefined);
        }
        if (status === 412) setEvidence(undefined);
      });
    if (result) { setEvidence(undefined); setCompleted(result); }
  }

  if (completed) return <Facts rows={[["对账状态", runStates[completed.attempt.state]], ["审计 ID", completed.audit_id]]} />;
  if (attempt.state !== "unknown" || !attempt.process) return null;
  if (attempt.process.pid <= 1 || attempt.process.pid !== attempt.process.pgid || !attempt.process.started_at || !attempt.process.boot_id) {
    return <p>缺少可核验的进程身份，已有执行锁会保留。</p>;
  }

  return <details><summary>崩溃对账</summary><section>
    <Facts rows={[
      ["进程 PID", attempt.process.pid], ["进程组 PGID", attempt.process.pgid],
      ["进程启动时间", attempt.process.started_at], ["启动标识", attempt.process.boot_id],
    ]} />
    {current ? <Form key={current.version} onSubmit={data => {
      const confirmations: ReconcileHash[] = current.writes.map(({ path: _path, ...evidence }) => evidence);
      if (!confirmations.every(item => data.has(item.operation_id))) return;
      return reconcile({ process: current.process, mode: "secondary_write_hash_confirmed", confirmations });
    }}>
      <h4>二级对账 · 逐项核对未决写入</h4>
      {current.writes.map(item => <article key={item.operation_id}>
        <h4>{item.path}</h4>
        <Facts rows={[
          ["操作 ID", item.operation_id], ["写入前", item.preimage_exists ? "文件存在" : "文件不存在"],
          ["写入前 SHA-256", item.preimage_hash], ["磁盘观测", item.observed_exists ? "文件存在" : "文件不存在"],
          ["磁盘 SHA-256", item.observed_hash],
        ]} />
        <Check name={item.operation_id} label={`已核对 ${item.path} 的存在状态及哈希`} required />
      </article>)}
      <Submit label="确认二级对账" busy={write.busy} />
      <button type="button" disabled={write.busy} onClick={() => setEvidence(undefined)}>返回一级对账</button>
    </Form> : <Form onSubmit={() => reconcile({ process: attempt.process, mode: "one_click_no_write_ops" })}>
      <Submit label="一级对账 · 核验进程" busy={write.busy} />
    </Form>}
  </section></details>;
}
