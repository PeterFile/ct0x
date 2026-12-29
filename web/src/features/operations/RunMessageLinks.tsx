import { t } from "../../i18n/ops";
import { useEffect, useRef, useState } from "react";
import type { AgentRun, Message } from "../../api/types";
import { measuredRun, type MeasuredRun, type RunTrace } from "../trace/models";
import { Button } from "../../ui/Button";
import { id, type PanelContext } from "./shared";

type Props = { run: AgentRun; context: PanelContext; measurement?: MeasuredRun };

function destinations(run: AgentRun, measurement?: MeasuredRun) {
  const sameChannel = (message?: Message) => message?.id && message.project_id === run.project_id &&
    message.channel_id === run.channel_id;
  const trigger = sameChannel(run.trigger) && (!measurement || measurement.message_id === run.trigger?.id)
    ? run.trigger : undefined;
  const formal = run.reply || run.reply_message_id;
  const reply = formal ? run.reply : run.messages?.[0];
  const sent = sameChannel(reply) && reply?.source_kind === "member" && reply.sender_id === run.member_id &&
    (!formal || run.reply_message_id === reply.id) && (!measurement || measurement.reply_message_id === run.reply_message_id);
  return { trigger, reply: sent && reply.id !== trigger?.id ? reply : undefined };
}

export function RunMessageLinks({ run, context, measurement }: Props) {
  const pending = useRef<AbortController | null>(null);
  const [state, setState] = useState<"checking" | "unavailable">();
  useEffect(() => () => pending.current?.abort(), []);
  const { project_id, channel_id } = run;
  const { onMessageJump } = context;
  if (!onMessageJump || !project_id || !channel_id || !run.member_id) return null;
  if (state === "unavailable") return <p role="alert">{t("消息来源或查看权限已变化，无法定位。")}</p>;
  const targets = destinations(run, measurement);
  if (!targets.trigger && !targets.reply) return null;

  async function locate(kind: keyof typeof targets) {
    const message = targets[kind];
    if (!message || !channel_id || pending.current) return;
    if (!measurement) {
      const controller = new AbortController();
      pending.current = controller;
      setState("checking");
      try {
        const trace = await context.request<RunTrace>("/api/v1/me/agent-runs/" + id(run.id) + "/trace", { signal: controller.signal });
        if (controller.signal.aborted) return;
        const verified = measuredRun(run, trace);
        if (!verified || destinations(run, verified)[kind]?.id !== message.id) return setState("unavailable");
      } catch {
        if (!controller.signal.aborted) setState("unavailable");
        return;
      } finally {
        pending.current = null;
      }
      setState(undefined);
    }
    onMessageJump?.({ project_id, channel_id, message_id: message.id, subarea_id: message.subarea_id });
  }

  return <div className="ops-actions run-message-links" role="group" aria-label={t("本轮消息")}>
    {targets.trigger && <Button type="button" variant="ghost" size="sm" disabled={!!state} onClick={() => void locate("trigger")}>{t("定位触发消息")}</Button>}
    {targets.reply && <Button type="button" variant="ghost" size="sm" disabled={!!state} onClick={() => void locate("reply")}>
      {run.reply ? t("定位成员回复") : t("定位最近发言")}
    </Button>}
    {state && <span role="status">{t("正在核对来源…")}</span>}
  </div>;
}
