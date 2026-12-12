import { useEffect, useMemo, useState } from "react";
import { query, request } from "../../api/client";
import type { Message, SubmissionReceipt } from "../../api/types";
import "./submission-receipts.css";

type ReceiptIndex = Map<string, SubmissionReceipt>;

export function useSubmissionReceipts(path: string, messages: Message[], revision: number, live: boolean) {
  const { latest, visible, ids } = useMemo(() => {
    const latest = new Map<string, string>();
    const visible = new Set<string>();
    for (const message of messages) {
      if (!message.task_id) continue;
      latest.set(message.task_id, message.id);
      if (message.source_kind === "platform" || message.source_kind === "local_user_policy") visible.add(message.id);
    }
    return { latest, visible, ids: [...visible].join(",") };
  }, [messages]);

  const [attempt, setAttempt] = useState(0);
  const [result, setResult] = useState<{ path: string; byMessage?: ReceiptIndex; failedAt?: string }>();
  useEffect(() => {
    if (!ids) return;
    const controller = new AbortController();
    const { signal } = controller;
    const list = ids.split(",");
    async function load() {
      const byMessage: ReceiptIndex = new Map();
      for (let i = 0; i < list.length; i += 50) {
        const url = query(path + "/submission-receipts", { message_ids: list.slice(i, i + 50).join(",") });
        const receipts = await request<SubmissionReceipt[]>(url, { signal });
        if (signal.aborted) return;
        for (const item of receipts) {
          byMessage.set(item.source_message_id, item);
          if (item.answer_message_id) byMessage.set(item.answer_message_id, item);
        }
      }
      setResult({ path, byMessage });
    }
    load().catch(() => {
      if (!signal.aborted) setResult({ path, failedAt: list.at(-1) });
    });
    return () => controller.abort();
  }, [path, ids, revision, live, attempt]);

  return { latest, visible, ...(result?.path === path ? result : {}), retry: () => setAttempt(n => n + 1) };
}

export function verificationLabel(outcomes: SubmissionReceipt["verifications"]) {
  const results = outcomes.filter(outcome => outcome !== "pending");
  if (results.length > 1) return "独立验证结论不一致";
  if (!results.length) return outcomes.length ? "独立验证尚无结论" : "独立验证结果未知";
  const label = { passed: "独立验证通过", failed: "独立验证未通过", inconclusive: "独立验证结论不明" }[results[0]];
  return outcomes.includes("pending") ? label + "，另有验证待定" : label;
}

export function Receipt({ receipt, message, visible }: {
  receipt: SubmissionReceipt; message: Message; visible: ReadonlySet<string>;
}) {
  const answer = message.id === receipt.answer_message_id;
  const review = receipt.answer_review;
  const showReview = !receipt.pending && (answer || !receipt.answer_message_id || !visible.has(receipt.answer_message_id));
  const outcome = !review ? "验收结果未知" : review.outcome === "accepted" ? "用户已接纳" :
    review.repair ? "用户已拒收并发起修复" : "用户已拒收";
  return <div className="submission-receipt">
    {!answer && <span>{receipt.pending ? "任务已提交，等待验收" : "任务已提交"}</span>}
    {(!answer || !visible.has(receipt.source_message_id)) && <span>{verificationLabel(receipt.verifications)}</span>}
    {showReview && <span data-review={review?.outcome}>{outcome}</span>}
    <span title={receipt.submission_id}>任务版本 {receipt.task_revision} · 提交 {receipt.submission_id.slice(0, 8)}</span>
    {showReview && review?.reason && review.reason !== message.content && <p>{review.reason}</p>}
  </div>;
}
