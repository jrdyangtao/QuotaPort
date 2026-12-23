**本项目全部由 AI 生成。**

<p align="center"><img src="docs/QuotaPort.png" width="112" alt="QuotaPort 灯塔图标"></p>

# QuotaPort

在 Mac 菜单栏查看多个 Sub2API 和 CLIProxyAPI（CPA）站点的 ChatGPT 额度、重置卡，以及本机 Codex 和 Claude Code 的 Token 用量。

**[下载最新版安装包 · Apple Silicon](https://github.com/jrdyangtao/QuotaPort/releases/latest/download/QuotaPort-arm64.pkg)**　·　[版本记录](https://github.com/jrdyangtao/QuotaPort/releases)　·　[问题反馈](https://github.com/jrdyangtao/QuotaPort/issues)

适用于 macOS 13 或更高版本，限 Apple Silicon。首次安装只需下载上面的 PKG 文件。此版本采用临时签名，未通过 Apple 公证。若系统拦截，请先核对来源和 [SHA256SUMS](https://github.com/jrdyangtao/QuotaPort/releases/latest/download/SHA256SUMS)。确认可信后，可在「系统设置 → 隐私与安全性」允许本次打开。

## 安装和更新

打开安装包后按系统提示完成安装，在「应用程序」启动 QuotaPort。后续更新可在「设置 → 关于与更新」中完成，或在菜单栏点击「有更新」。

## 菜单栏快捷面板

<p><img src="docs/sites-attention.png" width="354" alt="浅色额度面板与到期提醒">　<img src="docs/menu-tokens.png" width="354" alt="深色 Token 面板与正在运行的会话"></p>

面板跟随 macOS 浅色与深色外观。点击「全部站点」可按平台或站点筛选。账号下方可查看重置卡、到期提醒等信息，5h 和 7D 两列的时间分别表示对应窗口何时重置。将鼠标移到时间上可查看完整日期。

切到「Token 用量」可查看本机用量。会话进行中优先显示当前活动和最近两条会话，空闲时显示项目或 Bot 排行。按 ⌘O 可打开对应的主窗口页面。文中截图均使用模拟数据。

## 启用或停用 Sub2API 账号

1. 在菜单栏展开站点并点击账号，或在主界面点击账号行右侧的启用开关。
2. 核对站点和账号。未预先授权时，点击「授权本次并停用」或「授权本次并启用」。这项授权仅适用于本次操作，调度开关保持原状。
3. 等待应用回读远程状态。若返回 403，请给本站的受限管理密钥添加 `accounts.status` 权限并核对账号范围。可在「操作记录」查看结果。

## 查看关注原因

将鼠标移到站点旁的橙色警告上，查看涉及的账号和提醒原因。点击「需关注」可筛选相关账号，展开账号即可查看全部原因和具体时间。一个账号有多种原因时只计一次。状态圆点显示账号可用性，绿色账号也可能有即将续期、订阅到期等提醒。

## 主窗口

宽窗口使用左侧导航，可直接切换站点。窗口缩窄后，导航移至顶部，可在站点下拉菜单切换。

![多站点的分组额度和账号明细，均为示例数据](docs/controls-dashboard.png)

| 功能 | 如何使用 |
| --- | --- |
| 菜单栏 | 点击 Q 图标打开快捷面板。圆环表示所选范围内有效账号的 5 小时平均剩余比例，文字可切换为合计或本机用量 |
| 账号额度 | 按站点展开账号，查看 5h、7d、窗口重置时间、续期备注、重置卡和有效期。多个满额账号的合计可以超过 100% |
| 统计范围 | 选择全部、仅启用或仅调度中。共用同一数据库的镜像站点可以手动关联去重 |
| 提醒 | 提示受 5h 限制可能用不完的周额度，以及有效期不足 7 天的重置卡。周额度提醒取决于消耗比例和重置时间，属于估算 |
| Token 用量 | 查看小时、周、月和历史统计、项目明细、运行中的会话及 Orca 名称。鼠标悬停图表查看数值。价格按内置费率估算 |
| [模型检测](docs/model-monitor.md) | 默认只读 Codex 日志，查看多 Home 会话参数变化与 Orca 名称。手动确认才向指定 Chat Completions 或 Responses 端点发送合成测试。可选 23 个标签的内置行为库（含 gpt-6.3-astra）或个人基线，独立记录用量 |
| 远程管理 | 可在账号详情单次授权 Sub2API 启停，也可按站点授权启停、调度或手动使用重置卡。操作前检查目标账号及站点，结果不明确时先刷新核实 |

<p><img src="docs/controls-menu.png" width="300" alt="菜单栏账号操作">　<img src="docs/updates.png" width="405" alt="关于与更新"></p>

### 添加站点

点击齿轮 →「站点管理」→「添加站点」，输入可信的 HTTPS 地址和管理密钥。先点「测试连接」，再点「保存并同步」。

- **Sub2API** 建议使用限定为 OpenAI OAuth 账号的受限管理密钥，授予 `accounts.read`、`accounts.identity.read` 和 `openai.quota.read`。启停与调度还需 `accounts.status`，手动用卡另需 `openai.quota.reset`。账号状态和调度开关相互独立。
- **CLIProxyAPI** 使用管理端的 Management Key。应用支持 v8 和 v0 管理接口。远程启停针对可核验的文件凭据，具体能力取决于服务端版本。管理密钥本身权限较高，请限制管理接口的网络访问范围。
- **重置卡** 仅在服务端支持且本人授权时手动使用。卡片可能不可退回。若站点已配置自动用卡，先核对规则，避免重复消耗。

### 数据与隐私

全新安装的应用数据保存在 `~/Library/Application Support/QuotaPort`。勾选「在本机记住密钥」后，站点管理密钥在本机加密保存，解密材料也保存在同一用户的应用目录中。日常启动无需访问钥匙串。请保护 Mac 登录账号和备份，勿共享该目录。

用量统计读取本机日志与 SQLite 元数据，Orca 名称在本机匹配。更新只访问 GitHub 及其发布文件存储，更新请求不携带站点密钥、账号清单和聊天记录。反馈问题前请移除截图中的账号、站点地址和项目名。

## 关于与更新

默认启动时检查，此后每 6 小时检查一次正式版。发现新版本时，应用在后台下载并校验镜像，快捷面板会出现「有更新」。点击可查看更新说明并确认安装。可在设置中改为每小时、每 12 小时、每天或关闭定时检查，也可以选择「明天提醒」「跳过此版本」、接收测试版或退出时自动安装。

更新使用 [Sparkle 2](https://sparkle-project.org/)。客户端会验证更新清单和 DMG 的 Ed25519 签名，安装前等待远程写操作完成。更新源暂不可用时仍可监测额度。若要手动恢复，请退出应用并安装最新的 PKG。

## 构建

需要 Apple Silicon Mac、Xcode Command Line Tools、Go 1.25 和 Python 3。在仓库根目录执行

```sh
go vet ./...
go test -count=1 ./...
python3 scripts/build.py
```

构建脚本会下载固定版本的 Sparkle 并核对 SHA-256，输出文件位于 `downloads/`。浏览器回归测试使用 Python Playwright 和 Chromium，例如 `python3 scripts/appearance_test.py` 和 `python3 scripts/updates_test.py`。首次运行前请安装相应依赖。

发布者请参阅[签名与发布步骤](release/README.md)。第三方许可证见 [purego](PUREGO-LICENSE)、[compress](COMPRESS-LICENSE)、[模型检测声明](MODEL-MONITOR-NOTICES) 和应用资源中的 SPARKLE-LICENSE。

