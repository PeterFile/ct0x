import { t } from "../../i18n/remote";
import { useRef, useState, useSyncExternalStore } from "react";
import { channelPath, pendingWrites, request, subscribeJournal } from "../../api/client";
import { eventRevision, type Changes } from "../../api/events";
import { useCatalog, useQuery } from "../../api/queries";
import type { Member, Scope, Task, TaskDetails, TaskInput } from "../../api/types";
import { Disclosure } from "../../ui/Accordion";
import { Button } from "../../ui/Button";
import { SelectField } from "../../ui/FormControls";
import { Input } from "../../ui/Input";
import { Data } from "../../ui/ReadState";
import { formatShortDateTime } from "../../ui/format";
import { TaskMark } from "../operations/StatusMark";
import { StopTaskDialog } from "../operations/StopTask";
import { memberOptions, useWrite, type Write } from "../operations/shared";
import { taskStatusLabel } from "../operations/task-status";

type Props = {
  scope: Scope; changes: Changes; revision: number; refresh: () => void; online: boolean; readOnly?: boolean;
};

export function RemoteTasks({ scope, changes, revision, refresh, online, readOnly }: Props) {
  const [selected, select] = useState("");
  const [title, setTitle] = useState("");
  const [assignee, assign] = useState("");
  const channel = channelPath(scope);
  const path = channel + "/tasks";
  const current = revision + Math.max(eventRevision(changes, "task", scope), eventRevision(changes, "turn", scope),
    eventRevision(changes, "decision", scope));
  const tasks = useCatalog<Task>(path, current);
  const roster = revision + eventRevision(changes, "member", scope);
  const members = useCatalog<Member>(channel + "/members", roster);
  const people = memberOptions((members.data ?? []).filter(member => !member.task_id && channelPath(member) === channel));
  const write = useWrite(request, refresh);
  const input: TaskInput = { title: title.trim(), kind: "general", assignee_member_id: assignee };
  const creating = useSyncExternalStore(subscribeJournal, () => pendingWrites().some(item => {
    const body = item.body as TaskInput | undefined;
    return item.method === "POST" && item.path === path && body?.title === input.title &&
      body.assignee_member_id === assignee && (body.kind ?? "general") === input.kind;
  }));
  const disabled = !online || write.busy || !!readOnly;
  const ready = !disabled && !creating && !members.error && members.revision === roster &&
    !!input.title && people.some(([id]) => id === assignee);
  async function create() {
    if (!ready) return;
    const result = await write.send<Task>(path, "POST", input, t("任务已创建，等待主机执行。"));
    if (result) {
      setTitle("");
      select(result.id);
    }
  }

  return <>
    {!readOnly && <form className="remote-task-form" onSubmit={event => { event.preventDefault(); void create(); }}>
      <Input label={t("任务目标")} value={title} required placeholder={t("要完成什么？")} disabled={write.busy} onValueChange={setTitle} />
      <Data data={members.data} error={members.error} label={t("负责成员")} retry={refresh}>
        <SelectField label={t("负责成员")} name="assignee_member_id" options={people} selected={assignee} onChange={assign}
          required placeholder={people.length ? t("请选择成员") : t("频道暂无可用成员")} />
      </Data>
      {creating && !write.busy && <p role="status">{t("创建任务的写入待确认。")}</p>}
      <Button type="submit" variant="primary" disabled={!ready}>{t("创建并启动")}</Button>
    </form>}
    {write.feedback}
    <Data data={tasks.data} error={tasks.error} label={t("任务")} retry={refresh} empty={t("暂无任务")}>
      {tasks.data?.filter(task => channelPath(task) === channel).map(task => <Disclosure key={task.id}
        open={selected === task.id} onOpenChange={open => select(open ? task.id : "")}
        label={<div className="remote-task-label"><TaskMark task={task} /><span>{task.title}</span>
          <time dateTime={task.created_at}>{formatShortDateTime(task.created_at)}</time></div>}>
        {selected === task.id && <TaskActions path={path + "/" + encodeURIComponent(task.id)} revision={current}
          disabled={disabled || !!tasks.error || tasks.revision !== current} readOnly={readOnly}
          members={members.data} write={write} refresh={refresh} />}
      </Disclosure>)}
    </Data>
  </>;
}

function TaskActions({ path, revision, disabled, readOnly, members, write, refresh }: {
  path: string; revision: number; disabled: boolean; readOnly?: boolean; members?: Member[]; write: Write; refresh: () => void;
}) {
  const details = useQuery<TaskDetails>(path, revision);
  const [stop, setStop] = useState(false);
  const trigger = useRef<HTMLButtonElement>(null);
  const pending = useSyncExternalStore(subscribeJournal, () => pendingWrites().some(item => item.path.startsWith(path + "/")));
  const busy = disabled || pending || !!details.error || details.revision !== revision;
  const task = details.data;
  const matches = (value: Task) => !!value?.id && channelPath(value) + "/tasks/" + encodeURIComponent(value.id) === path;
  if (task && !matches(task)) return <p role="alert">{t("任务详情与所选任务不符。")}</p>;
  const active = !readOnly && task && task.status !== "completed" && task.status !== "stopped";
  function pause(paused: boolean) {
    if (!task || busy) return;
    const label = paused ? t("暂停") : t("恢复");
    void write.send<Task>(path + (paused ? "/pause" : "/resume"), "POST", {}, {
      target: task.title, action: label, receipt: taskStatusLabel,
    }, refresh);
  }
  return <Data data={details.data} error={details.error} label={t("任务详情")} retry={refresh}>
    {task && <div className="remote-task-details">
      <div>{taskStatusLabel(task)}</div>
      <p>{members?.find(member => member.id === task.assignee_member_id)?.name ?? (task.assignee_member_id || t("尚未指定负责人"))}</p>
      {task.handover_pending && <p>{t("等待指定接手成员")}</p>}
      {task.description && <p>{task.description}</p>}
      {task.cancel_reason && <p>{t("停止原因　{0}", task.cancel_reason)}</p>}
      {pending && !write.busy && <p role="status">{t("此任务的写入待确认。")}</p>}
      {active && <div className="remote-action-row">
        {task.startable && !task.pause_state && <Button variant="primary" size="sm" disabled={busy}
          onClick={() => void write.send(path + "/attempts", "POST", {}, t("已请求启动任务。"), refresh)}>{t("启动任务")}</Button>}
        {task.assignee_member_id && !task.handover_pending && task.pause_state !== "requested" && <Button variant="secondary" size="sm" disabled={busy}
          onClick={() => pause(!task.pause_state)}>{task.pause_state ? t("恢复") : t("暂停")}</Button>}
        <Button ref={trigger} variant="outline" size="sm" disabled={busy} onClick={() => setStop(true)}>{t("停止")}</Button>
        <StopTaskDialog open={stop} task={task} path={path} write={write} refreshing={busy}
          returnFocusRef={trigger} onClose={() => setStop(false)} />
      </div>}
    </div>}
  </Data>;
}
