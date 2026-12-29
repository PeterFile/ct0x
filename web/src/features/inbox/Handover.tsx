import { t } from "../../i18n/schedules";
import type { AnswerInput, Decision, DecisionOption, Member, Task } from "../../api/types";
import { Button } from "../../ui/Button";
import { recipientNames } from "../chat/mentions";
import { Select } from "../../ui/Select";

export type HandoverDraft = { option: string; member: string; permanent: boolean };

function candidate(decision: Decision, member: Member) {
  return member.status === "active" && member.project_id === decision.project_id && member.channel_id === decision.channel_id &&
    member.id !== decision.owner_member_id && (!member.task_id || member.task_id === decision.task_id) &&
    !decision.unavailable_option_indices?.some(index => decision.question.options?.[index]?.member_id === member.id);
}

function offered(decision: Decision, option: DecisionOption, index: number, members?: Member[]) {
  if (decision.unavailable_option_indices?.includes(index)) return false;
  const current = decision.author_member_id === "user";
  if (option.effect === "dismiss") return current && !option.member_id;
  if (option.effect === "cancel") return decision.author_member_id === "platform" && !option.member_id;
  if (!option.member_id || option.member_id === decision.owner_member_id || (current && option.effect !== "handover")) return false;
  return !members || members.some(member => member.id === option.member_id && candidate(decision, member));
}

export function validHandover(decision: Decision, input: AnswerInput, members?: Member[]) {
  if (decision.kind !== "handover" || decision.question.action !== "handover_task" ||
      input.permission || input.chat_source || input.answers?.length || input.version !== decision.version) return false;
  const index = input.option_index;
  const option = index === undefined ? undefined : decision.question.options?.[index];
  if (index !== undefined) {
    if (!Number.isInteger(index) || !option || !offered(decision, option, index, members)) return false;
    if (input.member_id && input.member_id !== option.member_id) return false;
  } else if (decision.author_member_id !== "platform" || !input.member_id) return false;
  const id = option?.member_id || input.member_id;
  if (!id) return !input.permanent && (option?.effect === "cancel" || option?.effect === "dismiss");
  const member = members?.find(item => item.id === id);
  if (input.permanent && member?.lifecycle !== "temporary") return false;
  return member ? candidate(decision, member) : !members && !!option;
}

export function handoverContext(decision: Decision, task: Task | undefined, members?: Member[]) {
  const current = decision.author_member_id === "user";
  const matching = task && task.project_id === decision.project_id && task.channel_id === decision.channel_id && task.id === decision.task_id;
  const stale = !!matching && (task.revision !== decision.task_revision || ["completed", "stopped"].includes(task.status));
  const title = matching && !stale ? task.title : undefined;
  const names = recipientNames(members ?? []);
  const owner = decision.owner_member_id && names.get(decision.owner_member_id)?.recipient;
  const option = decision.question.options?.find(item => item.effect === "handover");
  const next = option?.member_id && names.get(option.member_id)?.recipient;
  const text = decision.question.text;
  const departed = decision.author_member_id === "platform" && text === "选择新负责人或取消任务";
  let question = text;
  if (current && title && next && text === `确认由 ${next} 接手${title}`) question = t("确认由 {0} 接手「{1}」？", next, title);
  if (departed) question = title ? t("负责人已退出。请选择新负责人或取消「{0}」。", title) :
    t("负责人已退出。请选择新负责人或取消任务。");
  const scope = [title && !question.includes(title) && title, owner && (current ? t("现任负责人 {0}", owner) : t("原负责人 {0}", owner))].filter(Boolean).join(" ");
  return { current, stale, question, scope, names };
}

type Props = {
  decision: Decision;
  members?: Member[];
  info: ReturnType<typeof handoverContext>;
  loading: boolean;
  error?: string;
  load: () => void;
  draft: HandoverDraft;
  update: (draft: HandoverDraft) => void;
};

export function HandoverChoices({ decision, members, info, loading, error, load, draft, update }: Props) {
  const { names, current } = info;
  const options = decision.question.options ?? [];
  const chosen = draft.option === "" ? undefined : options[Number(draft.option)];
  const target = draft.member || chosen?.member_id;
  const available = members?.filter(member => candidate(decision, member));
  const chosenMember = available?.find(item => item.id === target);
  const fixed = chosenMember?.lifecycle === "temporary";
  const choice = (option: DecisionOption, index: number) => {
    if (!offered(decision, option, index, members)) return null;
    const name = option.member_id && names.get(option.member_id)?.recipient;
    return <label key={index} className="decision-option" data-cancel={option.effect === "cancel" || undefined}>
      <input type="radio" name="handover" checked={draft.option === String(index) && !draft.member}
        onChange={() => update({ member: "", option: String(index), permanent: false })} />
      <span>{option.label}{name && !option.label.includes(name) && " " + name}
        {option.effect === "cancel" && <small>{t("答复后将终止这项任务。")}</small>}</span>
    </label>;
  };
  const missing = !!(draft.member && members && !chosenMember);
  return <fieldset className="decision-handover" aria-label={info.question}>
    <legend className="sr-only">{t("交接方式")}</legend>
    {options.map((option, index) => option.effect !== "cancel" && choice(option, index))}
    {current && !options.some((item, index) => item.effect === "handover" && offered(decision, item, index, members)) &&
      <p role="alert">{t("指定的接手人不可用，请核对当前任务。")}</p>}
    {loading && <p role="status">{t("正在读取原频道成员…")}</p>}
    {error && <p role="alert">{t("原频道成员读取失败　{0}", error)}</p>}
    {!members && decision.channel_id && !loading && (decision.author_member_id === "platform" || error) &&
      <Button type="button" variant="secondary" onClick={load}>{error ? t("重新读取频道成员") : t("从原频道选择成员")}</Button>}
    {decision.author_member_id === "platform" && available && <label>{t("改派给")}<Select value={draft.member} onChange={event =>
      update({ member: event.target.value, option: "", permanent: false })}>
      <option value="">{t("选择成员")}</option>
      {missing && <option value={draft.member} disabled>{t("原选择已不可用")}</option>}
      {available.map(member => <option key={member.id} value={member.id}>{names.get(member.id)?.recipient}</option>)}
    </Select></label>}
    {fixed && <label className="decision-option decision-permanent">
      <input type="checkbox" checked={draft.permanent} onChange={event => update({ ...draft, permanent: event.target.checked })} />
      <span>{t("转为固定成员")}<small>{t("交接时将{0}转为频道固定成员，不再限定于当前任务。", names.get(chosenMember.id)?.recipient)}</small></span>
    </label>}
    {!current && options.map((option, index) => option.effect === "cancel" && choice(option, index))}
  </fieldset>;
}
