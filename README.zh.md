# viya-cli

[![English docs](https://img.shields.io/badge/docs-English-blue)](README.md)

`viya-cli` 是面向临床试验统计编程的 SAS Viya 命令行工具。同一个二进制支持三类使用方式：

- **统计程序员**：在明确的 Viya 环境和 Compute context 中运行、调试 SAS 程序，保全日志、listing、ODS 文件和运行证据。
- **CI / 调度器**：从受管密钥注入凭证，以版本化机器可读结果、QC 门禁和不可覆盖的运行目录无人值守执行。
- **Agent**（例如通过 OpenCode 加载内置 `clinical-stats` Skill）：读取有界摘要、用保留的 ID 继续查询、规划和核验产物，不把“作业完成”当成 QC 通过。

CLI 复用 SDK `github.com/dingdayu/go-viya` 的 typed client、context、分页、结构化错误和同源链接校验。它不替代 SAS Studio 的 Flow 编辑与部署，也不替代 Viya Job Execution 的调度。

## 安装

**发布状态：** 独立 CLI 正在准备首个 RC。源码构建需要 go-viya `v1.1.0`，
以下下载命令在签名 RC 公开后可用。

从 [GitHub Releases](https://github.com/dingdayu/viya-cli/releases) 下载 Linux amd64 发布包。
在空目录中用 `gh` 下载，用 Cosign v3.0.5 验签并校验 SHA-256，再解压。以下以首个 RC 标签为例。

```bash
(
  set -eu
  tag=v1.0.0-rc.1
  archive="viya-cli_${tag}_linux_amd64.tar.gz"
  gh release download "$tag" --repo dingdayu/viya-cli \
    --pattern "$archive" --pattern "$archive.sha256" --pattern "$archive.sigstore.json"
  cosign verify-blob --bundle "$archive.sigstore.json" \
    --certificate-oidc-issuer https://token.actions.githubusercontent.com \
    --certificate-identity "https://github.com/dingdayu/viya-cli/.github/workflows/release.yml@refs/tags/$tag" \
    "$archive"
  test "$(sha256sum -- "$archive")" = "$(cat -- "$archive.sha256")"
  tar -xzf "$archive"
  ./viya-cli --version
  ./viya-cli skills install --project
)
```

CLI 标签可用后，也可以从源码安装：

```bash
GOWORK=off go install github.com/dingdayu/viya-cli@v1.0.0-rc.1
```

在源码工作树中用 `GOWORK=off go build .` 构建，需要已发布的 SDK v1.1.0。
草稿验收与恢复参见[发布手册](docs/release.md)。

## 认证与环境选择

人工使用应在自己的终端完成官方登录：

```bash
sas-viya auth login --profile clinical
viya-cli auth status --profile clinical
```

CI 应从受管密钥来源注入 token 或 client credentials。CLI 只读官方 `~/.sas` 缓存，不刷新、不修复、不注销，也不宣称支持 SSO 或自动刷新。

```bash
viya-cli auth status --profile clinical --check  # 一次只读身份请求
viya-cli auth status --profile clinical --sas-config-dir /managed/sas -o json
viya-cli --ca-cert /etc/pki/enterprise-ca.pem run --file program.sas
```

`auth status` 在本地校验 endpoint URL、CA 和凭证组，不发网络请求；分别报告 `configParseable`、`ready` 和 `remoteVerified`。缺少 endpoint 或凭证时配置可解析但未就绪，并返回非零认证退出码。`--check` 调用官方 `/identities/users/@currentUser`，不会把目录列表第一项当作当前用户，也不要求目录查询权限。只有 `remoteVerified=true` 才表示 token 已被远端接受。

endpoint 和认证来源按整组选择，不会把某个 profile 的缓存 token 发往另一个显式 endpoint。profile 缺失、多 profile 歧义、配置损坏、token 过期都会给出脱敏、可行动的错误。endpoint 与凭证都显式提供时不读取官方 `~/.sas` 缓存，无关坏缓存不能覆盖显式认证组。缓存 token 与 expiry 必须同源；legacy 布局的 token 不会借用官方 profile 的 expiry。password grant 是否可用取决于部署的 SAS Logon 配置。TLS 校验始终开启，`--ca-cert` 同时作用于 OAuth token 请求和 Viya API 调用。

只读发现 Compute context：

```bash
viya-cli compute contexts -o json
```

优先级为：flags、workflow 项目配置、用户配置、环境变量、profile。显式 `--context-name` 不会被低优先级 ID 覆盖。名称歧义时停止并列出候选；未指定且存在多个 context 时也停止，而不是取第一项。

## 命令选择

| 任务 | 命令 | 执行模型 |
| --- | --- | --- |
| 立即运行一个 SAS 程序 | `run` | Compute session 中的同步作业 |
| 运行 Git 管理的 SAS 步骤 | `workflow` | 本地 YAML/JSON 计划，每步一个 Compute 作业 |
| 提交临时异步代码 | `jobs submit` | Job Execution 服务 |
| 运行已部署的 Studio Flow | `jobs execute --request-id <id>` | 已持久化的 Job Execution request |
| 隔离 launcher + file set | `batch run` | Batch context、file set、STDOUT/STDERR/文件 |
| 恢复 Batch 文件 | `batch collect` | 读取现有 file set，不重提作业 |
| 恢复 Compute 证据 | `session evidence` | 按现有 session/job ID 读取，不重提作业 |
| 审阅 Studio 生成的代码 | `studio export-code` | 只写代码，不执行 |
| 从批准模板创建 dashboard | `reports plan` / `reports create` | Visual Analytics 报表操作 |
| 渲染 dashboard | `reports preview` | PNG/PDF，可指定对象范围 |

`run`/`workflow` 使用 Compute session；`jobs` 使用 Job Execution；`batch` 需要 Batch context 和 file set，不能共享 WORK 或宏；`reports` 写 Visual Analytics 报表，不是 ODS TLF 文件。

## 运行、QC 与证据

```bash
viya-cli run --file program.sas --artifact-dir ./artifacts/run-001 -o json
viya-cli run --file program.sas --qc strict --print-log
```

结果把执行、QC 和证据分开：

- `status`：`succeeded`、`warning`、`failed`、`canceled`、`timedOut`、`unknown`
- `qc.status`：`passed`、`failed`、`incomplete`、`not_run`
- `evidence.log.status`：`complete`、`partial`、`empty`、`missing`、`not_requested`
- `jobConditionKnown` 与 `syscc`：未知 SYSCC 不会伪装成 0
- `diagnostics`、`warnings`、`resume`、`artifactDir`、`errorCode`、`phase`

默认 QC 为 `errors`：Compute 作业即使 `completed`，日志含 SAS `ERROR` 也失败。`--qc warnings`（或兼容的 `--fail-on-warning`）对 WARNING 也失败；远端 warning（SYSCC=1 或 Compute warning 状态）遵循同一门禁：`errors` 记录但不失败，`warnings`/`strict` 失败。`--qc strict` 还要求完整日志证据和实际返回的 `jobConditionCode`；缺失的 SYSCC 是 unknown，不是 0。`--qc off` 只记录诊断、不做门禁。

日志优先按官方 typed collection 分页读取，并验证 text 回退。官方 `type:error`/`type:warning` 行即使文本没有 `ERROR`/`WARNING` 前缀也会被诊断；文本回退单独解析前缀。重复、错位、短页、中断或不支持的媒体类型返回 partial/missing，不会标 complete。结果区分空、缺失、部分和完整；缺失、空或截断的必要日志不能通过严格 QC。JSON 默认不内嵌原始日志/listing，需要时加 `--include-output`；文本模式需要完整输出时用 `--print-log`。

`--artifact-dir` 必须是新目录或空目录。CLI 创建唯一运行目录、加独占锁，拒绝并行或复用输出。失败运行仍保留程序、已采集证据、result、manifest 和 ID。`manifest.json` 记录 schema 版本、运行 ID、实际 context、session/job ID、相对路径、SHA-256、证据状态、QC 和错误。缺失日志记录为 missing，不会写成空但“完整”的日志。哈希用于内容校验，不是防篡改审计系统或监管放行证明。

## Batch 与预期 ODS 文件

```bash
viya-cli batch run --file tlf.sas --context-name "SAS Batch" \
  --artifact-dir ./artifacts/tlf-001 \
  --expect-file output/ae.rtf --expect-file output/ae.pdf -o json
```

SAS 程序负责通过 ODS 生成 RTF/PDF；CLI 负责从 Batch file set 收集声明文件、核对名称/大小/哈希并记录来源 job。结果分别表示 SAS 执行（`status`）与 `deliverables`（`collected`、`missing`、`unreadable`、`incomplete`、`unsupported`）。作业可能仍在运行、等待超时或状态未知时保留 file set；预期文件未收齐前也不清理。作业完成但文件缺失不等于交付成功。`--expect-file` 必须配合 `--artifact-dir`，重复文件名会在提交前被拒绝。收集遵循 `--timeout`，使用有界流式写入；HTML 错误页、截断响应和无效 RTF/PDF 不会被标为 collected，并保留 file set 与恢复 ID。`batch run` 默认不把 STDOUT/STDERR 放进 JSON，需要时加 `--include-output`。

本地超时或中断后，可用已记录的 file set/job ID 恢复收集而不重提作业：

```bash
viya-cli batch collect --file-set fs-123 --job job-123 \
  --artifact-dir ./artifacts/tlf-001-recovery \
  --expect-file output/ae.rtf --expect-file output/ae.pdf -o json
```

`batch collect` 只读取 file set，不创建作业、不删除 file set，也不声称原运行成功。不要假定远端文件会自动出现在 Viya Files Service。

## Workflow 计划

```bash
viya-cli workflow validate --file workflow.yaml   # 仅语法/schema
viya-cli workflow check --file workflow.yaml      # 引用文件、路径、输出冲突
viya-cli workflow run --file workflow.yaml --artifact-dir ./artifacts/wf-001 -o json
```

`workflow` 是 Git 管理的本地 Compute 计划，不是 Studio Flow。串行步骤默认共享 session；隔离的并行分支各自创建 session。共享 session 共享 WORK 和宏。输出路径不得越过计划目录、不得已存在，也不能由两个步骤声明同一路径。顶层 `outputs` 声明的是必需远端文件；由于 Compute/workflow 收集通道尚未验证，交付状态为 `unsupported` 且命令返回非零，不会声称已收齐。需要可核验的 ODS 交付时使用 `batch run --expect-file`。本地等待中断时 workflow 保留 session 并报告 ID，可稍后用 `session evidence` 读取日志和 listing，不会重提作业。

## Studio Flow 与代码审阅

```bash
viya-cli jobs requests --limit 20
viya-cli jobs execute --request-id <id> --artifact-dir ./artifacts/flow-001 -o json
```

`jobs execute` 使用官方“提交指定 job request”操作，记录 request ID、版本/修改时间、实际 job ID、日志证据和制品。它不会提交内联代码、按名称取第一个 request、替换 request 或重新部署 Flow。修改原 `.flw` 后必须在 Studio 重新部署，本命令才能看到新版本。

```bash
viya-cli studio export-code --source content \
  --path "/Users/me/flow.flw" --media-type application/vnd.sas.dataflow \
  --out ./review/generated.sas
```

`studio export-code` 只把生成的 SAS 写到用户指定位置，不执行、不部署、不修改源 Flow。生成代码适合审阅和排错；换 context、session 或外部依赖后重新执行可能与原 Flow 不等价。

## Visual Analytics dashboard

```bash
viya-cli reports plan --file dashboard.yaml -o json     # 零写入
viya-cli reports create --file dashboard.yaml -o json
viya-cli reports preview --id <report-id> --format png --out ./preview/dashboard.png
```

`plan` 解析版本化声明式 spec，输出目标目录、数据源、参数、对象计划、写入项和能力边界；默认不发起 HTTP 请求。`plan --check` 追加有界的只读预检：模板、模板原始数据源、目标文件夹和替换 CAS 表。模板模式拒绝 `pages`/`objects`，不会静默忽略；换表时必须提供 `originalDataSource`。

`create` 以 `resultNameConflict=abort` 从批准模板派生新报表，并在同一个报表操作请求中用 `changeData` 把声明的原始源替换为新源，目标目录不会先暴露仍绑定旧源的副本。随后读回报表元数据和结构化内容，逐项核对实际 report ID、名称、文件夹、CAS server/library/table 和参数值。表名只出现在标题、同名异库、残留模板源或返回错误 report ID 都不算 verified。报表已创建但绑定未核验时返回 `partial`、report ID 和恢复说明，绝不报告“已验证可用”。

从零创建只支持批准的汇总表和 `barChart`、`pieChart`、`listTable` 对象；其他类型明确返回能力边界。`reports preview` 支持 PNG/PDF 和可选对象标签。筛选不支持时直接失败，不会悄悄回退到整份报表或无过滤导出。同源异步导出会返回 `pending` 和作业位置且不写文件；只有 PNG 结构完整并完成有界下载后才可能视为渲染成功；持久化 metadata/content 无法核验时保持 unverified。VA dashboard 是运营/QC 产物，与 SAS ODS 生成的正式 TLF 分开。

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

- 文本是有界的人类摘要：状态、QC、诊断、ID、制品位置和警告。`--print-log` 打印完整日志/listing。
- `-o json` 是稳定机器接口；`schemaVersion` 版本化，允许新增字段。
- 不能只看 `ok`。同时检查 `status`、`qc.status`、`evidence.*.status`、`deliverables`、`errorCode`、`phase`。
- 退出码：0 通过，1 一般失败，2 用法/预检，3 认证，4 QC 门禁，5 制品/证据。
- 原始文件流（例如 `files download`）不是结构化 JSON 结果。

## 迁移说明

- `run` 文本输出改为摘要；需要旧的完整日志/listing 流请用 `--print-log`。JSON 仅在 `--include-output` 时包含原始文本。
- `batch run` JSON 默认不含 STDOUT/STDERR；需要时加 `--include-output`。恢复收集使用 `batch collect`，不重提作业。
- 默认 QC 会让“已完成但日志含 SAS ERROR”的作业失败；`--qc off` 恢复只记录诊断。
- `jobs cancel` 改为更新状态（`PUT .../state?value=canceled`），不再 DELETE 作业记录。
- `session cleanup` 默认只预览；只有 `--apply` 会删除，`--dry-run=false` 单独使用会报错。活跃 session、其他用户的 session 和归属不可核验的 session 会跳过。
- 存在多个可见 Compute context 且未指定时，`run`/`workflow` 停止并列出候选，不再取第一项。
- `--artifact-dir` 现在要求新目录或空目录，并加独占锁。
- `auth status` 区分 `ready` 与 `remoteVerified`；缺少 endpoint 或凭证返回非零。
- `reports` 模板换表需要 `originalDataSource`，使用 `changeData`，并拒绝 `pages`/`objects`。

## 目标环境验收矩阵

以下能力已用本地 HTTP 契约做单元测试，但仍需在目标 SAS Viya 版本、许可证和权限下验收：

| 领域 | 本地已验证 | 待在目标环境验证 |
| --- | --- | --- |
| 官方 `sas-viya` 缓存 | 宽容解析、profile、过期、只读、错配测试 | 已安装官方 CLI 版本的实际路径与格式 |
| Compute context/session | 优先级、歧义、成对校验、session 复用 | 部署是否暴露 session→context 链接 |
| Compute log/listing | typed 行类型、分页、回退、空/缺失/部分、重复/错位/短页/中断 | 目标 Compute 版本的媒体类型与分页行为 |
| Job Execution | request 提交、request 版本快照、状态更新、`logLocation`、同源、有界等待失败 | provider 日志媒体类型与异步行为 |
| Batch | returnCode 存在性、超时不清理、预期文件收集、`batch collect` 恢复 | file set 输出布局与权限 |
| Studio 代码导出 | 请求/响应契约、空代码拒绝、不执行 | `getGeneratedCode` 可用性、路径语义、读取会话副作用 |
| VA 模板创建 | 原子 `changeData` 派生、结构化绑定读回、文件夹/ID/参数核对 | 报表操作支持、参数可观测性、预览/PDF 异步 |
| Skill 安装 | 文件、幂等、冲突、OpenCode 布局 | 用户实际 OpenCode 版本的发现行为 |

## 合成数据演练

以下顺序用于目标环境；所有路径均为本地合成产物，不得出现真实租户 URL、token 或研究数据。

```bash
sas-viya auth login --profile clinical
viya-cli auth status --profile clinical
viya-cli compute contexts -o json

# 失败程序是证据，不是通过
viya-cli run --file program.sas --artifact-dir ./artifacts/run-001 -o json

# 修正后换新目录重跑
viya-cli run --file program.sas --artifact-dir ./artifacts/run-002 --qc strict -o json

# Batch 生成并收集 ODS TLF
viya-cli batch run --file tlf.sas --context-name "SAS Batch" \
  --artifact-dir ./artifacts/tlf-001 \
  --expect-file output/ae.rtf --expect-file output/ae.pdf -o json
```

已部署 Flow 与 dashboard：

```bash
viya-cli jobs requests --limit 20
viya-cli jobs execute --request-id <request-id> --artifact-dir ./artifacts/flow-001 -o json
viya-cli reports plan --file examples/dashboard.yaml --check -o json
viya-cli reports create --file examples/dashboard.yaml -o json
viya-cli reports preview --id <new-report-id> --format png --out ./preview/dashboard.png
```

本地超时后用保留的 ID 走 `session evidence`、`jobs status/log` 或 `batch collect`，不要重提作业。预览返回 `pending` 时记录作业引用，不得宣称 dashboard 已验收。最终 TLF QC 与递交批准仍由人工和组织负责。

## 示例

只使用合成数据。仓库中不得出现真实租户 URL、凭证、研究数据或生产日志。

- `examples/workflow.yaml`、`examples/workflow.json`：Compute workflow 计划
- `examples/dashboard.yaml`：Visual Analytics 模板 spec
- `report.schema.json`：dashboard spec schema
- `workflow.schema.json`、`workflow-user.schema.json`：workflow schema
- `skills/clinical-stats/`：内嵌 Agent Skill 与 references

Agent 工作流见 [SKILLS.md](SKILLS.md)，紧凑索引见 [llms.txt](llms.txt)。
