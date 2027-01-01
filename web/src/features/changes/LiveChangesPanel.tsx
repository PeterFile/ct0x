import { errorMessage, t } from "../../i18n/remote";
import { ArtifactLink } from "../artifacts/ArtifactNavigation";
import { useEffect, useId, useMemo, useRef, useState, type RefObject } from "react";
import type {
  DiffPreview,
  FileChange,
  LiveChangeAction,
  RunChanges,
  WorkspaceChanges,
  WorkspaceFileChange,
  WorktreeDiffPage,
} from "../../api/types";
import { AlertBanner } from "../../ui/Alert";
import { Badge, type BadgeTone } from "../../ui/Badge";
import { EmptyState } from "../../ui/EmptyState";
import { Icon, type IconName } from "../../Icon";
import { Button } from "../../ui/Button";
import { useDialogEntry } from "../../ui/Dialog";
import { Data } from "../../ui/ReadState";
import { failure, id, query, type ApiRequest, type PanelContext } from "../operations/shared";
import { DiffStat, SignedCounts, splitFilePath } from "./DiffStat";
import { extractDiffPreview } from "./diffPreview";
import { useAnimatedCount } from "./useAnimatedCount";
import { useWorkspaceChanges } from "./useWorkspaceChanges";
import { WorkspaceFileDialog } from "./WorkspaceFileDialog";
import "./live-changes.css";

const actions = {
  editing: { label: "编辑中", icon: "write", tone: "accent" },
  edited: { label: "已编辑", icon: "write", tone: "neutral" },
  creating: { label: "新建中", icon: "filePlus", tone: "accent" },
  created: { label: "已新建", icon: "filePlus", tone: "success" },
  deleting: { label: "删除中", icon: "fileMinus", tone: "accent" },
  deleted: { label: "已删除", icon: "fileMinus", tone: "danger" },
  reverted: { label: "已还原", icon: "restart", tone: "neutral" },
} as const satisfies Record<LiveChangeAction, { label: string; icon: IconName; tone: BadgeTone }>;

function isActiveAction(action: LiveChangeAction) {
  return action === "editing" || action === "creating" || action === "deleting";
}

function fileChangeToAction(type: FileChange["type"]): LiveChangeAction {
  if (type === "add") return "created";
  if (type === "delete") return "deleted";
  return "edited";
}

function runToWorkspaceChanges(run: RunChanges): WorkspaceChanges {
  return {
    project_id: run.project_id,
    is_git: Boolean(run.branch),
    branch: run.branch,
    live: false,
    turn_id: run.run_id,
    member_id: run.member_id,
    member_name: run.member_name,
    sequence: 0,
    partial: run.partial,
    files: run.files.map(file => ({
      source: run.source,
      key: file.key,
      tree_id: file.tree_id ?? (run.source === "worktree" && !file.repository_id ? run.attempt_id : undefined),
      repository_id: file.repository_id,
      repository_name: file.repository_name,
      path: file.path,
      old_path: file.old_path,
      action: fileChangeToAction(file.type),
      additions: file.additions,
      deletions: file.deletions,
      binary: file.binary,
      partial: file.partial,
      run_id: run.run_id,
    })),
  };
}

function summarizeWorkspace(files: readonly WorkspaceFileChange[]) {
  let count = 0;
  let additions = 0;
  let deletions = 0;
  let maxTotal = 0;
  for (const file of files) {
    const total = file.additions + file.deletions;
    if (total > maxTotal) maxTotal = total;
    if (file.action === "reverted") continue;
    count++;
    if (!file.binary) {
      additions += file.additions;
      deletions += file.deletions;
    }
  }
  return { count, additions, deletions, maxTotal };
}

function RowPreview({
  projectId,
  file,
  expanded,
  request,
  onOpenFile,
}: {
  projectId: string;
  file: WorkspaceFileChange;
  expanded: boolean;
  request: ApiRequest;
  onOpenFile: (button: HTMLButtonElement) => void;
}) {
  const [fetched, setFetched] = useState<{ key: string; preview?: DiffPreview; loading?: boolean; error?: string }>();
  const needsFetch = expanded && !file.preview && !file.binary && file.action !== "reverted" && Boolean(file.run_id);
  const fetchId = `${file.run_id ?? ""}:${file.key}`;

  useEffect(() => {
    if (!needsFetch || !file.run_id) return;
    const controller = new AbortController();
    setFetched({ key: fetchId, loading: true });
    const endpoint = query(`/api/v1/projects/${id(projectId)}/changes/${id(file.run_id)}/file`, { key: file.key });
    request<WorktreeDiffPage>(endpoint, { signal: controller.signal }).then(
      page => {
        if (controller.signal.aborted) return;
        setFetched({ key: fetchId, preview: extractDiffPreview(page.patch, 6), loading: false });
      },
      cause => {
        if (controller.signal.aborted) return;
        const message = failure(cause).problem?.message;
        const description = message ? errorMessage(message) : t("无法读取差异预览。");
        setFetched({ key: fetchId, error: description, loading: false });
      },
    );
    return () => controller.abort();
  }, [needsFetch, fetchId, projectId, file.run_id, file.key, request]);

  const currentFetch = fetched?.key === fetchId ? fetched : undefined;
  const preview = file.preview ?? currentFetch?.preview;
  const lines = preview?.lines ?? [];
  const label = file.action === "reverted"
    ? t("已还原至变更前状态")
    : file.binary
      ? t("二进制文件")
      : preview?.start_line
        ? t("最近变更 · 第 {0} 行起", preview.start_line)
        : t("最近变更");

  return <div className="live-changes-preview-body">
    <div className="live-changes-preview-bar">
      <span className="live-changes-preview-label">{label}</span>
      {expanded && file.run_id && !isActiveAction(file.action) && file.action !== "reverted" &&
        <ArtifactLink target={{ project_id: projectId, run_id: file.run_id, file_key: file.key }}>{t("查看产物")}</ArtifactLink>}
      <Button
        type="button"
        variant="secondary" size="xs" className="live-changes-open-btn"
        tabIndex={expanded ? 0 : -1}
        onClick={event => {
          event.stopPropagation();
          onOpenFile(event.currentTarget);
        }}
      >
        {t("打开文件")}
      </Button>
    </div>
    {currentFetch?.loading ? <p className="live-changes-preview-note" role="status">{t("正在读取变更片段…")}</p> :
      currentFetch?.error ? <p className="live-changes-preview-note" role="alert">{currentFetch.error}</p> :
      file.binary ? <p className="live-changes-preview-note">{t("二进制文件无法显示文本片段。")}</p> :
      file.action === "reverted" ? <p className="live-changes-preview-note">{t("此文件修改已撤销，不再计入总计行数。")}</p> :
      lines.length > 0 ? <div className="live-changes-snippet" role="region" aria-label={t("{0} 最近变更片段", file.path)}>
        <table className="live-changes-code">
          <tbody>
            {lines.map((line, index) => {
              const num = line.kind === "del" ? line.old_line : (line.new_line ?? line.old_line);
              const sign = line.kind === "add" ? "+" : line.kind === "del" ? "−" : " ";
              return <tr key={index} className="live-changes-code-line" data-kind={line.kind}>
                <td className="live-changes-ln" aria-hidden="true">{num ?? ""}</td>
                <td className="live-changes-sign" aria-hidden="true">{sign}</td>
                <td className="live-changes-text">{line.text || " "}</td>
              </tr>;
            })}
          </tbody>
        </table>
      </div> : <EmptyState compact announce={false} variant="no-results" title={t("暂无可显示的文本片段。")} />}
  </div>;
}

function LiveChangeRow({
  projectId,
  file,
  maxTotal,
  animate,
  entering,
  expanded,
  rowRef,
  request,
  onToggle,
  onOpenFile,
}: {
  projectId: string;
  file: WorkspaceFileChange;
  maxTotal: number;
  animate: boolean;
  entering: boolean;
  expanded: boolean;
  rowRef?: RefObject<HTMLLIElement | null>;
  request: ApiRequest;
  onToggle: () => void;
  onOpenFile: (button: HTMLButtonElement) => void;
}) {
  const previewId = useId();
  const action = actions[file.action];
  const active = isActiveAction(file.action);
  const reverted = file.action === "reverted";
  const displayAdd = useAnimatedCount(file.additions, animate && !reverted);
  const displayDel = useAnimatedCount(file.deletions, animate && !reverted);
  const { dir, name } = splitFilePath(file.path);
  const repo = file.repository_name || (file.repository_id && t("未命名仓库"));
  const fullLabel = (repo ? repo + " · " : "") + (file.old_path ? `${file.old_path} → ${file.path}` : file.path);

  return <li
    ref={rowRef}
    className="live-changes-entry"
    data-entering={entering || undefined}
    data-active={active || undefined}
    data-expanded={expanded || undefined}
    data-reverted={reverted || undefined}
  >
    <div className="live-changes-card">
      {active && <span className="live-changes-shimmer" aria-hidden="true" />}
      <button
        type="button"
        className="live-changes-row"
        aria-expanded={expanded}
        aria-controls={previewId}
        onClick={onToggle}
      >
        <span className="live-changes-file" title={fullLabel}>
          <Icon name={action.icon} size={15} className="live-changes-file-icon" />
          <span className="live-changes-file-label">
            {repo && <span className="live-changes-repository">{repo}</span>}
            <span className="live-changes-path">
              {dir && <span className="live-changes-dir">{dir}</span>}
              <span className="live-changes-name">{name}</span>
            </span>
          </span>
        </span>
        <span className="live-changes-action">
          <Badge size="sm" className="live-changes-badge" data-action={file.action} tone={action.tone}>{t(action.label)}</Badge>
        </span>
        <span className="live-changes-lines">
          {file.binary ? <span className="live-changes-binary">{t("二进制")}</span> : <>
            <SignedCounts additions={displayAdd} deletions={displayDel} struck={reverted} />
            <DiffStat additions={displayAdd} deletions={displayDel} scale="magnitude" maxTotal={maxTotal} muted={reverted} />
          </>}
        </span>
      </button>
      <div id={previewId} className="live-changes-preview-drawer" aria-hidden={!expanded}>
        <div className="live-changes-preview-inner">
          <RowPreview
            projectId={projectId}
            file={file}
            expanded={expanded}
            request={request}
            onOpenFile={onOpenFile}
          />
        </div>
      </div>
    </div>
  </li>;
}

export function LiveChangesView({
  projectId,
  data,
  loading,
  error,
  animate,
  enteringKeys,
  request,
  focusedRun,
  focusedFilePath,
  focusedFileKey,
  focusTicket,
  onClearFocus,
  onRetry,
}: {
  projectId: string;
  data?: WorkspaceChanges;
  loading: boolean;
  error?: string;
  animate: boolean;
  enteringKeys: ReadonlySet<string>;
  request: ApiRequest;
  focusedRun?: RunChanges;
  focusedFilePath?: string;
  focusedFileKey?: string;
  focusTicket?: number;
  onClearFocus?: () => void;
  onRetry: () => void;
}) {
  const [selectedKey, setSelectedKey] = useState<string>();
  const [historicalMode, setHistoricalMode] = useState(false);
  const [openFile, setOpenFile, fileKey] = useDialogEntry<WorkspaceFileChange>();
  const openTrigger = useRef<HTMLButtonElement | null>(null);
  const selectedRow = useRef<HTMLLIElement>(null);
  const handledTicket = useRef<number | undefined>(undefined);

  const history = useMemo(() => focusedRun?.project_id === projectId ? runToWorkspaceChanges(focusedRun) : undefined, [focusedRun, projectId]);

  useEffect(() => {
    if (!focusTicket || handledTicket.current === focusTicket || (loading && !data)) return;
    function match(files: WorkspaceFileChange[] = []) {
      if (!focusedFileKey && !focusedFilePath) return undefined;
      const matches = files.filter(file =>
        (!focusedFileKey || file.key === focusedFileKey) && (!focusedFilePath || file.path === focusedFilePath));
      return matches.length === 1 ? matches[0] : undefined;
    }
    const previous = match(history?.files);
    const current = match(data?.files);
    const sameFile = current && previous && current.key === previous.key &&
      current.tree_id === previous.tree_id && current.repository_id === previous.repository_id &&
      (current.run_id === previous.run_id || (!current.run_id && previous.source === "native"));
    const showHistory = Boolean(history && !sameFile);
    const target = showHistory ? previous : current;
    if (historicalMode !== showHistory || selectedKey !== target?.key) {
      setHistoricalMode(showHistory);
      setSelectedKey(target?.key);
      return;
    }
    const row = selectedRow.current;
    if (target && !row) return;
    handledTicket.current = focusTicket;
    row?.querySelector<HTMLButtonElement>(".live-changes-row")?.focus({ preventScroll: true });
    row?.scrollIntoView?.({ block: "nearest", behavior: "smooth" });
  }, [focusTicket, loading, data, history, focusedFilePath, focusedFileKey, historicalMode, selectedKey]);

  useEffect(() => {
    if (!history) setHistoricalMode(false);
  }, [history]);

  const effective = historicalMode && history ? history : data;
  const files = effective?.files ?? [];
  const totals = useMemo(() => summarizeWorkspace(files), [files]);
  const shouldAnimateTotals = !historicalMode && animate;
  const displayAdd = useAnimatedCount(totals.additions, shouldAnimateTotals);
  const displayDel = useAnimatedCount(totals.deletions, shouldAnimateTotals);

  const heading = historicalMode && focusedRun
    ? (focusedRun.member_name || t("历史轮次"))
    : effective?.is_git && effective.branch
      ? effective.branch
      : effective?.member_name || t("当前变更");

  const statusTone = effective?.live ? "working" : files.length > 0 ? "done" : "idle";
  const statusText = effective?.live
    ? t("进行中")
    : historicalMode
      ? t("历史轮次")
      : effective?.is_git
        ? (files.length > 0 ? t("当前分支") : t("工作区干净"))
        : (files.length > 0 ? t("已完成") : "");

  return <section className="live-changes" aria-label={t("实时变更列表")}>
    {historicalMode && focusedRun && <AlertBanner size="sm" title={t("正在查看聊天历史轮次的变更")}
      action={{ label: t("返回当前变更"), onClick: () => {
        setHistoricalMode(false);
        setSelectedKey(undefined);
        onClearFocus?.();
      } }} />}

    <Data loading={loading && !historicalMode} error={!historicalMode ? error : undefined} data={effective} retry={onRetry} label={t("变更")}>
      {effective && <>
        <header className="live-changes-header">
          <div className="live-changes-title-row">
            <h3 className="live-changes-title" title={heading}>{heading}</h3>
            {statusText && <Badge size="sm" data-state={statusTone}
              tone={statusTone === "working" ? "accent" : statusTone === "done" ? "success" : "neutral"}
              dot={statusTone === "working"} icon={statusTone === "done" && <Icon name="check" size={12} />}>
              {statusText}
            </Badge>}
          </div>
          <p className="live-changes-totals">
            <ArtifactLink target={{ project_id: projectId }}>{t("项目产物")}</ArtifactLink>
            {totals.count > 0 ? <>
              <span>{t("{0} 个文件已变更", totals.count)}</span>
              <span className="live-changes-sep" aria-hidden="true">·</span>
              <SignedCounts additions={displayAdd} deletions={displayDel} />
            </> : effective.live ? <span>{t("尚无文件变更")}</span> : <span>{t("暂无文件变更")}</span>}
            {effective.partial && <Badge size="sm" tone="warning">{t("部分记录")}</Badge>}
          </p>
        </header>

        {files.length > 0 ? <>
          <div className="live-changes-columns" aria-hidden="true">
            <span>{t("文件")}</span>
            <span>{t("操作")}</span>
            <span>{t("行数")}</span>
          </div>
          <ul className="live-changes-list">
            {files.map(file => <LiveChangeRow
              key={file.key}
              projectId={projectId}
              file={file}
              maxTotal={totals.maxTotal}
              animate={shouldAnimateTotals}
              entering={!historicalMode && enteringKeys.has(file.key)}
              expanded={selectedKey === file.key}
              rowRef={selectedKey === file.key ? selectedRow : undefined}
              request={request}
              onToggle={() => setSelectedKey(current => current === file.key ? undefined : file.key)}
              onOpenFile={button => {
                openTrigger.current = button;
                setOpenFile(file);
              }}
            />)}
          </ul>
        </> : <EmptyState compact variant="no-results"
          title={effective.live ? t("Agent 正在运行，写入文件后会在此实时展示。") :
            effective.is_git ? t("当前 Git 分支工作区暂无未提交变更。") : t("本轮暂无文件变更。")} />}
      </>}
    </Data>

    {openFile && <WorkspaceFileDialog key={fileKey}
      projectId={projectId}
      file={openFile}
      request={request}
      trigger={openTrigger}
      onClose={() => setOpenFile(undefined)}
    />}
  </section>;
}

export function LiveChangesPanel({ context }: { context: PanelContext }) {
  const projectId = context.scope?.project_id ?? "";
  const state = useWorkspaceChanges({
    projectId,
    revision: context.revision,
    readOnly: context.readOnly,
    request: context.request,
  });

  return <LiveChangesView
    projectId={projectId}
    data={state.data}
    loading={state.loading}
    error={state.error}
    animate={state.animate}
    enteringKeys={state.enteringKeys}
    request={context.request}
    focusedRun={context.focusedChange?.run}
    focusedFilePath={context.focusedChange?.file.path}
    focusedFileKey={context.focusedChange?.file.key}
    focusTicket={context.focusedChange?.ticket}
    onClearFocus={context.onClearFocusedChange}
    onRetry={state.retry}
  />;
}
