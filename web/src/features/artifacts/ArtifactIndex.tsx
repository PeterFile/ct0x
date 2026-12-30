import { useEffect, useMemo, useRef, useState, type RefObject } from "react";
import { errorText, projectPath, query, type ApiRequest } from "../../api/client";
import type { Page } from "../../api/types";
import { Icon } from "../../Icon";
import { Button } from "../../ui/Button";
import { formatShortDateTime } from "../../ui/format";
import { Input } from "../../ui/Input";
import { Data } from "../../ui/ReadState";
import { Select } from "../../ui/Select";
import { splitFilePath } from "../changes/DiffStat";
import type { ArtifactTarget } from "./ArtifactNavigation";
import { artifactKind, kindLabel } from "./artifactKind";
import type { ArtifactVersion } from "./preview";

type Filter = Omit<ArtifactTarget, "project_id"> & {
  q?: string;
  member_id?: string;
  repository_id?: string;
  kind?: string;
  private?: boolean;
  unresolved?: boolean;
};

type Props = {
  request: ApiRequest;
  target: ArtifactTarget;
  revision: number;
  current?: string;
  search: RefObject<HTMLInputElement | null>;
  unresolved: ReadonlySet<string>;
  onSelect: (versionID: string) => void;
};

const facets = [
  ["repository_id", "仓库", "repository_name"],
  ["channel_id", "频道", "channel_name"],
  ["task_id", "任务", "task_title"],
  ["member_id", "成员", "member_name"],
] as const;

type IndexPage = { path: string; items?: ArtifactVersion[]; loading?: boolean; more?: () => void; error?: string };

function useIndex(path: string, revision: number, request: ApiRequest) {
  const [page, setPage] = useState<IndexPage>();
  useEffect(() => {
    const controller = new AbortController();
    const { signal } = controller;
    const rows = new Map<string, ArtifactVersion>();
    const cursors = new Set<string>();
    async function load(before = "") {
      if (signal.aborted || cursors.has(before)) return;
      cursors.add(before);
      setPage(previous => ({
        path, loading: true, items: before ? [...rows.values()] : previous?.path === path ? previous.items : undefined,
      }));
      try {
        const result = await request<Page<ArtifactVersion>>(query(path, { limit: 100, before }), { signal });
        if (signal.aborted) return;
        for (const row of result.items ?? []) rows.set(row.id, row);
        const next = result.next_cursor;
        if (next && cursors.has(next)) throw new Error();
        setPage({ path, items: [...rows.values()], more: next ? () => void load(next) : undefined });
      } catch (cause) {
        if (!signal.aborted) setPage({ path, items: before ? [...rows.values()] : undefined, error: errorText(cause) });
      }
    }
    void load();
    return () => controller.abort();
  }, [path, revision, request]);
  return page?.path === path ? page : undefined;
}

export function ArtifactIndex({ target, request, revision, current, unresolved, onSelect, search }: Props) {
  const { project_id, ...initial } = target;
  const [filter, setFilter] = useState<Filter>(initial);
  const [expanded, setExpanded] = useState(false);
  const [term, setTerm] = useState("");
  const [attempt, setAttempt] = useState(0);
  const [limit, setLimit] = useState(100);
  const first = useRef(true);
  const { kind, private: materials, unresolved: issues, ...params } = filter;
  const path = query(projectPath(project_id) + "/artifacts", params);
  const page = useIndex(path, revision + attempt, request);
  const items = useMemo(() => page?.items?.filter(row => row.project_id === project_id &&
    (!filter.file_key || row.file_key === filter.file_key) && (!filter.run_id || row.run_id === filter.run_id) &&
    facets.every(([id]) => !filter[id] || row[id] === filter[id])), [page?.items, project_id, filter]);
  const visible = items?.filter(row => (!kind || artifactKind(row.path) === kind) &&
    (!issues || unresolved.has(row.artifact_id)) && (issues || !!materials === !!row.private));
  const hasFilters = Object.values(filter).some(Boolean);
  const scope = filter.run_id ? "本轮产物" : filter.task_id ? "任务产物" : filter.channel_id ? "频道产物" : "";
  const privateCount = items?.filter(row => row.private).length ?? 0;
  const more = page?.more && (visible?.length ?? 0) < limit ? page.more : undefined;
  const exact = target.file_key && items?.length === 1 && items[0];

  useEffect(() => {
    if (!first.current || !items || page?.loading) return;
    first.current = false;
    if (exact && filter.file_key === target.file_key) {
      setFilter(previous => ({ ...previous, file_key: undefined, private: !!exact.private }));
      onSelect(exact.id);
    }
  }, [items, exact, page?.loading, onSelect, filter.file_key, target.file_key]);
  useEffect(() => {
    more?.();
  }, [more]);
  useEffect(() => {
    if ((filter.q ?? "") === term.trim()) return;
    const timer = setTimeout(() => setFilter(previous => ({ ...previous, q: term.trim() || undefined })), 180);
    return () => clearTimeout(timer);
  }, [term, filter.q]);

  function update(changes: Filter) {
    setLimit(100);
    setFilter(previous => ({ ...previous, ...changes }));
  }

  return <nav className="artifact-index" aria-label="产物列表">
    <div className="artifact-tools">
      <Input ref={search} type="search" size="sm" aria-label="搜索产物" clearable value={term} placeholder="搜索名称、路径或来源" onValueChange={setTerm} />
      <Button variant="icon" aria-label="筛选产物" aria-expanded={expanded} onClick={() => setExpanded(!expanded)}>
        <Icon name="sliders" size={16} />
      </Button>
    </div>
    <div className="artifact-tools">
      <Select aria-label="文件类型" value={kind ?? ""} onChange={e => update({ kind: e.currentTarget.value })}>
        <option value="">全部类型</option>
        {Object.entries(kindLabel).map(([value, label]) => <option key={value} value={value}>{label}</option>)}
      </Select>
      <Button variant="ghost" size="xs" aria-pressed={!!issues} onClick={() => update({ unresolved: !issues })}>未解决批注</Button>
    </div>
    {expanded && <div className="artifact-facets">
      {facets.map(([id, label, name]) => {
        const options = new Map<string, string>();
        if (filter[id]) options.set(filter[id], filter[id]);
        for (const row of items ?? []) {
          const value = row[id];
          if (value) options.set(value, row[name] || value);
        }
        return <Select key={id} aria-label={"按" + label + "筛选"} value={filter[id] ?? ""}
          onChange={event => update({ [id]: event.currentTarget.value || undefined })}>
          <option value="">{"全部" + label}</option>
          {[...options].map(([value, title]) => <option key={value} value={value}>{title}</option>)}
        </Select>;
      })}
    </div>}
    {(hasFilters || !!privateCount || !!page?.more) && <div className="artifact-tools">
      {scope && <small>{scope}</small>}
      {!issues && (materials || !!privateCount || !!page?.more) && <Button variant="ghost" size="xs" aria-pressed={!!materials} onClick={() => update({ private: !materials })}>
        {materials ? "返回正式产物" : "任务材料"}{!materials && !!privateCount && " " + privateCount}
      </Button>}
      {hasFilters && <Button variant="link" onClick={() => {
        setFilter({});
        setTerm("");
        setLimit(100);
      }}>查看全部</Button>}
    </div>}
    <div className="artifact-rows" key={path}>
      <Data data={visible} loading={page?.loading || !!more} label="产物" error={page?.error} retry={() => setAttempt(n => n + 1)}
        empty={filter.file_key ? "未留存这次变更的文件版本" : hasFilters ? "没有匹配的产物" : "暂无产物"}>
        {visible?.slice(0, limit).map(row => {
          const { name, dir } = splitFilePath(row.path);
          const source = row.repository_name || row.repository_id;
          return <button type="button" key={row.id} className="artifact-row" aria-current={row.artifact_id === current || undefined}
            onClick={() => onSelect(row.id)}>
            <span><b>{name}</b><time dateTime={row.created_at}>{formatShortDateTime(row.created_at)}</time></span>
            <small>{[source, row.tree_id && "工作树 " + row.tree_id.slice(0, 8), dir, row.task_title || row.channel_name, row.member_name].filter(Boolean).join(" · ")}</small>
            {(issues && row.private || row.deleted || row.unavailable || unresolved.has(row.artifact_id)) &&
              <small>{[issues && row.private && "任务材料", row.deleted ? "已删除" : row.unavailable && "未留存内容",
                unresolved.has(row.artifact_id) && "有未解决批注"].filter(Boolean).join(" · ")}</small>}
          </button>;
        })}
        {page?.loading && <p role="status">正在读取产物…</p>}
        {(page?.more || (visible?.length ?? 0) > limit) &&
          <Button variant="link" onClick={() => setLimit(n => n + 100)}>加载更多产物</Button>}
      </Data>
    </div>
  </nav>;
}
