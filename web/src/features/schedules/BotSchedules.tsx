import { useCallback, useLayoutEffect, useReducer, useRef, useState } from "react";
import { createPortal } from "react-dom";
import { validId } from "../../api/directChats";
import { useCatalog } from "../../api/queries";
import { botSchedulesPath, type Schedule } from "../../api/schedules";
import type { Bot, BranchSource, DirectChat } from "../../api/types";
import { Icon } from "../../Icon";
import { t } from "../../i18n/schedules";
import { SettingsExit, useSettingsExit } from "../../shell/settingsExit";
import { AlertBanner } from "../../ui/Alert";
import { Button } from "../../ui/Button";
import { DialogSurface, useDialogExit } from "../../ui/Dialog";
import { Data } from "../../ui/ReadState";
import { formatPlanTime, localZone, ruleSummary, ruleTimezone } from "./RuleFields";
import { ScheduleEditor, type ScheduleChoices } from "./ScheduleEditor";
import { ScheduleDetails, targetMeta, useScheduleRefresh } from "./Schedules";

type Edit = { trigger: HTMLElement; plan?: Schedule };

function Editor({ edit, choices, chat, blocked, issue, retry, close, saved }: {
  edit: Edit; choices: ScheduleChoices; chat: DirectChat; blocked: boolean; issue?: string; retry?: () => void; close: () => void; saved: (plan: Schedule) => void;
}) {
  const guard = useRef<((leave: () => void) => void) | null>(null);
  const dialog = useDialogExit(close);
  useSettingsExit(leave => guard.current?.(() => { dialog.onDismiss(); leave(); }));
  return createPortal(<DialogSurface {...dialog} className="ui-dialog direct-plan-editor" trigger={edit.trigger}
    aria-label={edit.plan ? t("编辑计划") : t("新建计划")} onDismiss={() => guard.current?.(dialog.onDismiss)}>
    <div className="ui-dialog-body">
      {issue && <AlertBanner size="sm" variant="danger" title={issue} action={retry && { label: t("重新读取"), onClick: retry }} />}
      <SettingsExit.Provider value={guard}>
        <ScheduleEditor choices={choices} plan={edit.plan} direct={!edit.plan ? chat : undefined} blocked={blocked}
          close={dialog.onDismiss} created={plan => { dialog.onDismiss(); saved(plan); }} />
      </SettingsExit.Provider>
    </div>
  </DialogSurface>, document.body);
}

type Props = {
  chat: DirectChat; bot: Bot; choices: ScheduleChoices; problem?: string; blocked: boolean; revision: number; scopeRevision: number;
  onMessageJump: (source: BranchSource) => void;
  onMemory: () => void;
  onPlan: (id: string) => void;
};

export function BotSchedules({ chat, bot, choices, problem, blocked, revision: external, scopeRevision, onMessageJump, onMemory, onPlan }: Props) {
  const [attempt, refresh] = useReducer(n => n + 1, 0);
  const revision = external + scopeRevision + attempt;
  const [verifiedScope, verify] = useState(scopeRevision);
  const [selected, select] = useState<string>();
  const [edit, setEdit] = useState<Edit>();
  const selectedButton = useRef<HTMLButtonElement>(null);
  const editButton = useRef<HTMLButtonElement>(null);
  const pendingFocus = useRef<"saved" | "summary" | "edit">(undefined);
  const summaryRef = useCallback((node: HTMLButtonElement | null) => {
    if (!node && selectedButton.current === document.activeElement) pendingFocus.current ??= "summary";
    selectedButton.current = node;
  }, []);
  const plans = useCatalog<Schedule>(botSchedulesPath(bot.id), revision);
  const loading = plans.revision !== revision;
  const wrong = plans.data?.some(item => !validId(item?.id) || !item.target ||
    (item.executor_bot_id || item.target.bot_id) !== bot.id || item.target.bot_id && item.target.bot_id !== bot.id);
  const error = problem || (wrong ? t("计划与当前 Bot 不符。") : plans.error);
  useLayoutEffect(() => {
    if (!loading && !error) verify(scopeRevision);
  }, [loading, error, scopeRevision]);
  const items = error || verifiedScope !== scopeRevision ? undefined : plans.data;
  const locked = blocked || loading || !!error;
  const outdated = edit?.plan && items && !items.some(plan => plan.id === edit.plan?.id && plan.version === edit.plan.version);
  useScheduleRefresh(!!items?.some(plan => plan.active_run_id), loading, refresh);

  useLayoutEffect(() => {
    const focus = pendingFocus.current;
    if (!focus || edit || loading || !items && !error) return;
    pendingFocus.current = undefined;
    if (focus !== "saved" && document.activeElement !== document.body) return;
    const trigger = focus === "edit" ? editButton.current : null;
    (trigger && !trigger.disabled ? trigger : selectedButton.current)?.focus();
  }, [edit, loading, items, error, selected]);

  return <section className="direct-plans" aria-label={t("定时工作")}>
    <div className="direct-plans-title">
      <h3>{t("定时工作")}</h3>
      <Button type="button" variant="icon" disabled={locked} aria-label={t("新建计划")} data-tip={t("新建")}
        aria-haspopup="dialog" onClick={event => setEdit({ trigger: event.currentTarget })}><Icon name="plus" size={16} /></Button>
    </div>
    <Data data={items} label={t("定时工作")} loading={loading} error={error} retry={refresh} skeleton="rows" empty={t("暂无定时工作")}>
      {items?.map(plan => {
        const expanded = selected === plan.id;
        const target = targetMeta(plan, choices);
        const status = plan.state === "auto_paused" ? t("已自动暂停") : plan.state === "paused" ? t("已暂停") :
          plan.active_run_id ? t("未结束的运行") : "";
        const rule = ruleSummary(plan.rule) + " · " + ruleTimezone(plan.rule);
        return <article key={plan.id} aria-label={plan.title} data-state={plan.state}>
          <ScheduleDetails plan={plan} bot={bot} choices={choices} targetRevision={revision} revision={revision} disabled={locked}
            refresh={refresh} refreshTarget={() => { refresh(); choices.refresh(); }} openSource={onMessageJump}
            openMemory={onMemory} onOpenReport={() => onPlan(plan.id)}
            edit={trigger => setEdit({ trigger, plan })} compact={{ expanded, editRef: editButton, summary: control => <div className="direct-plan">
              <button type="button" aria-label={plan.title} aria-expanded={expanded} ref={expanded ? summaryRef : undefined}
                aria-description={[status, rule, ...target].filter(Boolean).join(t("，"))}
                onClick={() => select(expanded ? undefined : plan.id)}>
                <strong>{plan.title}</strong>
                <span>{status && <em>{status} · </em>}{rule}</span>
                <span>{target.join(" · ")}</span>
                {expanded && plan.next_at && <time dateTime={plan.next_at}>{t("下次 {0}", formatPlanTime(plan.next_at))} · {localZone}</time>}
              </button>
              {control}
            </div> }} />
        </article>;
      })}
    </Data>
    {edit && <Editor edit={edit} choices={choices} chat={chat} blocked={locked || !!outdated}
      retry={error ? () => { refresh(); choices.refresh(); } : undefined}
      issue={error || (outdated ? t("计划已变化，请保留草稿内容并重新打开计划。") : undefined)}
      close={() => {
        if (edit.plan) pendingFocus.current ??= "edit";
        setEdit(undefined);
      }}
      saved={plan => { pendingFocus.current = "saved"; select(plan.id); refresh(); }} />}
  </section>;
}
