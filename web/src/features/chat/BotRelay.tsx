import { useId, useLayoutEffect, useReducer, useRef, useState } from "react";
import { createPortal } from "react-dom";
import {
  checkRelayReceipt, decideRelay, pendingRelay, readRelay, relayFile, relaySteps,
  type Relay, type RelayDecision, type RelayPeer, type RelayStep, type RelayTarget,
} from "../../api/botRelay";
import { isClient } from "../../api/clientState";
import { directPath, inDirectChat, validId } from "../../api/directChats";
import type { DirectChat, Message } from "../../api/types";
import { t } from "../../i18n/relay";
import { Button } from "../../ui/Button";
import { Dialog } from "../../ui/Dialog";
import type { DirectList } from "../workspace/DirectChats";
import { BotLink } from "./BotLink";
import "./bot-relay.css";

export type RelayAccess = { workspace: string; bots: RelayPeer[]; revision: string };
type Navigation = Pick<DirectList, "current" | "chats" | "error" | "open" | "refresh">;
type Source = { direct: DirectChat; list: Navigation; access: RelayAccess; revision: number; visible: boolean };
type Snapshot = { revision: number; data?: Relay };

const states = {
  pending: "待确认", running: "正在接力", stopping: "正在停止", succeeded: "全部完成",
  dismissed: "已取消接力", failed: "接力失败", unknown: "结果待核对",
} as const;
const progress = { waiting: "等待", running: "已派发", succeeded: "已完成", failed: "失败", unknown: "结果待核对" } as const;

export function BotRelay({ direct, proposal, list, access, active, revision, visible = true }: {
  direct: DirectChat; proposal: Message & { relay_id?: string }; list?: Navigation;
  access?: RelayAccess; active: boolean; revision: number; visible?: boolean;
}) {
  const id = proposal.relay_id;
  if (!active || isClient || !access || !validId(access.workspace) || !list || list.error || list.current !== direct.id ||
      !validId(direct.id) || !validId(direct.bot_id) || direct.branch || direct.read_only || direct.team_host_id || direct.handoff ||
      !validId(id) || !validId(proposal.id) || proposal.id === id || proposal.inherited_author || proposal.handoff_request ||
      proposal.source_kind !== "platform" || proposal.sender_id !== "platform" || !inDirectChat(proposal, directPath(direct.id)) ||
      proposal.reply_to_message_id !== undefined && proposal.reply_to_message_id !== id ||
      proposal.quoted_source_kind !== undefined && proposal.quoted_source_kind !== "local_user_chat" ||
      (proposal.project_id ?? "") !== (direct.project_id ?? "")) return null;
  const key = JSON.stringify([access.workspace, direct.id, direct.bot_id, direct.project_id, proposal.id, id, access.revision]);
  return <RelayRecord key={key} direct={direct} id={id} revision={revision} access={access} list={list} visible={visible} />;
}

function RelayRecord({ direct, id, list, access, revision, visible }: Source & { id: string }) {
  const [snapshot, update] = useState<Snapshot>();
  const [tick, reread] = useReducer(n => n + 1, 0);
  const [busy, setBusy] = useState(false);
  const [rejected, setRejected] = useState(false);
  const [failure, fail] = useState<"decision" | "file" | "receipt">();
  const checking = useRef<AbortController>(undefined);
  const status = useRef<HTMLSpanElement>(null);
  const { workspace, bots } = access;
  const chat = direct.id;
  const target = { workspace, chat, message: id };
  const terminal = snapshot?.data && ["dismissed", "succeeded", "failed"].includes(snapshot.data.state);
  const watch = terminal && snapshot ? snapshot.revision : revision;
  const current = snapshot?.revision === watch ? snapshot : undefined;
  const data = current?.data;
  const locked = pendingRelay(target);
  const owner = bots.find(bot => bot.id === direct.bot_id);
  const original = owner?.primary === true && !owner.team_host_id && owner.name === direct.bot_name;
  const steps = data && original && (!rejected || data.state !== "pending") ? relaySteps(data, bots, direct.bot_id) : undefined;
  const pending = data?.state === "pending";
  const running = data?.state === "running";
  const blocked = data?.blocked || !original || !steps && (pending || running || data?.state === "succeeded");

  useLayoutEffect(() => {
    const controller = new AbortController();
    const { signal } = controller;
    readRelay({ workspace, chat, message: id }, signal).then(result => {
      if (!signal.aborted) update({ revision: watch, data: result });
    }, () => {
      if (!signal.aborted) update({ revision: watch });
    });
    return () => controller.abort();
  }, [workspace, chat, id, watch, tick]);

  useLayoutEffect(() => () => checking.current?.abort(), [visible, original, watch]);

  function reload() {
    update(undefined);
    fail(undefined);
    reread();
  }

  async function check() {
    if (!visible || !original || busy || checking.current || typeof locked !== "object") return;
    const controller = new AbortController();
    checking.current = controller;
    status.current?.focus({ preventScroll: true });
    setBusy(true);
    fail(undefined);
    try {
      const latest = await checkRelayReceipt(target, locked, controller.signal);
      if (controller.signal.aborted) return;
      update({ revision: watch, data: latest });
      list.refresh();
    } catch {
      if (!controller.signal.aborted) fail("receipt");
    } finally {
      checking.current = undefined;
      setBusy(false);
    }
  }

  async function decide(action: RelayDecision) {
    if (!visible || busy || locked || !data || !pending && !running || action === "confirm" && (!pending || blocked)) return;
    status.current?.focus({ preventScroll: true });
    setBusy(true);
    fail(undefined);
    try {
      setRejected(await decideRelay(target, action) === "rejected");
      list.refresh();
    } catch {
      fail("decision");
    } finally {
      setBusy(false);
      update(undefined);
      reread();
    }
  }

  const delivery = data?.state === "unknown" && original && !data.blocked && validId(data.delivery_chat_id) &&
    data.delivery_chat_id !== chat && list.chats?.find(item => item.id === data.delivery_chat_id && item.bot_id !== direct.bot_id &&
      item.handoff && !item.branch && !item.read_only && !item.team_host_id && item.project_id === direct.project_id &&
      steps?.some(step => step.state === "unknown" && step.recipient_id === item.bot_id && step.recipient_name === item.bot_name));
  const retry = <Button variant="link" size="sm" onClick={reload}>{t("重新读取")}</Button>;
  return <section className="bot-relay" aria-label={t("接力分工")}>
    <div className="bot-relay-head">
      <strong>{t("接力分工")}</strong>
      <span role="status" tabIndex={-1} ref={status}>{busy ? t("正在核对回执…") : !current ? t("正在读取…") :
        !data || locked ? t("结果待核对") : blocked && (pending || data.state === "succeeded") ? t("分工不可用") : t(states[data.state])}</span>
    </div>
    {!busy && current && (locked || !data || failure) && <p role="alert">
      {locked === "unavailable" ? t("无法读取本机写入记录，已暂停操作。") :
        locked && failure === "receipt" ? t("未核实原回执。已保留原请求，不会再次发送。") :
        locked ? t("写入结果待核对。已保留原请求，不会再次发送。") :
        failure === "file" ? t("无法核对文件。") : failure === "decision" ? t("未能确认操作，请核对原申请。") : t("无法核对这次接力。")}
      {visible && original && typeof locked === "object" &&
        <Button variant="link" size="sm" onClick={() => void check()}>{t("核对原回执")}</Button>} {retry}
    </p>}
    {!busy && data && !locked && <>
      {blocked && <p role="alert">{rejected && pending && !data.blocked ?
        t("服务未接收本次操作。请核对预算、分工和权限，或取消这次接力。") : t("无法核对收件人、分工或当前权限，已隐藏原内容。")}</p>}
      {running && <p>{t("取消可停止后续步骤，已经开始的工作可能产生费用。")}</p>}
      {data.state === "stopping" && <p>{t("正在核对已启动的步骤，请等待停止结果。")}</p>}
      {data.state === "failed" && <p>{t("接力未完成，不提供文件。")}</p>}
      {data.state === "unknown" && <p>{t("请核对原交接结果，暂不提供文件。")} {!failure && retry}</p>}
      {steps && (pending || running || data.state === "succeeded") ?
        <RelayPlan key={watch} steps={steps} target={target} state={data.state} revision={revision}
          visible={visible} decide={decide} refresh={() => { reload(); fail("file"); }} /> :
        (pending || running) && <Button size="sm" variant="secondary" onClick={() => void decide("dismiss")}>{t("取消接力")}</Button>}
    </>}
    {visible && !busy && delivery && <Button size="sm" variant="link" onClick={() => list.open(delivery.id)}>{t("核对原交接")}</Button>}
  </section>;
}

function RelayPlan({ steps, target, state, revision, visible, decide, refresh }: {
  steps: RelayStep[]; target: RelayTarget; state: Relay["state"]; revision: number; visible: boolean;
  decide: (action: RelayDecision) => Promise<void>; refresh: () => void;
}) {
  const prefix = useId();
  const [expanded, setExpanded] = useState<number[]>([]);
  const pending = state === "pending";
  const clipped = steps.map((step, i) => pending && Array.from(step.content).length > 108 && !expanded.includes(i));
  const first = clipped.indexOf(true);
  function expand(indices: number[], focus: number) {
    setExpanded(indices);
    document.getElementById(prefix + focus)?.focus({ preventScroll: true });
    document.getElementById(prefix + focus)?.scrollIntoView?.({ block: "nearest" });
  }
  return <>
    <ol>{steps.map((step, i) => {
      const chars = Array.from(step.content);
      const number = i + 1;
      return <li key={step.recipient_id}>
        <span className="bot-relay-number">{number}</span>
        <div>
          <div className="bot-relay-person">
            <BotLink botId={step.recipient_id} hoverCard={false}>{step.recipient_name}</BotLink>
            <span>{step.public_role || t("尚未公开职责。")}</span>
            {!pending && <span>{t(progress[step.state])}</span>}
          </div>
          <p id={prefix + i} tabIndex={-1} className="bot-relay-words">{clipped[i] ? chars.slice(0, 56).join("") + "…" : step.content}</p>
          {pending && chars.length > 108 && <Button variant="link" size="sm" aria-expanded={!clipped[i]} aria-controls={prefix + i}
            onClick={() => expand(clipped[i] ? [...expanded, i] : expanded.filter(index => index !== i), i)}>
            {clipped[i] ? t("展开第 {0} 步全文（{1} 字）", number, chars.length) : t("收起第 {0} 步全文", number)}
          </Button>}
          {step.output && <div className="bot-relay-files">
            {step.input && <span>{t("只读")} <code>{step.input}</code></span>}
            <span>{t("写入")} <code>{step.output}</code></span>
            {visible && state === "succeeded" && <RelayFile key={revision} index={i} target={target} steps={steps} refresh={refresh} />}
          </div>}
        </div>
      </li>;
    })}</ol>
    {pending && <div className="bot-relay-scope">
      <p>{steps[0].output ?
        t("仅本次 /workspace。每人只收到本步指令和上一份文件的只读副本，只能写入本步列出的文件。无法访问系统根目录或其他私聊。") :
        t("仅发送这一步的文字，不共享文件或其他私聊。")}</p>
      <p>{t("确认后按顺序自动执行，每人一次。")}</p>
    </div>}
    {(pending || state === "running") && <div className="bot-relay-actions">
      <Button variant="secondary" size="sm" onClick={() => void decide("dismiss")}>{t("取消接力")}</Button>
      {pending && (first < 0 ? <Button key="confirm" size="sm" onClick={() => void decide("confirm")}>{t("确认接力")}</Button> :
        <Button key="expand" size="sm" onClick={() => expand(steps.map((_, i) => i), first)}>{t("展开全部指令")}</Button>)}
    </div>}
  </>;
}

function RelayFile({ index, steps, target, refresh }: {
  index: number; steps: RelayStep[]; target: RelayTarget; refresh: () => void;
}) {
  const request = useRef<AbortController>(undefined);
  const [preview, show] = useState<{ trigger: HTMLButtonElement; text?: string }>();
  const name = steps[index].output!;
  useLayoutEffect(() => () => request.current?.abort(), []);

  function close() {
    request.current?.abort();
    request.current = undefined;
    show(undefined);
  }

  async function read(trigger?: HTMLButtonElement) {
    if (request.current || pendingRelay(target)) return;
    const controller = new AbortController();
    request.current = controller;
    if (trigger) show({ trigger });
    try {
      const file = await relayFile(target, steps, index, controller.signal);
      if (controller.signal.aborted || pendingRelay(target)) return;
      if (trigger) {
        show({ trigger, text: file.text });
      } else {
        const anchor = document.createElement("a");
        const url = URL.createObjectURL(new Blob([file.bytes], { type: "text/plain;charset=utf-8" }));
        try {
          anchor.href = url;
          anchor.download = file.name;
          anchor.click();
        } finally {
          URL.revokeObjectURL(url);
        }
      }
    } catch {
      if (!controller.signal.aborted) {
        show(undefined);
        refresh();
      }
    } finally {
      if (request.current === controller) request.current = undefined;
    }
  }

  return <>
    <Button variant="link" size="sm" aria-label={t("查看 {0}", name)}
      onClick={event => void read(event.currentTarget)}>{t("查看")}</Button>
    <Button variant="link" size="sm" aria-label={t("下载 {0}", name)}
      onClick={() => void read()}>{t("下载")}</Button>
    {preview && createPortal(<Dialog open title={name} trigger={preview.trigger} onDismiss={close}>
      {preview.text === undefined ? <span role="status">{t("正在读取…")}</span> :
        <pre className="bot-relay-text">{preview.text}</pre>}
    </Dialog>, document.body)}
  </>;
}
