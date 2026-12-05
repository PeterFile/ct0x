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
  await running.getByText("运行命令").waitFor();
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

  await input.fill("请回复，本轮模拟故障");
  await input.press("Enter");
  await page.getByText("运行失败", { exact: true }).waitFor();
  await page.screenshot({ path: "failure-mobile.png" });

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
  return "live-chat-e2e passed";
}
