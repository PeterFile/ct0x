import type { AgentProfile, ProviderStatus } from "../../api/types";
import { ProviderIcon } from "../operations/ProviderIcon";
import { levels } from "./ModelFields";

export function ProfileSummary({ profile, providers, showId }: { profile: AgentProfile; providers: ProviderStatus[]; showId?: boolean }) {
  const agent = providers.find(provider => provider.id === profile.provider_id);
  const level = profile.thinking_level;
  const model = profile.model || "默认模型";
  const strength = level ? levels.get(level) ?? level : "默认推理";
  const provider = showId && agent?.name && agent.name.toLowerCase() !== profile.provider_id.toLowerCase()
    ? agent.name + " (" + profile.provider_id + ")" : agent?.name || profile.provider_id;
  const label = [provider, model, strength].join(" · ");
  return <span className="profile-summary" title={label}>
    <ProviderIcon identity={`agent:${profile.provider_id}`} fallback="terminal" />
    <span>{label}</span>
  </span>;
}
