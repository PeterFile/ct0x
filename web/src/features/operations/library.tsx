import { t } from "../../i18n/ops";
import { useEffect, useLayoutEffect, useRef, useState } from "react";
import { useCatalog } from "../../api/queries";
import { Dialog } from "../../ui/Dialog";
import { Drawer } from "../../ui/Drawer";
import { SettingsHeader } from "../../shell/SettingsHeader";
import { useSettingsExit } from "../../shell/settingsExit";
import { t as skillText } from "../../i18n/skills";
import { AlertBanner } from "../../ui/Alert";
import { SkillAuthor, type SkillCreation } from "./SkillAuthor";
import { SkillRow, SkillScope } from "./SkillAccess";
import { PromoteSkill, SkillEditor } from "./SkillForms";
import { SkillImport } from "./SkillImport";
import { validId } from "../../api/directChats";
import { importKind } from "../../api/skills";
import { useSkillDraft } from "./skill-draft";
import { SkillRecord, skillLabel, skillSource, skillWarnings } from "./SkillRecord";
import { ExperienceMessages } from "./ExperienceMessages";
import { useExperienceDraft, type WorkSelection } from "./experience-draft";
import { ExperienceEditor } from "./ExperienceEditor";
import { Icon } from "../../Icon";
import { Badge } from "../../ui/Badge";
import { Button } from "../../ui/Button";
import { Disclosure } from "../../ui/Accordion";
import { EmptyState } from "../../ui/EmptyState";
import { formatDateTime } from "../../ui/format";
import { Input } from "../../ui/Input";
import { Select } from "../../ui/Select";
import { Field, Form, optional, Search, Submit, value } from "../../ui/FormControls";
import { Data } from "../../ui/ReadState";
import { PickList, RecordView } from "../../ui/RecordDisplay";
import { pushView, readView, viewLink, viewParams } from "../../viewLink";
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
const skillsPath = "/api/v1/skills";

function readGlobalSkillView() {
  if (readView().page !== "skills") return { keyword: "", selected: undefined as string | undefined };
  const params = viewParams();
  const keyword = params.get("q")?.trim() ?? "";
  const raw = params.get("skill")?.trim() ?? "";
  const selected = raw === "import" ? importView : validId(raw) ? raw : undefined;
  return { keyword, selected };
}

function linkGlobalSkillView(keyword: string, selected: string | undefined, replace = false) {
  const { page, direct } = readView();
  if (page !== "skills") return;
  const params = new URLSearchParams({ page });
  if (direct) params.set("direct", direct);
  if (keyword) params.set("q", keyword);
  if (selected === importView) params.set("skill", "import");
  else if (selected) params.set("skill", selected);
  const url = viewLink(params);
  if (url === window.location.pathname + window.location.search + window.location.hash) return;
  if (replace) window.history.replaceState(window.history.state, "", url);
  else pushView(params);
}

function renderSkillRow(item: SkillSnapshot) {
  const warnings = skillWarnings(item);
  return <>
    <span>{item.name}</span>
    <span className="skill-source">
      <span>{skillSource(item)}</span>
      {warnings.map(warning => <Badge key={warning} tone="warning" size="sm">{warning}</Badge>)}
    </span>
  </>;
}

export function SkillDetail({ context, write, selected, onSaved }: ViewProps & { selected: string; onSaved: (id: string) => void }) {
  const detail = useRead<SkillSnapshot>(context, scopedQuery(skillsPath + "/" + id(selected), context.scope));
  const record = detail.error ? undefined : detail.data;
  const skill = record && record.id === selected &&
    (!record.project_id || record.project_id === context.scope?.project_id) &&
    (!record.channel_id || record.channel_id === context.scope?.channel_id) ? record : undefined;
  const error = record && !skill ? t("技能内容与所选项目或当前范围不符。") : detail.error;
  function handleSaved(savedId: string) {
    if (savedId === selected) detail.retry();
    onSaved(savedId);
  }
  return <Data {...detail} label={t("技能详情")} skeleton="detail" data={skill} error={error}>{skill && <>
    <SkillRecord skill={skill} key={skill.id} reader={!context.scope} />
    {!context.scope && !skill.access?.removed && <SkillScope key={skill.access?.version ?? 0} context={{ ...context, readOnly: detail.loading || context.readOnly }} skill={skill} write={write} />}
    {!context.scope && !skill.access?.removed && skill.source === "user" && skill.source_uri === "user///" + skill.name &&
      !skill.resources?.length && !skill.tools?.length && !skill.compatibility && skill.content !== undefined &&
      <Disclosure label={t("编辑技能")}>
        <SkillAuthor original={skill} context={{ ...context, readOnly: detail.loading || context.readOnly }} write={write} onSaved={handleSaved} />
      </Disclosure>}
    {!skill.access?.removed && importKind(skill) && <SkillImport key={JSON.stringify([skill.id, skill.commit, context.readOnly])} context={context}
      write={write} skill={skill} refreshing={detail.loading} onSaved={handleSaved} />}
    {skill.source === "project_draft" && skill.content !== undefined &&
      <PromoteSkill key={JSON.stringify([skill.id, skill.content_sha256, context.readOnly])} skill={skill}
        refreshing={detail.loading} context={context} write={write} onSaved={handleSaved} />}
  </>}</Data>;
}

function SkillDraftGuard({ showNotice, busy, discard }: { showNotice: boolean; busy: boolean; discard: () => void }) {
  const [exit, setExit] = useState<{ leave?: () => void; trigger: HTMLElement | null }>();
  const keep = useRef<HTMLButtonElement>(null);
  function confirm(leave?: () => void) {
    if (!busy) setExit({ leave, trigger: document.activeElement instanceof HTMLElement ? document.activeElement : null });
  }
  useSettingsExit(confirm);
  useEffect(() => {
    const warn = (event: BeforeUnloadEvent) => event.preventDefault();
    window.addEventListener("beforeunload", warn);
    return () => window.removeEventListener("beforeunload", warn);
  }, []);
  return <>
    {showNotice && <AlertBanner size="sm" title={skillText("技能草稿仅保留在此页，打开「添加技能」可继续编辑。")}
      action={{ label: skillText("放弃草稿"), disabled: busy, onClick: () => confirm() }} />}
    <Dialog open={!!exit} trigger={exit?.trigger} initialFocus={keep} onDismiss={() => setExit(undefined)}
      title={skillText("放弃技能草稿？")} tone="danger" description={skillText("未保存的技能内容将丢失，无法恢复。")}
      footer={<>
        <Button ref={keep} type="button" variant="secondary" onClick={() => setExit(undefined)}>{skillText("保留草稿")}</Button>
        <Button type="button" variant="destructive" onClick={() => {
          discard();
          exit?.leave?.();
        }}>{skillText("确认放弃")}</Button>
      </>} />
  </>;
}

function GlobalSkills({ context, write }: ViewProps) {
  const [initial] = useState(readGlobalSkillView);
  const [creation, setCreation] = useState<SkillCreation>();
  const dirty = creation?.mode === "review" ? Object.values(creation.draft).some(Boolean) :
    creation?.mode === "prompt" && !!creation.description;
  const [keyword, setKeyword] = useState(initial.keyword);
  const [draft, setDraft] = useState(initial.keyword);
  const [selected, setSelected] = useState<string | undefined>(initial.selected);
  const searchRef = useRef<HTMLInputElement>(null);
  const importRef = useRef<HTMLButtonElement>(null);
  const composing = useRef(false);
  const debounce = useRef<ReturnType<typeof setTimeout> | undefined>(undefined);
  const trigger = useRef<HTMLElement | null>(null);
  const active = useRef(selected);
  useLayoutEffect(() => { active.current = selected; }, [selected]);
  const [attempt, setAttempt] = useState(0);
  const revision = context.revision + attempt;
  const skills = useCatalog<SkillSnapshot>(query("/api/v1/installed-skills", { q: keyword }), revision, context.request);
  const items = skills.error ? undefined : skills.data?.filter(item => !item.project_id && !item.channel_id);
  const installed = items?.filter(item => !item.access?.removed) ?? [];
  const removed = items?.filter(item => item.access?.removed) ?? [];
  const opening = selected === importView;

  useEffect(() => {
    const sync = () => {
      if (readView().page !== "skills") return;
      if (debounce.current) clearTimeout(debounce.current);
      const next = readGlobalSkillView();
      setKeyword(next.keyword);
      setDraft(next.keyword);
      setSelected(next.selected);
    };
    window.addEventListener("popstate", sync);
    return () => {
      window.removeEventListener("popstate", sync);
      if (debounce.current) clearTimeout(debounce.current);
    };
  }, []);

  function openSkill(next: string | undefined, target?: HTMLElement | null) {
    if (debounce.current) clearTimeout(debounce.current);
    const query = draft.trim();
    setDraft(query);
    setKeyword(query);
    if (next !== undefined) trigger.current = target ?? null;
    setSelected(next);
    linkGlobalSkillView(query, next);
  }

  function applySearch(next: string, refetchSame = false) {
    if (debounce.current) clearTimeout(debounce.current);
    if (next === keyword) {
      if (refetchSame) setAttempt(value => value + 1);
      return;
    }
    setKeyword(next);
    setSelected(undefined);
    linkGlobalSkillView(next, undefined, true);
  }

  function showSaved(savedId: string) {
    if (active.current !== selected) return;
    setSelected(savedId);
    linkGlobalSkillView(keyword, savedId, true);
  }

  function row(skill: SkillSnapshot) {
    return <SkillRow key={skill.id} skill={skill} write={write}
      context={{ ...context, readOnly: context.readOnly || skills.revision !== revision }} open={target => openSkill(skill.id, target)} />;
  }

  const Modal = opening ? Dialog : Drawer;
  return <section className="skill-index" aria-label={t("技能列表")} tabIndex={-1}>
    <SettingsHeader title={t("技能")} actions={<Button ref={importRef} type="button" variant="primary"
      disabled={context.readOnly || write.busy} onClick={() => openSkill(importView, importRef.current)}>
      <Icon name="plus" size={14} />{t("添加技能")}
    </Button>} />
    <div className="skill-toolbar">
      <form role="search" aria-label={t("技能")} className="skill-search-form" onSubmit={event => {
        event.preventDefault();
        if (!composing.current) applySearch(draft.trim(), true);
      }}>
        <Input ref={searchRef} type="search" size="sm" leadingIcon={<Icon name="search" size={14} />}
          clearable placeholder={t("搜索名称或用途")} aria-label={t("搜索技能")} name="q" value={draft}
          onCompositionStart={() => {
            composing.current = true;
            if (debounce.current) {
              clearTimeout(debounce.current);
              debounce.current = undefined;
            }
          }}
          onCompositionEnd={event => {
            composing.current = false;
            const next = event.currentTarget.value;
            setDraft(next);
            debounce.current = setTimeout(() => applySearch(next.trim()), 250);
          }}
          onValueChange={next => {
            setDraft(next);
            if (debounce.current) clearTimeout(debounce.current);
            if (!composing.current) debounce.current = setTimeout(() => applySearch(next.trim()), 250);
          }}
          onClear={() => {
            setDraft("");
            applySearch("");
          }}
          onKeyDown={event => {
            if (composing.current || event.nativeEvent.isComposing || event.nativeEvent.keyCode === 229) return;
            if (event.key === "Escape" && (draft || keyword)) {
              event.preventDefault();
              event.stopPropagation();
              setDraft("");
              applySearch("");
            }
          }} />
      </form>
    </div>
    {dirty && <SkillDraftGuard showNotice={selected === undefined} busy={write.busy} discard={() => {
      setCreation(undefined);
      importRef.current?.focus({ preventScroll: true });
    }} />}
    <Data data={items} error={skills.error} retry={() => setAttempt(value => value + 1)} label={t("技能列表")} skeleton="rows">
      <p className="skill-count" role="status">{keyword ? t("匹配 {0} 项", installed.length) : t("已安装 {0} 项", installed.length)}</p>
      {installed.length ? <ul className="skill-list">{installed.map(row)}</ul> : keyword ?
        <EmptyState variant="no-results" size="sm" className="skill-empty" title={t("没有匹配的技能")}
          secondaryAction={{ label: t("清除筛选"), onClick: () => { setDraft(""); applySearch(""); searchRef.current?.focus(); } }} /> :
        <EmptyState className="skill-empty" title={t("暂无技能")} />}
      {removed.length > 0 && <Disclosure label={t("已移除 {0} 项", removed.length)}>
        <ul className="skill-list">{removed.map(row)}</ul>
      </Disclosure>}
    </Data>
    {selected !== undefined && <Modal key={String(opening)} open className={opening ? undefined : "skill-reader"}
      title={opening ? t("添加技能") : t("技能详情")}
      trigger={trigger.current ?? searchRef.current} busy={write.busy} onDismiss={() => openSkill(undefined)}
      closeLabel={t("关闭技能详情")} dismissOnBackdrop={!opening} bodyClassName="skill-subview">
      <div ref={context.feedbackSlot} />
      {opening ? <SkillImport context={context} write={write} onSaved={showSaved} creator={{ value: creation, change: setCreation }} /> :
        <SkillDetail key={selected} context={context} write={write} selected={selected} onSaved={showSaved} />}
    </Modal>}
  </section>;
}

function ScopedSkills({ context, write }: ViewProps) {
  const [keyword, setKeyword] = useState("");
  const [selected, setSelected] = useState<string | null>();
  const skills = usePage<SkillSnapshot>(context, query(skillsPath, {
    project_id: context.scope?.project_id, channel_id: context.scope?.channel_id, q: keyword,
  }));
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
  const status = editor.draft.pending ? (write.busy ? undefined : t("等待回执")) :
    editor.draft.submitted ? t("结果待确认") : editor.draft.rejected ? t("未保存") : dirty ? t("尚未保存") : undefined;
  function showSaved(savedId: string) {
    setSelected(current => current === selected ? savedId : current);
  }
  return <RecordView listLabel={t("技能列表")} detailLabel={t("技能详情")} createLabel={context.scope?.channel_id ? t("新建技能草稿") : undefined}
    toolbar={<>
      {context.scope && <ResourceScope context={context} />}
      <Button type="button" size="sm" variant="secondary"
        disabled={context.readOnly || write.busy} onClick={() => setSelected(importView)}>{t("导入技能")}</Button>
    </>} showCreateLabel createDisabled={context.readOnly}
    createStatus={status}
    selected={selected} onSelect={setSelected} list={<>
      <Search scope={t("项目技能")} showScope={false} label={t("搜索技能")} action={t("搜索技能")}
        keyword={keyword} onSearch={search} />
      <Data {...skills} label={t("技能列表")} skeleton="rows">
        <PickList items={skills.data?.items ?? []} selected={selected} onPick={item => setSelected(item.id)} itemLabel={skillLabel}
          render={renderSkillRow} empty={keyword ? t("没有匹配的技能") : t("暂无技能")} />
      </Data>
      {skills.controls}
    </>}>
      {selected === importView ? <SkillImport context={context} write={write} onSaved={showSaved} /> :
        selected ? <SkillDetail key={selected} context={context} write={write} selected={selected} onSaved={showSaved} /> :
        context.scope?.channel_id ? <SkillEditor context={context} write={write} editor={editor} onSaved={showSaved} /> : null}
  </RecordView>;
}

export function Skills({ context, write }: ViewProps) {
  return context.scope ? <ScopedSkills context={context} write={write} /> : <GlobalSkills context={context} write={write} />;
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
  const status = draft.pending ? t("等待回执") : draft.submitted ? t("结果待确认") :
    draft.rejected ? t("未保存") : dirty ? t("尚未保存") : undefined;
  const experiences = usePage<ProjectExperience>(context, query(path, { channel_id: scope.channel_id, q: keyword }),
    context.experiencePage?.before, false, t("下一页经验"), t("回到经验首页"));
  const rows = experiences.data?.items.filter(experience => experience.project_id === scope.project_id &&
    (!scope.channel_id || experience.channel_id === scope.channel_id));
  const item = rows?.find(experience => experience.id === selected);
  const empty = keyword ? t("本页没有匹配的项目经验。") : t("本页暂无可见的项目经验。");
  function search(q: string) {
    if (q === keyword) {
      experiences.first();
      if (!experiences.before && !experiences.nextFailed) experiences.retry();
    }
    setKeyword(q);
    setSelected(undefined);
  }
  const create = dirty && selected !== null && !context.readOnly ? t("继续编辑经验") : t("新建经验");
  return <RecordView listLabel={t("经验列表")} detailLabel={t("经验详情")} createLabel={scope.channel_id ? create : undefined} createStatus={status}
    toolbar={<ResourceScope context={context} />} showCreateLabel createDisabled={context.readOnly}
    selected={selected} onSelect={next => {
      if (next === null && !dirty) write.dismiss();
      setSelected(next);
    }} list={<>
      <Search scope={t("项目经验")} showScope={false} label={t("问题、组件或版本")} action={t("搜索项目经验")} keyword={keyword} onSearch={search} />
      {!selected && <Data {...experiences} label={t("项目经验")}>{null}</Data>}
      {rows && (rows.length ? <p role="status" className="sr-only">
        {keyword ? t("本页匹配 {0} 条项目经验。", rows.length) : t("本页可见 {0} 条项目经验。", rows.length)}
      </p> : <EmptyState compact variant="no-results" title={empty} />)}
      {!!rows?.length && <PickList items={rows} selected={selected} onPick={record => setSelected(record.id)}
        render={record => <>
          <span>{record.problem}</span>
          {record.applicable_version && !(record.applicable_version === "未指定" && record.component === "项目" &&
            record.problem.startsWith("频道原话 · ")) && <small>{record.applicable_version}</small>}
          {record.retired_at && <Badge className="experience-retired" size="sm" tone="warning">{t("已停用")}</Badge>}
        </>} empty={empty} />}
      {experiences.controls}
      {!scope.channel_id && <p className="muted">{t("打开来源频道后登记经验。")}</p>}
    </>}>
    {selected === null && scope.channel_id ? <ExperienceEditor context={context} write={write} scope={scope} path={path}
      editor={editor} onLeave={() => setSelected(undefined)} onSaved={record => {
        if (!editing.current) return;
        experiences.first();
        setKeyword("");
        setSelected(record.id);
      }}>
      <ProvenanceFields scope={scope} context={context} selection={draft} onChange={editor.edit} />
    </ExperienceEditor> : <Data {...experiences} label={t("项目经验")}>
      {item ? <ExperienceDetails key={item.id} item={item} path={path} context={context} write={write}
        origin={{ keyword, before: experiences.before }} /> :
        <p>{t("当前页没有此经验，请返回列表重新选择。")}</p>}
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
    <option value="">{t("请选择")}</option>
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
  const tasks = usePage<Task>(context, opened ? channel + "/tasks" : "", undefined, false, t("下一页任务"), t("回到任务首页"));
  const reports = usePage<WorkReport>(context, task ? channel + "/tasks/" + id(task.id) + "/reports" : "",
    undefined, false, t("下一页报告"), t("回到报告首页"));
  const matches = (item: Scope) => item.project_id === scope.project_id && item.channel_id === scope.channel_id;
  const choices = (tasks.data?.items ?? []).filter(matches);
  const options = (reports.data?.items ?? []).filter(item => matches(item) && item.task_id === task?.id);
  const taskError = tasks.error || (tasks.data?.items.length && !choices.length ? t("任务与当前频道不符。") : undefined);
  const reportError = reports.error || (reports.data?.items.length && !options.length ? t("报告与当前任务不符。") : undefined);
  const unresolved = taskError || tasks.nextFailed || reportError || reports.nextFailed;
  function describe(item: WorkReport) {
    const text = Array.from(item.report.trim().replace(/\s+/g, " "));
    const limit = report?.id === item.id ? 24 : 120;
    return formatDateTime(item.created_at) + " " + text.slice(0, limit).join("") + (text.length > limit ? "…" : "");
  }
  return <Disclosure variant="plain" className="experience-work" open={expanded}
    onOpenChange={open => {
      setOpened(true);
      setExpanded(open);
    }} label={<>
      {t("关联任务与报告")}<small>{t("（选填）")}</small>
      {!expanded && task && <span>{task.title}{report && " " + describe(report)}</span>}
      {!expanded && unresolved && <span className="work-error">{t("有未核实的关联")}</span>}
    </>}>
    {opened && <div className="experience-work-fields">
      <SourceSelect name="task_id" label={t("来源任务")} items={choices} selected={task} describe={item => item.title}
        onPick={item => {
          if (item?.id === task?.id) return;
          change({ task: item, report: undefined });
          setCleared(!!report);
        }} />
      <Data {...tasks} data={taskError ? undefined : tasks.data} error={taskError} label={t("来源任务")}>{null}</Data>
      {tasks.controls}
      {cleared && <p role="status">{t("已清除上个任务的报告。")}</p>}
      {task && <>
        <SourceSelect name="report_id" label={t("任务报告")} items={options} selected={report}
          onPick={item => { change({ task, report: item }); setCleared(false); }} describe={describe} />
        <Data {...reports} data={reportError ? undefined : reports.data} error={reportError} label={t("任务报告")}>
          {!reports.loading && !options.length && <EmptyState compact announce={false} variant="no-results"
            title={report ? t("此页没有任务报告，仍保留已选报告。") : t("此页没有任务报告，可以只关联任务。")} />}
        </Data>
        {reports.controls}
      </>}
    </div>}
  </Disclosure>;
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
  const reference = item.confirmation_message_id ? t("确认消息") : item.memory_source?.system_receipt ? t("系统确认记录") : t("原始消息");
  const subject = t("「{0}」（{1}）", item.problem, item.applicable_version || t("当前版本"));
  return <Disclosure variant="plain" className="experience-retire" label={t("停用经验")} summaryProps={{ className: "danger" }}
    open={expanded} onOpenChange={open => {
      setOpened(true);
      setExpanded(open);
    }} onChangeCapture={event => {
      if (event.target instanceof HTMLSelectElement && event.target.name === "retirement_message_id") setOrderError(false);
    }}>
    {opened && <Form readOnly={!!context.readOnly || write.busy} onSubmit={data => {
      const body: RetireExperienceInput = {
        retirement_message_id: value(data, "retirement_message_id"), replacement_version: optional(data, "replacement_version"),
        ...experienceSources(data),
      };
      if (!body.retirement_message_id) return;
      setOrderError(false);
      return write.send<ProjectExperience>(path + "/" + id(item.id) + "/retire", "POST", body, {
        target: subject, action: t("停用经验"), experienceChannel: item.channel_id, receipt: t("经验已停用，来源与原结论仍可查看。"),
      }, error => setOrderError(failure(error).status === 412));
    }}>
      <ExperienceMessages scope={scope} context={context} retiring />
      <Field label={t("替代版本（选填）")} name="replacement_version" />
      <ProvenanceFields scope={scope} context={context} />
      <p className="experience-impact">{t("将停用{0}。来源与原结论仍可查看。", subject)}</p>
      {orderError ? <p role="alert">{t("未停用。请核对决定消息是否晚于{0}。", reference)}</p> :
        <p className="experience-order">{t("停用决定须晚于{0}。", reference)}</p>}
      <Submit label={t("确认停用经验")} busy={write.busy} tone="danger-solid" />
    </Form>}
  </Disclosure>;
}

function ShareExperience({ item, scope, path, context, write, origin }: DetailProps & { scope: Scope }) {
  const [selected, setSelected] = useState("");
  const [notice, setNotice] = useState<{ id: string; person: string }>();
  const local = !!scope.channel_id && scope.project_id === context.scope?.project_id && scope.channel_id === context.scope.channel_id;
  const channel = local && context.taskChannelName ? "#" + context.taskChannelName : t("频道 {0}", item.channel_id);
  const people = local ? context.members.filter(member => member.status === "active" && !member.task_id &&
    member.project_id === scope.project_id && member.channel_id === scope.channel_id) : [];
  const recipients = memberOptions(people);
  const recipient = personChoices({ people, options: recipients }).find(person => person.id === selected);
  const invalid = !!selected && !recipient;
  const empty = !local ? t("请回到来源频道选择成员。") : t("本频道暂无可接收经验的成员。");
  return <Disclosure variant="plain" className="experience-share" label={t("发送经验给成员")}>
    <Form readOnly={!!context.readOnly || write.busy} onSubmit={async data => {
      if (!recipient || context.loadingMembers || value(data, "recipient_member_id") !== recipient.id) return;
      setNotice(undefined);
      const body: ShareExperienceInput = { channel_id: item.channel_id, recipient_member_id: recipient.id };
      const result = await write.send<MessageResult>(path + "/" + id(item.id) + "/share", "POST", body, {
        target: t("「{0}」 {1} → {2}", item.problem, channel, recipient.text),
        action: t("发送经验"), receipt: t("所选经验已排队投递。"),
      });
      if (result?.message?.id) {
        setNotice({ id: result.message.id, person: recipient.text });
        context.onShare?.({ ...origin, id: item.id, message: result.message, problem: item.problem, recipient: recipient.text });
      }
    }}>
      <p className="experience-destination">{t("投递频道")} <strong>{channel}</strong></p>
      {item.retired_at && <p className="experience-share-warning">{t("这条经验已停用。发送时仍需核实接收成员能否查看来源。")}</p>}
      <PeoplePicker name="recipient_member_id" label={t("接收成员")} people={people} options={recipients} placeholder={t("选择来源频道成员")}
        selected={selected} onChange={setSelected} emptyLabel={empty} required />
      {context.loadingMembers ? <p role="status">{t("正在核对接收成员…")}</p> :
        invalid ? <p role="alert">{t("原接收成员已不可用，请重新选择。")}</p> :
          !recipients.length && <p role="status">{empty}</p>}
      <Submit label={t("发送此经验")} busy={write.busy || !!context.loadingMembers || !recipient} primary />
    </Form>
    {notice && context.onMessageJump && <Button type="button" variant="link"
      aria-label={t("查看投递给{0}的通知", notice.person)}
      onClick={() => context.onMessageJump?.({ project_id: item.project_id, channel_id: item.channel_id, message_id: notice.id })}>
      {t("查看投递通知")}
    </Button>}
  </Disclosure>;
}
