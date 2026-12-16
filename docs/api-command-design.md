# `viya-cli api` 子命令设计

状态：待审阅。本文是设计提案，示例中的命令尚未实现。

## 1. 定位与范围

`viya-cli api <endpoint>` 使用当前 SAS Viya 配置执行认证后的 REST 请求。它适用于现有子命令尚未覆盖的服务接口，也适用于查看响应头、测试 Viya 媒体类型，以及用管道处理原始响应。`run`、`workflow`、`compute plan` 等仍是执行和交付临床任务的入口：`api` 的成功只表示 HTTP 请求与所选输出模式成功，不代表 SAS 作业已完成、QC 已通过或已产生交付证据。

参考 [`gh api` 手册](https://cli.github.com/manual/gh_api) 及上游的[命令实现](https://github.com/cli/cli/blob/trunk/pkg/cmd/api/api.go)和[字段解析](https://github.com/cli/cli/blob/trunk/pkg/cmd/api/fields.go)：沿用方法推断、字段与原始请求体分离、分页和输出管道的交互方式；按照 [SAS Viya REST 使用说明](https://developer.sas.com/docs/rest-apis/getting-started/usage-notes)适配集合分页和媒体类型。GitHub 专用的 GraphQL、仓库占位符和 `--preview` 不进入设计。首版不提供响应缓存或请求/响应转储；查看协议元数据使用 `--include`。

## 2. 命令契约

| 参数 | 行为 |
| --- | --- |
| `<endpoint>` | 一个 Viya 服务路径，可带查询串，前导 `/` 可省略。保留合法的百分号编码。不接受完整 URL、`//host`、片段或路径穿越。 |
| `-X, --method METHOD` | 支持 `GET`、`HEAD`、`POST`、`PUT`、`PATCH`、`DELETE`、`OPTIONS`，输入规范化为大写。无字段或原始请求体时默认 `GET`，否则默认 `POST`；显式方法优先。 |
| `-H, --header 'Name: value'` | 可重复；按第一个冒号拆分，用于 `Accept`、`Accept-Item`、`Content-Type`、`If-Match` 等。默认 `Accept: */*`，用户可覆盖。拒绝换行、非法名称及对 `Authorization`、`Proxy-Authorization`、`Host`、`Cookie`、`Content-Length`、`Transfer-Encoding` 等认证、路由或传输头的覆盖。 |
| `-f, --raw-field key=value` | 可重复；值始终是字符串，允许空串及值内的 `=`。 |
| `-F, --field key=value` | 可重复；`true`、`false`、`null` 和合法的 JSON 整数转换成相应 JSON 类型，保留整数精度；其余为字符串。`@file` 或 `@-` 读取文本值，不再自动转换类型。要求 UTF-8；任意字节用 `--input`。 |
| `--input FILE` / `--input -` | 文件或 stdin 作为完整请求体，流式发送。显式 `GET` 或 `HEAD` 不允许请求体。stdin 在一次命令中只能被一个 `--input -` 或 `-F key=@-` 使用。 |
| `-i, --include` | 在响应体前输出 HTTP 状态行、响应头和空行；`Set-Cookie`、`Authorization`、`Proxy-Authorization` 等敏感值不输出。该模式用于检查响应，不能当作纯 JSON 或二进制内容读取。 |
| `--silent` | 抑制响应体，保留错误和退出码；可与 `--include` 组合，只看状态行和响应头。 |
| `--paginate`、`--slurp`、`--max-pages N` | 分页仅用于 GET。`--slurp` 将各页包进外层数组；`--max-pages` 默认 1000，零和负数无效，只能随 `--paginate` 使用。详见第 4 节。 |
| `-q, --jq EXPR` / `-t, --template FORMAT` | 后续阶段：对 JSON 做 jq 筛选或 Go 模板格式化；首版可以直接接外部 `jq`。 |

认证、CA 和超时参数沿用现有约定：`--profile`、`--base-url`、`--access-token`、`--client-id`、`--client-secret`、`--username`、`--password`、`--sas-config-dir`、`--ca-cert`、`--no-official-cache`、`--timeout`。`api` 不注册 `--output/-o`；stdout 的数据格式由服务响应和上述显式选项决定。

### 字段落点与编码

| 组合 | 查询参数 | 请求体 |
| --- | --- | --- |
| 无字段、无 `--input` | 路径已有查询串 | 无 |
| 显式 `GET` / `HEAD` + 字段 | 路径已有查询串，再追加字段 | 无 |
| 非 `GET` / `HEAD` + 字段，无 `--input` | 路径已有查询串 | 生成 JSON；默认 `Content-Type: application/json` |
| 非 `GET` / `HEAD` + `--input`（可再带字段） | 路径已有查询串，再追加字段 | 原样发送文件或 stdin；默认不推断 `Content-Type`，需要时用 `-H` 指定 |

- 查询字段使用扁平 `key=value`，保留相同键的重复值和顺序；不重新编码路径自带的查询串。类型转换不改变 URL 上的标量文本，例如 `null` 仍是查询值 `null`。查询字段中的键和值分别做 URL 编码；需要字面方括号参数名时可写进 endpoint 的查询串。初始请求之后不再追加这些字段。
- JSON 字段支持 `key[subkey]=value`、重复 `key[]=value` 和 `key[]`（显式空数组），按命令行顺序合并 `-f` 与 `-F`。重复单值、空数组声明与数组元素混用、结构冲突或畸形键在请求前报错。首版复杂对象数组使用 `--input`，避免依赖按字段顺序猜测哪几个键属于同一个数组元素。
- 字段会把未指定方法的请求改成 `POST`，与 `gh api` 一致；帮助和文档中的列表示例一律显式写 `-X GET`。写操作仍以 Viya 自身的授权为准；发出请求后不自动重试，即使客户端未收到响应也不推断远端未执行。

```bash
# 使用已配置的 profile 读取报告列表；filter 由 CLI 编码
viya-cli api reports/reports --profile demo -X GET \
  -F limit=20 -f 'filter=eq(name,"Example report")'

# 查看文件元数据的状态行和响应头
viya-cli api files/files/example-id -i --silent

# 以二进制方式下载至本地文件；脚本需要检查命令退出码
viya-cli api files/files/example-id/content > example.bin

# 使用 Viya 的集合分页；首版使用外部 jq 提取每页的报告名称
viya-cli api reports/reports -X GET -F limit=50 --paginate | jq -r '.items[].name'
```

## 3. 认证与请求边界

- 复用 `config.go` 的配置解析、只读官方 profile 缓存、过期检查、CA 和 token provider。`--timeout` 覆盖 OAuth、所有页请求及响应读取，沿用现有默认 5 分钟；用命令上下文传播中断。`api` 不要求 Compute context，不写运行记录或证据文件。
- 初始目标只从已解析的 Viya base URL 和服务路径构造。若 base URL 带网关路径前缀，例如 `https://viya.example/tenant-a`，输入 `/reports/reports` 构造为 `/tenant-a/reports/reports`。对分页链接采用正常 URL 引用解析：带 `/` 的链接以 origin 为根，相对链接以当前页为基准；解析后的目标必须留在配置前缀内。越出前缀或更换 scheme、host、有效端口的链接在下一次请求之前报错，不做前缀猜测或自动改写。
- 服务请求和取 token 请求都不跟随重定向；服务端 3xx 作为原响应处理，`--include` 可查看状态码及响应头。分页链接与首个请求共用目标验证，拒绝 URL 用户信息、片段、模糊分隔符和越界路径。授权头仅在目标通过验证后注入。
- stderr 只报告失败类别、状态码和页号等定位信息，不重放请求头、带查询串的 URL 或服务响应体。原始响应仍可包含敏感数据；`--include` 不是通用脱敏输出，保留的响应头也可能包含敏感链接。

## 4. Viya 分页

SAS 的[文件列表示例](https://developer.sas.com/rest-apis/files-v9/getFileResourceForFilterQuery)在 JSON `links` 中返回 `rel: next`，其中 `href` 和 `uri` 都可作为链接目标。因此采用以下规则：

1. 最终方法必须是 `GET`，且没有 `--input`。每页须是一个合法的 JSON 对象或数组，支持 Viya 集合媒体类型。先查响应体 `links` 中的 `rel: next`，优先 `href`、缺省用 `uri`；没有正文 next 链接时，查 HTTP `Link` 头的 `rel="next"`。无 next 即结束，不根据 `count`、`start`、`limit` 猜测；初始请求的 `limit` 和查询条件由用户设置，后续页由服务返回的链接决定。
2. 声明非 GET 方法、多个不同的 next 目标、不可解析链接、越界链接或分页循环均报错。当第 N 页仍有 next 而 N 已达 `--max-pages` 时，返回失败，并且不发送第 N+1 个请求。单次调用串行分页；每页读取上限建议为 32 MiB，超限时提示调小 `limit`。
3. 默认每页输出一个紧凑 JSON 文档及换行，保留 SAS 的完整集合结构（含 `items` 和元数据）。`--slurp` 输出一个外层数组，每一项是完整的页对象或数组，不合并 `items`。`--slurp` 必须配 `--paginate`，且不能与 `--include`、`--silent` 或 JSON 格式化选项同用；首版 `--include` 也不与 `--paginate` 同用，以保留可直接管道读取的 JSON 页流。`--silent --paginate` 仍检查所有页。
4. 分页按页输出，后续失败时已输出的内容可能不完整；`--slurp` 的数组只有在全部请求成功后才闭合。命令返回非零，脚本应检查退出码或在 Bash 启用 `pipefail`。分页中的失败响应不掺入成功页输出。

## 5. 输出与退出码

| 场景 | stdout / stderr | 退出码 |
| --- | --- | --- |
| 单次请求，HTTP 2xx | stdout 为原始响应字节，不追加换行；`HEAD` / `204` 没有响应体。`--include` 和 `--silent` 按上文生效。 | `0` |
| 单次请求，HTTP 3xx / 4xx / 5xx | 原始模式依然输出响应体，便于读取 Viya 错误详情。`--silent` 抑制正文；stderr 报状态码。 | `401/403` 为 `3`，其余为 `1` |
| 命令参数、字段结构或本地输入无效 | stderr 给出参数或输入错误，不发出目标请求。 | `2` |
| profile、凭证、CA 配置失败或 token 获取失败 | stderr 给出认证错误，不输出凭证或 OAuth 响应体。 | `3` |
| 连接、超时、中断、分页、响应格式、输出写入失败 | stderr 给出失败阶段；已有的 stdout 字节可能已被下游消费。 | `1` |

默认原始响应使用流式复制。重定向到文件或管道时保持字节一致；stdout 直接连终端时，拒绝直接输出明显的二进制或终端转义内容，避免把服务响应当成终端指令。命令不使用 `result.schema.json` 的业务结果封装。

后续的 `--jq` 与 `--template` 只处理成功的 JSON 响应，分页时逐页处理；无正文时不执行格式化。两者互斥，也不与 `--include`、`--silent`、`--slurp` 同用。表达式和模板语法在发送请求前验证；执行失败走退出码 `1`。模板先支持 Go 模板，无需承诺 `gh` 的专用辅助函数。

## 6. 实施与验收

1. **首版：认证 REST 请求、原始输出、分页。** 在 `commands.go` 注册根命令，命令和请求编排放在 `api_command.go`。从 `addConfigFlags` 提取认证与连接参数注册，其他命令仍注册原有输出参数。从 `newConfiguredClientContext` 和 `tokenProviderWithTLS` 抽取可复用的认证准备逻辑，保留现有调用行为。当前固定版本的 SDK 没有适用于任意路径和流式响应的公共请求入口；`api` 用 Go 标准 HTTP 客户端发送请求，仍使用现有 SDK token provider，通过已公开的 token HTTP client 注入点施加重定向策略。首版不新增依赖或改变 SDK 版本。
2. **后续：本地 JSON 格式化。** 首版输出和分页契约稳定后，再决定 jq 实现及其依赖；单独交付 `--jq`、`--template`。缓存、重定向跟随及复杂字段简写根据实际需求另行评审。
3. **离线验收。** 使用本地 HTTP/TLS mock、合成数据和二进制测试覆盖：方法推断及显式覆盖，查询重复键和编码，带网关前缀的目标构造，vendor JSON / 二进制 / stdin，字段冲突和退出码，profile/CA/OAuth 复用，服务请求及取 token 重定向不跟随，跨 origin / 前缀的分页链接从未收到请求，分页链接两种来源、循环、上限、部分输出，以及 stdout/stderr 分离和超时中断。正式实现更新 `README.md`、`README.zh.md` 和 `skills/clinical-stats/references/commands.md`（认证与数据边界同步到相应 Agent 参考），并跑项目规定的构建和 CI 检查。实际 Viya 验收另行授权、另行记录。

### 请审阅的三项决策

1. **方法推断**：是否沿用 `gh api` 的「加字段即默认 POST」？建议沿用，并在所有查询示例显式声明 `-X GET`。
2. **分页输出**：是否接受「每页一个完整 SAS 集合、`--slurp` 汇总页、不合并 `items`」？建议保留服务响应结构，由调用方决定如何提取条目。
3. **首版范围**：是否接受先交付请求、原始输出和 Viya 分页，让 jq/模板、缓存和重定向跟随后续按需求评审？建议按此分期，首版用管道即可完成筛选。
