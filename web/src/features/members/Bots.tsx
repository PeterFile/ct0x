import { t } from "../../i18n/members";
import { useId, useLayoutEffect, useReducer, useRef, useState } from "react";
import { api } from "../../api/client";
import { useCatalog } from "../../api/queries";
import type { AgentProfile, Bot, BranchSource, ProviderStatus } from "../../api/types";
import { Avatar, Portrait, storedAppearance } from "../../Avatar";
import { Icon } from "../../Icon";
import { Button } from "../../ui/Button";
import { AlertBanner } from "../../ui/Alert";
import { EmptyState } from "../../ui/EmptyState";
import { Input } from "../../ui/Input";
import { Data } from "../../ui/ReadState";
import { PageHeader } from "../../ui/PageHeader";
import { matching } from "./catalogLink";
import { BotDocuments } from "./BotDocuments";
import { BotWorkLog } from "./BotWorkLog";
import { ProfileEditor } from "./ProfileEditor";
import { ProfileSummary } from "./ProfileSummary";
import "./bots.css";

export function BotPortrait({ bot, size = 32 }: { bot: Pick<Bot, "id" | "avatar">; size?: number }) {
  return <Portrait appearance={storedAppearance(bot.id, bot.avatar)} size={size} seed={bot.id} />;
}

export function CatalogStatus({ label, error, loading, retry }: {
  label: string; error?: string; loading: boolean; retry: () => void;
}) {
  const reasonId = useId();
  if (loading) return <Data data={undefined} skeleton="rows" label={label} />;
  if (!error) return null;
  return <AlertBanner variant="danger" size="sm"
    title={<span id={reasonId}>{t("{0}读取失败，{1}", label, error)}</span>}
    action={{ label: t("重新读取{0}", label), onClick: retry, describedBy: reasonId }} />;
}

export function BotChoices<T extends AgentProfile | Bot>({ items, providers, onChoose, joined, template, loading, error, retry }: {
  items?: T[]; providers: ProviderStatus[]; onChoose: (item: T) => void; joined?: Set<string>; template?: boolean;
  loading: boolean; error?: string; retry: () => void;
}) {
  const [query, setQuery] = useState("");
  const results = useRef<HTMLDivElement>(null);
  const options = matching(items, providers, query);
  const label = template ? t("模板") : t(" Bot");
  const filtering = !!query.trim();
  return <div className="bot-templates">
    <Input type="search" autoFocus aria-label={template ? t("搜索模板") : t("搜索 Bot")} placeholder={t("搜索名称、角色、Agent 或模型")} value={query}
      onValueChange={setQuery}
      onKeyDown={event => {
        if (event.key !== "Enter" || event.nativeEvent.isComposing || event.nativeEvent.keyCode === 229 ||
            error || loading || options.length !== 1 || joined?.has(options[0].id)) return;
        event.preventDefault();
        onChoose(options[0]);
      }} />
    <div className="template-results" ref={results} tabIndex={template ? -1 : undefined}
      role={template ? "group" : undefined} aria-label={template ? t("模板选择结果") : undefined}>
      <CatalogStatus label={label} error={error} loading={loading} retry={() => {
        if (template) results.current?.focus({ preventScroll: true });
        retry();
      }} />
      {!loading && !error && !options.length && <EmptyState compact variant={filtering ? "no-results" : "first-use"}
        title={filtering ? (template ? t("没有匹配的模板") : t("没有匹配的 Bot")) : template ? t("暂无可用模板") : t("暂无可选 Bot，请先在侧栏的「Bot」中创建。")} />}
      <div role="group" aria-label={template ? t("模板列表") : t(" Bot列表")}>
        {options.map(item => {
          const active = joined?.has(item.id);
          return <button key={item.id} type="button" aria-label={item.name}
            aria-description={[active && t("已加入"), item.role, item.provider_id, item.model].filter(Boolean).join(" ")}
            disabled={active || loading || !!error} onClick={() => onChoose(item)}>
            {"avatar" in item ? <BotPortrait bot={item} /> : <Avatar id={item.id} size={32} />}
            <span className="template-description">
              <strong>{item.name}</strong>
              <small>{item.role}</small>
              <ProfileSummary profile={item} providers={providers} showId />
            </span>
            {active && <small className="muted">{t("已加入")}</small>}
          </button>;
        })}
      </div>
    </div>
  </div>;
}

export type BotTarget = { kind: "new" | "copy" } | { kind: "edit" | "documents" | "log"; id: string; memory?: boolean };

export function Bots({ target, providers, revision, templateRevision, workRevision, onMessageJump, onMutation, onManageTemplates, close }: {
  target: BotTarget; providers: ProviderStatus[]; revision: number; templateRevision: number;
  workRevision?: number; onMessageJump?: (source: BranchSource) => void;
  onMutation: () => void; onManageTemplates?: () => void; close: () => void;
}) {
  const [refresh, retry] = useReducer(n => n + 1, 0);
  const [record, setRecord] = useState<Bot>();
  const [source, setSource] = useState<AgentProfile>();
  const copying = target.kind === "copy";
  const existing = "id" in target;
  const version = (copying ? templateRevision : revision) + refresh;
  const bots = useCatalog<Bot>(existing ? api + "/bots" : "", version);
  const profiles = useCatalog<AgentProfile>(copying ? api + "/agent-profiles" : "", version);
  const templates = profiles.data?.filter(item => !item.archived_at);
  const catalog = copying ? profiles : bots;
  const loading = catalog.revision !== version;
  const bot = existing ? bots.data?.find(item => item.id === target.id) : undefined;

  useLayoutEffect(() => {
    if (bot && target.kind !== "log" && !record && !loading && !bots.error) setRecord(bot);
  }, [bot, target.kind, record, loading, bots.error]);

  const current = source ?? record;
  const latest = source ? templates?.find(item => item.id === source.id) : bot;
  const label = copying ? t("模板") : t(" Bot");
  const status = loading || catalog.error ?
    <CatalogStatus label={label} loading={loading} error={catalog.error} retry={retry} /> : undefined;
  const blocked = current && (status ?? (latest?.updated_at !== current.updated_at &&
    <p role="alert">{copying ? t("模板已变更或不可用。请保留所需内容，返回列表后重新选择。") : t("Bot 已变更或不可用。请保留所需内容，返回列表后重新选择。")}</p>));

  if (target.kind === "log" && bot && !bots.error) {
    return <div className="workspace-page ws-stack profiles bot-library bot-log-home" onKeyDown={event => {
      if (event.key !== "Escape" || event.defaultPrevented || event.nativeEvent.isComposing || event.nativeEvent.keyCode === 229) return;
      event.preventDefault();
      event.stopPropagation();
      close();
    }}>
      <div className="page-heading">
        <Button type="button" variant="icon" autoFocus aria-label={t("返回 Bot 列表")} data-tip={t("返回")}
          onClick={close}><Icon name="back" size={16} /></Button>
        <h2>{t("{0}的工作日志", bot.name)}</h2>
      </div>
      <BotWorkLog key={bot.id} botId={bot.id} revision={workRevision ?? revision} onMessageJump={onMessageJump} />
    </div>;
  }
  return <div className="workspace-page ws-stack profiles bot-library">
    {target.kind === "documents" && record ? <BotDocuments bot={record} initialMemory={target.memory} revision={revision} close={close} /> :
      !current && target.kind !== "new" ? <div className="ws-stack" onKeyDown={event => {
        if (event.key !== "Escape" || event.nativeEvent.isComposing || event.nativeEvent.keyCode === 229) return;
        event.preventDefault();
        event.stopPropagation();
        close();
      }}>
        <PageHeader rowClassName="page-heading" title={<h2>{copying ? t("从模板创建") : target.kind === "edit" ? t("编辑 Bot") : target.kind === "log" ? t("工作日志") : t("Bot 文档")}</h2>}
          actions={<div className="button-row">
            {copying && onManageTemplates && <Button type="button" variant="ghost" data-route="profiles"
              onClick={onManageTemplates}>{t("管理模板")}</Button>}
            <Button type="button" variant="secondary" onClick={close}>{t("返回 Bot 列表")}</Button>
          </div>} />
        {copying ? <BotChoices template items={templates} providers={providers} loading={loading} error={profiles.error}
          retry={retry} onChoose={setSource} /> : status ?? <p role="alert">{t("未找到此 Bot，请重新选择。")}</p>}
      </div> :
      <ProfileEditor kind="bot" record={record} template={source} providers={providers}
        blocked={blocked} close={close} saved={() => { onMutation(); close(); }} />}
  </div>;
}
