import { lazy, Suspense, useLayoutEffect, useRef, useState, useSyncExternalStore, type ReactNode } from "react";
import { Avatar, MemberName } from "../../Avatar";
import { Icon } from "../../Icon";
import { DecisionCard } from "../inbox/Inbox";
import { useQuestionReceipts } from "../inbox/QuestionCard";
import type {
  Attempt, AttemptInput, Decision, Dependency, DependencyInput, Review, ReviewInput, Scope, Submission, SubmissionInput,
  Task, TaskDetails, TaskInput, TaskStatus, TaskWorkInput, Verification, VerificationInput, WorkInput,
} from "../../api/types";
import {
  artifactRef, channelPath, Check, Data, Facts, Field, Form, id, memberOptions, optional, PickList,
  projectPath, RecordAuthor, RecordView, Select, Submit, TechnicalFacts, usePage, useRead, value, type PanelContext, type Write,
} from "./shared";
import { ArtifactVersionPicker, type ArtifactVersionSelection } from "./ArtifactVersionPicker";
import { ChannelScopePicker, selectedChannelScope, sourceChannelFields, type ChannelSelection } from "./ChannelScopePicker";
import { useTaskDrafts, type TaskDraft, type TaskDrafts } from "./task-draft";
import { TaskSourceLink, TaskSourcePicker } from "./TaskSources";
import { TaskCollaboration, verificationRequestStatus } from "./task-collaboration";

export const runStates = {
  starting: "正在启动",
  running: "运行中",
  cancel_requested: "已请求取消",
  unknown: "结果未知",
  not_started: "未启动",
  succeeded: "已完成",
  failed: "失败",
  aborted: "已终止",
  truncated: "输出截断",
  failed_reconciled: "对账后确认失败",
  aborted_after_crash: "崩溃后确认终止",
} as const;

const taskStates: Record<TaskStatus, string> = {
  open: "进行中", handover_pending: "待交接", submitted: "已提交", accepted: "已接纳", cancelled: "已取消",
};
const outcomes = [["pending", "待验证"], ["passed", "通过"], ["failed", "失败"], ["inconclusive", "结论不明"]] as const;
const dependencyConditions = [["submitted", "已提交"], ["verified", "已验证"], ["accepted", "已接纳"]] as const;

function submissionVersions(submissions: Submission[] = [], includeText = false) {
  return submissions.flatMap(submission => {
    const artifacts = submission.artifacts ?? [];
    const textOnly = includeText && artifacts.length === 0;
    const refs = textOnly ? [{ artifact_id: "", version_id: "" }] : artifacts;
    return refs.map((ref, index) => ({
      key: JSON.stringify([submission.id, submission.task_revision, ref.artifact_id, ref.version_id]),
      label: `${submission.summary} · 任务版本 ${submission.task_revision} · ${textOnly ? "文字提交" : refs.length > 1 ? `成果版本 ${index + 1}` : "成果版本"}`,
      pin: { ...ref, submission_id: submission.id, task_revision: submission.task_revision },
    }));
  });
}

type ViewProps = { context: PanelContext; write: Write };
type TaskProps = ViewProps & { path: string; task: TaskDetails };

export function Tasks({ context, write }: ViewProps) {
  const path = channelPath(context.scope as Scope) + "/tasks";
  const page = usePage<Task>(context, path);
  const localDrafts = useTaskDrafts();
  const drafts = context.taskDrafts ?? localDrafts;
  const [selected, setSelected] = useState<string | null | undefined>(context.focusedTask ?? (drafts.items.has(path) ? null : undefined));
  const taskPath = selected ? path + "/" + id(selected) : undefined;
  const detail = useRead<TaskDetails>(context, taskPath);
  return <RecordView listLabel="任务列表" detailLabel={selected ? "任务详情" : "新建任务"} createLabel="新建任务"
    selected={selected} onSelect={setSelected} list={<Data {...page}>
      {context.onOpenArtifacts && <button type="button" className="ops-return" onClick={context.onOpenArtifacts}>
        <Icon name="artifacts" size={16} /> 查看频道成果
      </button>}
      <PickList items={page.data?.items ?? []} selected={selected} onPick={item => setSelected(item.id)}
        render={item => <>
          {item.assignee_member_id ? <Avatar id={item.assignee_member_id} size={32} /> : <Icon name="tasks" size={24} />}
          <span>{item.title} <small data-state={item.status}>· {taskStates[item.status]}</small></span>
        </>} empty="当前频道没有任务。" />
      {selected !== null && page.controls}
    </Data>}>
    {taskPath ? <Data {...detail}>
      {detail.data && <TaskDetailsView key={detail.data.id} context={context} write={write} path={taskPath} task={detail.data} />}
    </Data> : <CreateTaskForm context={context} write={write} path={path} tasks={page.data?.items} drafts={drafts}
      pages={page.controls} error={page.error} onSelect={setSelected} />}
  </RecordView>;
}

function CreateTaskForm({ context, write, path, tasks, pages, error, drafts, onSelect }: ViewProps & {
  path: string; tasks?: Task[]; pages: ReactNode; error?: string; drafts: TaskDrafts; onSelect: (id?: string) => void;
}) {
  const scope = context.scope as Scope;
  const draft = useSyncExternalStore(drafts.subscribe, () => drafts.items.get(path)) ?? { title: "" };
  const form = useRef<HTMLFormElement>(null);
  const discard = useRef<HTMLDialogElement>(null);
  const { selection, upstream, pinVersion, versionKey, assignee_member_id: assignee } = draft;
  const source = selectedChannelScope(scope, selection);
  const sameScope = source?.project_id === scope.project_id && source.channel_id === scope.channel_id;
  const sourcePath = source ? channelPath(source) + "/tasks" : "";
  const sourceTasks = usePage<Task>(context, selection ? sourcePath : "");
  const upstreamTasks = selection ? sourceTasks.data?.items : tasks;
  const listed = upstreamTasks?.find(task => task.id === upstream?.id);
  const upstreamPath = upstream && sourcePath ? sourcePath + "/" + id(upstream.id) : "";
  const check = useRead<Task>(context, upstreamTasks && !listed ? upstreamPath : "");
  const current = listed ?? check.data;
  const upstreamOptions = upstream && !listed ? [upstream, ...(upstreamTasks ?? [])] : upstreamTasks ?? [];
  const needsPin = !!selection || pinVersion;
  const submissions = usePage<Submission>(context, needsPin && upstreamPath ? upstreamPath + "/submissions" : "", draft.versionPage);
  const versions = submissionVersions(submissions.data?.items, sameScope);
  const version = versions.find(option => option.key === versionKey);
  const people = context.members.filter(member => !member.task_id && member.status === "active");
  const members = memberOptions(people);
  const missingMember = assignee && !members.some(([key]) => key === assignee);
  const missingTask = upstream && (current?.status === "cancelled" || (selection ? sourceTasks.error : error) ||
    check.error || (current && current.id !== upstream.id));
  const waiting = upstream && !current;
  const outdated = version && current && (draft.condition === "submitted" || draft.condition === "verified") &&
    (version.pin.task_revision !== current.revision || version.pin.submission_id !== current.current_submission_id);
  const canSubmit = !!draft.title.trim() && !!source && !missingMember && !missingTask && !waiting && !outdated && (!needsPin || !!version);

  useLayoutEffect(() => {
    const panel = form.current?.closest<HTMLElement>("#channel-context");
    if (!panel) return;
    const saved = drafts.items.get(path);
    const cursor = saved?.cursor;
    if (cursor) {
      const field = form.current?.elements.namedItem(cursor.field);
      if (field instanceof HTMLInputElement || field instanceof HTMLTextAreaElement) field.setSelectionRange(cursor.start, cursor.end);
    }
    panel.scrollTop = saved?.scrollTop ?? 0;
    const remember = () => {
      const entry = drafts.items.get(path);
      if (entry) entry.scrollTop = panel.scrollTop;
    };
    panel.addEventListener("scroll", remember);
    return () => panel.removeEventListener("scroll", remember);
  }, [drafts.items, path]);

  function change(values: Partial<TaskDraft>) {
    drafts.save(path, { ...draft, submitted: undefined, ...values });
  }

  function selectUpstream(nextSelection?: ChannelSelection, task?: Task) {
    change({ selection: nextSelection, upstream: task && { id: task.id, title: task.title }, pinVersion: false,
      versionKey: undefined, versionPage: undefined, condition: undefined });
  }

  async function submit() {
    if (write.busy || !canSubmit) return;
    const selectedPin = version?.pin;
    const pin = selectedPin?.version_id === "" ?
      { submission_id: selectedPin.submission_id, task_revision: selectedPin.task_revision } : selectedPin;
    const input: Omit<TaskInput, "dependencies"> = {
      title: draft.title.trim(), description: draft.description?.trim() || undefined,
      kind: draft.kind ?? "general", assignee_member_id: assignee || undefined,
      verification_required: !!draft.verification_required,
    };
    const dependencies = upstream ? [{
      ...sourceChannelFields(source, scope),
      dependency_task_id: upstream.id,
      ready_when: draft.condition ?? "accepted",
      ...(pin && { pin }),
    }] : undefined;
    const body = { ...input, dependencies };
    drafts.save(path, { ...draft, submitted: JSON.stringify(body) });
    const result = await write.send<Task>(path, "POST", body, "任务已登记。");
    if (result && drafts.clear(path, body) && form.current) onSelect(result.id);
  }

  const taskOptions = <details open={!!draft.showOptions}>
    <summary onClick={event => {
      event.preventDefault();
      change({ showOptions: !draft.showOptions, submitted: draft.submitted });
    }}>说明、负责人、验证和依赖</summary>
    <label>说明与约束<textarea name="description" value={draft.description ?? ""} onChange={event => change({ description: event.target.value })} /></label>
    <Select name="kind" label="任务类型" options={[["general", "通用"], ["coding", "编码"]]} selected={draft.kind ?? "general"}
      onChange={kind => change({ kind: kind === "coding" ? "coding" : "general" })} />
    <small>编码任务在符合执行条件时可使用隔离工作树。任务类型不会授予权限。</small>
    <Select people={people} name="assignee_member_id" label="负责成员" selected={assignee ?? ""} placeholder="未指定"
      options={missingMember ? [[assignee, context.loadingMembers ? "正在核对成员…" : "原成员不可用"], ...members] : members}
      onChange={id => change({ assignee_member_id: id })} />
    <label className="ops-check"><input type="checkbox" name="verification" checked={!!draft.verification_required}
      onChange={event => change({ verification_required: event.target.checked })} />要求独立验证</label>
    <details open={!!draft.expanded}>
      <summary onClick={event => { event.preventDefault(); change({ expanded: !draft.expanded, submitted: draft.submitted }); }}>任务依赖</summary>
      <div className="ws-stack">
        <ChannelScopePicker context={context} mode="source" selection={selection}
          onChange={next => selectUpstream(next)} />
        {source && <Select name="dependency_task" label="上游任务" selected={upstream?.id ?? ""}
          options={upstreamOptions.map(task => [task.id, task.title])} placeholder={selection ? "选择上游任务" : "无依赖"}
          onChange={next => selectUpstream(selection, upstreamTasks?.find(task => task.id === next))} />}
        {selection ? source && <Data {...sourceTasks}>{sourceTasks.controls}</Data> :
          <>{error && <p role="alert">{error}</p>}{pages}</>}
        {upstream && <>
          <Select name="dependency_condition" label="依赖就绪条件" options={dependencyConditions} selected={draft.condition ?? "accepted"}
            onChange={condition => change({ condition: condition as DependencyInput["ready_when"] })} />
          {!selection && <label className="ops-check">
            <input type="checkbox" checked={!!pinVersion} onChange={event =>
              change({ pinVersion: event.target.checked, versionKey: undefined, versionPage: undefined })} />钉选上游提交版本
          </label>}
          {needsPin && <Data {...submissions}>
            {versions.length ? <Select name="dependency_version" label={sameScope ? "上游提交版本" : "上游成果版本"} selected={version?.key ?? ""}
              onChange={key => change({ versionKey: key, versionPage: submissions.before })}
              options={versions.map(version => [version.key, version.label])} placeholder="选择要钉选的版本" required /> :
              <p>此页没有可钉选的提交成果。</p>}
            {submissions.controls}
          </Data>}
        </>}
        {selection && version && <p>开工前，请给负责成员授权读取所选成果版本。</p>}
      </div>
    </details>
  </details>;

  return <form className="task-create" ref={form} onBlur={event => {
    const field = event.target;
    const entry = drafts.items.get(path);
    if (entry && (field instanceof HTMLInputElement || field instanceof HTMLTextAreaElement) && field.name &&
      field.selectionStart !== null && field.selectionEnd !== null) {
      entry.cursor = { field: field.name, start: field.selectionStart, end: field.selectionEnd };
    }
  }} onSubmit={event => {
    event.preventDefault();
    void submit();
  }}>
    <TaskSourcePicker context={context} onPick={({ id, sequence, content }) => {
      change({ title: content.replace(/[\r\n]+/g, " "), source: { id, sequence } });
      form.current?.querySelector<HTMLInputElement>('input[name="title"]')?.focus();
    }} />
    <label>任务目标<input name="title" value={draft.title} required placeholder="要完成什么？" onChange={event => change({ title: event.target.value })} /></label>
    <TaskSourceLink context={context} source={draft.source} />
    {taskOptions}
    {missingMember && !context.loadingMembers && <p role="alert">负责成员已不可用，请重新选择或改为未指定。</p>}
    {missingTask && <p role="alert">上游任务已不可用，请展开任务依赖重新选择。</p>}
    {outdated && <p role="alert">上游任务的当前提交已变化，请重新选择提交版本。</p>}
    {versionKey && !version && (submissions.data || submissions.error) && <p role="alert">当前页找不到原提交版本，请核对任务依赖。</p>}
    <div className="button-row task-create-actions">
      <button type="button" disabled={write.busy} onClick={() => discard.current?.showModal()}>丢弃草稿</button>
      <Submit busy={write.busy || !canSubmit} label="创建任务" />
    </div>
    <dialog ref={discard} aria-label="丢弃任务草稿">
      <h3>丢弃任务草稿？</h3>
      <p>丢弃后无法恢复。聊天草稿将保留。</p>
      <div className="button-row">
        <button type="button" onClick={() => discard.current?.close()}>继续编辑</button>
        <button type="button" className="danger" onClick={() => {
          discard.current?.close();
          drafts.clear(path);
          onSelect();
        }}>确认丢弃</button>
      </div>
    </dialog>
  </form>;
}

function TaskDetailsView(props: TaskProps) {
  const { task, path, write, context } = props;
  const done = task.status === "accepted" || task.status === "cancelled";
  const receipts = useQuestionReceipts(context.taskDecisions ? context.scope : undefined, context.revision, context.request);
  const decisions = new Map<string, Decision>();
  for (const item of [...context.taskDecisions ?? [], ...receipts ?? []]) {
    if (done && item.status !== "answered") continue;
    if (item.task_id === task.id && item.task_revision === task.revision &&
        item.project_id === task.project_id && item.channel_id === task.channel_id) decisions.set(item.id, item);
  }
  const originMessage = task.mandate?.origin_message_id;
  const mandateStates = { active: "有效", revoked: "已撤销", superseded: "已替代" };
  return <>
    <div className="ops-subject">
      {task.assignee_member_id ? <Avatar id={task.assignee_member_id} /> : <Icon name="tasks" size={32} />}
      <div>
        <h3>{task.title}</h3>
        <span data-state={task.status}>{taskStates[task.status]}</span>
        <span className="muted"> · 任务版本 {task.revision}</span>
      </div>
    </div>
    {task.description && <p className="ops-prose">{task.description}</p>}
    {[...decisions.values()].map(item => <DecisionCard key={`${item.id}:${item.version}`} decision={item} members={context.members}
      request={context.request} onAnswer={() => context.onDecisionChange?.()} />)}
    <Facts rows={[
      ["补充要求", task.acceptance], ["验证约定", task.verification_required ? "要求独立验证" : undefined],
      ["负责成员", task.assignee_member_id && <MemberName id={task.assignee_member_id} distinguish>
        {context.members.find(member => member.id === task.assignee_member_id)?.name || "成员不可见"}
      </MemberName>],
      ["授权状态", task.mandate && mandateStates[task.mandate.status]], ["取消原因", task.cancel_reason],
    ]} />
    {(context.onDiscussTask || (originMessage && context.onMessageJump)) && <div className="button-row">
      {context.onDiscussTask && <button type="button" onClick={() => context.onDiscussTask?.({ id: task.id, title: task.title })}>
        <Icon name="reply" size={16} /> 在频道引用任务
      </button>}
      {originMessage && context.onMessageJump &&
        <button type="button" onClick={() => context.onMessageJump?.({
          project_id: task.project_id, channel_id: task.channel_id, message_id: originMessage,
        })}>查看开工原话</button>}
    </div>}
    <TechnicalFacts rows={[
      ["任务 ID", task.id], ["当前执行", task.active_attempt_id], ["当前提交", task.current_submission_id],
      ["授权代次", task.mandate?.authority_generation], ["授权策略版本", task.mandate?.policy_revision],
      ["授权 ID", task.mandate?.id], ["分派 ID", task.assignment?.id],
    ]} />
    <div className="ops-disclosures">
      <Results {...props} />
      <TaskCollaboration {...props} />
      <Attempts {...props} />
      <Inputs {...props} />
      <details><summary><Icon name="archive" />依赖与版本钉选</summary>
        <section>
          {task.pins?.length ? task.pins.map(pin => <Pin key={pin.dependency_task_id} pin={pin} {...props} />) : <p>没有已登记的依赖。</p>}
        </section>
      </details>
      <details><summary><Icon name="reply" />修复来源</summary>
        <section>
          {task.lineage?.length ? task.lineage.map(link => <Facts key={link.id} rows={[
            ["原任务", link.parent_task_id], ["原任务版本", link.parent_task_revision], ["原提交", link.parent_submission_id],
            ["原验收", link.parent_review_id], ["修复任务", link.child_task_id], ["修复任务授权", link.child_mandate_id],
            ["沿用成果版本", link.artifact_versions?.map(ref => `${ref.artifact_id} / ${ref.version_id}`).join("，")],
          ]} />) : <p>没有修复来源记录。</p>}
        </section>
      </details>
      {!done && <details><summary className="danger"><Icon name="stop" />取消任务并撤销授权</summary>
        <Form onSubmit={data => write.send<Task>(path + "/cancel", "POST", { reason: optional(data, "reason") },
          result => `任务状态：${taskStates[result.status]}。执行资源以终态回执为准。`)}>
          <Field name="reason" label="取消原因" />
          <Submit busy={write.busy} label="确认取消任务" tone="danger" />
        </Form>
      </details>}
    </div>
  </>;
}

const activeAttemptStates = ["starting", "running", "cancel_requested", "unknown"];
const WorktreeReviewDialog = lazy(() => import("./WorktreeReviewDialog"));
const WorktreeDiscardDialog = lazy(() => import("./WorktreeDiscardDialog"));

type OpenWorktreeDialog = { attempt: string; kind: "review" | "discard" };

function Attempts({ context, write, path, task }: TaskProps) {
  const endpoint = path + "/attempts";
  const attempts = usePage<Attempt>(context, endpoint);
  const [worktreeDialog, setWorktreeDialog] = useState<OpenWorktreeDialog>();
  const current = attempts.data?.items.find(item => item.id === task.active_attempt_id);
  const canStart = !task.active_attempt_id || (current && !activeAttemptStates.includes(current.state));
  return <details><summary><Icon name="runs" />执行记录与工作树</summary>
    <section>
      <Data {...attempts}>
        {attempts.data?.items.length ? attempts.data.items.map(attempt => <article key={attempt.id}>
          <Facts rows={[
            ["状态", runStates[attempt.state]], ["任务版本", attempt.task_revision],
            ["工作树状态", attempt.worktree && (attempt.worktree.state === "released" ? "已释放" : activeAttemptStates.includes(attempt.state) ? "使用中" : "已保留")],
            ["取消请求时间", attempt.cancel_requested_at], ["更新时间", attempt.updated_at],
          ]} />
          {(attempt.state === "starting" || attempt.state === "running") && <Form onSubmit={() =>
            write.send(projectPath(context.scope as Scope) + "/attempts/" + id(attempt.id) + "/cancel", "POST", null,
              "取消请求已提交，等待执行终态回执。")}>
            <Submit busy={write.busy} label="请求取消执行" tone="danger" />
          </Form>}
          {attempt.worktree?.state === "active" && <div className="button-row">
            <button type="button" onClick={() => setWorktreeDialog({ attempt: attempt.id, kind: "review" })}>查看变更</button>
          </div>}
          {attempt.worktree?.state === "active" && !activeAttemptStates.includes(attempt.state) && <div className="button-row">
            <Form onSubmit={() =>
              write.send(projectPath(attempt) + "/attempts/" + id(attempt.id) + "/release-worktree", "POST", null,
                "工作树已释放。")}>
              <Submit busy={write.busy} label="安全释放工作树" />
            </Form>
            <button type="button" className="danger" disabled={write.busy}
              onClick={() => setWorktreeDialog({ attempt: attempt.id, kind: "discard" })}>丢弃工作树</button>
          </div>}
          {attempt.worktree?.state === "active" && worktreeDialog?.attempt === attempt.id && worktreeDialog.kind === "review" &&
            <Suspense fallback={<p role="status">正在打开差异…</p>}>
              <WorktreeReviewDialog endpoint={projectPath(attempt) + "/attempts/" + id(attempt.id)}
                running={activeAttemptStates.includes(attempt.state)} context={context} write={write}
                onClose={() => setWorktreeDialog(undefined)} />
            </Suspense>}
          {attempt.worktree?.state === "active" && !activeAttemptStates.includes(attempt.state) &&
            worktreeDialog?.attempt === attempt.id && worktreeDialog.kind === "discard" &&
            <Suspense fallback={<p role="status">正在打开丢弃确认…</p>}>
              <WorktreeDiscardDialog endpoint={projectPath(attempt) + "/attempts/" + id(attempt.id) + "/worktree/discard"}
                context={context} write={write} onClose={() => setWorktreeDialog(undefined)} />
            </Suspense>}
        </article>) : <p>没有执行记录。</p>}
        {attempts.controls}
      </Data>
      {task.status === "open" && canStart && <Form onSubmit={() => {
        const body: AttemptInput = {};
        return write.send<Attempt>(endpoint, "POST", body, result => `执行状态：${runStates[result.state]}。`);
      }}>
        <Submit busy={write.busy} label="启动任务执行" />
      </Form>}
    </section>
  </details>;
}

function Inputs({ context, write, path, task }: TaskProps) {
  const endpoint = path + "/work-inputs";
  const [constraint, setConstraint] = useState("");
  const inputs = usePage<TaskWorkInput>(context, endpoint);
  return <details><summary><Icon name="edit" />工作输入与约束版本</summary>
    <section>
      <Data {...inputs}>
        {inputs.data?.items.length ? inputs.data.items.map(input => <article key={input.id}>
          <p>{input.content}</p>
          <Facts rows={[
            ["原约束", input.before_constraint], ["新约束", input.constraint],
            ["原版本", input.before_revision], ["新版本", input.after_revision], ["任务版本", input.task_revision],
            ["记录时间", input.created_at],
          ]} />
          {input.source_message_id && context.onMessageJump &&
            <button type="button" onClick={() => context.onMessageJump?.({
              project_id: task.project_id, channel_id: task.channel_id, message_id: input.source_message_id!,
            })}>查看补充原话</button>}
          <TechnicalFacts rows={[["输入 ID", input.id], ["来源消息 ID", input.source_message_id]]} />
        </article>) : <p>尚无补充输入。</p>}
        {inputs.controls}
      </Data>
      {task.impacts?.map(impact => <article key={impact.id}><h4>约束变更影响</h4>
        <Facts rows={[["受影响版本", impact.task_revision]]} />
        <TechnicalFacts rows={[
          ["受影响任务", impact.task_id], ["受影响提交", impact.affected_submission_id], ["通知消息", impact.notice_message_id],
        ]} />
      </article>)}
      {task.status === "open" && <Form onSubmit={data => {
        const body: WorkInput = { content: value(data, "content") };
        if (constraint.trim()) {
          body.constraint = constraint.trim();
          body.constraint_mode = value(data, "constraint_mode") === "replace" ? "replace" : "append";
          const limit = value(data, "directory_limit");
          body.directory_limit = limit === "read_only" || limit === "no_access" ? limit : "unchanged";
        }
        return write.send(endpoint, "POST", body, "工作输入已记录。");
      }}>
        <Field name="content" label="补充输入" multiline required />
        <label>任务约束<textarea value={constraint} onChange={event => setConstraint(event.currentTarget.value)} /></label>
        {constraint.trim() && <>
          <Select name="constraint_mode" label="约束处理" options={[["append", "追加约束"], ["replace", "替换当前约束"]]} />
          <Select name="directory_limit" label="目录限制" placeholder="选择目录限制" required options={[["unchanged", "不增加目录限制"], ["read_only", "仅允许读取获准目录"], ["no_access", "禁止访问目录"]]} />
        </>}
        <Submit busy={write.busy} label="提交工作输入" />
      </Form>}
    </section>
  </details>;
}

function Results({ context, write, path, task }: TaskProps) {
  const submissions = usePage<Submission>(context, path + "/submissions");
  const checks = usePage<Verification>(context, path + "/verifications");
  const reviews = usePage<Review>(context, path + "/reviews");
  const current = task.current_submission_id;
  const currentSubmission = submissions.data?.items.find(submission => submission.id === current);
  const terminal = task.status === "accepted" || task.status === "cancelled";
  const [selection, setSelection] = useState<ArtifactVersionSelection>();
  const requiresMemberVerification = task.verification_required && currentSubmission?.submitted_by === "user";
  const canRecordVerification = current && !terminal && (!task.verification_required ||
    (currentSubmission && !requiresMemberVerification));
  return <details><summary><Icon name="decisions" />提交、验证与验收</summary>
    <section aria-label="提交记录">
      <h4>提交记录</h4>
      <Data {...submissions}>
        {submissions.data?.items.length ? submissions.data.items.map(submission => <article key={submission.id}>
          <RecordAuthor members={context.members} id={submission.submitted_by} at={submission.created_at}
            label={submission.id === current ? "当前提交" : "提交人"} />
          <p className="ops-prose">{submission.summary}</p>
          <Facts rows={[["任务版本", submission.task_revision], ["固定成果版本数", submission.artifacts?.length]]} />
          <TechnicalFacts rows={[
            ["提交 ID", submission.id], ["执行 ID", submission.attempt_id],
            ["固定成果版本", submission.artifacts?.map(ref => `${ref.artifact_id} / ${ref.version_id}`).join("，")],
          ]} />
        </article>) : <p>尚无提交。</p>}
        {submissions.controls}
      </Data>
      {task.status === "open" && task.active_attempt_id && <Form onSubmit={data => {
        const artifact = artifactRef(data);
        if (selection && !artifact) return;
        const body: SubmissionInput = {
          attempt_id: task.active_attempt_id as string, summary: value(data, "summary"), artifacts: artifact ? [artifact] : undefined,
        };
        return write.send(path + "/submissions", "POST", body, "结果已提交。");
      }}>
        <Field name="summary" label="提交摘要" multiline required />
        <ArtifactVersionPicker context={context} scope={task} summary="附上成果版本" selection={selection} onSelect={setSelection} />
        <Submit busy={write.busy || Boolean(selection && !selection.version)} label="提交任务结果" />
      </Form>}
    </section>
    <section aria-label="独立验证">
      <h4>独立验证</h4>
      <Data {...checks}>
        {checks.data?.items.length ? checks.data.items.map(check => {
          const status = verificationRequestStatus(check);
          return <article key={check.id}>
            <RecordAuthor members={context.members} id={check.verifier_id} at={check.created_at} label="验证人" />
            <Facts rows={[
              ["验证类型", check.kind], ["请求状态", status], ["结论", status ? undefined : outcomes.find(([key]) => key === check.outcome)?.[1]],
              ["证据", check.evidence], ["任务版本", check.task_revision],
            ]} />
            <TechnicalFacts rows={[["验证 ID", check.id], ["验证人 ID", check.verifier_id], ["对应提交", check.submission_id]]} />
          </article>;
        }) : <p>尚无验证记录。</p>}
        {checks.controls}
      </Data>
      {requiresMemberVerification && !terminal && <p>在「任务内协作」中为当前提交安排成员独立验证。</p>}
      {canRecordVerification && <Form onSubmit={data => {
        const body: VerificationInput = { submission_id: current, kind: value(data, "kind"),
          outcome: value(data, "outcome") as VerificationInput["outcome"], evidence: optional(data, "evidence") };
        return write.send(path + "/verifications", "POST", body, "独立验证已记录。");
      }}>
        <Field name="kind" label="验证方式" required />
        <Select name="outcome" label="验证结论" options={outcomes} />
        {task.verification_required && <p>记录验证结论时，请填写当前提交版本的证据。</p>}
        <Field name="evidence" label="验证证据" multiline />
        <Submit busy={write.busy} label="记录独立验证" />
      </Form>}
    </section>
    <section aria-label="人工验收">
      <h4>人工验收</h4>
      <Data {...reviews}>
        {reviews.data?.items.length ? reviews.data.items.map(review => <article key={review.id}>
          <RecordAuthor members={context.members} id={review.reviewed_by} at={review.created_at} label="验收人" />
          <Facts rows={[
            ["验收结论", <strong data-state={review.outcome}>{review.outcome === "accepted" ? "接纳" : "拒收"}</strong>], ["验收意见", review.reason],
            ["任务版本", review.task_revision], ["修复任务", review.repair_task_id ? "已创建" : undefined],
          ]} />
          <TechnicalFacts rows={[
            ["验收 ID", review.id], ["验收人 ID", review.reviewed_by],
            ["对应提交", review.submission_id], ["关联修复任务", review.repair_task_id],
          ]} />
        </article>) : <p>尚无人工验收。</p>}
        {reviews.controls}
      </Data>
      {current && task.status === "submitted" && <ReviewForm key={current} submission={current} path={path} write={write} />}
    </section>
  </details>;
}

function ReviewForm({ submission, path, write }: { submission: string; path: string; write: Write }) {
  const [rejected, setRejected] = useState(false);
  return <Form onSubmit={data => {
    const body: ReviewInput = { submission_id: submission, outcome: rejected ? "rejected" : "accepted",
      reason: optional(data, "reason"), repair: rejected && data.has("repair") };
    return write.send<Review>(path + "/reviews", "POST", body, result => result.repair_task_id ?
      "验收已记录，修复任务已创建。" : "人工验收已记录。");
  }}>
    <label>人工决定<select value={rejected ? "rejected" : "accepted"} onChange={event => setRejected(event.target.value === "rejected")}>
      <option value="accepted">接纳当前提交</option><option value="rejected">拒收当前提交</option>
    </select></label>
    <Field name="reason" label="验收意见" multiline required={rejected} />
    {rejected && <Check name="repair" label="授权创建关联修复任务" />}
    <Submit busy={write.busy} label="确认人工验收" tone={rejected ? "danger" : "accept"} />
  </Form>;
}

function Pin({ pin, ...props }: TaskProps & { pin: Dependency }) {
  const [opened, setOpened] = useState(false);
  const { task } = props;
  return <article>
    <Facts rows={[
      ["就绪条件", dependencyConditions.find(([key]) => key === pin.ready_when)?.[1]],
      ["固定版本", pin.pin?.version_id ? "成果版本" : pin.pin?.submission_id ? "文字提交" : undefined],
      ["来源任务版本", pin.pin?.task_revision], ["改绑时间", pin.rebound_at],
    ]} />
    <TechnicalFacts rows={[
      ["依赖任务 ID", pin.dependency_task_id], ["来源项目 ID", pin.source_project_id], ["来源频道 ID", pin.source_channel_id],
      ["固定成果 ID", pin.pin?.artifact_id], ["固定版本 ID", pin.pin?.version_id], ["来源提交 ID", pin.pin?.submission_id],
      ["改绑前版本 ID", pin.rebound_from_version_id],
    ]} />
    {(task.status === "open" || task.status === "handover_pending") && <details onToggle={event => {
      if (event.currentTarget.open) setOpened(true);
    }}>
      <summary>改绑依赖版本</summary>
      {opened && <RebindForm key={pin.pin?.submission_id} dependency={pin} {...props} />}
    </details>}
  </article>;
}

function RebindForm({ dependency, context, path, write }: TaskProps & { dependency: Dependency }) {
  const scope = context.scope as Scope;
  const sourceScope = {
    project_id: dependency.source_project_id ?? scope.project_id,
    channel_id: dependency.source_channel_id ?? scope.channel_id,
  };
  const sameScope = sourceScope.project_id === scope.project_id && sourceScope.channel_id === scope.channel_id;
  const tasks = channelPath(sourceScope) + "/tasks";
  const current = dependency.pin;
  const upstreamID = dependency.dependency_task_id;
  const upstream = useRead<TaskDetails>(context, tasks + "/" + id(upstreamID));
  const [source, setSource] = useState(upstreamID);
  const repairs = upstream.data?.lineage?.filter(link => link.parent_task_id === upstreamID &&
    (current ? link.parent_submission_id === current.submission_id : sameScope && link.kind === "repair")) ?? [];
  const sourceID = repairs.some(link => link.child_task_id === source) ? source : upstreamID;
  const submissions = usePage<Submission>(context, tasks + "/" + id(sourceID) + "/submissions");
  const versions = submissionVersions(submissions.data?.items, sameScope).filter(({ pin }) =>
    !current || pin.submission_id !== current.submission_id || pin.artifact_id !== current.artifact_id || pin.version_id !== current.version_id);
  const versionLabel = versions.some(({ pin }) => pin.version_id === "") ? "提交版本" : "成果版本";

  return <Form onSubmit={data => {
    const selection = versions.find(option => option.key === value(data, "dependency_version"));
    if (!selection) return;
    return write.send(path + "/dependencies/" + id(upstreamID) + "/rebind", "POST", selection.pin, "依赖版本已改绑。");
  }}>
    <label>版本来源任务<select value={sourceID} onChange={event => setSource(event.target.value)}>
      <option value={upstreamID}>{upstream.data?.title ?? "原依赖任务"}</option>
      {repairs.map(link => <RepairOption key={link.id} context={context} path={tasks} taskID={link.child_task_id} />)}
    </select></label>
    {upstream.error && <p role="alert">{upstream.error}</p>}
    <Data {...submissions}>
      {versions.length ? <Select key={sourceID} label={`可改绑${versionLabel}`} name="dependency_version"
        options={versions.map(version => [version.key, version.label])} placeholder={`选择${versionLabel}`} required /> :
        <p>此页没有其他可选提交成果。</p>}
      {submissions.controls}
    </Data>
    <Submit busy={write.busy || versions.length === 0} label="确认改绑" />
  </Form>;
}

function RepairOption({ context, path, taskID }: { context: PanelContext; path: string; taskID: string }) {
  const task = useRead<Task>(context, path + "/" + id(taskID));
  return <option value={taskID} disabled={!!task.error}>{task.data?.title ?? "修复任务"}</option>;
}
