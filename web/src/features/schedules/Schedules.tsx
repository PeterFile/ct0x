import { t } from "../../i18n/schedules";
import { useContext, useEffect, useId, useLayoutEffect, useReducer, useRef, useState, type ReactNode, type Ref } from "react";
import { api, ApiError, channelPath, errorText, query, readJournal, readPages, request } from "../../api/client";
import { validId } from "../../api/directChats";
import { useCatalog, useQuery, useRead as useCatalogRead } from "../../api/queries";
import {
  confirmedSchedule, failuresPath, matchesInspectionRun, scheduleActions, schedulePath, scheduleResults, scheduleSource, schedulesPath,
  type Schedule, type ScheduleFailure, type ScheduleRun, type ScheduleRunPage,
} from "../../api/schedules";
import type { InspectionGrant, InspectionReference } from "../../api/suggestions";
import type { Bot, BranchSource, Channel, Member, Page, TaskDetails } from "../../api/types";
import { Icon } from "../../Icon";
import { SettingsExit } from "../../shell/settingsExit";
import { Disclosure } from "../../ui/Accordion";
import { AlertBanner } from "../../ui/Alert";
import { Badge } from "../../ui/Badge";
import { Button } from "../../ui/Button";
import { EmptyState } from "../../ui/EmptyState";
import { formatDateTime } from "../../ui/format";
import { PageHeader } from "../../ui/PageHeader";
import { CursorPagination } from "../../ui/Pagination";
import { Data } from "../../ui/ReadState";
import { Switch } from "../../ui/Switch";
import { Tabs } from "../../ui/Tabs";
import { pushView, readView, viewLink, viewParams } from "../../viewLink";
import { useRead, useWrite } from "../operations/shared";
import { InspectionReportView, type InspectionDestination } from "../suggestions/Suggestions";
import { channelTargets, sameAssignment, scheduleRecipients } from "./ChannelTargets";
import { usePlannedInspection } from "./InspectionTarget";
import { formatPlanTime, localZone, ruleSummary, ruleTimezone } from "./RuleFields";
import { ScheduleEditor, type ScheduleChoices } from "./ScheduleEditor";
import { ScheduleFailures, type FailureFilterState } from "./ScheduleFailures";
import "./schedules.css";

const states = { active: "已启用", paused: "已暂停", auto_paused: "已自动暂停", completed: "已结束", disabled: "已停用" } as const;
const collapsedRuns = 3;

type ScheduleTab = "plans" | "failures";

type Destinations = {
  openSource: (source: BranchSource) => void;
  openMemory: (bot: Pick<Bot, "id" | "name">) => void;
  openInspection?: (report: InspectionReference, trigger: HTMLButtonElement) => void;
  openSuggestions?: (trigger: HTMLButtonElement) => void;
  onLocate?: (destination: InspectionDestination) => void;
  onAccepted?: () => void;
};

type Props = Destinations & Omit<ScheduleChoices, "bots" | "botError"> & {
  botRevision: number;
  entry?: string | InspectionGrant;
  onEntryHandled: () => void;
};

function normalizeScheduleLink() {
  const params = viewParams();
  if (params.get("page") === "schedules") history.replaceState(history.state, "", viewLink(params));
}

function readScheduleUrl() {
  if (readView().page !== "schedules") {
    return { tab: "plans" as ScheduleTab, failureState: "open" as FailureFilterState, editing: false, scheduleId: undefined as string | undefined };
  }
  const params = viewParams();
  const tab: ScheduleTab = params.get("tab") === "failures" ? "failures" : "plans";
  const failureState: FailureFilterState = params.get("state") === "archived" ? "archived" : "open";
  const raw = tab === "plans" ? params.get("schedule")?.trim() : undefined;
  return {
    tab,
    failureState,
    editing: raw === "new",
    scheduleId: raw && raw !== "new" ? raw : undefined,
  };
}

function linkScheduleUrl(tab: ScheduleTab, scheduleId: string | undefined, editing: boolean, failureState: FailureFilterState, replace = false) {
  const { page, direct } = readView();
  if (page !== "schedules") return;
  const params = new URLSearchParams({ page });
  if (direct) params.set("direct", direct);
  if (tab === "failures") {
    params.set("tab", "failures");
    if (failureState === "archived") params.set("state", "archived");
  } else if (editing) {
    params.set("schedule", "new");
  } else if (scheduleId) {
    params.set("schedule", scheduleId);
  }
  const url = viewLink(params);
  if (url === window.location.pathname + window.location.search + window.location.hash) return;
  if (replace) window.history.replaceState(window.history.state, "", url);
  else pushView(params);
}

export function targetMeta(plan: Schedule, choices: ScheduleChoices, botName?: string) {
  const { target } = plan;
  const names = botName ? [botName] : [];
  if (target.kind === "memory") return [...names, t("整理记忆")];
  const project = target.project_id ? choices.projects?.find(item => item.id === target.project_id)?.name ??
    (!choices.projects && !choices.projectError ? t("正在读取原执行目标…") : t("原项目暂不可用")) : undefined;
  if (target.kind === "inspection") return [...names, t("只读巡检"), project].filter(Boolean) as string[];
  if (target.kind === "new_direct_chat") return [...names, t("每次新开私聊"), project].filter(Boolean) as string[];
  if (target.kind === "direct_chat") {
    const chat = choices.chats?.find(item => item.id === target.direct_chat_id && item.bot_id === target.bot_id);
    const fallback = !choices.chats && !choices.chatError ? t("正在读取原执行目标…") : t("原私聊暂不可用");
    return [...names, chat?.title ?? fallback, project].filter(Boolean) as string[];
  }
  const label = t(channelTargets.find(item => item.value === target.kind)?.label ?? "频道计划");
  return [label, project].filter(Boolean) as string[];
}

function usePlanTarget({ target }: Schedule, choices: ScheduleChoices, revision: number, expanded: boolean, retry: () => void) {
  const existing = "channel_id" in target ? target : undefined;
  const path = expanded && existing && validId(existing.project_id) && validId(existing.channel_id) ? channelPath(existing) : "";
  const channel = useRead<Channel>({ request, revision }, path, "retain");
  const members = useCatalog<Member>(path && path + "/members?include_left=true", revision);
  const taskId = target.kind === "subarea" ? target.task_id : undefined;
  const task = useRead<TaskDetails>({ request, revision },
    path && validId(taskId) ? path + "/tasks/" + encodeURIComponent(taskId) : "", "retain");
  if (channel.status === 404 || task.status === 404) return { blocked: true, invalid: true };
  const projectId = "project_id" in target && target.project_id;
  const direct = target.kind === "direct_chat";
  const error = channel.error || members.error || task.error || (projectId && choices.projectError) ||
    (target.bot_id && choices.botError) || (direct && choices.chatError);
  if (error) return { blocked: true, details: <AlertBanner size="sm" variant="danger" title={t("读取原执行目标失败。{0}", error)}
    action={{ label: t("重新读取"), onClick: retry }} /> };
  if (existing && !expanded) return { blocked: true };
  if (projectId && !choices.projects || target.bot_id && !choices.bots || direct && !choices.chats ||
      path && (channel.loading || members.revision !== revision || task.loading)) {
    return { blocked: true, details: <p role="status">{t("正在读取原执行目标…")}</p> };
  }
  const project = projectId && choices.projects?.find(item => item.id === projectId);
  const bot = target.bot_id && choices.bots?.find(item => item.id === target.bot_id);
  const unavailable = projectId && (!project || project.archived_at) || target.bot_id && (!bot || project && bot.workspace_id !== project.workspace_id) ||
    direct && !choices.chats?.some(chat => chat.id === target.direct_chat_id && chat.bot_id === target.bot_id && !chat.read_only && !chat.handoff &&
      (!projectId || chat.project_id === projectId));
  if (unavailable) return { blocked: true, invalid: true };
  if (!existing) return { blocked: false };
  const original = channel.data?.id === existing.channel_id && channel.data.project_id === existing.project_id && channel.data;
  const inChannel = (item: Member | TaskDetails) => item.project_id === existing.project_id && item.channel_id === existing.channel_id;
  const people = members.data?.filter(inChannel) ?? [];
  const member = people.find(item => item.id === existing.member_id && (!item.task_id || item.task_id === taskId));
  const recipient = member && scheduleRecipients(people).get(member.id);
  const area = task.data && inChannel(task.data) && task.data.id === taskId && task.data;
  const invalid = !original || !!original.archived_at || !recipient?.active || target.kind === "subarea" &&
    (!area || !sameAssignment(area, target.member_id) || area.assignment?.id !== target.assignment_id);
  return { blocked: invalid, invalid, details: <p className="schedule-channel-summary">
    <span>{original ? "#" + original.name + (original.archived_at ? t("（已归档）") : "") : t("原频道暂不可用")}</span>
    {taskId && <span>{area ? area.title : t("原任务子区暂不可用")}</span>}
    <span>{t("{0}{1}", target.kind === "channel" ? t("收件人") : t("负责人"), recipient ? t("「{0}」", recipient.recipient) + (recipient.active ? "" : t("（已退出）")) : t("暂不可用"))}</span>
  </p> };
}

export function useScheduleRefresh(active: boolean, paused: boolean, refresh: () => void) {
  useEffect(() => {
    if (paused) return;
    function check() {
      if (!document.hidden) refresh();
    }
    const timer = window.setTimeout(check, active ? 2500 : 30000);
    window.addEventListener("focus", check);
    document.addEventListener("visibilitychange", check);
    return () => {
      window.clearTimeout(timer);
      window.removeEventListener("focus", check);
      document.removeEventListener("visibilitychange", check);
    };
  }, [active, paused, refresh]);
}

async function readPlans(path: string, signal: AbortSignal) {
  try {
    return { items: await readPages<Schedule>(path, signal) };
  } catch (error) {
    if (error instanceof ApiError && [401, 403, 404].includes(error.status)) return { denied: error };
    throw error;
  }
}

export function Schedules({
  entry, onEntryHandled, openSource, openMemory, openSuggestions, onLocate, onAccepted, botRevision, refresh: refreshTargets, ...targets
}: Props) {
  const [urlInitial] = useState(readScheduleUrl);
  const [revision, refresh] = useReducer(n => n + 1, 0);
  const [botRefresh, refreshBots] = useReducer(n => n + 1, 0);
  const [tab, setTab] = useState<ScheduleTab>(entry !== undefined ? "plans" : urlInitial.tab);
  const [activeId, setActiveId] = useState(typeof entry === "string" ? entry : urlInitial.scheduleId);
  const [failureState, setFailureState] = useState<FailureFilterState>(urlInitial.failureState);
  const [editing, setEditing] = useState<boolean | InspectionGrant | Schedule>(entry === undefined && urlInitial.editing);
  const editedPlan = typeof editing === "object" && "target" in editing ? editing : undefined;
  const [reportView, setReportView] = useState<InspectionReference>();
  const exit = useContext(SettingsExit);
  const catalog = useCatalogRead(schedulesPath, revision, readPlans);
  const plans = catalog.data?.items;
  const planError = catalog.error ?? (catalog.data?.denied && errorText(catalog.data.denied));
  const openFailures = useQuery<Page<ScheduleFailure>>(query(failuresPath, { state: "open", limit: 25 }), revision);
  const bots = useCatalog<Bot>(api + "/bots", botRevision + botRefresh);
  const choices: ScheduleChoices = {
    ...targets, bots: bots.error ? undefined : bots.data, botError: bots.error,
    refresh: () => { refreshTargets(); refreshBots(); },
  };
  const list = useRef<HTMLDivElement>(null);
  const botError = useId();
  const create = useRef<HTMLButtonElement>(null);
  const focused = useRef<HTMLButtonElement>(null);
  const reportTrigger = useRef<HTMLButtonElement | null>(null);
  const pendingFocus = useRef<"plan" | "create" | "report" | undefined>(activeId ? "plan" : undefined);
  const active = plans?.some(plan => plan.active_run_id);
  const loading = catalog.revision !== revision;
  const openFailureItems = openFailures.data?.items ?? [];
  const openFailureCount = !openFailures.error && openFailureItems.length > 0
    ? (openFailures.data?.next_cursor ? `${openFailureItems.length}+` : openFailureItems.length)
    : undefined;

  useLayoutEffect(normalizeScheduleLink, []);

  useLayoutEffect(() => {
    if (entry === undefined) return;
    setTab("plans");
    setReportView(undefined);
    setEditing(typeof entry === "object" ? entry : false);
    setActiveId(typeof entry === "string" ? entry : undefined);
    if (typeof entry === "string") pendingFocus.current = "plan";
  }, [entry]);

  useEffect(() => {
    if (entry === undefined) return;
    const id = typeof entry === "string" ? entry : undefined;
    linkScheduleUrl("plans", id, typeof entry === "object", failureState, true);
    onEntryHandled();
  }, [entry, onEntryHandled, failureState]);

  useEffect(() => {
    const sync = () => {
      if (readView().page !== "schedules") return;
      normalizeScheduleLink();
      const next = readScheduleUrl();
      function apply() {
        setReportView(undefined);
        setTab(next.tab);
        setFailureState(next.failureState);
        setEditing(next.editing);
        setActiveId(next.scheduleId);
      }
      if (!editing || next.editing && !editedPlan || !exit?.current) return apply();
      let deferred = false;
      let accepted = false;
      exit.current(() => {
        accepted = true;
        apply();
        if (deferred) window.history.back();
      });
      if (!accepted) {
        deferred = true;
        linkScheduleUrl("plans", editedPlan?.id, !editedPlan, failureState);
      }
    };
    window.addEventListener("popstate", sync, true);
    return () => window.removeEventListener("popstate", sync, true);
  }, [editing, editedPlan, failureState, exit]);

  useScheduleRefresh(!!active, !!editing || !!reportView || loading, refresh);

  useLayoutEffect(() => {
    if (editing || reportView || !pendingFocus.current) return;
    const mode = pendingFocus.current;
    if (mode === "report") {
      const target = reportTrigger.current;
      pendingFocus.current = undefined;
      reportTrigger.current = null;
      if (target?.isConnected) {
        target.focus();
        target.scrollIntoView?.({ block: "nearest" });
      } else focused.current?.focus();
      return;
    }
    const button = mode === "create"
      ? create.current ?? list.current?.querySelector<HTMLButtonElement>(".schedule-empty button")
      : focused.current;
    if (!button) return;
    pendingFocus.current = undefined;
    button.focus();
    button.scrollIntoView?.({ block: "nearest" });
  });

  function selectPlan(id?: string) {
    setActiveId(id);
    linkScheduleUrl("plans", id, false, failureState);
  }

  function showPlan(id: string) {
    pendingFocus.current = "plan";
    setTab("plans");
    setEditing(false);
    setReportView(undefined);
    setActiveId(id);
    linkScheduleUrl("plans", id, false, failureState);
    refresh();
  }

  function openCreate() {
    setTab("plans");
    setReportView(undefined);
    setEditing(true);
    linkScheduleUrl("plans", undefined, true, failureState);
  }

  function closeCreate() {
    pendingFocus.current = editedPlan ? "plan" : "create";
    setEditing(false);
    linkScheduleUrl("plans", activeId, false, failureState);
    if (editedPlan) refresh();
  }

  function changeTab(next: ScheduleTab) {
    setTab(next);
    setReportView(undefined);
    linkScheduleUrl(next, next === "plans" ? activeId : undefined, false, failureState);
  }

  function changeFailureState(next: FailureFilterState) {
    setFailureState(next);
    linkScheduleUrl("failures", undefined, false, next, true);
  }

  function locateInspection(destination: InspectionDestination) {
    if (onLocate) return onLocate(destination);
    if ("message_id" in destination && destination.message_id) {
      openSource({
        project_id: destination.project_id,
        channel_id: destination.channel_id,
        subarea_id: destination.task_id,
        message_id: destination.message_id,
      });
      return;
    }
    const params = new URLSearchParams({
      panel: "tasks",
      project: destination.project_id,
      channel: destination.channel_id,
    });
    pushView(params);
    window.dispatchEvent(new PopStateEvent("popstate"));
  }

  if (editing) return <ScheduleEditor choices={choices} created={plan => showPlan(plan.id)} plan={editedPlan}
    initialInspection={typeof editing === "object" && !("target" in editing) ? editing : undefined}
    close={closeCreate} />;

  const emptyPlans = plans !== undefined && plans.length === 0 && !planError;
  const showHeaderCreate = !catalog.data?.denied && !(tab === "plans" && emptyPlans);

  return <>
    {reportView && <InspectionReportView
      report={reportView}
      projects={targets.projects}
      projectError={targets.projectError}
      revision={revision + botRefresh}
      onBack={() => {
        pendingFocus.current = "report";
        setReportView(undefined);
      }}
      onRefresh={() => { refresh(); choices.refresh(); }}
      onLocate={locateInspection}
      onAccepted={() => { onAccepted?.(); refresh(); }} />}
    <div ref={list} hidden={!!reportView} tabIndex={-1} role="group" aria-label={t("计划与执行历史")} className="workspace-page ws-stack schedules">
      <PageHeader title={t("自动化")} rowClassName="schedule-topbar" actions={
        <div className="schedule-topbar-actions">
          {openSuggestions && <Button type="button" variant="secondary" size="sm" aria-haspopup="dialog"
            onClick={event => openSuggestions(event.currentTarget)}>{t("主动建议")}</Button>}
          {showHeaderCreate && <Button variant="primary" size="sm" ref={create} onClick={openCreate}>
            <Icon name="plus" size={14} />{t("新建计划")}
          </Button>}
        </div>
      } />
      <Tabs label={t("自动化视图")} size="sm" value={tab} onValueChange={changeTab} className="schedule-tabs"
        items={[
          { value: "plans" as const, label: t("计划") },
          { value: "failures" as const, label: t("失败记录"), count: openFailureCount },
        ]} />
      {tab === "failures" ? <ScheduleFailures onPlan={showPlan} state={failureState} onStateChange={changeFailureState}
        revision={revision} onChanged={refresh} /> : <>
        {bots.error && <AlertBanner size="sm" variant="danger" title={<span id={botError}>{t("Bot 列表读取失败，{0}", bots.error)}</span>}
          action={{ label: t("重新读取 Bot"), describedBy: botError, onClick: () => {
            list.current?.focus({ preventScroll: true });
            refreshBots();
          } }} />}
        {activeId && !loading && !planError && !plans?.some(plan => plan.id === activeId) &&
          <AlertBanner size="sm" variant="warning" title={t("原计划暂不可用。")} action={{ label: t("重新读取"), onClick: refresh }} />}
        <Data label={t("计划")} skeleton="rows" data={plans} loading={loading} error={planError} retry={refresh}
          empty={<EmptyState className="schedule-empty" announce={false} title={t("暂无定时工作")}
            primaryAction={{ label: t("新建计划"), onClick: openCreate }} />}>
          <div className="schedule-list">
            {plans?.map(plan => {
              const expanded = activeId === plan.id;
              const bot = choices.bots?.find(item => item.id === plan.target.bot_id);
              const meta = targetMeta(plan, choices, bot?.name ?? (choices.bots ? t("原 Bot 暂不可用") : "Bot"));
              const rule = ruleSummary(plan.rule);
              const zone = ruleTimezone(plan.rule);
              const lastResult = plan.last_run_state && !plan.active_run_id && Object.hasOwn(scheduleResults, plan.last_run_state)
                ? t("上次{0}", scheduleResults[plan.last_run_state]) : undefined;
              const current = plan.active_run_id && !expanded && (plan.last_run_state === "running" || plan.last_run_state === "unknown"
                ? scheduleResults[plan.last_run_state] : t("未结束的运行"));
              return <article key={plan.id} aria-label={plan.title} data-state={plan.state}>
                <button className="schedule-summary" type="button" aria-label={plan.title} aria-expanded={expanded}
                  aria-description={[...meta, rule, t(states[plan.state]), current, lastResult, plan.next_at && t("下次 {0}", formatPlanTime(plan.next_at))].filter(Boolean).join(t("，"))}
                  ref={expanded ? focused : undefined} onClick={() => selectPlan(expanded ? undefined : plan.id)}>
                  <Icon name={expanded ? "down" : "chevronRight"} size={15} />
                  <span className="schedule-subject">
                    <strong>{plan.title}</strong>
                    <span className="schedule-meta">
                      <span title={t("时区：{0}", zone)}>{rule}</span>
                      {lastResult && <span>{lastResult}</span>}
                      {meta.map((part, index) => <span key={index}>{part}</span>)}
                    </span>
                  </span>
                  <span className="schedule-state">
                    {plan.state === "paused" && <Badge tone="warning" size="sm">{t(states.paused)}</Badge>}
                    {plan.state === "auto_paused" && <Badge tone="danger" size="sm">{t(states.auto_paused)}</Badge>}
                    {current && <span>{current}</span>}
                    {(plan.state === "disabled" || plan.state === "completed") &&
                      <span className="schedule-state-muted">{t(states[plan.state])}</span>}
                    {plan.next_at && <time dateTime={plan.next_at} title={t("下次执行：{0}（{1}）", formatDateTime(plan.next_at), localZone)}>
                      {t("下次 {0}", formatPlanTime(plan.next_at))}
                    </time>}
                  </span>
                </button>
                {expanded && <ScheduleDetails key={plan.id} plan={plan} bot={bot} choices={choices} newPlan={openCreate} targetRevision={revision + botRefresh}
                  disabled={!!planError || loading} revision={revision}
                  refresh={() => { pendingFocus.current = "plan"; refresh(); }}
                  refreshTarget={() => { refresh(); choices.refresh(); }}
                  openSource={openSource} openMemory={openMemory} edit={() => setEditing(plan)}
                  onOpenReport={(report, trigger) => {
                    reportTrigger.current = trigger;
                    setReportView(report);
                  }} />}
              </article>;
            })}
          </div>
        </Data>
      </>}
    </div>
  </>;
}

export function ScheduleDetails({ plan, bot, choices, newPlan, targetRevision, disabled, revision, refresh, refreshTarget, openSource, openMemory, onOpenReport, edit, compact }: {
  compact?: { expanded: boolean; editRef?: Ref<HTMLButtonElement>; summary: (control: ReactNode) => ReactNode };
  plan: Schedule;
  bot?: Bot;
  choices: ScheduleChoices;
  newPlan?: () => void;
  targetRevision: number;
  disabled: boolean;
  revision: number;
  refresh: () => void;
  refreshTarget: () => void;
  edit: (trigger: HTMLButtonElement) => void;
  openSource: (source: BranchSource) => void;
  openMemory: (bot: Pick<Bot, "id" | "name">) => void;
  onOpenReport: (report: InspectionReference, trigger: HTMLButtonElement) => void;
}) {
  const path = schedulePath(plan.id);
  const inspection = usePlannedInspection(plan.target, revision, refreshTarget);
  const [cursors, setCursors] = useState<string[]>([]);
  const [showAllRuns, setShowAllRuns] = useState(false);
  const [confirm, setConfirm] = useState<number>();
  const [review, setReview] = useState(false);
  const stop = useRef<HTMLButtonElement>(null);
  const cancel = useRef<HTMLButtonElement>(null);
  const write = useWrite(request, refresh);
  const routine = !!(plan.executor_bot_id || plan.target.bot_id);
  const expanded = compact?.expanded ?? true;
  const target = usePlanTarget(plan, choices, targetRevision, expanded, refreshTarget);
  const page = useRead<ScheduleRunPage>({ request, revision },
    expanded ? query(path + "/runs", { limit: routine ? 20 : 15, before: cursors.at(-1) }) : "", "retain");
  const loading = page.loading;
  const items = page.data?.items ?? [];
  const extra = page.data?.active_run;
  const mismatched = (item: ScheduleRun) => item.schedule_id !== plan.id || !matchesInspectionRun(plan.target, item);
  const wrong = items.some(mismatched) || !!extra && (mismatched(extra) || !validId(extra.id) || extra.id !== plan.active_run_id ||
    extra.state !== "unknown" && extra.state !== "running" || items.some(item => item.id === extra.id));
  const error = wrong ? t("记录与当前计划不符。") : page.error;
  const next = page.data?.next_cursor;
  const once = plan.rule.kind === "once";
  const inProgress = !!plan.active_run_id || items.some(run => run.state === "unknown" || run.state === "running");
  const expired = plan.state === "paused" && plan.rule.kind === "once" && Date.parse(plan.rule.at) <= Date.now();
  const canResume = plan.state === "paused" && !expired || plan.state === "auto_paused" && !once;
  const canRun = plan.state !== "auto_paused" || once;
  const journal = readJournal();
  const unconfirmed = !journal || journal.some(entry => entry.path.startsWith(path + "/"));
  const locked = disabled || write.busy || unconfirmed;
  const confirming = expanded && confirm === plan.version;
  const visibleRuns = showAllRuns ? items : items.slice(0, collapsedRuns);
  const checked = useRef<string>(undefined);
  const unsettled = !disabled && !loading && !error && !plan.active_run_id && !cursors.length &&
    items[0]?.state === "running" && items[0].id;

  useEffect(() => {
    if (!unsettled || checked.current === unsettled) return;
    checked.current = unsettled;
    page.retry();
  }, [unsettled, page.retry]);

  useLayoutEffect(() => {
    if (confirming) cancel.current?.focus();
  }, [confirming]);

  async function change(action: keyof typeof scheduleActions) {
    const saved = await write.send<Schedule>(path + "/actions", "POST", { version: plan.version, action }, {
      action: scheduleActions[action], target: plan.title, receipt: value => t(states[value.state]),
      confirmReceipt: value => confirmedSchedule(plan, value as Schedule),
    });
    if (saved) setConfirm(undefined);
  }

  async function run() {
    const result = await write.send<ScheduleRun>(path + "/runs", "POST", { version: plan.version }, {
      action: t("立即执行"), target: plan.title, receipt: t("已提交执行请求"),
      confirmReceipt: value => {
        const run = value as ScheduleRun;
        return matchesInspectionRun(plan.target, run) && (!run.channel_result && !run.direct_chat_id || !!scheduleSource(plan.target, run));
      },
    });
    if (result) {
      setCursors([]);
      setShowAllRuns(false);
    }
  }

  function cancelDisable() {
    setConfirm(undefined);
    requestAnimationFrame(() => stop.current?.focus());
  }

  function renderRun(run: ScheduleRun) {
    const report: InspectionReference | undefined = plan.target.kind === "inspection" && run.inspection_id ?
      { id: run.inspection_id, project_id: plan.target.project_id, bot_id: plan.target.bot_id, grant_id: plan.target.grant_id } : undefined;
    const source = scheduleSource(plan.target, run);
    const channel = !!run.channel_result;
    const mismatch = !source && (channel || !!run.direct_chat_id && !!run.message_id);
    const statusText = plan.target.kind === "inspection" && !run.inspection_id && run.state === "running"
      ? t("等待巡检") : scheduleResults[run.state];
    return <div key={run.id} className="schedule-result">
      <div>
        <div className="schedule-run-head">
          <time dateTime={run.started_at} title={t("{0}（{1}）", formatDateTime(run.started_at), localZone)}>{formatPlanTime(run.started_at)}</time>
          <span>{run.trigger === "manual" ? t("手动") : t("定时")}</span>
          {run.state === "failed" ? <Badge tone="danger" size="sm">{statusText}</Badge> :
            run.state === "unknown" ? <Badge tone="warning" size="sm">{statusText}</Badge> :
            <span>{statusText}</span>}
        </div>
        {plan.target.kind === "inspection" && Date.parse(run.scheduled_at) > Date.parse(run.started_at) &&
          <p>{t("排队期间合并至")} <time dateTime={run.scheduled_at} title={t("{0}（{1}）", formatDateTime(run.scheduled_at), localZone)}>{formatPlanTime(run.scheduled_at)}</time></p>}
        {run.missed > 0 && <p>{t("错过 {0} 次", run.missed)}</p>}
        {run.reason && <p>{run.reason}</p>}
        {run.state === "unknown" && !run.reason && <p>{t("请核对原运行，避免重复执行。")}</p>}
        {mismatch ? <p role="alert">{t("消息位置与计划不符，请稍后重试。")}</p> :
          !source && "content" in plan.target && run.state === "succeeded" &&
          <p>{plan.target.kind === "direct_chat" || plan.target.kind === "new_direct_chat" ? t("原私聊暂不可用。") : t("原消息暂不可用。")}</p>}
        {plan.target.kind === "memory" && run.state === "succeeded" && <p>{t("移出 {0} 条完全重复的记忆", run.removed_count)}</p>}
      </div>
      {source && <Button variant="link" onClick={() => openSource(source)}>
        {channel ? run.channel_result?.reply_message_id ? t("查看回复") : t("查看原消息") :
          run.state === "succeeded" ? t("查看回复") : t("查看私聊")}
      </Button>}
      {report && <Button variant="link" onClick={event => onOpenReport(report, event.currentTarget)}>
        {compact ? t("到自动化查看巡检结果") : t("查看巡检结果")}</Button>}
      {plan.target.kind === "memory" && bot && <Button variant="link" onClick={() => openMemory(bot)}>{t("管理记忆")}</Button>}
    </div>;
  }

  const active = plan.state === "active";
  const summary = compact?.summary(<Switch checked={active} aria-label={plan.title}
    aria-description={t(states[plan.state])}
    disabled={locked || confirming || !active && (!canResume || inspection.blocked || target.blocked || inProgress || !!error)}
    onCheckedChange={on => void change(on ? "resume" : "pause")} />);
  if (!expanded) return <>{summary}{write.feedback}</>;

  return <>{summary}<section className="schedule-detail ws-stack" aria-label={t("计划详情")} onKeyDown={event => {
    if (confirming && event.key === "Escape" && !event.nativeEvent.isComposing) {
      event.preventDefault();
      cancelDisable();
    }
  }}>
    {target.details}
    {target.invalid && plan.state !== "disabled" && <AlertBanner size="sm" variant="warning"
      title={active ? t("原目标不可用。请先暂停原计划，再新建计划并选择其他目标。") :
        t("原目标不可用。请新建计划并重新选择目标，原执行历史会保留。")}
      action={!active && newPlan ? { label: t("重新选择目标"), disabled: locked || inProgress, onClick: newPlan } : undefined} />}
    {!routine && !target.blocked && plan.state !== "disabled" && plan.state !== "completed" &&
      <p className="schedule-hint">{t("此计划不支持直接编辑。如需修改，请先暂停原计划，再新建计划。")}</p>}
    {inspection.details}
    {"content" in plan.target && <Disclosure variant="plain" label={t("查看计划消息")} open={review} onOpenChange={setReview}>
      {review && <p className="schedule-content">{plan.target.content}</p>}
    </Disclosure>}
    {expired && !inspection.blocked && !target.blocked && <p className="schedule-hint">{t("单次计划的时间已过，可手动执行一次。")}</p>}
    {plan.consecutive_failures > 0 && <AlertBanner size="sm" variant="warning"
      title={t("已连续失败 {0} 次。", plan.consecutive_failures)}>
      {!inspection.blocked && !target.blocked && plan.state === "auto_paused" && (once ? t("请核对原因后手动执行。") : t("恢复后只执行未来的计划。"))}
    </AlertBanner>}
    {plan.state !== "disabled" && (confirming ? <AlertBanner size="sm" variant="warning"
      title={t("确认停用「{0}」？", plan.title)}>
      <p>{t("停用后将无法恢复或手动执行，仍保留执行历史。")}</p>
      <div className="button-row">
        <Button size="sm" variant="secondary" ref={cancel} onClick={cancelDisable} disabled={write.busy}>{t("取消")}</Button>
        <Button size="sm" variant="destructive" disabled={locked} onClick={() => void change("disable")}>{t("确认停用")}</Button>
      </div>
    </AlertBanner> : <div className="button-row">
      {canRun && !inspection.blocked && <Button size="sm" variant="secondary" disabled={locked || target.blocked || inProgress || !!error || loading}
        title={t("试跑会实际执行一次，不改变原计划时间")}
        onClick={() => void run()}><Icon name="resume" size={14} />{t("立即执行")}</Button>}
      {!compact && active && <Button size="sm" variant="secondary" disabled={locked}
        onClick={() => void change("pause")}><Icon name="pause" size={14} />{t("暂停")}</Button>}
      {!compact && canResume && !inspection.blocked && <Button size="sm" variant="secondary" disabled={locked || target.blocked || inProgress || !!error}
        onClick={() => void change("resume")}>{t("恢复")}</Button>}
      {routine && plan.state !== "completed" && !inspection.blocked &&
        <Button size="sm" variant="secondary" ref={compact?.editRef} disabled={locked || target.blocked || inProgress || !!error || loading}
          onClick={event => edit(event.currentTarget)}>{t("编辑计划")}</Button>}
      <Button size="sm" variant="ghost" className="schedule-stop" ref={stop} disabled={locked} onClick={() => setConfirm(plan.version)}>{t("停用")}</Button>
    </div>)}
    {!journal && <AlertBanner size="sm" variant="warning" title={t("无法读取本浏览器的暂存记录。请恢复本地存储后再核对计划。")} />}
    {journal && unconfirmed && !write.busy && <AlertBanner size="sm" variant="warning" title={t("操作尚未确认，请先到「收件箱」核对原请求。")} />}
    {write.feedback}
    {!wrong && extra && <section className="ws-stack" aria-label={t("未结束的运行")}>
      <h3>{t("未结束的运行")}</h3>
      {renderRun(extra)}
    </section>}
    <h3>{t("执行历史")}{routine && <span className="schedule-history-limit">{t("最近 20 条")}</span>}</h3>
    <Data label={t("执行历史")} skeleton="rows" data={page.data && items} error={error} loading={loading} retry={refresh}
      empty={<EmptyState compact variant="no-results" announce={false} title={t("暂无执行记录")} />}>
      {!wrong && visibleRuns.map(renderRun)}
      {!wrong && !showAllRuns && items.length > collapsedRuns && <Button type="button" variant="ghost" size="sm"
        className="schedule-more" onClick={() => setShowAllRuns(true)}>{t("显示更多")}</Button>}
    </Data>
    {(!!cursors.length || !!next) && <CursorPagination aria-label={t("执行历史分页")}
      previous={{ disabled: !cursors.length, onClick: () => { setCursors(cursors.slice(0, -1)); setShowAllRuns(false); } }}
      next={{ disabled: loading || !!error || !next || cursors.includes(next), onClick: () => { if (next) { setCursors([...cursors, next]); setShowAllRuns(false); } } }} />}
  </section></>;
}
