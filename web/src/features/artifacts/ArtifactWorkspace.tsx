import { useCallback, useContext, useLayoutEffect, useMemo, useRef, useState, type ReactNode } from "react";
import { createPortal } from "react-dom";
import { projectPath, query, type ApiRequest } from "../../api/client";
import { useCatalog } from "../../api/queries";
import { Icon } from "../../Icon";
import { Button } from "../../ui/Button";
import { DialogSurface, useDialogExit } from "../../ui/Dialog";
import { EmptyState } from "../../ui/EmptyState";
import { formatDateTime, formatShortDateTime } from "../../ui/format";
import { Data } from "../../ui/ReadState";
import { Select } from "../../ui/Select";
import { ChangeProjects } from "../changes/ChangeProjects";
import { splitFilePath } from "../changes/DiffStat";
import { useRead } from "../operations/shared";
import { ArtifactIndex } from "./ArtifactIndex";
import type { ArtifactJump, ArtifactTarget } from "./ArtifactNavigation";
import { artifactKind, kindLabel } from "./artifactKind";
import Preview from "./ArtifactPreview";
import type { ArtifactVersion, PreviewSource } from "./preview";
import { useArtifactNotes } from "./useArtifactNotes";
import "./workspace.css";

type Props = {
  target: ArtifactTarget;
  trigger: HTMLElement | null;
  request: ApiRequest;
  revision: number;
  access: number;
  onClose: () => void;
  onJump: ArtifactJump;
};

type Selection = { id: string; compareID?: string; artifactID?: string };

function useSource(projectID: string, id: string | undefined, request: ApiRequest, access: number) {
  const path = id && projectPath(projectID) + "/artifacts/versions/" + encodeURIComponent(id);
  const result = useRead<ArtifactVersion>({ request, revision: access }, path, true);
  const data = result.data;
  const mismatch = data && (data.project_id !== projectID || data.id !== id || !data.artifact_id);
  const source = useMemo<PreviewSource | undefined>(() => {
    if (!data || mismatch) return;
    const url = path + "/content";
    const resources = new Set(data.resources?.filter(row => !row.unavailable).map(row => row.path));
    return {
      version: data,
      url,
      resourceURL(name) {
        if (!resources.has(name)) throw new Error("此资源未在该版本中留存");
        return query(url, { resource: name });
      },
    };
  }, [path, data, mismatch]);
  return { ...result, data: source, error: mismatch ? "版本与所选产物不符" : result.error };
}

function SourceDetails({ item, onJump }: { item: ArtifactVersion; onJump: ArtifactJump }) {
  const project = useContext(ChangeProjects)?.find(entry => entry.id === item.project_id);
  return <section className="artifact-details" aria-label={"版本 " + item.version + " 来源"}>
    <h3>版本 {item.version} · {formatDateTime(item.created_at)}</h3>
    <div className="artifact-links">
      {item.trigger_message_id && <Button variant="link" onClick={() => onJump(item, "request")}>原始要求</Button>}
      {item.reply_message_id && <Button variant="link" onClick={() => onJump(item, "message")}>成员回复</Button>}
      {item.task_id && <Button variant="link" onClick={() => onJump(item, "task")}>查看任务</Button>}
      <Button variant="link" onClick={() => onJump(item, "run")}>运行记录</Button>
    </div>
    <dl>{[
      ["项目", project?.name ?? item.project_id],
      ["仓库", item.repository_name ?? item.repository_id],
      ["工作树", item.tree_id],
      ["路径", item.path],
      ["原路径", item.old_path],
      ["类型", kindLabel[artifactKind(item.path)]],
      ["文件大小", !item.deleted && !item.unavailable && item.size.toLocaleString("zh-CN") + " 字节"],
      ["关联资源", !!item.resources?.length && item.resources.length + " 项"],
      ["频道", item.channel_name ?? item.channel_id],
      ["子区", item.subarea_id],
      ["任务", item.task_title ?? item.task_id],
      ["执行成员", item.member_name ?? item.member_id],
      ["运行", item.run_id],
      ["归属", attribution(item)],
      ["版本标识", item.id],
      ["内容摘要", item.digest],
    ].map(([name, value]) => value && <div key={String(name)}><dt>{name}</dt><dd>{value}</dd></div>)}</dl>
  </section>;
}

function attribution(item: ArtifactVersion) {
  if (item.attribution === "conflict") return "副本有冲突，未写入原目录";
  if (item.private) return "任务材料";
  if (item.attribution !== "isolated") return "归属不确定，可能包含同时保存的修改";
  return item.tree_id ? "独立工作树" : "独立副本";
}

function VersionMenu({ versions, selected, choose }: {
  versions: ArtifactVersion[];
  selected: Selection;
  choose: (id: string, compareID?: string) => void;
}) {
  const { id, compareID } = selected;
  const current = versions.find(item => item.id === id);
  const available = versions.filter(item => item.id !== id && !item.deleted && !item.unavailable);
  const other = available.find(item => current && item.version < current.version) ?? available.at(-1);
  function picker(value: string, opposite?: string, previous?: boolean) {
    return <Select aria-label={previous ? "比较版本" : "查看版本"} value={value}
      onChange={event => {
        const chosen = event.currentTarget.value;
        const a = versions.find(row => row.id === chosen);
        const b = versions.find(row => row.id === opposite);
        if (a && b && a.version < b.version) choose(b.id, a.id);
        else choose(chosen, opposite);
      }}>
      {versions.map(row => <option key={row.id} value={row.id}
        disabled={row.id === opposite || !!opposite && (row.deleted || !!row.unavailable)}>
        v{row.version} · {formatShortDateTime(row.created_at)} · {row.member_name || row.member_id}
        {row.deleted ? " · 已删除" : row.unavailable ? " · 内容不可用" : ""}
      </option>)}
    </Select>;
  }
  return <>
    {compareID && <>{picker(compareID, id, true)}<span>与</span></>}
    {picker(id, compareID)}
    {(compareID || other && current && !current.deleted && !current.unavailable) && <Button variant="ghost" size="xs"
      aria-pressed={!!compareID} onClick={() => {
        if (compareID) choose(id);
        else if (other && current) {
          if (other.version < current.version) choose(current.id, other.id);
          else choose(other.id, current.id);
        }
      }}>{compareID ? "结束比较" : "比较版本"}</Button>}
  </>;
}

type Position = { path: number[]; top: number; left: number };

function ReadingArea({ children, restore, save }: {
  children: ReactNode;
  restore?: Position;
  save: (position: Position) => void;
}) {
  const container = useRef<HTMLDivElement>(null);
  const initial = useRef(restore);
  useLayoutEffect(() => {
    const item = initial.current;
    if (!item || !container.current) return;
    const root = container.current;
    const observer = new MutationObserver(apply);
    function apply() {
      if (!item) return;
      let node: Element | undefined = root;
      for (const i of item.path) node = node?.children[i];
      if (!node || node.scrollHeight - node.clientHeight < item.top || node.scrollWidth - node.clientWidth < item.left) return;
      observer.disconnect();
      node.scrollTop = item.top;
      node.scrollLeft = item.left;
    }
    observer.observe(root, { childList: true, subtree: true });
    apply();
    return () => observer.disconnect();
  }, []);
  return <div className="artifact-preview" ref={container} onScrollCapture={event => {
    const element = event.target;
    if (!(element instanceof HTMLElement)) return;
    const path: number[] = [];
    let node = element;
    while (node !== event.currentTarget && node.parentElement) {
      path.unshift(Array.prototype.indexOf.call(node.parentElement.children, node));
      node = node.parentElement;
    }
    if (node === event.currentTarget) save({ path, top: element.scrollTop, left: element.scrollLeft });
  }}>{children}</div>;
}

export default function ArtifactWorkspace({ target, trigger, request, revision, access, onClose, onJump }: Props) {
  const projectID = target.project_id;
  const project = useContext(ChangeProjects)?.find(row => row.id === projectID);
  const dialog = useDialogExit(onClose);
  const [selected, select] = useState<Selection>();
  const [page, setPage] = useState<"index" | "preview" | "details">("index");
  const [retry, reload] = useState(0);
  const primary = useSource(projectID, selected?.id, request, access);
  const secondary = useSource(projectID, selected?.compareID, request, access);
  const version = primary.data?.version;
  const compare = secondary.data?.version;
  const artifactID = selected?.artifactID ?? version?.artifact_id;
  const versions = useCatalog<ArtifactVersion>(artifactID ?
    query(projectPath(projectID) + "/artifacts", { artifact_id: artifactID }) : "", revision + access + retry, request);
  const choices = versions.data?.filter(item => item.project_id === projectID && item.artifact_id === artifactID);
  const choose = useCallback((id: string, compareID?: string, artifactID?: string) => {
    select({ id, compareID, artifactID });
    setPage("preview");
  }, []);
  const notes = useArtifactNotes({ projectID, request, version, compare, onOpen: choose, access, turnRevision: revision });
  const search = useRef<HTMLInputElement>(null);
  const heading = useRef<HTMLHeadingElement>(null);
  const reading = useRef(new Map<string, Position>());
  const key = JSON.stringify([selected?.id, selected?.compareID]);
  useLayoutEffect(() => {
    if (page === "index") search.current?.focus({ preventScroll: true });
    else heading.current?.focus({ preventScroll: true });
  }, [page]);
  const mismatch = version && (version.artifact_id !== artifactID ||
    compare && !notes.relatedResult && (version.artifact_id !== compare.artifact_id || compare.version >= version.version));
  const error = primary.error ?? secondary.error ?? (mismatch ? "请选择同一产物的两个不同版本" : undefined);
  const content = selected?.compareID && !compare || error ? undefined : primary.data;
  const name = version && splitFilePath(version.path).name;
  const issue = version?.unavailable || compare?.unavailable;
  const indexVisible = page === "index" && !notes.open;
  function returnToList() {
    select(undefined);
    setPage("index");
  }
  function dismiss() {
    if (notes.open) return notes.closePanel();
    if (page === "details") return setPage("preview");
    if (page === "preview" && window.matchMedia?.("(width < 58rem)").matches) return returnToList();
    dialog.onDismiss();
  }
  return createPortal(<DialogSurface {...dialog} trigger={trigger} onDismiss={dismiss} className="ui-dialog artifact-workspace"
    aria-label="项目产物" data-page={page} data-notes={notes.open || undefined}
    onKeyDown={event => {
      if ((event.metaKey || event.ctrlKey) && event.key.toLowerCase() === "f") event.stopPropagation();
    }}>
    <header className="artifact-header">
      {selected && !indexVisible && !notes.open && <Button variant="icon" className="artifact-back"
        aria-label="返回产物列表" onClick={returnToList}><Icon name="back" size={16} /></Button>}
      <h2 tabIndex={-1} ref={heading}>
        {indexVisible ? (project?.name ? project.name + " · 产物" : "项目产物") : name || "项目产物"}
      </h2>
      {notes.toolbar}
      <Button variant="icon" aria-label="关闭产物" onClick={dialog.onDismiss}><Icon name="close" size={16} /></Button>
    </header>
    <div className="artifact-layout">
      <ArtifactIndex key={access} target={target} request={request} revision={revision} current={version?.artifact_id}
        unresolved={notes.unresolved} onSelect={choose} search={search} />
      <section className="artifact-content" aria-label="产物预览">
        {!selected ? <EmptyState className="artifact-empty" icon={<Icon name="file" />} compact align="center" title="选择产物查看内容与历史版本" /> : <>
          <div className="artifact-versions">
            {notes.relatedResult && version && compare ? <>
              <span>原稿 v{compare.version} 与返工稿 v{version.version}</span>
              <Button size="xs" variant="ghost" onClick={() => choose(version.id)}>结束比较</Button>
            </> : choices?.length ? <VersionMenu versions={choices} selected={selected} choose={(id, other) => choose(id, other, artifactID)} /> : null}
            {version && <Button variant="ghost" size="xs" aria-pressed={page === "details"}
              onClick={() => setPage(page === "details" ? "preview" : "details")}>{page === "details" ? "返回内容" : "来源"}</Button>}
          </div>
          {versions.error && <Data label="版本历史" error={versions.error} data={undefined} retry={() => reload(n => n + 1)} />}
          <Data data={content} error={error} label="版本内容" retry={() => { primary.retry(); secondary.retry(); }}>
            {content && version && <>
              <div className="artifact-meta">
                <span>{[version.repository_name || version.repository_id, version.path, version.member_name].filter(Boolean).join(" · ")}</span>
                {(version.attribution !== "isolated" || version.private) && <small>{attribution(version)}</small>}
              </div>
              {page === "details" && <div className="artifact-origins">
                {compare && <SourceDetails item={compare} onJump={onJump} />}
                <SourceDetails item={version} onJump={onJump} />
              </div>}
              {page !== "details" && (version.deleted || compare?.deleted ? <EmptyState className="artifact-empty" title="文件在此版本中已删除，请选择其他版本" /> :
                issue ? <EmptyState className="artifact-empty" title="此版本未留存内容" description={issue} /> :
                  <ReadingArea key={key} restore={notes.preview.focus ? undefined : reading.current.get(key)}
                    save={position => reading.current.set(key, position)}>
                    <Preview {...content} compare={secondary.data} {...notes.preview} />
                  </ReadingArea>)}
            </>}
          </Data>
        </>}
      </section>
      {notes.open && <div className="artifact-note-panel">{notes.panel}</div>}
    </div>
  </DialogSurface>, document.body);
}
