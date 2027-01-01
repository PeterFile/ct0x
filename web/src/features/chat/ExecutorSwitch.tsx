import { t } from "../../i18n/chat";
import { useId, useRef, useState } from "react";
import { createPortal } from "react-dom";
import { api, channelPath, pendingWrites, request } from "../../api/client";
import { sameModel, validModel } from "../../api/executorSwitch";
import type { LiveRunActivity } from "../../api/liveActivity";
import { useQuery } from "../../api/queries";
import type { BotModel, ExecutorSwitchInput, ExecutorSwitchReceipt, ProviderStatus, RunTarget, Task } from "../../api/types";
import { AlertBanner } from "../../ui/Alert";
import { Icon } from "../../Icon";
import { Button } from "../../ui/Button";
import { Dialog, useDialogEntry, useDialogExit } from "../../ui/Dialog";
import { AgentDirectory, ModelFields } from "../members/ModelFields";
import { ProfileSummary } from "../members/ProfileSummary";
import { useWrite } from "../operations/shared";
import type { RunTargets } from "./RunDestination";

type OwnerRun = RunTarget & { current_model: BotModel };
type Props = {
  task: Task;
  targets: RunTargets;
  activity: ReadonlyMap<string, LiveRunActivity>;
  providerRevision: number;
  unavailable: boolean;
};

function ownerRun({ task, targets, activity }: Props): OwnerRun | undefined {
  if (task.pause_state || !task.assignee_member_id) return;
  const runs = targets.items.filter(run => run.task_id === task.id && run.member_id === task.assignee_member_id && run.delegated === false);
  const [run] = runs;
  if (runs.length !== 1 || typeof run.turn_id !== "string" || !run.turn_id || !validModel(run.current_model)) return;
  const pending = run.pending_switch;
  if (task.status !== "running" && !(task.status === "waiting_answer" && pending)) return;
  if (pending !== undefined && (typeof pending?.id !== "string" || !pending.id || pending.turn_id !== run.turn_id || !validModel(pending.target) ||
      pending.status !== "waiting" && pending.status !== "stopping")) return;
  const live = activity.get(run.turn_id);
  const active = (state: RunTarget["state"]) => state === "running" || pending?.status === "stopping" && state === "cancel_requested";
  if (!active(run.state) || live?.closed || live?.state && !active(live.state) ||
      live?.member_id && live.member_id !== run.member_id || live?.subarea_id && live.subarea_id !== task.id ||
      live?.attempt_id && task.active_attempt_id && live.attempt_id !== task.active_attempt_id) return;
  return { ...run, current_model: run.current_model };
}

const title = "切换 Agent 和模型";

export function ExecutorSwitch(props: Props) {
  const { task, targets, unavailable, providerRevision } = props;
  const trigger = useRef<HTMLButtonElement>(null);
  const [source, setSource, key] = useDialogEntry<OwnerRun>();
  const run = ownerRun(props);
  if (!source && (!run || unavailable && !run.pending_switch)) return null;
  const pending = run?.pending_switch;
  const label = pending && (pending.status === "waiting" ? t("等待切换") : t("正在停止"));
  const disabled = unavailable || targets.failed || targets.loading || !run;
  const stale = source && (!run || source.turn_id !== run.turn_id || source.member_id !== run.member_id ||
    !sameModel(source.current_model, run.current_model) || source.pending_switch?.id !== pending?.id ||
    source.pending_switch?.status !== pending?.status || source.pending_switch && pending && !sameModel(source.pending_switch.target, pending.target));
  return <>
    <Button type="button" ref={trigger} variant={label ? "ghost" : "icon"} size="xs" className={label ? "switch-status" : undefined}
      aria-label={label ?? t(title)} aria-haspopup="dialog" aria-expanded={!!source} aria-disabled={disabled}
      onClick={() => { if (!disabled) setSource(run); }}>
      {label || <Icon name="cpu" size={16} />}
    </Button>
    {source && trigger.current && createPortal(<SwitchDialog key={key} source={source} task={task} trigger={trigger.current}
      stale={!!stale || unavailable} targets={targets} providerRevision={providerRevision} onClose={() => setSource(undefined)} />, document.body)}
  </>;
}

function SwitchDialog({ source, task, trigger, stale, targets, providerRevision, onClose }: {
  source: OwnerRun; task: Task; trigger: HTMLButtonElement; stale: boolean; targets: RunTargets;
  providerRevision: number; onClose: () => void;
}) {
  const modal = useRef<HTMLDialogElement>(null);
  const warning = useId();
  const pending = source.pending_switch;
  const stopping = pending?.status === "stopping";
  const [target, setTarget] = useState(source.current_model);
  const [attempt, retry] = useState(0);
  const revision = providerRevision + attempt;
  const catalog = useQuery<ProviderStatus[]>(pending ? "" : api + "/providers", revision);
  const providers = catalog.data ?? [];
  const directory = {
    loading: !("revision" in catalog) || catalog.revision !== revision,
    error: catalog.error, retry: () => retry(n => n + 1),
  };
  const path = channelPath(task) + "/tasks/" + encodeURIComponent(task.id) + "/executor-switch";
  const write = useWrite(request, targets.retry);
  const unconfirmed = pendingWrites().some(item => item.path === path &&
    (item.body as ExecutorSwitchInput)?.turn_id === source.turn_id);
  const blocked = write.busy || unconfirmed || stopping || stale || targets.loading || targets.failed ||
    !pending && (directory.loading || !!directory.error || sameModel(source.current_model, target));

  const layer = useDialogExit(onClose);

  async function submit(force: boolean) {
    if (blocked) return;
    const body: ExecutorSwitchInput = pending
      ? { turn_id: source.turn_id, action: force ? "force" : "cancel", switch_id: pending.id }
      : { turn_id: source.turn_id, action: force ? "force" : "wait", target };
    const receipt = await write.send<ExecutorSwitchReceipt>(path, "POST", body, "", targets.retry);
    if (receipt && modal.current?.open) layer.onDismiss();
  }

  return <Dialog {...layer} ref={modal} trigger={trigger} className="executor-switch" title={t(title)}
    closeLabel={t("关闭切换")} bodyClassName="ws-stack" dismissOnBackdrop={false}
    footer={!stopping && <>
      <Button disabled={blocked} onClick={() => void submit(false)}>
        {pending ? t("取消等待") : t("等待本轮结束后切换")}
      </Button>
      <Button variant="destructive" aria-describedby={warning} disabled={blocked} onClick={() => void submit(true)}>{t("立即切换")}</Button>
    </>}>
    <p>{t("只切换「{0}」使用的 Agent、模型或推理级别。负责人和成员默认设置保持不变。", task.title)}</p>
    <div className="ws-field">{t("本轮正在使用")}<ProfileSummary profile={source.current_model} providers={providers} /></div>
    {pending ? <div className="ws-field">{stopping ? t("正在停止，准备切换到") : t("本轮结束后切换到")}
      <ProfileSummary profile={pending.target} providers={providers} /></div> :
      <fieldset className="ws-field" disabled={write.busy || unconfirmed || stale}>
        <legend>{t("切换到")}</legend>
        <AgentDirectory value={directory}>
          <ModelFields providers={providers} initial={source.current_model} withAccount={false}
            onApply={({ agent, model, level }) => setTarget({ provider_id: agent, model: model || undefined, thinking_level: level || undefined })} />
        </AgentDirectory>
        {directory.error && <AlertBanner size="sm" variant="danger" title={t("无法读取 Agent 目录，已保留选择。")} action={{ label: t("重新读取目录"), onClick: directory.retry, disabled: directory.loading }} />}
      </fieldset>}
    <AlertBanner id={warning} variant="warning" size="sm" announce={false}
      title={t("{0}系统确认工作已停止、文件已保存且权限仍有效后才能接续。暂时无法继续时，请在收件箱检查结果。", stopping ? t("已请求停止本轮。") : t("立即切换会中断本轮，未保存的进度可能丢失。"))} />
    {write.feedback}
    {unconfirmed && !write.busy && <p role="alert">{t("切换结果未知，请在「收件箱」核对原请求。")}</p>}
    {targets.failed ? <AlertBanner size="sm" variant="danger" title={t("暂时无法核对当前运行，已保留选择。")} action={{ label: t("重新核对切换"), onClick: targets.retry, disabled: targets.loading }} /> : stale && <p role="alert">{t("本轮运行或切换请求已变化，请关闭后重新核对。")}</p>}
  </Dialog>;
}
