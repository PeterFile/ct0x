import { t } from "../../i18n/schedules";
import { useLayoutEffect, useReducer, useRef, useState } from "react";
import { query, request } from "../../api/client";
import { useQuery } from "../../api/queries";
import { failuresPath, type ScheduleFailure } from "../../api/schedules";
import type { Page } from "../../api/types";
import { Button } from "../../ui/Button";
import { EmptyState } from "../../ui/EmptyState";
import { formatDateTime } from "../../ui/format";
import { CursorPagination } from "../../ui/Pagination";
import { Data } from "../../ui/ReadState";
import { SegmentedControl } from "../../ui/SegmentedControl";
import { useWrite } from "../operations/shared";
import { formatPlanTime, localZone } from "./RuleFields";
import "./schedules.css";

export type FailureFilterState = "open" | "archived";

export function ScheduleFailures({
  onPlan,
  state: controlledState,
  onStateChange,
  inline = true,
  revision: externalRevision = 0,
  onChanged,
}: {
  onPlan: (id: string) => void;
  state?: FailureFilterState;
  onStateChange?: (state: FailureFilterState) => void;
  inline?: boolean;
  revision?: number;
  onChanged?: () => void;
}) {
  const activeFilter = useRef<HTMLButtonElement>(null);
  const [innerState, setInnerState] = useState<FailureFilterState>("open");
  const state = controlledState ?? innerState;
  const [localRevision, refresh] = useReducer(n => n + 1, 0);
  const revision = externalRevision + localRevision;
  const [cursors, setCursors] = useState<string[]>([]);
  const page = useQuery<Page<ScheduleFailure>>(query(failuresPath, { state, limit: 25, before: cursors.at(-1) }), revision);
  const loading = !("revision" in page) || page.revision !== revision;
  const items = page.data?.items ?? [];
  const wrong = items.some(item => item.run.schedule_id !== item.schedule.id || !!item.archived_at !== (state === "archived"));
  const error = wrong ? t("记录与当前计划或筛选条件不符。") : page.error;
  const next = page.data?.next_cursor;
  const write = useWrite(request, () => {
    refresh();
    onChanged?.();
  });

  useLayoutEffect(() => {
    if (write.confirmed) activeFilter.current?.focus();
  }, [write.confirmed]);

  function changeState(nextState: FailureFilterState) {
    if (controlledState === undefined) setInnerState(nextState);
    onStateChange?.(nextState);
    setCursors([]);
    write.dismiss();
  }

  const body = <>
    <div className="schedule-failure-toolbar">
      <SegmentedControl compact label={t("记录状态")} activeRef={activeFilter} value={state}
        items={[
          { value: "open" as const, label: t("待处理"), disabled: write.busy },
          { value: "archived" as const, label: t("已归档"), disabled: write.busy },
        ]}
        onChange={changeState} />
    </div>
    <Data label={t("失败记录")} skeleton="rows" data={page.data && items} loading={loading} error={error} retry={refresh}
      empty={<EmptyState compact align="center" variant="no-results" announce={false}
        title={state === "open" ? t("暂无待处理的失败记录") : t("暂无已归档的失败记录")} />}>
      {!wrong && <div className="schedule-failure-list">
        {items.map(({ schedule, run, archived_at }) => {
          const at = run.finished_at ?? run.started_at;
          return <article key={run.id} className="schedule-failure-item" aria-label={schedule.title}>
            <header>
              <strong>{schedule.title}</strong>
              <time dateTime={at} title={t("{0}（{1}）", formatDateTime(at), localZone)}>{formatPlanTime(at)}</time>
            </header>
            <p>{run.reason || t("计划执行失败。")}</p>
            {archived_at && <p className="schedule-failure-meta">
              {t("已归档")} <time dateTime={archived_at} title={t("{0}（{1}）", formatDateTime(archived_at), localZone)}>{formatPlanTime(archived_at)}</time>
            </p>}
            <div className="schedule-failure-actions">
              <Button variant="link" disabled={write.busy} onClick={() => onPlan(schedule.id)}>{t("查看计划")}</Button>
              {!archived_at && <Button variant="secondary" size="sm" disabled={loading || !!error || write.busy}
                onClick={() => void write.send<ScheduleFailure>(failuresPath + "/" + encodeURIComponent(run.id) + "/archive",
                  "POST", {}, { action: t("归档"), target: schedule.title, receipt: t("已归档，计划状态未改变。") })}>{t("归档")}</Button>}
            </div>
          </article>;
        })}
      </div>}
    </Data>
    {(!!cursors.length || !!next) && <CursorPagination aria-label={t("失败记录分页")} disabled={write.busy}
      previous={{ disabled: !cursors.length, onClick: () => setCursors(cursors.slice(0, -1)) }}
      next={{ disabled: loading || !!error || !next || cursors.includes(next), onClick: () => next && setCursors([...cursors, next]) }} />}
  </>;

  const note = t("归档不会恢复计划或重新执行。请先查看计划，核对失败原因。");

  if (!inline) {
    return <>
      <div className="ui-dialog-body">{body}</div>
      <footer className="ui-dialog-footer">
        {write.feedback}
        {note}
      </footer>
    </>;
  }

  return <section className="schedule-failures ws-stack" aria-label={t("失败记录")}>
    {body}
    {write.feedback}
    <p className="schedule-failure-note">{note}</p>
  </section>;
}
