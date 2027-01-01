import { useEffect, useLayoutEffect, useReducer, useRef, useState } from "react";
import { checkinPath, checkinTarget, inPrimaryChat, sameCheckin, type BotCheckins, type Checkin, type CheckinKey } from "../../api/botCheckins";
import { errorText, pendingWrites, request, type Write } from "../../api/client";
import { directPath } from "../../api/directChats";
import { isClient } from "../../api/clientState";
import { useQuery } from "../../api/queries";
import type { BotConversation, Decision, DirectChat } from "../../api/types";
import { t } from "../../i18n/workspace";
import { Button } from "../../ui/Button";
import { Dialog, useDialogExit } from "../../ui/Dialog";
import { formatShortDateTime } from "../../ui/format";
import { pendingDecisionAnswer } from "../inbox/Inbox";
import { BotPortrait } from "../members/Bots";
import "./bot-checkins.css";

type Source = {
  primary?: BotConversation;
  chat?: DirectChat;
  revision: number;
  decisions?: Decision[];
  decisionError?: string;
  retryQuestions?: () => void;
  location?: string;
  beforeLocate?: (leave: () => void) => void;
  writes: Write[];
  onProfile: (id: string) => void;
  onLocate: (d: Decision) => void;
};

function hasPendingDismiss(item: CheckinKey, writes: Write[]) {
  return writes.some(write => write.method === "PUT" && /^\/api\/v1\/bots\/[^/]+\/check-ins\/dismiss$/.test(write.path) && sameCheckin(item, write.body));
}

function currentItems(data: BotCheckins | undefined, bot: string, decisions?: Decision[]) {
  if (!data || data.bot_id !== bot || !Array.isArray(data.items)) return [];
  return data.items.filter(item => sameCheckin(item, item) && Number.isFinite(Date.parse(item.at)) &&
    (item.kind === "welcome" ? item.version === 1 : checkinTarget(item, decisions)));
}

function useCheckinFocus() {
  const returnTo = useRef<HTMLButtonElement | undefined>(undefined);
  useLayoutEffect(() => {
    const trigger = returnTo.current;
    if (!trigger) return;
    returnTo.current = undefined;
    if (document.activeElement !== document.body && document.activeElement !== trigger) return;
    const controls = [trigger, ...document.querySelectorAll<HTMLElement>('[data-route="inbox"]'),
      ...document.querySelectorAll<HTMLElement>(".composer-line textarea, .sidebar-toggle")];
    for (const control of controls) {
      if (!control.isConnected || control.closest('[inert], [hidden], [aria-hidden="true"]')) continue;
      control.focus({ preventScroll: true });
      if (document.activeElement === control) break;
    }
  });
  return returnTo;
}

function useCheckinLocation(source: Source, path: string, data: BotCheckins | undefined, refresh: () => void) {
  const latest = useRef<{ source: Source; data?: BotCheckins } | undefined>(undefined);
  useLayoutEffect(() => { latest.current = { source, data }; });
  useLayoutEffect(() => () => { latest.current = undefined; }, []);
  return (question: Decision) => {
    if (!source.beforeLocate) return source.onLocate(question);
    const key: CheckinKey = { id: question.id, version: question.version, kind: question.relay === "direct_chat" ? "direct" : "channel" };
    source.beforeLocate(() => {
      const initial = latest.current;
      if (!initial?.data || initial.data.bot_id !== source.primary?.id || !initial.data.items.some(item => sameCheckin(key, item))) return;
      void request<BotCheckins>(path).then(checked => {
        const current = latest.current?.source;
        if (!current?.primary || current.primary.id !== source.primary?.id || latest.current?.data !== initial.data ||
            current.location !== initial.source.location || current.revision !== initial.source.revision) return;
        const target = checkinTarget(key, current.decisions);
        if (target?.source_message_id === question.source_message_id && !pendingDecisionAnswer(target, pendingWrites()) &&
            currentItems(checked, current.primary.id, current.decisions).some(item => sameCheckin(key, item))) {
          current.onLocate(target);
        } else refresh();
      }, refresh);
    });
  };
}

export function useBotCheckins(source: Source) {
  const { primary, chat, revision, decisions, writes, onProfile } = source;
  const returnTo = useCheckinFocus();
  const [tick, refresh] = useReducer(n => n + 1, 0);
  const [entry, setEntry] = useState<{ bot: string; trigger: HTMLButtonElement }>();
  const path = primary?.primary && !primary.team_host_id && !isClient ? checkinPath(primary.id) : "";
  const result = useQuery<BotCheckins>(path, revision + tick);
  const current = !result.error && result.revision === revision + tick && primary && result.data?.bot_id === primary.id ? result.data : undefined;
  const locate = useCheckinLocation(source, path, current, refresh);
  useEffect(() => {
    if (!current?.next_ms || current.next_ms < 1 || !Number.isSafeInteger(current.next_ms)) return;
    const timer = window.setTimeout(refresh, Math.min(current.next_ms, 2147483647));
    return () => window.clearTimeout(timer);
  }, [current]);
  useEffect(() => {
    if (!path) return;
    function resume() {
      if (!document.hidden) refresh();
    }
    document.addEventListener("visibilitychange", resume);
    return () => document.removeEventListener("visibilitychange", resume);
  }, [path]);
  useLayoutEffect(() => {
    if (entry && entry.bot !== primary?.id) {
      returnTo.current = entry.trigger;
      setEntry(undefined);
    }
  }, [entry, primary?.id, returnTo]);
  if (!path || !primary) return {};
  const items = currentItems(current, primary.id, decisions);
  const count = items.filter(item => item.kind !== "welcome").length;
  const title = count ? t("{0} 的跟进", primary.name) : t("{0} 向你问好", primary.name);
  const show = (trigger: HTMLButtonElement) => setEntry({ bot: primary.id, trigger });
  const open = entry?.bot === primary.id;
  const visible = items.length > 0;
  const pending = chat && writes.some(write => write.path === directPath(chat.id) + "/messages");
  const needsQuestions = current?.items.some(item => item.kind !== "welcome");
  return {
    notice: (visible || open) && <button className="notification-button checkin-trigger" type="button" aria-haspopup="dialog"
      aria-expanded={open} onClick={event => show(event.currentTarget)}>
      <BotPortrait bot={primary} size={22} />
      <span>{title}</span>
      {count > 0 && <span className="notification-count" aria-label={t("{0} 个问题待确认", count)}>{count}</span>}
    </button>,
    card: visible && !pending && inPrimaryChat(primary, chat, current?.chat_id) && <section className="checkin-card" aria-label={t("主 Bot 跟进")}>
      <span>{t("主 Bot 跟进")}</span>
      <button type="button" className="checkin-name" aria-label={t("查看 {0} 的资料", primary.name)} onClick={() => onProfile(primary.id)}>
        <BotPortrait bot={primary} size={28} /><strong>{primary.name}</strong>
      </button>
      <p>{count ? t("还有 {0} 个问题等你确认。", count) : t("你好，我会在这里提醒你还有哪些事需要确认。")}</p>
      <Button variant="outline" size="sm" onClick={event => show(event.currentTarget)}>{t("查看跟进")}</Button>
    </section>,
    dialog: open && <CheckinDialog key={entry.bot} primary={primary} items={items} decisions={decisions} writes={writes}
      trigger={entry.trigger} onClose={restore => {
        if (restore) returnTo.current = entry.trigger;
        setEntry(undefined);
      }} onLocate={locate} onRefresh={refresh} error={result.error}
      decisionError={needsQuestions ? source.decisionError : undefined} retryQuestions={source.retryQuestions}
      ready={!!current && (!needsQuestions || !!decisions || !!source.decisionError)} />,
  };
}

type DialogProps = Pick<Source, "decisions" | "writes" | "onLocate" | "decisionError" | "retryQuestions"> & {
  primary: BotConversation;
  items: Checkin[];
  ready: boolean;
  error?: string;
  trigger: HTMLButtonElement;
  onClose: (restore: boolean) => void;
  onRefresh: () => void;
};

function CheckinDialog(props: DialogProps) {
  const { primary, items, ready, error, trigger, writes, onRefresh } = props;
  const path = checkinPath(primary.id);
  const [busy, setBusy] = useState(false);
  const [failure, setFailure] = useState("");
  const latest = useRef<DialogProps | null>(null);
  const heading = useRef<HTMLHeadingElement>(null);
  const jump = useRef<CheckinKey | undefined>(undefined);
  useLayoutEffect(() => { latest.current = props; });
  useLayoutEffect(() => () => { latest.current = null; }, []);
  const exit = useDialogExit(() => {
    const current = latest.current;
    const item = jump.current;
    const target = item && current?.ready && current.items.some(value => sameCheckin(item, value)) &&
      checkinTarget(item, current.decisions);
    const canLocate = !!target && !pendingDecisionAnswer(target, pendingWrites());
    props.onClose(!canLocate);
    if (canLocate) props.onLocate(target);
  });

  async function act(item: Checkin, dismiss: boolean) {
    if (busy || !latest.current?.ready) return;
    setFailure("");
    setBusy(true);
    try {
      const checked = await request<BotCheckins>(path);
      const current = latest.current;
      if (!current) return;
      const target = checkinTarget(item, current.decisions);
      if (!current.ready || !current.items.some(value => sameCheckin(item, value)) ||
          !currentItems(checked, primary.id, current.decisions).some(value => sameCheckin(item, value)) ||
          (item.kind !== "welcome" && (!target || pendingDecisionAnswer(target, pendingWrites())))) {
        setFailure(t("跟进事项已变化，请查看最新状态。"));
        onRefresh();
        return;
      }
      if (!dismiss) {
        jump.current = item;
        exit.onDismiss();
        return;
      }
      if (hasPendingDismiss(item, pendingWrites())) return;
      const { kind, id, version } = item;
      await request(path + "/dismiss", { method: "PUT", body: { kind, id, version } });
      if (!latest.current) return;
      heading.current?.focus({ preventScroll: true });
      onRefresh();
    } catch (cause) {
      if (latest.current) setFailure(errorText(cause));
    } finally {
      if (latest.current) setBusy(false);
    }
  }

  return <Dialog {...exit} trigger={trigger} busy={busy} title={t("{0} 的跟进", primary.name)} headingRef={heading}
    icon={<BotPortrait bot={primary} size={28} />} bodyClassName="checkin-list">
    {props.decisionError && <p role="alert">{props.decisionError} <Button variant="link" onClick={props.retryQuestions}>{t("重新读取")}</Button></p>}
    {error ? <p role="alert">{error} <Button variant="link" onClick={onRefresh}>{t("重新读取")}</Button></p> :
      !ready ? <p role="status">{t("正在核对跟进事项…")}</p> :
      !items.length ? !props.decisionError && <p role="status">{t("没有待跟进的事项。")}</p> : items.map(item => {
        const pending = hasPendingDismiss(item, writes);
        const welcome = item.kind === "welcome";
        const label = item.kind === "direct" ? t("私聊待答") : t("频道待答");
        return <section key={item.kind + item.id} className="checkin-item">
          {welcome ? <p>{t("你好，我会在这里提醒你还有哪些事需要确认。")}</p> :
            <div><strong>{label}</strong><time dateTime={item.at}>{formatShortDateTime(item.at)}</time></div>}
          <div>
            {!welcome && <Button size="sm" variant="secondary" disabled={busy} onClick={() => void act(item, false)}>{t("查看原问题")}</Button>}
            {pending && !busy ? <span role="status">{t("正在确认是否保存")}</span> :
              <Button size="sm" variant="ghost" disabled={busy} onClick={() => void act(item, true)}>{welcome ? t("知道了") : t("忽略")}</Button>}
          </div>
        </section>;
      })}
    {failure && <p role="alert">{failure}</p>}
  </Dialog>;
}
