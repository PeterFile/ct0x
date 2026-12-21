function text(data: FormData, key: string) {
  return String(data.get(key) ?? "").trim() || undefined;
}
const skills = (data: FormData) => (text(data, "skills") ?? "").split(/[\n,，]/).map(item => item.trim()).filter(Boolean);

export function peopleInput(data: FormData) {
  const account = data.get("account");
  const revision = Number(data.get("auth_revision"));
  return {
    ...(typeof account === "string" ? { account_policy: { account_id: account, auth_revision: revision || undefined } } : {}),
    name: text(data, "name"),
    role: text(data, "role"),
    provider_id: text(data, "provider"),
    model: String(data.get("model") ?? "").trim(),
    thinking_level: String(data.get("thinking") ?? "").trim(),
    skills: skills(data),
  };
}
