import { useLayoutEffect, useRef, useState } from "react";
import { errorText, request, type RequestOptions } from "../../api/client";
import { useQuery } from "../../api/queries";
import type { Project, ProjectRepository, ProjectRepositoryInput, ProjectRepositoryUpdate, RepositorySetupConfirmation, RepositorySetupPreview } from "../../api/types";
import { Icon } from "../../Icon";
import { Button } from "../../ui/Button";
import { AlertBanner } from "../../ui/Alert";
import { EmptyState } from "../../ui/EmptyState";
import { Toast } from "../../ui/Toast";
import { Disclosure } from "../../ui/Accordion";
import { Badge } from "../../ui/Badge";
import { Check } from "../../ui/FormControls";
import { Data } from "../../ui/ReadState";
import { TechnicalFacts } from "../../ui/RecordDisplay";
import { Input } from "../../ui/Input";
import { DirectoryPicker } from "../directories/DirectoryField";
import type { useRepositoryEditor } from "./repositoryEditor";
import "./repositories.css";

export type Props = {
  project: Project;
  path: string;
  navigation: ReturnType<typeof useRepositoryEditor>;
  busy: boolean;
  setBusy: (busy: boolean) => void;
  onMutation: () => void;
};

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
    if (busy || !confirmed || !matches || !preview?.preview_id || !preview.expires_at) return;
    const body: RepositorySetupConfirmation = { confirm: true, preview_id: preview.preview_id, expires_at: preview.expires_at };
    setConfirmed(false);
    setExpired(true);
    void onWrite(path + "/trust", { method: "PUT", body });
  }

  return <section className="repository-script" aria-label="脚本预览">
    <div className="page-heading">
      <strong>脚本预览</strong>
      <Button type="button" variant="link" disabled={busy || !current} onClick={refresh}>重新预览</Button>
    </div>
    {!current && <p role="status">正在核对脚本…</p>}
    {current?.error && <AlertBanner size="sm" variant="danger" title={current.error} />}
    {preview && !matches && <AlertBanner size="sm" variant="warning" title="脚本路径已改变，请返回仓库列表重新读取。" />}
    {preview && matches && <>
      <TechnicalFacts label="查看版本与摘要" rows={[["当前提交", preview.commit], ["SHA-256", preview.sha256]]} />
      {preview.content ? <>
        <pre tabIndex={0} aria-label="初始化脚本原文">{preview.content}</pre>
        <p>信任后，新建任务工作树会自动离线运行脚本。脚本调用的其他文件不在摘要中，请一并核对。</p>
        <Disclosure label="脚本如何运行">
          <p>确认时不会执行。只要脚本内容不变，后续提交仍然有效。</p>
          <p>模型启动前用 Bash 执行，限时 2 分钟。支持 cp、mkdir、touch、sed 等命令。未处理的命令或管道错误会中止初始化。</p>
        </Disclosure>
        {preview.trusted ? <p role="status">已信任当前内容</p> : <>
          {repo.has_trust && <AlertBanner size="sm" variant="warning" title="脚本内容已改变。重新确认或撤销信任后，任务才能继续启动。" />}
          <Check name="confirm" checked={confirmed} disabled={busy} onChange={setConfirmed} label="我已核对脚本原文，同意执行当前内容" />
          <Button type="button" variant="primary" disabled={!confirmed || busy || !preview.preview_id || !preview.expires_at} onClick={trust}>信任此脚本</Button>
        </>}
      </> : repo.has_trust ? <AlertBanner size="sm" variant="warning" title="找不到已信任的脚本。请恢复脚本或撤销信任，再启动任务。" /> : <p>未找到默认脚本，无需初始化。</p>}
    </>}
    {(repo.has_trust || preview?.trusted) && <Button type="button" variant="secondary" disabled={busy}
      onClick={() => void onWrite(path + "/trust", { method: "DELETE" })}>撤销信任</Button>}
  </section>;
}

export default function RepositorySettings({ project, path, navigation, onMutation, busy, setBusy }: Props) {
  const { editor: draft, dirty, edit, setEditor, back } = navigation;
  const [revision, setRevision] = useState(0);
  const [failure, setFailure] = useState("");
  const [notice, setNotice] = useState("");
  const repos = useQuery<ProjectRepository[]>(draft ? "" : path, revision);
  const loading = repos.revision !== revision;
  const repo = draft?.repo;
  const endpoint = repo ? path + "/" + encodeURIComponent(repo.id) : path;
  const panel = useRef<HTMLElement>(null);
  const previous = useRef<string | undefined>(undefined);
  const step = draft?.step;
  const lastStep = useRef(step);

  useLayoutEffect(() => {
    const node = panel.current;
    const from = lastStep.current;
    lastStep.current = step;
    if (!node || step === "directory") return;
    if (step) {
      const focus = step !== "edit" ? ".repository-actions button" :
        from === "directory" ? ".repository-browse" : from === "remove" ? ".danger-ghost" : "h3";
      node.querySelector<HTMLElement>(focus)?.focus();
    } else if (previous.current !== undefined) {
      if (from) node.focus();
      if (loading) return;
      if (document.activeElement === node) {
        const row = Array.from(node.querySelectorAll<HTMLButtonElement>("button[data-repository]"))
          .find(item => item.dataset.repository === previous.current);
        (row ?? node.querySelector<HTMLButtonElement>(".repository-add, .repository-empty button"))?.focus();
      }
      previous.current = undefined;
    }
  }, [step, repo?.id, loading]);

  function start(item?: ProjectRepository) {
    previous.current = item?.id ?? "";
    setRevision(n => n + 1);
    setFailure("");
    setNotice("");
    edit(item);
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
      if (removed) {
        setEditor(undefined);
        setNotice("已移除仓库，保留本机目录。");
      } else {
        edit(saved);
        if (options.method === "PATCH") setNotice("仓库设置已保存。");
        else if (options.method === "DELETE") setNotice("已撤销信任。");
      }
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

  const feedback = notice && <Toast items={[{ id: "repository", title: notice, variant: "success", dismissible: false }]}
    onDismiss={() => setNotice("")} />;
  if (!draft) return <section className="repository-panel" aria-label="仓库列表" ref={panel} tabIndex={-1}>
    {feedback}
    <Data data={loading ? undefined : repos.data} loading={loading} error={loading ? undefined : repos.error}
      label="仓库" skeleton="rows" retry={() => { panel.current?.focus(); setRevision(n => n + 1); }}
      empty={<EmptyState compact align="center" announce={false} title="尚未添加仓库" className="repository-empty"
        primaryAction={{ label: "添加仓库", onClick: () => start() }} />}>
      {repos.data?.map(item => <button type="button" key={item.id} className="repository-row" aria-label={"管理仓库 " + item.name}
        data-repository={item.id} disabled={!!repos.error} onClick={() => start(item)}>
        <span><strong>{item.name}</strong>{item.primary && <Badge size="sm">主仓库</Badge>}<code>{item.root_path}</code></span>
        <Icon name="chevronRight" size={15} />
      </button>)}
    </Data>
    {(loading || !repos.data || !!repos.error || repos.data.length > 0) &&
      <Button className="repository-add" disabled={loading || !repos.data || !!repos.error} onClick={() => start()}>添加仓库</Button>}
  </section>;

  if (draft.step === "directory") return <DirectoryPicker initialPath={draft.root || undefined} read={request}
    onClose={back} onSelect={root => setEditor({ ...draft, step: "edit", root, name: draft.name || root.split("/").at(-1) || "" })} />;

  const removing = draft.step === "remove";
  return <section ref={panel} className="repository-panel ws-form" aria-label="仓库编辑">
    {draft.step === "edit" ? <>
      <Button variant="ghost" size="sm" disabled={busy} onClick={back}><Icon name="back" size={14} />返回仓库列表</Button>
      <h3 tabIndex={-1}>{repo ? repo.primary ? repo.name : "编辑仓库" : "添加仓库"}</h3>
      {!dirty && feedback}
      {repo ? <code>{repo.root_path}</code> : <div className="repository-root">
        <span>仓库根目录<span className="ws-required" aria-hidden="true">*</span></span>
        {draft.root && <code>{draft.root}</code>}
        <Button className="repository-browse" variant="secondary" disabled={busy}
          onClick={() => setEditor({ ...draft, step: "directory" })}>
          <Icon name="folder" size={16} />浏览本机目录
        </Button>
      </div>}
      {!repo?.primary && <Input label={<>仓库名称<span className="ws-required" aria-hidden="true">*</span></>}
        required value={draft.name} disabled={busy}
        onValueChange={name => setEditor({ ...draft, name })} />}
      <Input label={<>初始化脚本相对路径<span className="ws-required" aria-hidden="true">*</span></>}
        required className="repository-path" spellCheck={false} value={draft.setup} disabled={busy}
        onValueChange={setup => setEditor({ ...draft, setup })} />
      {repo && (dirty ? <small>保存后重新预览脚本。修改路径会撤销原有信任。</small> :
        <SetupPreview key={repo.revision} path={endpoint + "/setup"} repo={repo} busy={busy} onWrite={write}
          onRefresh={() => { setFailure(""); setNotice(""); }} />)}
      {failure && <AlertBanner size="sm" variant="danger" title={failure} />}
      {(!repo || dirty || !repo.primary) && <div className="repository-actions">
        {repo && !repo.primary && <Button type="button" variant="ghost" className="danger-ghost" disabled={busy || dirty}
          onClick={() => { setFailure(""); setEditor({ ...draft, step: "remove" }); }}>移除仓库</Button>}
        {(!repo || dirty) && <Button disabled={busy || !draft.name.trim() || !draft.root || !draft.setup.trim()}
          loading={busy} onClick={save}>{repo ? "保存仓库设置" : "确认添加"}</Button>}
      </div>}
    </> : <>
      <p role="alert">{removing ? "从项目移除「" + repo?.name + "」并撤销脚本信任。保留本机目录，之后可以重新添加。" :
        "返回列表会放弃未保存的仓库设置。"}</p>
      {failure && <AlertBanner size="sm" variant="danger" title={failure} />}
      <div className="repository-actions">
        <Button variant="secondary" disabled={busy} onClick={back}>{removing ? "取消" : "继续编辑"}</Button>
        <Button variant="destructive" disabled={busy} loading={busy}
          onClick={() => removing ? void write(endpoint, { method: "DELETE" }) : setEditor(undefined)}>
          {removing ? "确认移除" : "放弃修改"}
        </Button>
      </div>
    </>}
  </section>;
}
