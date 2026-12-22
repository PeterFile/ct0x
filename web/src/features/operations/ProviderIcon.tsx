import { useState } from "react";
import { Icon, type IconName } from "../../Icon";
import { defaultProviderIcon, providerBrands } from "./providerBrands";
import "./provider-icon.css";

export function ProviderIcon({ identity, fallback = defaultProviderIcon }: { identity: string; fallback?: IconName }) {
  const file = providerBrands.get(identity);
  const [failed, setFailed] = useState<string>();
  return <span className="ops-provider-icon" aria-hidden="true">
    {file && failed !== file
      ? <img key={file} src={`/brands/${file}`} alt="" width={26} height={26} loading="lazy"
          onError={() => setFailed(file)} />
      : <Icon name={fallback} size={18} />}
  </span>;
}
