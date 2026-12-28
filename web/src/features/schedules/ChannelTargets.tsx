import { useEffect, useId, useReducer, useState } from "react";
import { channelPath, projectPath } from "../../api/client";
import { validId } from "../../api/directChats";
import { useCatalog, useQuery } from "../../api/queries";
import type { ChannelScheduleTarget } from "../../api/schedules";
import type { Channel, Member, Task, TaskDetails } from "../../api/types";
import { AlertBanner } from "../../ui/Alert";
import { Button } from "../../ui/Button";
import { Select } from "../../ui/Select";
import { Textarea } from "../../ui/Textarea";
import { recipientNames } from "../chat/mentions";
import { taskStates, taskStatusLabel } from "../operations/task-status";
import type { ScheduleChoices } from "./ScheduleEditor";

type Kind = ChannelScheduleTarget["kind"];
type Draft = {
  projectId?: string;
  channelId?: string;
  memberId?: string;
  taskId?: string;
  assignmentId?: string;
  botId?: string;
};

export const channelTargets = [
  { value: "channel", label: "发送到已有频道" },
  { value: "new_channel", label: "每次新开频道" },
  { value: "subarea", label: "追加到已有任务子区" },
  { value: "new_subarea", label: "每次新开任务子区" },
] as const;

const attachment = /\/api\/v1\/(?:direct-chats\/[^/\s]+|projects\/[^/\s]+\/channels\/[^/\s]+)\/attachments\/[^/\s]+\/content/;

function openTask(task: Task) {
  return Object.hasOwn(taskStates, task.status) && task.status !== "completed" && task.status !== "stopped" &&
    !task.pause_state && !task.cancelled_at && !task.completed_at && !!task.assignee_member_id;
}

function sameAssignment(detail: TaskDetails, task: Task, memberId: string) {
  const { assignment, mandate } = detail;
  return openTask(detail) && !detail.handover_pending && !detail.retry_executor_switch &&
    detail.id === task.id && detail.revision === task.revision &&
    detail.project_id === task.project_id && detail.channel_id === task.channel_id &&
    detail.assignee_member_id === memberId && assignment?.status === "active" && validId(assignment.id) &&
    assignment.project_id === task.project_id && assignment.channel_id === task.channel_id &&
    assignment.task_id === task.id && assignment.member_id === memberId && !assignment.ended_at &&
    mandate?.status === "active" && validId(mandate.id) && assignment.mandate_id === mandate.id &&
    mandate.project_id === task.project_id && mandate.channel_id === task.channel_id &&
    mandate.task_id === task.id && mandate.task_revision === task.revision && mandate.assignee_member_id === memberId;
}

export function useChannelTarget(kind: Kind | undefined, choices: ScheduleChoices) {
  const [drafts, setDrafts] = useState<Partial<Record<Kind, Draft>>>({});
  const [messages, setMessages] = useState<Record<string, string>>({});
  const [revision, refresh] = useReducer(n => n + 1, 0);
  const readError = useId();
  const draft = kind && drafts[kind];
  const { projectId = "", channelId = "", memberId = "", taskId = "", assignmentId, botId = "" } = draft ?? {};
  const projects = choices.projects?.filter(item => validId(item.id) && !item.archived_at && (kind !== "new_channel" || !item.unassigned));
  const project = projects?.find(item => item.id === projectId);
  const fresh = kind === "new_channel";
  const existingTask = kind === "subarea";
  const bots = choices.bots?.filter(item => validId(item.id) && (!project || item.workspace_id === project.workspace_id));
  const bot = fresh && bots?.find(item => item.id === botId);
  const channelList = useCatalog<Channel>(project && !fresh ? projectPath(project.id) + "/channels" : "", revision);
  const channels = channelList.data?.filter(item => validId(item.id) && item.project_id === projectId && !item.archived_at);
  const channel = channels?.find(item => item.id === channelId);
  const path = channel ? channelPath({ project_id: projectId, channel_id: channel.id }) : "";
  const memberList = useCatalog<Member>(path && path + "/members", revision);
  const taskList = useCatalog<Task>(existingTask && path ? path + "/tasks" : "", revision);
  const members = memberList.data?.filter(item => validId(item.id) && item.project_id === projectId &&
    item.channel_id === channelId && item.status === "active" && (!item.task_id || existingTask));
  const tasks = taskList.data?.filter(item => validId(item.id) && item.project_id === projectId &&
    item.channel_id === channelId && openTask(item) && members?.some(member =>
      member.id === item.assignee_member_id && (!member.task_id || member.task_id === item.id)));
  const task = tasks?.find(item => item.id === taskId && item.assignee_member_id === memberId);
  const member = members?.find(item => item.id === memberId && (!item.task_id || item.task_id === taskId));
  const detail = useQuery<TaskDetails>(task && path ? path + "/tasks/" + encodeURIComponent(task.id) : "", revision);
  const currentAssignment = task && detail.data && sameAssignment(detail.data, task, memberId) ? detail.data.assignment?.id : undefined;
  const loading = !projects || (fresh ? !choices.bots : !!project && channelList.revision !== revision) ||
    !!channel && (memberList.revision !== revision || existingTask && taskList.revision !== revision) ||
    !!task && (!("revision" in detail) || detail.revision !== revision);
  const error = choices.projectError || (fresh ? choices.botError : channelList.error || memberList.error || taskList.error || detail.error);

  useEffect(() => {
    if (!kind || !draft || assignmentId || !currentAssignment || error || loading) return;
    setDrafts(previous => ({ ...previous, [kind]: { ...draft, assignmentId: currentAssignment } }));
  }, [kind, draft, assignmentId, currentAssignment, error, loading]);

  const dirty = !!Object.keys(drafts).length || Object.values(messages).some(Boolean);
  if (!kind) return { dirty };

  function update(next: Draft) {
    if (kind) setDrafts({ ...drafts, [kind]: next });
  }

  const key = [kind, projectId, channelId, memberId, taskId, botId].join("/");
  const message = messages[key] ?? "";
  const content = message.trim();
  const hasAttachment = attachment.test(content);
  const assigned = currentAssignment && (!assignmentId || assignmentId === currentAssignment) ? currentAssignment : undefined;
  const ready = fresh ? !!bot : !!member && !!channel && (!existingTask || !!assigned);
  const names = recipientNames(members ?? []);
  const recipient = member && names.get(member.id)?.recipient;
  let target: ChannelScheduleTarget | undefined;
  if (project && !loading && !error && ready && content && !hasAttachment) {
    const common = { project_id: projectId, content };
    if (kind === "new_channel") target = { ...common, kind, bot_id: botId };
    else if (kind === "subarea") {
      if (assigned) target = { ...common, kind, channel_id: channelId, task_id: taskId, member_id: memberId, assignment_id: assigned };
    } else target = { ...common, kind, channel_id: channelId, member_id: memberId };
  }

  const projectField = <label>执行项目<Select value={projectId} onChange={event => update({ projectId: event.target.value })}>
    <option value="">选择项目</option>
    {projectId && !project && <option value={projectId} disabled>原项目暂不可用</option>}
    {projects?.map(item => <option key={item.id} value={item.id}>{item.name}</option>)}
  </Select></label>;

  const fields = <>
    {fresh ? <label>执行 Bot<Select value={botId} onChange={event => update({ projectId, botId: event.target.value })}>
      <option value="">选择 Bot</option>
      {botId && !bot && <option value={botId} disabled>原 Bot 暂不可用</option>}
      {bots?.map(item => <option key={item.id} value={item.id}>{item.name} · {item.role}</option>)}
    </Select></label> : <div className="schedule-fields">
      <label>频道<Select value={channelId} disabled={!project || !channels} onChange={event => {
        const next = channels?.find(item => item.id === event.target.value);
        update({ projectId, channelId: next?.id, memberId: kind === "channel" ? next?.default_chat_member_id : undefined });
      }}>
        <option value="">选择频道</option>
        {channelId && !channel && <option value={channelId} disabled>原频道暂不可用</option>}
        {channels?.map(item => <option key={item.id} value={item.id}>{item.name}</option>)}
      </Select></label>
      {existingTask ? <label>任务子区<Select value={task && (assigned || loading || error) ? taskId : ""} disabled={!channel || !tasks || !members} onChange={event => {
        const next = tasks?.find(item => item.id === event.target.value);
        update({ projectId, channelId, taskId: next?.id, memberId: next?.assignee_member_id });
      }}>
        <option value="">{taskId && !assigned && !loading && !error ? "请重新选择任务子区" : "选择可追加的任务"}</option>
        {tasks?.map(item =>
          <option key={item.id} value={item.id}>{item.title} · {taskStatusLabel(item)}</option>)}
      </Select></label> : <label>{kind === "channel" ? "收件人" : "任务负责人"}<Select value={memberId}
        disabled={!channel || !members} onChange={event => update({ projectId, channelId, memberId: event.target.value })}>
        <option value="">选择频道成员</option>
        {memberId && !member && <option value={memberId} disabled>原成员暂不可用</option>}
        {members?.map(item => <option key={item.id} value={item.id}>
          {names.get(item.id)?.shared ? names.get(item.id)?.label : item.name + (item.role ? " · " + item.role : "")}
        </option>)}
      </Select></label>}
    </div>}
    <div className="schedule-target">
      {error ? <AlertBanner id={readError} size="sm" variant="warning" title={`执行目标读取失败，${error}`} /> :
        loading ? <p role="status">正在读取执行目标…</p> :
        !projects?.length ? <p role="status">暂无可用项目，请先创建项目。</p> :
        fresh && !bots?.length ? <p role="status">暂无 Bot，请先到「Bot 管理」新建。</p> :
        !fresh && project && !channels?.length ? <p role="status">该项目暂无可用频道，可选择每次新开频道。</p> :
        channel && !members?.length ? <p role="status">该频道暂无可用成员。</p> :
        existingTask && detail.data?.retry_executor_switch ? <p role="alert">该任务有待重试的执行器切换，请先到子区处理。</p> :
        existingTask && taskId && !assigned ? <p role="alert">任务或负责人授权已变化，请重新选择任务子区。</p> :
        existingTask && channel && !tasks?.length ? <p role="status">该频道暂无已指派且可追加的任务。</p> :
        fresh ? <p>每次执行都会在所选项目新建频道，邀请{bot ? "「" + bot.name + "」" : "所选 Bot"}并发送消息。</p> :
        existingTask ? <p>{recipient && task ? "追加给当前负责人「" + recipient + "」。" : "只列出已指派且未暂停的任务。"}
          {task?.status === "waiting_dependencies" || task?.status === "dependency_failed" ? "前置任务完成后才能执行。" : ""}
          负责人或授权变化后将停止投递。</p> :
        kind === "new_subarea" ? <p>每次执行都会新建任务子区，指派给{recipient ? "「" + recipient + "」" : "所选成员"}并开始执行。</p> :
        <p>{recipient ? "只发送给「" + recipient + "」，频道默认成员变化时不会改派。" : "选择一名频道成员接收消息。"}</p>}
      <Button variant="link" size="sm" aria-describedby={error ? readError : undefined} onClick={() => { refresh(); choices.refresh(); }}>
        {error ? "重新读取" : "刷新执行目标"}
      </Button>
    </div>
    <Textarea label={existingTask ? "追加内容" : kind === "new_subarea" ? "任务内容" : "频道消息"} minRows={3}
      disabled={!ready} value={message} onValueChange={text => setMessages({ ...messages, [key]: text })}
      error={hasAttachment && "定时工作不能复用附件链接，请移除后再创建。"}
      hint="执行时可能产生模型费用。请勿填写密钥。" />
  </>;
  return { dirty, target, projectField, fields };
}
