async page => {
  await page.setViewportSize({ width: 1440, height: 900 });
  const button = name => page.getByRole("button", { name, exact: true });
  const folder = await page.evaluate(async () => (await fetch("/__fixture/project")).text());
  const unexpected = [];
  page.on("request", request => {
    const path = new URL(request.url()).pathname;
    if (path.includes("/workspace-grants") || request.method() === "POST" && /\/(tasks|subareas|answer)$/.test(path)) {
      unexpected.push(path);
    }
  });
  await button("打开已有文件夹").click();
  await page.getByLabel("名称", { exact: true }).fill("工作区试验");
  await button("浏览本机目录").click();
  await page.getByLabel("绝对路径").fill(folder);
  await button("前往").click();
  await page.locator(".directory-picker-path").filter({ hasText: folder }).waitFor();
  await button("选择当前目录").click();
  await button("创建").click();
  await page.getByRole("heading", { name: "日常", exact: true }).waitFor();
  const more = page.getByLabel("更多", { exact: true });
  await more.click();
  if (await button("目录授权").count() || await button("策略").count()) throw new Error("频道仍有目录或策略表单");
  await page.screenshot({ path: "channel.png" });
  await more.click();
  const timeline = page.getByRole("region", { name: "消息时间线" });
  const input = page.getByRole("textbox", { name: "消息", exact: true });
  for (const [request, summary] of [
    ["请只读调查项目中的样本", "已核对项目样本"],
    ["请修改项目样本并测试", "已写入验证文件"],
  ]) {
    await input.fill(request);
    await input.press("Enter");
    await timeline.getByText(summary, { exact: true }).waitFor();
    if (await timeline.getByRole("group", { name: "权限申请" }).count()) throw new Error("仍出现目录审批");
  }
  await timeline.getByRole("button", { name: /1 个文件有变更.*运行期间观察到/ }).waitFor();
  await page.screenshot({ path: "direct-change.png" });
  await button("子区").click();
  const areas = page.getByRole("dialog", { name: "子区", exact: true });
  await areas.getByRole("button", { name: "创建", exact: true }).waitFor();
  if (await areas.getByText(/项目样本/).count()) throw new Error("主频道操作意外创建了子区");
  await areas.getByRole("button", { name: "关闭子区" }).click();
  await button("管理频道 日常").click();
  const settings = page.getByRole("dialog", { name: "频道设置" });
  await settings.getByLabel("默认接话人").getByRole("option", { name: "项目成员" }).waitFor({ state: "attached" });
  if (await page.getByText(/工作区访问|越级授权预览/).count() || unexpected.length) {
    throw new Error("出现多余的审批或派工请求");
  }
  await page.screenshot({ path: "collaboration-settings.png" });
  return "project-workspace-e2e passed";
}
