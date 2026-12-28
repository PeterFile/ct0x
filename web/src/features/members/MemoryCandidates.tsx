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

const labels = { pending: "待审核", approved: "已批准", rejected: "已拒绝" };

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
  const error = result.error || (!loading && !page && "建议与所选 Bot 或审核状态不符，或来源不完整。");
  return { page, error, loading, retry };
}

export function CandidateStatus({ candidates }: { candidates: ReturnType<typeof useCandidates> }) {
  const { error, loading, retry } = candidates;
  if (loading) return <p role="status">正在读取记忆建议…</p>;
  return error && <AlertBanner size="sm" variant="danger" title={`建议读取失败，${error}`}
    action={{ label: "重新读取建议", onClick: retry }} />;
}

export function SourceDetails({ source, scopes }: { source: MemorySource; scopes: Scopes }) {
  return <Disclosure className="technical-facts memory-source" label="查看来源">
    <div className="ws-stack">
      <span>{scopes.label(source)}</span>
      <div>Bot 提供的出处，未经核实。触发消息仅供查找上下文。
        <bdi className="memory-text">{source.source}</bdi>
      </div>
      <div className="document-version">
        <span>项目 <code>{source.project_id}</code></span>
        <span>频道 <code>{source.channel_id}</code></span>
        <span>Bot 成员 <code>{source.member_id}</code></span>
        <span>轮次 <code>{source.turn_id}</code></span>
        <span>{source.message_id ? <>触发消息 <code>{source.message_id}</code></> : "无可核对的触发消息"}</span>
        <span>建议 <code>{source.candidate_id}</code></span>
        <span>提交于 {timestamp(source.created_at)}</span>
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
  const { page, error, retry } = candidates;
  const more = page?.next_cursor;
  function move(next: CandidateQuery) {
    active.current?.focus();
    browse(next);
  }
  return <>
    <SegmentedControl<"entries" | CandidateQuery["status"]> label="记忆与审核记录" className="memory-views"
      value={view?.status ?? "entries"} activeRef={view && active}
      items={[
        { value: "entries", label: "记忆条目" },
        { value: "pending", label: <>{labels.pending} {page && <Badge size="sm">{page.pending_count}</Badge>}</> },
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
      {view.status === "pending" && <p className="document-purpose">
        建议尚未生效。请核对原文与来源，批准后仅供此 Bot 参考，不会更改行为规则或权限。
      </p>}
      {!page.items.length && !error && <EmptyState compact announce={false} variant="no-results"
        title={`暂无${labels[view.status]}的建议`} />}
      {page.items.map((item, index) => {
        const current = item.status === "approved" ?
          disk.items.find(entry => entry.source?.candidate_id === item.candidate_id && !entry.revoked) : undefined;
        return <article key={item.candidate_id} className="memory-item" aria-label={labels[item.status] + " " + (index + 1)}>
          <div className="document-version">
            <strong>{item.status === "pending" ? "待审核 · 未生效" : item.status === "rejected" ? "已拒绝 · 未生效" :
              current ? "已批准 · 仍在记忆中" : "曾批准 · 当前记忆中无此条目"}</strong>
            {timestamp(item.reviewed_at ?? item.created_at)}
          </div>
          <div>建议原文<bdi className="memory-text">{item.content}</bdi></div>
          <SourceDetails source={item} scopes={scopes} />
          {item.status === "pending" && actions(item)}
          {current && <div>
            <div className="document-version">
              <strong>当前记忆</strong>
              {current.issue && <span>{current.issue === "expired" ? "已过期" : "待核对"}，暂不生效</span>}
              <span>{scopes.label(current)}</span>
              <span>{current.expires_at ? <>{timestamp(current.expires_at)} 到期</> : "长期有效"}</span>
            </div>
            <bdi className="memory-text">{current.content}</bdi>
          </div>}
        </article>;
      })}
      <CursorPagination aria-label="记忆建议分页"
        first={view.before ? { label: "回到最新建议", onClick: () => move({ status: view.status }) } : undefined}
        next={more && more !== view.before ? { label: "查看更早建议", onClick: () => move({ status: view.status, before: more }) } : undefined} />
    </>}
  </>;
}
