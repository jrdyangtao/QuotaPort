# 模型检测（Apple Silicon，macOS 13+）

在主窗口选择「模型检测」，或从菜单栏快捷面板底部打开。检测逻辑在 QuotaPort 内运行，不用部署服务、安装运行时、加载插件或配置管理站点。**默认不发任何模型检测请求**。原有账号同步和软件更新设置与此功能独立。

## 仅查看本机会话

1. 「用量设置 → 本机日志」默认读取 `~/.codex` 的 `sessions`、`archived_sessions`。在「额外 Codex Home」逐行填写其他 Home 根目录（绝对路径或 `~/`，至多 32 个），例如 `~/Work/.codex`。该列表独立于默认 Codex 复选框。不要添加整个用户目录。支持现有的 JSONL 和 Zstandard 日志。
2. 首次升级会重新读取旧游标，之后沿用 Token 索引的 8 秒扫描、追加偏移、尾标记、压缩文件重读和 SQLite 事务。暂停本机监测也暂停被动检测。「清除本机统计」清除此索引并暂停，不改源文件；主动检测历史另清。
3. 展开会话可查看 Home 短摘要、Orca 本机匹配名称、提供方标记、参数变化时间线和原有会话用量。Orca 名称沿用用量设置中的隐私选项。检测页展示当前来源中最近 500 个会话，每个日志保留最后 24 项变化；同一 Home 内归档副本按会话去重。不同 Home 复制同一 ID 时分开列出，但 Token 账本仍按原会话 ID 去重。
4. `turn_context` 提供模型和推理等级，`token_count.info.model_context_window` 提供窗口上限（非剩余量）。计量模型另列；没有轮次模型时才比较计量模型。`thread_settings_applied` 后 10 分钟内紧接的一轮，字段值相符才标为匹配主动设置，不能证明是谁操作。其余变化包括窗口调整均为原因未知。缺时间戳、未知等级、缺失字段不作降级推断；展示的是最近可识别值。Claude Code 仍参与原用量统计，不作此类参数判断。
5. 菜单栏显示近 24 小时原因未知的变化数，加上近 24 小时各协议、渠道、模型和检测方式下最近一次非取消检测仍有异常的数量。可在「用量设置」单独开启 macOS 通知；通知不含地址、模型、会话名或账号。重启不补发历史告警。日志可能不全，客户端参数也不证明实际响应模型。检测不读取身份凭据，不把渠道归因到具体账号，更不会自动启停或调整账号。

## 手动测试和复核

- 只测试你有权使用且信任的端点。先选 **Chat Completions** 或 **Responses**。HTTPS 根地址和 `/v1` 自动补全为对应的 `/v1/chat/completions` 或 `/v1/responses`；也接受对应完整路径或省略 `/v1` 的 `/chat/completions`、`/responses`，可带末尾斜杠。路径与协议冲突、其他自定义路径、Messages 或网页会话均不支持；不会轮询探路、切换协议或补发。仅 IP 字面量回环可用 HTTP。禁止 URL 携带认证、查询或片段，不跟随跳转，不使用环境代理。填写模型 ID 和**模型 API 密钥**（支持无认证端点），不要填写站点管理密钥。密钥仅在内存中用作本次目标的 Bearer 认证，提交或离开页面清空输入；不保存、不回显、不从站点或 Codex 自动提取。
- 每次勾选同意消耗后点击「开始本次检测」。更改输入会撤销确认。**内置行为指纹**每轮最多 3 次串行请求，每次输出上限 2,048 Token；**个人基线**每轮最多 12 次串行请求，每次输出上限 384 Token，包含两次长前缀测试。两种方式均使用 Chat 的 `max_completion_tokens` 或 Responses 的 `max_output_tokens`（含推理），这是请求上限，不是费用保证。单次 30 秒，总超时 3 分钟；可随时取消，已发请求可能仍计费。遇到传输、协议或截断错误提前停止，不重试。关窗不等于取消。
- 请求只有手动填写的模型、合成问题和必要协议字段；不发送日志、会话、历史问题、上轮回答、本机路径或其他服务的密钥。工具调用只检查回包，绝不执行。响应体上限 256 KiB，不持久化原文、地址、响应 ID、服务端错误正文或词表路径。端点运营方仍能看到请求及来源 IP。
- **建立自己的基线**：在你有理由信任的同一地址和同一模型上，分别手动勾选「加入可信基线」并运行至少 3 次。只有指纹齐全、计量完整、三题全对且无渠道错误才收录。普通检测不会自动更新基线。用可疑端点建库会把异常当作常态；不提供厂商身份认证，也不在渠道间迁移基线。旧记录按 Chat 处理。协议、规范化地址、模型独立分组；更换密钥但三者相同时仍共享基线，身份归属始终未知。
- 取消基线选项，手动运行比较。异常时核对窗口和设置，再在相同条件下手动复核。与上次同渠道模型使用相同三条基线且同一疑点连续出现才显示「复核再现」；不自动追加请求。历史按检测方式、协议、渠道摘要和模型分组，显示近 30 次答对数趋势、每项证据和检测专用 Token 计量。只汇总端点已报且自洽的用量，缺报不按零消耗处理；缓存读取和写入、推理分别列出报告次数，不与输入输出重复相加。检测不会写普通会话或用量表。
- 合成结果及自建基线位于应用支持目录的 `ModelChecks/history.json`（目录 0700、文件 0600，原子替换），合计最近 100 次，旧样本淘汰后可能需重建基线。「清除检测历史」须再次确认，连同基线一起清除。它不是加密保险箱，请保护 Mac 和备份。

### Responses 接口边界

按 2026-12-23 查阅的 OpenAI [创建响应](https://developers.openai.com/api/reference/resources/responses/methods/create/)、[流式事件](https://developers.openai.com/api/docs/guides/streaming-responses/)和[函数调用](https://developers.openai.com/api/docs/guides/function-calling/)实现。使用独立的 `input`、`store:false` 和扁平函数定义，校验 `call_id`、函数名及参数。不提交工具结果、不创建后台任务。`store:false` 不能保证渠道完全不留日志。

只接受 `completed`；按顺序拼接回答消息的 `output_text`，忽略推理项和 `phase:commentary`。流式专测在 256 KiB 内收全 SSE，检查增量和 `response.completed` 最终文本一致；不把 `output_text.done` 或 `[DONE]` 当作完成，不重复累计快照。拒答、未完成、失败、取消、格式错或超时中止本轮，错误正文不进入历史。用户取消会中断本地 HTTP 请求，不另发取消 API。用量只取最终对象，检查输入输出之和、缓存与推理子项边界；缺报记未知。

## 内置行为指纹：首次即可比对

选「内置行为指纹」，展开标签列表并填写**精确**模型 ID。未收录的名称（包括别名、任意快照后缀）在请求前拒判；可另选个人基线。不会从返回的 `model` 字段、名称相似度、用量、分词器或会话数据猜测身份。首次就能运行一轮三题，不需要三次建库，不混入个人基线，也不自动补测。这个模式不做能力、工具、流式或缓存专项检查。

- 来自 [ModelTrace c7faf6b](https://github.com/xqy2006/ModelTrace/tree/c7faf6b1e152a28a06702c094ec2b6bcf1de0fc0) 的 **Absolute-Dominance v6** 统一库，构建于 2026-12-21。上游 [Guard 0.1.7 构建器](https://github.com/xqy2006/ModelTrace/blob/c7faf6b1e152a28a06702c094ec2b6bcf1de0fc0/codex-plugin/build-plugin.mjs) 将编译后的统计库、评分器和 MIT 许可同包分发；[包清单](https://github.com/xqy2006/ModelTrace/blob/c7faf6b1e152a28a06702c094ec2b6bcf1de0fc0/codex-plugin/modeltrace-guard/package.json) 声明 MIT，[来源清单](https://github.com/xqy2006/ModelTrace/blob/c7faf6b1e152a28a06702c094ec2b6bcf1de0fc0/codex-plugin/modeltrace-guard/assets/provenance.json) 给出两者的校验值。采用这两个未修改文件和同版本 `challenge_suite.py` 的前三条干净 JSON 挑战，不打包原始输出或插件。三个文件通过 `go:embed` 编入程序，SHA-256 见 [第三方声明](../MODEL-MONITOR-NOTICES)；运行前校验哈希与标签顺序，校验或本地引擎加载失败不会改用别的算法。
- 每次独立请求 218、233、247 个 1–355 整数。额外要求纯 JSON 整数数组，长度 80%–120%，不超过 5,000 字节，至少 32 个不同值；连续 10 项等差、整段周期重复、三次答案中任两份相同或任何无效样本直接拒判。只将整数重新编码后交给无网络和文件接口的系统 JavaScriptCore，不执行任何回答文本。仅保存版本、有效份数、结论、获接受的相似标签、最高分和库外分等摘要，不保存数组。
- 上游严格档分别计算三份合并及每份单独的开放集评分。合并最高概率至少 0.60，且相对第二名至少 3.5 倍、相对库外至少 2 倍，任一单题明确接受其他标签则拒判。对相符或不符都只描述行为相似性；后者提示复核，不是对供应商或真实身份的认定。系统提示、语言、推理强度、代理改写、缓存和已知挑战都可能改变结果。上游特别提示 `gpt-6.1-sol` 与 `gpt-6-astra` 接近。同上下文、多语言、实际端点误报率均未独立校准，分数不代表准确率。

| 家族 | 精确标签（共 23 个） |
|---|---|
| GPT（13） | `gpt-5.4`、`gpt-5.5`、`gpt-5.6-sol`、`gpt-5.6-terra`、`gpt-5.6-luna`、`gpt-6-astra`、`gpt-6-sol`、`gpt-6-luna`、`gpt-6.1-sol`、`gpt-6.1-terra`、`gpt-6.2-astra`、`gpt-6.2-sol`、`gpt-6.3-astra` |
| Claude（10） | `claude-haiku-4-5-20251001`、`claude-haiku-5-5`、`claude-sonnet-4-6`、`claude-sonnet-5`、`claude-sonnet-5-5`、`claude-opus-4-6`、`claude-opus-4-7`、`claude-opus-4-8`、`claude-opus-5`、`claude-opus-5-5` |

以实际库及上游参考行的来源标记为准：GPT 主要来自 Codex，`gpt-6-astra`、`gpt-6.1-sol` 还包含 4router；`gpt-6.3-astra` 有 36 份 Codex 参考（low 12、medium 15、high 9）。Claude 标记为 OAIPro，非官方渠道认证，只能经支持所选 OpenAI 协议的端点检测。上述来源不是本应用访问的服务。

## 个人基线如何判断

| 证据 | 实际覆盖与边界 |
|---|---|
| 数字行为 | 一次返回 48 个 0–99 整数，输出十区间频数。与最近三份合格基线均值计算总变差距离。基线平均离散度 >0.25 则未知；距离 >max(0.38, 2×离散度) 才算偏离，≤0.25 为相符，其余未知。 |
| 选择行为 | 一次 12 组二选一。只比较三份参考都一致的位置，至少 8 位稳定；半数以上改变判偏离，至多 1 位改变判相符。数字与选择相关，不作为两张独立票。 |
| 本地分词 | 三次固定前缀请求，比较中、日文片段相对短锚点的两项输入差分。参考差分必须全一致；两项都变化才算偏离。可提供已合法取得的原始 `.tiktoken` 文件绝对路径，应用先按 [tiktoken 注册定义](https://github.com/openai/tiktoken/blob/main/tiktoken_ext/openai_public.py) 验证 SHA-256（仅 `cl100k_base` 和 `o200k_base`），再用本地字节对合并算法计算这三个单一预分词片段。文件不符则不发请求；不提供时本地 BPE 显示未知，仍可与实测历史差分比较。所选词表与历史冲突时不作分词判决。不是通用文本计费器。 |
| 身份疑点 | 个人模式不使用内置库。只有完整检测、稳定历史分词差分偏离且至少一个行为家族偏离才提示；三类都相符也只表示符合历史。词表与差分、数字与选择不重复计权。网关改写、系统提示或采样随机性均可能影响结果。 |
| 能力 | 每次新生成模运算、排序约束、带权最短路径各一题，本地独立求解。只对格式可验证答案判对错。相对于三份全对参考，当前三题有效且只对 0–1 题才标「能力下降迹象」，全对为相符，其余未知。小样本不代表总体能力。 |
| 渠道 | 校验指定函数名和参数、SSE 分帧及终止、用量加总和缓存边界，重复相同合成长前缀观察缓存字段。无命中不能证明不支持缓存；SSE 只验证响应格式，不证明实时送达。HTTP 错误、协议异常等不归因于模型；输出受限、取消或证据不足时不作身份判定。服务商可伪造计量或识别探针，结果不是审计证明。 |

## 来源与验证

查阅 [is-gpt-nerfed](https://github.com/kiyoakii/is-gpt-nerfed/tree/ff0d7c0c8fdc8713273b6570b1ada1838eaad84c) 的 `nerfed` 日志扫描、[ModelTrace](https://github.com/xqy2006/ModelTrace/tree/c7faf6b1e152a28a06702c094ec2b6bcf1de0fc0) 的 `challenge_suite.py`、`fingerprint.py` 和 [Chanshui](https://github.com/kiss-kedaya/chanshui/tree/38d76e9e3034daadc5bfce7d0fad6c7bb63d7492) 的 `internal/tokenizer`、`internal/fingerprint`。三者代码采用 MIT；[Chanshui 的第三方说明](https://github.com/kiss-kedaya/chanshui/blob/38d76e9e3034daadc5bfce7d0fad6c7bb63d7492/THIRD_PARTY_NOTICES.md) 明确不替第三方数据重新授权。个人模式独立实现合成题目、特征和启发式阈值。没有采用 Chanshui 或 dubias 派生矩阵，也不宣称复现上游准确率。声明见 [MODEL-MONITOR-NOTICES](../MODEL-MONITOR-NOTICES)，也随应用资源分发。

开发验证沿用 README 的 `go vet ./...`、`go test -count=1 ./...`、`python3 scripts/build.py`。`go test -race -count=1 ./...` 可检查竞态；可选设置 `QUOTAPORT_TEST_VOCABS` 为包含上述两个原始词表的绝对目录，测试不会自动下载。浏览器测试 `python3 scripts/models_test.py` 使用模拟桥接；Go 探针测试只访问回环模拟端点，不需要真实模型、账号或密钥。Python 和 Playwright 仅用于开发验证，不是应用运行依赖。

### 可选的离线评分对照（macOS）

准备上述固定提交的本地 ModelTrace 源码和 Node.js，`MODELTRACE` 指向该仓库根目录。下列命令只使用本地数据，含参考序列的中间文件请勿提交或公开：

```sh
umask 077
mkdir -p build
node scripts/modeltrace_parity.mjs "$MODELTRACE" > build/modeltrace-parity.json
QUOTAPORT_TEST_MODELTRACE="$PWD/build/modeltrace-parity.json" go test -count=1 -v -run TestBank ./...
```

逐标签取最先三份 `strict_valid` 记录，对照上游 Node 原版和打包所用 JavaScriptCore 的合并及单题判决、最高分、次高分和库外概率（容差 `1e-10`）。另通过两个回环模拟端点验证 `gpt-6.3-astra` 首次使用、用量和历史脱敏。这是同源参考回放，不是独立留出集或真实 API 评测。构建脚本还检查 arm64 二进制中三个资源的完整字节，并附带许可。
