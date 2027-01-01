import { useLayoutEffect, useRef, useState } from "react";
import type { RunChanges } from "../../api/types";
import { Avatar, MemberName } from "../../Avatar";
import { t } from "../../i18n/remote";
import { Button } from "../../ui/Button";
import { formatDateTime } from "../../ui/format";
import { Data } from "../../ui/ReadState";
import { SegmentedControl } from "../../ui/SegmentedControl";
import { projectPath, query, usePage, type PanelContext } from "../operations/shared";
import { ChangeSummary } from "./ChangeSummary";
import { LiveChangesPanel } from "./LiveChangesPanel";

type Props = { context: PanelContext };

export function ProjectChanges({ context }: Props) {
  const [view, setView] = useState<"live" | "history">("live");
  const ticket = context.focusedChange?.ticket;
  useLayoutEffect(() => {
    if (ticket !== undefined) setView("live");
  }, [ticket]);
  return <>
    <SegmentedControl compact label={t("变更")} value={view} onChange={setView} items={[
      { value: "live", label: t("工作区") }, { value: "history", label: t("历史记录") },
    ]} />
    {view === "history" ? <ChangeHistory key={context.changesAccessRevision} context={context} /> :
      <LiveChangesPanel key={context.changesAccessRevision} context={context} />}
  </>;
}

export function ChangeHistory({ context, taskId }: Props & { taskId?: string }) {
  const scope = context.scope!;
  const path = query(projectPath(scope) + "/changes", {
    channel_id: taskId ? scope.channel_id : undefined, task_id: taskId, limit: "10",
  });
  const page = usePage<RunChanges>(context, path);
  const list = useRef<HTMLElement>(null);
  const previous = useRef(page.before);
  useLayoutEffect(() => {
    if (page.before === previous.current) return;
    previous.current = page.before;
    list.current?.focus();
    list.current?.scrollIntoView?.({ block: "start" });
  }, [page.before]);
  const runs = page.data?.items.filter(run => run.project_id === scope.project_id && run.channel_id && run.run_id && run.files?.length &&
    (!taskId || (run.channel_id === scope.channel_id && run.task_id === taskId)));
  return <section className="change-history" aria-label={taskId ? t("任务变更记录") : t("项目变更记录")} ref={list} tabIndex={-1}>
    <Data {...page} data={runs} label={t("变更")} empty={t("本页暂无可见的文件变更")}>
      {runs?.map(run => {
        const { project_id, channel_id, member_id, member_name, trigger_message_id, reply_message_id } = run;
        const locate = context.onMessageJump && channel_id
          ? (message_id: string) => context.onMessageJump?.({ project_id, channel_id, message_id }) : undefined;
        return <article key={run.run_id}>
          <header className="ops-author">
            <Avatar id={member_id} size={24} />
            <MemberName id={member_id} distinguish>{member_name || t("未命名成员")}</MemberName>
            <time dateTime={run.created_at}>{formatDateTime(run.created_at)}</time>
          </header>
          {taskId ? <p className="change-history-path">{run.files[0].path}
            {run.files.length > 1 && <span>{t("另有 {0} 个文件", run.files.length - 1)}</span>}</p> :
            <p>#{run.channel_name || t("频道")} {run.task_title || (run.task_id ? t("任务") : t("主频道"))}</p>}
          <ChangeSummary run={run} onLocate={locate} placement={taskId ? undefined : "project"} />
          {locate && (reply_message_id || trigger_message_id) && <div className="ops-actions">
            <span aria-hidden="true">{t("定位")}</span>
            {reply_message_id && <Button size="xs" variant="ghost" aria-label={t("定位成员消息")}
              onClick={() => locate(reply_message_id)}>{t("成员消息")}</Button>}
            {trigger_message_id && <Button size="xs" variant="ghost" aria-label={t("定位触发消息")}
              onClick={() => locate(trigger_message_id)}>{t("触发消息")}</Button>}
          </div>}
        </article>;
      })}
    </Data>
    {page.controls}
    {page.nextFailed && page.firstControl}
  </section>;
}
