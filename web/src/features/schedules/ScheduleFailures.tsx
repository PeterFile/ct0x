import { useLayoutEffect, useReducer, useRef, useState } from "react";
import { query, request } from "../../api/client";
import { useQuery } from "../../api/queries";
import { failuresPath, type ScheduleFailure } from "../../api/schedules";
import type { Page } from "../../api/types";
import { Icon } from "../../Icon";
import { Button } from "../../ui/Button";
import { EmptyState } from "../../ui/EmptyState";
import { timestamp } from "../../ui/format";
import { CursorPagination } from "../../ui/Pagination";
import { Data } from "../../ui/ReadState";
import { Select } from "../../ui/Select";
import { useWrite } from "../operations/shared";

export function ScheduleFailures({ onPlan }: { onPlan: (id: string) => void }) {
  const filter = useRef<HTMLSelectElement>(null);
  const [state, setState] = useState("open");
  const [revision, refresh] = useReducer(n => n + 1, 0);
  const [cursors, setCursors] = useState<string[]>([]);
  const page = useQuery<Page<ScheduleFailure>>(query(failuresPath, { state, limit: 25, before: cursors.at(-1) }), revision);
  const loading = !("revision" in page) || page.revision !== revision;
  const items = page.data?.items ?? [];
  const wrong = items.some(item => item.run.schedule_id !== item.schedule.id || !!item.archived_at !== (state === "archived"));
  const error = wrong ? "记录与当前计划或筛选条件不符。" : page.error;
  const next = page.data?.next_cursor;
  const write = useWrite(request, refresh);
  useLayoutEffect(() => {
    if (write.confirmed) filter.current?.focus();
  }, [write.confirmed]);

  return <>
    <div className="ui-dialog-body">
      <div className="dead-letter-actions">
        <label className="schedule-filter">状态<Select ref={filter} disabled={write.busy} value={state} onChange={event => {
          setState(event.target.value);
          setCursors([]);
          write.dismiss();
        }}>
          <option value="open">待处理</option>
          <option value="archived">已归档</option>
        </Select></label>
        <Button variant="ghost" size="sm" disabled={write.busy || loading} onClick={refresh}>
          <Icon name="refresh" size={14} />刷新
        </Button>
      </div>
      <Data label="定时工作死信" data={page.data && items} loading={loading} error={error} retry={refresh}
        empty={<EmptyState compact align="center" variant="no-results" announce={false}
          title={state === "open" ? "暂无待处理的定时工作死信" : "暂无已归档的定时工作死信"} />}>
        {!wrong && items.map(({ schedule, run, archived_at }) => <article key={run.id} aria-label={schedule.title}>
          <header><strong>{schedule.title}</strong>{timestamp(run.finished_at ?? run.started_at)}</header>
          <p>{run.reason || "计划执行失败。"}</p>
          {archived_at && <p>已归档 · {timestamp(archived_at)}</p>}
          <div className="dead-letter-actions">
            <Button variant="link" disabled={write.busy} onClick={() => onPlan(schedule.id)}>查看计划</Button>
            {!archived_at && <Button variant="secondary" size="sm" disabled={loading || !!error || write.busy}
              onClick={() => void write.send<ScheduleFailure>(failuresPath + "/" + encodeURIComponent(run.id) + "/archive",
                "POST", {}, { action: "归档", target: schedule.title, receipt: "已归档，计划状态未改变。" })}>归档</Button>}
          </div>
        </article>)}
      </Data>
      {(!!cursors.length || !!next) && <CursorPagination aria-label="死信分页" disabled={write.busy}
        previous={{ disabled: !cursors.length, onClick: () => setCursors(cursors.slice(0, -1)) }}
        next={{ disabled: loading || !!error || !next || cursors.includes(next), onClick: () => next && setCursors([...cursors, next]) }} />}
    </div>
    <footer className="ui-dialog-footer">
      {write.feedback}
      归档不会恢复计划或重新执行。请先查看计划，核对失败原因。
    </footer>
  </>;
}
