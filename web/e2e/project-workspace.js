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
  await page.getByRole("button", { name: /^(从文件夹创建|打开已有文件夹)$/ }).click();
  const project = page.getByRole("dialog", { name: "从文件夹新建项目" });
  const name = project.getByRole("textbox", { name: "项目名称", exact: true });
  await name.fill("工作区试验");
  await name.evaluate(el => el.setSelectionRange(1, 3));
  const picker = page.getByRole("dialog", { name: "选择本机目录" });
  const browse = button("浏览本机目录");
  for (let i = 0; i < 3; i++) {
    await browse.press("Enter");
    await picker.waitFor();
    if (await page.locator("dialog:modal").count() !== 1) throw Error("目录选择叠加了模态窗口");
    await page.keyboard.press("Escape");
    await picker.waitFor({ state: "hidden" });
    if (!await name.evaluate(el => el.selectionStart === 1 && el.selectionEnd === 3)) throw Error("取消选择丢失项目名称选区");
    if (!await project.isVisible() || await name.inputValue() !== "工作区试验" ||
        !await browse.evaluate(el => el === document.activeElement)) throw Error("取消选择丢失项目草稿或没有返回浏览按钮");
  }
  await button("浏览本机目录").click();
  await page.getByLabel("绝对路径").fill(folder);
  await button("前往").click();
  await picker.getByText(folder, { exact: true }).waitFor({ state: "attached" });
  await button("选择当前目录").click();
  if (await project.getByRole("textbox", { name: "本机目录路径（必选）" }).inputValue() !== folder) throw Error("所选路径没有准确回填");
  await button("创建").click();
  await page.getByRole("heading", { name: "日常", exact: true }).waitFor();
  if (await button("目录授权").count() || await button("策略").count()) throw new Error("频道仍有目录或策略表单");
  await page.screenshot({ path: "channel.png" });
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
  const recipient = settings.getByRole("combobox", { name: "默认接话人" });
  await recipient.waitFor();
  await recipient.locator("option:checked").filter({ hasText: /^频道管理员$/ }).waitFor({ state: "attached" });
  if (!await recipient.evaluate(select => select.value && !select.disabled && !select.selectedOptions[0].disabled &&
      !Array.from(select.options).some(option => option.textContent === "项目成员"))) throw Error("频道管理员不可用或预设模板被误当成成员");
  if (await page.getByText(/工作区访问|越级授权预览/).count() || unexpected.length) {
    throw new Error("出现多余的审批或派工请求");
  }
  await page.screenshot({ path: "collaboration-settings.png" });
  return "project-workspace-e2e passed";
}
