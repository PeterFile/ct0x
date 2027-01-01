import { t } from "../../i18n/ops";
import { useEffect, useRef, useState, useSyncExternalStore } from "react";
import { EmptyState } from "../../ui/EmptyState";
import { Icon } from "../../Icon";
import { Terminal } from "@xterm/xterm";
import { FitAddon } from "@xterm/addon-fit";
import { checkRemoteWrite, pendingWrites, sendTerminalControl, subscribeJournal } from "../../api/client";
import { isClient } from "../../api/clientState";
import { watchStreamConnection } from "../../api/events";
import type { TerminalControl, TerminalFrame, TerminalRun } from "../../api/types";
import { Badge } from "../../ui/Badge";
import { Button } from "../../ui/Button";
import { statusTone, timestamp } from "../../ui/format";
import { Check, Form, SelectField, Submit, value } from "../../ui/FormControls";
import { Data } from "../../ui/ReadState";
import { channelPath, failure as apiFailure, id, useRead } from "./shared";
import type { PanelContext, Write } from "./shared";
import { currentOwner, terminalControl, type TerminalAccess, type TerminalOwner } from "./terminal-control";
import { latestTerminal, readTerminal, terminalChunk, terminalFinished, terminalStates, validControl } from "./terminal-stream";
import "@xterm/xterm/css/xterm.css";
import "./terminal.css";

const inputLimit = 16 * 1024;
const encoder = new TextEncoder();
type Launch = { windowId: string; issuedAt: number };
type Options = { can_control: boolean; providers: { id: string; display_name: string }[] };

function pendingTerminal(path: string) {
  return pendingWrites().filter(write => write.path === path).at(-1);
}

function usePending(path: string) {
  return useSyncExternalStore(subscribeJournal, () => pendingTerminal(path)?.key);
}

async function checkReceipt(path: string, key: string, signal: AbortSignal) {
  const prior = pendingTerminal(path);
  if (prior?.key !== key) return;
  try {
    if (await checkRemoteWrite(prior, signal)) return "confirmed";
  } catch (error) {
    if (apiFailure(error).status === 404) return "missing";
    throw error;
  }
}

export function TerminalRuns({ context, write }: { context: PanelContext; write: Write }) {
  const path = `${channelPath(context.scope!)}/terminal-runs`;
  const catalog = useRead<Options>(context, path + "/options", "retain");
  const runs = useRead<TerminalRun[]>(context, path, "retain");
  const [selected, select] = useState<{ id: string; launch?: Launch }>();
  const [observed, observe] = useState<TerminalRun>();
  const [preparing, prepare] = useState(false);
  const [failure, warn] = useState<Parameters<typeof t>[0]>();
  const opening = useRef<AbortController | undefined>(undefined);
  const main = useRef<HTMLElement>(null);
  const pending = usePending(path);
  const [missing, markMissing] = useState<string>();
  const another = !!pending && missing === pending && !runs.loading && !runs.error && !!runs.data;
  const providers = catalog.data?.providers ?? [];
  const options = providers.map(provider => [provider.id, provider.display_name] as const);
  const items = (runs.data ?? []).map(run => observed?.id === run.id ? latestTerminal(run, observed) : run);
  if (observed && !items.some(item => item.id === observed.id)) items.unshift(observed);
  const viewed = items.find(item => item.id === selected?.id) ?? items.find(item => !terminalFinished(item)) ?? items[0];
  const name = (run: TerminalRun) => providers.find(provider => provider.id === run.provider_id)?.display_name ?? t("终端程序");
  const url = viewed ? `${path}/${id(viewed.id)}` : "";
  const unavailable = context.readOnly || !catalog.data?.can_control || !!catalog.error;
  const disabled = unavailable || !!context.terminalOffline;

  useEffect(() => {
    const cancel = () => opening.current?.abort();
    const unwatch = watchStreamConnection(cancel);
    if (unavailable) cancel();
    return () => { unwatch(); cancel(); };
  }, [unavailable]);

  async function checkStart() {
    if (!pending || opening.current || document.hidden || write.busy || runs.loading) return;
    const abort = new AbortController();
    opening.current = abort;
    prepare(true);
    markMissing(undefined);
    warn(undefined);
    try {
      const receipt = await checkReceipt(path, pending, abort.signal);
      if (abort.signal.aborted) return;
      if (receipt === "missing") markMissing(pending);
      if (receipt === "confirmed" && write.path === path) write.dismiss();
    } catch {
      if (!abort.signal.aborted) warn("未能核对启动结果，已保留原请求。");
    } finally {
      opening.current = undefined;
      prepare(false);
      if (!abort.signal.aborted) runs.retry();
    }
  }

  async function start(data: FormData) {
    if (disabled || opening.current || document.hidden || write.busy) return;
    if (pending && (!another || !data.has("review"))) return;
    markMissing(undefined);
    const provider_id = value(data, "provider");
    const window_id = crypto.randomUUID();
    const abort = new AbortController();
    opening.current = abort;
    prepare(true);
    warn(undefined);
    try {
      const grant = await sendTerminalControl<TerminalControl>(path + "/control", "POST", { action: "prepare", window_id }, abort.signal);
      if (abort.signal.aborted) return;
      if (!validControl(grant) || !grant.can_control) throw new Error();
      const issuedAt = performance.now();
      const run = await write.send<TerminalRun>(path, "POST", { provider_id, rows: 24, cols: 80 }, {
        terminal: { window_id, stream_id: grant.stream_id, generation: grant.generation }, signal: abort.signal,
        key: pending ? crypto.randomUUID() : undefined,
        target: t("终端"), action: t("启动终端"), receipt: "",
      });
      if (run && !abort.signal.aborted) { select({ id: run.id, launch: { windowId: window_id, issuedAt } }); observe(run); }
    } catch {
      if (!abort.signal.aborted) warn("未取得启动许可，请检查主机设置和连接。");
    } finally {
      opening.current = undefined;
      prepare(false);
    }
  }

  return <div className="terminal-layout">
    {context.readOnly ? <p className="muted" role="status">{t("已归档，终端只读，无法启动、操作或输入。")}</p> :
      <Data data={catalog.data} error={catalog.error} label={t("终端程序")} retry={catalog.retry} loading={catalog.loading}>
        {!catalog.data?.can_control ? <p className="muted" role="status">{t("当前仅可旁观。请在主机的「设备与访问」中允许控制终端。")}</p> :
          !options.length ? <EmptyState compact announce={false} variant="no-results" title={t("暂无可用的终端程序。")} /> :
            (!pending || another) && <Form onSubmit={start}>
              {another && <Check name="review" label={t("我已核对终端运行记录，确认需要另启一个终端")} required />}
              <SelectField label={t("终端程序")} name="provider" options={options} required />
              <Submit label={another ? t("另启新终端") : t("接管并启动")} busy={preparing || write.busy || disabled} primary />
            </Form>}
      </Data>}
    {pending && !write.busy && <div className="button-row">
      <span role="status">{another ? t("未查到回执，原终端可能已启动。另启会保留原请求。") : t("启动结果待确认，请核对终端运行记录。")}</span>
      <Button type="button" variant="secondary" disabled={preparing || runs.loading} onClick={() => void checkStart()}>{t("核对启动结果")}</Button>
    </div>}
    {failure && <p role="alert">{t(failure)}</p>}
    {viewed && <section ref={main} className="terminal-main" aria-label={t("当前终端")}>
      <TerminalSurface key={url + (selected?.launch?.windowId ?? "")} url={url} run={viewed} name={name(viewed)} onRun={observe}
        launch={viewed.id === selected?.id ? selected.launch : undefined} write={write}
        readOnly={context.readOnly} request={context.request} />
    </section>}
    <aside className="terminal-sidebar" aria-label={t("终端运行记录")}>
      <Data data={runs.data} error={runs.error} label={t("终端运行记录")} retry={runs.retry} loading={runs.loading}>
        {items.length ? <>
          <h4>{t("终端运行记录")}</h4>
          <ul className="terminal-list">
            {items.map(run => <li key={run.id}><button type="button" aria-pressed={viewed?.id === run.id}
              onClick={() => {
                if (run.id !== viewed?.id) select({ id: run.id });
                main.current?.scrollIntoView?.({ block: "start" });
              }}>
              <span>{name(run)}</span><Badge data-state={run.state} data-tone={statusTone(run.state)}>{terminalStates[run.state]}</Badge>
              {timestamp(run.created_at)}
            </button></li>)}
          </ul>
        </> : <EmptyState compact align="center" announce={false} icon={<Icon name="terminal" size={32} />}
          title={t("本频道暂无终端运行。")} />}
      </Data>
    </aside>
  </div>;
}

function afterWrite(terminal: Terminal, bytes: Uint8Array, signal: AbortSignal) {
  return new Promise<void>(resolve => {
    const done = () => { signal.removeEventListener("abort", done); resolve(); };
    signal.addEventListener("abort", done, { once: true });
    terminal.write(bytes, done);
  });
}

type Command = "cancel" | "reconcile";
type Review = { key: string; lease: TerminalOwner; run?: TerminalRun };

function canCommand(action: Command, { state }: TerminalRun) {
  if (action === "reconcile") return !isClient && (state === "unknown" || state === "cancel_requested");
  return state === "starting" || state === "running" || !isClient && state === "unknown";
}

type Surface = {
  url: string; run: TerminalRun; name: string; onRun: (run: TerminalRun) => void;
  launch?: Launch; write: Write; readOnly?: boolean; request: PanelContext["request"];
};

function TerminalSurface({ url, run, name, onRun, launch, write, readOnly, request }: Surface) {
  const host = useRef<HTMLDivElement>(null);
  const reported = useRef(run);
  reported.current = latestTerminal(reported.current, run);
  const [connection, connect] = useState<"connecting" | "live" | "reconnecting" | "ended">("connecting");
  const [gap, showGap] = useState(false);
  const [notice, warn] = useState<Parameters<typeof t>[0]>();
  const [access, setAccess] = useState<TerminalAccess>();
  const control = useRef<ReturnType<typeof terminalControl> | undefined>(undefined);
  const startingWindow = useRef(launch);
  const pendingCancel = usePending(url + "/cancel");
  const pendingReconcile = usePending(url + "/reconcile");

  const [review, setReview] = useState<Review>();

  async function checkCommand(path: string, key: string, lease: TerminalOwner) {
    const query = { key, lease };
    setReview(query);
    warn(undefined);
    try {
      const receipt = await checkReceipt(path, key, lease.signal);
      if (!currentOwner(lease)) return;
      if (receipt === "confirmed" && write.path === path) write.dismiss();
      if (receipt !== "missing") return;
      const items = await request<TerminalRun[]>(channelPath(run) + "/terminal-runs", { signal: lease.signal });
      if (!currentOwner(lease) || pendingTerminal(path)?.key !== key) return;
      const fresh = items.find(item => item.id === run.id && item.project_id === run.project_id &&
        item.channel_id === run.channel_id && item.provider_id === run.provider_id);
      if (!fresh || !Object.hasOwn(terminalStates, fresh.state) || latestTerminal(reported.current, fresh) !== fresh) {
        warn("未能确认当前运行状态，请重新核对。");
        return;
      }
      onRun(fresh);
      setReview({ ...query, run: fresh });
    } catch {
      if (currentOwner(lease)) warn("核对失败，已保留原请求。");
    } finally {
      setReview(current => current === query ? undefined : current);
    }
  }

  async function command(action: Command, key?: string) {
    const lease = currentOwner(access?.owner);
    const path = `${url}/${action}`;
    if (!lease || readOnly || write.busy || !canCommand(action, reported.current) || pendingTerminal(path)?.key !== key) return;
    if (key && !reviewed(key, reported.current)) return checkCommand(path, key, lease);
    setReview(undefined);
    const result = await write.send<TerminalRun>(path, "POST", {}, {
      terminal: lease.proof, signal: lease.signal, key: key ? crypto.randomUUID() : undefined,
      target: name, action: action === "cancel" ? t("取消运行") : t("核对退出状态"), receipt: "",
    });
    if (lease.signal.aborted) return;
    if (result) onRun(result);
    else control.current?.stop(lease);
  }

  useEffect(() => {
    const element = host.current;
    if (!element) return;
    const lifetime = new AbortController();
    const signal = lifetime.signal;
    const rootStyle = getComputedStyle(document.documentElement);
    const token = (name: string, fallback: string) => rootStyle.getPropertyValue(name).trim() || fallback;
    const terminal = new Terminal({
      rows: 24, cols: 80, scrollback: 500, cursorBlink: false, screenReaderMode: true,
      fontFamily: token("--font-mono", 'ui-monospace, "SFMono-Regular", Consolas, monospace'),
      theme: {
        background: token("--color-canvas", "#0b0b0c"),
        foreground: token("--color-text", "#dfdfe4"),
        cursor: token("--color-accent", "#9ab9d9"),
      },
      windowOptions: {},
    });
    const fit = new FitAddon();
    terminal.loadAddon(fit);
    const suppress = [0, 1, 2, 8, 52].map(code => terminal.parser.registerOscHandler(code, () => true));
    terminal.open(element);
    terminal.textarea?.setAttribute("aria-label", t("终端输入"));
    if (terminal.textarea) terminal.textarea.readOnly = true;
    terminal.options.disableStdin = true;

    let cursor = 0;
    let sequence = 0;
    let live = false;
    let visible = !document.hidden;
    let attempt: AbortController | undefined;
    let retry: ReturnType<typeof setTimeout> | undefined;
    let delay = 400;
    let owner: TerminalOwner | undefined;
    let pendingBytes = 0;
    let inputBusy = false;
    const pending: Uint8Array[] = [];
    let sentSize = "";
    let resizeBusy = false;
    let resizeTimer: ReturnType<typeof setTimeout> | undefined;

    function editable() {
      return live && !readOnly && !signal.aborted && reported.current.state === "running"
        ? currentOwner(owner) : undefined;
    }

    function updateInput() {
      const disabled = !editable();
      terminal.options.disableStdin = disabled;
      if (terminal.textarea) terminal.textarea.readOnly = disabled;
      if (disabled) {
        if ((inputBusy || pending.length) && !signal.aborted) warn("终端输入未得到确认，请核对终端内容。");
        pending.length = 0;
        pendingBytes = 0;
        inputBusy = false;
      }
    }

    function permission(next?: TerminalAccess) {
      if (owner !== next?.owner) {
        owner = next?.owner;
        sentSize = "";
        resizeBusy = false;
        if (owner) scheduleResize();
      }
      if (signal.aborted) return;
      setAccess(next);
      updateInput();
    }

    async function flushInput(lease: TerminalOwner) {
      if (inputBusy) return;
      inputBusy = true;
      try {
        while (pending.length && editable() === lease) {
          const bytes = pending.shift()!;
          pendingBytes -= bytes.length;
          const next = sequence + 1;
          await sendTerminalControl(`${url}/input`, "POST", {
            sequence: next, data: btoa(String.fromCharCode(...bytes)),
          }, lease.signal, lease.proof);
          if (owner !== lease) return;
          sequence = Math.max(next, sequence);
        }
      } catch {
        if (owner === lease) attempt?.abort();
      } finally {
        if (owner === lease) inputBusy = false;
      }
    }

    const input = terminal.onData(text => {
      const lease = editable();
      if (!lease) return;
      if (text.length > inputLimit) { warn("单次输入过长，请分次发送。"); return; }
      const bytes = encoder.encode(text);
      if (bytes.length + pendingBytes > inputLimit || pending.length + Math.ceil(bytes.length / terminalChunk) > 32) {
        warn("终端输入等待确认，请分次发送。");
        return;
      }
      for (let offset = 0; offset < bytes.length; offset += terminalChunk) pending.push(bytes.subarray(offset, offset + terminalChunk));
      pendingBytes += bytes.length;
      void flushInput(lease);
    });

    function resize() {
      const proposed = fit.proposeDimensions();
      if (!proposed) return;
      const rows = Math.min(proposed.rows, 512);
      const cols = Math.min(proposed.cols, 512);
      if (rows !== terminal.rows || cols !== terminal.cols) terminal.resize(cols, rows);
      const size = `${rows}:${cols}`;
      const lease = editable();
      if (!lease || resizeBusy || sentSize === size) return;
      resizeBusy = true;
      void sendTerminalControl(`${url}/size`, "PUT", { rows, cols }, lease.signal, lease.proof).then(() => {
        if (owner !== lease) return;
        sentSize = size;
        if (terminal.rows !== rows || terminal.cols !== cols) scheduleResize();
      }, () => {
        if (owner !== lease) return;
        warn("终端尺寸尚未确认，请核对终端。");
        attempt?.abort();
      }).finally(() => { if (owner === lease) resizeBusy = false; });
    }

    function scheduleResize() {
      clearTimeout(resizeTimer);
      resizeTimer = setTimeout(resize, 120);
    }
    const observer = typeof ResizeObserver === "undefined" ? undefined : new ResizeObserver(scheduleResize);
    observer?.observe(element);
    scheduleResize();

    async function consume(frame: TerminalFrame, bytes: Uint8Array) {
      if (attempt?.signal.aborted) return;
      const prior = reported.current;
      const observed = latestTerminal(prior, frame.run);
      reported.current = observed;
      sequence = Math.max(sequence, frame.input_sequence);
      if (!live) { live = true; connect("live"); }
      if (prior.state !== observed.state || prior.updated_at !== observed.updated_at) {
        onRun(observed);
        scheduleResize();
      }
      if (!readOnly && !terminalFinished(observed)) control.current?.receive(frame.control);
      updateInput();
      if (frame.gap) showGap(true);
      if (frame.offset > cursor) {
        if (!frame.gap) throw new Error(t("终端数据偏移不连续。"));
        terminal.reset();
        cursor = frame.offset;
      }
      if (frame.next > cursor) {
        await afterWrite(terminal, bytes.subarray(cursor - frame.offset), signal);
        cursor = frame.next;
      }
    }

    function available() {
      return !signal.aborted && visible;
    }

    async function stream() {
      if (!available() || attempt) return;
      const current = new AbortController();
      attempt = current;
      const first = startingWindow.current;
      startingWindow.current = undefined;
      const windowId = first?.windowId ?? crypto.randomUUID();
      control.current = terminalControl(url, windowId, first?.issuedAt, current.signal, permission, () => {
        warn("终端控制已失效，请核对内容后重新接管。");
        current.abort();
      });
      let complete = false;
      try {
        await readTerminal(url, windowId, cursor, reported.current, current.signal, consume);
        complete = !current.signal.aborted && terminalFinished(reported.current);
      } catch {
        if (signal.aborted) return;
      } finally {
        if (live) delay = 400;
        live = false;
        current.abort();
        attempt = undefined;
        control.current = undefined;
      }
      if (signal.aborted) return;
      if (complete) { connect("ended"); return; }
      connect("reconnecting");
      if (available()) {
        retry = setTimeout(stream, delay);
        delay = Math.min(delay * 2, 5000);
      }
    }

    function reset() {
      clearTimeout(retry);
      attempt?.abort();
      if (!available()) connect("reconnecting");
      else if (!attempt) void stream();
    }
    const unwatch = watchStreamConnection(show => { visible = show; reset(); });
    reset();

    return () => {
      unwatch();
      lifetime.abort();
      attempt?.abort();
      clearTimeout(retry);
      observer?.disconnect();
      clearTimeout(resizeTimer);
      input.dispose();
      suppress.forEach(handler => handler.dispose());
      terminal.dispose();
    };
  }, [url, onRun, readOnly]);

  const live = !readOnly && connection === "live" && !terminalFinished(run);
  const mine = live && !!currentOwner(access?.owner);
  const disabled = !!access?.busy || write.busy;
  function reviewed(key: string, latest: TerminalRun) {
    return review?.key === key && review.lease === access?.owner &&
      review.run?.updated_at === latest.updated_at && review.run.state === latest.state;
  }
  function commandButton(action: Command, key?: string) {
    if (!canCommand(action, run)) return null;
    const cancel = action === "cancel";
    const check = key && !reviewed(key, run);
    const label = cancel ? t("取消运行") : t("核对退出状态");
    return <Button type="button" variant={cancel && !check ? "destructive" : "secondary"}
      disabled={disabled || review?.lease === access?.owner && !review?.run} onClick={() => void command(action, key)}>
      {check ? (cancel ? t("核对取消回执") : t("核对退出回执")) : key ? t("再次{0}", label) : label}
    </Button>;
  }
  const controlAction = (action: "take" | "release" | "revoke") => {
    warn(undefined);
    void control.current?.act(action);
  };

  return <>
    <header className="terminal-toolbar">
      <div>
        <h3><Icon name="terminal" size={18} /> {name}</h3>
        <Badge role="status" className="terminal-state" data-state={run.state} data-tone={statusTone(run.state)}>{terminalStates[run.state]}{run.exit_code === undefined ? "" : t(" 退出码 {0}", run.exit_code)}</Badge>
        {live && <span className="muted">{mine ? t("本窗口控制中") : access?.controlled ? t("其他窗口控制中") : t("正在旁观")}</span>}
        {run.reason && <p className="muted">{run.reason}</p>}
      </div>
      {live && access?.canControl && <div className="button-row">
        {mine ? <>
          <Button type="button" variant="secondary" disabled={disabled} onClick={() => controlAction("release")}>{t("放弃控制")}</Button>
          {commandButton("reconcile", pendingReconcile)}
          {commandButton("cancel", pendingCancel)}
        </> : <>
          {!isClient && access.controlled &&
            <Button type="button" variant="secondary" disabled={disabled} onClick={() => controlAction("revoke")}>{t("收回控制")}</Button>}
          <Button type="button" variant="primary" disabled={disabled} onClick={() => controlAction("take")}>{t("接管终端")}</Button>
        </>}
      </div>}
    </header>
    <div className="terminal-surface">
      {connection === "connecting" && <p className="muted" role="status">{t("正在连接终端…")}</p>}
      {connection === "reconnecting" && <p className="muted" role="status">{t("终端连接中断，正在重连…")}</p>}
      {gap && <p className="muted" role="status">{t("较早的终端输出已截断。")}</p>}
      {mine && ((pendingCancel && reviewed(pendingCancel, run)) || (pendingReconcile && reviewed(pendingReconcile, run))) &&
        <p className="muted" role="status">{t("未查到回执，已刷新运行状态。再次操作会保留原请求。")}</p>}
      {notice && <p role="alert">{t(notice)}</p>}
      <div className="terminal-screen" ref={host} aria-label={t("终端屏幕")} role="region" />
    </div>
  </>;
}
