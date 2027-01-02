async page => {
  await page.setViewportSize({ width: 1360, height: 850 });
  const writes = [];
  const route = "/api/v1/providers/orbit/configuration";
  const button = name => page.getByRole("button", { name, exact: true });
  await page.route("**/api/v1/providers/discovered", request => request.fulfill({ json: [] }));
  page.on("request", request => {
    const path = new URL(request.url()).pathname;
    if (request.method() !== "GET" && path.startsWith("/api/v1/providers")) {
      writes.push({ path, method: request.method(), body: request.postDataJSON() });
    }
  });
  await button("工作区设置").click();
  await button("添加服务").click();
  await page.locator('[data-provider-key="agent:orbit"]').click();
  const unit = page.locator(".provider-connection");
  const pick = unit.getByRole("combobox", { name: "模型选择" });
  const save = button("检测并连接");
  const reset = button("恢复自动选择");
  await pick.waitFor();
  if (await button("指定运行程序").count()) throw Error("仅支持连接配置的驱动不应显示程序选择");
  const checkWarning = async () => {
    if (await unit.getByText(/本地 HTTP|明文传输|无法验证服务进程身份/).count()) throw Error("连接配置不应显示 HTTP 提醒");
  };
  const submit = async (action, expected, text) => {
    await checkWarning();
    const response = page.waitForResponse(item => new URL(item.url()).pathname === route && item.request().method() === "POST");
    const actual = expected.provider ? expected : { provider: "local", model: "basic/text" };
    const refreshed = page.waitForResponse(async item => {
      if (new URL(item.url()).pathname !== "/api/v1/providers" || item.request().method() !== "GET" || !item.ok()) return false;
      const providers = await item.json();
      const connection = providers.find(provider => provider.id === "orbit")?.connection;
      return connection?.resolved_model?.provider === actual.provider && connection.resolved_model.model === actual.model &&
        connection.selected_model?.provider === expected.provider && connection.selected_model?.model === expected.model;
    });
    await action.click();
    const receipt = await response;
    const model = await receipt.json();
    if (!receipt.ok() || model.provider !== (expected.provider || "") || model.model !== (expected.model || "")) {
      throw Error("连接回执与选择不符");
    }
    const notice = unit.getByRole("status").filter({ hasText: text });
    await notice.waitFor();
    if (!await notice.evaluate(card => {
      const box = card.parentElement.getBoundingClientRect();
      return box.top === 16 && innerWidth - box.right === 16 && !card.querySelector(".toast-track");
    })) throw Error("连接通知未固定在右上角，或仍显示进度条");
    await refreshed;
    const write = writes.at(-1);
    if (write.path !== route || write.method !== "POST" || JSON.stringify(write.body) !== JSON.stringify(expected)) {
      throw Error("提交目标或选择错误");
    }
  };
  const chosen = { provider: "fixture", model: "family/large/v2" };
  const manual = { provider: "manual", model: "group/item" };
  if (await pick.inputValue() || await reset.count() || writes.length) throw Error("默认值或提交次数错误");
  await submit(save, {}, "已请求重新检测 Orbit 默认模型");
  await pick.selectOption("fixture/family/large/v2");
  await unit.getByText("未保存", { exact: true }).waitFor();
  if (writes.length !== 1) throw Error("候选切换没有停在草稿");
  await page.screenshot({ path: "provider-selected.png" });
  await submit(save, chosen, "已保存 Orbit 模型选择");
  await reset.waitFor();
  await pick.selectOption("manual");
  await page.getByLabel("厂商", { exact: true }).fill("  " + manual.provider);
  await page.getByLabel("模型 ID", { exact: true }).fill(manual.model + "  ");
  await pick.selectOption("");
  await pick.selectOption("manual");
  await unit.getByText("未保存", { exact: true }).waitFor();
  await page.screenshot({ path: "provider-manual.png" });
  await submit(save, manual, "已保存 Orbit 模型选择");
  await submit(reset, {}, "已恢复 Orbit 自动选择");
  await reset.waitFor({ state: "detached" });
  await checkWarning();
  if (writes.length !== 4 || await pick.inputValue() || await unit.getByText("未保存", { exact: true }).count()) {
    throw Error("连接次数或恢复后的选择错误");
  }
  await page.screenshot({ path: "provider-automatic.png" });
  return "provider-connection-e2e passed";
}
