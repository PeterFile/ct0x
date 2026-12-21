import { lazy, Suspense, useLayoutEffect, useRef, useState, type ReactNode } from "react";
import { createPortal } from "react-dom";
import { runTrace } from "../trace/trace";
import { PiModelSelect, piModelRef } from "../PiModelSelect";
import { Avatar } from "../../Avatar";
import { Icon, type IconName } from "../../Icon";
import { formatDateTime, type StatusTone } from "../../ui/format";
import type {
  AgentRun, Attempt, DiscoveredAgent, NativeReconcileReview, ProcessIdentity, ProviderDirectoryEntry,
  ProviderInstallations, ProviderStatus, ReconcileInput, ReconcileResult, RunActivity, UnknownAttempt, Usage,
} from "../../api/types";
import {
  badgeTone, Check, Data, Facts, failure, Field, Form, id, PickList, projectPath, query, RecordView, scopedQuery,
  Submit, TechnicalFacts, timestamp, usePage, useRead, value, type PanelContext, type Write,
} from "./shared";
import { runStates } from "./tasks";
import { ProviderIcon } from "./ProviderIcon";
import { RunMessageLinks } from "./RunMessageLinks";
import { RunFiles, useRunFiles } from "../changes/RunFiles";
import { hasRelations, measuredRun, type RunTrace } from "../trace/models";
import { publicTool } from "../../api/liveActivity";
import { ApiError } from "../../api/client";

type ViewProps = { context: PanelContext; write: Write };

const install = { unchecked: "待检测", missing: "未找到", installed: "已安装", incompatible: "不兼容" };
const account = { unknown: "未知", logged_in: "已登录", logged_out: "未登录", not_required: "无需登录" };
const connectivity = { unchecked: "未检测", available: "可用", unavailable: "不可用", limited: "受限" };
const modelOutcomes = {
  model_response: "模型已响应", model_network_failure: "模型网络异常", model_rate_limited: "模型请求被限流",
  model_quota_exhausted: "账号额度已用尽", model_credits_exhausted: "账号可用积分不足",
  model_key_spend_limited: "密钥已达到消费上限", model_project_spend_limited: "服务商项目已达到消费上限",
  model_organization_spend_limited: "服务商组织已达到消费上限", model_gateway_spend_limited: "服务商网关已达到消费上限",
};
const capabilities = [
  ["resume", "继续会话"], ["append_input", "追加输入"], ["mcp", "MCP"],
  ["compact", "压缩"], ["usage", "用量"], ["sandbox", "沙箱"],
] as const;

const directoryKinds = { vendor: "模型厂商", relay: "聚合中转", local: "本地模型" } as const;
const directoryIcons: Record<ProviderDirectoryEntry["kind"], IconName> = {
  vendor: "cpu",
  relay: "globe",
  local: "providers",
};
const providerCategories = [
  ["all", "全部"],
  ["vendor", "模型厂商"],
  ["relay", "聚合中转"],
  ["local", "本地模型"],
  ["agent", "Agent"],
] as const;

type ProviderCategory = (typeof providerCategories)[number][0];
type ProviderGroup = { installation?: ProviderInstallations; status?: ProviderStatus; discovered?: DiscoveredAgent };
type ProviderBadge = { label: string; tone: StatusTone };
type ProviderRow = {
  key: string;
  name: string;
  subtitle: string;
  icon: IconName;
  badge?: ProviderBadge;
  searchText: string;
  category: Exclude<ProviderCategory, "all">;
  group?: ProviderGroup;
  directory?: ProviderDirectoryEntry;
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

function ExternalLink({ href }: { href: string }) {
  return <a className="ops-external-link" href={href} target="_blank" rel="noreferrer noopener">
    <span>{href}</span><Icon name="external" size={13} />
  </a>;
}

function hasInstalledCandidate(installation?: ProviderInstallations) {
  return !!installation?.candidates.some(candidate => candidate.install === "installed");
}

function providerSubtitle({ installation, status, discovered }: ProviderGroup) {
  if (status) {
    if (status.install === "installed") {
      if (status.pi_account_provider) return `${status.pi_account_provider} · ${account[status.account]}`;
      if (status.version) return `${account[status.account]} · ${status.version.replace(/^v/, "")}`;
      return account[status.account];
    }
    if (status.install === "missing") return "尚未安装";
    if (status.install === "incompatible") return "版本不兼容";
    return install[status.install];
  }
  if (installation?.discovery_only) {
    return hasInstalledCandidate(installation) || discovered?.installed ? "本机已发现，暂未对接运行" : "尚未安装";
  }
  if (installation) return "正在检测";
  return discovered?.installed ? "本机已发现，暂未对接运行" : "尚未安装";
}

function providerBadge({ status }: ProviderGroup): ProviderBadge | undefined {
  if (status) {
    if (status.install === "installed") {
      if (status.connectivity === "available") return { label: "可用", tone: "success" };
      if (status.account === "logged_out") return { label: "未登录", tone: "warning" };
      if (status.connectivity === "limited") return { label: "受限", tone: "warning" };
      if (status.connectivity === "unavailable") return { label: "不可用", tone: "danger" };
      if (status.account === "logged_in") return { label: "已登录", tone: "success" };
      return undefined;
    }
    if (status.install === "incompatible") return { label: "不兼容", tone: "danger" };
    return undefined;
  }
  return undefined;
}

function ProviderListSection({ label, items, onPick, headerExtra, hint, empty }: {
  label: string;
  items: ProviderRow[];
  onPick: (key: string) => void;
  headerExtra?: ReactNode;
  hint?: string;
  empty?: ReactNode;
}) {
  return <section className="ops-provider-group" aria-label={label}>
    <div className="ops-provider-group-head">
      <h3>{label} <small>{items.length}</small></h3>
      {headerExtra}
    </div>
    {hint && <p className="muted ops-provider-hint">{hint}</p>}
    {items.length > 0 ? <ul className="ops-provider-list">
      {items.map(item => <li key={item.key}>
        <button type="button" className="ops-provider-row" data-provider-key={item.key} onClick={() => onPick(item.key)}>
          <ProviderIcon identity={item.key} fallback={item.icon} />
          <span className="ops-provider-copy">
            <strong className="ops-provider-name">{item.name}</strong>
            {!hint && item.subtitle && <small className="ops-provider-sub">{item.subtitle}</small>}
          </span>
          {item.badge && <span className="ui-badge" data-tone={item.badge.tone}>{item.badge.label}</span>}
          <Icon name="back" size={16} className="ops-provider-chevron" />
        </button>
      </li>)}
    </ul> : empty}
  </section>;
}

export function Providers({ context, write }: ViewProps) {
  const statuses = useRead<ProviderStatus[]>(context, "/api/v1/providers");
  const installations = useRead<ProviderInstallations[]>(context, "/api/v1/providers/candidates");
  const discovered = useRead<DiscoveredAgent[]>(context, "/api/v1/providers/discovered");
  const directory = useRead<ProviderDirectoryEntry[] | null>(context, "/api/v1/providers/directory");
  const [selected, setSelected] = useState<string>();
  const [keyword, setKeyword] = useState("");
  const [category, setCategory] = useState<ProviderCategory>("all");
  const indexRef = useRef<HTMLElement>(null);
  const detailRef = useRef<HTMLElement>(null);
  const previousSelected = useRef<string | undefined>(undefined);
  const lastPicked = useRef<string | undefined>(undefined);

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
    const name = group.installation?.name || group.status?.name || group.discovered?.name || providerId;
    const isManaged = !!group.status || (!!group.installation && !group.installation.discovery_only);
    const subtitle = providerSubtitle(group);
    const badge = providerBadge(group);
    const row: ProviderRow = {
      key: `agent:${providerId}`,
      name,
      subtitle: subtitle.split(" · ").filter(part => part !== badge?.label).join(" · "),
      icon: isManaged ? "providers" : "terminal",
      badge,
      searchText: [name, providerId, group.discovered?.description, group.status?.pi_account_provider, subtitle]
        .filter(Boolean).join(" ").toLowerCase(),
      category: "agent",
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

  const aliases = new Map([["openai", "ChatGPT"], ["anthropic", "Claude"]]);
  const directoryRows: ProviderRow[] = (directory.data ?? []).map(entry => {
    const kindLabel = directoryKinds[entry.kind];
    return {
      key: `directory:${entry.id}`,
      name: entry.name,
      subtitle: entry.no_key ? `${kindLabel} · 无需 API 密钥` : kindLabel,
      icon: directoryIcons[entry.kind],
      searchText: [entry.name, entry.id, aliases.get(entry.id), entry.note, kindLabel].filter(Boolean).join(" ").toLowerCase(),
      category: entry.kind,
      directory: entry,
    };
  });

  const moreAll = [...uninstalledManaged, ...directoryRows, ...otherAgents];
  const allRows = [...connected, ...found, ...moreAll];
  const picked = selected ? allRows.find(row => row.key === selected) : undefined;
  const activeKey = picked?.key;

  useLayoutEffect(() => {
    if (previousSelected.current === activeKey) return;
    previousSelected.current = activeKey;
    if (activeKey) {
      lastPicked.current = activeKey;
      detailRef.current?.focus({ preventScroll: true });
      detailRef.current?.scrollIntoView?.({ block: "start" });
      return;
    }
    const buttons = indexRef.current?.querySelectorAll<HTMLButtonElement>("button[data-provider-key]");
    const trigger = lastPicked.current && buttons
      ? Array.from(buttons).find(button => button.dataset.providerKey === lastPicked.current)
      : undefined;
    const target = trigger ?? indexRef.current;
    target?.focus({ preventScroll: true });
    target?.scrollIntoView?.({ block: "nearest" });
  }, [activeKey]);

  const trimmed = keyword.trim();
  const q = trimmed.toLowerCase();
  const match = (row: ProviderRow) => !q || row.searchText.includes(q);
  const connectedVisible = connected.filter(match);
  const foundVisible = found.filter(match);
  const moreMatched = moreAll.filter(match);
  const moreVisible = category === "all" ? moreMatched : moreMatched.filter(row => row.category === category);

  const populatedCategories = providerCategories.filter(([value]) =>
    value === "all" || moreAll.some(row => row.category === value),
  );
  const showTabs = populatedCategories.length > 2;
  const anyLoaded = statuses.data !== undefined || installations.data !== undefined ||
    discovered.data !== undefined || directory.data !== undefined;
  const primaryError = installations.error ?? statuses.error;
  const auxError = discovered.error && directory.error
    ? "本机发现与内置目录加载失败，以下仅显示既有检测结果。"
    : discovered.error
      ? `本机发现加载失败：${discovered.error}`
      : directory.error
        ? `内置目录加载失败：${directory.error}`
        : undefined;
  const visibleCount = connectedVisible.length + foundVisible.length + moreVisible.length;

  if (picked) {
    return <section className="ops-provider-detail" aria-label="服务商详情" tabIndex={-1} ref={detailRef}>
      <button type="button" className="ops-return" onClick={() => setSelected(undefined)}>
        <Icon name="back" size={16} /> 返回服务商列表
      </button>
      {picked.directory
        ? <DirectoryDetail key={picked.key} entry={picked.directory} />
        : picked.group && <ProviderDetail key={picked.key} {...picked.group} write={write} />}
    </section>;
  }

  const hasVisibleRows = connectedVisible.length > 0 || foundVisible.length > 0 || moreMatched.length > 0;
  return <section className="ops-provider-index" aria-label="服务商列表" tabIndex={-1} ref={indexRef}>
    <div className="ops-provider-toolbar">
      <div className="ops-provider-search">
        <Icon name="search" size={16} />
        <input type="search" aria-label="查找服务商" placeholder="搜索服务商或 Agent" value={keyword}
          onChange={event => setKeyword(event.currentTarget.value)} />
      </div>
      <button type="button" className="button-secondary" disabled={write.busy} onClick={() =>
        void write.send("/api/v1/providers/reprobe", "POST", null, "已重新检测本机服务商。")}>重新检测</button>
    </div>
    {anyLoaded && (trimmed || category !== "all") && <p role="status" className="ops-provider-results muted">
      显示 {visibleCount} 项，共 {allRows.length} 项
      <button type="button" className="button-link" onClick={() => {
        setKeyword("");
        setCategory("all");
        indexRef.current?.querySelector("input")?.focus();
      }}>清除筛选</button>
    </p>}
    {auxError && <p className="ui-callout" data-tone="warning" role="alert">{auxError}</p>}
    <Data data={anyLoaded ? allRows : undefined} error={primaryError}>
      {allRows.length === 0 ? <p>没有服务商检测记录。</p> : hasVisibleRows ? <>
        {connectedVisible.length > 0 && <ProviderListSection label="已接入" items={connectedVisible} onPick={setSelected} />}
        {foundVisible.length > 0 && <ProviderListSection label="本机已发现" hint="这些 Agent 已安装在本机，暂未接入工作区运行。" items={foundVisible} onPick={setSelected} />}
        {moreMatched.length > 0 && <ProviderListSection label="更多服务商" items={moreVisible} onPick={setSelected}
          headerExtra={showTabs && <div className="ops-provider-tabs" role="group" aria-label="服务商分类">
            {populatedCategories.map(([value, label]) => {
              const count = value === "all" ? moreMatched.length : moreMatched.filter(row => row.category === value).length;
              return <button key={value} type="button" aria-pressed={category === value} onClick={() => setCategory(value)}>
                <span>{label}</span><small>{count}</small>
              </button>;
            })}
          </div>}
          empty={<p className="muted ops-provider-empty-filter">
            当前分类下没有匹配的服务商。
            <button type="button" className="button-link" onClick={() => setCategory("all")}>查看全部</button>
          </p>} />}
      </> : <p className="ops-empty"><Icon name="search" size={28} />没有匹配“{trimmed}”的服务商。</p>}
    </Data>
  </section>;
}

function DirectoryDetail({ entry }: { entry: ProviderDirectoryEntry }) {
  const website = safeExternalURL(entry.website);
  const keysURL = safeExternalURL(entry.keys_url);
  return <article className="ops-provider">
    <h3 className="ops-subject">
      <ProviderIcon identity={`directory:${entry.id}`} fallback={directoryIcons[entry.kind]} />
      {entry.name}
    </h3>
    {entry.note && <p className="muted">{entry.note}</p>}
    <div className="ops-provider-status">
      <Facts rows={[
        ["类别", <span className="ui-badge">{directoryKinds[entry.kind]}</span>],
        ["接入状态", <span className="ui-badge">目录展示</span>],
        ["认证方式", <span className="ui-badge">{entry.no_key ? "无需 API 密钥" : "需要 API 密钥"}</span>],
      ]} />
    </div>
    <p className="ui-callout">该条目来自内置只读服务商目录，仅用于发现与展示，不保存密钥，也不代表服务已连通或可执行成员任务。</p>
    <Facts rows={[
      ["标识", <code>{entry.id}</code>],
      ["官方网站", website && <ExternalLink href={website} />],
      ["获取密钥", keysURL && <ExternalLink href={keysURL} />],
    ]} />
  </article>;
}

function ProviderDetail({ installation, status, discovered, write }: {
  installation?: ProviderInstallations; status?: ProviderStatus; discovered?: DiscoveredAgent; write: Write;
}) {
  const name = installation?.name || status?.name || discovered?.name || installation?.id || status?.id || discovered?.id;
  const website = safeExternalURL(discovered?.website);
  const isManaged = !!status || (!!installation && !installation.discovery_only);
  if (!status && !installation && discovered) {
    return <article className="ops-provider">
      <h3 className="ops-subject">
        <ProviderIcon identity={`agent:${discovered.id}`} fallback="terminal" />
        {name}
      </h3>
      {discovered.description && <p className="muted">{discovered.description}</p>}
      <div className="ops-provider-status">
        <Facts rows={[
          ["本机状态", <span className="ui-badge">{discovered.installed ? "本机已发现" : "尚未安装"}</span>],
          ["运行对接", <span className="ui-badge">暂未对接</span>],
        ]} />
      </div>
      <p className="ui-callout">{discovered.installed
        ? "仅检测到本机存在可执行文件，不代表已登录、可连通或可执行成员任务。"
        : "该服务商目前仅用于目录展示与本机发现，尚未对接运行。"}</p>
      <Facts rows={[
        ["标识", <code>{discovered.id}</code>],
        ["可执行路径", discovered.path && <code>{discovered.path}</code>],
        ["官方网站", website && <ExternalLink href={website} />],
      ]} />
    </article>;
  }
  const observed = status?.connectivity_evidence;
  const resolved = status?.pi_resolved_model;
  const last = status?.pi_last_run;
  const discoveredCandidates: Array<{ path: string; version?: string }> = installation?.discovery_only
    ? (installation.candidates.length > 0
      ? installation.candidates
      : discovered?.path ? [{ path: discovered.path }] : [])
    : [];
  return <article className="ops-provider">
    <h3 className="ops-subject">
      <ProviderIcon identity={`agent:${installation?.id ?? status?.id ?? discovered?.id}`} fallback={isManaged ? "providers" : "terminal"} />
      {name}
    </h3>
    {discovered?.description && <p className="muted">{discovered.description}</p>}
    {status ? <>
      <div className="ops-provider-status">
        <Facts rows={[
          ["安装", <span className="ui-badge" data-state={status.install} data-tone={badgeTone(status.install)}>{install[status.install]}</span>],
          ["账户", <span className="ui-badge" data-state={status.account} data-tone={badgeTone(status.account)}>{account[status.account]}</span>],
          ["连通性", <span className="ui-badge" data-state={status.connectivity} data-tone={badgeTone(status.connectivity)}>{connectivity[status.connectivity]}</span>],
        ]} />
      </div>
      <Facts rows={[
        ["Pi 默认模型", piModelRef(status.pi_default_model)],
        ["最近实际模型", piModelRef(last?.pi_model)], ["最近模型回执", timestamp(last?.observed_at)],
        ["后台结构化选人", status.id === "pi" ? (status.pi_route ? status.pi_route.reason || "已验证" : "未验证") : undefined],
        ["选人核验时间", timestamp(status.pi_route?.observed_at)],
        ["账户厂商", status.pi_account_provider], ["当前模型", resolved && `${resolved.provider}/${resolved.model}`],
        ["官方网站", website && <ExternalLink href={website} />],
      ]} />
      <details className="technical-facts">
        <summary>检测详情与回执</summary>
        <Facts rows={[
          ["模型连通性事件", observed && modelOutcomes[observed.outcome]], ["模型观测时间", timestamp(observed?.observed_at)],
          ["额度重置时间", timestamp(observed?.resets_at)],
          ["能力", <div className="ops-abilities">{capabilities.map(([key, label]) =>
            <span key={key}>{label}：{status.capabilities[key] ? "支持" : "未证实支持"}</span>)}</div>],
          ["原生执行", status.native_execution && (status.native_execution.ready ? "启动条件满足，执行后核验内核回执" : status.native_execution.reason)],
          ["可执行路径", status.path && <code>{status.path}</code>], ["版本", status.version], ["传输协议", status.transport === "pty" ? (status.pty_agent ? "终端（支持成员执行）" : "终端（人工控制）") : status.transport],
          ["本地检测证据", status.evidence], ["本地检测时间", timestamp(status.checked_at)],
        ]} />
      </details>
    </> : !installation?.discovery_only && <p>正在检测服务商。</p>}
    {status?.id === "pi" && (status.pi_model || status.install === "installed") &&
      <PiConnection key={JSON.stringify(status.pi_model)} status={status} write={write} />}
    {installation?.discovery_only ? <>
      <p>{status ? "本机发现的安装" : "仅发现"}</p>
      <details className="technical-facts">
        <summary>查看版本与路径</summary>
        {discoveredCandidates.map(candidate => <Facts key={candidate.path} rows={[
          ["版本", candidate.version ?? "版本未知"], ["可执行路径", <code>{candidate.path}</code>],
        ]} />)}
      </details>
    </> : installation && <ProviderSelector key={JSON.stringify(installation.choice)} group={installation} write={write} />}
    {!status && website && <Facts rows={[["官方网站", <ExternalLink href={website} />]]} />}
  </article>;
}

function PiConnection({ status, write }: { status: ProviderStatus; write: Write }) {
  const path = "/api/v1/providers/pi/connection";
  const choice = status.pi_model;
  const disabled = write.busy || status.install !== "installed";
  return <Form onSubmit={data => {
    if (data.has("selection") && !value(data, "selection")) {
      if (!disabled) return write.send(path, "POST", {}, choice ? "已恢复 Pi 自动选择。" : "已重新检测 Pi 默认模型。");
      return;
    }
    const selected = status.pi_models?.find(item => piModelRef(item) === value(data, "selection"));
    const provider = selected?.provider ?? value(data, "provider"), model = selected?.model ?? value(data, "model");
    if (disabled || !provider || !model) return;
    return write.send(path, "POST", { provider, model }, "已保存 Pi 模型选择。请查看账户状态。");
  }}>
    <p className="muted">检测只核对本地配置和账户。模型响应与后台选人分别在实际使用后核验。</p>
    <PiModelSelect models={status.pi_models} initial={piModelRef(choice)} name="selection" label="Pi 模型选择"
      automatic="自动选择 · 沿用 Pi 默认模型" inherited={piModelRef(status.pi_default_model)} disabled={disabled}>
      <Field label="Pi 厂商" name="provider" initial={choice?.provider} required disabled={disabled} />
      <Field label="Pi 模型 ID" name="model" initial={choice?.model} required disabled={disabled} />
    </PiModelSelect>
    <div className="ops-actions">
      {choice && <button type="button" className="button-secondary" disabled={write.busy} onClick={() =>
        void write.send(path, "POST", {}, "已恢复 Pi 自动选择。")}>恢复自动选择</button>}
      <Submit label="检测并连接 Pi" busy={disabled} primary />
    </div>
  </Form>;
}

function ProviderSelector({ group, write }: { group: ProviderInstallations; write: Write }) {
  const { choice, candidates, configured_path } = group;
  const selectable = (candidate: ProviderInstallations["candidates"][number]) =>
    candidate.install === "installed" && !!candidate.version?.trim();
  const saved = choice && candidates.find(candidate =>
    candidate.path === choice.path && candidate.version === choice.version && candidate.install === "installed");
  const current = choice ? saved?.path ?? "saved" : "";
  const [draft, setDraft] = useState<string>();
  const path = draft ?? current;
  const picked = candidates.find(candidate => candidate.path === path && selectable(candidate));
  const pathOnly = choice && !choice.version && candidates.some(candidate => candidate.path === choice.path && candidate.install === "installed");
  const canSave = !write.busy && path !== current && (path === "" || !!picked);
  return <>
    {(configured_path || current === "saved") && <details className="technical-facts">
      <summary>{current === "saved" ? "已保存的版本需核对" : "启动参数路径"}</summary>
      <Facts rows={[
        ["启动参数路径", configured_path && <code>{configured_path}</code>],
        ["已保存路径", current === "saved" && choice?.path ? <code>{choice.path}</code> : undefined],
      ]} />
    </details>}
    <Form onSubmit={() => {
      if (!canSave) return;
      const binary = picked ? { path: picked.path, version: picked.version } : { path: "" };
      return write.send(`/api/v1/providers/${id(group.id)}/selection`, "POST", binary,
        picked ? "已保存。将在下一次执行时使用。" : "已恢复默认查找方式。");
    }}>
      <p className="muted">更换 Agent 版本后，下次执行生效。</p>
      <div className="ops-inline-row">
        <label>{group.name} 版本与路径
          <select value={path} onChange={event => setDraft(event.target.value)} disabled={write.busy}>
            <option value="">{configured_path ? "使用启动参数" : "自动查找"}</option>
            {current === "saved" && <option value="saved" disabled>
              {pathOnly ? "已固定路径" : `已保存的${choice?.version ? `版本 ${choice.version} ` : "路径"}不可用`}
            </option>}
            {candidates.map(candidate => <option key={candidate.path} value={candidate.path} disabled={!selectable(candidate)}>
              {candidate.version?.trim() || "版本未知"} · {candidate.path}{candidate.install === "incompatible" ? "（不兼容）" : ""}
            </option>)}
          </select>
        </label>
        <Submit label="保存选择" busy={!canSave} />
      </div>
      {picked && path !== current && <p className="muted ops-provider-path"><code>{picked.path}</code></p>}
    </Form>
  </>;
}

const trustLabels = { trusted_local: "受信本地执行", provider_sandbox: "Agent 沙箱", os_kernel_sandbox: "操作系统沙箱" };

const reconcilable = (state: AgentRun["state"]) => state === "unknown" || state === "cancel_requested";
const runsPath = "/api/v1/me/agent-runs";
const TraceDialog = lazy(() => import("../trace/TraceDialog").then(module => ({ default: module.TraceDialog })));

export function Runs({ context, write }: ViewProps) {
  const initial = context.focusedRun;
  const [selected, setSelected] = useState<{ id: string; focus?: PanelContext["focusedRun"] } | undefined>(
    initial?.id ? { id: initial.id, focus: initial } : undefined,
  );
  const [filter, setFilter] = useState(() => initial && { member: initial.member, options: new Map([[initial.member, initial.name]]) });
  const runs = usePage<AgentRun>(context, query(runsPath, { ...context.scope, member_id: filter?.member }));
  const detail = useRead<AgentRun>(context, selected ? runsPath + "/" + id(selected.id) : undefined);
  const listed = runs.data?.items.find(item => item.id === selected?.id);
  const run = detail.data;
  const mismatch = run && (run.id !== selected?.id || (selected.focus && selected.focus.member !== run.member_id) ||
    (listed && (listed.project_id !== run.project_id || listed.channel_id !== run.channel_id ||
      listed.member_id !== run.member_id || listed.task_id !== run.task_id)));
  const options = new Map(filter?.options ?? context.members.map(member => [member.id, member.name || "成员不可见"] as const));
  const groups = new Map<string, AgentRun[]>();
  for (const run of runs.data?.items ?? []) {
    options.set(run.member_id, run.member_name || options.get(run.member_id) || "成员不可见");
    const group = groups.get(run.member_id);
    if (group) group.push(run);
    else groups.set(run.member_id, [run]);
  }
  const nameCounts = new Map<string, number>();
  for (const name of options.values()) nameCounts.set(name, (nameCounts.get(name) ?? 0) + 1);
  const memberLabels = new Map<string, string>();
  const nameSequence = new Map<string, number>();
  for (const [id, name] of options) {
    const sequence = (nameSequence.get(name) ?? 0) + 1;
    nameSequence.set(name, sequence);
    memberLabels.set(id, (nameCounts.get(name) ?? 0) > 1 ? `${name} · ${sequence}` : name);
  }
  return <RecordView listLabel="运行列表" detailLabel="运行详情" selected={selected?.id} onSelect={() => setSelected(undefined)}
    list={<>
      <label>按成员筛选<select value={filter?.member ?? ""} onChange={event => {
        const member = event.target.value;
        setFilter(member ? { member, options } : undefined);
        setSelected(undefined);
      }}>
        <option value="">全部成员</option>
        {[...memberLabels].map(([key, name]) => <option key={key} value={key}>{name}</option>)}
      </select></label>
      <Data {...runs} label="运行列表">
        {groups.size ? [...groups].map(([member, items]) => <section key={member}>
          <h3 className="ops-subject"><Avatar id={member} size={28} />{memberLabels.get(member)}</h3>
          <PickList items={items} selected={selected?.id} onPick={item => setSelected({ id: item.id })}
            render={item => <>
              <span className="ui-badge" data-state={item.state} data-tone={badgeTone(item.state)}>{runStates[item.state]}</span>{" "}
              <span className="sr-only">·</span>{" "}
              <time dateTime={item.created_at} title={item.created_at}>{formatDateTime(item.created_at)}</time>
              {item.receipt?.tools?.some(tool => tool.state === "failed") && <small className="ui-badge" data-state="failed" data-tone="danger">有操作失败</small>}
            </>} empty="没有运行记录。" />
        </section>) : <p className="ops-empty"><Icon name="runs" size={30} />没有运行记录。</p>}
        {runs.controls}
      </Data>
    </>}>
    <Data {...detail} label="运行详情">{mismatch ? <p role="alert">无法核对所选运行。</p> : run &&
      <RunDetails key={run.id} context={context} run={run} focusedRun={selected?.focus}
        memberLabel={memberLabels.get(run.member_id)} write={write} />}</Data>
  </RecordView>;
}

function RunDetails({ run, context, write, memberLabel, focusedRun }: {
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
  const [tracing, setTracing] = useState(() => target === "timeline" &&
    runTrace(run).rows.some(row => row.kind !== "result" && row.at !== undefined));
  const hasSteps = run.receipt?.tools?.length || run.active_tools?.length || run.receipt?.phases?.length || run.active_phases?.length;
  const trace = useRead<RunTrace>(context, run.channel_id && (tracing || !hasSteps) ? runsPath + "/" + id(run.id) + "/trace" : undefined, true);
  const measurement = measuredRun(run, trace.data);
  const files = useRunFiles(context, run);
  const verified = !run.channel_id || !!measurement;
  const related = !!measurement && hasRelations(trace.data);
  const local = !!hasSteps || !!measurement?.usage_calls?.length;
  const cancelPath = projectPath(run) + "/attempts/" + id(run.attempt?.id ?? run.id) + "/cancel";
  return <>
    <h3 className="ops-subject"><Avatar id={run.member_id} size={32} />
      {memberLabel || run.member_name || "成员不可见"}
      {(local || related || tracing) && <button type="button" className="trace-open" onClick={() => setTracing(!tracing)}>
        <Icon name="runs" size={16} />{tracing && !verified ? "收起追踪" : "查看追踪"}
      </button>}
    </h3>
    {!tracing && (measurement || (!!hasSteps && !trace.error && !trace.data)) &&
      <RunMessageLinks key={context.revision} run={run} context={context} measurement={measurement} />}
    {!tracing && <RunFiles run={run} files={files} />}
    {tracing && (verified ? createPortal(<Suspense fallback={<p role="status">正在读取追踪…</p>}>
      <TraceDialog run={run} graph={trace.data} context={context} files={files} initialRunID={local ? run.id : ""}
        memberLabel={memberLabel} onClose={() => setTracing(false)} />
    </Suspense>, document.body) : trace.error || trace.data ? <p role="alert">本轮追踪不可用，无法核对来源或查看权限。</p> :
      <p role="status">正在读取追踪…</p>)}
    <Facts rows={[
      ["状态", <strong className="ui-badge" data-state={run.state} data-tone={badgeTone(run.state)}>{runStates[run.state]}</strong>],
      ["工作位置", run.workspace_access],
      ["信任边界", trustLabels[run.trust]],
      ["开始时间", timestamp(run.created_at)], ["取消请求时间", timestamp(run.cancel_requested_at)],
      ["本轮模型", piModelRef(run.receipt?.provider?.pi_model)],
      ["模型回执时间", run.receipt?.provider?.pi_model && timestamp(run.receipt.provider.observed_at)],
      ["回执状态", run.receipt && <span className="ui-badge" data-state={run.receipt.state} data-tone={badgeTone(run.receipt.state)}>{runStates[run.receipt.state]}</span>],
      ["终态回执时间", timestamp(run.receipt?.finished_at)],
      ["说明", run.receipt?.reason ?? run.reason],
    ]} />
    <TechnicalFacts rows={[
      ["运行 ID", run.id], ["成员 ID", run.member_id], ["项目 ID", run.project_id], ["频道 ID", run.channel_id],
      ["会话 ID", run.session_id], ["任务 ID", run.task_id], ["任务执行 ID", run.attempt?.id],
    ]} />
    {(run.state === "running" || run.state === "starting") && <details><summary className="danger">取消运行</summary>
      <Form onSubmit={() => write.send<Attempt>(cancelPath, "POST", null, "取消请求已提交，等待执行终态回执。")}>
        <Submit label="确认请求取消" busy={write.busy} tone="danger-solid" />
      </Form>
    </details>}
    {reconcilable(run.state) && <ReconcileControls key={run.attempt?.id ?? run.id}
      attempt={run.attempt ? { ...run.attempt, process: run.process } : run} write={write}
      focusRef={target === "reconcile" ? review : undefined} label={target === "reconcile" ? "核对原运行" : undefined} />}
    <h4 ref={timeline} tabIndex={-1}>运行时间线</h4>
    {!!run.active_tools?.length && <p>操作状态截至最近一次读取运行详情时。</p>}
    {run.receipt?.tools_cropped && <p>操作较多，仅保留前 {run.receipt.tools?.length} 项记录。</p>}
    <RunTimeline run={run} context={context} />
    <article><h3 ref={usage} tabIndex={-1}>用量</h3>
      {run.receipt?.usage ? <UsageFacts usage={run.receipt.usage} /> : <p>回执未提供累计用量。</p>}
      <h4>首次调用</h4>
      {run.receipt?.first_call_usage ? <UsageFacts usage={run.receipt.first_call_usage} /> : <p>回执未提供首次调用用量。</p>}
    </article>
    <details><summary>本轮技能快照</summary><section>
      {run.skills?.length ? run.skills.map(skill => <article key={skill.id}><h4>{skill.name}</h4>
        <p>{skill.description}</p><Facts rows={[
          ["快照 ID", <code>{skill.id}</code>], ["SHA-256", <code>{skill.content_sha256}</code>], ["来源", skill.source_uri && <code>{skill.source_uri}</code>],
        ]} />
      </article>) : <p>没有已记录的技能快照。</p>}
    </section></details>
  </>;
}

type TimelineEntry = { id: string; title: string; at?: string; state?: string; stateKey?: string; content?: ReactNode; evidence?: ReactNode };

function timelineTime(at?: string) {
  if (!at) return "\uffff";
  const [seconds, fraction = ""] = at.slice(0, -1).split(".");
  return `${seconds}.${fraction.padEnd(9, "0")}`;
}

const nativeActions = { read: "读取文件", write: "写入文件", edit: "编辑文件", command: "运行命令", connector: "调用连接器", tool: "调用工具" };
const toolStates = { pending: "等待执行", running: "进行中", succeeded: "操作成功", failed: "操作失败" };

function RunTimeline({ run, context }: { run: AgentRun; context: PanelContext }) {
  const [cursors, setCursors] = useState<string[]>([]);
  const before = cursors.at(-1);
  const earlier = useRead<RunActivity>(context, before ? query(`${runsPath}/${id(run.id)}/activity`, { before, limit: "200" }) : undefined);
  const activity = before ? earlier.data : run;
  const next = activity?.activity_next_cursor;
  const entries: TimelineEntry[] = [{ id: "created", title: "运行已登记", at: run.created_at }];
  if (run.trigger) entries.push({ id: "trigger", title: "触发消息", at: run.trigger.created_at, content: run.trigger.content });
  if (run.accepted_at) entries.push({ id: "accepted", title: "执行器已接受输入", at: run.accepted_at });
  if (run.cancel_requested_at) entries.push({ id: "cancel", title: "已请求取消", at: run.cancel_requested_at });
  for (const message of [...(activity?.messages ?? [])].reverse()) {
    entries.push({ id: message.id, title: "成员发言", at: message.created_at, content: message.content });
  }
  for (const raw of run.receipt?.tools ?? run.active_tools ?? []) {
    const tool = publicTool(raw);
    const platform = tool.source === "platform";
    const title = platform ? tool.name : nativeActions[tool.kind];
    entries.push({ id: "tool-" + tool.index, title: title ?? "调用工具", at: raw.pending_at ?? raw.started_at ?? raw.finished_at,
      state: raw.uncertain ? "结果待核对" : toolStates[tool.state],
      stateKey: raw.uncertain ? "uncertain" : tool.state,
      content: tool.summary,
      evidence: <Facts rows={[
        ["来源", platform ? "平台协作" : "原生工具"], ["调用序号", tool.index], ["工具标识", <code>{platform ? tool.operation : raw.name}</code>],
      ]} /> });
  }
  if (run.public_explanation) entries.push({ id: "explanation", title: "可公开说明", at: run.public_explanation_at, content: run.public_explanation });
  if (run.reply) entries.push({ id: "reply", title: "已发送答复", at: run.reply.created_at, content: run.reply.content });
  if (run.receipt) entries.push({ id: "receipt", title: "执行回执", at: run.receipt.finished_at,
    state: runStates[run.receipt.state], stateKey: run.receipt.state,
    content: run.receipt.text && run.receipt.text !== run.reply?.content ? <pre>{run.receipt.text}</pre> : undefined });
  if (run.reconciliation) {
    const modeLabel = run.reconciliation.mode === "secondary_write_hash_confirmed" ? "二级对账 · 核对原生执行变更" : "一级对账 · 核验进程";
    entries.push({
      id: "reconciled", title: "执行对账", at: run.reconciliation.created_at, state: runStates[run.state], stateKey: run.state, content: run.reason,
      evidence: <Facts rows={[
        ["审计 ID", <code>{run.reconciliation.audit_id}</code>], ["对账方式", modeLabel],
        ["PID", run.reconciliation.process.pid], ["PGID", run.reconciliation.process.pgid],
        ["Boot ID", <code>{run.reconciliation.process.boot_id}</code>],
      ]} />,
    });
  } else if (run.state === "aborted_after_crash") {
    entries.push({ id: "recovery", title: "重启恢复（未启动）", at: run.updated_at, state: runStates[run.state], stateKey: run.state, content: run.reason });
  }
  entries.sort((a, b) => timelineTime(a.at).localeCompare(timelineTime(b.at)));
  return <>
    {(before || next) && <div className="button-row">
      {before && <button type="button" onClick={() => setCursors(previous => previous.slice(0, -1))}>较新的活动</button>}
      {next && <button type="button" onClick={() => setCursors(previous => [...previous, next])}>更早的活动</button>}
    </div>}
    <Data data={activity} error={earlier.error}>
      <ol aria-label="运行时间线" className="ops-timeline">
        {entries.map(entry => <li key={entry.id}>
          <div className="ops-timeline-meta">
            {entry.at && Number.isFinite(Date.parse(entry.at)) ? timestamp(entry.at, "未记录时间") : <small>未记录时间</small>}
            {entry.state && <small className="ui-badge" data-state={entry.stateKey} data-tone={badgeTone(entry.stateKey)}>{entry.state}</small>}
          </div>
          {entry.evidence ? <details><summary>{entry.title}</summary>{entry.evidence}</details> : <strong>{entry.title}</strong>}
          {typeof entry.content === "string" ? <p>{entry.content}</p> : entry.content}
        </li>)}
      </ol>
    </Data>
  </>;
}

function UsageFacts({ usage }: { usage: Usage }) {
  return <Facts rows={[
    ["输入 Token", usage.input_tokens], ["缓存读取 Token", usage.cache_read_tokens], ["输出 Token", usage.output_tokens],
    ["缓存命中率", usage.input_tokens > 0 ? new Intl.NumberFormat("zh-CN", { style: "percent", maximumFractionDigits: 1 })
      .format(usage.cache_read_tokens / usage.input_tokens) : "无输入 Token"],
  ]} />;
}

function attemptName(context: PanelContext, attempt: UnknownAttempt) {
  const known = context.attemptSubject?.(attempt);
  const project = known?.project || "项目 " + attempt.project_id;
  const work = known?.task || (attempt.task_id ? "任务 " + attempt.task_id : undefined);
  const actor = known?.actor || (attempt.actor_id ? "成员 " + attempt.actor_id : undefined);
  return [project, work, actor].filter(Boolean).join(" · ");
}

export function Reconcile({ context, write }: ViewProps) {
  const attempts = usePage<UnknownAttempt>(context, scopedQuery("/api/v1/me/unknown-attempts", context.scope));
  const [active, setActive] = useState("");
  const [settled, setSettled] = useState<ReconcileResult[]>([]);
  const waiting = attempts.data?.items.filter(item => !settled.some(result => result.attempt.id === item.id));
  return <>
    {settled.map(receipt => <article key={receipt.attempt.id} className="reconcile-receipt">
      <p role="status">执行 {receipt.attempt.id} · {runStates[receipt.attempt.state]}</p>
      <TechnicalFacts rows={[["执行 ID", receipt.attempt.id], ["审计 ID", receipt.audit_id]]} />
    </article>)}
    {active && !waiting?.some(attempt => attempt.id === active) && write.feedback}
    <Data {...attempts} label="待核对执行">
      {waiting?.length ? waiting.map(attempt => <article key={attempt.id} className="ops-reconcile">
        <header>
          <h3>{attemptName(context, attempt)}</h3>
          <span className="ui-badge" data-state={attempt.state} data-tone={badgeTone(attempt.state)}>{runStates[attempt.state]}</span>
        </header>
        <div className="attempt-meta">
          <span>执行 {waiting.some(item => item.id !== attempt.id && item.id.slice(0, 8) === attempt.id.slice(0, 8)) ?
            attempt.id : attempt.id.slice(0, 8)}</span>
          {attempt.updated_at && <span>更新于 {timestamp(attempt.updated_at)}</span>}
        </div>
        <ReconcileControls attempt={attempt} write={write} onStart={() => setActive(attempt.id)}
          onSettled={result => { setActive(""); setSettled(items => [result, ...items]); }} />
        {active === attempt.id && write.feedback}
        <TechnicalFacts label="查看执行标识" rows={[
          ["执行 ID", attempt.id], ["项目 ID", attempt.project_id], ["频道 ID", attempt.channel_id], ["任务 ID", attempt.task_id],
          ["成员 ID", attempt.actor_id],
        ]} />
      </article>) : !attempts.error && <p className="ops-empty">没有待对账的执行。</p>}
      {attempts.controls}
    </Data>
  </>;
}

function ProcessStart({ value }: { value: string }) {
  const [raw, setRaw] = useState(false);
  return <button type="button" className="button-link process-start" aria-expanded={raw}
    data-tip={raw ? "查看当地时间" : value} onClick={() => setRaw(!raw)}>
    {raw ? value : timestamp(value, value)}
  </button>;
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
  onSettled?: (result: ReconcileResult) => void;
}) {
  const [evidence, setEvidence] = useState<ReviewEvidence>();
  const [completed, setCompleted] = useState<ReconcileResult>();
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
        const item = receipt?.attempt;
        if (item?.id !== attempt.id || item.project_id !== attempt.project_id || !receipt.audit_id ||
            (item.state !== "failed_reconciled" && item.state !== "aborted_after_crash")) {
          setEvidence(undefined);
          throw new ApiError(0, { code: "unavailable", message: "未收到对应执行的结算回执，请到运行日志核对。" });
        }
        return `对账回执：${runStates[item.state]}。`;
      }, error => {
        const { status, problem } = failure(error);
        if (status === 428) {
          const review = problem?.native_review;
          setEvidence(previous => review?.revision ? { process: body.process, review, version: (previous?.version ?? 0) + 1 } : undefined);
        }
        if (status === 412) setEvidence(undefined);
      });
    if (result) { setEvidence(undefined); setCompleted(result); onSettled?.(result); }
  }

  if (completed) return <>
    <Facts rows={[["对账状态", runStates[completed.attempt.state]]]} />
    <TechnicalFacts rows={[["审计 ID", completed.audit_id]]} />
  </>;
  if (!reconcilable(attempt.state)) return null;
  if (!attempt.process || attempt.process.pid <= 1 || attempt.process.pid !== attempt.process.pgid || !attempt.process.started_at || !attempt.process.boot_id) {
    return <p>{label && label + "。"}缺少可核验的进程身份，已有执行锁会保留。</p>;
  }

  return <details className="ops-reconcile-controls" open={!!focusRef}><summary ref={focusRef}>
    {inline ? <span className="reconcile-caption">{label}<small>核对不会重发原消息</small></span> :
      label ?? <span className="reconcile-caption">
        <span>{attempt.state === "cancel_requested" ? "核对取消请求" : "核对未知结果"}</span>
        <small className="reconcile-preview">{attempt.state === "cancel_requested" ?
          "先核验进程，确认停止前保留执行锁" : "先核验进程，可能直接结算并释放执行锁"}</small>
      </span>}
  </summary><section>
    <p className="reconcile-impact">进程已停止且无需复核变更时，一级核验通过将结算本次运行并释放执行锁。有原生执行变更时需再确认。{!inline && "原消息不会重发。"}</p>
    {attempt.state === "cancel_requested" && <p>服务端确认进程已停止前会保留执行锁。</p>}
    <details><summary>进程诊断</summary><Facts rows={[
      ["进程号 PID", attempt.process.pid], ["进程组号 PGID", attempt.process.pgid],
      ["进程启动时间", <ProcessStart value={attempt.process.started_at} />], ["启动标识 Boot ID", <code>{attempt.process.boot_id}</code>],
    ]} /></details>
    {current ? <Form key={current.version} onSubmit={data => {
      if (!data.has("native-review")) return;
      return reconcile({ process: current.process, mode: "secondary_write_hash_confirmed", native_revision: current.review.revision });
    }}>
      <p>对账尚未完成。请先复核原生执行变更，确认后将释放本次执行锁。</p>
      <h4>原生执行变更 · {current.review.count} 项</h4>
      <ul>{current.review.paths.map((path, index) => <li key={index}>{path}</li>)}</ul>
      {current.review.count > current.review.paths.length && <p>此处显示前 {current.review.paths.length} 项。请在本次执行的工作目录中核对完整变更。</p>}
      <Check name="native-review" label="已复核原生执行变更，允许释放执行锁" required />
      <div className="button-row">
        <button type="button" className="button-secondary" aria-description="返回后需重新核验进程" data-tip="返回后需重新核验进程"
          disabled={write.busy} onClick={() => setEvidence(undefined)}>返回一级对账</button>
        <Submit label="确认二级对账" busy={write.busy} primary />
      </div>
    </Form> : <Form onSubmit={() => reconcile({ process: attempt.process, mode: "one_click_no_write_ops" })}>
      <Submit label="一级对账 · 核验进程" busy={write.busy} primary />
    </Form>}
  </section></details>;
}
