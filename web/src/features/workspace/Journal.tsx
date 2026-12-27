import { useRef, useState, type ReactNode } from "react";
import { Icon } from "../../Icon";
import { Disclosure } from "../../ui/Accordion";
import { PageHeader } from "../../ui/PageHeader";
import { dismissWrite, errorText, readJournal, request, type Write } from "../../api/client";
import { branchesPath } from "../../api/directChats";
import type { AnswerInput, Decision } from "../../api/types";
import { useCatalog } from "../../api/queries";
import { confirmedAnswer } from "../../api/answers";
import { writeDetails, type JournalContext } from "./writeDetails";
import "./journal.css";

function OriginalText({ value }: { value: string }) {
  const [open, setOpen] = useState(false);
  const lines = value.split("\n");
  const long = value.length > 140 || lines.length > 3;
  return <>
    <p>{long && !open ? lines.slice(0, 3).join("\n").slice(0, 140) + "…" : value}</p>
    {long && <button type="button" className="button-link" aria-expanded={open} onClick={() => setOpen(!open)}>
      {open ? "收起原文" : "展开原文"}
    </button>}
  </>;
}

function CheckWrite({ write, context, revision, children }: {
  write: Write;
  context: JournalContext;
  revision: number;
  children: (detail: ReturnType<typeof writeDetails>, history?: Decision[]) => ReactNode;
}) {
  const detail = writeDetails(write, context);
  const history = useCatalog<Decision>(detail.historyPath, revision);
  if (!detail.historyPath || history.error || history.revision !== revision) return children(detail);
  return children(writeDetails(write, context, history.data), history.data);
}

export function Journal({ onRetry, onRefresh, onRefreshQuestions, questionRevision = 0, ...context }: JournalContext & {
  onRetry: (write: Write, result: unknown) => void;
  onRefresh?: () => void;
  onRefreshQuestions?: () => void;
  questionRevision?: number;
}) {
  const inFlight = useRef(false);
  const [busy, setBusy] = useState("");
  const [failure, setFailure] = useState("");
  const [receipt, setReceipt] = useState("");
  const [target, setTarget] = useState("");
  const [revision, setRevision] = useState(0);
  const writes = readJournal();

  function refresh() {
    setRevision(n => n + 1);
    onRefresh?.();
  }

  async function retry(write: Write, history?: Decision[]) {
    if (inFlight.current) return;
    const detail = writeDetails(write, context, history);
    setTarget(detail.target);
    setReceipt("");
    const saved = readJournal()?.find(item => item.key === write.key);
    if (detail.blocked || detail.unavailable || !saved || saved.method !== write.method || saved.path !== write.path || saved.skillChecksum !== write.skillChecksum ||
        saved.skillCommit !== write.skillCommit || saved.experienceChannel !== write.experienceChannel ||
        saved.worktreeBranch !== write.worktreeBranch || saved.branchProject !== write.branchProject ||
        JSON.stringify(saved.worktreeOwner) !== JSON.stringify(write.worktreeOwner) ||
        JSON.stringify(saved.answerOrigin) !== JSON.stringify(write.answerOrigin) ||
        JSON.stringify(saved.body) !== JSON.stringify(write.body)) {
      setFailure(detail.blocked || detail.unavailable || "原请求已变化，请重新核对本浏览器的暂存记录。");
      refresh();
      return;
    }
    inFlight.current = true;
    setBusy(write.key);
    setFailure("");
    try {
      const confirmReceipt = detail.decision?.relay === "direct_chat" ?
        (result: unknown) => confirmedAnswer(write.path, write.body as AnswerInput, result, detail.decision) : undefined;
      const result = detail.verified ?? await request(write.path, { ...write, confirmReceipt });
      if (detail.verified) dismissWrite(write.key);
      setReceipt(`已收到${detail.resource}请求的回执。`);
      onRetry(write, result);
    } catch (error) {
      setFailure(`${detail.resource} ${detail.action}　${errorText(error)}`);
      if (detail.decision?.relay === "direct_chat" || write.path === branchesPath) onRefreshQuestions?.();
    }
    finally { inFlight.current = false; setBusy(""); }
  }

  return <div className="workspace-page ws-stack write-journal">
    <PageHeader className="page-heading" title={<h1><Icon name="journal" size={22} />写入待确认</h1>} />
    {failure && <p role="alert" className="write-feedback" data-tone="danger">{target} {failure}</p>}
    {receipt && <p role="status" className="write-feedback">{target} <span>{receipt}</span></p>}
    {!writes ? <div className="write-empty">
      <p role="alert">无法读取本浏览器的暂存记录</p>
      <button className="button-secondary" type="button" onClick={refresh}>重新读取</button>
    </div> : !writes.length ? <div className="write-empty">
      <p>本浏览器暂无待确认的写入</p>
      <small>断线后可在这里核对本浏览器已暂存的请求。</small>
    </div> : <>
      <p className="muted">本浏览器尚未收到系统回执。重试会沿用原内容和请求标识。</p>
      <div className="write-list">
        {writes.map(write => <CheckWrite key={write.key} write={write} context={context} revision={revision + questionRevision}>
          {(detail, history) => <article className="write-row" aria-label={`${detail.target} ${detail.resource} ${detail.action}`}>
            <div className="write-body">
              <h2>{detail.target}</h2>
              <p className="write-action">{detail.resource} {detail.action}{detail.version && ` 版本 ${detail.version}`}</p>
              {detail.decision && <p>{detail.decision.question.text}</p>}
              {detail.decision?.status === "open" && detail.decision.question.permission && <code>{detail.decision.question.facts}</code>}
              {detail.scope && <p>{detail.scope}</p>}
              {detail.summary && <OriginalText value={detail.summary} />}
              {detail.warning && <p className="write-warning">{detail.warning}</p>}
              {detail.blocked && <p role="status">{detail.blocked}</p>}
              {detail.unavailable && <p role="status">{detail.unavailable}{" "}
                {write.path === branchesPath && <button type="button" className="button-link" onClick={onRefreshQuestions}>重新核对来源</button>}
                {write.path.endsWith("/answer") && <button type="button" className="button-link" onClick={() => {
                  refresh();
                  onRefreshQuestions?.();
                }}>重新读取问题</button>}
              </p>}
              <Disclosure label="请求详情">
                <code>{write.method} {write.path}</code>
                <code>请求标识　{write.key}</code>
                {detail.evidence && <code>{detail.evidence}</code>}
              </Disclosure>
            </div>
            {detail.blocked ? <button type="button" className="button-secondary" disabled={!!busy} onClick={() => {
              dismissWrite(write.key);
              setFailure("");
              setReceipt("");
              refresh();
            }}>清除失效记录</button> : <button type="button" className={detail.danger ? "danger" : "button-secondary"}
              disabled={!!busy || !!detail.unavailable} onClick={() => void retry(write, history)}>
              {busy === write.key ? "确认中…" : detail.verified ? "核对已答回执" : "重试原请求"}
            </button>}
          </article>}
        </CheckWrite>)}
      </div>
    </>}
  </div>;
}
