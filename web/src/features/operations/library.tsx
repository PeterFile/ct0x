import { useState } from "react";
import { PromoteSkill, SkillEditor } from "./SkillForms";
import { useSkillDraft } from "./skill-draft";
import { SkillRecord, skillLabel, skillSource } from "./SkillRecord";
import { useCatalog } from "../../api/queries";
import { formatDateTime } from "../../ui/format";
import { ExperienceEvidence } from "./ExperienceEvidence";
import { personChoices } from "./PeoplePicker";
import "./experience-list.css";
import type {
  Decision, ExperienceInput, Message, MessageResult, ProjectExperience, RetireExperienceInput,
  Scope, ShareExperienceInput, SkillSnapshot, Task, WorkReport,
} from "../../api/types";
import {
  channelPath, Data, Field, Form, id, memberOptions, optional, PickList,
  projectPath, query, RecordView, ResourceScope, scopedQuery, Search, Select, Submit, usePage, useRead, value, type PanelContext, type Write,
} from "./shared";

type ViewProps = { context: PanelContext; write: Write };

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
    editor.draft.submitted ? "结果待确认" : editor.draft.rejected ? "未保存" : dirty ? "尚未提交" : undefined;
  function showSaved(id: string) {
    setSelected(current => current === selected ? id : current);
  }
  return <RecordView listLabel="技能列表" detailLabel="技能详情" createLabel={context.scope?.channel_id ? "新建技能草稿" : undefined}
    toolbar={context.scope ? <ResourceScope context={context} /> : false} showCreateLabel createDisabled={context.readOnly}
    createStatus={status}
    selected={selected} onSelect={setSelected} list={<>
      <Search scope={context.scope?.channel_id ? "项目技能" : "技能库"} showScope={false} label="技能关键词" action="搜索技能"
        keyword={keyword} onSearch={search} />
      <Data {...skills} label="技能列表">
        <PickList items={skills.data?.items ?? []} selected={selected} onPick={item => setSelected(item.id)} itemLabel={skillLabel}
          render={item => <>
            <span>{item.name}</span>
            <span className="skill-source">{skillSource(item)}
              {item.source_missing ? <small>来源缺失</small> : item.conflict && <small>名称冲突</small>}
            </span>
          </>} empty={keyword ? "本页没有匹配的技能。" : "本页暂无可见的技能。"} />
      </Data>
      {skills.controls}
      {!context.scope?.channel_id && <details className="skill-help">
        <summary>在哪里新建草稿</summary>
        <p>进入频道，在顶栏打开「项目技能」，再选「新建技能草稿」。</p>
      </details>}
    </>}>
      {selected ? <Data {...detail} label="技能快照" data={skill} error={error}>{skill && <>
        <SkillRecord skill={skill} key={skill.id} />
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
  return <RecordView listLabel="经验列表" detailLabel="经验详情" createLabel={scope.channel_id ? "新建经验" : undefined}
    toolbar={<ResourceScope context={context} />} showCreateLabel createDisabled={context.readOnly}
    selected={selected} onSelect={setSelected} list={<>
      <Search scope="项目经验" showScope={false} label="问题、组件或版本" action="搜索项目经验" keyword={keyword} onSearch={search} />
      {!selected && <Data {...experiences} label="项目经验">{null}</Data>}
      {rows && <p role="status" className={rows.length ? "sr-only" : "ops-empty"}>
        {rows.length ? `本页${keyword ? "匹配" : "可见"} ${rows.length} 条项目经验。` : empty}
      </p>}
      {!!rows?.length && <PickList items={rows} selected={selected} onPick={record => setSelected(record.id)}
        render={record => <>
          <span>{record.problem}</span>
          {record.applicable_version && !(record.applicable_version === "未指定" && record.component === "项目" &&
            record.problem.startsWith("频道原话 · ")) && <small>{record.applicable_version}</small>}
          {record.retired_at && <small className="experience-retired">已停用</small>}
        </>} empty={empty} />}
      {experiences.controls}
      {!scope.channel_id && <p className="muted ops-empty-hint">打开来源频道后登记经验。</p>}
    </>}>
    {selected === null && scope.channel_id ? <NewExperience context={context} write={write} scope={scope} path={path}
      onSaved={record => { experiences.first(); setKeyword(""); setSelected(record.id); }} /> : <Data {...experiences} label="项目经验">
      {item ? <ExperienceDetails key={item.id} item={item} path={path} context={context} write={write}
        origin={{ keyword, before: experiences.before }} /> :
        <p>当前页没有此经验，请返回列表重新选择。</p>}
    </Data>}
  </RecordView>;
}

function NewExperience({ context, write, scope, path, onSaved }: ViewProps & {
  scope: Scope; path: string; onSaved: (record: ProjectExperience) => void;
}) {
  return <Form readOnly={!!context.readOnly} onSubmit={async data => {
    if (!scope.channel_id) return;
    const body: ExperienceInput = {
      channel_id: scope.channel_id,
      problem: value(data, "problem"), decision: value(data, "decision"), component: value(data, "component"),
      applicable_version: value(data, "applicable_version"), conditions: optional(data, "conditions"),
      original_message_id: value(data, "original_message_id"), confirmation_message_id: optional(data, "confirmation_message_id"),
      ...experienceSources(data),
    };
    const result = await write.send<ProjectExperience>(path, "POST", body, "项目经验已保存。");
    if (result) onSaved(result);
  }}>
    <Field label="问题" name="problem" required />
    <Field label="确认的结论" name="decision" required multiline />
    <Field label="适用组件" name="component" required />
    <Field label="适用版本" name="applicable_version" required />
    <Field label="适用或失效条件" name="conditions" multiline />
    <ExperienceMessages scope={scope} context={context} />
    <ProvenanceFields scope={scope} context={context} />
    <Submit label="保存项目经验" busy={write.busy || !scope.channel_id} primary />
  </Form>;
}

function experienceSources(data: FormData) {
  return { task_id: optional(data, "task_id"), report_id: optional(data, "report_id") };
}

function SourceSelect<T extends { id: string }>({ name, label, items, selected, onPick, describe, required }: {
  name: string; label: string; items: T[]; selected?: T; onPick: (item?: T) => void; describe: (item: T) => string; required?: boolean;
}) {
  const options = selected && !items.some(item => item.id === selected.id) ? [selected, ...items] : items;
  return <label>{label}<select name={name} value={selected?.id ?? ""} required={required}
    onChange={event => onPick(options.find(item => item.id === event.currentTarget.value))}>
    <option value="">请选择</option>
    {options.map(item => <option key={item.id} value={item.id}>{describe(item)}</option>)}
  </select></label>;
}

function ExperienceMessages({ scope, context, retiring }: { scope: Scope; context: PanelContext; retiring?: boolean }) {
  const channel = channelPath(scope);
  const [subarea, setSubarea] = useState("");
  const tasks = useCatalog<Task>(channel + "/tasks", context.revision, context.request);
  const locations = new Map([["", "主频道"]]);
  for (const task of tasks.data ?? []) {
    if (task.project_id === scope.project_id && task.channel_id === scope.channel_id) {
      locations.set(task.id, `${task.title} · ${task.id.slice(0, 8)}`);
    }
  }
  const history = usePage<Message>(context, query(channel + "/history", { subarea_id: subarea }));
  const [original, setOriginal] = useState<Message>();
  const [confirmed, setConfirmed] = useState<Message>();
  const messages = (history.data?.items ?? []).filter(message => message.project_id === scope.project_id &&
    message.channel_id === scope.channel_id && (message.subarea_id ?? "") === subarea);
  const policyReplies = new Map<string, Message>();
  for (const message of messages) {
    if (message.sender_id === "user" && message.source_kind === "local_user_policy" && message.reply_to_message_id) {
      policyReplies.set(message.id, message);
    }
  }
  const receiptPath = scope.channel_id && policyReplies.size ? query("/api/v1/me/pending-decisions", {
    status: "answered", project_id: scope.project_id, channel_id: scope.channel_id,
  }) : "";
  const receipts = useCatalog<Decision>(receiptPath, context.revision, context.request);
  const verifiedAnswers = new Set<string>();
  for (const receipt of receipts.data ?? []) {
    if (!receipt.answer_message_id) continue;
    const message = policyReplies.get(receipt.answer_message_id);
    if (message && receipt.status === "answered" && receipt.project_id === scope.project_id &&
      receipt.channel_id === scope.channel_id &&
      receipt.source_message_id === message.reply_to_message_id && receipt.answer_text === message.content) {
      verifiedAnswers.add(message.id);
    }
  }
  const originals = messages.filter(message => message.source_kind !== "local_user_policy" || verifiedAnswers.has(message.id));
  const confirmations = originals.filter(message => message.sender_id === "user" &&
    (message.source_kind === "local_user_chat" || message.source_kind === "local_user_policy"));
  function describe(message: Message) {
    const author = message.sender_id === "user" ? "你" : context.members.find(member => member.id === message.sender_id)?.name ?? "系统或成员";
    const text = message.content.trim().replace(/\s+/g, " ").slice(0, 120);
    const location = message.subarea_id ?? "";
    const origin = location === subarea ? "" : `${locations.get(location) ?? "子区"} · `;
    return `${origin}${author} · ${text}`;
  }
  return <>
    <Select label="消息位置" name="subarea_id" selected={subarea} onChange={setSubarea} options={[...locations]} />
    {tasks.error && <p role="alert">{tasks.error}</p>}
    {retiring ?
      <SourceSelect name="retirement_message_id" label="停用决定消息" items={confirmations} selected={confirmed}
        onPick={setConfirmed} describe={describe} required /> : <>
        <SourceSelect name="original_message_id" label="原始消息" items={originals} selected={original} onPick={setOriginal} describe={describe} required />
        <SourceSelect name="confirmation_message_id" label="确认消息" items={confirmations} selected={confirmed} onPick={setConfirmed} describe={describe} />
      </>}
    {receiptPath && <Data data={receipts.data} error={receipts.error}>{null}</Data>}
    <Data {...history} label="来源消息">
      {(!receiptPath || receipts.data) && !(retiring ? confirmations : originals).length && <p>此页没有可选的来源消息。</p>}
    </Data>
    {history.controls}
  </>;
}

function ProvenanceFields({ scope, context }: { scope: Scope; context: PanelContext }) {
  const channel = channelPath(scope);
  const [opened, setOpened] = useState(false);
  const [expanded, setExpanded] = useState(false);
  const [task, setTask] = useState<Task>();
  const [report, setReport] = useState<WorkReport>();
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
    return formatDateTime(item.created_at) + " · " + text.slice(0, limit).join("") + (text.length > limit ? "…" : "");
  }
  return <details className="experience-work" open={expanded}>
    <summary onClick={event => {
      event.preventDefault();
      setOpened(true);
      setExpanded(current => !current);
    }}>
      关联任务与报告<small>（选填）</small>
      {!expanded && task && <span>{task.title}{report && " · " + describe(report)}</span>}
      {!expanded && unresolved && <span className="work-error">有未核实的关联</span>}
    </summary>
    {opened && <div className="experience-work-fields">
      <SourceSelect name="task_id" label="来源任务" items={choices} selected={task} describe={item => item.title}
        onPick={item => {
          if (item?.id === task?.id) return;
          setTask(item);
          setCleared(!!report);
          setReport(undefined);
        }} />
      <Data {...tasks} data={taskError ? undefined : tasks.data} error={taskError} label="来源任务">{null}</Data>
      {tasks.controls}
      {cleared && <p role="status">已清除上个任务的报告。</p>}
      {task && <>
        <SourceSelect name="report_id" label="任务报告" items={options} selected={report}
          onPick={item => { setReport(item); setCleared(false); }} describe={describe} />
        <Data {...reports} data={reportError ? undefined : reports.data} error={reportError} label="任务报告">
          {!reports.loading && !options.length && <p>{report ? "此页没有任务报告，仍保留已选报告。" : "此页没有任务报告，可以只关联任务。"}</p>}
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
    {!item.retired_at && <details><summary className="danger">停用经验</summary>
      <Form readOnly={!!context.readOnly} onSubmit={data => {
        const body: RetireExperienceInput = {
          retirement_message_id: value(data, "retirement_message_id"), replacement_version: optional(data, "replacement_version"),
          ...experienceSources(data),
        };
        return write.send(path + "/" + id(item.id) + "/retire", "POST", body, "经验已停用，来源与原结论仍可查看。");
      }}>
        <ExperienceMessages scope={scope} context={context} retiring />
        <Field label="替代版本" name="replacement_version" />
        <ProvenanceFields scope={scope} context={context} />
        <Submit label="确认停用经验" busy={write.busy} tone="danger-solid" />
      </Form>
    </details>}
  </>;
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
        target: "「" + item.problem + "」 · " + channel + " → " + recipient.text,
        action: "发送经验", receipt: "所选经验已排队投递。",
      });
      if (result?.message?.id) {
        setNotice({ id: result.message.id, person: recipient.text });
        context.onShare?.({ ...origin, id: item.id, message: result.message, problem: item.problem, recipient: recipient.text });
      }
    }}>
      <p className="experience-destination">投递频道 <strong>{channel}</strong></p>
      {item.retired_at && <p className="experience-share-warning">这条经验已停用。发送时仍需核实接收成员能否查看来源。</p>}
      <Select name="recipient_member_id" label="接收成员" people={people} options={recipients} placeholder="选择来源频道成员"
        selected={selected} onChange={setSelected} emptyLabel={empty} required />
      {context.loadingMembers ? <p role="status">正在核对接收成员…</p> :
        invalid ? <p role="alert">原接收成员已不可用，请重新选择。</p> :
          !recipients.length && <p role="status">{empty}</p>}
      <Submit label="发送此经验" busy={write.busy || !!context.loadingMembers || !recipient} primary />
    </Form>
    {notice && context.onMessageJump && <button type="button" className="button-link"
      aria-label={"查看投递给" + notice.person + "的通知"}
      onClick={() => context.onMessageJump?.({ project_id: item.project_id, channel_id: item.channel_id, message_id: notice.id })}>
      查看投递通知
    </button>}
  </details>;
}
