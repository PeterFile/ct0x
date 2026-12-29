import { t } from "../../i18n/tasks";
import { useState } from "react";
import { Popover } from "../../ui/Popover";
import { Avatar, AvatarGroup, MemberName } from "../../Avatar";
import { Icon } from "../../Icon";
import type { Member, TaskDetails } from "../../api/types";
import { recipientNames } from "../chat/mentions";
import { MemberProfileTrigger } from "../members/MemberAvatar";
import type { PanelContext } from "./shared";
import { StatusMark, type MarkState } from "./StatusMark";
import { taskStatusMood } from "./task-status";
import type { taskActivity } from "./TaskTimeline";
import { Badge } from "../../ui/Badge";
import { Button } from "../../ui/Button";
import "./task-participants.css";

const participantStates = {
  执行中: "running", 执行失败: "failed", 待执行: "queued", 已接手: "queued", 已交接: "transferred",
  已回报: "completed", 已交付: "completed", 已回交: "transferred", 受阻: "blocked", 待核对: "awaiting_review",
  等待依赖: "queued", 等待子委派: "queued", 未交回: "blocked", 已停止: "stopped",
  已终止: "stopped", 已中断: "stopped", 未启动: "queued", 输出截断: "partial", 取消中: "stopped",
  执行结束: undefined, 负责人: undefined,
} satisfies Record<string, MarkState | undefined>;

function isParticipantState(status: string): status is keyof typeof participantStates {
  return Object.hasOwn(participantStates, status);
}

export type ParticipantEntry = {
  id: string;
  member?: Member;
  name?: string;
  role: string;
  status: string;
  mark?: MarkState;
};

export type TaskParticipantsProps = {
  task: TaskDetails;
  context: PanelContext;
  activity: ReturnType<typeof taskActivity>;
};

function inNestedOverlay(target: EventTarget | null) {
  return target instanceof Element && !!target.closest('.member-popup, .context-menu, [data-member-popup-sub="true"], dialog');
}

export function buildParticipants(
  activity: ReturnType<typeof taskActivity>,
  context: PanelContext,
  task: TaskDetails,
): ParticipantEntry[] {
  if (!activity.members.size) return [];
  const roster = new Map(context.members.map(member => [member.id, member]));
  const names = recipientNames(context.members);
  const ownerId = task.assignee_member_id;
  const entries = Array.from(activity.members, ([id, status]): ParticipantEntry => {
    const member = roster.get(id);
    const known = isParticipantState(status);
    return {
      id,
      member,
      name: member ? names.get(id)?.recipient : undefined,
      role: id === ownerId ? t("负责人") : t("协作成员"),
      status: known ? t(status) : status,
      mark: known ? participantStates[status] : undefined,
    };
  });
  if (ownerId) {
    const ownerIndex = entries.findIndex(entry => entry.id === ownerId);
    if (ownerIndex > 0) {
      const [owner] = entries.splice(ownerIndex, 1);
      entries.unshift(owner);
    }
  }
  return entries;
}

export function TaskParticipants({ activity, context, task }: TaskParticipantsProps) {
  const entries = buildParticipants(activity, context, task);
  const [openTaskId, setOpenTaskId] = useState<string | null>(null);
  const open = openTaskId === task.id && entries.length > 0;

  if (!entries.length) return null;

  const mood = taskStatusMood(task);

  return <div className="task-participants" role="group" aria-label={t("参与成员")}>
    <Popover portal aria-label={t("参与成员")} className="participant-popover" align="start" width={268} gap={6} arrow={false}
      initialFocus="panel" open={open} onOpenChange={next => setOpenTaskId(next ? task.id : null)} isNestedOverlay={inNestedOverlay}
      trigger={
        <button type="button" className="participant-stack-trigger" aria-label={t("查看参与成员，共 {0} 人", entries.length)}>
          <AvatarGroup people={entries.map(({ id, member, name }) => ({
            id,
            name: open ? undefined : name ?? t("成员不可见"),
            kind: member ? "member" : "system",
            mood: member ? mood : undefined,
            once: member ? task.id : undefined,
          }))} />
        </button>
      }>
      {({ close }) => <>
        <div className="participant-popover-header">
          <div className="participant-popover-title">
            <h4>{t("参与成员")}</h4>
            <Badge size="sm">{entries.length}</Badge>
          </div>
          <Button
            type="button"
            variant="icon" className="participant-popover-close"
            aria-label={t("关闭参与成员列表")}
            onClick={close}
          >
            <Icon name="close" size={14} />
          </Button>
        </div>
        <ul className="participant-popover-list">
          {entries.map(entry => {
            const detail = entry.status === entry.role ? "" : " " + entry.status;
            if (!entry.member) {
              return <li key={entry.id} className="participant-popover-item participant-popover-item-missing">
                <span className="participant-avatar participant-avatar-missing" aria-hidden="true">
                  <Avatar id={entry.id} size={22} kind="system" />
                  {entry.mark && <StatusMark state={entry.mark} />}
                </span>
                <span className="task-member-missing">{t("{0} 成员不可见{1}", entry.role, detail)}</span>
              </li>;
            }
            const name = entry.name ?? (entry.member.name || t("成员"));
            const statusText = entry.status === entry.role ? "" : entry.status;
            return <li key={entry.id} className="participant-popover-item">
              <MemberProfileTrigger member={entry.member} label={entry.role + " " + name + detail}>
                <span className="participant-avatar">
                  <Avatar id={entry.id} size={22} />
                  {entry.mark && <StatusMark state={entry.mark} />}
                </span>
                <span className="participant-popover-identity">
                  <MemberName id={entry.id}>{name}</MemberName>
                  <span className="participant-popover-meta">
                    <span>{entry.role}</span>
                    {statusText && <span className="participant-popover-status">{statusText}</span>}
                  </span>
                </span>
              </MemberProfileTrigger>
            </li>;
          })}
        </ul>
      </>}
    </Popover>
  </div>;
}
