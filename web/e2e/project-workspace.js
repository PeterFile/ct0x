async page => {
  await page.setViewportSize({ width: 1440, height: 900 });
  const button = name => page.getByRole("button", { name, exact: true });
  const folder = await page.evaluate(async () => (await fetch("/__fixture/project")).text());
  let manual = 0;
  page.on("request", request => {
    if (["POST", "PATCH"].includes(request.method()) && request.url().includes("/workspace-grants")) manual++;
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
  if (await button("目录授权").count()) throw new Error("频道仍有目录表单");
  await page.screenshot({ path: "channel.png" });
  await more.click();
  await button("任务").click();
  await button("新建任务").click();
  const goal = page.getByLabel("任务目标", { exact: true });
  await goal.waitFor();
  if (await page.getByLabel("验收条件").count()) throw new Error("任务仍要求验收条件");
  if (await page.getByLabel("请求工作区写入").count()) throw new Error("任务仍有写入勾选");
  if (await page.getByText("任务依赖", { exact: true }).count() || await page.getByLabel("上游任务").count()) throw new Error("新建任务仍要求选择上游");
  const title = "核对导出字段";
  await goal.fill(title);
  await page.screenshot({ path: "task.png" });
  const created = page.waitForResponse(response =>
    response.request().method() === "POST" && new URL(response.url()).pathname.endsWith("/tasks"));
  await button("创建任务").click();
  const response = await created;
  if (response.status() !== 201) throw new Error("只填目标未能创建任务");
  const task = await response.json();
  if (task.title !== title || "acceptance" in task || "requirement" in task || task.active_attempt_id) throw new Error("任务自动补写了要求或开始执行");
  await page.getByRole("region", { name: "任务详情" }).getByRole("heading", { name: title, exact: true }).waitFor();
  await button("关闭详情").click();
  const timeline = page.getByRole("region", { name: "消息时间线" });
  const permission = timeline.getByRole("group", { name: "权限申请" });
  const inbox = page.getByRole("dialog", { name: "收件箱" });
  const input = page.getByRole("textbox", { name: "消息", exact: true });
  await input.fill("请只读调查项目中的样本");
  await input.press("Enter");
  await permission.getByText("当前项目 · 只读调查", { exact: true }).waitFor();
  const pending = await page.evaluate(async () => {
    const result = await (await fetch("/api/v1/me/pending-decisions")).json();
    return result.items.find(item => item.kind === "authorization");
  });
  if (!pending) throw new Error("未找到待确认的只读权限");
  await permission.getByTitle(pending.project_id).filter({ hasText: "工作区试验 · " + pending.project_id.slice(0, 8) }).waitFor();
  await button("成员").click();
  const members = page.getByRole("complementary", { name: "频道详情" });
  await members.getByRole("button", { name: /^成员头像 项目成员/ }).click();
  const questions = page.getByRole("menu").getByRole("group", { name: "待答问题" });
  await questions.getByRole("menuitem", { name: pending.question.text }).click({ timeout: 6000 });
  const preview = page.getByRole("region", { name: "越级授权预览" });
  await preview.getByRole("heading", { name: pending.question.text }).waitFor();
  await preview.getByText("当前项目 · 只读调查", { exact: true }).waitFor();
  await page.screenshot({ path: "member-permission.png" });
  await members.getByRole("button", { name: "关闭详情" }).click();
  const answerPath = `/api/v1/me/decisions/${pending.id}/answer`;
  for (const [body, expected] of [
    [{ version: pending.version, text: "同意" }, 400],
    [{ version: pending.version + 1, option_index: 0 }, 412],
  ]) {
    const invalid = await page.request.post(new URL(answerPath, page.url()).href, {
      headers: { "Idempotency-Key": "reject-invalid-" + expected, "Origin": new URL(page.url()).origin },
      data: body,
    });
    if (invalid.status() !== expected) throw new Error("权限请求校验失败 " + invalid.status());
  }
  const dismiss = page.waitForResponse(result => result.request().method() === "POST" && result.url().endsWith(answerPath));
  await permission.getByRole("button", { name: "拒绝并继续讨论" }).click();
  const declined = await (await dismiss).json();
  if (!declined.answer_id || declined.question.options[declined.answer_option_index].effect !== "dismiss") {
    throw new Error("未保存拒绝答复");
  }
  await permission.waitFor({ state: "detached" });
  await button("收件箱").click();
  await inbox.getByRole("button", { name: "已答回执" }).click();
  await inbox.getByText("答复已保存 · 继续讨论", { exact: true }).waitFor();
  await button("关闭收件箱").click();
  for (const [request, action, summary, name] of [
    ["请只读调查项目中的样本", "只读调查", "已核对项目样本", "read"],
    ["请修改项目样本并测试", "修改并测试", "已写入验证文件", "write"],
  ]) {
    await input.fill(request);
    await input.press("Enter");
    await permission.getByText("当前项目 · " + action, { exact: true }).waitFor();
    await permission.getByText("仅本任务，可随时撤销", { exact: true }).waitFor();
    await permission.getByText(/项目成员 · 分析/).waitFor();
    await page.screenshot({ path: name + "-decision.png" });
    if (name === "read") {
      await button("收件箱").click();
      await inbox.getByRole("button", { name: "待我处理" }).click();
      await inbox.getByRole("radio", { name: new RegExp(action + "当前项目") }).check();
      await inbox.getByRole("button", { name: "提交答复" }).click();
      await permission.waitFor({ state: "detached" });
      await button("关闭收件箱").click();
    } else {
      await page.setViewportSize({ width: 390, height: 844 });
      await permission.getByText("继续讨论，不授权开工", { exact: true }).waitFor();
      await page.screenshot({ path: "permission-mobile.png" });
      await permission.getByRole("button", { name: "允许修改并测试", exact: true }).click();
      await permission.waitFor({ state: "detached" });
      await page.setViewportSize({ width: 1440, height: 900 });
    }
    await page.getByRole("region", { name: "消息时间线" }).getByText(summary, { exact: true }).waitFor();
  }
  if (manual !== 0) throw new Error("手工添加了项目目录");
  await more.click();
  await button("策略").click();
  const saved = page.waitForResponse(response => response.url().endsWith("/policy") && response.request().method() === "PUT");
  await button("保存频道策略").click();
  const policyResponse = await saved;
  if (!policyResponse.ok() || "auto_verifier_member_id" in policyResponse.request().postDataJSON() || "auto_verifier_member_id" in await policyResponse.json()) {
    throw new Error("频道策略保存失败或仍包含自动验证设置");
  }
  await page.getByText(/已保存策略版本/).waitFor();
  await page.getByText("工作区访问", { exact: true }).click();
  const access = page.getByRole("button", { name: /读写.*仅限已确认的任务/ });
  await access.click();
  await button("确认撤销访问").click();
  await page.getByText("工作区访问已撤销。", { exact: true }).waitFor();
  await access.waitFor({ state: "detached" });
  await button("预设模板").click();
  const openTools = async () => {
    await button("编辑模板").click();
    await page.getByText("工具权限", { exact: true }).click();
  };
  const attachment = page.getByRole("checkbox", { name: "读取聊天附件" });
  const read = page.getByRole("checkbox", { name: "读取工作区文件" });
  const write = page.getByRole("checkbox", { name: "写入工作区文件" });
  await openTools();
  await read.check();
  await button("保存模板").click();
  await button("编辑模板").waitFor();
  await page.reload();
  await button("预设模板").click();
  await openTools();
  if (!await read.isChecked() || await write.isChecked() || await attachment.isChecked()) throw new Error("工作区文件读写和附件权限未独立保存");
  await read.evaluate(node => node.scrollIntoView({ block: "center" }));
  await page.screenshot({ path: "file-permissions.png" });
  return "project-workspace-e2e passed";
}
