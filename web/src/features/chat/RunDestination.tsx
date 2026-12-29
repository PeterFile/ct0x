import { t } from "../../i18n/chat";
import { useState } from "react";
import { api, query } from "../../api/client";
import type { LiveRunActivity } from "../../api/liveActivity";
import { useQuery } from "../../api/queries";
import { AlertBanner } from "../../ui/Alert";
import { Button } from "../../ui/Button";
import type { Page, RunTarget, Scope, Task } from "../../api/types";
import { Select } from "../../ui/Select";

export function useRunTargets(scope: Scope | undefined, revision: number, offline: boolean) {
  const [attempt, retry] = useState(0);
  const path = scope?.channel_id ? query(api + "/me/run-targets", scope) : "";
  const current = revision + attempt;
  const result = useQuery<Page<RunTarget>>(path, current);
  return {
    items: result.data?.items ?? [],
    loading: !!path && (!("revision" in result) || result.revision !== current),
    failed: !!path && (!!result.error || offline),
    retry: () => retry(value => value + 1),
  };
}

export type RunTargets = ReturnType<typeof useRunTargets>;

type DestinationInput = {
  targets?: RunTargets;
  area?: string;
  member?: string;
  activity?: ReadonlyMap<string, LiveRunActivity>;
  turn?: string;
};

export function runDestination({ targets, area, member, activity, turn }: DestinationInput) {
  const relevant = !!targets && !!(area || member);
  const options = relevant ? targets.items.filter(item => {
    if ((area && item.task_id !== area) || (member && item.member_id !== member)) return false;
    const live = activity?.get(item.turn_id);
    const state = live?.state ?? item.state;
    return !live?.closed && (state === "starting" || state === "running");
  }) : [];
  const automatic = member && options.length === 1 && options[0].delegated ? options[0] : undefined;
  const selected = turn === undefined ? automatic : options.find(item => item.turn_id === turn);
  const live = selected && activity?.get(selected.turn_id);
  const steerable = !!selected && (live?.state ?? selected.state) === "running" && (live?.steerable ?? selected.steerable);
  const ended = relevant && !!turn && !selected;
  const ambiguous = !area && options.length > 1 && turn === undefined;
  const blocked = relevant && (targets.failed || targets.loading || ended || ambiguous);
  return { options, selected, steerable, ended, ambiguous, blocked };
}

export function RunDestination({ destination, targets, area, member, tasks, name, disabled, plain, onChoose, onSteer }: {
  destination: ReturnType<typeof runDestination>;
  targets: RunTargets;
  area?: string;
  member?: string;
  tasks?: ReadonlyMap<string, Task>;
  name: (id: string) => string;
  disabled: boolean;
  plain: boolean;
  onChoose: (turn: string) => void;
  onSteer: (turn: string) => void;
}) {
  const { options, selected, steerable, ended, ambiguous } = destination;
  if (!area && !member) return null;
  if (targets.failed) return <AlertBanner size="sm" variant="danger" className="composer-feedback"
    title={t("暂时无法核对当前运行，草稿已保留。")} action={{ label: t("重新核对运行"), onClick: targets.retry, disabled: targets.loading }} />;
  if (targets.loading && !options.length) return <div className="composer-arranging" role="status">{t("正在核对当前运行…")}</div>;
  if (!options.length && !ended) return null;
  return <div className="run-destination" role="group" aria-label={t("运行中消息")}>
    <Select aria-label={t("消息目标")} value={ended || ambiguous ? "choose" : selected?.turn_id ?? ""}
      onChange={event => onChoose(event.currentTarget.value)}>
      {(ended || ambiguous) && <option value="choose" disabled>{ended ? t("原运行已结束，请重新选择") : t("请选择要跟进的任务")}</option>}
      {options.map(item => <option key={item.turn_id} value={item.turn_id}>
        {name(item.member_id)} · {area ? item.delegated ? t("当前委派") : t("负责人当前运行") : tasks?.get(item.task_id)?.title ?? t("任务 ") + item.task_id}
      </option>)}
      <option value="">{area ? t("子区消息") : t("普通聊天")}</option>
    </Select>
    {selected && (steerable && plain ?
      <Button variant="link" type="button" aria-description={t("将这条消息发给当前运行，不等本轮结束")}
        disabled={disabled} onClick={() => onSteer(selected.turn_id)}>{t("立即插话")}</Button> :
      <span>{steerable ? t("仅纯文本可插话") : t("本轮暂不支持插话")}</span>)}
  </div>;
}
