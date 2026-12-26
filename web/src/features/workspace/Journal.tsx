import { useRef, useState } from "react";
import { Icon } from "../../Icon";
import { dismissWrite, errorText, readJournal, request, type Write } from "../../api/client";
import type { AnswerInput } from "../../api/types";
import { confirmedAnswer } from "../chat/answers";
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

export function Journal({ onRetry, onRefresh, ...context }: JournalContext & {
  onRetry: (write: Write, result: unknown) => void;
  onRefresh?: () => void;
}) {
  const inFlight = useRef(false);
  const [busy, setBusy] = useState("");
  const [failure, setFailure] = useState("");
  const [receipt, setReceipt] = useState("");
  const [target, setTarget] = useState("");
  const [, setRevision] = useState(0);
  const writes = readJournal();

  function refresh() {
    setRevision(n => n + 1);
    onRefresh?.();
  }

  async function retry(write: Write) {
    if (inFlight.current) return;
    const detail = writeDetails(write, context);
    setTarget(detail.target);
    setReceipt("");
    const saved = readJournal()?.find(item => item.key === write.key);
    if (detail.blocked || detail.unavailable || !saved || saved.method !== write.method || saved.path !== write.path || saved.skillChecksum !== write.skillChecksum ||
        saved.skillCommit !== write.skillCommit || saved.experienceChannel !== write.experienceChannel ||
        saved.worktreeBranch !== write.worktreeBranch || JSON.stringify(saved.worktreeOwner) !== JSON.stringify(write.worktreeOwner) ||
        JSON.stringify(saved.body) !== JSON.stringify(write.body)) {
      setFailure(detail.blocked || detail.unavailable || "原请求已变化，请重新核对本浏览器的暂存记录。");
      refresh();
      return;
    }
    inFlight.current = true;
    setBusy(write.key);
    setFailure("");
    try {
      const result = await request(write.path, write);
      if (write.path.endsWith("/answer") && !confirmedAnswer(write.path, write.body as AnswerInput, result)) {
        setFailure("服务尚未确认作答，请到收件箱核对。");
        refresh();
        return;
      }
      setReceipt(`已收到${detail.resource}请求的回执。`);
      onRetry(write, result);
    } catch (error) { setFailure(`${detail.resource} ${detail.action}　${errorText(error)}`); }
    finally { inFlight.current = false; setBusy(""); }
  }

  return <div className="workspace-page ws-stack write-journal">
    <header className="page-heading">
      <h1><Icon name="journal" size={22} />写入待确认</h1>
    </header>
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
        {writes.map(write => {
          const detail = writeDetails(write, context);
          return <article key={write.key} className="write-row" aria-label={`${detail.target} ${detail.resource} ${detail.action}`}>
            <div className="write-body">
              <h2>{detail.target}</h2>
              <p className="write-action">{detail.resource} {detail.action}{detail.version && ` 版本 ${detail.version}`}</p>
              {detail.question && <p>{detail.question.text}</p>}
              {detail.question?.permission && <code>{detail.question.facts}</code>}
              {detail.scope && <p>{detail.scope}</p>}
              {detail.summary && <OriginalText value={detail.summary} />}
              {detail.warning && <p className="write-warning">{detail.warning}</p>}
              {detail.blocked && <p role="status">{detail.blocked}</p>}
              {detail.unavailable && <p role="status">{detail.unavailable}</p>}
              <details>
                <summary>请求详情</summary>
                <code>{write.method} {write.path}</code>
                <code>请求标识　{write.key}</code>
                {detail.evidence && <code>{detail.evidence}</code>}
              </details>
            </div>
            {detail.blocked ? <button type="button" className="button-secondary" disabled={!!busy} onClick={() => {
              dismissWrite(write.key);
              setFailure("");
              setReceipt("");
              refresh();
            }}>清除失效记录</button> : <button type="button" className={detail.danger ? "danger" : "button-secondary"}
              disabled={!!busy || !!detail.unavailable} onClick={() => void retry(write)}>
              {busy === write.key ? "确认中…" : "重试原请求"}
            </button>}
          </article>;
        })}
      </div>
    </>}
  </div>;
}
