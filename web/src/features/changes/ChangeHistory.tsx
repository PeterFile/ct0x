import { useLayoutEffect, useRef, useState } from "react";
import { Avatar, MemberName } from "../../Avatar";
import { Icon } from "../../Icon";
import { formatDateTime } from "../../ui/format";
import type { RunChanges } from "../../api/types";
import { Data, projectPath, query, usePage, type PanelContext } from "../operations/shared";
import { ChangeSummary } from "./ChangeSummary";
import { ChangeLinks } from "./ChangeLinks";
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
  const page = usePage<RunChanges>(context, path);
  const { data, controls, before } = page;
  const list = useRef<HTMLElement>(null);
  const previous = useRef(before);
  useLayoutEffect(() => {
    if (before === previous.current) return;
    previous.current = before;
    list.current?.focus();
    list.current?.scrollIntoView?.({ block: "start" });
  }, [before]);
  const runs = data?.items.filter(run => run.project_id === scope.project_id && run.channel_id && run.run_id && run.files?.length &&
    (!taskId || (run.channel_id === scope.channel_id && run.task_id === taskId))) ?? [];
  return <section className="change-history" aria-label={taskId ? "任务变更记录" : "项目变更记录"} ref={list} tabIndex={-1}>
    <Data {...page} label="变更">
      {!runs.length && !page.loading && !page.error && <p className="ops-empty" role="status">本页暂无可见的文件变更。</p>}
      {runs.map(run => {
        const { project_id, channel_id, member_id, member_name } = run;
        const name = member_name?.trim();
        const others = name ? runs.filter(other => other.member_name?.trim() === name && other.member_id !== member_id) : [];
        const short = member_id.slice(-6);
        const suffix = others.length && (others.some(other => other.member_id.endsWith(short)) ? member_id : short);
        const locate = context.onMessageJump && channel_id
          ? (message_id: string) => context.onMessageJump?.({ project_id, channel_id, message_id }) : undefined;
        return <article key={run.run_id}>
          <header className="ops-author">
            <Avatar id={member_id} size={24} />
            <MemberName id={member_id} distinguish={!!name && !suffix}>
              {name ? member_name : member_id}{suffix ? " · " + suffix : ""}
            </MemberName>
            <time dateTime={run.created_at} title={run.created_at}>{formatDateTime(run.created_at)}</time>
          </header>
          {taskId ? <p className="change-history-path">{run.files[0].path}
            {run.files.length > 1 && <span>另有 {run.files.length - 1} 个文件</span>}</p> :
            <p className="change-history-channel">#{run.channel_name || run.channel_id} · {run.task_title || run.task_id || "主频道"}</p>}
          <ChangeSummary run={run} onLocate={locate} placement={taskId ? undefined : "project"} />
          <ChangeLinks run={run} onLocate={locate} />
        </article>;
      })}
    </Data>
    {controls}
    {page.nextFailed && before && <button type="button" className="button-link" disabled={page.loading}
      onClick={page.first}>回到第一页</button>}
  </section>;
}
