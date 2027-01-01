async page => {
  await page.setViewportSize({ width: 1360, height: 850 });
  const writes = [];
  const route = "/api/v1/providers/test/selection";
  const button = name => page.getByRole("button", { name, exact: true });
  await page.route("**/api/v1/providers/discovered", request => request.fulfill({ json: [] }));
  page.on("request", request => {
    if (request.method() !== "GET" && new URL(request.url()).pathname.startsWith("/api/v1/providers")) {
      writes.push({ path: new URL(request.url()).pathname, method: request.method(), body: request.postDataJSON() });
    }
  });
  await button("工作区设置").click();
  await button("添加服务").click();
  await page.locator('[data-provider-key="agent:test"]').click();
  const input = page.getByRole("textbox", { name: "运行程序路径" });
  const save = button("保存运行程序");
  const draft = page.locator(".provider-selector");
  const settled = async () => page.locator('.provider-selector[data-changed="false"]').waitFor();
  const submit = async expected => {
    const response = page.waitForResponse(item => new URL(item.url()).pathname === route && item.request().method() === "POST");
    await (expected.path ? save : button("恢复自动查找")).click();
    const receipt = await response;
    const result = await receipt.json();
    if (!receipt.ok() || result.path !== expected.path || result.version !== expected.version) throw Error("版本选择回执与提交不符");
    await settled();
  };
  await settled();
  await button("指定运行程序").click();
  if (await input.inputValue() || await save.isEnabled()) throw Error("默认路径未改动时允许误提交");
  await input.fill("/provider/b");
  await page.locator('.provider-selector[data-changed="true"]').waitFor();
  if (writes.length) throw Error("选择版本直接修改了运行器");
  await page.screenshot({ path: "provider-draft.png" });
  await submit({ path: "/provider/b", version: "2" });
  await draft.getByText(/已保存，下次执行生效。/).waitFor();
  const unchecked = draft.getByRole("status").filter({ hasText: "运行程序已保存，下次执行生效。检测尚未完成。" });
  await unchecked.waitFor();
  if (await page.getByText(/诊断详情|\/provider\/b|检测版本/).count()) throw Error("界面暴露程序路径或诊断详情");
  if (await page.getByText(/运行程序已保存/).count() !== 1) throw Error("保存回执重复");
  await page.screenshot({ path: "provider-unchecked.png" });
  await button("返回服务商").click();
  await page.locator('[data-provider-key="agent:test"]').click();
  await button("更改运行程序").click();
  if (await input.inputValue() || await save.isEnabled()) throw Error("指定路径泄露或可重复保存");
  await button("改用自动查找").click();
  if (writes.length !== 1) throw Error("未确认已清除指定路径");
  await submit({ path: "" });
  await draft.getByText(/已恢复默认查找方式，下次执行生效。/).waitFor();
  await unchecked.waitFor({ state: "detached" });
  if (writes.length !== 2 || writes.some(write => write.path !== route || write.method !== "POST") ||
    writes[0].body.version !== "2" || writes[0].body.path !== "/provider/b" || JSON.stringify(writes[1].body) !== '{"path":""}') {
    throw Error("保存指定版本和恢复默认的请求错误");
  }
  await page.screenshot({ path: "provider-restored.png" });
  return "provider-choice-e2e passed";
}
