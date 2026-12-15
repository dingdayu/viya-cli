---
description: 重构 viya-cli 的临床 SAS 调试、共享 NAS、TFL 交付与 Agent 上手流程
agent: general
model: litellm/DeepSeek-V4.1-Flash
subagent: true
---

# Goal：让统计程序员和 Agent 在 Windows/Linux 上完成 SAS 调试到 TFL 交付

在当前仓库实现、测试并交付可运行的改动。先读仓库说明、代码和测试，保护用户已有改动；先定存储、执行和结果契约，再实施。真实 Viya 不可用时，完成本地实现与契约测试，明确列出部署验收项，不以 mock 通过代替实测。

## 1. 共享 NAS：本机有无挂载，都能运行

Studio Compute 和 Batch pod 都可能挂载 `/pubdata`。同一项目在 SAS 端是 `/pubdata/project/cmxxx/xxxxx/`，Windows 可能通过 `K:/project/cmxxx/xxxxx/` 或 UNC 访问，Linux 可能是 `/mnt/sas/project/cmxxx/xxxxx/`，客户端也可能无挂载。

- 分开表达 **程序来源、SAS 运行端读写位置、CLI 收集来源及目的地**。共享项目配置保存逻辑存储名、服务器根和相对路径，机器配置/flag 保存 SMB/NFS 映射。按路径段映射，不在 SAS 代码里注入本机绝对路径；无映射时不把 `/pubdata` 当成本地路径探测。不要根据字符串外观猜文件所属命名空间。
- 已有 `.sas` 保留其路径初始化、`%include` 和写出逻辑；临时代码可显式绑定项目根、已批准输入和本次输出目录。明确本地文件/stdin 与 NAS 上已有程序两种来源，不自动改写 SAS 正文或重复初始化。记录实际提交的代码或可验证的远端版本；远端只拿到引用时不得伪造内容哈希。
- 支持 NAS 和 Batch file set 混用，例如上传程序、从 NAS 读取 SAS Raw/Excel、TFL 写入 NAS、SAS log 保留在 file set。不默认上传原始数据。当前 Batch 提交流程总创建 file set 并上传程序，发送版本 1；[Batch CLI](https://documentation.sas.com/doc/en/pgmsascdc/v_075/gsub/p10gm7sg1m9k8dn1lvh0an2cic08.htm) 的远端程序路径和 [Batch REST](https://developer.sas.com/rest-apis/batch-v4/createJob) 的 v2 LOG/LIST/outputDir 需按实际接口和部署验证。不可传空 `fileSetId` 规避 SDK 契约；必要时使用明确选择且已验证的官方 CLI 适配，不静默换后端。
- 有本机挂载时从映射路径验证/收集声明产物；无挂载时允许 pod 正常读写并返回远端引用。按部署验收可用的字节核验通道，例如明确声明的 file set，或同一授权环境的 [Compute 文件接口](https://developer.sas.com/rest-apis/compute-v22/getFileContentFromSystem)。区分已核验、仅有引用、缺失、读取失败和不支持。正式交付要求字节核验时，仅有引用不能通过；恢复沿用原运行引用，不重提 SAS。
- 默认用本次运行独有的产物目录；不能把同名旧文件认作本次产物。对路径边界、Windows 盘符/UNC/大小写别名、链接、冲突和并发写入做测试。CLI 收集必须排他、无覆盖；已提交 SAS 的远端写入仍由代码与 Viya 权限决定。

## 2. 用新 `compute plan` 替代旧 `workflow`

删除旧命令、解析器、schema、用户配置自动发现、YAML/JSON 示例和相关说明，无别名或隐式迁移。保留 SAS Studio Flow、官方 Job Flow 和 GitHub Actions workflow 的正常引用。

- 新建同构 YAML/JSON 的版本化 schema，例如 `kind: compute-plan`、`version: 1`、`maxParallel`、`tasks`。借鉴 [Argo DAG](https://argo-workflows.readthedocs.io/en/latest/walk-through/dag/) 的显式依赖：稳定节点 `id`、`needs`、命名输入与产物引用。交付一个 `prepare → {table, listing} → qc` 的菱形示例；分支以持久化数据交接。不要复制 Argo 的运行时、模板语言、循环、条件表达式或自动重试，也不通过数组顺序或碰巧同名的路径推断依赖。首版 DAG 只编排 Compute；Batch 独立执行，共享项目配置和证据契约。
- 默认隔离 Compute session；需要传递 `WORK` 或宏时使用显式共享会话组，组内有确定依赖顺序，同一 session 只允许一个在途作业。`compute plan check` 默认离线，无鉴权、无网络、无写入，输出解析后的图、会话、程序、落点与能力限制。若另设 `validate`，其范围与 schema 一致。`run` 复用预检，在远端变更前拒绝环、未知引用、重复 ID、输出冲突和已知不支持的必需交付。失败阻断依赖节点，独立分支按约定继续；取消后停止派发，保留已提交 ID，不把本地停止等待当成远端已取消。

## 3. 三个核心交付：项目入口、结果恢复、合成闭环

1. **项目清单。** 关联方案/SAP 版本与条款、TFL 编号与 Shell、程序与宏、Raw 快照引用、运行配置、预期产物和复核规则。清单不含机器配置、凭证或研究原始数据。数据发现默认返回字段、标签、类型和受控汇总；行级预览必须显式启用。保留根 `run` 作为调试首选，`batch run/collect` 作为隔离执行与交付首选。
2. **版本化 JSON 与恢复。** 主路径成功/失败输出单一结构化对象；分开记录是否受理、远端执行、日志门禁、证据、交付来源和独立复核。收到远端 ID 后尽快持久化；提交不确定时不自动重试。恢复绑定原环境与 ID，默认只读查询和收集。修复 `SYSCC=4` 被误判为失败，与 Batch `returnCode` 分开；修复 `--print-log` 在失败时不显示日志，并区分诊断日志行与已验证源码行。Batch 按远端 job/file set 关联核验来源、保全独立 SAS log，不能以 STDOUT/STDERR 代替。必要证据未收齐、执行未确认终止或写盘失败时保留自建远端资源；调用者提供的资源不由 CLI 自动清理。
3. **合成验收。** 提供 SAP 摘录、TFL Shell、SAS Raw/Excel 样例、代码模板和新计划。走通：预检 → 定位一个 SAS 错误 → 修正 → 生成 ODS TFL → 保全日志和来源 → 独立核对分母或单元格 → 人工复核。模拟本地等待超时后只读恢复；覆盖 Windows 有映射、Linux 有映射及无本地挂载。

## 4. 命名与官方插件取舍

- 把 `reports` 的顶层命令改为单词 **`va`**；帮助第一句写明 “SAS Visual Analytics reports”。保留有用的模板预检、创建、绑定验证与预览；资源、标识符与 JSON 仍叫 report / `reportId`，例如 `viya-cli va preview --id <report-id>`。SAS [VA 文档](https://documentation.sas.com/api/docsets/vareports/8.4/content/vareports.pdf?locale=en) 用 dashboard 描述一种报表呈现，[Reports REST API](https://developer.sas.com/rest-apis/reports/getReport) 的资源则是 report。`Dashboard` 也用于 [Environment Manager](https://documentation.sas.com/doc/ru/calcdc/3.5/evfun/n0cnheqhqvffd3n1ffay172to69k.htm) 和 [SAS BI Dashboard](https://support.sas.com/en/software/bi-dashboard-support.html)。因此 dashboard 只作业务描述，不作命令名或新资源类型。VA 与正式 ODS TFL 分开；异步预览未续收时保留 `pending` 和真实恢复引用。
- 用单数 `job` 对齐 `sas-viya job`；区分 definition、request、flow 与实际运行。优先已有 request 的发现、按明确 ID 执行、状态与日志/证据恢复。Studio `.flw` 导出仍由 `studio` 提供，官方 Job Flow 的创建与调度留给 `sas-viya`。只读 definition/flow 查询有真实需求及可验证接口才加入；不将 `Internal-Use Only` 当稳定兼容承诺。
- `folders` 只考虑 SAS Content 中程序或 `.flw` 的只读发现，可直接指向官方 `folders show/list-members`。SAS Content 不等于 NAS。`listdata` 是 Intelligent Decisioning 高级列表，不是临床数据浏览器。不扩建管理、迁移、AutoML 或模型功能。

## 5. 安装和认证：Agent 做机械操作，用户在受控界面授权

- README 保留一段可复制的短提示词，引导 Agent 到唯一的[安装与登录指南](https://github.com/dingdayu/viya-cli/blob/main/docs/install.md)。同步更新指南和 Skill：先探测 OS/架构、实际二进制路径及版本；缺失时在当前用户目录安装；升级必须显式请求，按同样流程验签和校验后替换并复查实际 PATH 命中。公开支持的平台用固定版本签名资产；无对应资产时，只在已有合适 Go 工具链且来源已确认时走受信源码构建。不要把草稿、CI 产物、浮动分支或源码构建说成签名发布包。Windows 增加实机 CI、安装说明；不破坏现有 Linux 签名发布流程。
- 先做离线 `auth status -o json`；只有在用户已确认目标 profile/endpoint 且确实需要访问 Viya 时再做远端检查。个人用户优先复用同一机器/用户的官方 `sas-viya` 登录缓存。没有或已过期时，Agent 返回明确的交接状态，给出对应 profile 的官方 `auth loginCode`（部署支持时）或 `auth login`。用户在自己的终端和可信浏览器完成授权、MFA 或输入一次性 code；Agent 不读取或代输密码、授权码，也不打开浏览器收集表单。完成后用原 profile 复查，不去试其他 profile 或租户。
- 给无 TTY 的 Agent/CI 做无提示路径：通过受管环境注入端点与 bearer token，或经部署批准的 client credentials。支持受限等待、可区分的退出原因和下一步（如缺配置、需要用户授权、已过期、拒绝、超时）。把认证成功与当前主体有权访问 Compute/Batch/NAS 分开验证。保持环境、凭证与 CA 成组，TLS 始终校验，不写官方缓存、不把密钥塞进命令参数、输出、提示词或工作目录。优先让 Agent 自动发现、检查、交接并续接，不发明无人工确认的 SSO、device grant 或 refresh；新增登录编排时复用官方已验证流程，对不可用的交互明确降级。

## 6. 实施顺序与验收

1. 保留根 Go 入口、`go install` 和现有 Skill embed。先固定路径、计划和结果的公共类型，再把纯 DAG/路径逻辑拆到 `internal/`，后端适配保持独立。不要同轮迁移整个根入口。
2. 有委派权限时，将纯 DAG/schema、Batch/NAS、Compute 适配和只读审阅交给不同 KNY 子代理；必要时用独立工作树。若当前是不能再委派的子代理，则按同一顺序执行。一个集成者负责 `commands.go`、`context.go`、`result.go`、`artifacts.go` 和混合测试；不要并发修改公共契约。旧实现删除前，迁出 Batch/Job 仍使用的 `artifactRunID` 等共享逻辑。
3. 同步双语 README、安装指南、`SKILLS.md`、内嵌 Skill、`llms.txt`、新 schema、示例和发布 smoke；不写真实研究数据、凭证或生产日志。跑 `go test ./...`、`go vet ./...` 和相关并发测试的竞态检查。验证路径映射、无挂载、混合存储、错误预检零提交、共享 WORK、旧产物和错误 job/file set 拒收、`SYSCC` warning、断线不重提、移除旧命令、登录失败状态与无提示认证。将 Windows 实机及真实 Viya 的权限/lockdown、Batch 请求版本、实际输出位置与无挂载收集列入部署验收矩阵。
