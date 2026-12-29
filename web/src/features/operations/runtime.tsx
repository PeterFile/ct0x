import { t } from "../../i18n/ops";
import { ArtifactLink } from "../artifacts/ArtifactNavigation";
import { useEffect, useLayoutEffect, useMemo, useRef, useState, type ReactNode } from "react";
import { OpenTrace } from "../trace/OpenTrace";
import { runTrace } from "../trace/trace";
import { configurationPath, ProviderConnection, type ConnectionDraft } from "./ProviderConnection";
import { RunSummary } from "./RunSummary";
import { CancelReceipt, RunCancel, matchesExecution } from "./RunCancel";
import { RunUsage } from "./RunUsage";
import { AlertBanner } from "../../ui/Alert";
import { EmptyState } from "../../ui/EmptyState";
import { Icon, type IconName } from "../../Icon";
import { Button } from "../../ui/Button";
import { Disclosure } from "../../ui/Accordion";
import { Badge } from "../../ui/Badge";
import { statusTone, timestamp } from "../../ui/format";
import { Check, Form, Submit } from "../../ui/FormControls";
import { Input } from "../../ui/Input";
import { Data } from "../../ui/ReadState";
import { Facts, RecordView, TechnicalFacts } from "../../ui/RecordDisplay";
import { Select } from "../../ui/Select";
import type {
  AgentRun, Attempt, DiscoveredAgent, NativeReconcileReview, ProcessIdentity,
  ProviderBinary, ProviderInstallations, ProviderStatus, ReconcileInput, ReconcileResult, UnknownAttempt,
} from "../../api/types";
import {
  failure, id, projectPath, query, scopedQuery, usePage, useRead, type PanelContext, type Write,
} from "./shared";
import { runStates } from "./tasks";
import { ProviderIcon } from "./ProviderIcon";
import { ProviderSelector, selectionPath } from "./ProviderSelector";
import { InlineProviderRow, ProviderWebsiteLink } from "./ProviderDiscovery";
import { pendingInspection, ProviderReport, ProviderSummary } from "./ProviderReport";
import { SessionDirectory, SessionOverview, sessionLogsPath, type SessionLog } from "./SessionLogs";
import { RunMessageLinks } from "./RunMessageLinks";
import { RunFiles, useRunFiles } from "../changes/RunFiles";
import { hasRelations, measuredRun, type RunTrace } from "../trace/models";
import { RunTimeline } from "./RunTimeline";
import { checkReconcileReceipt, ReconcileMismatch } from "../../api/client";
import { objectId, pushView, readView, viewLink, viewParams } from "../../viewLink";

type ViewProps = { context: PanelContext; write: Write };

type ProviderGroup = { installation?: ProviderInstallations; status?: ProviderStatus; discovered?: DiscoveredAgent };
type ProviderRow = {
  id: string;
  key: string;
  name: string;
  subtitle: string;
  icon?: IconName;
  identifier?: string;
  badge?: string;
  website?: string;
  configurable: boolean;
  searchText: string;
  group: ProviderGroup;
};

function safeExternalURL(raw?: string) {
  if (!raw) return undefined;
  try {
    const parsed = new URL(raw);
    return parsed.protocol === "https:" || parsed.protocol === "http:" ? parsed.toString() : undefined;
  } catch {
    return undefined;
  }
}

function hasInstalledCandidate(installation?: ProviderInstallations) {
  return !!installation?.candidates.some(candidate => candidate.install === "installed");
}

function discoveredDetail({ installation, discovered }: ProviderGroup) {
  const candidate = installation?.candidates.find(item => item.install === "installed") ?? installation?.candidates[0];
  if (candidate) {
    const version = candidate.version?.trim();
    return [version, candidate.path].filter(Boolean).join(" ");
  }
  return discovered?.path ?? "";
}

function providerSubtitle({ installation, status, discovered }: ProviderGroup) {
  if (status) {
    if (status.install === "installed") {
      return [status.connection?.account_provider, status.version].filter(Boolean).join(" ");
    }
    if (status.install === "unchecked") return t("待检测");
    return "";
  }
  if (installation?.discovery_only) {
    return hasInstalledCandidate(installation) || discovered?.installed ? discoveredDetail({ installation, discovered }) : "";
  }
  if (installation) return t("正在检测");
  return discovered?.installed ? discovered?.path ?? "" : "";
}

function providerBadge({ status }: ProviderGroup): string | undefined {
  if (!status) return undefined;
  if (status.install === "incompatible") return t("版本异常");
  if (status.install === "installed") {
    if (status.account === "logged_out") return t("未登录");
    if (status.connectivity === "unavailable") return t("不可用");
    if (status.connectivity === "limited") return t("受限");
  }
  return undefined;
}

function readProviderView() {
  if (readView().page !== "providers") return { q: "", provider: undefined };
  const params = viewParams();
  return {
    q: params.get("q") ?? "",
    provider: params.get("provider") || undefined,
  };
}

function linkProviderView(q: string, provider?: string, replace = false) {
  const view = readView();
  if (view.page !== "providers") return;
  const params = new URLSearchParams({ page: "providers" });
  if (view.direct) params.set("direct", view.direct);
  if (q.trim()) params.set("q", q);
  if (provider) params.set("provider", provider);
  if (replace) window.history.replaceState(window.history.state, "", viewLink(params));
  else pushView(params);
}

function ProviderListSection({ label, items, onPick, headerAction }: {
  label: string;
  items: ProviderRow[];
  onPick: (id: string) => void;
  headerAction?: ReactNode;
}) {
  return <section className="ops-provider-group" aria-label={label}>
    <div className="ops-provider-group-head">
      <h3>{label}</h3>
      {headerAction}
    </div>
    {items.length > 0 && <ul className="ops-provider-list">
      {items.map(item => <li key={item.key}>
        {item.configurable ? <button type="button" className="ops-provider-row" data-provider-key={item.key}
          aria-label={[item.name, item.identifier, item.subtitle, item.badge].filter(Boolean).join(" ")} onClick={() => onPick(item.id)}>
          <ProviderIcon identity={item.key} fallback={item.icon} />
          <span className="ops-provider-copy">
            <strong className="ops-provider-name">{item.name}</strong>
            {item.identifier && <small className="ops-provider-sub">{item.identifier}</small>}
            {item.subtitle && <small className="ops-provider-sub">{item.subtitle}</small>}
          </span>
          {item.badge && <Badge tone="warning" size="sm">{item.badge}</Badge>}
          <Icon name="chevronRight" size={16} className="ops-provider-chevron" />
        </button> : <InlineProviderRow identity={item.key} name={item.name} detail={item.subtitle}
          identifier={item.identifier} website={item.website} fallback={item.icon} />}
      </li>)}
    </ul>}
  </section>;
}

export function Providers({ context, write }: ViewProps) {
  const statuses = useRead<ProviderStatus[]>(context, "/api/v1/providers");
  const installations = useRead<ProviderInstallations[]>(context, "/api/v1/providers/candidates");
  const discovered = useRead<DiscoveredAgent[]>(context, "/api/v1/providers/discovered");
  const [initialView] = useState(readProviderView);
  const [selected, setSelected] = useState<string | undefined>(initialView.provider);
  const [connectionDrafts, setConnectionDrafts] = useState(() => new Map<string, ConnectionDraft>());
  const [keyword, setKeyword] = useState(initialView.q);
  const [showMore, setShowMore] = useState(false);
  const indexRef = useRef<HTMLElement>(null);
  const detailRef = useRef<HTMLElement>(null);
  const previousSelected = useRef<string | undefined>(undefined);
  const lastPicked = useRef<string | undefined>(undefined);
  const listTop = useRef(0);
  const [drafts] = useState(() => new Map<string, ProviderBinary>());

  useEffect(() => {
    const onPop = () => {
      if (readView().page !== "providers") return;
      const next = readProviderView();
      setKeyword(next.q);
      setSelected(next.provider);
    };
    window.addEventListener("popstate", onPop);
    return () => window.removeEventListener("popstate", onPop);
  }, []);

  function updateConnection(provider: string, draft?: ConnectionDraft) {
    setConnectionDrafts(current => {
      const next = new Map(current);
      if (draft) next.set(provider, draft);
      else next.delete(provider);
      return next;
    });
  }

  function updateKeyword(next: string) {
    setKeyword(next);
    linkProviderView(next, selected, true);
  }

  function pick(providerId: string) {
    listTop.current = indexRef.current?.closest(".ws-global")?.scrollTop ?? 0;
    setSelected(providerId);
    linkProviderView(keyword, providerId);
  }

  function backToList() {
    setSelected(undefined);
    linkProviderView(keyword, undefined);
  }

  function reprobe() {
    void write.send("/api/v1/providers/reprobe", "POST", null, {
      target: t("本机服务商"), action: t("重新检测"), receipt: t("已重新检测本机服务商。"),
    });
  }

  const settled = (statuses.data !== undefined || !!statuses.error) &&
    (installations.data !== undefined || !!installations.error) &&
    (discovered.data !== undefined || !!discovered.error);
  const anyError = !!(statuses.error || installations.error || discovered.error);

  const groups = new Map<string, ProviderGroup>(
    installations.data?.map(installation => [installation.id, { installation }]),
  );
  for (const status of statuses.data ?? []) {
    const existing = groups.get(status.id);
    groups.set(status.id, { ...existing, status });
  }
  for (const agent of discovered.data ?? []) {
    const existing = groups.get(agent.id);
    groups.set(agent.id, { ...existing, discovered: agent });
  }

  const connected: ProviderRow[] = [];
  const found: ProviderRow[] = [];
  const uninstalledManaged: ProviderRow[] = [];
  const otherAgents: ProviderRow[] = [];

  for (const [providerId, group] of groups) {
    const name = group.status?.display_name || group.installation?.name || group.discovered?.name || providerId;
    const isManaged = !!group.status || (!!group.installation && !group.installation.discovery_only);
    const subtitle = !group.status && group.installation && !group.installation.discovery_only && !statuses.loading
      ? statuses.error ? t("检测状态未载入") : ""
      : providerSubtitle(group);
    const badge = providerBadge(group);
    const website = safeExternalURL(group.discovered?.website);
    const row: ProviderRow = {
      id: providerId,
      key: `agent:${providerId}`,
      name,
      subtitle,
      icon: isManaged ? undefined : "terminal",
      badge,
      website,
      configurable: isManaged,
      searchText: [
        name, providerId, group.status?.search_aliases?.join(" "), group.installation?.name, group.discovered?.name,
        group.discovered?.description, group.status?.transport, group.status?.connection?.account_provider, group.status?.version, subtitle, badge,
      ].filter(Boolean).join(" ").toLowerCase(),
      group,
    };
    if (group.status?.install === "installed") {
      connected.push(row);
    } else if (!group.status && (
      (group.installation?.discovery_only && (hasInstalledCandidate(group.installation) || group.discovered?.installed)) ||
      (!group.installation && group.discovered?.installed)
    )) {
      found.push(row);
    } else if (isManaged) {
      uninstalledManaged.push(row);
    } else {
      otherAgents.push(row);
    }
  }

  const allRows = [...connected, ...found, ...uninstalledManaged, ...otherAgents];
  const names = new Map<string, number>();
  for (const item of allRows) names.set(item.name, (names.get(item.name) ?? 0) + 1);
  for (const item of allRows) {
    const rawId = item.group.discovered?.id;
    if (!rawId || item.group.status || item.group.installation || !item.group.discovered?.name || (names.get(item.name) ?? 0) < 2) continue;
    item.identifier = rawId;
  }
  const picked = selected ? allRows.find(row => row.configurable && row.id === selected) : undefined;
  const activeKey = picked?.key;

  useLayoutEffect(() => {
    if (!settled) return;
    if (previousSelected.current === activeKey) return;
    previousSelected.current = activeKey;
    if (activeKey) {
      lastPicked.current = activeKey;
      detailRef.current?.focus({ preventScroll: true });
      const page = detailRef.current?.closest(".ws-global");
      if (page) page.scrollTop = 0;
      else detailRef.current?.scrollIntoView?.({ block: "start" });
      return;
    }
    setSelected(undefined);
    linkProviderView(keyword, undefined, true);
    const buttons = indexRef.current?.querySelectorAll<HTMLButtonElement>("button[data-provider-key]");
    const trigger = lastPicked.current && buttons
      ? Array.from(buttons).find(button => button.dataset.providerKey === lastPicked.current)
      : undefined;
    const target = trigger ?? indexRef.current;
    const page = indexRef.current?.closest(".ws-global");
    if (page) page.scrollTop = trigger ? listTop.current : 0;
    target?.focus({ preventScroll: true });
    if (trigger || !page) target?.scrollIntoView?.({ block: "nearest" });
  }, [activeKey, settled, keyword]);

  const trimmed = keyword.trim();
  const q = trimmed.toLowerCase();
  const match = (row: ProviderRow) => !q || row.searchText.includes(q);
  const connectedVisible = connected.filter(match);
  const foundVisible = found.filter(match);
  const uninstalledManagedVisible = uninstalledManaged.filter(match);
  const otherAgentsVisible = otherAgents.filter(match);
  const moreExpanded = !!trimmed || showMore;
  const moreItems = moreExpanded ? [...uninstalledManagedVisible, ...otherAgentsVisible] : uninstalledManagedVisible;
  const showMoreSection = uninstalledManagedVisible.length > 0 || otherAgentsVisible.length > 0;
  const visibleCount = connectedVisible.length + foundVisible.length + uninstalledManagedVisible.length + otherAgentsVisible.length;
  const warnings = ([
    [t("服务商状态"), statuses], [t("安装候选"), installations], [t("本机发现"), discovered],
  ] as const).map(([source, result]) => result.error && <AlertBanner key={source} size="sm" variant="danger"
    className="ops-provider-error" title={<span className="ops-provider-error-text">{t("{0}加载失败：{1}", source, result.error)}</span>}
    action={{ label: result.loading ? t("正在读取…") : t("重新读取{0}", source), onClick: result.retry, disabled: result.loading }} />);

  if (selected && !settled) {
    return <section className="ops-provider-detail" aria-label={t("服务商详情")} tabIndex={-1} ref={detailRef}>
      <Button type="button" variant="ghost" size="sm" className="ops-return" onClick={backToList}>
        <Icon name="back" size={16} /> {t("返回服务商")}
      </Button>
      <Data data={undefined} label={t("服务商")} skeleton="detail" />
    </section>;
  }

  if (picked) {
    const { installation, status, discovered: foundAgent } = picked.group;
    const target = installation?.id || status?.id || foundAgent?.id;
    const pending = pendingInspection(status);
    const saved = pending === "binary" && status && installation &&
      (status.path ?? "") === (installation.choice?.path ?? "") && (status.version ?? "") === (installation.choice?.version ?? "");
    const hasConnection = !!status?.capabilities?.connection_config;
    const selector = installation && !installation.discovery_only && (!status || status.capabilities?.binary_selection) &&
      <ProviderSelector group={installation} name={picked.name} write={write} drafts={drafts} unchecked={saved} primary={!hasConnection} />;
    const connection = hasConnection &&
      <ProviderConnection status={status} write={write} draft={connectionDrafts.get(status.id)} unchecked={pending === "model"}
        onChange={draft => updateConnection(status.id, draft)} />;
    const showFeedback = write.path?.endsWith("/configuration") ? !connection && target && write.path === configurationPath(target) :
      write.path?.endsWith("/selection") ? !selector && target && write.path === selectionPath(target) : true;
    return <section className="ops-provider-detail" aria-label={t("服务商详情")} tabIndex={-1} ref={detailRef}>
      <Button type="button" variant="ghost" size="sm" className="ops-return" onClick={backToList}>
        <Icon name="back" size={16} /> {t("返回服务商")}
      </Button>
      {warnings}
      {showFeedback && write.feedback}
      <ProviderDetail connection={connection} selector={selector} key={picked.key} row={picked}
        inlineReceipt={!!(saved && selector || pending === "model" && connection)} />
    </section>;
  }

  return <section className="ops-provider-index" aria-label={t("服务商列表")} tabIndex={-1} ref={indexRef}>
    <div className="ops-provider-toolbar">
      <Input className="ops-provider-search" size="sm" leadingIcon={<Icon name="search" size={14} />}
        type="search" clearable aria-label={t("搜索服务商")} placeholder={t("搜索服务商")} value={keyword}
        onValueChange={updateKeyword} onKeyDown={event => {
          if (event.key !== "Escape" || !keyword || event.nativeEvent.isComposing || event.nativeEvent.keyCode === 229) return;
          event.preventDefault();
          updateKeyword("");
        }} />
      <Button type="button" variant="secondary" size="sm" disabled={write.busy} onClick={reprobe}>{t("重新检测")}</Button>
    </div>
    {write.feedback}
    {settled && warnings}
    <Data data={settled ? allRows : undefined} label={t("服务商")} skeleton="rows"
      empty={!anyError ? <EmptyState announce={false} title={t("暂无服务商记录")}
        primaryAction={{ label: t("重新检测"), onClick: reprobe, loading: write.busy }} /> : undefined}>
      {visibleCount > 0 ? <>
        {connectedVisible.length > 0 && <ProviderListSection label={t("已安装")} items={connectedVisible} onPick={pick} />}
        {foundVisible.length > 0 && <ProviderListSection label={t("本机已发现")} items={foundVisible} onPick={pick} />}
        {showMoreSection && <ProviderListSection label={t("未安装")} items={moreItems} onPick={pick}
          headerAction={!trimmed && otherAgentsVisible.length > 0 &&
            <Button type="button" variant="ghost" size="sm" aria-expanded={showMore}
              onClick={() => setShowMore(current => !current)}>{showMore ? t("收起") : t("显示更多")}</Button>} />}
      </> : !anyError && <EmptyState compact announce={false} variant="no-results" title={t("没有匹配“{0}”的服务商。", trimmed)}
        primaryAction={{ label: t("清除筛选"), onClick: () => {
          updateKeyword("");
          indexRef.current?.querySelector("input")?.focus();
        } }} />}
    </Data>
  </section>;
}

function ProviderDetail({ connection, row, selector, inlineReceipt }: {
  selector: ReactNode;
  inlineReceipt: boolean;
  row: ProviderRow;
  connection: ReactNode;
}) {
  const { installation, status } = row.group;
  return <article className="ops-provider">
    <header className="ops-provider-head">
      <h3 className="ops-subject">
        <ProviderIcon identity={row.key} fallback={row.icon} />
        <span>{row.name}</span>
      </h3>
      {row.website && <ProviderWebsiteLink href={row.website} name={row.name} />}
    </header>
    {status && <ProviderSummary status={status} description={row.group.discovered?.description} inlineReceipt={inlineReceipt} />}
    {connection}
    {selector}
    {status && <ProviderReport status={status} candidates={installation?.discovery_only ? installation.candidates : undefined} />}
  </article>;
}


const reconcilable = (state: AgentRun["state"]) => state === "unknown" || state === "cancel_requested";
const runsPath = "/api/v1/me/agent-runs";

function readRunMember() {
  return readView().page === "runs" ? objectId(viewParams().get("member")) : undefined;
}

function linkRunMember(member?: string) {
  if (readView().page !== "runs") return;
  const params = new URLSearchParams({ page: "runs" });
  const safe = objectId(member);
  if (safe) params.set("member", safe);
  pushView(params);
}

export function Runs({ context, write }: ViewProps) {
  const initial = context.focusedRun;
  const [receipts, setReceipts] = useState(() => new Map<string, ReconcileResult>());
  const [cancellations, setCancellations] = useState(() => new Map<string, Attempt>());
  const [selected, setSelected] = useState<{ id: string; log?: SessionLog; focus?: PanelContext["focusedRun"] } | undefined>(
    initial?.id ? { id: initial.id, focus: initial } : undefined,
  );
  const filterControl = useRef<HTMLSelectElement>(null);
  const changingFilter = useRef(false);
  const [filter, setFilter] = useState(() => {
    if (initial) return { member: initial.member, options: new Map([[initial.member, initial.name || t("成员不可见")]]) };
    const linked = !context.scope?.channel_id ? readRunMember() : undefined;
    if (!linked) return undefined;
    const options = new Map(context.members.map(member => [member.id, member.name || t("成员不可见")] as const));
    if (!options.has(linked)) options.set(linked, t("成员不可见"));
    return { member: linked, options };
  });
  useEffect(() => {
    if (context.scope?.channel_id) return;
    const onPop = () => {
      if (readView().page !== "runs") return;
      const linked = readRunMember();
      setFilter(current => {
        if (current?.member === linked) return current;
        if (!linked) return undefined;
        const options = new Map(context.members.map(member => [member.id, member.name || t("成员不可见")] as const));
        if (!options.has(linked)) options.set(linked, t("成员不可见"));
        return { member: linked, options };
      });
      setSelected(undefined);
    };
    window.addEventListener("popstate", onPop);
    return () => window.removeEventListener("popstate", onPop);
  }, [context.members, context.scope?.channel_id]);
  useLayoutEffect(() => {
    if (!changingFilter.current) return;
    changingFilter.current = false;
    filterControl.current?.focus({ preventScroll: true });
  }, [filter]);
  const runs = usePage<SessionLog>(context, query(sessionLogsPath, { ...context.scope, member_id: filter?.member }));
  const detail = useRead<AgentRun>(context, selected ? runsPath + "/" + id(selected.id) : undefined, "onOpen");
  const wrongPage = runs.data?.items.some(item => !item.id || !item.member_id || (filter && item.member_id !== filter.member) ||
    (context.scope?.project_id && item.project_id !== context.scope.project_id) ||
    (context.scope?.channel_id && item.channel_id !== context.scope.channel_id));
  const page = wrongPage ? undefined : runs.data;
  const listed = selected?.log && (page?.items.find(item => item.id === selected.id || (item.first_run_id && item.first_run_id === selected.log?.first_run_id)) ?? selected.log);
  const run = detail.data;
  const settled = selected && receipts.get(selected.id);
  const cancellation = selected && cancellations.get(selected.id);
  const mismatch = run && (run.id !== selected?.id || (selected.focus && selected.focus.member !== run.member_id) ||
    (listed && (listed.project_id !== run.project_id || listed.channel_id !== run.channel_id ||
      listed.member_id !== run.member_id || listed.task_id !== run.task_id || listed.session_id !== run.session_id)));
  const options = new Map(context.members.map(member => [member.id, member.name || t("成员不可见")] as const));
  if (filter?.options) {
    for (const [id, name] of filter.options) {
      if (!options.has(id)) options.set(id, name);
    }
  }
  for (const run of page?.items ?? []) {
    options.set(run.member_id, run.member_name || options.get(run.member_id) || t("成员不可见"));
  }
  const nameCounts = new Map<string, number>();
  for (const name of options.values()) nameCounts.set(name, (nameCounts.get(name) ?? 0) + 1);
  const memberLabels = new Map<string, string>();
  const nameSequence = new Map<string, number>();
  for (const [id, name] of options) {
    const sequence = (nameSequence.get(name) ?? 0) + 1;
    nameSequence.set(name, sequence);
    memberLabels.set(id, (nameCounts.get(name) ?? 0) > 1 ? `${name} ${sequence}` : name);
  }
  const scope = context.scope?.channel_id ? t("当前频道") : t("跨频道");
  const empty = runs.before ? t("本页没有运行记录。") : filter ? t("{0} 暂无运行记录。", memberLabels.get(filter.member)) : t("没有运行记录。");
  return <RecordView toolbar={selected ? <h3>{t("运行列表")}</h3> : false} listLabel={t("运行列表")} detailLabel={t("运行详情")}
    selected={selected?.log?.first_run_id || selected?.id} onSelect={() => setSelected(undefined)}
    list={<>
      {!selected && <h3 className="sr-only">{t("运行列表")}</h3>}
      <label><span>{t("按成员筛选")}<small>{scope}</small></span>
        <Select ref={filterControl} aria-label={t("按成员筛选")} aria-description={scope} value={filter?.member ?? ""} onChange={event => {
          const member = event.target.value;
          changingFilter.current = true;
          if (!context.scope?.channel_id) linkRunMember(member);
          setFilter(member ? { member, options } : undefined);
          setSelected(undefined);
        }}>
          <option value="">{t("全部成员")}</option>
          {[...memberLabels].map(([key, name]) => <option key={key} value={key}>{name}</option>)}
        </Select>
      </label>
      <Data {...runs} label={t("运行列表")} data={page} error={wrongPage ? t("记录与当前筛选范围不符。") : runs.error}>
        {page && (page.items.length ? <SessionDirectory items={page.items} members={memberLabels} selected={listed?.id ?? selected?.id}
          onPick={item => setSelected({ id: item.id, log: item })} /> :
          runs.loading ? <p className="log-empty" role="status">{t("正在读取运行列表…")}</p> :
            <EmptyState compact variant="no-results" title={empty} />)}
      </Data>
      {wrongPage ? runs.firstControl : runs.controls}
    </>}>
    {listed && <SessionOverview key={listed.first_run_id} context={context} log={listed} selected={selected?.id} current={mismatch ? undefined : run}
      onSelect={item => setSelected({ id: item.id, log: listed })} />}
    {settled && (!run || mismatch) && <ReconcileReceipt receipt={settled} />}
    {cancellation && !settled && (!run || mismatch) && <CancelReceipt receipt={cancellation} identify />}
    <Data {...detail} label={t("运行详情")} error={detail.loading ? undefined : detail.error}>{mismatch ? <p role="alert">{t("无法核对所选运行。")}</p> : run &&
      <RunDetails key={run.id} context={context} run={run} focusedRun={selected?.focus}
        memberLabel={memberLabels.get(run.member_id)} write={write} settled={settled}
        cancellation={cancellation}
        onCancel={result => setCancellations(previous => new Map(previous).set(run.id, result))}
        onSettled={receipt => setReceipts(previous => new Map(previous).set(run.id, receipt))} />}</Data>
  </RecordView>;
}

function RunDetails({ run, context, write, memberLabel, focusedRun, settled, onSettled, cancellation, onCancel }: {
  cancellation?: Attempt; onCancel: (result: Attempt) => void;
  settled?: ReconcileResult; onSettled: (result: ReconcileResult) => void;
  run: AgentRun; context: PanelContext; write: Write; memberLabel?: string; focusedRun?: PanelContext["focusedRun"];
}) {
  const timeline = useRef<HTMLHeadingElement>(null);
  const review = useRef<HTMLElement>(null);
  const usage = useRef<HTMLHeadingElement>(null);
  const target = focusedRun?.id === run.id && focusedRun.member === run.member_id ? focusedRun.target : undefined;
  useLayoutEffect(() => {
    if (!target) return;
    const heading = target === "usage" ? usage.current : target === "reconcile" ? review.current ?? timeline.current : timeline.current;
    heading?.focus({ preventScroll: true });
    heading?.scrollIntoView?.({ block: "center" });
  }, [target]);
  const entry = useRef<HTMLButtonElement>(null);
  const [requested, setRequested] = useState<boolean>();
  const direct = requested === undefined && target === "timeline";
  const hasSteps = run.receipt?.tools?.length || run.active_tools?.length || run.receipt?.phases?.length || run.active_phases?.length;
  const trace = useRead<RunTrace>(context, run.channel_id && (requested || direct || !hasSteps) ? runsPath + "/" + id(run.id) + "/trace" : undefined, true);
  const measurement = measuredRun(run, trace.data);
  const timed = useMemo(() => direct && runTrace(run, measurement).rows.some(row => row.kind !== "result" && row.at !== undefined),
    [direct, run, measurement]);
  const tracing = requested ?? timed;
  const files = useRunFiles(context, run);
  const verified = !run.channel_id || !!measurement;
  const loadingTrace = tracing && !verified && !trace.error && !trace.data;
  const related = !!measurement && hasRelations(trace.data);
  const local = !!hasSteps || !!measurement?.usage_calls?.length;
  const execution = run.attempt ?? run;
  const needsAction = reconcilable(run.state) || run.state === "running" || run.state === "starting";
  const inconsistent = !matchesExecution(run) || (reconcilable(run.state) && run.state !== execution.state);
  const accepted = cancellation?.id === execution.id && cancellation.project_id === run.project_id ? cancellation : undefined;
  return <>
    <RunSummary run={run} memberLabel={memberLabel} previous={needsAction && !!accepted && accepted.state !== run.state}>
      {(local || related || tracing) && <Button type="button" variant="ghost" size="sm" className="trace-open" ref={entry}
        aria-haspopup="dialog" aria-expanded={tracing} aria-busy={loadingTrace || undefined} onClick={() => setRequested(!tracing)}>
        <Icon name="runs" size={16} />{tracing ? t("收起追踪") : t("查看追踪")}
      </Button>}
    </RunSummary>
    {settled ? <ReconcileReceipt receipt={settled} /> : needsAction && inconsistent ?
      <span role="alert" ref={target === "reconcile" ? review : undefined} tabIndex={-1}>{t("无法核对本轮执行，请重新读取运行详情。")}</span> :
      <>
        {(needsAction || write.path?.endsWith("/cancel")) &&
          <RunCancel key={execution.id} run={run} write={write} memberLabel={memberLabel} feedbackSlot={context.feedbackSlot}
            receipt={accepted} onCancel={onCancel} />}
        {reconcilable(run.state) && <ReconcileControls key={execution.id} onSettled={onSettled}
          attempt={run.attempt ? { ...run.attempt, process: run.process } : run} write={write}
          focusRef={target === "reconcile" ? review : undefined} label={target === "reconcile" ? t("核对原运行") : undefined} />}
      </>}
    {!tracing && (measurement || (!!hasSteps && !trace.error && !trace.data)) &&
      <RunMessageLinks key={context.revision} run={run} context={context} measurement={measurement} />}
    {!tracing && run.project_id && run.channel_id &&
      <ArtifactLink target={{ project_id: run.project_id, channel_id: run.channel_id, run_id: run.id }}>{t("本轮产物")}</ArtifactLink>}
    {!tracing && <RunFiles run={run} files={files} />}
    {tracing && (verified ?
      <OpenTrace trigger={direct ? timeline : entry} run={run} graph={trace.data} context={context} files={files} initialRunID={local ? run.id : ""}
        memberLabel={memberLabel} onClose={() => setRequested(false)} /> :
      (trace.error || trace.data) ? <AlertBanner size="sm" variant="danger" title={t("本轮追踪不可用，无法核对来源或查看权限。")} /> : null)}
    <TechnicalFacts rows={[
      [t("运行 ID"), run.id], [t("成员 ID"), run.member_id], [t("项目 ID"), run.project_id], [t("频道 ID"), run.channel_id],
      [t("会话 ID"), run.session_id], [t("任务 ID"), run.task_id], [t("任务执行 ID"), run.attempt?.id],
    ]} />
    <RunTimeline run={run} context={context} heading={timeline} />
    <RunUsage run={run} heading={usage} />
  </>;
}

function attemptName(context: PanelContext, attempt: UnknownAttempt) {
  const known = context.attemptSubject?.(attempt);
  const project = known?.project || t("项目 {0}", attempt.project_id);
  const work = known?.task || (attempt.task_id ? t("任务 {0}", attempt.task_id) : undefined);
  const actor = known?.actor || (attempt.actor_id ? t("成员 {0}", attempt.actor_id) : undefined);
  return [project, work, actor].filter(Boolean).join(" ");
}

export function ReconcileReceipt({ receipt, message }: { receipt: ReconcileResult; message?: string }) {
  return <div className="reconcile-receipt">
    <p role="status">{message ?? t("执行 {0} {1}", receipt.attempt.id, runStates[receipt.attempt.state])}</p>
    <TechnicalFacts label={t("查看对账审计标识")} rows={[[t("执行 ID"), receipt.attempt.id], [t("审计 ID"), receipt.audit_id]]} />
  </div>;
}

export function Reconcile({ context, write }: ViewProps) {
  const attempts = usePage<UnknownAttempt>(context, scopedQuery("/api/v1/me/unknown-attempts", context.scope));
  const [active, setActive] = useState("");
  const [settled, setSettled] = useState<ReconcileResult[]>([]);
  const waiting = attempts.data?.items.filter(item => !settled.some(result => result.attempt.id === item.id));
  return <>
    {settled.map(receipt => <ReconcileReceipt key={receipt.attempt.id} receipt={receipt} />)}
    {active && !waiting?.some(attempt => attempt.id === active) && write.feedback}
    <Data {...attempts} label={t("待核对执行")}>
      {waiting?.length ? waiting.map(attempt => <article key={attempt.id} className="ops-reconcile">
        <header>
          <h3>{attemptName(context, attempt)}</h3>
          <Badge data-state={attempt.state} data-tone={statusTone(attempt.state)}>{runStates[attempt.state]}</Badge>
        </header>
        <div className="attempt-meta">
          <span>{t("执行")} {waiting.some(item => item.id !== attempt.id && item.id.slice(0, 8) === attempt.id.slice(0, 8)) ?
            attempt.id : attempt.id.slice(0, 8)}</span>
          {attempt.updated_at && <span>{t("更新于")} {timestamp(attempt.updated_at)}</span>}
        </div>
        <ReconcileControls attempt={attempt} write={write} onStart={() => setActive(attempt.id)}
          onSettled={result => { setActive(""); setSettled(items => [result, ...items]); }} />
        {active === attempt.id && write.feedback}
        <TechnicalFacts label={t("查看执行标识")} rows={[
          [t("执行 ID"), attempt.id], [t("项目 ID"), attempt.project_id], [t("频道 ID"), attempt.channel_id], [t("任务 ID"), attempt.task_id],
          [t("成员 ID"), attempt.actor_id],
        ]} />
      </article>) : !attempts.error && !attempts.loading && <EmptyState compact announce={!settled.length}
        variant="no-results" title={attempts.before ? t("本页没有待对账的执行。") : t("没有待对账的执行。")} />}
      {attempts.controls}
    </Data>
  </>;
}

function ProcessStart({ value }: { value: string }) {
  const [raw, setRaw] = useState(false);
  return <Button type="button" variant="link" className="process-start" aria-expanded={raw}
    onClick={() => setRaw(!raw)}>
    {raw ? value : timestamp(value, value)}
  </Button>;
}

type ReviewEvidence = { process: ProcessIdentity; review: NativeReconcileReview; version: number };

function processKey(process: ProcessIdentity) {
  return JSON.stringify([process.pid, process.pgid, process.started_at, process.boot_id]);
}

export function ReconcileControls({ attempt, write, label, onStart, onSettled, focusRef }: {
  focusRef?: React.RefObject<HTMLElement | null>;
  attempt: Pick<UnknownAttempt, "id" | "project_id" | "process" | "state">;
  write: Write;
  label?: string;
  onStart?: () => void;
  onSettled: (result: ReconcileResult) => void;
}) {
  const [evidence, setEvidence] = useState<ReviewEvidence>();
  const current = evidence && attempt.process && processKey(evidence.process) === processKey(attempt.process) ? evidence : undefined;
  const path = projectPath(attempt) + "/attempts/" + id(attempt.id) + "/reconcile";
  const inline = !!label && !focusRef;
  useLayoutEffect(() => {
    if (evidence && !current) setEvidence(undefined);
  }, [evidence, current]);

  async function reconcile(body: ReconcileInput) {
    if (write.busy) return;
    onStart?.();
    const result = await write.send<ReconcileResult>(path, "POST", body,
      receipt => {
        checkReconcileReceipt(path, body, receipt);
        return "";
      }, error => {
        const { status, problem } = failure(error);
        if (status === 428) {
          const review = problem?.native_review;
          setEvidence(previous => review?.revision ? { process: body.process, review, version: (previous?.version ?? 0) + 1 } : undefined);
        }
        if (status === 412 || error instanceof ReconcileMismatch) setEvidence(undefined);
      });
    if (result) { setEvidence(undefined); onSettled(result); }
  }

  if (!reconcilable(attempt.state)) return null;
  if (!attempt.process || attempt.process.pid <= 1 || attempt.process.pid !== attempt.process.pgid || !attempt.process.started_at || !attempt.process.boot_id) {
    return <span ref={focusRef} tabIndex={focusRef ? -1 : undefined}>{label && label + t("。")}{t("缺少可核验的进程身份，已有执行锁会保留。")}</span>;
  }

  const caption = inline ? <span className="reconcile-caption">{label}<small>{t("核对不会重发原消息")}</small></span> :
    label ?? <span className="reconcile-caption">
      <span>{attempt.state === "cancel_requested" ? t("核对取消请求") : t("核对未知结果")}</span>
      <small className="reconcile-preview">{attempt.state === "cancel_requested" ?
        t("先核验进程，确认停止前保留执行锁") : t("先核验进程，可能直接结算并释放执行锁")}</small>
    </span>;
  return <Disclosure variant="plain" className="ops-reconcile-controls" open={!!focusRef}
    summaryProps={{ ref: focusRef }} label={caption}><section>
    <p className="reconcile-impact">{t("进程已停止且无需复核变更时，一级核验通过将结算本次运行并释放执行锁。有原生执行变更时需再确认。")}{!inline && t("原消息不会重发。")}</p>
    {attempt.state === "cancel_requested" && <p>{t("服务端确认进程已停止前会保留执行锁。")}</p>}
    <Disclosure label={t("进程诊断")}><Facts rows={[
      [t("进程号 PID"), attempt.process.pid], [t("进程组号 PGID"), attempt.process.pgid],
      [t("进程启动时间"), <ProcessStart value={attempt.process.started_at} />], [t("启动标识 Boot ID"), <code>{attempt.process.boot_id}</code>],
    ]} /></Disclosure>
    {current ? <Form key={current.version} onSubmit={data => {
      if (!data.has("native-review")) return;
      return reconcile({ process: current.process, mode: "secondary_write_hash_confirmed", native_revision: current.review.revision });
    }}>
      <p>{t("对账尚未完成。请先复核原生执行变更，确认后将释放本次执行锁。")}</p>
      <h4>{t("原生执行变更 {0} 项", current.review.count)}</h4>
      <ul>{current.review.paths.map((path, index) => <li key={index}>{path}</li>)}</ul>
      {current.review.count > current.review.paths.length && <p>{t("此处显示前 {0} 项。请在本次执行的工作目录中核对完整变更。", current.review.paths.length)}</p>}
      <Check name="native-review" label={t("已复核原生执行变更，允许释放执行锁")} required />
      <div className="button-row">
        <Button type="button" variant="secondary" aria-description={t("返回后需重新核验进程")}
          disabled={write.busy} onClick={() => setEvidence(undefined)}>{t("返回一级对账")}</Button>
        <Submit label={t("确认二级对账")} busy={write.busy} primary />
      </div>
    </Form> : <Form onSubmit={() => reconcile({ process: attempt.process, mode: "one_click_no_write_ops" })}>
      <Submit label={t("一级对账 核验进程")} busy={write.busy} primary />
    </Form>}
  </section></Disclosure>;
}
