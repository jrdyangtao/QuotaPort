# CPA 公网逐账号检测：配套限时组件（实验性，仅独立实例）

**安装新版 Mac 客户端不会自动改造 CPA 服务端。** 未安装并核验 `qp-cpa-guard/1` 的原版 CPA、仅内网站点、Home/集群、多上游回退或不能确保独占写入的站点，不能使用本路径。仍可用本机 Chanshui。下文是管理员部署参考，不是在线验收记录。

## 为什么不用配置 Key

以下说明基于 [CLIProxyAPI v8.1.36 的固定源码](https://github.com/router-for-me/CLIProxyAPI/tree/49290bdec9e0eb8fb5b0f7c37300e1de2c404daa)，其他版本需重新核对：

- `internal/api/server_management.go:88–92` 注册 v0 `/management/api-keys` 的 GET/PUT/PATCH/DELETE 及用量；v8 `server_management_v8.go` 注册 `/v8/management/config/*path` 的配置读写删除，另有 `/credentials/status` 和 `/observability/requests/in-flight`。能改配置不等于每个数据面 Key 有独立到期、原子条件增删或即时撤权。缓存缺少完整的配置列表处理器及访问提供者实现；不能据此保证 PATCH 追加、按值删、重载时效、并发条件写、独立 TTL 或计费上限。**不探测或写入原 Key 列表，不把“Mac 稍后删除”当成硬到期。**
- `internal/api/handlers/management/api_key_usage.go` 是按上游 provider、`base_url|api_key` 聚合的计数，不是下游租约逐请求账单，且可能暴露真实 Key；不调用。`in_flight.go` 明确 Home 计数不可靠。`auth_files_fields.go` 的普通状态 PATCH 支持 `name/auth_index/disabled`，未提供外部可传的版本 CAS。`auth_files.go` 提供状态、时间、成功和失败；`internal/logging/cpa_trace.go` 的追踪格式为 `14位日期时间-auth_index-request_id`。
- `cmd/qp-cpa-guard` 是独立的 Go 服务，不是 CPA 插件或只供测试的接口。它在 CPA 同机用既有的专用推理 Key 访问回环数据面，只给官方服务一次性审核窗口内的随机 Bearer。原 CPA 不接受这个 Bearer，组件不增加、替换或删除 CPA 的任何 API Key。组件持有敏感管理及推理权限，主机、TLS 终止层与服务管理员必须可信。

## 部署边界和步骤（不要直接在业务实例试）

1. 在隔离测试实例上先备份配置和授权文件。独立 CPA v8 仅监听受保护的回环地址（例 `127.0.0.1:8317`），同机只有受信进程；全部启用记录均须为可编辑、状态正常、同一精确模型的 Codex OAuth 文件，索引、时间、工作区和计数可读。不得隐藏其他渠道、别名重映射、跨节点、自动回退、外部业务请求、自动改配置/刷新器或管理员并发写。**将组件设为维护期间唯一状态写入口**，阻断直接管理写入及普通推理，停掉其他写入程序；仅靠界面勾选不能消除 CPA 原生无 CAS 的读写竞争。不能满足则不要启用。禁用 CPA 自动注入生图等托管工具、模型/预算改写及额外重试；确认上游遵守输出上限。公网地址不得含秘密。不得将管理面无鉴权地暴露到公网。
2. 从本仓库根目录用 Go 1.25+ 构建；服务端只依赖标准库和本仓库 `internal` 包。以下为 Linux amd64 示例，arm64 改 `GOARCH`。审查代码并校验拷贝前后的哈希。

   ```sh
   GOPROXY=off GOSUMDB=off CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -trimpath -buildvcs=false -o qp-cpa-guard ./cmd/qp-cpa-guard
   go test -race ./internal/cpaguard
   ```

3. 以独立非特权账号运行**单进程、单副本**，不要做多副本负载均衡、热切换双活或自动切向原 CPA。用受控编辑器在其私有目录创建 `0600` 配置，例如 `/etc/qp-cpa-guard/config.json`。下列占位符必须换成本站高熵、不同的管理 Key 与专用推理 Key（推荐各 32 随机字节以上；分别至少 16/12 字符）。不要把真实内容放在命令行、聊天、仓库、环境变量、日志或截图。管理 Key 与 Mac 该站已配置值一致。`Site` 必须逐字匹配 Mac 的规范化 HTTPS 根地址（含前缀，不带末尾 `/` 或 `/v1`）；两个地址必须为同机回环 IP 和不同端口。系统时钟同步。

   ```json
   {"Listen":"127.0.0.1:18317","Upstream":"127.0.0.1:8317","Site":"https://audit.example.org/cpa","Admin":"<替换>","Inference":"<替换>"}
   ```

   运行 `qp-cpa-guard /etc/qp-cpa-guard/config.json`。不要启用请求体、认证头或上游响应日志。服务不存盘，重启即废止全部租约。限制本机访问，关闭 core dump；不要将本机端口转成通用外网代理。

4. 在同一受信域名、有效公信 TLS 证书下按下表**精确**反代（示例前缀 `/cpa`）。只剥离站点前缀，保留 `/qp-audit`。不用重定向，不缓存、不重试、不改写请求体、Authorization 或状态。管理读与组件控制仅准可信 Mac 固定出口/VPN 来源；只有两个推理路径需能被官方服务通过公网访问。所有其他路径在维护入口默认拒绝，另配速率、并发及 2 MiB 请求体限制。域名所有 A/AAAA 必须是公网；本机校验不能证明外部 DNS、证书或防火墙一定可用。

   | 外部路径 | 访问范围 | 回环目标 |
   |---|---|---|
   | `POST /cpa/qp-audit/control` | 仅 Mac，附带签名 | `127.0.0.1:18317/qp-audit/control` |
   | `POST /cpa/qp-audit/v1/responses` | 公网，临时 Bearer | `127.0.0.1:18317/qp-audit/v1/responses` |
   | `POST /cpa/qp-audit/v1/chat/completions` | 公网，临时 Bearer | `127.0.0.1:18317/qp-audit/v1/chat/completions` |
   | `GET /cpa/v8/management/credentials`、`…/credentials/models`、`…/observability/requests/in-flight` | 仅 Mac，原管理鉴权，保留查询参数 | `127.0.0.1:8317/v8/management/…` |

   例如 Nginx TLS 虚拟主机中的一条数据面规则；Chat 同样按表逐条映射，控制与管理须额外限制来源。关闭包含密钥的调试、WAF 采样和请求日志。**切勿转发整个 `/qp-audit/` 到 CPA，或将 `/control` 公开给第三方。**

   ```nginx
   location = /cpa/qp-audit/v1/responses {
       limit_except POST { deny all; }
       client_max_body_size 2m;
       proxy_cache off;
       proxy_next_upstream off;
       proxy_read_timeout 115s;
       proxy_set_header Authorization $http_authorization;
       proxy_pass http://127.0.0.1:18317/qp-audit/v1/responses;
   }
   ```

5. 从允许的客户端先验证未经授权请求返回 403、非允许路由无法访问，确认原始 Key 不能通过检测端点。**不发推理的 Mac 检查**：模型检测 → 逐账号检测 → 站点与精确模型 → 核验公网组件。仅在读取范围、组件签名、版本与公网条件通过后开放选项；不提交任务。只有另行批准真实费用、停流和外发后，才选官方公网、一个账号、确认协议与上限，单独勾选公网传输并提交。官方路径固定 `https://chanshui.dev`；会获得站点检测根、模型、临时授权、合成题和响应，可能保存报告 30 天，不能撤回内容或保证远程取消。部署后仍应先在隔离实例做验收。

## 安全语义、验证与恢复

- 官方 v1 接口接受 `base_url` 前缀，网关补 `/v1`。仅支持显式 Responses（`openai`）或 Chat（`chat`），自定义指纹、注入、函数工具和分词，默认指纹。完整预设还可能发无上限、故意违规的协议探测、联网或媒体请求，不放宽策略。回包缓冲上限 12 MiB，不用于评估首 Token 延迟。请求体 ≤2 MiB；每次须带 1–32,768 的整数输出上限，服务端在转发前原子扣减每账号 1–100 次（默认 40），失败不返还。只针对固定模型、协议和路径；不代理管理、客户端头、外部 URL 文件、托管工具、后台任务或存储，函数只测声明不执行。不是美元硬上限，输入、上游内部行为和已经发出的请求仍可能计费。临时授权在有效时间和范围内可被持有方使用，不能证明提示词一定来自官方。
- 先写入本机加密恢复记录；每账号单独生成 256 位随机授权，组件只保存摘要。控制请求和回复用站点管理 Key 做域隔离的 HMAC-SHA256，控制请求不传管理 Key 原值；签名绑定站点、随机挑战、操作和范围，每次写入必须匹配随机版本，重启换代。先预留、逐个暂停并双端回读、核实独占和排空，再激活并读回。组件校验绝对时间和独立单调超时（最长 8 分钟，Mac 请求约 470 秒），断网、休眠、崩溃不延长授权，到期取消上游上下文。每次请求重新读 CPA 唯一启用索引；组件和客户端均核对真实 `X-CPA-TRACE-ID`，客户端另核对去重、任务 ID、模型、协议、板块、官方请求数、组件记录与 CPA 成功/失败增量。缺失、冲突或恢复未完成时保留独立报告及指纹，不授予账号分数。
- 结束或取消时先撤权、复读撤销状态、确认组件和 CPA 在途为零，再只恢复本轮写入且版本匹配的账号，复核全池后释放锁。组件在撤权前拒绝恢复。丢失写回复时仅采纳组件签名确认的写后版本；证据不足不强行覆盖。**硬到期不是自动恢复调度**：Mac 离线时可能一直停流。保留原组件、Mac 恢复目录和同站点配置，重联后用退出守护、重启恢复或「紧急恢复 / 复核」。若组件重启，旧授权不可用，恢复仍要求签名回执和本地加密记录。若冲突、更新结果不明或原记录丢失，继续隔离并由管理员核对原记录及实际状态；不删除恢复文件、不猜测版本、不降级。无待恢复且授权已关闭后，才可移除反代、停用组件或回退客户端；不删除其他 Key。
