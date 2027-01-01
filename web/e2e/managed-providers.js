async page => {
  const button = name => page.getByRole("button", { name, exact: true });
  let directoryRequests = 0;
  page.on("request", request => {
    if (new URL(request.url()).pathname === "/api/v1/providers/directory") directoryRequests++;
  });
  await page.route("**/api/v1/providers/discovered", route => route.fulfill({ json: [
    { id: "codex", name: "Codex", description: "ChatGPT 编程助手", installed: true, path: "/bin/codex" },
    { id: "local-demo", name: "本机示例", installed: true, path: "/usr/bin/local-demo" },
  ] }));
  await page.setViewportSize({ width: 1380, height: 900 });
  await button("工作区设置").click();
  await button("添加服务").click();
  const section = page.getByRole("dialog", { name: "添加服务" });
  const find = section.getByRole("searchbox", { name: "搜索服务商" });
  await section.getByText("本机示例", { exact: true }).waitFor();
  if (await section.getByText(/\/usr\/bin|\/bin\/codex/).count()) throw Error("暴露本机路径");
  if (await section.getByRole("group", { name: "服务商分类" }).count()) throw Error("仍显示目录分类");
  await page.screenshot({ path: "providers-desktop.png" });
  await find.fill("ChatGPT");
  await section.getByText("Codex", { exact: true }).waitFor();
  if (await section.getByText("本机示例", { exact: true }).count()) throw Error("搜索未过滤其他服务商");
  await page.setViewportSize({ width: 390, height: 844 });
  await section.locator('[data-provider-key="agent:codex"]').click();
  await section.getByRole("heading", { name: "Codex" }).waitFor();
  if (await section.evaluate(el => el.scrollWidth > el.clientWidth + 1)) throw Error("服务商详情超出设置宽度");
  await page.screenshot({ path: "providers-mobile.png" });
  await button("返回服务商").click();
  if (await find.inputValue() !== "ChatGPT") throw Error("返回列表后搜索词丢失");
  if (directoryRequests) throw Error("仍在请求服务商目录");
  return "managed-providers-e2e passed";
}
