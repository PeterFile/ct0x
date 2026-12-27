import { useLayoutEffect, useMemo, useRef, useState } from "react";
import { createPortal } from "react-dom";
import { Icon } from "../../Icon";
import { sameDependencies } from "../../api/client";
import type { Task, TaskDependencyInput, TaskDependencyWarning, TaskDetails, TaskGraph, TaskGraphNode, TaskRestoreInput } from "../../api/types";
import { Button } from "../../ui/Button";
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
    上游任务{warnings.map(item => `「${item.title}」`).join("、")}已重开。本任务沿用原结论，不会自动重跑。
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
  const [open, setOpen] = useState(false);
  const trigger = useRef<HTMLButtonElement>(null);
  const waiting = task.status === "waiting_dependencies" || task.status === "dependency_failed";
  const path = channelPath(context.scope!);
  const read = useRead<TaskGraph>(context, open || waiting ? path + "/task-graph" : undefined, "retain");
  const graph = useMemo(() => indexTasks(read.data?.nodes ?? []), [read.data]);
  const current = graph.tasks.get(task.id);
  const pending = current && waiting ? blockers(current, graph) : [];
  const failed = task.status === "dependency_failed";
  const names = pending.slice(0, 2).map(item => `「${item.title}」${failed ? taskStatusLabel(item) : ""}`).join("、") +
    (pending.length > 2 ? `等 ${pending.length} 项` : "");
  return <div className="task-dependencies">
    <Button type="button" variant="link" aria-haspopup="dialog" aria-expanded={open} ref={trigger}
      onClick={() => setOpen(true)}>任务依赖图</Button>
    {names && <span>{failed
      ? `${names}。可在图中恢复任务或调整依赖。`
      : `正在等待${names}完成。`}</span>}
    {waiting && !open && <Data {...read} label="前置任务">{null}</Data>}
    {task.status === "blocked" && !task.pause_state && <span>任务自身受阻，请查看子区中的执行记录。</span>}
    {!context.readOnly && task.status === "failed" && task.active_attempt_id && <span>可在依赖图中重试本任务。</span>}
    {!context.readOnly && task.status === "stopped" && task.cancelled_at && task.assignee_member_id &&
      <span>可在依赖图中恢复本任务。</span>}
    <ReopenNotice warnings={task.warnings} />
    {open && <DependencyDialog context={context} task={task} write={write} graph={graph} read={read}
      onClose={() => { setOpen(false); trigger.current?.focus({ preventScroll: true }); }} />}
  </div>;
}

function DependencyDialog({ context, task, write, graph, read, onClose }: Props & {
  graph: Graph; read: ReturnType<typeof useRead<TaskGraph>>; onClose: () => void;
}) {
  const dialog = useRef<HTMLDialogElement>(null);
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
  useLayoutEffect(() => { dialog.current?.showModal(); }, []);

  function close() {
    if (write.busy) return;
    if (draft) setDiscard(true);
    else dialog.current?.close();
  }

  function choose(id: string) {
    if (feedback) write.dismiss();
    select(id);
  }

  async function save() {
    if (!draft || stale || cycle || locked || read.loading || !editable) return;
    const result = await write.send<Task>(path + "/dependencies", "PUT", draft, "依赖已保存", read.retry);
    if (result) edit(undefined);
  }

  const restore: TaskRestoreInput | undefined = current?.status === "failed" && current.active_attempt_id
    ? { active_attempt_id: current.active_attempt_id }
    : current?.status === "stopped" && current.cancelled_at && current.assignee_member_id
      ? { cancelled_at: current.cancelled_at } : undefined;

  return createPortal(<dialog className="ui-dialog task-graph-dialog" ref={dialog} aria-label="任务依赖图"
    onClose={() => { if (feedback) write.dismiss(); onClose(); }}
    onCancel={event => { event.preventDefault(); close(); }}
    onKeyDown={event => {
      if (event.key !== "Escape") return;
      event.stopPropagation();
      event.preventDefault();
      if (event.nativeEvent.isComposing || event.nativeEvent.keyCode === 229) return;
      if (discard) setDiscard(false);
      else close();
    }}
    onClick={event => { if (event.target === event.currentTarget) close(); }}>
    <header className="ui-dialog-header">
      <h2>任务依赖图</h2>
      <Button variant="icon" type="button" aria-label="关闭任务依赖图" disabled={write.busy} onClick={close}>
        <Icon name="close" size={16} />
      </Button>
    </header>
    <div className="ui-dialog-body" aria-busy={read.loading}>
      <Data {...read} label="任务依赖图">
        {current ? <div className="dependency-layout">
          <div className="dependency-branch">
            <label>查看任务
              <Select aria-label="查看任务" value={selected} onChange={event => choose(event.target.value)} disabled={write.busy || !!draft}>
                {read.data?.nodes.map(node => <option key={node.id} value={node.id}>{node.title}</option>)}
              </Select>
            </label>
            <p>箭头从前置任务指向下游任务</p>
            <TaskDependencyMap graph={graph} selected={selected} disabled={write.busy || !!draft} onSelect={choose} />
          </div>
          <div className="dependency-editor">
            <h3>{current.title}</h3>
            <p>{taskStatusLabel(current)}</p>
            <ReopenNotice warnings={current.warnings} />
            {restore && !context.readOnly && <>
              <p>{current.status === "failed" ? "原负责人将重试这项任务。" : "恢复后由原负责人继续工作。"}</p>
              <Button type="button" variant="primary" disabled={locked || read.loading}
                onClick={() => void write.send<Task>(path + "/restore", "POST", restore, "已提交恢复请求", read.retry)}>
                {current.status === "failed" ? "重试任务" : "恢复任务"}
              </Button>
            </>}
            {current.status === "blocked" && <p>任务自身受阻，请在子区查看交付情况。</p>}
            <h4>前置任务</h4>
            {editable ? <>
              <DependencyChoices key={selected} nodes={(read.data?.nodes ?? []).filter(item => item.id !== selected)}
                selected={choices} disabled={locked || stale || discard} descendants={descendants} onChange={depends_on => {
                  if (feedback) write.dismiss();
                  const expected = draft?.expected ?? current.depends_on;
                  edit(sameDependencies(depends_on, expected) ? undefined : { expected, depends_on });
                }} />
              {cycle && <p role="alert">这些任务会形成环，请移除下游任务。</p>}
              {draft && !stale && !cycle && <p>{choices.every(id => graph.tasks.get(id)?.status === "completed")
                ? "保存后任务可立即开始。" : "全部前置任务完成后自动开始。"}</p>}
            </> : <>
              {current.depends_on.length ? current.depends_on.map(parent => <Button key={parent} type="button"
                disabled={write.busy || !!draft} variant="link" onClick={() => choose(parent)}>
                {graph.tasks.get(parent)?.title}
              </Button>) : <p>没有前置任务</p>}
              <p>{context.readOnly ? "频道已归档，依赖只读。" : "当前任务不能更改前置任务。"}</p>
            </>}
            {stale && <p role="alert">任务或依赖已变更。请取消编辑后再核对。</p>}
          </div>
        </div> : <p role="alert">依赖图中找不到此任务，请重新打开任务详情。</p>}
      </Data>
    </div>
    {feedback && <div className="dependency-feedback" ref={context.feedbackSlot}>{!context.feedbackSlot && write.feedback}</div>}
    {(editable || draft) && <footer className="ui-dialog-footer">
      {discard ? <>
        <span>放弃未保存的依赖修改？</span>
        <Button variant="secondary" type="button" onClick={() => setDiscard(false)}>继续编辑</Button>
        <Button type="button" variant="destructive" onClick={() => dialog.current?.close()}>放弃修改</Button>
      </> : <>
        {draft && <Button type="button" variant="ghost" disabled={write.busy} onClick={() => edit(undefined)}>取消编辑</Button>}
        <Button type="button" variant="primary" onClick={() => void save()}
          disabled={!draft || !editable || stale || cycle || locked || read.loading}>保存依赖</Button>
      </>}
    </footer>}
  </dialog>, document.body);
}
