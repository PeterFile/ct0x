import { useLayoutEffect, useRef, useState, type ReactNode } from "react";
import type { DiscoveredAgent, ProviderBinary, ProviderInstallations, ProviderStatus } from "../../api/types";
import { accountSpec } from "../../api/accounts";
import { Icon, type IconName } from "../../Icon";
import { t } from "../../i18n/ops";
import { AlertBanner } from "../../ui/Alert";
import { Badge } from "../../ui/Badge";
import { Button } from "../../ui/Button";
import { Data } from "../../ui/ReadState";
import { EmptyState } from "../../ui/EmptyState";
import { Input } from "../../ui/Input";
import { usePendingSetting } from "../accounts/usePendingSetting";
import type { ModelView } from "../accounts/modelView";
import { configurationPath, ProviderConnection, type ConnectionDraft } from "./ProviderConnection";
import { InlineProviderRow, ProviderWebsiteLink } from "./ProviderDiscovery";
import { ProviderIcon } from "./ProviderIcon";
import { pendingInspection, ProviderSummary } from "./ProviderReport";
import { ProviderSelector, selectionPath } from "./ProviderSelector";
import { useRead, type PanelContext, type Write } from "./shared";

type ProviderGroup = { installation?: ProviderInstallations; status?: ProviderStatus; discovered?: DiscoveredAgent };
type ProviderRow = {
  id: string;
  key: string;
  name: string;
  subtitle: string;
  icon?: IconName;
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

function providerSubtitle({ installation, status }: ProviderGroup) {
  if (status?.install === "installed") return status.connection?.account_provider ?? "";
  if (status?.install === "unchecked") return t("待检测");
  if (!status && installation && !installation.discovery_only) return t("正在检测");
  return "";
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
          aria-label={[item.name, item.subtitle, item.badge].filter(Boolean).join(" ")} onClick={() => onPick(item.id)}>
          <ProviderIcon identity={item.key} fallback={item.icon} />
          <span className="ops-provider-copy">
            <strong className="ops-provider-name">{item.name}</strong>
            {item.subtitle && <small className="ops-provider-sub">{item.subtitle}</small>}
          </span>
          {item.badge && <Badge tone="warning" size="sm">{item.badge}</Badge>}
          <Icon name="chevronRight" size={16} className="ops-provider-chevron" />
        </button> : <InlineProviderRow identity={item.key} name={item.name} detail={item.subtitle}
          website={item.website} fallback={item.icon} />}
      </li>)}
    </ul>}
  </section>;
}

type ServiceView = Extract<ModelView, { kind: "service" }>;

export function ProviderCatalog({ context, write, statuses, view, navigate, onAdd }: {
  context: PanelContext; write: Write; statuses: ReturnType<typeof useRead<ProviderStatus[]>>;
  view: ServiceView; navigate: (next: ServiceView, replace?: boolean) => void;
  onAdd: (provider: string) => void;
}) {
  const { q: keyword, provider: selected } = view;
  const pendingSetting = usePendingSetting(item => !!selected && item.method === "POST" &&
    (item.path === configurationPath(selected) || item.path === selectionPath(selected)));
  const installations = useRead<ProviderInstallations[]>(context, "/api/v1/providers/candidates");
  const discovered = useRead<DiscoveredAgent[]>(context, "/api/v1/providers/discovered");
  const [connectionDrafts, setConnectionDrafts] = useState(() => new Map<string, ConnectionDraft>());
  const [showMore, setShowMore] = useState(false);
  const indexRef = useRef<HTMLElement>(null);
  const detailRef = useRef<HTMLElement>(null);
  const previousSelected = useRef<string | undefined>(undefined);
  const lastPicked = useRef<string | undefined>(undefined);
  const listTop = useRef(0);
  const [drafts] = useState(() => new Map<string, ProviderBinary>());

  function updateConnection(provider: string, draft?: ConnectionDraft) {
    setConnectionDrafts(current => {
      const next = new Map(current);
      if (draft) next.set(provider, draft);
      else next.delete(provider);
      return next;
    });
  }

  function updateKeyword(next: string) {
    navigate({ ...view, q: next }, true);
  }

  function pick(providerId: string) {
    listTop.current = indexRef.current?.closest(".ui-dialog-body")?.scrollTop ?? 0;
    navigate({ ...view, provider: providerId });
  }

  function backToList() {
    navigate({ ...view, provider: undefined });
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
        group.discovered?.description, group.status?.connection?.account_provider, subtitle, badge,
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
  const picked = selected ? allRows.find(row => row.configurable && row.id === selected) : undefined;
  const activeKey = picked?.key;

  useLayoutEffect(() => {
    if (!settled) return;
    if (previousSelected.current === activeKey) return;
    previousSelected.current = activeKey;
    if (activeKey) {
      lastPicked.current = activeKey;
      detailRef.current?.focus({ preventScroll: true });
      const page = detailRef.current?.closest(".ui-dialog-body");
      if (page) page.scrollTop = 0;
      else detailRef.current?.scrollIntoView?.({ block: "start" });
      return;
    }
    if (selected) navigate({ ...view, provider: undefined }, true);
    const buttons = indexRef.current?.querySelectorAll<HTMLButtonElement>("button[data-provider-key]");
    const trigger = lastPicked.current && buttons
      ? Array.from(buttons).find(button => button.dataset.providerKey === lastPicked.current)
      : undefined;
    const target = trigger ?? indexRef.current;
    const page = indexRef.current?.closest(".ui-dialog-body");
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
      {pendingSetting && <p role="status">{t("正在确认是否保存。可在收件箱查看原操作。")}</p>}
      {status?.install === "installed" && accountSpec(status) && <Button type="button" variant="secondary" size="sm" disabled={write.busy}
        onClick={() => onAdd(status.id)}>{t("添加账号")}</Button>}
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
    {selected && settled && !picked && !anyError && <p role="status">{t("此服务已不可用，请选择其他服务。")}</p>}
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
  const { status } = row.group;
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
  </article>;
}
