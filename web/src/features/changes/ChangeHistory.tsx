import { useLayoutEffect, useRef } from "react";
import { Avatar, MemberName } from "../../Avatar";
import { formatDateTime } from "../../ui/format";
import { Data } from "../../ui/ReadState";
import type { RunChanges } from "../../api/types";
import { projectPath, query, usePage, type PanelContext } from "../operations/shared";
import { ChangeSummary } from "./ChangeSummary";
import { ChangeLinks } from "./ChangeLinks";
import "./history.css";

type Props = { context: PanelContext };

export function ProjectChanges({ context }: Props) {
  return <History key={context.changesAccessRevision} context={context} />;
}

function History({ context }: Props) {
  const scope = context.scope!;
  const path = query(projectPath(scope) + "/changes", { limit: "10" });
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
  const runs = data?.items.filter(run => run.project_id === scope.project_id && run.channel_id && run.run_id && run.files?.length) ?? [];
  return <section className="change-history" aria-label="项目变更记录" ref={list} tabIndex={-1}>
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
            <time dateTime={run.created_at}>{formatDateTime(run.created_at)}</time>
          </header>
          <p className="change-history-channel">#{run.channel_name || run.channel_id} · {run.task_title || run.task_id || "主频道"}</p>
          <ChangeSummary run={run} onLocate={locate} placement="project" />
          <ChangeLinks run={run} onLocate={locate} />
        </article>;
      })}
    </Data>
    {controls}
    {page.nextFailed && before && <button type="button" className="button-link" disabled={page.loading}
      onClick={page.first}>回到第一页</button>}
  </section>;
}
