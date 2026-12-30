import { t } from "../../i18n/members";
import { useEffect, useMemo, useReducer, useState } from "react";
import type { MemoryFields, MemoryItem, MemorySource } from "../../api/botMemory";
import { api, errorText, projectPath } from "../../api/client";
import { readPages, useCatalog } from "../../api/queries";
import type { Channel, Project } from "../../api/types";
import type { MemoryDraft } from "./useBotDocuments";
import { Select } from "../../ui/Select";

function names(items: (Project | Channel)[]) {
  const seen = new Set<string>();
  const duplicate = new Set<string>();
  for (const { name } of items) {
    if (seen.has(name)) duplicate.add(name);
    seen.add(name);
  }
  return new Map(items.map(({ id, name }) => [id, duplicate.has(name) ? name + "（" + id + "）" : name]));
}

type ChannelNames = { attempt: number; names?: Map<string, string>; error?: string };

export function useMemoryScopes(items?: MemoryItem[], draft?: Pick<MemoryDraft, "project_id" | "candidate">, sources?: MemorySource[]) {
  const [attempt, retry] = useReducer(value => value + 1, 0);
  const catalog = useCatalog<Project>(api + "/projects", attempt);
  const projects = useMemo(() => names(catalog.data?.filter(item => !item.archived_at) ?? []), [catalog.data]);
  const selected = draft?.project_id;
  const source = draft?.candidate;
  const targets = useMemo(() => {
    const ids = new Set<string>();
    if (selected && projects.has(selected)) ids.add(selected);
    if (source && projects.has(source.project_id)) ids.add(source.project_id);
    for (const item of items ?? []) {
      if (item.channel_id && item.project_id && projects.has(item.project_id)) ids.add(item.project_id);
      if (item.source && projects.has(item.source.project_id)) ids.add(item.source.project_id);
    }
    for (const source of sources ?? []) if (projects.has(source.project_id)) ids.add(source.project_id);
    return ids;
  }, [projects, items, selected, sources, source]);
  const [channels, setChannels] = useState(new Map<string, ChannelNames>());
  useEffect(() => {
    const controller = new AbortController();
    const { signal } = controller;
    for (const id of targets) {
      if (channels.get(id)?.attempt === attempt) continue;
      readPages<Channel>(projectPath(id) + "/channels", signal).then(choices => {
        const active = names(choices.filter(item => !item.archived_at && item.project_id === id));
        if (!signal.aborted) setChannels(previous => new Map(previous).set(id, { attempt, names: active }));
      }, error => {
        if (!signal.aborted) setChannels(previous => new Map(previous).set(id, { attempt, error: errorText(error) }));
      });
    }
    return () => controller.abort();
  }, [targets, attempt]);
  const visible = [...targets].filter(id => !draft || id === selected || id === source?.project_id).map(id => channels.get(id));
  const loading = catalog.revision !== attempt || visible.some(value => value?.attempt !== attempt);
  const error = !loading && (catalog.error || visible.find(value => value?.error)?.error);
  function label({ project_id, channel_id, private: privateOnly }: Partial<MemoryFields>) {
    if (privateOnly) return project_id ? t("项目 {0}", projects.get(project_id) ?? project_id) + " · " + t("仅限私聊") : t("仅限私聊");
    if (!project_id) return t("此 Bot 跨频道");
    const project = t("项目 {0}", projects.get(project_id) ?? project_id);
    return channel_id ? t("{0} 频道 {1}", project, channels.get(project_id)?.names?.get(channel_id) ?? channel_id) : project;
  }
  function available({ project_id, channel_id }: MemoryFields) {
    return !project_id || projects.has(project_id) && (!channel_id || channels.get(project_id)?.names?.has(channel_id));
  }
  const projectsLocked = catalog.revision !== attempt || !!catalog.error;
  const missingSource = !!source && !loading && !error &&
    (!projects.has(source.project_id) || !channels.get(source.project_id)?.names?.has(source.channel_id));
  return { projects, projectsLocked, channels: selected ? channels.get(selected)?.names : undefined,
    missingSource, loading, error, retry, label, available };
}

export type Scopes = ReturnType<typeof useMemoryScopes>;

export function ScopeFields({ draft, edit, scopes }: {
  draft: MemoryDraft; edit: (draft: MemoryDraft) => void; scopes: Scopes;
}) {
  const { projects, channels, loading, error } = scopes;
  const { project_id, channel_id } = draft;
  return <div className="memory-scopes">
    <label className="ws-field">{t("适用项目")}
      <Select value={project_id ?? ""} disabled={scopes.projectsLocked}
        onChange={event => edit({ ...draft, project_id: event.currentTarget.value || undefined, channel_id: undefined })}>
        <option value="">{draft.private ? t("仅限私聊") : t("此 Bot 跨频道")}</option>
        {project_id && !projects.has(project_id) && <option disabled value={project_id}>{project_id}</option>}
        {[...projects].map(([id, name]) => <option key={id} value={id}>{name}</option>)}
      </Select>
    </label>
    <label className="ws-field">{t("适用频道")}
      <Select value={channel_id ?? ""} disabled={!!draft.private || !project_id || !channels || loading || !!error}
        onChange={event => edit({ ...draft, channel_id: event.currentTarget.value || undefined })}>
        <option value="">{draft.private ? t("仅限私聊") : project_id ? t("项目内全部频道") : t("先选择项目")}</option>
        {channel_id && !channels?.has(channel_id) && <option disabled value={channel_id}>{channel_id}</option>}
        {channels && [...channels].map(([id, name]) => <option key={id} value={id}>{name}</option>)}
      </Select>
    </label>
  </div>;
}
