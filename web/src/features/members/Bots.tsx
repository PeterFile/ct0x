import { useId, useLayoutEffect, useReducer, useRef, useState } from "react";
import { api } from "../../api/client";
import { useCatalog } from "../../api/queries";
import type { AgentProfile, Bot, ProviderStatus } from "../../api/types";
import { Avatar, Portrait, storedAppearance } from "../../Avatar";
import { Icon } from "../../Icon";
import { Button } from "../../ui/Button";
import { AlertBanner } from "../../ui/Alert";
import { EmptyState } from "../../ui/EmptyState";
import { Input } from "../../ui/Input";
import { Data } from "../../ui/ReadState";
import { matching, useCatalogLink, documentLink, updateCatalog } from "./catalogLink";
import { PageHeader } from "../../ui/PageHeader";
import { BotDocuments } from "./BotDocuments";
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
        title={filtering ? "没有匹配的" + label : template ? "暂无可用模板" : "暂无可选 Bot，请先在工作区设置的「Bot 与模板」中新建。"} />}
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

type Editor = { kind: "blank" } | { kind: "copy"; source?: AgentProfile } | { kind: "edit"; bot: Bot }
  | { kind: "documents"; bot: Pick<Bot, "id" | "name">; memory?: boolean };

export function Bots({ providers, revision, templateRevision, onMutation, initialDocuments, initialMemory }: {
  providers: ProviderStatus[]; revision: number; templateRevision: number; onMutation: () => void;
  initialDocuments?: Pick<Bot, "id" | "name">; initialMemory?: boolean;
}) {
  const { query, setQuery, target, open } = useCatalogLink("bots");
  const [editor, setEditor] = useState<Editor | undefined>(() => initialDocuments ?
    { kind: "documents", bot: initialDocuments, memory: initialMemory } :
    target === "new" ? { kind: "blank" } : target === "copy" ? { kind: "copy" } : undefined);
  const [refresh, retry] = useReducer(n => n + 1, 0);
  const [choiceRefresh, retryChoices] = useReducer(n => n + 1, 0);
  const profileRevision = templateRevision + refresh + choiceRefresh;
  const copying = editor?.kind === "copy";
  const source = copying ? editor.source : undefined;
  const editing = editor?.kind === "edit" ? editor.bot : undefined;
  const bots = useCatalog<Bot>(api + "/bots", revision + refresh);
  const profiles = useCatalog<AgentProfile>(copying ? api + "/agent-profiles" : "", profileRevision);
  const templates = profiles.data?.filter(item => !item.archived_at);
  const options = matching(bots.data, providers, query);
  const filtering = !!query.trim();
  const loading = bots.revision !== revision + refresh;
  const readingTemplates = profiles.revision !== profileRevision;
  const create = useRef<HTMLButtonElement>(null);
  const copy = useRef<HTMLButtonElement>(null);
  const results = useRef<HTMLDivElement>(null);
  const edit = useRef<HTMLButtonElement>(null);
  const [returning, setReturning] = useState<Editor>();

  useLayoutEffect(() => {
    if (!target || editor || loading || !bots.data || bots.error) return;
    const bot = bots.data.find(item => item.id === target);
    if (bot) setEditor(documentLink(bot.id) ? { kind: "documents", bot } : { kind: "edit", bot });
    else open();
  }, [target, editor, loading, bots.data, bots.error]);

  function show(next: Editor) {
    if (next.kind === "documents") updateCatalog("bots", { bot: next.bot.id, doc: "user" });
    else open(next.kind === "edit" ? next.bot.id : next.kind === "copy" ? "copy" : "new");
    setEditor(next);
  }

  useLayoutEffect(() => {
    if (!returning) return;
    const target = returning.kind === "edit" || returning.kind === "documents" ? edit.current :
      returning.kind === "copy" ? copy.current : create.current;
    const actions = results.current?.querySelectorAll("button");
    (target ?? create.current ?? actions?.[returning.kind === "copy" ? 1 : 0])?.focus();
    setReturning(undefined);
  }, [returning]);

  function close() {
    open();
    setReturning(editor);
    setEditor(undefined);
  }

  const current = source ?? editing;
  const catalog = source ? profiles : bots;
  const updating = source ? readingTemplates : loading;
  const label = source ? "模板" : " Bot";
  const blocked = current && (updating || catalog.error ?
    <CatalogStatus label={label} loading={updating} error={catalog.error} retry={retry} /> :
    !(source ? templates : bots.data)?.some(item => item.id === current.id && item.updated_at === current.updated_at) &&
      <p role="alert">{label}已变更或不可用。请保留所需内容，返回列表后重新选择。</p>);

  return <div className="workspace-page ws-stack profiles bot-library">
    {!editor && !!bots.data?.length && <div className="page-heading profile-list-heading">
      <Input className="catalog-search" type="search" aria-label="搜索 Bot" placeholder="搜索名称、角色或模型"
        leadingIcon={<Icon name="search" size={16} />} clearable value={query} onValueChange={setQuery} />
      <Button type="button" variant="secondary" ref={copy} onClick={() => show({ kind: "copy" })}>从模板创建</Button>
      <Button type="button" ref={create} variant="primary" onClick={() => show({ kind: "blank" })}>
        <Icon name="plus" size={16} />新建 Bot
      </Button>
    </div>}
    {editor?.kind === "documents" ? <BotDocuments bot={editor.bot} initialMemory={editor.memory} revision={revision} close={close} /> :
      copying && !source ? <div className="ws-stack" onKeyDown={event => {
      if (event.key !== "Escape" || event.nativeEvent.isComposing || event.nativeEvent.keyCode === 229) return;
      event.preventDefault();
      event.stopPropagation();
      close();
    }}>
      <PageHeader rowClassName="page-heading" title={<h2>从模板创建</h2>}
        actions={<Button type="button" variant="secondary" onClick={close}>返回 Bot 列表</Button>} />
      <BotChoices template items={templates} providers={providers} loading={readingTemplates} error={profiles.error}
        retry={retryChoices} onChoose={item => setEditor({ kind: "copy", source: item })} />
    </div> : editor ? <ProfileEditor kind="bot" record={editing} template={source} providers={providers}
      blocked={blocked} close={close} saved={() => { close(); setQuery(""); onMutation(); }} /> :
      <div className="ws-stack catalog-results" ref={results} role="group" aria-label="Bot 名录" tabIndex={-1}>
        <CatalogStatus label=" Bot" error={bots.error} loading={loading} retry={() => {
          results.current?.focus({ preventScroll: true });
          retry();
        }} />
        {!loading && !bots.error && !options.length && (bots.data?.length && filtering ?
          <EmptyState compact announce={false} variant="no-results" title="没有匹配的 Bot"
            secondaryAction={{ label: "清除筛选", onClick: () => setQuery("") }} /> :
          <EmptyState announce={false} title="暂无 Bot"
            primaryAction={{ label: "新建 Bot", onClick: () => show({ kind: "blank" }) }}
            secondaryAction={{ label: "从模板创建", onClick: () => show({ kind: "copy" }) }} />)}
        {!!options.length && <div className="profile-list">
            {options.map(bot => <article className="profile-row" key={bot.id} aria-label={bot.name}>
            <div className="profile-identity">
              <BotPortrait bot={bot} />
              <div><strong>{bot.name}</strong><p data-expanded="false"><span>{bot.role}</span></p></div>
            </div>
            <div className="profile-provider"><ProfileSummary profile={bot} providers={providers} /></div>
            <div className="member-actions">
              <Button type="button" variant="icon" aria-label="Bot 文档" data-tip="文档" aria-description={bot.name}
                ref={returning?.kind === "documents" && returning.bot.id === bot.id ? edit : undefined}
                disabled={!!bots.error} onClick={() => show({ kind: "documents", bot })}><Icon name="file" size={17} /></Button>
              <Button type="button" variant="icon" className="profile-edit" aria-label="编辑 Bot" data-tip="编辑" aria-description={bot.name}
                ref={returning?.kind === "edit" && returning.bot.id === bot.id ? edit : undefined}
                disabled={!!bots.error} onClick={() => show({ kind: "edit", bot })}><Icon name="chevronRight" size={17} /></Button>
            </div>
          </article>)}
        </div>}
      </div>}
  </div>;
}
