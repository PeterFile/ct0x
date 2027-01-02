import { t } from "../../i18n/chat";
import { useEffect, useReducer, useRef, useState, useSyncExternalStore } from "react";
import { createPortal } from "react-dom";
import { ApiError, errorText, pendingWrites, request } from "../../api/client";
import { recordDiagnostic } from "../../api/diagnostics";
import { t as execution } from "../../i18n/execution";
import { directPath, validId } from "../../api/directChats";
import { useQuery } from "../../api/queries";
import type { Decision, DirectActivity as Activity, DirectChat, DirectReconciliation, Message } from "../../api/types";
import { publicTool } from "../../api/liveActivity";
import { Avatar } from "../../Avatar";
import { BotLink } from "./BotLink";
import { Toast } from "../../ui/Toast";
import { AlertBanner } from "../../ui/Alert";
import { Button } from "../../ui/Button";
import { Dialog } from "../../ui/Dialog";
import { directReconcileWarning } from "../workspace/writeDetails";
import { toolAction } from "../toolAction";
import type { useTimeline } from "./history";
import { directRosterNotice, phases } from "./liveStatus";
import type { PreviewReference } from "./MessageContent";
import { StreamingMessage } from "./StreamingMessage";
import { HandoffApproval } from "./BotHandoffs";

const statuses = {
  queued: "排队中", starting: "正在启动", running: "生成中", succeeded: "已结束",
  failed: "执行失败", aborted: "执行中断", unknown: "执行结果未知",
} as const;

function ReconcileDirect({ chat, turn, fresh, onSettled }: {
  chat: DirectChat; turn: string; fresh: boolean; onSettled: (turn: string) => void;
}) {
  const trigger = useRef<HTMLButtonElement>(null);
  const dialog = useRef<HTMLDialogElement>(null);
  const cancel = useRef<HTMLButtonElement>(null);
  const [busy, setBusy] = useState(false);
  const [failure, setFailure] = useState("");

  function close() {
    dialog.current?.close();
    trigger.current?.focus({ preventScroll: true });
  }

  async function confirm() {
    if (busy || !fresh || !dialog.current?.open) return;
    setBusy(true);
    setFailure("");
    try {
      const receipt = await request<DirectReconciliation>(directPath(chat.id) + "/reconcile", {
        method: "POST", body: { turn_id: turn },
      });
      if (!dialog.current?.open) return;
      recordDiagnostic("execution.confirmed");
      close();
      onSettled(receipt.turn_id);
    } catch (error) {
      const unknown = error instanceof ApiError && !error.status;
      recordDiagnostic(unknown ? "execution.unknown" : "execution.failed");
      setFailure(unknown ? execution("无法确认这次处理结果。请在收件箱核对原操作。") : execution("暂时无法确认工作已停止。请检查现有结果，稍后重新检查。"));
    } finally {
      setBusy(false);
    }
  }

  return <div className="live-progress">
    <Button ref={trigger} type="button" variant="link" className="live-review" aria-disabled={!fresh} onClick={() => {
      if (!fresh) return;
      dialog.current?.showModal();
      cancel.current?.focus();
    }}>{t("核对私聊执行")}</Button>
    {createPortal(<Dialog ref={dialog} title={t("核对私聊执行")} closeLabel={false} bodyClassName="ws-stack"
      busy={busy} dismissOnBackdrop={false} onCancel={event => { event.preventDefault(); close(); }}
      footer={<>
        <Button ref={cancel} variant="secondary" disabled={busy} onClick={close}>{t("取消")}</Button>
        <Button variant="destructive" disabled={busy || !fresh} loading={busy} onClick={confirm}>
          {busy ? t("正在核对…") : t("确认标记为失败")}
        </Button>
      </>}>
      <strong className="scope-confirm-name">{chat.title} · {chat.bot_name}</strong>
      <p>{t(directReconcileWarning)}</p>
      {failure && <p role="alert">{failure}</p>}
    </Dialog>, document.body)}
  </div>;
}

function watchVisibility(change: () => void) {
  document.addEventListener("visibilitychange", change);
  return () => document.removeEventListener("visibilitychange", change);
}

export function DirectActivity({ chat, messages, questions, revision, visible, refresh, onPreview }: {
  questions?: ReadonlyMap<string, Decision>;
  chat: DirectChat; messages: Message[]; revision: number; visible: boolean; refresh: () => void; onPreview: (preview: PreviewReference) => void;
}) {
  const path = directPath(chat.id);
  const [tick, poll] = useReducer(value => value + 1, 0);
  const [confirmed, setConfirmed] = useState("");
  const foreground = useSyncExternalStore(watchVisibility, () => !document.hidden);
  const snapshot = useQuery<Activity>(visible && foreground ? path + "/activity" : "", revision + tick);
  const { data, error } = snapshot;
  const fresh = "revision" in snapshot && snapshot.revision === revision + tick;
  const state = data?.state;
  const turn = data?.turn_id;
  const waiting = state === "running" && turn && questions && Array.from(questions.values()).some(item =>
    item.status === "open" && item.author_turn_id === turn && (!item.expires_at || Date.parse(item.expires_at) > Date.now()));
  const active = state === "queued" || state === "starting" || state === "running";
  const running = useRef<string | undefined>(undefined);
  useEffect(() => {
    if (!data || error) return;
    if (running.current && (!active || running.current !== data.turn_id)) refresh();
    running.current = active ? data.turn_id : undefined;
    if (!active) return;
    const timer = window.setTimeout(poll, 500);
    return () => window.clearTimeout(timer);
  }, [data, active, error, refresh]);
  useEffect(() => {
    if (!confirmed) return;
    const timer = window.setTimeout(() => setConfirmed(""), 4000);
    return () => window.clearTimeout(timer);
  }, [confirmed]);
  const publishedId = data?.message_id;
  const published = (state === "failed" || state === "aborted") && publishedId &&
    messages.some(message => message.id === publishedId && message.source_kind === "platform");
  const showRun = state && state !== "succeeded" && !published && (!confirmed || confirmed !== data.turn_id);
  if (!visible) return null;
  const notice = confirmed && <Toast compact items={[{
    id: confirmed, title: t("已将本轮标记为失败，未重发原消息。"), variant: "info", dismissible: false,
  }]} onDismiss={() => setConfirmed("")} />;
  const activity = error || showRun || !!data?.handoffs?.length;
  const phase = active && !error ? data?.phase : undefined;
  const step = phase === "working" && data?.tool ? toolAction(publicTool(data.tool)).name : undefined;
  const mood = error || !active ? undefined : waiting ? "question" :
    phase === "working" || phase === "responding" || phase === "thinking" ? phase : "waiting";
  return <>{notice}{activity && <section className="live-activity" aria-label={t("当前运行")}>
    {data?.handoffs?.map(item => <HandoffApproval key={item.id} chat={chat.id} item={item}
      fresh={fresh && !error} refresh={() => { poll(); refresh(); }} />)}
    {error && <AlertBanner size="sm" variant="danger" className="history-state" title={<>{t("私聊活动读取失败，")}{error}</>} action={{ label: t("重新读取"), onClick: poll }} />}
    {showRun && <article className="live-run" data-turn={data.turn_id} data-state={state} data-compact={!data.text} aria-label={chat.bot_name}>
      <div>
        {data.text && <StreamingMessage key={`${path}:${data.turn_id}`} active={state === "running" && !!data.turn_id && !waiting && !error}
          content={data.text} path={path} onPreview={onPreview} />}
        <div className="direct-step">
          <BotLink botId={chat.bot_id} plain><Avatar id={chat.bot_id} size={40} mood={mood} /></BotLink>
          <small role="status">{error ? t("上次状态") : waiting ? t("等待回答") : step || (phase && phases[phase]) || t(statuses[state])}</small>
        </div>
        {data.reason && state !== "unknown" && <p role="alert" className="live-reason">{directRosterNotice(data.reason) ?? data.reason}</p>}
        {!error && state === "unknown" && validId(data.turn_id) &&
          <ReconcileDirect key={data.turn_id} chat={chat} turn={data.turn_id} fresh={fresh}
            onSettled={turn => { setConfirmed(turn); refresh(); }} />}
      </div>
    </article>}
  </section>}</>;
}

export function DirectRead({ chat, timeline, messages, refresh }: {
  chat: DirectChat; timeline: ReturnType<typeof useTimeline>; messages: Message[]; refresh: () => void;
}) {
  const { list, attentive, reading } = timeline;
  const path = directPath(chat.id) + "/read";
  const through = useRef(0);
  const [error, setError] = useState("");
  const { first_unread_message_id: first, unread } = chat;
  useEffect(() => {
    const node = list.current;
    if (!attentive || !node || !unread || !first) return;
    const start = messages.findIndex(message => message.id === first);
    if (start === -1) return;
    const candidates = new Map(messages.slice(start).map(message => [message.id, message]));
    function mark(message: Message) {
      if (message.sequence <= through.current) return;
      through.current = message.sequence;
      const body = { through_message_id: message.id };
      if (pendingWrites().some(write => write.path === path && (write.body as DirectChat)?.through_message_id === message.id)) {
        setError(t("已读位置待确认，请到「收件箱」核对。"));
        return;
      }
      void request(path, { method: "POST", body }).then(() => {
        setError("");
        refresh();
      }, reason => setError(t("已读位置更新失败，") + errorText(reason)));
    }
    if (typeof IntersectionObserver === "undefined") {
      if (reading) mark(messages.at(-1)!);
      return;
    }
    const observer = new IntersectionObserver(entries => {
      let last: Message | undefined;
      for (const entry of entries) {
        if (!entry.isIntersecting || !entry.intersectionRect.height) continue;
        const message = candidates.get((entry.target as HTMLElement).dataset.message!);
        if (message && (!last || message.sequence > last.sequence)) last = message;
      }
      if (last && node?.isConnected && !document.hidden && document.hasFocus() && !document.querySelector("dialog[open]")) mark(last);
    }, { root: node, rootMargin: `-${Number.parseFloat(getComputedStyle(node).paddingTop) || 0}px 0px 0px` });
    for (const row of node.querySelectorAll<HTMLElement>("[data-message]")) {
      if (candidates.has(row.dataset.message!)) observer.observe(row);
    }
    return () => observer.disconnect();
  }, [attentive, reading, list, first, unread, messages, path, refresh]);
  return error && unread ? <p role="alert" className="history-state">{error}</p> : null;
}
