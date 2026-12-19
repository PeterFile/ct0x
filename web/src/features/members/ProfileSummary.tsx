import type { AgentProfile, ProviderStatus } from "../../api/types";
import { ProviderIcon } from "../operations/ProviderIcon";
import { levels } from "./ModelFields";

export function ProfileSummary({ profile, providers }: { profile: AgentProfile; providers: ProviderStatus[] }) {
  const agent = providers.find(provider => provider.id === profile.provider_id);
  const level = profile.thinking_level;
  const model = profile.model || "默认模型";
  const strength = level ? levels.get(level) ?? level : "默认推理";
  const label = [agent?.name || profile.provider_id, model, strength].join(" · ");
  return <span className="profile-summary" title={label}>
    <ProviderIcon identity={`agent:${profile.provider_id}`} fallback="terminal" />
    <span>{label}</span>
  </span>;
}
