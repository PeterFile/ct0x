import { t } from "../../i18n/ops";
import type { TerminalControl, TerminalFrame, TerminalRun } from "../../api/types";

const frameLimit = 8192;
export const terminalChunk = 4096;
export const terminalStates = {
  get starting() { return t("准备中"); },
  get running() { return t("运行中"); },
  get cancel_requested() { return t("取消中"); },
  get cancelled() { return t("已取消"); },
  get exited() { return t("已退出"); },
  get failed() { return t("启动或运行失败"); },
  get unknown() { return t("结果待确认"); },
} as const;

export function terminalFinished({ state }: TerminalRun) {
  return state === "failed" || state === "cancelled" || state === "exited";
}

export function latestTerminal(current: TerminalRun, next: TerminalRun) {
  const difference = Date.parse(next.updated_at) - Date.parse(current.updated_at);
  const fraction = (date: string) => /\.(\d+)/.exec(date)?.[1].padEnd(9, "0") ?? "000000000";
  return difference > 0 || (difference === 0 && fraction(next.updated_at) >= fraction(current.updated_at)) ? next : current;
}

function validOffset(offset: unknown): offset is number {
  return typeof offset === "number" && Number.isSafeInteger(offset) && offset >= 0;
}

export function validControl(value: TerminalControl) {
  return value && typeof value.stream_id === "string" && !!value.stream_id && validOffset(value.generation) &&
    typeof value.can_control === "boolean" && typeof value.mine === "boolean" && typeof value.controlled === "boolean" &&
    (!value.mine || value.controlled && value.can_control && Number.isFinite(Date.parse(value.expires_at ?? "")));
}

function parseTerminalFrame(payload: string, run: TerminalRun) {
  const value = JSON.parse(payload) as TerminalFrame;
  if (!value?.run || value.run.id !== run.id || value.run.project_id !== run.project_id ||
      value.run.channel_id !== run.channel_id || !Object.hasOwn(terminalStates, value.run.state) ||
      value.control !== undefined && !validControl(value.control) ||
      !validOffset(value.offset) || !validOffset(value.next) || !validOffset(value.input_sequence) ||
      typeof value.run.updated_at !== "string" || (value.data !== undefined && typeof value.data !== "string")) {
    throw new Error(t("终端数据不完整。"));
  }
  const bytes = Uint8Array.from(atob(value.data ?? ""), byte => byte.charCodeAt(0));
  if (bytes.length > terminalChunk || value.next !== value.offset + bytes.length) throw new Error(t("终端数据长度不一致。"));
  return { frame: value, bytes };
}

export async function readTerminal(
  url: string, windowId: string, after: number, run: TerminalRun, signal: AbortSignal,
  consume: (frame: TerminalFrame, bytes: Uint8Array) => Promise<void>,
) {
  const response = await fetch(`${url}/events?after=${after}`, {
    signal, mode: "same-origin", redirect: "error", headers: { Accept: "text/event-stream", "X-CT0X-Terminal-Window": windowId },
  });
  if (!response.ok || !response.body || !response.headers.get("Content-Type")?.startsWith("text/event-stream")) {
    throw new Error(t("无法连接终端。"));
  }
  const reader = response.body.pipeThrough(new TextDecoderStream()).getReader();
  const stop = () => { void reader.cancel().catch(() => {}); };
  signal.addEventListener("abort", stop, { once: true });
  let pending = "";
  try {
    while (!signal.aborted) {
      const { done, value } = await reader.read();
      if (done) return;
      pending += value;
      let end: RegExpExecArray | null;
      while ((end = /\r?\n\r?\n/.exec(pending)) !== null && !signal.aborted) {
        if (end.index > frameLimit) throw new Error(t("终端数据帧超出大小限制。"));
        const lines = pending.slice(0, end.index).split(/\r?\n/);
        pending = pending.slice(end.index + end[0].length);
        if (!lines.includes("event: terminal")) continue;
        const data = lines.filter(line => line.startsWith("data:")).map(line => line.slice(5).replace(/^ /, "")).join("\n");
        const { frame, bytes } = parseTerminalFrame(data, run);
        await consume(frame, bytes);
      }
      if (pending.length > frameLimit) throw new Error(t("终端数据帧超出大小限制。"));
    }
  } finally {
    signal.removeEventListener("abort", stop);
    await reader.cancel().catch(() => {});
    reader.releaseLock();
  }
}
