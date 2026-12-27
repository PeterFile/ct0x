import { useId, useLayoutEffect, useRef, useState } from "react";
import { createPortal } from "react-dom";
import { errorText, request, type RequestOptions } from "../../api/client";
import { useQuery } from "../../api/queries";
import type { Project, ProjectRepository, ProjectRepositoryInput, ProjectRepositoryUpdate, RepositorySetupConfirmation, RepositorySetupPreview } from "../../api/types";
import { Icon } from "../../Icon";
import { Button } from "../../ui/Button";
import { Drawer } from "../../ui/Drawer";
import { openDialogStep } from "../../ui/dialogStep";
import { DirectoryField } from "../directories/DirectoryField";
import "./repositories.css";

type Props = { project: Project; path: string; trigger: HTMLButtonElement; onClose: () => void; onMutation: () => void };
type Draft = { repo?: ProjectRepository; name: string; root: string; setup: string };
const defaultSetup = ".agent-workspace/setup.sh";

function edit(repo?: ProjectRepository): Draft {
  return { repo, name: repo?.name ?? "", root: repo?.root_path ?? "", setup: repo?.setup_path ?? defaultSetup };
}

function SetupPreview({ path, repo, busy, onWrite, onRefresh }: {
  path: string; repo: ProjectRepository; busy: boolean;
  onRefresh: () => void;
  onWrite: (path: string, options: RequestOptions) => Promise<void>;
}) {
  const [revision, setRevision] = useState(0);
  const [confirmed, setConfirmed] = useState(false);
  const [expired, setExpired] = useState(false);
  const result = useQuery<RepositorySetupPreview>(path, revision);
  const current = "revision" in result && result.revision === revision ? result : undefined;
  const preview = !current?.error && !expired ? current?.data : undefined;
  const matches = preview?.path === repo.setup_path;

  function refresh() {
    onRefresh();
    setExpired(false);
    setConfirmed(false);
    setRevision(n => n + 1);
  }

  function trust() {
    if (!confirmed || !matches || !preview?.preview_id || !preview.expires_at) return;
    const body: RepositorySetupConfirmation = { confirm: true, preview_id: preview.preview_id, expires_at: preview.expires_at };
    setConfirmed(false);
    setExpired(true);
    void onWrite(path + "/trust", { method: "PUT", body });
  }

  return <section className="repository-script" aria-label="脚本预览">
    <div className="page-heading">
      <strong>脚本预览</strong>
      <button type="button" className="button-link" disabled={busy || !current} onClick={refresh}>重新预览</button>
    </div>
    {!current && <p role="status">正在核对脚本…</p>}
    {current?.error && <p role="alert">{current.error}</p>}
    {preview && !matches && <p role="alert">脚本路径已改变，请返回仓库列表重新读取。</p>}
    {preview && matches && <>
      <small>当前提交 <code>{preview.commit}</code></small>
      {preview.content ? <>
        <small>SHA-256 <code>{preview.sha256}</code></small>
        <pre tabIndex={0} aria-label="初始化脚本原文">{preview.content}</pre>
        <p>信任后，新建任务工作树会在模型启动前离线运行脚本。确认时不会执行。后续提交中脚本内容不变，信任仍然有效。请核对脚本调用的其他文件，它们不在摘要中。</p>
        <small>使用 Bash，限时 2 分钟。提供 cp、mkdir、touch、sed 等文件和文本命令。未处理的命令或管道错误会中止初始化。</small>
        {preview.trusted ? <p role="status">已信任当前内容</p> : <>
          {repo.has_trust && <p role="alert">脚本内容已改变。重新确认或撤销信任后，任务才能继续启动。</p>}
          <label className="repository-consent">
            <input type="checkbox" checked={confirmed} disabled={busy} onChange={event => setConfirmed(event.currentTarget.checked)} />
            我已核对脚本原文，同意执行当前内容
          </label>
          <button type="button" className="primary" disabled={!confirmed || busy || !preview.preview_id} onClick={trust}>信任此脚本</button>
        </>}
      </> : repo.has_trust ? <p role="alert">找不到已信任的脚本。请恢复脚本或撤销信任，再启动任务。</p> : <p>未找到默认脚本，无需初始化。</p>}
    </>}
    {(repo.has_trust || preview?.trusted) && <button type="button" className="button-secondary" disabled={busy}
      onClick={() => void onWrite(path + "/trust", { method: "DELETE" })}>撤销信任</button>}
  </section>;
}

export default function RepositorySettings({ project, path, trigger, onClose, onMutation }: Props) {
  const dialog = useRef<HTMLDialogElement>(null);
  const heading = useRef<HTMLHeadingElement>(null);
  const title = useId();
  const drawer = useRef<HTMLDialogElement>(null);
  const previous = useRef<HTMLButtonElement>(null);
  const [editorTrigger, setEditorTrigger] = useState<HTMLButtonElement>();
  const [draft, setDraft] = useState<Draft>();
  const [revision, setRevision] = useState(0);
  const [confirm, setConfirm] = useState<"discard" | "remove">();
  const [busy, setBusy] = useState(false);
  const [failure, setFailure] = useState("");
  const [notice, setNotice] = useState("");
  const repos = useQuery<ProjectRepository[]>(path, revision);
  const loading = !("revision" in repos && repos.revision === revision);
  const repo = draft?.repo;
  const dirty = draft && (draft.name !== (repo?.name ?? "") || draft.root !== (repo?.root_path ?? "") || draft.setup !== (repo?.setup_path ?? defaultSetup));
  const endpoint = repo ? path + "/" + encodeURIComponent(repo.id) : path;

  useLayoutEffect(() => {
    const restore = openDialogStep(dialog.current!, trigger);
    heading.current?.focus();
    return restore;
  }, [trigger]);
  useLayoutEffect(() => {
    if (!editorTrigger) return;
    previous.current = editorTrigger;
    drawer.current?.querySelector<HTMLElement>(confirm ? "footer button" : "h2")?.focus();
  }, [editorTrigger, repo?.id, confirm]);
  useLayoutEffect(() => {
    if (editorTrigger || !previous.current) return;
    if (loading) {
      heading.current?.focus();
      return;
    }
    if (document.activeElement === heading.current && previous.current.isConnected && !previous.current.disabled) previous.current.focus();
    previous.current = null;
  }, [editorTrigger, loading]);

  function show(next?: Draft, button?: HTMLButtonElement) {
    setFailure("");
    setNotice("");
    if (next) {
      if (button) setEditorTrigger(button);
      setDraft(next);
      setConfirm(undefined);
    } else {
      setEditorTrigger(undefined);
      setRevision(n => n + 1);
    }
  }

  function back() {
    if (busy) return;
    if (!editorTrigger) onClose();
    else if (confirm) setConfirm(undefined);
    else if (dirty) setConfirm("discard");
    else show();
  }

  async function write(url: string, options: RequestOptions) {
    if (busy) return;
    setBusy(true);
    setFailure("");
    setNotice("");
    try {
      const saved = await request<ProjectRepository>(url, options);
      if (!saved?.id || saved.project_id !== project.id || saved.node_id !== project.node_id || repo && saved.id !== repo.id) {
        setFailure("无法核对仓库回执，请返回列表重新读取。");
        return;
      }
      const removed = options.method === "DELETE" && url === endpoint;
      show(removed ? undefined : edit(saved));
      if (removed) setNotice("已移除仓库，保留本机目录。");
      else if (options.method === "PATCH") setNotice("仓库设置已保存。");
      else if (options.method === "DELETE") setNotice("已撤销信任。");
      onMutation();
    } catch (error) {
      setFailure(errorText(error));
    } finally {
      setBusy(false);
    }
  }

  function save() {
    if (!draft || !draft.name.trim() || !draft.setup.trim() || !draft.root) return;
    if (repo) {
      const body: ProjectRepositoryUpdate = { revision: repo.revision, setup_path: draft.setup };
      if (!repo.primary) body.name = draft.name.trim();
      void write(endpoint, { method: "PATCH", body });
    } else {
      const body: ProjectRepositoryInput = { name: draft.name.trim(), root_path: draft.root, setup_path: draft.setup };
      void write(endpoint, { method: "POST", body });
    }
  }

  return createPortal(<>
    <dialog ref={dialog} className="ui-dialog repository-dialog" aria-labelledby={title}
      onCancel={event => { event.preventDefault(); event.stopPropagation(); back(); }}
      onClick={event => { if (event.target === event.currentTarget) back(); }}>
      <header className="ui-dialog-header">
        <h2 id={title} ref={heading} tabIndex={-1}>项目仓库<span>{project.name}</span></h2>
      </header>
      <div className="ui-dialog-body ws-form">
        {notice && !editorTrigger && <p role="status">{notice}</p>}
        {repos.error && <p role="alert">{repos.error} <button type="button" className="button-link" onClick={() => setRevision(n => n + 1)}>重新读取仓库</button></p>}
        {loading && <p role="status">正在读取仓库…</p>}
        {!loading && repos.data?.length === 0 && !repos.error && <p>尚未添加仓库</p>}
        {repos.data?.map(item => <button type="button" key={item.id} className="repository-row" aria-label={"管理仓库 " + item.name}
          disabled={loading || !!repos.error} onClick={event => show(edit(item), event.currentTarget)}>
          <Icon name="folder" size={16} />
          <span><strong>{item.name}</strong>{item.primary && <small>主仓库</small>}<code>{item.root_path}</code></span>
          <Icon name="settings" size={15} />
        </button>)}
      </div>
      <footer className="ui-dialog-footer">
        <button type="button" className="button-secondary" onClick={back}>返回项目设置</button>
        <button type="button" className="primary" disabled={loading || !repos.data || !!repos.error}
          onClick={event => show(edit(), event.currentTarget)}>添加仓库</button>
      </footer>
    </dialog>
    <Drawer ref={drawer} open={!!editorTrigger} trigger={editorTrigger} onDismiss={back} busy={busy}
      onExitComplete={() => { setDraft(undefined); setConfirm(undefined); }}
      className="repository-dialog" bodyClassName="ws-form" closeLabel="关闭仓库编辑"
      title={repo ? "仓库设置" : "添加仓库"} description={repo?.name || project.name}
      aria-label={(repo ? "仓库设置 " : "添加仓库 ") + (repo?.name || project.name)}
      footer={<>
        {failure && <p role="alert">{failure}</p>}
        {confirm ? <>
          <Button size="sm" variant="secondary" disabled={busy} onClick={back}>{confirm === "remove" ? "取消" : "继续编辑"}</Button>
          <Button size="sm" variant="destructive" disabled={busy} loading={busy}
            onClick={() => confirm === "remove" ? void write(endpoint, { method: "DELETE" }) : show()}>
            {confirm === "remove" ? "确认移除" : "放弃修改"}
          </Button>
        </> : <>
          <Button size="sm" variant="secondary" disabled={busy} onClick={back}>返回仓库列表</Button>
          {draft && (!repo || dirty) && <Button size="sm" disabled={busy || !draft.name.trim() || !draft.root || !draft.setup.trim()}
            loading={busy} onClick={save}>{repo ? "保存仓库设置" : "确认添加"}</Button>}
        </>}
      </>}>
      {!confirm && !dirty && notice && editorTrigger && <p role="status">{notice}</p>}
      {confirm ? <p role="alert">{confirm === "remove" ? "从项目移除「" + repo?.name + "」并撤销脚本信任。保留本机目录，之后可以重新添加。" :
        "返回列表会放弃未保存的仓库设置。"}</p> : draft && <>
        {repo ? <code>{repo.root_path}</code> : <DirectoryField label="仓库根目录" path={draft.root} disabled={busy}
          hintText="选择本机 Git 仓库根目录。添加仓库不会更换项目主目录。"
          onSelect={root => setDraft({ ...draft, root, name: draft.name || root.split("/").at(-1) || "" })} />}
        {!repo?.primary && <label><span className="ws-field-label">仓库名称</span>
          <input className="ui-kit ui-field" value={draft.name} disabled={busy} onChange={event => setDraft({ ...draft, name: event.currentTarget.value })} />
        </label>}
        <label><span className="ws-field-label">初始化脚本相对路径</span>
          <input className="ui-kit ui-field repository-path" spellCheck={false} value={draft.setup} disabled={busy}
            onChange={event => setDraft({ ...draft, setup: event.currentTarget.value })} />
        </label>
        {!repo ? <small>添加后可预览已提交的脚本。默认路径没有脚本时跳过初始化。</small> :
          dirty ? <small>保存后重新预览脚本。修改路径会撤销原有信任。</small> :
          <SetupPreview key={repo.revision} path={endpoint + "/setup"} repo={repo} busy={busy} onWrite={write}
            onRefresh={() => { setFailure(""); setNotice(""); }} />}
        {repo && !repo.primary && <div className="tree-danger-row">
          <small>只解除绑定，保留本机目录。</small>
          <button type="button" className="danger-ghost" disabled={busy || dirty} onClick={() => setConfirm("remove")}>移除仓库</button>
        </div>}
      </>}
    </Drawer>
  </>, document.body);
}
