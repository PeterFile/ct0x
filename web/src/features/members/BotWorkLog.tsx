import { useReducer, useState } from "react";
import { api, query } from "../../api/client";
import { useQuery } from "../../api/queries";
import type { BotWorkEntry, BranchSource, Page } from "../../api/types";
import { byLocale } from "../../i18n";
import { t } from "../../i18n/members";
import { AlertBanner } from "../../ui/Alert";
import { Button } from "../../ui/Button";
import { DateRangePicker } from "../../ui/DateRangePicker";
import { EmptyState } from "../../ui/EmptyState";
import { formatDateTime, formatShortTime, statusTone } from "../../ui/format";
import { CursorPagination } from "../../ui/Pagination";
import { messageParams, viewLink } from "../../viewLink";
import { statuses } from "../chat/liveStatus";
import "./bot-work-log.css";

const dateLabel = byLocale(locale => new Intl.DateTimeFormat(locale, { dateStyle: "long" }));

type Props = {
  botId: string;
  revision: number;
  onMessageJump?: (source: BranchSource) => void;
};

function WorkRow({ entry, onMessageJump }: Pick<Props, "onMessageJump"> & { entry: BotWorkEntry }) {
  const { title, task_title, project_name, source, created_at, state } = entry;
  const label = state === "succeeded" ? t("已完成") : state === "queued" ? t("已排队") : statuses[state];
  const context = [source.direct_chat_id ? t("私聊") : t("频道"), project_name, task_title && title].filter(Boolean);
  return <a className="bot-work-entry" href={viewLink(messageParams(source))} onClick={event => {
    if (!onMessageJump || event.metaKey || event.ctrlKey || event.shiftKey || event.altKey || event.button !== 0) return;
    event.preventDefault();
    onMessageJump(source);
  }}>
    <time dateTime={created_at} title={formatDateTime(created_at)}>{formatShortTime(created_at)}</time>
    <span className="bot-work-context">{task_title || title}<small>{context.join(" · ")}</small></span>
    <span className="bot-work-state" data-tone={statusTone(state)}>{label}</span>
  </a>;
}

export function BotWorkLog({ botId, revision, onMessageJump }: Props) {
  const [day, setDay] = useState("");
  const [before, setBefore] = useState("");
  const [refresh, reload] = useReducer(value => value + 1, 0);
  const path = query(api + "/bots/" + encodeURIComponent(botId) + "/work-log", { day, before, limit: 20 });
  const { data, error } = useQuery<Page<BotWorkEntry>>(path, revision + refresh);
  const groups = new Map<string, BotWorkEntry[]>();
  for (const entry of data?.items ?? []) {
    const date = dateLabel().format(new Date(entry.created_at));
    const items = groups.get(date) ?? [];
    items.push(entry);
    groups.set(date, items);
  }
  const more = data?.next_cursor;
  function selectDay(value: string) {
    setBefore("");
    setDay(value);
  }

  return <section className="bot-work-log" aria-label={t("工作日志")}>
    <div className="button-row">
      <DateRangePicker mode="single" label={t("按日期筛选工作日志")} value={day} onChange={selectDay} />
      {day && <Button variant="ghost" size="sm" onClick={() => selectDay("")}>{t("全部日期")}</Button>}
    </div>
    {error ? <AlertBanner variant="danger" size="sm" title={t("工作记录读取失败：{0}", error)}
      action={{ label: t("重试读取工作记录"), onClick: reload }} /> :
      !data ? <p role="status">{t("正在读取工作记录…")}</p> :
      !groups.size ? <EmptyState compact variant="no-results"
        title={before ? t("没有更早的记录") : day ? t("当天没有工作记录") : t("暂无工作记录")} /> :
        Array.from(groups, ([date, entries]) => <section key={date}>
          <h3>{date}</h3>
          {entries.map(entry => <WorkRow key={entry.id} entry={entry} onMessageJump={onMessageJump} />)}
        </section>)}
    {(before || more && !error) && <CursorPagination aria-label={t("工作记录分页")}
      first={before ? { label: t("回到最新"), onClick: () => setBefore("") } : undefined}
      next={more && !error ? { label: t("查看更早记录"), onClick: () => setBefore(more) } : undefined} />}
  </section>;
}
