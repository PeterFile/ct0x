import { useState } from "react";
import { Icon } from "../../Icon";
import { errorText, pendingWrites, request } from "../../api/client";
import type { Write } from "../../api/client";
import type { AnswerInput, MessageInput } from "../../api/types";
import type { StatusTone } from "../../ui/format";
import "./journal.css";

const actions: Record<Write["method"], string> = { POST: "提交", PATCH: "修改", PUT: "保存", DELETE: "删除" };
const actionTones: Record<Write["method"], StatusTone> = { POST: "brand", PATCH: "warning", PUT: "warning", DELETE: "danger" };
const resources: [string, string][] = [
  ["read", "标为已读"],
  ["projects", "项目"], ["channels", "频道"], ["members", "成员"], ["agent-profiles", "预设模板"],
  ["messages", "消息"], ["answer", "待决答复"],
  ["tasks", "任务"], ["subareas", "子区"],
  ["cancel", "取消请求"], ["skills", "技能"],
  ["project-experiences", "项目经验"], ["reconcile", "执行对账"], ["compact", "会话压缩"],
];

function describe(write: Write) {
  const path = new URL(write.path, window.location.origin).pathname.split("/");
  const resource = [...path].reverse().map(segment => resources.find(([key]) => key === segment)?.[1]).find(Boolean);
  return resource ?? "工作台写入";
}

function summary(write: Write) {
  if (write.path.endsWith("/messages")) return (write.body as MessageInput).content;
  if (write.path.endsWith("/answer")) return (write.body as AnswerInput).text;
  const body = write.body as { name?: string; title?: string } | null | undefined;
  return body?.name || body?.title;
}

export function Journal({ onRetry }: { onRetry: (write: Write, result: unknown) => void }) {
  const [busy, setBusy] = useState("");
  const [failure, setFailure] = useState("");
  const [receipt, setReceipt] = useState("");
  const writes = pendingWrites();

  async function retry(write: Write) {
    setBusy(write.key);
    setFailure("");
    setReceipt("");
    try {
      const result = await request(write.path, write);
      setReceipt(`已收到${describe(write)}请求的回执。`);
      onRetry(write, result);
    } catch (error) { setFailure(errorText(error)); }
    finally { setBusy(""); }
  }

  return <div className="workspace-page ws-stack write-journal">
    <header className="page-heading">
      <h1><Icon name="journal" size={22} />写入待确认</h1>
    </header>
    {failure && <p role="alert" className="ui-callout" data-tone="danger">{failure}</p>}
    {receipt && <p role="status" className="ui-callout write-receipt" data-tone="success">
      <Icon name="check" size={16} /><span>{receipt}</span>
    </p>}
    {!writes.length ? <div className="write-empty">
      <div className="write-empty-icon"><Icon name="inbox" size={28} /></div>
      <p>暂无等待系统回执的写入</p>
      <small>所有已提交的操作均已收到服务端回执。网络中断时未确认的请求会暂存在这里。</small>
    </div> : <>
      <p className="muted">以下写入尚未收到系统回执。重试会使用原请求的内容和标识。</p>
      <div className="write-list">
        {writes.map(write => {
          const detail = summary(write);
          const isDelete = write.method === "DELETE";
          return <article key={write.key} className="write-row" data-method={write.method}>
            <Icon name={isDelete ? "trash" : "journal"} size={18} />
            <div className="write-body">
              <h2>
                {describe(write)}
                <span className="ui-badge" data-tone={actionTones[write.method]}>{actions[write.method]}</span>
              </h2>
              {detail && <p>{detail}</p>}
            </div>
            <button type="button" className={isDelete ? "danger" : "button-secondary"} disabled={!!busy} onClick={() => void retry(write)}>
              {busy === write.key ? "确认中…" : "重试原请求"}
            </button>
          </article>;
        })}
      </div>
    </>}
  </div>;
}
