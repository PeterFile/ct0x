import { t } from "../../i18n/chat";
import type { RecipientDeliveryOutcome } from "../../api/types";
import type { RecipientNames } from "./mentions";
import { BotLink } from "./BotLink";

const deliveryLabels = {
  delivered: "已投递",
  queued: "已排队",
  steered: "已插话",
  suppressed: "已停止投递",
  awaiting_decision: "等待决定",
  duplicate_in_turn: "本轮重复，未再次投递",
  branch_closed: "讨论已结束",
  recipient_unavailable: "成员不可用",
  budget_exhausted: "协作额度已用完",
  circuit_open: "协作已熔断",
  hop_limit: "已达转交上限",
  repeated: "重复请求",
  policy_changed: "协作权限已变化",
  collecting: "正在收集回复",
  task_state_disallowed: "当前任务状态不允许投递",
  driver_unsupported: "当前驱动不支持这项操作",
  failed: "投递失败",
} as const satisfies Record<RecipientDeliveryOutcome["status"], string>;

export function DeliveryOutcomes({ outcomes, names }: { outcomes: RecipientDeliveryOutcome[]; names: RecipientNames }) {
  return <ul className="delivery-outcomes" aria-label={t("逐人投递结果")}>
    {outcomes.map(({ recipient_member_id, status, reason }) => {
      const label = deliveryLabels[status] || "投递结果待核对";
      return <li key={recipient_member_id}>
        <BotLink memberId={recipient_member_id}>
          {names.get(recipient_member_id)?.recipient || t("成员 {0}", recipient_member_id)}
        </BotLink> {t(label)}
        {reason && reason !== label && <span> · {reason}</span>}
      </li>;
    })}
  </ul>;
}
