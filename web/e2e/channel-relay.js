async page => {
  await page.setViewportSize({ width: 1440, height: 900 });
  const button = name => page.getByRole("button", { name, exact: true });
  await button("新建项目").click();
  await page.getByLabel("名称", { exact: true }).fill("Agent 空间开发");
  await button("创建").click();
  await page.getByRole("heading", { name: "日常", exact: true }).waitFor();
  await button("成员").click();
  for (const name of ["Yangjian", "codex", "离线成员"]) {
    await button("添加成员").click();
    await page.getByLabel("名称", { exact: true }).fill(name);
    await page.getByLabel("运行器", { exact: true }).fill(name === "离线成员" ? "offline" : "test");
    await button("保存").click();
    await page.getByRole("heading", { name: "添加成员" }).waitFor({ state: "hidden" });
  }
  await button("关闭详情").click();
  await button("管理频道 日常").click();
  const selection = page.getByLabel("默认接话人");
  await selection.getByRole("option", { name: "Yangjian" }).waitFor({ state: "attached" });
  if (await selection.inputValue() !== await selection.getByRole("option", { name: "Yangjian" }).getAttribute("value")) {
    throw new Error("首位合格成员未自动设为管理员");
  }
  await page.screenshot({ path: "settings.png" });
  await button("关闭").click();
  await selection.waitFor({ state: "detached" });
  const input = page.getByRole("textbox", { name: "消息", exact: true });
  await input.fill("让 codex 自己介绍一下");
  await input.press("Enter");
  const timeline = page.getByRole("region", { name: "消息时间线" });
  const answer = timeline.getByText("我能帮助团队编写和检查代码。", { exact: true });
  await answer.waitFor();
  const article = timeline.getByRole("article").filter({ hasText: "我能帮助团队编写和检查代码。" });
  await article.getByText("codex", { exact: true }).first().waitFor();
  await article.getByText(/让 codex 自己介绍一下/).first().waitFor();
  await page.screenshot({ path: "relay.png" });
  await input.fill("请联系离线成员");
  await input.press("Enter");
  await timeline.getByText("联系未成功。", { exact: true }).waitFor();
  await page.screenshot({ path: "unavailable.png" });
  await button("管理频道 日常").click();
  await selection.selectOption({ label: "codex" });
  await button("保存").click();
  await selection.waitFor({ state: "detached" });
  await input.fill("现在谁接话");
  await input.press("Enter");
  await timeline.getByText("接话人已变更。", { exact: true }).waitFor();
  await page.reload();
  await timeline.getByText("接话人已变更。", { exact: true }).waitFor();
  if (await answer.count() !== 1) throw new Error("刷新后原问题答复不唯一");
  await button("管理频道 日常").click();
  await selection.getByRole("option", { name: "codex" }).waitFor({ state: "attached" });
  if (await selection.inputValue() !== await selection.getByRole("option", { name: "codex" }).getAttribute("value")) {
    throw new Error("改选未持久化");
  }
  await page.screenshot({ path: "changed.png" });
  return "channel-relay-e2e passed";
}
