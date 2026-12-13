import { lazy, Suspense, useState, type ReactNode } from "react";
import { PiModelSelect, piModelRef } from "../PiModelSelect";
import { Avatar } from "../../Avatar";
import { Icon } from "../../Icon";
import type {
  AgentRun, Attempt, NativeReconcileReview, ProcessIdentity, ProviderInstallations, ProviderStatus, ReconcileDetail, ReconcileHash, ReconcileInput, WorkspacePathState,
  ReconcileResult, RunActivity, Scope, Session, UnknownAttempt, Usage,
} from "../../api/types";
import {
  channelPath, Check, Data, Facts, failure, Field, Form, id, PickList, projectPath, query, RecordView, scopedQuery,
  Submit, TechnicalFacts, usePage, useRead, value, type PanelContext, type Write,
} from "./shared";
import { verificationStates, versionNames } from "./task-collaboration";
import { runStates } from "./tasks";
import { publicTool } from "../../api/liveActivity";
import { verificationLabel } from "../chat/SubmissionReceipts";

type ViewProps = { context: PanelContext; write: Write };

const install = { unchecked: "待检测", missing: "未找到", installed: "已安装", incompatible: "不兼容" };
const account = { unknown: "未知", logged_in: "已登录", logged_out: "未登录", not_required: "无需登录" };
const connectivity = { unchecked: "未检测", available: "可用", unavailable: "不可用", limited: "受限" };
const modelOutcomes = { model_response: "模型已响应", model_network_failure: "模型网络异常", model_rate_limited: "模型请求被限流" };
const capabilities = [
  ["resume", "继续会话"], ["append_input", "追加输入"], ["mcp", "MCP"],
  ["compact", "压缩"], ["usage", "用量"], ["sandbox", "沙箱"],
] as const;

export function Providers({ context, write }: ViewProps) {
  const statuses = useRead<ProviderStatus[]>(context, "/api/v1/providers");
  const installations = useRead<ProviderInstallations[]>(context, "/api/v1/providers/candidates");
  const groups = new Map<string, { installation?: ProviderInstallations; status?: ProviderStatus }>(
    installations.data?.map(installation => [installation.id, { installation }]),
  );
  for (const status of statuses.data ?? []) {
    groups.set(status.id, { installation: groups.get(status.id)?.installation, status });
  }
  return <>
    <div className="page-heading">
      <p className="muted">本机安装与账户</p>
      <button type="button" disabled={write.busy} onClick={() =>
        void write.send("/api/v1/providers/reprobe", "POST", null, "已重新检测本机运行器。")}>重新检测</button>
    </div>
    <Data data={groups.size > 0 || statuses.data ? groups : undefined} error={installations.error ?? statuses.error}>
      {groups.size ? Array.from(groups, ([providerID, { installation, status }]) => {
        const observed = status?.connectivity_evidence;
        const resolved = status?.pi_resolved_model;
        const last = status?.pi_last_run;
        return <article key={providerID} className="ops-provider">
          <h3 className="ops-subject"><Icon name="providers" size={22} />{installation?.name ?? status?.name}</h3>
          {status ? <>
            <div className="ops-provider-status">
              <Facts rows={[
                ["安装", <span data-state={status.install}>{install[status.install]}</span>],
                ["账户", <span data-state={status.account}>{account[status.account]}</span>],
                ["连通性", <span data-state={status.connectivity}>{connectivity[status.connectivity]}</span>],
              ]} />
            </div>
            <Facts rows={[
              ["Pi 默认模型", piModelRef(status.pi_default_model)],
              ["最近实际模型", piModelRef(last?.pi_model)], ["最近模型回执", last?.observed_at],
              ["后台结构化选人", status.id === "pi" ? (status.pi_route ? status.pi_route.reason || "已验证" : "未验证") : undefined],
              ["选人核验时间", status.pi_route?.observed_at],
              ["账户厂商", status.pi_account_provider], ["当前模型", resolved && `${resolved.provider}/${resolved.model}`],
            ]} />
            <details className="technical-facts">
              <summary>检测详情与回执</summary>
              <Facts rows={[
                ["模型连通性事件", observed && modelOutcomes[observed.outcome]], ["模型观测时间", observed?.observed_at],
                ["能力", <div className="ops-abilities">{capabilities.map(([key, label]) =>
                  <span key={key}>{label}：{status.capabilities[key] ? "支持" : "未证实支持"}</span>)}</div>],
                ["原生执行", status.native_execution && (status.native_execution.ready ? "启动条件满足，执行后核验内核回执" : status.native_execution.reason)],
                ["可执行路径", status.path], ["版本", status.version], ["传输协议", status.transport === "pty" ? (status.pty_agent ? "终端（支持成员执行）" : "终端（人工控制）") : status.transport],
                ["本地检测证据", status.evidence], ["本地检测时间", status.checked_at],
              ]} />
            </details>
          </> : !installation?.discovery_only && <p>等待运行器检测结果。</p>}
          {status?.id === "pi" && (status.pi_model || status.install === "installed") &&
            <PiConnection key={JSON.stringify(status.pi_model)} status={status} write={write} />}
          {installation?.discovery_only ? <>
            <p>{status ? "本机发现的安装" : "仅发现"}</p>
            <details className="technical-facts">
              <summary>查看版本与路径</summary>
              {installation.candidates.map(candidate => <Facts key={candidate.path} rows={[
                ["版本", candidate.version ?? "版本未知"], ["可执行路径", candidate.path],
              ]} />)}
            </details>
          </> : installation && <ProviderSelector key={JSON.stringify(installation.choice)} group={installation} write={write} />}
        </article>;
      }) : <p>没有运行器检测记录。</p>}
    </Data>
  </>;
}

function PiConnection({ status, write }: { status: ProviderStatus; write: Write }) {
  const path = "/api/v1/providers/pi/connection";
  const choice = status.pi_model;
  const disabled = write.busy || status.install !== "installed";
  return <Form onSubmit={data => {
    if (data.has("selection") && !value(data, "selection")) {
      if (!disabled) return write.send(path, "POST", {}, choice ? "已恢复 Pi 自动选择。" : "已重新检测 Pi 默认模型。");
      return;
    }
    const selected = status.pi_models?.find(item => piModelRef(item) === value(data, "selection"));
    const provider = selected?.provider ?? value(data, "provider"), model = selected?.model ?? value(data, "model");
    if (disabled || !provider || !model) return;
    return write.send(path, "POST", { provider, model }, "已保存 Pi 模型选择。请查看账户状态。");
  }}>
    <p className="muted">检测只核对本地配置和账户。模型响应与后台选人分别在实际使用后核验。</p>
    <PiModelSelect models={status.pi_models} initial={piModelRef(choice)} name="selection" label="Pi 模型选择"
      automatic="自动选择 · 沿用 Pi 默认模型" inherited={piModelRef(status.pi_default_model)} disabled={disabled}>
      <Field label="Pi 厂商" name="provider" initial={choice?.provider} required disabled={disabled} />
      <Field label="Pi 模型 ID" name="model" initial={choice?.model} required disabled={disabled} />
    </PiModelSelect>
    <div className="ops-actions">
      <Submit label="检测并连接 Pi" busy={disabled} />
      {choice && <button type="button" disabled={write.busy} onClick={() =>
        void write.send(path, "POST", {}, "已恢复 Pi 自动选择。")}>恢复自动选择</button>}
    </div>
  </Form>;
}

function ProviderSelector({ group, write }: { group: ProviderInstallations; write: Write }) {
  const { choice, candidates, configured_path } = group;
  const selectable = (candidate: ProviderInstallations["candidates"][number]) =>
    candidate.install === "installed" && !!candidate.version?.trim();
  const saved = choice && candidates.find(candidate =>
    candidate.path === choice.path && candidate.version === choice.version && candidate.install === "installed");
  const current = choice ? saved?.path ?? "saved" : "";
  const [draft, setDraft] = useState<string>();
  const path = draft ?? current;
  const picked = candidates.find(candidate => candidate.path === path && selectable(candidate));
  const pathOnly = choice && !choice.version && candidates.some(candidate => candidate.path === choice.path && candidate.install === "installed");
  const canSave = !write.busy && path !== current && (path === "" || !!picked);
  return <>
    {(configured_path || current === "saved") && <details className="technical-facts">
      <summary>{current === "saved" ? "已保存的版本需核对" : "启动参数路径"}</summary>
      <Facts rows={[
        ["启动参数路径", configured_path],
        ["已保存路径", current === "saved" ? choice?.path : undefined],
      ]} />
    </details>}
    <Form onSubmit={() => {
      if (!canSave) return;
      const binary = picked ? { path: picked.path, version: picked.version } : { path: "" };
      return write.send(`/api/v1/providers/${id(group.id)}/selection`, "POST", binary,
        picked ? "已保存。将在下一次执行时使用。" : "已恢复默认查找方式。");
    }}>
      <p className="muted">更换运行器版本后，下次执行生效。</p>
      <label>{group.name} 版本与路径
        <select value={path} onChange={event => setDraft(event.target.value)} disabled={write.busy}>
          <option value="">{configured_path ? "使用启动参数" : "自动查找"}</option>
          {current === "saved" && <option value="saved" disabled>
            {pathOnly ? "已固定路径" : `已保存的${choice?.version ? `版本 ${choice.version} ` : "路径"}不可用`}
          </option>}
          {candidates.map(candidate => <option key={candidate.path} value={candidate.path} disabled={!selectable(candidate)}>
            {candidate.version?.trim() || "版本未知"} · {candidate.path}{candidate.install === "incompatible" ? "（不兼容）" : ""}
          </option>)}
        </select>
      </label>
      {picked && path !== current && <p>{picked.path}</p>}
      <Submit label="保存选择" busy={!canSave} />
    </Form>
  </>;
}

const compactionStates = { idle: "未请求", requested: "已请求，等待回执", completed: "已完成", failed: "失败", replaced: "已建立替代会话" };

export function Sessions({ context, write }: ViewProps) {
  const path = channelPath(context.scope as Scope) + "/sessions";
  const sessions = usePage<Session>(context, path);
  const members = new Map(context.members.map(member => [member.id, member.name]));
  return <Data {...sessions}>
    {sessions.data?.items.length ? sessions.data.items.map(session => <article key={session.id}>
      <h3 className="ops-subject"><Avatar id={session.member_id} size={32} />
        {members.get(session.member_id) || "成员不可见"} · {session.provider_id}
      </h3>
      <Facts rows={[
        ["任务 ID", session.task_id], ["上下文版本", session.context_revision],
        ["已交付到消息序号", session.delivered_through_sequence],
        ["压缩状态", session.compaction_state === "requested" && session.compaction_error ? "终态未知" : compactionStates[session.compaction_state]],
        ["压缩覆盖序号", session.compacted_through_sequence], ["请求时间", session.compaction_requested_at],
        [session.compaction_state === "replaced" ? "替代时间" : "完成时间", session.compaction_completed_at], ["错误", session.compaction_error],
      ]} />
      <TechnicalFacts rows={[
        ["成员 ID", session.member_id], ["会话 ID", session.id], ["会话代次", session.generation],
        ["原生会话 ID", session.native_session_id], ["延续自", session.resumed_from_session_id], ["压缩覆盖消息 ID", session.compacted_through_message_id],
      ]} />
      {session.compaction_state === "requested" && session.compaction_error && <div className="ops-actions">
        <button type="button" disabled={write.busy} onClick={() => void write.send<Session>(
          path + "/" + id(session.id) + "/recover-compaction", "POST", null,
          "已建立替代会话。可继续执行，原记录与覆盖锚点已保留。",
        )}>建立替代会话并继续</button>
      </div>}
      {session.compaction_state !== "requested" && session.compaction_state !== "replaced" && <div className="ops-actions">
        <button type="button" disabled={write.busy} onClick={() => void write.send<Session>(
          path + "/" + id(session.id) + "/compact", "POST", null,
          result => `会话压缩状态：${compactionStates[result.compaction_state]}。`,
        )}>请求压缩会话</button>
      </div>}
    </article>) : <p className="ops-empty"><Icon name="sessions" size={30} />当前频道没有会话。</p>}
    {sessions.controls}
  </Data>;
}

const operationStates = {
  pending: "待确认", unchanged: "未变更", done: "已完成",
  unknown: "结果未知", applied_sync_error: "已应用，同步失败",
};
const trustLabels = { trusted_local: "受信本地执行", provider_sandbox: "运行器沙箱", os_kernel_sandbox: "操作系统沙箱" };

const reconcilable = (state: AgentRun["state"]) => state === "unknown" || state === "cancel_requested";
const runTime = new Intl.DateTimeFormat("zh-CN", { dateStyle: "short", timeStyle: "medium" });
const runsPath = "/api/v1/me/agent-runs";
const TraceDialog = lazy(() => import("../trace/TraceDialog").then(module => ({ default: module.TraceDialog })));

export function Runs({ context, write }: ViewProps) {
  const [selected, setSelected] = useState<string>();
  const [filter, setFilter] = useState<{ member: string; options: Map<string, string> }>();
  const runs = usePage<AgentRun>(context, query(runsPath, { ...context.scope, member_id: filter?.member }));
  const detail = useRead<AgentRun>(context, selected ? runsPath + "/" + id(selected) : undefined);
  const options = new Map(filter?.options ?? context.members.map(member => [member.id, member.name || "成员不可见"] as const));
  const groups = new Map<string, AgentRun[]>();
  for (const run of runs.data?.items ?? []) {
    options.set(run.member_id, run.member_name || options.get(run.member_id) || "成员不可见");
    const group = groups.get(run.member_id);
    if (group) group.push(run);
    else groups.set(run.member_id, [run]);
  }
  const nameCounts = new Map<string, number>();
  for (const name of options.values()) nameCounts.set(name, (nameCounts.get(name) ?? 0) + 1);
  const memberLabels = new Map<string, string>();
  const nameSequence = new Map<string, number>();
  for (const [id, name] of options) {
    const sequence = (nameSequence.get(name) ?? 0) + 1;
    nameSequence.set(name, sequence);
    memberLabels.set(id, (nameCounts.get(name) ?? 0) > 1 ? `${name} · ${sequence}` : name);
  }
  return <RecordView listLabel="运行列表" detailLabel="运行详情" selected={selected} onSelect={() => setSelected(undefined)}
    list={<>
      <label>按成员筛选<select value={filter?.member ?? ""} onChange={event => {
        const member = event.target.value;
        setFilter(member ? { member, options } : undefined);
        setSelected(undefined);
      }}>
        <option value="">全部成员</option>
        {[...memberLabels].map(([key, name]) => <option key={key} value={key}>{name}</option>)}
      </select></label>
      <Data {...runs}>
        {groups.size ? [...groups].map(([member, items]) => <section key={member}>
          <h3 className="ops-subject"><Avatar id={member} size={28} />{memberLabels.get(member)}</h3>
          <PickList items={items} selected={selected} onPick={item => setSelected(item.id)}
            render={item => <>
              <span data-state={item.state}>{runStates[item.state]}</span>
              <time dateTime={item.created_at}> · {runTime.format(new Date(item.created_at))}</time>
              {item.receipt?.tools?.some(tool => tool.state === "failed") && <small data-state="failed"> · 有操作失败</small>}
            </>} empty="没有运行记录。" />
        </section>) : <p className="ops-empty"><Icon name="runs" size={30} />没有运行记录。</p>}
        {runs.controls}
      </Data>
    </>}>
    <Data {...detail}>{detail.data && <RunDetails key={detail.data.id} context={context} run={detail.data}
      memberLabel={memberLabels.get(detail.data.member_id)} write={write} />}</Data>
  </RecordView>;
}

function RunDetails({ run, context, write, memberLabel }: { run: AgentRun; context: PanelContext; write: Write; memberLabel?: string }) {
  const [tracing, setTracing] = useState(false);
  const hasSteps = run.receipt?.tools?.length || run.active_tools?.length || run.receipt?.phases?.length ||
    run.active_phases?.length || run.reads?.length || run.operations?.length;
  const cancelPath = projectPath(run) + "/attempts/" + id(run.attempt?.id ?? run.id) + "/cancel";
  return <>
    <h3 className="ops-subject"><Avatar id={run.member_id} size={32} />
      {memberLabel || run.member_name || "成员不可见"}
      {!!hasSteps && <button type="button" className="trace-open" onClick={() => setTracing(true)}>
        <Icon name="runs" size={16} />查看追踪
      </button>}
    </h3>
    {tracing && <Suspense fallback={<p role="status">正在读取追踪…</p>}>
      <TraceDialog run={run} memberLabel={memberLabel} onClose={() => setTracing(false)} />
    </Suspense>}
    <Facts rows={[
      ["状态", <strong data-state={run.state}>{runStates[run.state]}</strong>],
      ["信任边界", trustLabels[run.trust]],
      ["工作区访问", run.workspace_access],
      ["开始时间", run.created_at], ["取消请求时间", run.cancel_requested_at],
      ["本轮模型", piModelRef(run.receipt?.provider?.pi_model)],
      ["模型回执时间", run.receipt?.provider?.pi_model && run.receipt.provider.observed_at],
      ["回执状态", run.receipt && runStates[run.receipt.state]], ["终态回执时间", run.receipt?.finished_at],
      ["说明", run.receipt?.reason ?? run.reason],
    ]} />
    <TechnicalFacts rows={[
      ["运行 ID", run.id], ["成员 ID", run.member_id], ["项目 ID", run.project_id], ["频道 ID", run.channel_id],
      ["会话 ID", run.session_id], ["任务 ID", run.task_id], ["任务执行 ID", run.attempt?.id],
    ]} />
    {(run.state === "running" || run.state === "starting") && <details><summary className="danger">取消运行</summary>
      <Form onSubmit={() => write.send<Attempt>(cancelPath, "POST", null, "取消请求已提交，等待执行终态回执。")}>
        <Submit label="确认请求取消" busy={write.busy} tone="danger" />
      </Form>
    </details>}
    {reconcilable(run.state) && <ReconcileControls key={run.attempt?.id ?? run.id}
      attempt={run.attempt ? { ...run.attempt, process: run.process } : run} write={write} />}
    {run.submission && <article><h4>本次交付</h4>
      <Facts rows={[
        ["成果", "已提交"],
        ["独立验证", verificationLabel(run.submission.verifications ?? [])],
        ["用户验收", run.submission.review === "accepted" ? "已验收" : run.submission.review === "rejected" ? "已拒收" : "暂无验收记录"],
      ]} />
      <TechnicalFacts rows={[["提交 ID", run.submission.submission_id]]} />
    </article>}
    <h4>运行时间线</h4>
    {!!run.active_tools?.length && <p>操作状态截至最近一次读取运行详情时。</p>}
    {run.receipt?.tools_cropped && <p>操作较多，仅保留前 {run.receipt.tools?.length} 项记录。</p>}
    <RunTimeline run={run} context={context} />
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
  </>;
}

type TimelineEntry = { id: string; title: string; at?: string; sortAt?: string; state?: string; content?: ReactNode; evidence?: ReactNode };

function timelineTime(at?: string) {
  if (!at) return "\uffff";
  const [seconds, fraction = ""] = at.slice(0, -1).split(".");
  return `${seconds}.${fraction.padEnd(9, "0")}`;
}

const nativeActions = { read: "读取文件", write: "写入文件", edit: "编辑文件", command: "运行命令", connector: "调用连接器", tool: "调用工具" };
const toolStates = { pending: "等待执行", running: "进行中", succeeded: "操作成功", failed: "操作失败" };

function RunTimeline({ run, context }: { run: AgentRun; context: PanelContext }) {
  const [cursors, setCursors] = useState<string[]>([]);
  const before = cursors.at(-1);
  const earlier = useRead<RunActivity>(context, before ? query(`${runsPath}/${id(run.id)}/activity`, { before, limit: "200" }) : undefined);
  const activity = before ? earlier.data : run;
  const check = activity?.verification;
  const verdictTime = timelineTime(check?.created_at);
  const next = activity?.activity_next_cursor;
  const entries: TimelineEntry[] = [{ id: "created", title: "运行已登记", at: run.created_at }];
  const afterVerdictReads: TimelineEntry[] = [];
  if (run.trigger) entries.push({ id: "trigger", title: "触发消息", at: run.trigger.created_at, content: run.trigger.content });
  if (run.accepted_at) entries.push({ id: "accepted", title: "执行器已接受输入", at: run.accepted_at });
  if (run.cancel_requested_at) entries.push({ id: "cancel", title: "已请求取消", at: run.cancel_requested_at });
  for (const message of [...(activity?.messages ?? [])].reverse()) {
    entries.push({ id: message.id, title: "成员发言", at: message.created_at, content: message.content });
  }
  for (const read of [...(activity?.artifact_reads ?? [])].reverse()) {
    const precedesByProof = read.supports_verdict && timelineTime(read.created_at) > verdictTime;
    const sortAt = check && (read.verdict_position || precedesByProof) ? check.created_at : undefined;
    const target = check && read.verdict_position === "after" ? afterVerdictReads : entries;
    target.push({ id: read.id, title: "读取成果", at: read.created_at, sortAt, state: "已读取",
      evidence: <Facts rows={[["成果 ID", read.artifact_id], ["版本 ID", read.version_id], ["审计 ID", read.id]]} /> });
  }
  for (const read of [...(activity?.reads ?? [])].reverse()) {
    entries.push({ id: read.id, title: "读取文件", at: read.created_at, state: "已读取",
      evidence: <Facts rows={[["路径", read.path], ["SHA-256", read.sha256], ["字节数", read.size], ["授权 ID", read.grant_id]]} /> });
  }
  if (check) {
    entries.push({ id: check.id, title: "独立验证结论", at: check.created_at, state: verificationStates[check.outcome],
      content: check.evidence, evidence: <Facts rows={[
        ["对应提交", check.submission_id], ["验证请求", check.request_id], ["成果版本", versionNames(check.artifacts)],
      ]} /> });
    entries.push(...afterVerdictReads);
  }
  for (const operation of run.operations ?? []) {
    const names: Record<string, string> = { create: "创建文件", replace: "替换文件", delete: "删除文件", rename: "重命名文件" };
    const title = names[operation.kind] ?? "工作区操作";
    const destination = operation.kind === "rename" ? operation.effects?.find(effect => effect.path !== operation.path)?.path : undefined;
    entries.push({ id: operation.id, title, at: operation.created_at, state: operationStates[operation.outcome], evidence: <Facts rows={[
      ["路径", operation.path], ["目标路径", destination], ["操作 ID", operation.id], ["预期哈希", operation.expected_hash], ["预像哈希", operation.preimage_hash],
      ["结果哈希", operation.after_hash], ["观测哈希", operation.observed_hash], ["错误码", operation.error_code], ["回执时间", operation.finished_at],
    ]} /> });
  }
  for (const raw of run.receipt?.tools ?? run.active_tools ?? []) {
    const tool = publicTool(raw);
    const platform = tool.source === "platform";
    const title = platform ? tool.name : nativeActions[tool.kind];
    entries.push({ id: "tool-" + tool.index, title: title ?? "调用工具", at: raw.pending_at ?? raw.started_at ?? raw.finished_at,
      state: raw.uncertain ? "结果待核对" : toolStates[tool.state], content: tool.summary,
      evidence: <Facts rows={[
        ["来源", platform ? "平台协作" : "原生工具"], ["调用序号", tool.index], ["工具标识", platform ? tool.operation : raw.name],
      ]} /> });
  }
  if (run.public_explanation) entries.push({ id: "explanation", title: "可公开说明", at: run.public_explanation_at, content: run.public_explanation });
  if (run.reply) entries.push({ id: "reply", title: "已发送答复", at: run.reply.created_at, content: run.reply.content });
  if (run.receipt) entries.push({ id: "receipt", title: "执行回执", at: run.receipt.finished_at,
    state: runStates[run.receipt.state],
    content: run.receipt.text && run.receipt.text !== run.reply?.content ? <pre>{run.receipt.text}</pre> : undefined });
  if (run.reconciliation) {
    const modeLabel = run.reconciliation.mode === "secondary_write_hash_confirmed" ? "二级对账 · 核对写入证据" : "一级对账 · 核验进程";
    entries.push({
      id: "reconciled", title: "执行对账", at: run.reconciliation.created_at, state: runStates[run.state], content: run.reason,
      evidence: <Facts rows={[
        ["审计 ID", run.reconciliation.audit_id], ["对账方式", modeLabel],
        ["PID", run.reconciliation.process.pid], ["PGID", run.reconciliation.process.pgid],
        ["Boot ID", run.reconciliation.process.boot_id],
      ]} />,
    });
  } else if (run.state === "aborted_after_crash") {
    entries.push({ id: "recovery", title: "重启恢复（未启动）", at: run.updated_at, state: runStates[run.state], content: run.reason });
  }
  entries.sort((a, b) => timelineTime(a.sortAt ?? a.at).localeCompare(timelineTime(b.sortAt ?? b.at)));
  return <>
    {(before || next) && <div className="button-row">
      {before && <button type="button" onClick={() => setCursors(previous => previous.slice(0, -1))}>较新的活动</button>}
      {next && <button type="button" onClick={() => setCursors(previous => [...previous, next])}>更早的活动</button>}
    </div>}
    <Data data={activity} error={earlier.error}>
      <ol aria-label="运行时间线" className="ops-timeline">
        {entries.map(entry => <li key={entry.id}>
          <div className="ops-timeline-meta">
            {entry.at && Number.isFinite(Date.parse(entry.at)) ? <time dateTime={entry.at} title={entry.at}>{runTime.format(new Date(entry.at))}</time> : <small>未记录时间</small>}
            {entry.state && <small>{entry.state}</small>}
          </div>
          {entry.evidence ? <details><summary>{entry.title}</summary>{entry.evidence}</details> : <strong>{entry.title}</strong>}
          {typeof entry.content === "string" ? <p>{entry.content}</p> : entry.content}
        </li>)}
      </ol>
    </Data>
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
    {attempts.data?.items.length ? attempts.data.items.map(attempt => <article key={attempt.id} className="ops-reconcile">
      <h3 className="ops-subject"><Icon name="runs" /><span data-state={attempt.state}>{runStates[attempt.state]}</span></h3>
      <Facts rows={[["更新时间", attempt.updated_at]]} />
      <TechnicalFacts rows={[
        ["执行 ID", attempt.id], ["项目 ID", attempt.project_id], ["频道 ID", attempt.channel_id], ["任务 ID", attempt.task_id],
      ]} />
      <ReconcileControls attempt={attempt} write={write} />
    </article>) : <p className="ops-empty"><Icon name="reconcile" size={30} />没有待对账的执行。</p>}
    {attempts.controls}
  </Data>;
}

type WriteEvidence = { process: ProcessIdentity; writes: ReconcileDetail[]; nativeReview?: NativeReconcileReview; version: number };

function processKey(process: ProcessIdentity) {
  return JSON.stringify([process.pid, process.pgid, process.started_at, process.boot_id]);
}

function pathEvidence(state?: WorkspacePathState) {
  switch (state?.kind) {
    case "absent": return "不存在";
    case "directory": return state.entries?.length ? `目录，直接条目 ${state.entries.join("、")}` : "空目录";
    case "file": return `文件 SHA-256 ${state.sha256}`;
    default: return "待核对";
  }
}

function ReconcileControls({ attempt, write }: { attempt: Pick<UnknownAttempt, "id" | "project_id" | "process" | "state">; write: Write }) {
  const [evidence, setEvidence] = useState<WriteEvidence>();
  const [completed, setCompleted] = useState<ReconcileResult>();
  const current = evidence && attempt.process && processKey(evidence.process) === processKey(attempt.process) ? evidence : undefined;
  const path = projectPath(attempt) + "/attempts/" + id(attempt.id) + "/reconcile";

  async function reconcile(body: ReconcileInput) {
    const result = await write.send<ReconcileResult>(path, "POST", body,
      receipt => `对账回执：${runStates[receipt.attempt.state]}。`, error => {
        const { status, problem } = failure(error);
        if (status === 428) {
          const writes = problem?.writes ?? [];
          const nativeReview = problem?.native_review;
          setEvidence(previous => writes.length || nativeReview ? { process: body.process, writes, nativeReview, version: (previous?.version ?? 0) + 1 } : undefined);
        }
        if (status === 412) setEvidence(undefined);
      });
    if (result) { setEvidence(undefined); setCompleted(result); }
  }

  if (completed) return <>
    <Facts rows={[["对账状态", runStates[completed.attempt.state]]]} />
    <TechnicalFacts rows={[["审计 ID", completed.audit_id]]} />
  </>;
  if (!reconcilable(attempt.state)) return null;
  if (!attempt.process || attempt.process.pid <= 1 || attempt.process.pid !== attempt.process.pgid || !attempt.process.started_at || !attempt.process.boot_id) {
    return <p>缺少可核验的进程身份，已有执行锁会保留。</p>;
  }

  return <details className="ops-reconcile-controls"><summary><Icon name="reconcile" />
    {attempt.state === "cancel_requested" ? "取消请求对账" : "崩溃对账"}</summary><section>
    {attempt.state === "cancel_requested" && <p>服务端确认进程已停止前会保留执行锁。</p>}
    <details><summary>进程诊断</summary><Facts rows={[
      ["进程 PID", attempt.process.pid], ["进程组 PGID", attempt.process.pgid],
      ["进程启动时间", attempt.process.started_at], ["启动标识", attempt.process.boot_id],
    ]} /></details>
    {current ? <Form key={current.version} onSubmit={data => {
      const confirmations: ReconcileHash[] = current.writes.map(item => ({
        operation_id: item.operation_id,
        observed_exists: item.observed_exists,
        observed_hash: item.observed_hash,
        preimage_exists: item.preimage_exists,
        preimage_hash: item.preimage_hash,
        effects_revision: item.effects_revision,
      }));
      if (!confirmations.every(item => data.has(item.operation_id)) || (current.nativeReview && !data.has("native-review"))) return;
      return reconcile({ process: current.process, mode: "secondary_write_hash_confirmed", confirmations, native_revision: current.nativeReview?.revision });
    }}>
      <h4>二级对账 · 核对未决写入</h4>
      {current.nativeReview && <section>
        <h5>原生执行变更 · {current.nativeReview.count} 项</h5>
        <ul>{current.nativeReview.paths.map((path, index) => <li key={index}>{path}</li>)}</ul>
        {current.nativeReview.count > current.nativeReview.paths.length && <p>此处显示前 {current.nativeReview.paths.length} 项。可在项目工作树中查看完整变更。</p>}
        <Check name="native-review" label="已复核原生执行变更，允许释放执行锁" required />
      </section>}
      {current.writes.map(item => <article key={item.operation_id}>
        <h4>{item.path}</h4>
        <Facts rows={[
          ["写入前", item.preimage_exists ? "文件存在" : "文件不存在"],
          ["磁盘观测", item.observed_exists ? "文件存在" : "文件不存在"],
          ["哈希核验", item.preimage_exists && item.observed_exists ?
            (item.preimage_hash === item.observed_hash ? "哈希一致" : "哈希不同") : undefined],
        ]} />
        <TechnicalFacts rows={[
          ["操作 ID", item.operation_id], ["写入前 SHA-256", item.preimage_hash], ["磁盘 SHA-256", item.observed_hash],
        ]} />
        {item.preimage_unverified && <p>原文件版本缺少核验回执，确认后将保留未知结果记录。</p>}
        {item.effects?.map(effect => <section key={effect.path}>
          <h5>{effect.path}</h5>
          <Facts rows={[["写入前", pathEvidence(effect.before)], ["预期结果", pathEvidence(effect.after)], ["磁盘观测", pathEvidence(effect.observed)]]} />
        </section>)}
        {item.effects_incomplete ? <p className="danger">路径证据未核验完整，执行锁仍保留。</p> :
          <Check name={item.operation_id} label={item.effects?.length ? "已核对以上所有路径的预期及磁盘观测" : `已核对 ${item.path} 的存在状态及哈希`} required />}
      </article>)}
      {!current.writes.some(item => item.effects_incomplete) && <Submit label="确认二级对账" busy={write.busy} />}
      <button type="button" disabled={write.busy} onClick={() => setEvidence(undefined)}>返回一级对账</button>
    </Form> : <Form onSubmit={() => reconcile({ process: attempt.process, mode: "one_click_no_write_ops" })}>
      <Submit label="一级对账 · 核验进程" busy={write.busy} />
    </Form>}
  </section></details>;
}
