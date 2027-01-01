async (page, checkAvatarFrames) => {
  await page.setViewportSize({ width: 1440, height: 900 });
  await page.getByRole("button", { name: "项目", exact: true }).click();
  await page.getByRole("button", { name: "群", exact: true }).click();
  const input = page.getByRole("textbox", { name: "消息", exact: true });
  const tree = page.getByRole("navigation", { name: "项目与频道" });
  async function fixture(action) {
    const status = await page.evaluate(async action => (await fetch("/__fixture/" + action, { method: "POST" })).status, action);
    if (status !== 204) throw new Error(`夹具操作 ${action} 返回 ${status}`);
  }
  async function manageChannel(name) {
    const settings = tree.getByRole("button", { name: "管理频道 " + name, exact: true });
    await settings.locator("..").hover();
    await settings.click();
  }
  async function defaultMember(label) {
    await manageChannel("群");
    const selection = page.getByLabel("默认接话人");
    await selection.getByRole("option", { name: "导出开发", exact: true }).waitFor({ state: "attached" });
    await selection.selectOption({ label });
    await page.getByRole("button", { name: "保存频道", exact: true }).click();
    await selection.waitFor({ state: "detached" });
  }
  await defaultMember("导出开发");
  if (await page.getByLabel("仅公开", { exact: true }).count()) throw new Error("旧发送模式仍存在");
  const timeline = page.getByRole("region", { name: "消息时间线" });
  await input.fill("请回复一条导出进度样本");
  await input.press("Enter");

  const running = page.getByRole("region", { name: "当前运行" });
  await running.getByText("先核对导出路径").waitFor();
  await timeline.getByText("请回复一条导出进度样本", { exact: true }).waitFor();
  if (await timeline.getByText(/消息处理中|已交给|等待启动|本轮运行结束/).count()) throw new Error("安排过程占据消息行");
  const progress = page.getByRole("region", { name: "回复进度" });
  const developer = progress.getByRole("group", { name: "导出开发", exact: true });
  await developer.getByRole("button", { name: "停止运行" }).waitFor();
  const avatarButton = { name: "成员头像 导出开发 协作", exact: true };
  const liveAvatar = running.getByRole("button", avatarButton);
  const progressAvatar = developer.getByRole("button", avatarButton);
  async function checkVisiblePair(mood) {
    await progressAvatar.locator(`.avatar-art[data-mood="${mood}"]`).waitFor();
    await liveAvatar.locator(".avatar-art:not([data-mood])").waitFor();
    const hint = await progressAvatar.getAttribute("aria-description");
    if (!hint || hint !== await liveAvatar.getAttribute("aria-description") ||
      await progressAvatar.locator(".avatar-art").getAttribute("data-shape") !== await liveAvatar.locator(".avatar-art").getAttribute("data-shape")) {
      throw new Error("同一轮正文和进度头像的身份或动作说明不同");
    }
    await checkAvatarFrames(page, progressAvatar, { mood });
    await checkAvatarFrames(page, liveAvatar, { name: "body-" + mood });
  }
  await checkVisiblePair("responding");
  await page.screenshot({ path: "chat-first-text.png" });
  await fixture("start-tool");
  const current = developer.getByRole("button", { name: /实时步骤.*运行测试.*go test.*进行中/ });
  await current.waitFor();
  await checkVisiblePair("working");
  if (await timeline.getByText("go test", { exact: true }).count() || await page.getByText("fixture-tool-key").count()) {
    throw new Error("执行中的工具占用了消息行或公开了内部标识");
  }
  await page.screenshot({ path: "live-desktop.png" });

  await input.fill("@");
  await page.getByRole("button", { name: "导出复核 协作", exact: true }).click();
  await input.fill("请并行复核");
  await input.press("Enter");
  await timeline.getByText("正在比对两份样本", { exact: true }).waitFor();
  const secondQuestion = timeline.getByRole("article").filter({ hasText: "请并行复核" });
  await secondQuestion.getByText("你", { exact: true }).waitFor();
  if ((await secondQuestion.getAttribute("data-grouped")) !== "false") throw new Error("发言人切换后误合并用户消息");
  const reviewer = progress.getByRole("group", { name: "导出复核", exact: true });
  await page.screenshot({ path: "chat-two-members.png" });
  await reviewer.getByRole("button", { name: "停止运行" }).click();
  await timeline.getByText("已停止，未完成的回复未发送", { exact: true }).waitFor();
  if (!await developer.getByRole("button", { name: "停止运行" }).isEnabled()) throw new Error("停止影响了另一位成员");
  await page.screenshot({ path: "chat-target-stopped.png" });

  const queuedText = "请接着确认旧版 CSV 的列名";
  const queued = timeline.getByRole("article").filter({ hasText: queuedText });
  await input.fill(queuedText);
  await input.press("Enter");
  await queued.getByText("导出开发 排队中", { exact: true }).waitFor();
  if (await timeline.getByText(/消息处理中|已交给|等待启动|本轮运行结束/).count()) throw new Error("安排过程占据消息行");
  const queuedOrder = await timeline.innerText();
  if (!/请回复一条导出进度样本[\s\S]*先核对导出路径[\s\S]*请接着确认旧版 CSV 的列名/.test(queuedOrder) || !await current.isVisible()) {
    throw new Error("后发的排队消息打乱了正文顺序或中断了工具活动");
  }
  await page.screenshot({ path: "chat-queued.png" });

  await page.evaluate(() => {
    window.addEventListener("resize", () => {
      window.firstResize = [window.innerWidth, document.documentElement.scrollWidth];
    }, { once: true });
  });
  await page.setViewportSize({ width: 390, height: 844 });
  await page.waitForFunction(() => window.firstResize);
  const [viewport, documentWidth] = await page.evaluate(() => window.firstResize);
  if (documentWidth > viewport) throw new Error(`切到 ${viewport} 像素时页面宽度为 ${documentWidth} 像素`);
  await page.getByRole("button", { name: "展开侧栏", exact: true }).waitFor();
  if (await page.evaluate(() => document.documentElement.scrollWidth > window.innerWidth)) throw new Error("窄屏聊天页面溢出");
  await page.screenshot({ path: "live-mobile.png" });
  await input.fill("稍后补充的草稿");
  await page.getByRole("button", { name: "展开侧栏", exact: true }).click();
  await page.getByRole("button", { name: "工作区设置" }).click();
  await page.locator(".settings-switch").click();
  await page.getByRole("navigation", { name: "工作区导航" }).locator('[data-route="general"]').click();
  await page.getByRole("heading", { name: "界面语言" }).waitFor();
  await page.screenshot({ path: "settings-draft-mobile.png" });
  await page.getByRole("button", { name: "返回工作区", exact: true }).click();
  await page.getByRole("button", { name: "折叠侧栏", exact: true }).click();
  if (await input.inputValue() !== "稍后补充的草稿") throw new Error("navigation lost the draft");

  await fixture("disconnect-events");
  const offline = page.getByText("连接中断，正在重连", { exact: true });
  await offline.waitFor();
  await queued.getByText("导出开发 排队中", { exact: true }).waitFor();
  await page.screenshot({ path: "chat-sse-offline.png" });
  await fixture("advance");
  const reconnected = page.waitForResponse(response => {
    const url = new URL(response.url());
    return url.pathname === "/api/v1/events" && url.searchParams.get("after") && response.status() === 200;
  });
  await fixture("reconnect-events");
  await reconnected;
  await offline.waitFor({ state: "hidden" });
  await queued.getByLabel("消息路由状态").waitFor({ state: "detached" });
  const queuedReply = timeline.getByText("旧版 CSV 的列名已经确认", { exact: true });
  await queuedReply.waitFor();
  if (await queued.count() !== 1 || await queuedReply.count() !== 1) throw new Error("重连后排队消息或回复重复");
  await timeline.getByText("go test", { exact: true }).waitFor();
  if (await timeline.getByText("go test", { exact: true }).count() !== 1) throw new Error("final reply appeared more than once");
  if (await timeline.getByText("先核对导出路径").count()) throw new Error("正式回复未替换临时文字");
  const history = timeline.locator("[data-message]").filter({ hasText: "导出说明.txt" })
    .getByRole("button", avatarButton);
  await checkAvatarFrames(page, history, { name: "published" });
  await page.screenshot({ path: "chat-sse-reconnected.png" });
  if (await timeline.getByText(/消息处理中|已交给|本轮运行结束/).count()) throw new Error("重连后出现冗余状态行");
  await page.context().grantPermissions(["clipboard-read", "clipboard-write"]);
  await timeline.getByRole("button", { name: "复制代码", exact: true }).press("Enter");
  await timeline.getByRole("button", { name: "已复制", exact: true }).waitFor();
  if (await page.evaluate(() => navigator.clipboard.readText()) !== "go test ./...\n") {
    throw new Error("copied code did not match the message");
  }
  await timeline.getByRole("button", { name: /导出说明\.txt/ }).click();
  await page.getByRole("dialog").getByText("空导出应保留表头。").waitFor();
  await page.keyboard.press("Escape");

  await timeline.getByRole("button", { name: "导出截图.png", exact: true }).click();
  const imagePreview = page.getByRole("dialog", { name: "导出截图.png" });
  const image = imagePreview.getByRole("img", { name: "导出截图.png" });
  await image.waitFor();
  if (await image.evaluate(async element => { await element.decode(); return element.naturalWidth; }) !== 3) {
    throw new Error("the file preview did not recover the PNG");
  }
  const downloadEvent = page.waitForEvent("download");
  await imagePreview.getByRole("link", { name: "下载附件" }).click();
  if ((await downloadEvent).suggestedFilename() !== "导出截图.png") throw new Error("wrong downloaded filename");
  await page.keyboard.press("Escape");

  await input.fill("请检查失败后的答复");
  await input.press("Enter");
  const answer = "检查命令未成功，请查看日志后再试。";
  await timeline.getByText(answer, { exact: true }).waitFor();
  await developer.getByText("1 项失败", { exact: true }).waitFor();
  await page.setViewportSize({ width: 1440, height: 900 });
  const latest = page.getByRole("button", { name: "回到最新消息", exact: true });
  if (await latest.isVisible()) await latest.click();
  await latest.waitFor({ state: "hidden" });
  await timeline.getByRole("button", { name: "导出截图.png", exact: true }).click();
  await imagePreview.waitFor();
  await fixture("finish-failure");
  const published = timeline.locator("[data-message]").filter({ hasText: answer });
  await published.waitFor();
  await page.locator(".inbox-trigger .inbox-unread").waitFor();
  await page.screenshot({ path: "chat-preview-unread.png" });
  const read = page.waitForResponse("**/me/inbox/read", { timeout: 5000 });
  await page.keyboard.press("Escape");
  await imagePreview.waitFor({ state: "hidden" });
  if (await latest.isVisible()) await latest.click();
  await latest.waitFor({ state: "hidden" });
  const receipt = await read;
  if (!receipt.ok() || receipt.request().postDataJSON().channels[0].through_message_id !== await published.getAttribute("data-message")) {
    throw new Error("收到的已读回执没有对应到正式回复");
  }
  await page.locator(".inbox-trigger .inbox-unread").waitFor({ state: "hidden" });
  const group = tree.getByRole("button", { name: "群", exact: true });
  if ((await group.getAttribute("aria-description"))?.includes("未读")) throw new Error("侧栏仍有未读");
  const failedReply = published.getByRole("button", { name: /查看追踪.*1 个步骤.*1 个失败/ });
  await failedReply.click();
  const trace = page.getByRole("dialog", { name: "追踪" });
  await trace.getByRole("listitem").filter({ hasText: /go test/ }).filter({ hasText: "失败" }).waitFor();
  await page.keyboard.press("Escape");
  await trace.waitFor({ state: "detached" });
  if (await timeline.getByText(answer, { exact: true }).count() !== 1 || await timeline.getByText("1 个失败", { exact: true }).count() !== 1) {
    throw new Error("工具失败与回复未归入同一消息");
  }
  await page.screenshot({ path: "chat-failure-reply.png" });
  await page.reload();
  await failedReply.waitFor();
  if (await timeline.getByText(answer, { exact: true }).count() !== 1) throw new Error("刷新后答复重复");
  await checkAvatarFrames(page, history, { name: "history" });
  if (await latest.isVisible()) await latest.click();
  await latest.waitFor({ state: "hidden" });
  await page.screenshot({ path: "chat-recovered.png" });
  await page.setViewportSize({ width: 1440, height: 490 });
  await page.waitForFunction(() => {
    const list = document.querySelector('[aria-label="消息时间线"]');
    return list.scrollTop > 0 && list.scrollHeight - list.clientHeight - list.scrollTop <= 1;
  });
  const original = timeline.getByText("请回复一条导出进度样本", { exact: true });
  await original.evaluate(node => node.scrollIntoView({ block: "start" }));
  await latest.waitFor();
  const offset = await original.evaluate(node => node.getBoundingClientRect().top);
  await input.fill("切换频道时保留的草稿");
  await page.getByRole("button", { name: "项目", exact: true }).click();
  await tree.getByRole("button", { name: "在「测试」中新建频道", exact: true }).click();
  await page.getByRole("textbox", { name: "频道名称", exact: true }).fill("复核进度");
  await page.getByRole("button", { name: "创建", exact: true }).click();
  await page.getByRole("heading", { name: "复核进度", exact: true }).waitFor();
  if (await input.inputValue()) throw new Error("草稿跨频道显示");
  await tree.getByRole("button", { name: "群", exact: true }).click();
  await original.waitFor();
  await latest.waitFor();
  if (Math.abs(await original.evaluate(node => node.getBoundingClientRect().top) - offset) > 1 ||
    await input.inputValue() !== "切换频道时保留的草稿") throw new Error("切回后阅读位置或草稿丢失");
  await page.screenshot({ path: "chat-anchor.png" });
  await latest.click();
  await latest.waitFor({ state: "hidden" });
  await input.fill("");
  await page.setViewportSize({ width: 390, height: 844 });

  const channelTools = page.getByRole("navigation", { name: "频道工具" });
  async function showTasks() {
    await channelTools.getByRole("button", { name: "频道侧栏", exact: true }).click();
    await page.getByRole("region", { name: "任务", exact: true }).waitFor();
  }
  await page.setViewportSize({ width: 1440, height: 900 });
  const csvRequest = "请开始修复导出列顺序，必须兼容旧版 CSV";
  const csvSummary = /修复导出列顺序.*本轮已完成。.*旧版 CSV 列顺序已经修复/;
  await input.fill(csvRequest);
  await input.press("Enter");
  await timeline.getByText(csvSummary, { exact: true }).waitFor();
  await progress.waitFor({ state: "detached" });
  if (await timeline.getByText(/独立验证|等待验收|本轮运行结束/).count()) throw new Error("完成后出现了额外的流程消息");
  const taskList = page.getByRole("region", { name: "任务列表", exact: true });
  const completed = taskList.getByRole("button", { name: /修复导出列顺序.*已完成/, exact: true });
  await showTasks();
  await completed.click();
  const taskDetail = page.getByRole("region", { name: "任务详情", exact: true });
  const source = page.getByRole("menuitem", { name: "定位任务原话", exact: true });
  async function locateTaskOrigin(keyboard = false) {
    await page.getByRole("button", { name: "返回任务列表", exact: true }).click();
    if (keyboard) {
      await completed.press("Shift+F10");
      await source.press("Enter");
    } else {
      await completed.click({ button: "right" });
      await source.click();
    }
    await taskList.waitFor({ state: "hidden" });
  }
  if (await source.count()) throw Error("任务原话入口未收起");
  const draft = "回到原话后继续编辑";
  await input.fill(draft);
  await taskDetail.locator(".task-byline").filter({ hasText: "已完成" }).waitFor();
  const events = taskDetail.getByRole("region", { name: "任务活动" });
  const delivery = events.getByRole("listitem").filter({ has: page.getByText("最终产出", { exact: true }) });
  await delivery.getByText("最终产出", { exact: true }).waitFor();
  await delivery.getByText("旧版 CSV 列顺序已经修复", { exact: true }).waitFor();
  await events.getByText("任务已完成", { exact: true }).waitFor();
  await page.screenshot({ path: "task-delivery.png" });
  if (await taskDetail.getByText(/提交与验收|人工验收|修复来源|停止任务并撤销授权/).count()) {
    throw new Error("已完成任务仍有提交、验收、返修或取消入口");
  }
  if (await taskDetail.getByRole("button", { name: /启动任务执行|重试执行/ }).count()) throw new Error("已完成的任务可重启");
  await taskDetail.getByRole("button", { name: "更多任务操作" }).click();
  const taskMenu = page.getByRole("menu", { name: "任务操作", exact: true });
  const worktrees = page.getByRole("dialog", { name: "任务工作树", exact: true });
  await taskMenu.waitFor();
  if (await taskMenu.getByRole("menuitem", { name: /停止任务|启动任务执行|重试执行|独立验证/ }).count()) throw new Error("已完成的任务仍可停止、重启或验证");
  await taskMenu.getByRole("menuitem", { name: "工作树", exact: true }).click();
  await worktrees.getByText("本任务暂无工作树。", { exact: true }).waitFor();
  if (await worktrees.getByRole("button", { name: /启动任务执行|重试执行/ }).count()) throw new Error("已完成的任务可从工作树重启");
  await page.screenshot({ path: "task-completed.png" });
  await worktrees.getByRole("button", { name: "关闭任务工作树", exact: true }).click();
  await worktrees.waitFor({ state: "hidden" });
  await taskDetail.getByRole("button", { name: /^查看参与成员/ }).click();
  await page.getByRole("button", { name: "负责人 导出开发 已交付", exact: true }).waitFor();
  if (await page.getByText(/独立验证/).count()) throw new Error("任务仍显示独立验证入口");
  await page.screenshot({ path: "task-handover.png" });
  await page.getByRole("button", { name: "关闭参与成员列表", exact: true }).click();
  await locateTaskOrigin();
  await taskDetail.waitFor({ state: "hidden" });
  await timeline.locator('[data-located="true"]').getByText(csvRequest, { exact: true }).waitFor();
  if (await input.inputValue() !== draft) throw new Error("查看开工原话后草稿丢失");
  await page.screenshot({ path: "task-origin.png" });
  await input.fill("");

  await page.getByRole("button", { name: "收件箱", exact: true }).click();
  const inbox = page.getByRole("dialog", { name: "收件箱", exact: true });
  await inbox.getByRole("tab", { name: "待我处理" }).click();
  await inbox.getByText("暂无待决事项", { exact: true }).waitFor();
  await inbox.getByRole("tab", { name: "已答回执" }).click();
  if (await inbox.getByText(/验收|拒收|接纳提交/).count()) throw new Error("任务完成后产生了额外的回执");
  await page.screenshot({ path: "task-inbox.png" });
  await inbox.getByRole("button", { name: "关闭收件箱", exact: true }).click();
  await page.reload();
  await timeline.getByText(csvSummary, { exact: true }).waitFor();
  if (await timeline.getByRole("button", { name: "查看关联任务", exact: true }).count() !== 1 ||
    await timeline.getByText(/独立验证|等待验收/).count()) throw new Error("刷新后任务入口或完成状态错误");
  await page.screenshot({ path: "task-reloaded.png" });
  await page.setViewportSize({ width: 390, height: 844 });

  await input.fill("手机查看任务的草稿");
  await showTasks();
  await input.waitFor({ state: "hidden" });
  await completed.click();
  if (await source.count()) throw Error("任务原话入口未收起");
  await page.screenshot({ path: "task-detail-mobile.png" });
  await locateTaskOrigin(true);
  await taskDetail.waitFor({ state: "hidden" });
  const located = timeline.locator('[data-located="true"]').getByText(csvRequest, { exact: true });
  await located.waitFor();
  await input.waitFor();
  const [textBox, inputBox] = await Promise.all([located.boundingBox(), input.boundingBox()]);
  if (!textBox || !inputBox || textBox.y < 0 || textBox.y + textBox.height > inputBox.y ||
    await input.inputValue() !== "手机查看任务的草稿") throw new Error("手机未返回任务原话或草稿丢失");
  await page.screenshot({ path: "task-origin-mobile.png" });
  await input.fill("请回复，本轮模拟故障");
  await input.press("Enter");
  await timeline.getByText("执行失败", { exact: true }).waitFor();
  await timeline.getByText("合成验证工具失败", { exact: true }).waitFor();
  await page.screenshot({ path: "failure-mobile.png" });

  await input.fill("请回复，本轮模拟故障，隐藏技术诊断");
  await input.press("Enter");
  const hidden = timeline.getByRole("article").filter({ hasText: "请先检查已有结果和文件，再决定是否重试。" });
  await hidden.getByText("执行失败", { exact: true }).waitFor();
  await hidden.getByText("请先检查已有结果和文件，再决定是否重试。", { exact: true }).waitFor();
  if (await hidden.count() !== 1 || (await hidden.innerText()).includes("提供方报告执行失败")) throw new Error("重复提示了执行失败");
  if (await timeline.getByText("synthetic-secret", { exact: false }).count()) throw new Error("private diagnostic was rendered");

  await page.setViewportSize({ width: 1440, height: 900 });
  await page.getByRole("button", { name: "项目", exact: true }).click();
  await tree.getByRole("button", { name: "历史频道", exact: true }).click();
  await page.getByRole("heading", { name: "历史频道", exact: true }).waitFor();
  await fixture("route-unavailable");
  await input.fill("离线保存原消息");
  await input.press("Enter");
  await timeline.getByText("离线保存原消息", { exact: true }).waitFor();
  await timeline.getByLabel("消息路由状态").last().waitFor();
  await timeline.getByRole("button", { name: "重新安排", exact: true }).waitFor();
  await page.screenshot({ path: "routing-offline.png" });

  await input.fill("@");
  await page.getByRole("button", { name: "导出开发 协作", exact: true }).click();
  await input.fill("离线直接投递");
  await input.press("Enter");
  await timeline.getByText("已收到明确发给我的消息", { exact: true }).waitFor();

  await page.setViewportSize({ width: 390, height: 844 });
  await page.getByRole("button", { name: "展开侧栏", exact: true }).click();
  await page.getByRole("button", { name: "新建项目", exact: true }).click();
  await page.getByRole("textbox", { name: "项目名称", exact: true }).fill("浏览器新项目");
  await page.getByRole("button", { name: "创建", exact: true }).click();
  await page.getByRole("heading", { name: "日常", exact: true }).waitFor();
  await input.waitFor();
  await page.setViewportSize({ width: 1440, height: 900 });
  await input.fill("归档后仍可查看的消息");
  await input.press("Enter");
  await timeline.getByText("归档后仍可查看的消息").waitFor();
  await timeline.locator(".member-notice").filter({ hasText: "频道管理员" }).waitFor();
  await timeline.getByRole("article").filter({ hasText: "频道管理员" }).filter({ hasText: "go test" }).waitFor();
  await page.screenshot({ path: "admin-reply.png" });
  await manageChannel("日常");
  await page.getByRole("textbox", { name: "名称", exact: true }).fill("归档验证频道");
  await page.getByRole("textbox", { name: "简介", exact: true }).fill("保留全部聊天记录");
  await page.getByRole("button", { name: "保存频道", exact: true }).click();
  await page.getByRole("heading", { name: "归档验证频道", exact: true }).waitFor();
  await manageChannel("归档验证频道");
  await page.getByRole("button", { name: "归档", exact: true }).click();
  await tree.getByText("已归档频道", { exact: true }).waitFor();
  await page.locator(".im-chat-header").getByText("已归档", { exact: true }).waitFor();
  await page.getByText("此频道只读，恢复归档后可继续协作。", { exact: true }).waitFor();
  if (await input.count()) throw new Error("archived channel still shows the composer");
  await timeline.getByText("归档后仍可查看的消息").waitFor();
  await page.screenshot({ path: "archived-channel.png" });
  await manageChannel("归档验证频道");
  await page.getByRole("button", { name: "恢复", exact: true }).click();
  await input.waitFor();
  await tree.getByRole("button", { name: "管理项目 浏览器新项目", exact: true }).click();
  await page.getByRole("textbox", { name: "名称", exact: true }).fill("归档验证项目");
  await page.getByRole("button", { name: "保存项目", exact: true }).click();
  await tree.getByRole("button", { name: "管理项目 归档验证项目", exact: true }).click();
  await page.getByRole("button", { name: "归档", exact: true }).click();
  await tree.getByText("已归档项目", { exact: true }).waitFor();
  await page.locator(".im-chat-header").getByText("已归档", { exact: true }).waitFor();
  await page.getByText("此频道只读，恢复归档后可继续协作。", { exact: true }).waitFor();
  await tree.getByRole("button", { name: "管理项目 归档验证项目", exact: true }).click();
  await page.getByRole("button", { name: "恢复", exact: true }).click();
  await input.waitFor();

  await manageChannel("归档验证频道");
  await page.getByRole("button", { name: "永久删除频道", exact: true }).click();
  const confirm = page.getByRole("textbox", { name: "输入名称 归档验证频道 确认" });
  const purge = page.getByRole("button", { name: "确认永久删除", exact: true });
  await confirm.fill("归档验证频道 ");
  if (await purge.isEnabled()) throw new Error("a different confirmation matched");
  await page.screenshot({ path: "delete-channel-confirmation.png" });
  await confirm.fill("归档验证频道");
  await purge.click();
  await page.getByText("归档验证频道已永久删除。", { exact: true }).waitFor();
  await tree.getByRole("button", { name: "归档验证频道", exact: true }).waitFor({ state: "detached" });
  await tree.getByRole("button", { name: "管理项目 归档验证项目", exact: true }).click();
  await page.getByRole("button", { name: "永久删除项目", exact: true }).click();
  await page.getByRole("textbox", { name: "输入名称 归档验证项目 确认" }).fill("归档验证项目");
  await purge.click();
  await page.getByText("归档验证项目已永久删除。", { exact: true }).waitFor();
  await tree.getByRole("button", { name: "归档验证项目", exact: true }).waitFor({ state: "detached" });
  const remainingProject = tree.getByRole("button", { name: "测试", exact: true });
  if (await remainingProject.getAttribute("aria-expanded") === "false") await remainingProject.click();
  await tree.getByRole("button", { name: "群", exact: true }).click();
  await input.waitFor();
  const terminal = channelTools.getByRole("button", { name: "终端", exact: true });
  if (await terminal.isVisible()) throw new Error("secondary tool was visible in the header");
  for (const width of [1440, 390]) {
    await page.setViewportSize({ width, height: 844 });
    if (await channelTools.getByLabel("更多", { exact: true }).count()) throw Error("仍展示更多菜单");
    const toolsBox = await channelTools.boundingBox();
    if (!toolsBox || toolsBox.x < 0 || toolsBox.x + toolsBox.width > width) throw Error("频道工具超出视口");
    await channelTools.getByRole("button", { name: "频道侧栏", exact: true }).click();
    await page.getByRole("button", { name: "更多频道操作", exact: true }).click();
    await page.getByRole("menuitem", { name: "项目变更", exact: true }).hover();
    await page.keyboard.press("Escape");
    await page.screenshot({ path: `channel-tools-${width}.png` });
    await page.getByRole("button", { name: width === 390 ? "返回聊天" : "关闭详情", exact: true }).click();
  }
  for (const [width, height] of [[1440, 490], [390, 844]]) {
    await page.setViewportSize({ width, height });
    const documentHeight = await page.evaluate(() => document.documentElement.scrollHeight);
    if (documentHeight > height) throw new Error(`输入框布局使 ${width}×${height} 的页面增高到 ${documentHeight}`);
  }
  await showTasks();
  await page.getByRole("button", { name: "返回聊天", exact: true }).click();
  await input.waitFor();
  if (await terminal.isVisible()) throw new Error("channel tools stayed open after navigation");

  await page.getByRole("button", { name: /^频道成员/ }).click();
  await page.getByRole("dialog", { name: "频道成员", exact: true }).getByRole("button", { name: /^成员头像 导出开发/ }).click();
  await page.getByRole("menu", { name: /^导出开发/ }).getByRole("menuitem", { name: "更多操作" }).click();
  await page.getByRole("menuitem", { name: "成员工作记录" }).click();
  const records = page.getByRole("group", { name: "历史记录" });
  const finished = records.getByRole("button", { name: / 已完成$/ }).and(records.locator('[aria-haspopup="dialog"]')).first();
  const detailResponse = page.waitForResponse(response => /\/me\/agent-runs\/[^/]+$/.test(new URL(response.url()).pathname) && response.ok());
  await finished.click();
  const record = await (await detailResponse).json();
  const result = page.getByRole("dialog", { name: "工作结果", exact: true });
  await result.getByText("已完成", { exact: true }).waitFor();
  await result.getByRole("button", { name: "查看交付文件" }).waitFor();
  if (record.state !== "succeeded" || !record.id || (await result.innerText()).includes(record.id) ||
      await result.getByText(/查看技术标识|运行 ID|进程诊断|查看追踪|核验进程/).count()) throw new Error("工作结果不符或泄露了内部信息");
  await page.screenshot({ path: "work-result-mobile.png", animations: "disabled" });
  await page.keyboard.press("Escape");
  await result.waitFor({ state: "detached" });
  if (!await finished.evaluate(node => node === document.activeElement)) throw new Error("关闭工作结果后没有回到原记录");
  return "live-chat-e2e passed";
}
