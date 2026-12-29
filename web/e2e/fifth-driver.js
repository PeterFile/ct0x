async page => {
  const button = (name, root = page) => root.getByRole("button", { name, exact: true });
  const settings = page.locator("#workspace-page");
  const detail = settings.getByRole("region", { name: "服务商详情" });
  const model = detail.getByRole("combobox", { name: "模型选择" });
  const login = 'SEABIRD_HOME="$PWD" seabird login';

  async function openDriver() {
    const catalog = page.waitForResponse(response => new URL(response.url()).pathname === "/api/v1/providers" &&
      response.request().method() === "GET" && response.ok());
    await button("工作区设置").click();
    const providers = await (await catalog).json();
    const driver = providers[0];
    if (providers.length !== 1 || driver.id !== "seabird" || driver.display_name !== "海燕" || driver.transport !== "acp") {
      throw Error("验收服务应只注册海燕驱动");
    }
    const required = ["accounts", "quota", "subscription_models", "resume", "compact", "mcp_tool_route", "connection_config"];
    if (!required.every(name => driver.capabilities?.[name] === true) || driver.capabilities.binary_selection !== false ||
        driver.native_skill_dir !== ".seabird/skills" || !driver.protected_home_env_vars?.includes("SEABIRD_HOME")) {
      throw Error("海燕未按注册声明返回能力和目录信息");
    }
    const spec = driver.account_spec;
    if (spec?.home_env_var !== "SEABIRD_HOME" || spec.credential_file !== "ticket" || spec.login_command_template !== login) {
      throw Error("海燕账号配置未完整返回");
    }
    await settings.getByRole("button", { name: /^海燕( |$)/ }).click();
    await model.waitFor();
    const heading = detail.getByRole("heading", { name: "海燕", exact: true });
    await heading.locator("svg").waitFor();
    if (await heading.locator("img").count()) throw Error("未登记品牌的驱动应使用默认图标");
    if (await button("保存版本", detail).count() || await detail.getByRole("combobox", { name: "版本与路径" }).count()) {
      throw Error("未声明程序选择能力却显示了安装选择");
    }
  }

  await page.setViewportSize({ width: 1440, height: 900 });
  await openDriver();
  async function verifyResolvedModel(expected) {
    const diagnostics = detail.getByText("诊断详情", { exact: true });
    await diagnostics.click();
    const model = detail.locator(".provider-inspection dt").filter({ hasText: "当前模型" }).locator("+ dd");
    if (await model.innerText() !== expected) throw Error("海燕模型解析与回执不符");
    await diagnostics.click();
  }
  await verifyResolvedModel("lab/fast");
  await model.selectOption("lab/reason");
  await button("检测并连接", detail).click();
  await detail.getByRole("status").filter({ hasText: "已保存 海燕 模型选择" }).waitFor();
  await button("返回工作区").click();
  await page.reload();
  await openDriver();
  await verifyResolvedModel("lab/reason");
  if (await model.inputValue() !== "lab/reason") throw Error("重新加载后未保留海燕模型选择");
  await page.screenshot({ path: "fifth-driver-connection.png" });

  await button("账号与额度").click();
  const group = settings.getByRole("region", { name: "海燕", exact: true });
  const account = group.getByRole("article", { name: "验收账号" });
  await account.getByText("默认", { exact: true }).waitFor();
  await button("重新登录", account).waitFor();
  await account.getByText("剩余 68%", { exact: true }).waitFor();
  const meter = account.getByRole("meter", { name: "5 小时剩余额度" });
  if (await meter.getAttribute("aria-valuetext") !== "已用 32%，剩余 68%") throw Error("验收账号的五小时额度不符");
  await button("重新登录", account).click();
  const command = await account.locator("code").textContent();
  if (!command.includes(login)) throw Error("验收账号未使用海燕登录命令");

  await button("添加 海燕 账号", group).click();
  await group.getByLabel("账号别名").fill("浏览器新增");
  await button("添加账号", group).click();
  const added = group.getByRole("article", { name: "浏览器新增" });
  await added.getByText(/未检测到凭据/).waitFor();
  await button("复制命令", added).waitFor();
  const next = await added.locator("code").textContent();
  if (!next.includes(login) || next === command) throw Error("新账号没有独立的海燕登录命令");
  await added.scrollIntoViewIfNeeded();
  await page.screenshot({ path: "fifth-driver-desktop.png" });
  await page.setViewportSize({ width: 390, height: 844 });
  await added.scrollIntoViewIfNeeded();
  if (await settings.evaluate(el => el.scrollWidth > el.clientWidth + 1)) throw Error("海燕账号设置横向溢出");
  await page.screenshot({ path: "fifth-driver-mobile.png" });
  return "fifth-driver-e2e passed";
}
