import { t } from "../../i18n/tasks";
import { useId, useLayoutEffect, useRef, useSyncExternalStore } from "react";
import { Disclosure } from "../../ui/Accordion";
import { AlertBanner } from "../../ui/Alert";
import { Button } from "../../ui/Button";
import { Dialog } from "../../ui/Dialog";
import { pendingWrites } from "../../api/client";
import type { SubareaInput, Task } from "../../api/types";
import { recipientNames } from "../chat/mentions";
import { SelectField, Submit } from "../../ui/FormControls";
import { Input } from "../../ui/Input";
import { Textarea } from "../../ui/Textarea";
import { PeoplePicker } from "./PeoplePicker";
import { channelPath, memberOptions, type PanelContext, type Write } from "./shared";
import { TaskBudgetField, taskBudgetUSD } from "./TaskBudgetField";
import { TaskDependencyField } from "./TaskDependencyField";
import { TaskRepositoryField, useTaskRepositories } from "./TaskRepositoryField";
import { summarizeTaskSourceTitle, TaskSourceLink, TaskSourcePicker } from "./TaskSources";
import { hasTaskContent, type TaskDraft, type TaskDrafts } from "./task-draft";

export function CreateTaskForm({ context, write, path, drafts, onSelect }: {
  context: PanelContext; write: Write; path: string; drafts: TaskDrafts; onSelect: (id?: string) => void;
}) {
  const draft = useSyncExternalStore(drafts.subscribe, () => drafts.items.get(path)) ?? { title: "" };
  const form = useRef<HTMLFormElement>(null);
  const discard = useRef<HTMLDialogElement>(null);
  const discardTrigger = useRef<HTMLButtonElement>(null);
  const keep = useRef<HTMLButtonElement>(null);
  const goal = useRef<HTMLInputElement>(null);
  const composing = useRef(false);
  const target = useId();
  const assignee = draft.assignee_member_id;
  const people = context.members.filter(member => !member.task_id && member.status === "active");
  const members = memberOptions(people);
  const person = assignee && recipientNames(people).get(assignee);
  const missing = !!assignee && !person;
  const unavailable = context.loadingMembers ? t("正在核对成员…") : t("原成员不可用");
  const owner = person ? person.recipient : missing ? unavailable : t("频道默认接话人");
  const repositories = useTaskRepositories(context.taskProject, path, context.request, draft);
  const budget = taskBudgetUSD(draft.budgetUSD);
  const canSubmit = !!draft.title.trim() && !missing && !context.readOnly && !repositories.blocked && budget !== null;
  const waiting = !!draft.depends_on?.length;
  const body: SubareaInput = {
    title: draft.title.trim(), description: draft.description?.trim() || undefined,
    kind: draft.kind ?? "general", assignee_member_id: assignee || undefined,
    depends_on: waiting ? draft.depends_on : undefined,
    repository_ids: draft.repository_ids,
    initial_budget_usd: budget ?? undefined,
  };
  const sent = JSON.stringify(body);
  const pending = pendingWrites().filter(item => item.path === path && item.method === "POST");
  const same = pending.some(item => JSON.stringify(item.body) === sent);
  const summary = [draft.description?.trim() && t("已填说明"), draft.kind === "coding" && t("编码"), missing && unavailable].filter(Boolean).join(" ");

  useLayoutEffect(() => {
    const panel = form.current?.closest<HTMLElement>(".task-panel > .ops, #channel-context");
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

  async function submit() {
    if (write.busy || !canSubmit || composing.current || discard.current?.open) return;
    change({ submitted: sent });
    const result = await write.send<Task>(path, "POST", body, task => t("子区已创建 {0}", task.title));
    if (result && drafts.clear(path, body) && form.current) onSelect(result.id);
  }

  return <form className="task-create" ref={form} onBlur={event => {
    const field = event.target;
    const entry = drafts.items.get(path);
    if (entry && (field instanceof HTMLInputElement || field instanceof HTMLTextAreaElement) && field.name &&
      field.selectionStart !== null && field.selectionEnd !== null) {
      entry.cursor = { field: field.name, start: field.selectionStart, end: field.selectionEnd };
    }
  }} onCompositionStart={() => { composing.current = true; }} onCompositionEnd={() => { composing.current = false; }}
    onSubmit={event => { event.preventDefault(); void submit(); }}>
    <div className="task-create-goal">
      <div className="ws-field">
        <div><label htmlFor={target}>{t("任务目标")}</label> <small>{t("必填")}</small></div>
        <Input id={target} ref={goal} name="title" value={draft.title} required placeholder={t("要完成什么？")}
          onChange={event => change({ title: event.target.value })} />
      </div>
      <TaskSourceLink context={context} source={draft.source} />
      <TaskSourcePicker context={context} draft={draft} change={change} onPick={({ id, sequence, content }) => {
        const next: Partial<TaskDraft> = {
          title: summarizeTaskSourceTitle(content), source: { id, sequence }, sourceOpen: false, preview: undefined, before: undefined,
        };
        if (!draft.description?.trim()) next.description = content.trim();
        change(next);
        goal.current?.focus();
      }} />
      <div className="task-create-hint">
        <span>{t("负责人 {0}", owner)}</span>
        <span>{waiting ? t("前置任务全部完成后自动开始") : t("创建后在子区开始工作")}</span>
      </div>
    </div>
    <Disclosure variant="plain" className="task-create-options" open={!!draft.showOptions}
      onOpenChange={showOptions => change({ showOptions, submitted: draft.submitted })}
      label={<><span>{t("说明、类型和负责人")}</span>{!draft.showOptions && summary && <small>{summary}</small>}</>}>
      <div className="task-create-options-body">
        <Textarea label={t("说明与约束")} name="description" value={draft.description ?? ""} onChange={event => change({ description: event.target.value })} />
        <SelectField name="kind" label={t("任务类型")} options={[["general", t("通用")], ["coding", t("编码")]]} selected={draft.kind ?? "general"}
          onChange={kind => change({ kind: kind === "coding" ? "coding" : "general" })} />
        <small>{draft.repository_ids?.length ? t("选仓任务需要支持系统沙箱的执行器。可逐仓审阅和合回改动。") :
          t("独立工作树用于分开编辑。文件和命令权限由 CLI 管理。")}</small>
        <PeoplePicker people={people} name="assignee_member_id" label={t("负责成员")} selected={assignee ?? ""} placeholder={t("频道默认接话人")}
          options={missing ? [[assignee!, unavailable], ...members] : members}
          onChange={id => change({ assignee_member_id: id })} />
      </div>
    </Disclosure>
    <TaskRepositoryField choices={repositories} disabled={write.busy} onChange={repository_ids =>
      change({ repository_ids, showOptions: draft.showOptions || (!!repository_ids && !assignee && !context.taskProject?.defaultMemberID) })} />
    <TaskDependencyField path={channelPath(context.scope!)} request={context.request} revision={context.revision}
      selected={draft.depends_on ?? []} disabled={write.busy} onChange={depends_on => change({ depends_on })} />
    {!context.readOnly && <TaskBudgetField value={draft.budgetUSD} disabled={write.busy} onChange={budgetUSD => change({ budgetUSD })} />}
    {missing && !context.loadingMembers && <AlertBanner variant="danger" size="sm"
      title={t("负责成员已不可用，请在「说明、类型和负责人」中重新选择或改用频道默认接话人。")} />}
    {!write.busy && pending.length > 0 && <p role="status" className="task-create-pending">
      {same ? t("原请求尚未确认，可原样重试。可在「写入待确认」中核对。") : t("本频道有待确认的创建请求。使用当前草稿将另建子区。可在「写入待确认」中核对。")}
    </p>}
    <div className="button-row task-create-actions">
      {hasTaskContent(draft) && <Button ref={discardTrigger} type="button" variant="ghost" className="task-discard-trigger" disabled={write.busy} onClick={() => {
        discard.current?.showModal();
        keep.current?.focus();
      }}>{t("丢弃草稿")}</Button>}
      {!draft.title.trim() && <small>{t("请填写任务目标")}</small>}
      <Submit busy={write.busy || !canSubmit} label={same && !write.busy
        ? waiting ? t("重试创建并等待前置") : t("重试创建并开始")
        : waiting ? t("创建并等待前置") : t("创建并开始")} primary />
    </div>
    <Dialog ref={discard} tone="danger" title={t("丢弃任务草稿？")} aria-label={t("丢弃任务草稿")} closeLabel={t("关闭丢弃草稿")}
      description={context.taskChannelName
        ? t("只清除「{0}」频道的任务草稿。丢弃后无法恢复。聊天草稿将保留。", context.taskChannelName)
        : t("只清除本频道的任务草稿。丢弃后无法恢复。聊天草稿将保留。")} busy={write.busy}
      onCancel={event => { if (composing.current) event.preventDefault(); }}
      onKeyDown={event => { if (event.key === "Escape" && composing.current) event.preventDefault(); }}
      onClose={() => { discardTrigger.current?.focus({ preventScroll: true }); }}
      footer={<>
        <Button variant="secondary" ref={keep} disabled={write.busy} onClick={() => discard.current?.close()}>{t("继续编辑")}</Button>
        <Button variant="destructive" disabled={write.busy} onClick={() => {
          discard.current?.close();
          drafts.clear(path);
          onSelect();
        }}>{t("确认丢弃")}</Button>
      </>} />
  </form>;
}
