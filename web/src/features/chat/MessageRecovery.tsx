import { t } from "../../i18n/chat";
import { useEffect, useMemo, useState, type ReactNode } from "react";
import { api, channelPath, errorText, query, request } from "../../api/client";
import { readPages } from "../../api/queries";
import type { Message, ReconcileResult, UnknownAttempt } from "../../api/types";
import { ReconcileControls, ReconcileReceipt } from "../operations/runtime";
import { runStates } from "../operations/tasks";
import { useWrite } from "../operations/shared";
import type { RecipientNames } from "./mentions";
import { AlertBanner } from "../../ui/Alert";
import "./message-recovery.css";

function RecoveryPanel({ attempt, name, refresh, onSettled }: {
  attempt: UnknownAttempt;
  name: string;
  refresh: () => void;
  onSettled: (receipt: ReconcileResult, text: string) => void;
}) {
  const write = useWrite(request, refresh);
  return <div className="ops message-recovery" role="group" aria-label={t("{0}的运行结果待核对", name)}>
    <ReconcileControls attempt={attempt} write={write} label={t("{0} 运行结果待核对", name)}
      onSettled={result => onSettled(result, t("{0} 已核对，{1}。未重发原消息。", name, runStates[result.attempt.state]))} />
    {write.feedback}
  </div>;
}

export function useMessageRecovery(path: string, items: Message[], names: RecipientNames, revision: number, enabled: boolean) {
  const waiting = useMemo(() => new Map(items.filter(message => message.route?.queue_state === "awaiting_reconciliation" &&
    message.route.recipient_member_ids?.length && message.channel_id && channelPath(message) === path).map(message => [message.id, message])), [items, path]);
  const source = enabled && waiting.values().next().value;
  const url = source ? query(api + "/me/unknown-attempts", { project_id: source.project_id, channel_id: source.channel_id }) : "";
  const [result, setResult] = useState<{ url: string; attempts?: UnknownAttempt[]; error?: string }>();
  const [receipts, setReceipts] = useState<Map<string, { message: string; text: string; result: ReconcileResult }>>(() => new Map());
  const [retry, setRetry] = useState(0);
  useEffect(() => {
    if (!url) {
      setResult(undefined);
      return;
    }
    const controller = new AbortController();
    const { signal } = controller;
    readPages<UnknownAttempt>(url, signal).then(attempts => {
      if (!signal.aborted) setResult({ url, attempts });
    }, error => {
      if (!signal.aborted) setResult({ url, error: errorText(error) });
    });
    return () => controller.abort();
  }, [url, revision, retry]);

  const byMessage = new Map<string, ReactNode[]>();
  function append(message: string, node: ReactNode) {
    const group = byMessage.get(message) ?? [];
    group.push(node);
    byMessage.set(message, group);
  }
  for (const [id, receipt] of receipts) {
    append(receipt.message, <div className="ops message-reconciled" key={id}>
      <ReconcileReceipt receipt={receipt.result} message={receipt.text} />
    </div>);
  }
  if (!source || result?.url !== url) return byMessage;
  const refresh = () => setRetry(n => n + 1);
  if (!result.attempts) {
    append(source.id, <AlertBanner key="retry" size="sm" variant="danger" title={<>{t("待核对运行读取失败：")}{result.error}</>}
      action={{ label: t("重试读取待核对运行"), onClick: () => { setResult(undefined); refresh(); } }} />);
    return byMessage;
  }
  const seen = new Set(receipts.keys());
  for (const attempt of result.attempts) {
    const message = attempt.trigger_message_id && waiting.get(attempt.trigger_message_id);
    if (!message || !attempt.id || !attempt.turn_id || attempt.state !== "unknown" || seen.has(attempt.id) ||
      attempt.project_id !== message.project_id || attempt.channel_id !== message.channel_id ||
      (message.task_id && attempt.task_id !== message.task_id) || !message.route?.recipient_member_ids?.includes(attempt.actor_id)) continue;
    seen.add(attempt.id);
    append(message.id, <RecoveryPanel key={attempt.id} attempt={attempt} name={names.get(attempt.actor_id)?.recipient ?? t("成员 {0}", attempt.actor_id)}
      refresh={refresh} onSettled={(result, text) => setReceipts(previous => new Map(previous).set(attempt.id, { message: message.id, text, result }))} />);
  }
  return byMessage;
}
