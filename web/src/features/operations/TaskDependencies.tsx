import { t } from "../../i18n/tasks";
import { useMemo, useState } from "react";
import { createPortal } from "react-dom";
import { Icon } from "../../Icon";
import { sameDependencies } from "../../api/client";
import type { Task, TaskDependencyInput, TaskDependencyWarning, TaskDetails, TaskGraph, TaskGraphNode, TaskRestoreInput } from "../../api/types";
import { Button } from "../../ui/Button";
import { DialogSurface, useDialogEntry, useDialogExit } from "../../ui/Dialog";
import { Data } from "../../ui/ReadState";
import { Select } from "../../ui/Select";
import { channelPath, id, useRead, type PanelContext, type Write } from "./shared";
import { DependencyChoices } from "./TaskDependencyField";
import { downstream, indexTasks, TaskDependencyMap } from "./TaskDependencyMap";
import { taskStatusLabel } from "./task-status";
import "./task-dependencies.css";

type Props = { context: PanelContext; task: TaskDetails; write: Write };
type Graph = ReturnType<typeof indexTasks>;

function ReopenNotice({ warnings }: { warnings?: TaskDependencyWarning[] }) {
  if (!warnings?.length) return null;
  return <p role="status" className="dependency-warning">
    {t("上游任务{0}已重开。本任务沿用原结论，不会自动重跑。", warnings.map(item => t("「{0}」", item.title)).join(t("、")))}
  </p>;
}

function blockers(task: TaskGraphNode, graph: Graph) {
  const failed = task.status === "dependency_failed";
  const ids = new Set(task.depends_on);
  const results: TaskGraphNode[] = [];
  for (const id of ids) {
    const node = graph.tasks.get(id);
    if (!node || node.status === "completed") continue;
    if (failed && node.status !== "failed" && node.status !== "stopped") {
      for (const parent of node.depends_on) ids.add(parent);
    } else {
      results.push(node);
    }
  }
  return results;
}

export function TaskDependencies({ task, context, write }: Props) {
  const [trigger, setTrigger, key] = useDialogEntry<HTMLButtonElement>();
  const open = !!trigger;
  const waiting = task.status === "waiting_dependencies" || task.status === "dependency_failed";
  const path = channelPath(context.scope!);
  const read = useRead<TaskGraph>(context, open || waiting ? path + "/task-graph" : undefined, "retain");
  const graph = useMemo(() => indexTasks(read.data?.nodes ?? []), [read.data]);
  const current = graph.tasks.get(task.id);
  const pending = current && waiting ? blockers(current, graph) : [];
  const failed = task.status === "dependency_failed";
  const titles = pending.slice(0, 2).map(item => failed
    ? t("「{0}」{1}", item.title, taskStatusLabel(item))
    : t("「{0}」", item.title)).join(t("、"));
  const names = pending.length > 2 ? t("{0}等 {1} 项", titles, pending.length) : titles;
  return <div className="task-dependencies">
    <Button type="button" variant="link" aria-haspopup="dialog" aria-expanded={open}
      onClick={event => {
        if (open && !waiting) read.retry();
        setTrigger(event.currentTarget);
      }}>{t("任务依赖图")}</Button>
    {names && <span>{failed
      ? t("{0}。可在图中恢复任务或调整依赖。", names)
      : t("正在等待{0}完成。", names)}</span>}
    {waiting && !open && <Data {...read} label={t("前置任务")}>{null}</Data>}
    {task.status === "blocked" && !task.pause_state && <span>{t("任务自身受阻，请查看子区中的执行记录。")}</span>}
    {!context.readOnly && task.status === "failed" && task.active_attempt_id && <span>{t("可在依赖图中重试本任务。")}</span>}
    {!context.readOnly && task.status === "stopped" && task.cancelled_at && task.assignee_member_id &&
      <span>{t("可在依赖图中恢复本任务。")}</span>}
    <ReopenNotice warnings={task.warnings} />
    {trigger && <DependencyDialog key={key} trigger={trigger} context={context} task={task} write={write} graph={graph} read={read}
      onClose={() => setTrigger(undefined)} />}
  </div>;
}

function DependencyDialog({ context, task, write, graph, read, trigger, onClose }: Props & {
  graph: Graph; read: ReturnType<typeof useRead<TaskGraph>>; trigger: HTMLButtonElement; onClose: () => void;
}) {
  const dialog = useDialogExit(onClose);
  const [selected, select] = useState(task.id);
  const [draft, edit] = useState<TaskDependencyInput>();
  const current = graph.tasks.get(selected);
  const choices = draft?.depends_on ?? current?.depends_on ?? [];
  const path = channelPath(context.scope!) + "/tasks/" + id(selected);
  const stale = !!draft && (!current?.editable || !sameDependencies(current.depends_on, draft.expected));
  const locked = write.busy || !!read.error || !!context.readOnly;
  const editable = current?.editable && !context.readOnly;
  const descendants = useMemo(() => downstream(graph, selected), [graph, selected]);
  const cycle = choices.some(parent => descendants.has(parent));
  const [discard, setDiscard] = useState(false);
  const feedback = write.path === path + "/dependencies" || write.path === path + "/restore";

  function close() {
    if (write.busy) return;
    if (draft) setDiscard(true);
    else dialog.onDismiss();
  }

  function choose(id: string) {
    if (feedback) write.dismiss();
    select(id);
  }

  async function save() {
    if (!draft || stale || cycle || locked || read.loading || !editable) return;
    const result = await write.send<Task>(path + "/dependencies", "PUT", draft, t("依赖已保存"), read.retry);
    if (result) edit(undefined);
  }

  const restore: TaskRestoreInput | undefined = current?.status === "failed" && current.active_attempt_id
    ? { active_attempt_id: current.active_attempt_id }
    : current?.status === "stopped" && current.cancelled_at && current.assignee_member_id
      ? { cancelled_at: current.cancelled_at } : undefined;

  return createPortal(<DialogSurface {...dialog} className="ui-dialog task-graph-dialog" aria-label={t("任务依赖图")}
    trigger={trigger} busy={write.busy} onDismiss={close}
    onClose={() => { if (feedback) write.dismiss(); }}
    onKeyDown={event => {
      if (event.key !== "Escape") return;
      event.preventDefault();
      if (discard) setDiscard(false);
      else close();
    }}>
    <header className="ui-dialog-header">
      <h2>{t("任务依赖图")}</h2>
      <Button variant="icon" type="button" aria-label={t("关闭任务依赖图")} disabled={write.busy} onClick={close}>
        <Icon name="close" size={16} />
      </Button>
    </header>
    <div className="ui-dialog-body" aria-busy={read.loading}>
      <Data {...read} label={t("任务依赖图")}>
        {current ? <div className="dependency-layout">
          <div className="dependency-branch">
            <label>{t("查看任务")}
              <Select aria-label={t("查看任务")} value={selected} onChange={event => choose(event.target.value)} disabled={write.busy || !!draft}>
                {read.data?.nodes.map(node => <option key={node.id} value={node.id}>{node.title}</option>)}
              </Select>
            </label>
            <p>{t("箭头从前置任务指向下游任务")}</p>
            <TaskDependencyMap graph={graph} selected={selected} disabled={write.busy || !!draft} onSelect={choose} />
          </div>
          <div className="dependency-editor">
            <h3>{current.title}</h3>
            <p>{taskStatusLabel(current)}</p>
            <ReopenNotice warnings={current.warnings} />
            {restore && !context.readOnly && <>
              <p>{current.status === "failed" ? t("原负责人将重试这项任务。") : t("恢复后由原负责人继续工作。")}</p>
              <Button type="button" variant="primary" disabled={locked || read.loading}
                onClick={() => void write.send<Task>(path + "/restore", "POST", restore, t("已提交恢复请求"), read.retry)}>
                {current.status === "failed" ? t("重试任务") : t("恢复任务")}
              </Button>
            </>}
            {current.status === "blocked" && <p>{t("任务自身受阻，请在子区查看交付情况。")}</p>}
            <h4>{t("前置任务")}</h4>
            {editable ? <>
              <DependencyChoices key={selected} nodes={(read.data?.nodes ?? []).filter(item => item.id !== selected)}
                selected={choices} disabled={locked || stale || discard} descendants={descendants} onChange={depends_on => {
                  if (feedback) write.dismiss();
                  const expected = draft?.expected ?? current.depends_on;
                  edit(sameDependencies(depends_on, expected) ? undefined : { expected, depends_on });
                }} />
              {cycle && <p role="alert">{t("这些任务会形成环，请移除下游任务。")}</p>}
              {draft && !stale && !cycle && <p>{choices.every(id => graph.tasks.get(id)?.status === "completed")
                ? t("保存后任务可立即开始。") : t("全部前置任务完成后自动开始。")}</p>}
            </> : <>
              {current.depends_on.length ? current.depends_on.map(parent => <Button key={parent} type="button"
                disabled={write.busy || !!draft} variant="link" onClick={() => choose(parent)}>
                {graph.tasks.get(parent)?.title}
              </Button>) : <p>{t("没有前置任务")}</p>}
              <p>{context.readOnly ? t("频道已归档，依赖只读。") : t("当前任务不能更改前置任务。")}</p>
            </>}
            {stale && <p role="alert">{t("任务或依赖已变更。请取消编辑后再核对。")}</p>}
          </div>
        </div> : <p role="alert">{t("依赖图中找不到此任务，请重新打开任务详情。")}</p>}
      </Data>
    </div>
    {feedback && <div className="dependency-feedback" ref={context.feedbackSlot}>{!context.feedbackSlot && write.feedback}</div>}
    {(editable || draft) && <footer className="ui-dialog-footer">
      {discard ? <>
        <span>{t("放弃未保存的依赖修改？")}</span>
        <Button variant="secondary" type="button" onClick={() => setDiscard(false)}>{t("继续编辑")}</Button>
        <Button type="button" variant="destructive" disabled={write.busy} onClick={dialog.onDismiss}>{t("放弃修改")}</Button>
      </> : <>
        {draft && <Button type="button" variant="ghost" disabled={write.busy} onClick={() => edit(undefined)}>{t("取消编辑")}</Button>}
        <Button type="button" variant="primary" onClick={() => void save()}
          disabled={!draft || !editable || stale || cycle || locked || read.loading}>{t("保存依赖")}</Button>
      </>}
    </footer>}
  </DialogSurface>, document.body);
}
