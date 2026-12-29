async page => {
  const button = name => page.getByRole("button", { name, exact: true });
  const account = { priority: 1, revision: 1, provider_id: "codex", auth_revision: 1, auth_present: true, paused: false, login_command: "" };
  const accounts = [
    { ...account, id: "work", label: "工作账号", default: true, assignments: [{ kind: "member", owner_id: "author", name: "小海", fixed: true, channel: "日常" }] },
    { ...account, id: "two", label: "个人" },
    { ...account, id: "three", label: "团队" },
    { ...account, id: "four", label: "订阅", provider_id: "orbit" },
  ];
  const member = {
    member_id: "author", project: "演示", channel: "日常", name: "小海", provider_id: "codex", account_id: "work", model: "large",
    revision: 7, accounts: [], providers: [], auto_account: false, auto_provider: false,
    last_switch: "工作账号周额度已用尽，已切换至个人。", switched_at: new Date().toISOString(),
  };
  await page.route("**/api/v1/me/accounts", route => route.fulfill({ json: accounts }));
  await page.route("**/api/v1/me/routing", route => {
    const req = route.request();
    if (req.method() === "PUT") Object.assign(member, req.postDataJSON(), { revision: 8 });
    return route.fulfill({ json: { items: [member] } });
  });
  const driver = { install: "installed", account: "logged_in", connectivity: "available", capabilities: { accounts: true },
    account_spec: { home_env_var: "FIXTURE_HOME", credential_file: "session.local", login_command_template: "fixture login" } };
  await page.route("**/api/v1/providers", route => route.fulfill({ json: [
    { ...driver, id: "codex", display_name: "Codex" },
    { ...driver, id: "orbit", display_name: "轨道", models: [{ id: "balanced", thinking_levels: ["high", "medium"] }] },
  ] }));
  await page.setViewportSize({ width: 1280, height: 960 });
  await button("工作区设置").click();
  await button("账号与额度").click();
  await page.getByText("1 位成员使用此账号").click();
  await button("设置小海的自动切换").click();
  const panel = page.getByRole("region", { name: "成员自动切换" });
  await panel.getByText(/工作账号周额度已用尽/).waitFor();
  await panel.getByRole("switch", { name: "自动切换备用账号" }).click();
  await panel.getByRole("button", { name: "添加备用账号" }).click();
  await page.getByRole("menuitem", { name: "个人" }).click();
  await panel.getByRole("button", { name: "添加备用账号" }).click();
  await page.getByRole("menuitem", { name: "团队" }).click();
  await button("上移团队").click();
  await panel.getByRole("switch", { name: "自动切换备用服务商" }).click();
  await panel.getByRole("button", { name: "添加备用服务商" }).click();
  await page.getByRole("menuitem", { name: "轨道 订阅" }).click();
  await panel.getByText("轨道 订阅", { exact: true }).waitFor();
  await panel.getByLabel("备用模型").selectOption("balanced");
  await panel.getByLabel("推理等级").selectOption("high");
  await panel.scrollIntoViewIfNeeded();
  await page.screenshot({ path: "routing-desktop.png" });
  await page.setViewportSize({ width: 390, height: 844 });
  await panel.scrollIntoViewIfNeeded();
  await page.screenshot({ path: "routing-mobile.png" });
  if (await panel.evaluate(el => el.scrollWidth > el.clientWidth + 1)) throw Error("自动切换区域横向溢出");
  await button("保存切换设置").click();
  await page.getByText(/已保存自动切换设置/).waitFor();
  if (!member.auto_account || !member.auto_provider || member.accounts.join(",") !== "three,two" ||
    member.providers[0]?.provider_id !== "orbit" || member.providers[0].model !== "balanced" || member.providers[0].thinking_level !== "high") throw Error("保存的顺序或模型不一致");
  return "routing-e2e passed";
}
