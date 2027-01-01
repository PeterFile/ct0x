import { useEffect, useMemo, useState, type ReactNode } from "react";
import { api, channelPath, query } from "../../api/client";
import { readPages } from "../../api/queries";
import type { Message, ReconcileResult, UnknownAttempt } from "../../api/types";
import { t } from "../../i18n/execution";
import { AlertBanner } from "../../ui/Alert";
import { ExecutionRecovery, resultText } from "../operations/ExecutionRecovery";
import type { RecipientNames } from "./mentions";
import "./message-recovery.css";

function memberLabel(names: RecipientNames, id: string) {
  const member = names.get(id);
  if (!member) return t("成员");
  if (!member.shared || !member.recipient.endsWith(" " + id)) return member.recipient;
  const position = [...names.keys()].filter(key => names.get(key)?.name === member.name).indexOf(id);
  return member.name + " " + (position + 1);
}

export function useMessageRecovery(path: string, items: Message[], names: RecipientNames, revision: number, enabled: boolean) {
  const waiting = useMemo(() => new Map(items.filter(message => message.route?.queue_state === "awaiting_reconciliation" &&
    message.route.recipient_member_ids?.length && message.channel_id && channelPath(message) === path).map(message => [message.id, message])), [items, path]);
  const source = enabled && waiting.values().next().value;
  const url = source ? query(api + "/me/unknown-attempts", { project_id: source.project_id, channel_id: source.channel_id }) : "";
  const [receipts, setReceipts] = useState<Map<string, { message: string; name: string; result: ReconcileResult }>>(() => new Map());
  const [retry, setRetry] = useState(0);
  const current = revision + retry;
  const [result, setResult] = useState<{ url: string; revision: number; data?: UnknownAttempt[] }>();
  useEffect(() => {
    if (!url) {
      setResult(undefined);
      return;
    }
    const controller = new AbortController();
    const { signal } = controller;
    readPages<UnknownAttempt>(url, signal).then(data => {
      if (!signal.aborted) setResult({ url, revision: current, data });
    }, () => {
      if (!signal.aborted) setResult({ url, revision: current });
    });
    return () => controller.abort();
  }, [url, current]);

  const byMessage = new Map<string, ReactNode[]>();
  const reviewing = new Set<string>();
  function append(message: string, node: ReactNode) {
    const group = byMessage.get(message) ?? [];
    group.push(node);
    byMessage.set(message, group);
  }
  for (const [id, receipt] of receipts) {
    append(receipt.message, <p key={id} className="message-reconciled" role="status">{receipt.name} {resultText(receipt.result)}</p>);
  }
  if (!source || result?.url !== url || result.revision !== current) return { byMessage, reviewing };
  const refresh = () => setRetry(n => n + 1);
  if (!result.data) {
    append(source.id, <AlertBanner key="retry" size="sm" variant="danger" title={t("暂时无法读取工作结果，请稍后重试。")}
      action={{ label: t("重新检查"), onClick: refresh }} />);
    return { byMessage, reviewing };
  }
  const seen = new Set(receipts.keys());
  for (const attempt of result.data) {
    const message = attempt.trigger_message_id && waiting.get(attempt.trigger_message_id);
    if (!message || !attempt.id || !attempt.turn_id || !["unknown", "cancel_requested"].includes(attempt.state) || seen.has(attempt.id) ||
      attempt.project_id !== message.project_id || attempt.channel_id !== message.channel_id ||
      (message.task_id && attempt.task_id !== message.task_id) || !message.route?.recipient_member_ids?.includes(attempt.actor_id)) continue;
    seen.add(attempt.id);
    reviewing.add(attempt.turn_id);
    const name = memberLabel(names, attempt.actor_id);
    append(message.id, <div key={attempt.id} className="ops message-recovery" role="group" aria-label={t("{0} 的工作结果", name)}>
      <ExecutionRecovery attempt={attempt} label={t("{0} 暂时无法确认是否完成", name)} onSettled={result => {
        setReceipts(previous => new Map(previous).set(attempt.id, { message: message.id, name, result }));
        refresh();
      }} />
    </div>);
  }
  return { byMessage, reviewing };
}
