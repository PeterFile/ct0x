import type { DiscoveredAgent, ProviderInstallations } from "../../api/types";
import { Icon } from "../../Icon";
import { ProviderIcon } from "./ProviderIcon";
import { Disclosure } from "../../ui/Accordion";
import { Facts } from "../../ui/RecordDisplay";
import "./provider-discovery.css";

export function ProviderWebsite({ href }: { href: string }) {
  return <a className="ops-external-link" href={href} target="_blank" rel="noreferrer noopener" aria-description="另开页面">
    <span>{href}</span><span aria-hidden="true">另开页面 <Icon name="external" size={13} /></span>
  </a>;
}

export function FoundAgent({ agent, website, ambiguous }: { agent: DiscoveredAgent; website?: string; ambiguous: boolean }) {
  const description = agent.description?.trim();
  const purpose = agent.installed && description?.match(/^本机(?:已)?发现的([^，。！？\n]+)。?$/)?.[1];
  const showId = ambiguous || !agent.name;
  const details = purpose && showId ? "查看发现说明" : purpose ? "查看发现说明与程序标识" : "查看程序标识";
  return <article className="ops-provider discovered-agent">
    <header>
      <h3 className="ops-subject">
        <ProviderIcon identity={`agent:${agent.id}`} fallback="terminal" />
        {agent.name || agent.id}
      </h3>
      {ambiguous && agent.name && <code>{agent.id}</code>}
      {description && <p>{purpose || agent.description}</p>}
    </header>
    <div>
      <dl className="discovery-status">
        <div><dt>本机状态</dt><dd>{agent.installed ? "已发现" : "尚未安装"}</dd></div>
        <div><dt>运行对接</dt><dd>暂未对接</dd></div>
      </dl>
      <p>{agent.installed ? "只发现了可执行文件，尚未证实已登录、能连通或能执行成员任务。" :
        "仅供查看程序信息与检测本机安装情况，工作区暂不支持用它运行任务。"}</p>
    </div>
    <Facts rows={[
      ["可执行路径", agent.path && <code>{agent.path}</code>],
      ["官方网站", website && <ProviderWebsite href={website} />],
    ]} />
    {(purpose || !showId) && <Disclosure className="discovery-record" label={details}>
      <Facts rows={[
        ["发现说明", purpose ? agent.description : undefined],
        ["程序标识", !showId ? <code>{agent.id}</code> : undefined],
      ]} />
    </Disclosure>}
  </article>;
}

export function DiscoveredInstallations({ installation, fallback }: { installation: ProviderInstallations; fallback?: string }) {
  const items: { path: string; version?: string }[] = installation.candidates.length ? installation.candidates :
    fallback ? [{ path: fallback }] : [];
  return <Disclosure className="discovery-record" label="查看版本与路径">
    {items.length ? <ol aria-label="本机安装记录">
      {items.map((item, index) => <li key={JSON.stringify([item.path, item.version, index])}>
        <Facts rows={[
          ["版本", item.version?.trim() ? item.version : "版本未知"],
          ["可执行路径", item.path ? <code>{item.path}</code> : "未记录可执行路径。"],
        ]} />
      </li>)}
    </ol> : <p>未记录可执行路径。</p>}
  </Disclosure>;
}
