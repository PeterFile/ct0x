import { useEffect, useRef, useState } from "react";
import { EmptyState } from "../../ui/EmptyState";
import { Icon } from "../../Icon";
import { Terminal } from "@xterm/xterm";
import { FitAddon } from "@xterm/addon-fit";
import { sendTerminalControl } from "../../api/client";
import type { ProviderStatus, TerminalFrame, TerminalRun } from "../../api/types";
import { Badge } from "../../ui/Badge";
import { Button } from "../../ui/Button";
import { statusTone, timestamp } from "../../ui/format";
import { Form, SelectField, Submit, value } from "../../ui/FormControls";
import { Data } from "../../ui/ReadState";
import { channelPath, id, useRead } from "./shared";
import type { PanelContext, Write } from "./shared";
import { latestTerminal, readTerminal, terminalChunk, terminalFinished, terminalStates } from "./terminal-stream";
import "@xterm/xterm/css/xterm.css";
import "./terminal.css";

const inputLimit = 16 * 1024;
const encoder = new TextEncoder();

export function TerminalRuns({ context, write }: { context: PanelContext; write: Write }) {
  const path = `${channelPath(context.scope!)}/terminal-runs`;
  const catalog = useRead<ProviderStatus[]>(context, "/api/v1/providers");
  const runs = useRead<TerminalRun[]>(context, path);
  const [selected, select] = useState<string>();
  const [observed, observe] = useState<TerminalRun>();
  const main = useRef<HTMLElement>(null);
  const providers = catalog.data?.filter(provider => provider.capabilities.terminal) ?? [];
  const options = providers.filter(provider => provider.install === "installed")
    .map(provider => [provider.id, provider.display_name] as const);
  const items = (runs.data ?? []).map(run => observed?.id === run.id ? latestTerminal(run, observed) : run);
  if (observed && !items.some(item => item.id === observed.id)) items.unshift(observed);
  const viewed = items.find(item => item.id === selected) ?? items.find(item => !terminalFinished(item)) ?? items[0];
  const name = (run: TerminalRun) => providers.find(provider => provider.id === run.provider_id)?.display_name ?? "终端程序";
  const url = viewed ? `${path}/${id(viewed.id)}` : "";

  async function start(data: FormData) {
    if (context.readOnly) return;
    const provider_id = value(data, "provider");
    const run = await write.send<TerminalRun>(path, "POST", { provider_id, rows: 24, cols: 80 }, "");
    if (run) { select(run.id); observe(run); }
  }

  async function command(action: "cancel" | "reconcile") {
    if (context.readOnly) return;
    const run = await write.send<TerminalRun>(`${url}/${action}`, "POST", {}, "");
    if (run) observe(run);
  }

  return <div className="terminal-layout">
    {context.readOnly ? <>
      <p className="muted" role="status">已归档，终端只读，无法启动、操作或输入。</p>
      {catalog.error && <Data data={catalog.data} error={catalog.error} label="终端程序" retry={catalog.retry} loading={catalog.loading}>{null}</Data>}
    </> : <Data data={catalog.data} error={catalog.error} label="终端程序" retry={catalog.retry} loading={catalog.loading}>
      {options.length > 0 ? <Form onSubmit={start}>
        <SelectField label="终端程序" name="provider" options={options} required />
        <Submit label="启动终端" busy={write.busy} primary />
      </Form> : <EmptyState compact announce={false} variant="no-results" title="暂无可用的终端程序。" />}
    </Data>}
    {viewed && <section ref={main} className="terminal-main" aria-label="当前终端">
      <header className="terminal-toolbar">
        <div>
          <h3><Icon name="terminal" size={18} /> {name(viewed)}</h3>
          <Badge role="status" className="terminal-state" data-state={viewed.state} data-tone={statusTone(viewed.state)}>{terminalStates[viewed.state]}{viewed.exit_code === undefined ? "" : ` 退出码 ${viewed.exit_code}`}</Badge>
          {viewed.reason && <p className="muted">{viewed.reason}</p>}
        </div>
        {!context.readOnly && <div className="button-row">
          {viewed.state === "unknown" &&
            <Button type="button" variant="secondary" disabled={write.busy} onClick={() => void command("reconcile")}>核对退出状态</Button>}
          {(viewed.state === "running" || viewed.state === "starting" || viewed.state === "unknown") &&
            <Button type="button" variant="destructive" disabled={write.busy} onClick={() => void command("cancel")}>取消运行</Button>}
        </div>}
      </header>
      <TerminalSurface key={url} url={url} run={viewed} onRun={observe} readOnly={context.readOnly} />
    </section>}
    <aside className="terminal-sidebar" aria-label="终端运行记录">
      <Data data={runs.data} error={runs.error} label="终端运行记录" retry={runs.retry} loading={runs.loading}>
        {items.length ? <>
          <h4>终端运行记录</h4>
          <ul className="terminal-list">
            {items.map(run => <li key={run.id}><button type="button" aria-pressed={viewed?.id === run.id}
              onClick={() => {
                select(run.id);
                main.current?.scrollIntoView?.({ block: "start" });
              }}>
              <span>{name(run)}</span><Badge data-state={run.state} data-tone={statusTone(run.state)}>{terminalStates[run.state]}</Badge>
              {timestamp(run.created_at)}
            </button></li>)}
          </ul>
        </> : <EmptyState compact align="center" announce={false} icon={<Icon name="terminal" size={32} />}
          title="本频道暂无终端运行。" />}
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

function retryDelay(delay: number, signal: AbortSignal) {
  return new Promise<void>(resolve => {
    const done = () => { clearTimeout(timer); signal.removeEventListener("abort", done); resolve(); };
    const timer = setTimeout(done, delay);
    signal.addEventListener("abort", done, { once: true });
  });
}

function TerminalSurface({ url, run, onRun, readOnly }: { url: string; run: TerminalRun; onRun: (run: TerminalRun) => void; readOnly?: boolean }) {
  const host = useRef<HTMLDivElement>(null);
  const reported = useRef(run);
  reported.current = latestTerminal(reported.current, run);
  const [connection, connect] = useState<"connecting" | "live" | "reconnecting" | "ended">("connecting");
  const [gap, showGap] = useState(false);
  const [notice, warn] = useState("");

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
    terminal.textarea?.setAttribute("aria-label", "终端输入");
    if (terminal.textarea) terminal.textarea.readOnly = !!readOnly;
    terminal.options.disableStdin = true;

    let cursor = 0;
    let accepted = 0;
    let live = false;
    let attempt: AbortController | undefined;
    let pendingBytes = 0;
    let inputBusy = false;
    const pending: Uint8Array[] = [];
    let sentSize = "";
    let resizeBusy = false;
    let resizeTimer: ReturnType<typeof setTimeout> | undefined;
    const editable = () => !readOnly && !signal.aborted && live && reported.current.state === "running";

    function discardInput() {
      if (pending.length > 0 && !signal.aborted) warn("还有输入未发送，请核对终端内容。");
      pending.length = 0;
      pendingBytes = 0;
    }

    async function flushInput() {
      if (inputBusy) return;
      inputBusy = true;
      try {
        while (pending.length && editable()) {
          const bytes = pending.shift()!;
          pendingBytes -= bytes.length;
          const sequence = accepted + 1;
          await sendTerminalControl(`${url}/input`, "POST", {
            sequence, data: btoa(String.fromCharCode(...bytes)),
          }, signal);
          accepted = Math.max(sequence, accepted);
        }
      } catch {
        live = false;
        terminal.options.disableStdin = true;
        discardInput();
        if (!signal.aborted) warn("终端输入未得到确认，请核对终端内容。");
        attempt?.abort();
      } finally {
        inputBusy = false;
      }
    }

    const input = terminal.onData(text => {
      if (!editable()) return;
      if (text.length > inputLimit) { warn("单次输入过长，请分次发送。"); return; }
      const bytes = encoder.encode(text);
      if (bytes.length + pendingBytes > inputLimit || pending.length + Math.ceil(bytes.length / terminalChunk) > 32) {
        warn("终端输入等待确认，请分次发送。");
        return;
      }
      for (let offset = 0; offset < bytes.length; offset += terminalChunk) pending.push(bytes.subarray(offset, offset + terminalChunk));
      pendingBytes += bytes.length;
      void flushInput();
    });

    function resize() {
      const proposed = fit.proposeDimensions();
      if (!proposed) return;
      const rows = Math.min(proposed.rows, 512);
      const cols = Math.min(proposed.cols, 512);
      if (rows !== terminal.rows || cols !== terminal.cols) terminal.resize(cols, rows);
      const size = `${rows}:${cols}`;
      if (!editable() || resizeBusy || sentSize === size) return;
      resizeBusy = true;
      void sendTerminalControl(`${url}/size`, "PUT", { rows, cols }, signal).then(() => {
        sentSize = size;
        if (terminal.rows !== rows || terminal.cols !== cols) scheduleResize();
      }, () => { if (!signal.aborted) warn("终端尺寸尚未确认。"); }).finally(() => { resizeBusy = false; });
    }

    function scheduleResize() {
      clearTimeout(resizeTimer);
      resizeTimer = setTimeout(resize, 120);
    }
    const observer = typeof ResizeObserver === "undefined" ? undefined : new ResizeObserver(scheduleResize);
    observer?.observe(element);
    scheduleResize();

    async function consume(frame: TerminalFrame, bytes: Uint8Array) {
      const prior = reported.current;
      const observed = latestTerminal(prior, frame.run);
      reported.current = observed;
      accepted = Math.max(accepted, frame.input_sequence);
      if (!live) { live = true; connect("live"); sentSize = ""; scheduleResize(); }
      if (prior.state !== observed.state || prior.updated_at !== observed.updated_at) {
        onRun(observed);
        scheduleResize();
      }
      terminal.options.disableStdin = !editable();
      if (!editable() && pending.length) discardInput();
      if (frame.gap) showGap(true);
      if (frame.offset > cursor) {
        if (!frame.gap) throw new Error("终端数据偏移不连续。");
        terminal.reset();
        cursor = frame.offset;
      }
      if (frame.next > cursor) {
        await afterWrite(terminal, bytes.subarray(cursor - frame.offset), signal);
        cursor = frame.next;
      }
    }

    async function stream() {
      let delay = 400;
      while (!signal.aborted) {
        attempt = new AbortController();
        let complete = false;
        try {
          await readTerminal(url, cursor, reported.current, AbortSignal.any([signal, attempt.signal]), consume);
          complete = !attempt.signal.aborted && terminalFinished(reported.current);
        } catch {
          if (signal.aborted) return;
        } finally {
          if (live) delay = 400;
          live = false;
          terminal.options.disableStdin = true;
          discardInput();
        }
        if (signal.aborted) return;
        if (complete) { connect("ended"); return; }
        connect("reconnecting");
        await retryDelay(delay, signal);
        delay = Math.min(delay * 2, 5000);
      }
    }
    void stream();

    return () => {
      lifetime.abort();
      observer?.disconnect();
      clearTimeout(resizeTimer);
      input.dispose();
      suppress.forEach(handler => handler.dispose());
      terminal.dispose();
    };
  }, [url, onRun, readOnly]);

  return <div className="terminal-surface">
    {connection === "connecting" && <p className="muted" role="status">正在连接终端…</p>}
    {connection === "reconnecting" && <p className="muted" role="status">终端连接中断，正在重连…</p>}
    {gap && <p className="muted" role="status">较早的终端输出已截断。</p>}
    {notice && <p role="alert">{notice}</p>}
    <div className="terminal-screen" ref={host} aria-label="终端屏幕" role="region" />
  </div>;
}
