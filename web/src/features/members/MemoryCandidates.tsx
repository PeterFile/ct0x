import { t } from "../../i18n/members";
import { useEffect, useReducer, type ReactNode, type RefObject } from "react";
import { candidatePath, validCandidates, type BotMemory, type CandidatePage, type CandidateQuery,
  type MemorySource, type PendingCandidate } from "../../api/botMemory";
import { useQuery } from "../../api/queries";
import { AlertBanner } from "../../ui/Alert";
import { Badge } from "../../ui/Badge";
import { EmptyState } from "../../ui/EmptyState";
import { SegmentedControl } from "../../ui/SegmentedControl";
import { Disclosure } from "../../ui/Accordion";
import { timestamp } from "../../ui/format";
import { CursorPagination } from "../../ui/Pagination";
import type { Scopes } from "./MemoryScopes";

export function useCandidates(refresh: number, bot?: string, view?: CandidateQuery) {
  const [attempt, retry] = useReducer(value => value + 1, 0);
  useEffect(() => {
    if (!bot) return;
    const check = () => {
      if (!document.hidden) retry();
    };
    window.addEventListener("focus", check);
    document.addEventListener("visibilitychange", check);
    return () => {
      window.removeEventListener("focus", check);
      document.removeEventListener("visibilitychange", check);
    };
  }, [bot]);
  const result = useQuery<CandidatePage>(bot ? candidatePath(bot, view) : "", refresh + attempt);
  const page = bot && result.data && validCandidates(result.data, bot, view?.status ?? "pending") ? result.data : undefined;
  const loading = !("revision" in result) || result.revision !== refresh + attempt;
  const error = result.error || (!loading && !page && t("建议与所选 Bot 或审核状态不符，或来源不完整。"));
  return { page, error, loading, retry };
}

export function CandidateStatus({ candidates }: { candidates: ReturnType<typeof useCandidates> }) {
  const { error, loading, retry } = candidates;
  if (loading) return <p role="status">{t("正在读取记忆建议…")}</p>;
  return error && <AlertBanner size="sm" variant="danger" title={t("建议读取失败，{0}", error)}
    action={{ label: t("重新读取建议"), onClick: retry }} />;
}

export function SourceDetails({ source, scopes }: { source: MemorySource; scopes: Scopes }) {
  return <Disclosure className="technical-facts memory-source" label={t("查看来源")}>
    <div className="ws-stack">
      <span>{scopes.label(source)}</span>
      <div>{t("Bot 提供的出处，未经核实。触发消息仅供查找上下文。")}
        <bdi className="memory-text">{source.source}</bdi>
      </div>
      <div className="document-version">
        <span>{t("项目 ")}<code>{source.project_id}</code></span>
        <span>{t("频道 ")}<code>{source.channel_id}</code></span>
        <span>{t("Bot 成员 ")}<code>{source.member_id}</code></span>
        <span>{t("轮次 ")}<code>{source.turn_id}</code></span>
        <span>{source.message_id ? <>{t("触发消息 ")}<code>{source.message_id}</code></> : t("无可核对的触发消息")}</span>
        <span>{t("建议 ")}<code>{source.candidate_id}</code></span>
        <span>{t("提交于 ")}{timestamp(source.created_at)}</span>
      </div>
    </div>
  </Disclosure>;
}

type Props = {
  disk: BotMemory;
  scopes: Scopes;
  view?: CandidateQuery;
  browse: (view?: CandidateQuery) => void;
  candidates: ReturnType<typeof useCandidates>;
  active: RefObject<HTMLButtonElement | null>;
  actions: (item: PendingCandidate) => ReactNode;
};

export function MemoryCandidates({ disk, scopes, view, browse, candidates, active, actions }: Props) {
  const labels = { pending: t("待审核"), approved: t("已批准"), rejected: t("已拒绝") };
  const { page, error, retry } = candidates;
  const more = page?.next_cursor;
  function move(next: CandidateQuery) {
    active.current?.focus();
    browse(next);
  }
  return <>
    <SegmentedControl<"entries" | CandidateQuery["status"]> label={t("记忆与审核记录")} className="memory-views"
      value={view?.status ?? "entries"} activeRef={view && active}
      items={[
        { value: "entries", label: t("记忆条目") },
        { value: "pending", label: <>{labels.pending} {!!page?.pending_count && <Badge size="sm">{page.pending_count}</Badge>}</> },
        { value: "approved", label: labels.approved },
        { value: "rejected", label: labels.rejected },
      ]}
      onChange={status => {
        if (status === "entries") browse();
        else if (view?.status === status && !view.before) retry();
        else browse({ status });
      }} />
    <CandidateStatus candidates={candidates} />
    {view && page && <>
      {!page.items.length && !error && <EmptyState compact announce={false} variant="no-results"
        title={view.status === "pending" ? t("暂无待审核的建议") : view.status === "approved" ? t("暂无已批准的建议") : t("暂无已拒绝的建议")} />}
      {page.items.map((item, index) => {
        const current = item.status === "approved" ?
          disk.items.find(entry => entry.source?.candidate_id === item.candidate_id && !entry.revoked) : undefined;
        return <article key={item.candidate_id} className="memory-item" aria-label={labels[item.status] + " " + (index + 1)}>
          <div className="document-version">
            <strong>{item.status === "pending" ? t("待审核，未生效") : item.status === "rejected" ? t("已拒绝，未生效") :
              current ? t("已批准，仍在记忆中") : t("曾批准，当前记忆中无此条目")}</strong>
            {timestamp(item.reviewed_at ?? item.created_at)}
          </div>
          <div>{t("建议原文")}<bdi className="memory-text">{item.content}</bdi></div>
          <SourceDetails source={item} scopes={scopes} />
          {item.status === "pending" && actions(item)}
          {current && <div>
            <div className="document-version">
              <strong>{t("当前记忆")}</strong>
              {current.issue && <span>{current.issue === "expired" ? t("已过期，暂不生效") : t("待核对，暂不生效")}</span>}
              <span>{scopes.label(current)}</span>
              {current.expires_at && <span>{timestamp(current.expires_at)}{t(" 到期")}</span>}
            </div>
            <bdi className="memory-text">{current.content}</bdi>
          </div>}
        </article>;
      })}
      <CursorPagination aria-label={t("记忆建议分页")}
        first={view.before ? { label: t("回到最新建议"), onClick: () => move({ status: view.status }) } : undefined}
        next={more && more !== view.before ? { label: t("查看更早建议"), onClick: () => move({ status: view.status, before: more }) } : undefined} />
    </>}
  </>;
}
