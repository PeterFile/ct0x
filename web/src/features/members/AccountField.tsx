import { t } from "../../i18n/members";
import { useState } from "react";
import { accountSpec, accountsPath, type ProviderAccount } from "../../api/accounts";
import { errorText, request } from "../../api/client";
import type { DriverSpec } from "../../api/types";
import { Button } from "../../ui/Button";
import { Select } from "../../ui/Select";

export function AccountField({ provider, owner, changed }: { provider?: DriverSpec; owner?: string; changed: boolean }) {
  const [choices, setChoices] = useState<ProviderAccount[]>();
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");
  const [choice, setChoice] = useState<string>();
  const reset = changed && <input type="hidden" name="account" value="" />;
  if (!accountSpec(provider)) return reset;

  async function load() {
    setBusy(true);
    setError("");
    try {
      const accounts = await request<ProviderAccount[]>(accountsPath);
      setChoices(accounts.filter(account => account.provider_id === provider?.id));
    } catch (cause) {
      setError(errorText(cause));
    } finally {
      setBusy(false);
    }
  }

  if (!choices) return <div className="member-account">
    {reset}
    <Button type="button" variant="link" onClick={load} disabled={busy}>
      {busy ? t("正在读取账号…") : !changed && owner ? t("查看或切换账号") : t("选择账号")}
    </Button>
    {error && <small role="alert">{error}</small>}
    {changed && <small>{t("已更换 Agent，使用新 Agent 的默认账号。")}</small>}
  </div>;
  const current = !changed && choices.find(account => account.assignments?.some(ref => ref.owner_id === owner && ref.fixed));
  const selected = choice ?? (current ? current.id : "");
  const primary = choices.find(account => account.default);
  const account = choices.find(account => account.id === selected);
  return <div className="member-account">
    <label>{t("执行账号")}
      <Select name={changed || choice !== undefined ? "account" : undefined} value={selected} onChange={event => setChoice(event.target.value)}>
        <option value="">{t("跟随默认账号 {0}", primary?.label ?? t("本机配置"))}</option>
        {choices.map(item => <option key={item.id} value={item.id} disabled={item.paused || !item.auth_present}>
          {t("固定使用 {0}", item.label)}{item.paused ? t("（已暂停）") : item.auth_present ? "" : t("（未登录）")}
        </option>)}
      </Select>
    </label>
    {account && <input type="hidden" name="auth_revision" value={account.auth_revision} />}
    <small>{choices.length === 0 ? t("请在工作区设置的“模型与账号”中添加账号。") :
      account && (account.paused || !account.auth_present) ? t("此账号不可用，请切换账号或恢复登录。") :
        t("新选择从下一轮生效，正在执行的任务继续使用原账号。")}</small>
  </div>;
}
