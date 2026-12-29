import { sendTerminalControl } from "../../api/client";
import type { TerminalControl, TerminalProof } from "../../api/types";
import { validControl } from "./terminal-stream";

const leaseMs = 30_000;

export type TerminalOwner = { proof: TerminalProof; signal: AbortSignal; deadline: number };
export type TerminalAccess = { canControl: boolean; controlled: boolean; busy: boolean; owner?: TerminalOwner };

export function currentOwner(owner?: TerminalOwner) {
  return owner && !owner.signal.aborted && !document.hidden && performance.now() < owner.deadline ? owner : undefined;
}

export function terminalControl(
  url: string, windowId: string, startedAt: number | undefined, signal: AbortSignal,
  change: (access?: TerminalAccess) => void, failed: () => void,
) {
  let frame: TerminalControl | undefined;
  let consent: { generation: number; issuedAt: number } | undefined;
  let owner: TerminalOwner | undefined;
  let writes: AbortController | undefined;
  let expiry: ReturnType<typeof setTimeout> | undefined;
  let renewal: ReturnType<typeof setTimeout> | undefined;
  let busy = false;

  function release() {
    clearTimeout(expiry);
    clearTimeout(renewal);
    writes?.abort();
    owner = undefined;
    consent = undefined;
  }

  function dispose() {
    release();
    change();
  }
  signal.addEventListener("abort", dispose, { once: true });

  function proof(control: TerminalControl): TerminalProof {
    return { window_id: windowId, stream_id: control.stream_id, generation: control.generation };
  }

  function extend(lease: TerminalOwner, issuedAt: number) {
    const deadline = issuedAt + leaseMs;
    if (deadline <= performance.now()) return failed();
    lease.deadline = deadline;
    clearTimeout(expiry);
    expiry = setTimeout(failed, deadline - performance.now());
    renewal = setTimeout(() => void renew(lease), 10_000);
  }

  async function renew(lease: TerminalOwner) {
    if (!currentOwner(lease)) return;
    const issuedAt = performance.now();
    try {
      const grant = await sendTerminalControl<TerminalControl>(url + "/control", "POST",
        { action: "renew", ...lease.proof }, lease.signal);
      if (owner !== lease) return;
      if (!validControl(grant) || !grant.mine || grant.stream_id !== lease.proof.stream_id ||
          grant.generation !== lease.proof.generation) return failed();
      extend(lease, issuedAt);
    } catch {
      if (owner === lease) failed();
    }
  }

  function publish() {
    if (!frame || signal.aborted) return;
    if (frame.mine && consent?.generation === frame.generation && !owner && !document.hidden) {
      writes = new AbortController();
      const lease = { proof: proof(frame), signal: writes.signal, deadline: 0 };
      owner = lease;
      extend(lease, consent.issuedAt);
    }
    if (!signal.aborted) change({ owner, controlled: frame.controlled, canControl: frame.can_control, busy });
  }

  function receive(next?: TerminalControl) {
    if (signal.aborted) return;
    if (!next) {
      if (frame) failed();
      return;
    }
    if (frame) {
      if (frame.stream_id !== next.stream_id) return failed();
      if (next.generation < frame.generation) return;
      if (next.generation === frame.generation && next.mine === frame.mine && next.can_control === frame.can_control &&
          next.controlled === frame.controlled && next.expires_at === frame.expires_at) return;
    } else if (startedAt !== undefined && next.mine) {
      consent = { generation: next.generation, issuedAt: startedAt };
    }
    if (owner && (!next.mine || owner.proof.generation !== next.generation)) release();
    frame = next;
    publish();
  }

  async function act(action: "take" | "release" | "revoke") {
    if (busy || signal.aborted || document.hidden || !frame?.can_control) return;
    if (action === "release") release();
    const prior = frame;
    const issuedAt = performance.now();
    busy = true;
    publish();
    try {
      const grant = await sendTerminalControl<TerminalControl>(url + "/control", "POST", { action, ...proof(prior) }, signal);
      if (signal.aborted) return;
      if (!validControl(grant) || grant.stream_id !== prior.stream_id || grant.generation <= prior.generation ||
          grant.mine !== (action === "take")) return failed();
      if (action === "take" && frame.generation <= grant.generation) consent = { generation: grant.generation, issuedAt };
      busy = false;
      publish();
    } catch {
      if (!signal.aborted) failed();
    }
  }
  function stop(lease: TerminalOwner) {
    if (owner === lease) failed();
  }
  return { receive, act, stop };
}
