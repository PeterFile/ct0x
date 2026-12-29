import { useLayoutEffect, useRef, useState } from "react";
import { createPortal } from "react-dom";
import { Icon } from "../../Icon";
import { api, projectPath, query, readJournal, request } from "../../api/client";
import { useCatalog } from "../../api/queries";
import {
  inspectionsPath, inspectionTarget, matchesInspectionReport, suggestionsPath,
  type InspectionGrant, type InspectionReference, type InspectionReport,
  type Suggestion, type SuggestionAction, type SuggestionDiscovery, type SuggestionSource,
} from "../../api/suggestions";
import type { Bot, Channel, Project } from "../../api/types";
import { Disclosure } from "../../ui/Accordion";
import { AlertBanner } from "../../ui/Alert";
import { Button } from "../../ui/Button";
import { Dialog } from "../../ui/Dialog";
import { EmptyState } from "../../ui/EmptyState";
import { Data } from "../../ui/ReadState";
import { Select } from "../../ui/Select";
import { Tabs } from "../../ui/Tabs";
import { formatShortDateTime, timestamp } from "../../ui/format";
import { usePage, useRead, useWrite } from "../operations/shared";
import { Inspections, InspectionSummary } from "./Inspections";
import "./suggestions.css";

const states = { pending: "待审阅", deferred: "已延后", ignored: "已忽略", accepted: "已采纳" };
const actions = { accept: "采纳", defer: "延后", ignore: "忽略" };
const kinds = { task: "项目任务", failure: "失败记录", code: "代码待办" };

export type InspectionDestination = { project_id: string; channel_id: string } & (
  | { task_id: string; message_id?: never }
  | { message_id: string; task_id?: string }
);

type Props = {
  trigger: HTMLButtonElement;
  report?: InspectionReference;
  onSchedule?: (grant: InspectionGrant) => void;
  projectId?: string;
  projects?: Project[];
  projectError?: string;
  revision: number;
  onRefresh: () => void;
  onClose: () => void;
  onLocate: (destination: InspectionDestination) => void;
  onAccepted: () => void;
};

type Reconfirmation = Pick<Suggestion, "bot_id" | "grant_id">;

type Identity = {
  channels?: Channel[];
  botName: (id: string) => string;
  revision: number;
};

function Discoveries({ item, channels, botName, revision }: Identity & { item: Suggestion }) {
  const [open, setOpen] = useState(false);
  const path = suggestionsPath + "/" + encodeURIComponent(item.id) + "/discoveries";
  const page = usePage<SuggestionDiscovery>({ request, revision, members: [] }, open ? query(path, { limit: 10 }) : "",
    undefined, true, "下一页", "回到第一页", "发现记录分页");
  return <Disclosure variant="plain" label="发现记录" open={open} onOpenChange={setOpen}>
    {open && <>
      <Data {...page} label="发现记录" empty="暂无发现记录">
        <ol className="suggestion-discoveries" aria-label="发现记录">
          {page.data?.items.map(record => <li className="suggestion-line" key={record.inspection_id}>
            <strong>{botName(record.bot_id)}</strong>
            {record.inspection_id === item.first_inspection_id && <span>首次提出</span>}
            <span>#{channels?.find(channel => channel.id === record.channel_id)?.name || record.channel_id}</span>
            {timestamp(record.seen_at)}
          </li>)}
        </ol>
      </Data>
      {page.controls}
    </>}
  </Disclosure>;
}

function SourceCode({ item }: { item: Suggestion }) {
  const read = useRead<SuggestionSource>({ request, revision: item.version }, suggestionsPath + "/" + encodeURIComponent(item.id) + "/source", true);
  const source = read.data;
  const valid = source && source.path === item.evidence.path && source.line === item.evidence.line &&
    Number.isSafeInteger(source.start_line) && source.start_line > 0 && source.line >= source.start_line &&
    Array.isArray(source.lines) && source.line < source.start_line + source.lines.length;
  return <Data {...read} label="待办源码" skeleton="detail">
    {valid ? <div role="region" aria-label="待办源码" tabIndex={0} className="suggestion-code">
      {source.lines.map((text, index) => {
        const line = source.start_line + index;
        return <div key={line} aria-current={line === source.line ? "location" : undefined}>
          <span>{line}</span>{text}
        </div>;
      })}
    </div> : <p role="alert">文件位置与巡检记录不符，请重新巡检。</p>}
  </Data>;
}

function CodeLocation({ item, trigger, close }: { item: Suggestion; trigger: HTMLButtonElement; close: () => void }) {
  const location = useRef<HTMLElement>(null);
  return createPortal(<Dialog open trigger={trigger} title="代码待办" closeLabel="关闭代码待办" onDismiss={close}
    icon={false} className="suggestions suggestion-source" initialFocus={location}>
    <code ref={location} tabIndex={-1}>{item.evidence.path}:{item.evidence.line}</code>
    <SourceCode item={item} />
  </Dialog>, document.body);
}

function Evidence({ item, onLocate, inlineCode }: Pick<Props, "onLocate"> & { item: Suggestion; inlineCode?: boolean }) {
  const [trigger, setTrigger] = useState<HTMLButtonElement>();
  const [expanded, setExpanded] = useState(false);
  const source = item.evidence;
  if (!source?.kind || item.unavailable) return null;
  const { channel_id, task_id, message_id } = source;
  const project_id = item.project_id;
  return <div className="suggestion-evidence">
    <div className="suggestion-line">
      <strong>{kinds[source.kind]}</strong>
      {source.kind === "code" && source.path && !!source.line && <>
        <code>{source.path}:{source.line}</code>
        {!inlineCode && <>
          <Button variant="link" aria-haspopup="dialog" onClick={event => setTrigger(event.currentTarget)}>定位代码待办</Button>
          {trigger && <CodeLocation item={item} trigger={trigger} close={() => setTrigger(undefined)} />}
        </>}
      </>}
      {source.kind === "task" && channel_id && task_id && <Button variant="link"
        onClick={() => onLocate({ project_id, channel_id, task_id })}>查看原任务</Button>}
      {source.kind === "failure" && channel_id && message_id && <Button variant="link"
        onClick={() => onLocate({ project_id, channel_id, task_id, message_id })}>定位失败消息</Button>}
    </div>
    <p>{source.text}</p>
    {inlineCode && source.kind === "code" && source.path && !!source.line && <Disclosure variant="plain"
      className="suggestion-inline-code" label="查看代码片段" open={expanded} onOpenChange={setExpanded}>
      {expanded && <SourceCode item={item} />}
    </Disclosure>}
  </div>;
}

function Review({ project, status, report, botName, channels, revision, write, onLocate, onAccepted, onReconfirm, inlineCode, onRefreshReport }: Identity & {
  project: Project;
  status: Suggestion["status"];
  write: ReturnType<typeof useWrite>;
  onReconfirm: (item: Suggestion) => void;
  inlineCode?: boolean;
  onRefreshReport?: () => void;
} & Pick<Props, "onLocate" | "onAccepted" | "report">) {
  const [accepted, setAccepted] = useState<Suggestion>();
  const [issue, setIssue] = useState("");
  const list = usePage<Suggestion>({ request, revision, members: [] },
    report ? "" : query(suggestionsPath, { project_id: project.id, status, limit: 20 }), undefined, false, "下一页", "回到第一页", "建议分页");
  const result = useRead<InspectionReport>({ request, revision }, report && inspectionsPath + "/" + encodeURIComponent(report.id));
  if (report && result.data === undefined) return <Data {...result} label="巡检结果" skeleton={inlineCode ? "detail" : undefined} />;
  if (report && (!result.data || !matchesInspectionReport(report, result.data))) {
    return <p role="alert">巡检结果与原计划或执行记录不符，请刷新后再试。</p>;
  }
  const run = report && result.data?.inspection;
  const page = report ? result : list;
  const items = report ? result.data?.suggestions ?? [] : list.data?.items ?? [];
  const wrongScope = !report && items.some(item => item.project_id !== project.id || item.status !== status);
  const disabled = write.busy || page.loading || !!page.error;

  async function decide(item: Suggestion, action: SuggestionAction["action"]) {
    const path = suggestionsPath + "/" + encodeURIComponent(item.id) + "/actions";
    const journal = readJournal();
    if (!journal || journal.some(entry => entry.path === path)) {
      setIssue("建议处理结果尚未确认。请先在「写入待确认」核对原请求。");
      return;
    }
    setIssue("");
    setAccepted(undefined);
    const body: SuggestionAction = action === "defer" ?
      { action, version: item.version, until: new Date(Date.now() + 24 * 60 * 60 * 1000).toISOString() } : { action, version: item.version };
    const result = await write.send<Suggestion>(path, "POST", body, {
      target: item.title, action: actions[action],
      receipt: action === "accept" ? "已创建任务并指派给" + botName(item.bot_id) + "。" : action === "defer" ? "已延后 24 小时。" : "已忽略。",
      inspectionTarget: inspectionTarget(item),
    });
    if (result?.status === "accepted") {
      if (!report) setAccepted(result);
      onAccepted();
    }
  }

  function taskLink(item: Suggestion) {
    const { project_id, channel_id, task_id } = item;
    return task_id && <Button variant="link" onClick={() => onLocate({ project_id, channel_id, task_id })}>查看已创建的任务</Button>;
  }

  return <>
    {run && <>
      <InspectionSummary run={run} bot={botName(run.bot_id)} />
      {run.state === "running" && (onRefreshReport ? <AlertBanner size="sm" variant="info" title="巡检仍在进行，请稍后刷新。"
        action={{ label: "刷新巡检结果", onClick: onRefreshReport, disabled: write.busy }} /> :
        <p role="status">巡检仍在进行，请稍后刷新。</p>)}
      {run.state === "succeeded" && !items.length &&
        <EmptyState compact align="center" variant="no-results" title="本次巡检未发现建议。" />}
    </>}
    {issue && <p role="alert">{issue}</p>}
    {accepted && <p className="suggestion-line suggestion-receipt" role="status">
      <strong>已采纳「{accepted.title}」</strong>{taskLink(accepted)}
    </p>}
    <Data {...page} label="主动建议" skeleton={inlineCode ? "rows" : undefined} empty={
      <EmptyState compact align="center" variant="no-results" announce={false} title={`暂无${states[status]}的建议`} />}>
      {wrongScope ? <p role="alert">收到其他项目或状态的建议，请刷新后再试。</p> : items.map(item => {
        const bot = botName(item.bot_id);
        const channel = channels?.find(channel => channel.id === item.channel_id && channel.project_id === item.project_id);
        return <article className="suggestion-row" key={item.id} aria-label={item.title}>
          <header className="suggestion-line">
            <span className="suggestion-line">
              <span>由「{bot}」提出</span>
              {channel && <span>#{channel.name}</span>}
              {(!run || run.provider_id !== item.provider_id || run.model !== item.model) && <>
                <span>{item.provider_id}</span><span>{item.model}</span>
              </>}
            </span>
            <span className="suggestion-line">
              {item.seen_count > 1 && <span>发现 {item.seen_count} 次</span>}
              {formatShortDateTime(item.last_seen_at)}
            </span>
          </header>
          <h3 className="suggestion-line">{item.title}{report && <span className="suggestion-cost">{states[item.status]}</span>}</h3>
          {!item.unavailable && item.reason && <p>{item.reason}</p>}
          <Evidence item={item} onLocate={onLocate} inlineCode={inlineCode} />
          {item.status === "deferred" && <p>延后至 {timestamp(item.until)}</p>}
          {!item.unavailable && <Discoveries item={item} revision={revision} channels={channels} botName={botName} />}
          {!!item.history?.length && <Disclosure variant="plain" label="处理记录">
            {item.history.map((entry, index) => <p key={index}>
              {timestamp(entry.at)}　{actions[entry.action]}{entry.until && <>至 {timestamp(entry.until)}</>}
            </p>)}
          </Disclosure>}
          {item.unavailable && <div className="suggestion-line">
            <p className="suggestion-warning">{item.unavailable}</p>
            {!project.archived_at && (item.status === "pending" || item.status === "deferred") &&
              <Button size="sm" variant="secondary" disabled={disabled} onClick={() => onReconfirm(item)}>重新确认原 Bot</Button>}
          </div>}
          {item.status === "accepted" && !item.unavailable && <div>{taskLink(item)}</div>}
          {!item.unavailable && !project.archived_at && (item.status === "pending" || item.status === "deferred") &&
            <div className="suggestion-line suggestion-actions">
              <Button size="sm" variant="ghost" disabled={disabled} onClick={() => void decide(item, "ignore")}>忽略</Button>
              <Button size="sm" variant="secondary" disabled={disabled} onClick={() => void decide(item, "defer")}>延后 24 小时</Button>
              <Button size="sm" variant={inlineCode && items.length > 1 ? "secondary" : "primary"} disabled={disabled}
                onClick={() => void decide(item, "accept")}>采纳并创建任务，指派「{bot}」开工</Button>
            </div>}
        </article>;
      })}
    </Data>
    {!report && list.controls}
  </>;
}

export function InspectionReportView({
  report, projects, projectError, revision, onBack, onRefresh, onLocate, onAccepted,
}: {
  report: InspectionReference;
  projects?: Project[];
  projectError?: string;
  revision: number;
  onBack: () => void;
  onRefresh: () => void;
  onLocate: (destination: InspectionDestination) => void;
  onAccepted: () => void;
}) {
  const heading = useRef<HTMLHeadingElement>(null);
  const [reconfirm, setReconfirm] = useState<Reconfirmation>();
  const [refresh, setRefresh] = useState(0);
  const project = projects?.find(item => item.id === report.project_id);
  const write = useWrite(request, () => setRefresh(n => n + 1));
  const bots = useCatalog<Bot>(api + "/bots", revision);
  const channels = useCatalog<Channel>(project ? projectPath(project.id) + "/channels" : "", revision);
  const botName = (id: string) => bots.data?.find(item => item.id === id)?.name || "Bot " + id;
  const refreshReads = () => { onRefresh(); setRefresh(n => n + 1); };

  useLayoutEffect(() => {
    heading.current?.focus({ preventScroll: true });
  }, [report.id, reconfirm]);

  return <section className="suggestions suggestion-report ws-stack" aria-label="巡检结果" onKeyDown={event => {
    if (event.key !== "Escape" || event.defaultPrevented || event.nativeEvent.isComposing || event.nativeEvent.keyCode === 229) return;
    if (event.target instanceof Element && event.target.closest('dialog, select, [role="menu"], [role="listbox"]')) return;
    event.preventDefault();
    event.stopPropagation();
    if (write.busy) return;
    if (reconfirm) {
      setReconfirm(undefined);
      write.dismiss();
    } else onBack();
  }}>
    <div className="suggestion-report-bar">
      <Button type="button" variant="ghost" size="sm" className="ops-return" disabled={write.busy} onClick={() => {
        if (reconfirm) {
          setReconfirm(undefined);
          write.dismiss();
        } else onBack();
      }}>
        <Icon name="back" size={14} />{reconfirm ? "返回巡检结果" : "返回计划"}
      </Button>
      <h2 ref={heading} tabIndex={-1}>巡检结果</h2>
      {project && <span className="suggestion-report-project">{project.name}</span>}
    </div>
    {projectError && <AlertBanner size="sm" variant="danger" title={`项目读取失败。${projectError}`}
      action={{ label: "重新读取", onClick: refreshReads, disabled: write.busy }} />}
    {bots.error && <AlertBanner size="sm" variant="danger" title={`Bot 名称读取失败。${bots.error}`} />}
    {channels.error && <AlertBanner size="sm" variant="danger" title={`频道读取失败。${channels.error}`} />}
    {!projects && !projectError && <p role="status">正在读取项目…</p>}
    {projects && !project && <AlertBanner size="sm" variant="warning" title="原项目暂不可用，请刷新后再试。"
      action={{ label: "刷新巡检结果", onClick: refreshReads, disabled: write.busy }} />}
    {project && <>
      {project.archived_at && <AlertBanner size="sm" variant="info" title="此项目已归档，可查看历史或撤销授权。" />}
      {reconfirm ? <Inspections key={project.id + ":" + reconfirm.bot_id} project={project}
        reconfirm={reconfirm} botName={botName}
        channels={!channels.error && channels.revision === revision ? channels.data : undefined}
        revision={revision + refresh} write={write} /> :
        <Review key={report.id} inlineCode report={report} project={project} botName={botName} channels={channels.data}
          status="pending" revision={revision + refresh} write={write} onLocate={onLocate} onAccepted={onAccepted}
          onRefreshReport={refreshReads}
          onReconfirm={item => {
            setReconfirm({ bot_id: item.bot_id, grant_id: item.grant_id });
            write.dismiss();
          }} />}
    </>}
    {write.feedback}
  </section>;
}

export function Suggestions({ trigger, report, onSchedule, projects, projectId, projectError, revision, onClose, onRefresh, onLocate, onAccepted }: Props) {
  const [selected, setSelected] = useState(report?.project_id ?? projectId);
  const heading = useRef<HTMLHeadingElement>(null);
  const [view, setView] = useState<"review" | "inspections" | Reconfirmation>();
  const reconfirm = typeof view === "object" ? view : undefined;
  const inspection = view === "inspections" || !!reconfirm;
  const back = useRef<HTMLButtonElement>(null);
  const [status, setStatus] = useState<Suggestion["status"]>("pending");
  const [refresh, setRefresh] = useState(0);
  const projectSelect = useRef<HTMLSelectElement>(null);
  const project = selected ? projects?.find(item => item.id === selected) : projects?.[0];
  const write = useWrite(request, () => setRefresh(n => n + 1));
  const bots = useCatalog<Bot>(api + "/bots", revision);
  const channels = useCatalog<Channel>(project ? projectPath(project.id) + "/channels" : "", revision);
  const botName = (id: string) => bots.data?.find(item => item.id === id)?.name || "Bot " + id;
  const options = (Object.keys(states) as Suggestion["status"][]).map(value => ({ value, label: states[value], disabled: write.busy }));
  const refreshReads = () => { onRefresh(); setRefresh(n => n + 1); };

  const title = report ? "巡检结果" : "主动建议";
  return <Dialog open trigger={trigger} onDismiss={onClose} title={title} closeLabel={"关闭" + title} icon={false}
    headingRef={heading} initialFocus={report ? heading : projectSelect} className="suggestions" footer={write.feedback}>
    <div className="suggestion-toolbar">
      {report ? <strong>{project?.name || "原项目"}</strong> : <label>项目<Select ref={projectSelect} aria-label="巡检项目" value={project?.id ?? ""} disabled={write.busy || !!reconfirm || !projects?.length}
        onChange={event => { setSelected(event.target.value); write.dismiss(); }}>
        {!project && <option value="">选择项目</option>}
        {projects?.map(item => <option value={item.id} key={item.id}>{item.name}{item.archived_at && "（已归档）"}</option>)}
      </Select></label>}
      {(!report || reconfirm) && <Button ref={back} variant="secondary" size="sm" disabled={write.busy} onClick={() => {
        setView(inspection ? "review" : "inspections");
        if (report) heading.current?.focus();
        write.dismiss();
      }}>
        <Icon name={inspection ? "back" : "search"} size={15} />{report ? "返回巡检结果" : inspection ? "返回建议" : "巡检与授权"}
      </Button>}
      <Button variant="icon" aria-label={"刷新" + title} disabled={write.busy} onClick={refreshReads}><Icon name="refresh" size={16} /></Button>
    </div>
    {projectError && <AlertBanner size="sm" variant="danger" title={`项目读取失败。${projectError}`} />}
    {bots.error && <AlertBanner size="sm" variant="danger" title={`Bot 名称读取失败。${bots.error}`} />}
    {channels.error && <AlertBanner size="sm" variant="danger" title={`频道读取失败。${channels.error}`} />}
    {!projects && !projectError && <p role="status">正在读取项目…</p>}
    {projects && !project && <p>{report ? "原项目暂不可用，请刷新巡检结果。" : projects.length ? "请选择项目。" : "暂无项目。"}</p>}
    {project && <>
      {project.archived_at && <p>此项目已归档，可查看历史或撤销授权。</p>}
      <div hidden={!inspection}>
        {view !== undefined && <Inspections key={project.id + ":" + (reconfirm?.bot_id ?? "")} project={project}
          reconfirm={reconfirm} botName={botName} onSchedule={onSchedule}
          channels={!channels.error && channels.revision === revision ? channels.data : undefined}
          revision={revision + refresh} write={write} />}
      </div>
      {!inspection && <>
        {!report && <Tabs label="建议状态" size="sm" value={status} items={options}
          onValueChange={value => { setStatus(value); write.dismiss(); }} />}
        <Review key={report?.id ?? project.id + ":" + status} report={report} project={project} botName={botName} channels={channels.data} status={status}
          revision={revision + refresh} write={write} onLocate={onLocate} onAccepted={onAccepted}
          onReconfirm={item => {
            setSelected(item.project_id);
            setView({ bot_id: item.bot_id, grant_id: item.grant_id });
            write.dismiss();
            if (report) heading.current?.focus();
            else back.current?.focus();
          }} />
      </>}
    </>}
  </Dialog>;
}
