import { t } from "../../i18n/accounts";
import { Icon, type IconName } from "../../Icon";
import { ProviderIcon } from "./ProviderIcon";
import "./provider-discovery.css";

export function ProviderWebsiteLink({ href, name }: { href: string; name: string }) {
  return <a className="icon-button ops-provider-site" href={href} target="_blank" rel="noreferrer noopener"
    aria-label={t("{0} 官网", name)} data-tip={t("官网")}>
    <Icon name="external" size={14} />
  </a>;
}

export function InlineProviderRow({ identity, name, detail, identifier, website, fallback = "terminal" }: {
  identity: string;
  name: string;
  detail?: string;
  identifier?: string;
  website?: string;
  fallback?: IconName;
}) {
  return <div className="ops-provider-row ops-provider-static" data-provider-key={identity}>
    <ProviderIcon identity={identity} fallback={fallback} />
    <span className="ops-provider-copy">
      <span className="ops-provider-name-line">
        <strong className="ops-provider-name">{name}</strong>
        {identifier && <code className="ops-provider-id">{identifier}</code>}
      </span>
      {detail && <small className="ops-provider-sub">{detail}</small>}
    </span>
    {website && <ProviderWebsiteLink href={website} name={name} />}
  </div>;
}
