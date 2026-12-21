**本项目全部由 AI 生成。**

# 签名与发布

## 发布前检查

1. 在 `release/version.json` 同时更新 `version` 和 `build`，同步维护 `release/notes.md`。版本格式为 `1.0.1` 或 `1.1.0-beta.1`。每次发布的 build 必须比之前的正式版和测试版都大，Sparkle 按此值比较。
2. 确认 `release/public-key.txt` 与已安装客户端信任的公钥一致。不要在普通升级中替换它。若丢失签名私钥，旧客户端无法直接验证新公钥签发的版本，需要另行分发受信任的安装包。
3. 在 macOS 上运行 Go 测试、构建并检查应用。工作流会启动一个隔离配置的实例，检查菜单栏、WebKit 和 Sparkle 是否正常初始化。

## 自动发布

在仓库的 Settings → Secrets and variables → Actions 中配置 `SPARKLE_PRIVATE_KEY`。值为 **32 字节 Ed25519 seed 的标准 Base64 编码**。将原始密钥另存在可信的安全存储中。请勿将私钥、截图或含有私钥的文件上传到 Git、工作流产物或问题跟踪系统。

限制发布标签的创建权限。只在审核过的提交上推送对应标签，例如 `v1.0.1`。工作流先测试并打包，再在独立步骤中载入私钥并生成和自检签名。未配置密钥时，工作流跳过发布。签名不匹配时，工作流失败。

正式版使用 `releases/latest/download/appcast.xml`。测试版以预发布方式提供，并更新 `preview` 预发布中的签名清单。接收测试版的客户端在两个渠道间选择 build 较大者。若使用不可变的 GitHub Releases，请先确认允许维护可替换的 preview 资产。

## 持有私钥的本地发布

在对应标签的干净工作区运行 `python3 scripts/build.py`，或取回同一提交经 macOS CI 构建的两份文件并校验其 SHA-256。将签名 seed 设为仅所有者可读，始终保存在仓库外。

```sh
tag="v$(python3 -c 'import json; print(json.load(open("release/version.json"))["version"])')"
go build -o downloads/sign-feed ./cmd/appcast
SPARKLE_PRIVATE_KEY="$(cat "$SIGNING_SEED_FILE")" downloads/sign-feed "$tag"
(cd downloads && shasum -a 256 -c SHA256SUMS)
```

签名器会核对标签和公钥，对 DMG 及 Sparkle 2.11 更新清单分别签名，再验证结果。仅发布 `QuotaPort-arm64.pkg`、`QuotaPort-arm64.dmg`、`appcast.xml` 和 `SHA256SUMS`，保持文件名不变。PKG 用于手动安装，DMG 用于应用内更新。两者均未使用 Apple Developer ID 签名。

发布后检查真实下载链接，并在「关于与更新」中验证检查结果。发布标签和自动更新均不能替代 Apple 公证。

### 由 Actions 上传离线签名的文件

使用 main 分支的 Check QuotaPort 工作流产物完成离线签名后，可先创建空白草稿，将发布目标指定为该次构建的完整提交 SHA。把签好的 `appcast.xml` 和 `SHA256SUMS` 放入 `.github/offline/`，把构建编号写到同目录的 `run-id`。提交至 main 会触发 Stage offline-signed release，核对工作流、提交、哈希和签名，再将四个文件附加到草稿。检查无误后手动发布。整个流程不需要将签名私钥发到 GitHub。
