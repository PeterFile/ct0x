import { useLayoutEffect, useRef, useState } from "react";
import { Avatar, MemberName } from "../../Avatar";
import { Icon } from "../../Icon";
import { formatDateTime } from "../../ui/format";
import type { RunChanges } from "../../api/types";
import { Data, projectPath, query, usePage, type PanelContext } from "../operations/shared";
import { ChangeSummary } from "./ChangeSummary";
import "./history.css";

type Props = { context: PanelContext };

export function ProjectChanges({ context }: Props) {
  return <History key={context.changesAccessRevision} context={context} />;
}

export function TaskChanges({ context, taskId, ref }: Props & { taskId: string; ref?: React.Ref<HTMLDetailsElement> }) {
  const [open, setOpen] = useState(false);
  return <details ref={ref} onToggle={event => setOpen(event.currentTarget.open)}>
    <summary><Icon name="changes" />任务变更</summary>
    {open && <History key={context.changesAccessRevision} context={context} taskId={taskId} />}
  </details>;
}

function History({ context, taskId }: Props & { taskId?: string }) {
  const scope = context.scope!;
  const path = query(projectPath(scope) + "/changes", {
    channel_id: taskId ? scope.channel_id : undefined, task_id: taskId, limit: "10",
  });
  const [retry, setRetry] = useState(0);
  const { data, error, controls, before } = usePage<RunChanges>({ ...context, revision: context.revision + retry }, path);
  const list = useRef<HTMLElement>(null);
  const previous = useRef(before);
  useLayoutEffect(() => {
    if (before === previous.current) return;
    previous.current = before;
    list.current?.focus();
    list.current?.scrollIntoView?.({ block: "start" });
  }, [before]);
  const runs = data?.items.filter(run => run.project_id === scope.project_id && run.channel_id && run.files.length &&
    (!taskId || (run.channel_id === scope.channel_id && run.task_id === taskId)));
  return <section className="change-history" aria-label={taskId ? "任务变更记录" : "项目变更记录"} ref={list} tabIndex={-1}>
    <Data data={data} error={error}>
      {!runs?.length && <p className="ops-empty"><Icon name="changes" size={30} />暂无可见的文件变更。</p>}
      {runs?.map(run => {
        const { project_id, channel_id, reply_message_id, trigger_message_id } = run;
        const locate = context.onMessageJump && channel_id
          ? (message_id: string) => context.onMessageJump?.({ project_id, channel_id, message_id }) : undefined;
        return <article key={run.run_id}>
          <header className="ops-author">
            <Avatar id={run.member_id} size={28} />
            <MemberName id={run.member_id} distinguish>{run.member_name || run.member_id}</MemberName>
            <time dateTime={run.created_at} title={run.created_at}>{formatDateTime(run.created_at)}</time>
          </header>
          {taskId ? <p className="change-history-path">{run.files[0].path}{run.files.length > 1 && " 等"}</p> :
            <p className="muted">#{run.channel_name || run.channel_id} · {run.task_title || run.task_id || "主频道"}</p>}
          <ChangeSummary run={run} onLocate={locate} />
          {locate && <div className="ops-actions">
            {reply_message_id && <button type="button" onClick={() => locate(reply_message_id)}>定位成员消息</button>}
            {trigger_message_id && <button type="button" onClick={() => locate(trigger_message_id)}>定位触发消息</button>}
          </div>}
        </article>;
      })}
    </Data>
    {error && <button type="button" onClick={() => setRetry(n => n + 1)}>重新读取变更</button>}
    {controls}
  </section>;
}
