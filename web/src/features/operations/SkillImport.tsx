import { useId, useLayoutEffect, useRef, useState } from "react";
import { importKind, localWatch, matchesImport } from "../../api/skills";
import type {
  SkillImportInput, SkillImportResult, SkillLocalWatchInput, SkillLocation, SkillPreview, SkillPreviewInput, SkillPreviewItem, SkillSnapshot,
} from "../../api/types";
import { AlertBanner } from "../../ui/Alert";
import { Badge } from "../../ui/Badge";
import { Button } from "../../ui/Button";
import { Input } from "../../ui/Input";
import { Form, SelectField, value } from "../../ui/FormControls";
import { Switch } from "../../ui/Switch";
import { SkillContents, SkillOrigin, watchLabels } from "./SkillRecord";
import { SkillHistory } from "./SkillHistory";
import { failure, id, type PanelContext, type Write } from "./shared";
import "./skill-import.css";

type Props = {
  context: PanelContext; write: Write; onSaved: (id: string) => void;
  skill?: SkillSnapshot; refreshing?: boolean;
};

type Stage =
  | { kind: "history" }
  | { kind: "loading" }
  | { kind: "error"; message: string }
  | { kind: "preview"; input: SkillPreviewInput; result: SkillPreview };

function safeGitLocation(location: string) {
  if (/^(\/|[a-z]:[\\/])/i.test(location)) return true;
  try {
    const url = new URL(location);
    return url.protocol === "https:" && !url.username && !url.password && !url.search && !url.hash;
  } catch { return false; }
}

function isCurrent({ skill, current_id, current_commit, directory_revision }: SkillPreviewItem, result: SkillPreview) {
  return !directory_revision && skill.id === current_id && (result.kind !== "git" || current_commit === result.commit);
}

function validDirectoryRevision({ current_id, directory_revision }: SkillPreviewItem, input: SkillPreviewInput) {
  if (directory_revision === undefined) return true;
  return "kind" in input && input.kind === "local" && typeof current_id === "string" && !!current_id.trim() &&
    typeof directory_revision === "string" && /^[0-9a-f]{64}$/.test(directory_revision);
}

function LocalWatch({ disabled, skill, onChange }: { disabled: boolean } & (
  | { skill: SkillSnapshot; onChange: (enabled: boolean) => void }
  | { skill?: never; onChange?: never }
)) {
  const hint = useId();
  const state = skill && localWatch(skill);
  return <div className="skill-watch-block">
    <div className="skill-destination">
      <Switch size="sm" className="skill-watch" label="监听本地更新" name="watch_local" aria-describedby={hint}
        disabled={disabled} checked={skill ? !!state : undefined} onCheckedChange={onChange} />
      {skill && state && state !== "watching" && <Badge tone="warning" size="sm" role="status">{watchLabels[state]}</Badge>}
    </div>
    <p className="skill-target" id={hint}>{!skill && disabled ? "所选项包含已有技能。请单独选择新增技能以开启监听。" :
      state === "unavailable" ? "请检查本地目录和读取权限。当前技能仍可使用。" :
      state === "update" ? "选择「检查更新」预览变化。确认后才会更新当前技能。" :
      "本地文件变化时仅提示，预览并确认后才会更新。"}</p>
  </div>;
}

function ImportPreview({ result, cancel, destination, locked, confirm }: {
  result: SkillPreview; cancel?: () => void; destination: string; locked: boolean;
  confirm: (items: SkillPreviewItem[], watchLocal: boolean) => void;
}) {
  const update = !!cancel;
  const [selected, setSelected] = useState<string[]>([]);
  const heading = useRef<HTMLHeadingElement>(null);
  useLayoutEffect(() => { heading.current?.focus(); }, []);
  const available = result.items.filter(item => !item.skill.conflict && !isCurrent(item, result));
  const chosen = update ? available : available.filter(item => selected.includes(item.skill.name));
  const bulk = available.filter(item => !item.directory_revision).map(item => item.skill.name);
  const all = bulk.every(name => selected.includes(name));
  const canWatch = !update && result.kind === "local" && available.some(item => !item.current_id);
  const includesUpdate = chosen.some(item => item.current_id);
  return <Form readOnly={locked} onSubmit={data => confirm(chosen, canWatch && !includesUpdate && data.has("watch_local"))}>
    <div className="skill-destination">
      <h4 ref={heading} tabIndex={-1}>{update ? "更新预览" : "找到 " + result.items.length + " 项技能"}</h4>
      {cancel && <Button type="button" variant="link" onClick={cancel}>取消更新</Button>}
    </div>
    <SkillOrigin source={result} />
    {!update && bulk.length > 1 && <Button type="button" variant="link"
      onClick={() => setSelected(all ? [] : [...new Set([...selected, ...bulk])])}>
      {all ? "取消全选" : bulk.length === available.length ? "全选可导入项" : "全选无需重新授权的技能"}
    </Button>}
    {result.items.map(item => {
      const { skill, current_id, current_commit, directory_revision } = item;
      const unchanged = isCurrent(item, result);
      const name = skill.name;
      return <article key={name} aria-label={name}>
        <div className="skill-destination">
          {update ? <strong>{name}</strong> : <label className="ops-check">
            <input type="checkbox" disabled={!!skill.conflict || unchanged} checked={selected.includes(name)}
              onChange={event => setSelected(event.target.checked ? [...selected, name] : selected.filter(item => item !== name))} />
            {name}
          </label>}
          {skill.conflict ? <Badge tone="warning" size="sm">名称冲突，来源不同</Badge> :
            directory_revision ? <Badge tone="warning" size="sm">目录已更换</Badge> :
            unchanged ? <span className="skill-item-state">已是最新版本</span> :
            current_id === skill.id ? <span className="skill-item-state">仅更新 Git 提交</span> :
            current_id ? <Badge tone="warning" size="sm">有更新</Badge> :
            <span className="skill-item-state">新增</span>}
        </div>
        {directory_revision && !skill.conflict && <p className="skill-target">
          勾选并确认后将授权使用新目录，沿用现有监听设置。{current_id === skill.id ? "内容相同，不会新建版本。" : "正文和资源将更新为预览版本。"}
        </p>}
        {!update && current_commit && <p className="skill-target">当前提交 <code>{current_commit}</code></p>}
        {skill.description && <p className="skill-description">{skill.description}</p>}
        <SkillContents skill={skill} preview />
      </article>;
    })}
    {!!available.length && <>
      {canWatch && <LocalWatch key={String(includesUpdate)} disabled={includesUpdate} />}
      <p className="skill-target">{available.every(item => item.skill.id === item.current_id)
        ? result.kind === "git" ? "只更新来源的 Git 提交，正文和资源保持不变。" : "请先确认新目录可信。"
        : "仅导入可信来源的技能。更新内容会替换当前正文和资源，可在版本历史中回滚。"}</p>
      <div className="skill-destination">
        <span>{update ? destination : "已选 " + chosen.length + " 项 → " + destination}</span>
        <Button type="submit" variant="primary" size="sm" disabled={locked || !chosen.length}>
          {update ? "确认更新" : "确认导入"}
        </Button>
      </div>
    </>}
  </Form>;
}

export function SkillImport({ context, write, onSaved, skill, refreshing }: Props) {
  const [kind, setKind] = useState<SkillLocation["kind"]>("local");
  const [stage, setStage] = useState<Stage>();
  const checkButton = useRef<HTMLButtonElement>(null);
  const composing = useRef(false);
  const project = skill ? skill.project_id : context.scope?.project_id;
  const scope = project ? { project_id: project } : {};
  const destination = project ? "项目「" + (context.projectName || project) + "」" : "工作区技能库";
  const target = destination + (project ? "（所有频道可用）" : "（所有项目可用）");
  const loading = stage?.kind === "loading";
  const busy = loading || write.busy || !!refreshing;
  const locked = busy || !!context.readOnly;
  const watchPath = skill && importKind(skill) === "local" ? "/api/v1/skills/" + id(skill.id) + "/local-watch" : undefined;

  async function preview(input: SkillPreviewInput) {
    if (locked) return;
    write.dismiss();
    setStage({ kind: "loading" });
    try {
      const result = await context.request<SkillPreview>("/api/v1/skill-imports/preview", { method: "POST", body: input });
      if (result?.kind !== (skill ? importKind(skill) : kind) || !result.location ||
          (result.kind === "git" && !result.commit) || !Array.isArray(result.items) ||
          result.items.some(item => !matchesImport(item?.skill, project, result.kind) ||
            !validDirectoryRevision(item, input) ||
            (result.kind === "git" && item.current_id && !item.current_commit)) ||
          new Set(result.items.map(item => item.skill.name)).size !== result.items.length ||
          (skill && (result.items.length !== 1 || result.items[0].skill.name !== skill.name ||
            result.items[0].skill.source_uri !== skill.source_uri || result.items[0].current_id !== skill.id ||
            result.items[0].current_commit !== skill.commit))) {
        setStage({ kind: "error", message: "预览与所选来源、版本或范围不符，请刷新技能列表后重试。" });
        return;
      }
      setStage({ kind: "preview", input, result });
    } catch (error) {
      setStage({ kind: "error", message: failure(error).problem?.message || "未能读取技能来源，请检查路径后重试。" });
    }
  }

  function readSource(data: FormData) {
    if (composing.current) return;
    const location = value(data, "location");
    const ref = value(data, "ref");
    const subdir = value(data, "subdir");
    if (!location || (kind === "git" && !safeGitLocation(location))) {
      setStage({ kind: "error", message: kind === "git" ?
        "请输入本地仓库的绝对路径，或不含凭据、查询参数和片段的 HTTPS 地址。" : "请输入本地目录的绝对路径。" });
      return;
    }
    return preview({ ...scope, kind, location, ...(subdir && { subdir }), ...(kind === "git" && ref && { ref }) });
  }

  function cancelUpdate() {
    setStage(undefined);
    checkButton.current?.focus();
  }

  function changeWatch(enabled: boolean) {
    if (locked || !skill || !watchPath) return;
    const body: SkillLocalWatchInput = { ...scope, enabled };
    const action = enabled ? "开启本地更新监听" : "关闭本地更新监听";
    void write.send<SkillSnapshot>(watchPath, "PUT", body, {
      target: skill.name + " " + target, action, receipt: "已" + action + "。", skillChecksum: skill.content_sha256,
    });
  }

  async function confirm(items: SkillPreviewItem[], watchLocal: boolean) {
    if (locked || stage?.kind !== "preview" || !items.length) return;
    const source = watchLocal && "kind" in stage.input && stage.input.kind === "local"
      ? { ...stage.input, watch_local: true as const } : stage.input;
    const body: SkillImportInput = {
      ...source, ...(stage.result.kind === "git" && { commit: stage.result.commit }),
      items: items.map(({ skill, current_id, current_commit, directory_revision }) => ({
        name: skill.name, snapshot_id: skill.id, content_sha256: skill.content_sha256,
        ...(current_id && { current_id }), ...(current_commit && { current_commit }),
        ...(directory_revision && { directory_revision }),
      })),
    };
    const result = await write.send<SkillImportResult>("/api/v1/skill-imports", "POST", body, {
      target, action: skill ? "更新技能" : "导入技能",
      receipt: items.every(item => item.current_id === item.skill.id) ?
        stage.result.kind === "git" ? "Git 提交已更新，正文和资源未变。" : "已重新授权本地目录，未新建版本。" :
        skill ? "技能已更新。" : "已导入 " + items.length + " 项技能。",
    }, error => {
      const { status } = failure(error);
      if (status === 409 || status === 412) setStage(undefined);
    });
    if (result?.items[0]) {
      setStage(undefined);
      onSaved(result.items[0].id);
    }
  }

  return <section className="skill-import" aria-label={skill ? "管理导入的技能" : "导入技能"} onKeyDown={event => {
    if (!skill || stage?.kind !== "preview" || locked || event.key !== "Escape" ||
        event.nativeEvent.isComposing || event.nativeEvent.keyCode === 229) return;
    event.preventDefault();
    event.stopPropagation();
    cancelUpdate();
  }}>
    {!skill && <h3>导入技能</h3>}
    <p className="skill-target">{target}</p>
    {skill && watchPath && <>
      <LocalWatch disabled={locked} skill={skill} onChange={changeWatch} />
      {(skill.local_watch === "unavailable" || stage?.kind === "error" || (write.path === watchPath && !write.confirmed && !write.busy)) &&
        <p className="skill-target">若目录已更换，请在「{project ? "项目技能" : "工作区技能库"}」选择「导入技能」，重新输入目录路径并预览确认。关闭监听无需重新授权。</p>}
    </>}
    {skill ? <div className="button-row">
      <Button variant="secondary" size="sm" ref={checkButton} type="button" disabled={locked} onClick={() => void preview({ ...scope, snapshot_id: skill.id })}>检查更新</Button>
      <Button variant="secondary" size="sm" type="button" disabled={busy} aria-expanded={stage?.kind === "history"}
        onClick={() => setStage(stage?.kind === "history" ? undefined : { kind: "history" })}>版本历史</Button>
    </div> : <div onCompositionStart={() => { composing.current = true; }} onCompositionEnd={() => { composing.current = false; }}
      onChange={() => { setStage(undefined); write.dismiss(); }}>
      <Form readOnly={locked} onSubmit={readSource}>
        <SelectField label="来源类型" name="kind" selected={kind} options={[["local", "本地目录"], ["git", "Git 仓库"]]}
          onChange={next => setKind(next === "git" ? "git" : "local")} />
        <Input size="sm" label={kind === "git" ? "仓库地址" : "目录路径"}
          name="location" required spellCheck={false} autoComplete="off" autoCapitalize="none"
          placeholder={kind === "git" ? "HTTPS 地址或本地仓库绝对路径" : "服务所在主机的绝对路径"} />
        {kind === "git" && <Input size="sm" label="Git 引用"
          name="ref" placeholder="分支、标签或提交，默认 HEAD" spellCheck={false} autoCapitalize="none" />}
        <Input size="sm" label="子目录" name="subdir" placeholder="可选，填写相对路径" spellCheck={false} autoCapitalize="none" />
        <div className="skill-actions">
          <Button type="submit" variant={stage?.kind === "preview" ? "secondary" : "primary"} size="sm" disabled={locked}>预览导入</Button>
        </div>
      </Form>
    </div>}
    {loading && <p role="status">正在读取来源中的技能…</p>}
    {stage?.kind === "error" && <AlertBanner size="sm" variant="danger" title={stage.message} />}
    {stage?.kind === "preview" && <ImportPreview key={String(context.readOnly)} result={stage.result}
      cancel={skill ? cancelUpdate : undefined} destination={destination} locked={locked} confirm={confirm} />}
    {skill && stage?.kind === "history" && <SkillHistory context={context} write={write} skill={skill}
      target={target} locked={locked} onSaved={onSaved} />}
    {!write.confirmed && (write.path === "/api/v1/skill-imports" || write.path?.endsWith("/rollback") ||
      write.path?.endsWith("/local-watch")) &&
      <div ref={context.feedbackSlot} />}
  </section>;
}
