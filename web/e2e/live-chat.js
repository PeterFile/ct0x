async page => {
  await page.setViewportSize({ width: 1440, height: 900 });
  await page.getByRole("button", { name: "测试", exact: true }).click();
  await page.getByRole("button", { name: "群", exact: true }).click();
  const input = page.getByRole("textbox", { name: "消息", exact: true });
  await input.fill("请回复一条导出进度样本");
  await input.press("Enter");

  const running = page.getByRole("region", { name: "当前运行" });
  await running.getByText("先核对导出路径").waitFor();
  await running.getByText("工具进度").click();
  await running.getByText("bash", { exact: true }).waitFor();
  await running.getByText("go test", { exact: true }).waitFor();
  if (await running.getByText("fixture-tool-key").count()) throw new Error("native tool ID was rendered");
  await page.screenshot({ path: "live-desktop.png" });

  await page.setViewportSize({ width: 390, height: 844 });
  if (await page.evaluate(() => document.documentElement.scrollWidth > window.innerWidth)) throw new Error("mobile chat overflows");
  await page.screenshot({ path: "live-mobile.png" });
  await input.fill("稍后补充的草稿");
  await page.getByRole("button", { name: "Agent 运行日志" }).click();
  await page.getByRole("heading", { name: "Agent 运行日志" }).waitFor();
  await page.screenshot({ path: "journal-mobile.png" });
  await page.getByRole("button", { name: "聊天", exact: true }).click();
  if (await input.inputValue() !== "稍后补充的草稿") throw new Error("navigation lost the draft");

  const advanced = await page.evaluate(() => fetch("/__fixture/advance", { method: "POST" }).then(response => response.ok));
  if (!advanced) throw new Error("the fixture did not resume");
  const timeline = page.getByRole("region", { name: "消息时间线" });
  await timeline.getByText("go test", { exact: true }).waitFor();
  if (await timeline.getByText("go test", { exact: true }).count() !== 1) throw new Error("final reply appeared more than once");
  await page.context().grantPermissions(["clipboard-read", "clipboard-write"]);
  await timeline.getByRole("button", { name: "复制代码", exact: true }).press("Enter");
  await timeline.getByRole("button", { name: "已复制", exact: true }).waitFor();
  if (await page.evaluate(() => navigator.clipboard.readText()) !== "go test ./...\n") {
    throw new Error("copied code did not match the message");
  }
  await timeline.getByRole("button", { name: /导出说明\.txt/ }).click();
  await page.getByRole("dialog").getByText("空导出应保留表头。").waitFor();
  await page.keyboard.press("Escape");

  const channelTools = page.getByRole("navigation", { name: "频道工具" });
  const more = channelTools.getByText("更多", { exact: true });
  await more.click();
  await channelTools.getByRole("button", { name: "成果", exact: true }).click();
  const library = page.getByRole("region", { name: "成果" });
  await library.getByRole("button", { name: "导出截图.png", exact: true }).click();
  if (await library.getByText("版本正文（Base64）").count()) throw new Error("the image was shown as Base64");
  await library.getByRole("button", { name: "预览或下载" }).click();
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

  await library.getByText("本频道的成果读取授权", { exact: true }).click();
  const grantedRead = page.waitForResponse(response => new URL(response.url()).searchParams.has("read_grant_id"));
  await library.getByRole("button", { name: "查看授权成果", exact: true }).click();
  const grantedResponse = await grantedRead;
  const grantedURL = new URL(grantedResponse.url());
  if (!grantedResponse.ok() || !grantedURL.searchParams.get("thread_id")) throw new Error("artifact grant request was not topic scoped");
  const grantedPreview = page.getByRole("dialog", { name: "已授权成果" });
  await grantedPreview.getByText("跨频道固定版本内容", { exact: true }).waitFor();
  if (await grantedPreview.getByText("不应出现在预览中的新版本").count()) throw new Error("grant revealed a newer version");
  await page.screenshot({ path: "artifact-grant-preview.png" });
  await page.keyboard.press("Escape");
  await library.getByRole("button", { name: "撤回读取授权", exact: true }).click();
  await library.getByText("已撤回", { exact: true }).waitFor();
  if (await library.getByRole("button", { name: "查看授权成果", exact: true }).count()) throw new Error("revoked grant still expands");
  const revoked = await page.request.get(grantedURL.toString());
  if (revoked.ok() || (await revoked.text()).includes("跨频道固定版本内容")) throw new Error("revoked grant still exposes content");

  await page.getByRole("button", { name: "聊天", exact: true }).click();
  if (!(await channelTools.getByRole("button", { name: "策略", exact: true }).isVisible())) await more.click();
  await channelTools.getByRole("button", { name: "策略", exact: true }).click();
  const topic = page.getByLabel("策略适用话题");
  await topic.selectOption({ label: "频道主话题" });
  const preview = page.getByRole("region", { name: "策略预览", exact: true });
  await preview.getByLabel("预览操作").selectOption("workspace_write");
  await preview.getByLabel("预览成员").selectOption({ label: "导出开发" });
  const policyCheck = page.waitForResponse(response => new URL(response.url()).pathname.endsWith("/policy/preview"));
  await preview.getByRole("button", { name: "检查当前策略", exact: true }).click();
  const policyResponse = await policyCheck;
  const verdict = await policyResponse.json();
  if (!policyResponse.ok() || verdict.eligible || !verdict.reason) throw new Error("current policy did not justify denying an ungranted write");
  if (new URL(policyResponse.url()).searchParams.get("thread_id") !== await topic.inputValue()) throw new Error("policy preview checked another topic");
  if (!policyResponse.request().headers()["idempotency-key"]) throw new Error("policy preview omitted the request key");
  await preview.getByText(verdict.reason, { exact: true }).waitFor();
  await page.screenshot({ path: "policy-preview.png" });
  await topic.selectOption("");
  if (await preview.getByText(verdict.reason, { exact: true }).count()) throw new Error("old topic preview stayed visible");

  await page.getByRole("button", { name: "聊天", exact: true }).click();

  await input.fill("请回复，本轮模拟故障");
  await input.press("Enter");
  await page.getByText("运行失败", { exact: true }).waitFor();
  await running.getByText("合成验证工具失败", { exact: true }).waitFor();
  await page.screenshot({ path: "failure-mobile.png" });

  await input.fill("请回复，本轮模拟故障，隐藏技术诊断");
  await input.press("Enter");
  await running.getByText("提供方报告执行失败，请查看运行日志。", { exact: true }).waitFor();
  if (await running.getByText("synthetic-secret", { exact: false }).count()) throw new Error("private diagnostic was rendered");

  const disabled = await page.evaluate(() => fetch("/__fixture/route-unavailable", { method: "POST" }).then(response => response.ok));
  if (!disabled) throw new Error("the fixture did not disable routing");
  await input.fill("离线保存原消息");
  await input.press("Enter");
  await timeline.getByText("离线保存原消息", { exact: true }).waitFor();
  await timeline.getByLabel("消息路由状态").waitFor();
  await page.screenshot({ path: "routing-offline.png" });

  await page.getByRole("button", { name: "提及成员" }).click();
  await page.getByRole("button", { name: "导出开发 · 协作", exact: true }).click();
  await page.getByLabel("直接发给所选成员").check();
  await input.fill("离线直接投递");
  await input.press("Enter");
  await timeline.getByText("已收到明确发给我的消息", { exact: true }).waitFor();

  await page.getByRole("button", { name: "项目", exact: true }).click();
  await page.getByRole("button", { name: "新建项目", exact: true }).click();
  await page.getByLabel("名称", { exact: true }).fill("浏览器新项目");
  await page.getByRole("button", { name: "创建", exact: true }).click();
  await page.getByRole("heading", { name: "日常", exact: true }).waitFor();
  await input.waitFor();
  await page.setViewportSize({ width: 1440, height: 900 });
  await input.fill("归档后仍可查看的消息");
  await page.getByText("仅公开", { exact: true }).click();
  await input.press("Enter");
  await timeline.getByText("归档后仍可查看的消息").waitFor();
  const tree = page.getByRole("navigation", { name: "项目与频道" });
  await tree.getByRole("button", { name: "管理频道 日常", exact: true }).click();
  await page.getByLabel("名称", { exact: true }).fill("归档验证频道");
  await page.getByLabel("简介", { exact: true }).fill("保留全部聊天记录");
  await page.getByRole("button", { name: "保存", exact: true }).click();
  await page.getByRole("heading", { name: "归档验证频道", exact: true }).waitFor();
  await tree.getByRole("button", { name: "管理频道 归档验证频道", exact: true }).click();
  await page.getByRole("button", { name: "归档", exact: true }).click();
  await tree.getByText("已归档频道", { exact: true }).waitFor();
  await page.getByText("已归档，历史只读。恢复后可继续协作。", { exact: true }).waitFor();
  if (await input.count()) throw new Error("archived channel still shows the composer");
  await timeline.getByText("归档后仍可查看的消息").waitFor();
  await page.screenshot({ path: "archived-channel.png" });
  await tree.getByRole("button", { name: "管理频道 归档验证频道", exact: true }).click();
  await page.getByRole("button", { name: "恢复", exact: true }).click();
  await input.waitFor();
  await tree.getByRole("button", { name: "管理项目 浏览器新项目", exact: true }).click();
  await page.getByLabel("名称", { exact: true }).fill("归档验证项目");
  await page.getByRole("button", { name: "保存", exact: true }).click();
  await tree.getByRole("button", { name: "管理项目 归档验证项目", exact: true }).click();
  await page.getByRole("button", { name: "归档", exact: true }).click();
  await tree.getByText("已归档项目", { exact: true }).waitFor();
  await page.getByText("已归档，历史只读。恢复后可继续协作。", { exact: true }).waitFor();
  await tree.getByRole("button", { name: "管理项目 归档验证项目", exact: true }).click();
  await page.getByRole("button", { name: "恢复", exact: true }).click();
  await input.waitFor();

  await tree.getByRole("button", { name: "管理频道 归档验证频道", exact: true }).click();
  await page.getByRole("button", { name: "永久删除", exact: true }).click();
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
  await page.getByRole("button", { name: "永久删除", exact: true }).click();
  await page.getByRole("textbox", { name: "输入名称 归档验证项目 确认" }).fill("归档验证项目");
  await purge.click();
  await page.getByText("归档验证项目已永久删除。", { exact: true }).waitFor();
  await tree.getByRole("button", { name: "归档验证项目", exact: true }).waitFor({ state: "detached" });
  await tree.getByRole("button", { name: "测试", exact: true }).waitFor();
  await tree.getByRole("button", { name: "测试", exact: true }).click();
  await tree.getByRole("button", { name: "群", exact: true }).click();
  await input.waitFor();
  const terminal = channelTools.getByRole("button", { name: "终端", exact: true });
  if (await terminal.isVisible()) throw new Error("secondary tool was visible in the header");
  for (const width of [1440, 390]) {
    await page.setViewportSize({ width, height: 844 });
    await more.press("Enter");
    await terminal.waitFor();
    const toolsBox = await channelTools.getByRole("region", { name: "频道运维" }).boundingBox();
    if (!toolsBox || toolsBox.x < 0 || toolsBox.x + toolsBox.width > width) throw new Error("channel tools overflow the viewport");
    await page.screenshot({ path: `channel-tools-${width}.png` });
    await terminal.press("Escape");
    await terminal.waitFor({ state: "hidden" });
    if (!(await more.evaluate(element => document.activeElement === element))) throw new Error("closing channel tools lost keyboard focus");
  }
  await more.click();
  await channelTools.getByRole("button", { name: "任务", exact: true }).click();
  await page.getByRole("region", { name: "任务", exact: true }).waitFor();
  await page.getByRole("button", { name: "关闭详情", exact: true }).click();
  await input.waitFor();
  if (await terminal.isVisible()) throw new Error("channel tools stayed open after navigation");

  await page.getByRole("button", { name: "Agent 运行日志" }).click();
  const runs = page.getByRole("region", { name: "运行列表" });
  await runs.getByRole("button", { name: /^已完成/ }).first().click();
  const runDetails = page.getByRole("region", { name: "运行详情" });
  const technical = runDetails.getByText("查看技术标识", { exact: true }).first();
  const runId = runDetails.getByText("运行 ID", { exact: true });
  await technical.waitFor();
  if (await runId.isVisible()) throw new Error("run ID was visible before expanding technical details");
  await technical.press("Enter");
  await runId.waitFor();
  await page.screenshot({ path: "run-technical-evidence.png" });
  return "live-chat-e2e passed";
}
