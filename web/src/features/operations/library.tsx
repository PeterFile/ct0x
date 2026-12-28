import { useLayoutEffect, useRef, useState } from "react";
import { PromoteSkill, SkillEditor } from "./SkillForms";
import { SkillImport } from "./SkillImport";
import { importKind } from "../../api/skills";
import { useSkillDraft } from "./skill-draft";
import { SkillRecord, skillLabel, skillSource, skillWarnings } from "./SkillRecord";
import { ExperienceMessages } from "./ExperienceMessages";
import { useExperienceDraft, type WorkSelection } from "./experience-draft";
import { ExperienceEditor } from "./ExperienceEditor";
import { Badge } from "../../ui/Badge";
import { Button } from "../../ui/Button";
import { Disclosure } from "../../ui/Accordion";
import { EmptyState } from "../../ui/EmptyState";
import { formatDateTime } from "../../ui/format";
import { Select } from "../../ui/Select";
import { Field, Form, optional, Search, Submit, value } from "../../ui/FormControls";
import { Data } from "../../ui/ReadState";
import { PickList, RecordView } from "../../ui/RecordDisplay";
import { ExperienceEvidence } from "./ExperienceEvidence";
import { PeoplePicker, personChoices } from "./PeoplePicker";
import "./experience-list.css";
import "./experience-retire.css";
import type {
  MessageResult, ProjectExperience, RetireExperienceInput,
  Scope, ShareExperienceInput, SkillSnapshot, Task, WorkReport,
} from "../../api/types";
import {
  channelPath, failure, id, memberOptions,
  projectPath, query, ResourceScope, scopedQuery, usePage, useRead, type PanelContext, type Write,
} from "./shared";

type ViewProps = { context: PanelContext; write: Write };
const importView = "";

export function Skills({ context, write }: ViewProps) {
  const path = "/api/v1/skills";
  const [keyword, setKeyword] = useState("");
  const [selected, setSelected] = useState<string | null>();
  const skills = usePage<SkillSnapshot>(context, query(path, {
    project_id: context.scope?.project_id, channel_id: context.scope?.channel_id, q: keyword,
  }));
  const detail = useRead<SkillSnapshot>(context, selected ? scopedQuery(path + "/" + id(selected), context.scope) : undefined);
  const record = detail.error ? undefined : detail.data;
  const skill = record && record.id === selected &&
    (!record.project_id || record.project_id === context.scope?.project_id) &&
    (!record.channel_id || record.channel_id === context.scope?.channel_id) ? record : undefined;
  const error = record && !skill ? "快照与所选技能或当前范围不符。" : detail.error;
  function search(q: string) {
    if (q === keyword) {
      skills.first();
      if (!skills.before && !skills.nextFailed) skills.retry();
    }
    setKeyword(q);
    setSelected(undefined);
  }
  const editor = useSkillDraft(context.scope, context.skillDrafts);
  const dirty = !!(editor.draft.name || editor.draft.content);
  const status = editor.draft.pending ? (write.busy ? undefined : "等待回执") :
    editor.draft.submitted ? "结果待确认" : editor.draft.rejected ? "未保存" : dirty ? "尚未保存" : undefined;
  function showSaved(id: string) {
    if (id === selected) detail.retry();
    setSelected(current => current === selected ? id : current);
  }
  return <RecordView listLabel="技能列表" detailLabel="技能详情" createLabel={context.scope?.channel_id ? "新建技能草稿" : undefined}
    toolbar={<>
      {context.scope && <ResourceScope context={context} />}
      <Button type="button" variant={context.scope || selected === importView ? "secondary" : "primary"}
        disabled={context.readOnly || write.busy} onClick={() => setSelected(importView)}>导入技能</Button>
    </>} showCreateLabel createDisabled={context.readOnly}
    createStatus={status}
    selected={selected} onSelect={setSelected} list={<>
      <Search scope={context.scope?.channel_id ? "项目技能" : "技能库"} showScope={false} label="技能关键词" action="搜索技能"
        keyword={keyword} onSearch={search} />
      <Data {...skills} label="技能列表">
        <PickList items={skills.data?.items ?? []} selected={selected} onPick={item => setSelected(item.id)} itemLabel={skillLabel}
          render={item => <>
            <span>{item.name}</span>
            <span className="skill-source">{skillSource(item)}
              {skillWarnings(item).map(warning => <small key={warning}>{warning}</small>)}
            </span>
          </>} empty={keyword ? "本页没有匹配的技能。" : "本页暂无可见的技能。"} />
      </Data>
      {skills.controls}
      {!context.scope?.channel_id && <Disclosure className="skill-help" label="在哪里新建草稿">
        <p>进入频道，在频道侧栏打开「项目技能」，再选「新建技能草稿」。</p>
      </Disclosure>}
    </>}>
      {selected === importView ? <SkillImport context={context} write={write} onSaved={showSaved} /> :
        selected ? <Data {...detail} label="技能快照" data={skill} error={error}>{skill && <>
        <SkillRecord skill={skill} key={skill.id} />
        {importKind(skill) && <SkillImport key={JSON.stringify([skill.id, skill.commit, context.readOnly])} context={context}
          write={write} skill={skill} refreshing={detail.loading} onSaved={showSaved} />}
        {skill.source === "project_draft" && skill.content !== undefined &&
          <PromoteSkill key={JSON.stringify([skill.id, skill.content_sha256, context.readOnly])} skill={skill}
            refreshing={detail.loading} context={context} write={write} onSaved={showSaved} />}
      </>}</Data> : context.scope?.channel_id ?
        <SkillEditor context={context} write={write} editor={editor} onSaved={showSaved} /> : null}
  </RecordView>;
}

export function Experiences({ context, write }: ViewProps) {
  const scope = context.scope as Scope;
  const path = projectPath(scope) + "/project-experiences";
  const [keyword, setKeyword] = useState(context.experiencePage?.keyword ?? "");
  const [selected, setSelected] = useState<string | null | undefined>(context.experiencePage?.id);
  const editing = useRef(false);
  useLayoutEffect(() => {
    editing.current = selected === null;
    return () => { editing.current = false; };
  }, [selected]);
  const editor = useExperienceDraft(scope, context.experienceDrafts);
  const { draft, dirty } = editor;
  const status = draft.pending ? "等待回执" : draft.submitted ? "结果待确认" :
    draft.rejected ? "未保存" : dirty ? "尚未保存" : undefined;
  const experiences = usePage<ProjectExperience>(context, query(path, { channel_id: scope.channel_id, q: keyword }),
    context.experiencePage?.before, false, "下一页经验", "回到经验首页");
  const rows = experiences.data?.items.filter(experience => experience.project_id === scope.project_id &&
    (!scope.channel_id || experience.channel_id === scope.channel_id));
  const item = rows?.find(experience => experience.id === selected);
  const empty = keyword ? "本页没有匹配的项目经验。" : "本页暂无可见的项目经验。";
  function search(q: string) {
    if (q === keyword) {
      experiences.first();
      if (!experiences.before && !experiences.nextFailed) experiences.retry();
    }
    setKeyword(q);
    setSelected(undefined);
  }
  const create = dirty && selected !== null && !context.readOnly ? "继续编辑经验" : "新建经验";
  return <RecordView listLabel="经验列表" detailLabel="经验详情" createLabel={scope.channel_id ? create : undefined} createStatus={status}
    toolbar={<ResourceScope context={context} />} showCreateLabel createDisabled={context.readOnly}
    selected={selected} onSelect={next => {
      if (next === null && !dirty) write.dismiss();
      setSelected(next);
    }} list={<>
      <Search scope="项目经验" showScope={false} label="问题、组件或版本" action="搜索项目经验" keyword={keyword} onSearch={search} />
      {!selected && <Data {...experiences} label="项目经验">{null}</Data>}
      {rows && (rows.length ? <p role="status" className="sr-only">
        {`本页${keyword ? "匹配" : "可见"} ${rows.length} 条项目经验。`}
      </p> : <EmptyState compact variant="no-results" title={empty} />)}
      {!!rows?.length && <PickList items={rows} selected={selected} onPick={record => setSelected(record.id)}
        render={record => <>
          <span>{record.problem}</span>
          {record.applicable_version && !(record.applicable_version === "未指定" && record.component === "项目" &&
            record.problem.startsWith("频道原话 · ")) && <small>{record.applicable_version}</small>}
          {record.retired_at && <Badge className="experience-retired" size="sm" tone="warning">已停用</Badge>}
        </>} empty={empty} />}
      {experiences.controls}
      {!scope.channel_id && <p className="muted">打开来源频道后登记经验。</p>}
    </>}>
    {selected === null && scope.channel_id ? <ExperienceEditor context={context} write={write} scope={scope} path={path}
      editor={editor} onLeave={() => setSelected(undefined)} onSaved={record => {
        if (!editing.current) return;
        experiences.first();
        setKeyword("");
        setSelected(record.id);
      }}>
      <ProvenanceFields scope={scope} context={context} selection={draft} onChange={editor.edit} />
    </ExperienceEditor> : <Data {...experiences} label="项目经验">
      {item ? <ExperienceDetails key={item.id} item={item} path={path} context={context} write={write}
        origin={{ keyword, before: experiences.before }} /> :
        <p>当前页没有此经验，请返回列表重新选择。</p>}
    </Data>}
  </RecordView>;
}

function experienceSources(data: FormData) {
  return { task_id: optional(data, "task_id"), report_id: optional(data, "report_id") };
}

function SourceSelect<T extends { id: string }>({ name, label, items, selected, onPick, describe, required }: {
  name: string; label: string; items: T[]; selected?: T; onPick: (item?: T) => void; describe: (item: T) => string; required?: boolean;
}) {
  const options = selected && !items.some(item => item.id === selected.id) ? [selected, ...items] : items;
  return <label>{label}<Select name={name} value={selected?.id ?? ""} required={required}
    onChange={event => onPick(options.find(item => item.id === event.currentTarget.value))}>
    <option value="">请选择</option>
    {options.map(item => <option key={item.id} value={item.id}>{describe(item)}</option>)}
  </Select></label>;
}

function ProvenanceFields({ scope, context, selection, onChange }: {
  scope: Scope; context: PanelContext; selection?: WorkSelection; onChange?: (next: WorkSelection) => void;
}) {
  const channel = channelPath(scope);
  const [opened, setOpened] = useState(!!selection?.task);
  const [expanded, setExpanded] = useState(false);
  const [local, setLocal] = useState<WorkSelection>({});
  const { task, report } = selection ?? local;
  const change = onChange ?? setLocal;
  const [cleared, setCleared] = useState(false);
  const tasks = usePage<Task>(context, opened ? channel + "/tasks" : "", undefined, false, "下一页任务", "回到任务首页");
  const reports = usePage<WorkReport>(context, task ? channel + "/tasks/" + id(task.id) + "/reports" : "",
    undefined, false, "下一页报告", "回到报告首页");
  const matches = (item: Scope) => item.project_id === scope.project_id && item.channel_id === scope.channel_id;
  const choices = (tasks.data?.items ?? []).filter(matches);
  const options = (reports.data?.items ?? []).filter(item => matches(item) && item.task_id === task?.id);
  const taskError = tasks.error || (tasks.data?.items.length && !choices.length ? "任务与当前频道不符。" : undefined);
  const reportError = reports.error || (reports.data?.items.length && !options.length ? "报告与当前任务不符。" : undefined);
  const unresolved = taskError || tasks.nextFailed || reportError || reports.nextFailed;
  function describe(item: WorkReport) {
    const text = Array.from(item.report.trim().replace(/\s+/g, " "));
    const limit = report?.id === item.id ? 24 : 120;
    return formatDateTime(item.created_at) + " " + text.slice(0, limit).join("") + (text.length > limit ? "…" : "");
  }
  return <details className="experience-work" open={expanded}>
    <summary onClick={event => {
      event.preventDefault();
      setOpened(true);
      setExpanded(current => !current);
    }}>
      关联任务与报告<small>（选填）</small>
      {!expanded && task && <span>{task.title}{report && " " + describe(report)}</span>}
      {!expanded && unresolved && <span className="work-error">有未核实的关联</span>}
    </summary>
    {opened && <div className="experience-work-fields">
      <SourceSelect name="task_id" label="来源任务" items={choices} selected={task} describe={item => item.title}
        onPick={item => {
          if (item?.id === task?.id) return;
          change({ task: item, report: undefined });
          setCleared(!!report);
        }} />
      <Data {...tasks} data={taskError ? undefined : tasks.data} error={taskError} label="来源任务">{null}</Data>
      {tasks.controls}
      {cleared && <p role="status">已清除上个任务的报告。</p>}
      {task && <>
        <SourceSelect name="report_id" label="任务报告" items={options} selected={report}
          onPick={item => { change({ task, report: item }); setCleared(false); }} describe={describe} />
        <Data {...reports} data={reportError ? undefined : reports.data} error={reportError} label="任务报告">
          {!reports.loading && !options.length && <EmptyState compact announce={false} variant="no-results"
            title={report ? "此页没有任务报告，仍保留已选报告。" : "此页没有任务报告，可以只关联任务。"} />}
        </Data>
        {reports.controls}
      </>}
    </div>}
  </details>;
}

type DetailProps = ViewProps & { item: ProjectExperience; path: string; origin: { keyword: string; before?: string } };

function ExperienceDetails({ item, path, context, write, origin }: DetailProps) {
  const scope = { project_id: item.project_id, channel_id: item.channel_id };
  return <>
    <ExperienceEvidence item={item} context={context} scope={scope} />
    <ShareExperience item={item} scope={scope} path={path} context={context} write={write} origin={origin} />
    {!item.retired_at && <RetireExperience item={item} path={path} scope={scope} context={context} write={write} />}
  </>;
}

function RetireExperience({ item, path, scope, context, write }: ViewProps & { item: ProjectExperience; path: string; scope: Scope }) {
  const [opened, setOpened] = useState(false);
  const [expanded, setExpanded] = useState(false);
  const [orderError, setOrderError] = useState(false);
  const reference = item.confirmation_message_id ? "确认消息" : item.memory_source?.system_receipt ? "系统确认记录" : "原始消息";
  const subject = `「${item.problem}」（${item.applicable_version || "当前版本"}）`;
  return <details className="experience-retire" open={expanded} onChangeCapture={event => {
    if (event.target instanceof HTMLSelectElement && event.target.name === "retirement_message_id") setOrderError(false);
  }}>
    <summary className="danger" onClick={event => {
      event.preventDefault();
      setOpened(true);
      setExpanded(current => !current);
    }}>停用经验</summary>
    {opened && <Form readOnly={!!context.readOnly || write.busy} onSubmit={data => {
      const body: RetireExperienceInput = {
        retirement_message_id: value(data, "retirement_message_id"), replacement_version: optional(data, "replacement_version"),
        ...experienceSources(data),
      };
      if (!body.retirement_message_id) return;
      setOrderError(false);
      return write.send<ProjectExperience>(path + "/" + id(item.id) + "/retire", "POST", body, {
        target: subject, action: "停用经验", experienceChannel: item.channel_id, receipt: "经验已停用，来源与原结论仍可查看。",
      }, error => setOrderError(failure(error).status === 412));
    }}>
      <ExperienceMessages scope={scope} context={context} retiring />
      <Field label="替代版本（选填）" name="replacement_version" />
      <ProvenanceFields scope={scope} context={context} />
      <p className="experience-impact">将停用{subject}。来源与原结论仍可查看。</p>
      {orderError ? <p role="alert">未停用。请核对决定消息是否晚于{reference}。</p> :
        <p className="experience-order">停用决定须晚于{reference}。</p>}
      <Submit label="确认停用经验" busy={write.busy} tone="danger-solid" />
    </Form>}
  </details>;
}

function ShareExperience({ item, scope, path, context, write, origin }: DetailProps & { scope: Scope }) {
  const [selected, setSelected] = useState("");
  const [notice, setNotice] = useState<{ id: string; person: string }>();
  const local = !!scope.channel_id && scope.project_id === context.scope?.project_id && scope.channel_id === context.scope.channel_id;
  const channel = local && context.taskChannelName ? "#" + context.taskChannelName : "频道 " + item.channel_id;
  const people = local ? context.members.filter(member => member.status === "active" && !member.task_id &&
    member.project_id === scope.project_id && member.channel_id === scope.channel_id) : [];
  const recipients = memberOptions(people);
  const recipient = personChoices({ people, options: recipients }).find(person => person.id === selected);
  const invalid = !!selected && !recipient;
  const empty = !local ? "请回到来源频道选择成员。" : "本频道暂无可接收经验的成员。";
  return <details className="experience-share">
    <summary>发送经验给成员</summary>
    <Form readOnly={!!context.readOnly || write.busy} onSubmit={async data => {
      if (!recipient || context.loadingMembers || value(data, "recipient_member_id") !== recipient.id) return;
      setNotice(undefined);
      const body: ShareExperienceInput = { channel_id: item.channel_id, recipient_member_id: recipient.id };
      const result = await write.send<MessageResult>(path + "/" + id(item.id) + "/share", "POST", body, {
        target: "「" + item.problem + "」 " + channel + " → " + recipient.text,
        action: "发送经验", receipt: "所选经验已排队投递。",
      });
      if (result?.message?.id) {
        setNotice({ id: result.message.id, person: recipient.text });
        context.onShare?.({ ...origin, id: item.id, message: result.message, problem: item.problem, recipient: recipient.text });
      }
    }}>
      <p className="experience-destination">投递频道 <strong>{channel}</strong></p>
      {item.retired_at && <p className="experience-share-warning">这条经验已停用。发送时仍需核实接收成员能否查看来源。</p>}
      <PeoplePicker name="recipient_member_id" label="接收成员" people={people} options={recipients} placeholder="选择来源频道成员"
        selected={selected} onChange={setSelected} emptyLabel={empty} required />
      {context.loadingMembers ? <p role="status">正在核对接收成员…</p> :
        invalid ? <p role="alert">原接收成员已不可用，请重新选择。</p> :
          !recipients.length && <p role="status">{empty}</p>}
      <Submit label="发送此经验" busy={write.busy || !!context.loadingMembers || !recipient} primary />
    </Form>
    {notice && context.onMessageJump && <Button type="button" variant="link"
      aria-label={"查看投递给" + notice.person + "的通知"}
      onClick={() => context.onMessageJump?.({ project_id: item.project_id, channel_id: item.channel_id, message_id: notice.id })}>
      查看投递通知
    </Button>}
  </details>;
}
