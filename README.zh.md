# viya-cli

[![English docs](https://img.shields.io/badge/docs-English-blue)](README.md)

`viya-cli` 是面向临床试验统计编程的 SAS Viya 命令行工具。同一个二进制支持三类使用方式：

- **统计程序员**：在明确的 Viya 环境和 Compute context 中运行、调试 SAS 程序，保全日志、listing、ODS 文件和运行证据。
- **CI / 调度器**：从受管密钥注入凭证，以版本化机器可读结果、QC 门禁和不可覆盖的运行目录无人值守执行。
- **Agent**（例如通过 OpenCode 加载内置 `clinical-stats` Skill）：读取有界摘要、用保留的 ID 继续查询、规划和核验产物，不把“作业完成”当成 QC 通过。

CLI 复用 SDK `github.com/dingdayu/go-viya` 的 typed client、context、分页、结构化错误和同源链接校验。它不替代 SAS Studio 的 Flow 编辑与部署，也不替代 Viya Job Execution 的调度。

[安装](#安装) · [快速上手](#快速上手) · [命令选择](#命令选择) · [Agent 指南](SKILLS.md) · [贡献指南](CONTRIBUTING.md)

## 安装

参见[安装与登录指南](https://github.com/dingdayu/viya-cli/blob/main/docs/install.md)，包含版本检查、发布包验签、Windows/Linux 源码构建、升级和认证。已发布的安装包见 [GitHub Releases](https://github.com/dingdayu/viya-cli/releases)。
项目正在准备首次发布，当前打包目标为 Linux amd64。Windows 可参照安装指南从源码构建；真实部署的兼容性见[验收矩阵](#目标环境验收矩阵)。

**让 Agent 帮你安装？** 复制这段提示词：

```text
请阅读 https://github.com/dingdayu/viya-cli/blob/main/docs/install.md，检查本机是否已安装 viya-cli；没有就为当前用户安装并校验，已有可用版本则保留，除非我要求升级。检查 SAS Viya 登录是否就绪，必要时引导我登录，不要在聊天中索取凭证。
```

## 快速上手

在临时工作目录中操作。前两条命令只做本地检查；后两条需要获准访问的 SAS Viya 环境。将 `clinical` 换成按安装指南配置的 profile，将 `YOUR_COMPUTE_CONTEXT` 换成第三条命令列出的目标 context；名称有空格时加引号。

```text
viya-cli version -o json
viya-cli auth status --profile clinical -o json
viya-cli compute contexts --profile clinical -o json
viya-cli run --profile clinical --context-name YOUR_COMPUTE_CONTEXT --code "data _null_; put 'viya-cli synthetic smoke'; run;" --artifact-dir ./artifacts/smoke-001 -o json
```

最后一条提交的 SAS 只写一条合成日志。先检查 `status`、`qc.status` 和 `evidence.log.status`，再查看制品目录中的 `result.json`、`manifest.json` 和已收集的 `log.txt`。再次执行请用新目录。运行通过或日志门禁通过，不代表 TFL 已收齐，也不代表通过独立统计复核。

如果本地等待提前结束，保留作业 ID，优先用 `viya-cli recover --run-record <artifact-dir>` 在绑定原环境的只读路径恢复。`session evidence`、`batch collect`、`job status/log` 仍是按 ID 的人工入口。不要为确认上一次是否执行而直接重提。没有源码仓库也可以按 [Agent 指南](SKILLS.md) 安装和使用内嵌 Skill。

## 认证与环境选择

在自己的终端完成官方登录。部署支持时，优先用 `auth loginCode` 在浏览器授权：

```bash
sas-viya --profile clinical auth loginCode
viya-cli auth status --profile clinical
```

CI 应从受管密钥来源注入 token 或 client credentials。CLI 只读官方 `~/.sas` 缓存，不刷新、不修复、不注销，也不宣称支持 SSO 或自动刷新。

```bash
viya-cli auth status --profile clinical --check  # 一次只读身份请求
viya-cli auth status --profile clinical --sas-config-dir /managed/sas -o json
viya-cli --ca-cert /etc/pki/enterprise-ca.pem run --file program.sas
```

`auth status` 在本地校验 endpoint URL、CA 和凭证组，不发网络请求；分别报告 `configParseable`、`ready` 和 `remoteVerified`。缺少 endpoint 或凭证时配置可解析但未就绪，并返回非零认证退出码。`--check` 调用官方 `/identities/users/@currentUser`，不会把目录列表第一项当作当前用户，也不要求目录查询权限。只有 `remoteVerified=true` 才表示 token 已被远端接受。

endpoint 和认证来源按整组选择，不会把某个 profile 的缓存 token 发往另一个显式 endpoint。profile 缺失、多 profile 歧义、配置损坏、token 过期都会给出脱敏、可行动的错误；profile 与 endpoint 不匹配的错误会在构造处省略原始 endpoint（包括 URL 用户信息、凭证、查询串和片段），且不会发出服务或 OAuth 请求。endpoint 与凭证都显式提供时不读取官方 `~/.sas` 缓存，无关坏缓存不能覆盖显式认证组。缓存 token 与 expiry 必须同源；legacy 布局的 token 不会借用官方 profile 的 expiry。password grant 是否可用取决于部署的 SAS Logon 配置。TLS 校验始终开启，`--ca-cert` 同时作用于 OAuth token 请求和 Viya API 调用。

只读发现 Compute context：

```bash
viya-cli compute contexts -o json
```

优先级为：flags、计划/项目运行配置、环境变量、profile。显式 `--context-name` 不会被低优先级 ID 覆盖。名称歧义时停止并列出候选；未指定且存在多个 context 时也停止，而不是取第一项。

## 命令选择

| 任务 | 命令 | 执行模型 |
| --- | --- | --- |
| 立即运行一个 SAS 程序 | `run` | Compute session 中的同步作业 |
| 从单个受审阅文件交付全套 SAS 步骤 | `workflow run` | 唯一公开的 SAS 多步骤编排入口；单文件，每步一个 Compute 作业，可选目标子集 |
| 检查项目与 NAS 映射 | `project check` | 离线清单与存储解析 |
| 提交临时异步代码 | `job submit` | Job Execution 服务 |
| 运行已部署的 Studio Flow | `job execute --request-id <id>` | 已持久化的 Job Execution request |
| 隔离 launcher + file set | `batch run` | Batch context、file set、STDOUT/STDERR/文件 |
| 从运行记录恢复 | `recover --run-record <dir-or-file>` | 只读，绑定原环境/项目/后端 |
| 恢复 Batch 文件 | `batch collect` | 读取现有 file set，不重提；正式交付需 job/log/文件门禁 |
| 恢复 Compute 证据 | `session evidence` | 按 ID 的人工入口，不绑定原环境 |
| 审阅 Studio 生成的代码 | `studio export-code` | 只写代码，不执行 |
| 从批准模板创建报表 | `va plan` / `va create` | Visual Analytics 报表操作 |
| 渲染报表 | `va preview` | PNG/PDF，可指定对象范围 |
| 调用其他需要认证的 Viya REST 接口 | `api <endpoint>` | 单次 HTTP 请求或串行 GET 分页；不代表作业、QC 或交付证据 |

`run` 和 `workflow run` 使用 Compute session；`job` 使用 Job Execution；`batch` 需要 Batch context 和 file set，不能共享 WORK 或宏；`va` 写 SAS Visual Analytics 报表，不是 ODS TLF 文件。`workflow check/run` 是唯一公开的 SAS 多步骤编排入口。`api` 用于现有专用命令尚未覆盖的 Viya REST 接口。

## 已认证 REST 请求（`api`）

`viya-cli api <endpoint>` 复用现有 profile、endpoint、OAuth token provider、CA、超时和退出码约定发送认证请求。它不需要 Compute context，不写运行记录或证据，也不注册 `-o`；stdout 是服务原始响应或显式格式化结果。`api` 成功只表示 HTTP 交换和所选输出模式成功，不代表 SAS 作业已完成、QC 已通过或已产生交付物。

```bash
# 查询显式声明方法；-X GET 时字段成为查询参数
viya-cli api reports/reports --profile demo -X GET \
  -F limit=20 -f 'filter=eq(name,"Example report")'

# 只查看状态行和响应头
viya-cli api files/files/example-id -i --silent

# 原样输出原始字节；脚本需检查退出码
viya-cli api files/files/example-id/content > example.bin

# 跟随 Viya rel=next 链接，并用内置 jq 逐页格式化
viya-cli api reports/reports -X GET -F limit=50 --paginate --jq '.items[].name'

# 用外层数组汇总完整集合页，而不合并 items
viya-cli api reports/reports -X GET --paginate --slurp

# 使用 Go 模板格式化
viya-cli api reports/reports -X GET --paginate \
  --template '{{range .items}}{{.name}}{{"\n"}}{{end}}'
```

- endpoint 是服务路径（前导 `/` 可省略）；拒绝完整 URL、`//host`、片段和路径穿越。`--base-url` 中的网关路径前缀会被保留并前置，OAuth token 请求与服务请求使用同一规范化 base URL（带不带尾随 `/` 结果一致）。未显式指定 `-X` 时带字段会推断为 `POST`，因此查询示例一律写 `-X GET`；非 GET/HEAD 带字段且无 `--input` 时生成 JSON 请求体，而 `--input FILE`/`-` 原样流式发送请求体并把字段放进查询串。`-F` 支持 `true`/`false`/`null`/JSON 整数类型、`@file`/`@-` 文本、`key[sub]=value`、重复 `key[]=value` 和显式空数组 `key[]`；重复/冲突结构在发请求前报错。`--include` 不输出敏感响应头，`--silent` 保留错误和退出码；`--silent` 仍按超时/取消约束流式读取并丢弃正文，正文停顿或截断会失败，合法无正文（HEAD/204）正常成功。收到 HTTP 401/403 后即使正文超时、取消或截断仍返回退出码 3，并同时报告状态和正文读取失败；错误诊断只使用数字状态码与本地标准短语，不复述服务端 reason phrase（`--include` 仍输出响应状态行）。终端收尾诊断（如输出结尾有未完成 UTF-8 字符）只追加，不覆盖已取得的 HTTP/读取错误及退出码；原本无请求错误时独立收尾错误返回 1。
- 服务请求和 OAuth 请求都不跟随重定向，写请求不自动重试。分页仅用于 GET，优先读取正文 `links` 的 `rel=next`（先 `href` 后 `uri`），缺省读取 HTTP `Link` 的 `rel="next"`；下一目标必须同源且位于配置前缀内，否则在下一次请求前报错。循环、多个不同 next 目标、非法链接均报错；`--max-pages` 默认 1000，单页读取上限 32 MiB。默认每页保留完整 Viya 集合对象，`--slurp` 只汇总页、不合并 `items`。后续页失败时可能已输出部分页面，脚本必须检查退出码。
- 只有实际 TTY 启用终端输出防护，不会把所有字符设备当作终端；终端输出会持续检查整条输出流（原始响应、`--jq` 字符串结果、模板输出及 `--include` 服务端字段），跨读取边界处理 UTF-8，发现二进制或终端控制内容时拒绝写出；文件、管道和空设备仍保持原有字节。流式错误区分响应读取超时、取消、截断与 stdout 写入失败。
- `--jq` 使用内置 gojq（不调用外部 `jq` 进程），`--template` 使用 Go `text/template`（不含 GitHub 专用辅助函数）；两者只处理成功的 JSON 响应，分页时逐页处理，并在发送请求前校验语法。`--jq` 求值遵循命令超时与取消。模板按数值判断整数（`2.0`、`2e0` 也按整数处理）：带符号 64 位范围内的整数值转为 `int64`；普通非整数小数在可有限表示为 `float64` 且不下溢为 0 时使用浮点语义；超出范围的整数（含指数形式）以及上溢或下溢为 0 的小数保留精确原文，比较失败而不是静默舍入（不改变 jq 和原始输出数字语义）。两者互斥，且不能与 `--include`、`--silent`、`--slurp` 同用；无正文、HEAD、204 响应跳过格式化。缓存、自动跟随重定向和复杂对象数组字段简写不在本次范围。

## 运行、QC 与证据

```bash
viya-cli run --file program.sas --artifact-dir ./artifacts/run-001 -o json
viya-cli run --file program.sas --qc strict --print-log
```

结果把执行、QC 和证据分开：

- `status`：`succeeded`、`warning`、`failed`、`canceled`、`timedOut`、`unknown`
- `qc.status`：`passed`、`failed`、`incomplete`、`not_run`
- `evidence.log.status`：`complete`、`partial`、`empty`、`missing`、`not_requested`
- `jobConditionKnown` 与 `syscc`：未知 SYSCC 不会伪装成 0；SYSCC=4 是 warning，SYSCC=8/12 是 error
- `diagnostics`、`warnings`、`resume`、`artifactDir`、`errorCode`、`phase`

默认 QC 为 `errors`：Compute 作业即使 `completed`，日志含 SAS `ERROR` 也失败。`--qc warnings`（或兼容的 `--fail-on-warning`）对 WARNING 也失败；远端 warning（SYSCC=4 或 1，或 Compute warning 状态）遵循同一门禁：`errors` 记录但不失败，`warnings`/`strict` 失败。`--qc strict` 还要求完整日志证据和实际返回的 `jobConditionCode`；缺失的 SYSCC 是 unknown，不是 0。`--qc off` 只记录诊断、不做门禁。

日志优先按官方 typed collection 分页读取，并验证 text 回退。官方 `type:error`/`type:warning` 行即使文本没有 `ERROR`/`WARNING` 前缀也会被诊断；文本回退单独解析前缀。重复、错位、短页、中断或不支持的媒体类型返回 partial/missing，不会标 complete。结果区分空、缺失、部分和完整；缺失、空或截断的必要日志不能通过严格 QC。JSON 默认不内嵌原始日志/listing，需要时加 `--include-output`；文本模式需要完整输出时用 `--print-log`。

`--artifact-dir` 必须是新目录或空目录。CLI 创建唯一运行目录、加独占锁，拒绝并行或复用输出。失败运行仍保留程序、已采集证据、result、manifest 和 ID。`manifest.json` 记录 schema 版本、运行 ID、实际 context、session/job ID、相对路径、SHA-256、证据状态、QC 和错误。缺失日志记录为 missing，不会写成空但“完整”的日志。哈希用于内容校验，不是防篡改审计系统或监管放行证明。

## Batch 与预期 ODS 文件

```bash
viya-cli batch run --file tlf.sas --context-name "SAS Batch" \
  --artifact-dir ./artifacts/tlf-001 \
  --expect-file output/ae.rtf --expect-file output/ae.pdf -o json
```

正式 Batch 交付与普通下载分开。声明预期文件（`--expect-file` 或 `--expect-nas`）即为正式交付：必须确认远端 job 记录的 `fileSetId` 与实际创建的 file set 一致，自动发现并保全 Batch 自然产生的独立 SAS log，并核验每个必需文件（非空、完整 PDF/RTF、名称/大小/SHA-256）。日志发现基于已验证的服务端元数据：优先 job 记录的 `logFile`，否则在 Batch file set 中寻找唯一的 `.log` 成员（优先匹配 `<program>.log`）。日志缺失或不唯一会使正式交付失败并保留自建 file set。`logDiscovery` 记录 `selected`、`reference_only`、`missing`、`ambiguous`、收集通道、候选和是否完成字节核验。STDOUT/STDERR 不能替代 SAS log。关联未确认、日志缺失/歧义或预期文件缺失/不可读/损坏时返回准确状态并保留自建 file set；重复文件名、非法名称以及缺少 `--artifact-dir` 会在提交前拒绝。

`batch run` 会创建 file set、上传程序、提交 Batch 请求，并在创建远端资源前写入运行记录。默认使用 Batch REST v1；`--batch-adapter auto` 仅在需要 v2 原生字段时选择 v2，`rest-v1`/`rest-v2` 为显式选择。v1 请求不会携带非空 v2 专用字段；`auto`/`rest-v2` 在 `--rem-log-path`、`--list-file`、`--output-dir` 时使用 Batch v2。作业 POST 前先持久化 `submissionStatus=submitting`；该写盘失败则不发送 POST；服务端已收到 POST 后本地进程被杀，磁盘留下 `submitting`，只读恢复会保守报告 `submission_unknown`，不猜 ID、不自动重试。明确 4xx 拒绝记为 `submission_rejected`；超时/响应丢失不能变回 `not_submitted`。`manifest.json`、checkpoint 和 `result.json` 记录实际创建的 `fileSetId` 与 `jobId`。本地超时/取消不等于远端取消。失败后不静默切换适配器或后端。

`--rem-log-path` 是唯一公开的 Batch 原生日志写入路径选项。Pod 绝对路径（如 `/pubdata/project/.../program.log`）无需项目挂载即可提交；只有通过项目映射存储或其他已验证通道才收集字节，否则结果明确记录为 `reference`。裸文件名（如 `program.log`）表示相对于远端 Batch 输出目录（如提供 `--output-dir`），本身不承诺日志会出现在 file set 中。新命令界面移除了 run 侧旧日志覆盖选项和公开 NAS 日志选项；带 NAS 日志引用的历史运行记录仍可用 `recover` 只读恢复。`--list-file`、`--output-dir` 为 Batch v2 原生远端落点字段，实际 pod 落点和权限仍需目标部署验收。通过临时 `go.work` 链接候选 SDK 时，CLI 会自动使用严格版本化请求媒体类型、类型化提交回执和有界 Compute 文件读取；仓库仍固定 `go-viya v1.1.0`，不提交本地 `replace`。

`batch run --project examples/project.yaml --mount shared=/mnt/...` 复用项目 `runs.batch` context 默认值，把声明的 Raw 快照绑定为 SAS 端 `VIYA_INPUT_<RAW>` 路径（不上传 Raw），并通过显式挂载按路径段映射绑定每次运行的 SAS 端 `VIYA_PROGRAM_PATH`/`VIYA_PROGRAM_DIR`（以及 `VIYA_PROJECT_ROOT` 和输出绑定）。Git 检出或 stdin 程序仍获得 SAS 端项目/输入绑定，但不会猜测 Pod 程序路径，也不会注入本机路径。CLI 不覆盖 `_SASPROGRAMFILE`，不执行任意 autoexec。程序来源记录分别保存本地提交代码哈希、推导的 Pod 路径、实际 Pod 读取来源/file set 成员；推导路径或预检存在都不等于字节核验。已有 `.sas` 保留自己的路径初始化与 `%include` 逻辑。目的地可混合 file set（`--expect-file`）与 NAS（`--expect-nas storage:path`）；NAS 输出通过项目清单解析并使用本次运行独有的 run ID 目录；嵌套存储别名、本地挂载别名、日志与输出冲突、声明前缀冲突、覆盖项目程序/宏/Raw/Shell 都会在离线预检拒绝。从 NAS 路径直接启动程序仍明确不支持。

本地超时后只读恢复收集而不重提作业：

```bash
viya-cli batch collect --file-set fs-123 --job job-123 \
  --artifact-dir ./artifacts/tlf-001-recovery \
  --log-file output/program.log \
  --expect-file output/ae.rtf --expect-file output/ae.pdf -o json
```

`batch collect` 只读取 job 记录与 file set，不创建作业、不删除 file set，也不声称原运行成功。`--log-file` 只选择 Batch file set 中已存在的文件名（不接受 Pod/NAS 路径，也不会触发写入）；省略时可由 job 记录的 `logFile` 选择日志。正式收集要求记录中的 job ID 与 `--file-set` 关联一致、字节核验的独立 SAS log 和全部预期文件；错误 job/file set 在任何下载前拒绝，缺关联/日志歧义/下载失败返回非零状态。`--download-only` 执行普通下载，不声称已验证 job 来源或正式 SAS log。`--expect-nas` 需要项目清单和本机挂载；无挂载时只记录引用，不能通过正式交付。优先使用 `viya-cli recover --run-record <artifact-dir>` 从运行记录恢复（见下文）；按 ID 的 `session evidence`、`job status/log`、`batch collect` 仍是人工入口，不像 `recover` 那样绑定原环境身份。
## 共享项目与 NAS 路径

`examples/project.yaml` 是版本化临床项目清单（`kind: clinical-project`、`version: 1`）。它记录逻辑存储名及其 SAS 端根目录（`/pubdata/project/cm000/00000/demo`）、程序/宏/Raw 快照/TFL Shell 引用、预期产物、运行默认值和复核规则；不含凭证、租户 URL、本机挂载或研究数据行。

同一项目在不同机器上的映射示例：

| 客户端 | 映射示例 |
| --- | --- |
| Linux NFS | `--mount shared=/mnt/sas/project/cm000/00000/demo` |
| Windows SMB | `--mount shared=K:/project/cm000/00000/demo` |
| UNC | `--mount shared=//fileserver/share/project/cm000/00000/demo` |
| 无挂载 | 不传 mount，仅报告服务器引用 |

`VIYA_CLI_STORAGE_MOUNTS="shared=/mnt/...,tfl=/mnt/..."` 和 `VIYA_CLI_MOUNT_SHARED` 可代替 flag。`run`、`workflow`、`batch` 共用按路径段的 client↔Pod 解析：Windows 盘符/SMB、UNC、Linux NFS 挂载根按完整路径段匹配（Windows/UNC 按大小写规则），保留空格、`+` 和非 ASCII 字符；嵌套根使用一致的最长匹配，兄弟目录边界和逃逸符号链接被拒绝，冲突的重叠别名报错。CLI 不会猜测 `/pubdata` 在本机存在。清单中的存储相对路径仍拒绝绝对路径、盘符、UNC 和逃逸 `..`。来源记录分开保存本地提交代码/哈希、推导 Pod 路径和实际 Pod 读取来源；推导路径或预检存在性都不是 Pod 字节核验。

路径冲突在解析项目存储根和挂载之后按实际 SAS 端路径（有映射时同时按本机路径）检查，不再只比较 `storage + 相对路径`。同一路径允许多个读；两个写者、输出覆盖程序/Raw/宏/Shell/输入、大小写/分隔符别名、嵌套存储根、可识别的本地映射别名以及文件和目录前缀冲突都会被拒绝。没有客户端挂载时仍能检查服务端路径冲突。本机锁只作本地安全网，不冒充跨机器 NAS 隔离。

已有 `.sas` 保留自己的路径初始化、`%include` 和写出逻辑。CLI 管理的输出（默认 `allocation: run`）分配稳定、可持久化的 run ID，写入 `<dir>/<runId>/` 独有的 NAS 目录；中间文件与下游 `from: task.output` 输入引用同一个已解析路径，重跑创建新路径，恢复只读旧路径。固定或外部管理的路径必须显式声明 `allocation: fixed` 与 `verify: reference`；CLI 不改写 SAS 正文，只记录引用，不声称同名文件是本次产生的。临时代码只获得 SAS 端绑定（显式挂载或存储引用推导出的 `VIYA_PROGRAM_PATH`/`VIYA_PROGRAM_DIR`、`VIYA_PROJECT_ROOT`、`VIYA_INPUT_<NAME>`，以及逐输出 `VIYA_OUTPUT_DIR_<KEY>`/`VIYA_OUTPUT_PATH_<KEY>`/`VIYA_OUTPUT_FILE_<KEY>`；仅当所有输出同目录时才设置 `VIYA_OUTPUT_DIR`），复用 session 时显式清空不适用的 CLI 绑定；不覆盖 `_SASPROGRAMFILE`，不执行 autoexec。Git 检出或 stdin 程序仍获得 SAS 端项目/输入绑定，但不注入本机路径。SAS 代码中不出现 Windows 盘符、UNC 或本机路径。

`viya-cli project check --file examples/project.yaml -o json` 离线校验清单并报告已映射/未映射存储。远端路径解析与数据发现分开：对本地映射的 CSV/XLSX Raw 快照输出受控、无记录行的字段名、推断类型、标签（有则给）和缺失计数；未映射或 SAS 专用格式（如 `sas7bdat`）明确标为 `uncheckable`。清单声明、本地实际观测与不可检查分开报告，绝不返回记录值；离线检查无网络调用、无写入。

## 单文件 Workflow

```bash
viya-cli workflow check --file examples/workflow.yaml --mount root=/mnt/sas/demo -o json
viya-cli workflow run --file examples/workflow.yaml \
  --mount root=K:/project/cm000/00000/demo \
  --artifact-dir ./artifacts/delivery-001 -o json
viya-cli workflow run --file examples/workflow.yaml --target qc \
  --mount root=/mnt/sas/demo --artifact-dir ./artifacts/qc-001 -o json
```

`workflow` 是唯一公开的 SAS 多步骤编排入口，只读取一个版本化文件（`kind: sas-workflow`、`version: 1`，schema 见 [workflow.schema.json](workflow.schema.json)）。一个文件可选声明研究标识、输入快照、SAS 端 `root`、默认项、步骤、命名产物、本地交付和顶层验收条件；简短的 QC 演练可以不写研究元数据，也无需再建 `project.yaml` 或 `plan.yaml`。本机 Windows/UNC/Linux 挂载仍由命令行或环境配置独立提供（`--mount`、`VIYA_CLI_STORAGE_MOUNTS`、`VIYA_CLI_MOUNT_<STORAGE>`），不写入共享 Workflow。

本工具从本地审阅过的文件发起一轮 SAS 批量运行和验收。官方 Job Flow 负责已部署作业的编排、触发与调度；`workflow` 不创建官方作业定义、部署对象或定时器。它不扫描目录寻找 `.sas`：`workflow run` 默认执行文件显式列出的全部步骤，或通过 `--target step` 只执行该目标及必要上游（`workflow check` 会展示选择范围）。`check` 离线只读，展示程序、依赖条件、输入、命名产物、成功条件、目标选择、声明与实际生效的验收范围及已知通道限制；`run` 复用同一预检。`workflow --help` 只保留简短的用途、输入、命令和示例说明。

依赖规则有界且明确：`depends: [prepare]` 表示 `prepare` 满足成功条件；也可显式写 `prepare.Succeeded`；`prepare.Failed` 可启动诊断分支。多个条件默认 AND；不支持 OR、任意表达式求值、shell 插值、循环、动态模板或自动重试。步骤 ID 是不含点或分隔符、大小写不冲突的 SAS 安全标识，生成的 SAS 宏变量名必须合法且符合 SAS 长度限制，保证 `step.output` 引用和状态绑定无歧义。`inputs.from: prepare.analysis` 自动加入数据依赖和必需交接，不必在 `depends` 重复；绝不按数组顺序、碰巧同名文件或目录扫描猜依赖。`depends: [A]` 与 `inputs.from` 使用一致的成功/交接约束。`.Failed` 分支只在上游已知失败时触发；上游确认成功时该分支按设计未触发（`skipped`、`workflow.condition_not_triggered`），不会让整套失败。提交未知/仍运行等未决上游绝不被当作已失败或条件已满足，下游条件保持阻断等待状态。诊断分支在上游失败后仍可执行，但不能抹掉原失败步骤或让整体变成成功。

步骤成功条件可解释：Compute 作业确认终止且执行成功，配置的 SAS 日志门禁通过，并满足本步骤声明的必需产物/交接条件。warnings 是否允许由明确的 `qc` 门禁决定（`errors` 允许 warning，`warnings`/`strict` 拒绝）。执行状态、日志门禁、产物/交接状态、正式交付和独立 QC 分开记录；受理、未知、部分或仅有路径都不能冒充成功。没有可信存在性证据的引用不能放行下游成功依赖或满足必需验收；确认存在的引用可用于内部交接，但仍记为 reference-only，不冒充字节交付。步骤默认使用隔离 Compute session；显式 `session` 组同一时刻只运行一个作业，且必须由依赖确定顺序。成功、条件按设计未触发、因上游失败或必需输入缺失而阻断（`workflow.condition_unmet`、`workflow.input_missing`）、尚未派发、提交未知和执行失败分别报告；独立分支继续，本地中断只停止新派发并保留已提交 ID，`recover` 只查询和收集，不自动续派发或重新提交。

`--target` 只执行目标及必要上游；`check`、`run`、持久化运行记录和 `recover` 使用同一选择范围和生效验收项，check 同时展示声明验收与生效范围。显式 `acceptance.required` 项绝不会被悄悄删除：条件分支未运行时，其显式必需产物记为缺失并使验收失败。未声明 `acceptance.required` 时，默认验收为选中步骤的非中间产物，但不包含按设计未触发的条件分支。`verify: bytes` 且 `deliver: local` 的产物还必须成功完成排他本地写出；写出失败如实报告为交付失败，不称为已保存副本。

对每个已声明上游依赖，临时 SAS 代码获得三项受控绑定：
`VIYA_STEP_<ID>_EXECUTION`（`succeeded`、`warning`、`failed`、`canceled`、`timed_out`、`unknown`、`blocked`、`not_started`）、
`VIYA_STEP_<ID>_GATE`（`passed`、`failed`、`incomplete`、`not_run`）和
`VIYA_STEP_<ID>_ARTIFACTS`（`satisfied`、`incomplete`、`not_declared`、`not_evaluated`）。只绑定声明过的依赖；未知引用在预检拒绝。状态绑定不依赖 Workflow 声明 `root`：无 root 的脚本链也会收到声明的上游状态。复用 session 时清空未绑定的 Workflow 状态变量；不向 SAS 注入完整日志、任意 JSON、客户端绝对路径或 secret。

CLI 管理的（`allocation: run`）输出目录会在目标 Compute 作业执行程序正文前准备并验证：SAS `DLCREATEDIR` 只创建授权存储根内本次运行需要的目录（父目录自上而下），随后立即恢复该选项以免泄漏到共享 session。作业检查路径确实是可用目录（拒绝文件占位），写入并删除唯一探针文件确认可写，再以 `FILEEXIST` 验证；失败时以明确的 `directory_prepare_failed` 标记中止，不再报迟到的 `Physical file does not exist`。程序员无需推算 run ID；声明的固定或外部管理路径绝不创建或改写。Batch 中由 CLI 管理的 NAS 输出也会加入同样的准备。

`verify: bytes` 读取、核验字节并计算 SHA-256，这本身不等于已保存本地交付包；对未做结构校验的 CSV/XLSX，也不等于内容或独立 QC 已通过。声明 `deliver: local` 会把核验通过的字节排他写入新制品目录，记录 `deliveryStatus: saved`、相对 `deliveryPath`、大小、SHA-256、来源通道及原始 job/session ID。仅核验输出保持 `verified`，不称为 downloaded。恢复只读原路径/原资源，不重提；只有核验匹配时才重新保存本地交付，重读哈希变化时保留原始和观测两份哈希并报错，不把新字节归到原作业；摘要区分“字节已核验”与“副本已保存”，包括写出失败。

## Workflow 恢复与共享步骤判定

Workflow 运行记录持久化选定步骤、目标范围和生效验收项，恢复不依赖原 YAML 在换机器后仍存在；本地存在原 workflow 时仍校验其内容身份，缺失时明确报告限制。缺少这些持久化信息的旧 workflow 记录会报告限制，不能猜测为整套成功。部分执行（例如一个成功步骤加一个 `not_started` 步骤）不会被提升为整套成功；按设计未触发的诊断分支也不会制造假失败。显式 `acceptance.required` 项不能随步骤被悄悄删除：未运行分支的显式必需产物记为缺失。未显式声明验收项时，默认验收选中步骤的非中间产物，但不包含按设计未触发的条件分支。确认存在的引用可用于内部交接和引用级验收，但不是字节交付。状态绑定不再依赖 `root`：无 root 脚本链仍收到声明的上游状态；步骤 ID 大小写不冲突；生成的 SAS 宏变量名必须合法且不超过 SAS 长度限制。预检在任何远端作业前拒绝重复 `program.file` 键、非字符串变量、YAML 别名/多文档和其他偏离 schema 的类型；CLI 管理目录准备会恢复 `DLCREATEDIR`、拒绝文件占位，并通过写入/删除探针确认目录可写。哈希只证明字节完整性；文件可解析性和统计正确性由独立检查与 QC 分别验证。

## Studio Flow 与代码审阅

```bash
viya-cli job requests --limit 20
viya-cli job execute --request-id <id> --artifact-dir ./artifacts/flow-001 -o json
```

`job execute` 使用官方“提交指定 job request”操作，记录 request ID、版本/修改时间、实际 job ID、日志证据和制品，并在作业 POST 前持久化 `submitting`。锁定的 SDK 不暴露 provider 日志媒体类型；CLI 对明显 HTML/JSON 错误文档冒充日志保守拒绝，并明确记录其余 provider 日志证据限制，不把 GET 200 当作完整 SAS 日志。它不会提交内联代码、按名称取第一个 request、替换 request 或重新部署 Flow。修改原 `.flw` 后必须在 Studio 重新部署，本命令才能看到新版本。

```bash
viya-cli studio export-code --source content \
  --path "/Users/me/flow.flw" --media-type application/vnd.sas.dataflow \
  --out ./review/generated.sas
```

`studio export-code` 只把生成的 SAS 写到用户指定位置，不执行、不部署、不修改源 Flow。生成代码适合审阅和排错；换 context、session 或外部依赖后重新执行可能与原 Flow 不等价。

## Visual Analytics 报表（`va`）

```bash
viya-cli va plan --file report.yaml -o json     # 零写入
viya-cli va create --file report.yaml -o json
viya-cli va preview --id <report-id> --format png --out ./preview/report.png
```

`va` 是 SAS Visual Analytics 报表命令。「dashboard」只描述一种呈现方式，不是命令名或新资源类型；资源和 JSON 字段仍为 `report`/`reportId`。

`plan` 解析版本化声明式 spec，输出目标目录、数据源、参数、对象计划、写入项和能力边界；默认不发起 HTTP 请求。`plan --check` 追加有界的只读预检：模板、模板原始数据源、目标文件夹和替换 CAS 表。模板模式拒绝 `pages`/`objects`，不会静默忽略；换表时必须提供 `originalDataSource`。

`create` 以 `resultNameConflict=abort` 从批准模板派生新报表，并在同一个报表操作请求中用 `changeData` 把声明的原始源替换为新源，目标目录不会先暴露仍绑定旧源的副本。随后读回报表元数据和结构化内容，逐项核对实际 report ID、名称、文件夹、CAS server/library/table 和参数值。表名只出现在标题、同名异库、残留模板源或返回错误 report ID 都不算 verified。报表已创建但绑定未核验时返回 `partial`、report ID 和恢复说明，绝不报告“已验证可用”。

从零创建只支持批准的汇总表和 `barChart`、`pieChart`、`listTable` 对象；其他类型明确返回能力边界。`va preview` 支持 PNG/PDF 和可选对象标签。筛选不支持时直接失败，不会悄悄回退到整份报表或无过滤导出。同源异步导出会返回 `pending` 和作业位置且不写文件；只有 PNG 结构完整并完成有界下载后才可能视为渲染成功；持久化 metadata/content 无法核验时保持 unverified。VA 报表是运营/QC 产物，与 SAS ODS 生成的正式 TLF 分开。

## Skill

二进制内嵌自包含的 `clinical-stats` Skill 及 references：

```bash
viya-cli skills list
viya-cli skills install --project   # ./.opencode/skills
viya-cli skills install --user      # ~/.config/opencode/skills
viya-cli skills install --dir ./skills
```

默认不覆盖用户修改，重复安装相同内容幂等。OpenCode 通过 `.opencode/skills/clinical-stats/SKILL.md` 发现，并用 `@clinical-stats` 加载。

## 输出契约

- 文本摘要是人工摘要：状态、QC、诊断、ID、制品位置和警告。完整证据请看制品文件。
- 主线使用 `-o json` 时，包括预检和可预期失败在内都输出一个可解析对象，核心操作带 `schemaVersion: 1`；契约见 [result.schema.json](result.schema.json)，覆盖 `run`、`workflow` check/run、Batch run/collect、Job Request execute、`recover` 和 `project check`。允许兼容新增字段；不兼容语义变更显式升级 `schemaVersion`。
- `submissionStatus` 区分 `not_submitted`、`submitting`、`submission_rejected`、`accepted`、`submission_unknown` 和 `remote_terminated`。`recoveryStatus` 区分 `query_succeeded`、`still_running`、`execution_failed_evidence_complete`、`incomplete` 和 `submission_unknown`。不能只看 `ok`，同时检查 `status`、`qc.status`、`evidence.*.status`、`deliverables`、`sourceVerification`、`recoveryStatus`、`limitations`、`errorCode` 和 `phase`。
- 诊断分开 `logLine` 与 `sourceFile`/`sourceLine`；后续错误不覆盖较早的执行或收集原因。
- 退出码：0 通过，1 一般失败，2 用法/预检，3 认证，4 QC 门禁，5 制品/证据。
- 原始文件流（例如 `files download`、默认 `job log`）不是结构化 JSON 结果。`api` 不使用 `result.schema.json`，直接输出原始响应字节（或 `--include` 状态行/响应头及 `--jq`/`--template` 结果）；退出码为 HTTP 2xx 时 0、本地参数/输入错误 2、认证/配置失败或 HTTP 401/403 为 3，其余为 1。

## 运行记录与只读恢复

所有主执行路径在创建远端资源前写入不含秘密的 `run-record.json`（位于 `--artifact-dir`；未提供时写用户状态/缓存目录，且 `nextStep` 给出具体可执行的 `viya-cli recover --run-record <path>`），并在收到 session、job、file set 或 request ID 后立即更新。任何作业 POST 前先持久化 `submitting`；写失败则不发送 POST。服务端收到 POST 后本地进程被杀会留下 `submitting`，下次只读恢复保守报告 `submission_unknown`，绝不重试、猜 ID 或变回 `not_submitted`。记录保存原 QC 策略与 SYSCC/job condition 观测；没有原策略的旧记录不伪造 QC（QC 保持 `not_run` 并给出明确限制，但 SYSCC=8 仍不能变成 `succeeded`）。

```bash
viya-cli recover --run-record ./artifacts/tlf-001 \
  --artifact-dir ./artifacts/tlf-001-recovery \
  --mount shared=/new/linux/mount -o json
```

`recover` 只读，在构造客户端前零网络校验记录 schema/版本、endpoint、`kind`/`backend` 一致性和适用项目身份。缺 endpoint、无效记录、错环境/项目/后端或不支持类型都会在零请求下失败且 `environmentVerified=false`。之后只按原 ID 读取现有 Compute job/日志、Batch job/file set 或 Job Execution job/日志，绝不提交、取消或删除。可以更换本机 NAS 映射，SAS 端路径、run ID 和原 ID 不变。

恢复结果显式区分 `query_succeeded`、`still_running`（运行中的日志/产物不作为最终证据）、`execution_failed_evidence_complete`（执行失败但证据完整，`ok=false`）、`incomplete` 和 `submission_unknown`。Workflow `run` 记录持久化选定步骤、目标范围和生效验收项；恢复使用这些记录值，不依赖原 workflow YAML 在恢复机器上仍存在。本地存在原文件时校验记录的 workflow 身份，缺失时报告限制；复用同一任务/证据路径，绝不派发新步骤。缺少持久化范围的旧 workflow 记录报告限制，不能提升为整套成功。一个成功任务加 `not_started`/被阻断/不完整任务不会误报整套完成；按设计未触发的诊断条件分支不是假失败。Workflow 恢复把每个已终止任务实际读到的 log/listing 写到 `<artifact-dir>/tasks/NN-<id>/`，记录证据状态、路径和 SHA-256；默认 JSON 不含原始文本，`--include-output` 才返回。制品/结果写盘失败会设置 `artifactError`、保留原始失败原因、返回非零，绝不报已保全。重验产物时保留原 `SHA-256`，记录并比较本次观测值：不一致报告 changed/inconsistent，新字节不归到原 job；缺少原哈希明确标为首次读取，不声称与原证据核对。仅核验输出恢复时不写本地交付副本；`deliver: local` 只在核验匹配时排他写入新制品目录并记录相对位置、字节数、哈希、来源通道和原 job/session ID。固定路径或纯引用不能证明产物来源。

## 迁移说明

- `run` 文本输出默认是摘要；`--print-log` 打印已收集的日志/listing，失败时同样生效。JSON 仅在 `--include-output` 时包含原始文本。
- `batch run` JSON 默认不含 STDOUT/STDERR；正式 Batch 交付（声明预期文件）要求已验证 job/file set 关联与字节核验的独立 SAS log，日志从 job/file set 元数据自动发现；`--rem-log-path` 是唯一公开的 Batch 原生日志路径选项（Pod 绝对路径或相对于远端输出目录的裸文件名）。新界面移除 run 侧日志覆盖与公开 NAS 日志选项；带 NAS 日志引用的历史记录仍可只读恢复。`batch collect --log-file` 只选择 file set 中已存在的日志。普通下载使用 `batch collect --download-only`；从持久化 ID 恢复请用 `recover --run-record`，不重提作业。
- `run`、`batch` 支持 `--project`/`--mount` 的按路径段 client→Pod 映射，按运行绑定 SAS 端程序路径/目录变量，并在复用 session 时刷新/清空旧值；`workflow` 通过 `--mount root=/local/path` 映射其唯一声明的 SAS root。不覆盖 `_SASPROGRAMFILE`，不向 SAS 注入本机路径。结果 `source` 分开记录本地提交代码/哈希、推导 Pod 路径和实际 Pod 读取来源/file set 成员。
- CLI 管理的 workflow/Batch 输出目录在程序写出前于授权存储根内准备并验证（SAS `DLCREATEDIR` 并恢复选项、目录身份检查、可写探针、`FILEEXIST`/abort）；固定或外部管理路径绝不创建或改写。输出写入声明路径下的本次 run ID 目录，不再直接写声明模板路径；外部管理的固定路径请显式使用 `allocation: fixed` + `verify: reference`。`deliver: local` 才把核验字节排他保存到制品目录；`verify: bytes` 单独使用时仅核验。
- `workflow check/run` 是唯一公开的 SAS 多步骤编排入口，支持条件、`inputs.from` 上游依赖、状态绑定、显式/默认验收、`--target` 范围持久化，并在预检拒绝偏离 schema 的无效输入。
- `workflow --help` 只显示简短用途/输入/命令/示例；与官方 Job Flow（负责已部署作业编排、触发与调度，本 CLI 不创建作业定义或定时器）的区别集中在双语文档和 Skill 中说明。
- 默认 QC 会让“已完成但日志含 SAS ERROR”的作业失败；`--qc off` 恢复只记录诊断。
- `job cancel` 更新状态（`PUT .../state?value=canceled`），不再 DELETE 作业记录。
- `session cleanup` 默认只预览；只有 `--apply` 会删除，`--dry-run=false` 单独使用会报错。活跃 session、其他用户的 session 和归属不可核验的 session 会跳过。
- 存在多个可见 Compute context 且未指定时，`run` 和 `workflow run` 停止并列出候选，不再取第一项。
- 顶层 `reports` 命令改为 `va`；资源名仍为 `report`。
- `--artifact-dir` 现在要求新目录或空目录，并加独占锁。
- `auth status` 区分 `ready` 与 `remoteVerified`；缺少 endpoint 或凭证返回非零。
- `va` 模板换表需要 `originalDataSource`，使用 `changeData`，并拒绝 `pages`/`objects`。

## 目标环境验收矩阵

以下能力已用本地 HTTP 契约做单元测试，但仍需在目标 SAS Viya 版本、许可证和权限下验收：

| 领域 | 本地已验证 | 待在目标环境验证 |
| --- | --- | --- |
| 官方 `sas-viya` 缓存 | 宽容解析、profile、过期、只读、错配测试 | 已安装官方 CLI 版本的实际路径与格式 |
| Compute context/session | 优先级、歧义、成对校验、session 复用 | 部署是否暴露 session→context 链接 |
| Compute log/listing | typed 行类型、分页、回退、空/缺失/部分、重复/错位/短页/中断 | 目标 Compute 版本的媒体类型与分页行为 |
| Job Execution | request 提交、request 版本快照、状态更新、`logLocation`、同源、有界等待失败、明显 HTML/JSON 错误日志保守拒绝；候选 SDK 在临时 `go.work` 下的有界媒体类型/状态读取 | 目标版本的 provider 日志媒体类型与异步行为；固定 SDK v1.1.0 仍缺少媒体类型元数据 |
| Batch | returnCode、默认独立 SAS log 发现、缺失/歧义导致正式交付失败并保留 file set、`--rem-log-path` 绝对/裸路径语义及映射/引用收集、v1/v2 字段隔离、适配器预检拒绝、隐藏旧 NAS 标志与历史恢复、`batch collect --log-file` 仅选择、超时保留、checkpoint ID、响应丢失不重试、项目/NAS 路径解析（mock） | Batch REST v1/v2 原生 `logFile`/`listFile`/`outputDir` 落点、权限/lockdown、默认 file set 日志布局、Pod 日志映射收集、NAS 程序启动支持、上传程序/读 NAS Raw/写 NAS TFL/独立 SAS log 混合交接 |
| 单文件 Workflow（唯一公开的多步骤入口） | 串行/扇出汇聚/独立 QC、`depends` 成功条件、`.Failed` 分支触发/按设计未触发（`skipped`）、上游未知阻断、`inputs.from` 自动依赖及一致成功/交接规则、条件/输入/产物缺失阻断且独立分支继续、跳过分支默认验收 vs 显式验收失败、无可信存在性引用拒绝、含无 root 链的状态三元组绑定与共享 session 清旧值、SAS 名称/大小写冲突校验、重复键/非字符串变量预检拒绝、`--target` 范围/验收持久化与不依赖原 YAML 的恢复、部分执行 vs 跳过分支恢复、目录 `DLCREATEDIR`/可写探针/失败标记/选项恢复、`deliver: local` 与仅核验分离及写出失败、Compute 文件完整路径/父目录+名字身份校验 | 真实 Viya 单文件整套交付、QC 目标步骤重跑、SAS 端 status 绑定、真实 SAS `DLCREATEDIR`/文件占位/不可写目录行为、真实 ODS/QC 负例与真实 Compute 文件接口/lockdown |
| 项目/NAS 映射与数据发现 | Windows 盘符/UNC/Linux NFS 按路径段 client↔Pod 映射、嵌套根、边界、符号链接、空格/`+`/非 ASCII、冲突、无挂载引用、无记录行 CSV/XLSX 发现 | 真实 SMB/NFS 挂载语义、Windows 大小写行为、授权环境上的 SAS `sas7bdat` 探查 |
| 运行记录与恢复 | POST 前 `submitting` 持久化、明确拒绝/未知区分、POST 后杀进程、ID 持久化、缺 endpoint/错后端零请求校验、运行中/失败证据完整/不完整恢复、SYSCC 与策略复用及旧记录不伪造 QC、逐节点日志落盘与 `--include-output`、NAS 原哈希比较/首次读取区分、写盘失败、历史 NAS 日志记录恢复、Workflow 记录与 workflow 文件身份校验、仅核验不落盘/`deliver: local` 恢复/哈希变化双观测、候选 SDK Compute 文件读取/恢复、恢复无第二次 POST | 真实保留 session/file set 的恢复与目标端点身份 |
| 结果契约 | run/workflow/Batch/job/recover/project 的 JSON schema 与真实 mock 输出校验，含 `source`、`logDiscovery`、`reference`/`ambiguous` 证据、`deliveryStatus`/`deliveryPath`/`sourceSessionId`、`recoveredPath`；预检失败 JSON | 部署相关额外媒体/错误字段 |
| REST `api` | 方法推断/覆盖、查询编码与顺序、网关前缀与 OAuth/服务同规范化 base URL、JSON 字段类型/冲突、二进制/文件/stdin 流式传输、include/silent 响应头过滤、profile/CA/OAuth 复用、OAuth 与服务重定向拒绝、分页链接来源/循环/上限/部分输出、仅真实 TTY 的整条输出流防护（含跨块 UTF-8、格式化/响应头与管道/文件/空设备字节保真）、silent 正文读取失败与流式错误区分、401/403 正文失败保留退出码、本地标准状态诊断、内置 `--jq` 超时/取消与按数值判断的 `--template` 数字规则、退出码、本地 HTTP/TLS/PTY mock | 目标部署的 Viya 媒体类型与集合 `links` 形态、服务重定向/授权行为及接口权限 |
| 合成研究 | 实际 CSV/XLSX 快照、期望 cells、SAP 4 受试者/8 访视；workflow 示例绑定 table/listing/cells，`qc.sas` 独立重算表格分母与 listing cells、比较实际 cells 并写出带 PASS/FAIL 结论的 `qc-result.csv`；分母来源与 Raw demographics 一致；Go 期望文件校验仅作辅助 | 真实 SAS 执行 ODS 和 QC 程序（含分母/访视值/缺失值篡改负例与生成的 `qc-result.csv`）、ODS 视觉复核、与官方 `sas-viya` 执行同一合成任务的对比 |
| Windows | CI 构建/vet/单测及路径/挂载单测 | 实机安装与映射盘运行（部署验收；本地交叉编译不等于原生 CI） |
| Studio 代码导出 | 请求/响应契约、空代码拒绝、不执行 | `getGeneratedCode` 可用性、路径语义、读取会话副作用 |
| VA 模板创建 | 原子 `changeData` 派生、结构化绑定读回、文件夹/ID/参数核对 | 报表操作支持、参数可观测性、预览/PDF 异步 |
| Skill 安装 | 文件、幂等、冲突、OpenCode 布局 | 用户实际 OpenCode 版本的发现行为 |

## 合成数据演练

以下顺序用于目标环境；所有路径均为本地合成产物，不得出现真实租户 URL、token 或研究数据。仓库示例真正读取 `examples/raw/visits_2026-01-01.csv` 与 `demographics_2026-01-01.xlsx`，产出 ODS TFL 与同源结构化 cells；独立 SAS `qc.sas` 从 Raw demographics 重算表格分组分母、从 Raw visits 重算 listing cells，核对 4 个不同受试者、8 条访视，与实际 table/listing cells 比较；篡改一个分母、一个访视值或缺失值必须失败。Go 对 `examples/expected/` 的校验只作辅助，不能替代执行 SAS。自动检查只覆盖计数和结构化 cells；SAP 解释、ODS 版式和最终批准仍需人工复核。

```bash
# 人工终端完成官方登录后只读检查
sas-viya --profile clinical auth loginCode
viya-cli auth status --profile clinical
viya-cli project check --file examples/project.yaml \
  --mount shared=/mnt/sas/project/cm000/00000/demo -o json

viya-cli compute contexts -o json

# 离线预检单文件整套交付（零远端请求）
viya-cli workflow check --file examples/workflow.yaml \
  --mount root=/mnt/sas/project/cm000/00000/demo -o json
viya-cli workflow run --file examples/workflow.yaml \
  --mount root=/mnt/sas/project/cm000/00000/demo \
  --artifact-dir ./artifacts/workflow-001 -o json

# 负例：失败程序是证据，不是通过
viya-cli run --file examples/sas/negative-error.sas \
  --artifact-dir ./artifacts/run-001 -o json

# 修正后必须换新目录重跑
viya-cli run --file examples/sas/negative-error.sas \
  --artifact-dir ./artifacts/run-002 --qc strict -o json

# 只重跑目标步骤 QC；check/记录/恢复保持同一选择范围与生效验收项
viya-cli workflow run --file examples/workflow.yaml --target qc \
  --mount root=/mnt/sas/project/cm000/00000/demo \
  --artifact-dir ./artifacts/qc-001 -o json

# 本地等待超时后只读恢复：同环境，可换本机挂载，不重提也不派发新步骤
viya-cli recover --run-record ./artifacts/workflow-001 \
  --artifact-dir ./artifacts/workflow-001-recovery \
  --mount root=/mnt/sas/project/cm000/00000/demo -o json

# 正式 Batch 交付同样必须保全独立 SAS log
viya-cli batch run --file tlf.sas --context-name "SAS Batch" \
  --artifact-dir ./artifacts/tlf-001 \
  --expect-file output/ae.rtf --expect-file output/ae.pdf -o json
```

已部署 Flow 与 VA 报表：

```bash
viya-cli job requests --limit 20
viya-cli job execute --request-id <request-id> --artifact-dir ./artifacts/flow-001 -o json
viya-cli va plan --file examples/report.yaml --check -o json
viya-cli va create --file examples/report.yaml -o json
viya-cli va preview --id <new-report-id> --format png --out ./preview/report.png
```

本地超时后请用 `recover --run-record <dir>` 在同一目标环境恢复；`session evidence`、`job status/log`、`batch collect` 仍是按 ID 的人工入口，不绑定原环境。预览返回 `pending` 时记录作业引用，不得宣称报表已验收。最终 TLF QC 与递交批准仍由人工和组织负责。

## 示例

只使用合成数据。仓库中不得出现真实租户 URL、凭证、研究数据或生产日志。

- `examples/workflow.yaml`：单文件合成交付 Workflow，含可选研究元数据、输入快照、table/listing/cells 交接、独立 `qc.sas` 生成 `qc-result.csv`、`deliver: local` ODS 产物和验收条件。
- `examples/project.yaml`：机器无关的存储根、引用、TFL Shell、运行默认值和复核规则。
- `examples/sap/syn-001-excerpt.md`：合成 SAP 摘录与分母规则。
- `examples/shells/`：Table 14.1.1 与 Listing 14.1.2 的合成 TFL Shell 摘录。
- `examples/raw/`：合成 Raw CSV 与 Excel（`.xlsx`）快照。
- `examples/expected/`：由 Raw 快照独立推导的结构化 cells 期望。
- `examples/macros/setup.sas`：合成共享宏模板。
- `examples/sas/`：菱形示例合成 SAS 程序及 `negative-error.sas` 负例。
- `examples/report.yaml`：Visual Analytics 模板 spec
- `workflow.schema.json`、`project.schema.json`、`report.schema.json`、`result.schema.json`：版本化输入与结果 schema
- `skills/clinical-stats/`：内嵌 Agent Skill 与 references

## 帮助与贡献

- **已安装但连不上？** 使用 `auth status -o json` 检查实际选中的 profile。`ready` 只表示本地就绪；确认目标后加 `--check`，查看 `remoteVerified`。见[登录指南](docs/install.md#4-connect-to-sas-viya)。
- **有多个 Compute context？** 使用同一 profile 运行 `compute contexts`，再显式指定 `--context-id` 或 `--context-name`。
- **需要帮助或发现缺陷？** 搜索或提交 [GitHub Issue](https://github.com/dingdayu/viya-cli/issues)，附 CLI 版本、系统平台及使用合成数据的脱敏复现。详见[贡献指南](CONTRIBUTING.md)。
- **准备贡献代码？** 从[贡献指南](CONTRIBUTING.md)和 [AGENTS.md](AGENTS.md) 开始；替用户操作已安装 CLI 的 Agent 请看 [SKILLS.md](SKILLS.md) 或紧凑索引 [llms.txt](llms.txt)。

项目采用 [MIT 许可证](LICENSE)。贡献与交流请遵循[行为准则](CODE_OF_CONDUCT.md)。
