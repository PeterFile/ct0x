import { t } from "../../i18n/schedules";
import { useEffect, useId, useReducer, useState } from "react";
import { channelPath, projectPath } from "../../api/client";
import { validId } from "../../api/directChats";
import { useCatalog, useQuery } from "../../api/queries";
import type { ChannelScheduleTarget } from "../../api/schedules";
import type { Channel, Member, Task, TaskDetails } from "../../api/types";
import { AlertBanner } from "../../ui/Alert";
import { Select, type SelectOption } from "../../ui/Select";
import { Textarea } from "../../ui/Textarea";
import { recipientNames } from "../chat/mentions";
import { taskStates, taskStatusLabel } from "../operations/task-status";
import { LabelTip } from "./RuleFields";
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

export function scheduleRecipients(members: Member[]) {
  const names = new Map(recipientNames(members));
  const counts = new Map<string, number>();
  for (const member of members) {
    const entry = names.get(member.id);
    if (!entry?.shared || !entry.recipient.endsWith(" " + member.id)) continue;
    const label = [entry.name, member.role].filter(Boolean).join(" ");
    const order = (counts.get(label) ?? 0) + 1;
    counts.set(label, order);
    names.set(member.id, { ...entry, recipient: t("{0}（第 {1} 位）", label, order) });
  }
  return names;
}

function openTask(task: Task) {
  return Object.hasOwn(taskStates, task.status) && task.status !== "completed" && task.status !== "stopped" &&
    !task.pause_state && !task.cancelled_at && !task.completed_at && !!task.assignee_member_id;
}

export function sameAssignment(detail: TaskDetails, memberId: string, task: Task = detail) {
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

export function useChannelTarget(kind: Kind | undefined, choices: ScheduleChoices, original?: ChannelScheduleTarget) {
  const [drafts, setDrafts] = useState<Partial<Record<Kind, Draft>>>({});
  const [messages, setMessages] = useState<Record<string, string>>({});
  const [revision, refresh] = useReducer(n => n + 1, 0);
  const readError = useId();
  const draft = original ? {
    projectId: original.project_id, botId: original.bot_id,
    channelId: "channel_id" in original ? original.channel_id : undefined,
    memberId: "member_id" in original ? original.member_id : undefined,
    taskId: original.kind === "subarea" ? original.task_id : undefined,
    assignmentId: original.kind === "subarea" ? original.assignment_id : undefined,
  } : kind && drafts[kind];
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
  const currentAssignment = task && detail.data && sameAssignment(detail.data, memberId, task) ? detail.data.assignment?.id : undefined;
  const loading = !projects || (fresh ? !choices.bots : !!project && channelList.revision !== revision) ||
    !!channel && (memberList.revision !== revision || existingTask && taskList.revision !== revision) ||
    !!task && (!("revision" in detail) || detail.revision !== revision);
  const error = choices.projectError || (fresh ? choices.botError : channelList.error || memberList.error || taskList.error || detail.error);

  useEffect(() => {
    if (!kind || !draft || original || assignmentId || !currentAssignment || error || loading) return;
    setDrafts(previous => ({ ...previous, [kind]: { ...draft, assignmentId: currentAssignment } }));
  }, [kind, draft, original, assignmentId, currentAssignment, error, loading]);

  useEffect(() => {
    if (!kind || loading) return;
    function check() {
      if (!document.hidden) refresh();
    }
    window.addEventListener("focus", check);
    document.addEventListener("visibilitychange", check);
    return () => {
      window.removeEventListener("focus", check);
      document.removeEventListener("visibilitychange", check);
    };
  }, [kind, loading]);

  const dirty = !!Object.keys(drafts).length || Object.values(messages).some(Boolean);
  if (!kind) return { dirty };

  function update(next: Draft) {
    if (kind) setDrafts({ ...drafts, [kind]: next });
  }

  const key = [kind, projectId, channelId, memberId, taskId, botId].join("/");
  const message = messages[key] ?? original?.content ?? "";
  const content = message.trim();
  const hasAttachment = attachment.test(content);
  const assigned = currentAssignment && (!original && !assignmentId || assignmentId === currentAssignment) ? currentAssignment : undefined;
  const ready = fresh ? !!bot : !!member && !!channel && (!existingTask || !!assigned);
  const names = scheduleRecipients(members ?? []);
  const recipient = member && names.get(member.id)?.recipient;
  let target: ChannelScheduleTarget | undefined;
  if (project && !loading && !error && ready && content && !hasAttachment) {
    const common = { project_id: projectId, content };
    if (kind === "new_channel") target = { ...common, kind, bot_id: botId };
    else if (kind === "subarea") {
      if (assigned) target = { ...common, kind, channel_id: channelId, task_id: taskId, member_id: memberId, assignment_id: assigned };
    } else target = { ...common, kind, channel_id: channelId, member_id: memberId };
  }

  const projectOptions: SelectOption[] = [
    { value: "", label: t("选择项目") },
    ...(projectId && !project ? [{ value: projectId, label: t("原项目暂不可用"), disabled: true }] : []),
    ...(projects?.map(item => ({ value: item.id, label: item.name })) ?? []),
  ];

  const botOptions: SelectOption[] = [
    { value: "", label: t("选择 Bot") },
    ...(botId && !bot ? [{ value: botId, label: t("原 Bot 暂不可用"), disabled: true }] : []),
    ...(bots?.map(item => ({ value: item.id, label: item.name, description: item.role })) ?? []),
  ];

  const channelOptions: SelectOption[] = [
    { value: "", label: t("选择频道") },
    ...(channelId && !channel ? [{ value: channelId, label: t("原频道暂不可用"), disabled: true }] : []),
    ...(channels?.map(item => ({ value: item.id, label: item.name })) ?? []),
  ];

  const taskOptions: SelectOption[] = [
    { value: "", label: taskId && !assigned && !loading && !error ? t("请重新选择任务子区") : t("选择可追加的任务") },
    ...(tasks?.map(item => ({ value: item.id, label: item.title, description: taskStatusLabel(item) })) ?? []),
  ];

  const memberOptions: SelectOption[] = [
    { value: "", label: t("选择频道成员") },
    ...(memberId && !member ? [{ value: memberId, label: t("原成员暂不可用"), disabled: true }] : []),
    ...(members?.map(item => {
      const display = names.get(item.id);
      return { value: item.id, label: display?.recipient ?? t("原成员暂不可用"), description: display?.shared ? undefined : item.role };
    }) ?? []),
  ];

  const messageTip = t("执行时可能产生模型费用。请勿填写密钥。");
  const projectField = <label>{t("执行项目")}<Select value={projectId} disabled={!!original} options={projectOptions}
    onChange={event => update({ projectId: event.target.value })} /></label>;

  const fields = <>
    <div className="schedule-fields">
      {projectField}
      {fresh ? <label>{t("执行 Bot")}<Select value={botId} disabled={!!original} options={botOptions}
        onChange={event => update({ projectId, botId: event.target.value })} /></label> : <>
        <label>{t("频道")}<Select value={channelId} disabled={!!original || !project || !channels} options={channelOptions}
          onChange={event => {
            const next = channels?.find(item => item.id === event.target.value);
            update({ projectId, channelId: next?.id, memberId: kind === "channel" ? next?.default_chat_member_id : undefined });
          }} /></label>
        {existingTask ? <label className="schedule-full">{t("任务子区")}<Select value={task && (assigned || loading || error) ? taskId : ""}
          disabled={!!original || !channel || !tasks || !members} options={taskOptions} onChange={event => {
            const next = tasks?.find(item => item.id === event.target.value);
            update({ projectId, channelId, taskId: next?.id, memberId: next?.assignee_member_id });
          }} /></label> : <label className="schedule-full">{kind === "channel" ? t("收件人") : t("任务负责人")}<Select value={memberId}
          disabled={!!original || !channel || !members} options={memberOptions}
          onChange={event => update({ projectId, channelId, memberId: event.target.value })} /></label>}
      </>}
    </div>
    <div className="schedule-target">
      {error ? <AlertBanner id={readError} size="sm" variant="warning" title={t("执行目标读取失败，{0}", error)}
        action={{ label: t("重新读取"), describedBy: readError, onClick: () => { refresh(); choices.refresh(); } }} /> :
        loading ? <p role="status">{t("正在读取执行目标…")}</p> :
        !projects?.length ? <p role="status">{t("暂无可用项目，请先创建项目。")}</p> :
        fresh && !bots?.length ? <p role="status">{t("请先在侧栏的 Bot 页签新建。")}</p> :
        !fresh && project && !channels?.length ? <p role="status">{t("该项目暂无可用频道，可选择每次新开频道。")}</p> :
        channel && !members?.length ? <p role="status">{t("该频道暂无可用成员。")}</p> :
        existingTask && detail.data?.retry_executor_switch ? <AlertBanner size="sm" variant="warning" title={t("该任务正在等待切换执行工具，请先到子区处理。")} /> :
        existingTask && taskId && !assigned ? <AlertBanner size="sm" variant="warning" title={t("任务或负责人授权已变化，请重新选择任务子区。")} /> :
        existingTask && channel && !tasks?.length ? <p role="status">{t("该频道暂无已指派且可追加的任务。")}</p> :
        fresh ? <p>{t("每次执行都会在所选项目新建频道，邀请{0}并发送消息。", bot ? t("「{0}」", bot.name) : t("所选 Bot"))}</p> :
        existingTask ? <p>{recipient && task ? t("追加给当前负责人「{0}」。", recipient) : t("只列出已指派且未暂停的任务。")}
          {task?.status === "waiting_dependencies" || task?.status === "dependency_failed" ? t("前置任务完成后才能执行。") : ""}
          {t("负责人或授权变化后将停止投递。")}</p> :
        kind === "new_subarea" ? <p>{t("每次执行都会新建任务子区，指派给{0}并开始执行。", recipient ? t("「{0}」", recipient) : t("所选成员"))}</p> :
        <p>{recipient ? t("只发送给「{0}」，频道默认成员变化时不会改派。", recipient) : t("选择一名频道成员接收消息。")}</p>}
    </div>
    <Textarea label={<LabelTip label={existingTask ? t("追加内容") : kind === "new_subarea" ? t("任务内容") : t("频道消息")} tip={messageTip} />}
      aria-description={messageTip} minRows={2}
      disabled={!ready} value={message} onValueChange={text => setMessages({ ...messages, [key]: text })}
      error={hasAttachment && t("定时工作不能复用附件链接，请移除后再创建。")} />
  </>;
  return { dirty: original ? message !== original.content : dirty, target, fields, botId: member?.bot_id };
}
