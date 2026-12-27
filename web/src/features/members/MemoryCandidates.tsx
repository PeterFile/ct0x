import { useEffect, useReducer, type ReactNode, type RefObject } from "react";
import { candidatePath, validCandidates, type BotMemory, type CandidatePage, type CandidateQuery,
  type MemorySource, type PendingCandidate } from "../../api/botMemory";
import { useQuery } from "../../api/queries";
import { Disclosure } from "../../ui/Accordion";
import { timestamp } from "../../ui/format";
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
  return error && <div role="alert">建议读取失败，{error}
    <button type="button" className="button-link" onClick={retry}>重新读取建议</button>
  </div>;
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
    <div role="group" aria-label="记忆与审核记录" className="button-row memory-views">
      <button type="button" aria-pressed={!view} onClick={() => browse()}>记忆条目</button>
      {(["pending", "approved", "rejected"] as const).map(status =>
        <button type="button" key={status} aria-pressed={view?.status === status} ref={view?.status === status ? active : undefined}
          onClick={() => view?.status === status && !view.before ? retry() : browse({ status })}>
          {labels[status]}{status === "pending" && page && <> <span>{page.pending_count}</span></>}
        </button>)}
    </div>
    <CandidateStatus candidates={candidates} />
    {view && page && <>
      {view.status === "pending" && <p className="document-purpose">
        建议尚未生效。请核对原文与来源，批准后仅供此 Bot 参考，不会更改行为规则或权限。
      </p>}
      {!page.items.length && !error && <p className="document-purpose">暂无{labels[view.status]}的建议</p>}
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
      {(view.before || more) && <div className="button-row">
        {view.before && <button type="button" className="button-link" onClick={() => move({ status: view.status })}>回到最新建议</button>}
        {more && more !== view.before && <button type="button" className="button-link"
          onClick={() => move({ status: view.status, before: more })}>查看更早建议</button>}
      </div>}
    </>}
  </>;
}
