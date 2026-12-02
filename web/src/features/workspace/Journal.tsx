import { useState } from "react";
import { errorText, pendingWrites, request } from "../../api/client";
import type { Write } from "../../api/client";
import type { AnswerInput, MessageInput } from "../../api/types";

const resources: [string, string][] = [
  ["projects", "项目"], ["channels", "频道"], ["members", "成员"], ["agent-profiles", "预设模板"],
  ["messages", "消息"], ["corrections", "话题归属"], ["answer", "待决答复"], ["policy", "策略"],
  ["workspace-grants", "目录授权"], ["artifact-read-grants", "成果读取授权"], ["tasks", "任务"],
  ["cancel", "取消请求"], ["reviews", "验收"], ["artifacts", "成果"], ["skills", "技能"],
  ["project-experiences", "项目经验"], ["reconcile", "执行对账"], ["compact", "会话压缩"],
];

function describe(write: Write) {
  const path = new URL(write.path, window.location.origin).pathname.split("/");
  const resource = [...path].reverse().map(segment => resources.find(([key]) => key === segment)?.[1]).find(Boolean);
  return resource ?? "工作台写入";
}

function summary(write: Write) {
  if (write.path.endsWith("/messages")) return (write.body as MessageInput).content;
  if (write.path.endsWith("/answer")) return (write.body as AnswerInput).text || (write.body as AnswerInput).review?.reason;
  const body = write.body as { name?: string; title?: string } | null | undefined;
  return body?.name || body?.title;
}

export function Journal({ onRetry }: { onRetry: (write: Write, result: unknown) => void }) {
  const [busy, setBusy] = useState("");
  const [failure, setFailure] = useState("");
  const writes = pendingWrites();

  return <div className="workspace-page ws-stack">
    <h1>待确认写入</h1>
    {failure && <p role="alert">{failure}</p>}
    {!writes.length && <p className="muted">暂无待确认写入</p>}
    {writes.map(write => <article key={write.key} className="person-card">
      <h3>{describe(write)}</h3>
      {summary(write) && <p>{summary(write)}</p>}
      <button disabled={!!busy} onClick={async () => {
        setBusy(write.key);
        setFailure("");
        try {
          const result = await request(write.path, write);
          onRetry(write, result);
        } catch (error) { setFailure(errorText(error)); }
        finally { setBusy(""); }
      }}>{busy === write.key ? "确认中…" : "重试原请求"}</button>
    </article>)}
  </div>;
}
