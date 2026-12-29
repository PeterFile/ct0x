import { useId, useLayoutEffect, useReducer, useRef, useState } from "react";
import { api } from "../../api/client";
import { useCatalog } from "../../api/queries";
import type { AgentProfile, Bot, ProviderStatus } from "../../api/types";
import { Avatar, Portrait, storedAppearance } from "../../Avatar";
import { Button } from "../../ui/Button";
import { AlertBanner } from "../../ui/Alert";
import { EmptyState } from "../../ui/EmptyState";
import { Input } from "../../ui/Input";
import { Data } from "../../ui/ReadState";
import { PageHeader } from "../../ui/PageHeader";
import { BotDocuments } from "./BotDocuments";
import { ProfileEditor } from "./ProfileEditor";
import { ProfileSummary } from "./ProfileSummary";
import "./bots.css";

function matching<T extends AgentProfile | Bot>(items: T[] | undefined, providers: ProviderStatus[], query: string) {
  const term = query.trim().toLowerCase();
  return items?.filter(item => [item.name, item.role, item.provider_id, item.model,
    providers.find(agent => agent.id === item.provider_id)?.display_name].join(" ").toLowerCase().includes(term)) ?? [];
}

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
    title={<span id={reasonId}>{label}读取失败，{error}</span>}
    action={{ label: "重新读取" + label, onClick: retry, describedBy: reasonId }} />;
}

export function BotChoices<T extends AgentProfile | Bot>({ items, providers, onChoose, joined, template, loading, error, retry }: {
  items?: T[]; providers: ProviderStatus[]; onChoose: (item: T) => void; joined?: Set<string>; template?: boolean;
  loading: boolean; error?: string; retry: () => void;
}) {
  const [query, setQuery] = useState("");
  const results = useRef<HTMLDivElement>(null);
  const options = matching(items, providers, query);
  const label = template ? "模板" : " Bot";
  const filtering = !!query.trim();
  return <div className="bot-templates">
    <Input type="search" autoFocus aria-label={"搜索" + label} placeholder="搜索名称、角色、Agent 或模型" value={query}
      onValueChange={setQuery}
      onKeyDown={event => {
        if (event.key !== "Enter" || event.nativeEvent.isComposing || event.nativeEvent.keyCode === 229 ||
            error || loading || options.length !== 1 || joined?.has(options[0].id)) return;
        event.preventDefault();
        onChoose(options[0]);
      }} />
    <div className="template-results" ref={results} tabIndex={template ? -1 : undefined}
      role={template ? "group" : undefined} aria-label={template ? "模板选择结果" : undefined}>
      <CatalogStatus label={label} error={error} loading={loading} retry={() => {
        if (template) results.current?.focus({ preventScroll: true });
        retry();
      }} />
      {!loading && !error && !options.length && <EmptyState compact variant={filtering ? "no-results" : "first-use"}
        title={filtering ? "没有匹配的" + label : template ? "暂无可用模板" : "暂无可选 Bot，请先在侧栏的「Bot」中创建。"} />}
      <div role="group" aria-label={label + "列表"}>
        {options.map(item => {
          const active = joined?.has(item.id);
          return <button key={item.id} type="button" aria-label={item.name}
            aria-description={[active && "已加入", item.role, item.provider_id, item.model].filter(Boolean).join(" ")}
            disabled={active || loading || !!error} onClick={() => onChoose(item)}>
            {"avatar" in item ? <BotPortrait bot={item} /> : <Avatar id={item.id} size={32} />}
            <span className="template-description">
              <strong>{item.name}</strong>
              <small>{item.role}</small>
              <ProfileSummary profile={item} providers={providers} showId />
            </span>
            {active && <small className="muted">已加入</small>}
          </button>;
        })}
      </div>
    </div>
  </div>;
}

export type BotTarget = { kind: "new" | "copy" } | { kind: "edit" | "documents"; id: string; memory?: boolean };

export function Bots({ target, providers, revision, templateRevision, onMutation, close }: {
  target: BotTarget; providers: ProviderStatus[]; revision: number; templateRevision: number;
  onMutation: () => void; close: () => void;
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
    if (bot && !record && !loading && !bots.error) setRecord(bot);
  }, [bot, record, loading, bots.error]);

  const current = source ?? record;
  const latest = source ? templates?.find(item => item.id === source.id) : bot;
  const label = copying ? "模板" : " Bot";
  const status = loading || catalog.error ?
    <CatalogStatus label={label} loading={loading} error={catalog.error} retry={retry} /> : undefined;
  const blocked = current && (status ?? (latest?.updated_at !== current.updated_at &&
    <p role="alert">{copying ? "模板" : "Bot "}已变更或不可用。请保留所需内容，返回列表后重新选择。</p>));

  return <div className="workspace-page ws-stack profiles bot-library">
    {target.kind === "documents" && record ? <BotDocuments bot={record} initialMemory={target.memory} revision={revision} close={close} /> :
      !current && target.kind !== "new" ? <div className="ws-stack" onKeyDown={event => {
        if (event.key !== "Escape" || event.nativeEvent.isComposing || event.nativeEvent.keyCode === 229) return;
        event.preventDefault();
        event.stopPropagation();
        close();
      }}>
        <PageHeader rowClassName="page-heading" title={<h2>{copying ? "从模板创建" : target.kind === "edit" ? "编辑 Bot" : "Bot 文档"}</h2>}
          actions={<Button type="button" variant="secondary" onClick={close}>返回 Bot 列表</Button>} />
        {copying ? <BotChoices template items={templates} providers={providers} loading={loading} error={profiles.error}
          retry={retry} onChoose={setSource} /> : status ?? <p role="alert">未找到此 Bot，请重新选择。</p>}
      </div> :
      <ProfileEditor kind="bot" record={record} template={source} providers={providers}
        blocked={blocked} close={close} saved={() => { onMutation(); close(); }} />}
  </div>;
}
