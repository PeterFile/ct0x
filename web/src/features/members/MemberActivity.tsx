import { t } from "../../i18n/members";
import { createContext, useContext, useEffect, useReducer, useState, type ReactNode } from "react";
import type { AvatarMood } from "../../Avatar";
import type { LiveRunActivity } from "../../api/liveActivity";
import type { Decision } from "../../api/types";
import { liveStatusLabel } from "../chat/liveStatus";
import { questionSummary } from "../inbox/inboxData";
import { createProgressVisibility, ProgressVisibility } from "../chat/ProgressVisibility";

export type MemberAction = { mood: AvatarMood; label: string; detail?: string };
const idle: MemberAction = { mood: "idle", get label() { return t("空闲"); } };
const disconnected: MemberAction = { mood: "unknown", get label() { return t("连接中断，当前动作未知"); } };
const feedbackDuration = 2500;
const priority: Record<AvatarMood, number> = {
  idle: 0, completed: 1, waiting: 2, thinking: 3, working: 4, responding: 5, unknown: 6, blocked: 7, question: 8,
};
const Activity = createContext<{
  actions: ReadonlyMap<string, MemberAction>;
  fallback: MemberAction;
  decisions: readonly Decision[];
  runs: ReadonlyMap<string, LiveRunActivity>;
  fresh: boolean;
}>({ actions: new Map(), fallback: idle, decisions: [], runs: new Map(), fresh: false });

export function decisionMember(decision: Decision) {
  return decision.owner_member_id || decision.author_member_id;
}

export function runAction(run: LiveRunActivity): MemberAction {
  const label = liveStatusLabel(run, true);
  if (run.state === "unknown") return { mood: "unknown", label };
  if (run.closed) {
    if (run.state === "succeeded") return { mood: "completed", label: t("已完成") };
    if (run.state === "aborted" || run.state === "aborted_after_crash" || !run.state) return idle;
    return { mood: "blocked", label };
  }
  if (run.state === "starting" || run.state === "cancel_requested" ||
      run.phase === "awaiting_receipt" || run.phase === "checking_receipt") return { mood: "waiting", label };
  if (run.phase === "thinking" || run.phase === "responding") return { mood: run.phase, label };
  if (run.phase === "working" || run.state === "running") {
    const last = run.parts.at(-1);
    if (last?.kind === "tool" && last.tool.state === "pending") return { mood: "waiting", label: t("等待执行") };
    const name = last?.kind === "tool" && last.tool.state === "running" && last.tool.name;
    return { mood: "working", label, detail: name ? label + " " + name : undefined };
  }
  return { mood: "unknown", label: t("当前动作未知") };
}

export function MemberActivity({ runs, fresh, offline, decisions, children }: {
  runs: ReadonlyMap<string, LiveRunActivity>; fresh: boolean; offline: boolean; decisions: readonly Decision[]; children: ReactNode;
}) {
  const [, refresh] = useReducer(value => value + 1, 0);
  const [visibility] = useState(createProgressVisibility);
  const actions = new Map<string, MemberAction>();
  const now = Date.now();
  let expires = Infinity;

  function offer(id: string, action: MemberAction) {
    if (priority[action.mood] > priority[actions.get(id)?.mood ?? "idle"]) actions.set(id, action);
  }

  if (fresh) {
    for (const run of runs.values()) {
      if (run.closed && run.state !== "unknown") {
        if (!run.endedAt || run.endedAt + feedbackDuration <= now) continue;
        expires = Math.min(expires, run.endedAt + feedbackDuration);
      }
      offer(run.member_id, runAction(run));
    }
    for (const decision of decisions) {
      const blocked = decision.kind === "unblock" || decision.kind === "handover";
      const label = blocked ? t("任务受阻") : t("等你回答");
      offer(decisionMember(decision), { mood: blocked ? "blocked" : "question", label, detail: label + " " + questionSummary(decision.question) });
    }
  }
  useEffect(() => {
    if (!Number.isFinite(expires)) return;
    const timer = setTimeout(refresh, Math.max(0, expires - Date.now()));
    return () => clearTimeout(timer);
  }, [expires]);

  return <ProgressVisibility value={visibility}>
    <Activity value={{ actions, fallback: offline ? disconnected : idle, decisions, runs, fresh }}>{children}</Activity>
  </ProgressVisibility>;
}

export function useMemberActivity() {
  return useContext(Activity);
}
