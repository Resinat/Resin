# Resin 详细设计文档

## 项目概述

本项目旨在构建一个高性能、智能化的 100k 规模节点代理池管理系统。与传统的 IP 轮询池不同，本项目引入了 **“平台(Platform)”** 与 **“账号(Account)”** 的业务概念，将底层的代理订阅、零散节点聚合成一个支持**会话保持（粘性路由）** 的多协议代理网关。

系统支持 HTTP 正向代理、SOCKS5 正向代理与反向代理三种接入模式，能够根据业务需求自动维护 IP 租约，屏蔽底层节点的复杂性，为上层多账号运营业务提供稳定、可控的网络环境。

## 设计理念与原则

本项目定位于解决 100k 规模节点的海量调度，并具有高级的平台隔离与会话保持机制，同时这并不意味着 Resin 必须被设计成一台结构臃肿、依赖繁杂的“重型卡车”。

为了兼顾重度生产环境的严苛要求与个人/边缘场景的轻量化诉求，本系统的架构演进与模块实现必须严格遵循以下两方面原则：

### 追求极致的高性能与强大的调度能力
作为承载核心业务流量的网络基础设施，系统必须在数据面提供极高的吞吐上限与精准的路由能力：
* 热路径目标为无锁与低延迟：代理请求的路由决策（P2C算法）、节点匹配、以及被动探测指标的采集，在纯内存中通过 O(1) 复杂度的数据结构或原子操作完成。应避免在请求转发的热路径上引入数据库 I/O、全局锁或阻塞式外部调用。
* 高精度的网关级调度：系统在底层提供多维度的网络质量感知能力（基于 TD-EWMA 的分域名延迟追踪、出口 IP 探测、真实流量被动采样），并在上层抽象出 `Platform + Account` 的精细化租户模型，以此实现诸如“同出口 IP 粘性保持”、“故障秒级熔断隔离”等企业级流量网关特性。
* 冷热数据隔离：将复杂的正则匹配、全量节点过滤与 Tag 反查等重度 CPU 消耗操作，前置到配置变更或节点上下线的冷路径（如可路由视图全量重建、脏更新）中，确保热路径只负责极速的 O(1) 拾取。

### 保持极简的架构依赖与开箱即用的轻量体验
系统的强大不应以牺牲易用性和引入高昂的运维成本为代价。架构设计应保证其在轻量级场景下（如个人使用、1C1G 小微服务器、甚至嵌入式设备）的低门槛与低开销：
* 单一二进制与零外部依赖：架构上原则上不引入 Redis、MySQL、Kafka 等外部中间件。所有的强一致性业务配置、弱一致性运行时快照、高频监控指标以及请求日志，均通过内置的高性能 SQLite 引擎及精细调优的 WAL 模式内部处理。系统交付目标保持为单文件二进制程序。
* 渐进式复杂度：在领域模型上，高级网关特性按需开启。系统必须提供优秀的内聚默认值（例如永远存在的 `Default` 平台与默认路由策略）。对于只需挂载几十个节点的普通代理池场景，用户只需完成“启动程序 -> 填入订阅链接”两步即可运转，无需理解相对复杂的平台鉴权与 Header 提取规则。
* 资源弹性与高度自治：系统的内存占用应当随管理的节点规模与并发量自然伸缩。同时，系统必须是“免外部运维”的——脏数据聚合刷盘、过期租约清理、持久化一致性修复、GeoIP 自动更新等动作，全部由系统内部的异步协程安全闭环，消除用户编写外部定时脚本或部署编排工具的负担。

## Platform 定义了什么
* ID：全不可变 UUID，作为主键。
* Name：平台名，全局唯一。
* StickyTTL: time.Duration，该平台的粘性租约寿命。
* RegexFilters：节点标签过滤规则列表，语法见“节点标签过滤规则”。
* RegexFiltersCompiled：按规则类型分组的编译结果。随着 RegexFilters 更新。
* RegionFilters：一个地区列表。小写 ISO codes (e.g., "hk", "us")。节点的出口 IP 地区属于该列表才符合条件。空表示不做地区筛选。
* 反向代理 Account 为空时的行为：随机路由 / 固定 Header 提取 / 按 Account Header Rule 提取。
* 反向代理匹配 Account 失败后的行为：随机路由 或 拒绝请求。默认是随机路由。
* 分配新节点的策略：偏好低延迟、偏好闲置 IP、均衡。默认是均衡。

> 默认平台：系统有一个名为 Default 的平台。该平台不可删除，数据库不存在时自动创建。

每个 Platform 会拥有自己的可路由节点池。每个 Platform 的请求是从这个节点池里挑节点路由的。

## 业务身份如何稳定映射到网络身份
### 需求
同一业务账号要在一段时间内保持出口 IP 一致，不同账号要尽量隔离；同时客户端接入形式不统一（HTTP 正向代理、SOCKS5 正向代理与反向代理并存）。

### 设计目标
把所有请求统一归一为 `Platform + Account` 上下文，在不暴露节点细节的前提下实现粘性路由。

### 设计决策
系统把路由输入统一为 `(platformID, account, targetDomain)`：  
注意：外部接口（HTTP 头、反向代理路径）通常使用 Platform Name 作为输入，但在入口处应立即通过 Name -> ID 映射转换为 ID。后续逻辑只认 ID，不认 Name。
1. 认证解析固定使用 V1。`RESIN_AUTH_VERSION` 可选；未设置或为空时默认使用 V1，非空时仅允许 `V1`。
   * 启动期 fatal/warning 提示需保持清晰可读；在终端支持 ANSI 且未设置 `NO_COLOR` 时，fatal 与 warning 可使用颜色高亮。
2. 启动前置校验：
   * `RESIN_PROXY_TOKEN` 非空时不能包含 `.:|/\@?#%~`，且不能包含空格、tab、换行、回车。
   * 读取数据库中全部 Platform 名称并按 V1 规则校验；若存在不合规名称则拒绝启动。
3. 入站接入点：
   * `RESIN_PORT` 定义默认接入点。默认接入点同时承载控制面 API、WebUI、HTTP 正向代理、SOCKS5 正向代理与反向代理；它由环境变量生成，只读且不可删除。
   * 用户可通过控制面增加持久化的自定义接入点。每个接入点定义唯一端口，并分别控制管理页面、代理总开关、HTTP 正向代理、HTTP 反向代理和 SOCKS5；配置增删改即时更新 listener，无需重启。
   * 所有接入点共享控制面、路由池、节点池、出站 transport pool、日志与指标组件，仅 listener 和入站能力策略彼此独立。
   * 每个接入点在 TCP 层按首字节分流：首字节为 `0x05` 时进入 SOCKS5；其余流量进入 HTTP 入口，再区分控制面 API、WebUI、HTTP 正向代理与反向代理。
   * `/healthz` 在所有接入点始终可用；关闭管理页面时，其他控制面 API 与 WebUI 路径返回 404。
   * 接入点可随时配置“当系统未设定代理令牌时，也强制客户端发送代理认证信息”（默认关闭）。`RESIN_PROXY_TOKEN` 非空时始终执行令牌认证；为空且此选项启用时，HTTP 正向代理缺少可解析且非空的 Basic 用户名会返回 407，SOCKS5 仅接受 `0x02` 并要求用户名和密码均非空，但不校验密码内容。空令牌下，此选项只用于强制携带身份，不构成安全认证。当启用此选项，客户端发来空认证不再视为 Default 平台请求。
4. HTTP 正向代理：
   * 格式：`Proxy-Authorization: Basic Platform.Account:PROXY_TOKEN`（user=Platform.Account，pass=PROXY_TOKEN）；解析时先按最右侧 `:` 切 Token，再对左侧身份串按第一个出现的 `.` 或 `:` 切 `Platform` 与 `Account`。
5. SOCKS5 正向代理：
   * 仅支持 SOCKS5 `CONNECT`；成功后进入原始双向 TCP 隧道。
   * `RESIN_PROXY_TOKEN` 非空时，仅接受 RFC1929 用户名密码认证（method `0x02`）：`username=<Platform.Account|Platform:Account>`，`password=<PROXY_TOKEN>`。
   * `RESIN_PROXY_TOKEN` 为空时，允许 `NO AUTH (0x00)`；若客户端同时提供 RFC1929 用户名密码认证，服务端优先选择该方法以提取 `Platform/Account` 身份，此时密码不做校验。
6. 反向代理：
   * 路径：`/PROXY_TOKEN/Platform.Account/protocol/host/path?query`；身份段按第一个出现的 `.` 或 `:` 切分。
   * URL 身份段（`Platform.Account` / `Platform:Account`）接口定位为“简单使用 / 手动调试”；正式集成推荐通过请求头 `X-Resin-Account` 提供 Account。`X-Resin-Account` 的优先级高于 URL 身份段的 Account。
7. Platform 名称在创建/更新时先 trim，再校验：非空、全局唯一、不可命中保留字（`Default`/`api`），且不得包含 `.:|/\@?#%~` 与空格、tab、换行、回车。
8. 当 Platform 未提供，默认使用 Default 平台。当代理的 Account 未提供，默认使用平台内的随机路由。

正向代理例子（V1）：
| 正向代理认证（`user:pass`） | ProxyToken | Platform | Account |
| --- | --- | --- | --- |
| `Nimbus.Tom:resin-123456` | `resin-123456` | `Nimbus` | `Tom` |
| `.Tom:resin-123456` | `resin-123456` | 空 | `Tom` |
| `Nimbus:resin-123456` | `resin-123456` | `Nimbus` | 空 |
| `Nimbus.:resin-123456` | `resin-123456` | `Nimbus` | 空 |
| `MyHub.bEA:234:resin-123456` | `resin-123456` | `MyHub` | `bEA:234` |

SOCKS5 用户名密码认证例子（V1）：
| method | username | password | ProxyToken | Platform | Account |
| --- | --- | --- | --- | --- | --- |
| `0x02` | `Nimbus.Tom` | `resin-123456` | `resin-123456` | `Nimbus` | `Tom` |
| `0x02` | `Nimbus` | `resin-123456` | `resin-123456` | `Nimbus` | 空 |
| `0x02` | `MyHub.bEA:234` | `resin-123456` | `resin-123456` | `MyHub` | `bEA:234` |

当 `RESIN_PROXY_TOKEN=""` 时，SOCKS5 还允许 `NO AUTH (0x00)`。此时若客户端不发送用户名密码，则 `Platform/Account` 均为空，按 Default 平台 + 平台内随机路由处理。

反向代理 URL 身份段例子（V1）：
| 反向代理 URL | ProxyToken | Platform | Account |
| --- | --- | --- | --- |
| `/resin-123456/Nimbus.Tom/...` | `resin-123456` | `Nimbus` | `Tom` |
| `/resin-123456/.Tom/...` | `resin-123456` | 空 | `Tom` |
| `/resin-123456/Nimbus/...` | `resin-123456` | `Nimbus` | 空 |
| `/resin-123456/Nimbus./...` | `resin-123456` | `Nimbus` | 空 |
| `/resin-123456/MyHub.bEA:234/...` | `resin-123456` | `MyHub` | `bEA:234` |
| `/resin-123456/MyHub.ops%2Fprod%3Feu%231/...` | `resin-123456` | `MyHub` | `ops/prod?eu#1` |

其中最后一行的原始身份段是 `MyHub.ops/prod?eu#1`，因包含会影响路径分段的特殊字符（`/`、`?`、`#`），需要先按 Path Segment 规则编码后再拼接 URL。


## 反向代理如何在 Account 为空时处理
当反向代理路径里未提供 Account 时，每个平台独立配置 反向代理账号为空行为（`ReverseProxyEmptyAccountBehavior`）：
* 随机路由（`RANDOM`）：不做提取，直接按平台随机路由。（默认）
* 提取指定请求头作为 Account（`FIXED_HEADER`）：使用该平台的 `ReverseProxyFixedAccountHeader`（多行列表，每行一个 Header）提取。
* 按照全局请求头规则提取 Account（`ACCOUNT_HEADER_RULE`）：使用全局 Account Header Rules（下文）做最长前缀匹配后提取。

当行为为 `ACCOUNT_HEADER_RULE` 时，全局配置中的“Account Header 表”生效。每个记录结构是：(URL, 请求头列表)。例如：
* api.example.com/v1, ["Authorization"]
* api.example.com/v2, ["x-api-key"]
* "*", ["Authorization", "x-api-key"]

匹配算法是按段匹配。
* 首先匹配 domain 字段。此部分不区分大小写，统一归一化到小写进行匹配。
* 然后匹配 URL 后面被 / 隔开的每一段。

为了提升匹配性能，使用前缀哈希表进行匹配。

"*" 就是最后的兜底。一个条目可以包含多个请求头，意味着可以进行猜测。依次查询请求头的值，第一个存在且非空的被采用。
当提取模式为 `FIXED_HEADER` 或 `ACCOUNT_HEADER_RULE` 且提取失败时，根据 Platform 的 `ReverseProxyMissAction` 配置，决定是做随机路由还是拒绝本次代理。
另外，Account 来源优先级固定为：【`X-Resin-Account` 请求头】 > 【URL 身份段（解码后）的 Account】 > 【请求头提取规则】。
反向代理身份段接口保留“手工调试友好”定位：常规场景可直接手写 `Platform.Account` / `Platform:Account`。若身份段包含 URL 路径保留字符（例如 `/`），调用方应仅对身份段按 Path Segment 规则编码后再拼接（base + "/" + token + "/" + encode(identity) + "/" + protocol + "/" + host + "/" + path
）。该接口用于简单接入与手动调试；正式客户端集成推荐通过 `X-Resin-Account` 传递 Account。若输入导致路径分段异常，则按 URL 解析错误处理。

URL 不允许包含查询部分与 ? 字符。

设计决策：路由匹配阶段默认按原始值处理提取出的 Account 数据，以保证匹配一致性；若数据进入日志、审计或外部存储，应由部署方配置脱敏、最小化留存与访问控制策略，并遵循适用法律法规。


## 代理错误处理

当代理请求处理过程中遇到错误时，Resin 需要向客户端返回明确的错误信息。以下定义了所有代理错误场景的响应规范。

### 错误响应格式
代理错误使用标准 HTTP 状态码，同时附加 `X-Resin-Error` 响应头用于程序化识别错误类型。

* **HTTP Status Code**：标准 HTTP 状态码，见下文各场景定义。
* **X-Resin-Error**：自定义响应头，值为错误类型的标识字符串（如 `AUTH_FAILED`、`URL_PARSE_ERROR`）。
* **Body**：纯文本 (text/plain)，简短的人类可读错误描述。

说明：本节默认描述 HTTP 入口（控制面 API、HTTP 正向代理、反向代理）的错误响应。SOCKS5 正向代理不返回 HTTP 状态码或 `X-Resin-Error` 头，而是使用 RFC1928/RFC1929 协议回复，见后文“SOCKS5 协议返回”。

### 认证阶段错误

| 场景 | HTTP Code | X-Resin-Error | 说明 |
|------|-----------|---------------|------|
| PROXY_TOKEN 缺失或格式错误 (HTTP 正向代理) | 407 Proxy Authentication Required | `AUTH_REQUIRED` | HTTP 正向代理未提供 `Proxy-Authorization` 头或格式不正确。响应附加 `Proxy-Authenticate: Basic realm="Resin"` 头。 |
| PROXY_TOKEN 校验失败 (HTTP 正向代理) | 403 Forbidden | `AUTH_FAILED` | 提供的 Token 格式正确但校验不通过（如未知 Token）。 |
| PROXY_TOKEN 校验失败 (反向代理) | 403 Forbidden | `AUTH_FAILED` | 反向代理路径中缺少 Token 或 Token 不匹配。 |

### 反向代理 URL 解析错误

反向代理路径格式为 `/PROXY_TOKEN/<identity>/protocol/host/path?query`，identity 使用 `Platform.Account` 或 `Platform:Account`。如果路径解析失败，在认证通过后返回以下错误：

| 场景 | HTTP Code | X-Resin-Error | 说明 |
|------|-----------|---------------|------|
| 路径为空 | 400 Bad Request | `URL_PARSE_ERROR` | 路径去掉 Token 后为空，缺少必要的路由信息。 |
| 路径段不足 | 400 Bad Request | `URL_PARSE_ERROR` | 路径至少需要 `protocol/host` 两段；缺少任一段则拒绝。 |
| protocol 无效 | 400 Bad Request | `INVALID_PROTOCOL` | protocol 必须为 `http` 或 `https`。 |
| host 无效 | 400 Bad Request | `INVALID_HOST` | host 字段为空或包含非法字符。 |

说明：当输入本身已发生路径分段错位（例如 `Account` 含 `/`）时，实现可在不同校验阶段失败，因此不强制返回某一个固定错误码；返回上述任一解析类错误都视为符合要求。

### 路由阶段错误

| 场景 | HTTP Code | X-Resin-Error | 说明 |
|------|-----------|---------------|------|
| Platform 不存在 | 404 Not Found | `PLATFORM_NOT_FOUND` | 指定的 Platform Name 找不到对应的 Platform。 |
| Account 匹配失败且策略为 REJECT | 403 Forbidden | `ACCOUNT_REJECTED` | 反向代理中 Account 提取/匹配失败，且该 Platform 的 `ReverseProxyMissAction` 配置为 `REJECT`。 |
| 无可用节点（可路由集合为空） | 503 Service Unavailable | `NO_AVAILABLE_NODES` | Platform 的可路由节点池为空，无法分配节点。 |

### 上游连接/请求错误

| 场景 | HTTP Code | X-Resin-Error | 说明 |
|------|-----------|---------------|------|
| 无健康且协议兼容的链式代理线路节点 | 503 Service Unavailable | `NO_AVAILABLE_RELAY` | 已选中落地节点，但无法为本次底层拨号选择线路。不回退直连，不增加落地失败计数。 |
| Dial 上游失败（HTTP 正向代理 CONNECT） | 502 Bad Gateway | `UPSTREAM_CONNECT_FAILED` | 通过节点拨号连接目标失败（连接被拒、网络不可达等），提交本次出站版本的失败反馈。 |
| 上游连接超时 | 504 Gateway Timeout | `UPSTREAM_TIMEOUT` | 连接上游或等待上游响应超时，提交本次出站版本的失败反馈。 |
| 上游请求失败（HTTP 正向代理 HTTP） | 502 Bad Gateway | `UPSTREAM_REQUEST_FAILED` | 通过节点转发 HTTP 请求失败（如读写错误），提交本次出站版本的失败反馈。 |
| 上游请求失败（反向代理） | 502 Bad Gateway | `UPSTREAM_REQUEST_FAILED` | 反向代理通过 `httputil.ReverseProxy` 的 `ErrorHandler` 回调捕获上游错误，提交本次出站版本的失败反馈。 |

### SOCKS5 协议返回

SOCKS5 正向代理只支持 SOCKS5 `CONNECT`。它使用标准 SOCKS5 / RFC1929 协议回复，不返回 HTTP 状态码或 `X-Resin-Error`。

| 场景 | 协议回复 | 说明 |
|------|----------|------|
| 客户端未提供可接受的认证方法 | 方法协商回复 `0x05 0xFF` | 服务端拒绝继续会话。 |
| RFC1929 用户名密码认证失败 | 用户名密码子协商回复 `0x01 0x01` | `RESIN_PROXY_TOKEN` 非空时密码必须等于 `PROXY_TOKEN`。 |
| 命令不是 `CONNECT` | SOCKS5 reply `REP=0x07` | 当前实现不支持 `BIND` / `UDP ASSOCIATE`。 |
| 地址类型不支持 | SOCKS5 reply `REP=0x08` | 当前仅支持 IPv4 / IPv6 / 域名三类标准地址。 |
| 路由失败、无可用节点或线路、拨号失败、超时、向客户端写入成功回复失败 | SOCKS5 reply `REP=0x01` | 协议面统一暴露为 `GENERAL FAILURE`；更细粒度的 `resin_error` / `upstream_stage` 仅记录在请求日志中。 |
| 成功建立隧道 | SOCKS5 reply `REP=0x00` | 回复成功后进入原始双向 TCP 隧道。 |

### 隧道型正向代理特殊行为
* HTTP 正向代理的 `CONNECT` 请求在成功建立隧道后，返回 `HTTP/1.1 200 Connection Established`。
* SOCKS5 正向代理在成功建立隧道后，返回标准 SOCKS5 success reply（`REP=0x00`）。
* 两种隧道在成功建立后，Resin 都不再介入更高层协议语义，连接进入双向 TCP 转发。隧道建立后的网络错误不会再生成 HTTP 响应或新的 SOCKS5 reply；连接将直接中断。
* 若 `NO_AVAILABLE_RELAY` 延迟到隧道复制阶段才返回，同样只关闭隧道并记录该错误，不再改写已发出的成功回复，也不增加落地失败计数。

### 错误响应示例
正向代理认证失败：
```
HTTP/1.1 407 Proxy Authentication Required
Proxy-Authenticate: Basic realm="Resin"
X-Resin-Error: AUTH_REQUIRED
Content-Type: text/plain; charset=utf-8

Proxy authentication required
```

反向代理无可用节点：
```
HTTP/1.1 503 Service Unavailable
X-Resin-Error: NO_AVAILABLE_NODES
Content-Type: text/plain; charset=utf-8

No available proxy nodes
```


## 节点管理

### 三种节点视图

#### 订阅视图
* 结构：`xsync.Map<NodeHash, []string>`
* 职责：记录该订阅包含哪些节点，并保留节点的原始 Tags。注意这里是 Tags（复数），因为同一个订阅中可能存在多个配置完全相同（Hash 相同）但 Tag 不同的节点。
* 同步机制：
    * 当订阅更新时，构建一个新的 `newManagedNodes` 视图。
    * 比较 `newManagedNodes` 与旧视图的 **Hash Diff**（注意不是 Tag 集合的 Diff）。
    * 用原子指针替换 `ManagedNodes` 指向 `newManagedNodes`。
    * 对于刚刚得到的新增与不变的 Hash：调用全局节点池的 `AddNodeFromSub` 接口。（`AddNodeFromSub` 幂等）
    * 对于刚刚得到的移除的 Hash：调用全局节点池的 `RemoveNodeFromSub` 接口。（`RemoveNodeFromSub` 幂等）

    > 注意，要先用原子指针替换 `ManagedNodes` 指向 `newManagedNodes`。，再调用 `AddNodeFromSub` 与 `RemoveNodeFromSub`，来保证 `AddNodeFromSub` 与 `RemoveNodeFromSub` 触发的 Platform Tag 重新检查生效。
    

#### 全局节点池
* 结构：`xsync.Map<NodeHash, NodeEntry>`。NodeEntry 包含了节点的详细信息。
* 职责：维护每个节点的详细信息。作为系统状态的收敛点，保证节点管理的幂等性。
* 节点增删接口：
    * `AddNodeFromSub(node, subID)`: 如果节点存在，将 subID 加入引用集合；如果不存在，创建节点并将 subID 加入引用集合。新创建的节点默认进入熔断状态（`CircuitOpenSince = now`），需要后续当前出站版本的成功反馈（通常由主动/被动探测触发）恢复为可路由。此操作注意给目标节点的 SubscriptionIDs 加锁。重复添加相同的 (node, subID) 对是幂等的。另外，每次调用 `AddNodeFromSub`，都要重新检查每个平台对这个节点的过滤。因为 `AddNodeFromSub` 可能引入新 Tag。
    * `RemoveNodeFromSub(nodeHash, subID)`: 将 subID 从引用集合移除。如果引用集合为空，则从全局池物理删除节点。此操作注意给目标节点的 SubscriptionIDs 加锁。重复删除是幂等的。调用不存在的 `nodeHash` 也不报错。另外，每次调用 `RemoveNodeFromSub`，都要重新检查每个平台对这个节点的过滤。因为 `RemoveNodeFromSub` 可能删除 Tag。

* NodeEntry 结构：
	* Outbound：atomic.Pointer[adapter.Outbound]，当前模式唯一的已发布出站，包装一个 sing-box 原生实例及其不可变版本。创建失败或模式切换重建期间可能为空，不可路由。
	* RoutingRole / RoutingVersion：从订阅归属聚合的节点角色与出站模式版本。节点创建和普通/链式模式切换时分配进程内唯一、非零的版本；线路与普通节点共享普通出站模式。
	* --- Dynamic information ---
	* FailureCount：连续失败的次数。
  * LatencyTable：极简内存结构，分为 **Authority 常驻区** 与 **普通站点 LRU 区**。普通站点 LRU 区大小由 `RESIN_MAX_LATENCY_TABLE_ENTRIES` 控制，使用 eTLD+1 域名作为索引，记录各站点的节点延迟。使用 TD-EWMA 维护。
    * 具体索引实现：用 `xxh3(domain)` 的 64-bit key 做匹配，不再做碰撞校验。这是有意的内存/性能取舍，接受极低概率的 hash 碰撞，代价仅仅是节点随机路由的时候，延迟分数有极低的概率有误差。
    * 普通站点区的淘汰语义是“近似 LRU”而非严格 LRU：读取触摸有写节流（最小触摸间隔 100ms），短间隔高频读取不会每次都会刷新最近访问时间。
    * DomainLatencyStats 包含 Latency 与 LastUpdated 两个字段。
	* EgressInfo：netip.Addr 类型，节点的出口 IP。
	* LastEgressUpdate：最后一次成功更新出口 IP 的时间戳。
	* LastLatencyProbeAttempt：最后一次延迟探测尝试时间戳（主动/被动、成功/失败都会更新）。
	* LastAuthorityLatencyProbeAttempt：最后一次权威域名延迟探测尝试时间戳（主动/被动、成功/失败都会更新）。
	* LastEgressUpdateAttempt：最后一次出口 IP 探测尝试时间戳（成功/失败都会更新）。
  * CircuitOpenSince：空表示节点未熔断；非空则表示进入熔断状态，具体值是熔断开始的时间。
	* --- Static information ---
	* NodeHash：节点的 Hash。
	* RawOptions：节点的原始配置 JSON 数据。
	* LastError：节点的错误信息。例如 RawOptions JSON 解析错误、Outbound 启动失败等。
	* CreatedAt：节点的创建时间。指的是节点首次被添加到全局池的时间。程序重启不变。
	* SubscriptionIDs：一个 slice。表示持有该节点的订阅 ID 集合。
  * --- 方法 ---
	* MatchTagFilter(filter TagFilter, subLookup SubLookupFunc) bool：按“节点标签过滤规则”判断节点是否匹配。

本项目不使用原生的 sing-box OutboundManager，而是实现上述高性能 Outbound Manager。

每个节点只发布当前出站模式的一个实例。出站发布与角色切换由节点表的单节点原子更新串行化；发布须匹配节点身份、模式版本及预期出站指针，构建和关闭在原子更新之外执行。模式切换先撤销出站，再更新版本；当前版本出站就绪前节点不可路由，已有连接可能中断。管理器关闭时停止接收构建任务，等待在途任务结束后回收出站。

HTTP Transport 按节点 Hash 缓存并绑定出站版本。请求所选路由、Transport 与出站实例的版本必须一致，否则返回 `NO_AVAILABLE_NODES`。不同出站模式的连接池相互隔离。

#### Platform 可路由视图
* 结构：`Custom Set：64 分片 * (RWMutex + Slice + Map)`
* 职责：维护当前 Platform *此刻* 可用的节点列表。
* 特质：支持 O(1) 的随机选取与 O(1) 的增删查。
* 过滤条件：
    1. 节点状态正常（非 Circuit Break）。
    2. 调用 `NodeEntry.MatchTagFilter(Platform.RegexFilters, subLookup)` 判断 Tag 是否匹配。
    3. 节点必须有出口 IP（无论 Platform 是否配置 `RegionFilters`）。
    4. 若 `RegionFilters` 非空，则节点出口 IP 地区必须符合 `RegionFilters`。
    5. 有至少一条延迟信息。
    6. Outbound 不为空
* 过滤源：遍历全局节点池中的所有 `NodeEntry`。

##### Platform 节点视图动态更新
动态更新分为脏更新与全量重建两类。
* 全量重建的执行步骤是：直接扫描全局节点池的所有节点，重新进行全量过滤重建。
* 脏更新是指某节点发生了新增/修改/删除，需要检查这个节点是否符合 Platform 的过滤条件。如果符合条件的，加入可路由视图。如果不符合条件，从可路由视图中移除。

Platform 应该向外提供一个脏更新的接口，用来通知脏节点。外部模块不应该直接写入 Platform 的可路由视图。

动态更新的时机：
	* 出口 IP 变更：当 `ProbeManager` 探测到节点出口 IP 发生变化（或从无到有）。属于脏更新。
	* 节点引用变更：当节点的 SubscriptionIDs 发生变化，可能会影响 MatchTagFilter 的结果（因为 Tag 集合变了）。属于脏更新。
	* 熔断触发 / 恢复：属于脏更新。	
	* Platform 过滤器配置变更：全量重建。
	* 订阅改名、启用状态或 `DefaultRoutingDisabled` 变更：全量重建，更新 API 返回前完成。

### 订阅
Resin 从订阅中获取节点配置。

#### 订阅的结构
* ID：全不可变 UUID，作为主键。
* Name：订阅的名称，允许重名，许修改。
* URL：订阅的 URL
* UpdateInterval：订阅的更新间隔，最短 30 秒。
* Ephemeral：是否为临时订阅。临时订阅指的是，当节点被连续熔断超过该订阅的 EphemeralNodeEvictDelay 时间后，会从订阅中物理移除该节点（从而全局池的引用减 1）。
* EphemeralNodeEvictDelay：临时节点驱逐延迟（每个订阅独立配置）。仅对 Ephemeral=True 的订阅生效。默认 72 小时。
* Enabled：订阅是否启用。当订阅被禁用，会重建各 Platform 的可路由池，而不会把节点从全局池删除。
* DefaultRoutingDisabled：默认不被平台路由，对应 API 字段 `default_routing_disabled`，默认 false，匹配规则见“节点标签过滤规则”。仅影响平台路由资格，不影响订阅刷新、健康统计或自动探测。
* ChainProxy / ChainRelay：链式代理落地、线路标记，默认均为 false；同一订阅不可同时为 true，对应 API 字段 `chain_proxy`、`chain_relay`。
* CreatedAt：订阅创建时间
* LastChecked：订阅的最后检查时间
* LastUpdated：订阅的最后更新时间
* LastError：订阅的最后错误信息，主要指的是下载订阅内容的失败。节点解析失败不在此列。
* ManagedNodes：xsync.Map<NodeHash, []string>，即订阅视图。Value 是 Tag 列表。

#### 链式代理

流量路径为 `Resin → 线路节点（跳板）→ 落地节点 → 目标`。订阅策略与配置标记的对应关系如下：

| 策略 | chain_proxy | chain_relay |
|------|-------------|-------------|
| 关 | false | false |
| 允许作为线路节点 | false | true |
| 仅通过线路节点落地 | true | false |

节点角色在全局池统一聚合：任一仍持有该节点、未淘汰的订阅设置了线路标记，就按线路处理；否则任一订阅设置落地标记，就按链式落地处理；其余为普通节点。禁用订阅仍贡献角色标记；节点进入可用候选还要求至少一个持有订阅启用。角色是订阅归属派生的运行时状态，与不可变的 RawOptions 和节点 Hash 分离；各订阅按 Hash 引用同一个节点实例。

线路选择独立于业务路由和租约：先筛健康且支持实际底层 TCP/UDP 的线路，优先使用与落地出口地区相同的候选；该地区无可用候选或落地地区未知时使用全局候选。延迟评分复用线路节点自身的权威站点测量，P2C 比较 `P2CLatencyWindow` 内双方共同权威站点的平均延迟，无可比数据时按平局处理。

候选按传输类型维护全局、地区快照视图，角色、健康、地区及启用状态变化时更新。出站构建时规范化转发能力；HTTP/SSH/Tor 仅 TCP，普通 SOCKS4/4a 不支持 UDP，ShadowTLS 不作为任意目标的通用线路。业务请求为 TCP 不代表底层只需 TCP，例如 Hysteria2 连接服务器需要 UDP。

链式落地通过独立服务作用域中的 `detour` 拨号器访问线路。被选线路使用普通出站模式，链路固定为两跳。协议配置受 sing-box 出站能力约束，例如 WireGuard 的 GSO 与 detour 不兼容。

同一落地出站的新建底层连接共享一个线路绑定，使该落地的流量保持稳定路径。绑定在首次连接时建立；绑定的节点实例被删除或替换、线路不再满足候选条件，或线路与落地任一节点熔断时，绑定失效。熔断后的恢复不会使旧绑定重新有效。地区优先和 P2C 用于建立与重选绑定，已有有效绑定不因新候选或延迟变化而轮换。

落地已熔断时仍允许恢复尝试建立绑定。尝试成功则保留绑定并按健康规则恢复；尝试失败且落地仍熔断时，撤销能够确认由该尝试使用的绑定。绑定身份来自本次实际选线或连接，无法观察的旧协议会话不借用当前绑定身份。旧绑定的反馈不能直接撤销新绑定。绑定失效不额外触发探测，下一次实际建连或原定探测时才重选。

绑定属于落地出站实例的运行时状态，随实例重建而重置，不持久化。重选只影响后续新建底层连接，已有连接和协议复用会话继续使用原线路。

链式配置或节点归属变化时重新聚合角色。普通/链式模式切换使健康、出口 IP、延迟和错误状态失效，并触发重新探测。线路与普通角色互换时沿用同一普通出站实例。

#### 订阅解析器
订阅解析器的职责是从订阅内容中提取节点信息。实现通用解析器 `GeneralSubscriptionParser`，支持以下输入格式：
* sing-box JSON（`outbounds` 结构）。
* Clash JSON / YAML（`proxies` 结构）。
* URI 行列表（`vmess://`、`vless://`、`trojan://`、`ss://`、`hysteria2://`、`http://`、`https://`、`socks5://`、`socks5h://`）。
  * 对于 `http://`、`https://`、`socks5://`、`socks5h://`，格式限定为 `scheme://[user:pass@]host:port`（可选 `#tag`；`https` 允许 `sni`/`servername`/`peer` 与 `allowInsecure`/`insecure` 查询参数）。
* 纯文本 HTTP 代理行列表（`IP:PORT` 或 `IP:PORT:USER:PASS`，支持 IPv4/IPv6）。
* 对上述文本内容的 base64 包裹形式（先解码再解析）。

解析结果会过滤出 Resin 支持的出站类型：socks、http、shadowsocks、vmess、trojan、wireguard、hysteria、vless、shadowtls、tuic、hysteria2、anytls、tor、ssh、naive，并返回节点原始 JSON 数据（`RawOptions`）及原始 Tag。

统一使用 `ParseGeneralSubscription` 作为订阅解析入口。

#### 订阅的更新
后台有一个订阅更新服务，每 13～17 秒扫描所有订阅。如果未来 15 秒内，订阅将达到或者已达到 UpdateInterval 时间没有更新（对比 LastChecked）会进行更新。
无论更新下载成功还是失败，都会更新 LastChecked。
如果更新下载失败，记录 LastError。现有节点保持不变。
如果更新下载成功，更新 LastUpdated，并执行以下逻辑：
1. 解析新下载的节点列表，构建 `newManagedNodes` (Hash -> Tags)。
2. 保存旧视图 `oldManagedNodes := ManagedNodes`，并比较 `newManagedNodes` 与 `oldManagedNodes` 的 **Hash Set**。
3. 原子替换 `ManagedNodes = newManagedNodes`。
4. 更新：
    * New & Keep: 对于 `newManagedNodes` 中存在的所有 Hash（包含新增的和保留的），调用 `GlobalNodePool.AddNodeFromSub(node, subID)`。
    * Delete: 对于 `oldManagedNodes` 中存在但 `newManagedNodes` 中不存在的 Hash，调用 `GlobalNodePool.RemoveNodeFromSub(hash, subID)`。

> 注意：对于 "Keep" 的节点，我们也调用 `AddNodeFromSub`。因为 `AddNodeFromSub` 是幂等的，多调用一次无妨。同时也增强了一致性维护。

#### 订阅改名
订阅允许改名。订阅改名后，要重新 `AddNodeFromSub` 一遍节点，来保证 Tag 过滤器重新过滤。

#### EphemeralNode 后台清理服务
每隔 13～17 秒扫描所有 Ephemeral = True 的订阅。扫描其节点。如果一个节点已经连续熔断超过该订阅的 `EphemeralNodeEvictDelay`，就将其从订阅的 ManagedNodes 中移除，并调用 `RemoveNodeFromSub` 减引用。


### 节点唯一标识
sing-box 原版使用节点的名字 Tag 作为节点的 ID。但 Resin 使用 Node Hash 作为节点的全局唯一 ID。
* 计算方式：对节点配置（`Options`）的规范化 JSON 进行 128 位 xxHash 计算。参考附录中的 HashFromRawOptions。
* 去重：计算 Hash 时会忽略 `tag` 字段。这意味着来自不同订阅、但配置内容（如 IP、端口、密钥等）完全相同的节点，会被视为同一个节点。
* 作用：在全局范围内实现节点去重，共享连接状态与健康监测信息。

### 节点的 Tag
全局池中的节点没有 Tag 的概念。Tag 是订阅视图下的概念。
Tag 的统一格式是 `<订阅名>/<原始 Tag>`。
Platform 过滤时，通过 `NodeEntry.MatchTagFilter` 方法，反向查询 Referencing Subscriptions 的视图来获取 Tag。

#### 节点标签过滤规则

每项规则匹配 `<订阅名>/<Tag>`，仅首字符作为规则前缀，剩余内容按 Go 正则解析：

* 普通规则为 ANY，普通规则之间为 OR。
* `*` 前缀为 MUST，所有 MUST 都必须命中。
* `!` 前缀为 MUST_NOT，任意 MUST_NOT 命中即排除整个节点。

只有启用且仍持有该节点（未淘汰）的订阅贡献 Tag 和路由许可。正向条件必须由同一个 Tag 满足：所有 MUST 均命中，且 ANY 为空或至少一个 ANY 命中。MUST_NOT 检查这些订阅的所有 Tag，任一命中仍排除整个节点。

任一有效持有订阅的 `DefaultRoutingDisabled=false` 即可允许默认路由；若全部为 true，则需有同一个 Tag 满足全部正向条件，且至少一个非空白的 ANY 或 MUST 正则实际命中。空规则列表、空白正则、仅含排除规则均不算明确匹配，`.*` 算。此判断适用于所有 Platform（包括 Default）及筛选预览，其他过滤条件仍须满足。

### 由热路径 / 冷路径决定的设计决策
节点的路由是系统的热路径。不应在路由阶段现场执行节点池全量筛选；节点的增删、Platform 过滤器修改属于冷路径。
因此，我们选择给每个 Platform 维护一个可路由视图。Platform 配置修改时，全量重建该集合；节点增删时，相应地增删该集合中的 Hash。这样就把过滤的开销从热路径移到了冷路径。


## 节点健康管理

### 健康管理接口
运行时被动反馈与主动探测统一调用 `ApplyFeedback(hash, version, feedback)`。反馈包含网络结果、延迟、出口和错误中的相关项；只接受与当前节点出站版本匹配的非零版本反馈。

* 网络结果为成功时，重置 FailureCount 并清空 CircuitOpenSince；失败时递增计数，达到 MaxConsecutiveFailures 后熔断。被动反馈附带 PlatformID，对应平台禁用被动熔断时忽略失败计数，成功仍有效。
* 延迟为 nil 时只记录尝试时间，非空时更新 TD-EWMA；权威域名同时更新 LastAuthorityLatencyProbeAttempt。首次得到延迟样本时通知平台重新过滤。
* 出口探测总是更新 LastEgressUpdateAttempt；成功样本更新出口 IP、地区和 LastEgressUpdate，出口变化时通知平台重新过滤。

版本检查与状态修改在节点表的单节点原子更新中完成。外部通知、视图遍历及出站生命周期操作在原子更新之外执行。

#### 链式代理的健康反馈

链式代理使用同一套节点健康与熔断规则，失败计数按可确认的故障范围归属：

| 情况 | 失败计数 | 处理 |
|------|----------|------|
| 无健康兼容线路 | 不计节点失败 | 拒绝请求，不回退直连 |
| 链式请求成功，且能确认实际线路身份 | 清空落地和实际线路的连续失败计数 | 分别校验各自的出站版本 |
| 能确认线路服务器的 TCP 连接失败 | 仅计实际线路节点 | 达到熔断阈值后，线路失去候选资格，后续连接重选 |
| 无法确认故障发生在哪一跳 | 计落地整条链路失败 | 能确认实际线路身份时，调度线路独立探测 |
| 请求或探测被取消 | 不计节点失败 | 主动探测仍保留尝试时间与错误记录 |

分跳归因必须有连接阶段的直接证据。DNS 错误、一般握手或会话错误本身不足以证明线路服务器的 TCP 连接失败；协议未暴露足够证据时，按归属不明处理。正常连接结束不作为故障。

线路身份来自本次拨号或实际复用的连接，重选后的绑定不能代表旧连接。反馈分别校验对应节点的出站版本；无法确认线路身份时，不给线路记失败或调度线路探测。独立探测只判断线路自身健康，不用于反推原请求的故障位置。落地探测即使因线路故障失败，也应记录本次尝试。

### 熔断与恢复机制
Resin 使用计数器熔断机制保护系统稳定性。
* 默认状态：新节点加入系统时默认是熔断状态。包括订阅同步创建的新节点，以及启动恢复时从 `nodes_static` 注入但尚未被 `nodes_dynamic` 覆盖的节点。（节点默认不熔断其实也能工作，因为进入平台路由池的条件还有“有出口”与“有延迟”，已经有这层兜底在了。把默认状态改成熔断其实是为了逻辑上更清晰。另外，把没准备好的节点与熔断分为一类。前端进行过滤的时候，不会在健康过滤器下看到“待测”状态）
* 熔断触发：由 `ApplyFeedback` 接受的当前出站版本失败结果触发。当连续失败次数 >= 阈值时，节点进入熔断状态。熔断的节点会立即从所有 Platform 的可路由视图中移除，不再承载用户流量。
	* 用户代理流量的反馈携带 PlatformID；当对应 Platform 开启 `passive_circuit_breaker_disabled` 时，这类失败不会触发熔断。
	* 主动探测不携带 PlatformID，不受该平台配置影响。
* 熔断恢复：熔断后的节点依然保留在全局池中，接受 ProbeManager 的主动探测。当前出站版本的成功反馈到达后，节点立即恢复，再按过滤条件加入可路由视图。
* 熔断逻辑由全局代理池管理。禁止其他模块直接修改节点的熔断状态。

### 延迟统计 (TD-EWMA)
为了平滑网络抖动并保留时效性，系统使用 **TD-EWMA** 算法维护延迟。
* 多维度记录：延迟数据按 **域名 (eTLD+1)** 分桶记录在 `LatencyTable` 中。例如访问 `alpha.example` 的延迟与访问 `beta.example` 的延迟是分开记录的。
* 时间衰减：更新延迟时，旧值的权重随时间指数衰减。公式逻辑为：
  $$ \text{Weight} = e^{-\frac{\Delta t}{\text{LatencyDecayWindow}}} $$
  $$ \text{NewEWMA} = \text{OldEWMA} \times \text{Weight} + \text{NewLatency} \times (1 - \text{Weight}) $$
* 延迟统计由全局代理池管理。禁止其他模块直接修改节点的延迟统计。

### 主动探测
#### 出口探测
* 目标：全局节点池所有节点。
* 职责：定期刷新节点的出口 IP 与地区信息，确保路由策略（如同 IP 关联、地区过滤）的准确性。
* 探测时机与调度策略：每隔 13～17 秒全局扫描一次。调度依据是 `LastEgressUpdateAttempt`：对未来 15 秒内将会或者已经超过 `MaxEgressTestInterval` 的节点进行探测。另外，新的节点加入全局节点池时，需要立即进行一次出口探测。
* 探测动作：通过节点请求 `https://cloudflare.com/cdn-cgi/trace` (GET)。
* 结果处理：
    * 通过 `ApplyFeedback` 一次提交本次出站版本的网络结果、出口探测尝试和错误信息；无可用线路时不提交网络失败结果。
    * 请求成功时附带 Cloudflare 延迟，出口解析成功时附带 IP 和地区；失败仍记录出口探测尝试时间。

#### 主动延迟探测
* 目标：全局节点池所有节点。
* 职责：确保节点对关键域名的延迟数据保持鲜活。
* 探测时机：以下情况，需要对一个节点进行主动延迟探测：
	* `LastLatencyProbeAttempt` 已超过 `MaxLatencyTestInterval`
	* `LastAuthorityLatencyProbeAttempt` 已超过 `MaxAuthorityLatencyTestInterval`
* 调度策略：每隔 13～17 秒全局扫描一次，对未来 15 秒内将会或者已经满足探测时机的节点进行探测。
* 探测动作：对全局配置的延迟探测站点发起 HTTP GET 请求，优先测量 **TLS Handshake** 耗时；若未产生 TLS 握手事件（如连接复用或明文 HTTP），回退为请求级 RTT（请求发起到首字节/请求完成）。
* 结果处理：
    * 成功：通过 `ApplyFeedback` 提交本次出站版本的成功结果与延迟（`latency<=0` 时仅记录尝试，不写样本）。
    * 失败：提交本次出站版本的错误与延迟尝试；除无可用线路外，附带失败结果，连续失败将导致节点熔断。

#### 主动探测的并发控制
ProbeManager 采用 **双优先级队列 + 固定 worker 池** 的调度模型：
* **执行**：定期扫描器只负责把待探测节点入队；固定数量 worker 异步消费并执行探测。
* **优先级**：支持高/普通双队列。高队列非空时仍有 10% 概率抽取普通队列，避免普通任务长期饥饿。
* **限流**：异步并发由 worker 数量决定；同步探测接口（需要立即返回结果）不走异步队列限流路径。

某种底层传输的全局线路候选从空变为可用时，将等待中的链式落地加入探测队列，尽快恢复可用性。队列未接收的任务由周期扫描重试。

### 被动延迟探测

被动探测利用用户的真实业务流量来评估节点状态。相比主动探测，被动探测能提供更真实、更高频的反馈，且不消耗额外的网络资源。

#### 信号源
* **连通性信号**：
    * **HTTP 正向代理**：普通请求使用 `http.Client.Do`；`CONNECT` 隧道使用 `TcpDial` 与后续 tunnel copy 的结果。
    * **SOCKS5 正向代理**：使用 `TcpDial` 与后续 tunnel copy 的结果。
    * **反向代理**：`httputil.ReverseProxy` 的 `ErrorHandler` 回调。
    * 只要网络层建立连接成功（即便 HTTP 返回 500），通常提交成功反馈；网络握手失败、超时或连接被重置时提交失败反馈。无可用线路不计入落地失败。
* **延迟信号 (TLS Handshake)**：
    * 绝大多数业务流量为 HTTPS。Resin 的 HTTP 正向代理、SOCKS5 正向代理与反向代理均通过测量 **TLS Handshake RTT** 来评估节点延迟。
    * **隧道型正向代理（HTTP CONNECT / SOCKS5 CONNECT）**：包装目标连接，记录从写入 Client Hello (首字节) 到收到 Server Hello (由于 TCP 流式特性，通常是首个读操作) 的时间差。参考附录中的 `tlsLatencyConn` 实现。
    * **反向代理**：使用 `httptrace` 钩子监听 `TLSHandshakeStart` 与 `TLSHandshakeDone`。
		* 对于非 HTTPS 协议，不进行延迟统计。

#### 采样与反馈
为避免阻塞数据链路，所有被动探测数据的记录均为**异步**执行。
* **采样率**：100%。由于被动反馈极其廉价（仅为内存计数与原子操作），系统对所有业务流量进行采样。
* **尝试时间戳更新规则**：
    * 普通站点访问：更新 `LastLatencyProbeAttempt`。
    * 权威站点访问：更新 `LastLatencyProbeAttempt` 与 `LastAuthorityLatencyProbeAttempt`。
    * 访问失败时仍会记录尝试（反馈携带 Target，Latency 为 nil）。
* **反馈回路**：
    1. 流量经过代理。
    2. 代理捕获连接状态与握手耗时。
    3. 异步调用 `ApplyFeedback`，携带路由选定的节点 Hash、出站版本及相应结果或延迟。
    4. 全局节点池更新节点的 `FailureCount`、`CircuitOpenSince` 状态及 `LatencyTable`。

另外，如果节点的 Outbound 为空，跳过对其的探测，而不是记做失败。不能因为 Outbound 为空而把一个节点熔断。

## GeoIP 服务

Resin 内置了 GeoIP 服务，用于支持 Platform 的 RegionFilters 功能。

### 数据源与更新
* **数据格式**：使用通用 `mmdb` 格式（默认文件 `country.mmdb`）。
* **数据源**：默认从 `MetaCubeX/meta-rules-dat` GitHub Release 获取。下载到 Cache Dir。
* **自动更新**：
    * **调度**：支持 Cron 表达式配置更新时间（默认每天 07:00）。启动时检查 geoip 的 mtime 确认是否需要更新，启动后按照 CRON 更新。时区使用本地时间。
    * **原子性**：通过 `https://api.github.com/repos/MetaCubeX/meta-rules-dat/releases/latest`，下载到临时文件 -> 校验 SHA256 -> 原子 Rename 覆盖。
    * **可靠性**：下载失败时会自动尝试使用代理节点重试。
* **查询**：提供 `Lookup(ip netip.Addr) string` 接口，返回 ISO 3166-1 alpha-2 小写国家代码（如 "cn", "us", "hk"）。

## 节点路由策略
- 随机模式：从指定平台的节点池中，根据算法概率性选择一个节点。
- 粘性模式：
  - 逻辑：
    1. 初次请求（粘性路由表 Miss）：执行随机模式，记录分配节点的**出口 IP**。
    2. 后续请求（粘性路由表 Hit）：在租约有效且存在可用同 IP 节点时，系统优先让该 `[Platform:Account]` 的流量通过相同**出口 IP** 的节点转发；条件不满足时按既定路由流程重新分配。
  - 锚点：粘性锚定于“出口 IP”。如果多个节点出口 IP 相同，它们在粘性会话中可互换。
  - 租约释放：租约到期、节点不可达、或节点不再属于该平台时，属于路由表 Miss，旧租约释放。

### 路由数据结构

每个 Platform 维护自己**独立**的租约表。表结构：xsync.Map<Account, Lease>。Lease 包含：
* NodeHash：当前绑定的节点 Hash
* EgressIP：锚定的出口 IP
* Expiry：租约过期时间（UnixNano）。一个租约的过期时间固定，不会续期。
* LastAccessed：最后访问时间

另外，每个 Platform 维护一个出口 IP 租约数表 IPLoadStats。xsync.Map<EgressIP, int>。用于原子计数每个出口 IP 当前的租约数。当租约增加、删除的时候，都要相应更新 IPLoadStats。

### 路由整体流程
请求到来时，如果 Account 为空，走随机路由，并且不分配新租约表项；否则，查询租约表：
* 查到表项过期：删除表项，视为没查到。
* 没查到表项：使用随机路由算法，并分配一个新租约表项。
* 查到表项了，并且节点依然存在于 Platform 的可路由节点中，并且出口 IP 没变：使用这个节点。
* 查到表项了，但节点不存在于 Platform 的可路由节点中，或者节点的出口 IP 变了：使用同 IP 轮换，选个新节点，更新表项。


### 随机路由算法
随机模式采用 **P2C** 算法，结合延迟与负载进行加权选择。

#### 选择流程
若可路由集合为空：路由失败。
若可路由集合大小为 1，直接选择。
若可路由集合大小 >= 2：
3. 从 Platform 的可路由集合中随机挑选两个候选节点。
4. 比较两个候选节点的**综合评分**，选择评分较低者。
5. 我们信任 Platform 的可路由集合，不进行额外的节点可用性检查。当可路由集合大小为 0，路由失败，拒绝请求。

#### 综合评分公式
- **LeaseCount**：该节点出口 IP 在当前 Platform 被多少个活跃租约占用。从 IPLoadStats 获取。
- **Latency**：节点到目标域名的加权移动平均延迟（TD-EWMA），从节点的 LatencyTable 属性获取。
	- 如果这次要访问的目标站点在两个节点的 LatencyTable 中**都有记录**，且记录在 P2CLatencyWindow 时间内，两个节点的 Latency 值取 LatencyTable[目标站点]。
	- 否则，找到两个节点的 LatencyTable **共同都有**，且在 P2CLatencyWindow 时间内的权威站点，计算这些权威站点的平均延迟作为 Latency。
	- 如果上面都不满足，两个节点的 Latency 都为空。

> 也就是说，只在“两个候选都能算出同口径延迟”时，才用延迟比。只要不是共同可比（例如只有一个节点有数据），就把两者 Latency 视为空。

如果 Latency 为空，那么 $\text{Score} = \text{LeaseCount}$
如果 Latency 不为空，Score 取决于 Platform 的配置：
* 如果 Platform 配置的节点分配策略是“偏好低延迟”，那么 $\text{Score} = \text{Latency}$
* 如果是“偏好闲置 IP”，那么 $\text{Score} = \text{LeaseCount}$
* 如果“均衡”，那么 $\text{Score} = (\text{LeaseCount} + 1) \times \text{Latency}$

> Latency 为空时统一按 LeaseCount 打分（即使策略是 PREFER_LOW_LATENCY）。

评分越低越优。

### 同 IP 轮换细节
由于同 IP 轮换是冷路径，因此可以直接线性扫描 Platform 的可路由集合，选个延迟最小的同 IP 点节点。
如果找不到同 IP 点节点，就走随机分配。
注意：如果是同 IP 轮换，属于就地更新 Lease 的节点，不修改 Expiry。如果是随机分配，要释放旧租约，分配全新租约，Expiry 也是新的。

## 租约生命周期
| 事件 | 行为 |
|------|------|
| 首次请求 | 随机选择节点，创建 Lease |
| 后续请求 | 复用 Lease，更新 `LastAccessed` |
| 租约节点失效 | 就地修改 Lease 绑定的节点 |
| 同 IP 节点耗尽 | 释放 Lease，重新分配 |
| 租约过期 | 立刻清理 |

### 租约的过期清理机制
租约采用固定过期的机制，一个租约创建后不会续期。
租约过期后必须及时清理。因为需要及时释放失效租约来保证 `IPLoadStats` 的准确性。

运行一个后台服务，每隔 13～17 秒遍历所有 Platform 的租约表，清理过期的租约。

> 除了自然过期，也会有节点失效 / 节点出口 IP 改变导致租约失效的情况。但是这种情况处理起来比较麻烦，不能简单粗暴地删除租约。因为还有同 IP 节点轮转机制。目前暂定节点失效/出口 IP 改变的情况不归租约过期清理服务管，对 IPLoadStats 的准确度影响也不大。

## 持久化系统
数据持久化分为强持久化与弱持久化。强持久化不允许数据丢失，弱持久化允许一定程度的数据丢失。
强持久化数据写入 <RESIN_STATE_DIR>/state.db。
弱持久化数据写入 <RESIN_CACHE_DIR>/cache.db。

### 持久化需求
配置、平台、订阅需要强持久化，API 成功即可靠落盘。
节点、租约使用弱持久化。
启动恢复顺序必须稳定：先静态，再动态，再重建运行态索引。
必须避免持久化风暴、并发覆盖和分叉真源。

## 设计目标
持久化路径唯一，禁止“业务代码随手写盘”。

### 总体架构
StateEngine（单写入口）
所有业务写操作统一进入 StateEngine；模块禁止直接写数据库。

StateRepo（state.db）
保存强一致核心状态。

CacheRepo（cache.db）
保存弱一致运行时快照。

CacheFlushWorker
收集运行时脏数据，做批量、去抖、周期写入 cache.db。

BootstrapLoader
统一启动恢复流程，负责按固定顺序加载并注入内存管理器。

Resin 项目中所有的数据库都设计为单写，不会有多进程写入。

数据库 schema 使用 golang-migrate 做版本化 migration。无法无损映射到旧数据模型的 migration 不提供 down 文件；降级时必须恢复升级前的数据库备份。

### SQLite 数据模型
#### state.db
* system_config(config_json, version, updated_at_ns)
* platforms(id PK, name UNIQUE, sticky_ttl_ns, regex_filters_json, region_filters_json, reverse_proxy_miss_action, reverse_proxy_empty_account_behavior, reverse_proxy_fixed_account_header, allocation_policy, passive_circuit_breaker_disabled, updated_at_ns)
* subscriptions(id PK, name, url, update_interval_ns, enabled, default_routing_disabled, ephemeral, chain_proxy, chain_relay, created_at_ns, updated_at_ns)
* account_header_rules(url_prefix PK, headers_json, updated_at_ns)

> 订阅的 LastCheck、LastError、LastUpdate 不进行持久化。因为启动时总是会更新一次。

#### cache.db
* nodes_static(hash PK, raw_options_json, created_at_ns)
* nodes_dynamic(hash PK, failure_count, circuit_open_since, egress_ip, egress_updated_at_ns, last_latency_probe_attempt_ns, last_authority_latency_probe_attempt_ns, last_egress_update_attempt_ns, chain_proxy)
* node_latency(node_hash, domain, ewma_ns, last_updated_ns, chain_proxy, PK(node_hash,domain))。
* leases(platform_id, account, node_hash, egress_ip, expiry_ns, last_accessed_ns, PK(platform_id,account))。
* subscription_nodes(subscription_id, node_hash, tags_json, PK(subscription_id,node_hash))

> 备注
> node 不用持久化保存 error 状态。恢复的时候如果节点启动失败，自然会产生错误状态。

### 写入语义
强状态（配置/平台/订阅）走 StateEngine + state.db 事务，提交成功才返回成功。
弱状态（节点信息 / leases）走脏集合，批量写 cache.db。并且利用脏集合实现仅写脏数据，避免全量写。只有集合满或者定时器触发才 flush，避免频繁写盘。

由于 entry 的写回顺序无关紧要，因此采用脏集合而不是脏队列。脏集合的优势在于对于同一个元素的修改只会保留最后一次，避免重复写入。为每个数据库表构建一个 xsync 集合，key 是表的主键。value 的状态可以是 Upsert 或者 Delete。

在全局配置里定义写回容量阈值 CacheFlushDirtyThreshold（所有脏集合的元素数量总和超过阈值时写回）与写回时间阈值 CacheFlushInterval（多久没有写回了就写回一次）。

程序退出前要 flush 脏集合。

### 一致性修复
弱持久化丢一个窗口的数据，可能导致数据陈旧，这完全能接受。但是还可能造成数据不一致。
因此，需要写一个数据库一致性修复的功能。主要是做外键的一致性修复。推荐使用 ATTACH 联合两个数据库进行查询。
* 删除 subscription_nodes 中，subscription_id 不存在于 subscriptions，或者 node_hash 不存在于 nodes_static 的记录。
* 删除 nodes_static 中，hash 不存在于 subscription_nodes 的记录。
* 删除 nodes_dynamic 中，hash 不存在于 nodes_static 的记录。
* 删除 node_latency 中，node_hash 不存在于 nodes_static 的记录。
* 删除 leases 中，platform_id 不存在于 platforms，或者 node_hash 不存在于 nodes_static 的记录。

启动时，先执行一次一致性修复，再重新加载数据进行初始化。

### 启动恢复流程

启动恢复由 `BootstrapLoader` 组件负责。为了保证“只有一套数据管理系统”，恢复流程本质上是通过 `StateEngine` 读取快照，然后通过内存管理器的 `Load*` 专用接口注入状态。这些 `Load*` 接口仅更新内存状态，**不**触发持久化脏标记。

1. 数据库一致性检查
    * 在打开数据库后，立即执行 SQL 清理脚本（如上文“一致性修复”所述），移除孤儿数据，确保持久化数据的完整性。

2. 加载全局配置与静态资源
    * 从 `state.db` 加载 `system_config`，初始化全局配置。
    * 加载 `account_header_rules`，初始化反向代理识别规则。
    * 加载 `platforms`，初始化平台。此时平台均为空，无节点。
    * 加载 `subscriptions`，初始化订阅管理器。此时订阅均为空，无关联节点。

3. 加载节点基础数据
    * 从 `cache.db` 加载 `nodes_static`。
    * 节点分配非零、进程内唯一的出站版本，默认标记为熔断（`CircuitOpenSince=now`）；出站在订阅归属与缓存状态恢复后构建。
    * 将节点注入全局节点池（此时订阅集合为空）。

4. 重建订阅视图与节点持有关系
    * 从 `cache.db` 加载 `subscription_nodes`。
    * 对于每条记录 `(sub_id, node_hash, tags_json)`：
        * 找到对应的 Subscription 对象和 Node 对象。
        * 解析 `tags_json` 为 `[]string`。
        * 将 Node Hash 与 Tags 列表加入 Subscription 的视图 (`ManagedNodes`)。
        * 将 Subscription ID 加入 Node 的 `SubscriptionIDs` 集合。

5. 加载节点动态状态
    * 从 `cache.db` 加载 `nodes_dynamic`，更新节点的熔断状态、失败计数、出口 IP、探测尝试时间戳。若某节点缺少 `nodes_dynamic` 记录，则保留步骤 3 的默认熔断状态。
    * 恢复缓存测量的普通/链式模式，只加载模式匹配的 node_latency；不匹配的延迟丢弃。
    * 根据已恢复订阅归属聚合最终角色；若实际模式与缓存不同，失效旧测量。随后并行构建当前模式出站并更新线路候选视图。

6. 重建 Platform 可路由视图
    * 遍历所有 Platform。
    * 对每个 Platform，触发一次全量视图重建。
    * 重建逻辑复用运行时的标准流程：遍历所有已启用订阅的节点，进行相应筛选。

7. 恢复租约
    * 从 `cache.db` 加载 `leases`。
    * 租约信息加入租约表 与 IPLoadStats。

8. 启动后台服务
    * 第一批启动
        * CacheFlushWorker。需要首先启动，因为后面的服务很多都需要写持久化
        * GeoIP Updater（启动时检查 geoip 的 mtime 确认是否需要更新）
    * 第二批启动
        * ProbeManager（启动后正常进行周期性检查，不用像 订阅更新服务 强制全部重新检查一遍）
        * 结构化请求日志相关服务
        * 租约清理服务
        * EphemeralNode 后台清理服务
    * 第三批启动
        * 订阅更新服务（启动强制触发一轮全部订阅更新，不管是否过期。这是为了避免弱持久化丢节点。之后周期性检查）
    * 第四批启动
        * 统一入站服务（同一 `RESIN_PORT` 上承载控制面 API、WebUI、HTTP 正向代理、SOCKS5 正向代理与反向代理）

## 结构化请求日志
结构化请求日志记录每次代理请求的详细信息。日志记录动作由 `requestlog` 模块异步执行，确保不阻塞代理主流程。这些日志主要用于运维监控、审计与故障排查，不参与路由决策。

### 存储机制
日志存储基于 SQLite。

#### 分库滚动策略
* 文件存储：日志保存在 `RESIN_LOG_DIR` 的 `request_logs-<Timestamp>.db` 文件中。
* 自动滚动：当当前数据库文件大小超过配置阈值 (`RESIN_REQUEST_LOG_DB_MAX_MB`) 时，自动关闭当前 DB 并创建新 DB。
* 自动清理：系统启动与运行时会检查 DB 文件数量，保留最近的 `RESIN_REQUEST_LOG_DB_RETAIN_COUNT` 个文件，自动删除旧文件。
* 日志查询：查询所有的库。接受弱一致分页（日志查询是实时视图，容忍新日志插入导致分页边界变化）。按照时间戳优先，同时间戳按 UUID 排序的方法。

##### 异步写入与背压
* 内存队列：日志产生后首先进入内存队列。队列大小由 `RESIN_REQUEST_LOG_QUEUE_SIZE` 控制。
* 非阻塞丢弃：如果队列已满，新的日志记录会被直接丢弃。
* 批量提交：后台协程从队列取出日志，积累到一定数量 (`RESIN_REQUEST_LOG_QUEUE_FLUSH_BATCH_SIZE`) 或距离上次提交超过 `RESIN_REQUEST_LOG_QUEUE_FLUSH_INTERVAL` 时间间隔后，批量开启事务写入 SQLite。
* WAL 模式：数据库配置为 `PRAGMA journal_mode=WAL` 与 `synchronous=NORMAL`。

### 记录逻辑

#### 记录时机
日志记录发生于请求处理结束的 `defer` 阶段。这确保了无论是正常结束、超时取消，还是发生 Panic 被 Recover，都能准确记录请求的最终状态与耗时。

#### request_logs 表
* `id`：UUID 主键
* `ts_ns`：请求开始时间戳（Unix Nano）。
* `proxy_type`：代理类型。1=HTTP 正向代理，2=反向代理，3=SOCKS5 正向代理。
* `client_ip`：客户端 IP 地址。
* `platform_id`：所属平台 ID。
* `platform_name`：所属平台名称（快照）。
* `account`：所属账号。
* `target_host`：目标完整 Host (e.g., `www.alpha.example:443`)。
* `target_url`：目标完整 URL (e.g., `https://www.alpha.example/search?q=hello`)。HTTP 正向代理的 `CONNECT` 与 SOCKS5 正向代理请求为空。
* `node_hash`：出口节点的 Hash，链式代理时为落地节点。
* `node_tag`：出口节点展示 Tag (`<Subscription>/<Tag>`)。如果有多个订阅持有节点，选所属 subscription 创建最早的那个，同 subscription 选字典序最小的。
* `egress_ip`：实际出口 IP 地址，链式代理时为落地出口。
* `chain_proxy`：本次请求选中的出站是否为链式模式，取自实际出站快照，不根据当前订阅配置推断。旧日志默认 false。
* `relay_node_hash` / `relay_node_tag`：实际线路节点的 Hash 与名称快照；无法追踪时为空，不代表直连。
* `duration_ns`：请求耗时。隧道型请求（HTTP `CONNECT` / SOCKS5 `CONNECT`）记录隧道保留时长。
* `first_byte_duration_ns`：从请求开始到观测到上游首批响应字节的耗时；未观测到时为 `0`。
* `net_ok`：网络层是否成功 (0/1)。
* `http_method`：HTTP 方法。HTTP `CONNECT` 记录为 `CONNECT`；SOCKS5 正向代理无 HTTP 语义，记录为空字符串。
* `http_status`：HTTP 状态码。SOCKS5 正向代理无 HTTP 语义，记录为 `0`。
* `resin_error`：Resin 的逻辑错误码快照（如 `UPSTREAM_TIMEOUT`、`UPSTREAM_REQUEST_FAILED`、`NO_AVAILABLE_RELAY`）。
* `upstream_stage`：失败阶段（例如 `forward_roundtrip`、`connect_dial`、`connect_upstream_to_client_copy`）。
* `upstream_err_kind`：上游错误归类（例如 `dns_error`、`timeout`、`connection_refused`）。
* `upstream_errno`：提取到的 errno 码（例如 `ECONNREFUSED`）。
* `upstream_err_msg`：上游错误消息（归一化并截断）。
* `ingress_bytes`：下行字节数（从上游到客户端，header+body）。
* `egress_bytes`：上行字节数（从客户端到上游，header+body）。
* `payload_present`：是否包含 Payload (0/1)。
* `req_headers_len`：请求头长度（字节）。
* `req_body_len`：请求体长度（字节）。
* `resp_headers_len`：响应头长度（字节）。
* `resp_body_len`：响应体长度（字节）。
* `req_headers_truncated`：请求头是否被截断 (0/1)。
* `req_body_truncated`：请求体是否被截断 (0/1)。
* `resp_headers_truncated`：响应头是否被截断 (0/1)。
* `resp_body_truncated`：响应体是否被截断 (0/1)。

线路记录描述实际承载请求的连接。连接复用时沿用该连接建立时的线路身份；请求重试只采用本次实际使用的连接信息，无法确认时留空。协议内部为建立会话产生的连接不参与业务请求的线路记录。协议隐藏底层会话或请求在取得可观察连接前失败时，线路字段可以为空；是否为链式代理由 `chain_proxy` 单独表示。

#### request_log_payloads 表
采用双表设计，将“元数据”与“大体积载荷”分离，提高查询与存储效率。仅当 `payload_present=1` 时存在记录。存储详细的 Header/Body 二进制数据。

* `log_id`：外键，关联 `request_logs(id)`。级联删除。
* `req_headers`：BLOB，请求头数据。超过 `ReverseProxyLogReqHeadersMaxBytes` 部分被截断。
* `req_body`：BLOB，请求体数据。超过 `ReverseProxyLogReqBodyMaxBytes` 部分被截断。
* `resp_headers`：BLOB，响应头数据。超过 `ReverseProxyLogRespHeadersMaxBytes` 部分被截断。
* `resp_body`：BLOB，响应体数据。超过 `ReverseProxyLogRespBodyMaxBytes` 部分被截断。

#### 索引
* ts_ns
* proxy_type
* platform_id
* platform_id, account
* target_host
* egress_ip

## 数据统计
Resin 需要做实事与历史的统计数据，用于 Dashboard 展示。

### 统计项

#### 吞吐（网速）
* 统计实时的上行、下行网速。
* 每 `RESIN_METRIC_THROUGHPUT_INTERVAL_SECONDS` 作为一个统计窗口。
* 保留最近 `RESIN_METRIC_THROUGHPUT_RETENTION_SECONDS` 的历史数据。
* 只在全局视角统计。
* 不做持久化。

#### 流量消耗
* 统计累计上行、下行流量。
* 以 `UNIX_SECONDS % RESIN_METRIC_BUCKET_SECONDS == 0` 作为一个统计窗口。
* 只在全局视角统计。
* 持久化到 `metrics.db`。

#### 请求数
* 统计累计请求数。
* 以 `UNIX_SECONDS % RESIN_METRIC_BUCKET_SECONDS == 0` 作为一个统计窗口。
* 全局视角、每平台视角。
* 持久化到 `metrics.db`。

#### 连接数
* 统计实时的连接数。这里的连接指的是TCP 连接（一个打开的 socket / 一个 4 元组会话）。分为入站连接与出站连接。
  * 入站是客户端到 Resin 的连接数。从 accept 成功开始计数，直到该 socket 被关闭。包括：控制面 API / WebUI / HTTP 正向代理 / SOCKS5 正向代理 / 反向代理的所有客户端 TCP 连接、keep-alive 的空闲连接（idle）、HTTP `CONNECT` 与 SOCKS5 隧道仍在传输的客户端 socket。
  * 出站是 Resin 发起到目标站点/上游的 TCP socket 数，从 Dial 成功开始计数，直到该 socket 关闭。包括：HTTP `CONNECT` 与 SOCKS5 `CONNECT` 产生的到 target 的 TCP 连接、HTTP 正向代理普通请求到上游的 TCP 连接、反向代理到上游 origin 的 TCP 连接（包括连接池里 idle 的连接）、ProbeManager 的探测连接。
* 每 `RESIN_METRIC_CONNECTIONS_INTERVAL_SECONDS` 统计一次。
* 保留最近 `RESIN_METRIC_CONNECTIONS_RETENTION_SECONDS` 统计数据。
* 只在全局视角统计。
* 不做持久化。

#### 主动探测次数
* 统计主动延迟探测 与 主动 IP 探测的次数总和。发一次请求计做一次。
* 以 `UNIX_SECONDS % RESIN_METRIC_BUCKET_SECONDS == 0` 作为一个统计窗口。
* 全局视角。
* 持久化到 `metrics.db`。

#### 节点数量
* 统计全局池节点总数量、健康节点数量（未熔断且 Outbound 非空）、出口 IP 数量。
* 每 `RESIN_METRIC_BUCKET_SECONDS` 统计一次。支持手动按需一次性统计。手动按需统计不计入持久化。
* 持久化到 `metrics.db`。
* 全局视角。

#### Platform 节点数量
* 统计 Platform 的可路由节点数量与出口 IP 数量。
* 需要时一次性统计。
* Platform 视角。

#### 节点延迟分布
* 统计节点的延迟分布。延迟按照权威站点的平均延迟计算。给出分桶统计的结果。
* 需要时一次性统计。
* 全局视角、Platform 视角。

#### 访问延迟
* 统计最近的实际访问延迟分布。不包含所有 `is_connect=true` 的隧道时长（HTTP `CONNECT` / SOCKS5 `CONNECT`）。给出分桶统计的结果。
* 以 `UNIX_SECONDS % RESIN_METRIC_BUCKET_SECONDS == 0` 作为一个统计窗口。
* 持久化到 `metrics.db`。
* 全局视角、Platform 视角。

#### 访问成功率
* 统计实际访问成功率（net_ok）
* 以 `UNIX_SECONDS % RESIN_METRIC_BUCKET_SECONDS == 0` 作为一个统计窗口。
* 持久化到 `metrics.db`。
* 全局视角、Platform 视角。

#### 租约数量
* 每 `RESIN_METRIC_LEASES_INTERVAL_SECONDS` 统计一次。
* 保留最近 `RESIN_METRIC_LEASES_RETENTION_SECONDS` 统计数据。
* 不做持久化。
* Platform 视角。

#### 租约平均存活时间分布
* 统计租约的平均存活时间分布。记录 P1、P5、P50 存活时间。
* 以 `UNIX_SECONDS % RESIN_METRIC_BUCKET_SECONDS == 0` 作为一个统计窗口。
* 持久化到 `metrics.db`。
* Platform 视角。


### 统计实现

#### 目标与边界
* 统计覆盖数据面（HTTP 正向代理 / SOCKS5 正向代理 / 反向代理）与主动探测（ProbeManager）。
* 控制面 API、GeoIP 下载、订阅下载不计入吞吐/请求/连接统计。
* 热路径只允许 O(1) 原子更新，不允许 DB I/O、全局锁与高频内存分配。
* 指标按两类管理：
  * 实时指标：仅内存保存（用于 Dashboard 曲线）。
  * 历史指标：按 bucket 聚合后持久化到 `metrics.db`。

#### 模块职责
* `MetricsManager`：统计域服务唯一入口。对外统一提供写入事件接口与查询接口；提供实时曲线、历史 bucket、一次性快照查询能力；业务模块只与 `MetricsManager` 交互。
* 采用 xsync.Counter 作为热路径计数器。
* `RealtimeSampler`：周期采样，写实时 ring buffer。
* `BucketAggregator`：按 `RESIN_METRIC_BUCKET_SECONDS` 做窗口聚合。
* `MetricsRepo`：`metrics.db` 批量 upsert。

#### 事件模型（统一输入）
* `RequestFinishedEvent`：
  * 字段：`platform_id, proxy_type, is_connect, net_ok, duration_ns`。
  * `proxy_type` 取值：1=HTTP 正向代理，2=反向代理，3=SOCKS5 正向代理。
  * 用于请求数、成功率、访问延迟分布。
* `TrafficDeltaEvent`：
  * 字段：`ingress_bytes, egress_bytes`。
  * 用于吞吐与流量累计（字节增量统计）。
* `ConnectionLifecycleEvent`：
  * 字段：`direction(inbound|outbound), op(open|close)`。
  * 用于实时连接数。
* `ProbeEvent`：
  * 字段：`kind(egress|latency)`。
  * 用于主动探测次数。
* `LeaseEvent`：
  * 字段：`platform_id, account, op(create|replace|remove|expire)`。
  * 用于实时租约数量与租约存活时间统计。

#### 数据流
* 采集层：业务代码在关键生命周期发事件到 `MetricsManager`。
* 聚合层：
  * 高频 ticker（1s）从 Collector 读快照，生成实时点。
  * bucket ticker 在窗口边界触发历史聚合与落库。
* 存储层：`MetricsRepo` 单线程批量事务写入 `metrics.db`，失败重试但不阻塞热路径。

#### 连接数实现
* 入站连接：
  * 对统一入站 listener 包裹连接生命周期钩子；同一 `RESIN_PORT` 上的 HTTP 与 SOCKS5 连接都计入。
  * `Accept` 成功记 `open`，`Close` 记 `close`。
  * keep-alive idle、HTTP `CONNECT` hijack 后连接以及 SOCKS5 隧道连接自然计入（直到 socket 关闭）。
* 出站连接：
  * 对统一 Dial 抽象层做包装（包括代理转发与 Probe 使用的 Dial）。
  * Dial 成功记 `open`，连接关闭记 `close`。
  * 连接池 idle 连接仍处于 open 状态，直到真实 close 才扣减。

#### 各统计项落地规则
* 吞吐（实时）：
  * 基于 `TrafficDeltaEvent` 的累计值做差分，按采样周期换算 B/s。
* 流量消耗（历史）：
  * bucket 内累计 `TrafficDeltaEvent` 字节量，维度为全局。
* 请求数与成功率（历史）：
  * 由 `RequestFinishedEvent` 聚合 `total_requests` 与 `success_requests`，维度为全局 + platform。
* 访问延迟分布（历史）：
  * 只统计 `is_connect=false` 的请求；HTTP `CONNECT` 与 SOCKS5 `CONNECT` 明确排除。
  * 使用固定延迟桶聚合（每 `RESIN_METRIC_LATENCY_BIN_WIDTH_MS` 一个桶，溢出桶是 `RESIN_METRIC_LATENCY_BIN_OVERFLOW_MS`），维度为全局 + platform。
* 主动探测次数（历史）：
  * egress/latency probe 每发起一次请求记 1 次，维度为全局。
* 节点数量（历史 + 手动）：
  * 每 bucket 统计全局 `total_nodes / healthy_nodes / egress_ip_count` 并落库。
  * 同时提供手动即时统计（不落库），返回 `total_nodes / healthy_nodes / egress_ip_count / healthy_egress_ip_count`。
* Platform 节点数量（手动）：
  * 即时统计 `routable_node_count / egress_ip_count`，维度为 platform。
* 节点延迟分布（手动）：
  * 取权威域名延迟（LatencyAuthorities）做节点级汇总，再分桶返回；维度为全局 + platform。
* 租约数量（实时）：
  * 按 `RESIN_METRIC_LEASES_INTERVAL_SECONDS` 采样各平台当前 active lease 数，内存保留窗口。
* 租约存活时间分布（历史）：
  * 在 lease remove/expire 时记录该 lease 存活时长样本。
  * bucket 结束计算 P1/P5/P50，维度为 platform。

#### `metrics.db`
保存在 LOG_DIR。bucket ticker 在窗口边界触发落库。

模型：
按 bucket 表拆分，统一使用 `(bucket_start_unix, dimension...)` 作为主键：
* `metric_traffic_bucket(bucket_start_unix, ingress_bytes, egress_bytes)`
* `metric_request_bucket(bucket_start_unix, platform_id NULLABLE, total_requests, success_requests)`
* `metric_access_latency_bucket(bucket_start_unix, platform_id NULLABLE, buckets_json)`
* `metric_probe_bucket(bucket_start_unix, total_count)`
* `metric_node_pool_bucket(bucket_start_unix, total_nodes, healthy_nodes, egress_ip_count)`
* `metric_lease_lifetime_bucket(bucket_start_unix, platform_id, sample_count, p1_ms, p5_ms, p50_ms)`

说明：
* `platform_id=NULL` 表示全局视角。
* 支持 `platform` 维度的历史统计按 `platform_id` 存储，不依赖可变的 `platform_name`。

#### 时钟与窗口边界
* bucket 对齐规则：`bucket_start_unix = (ts_unix / RESIN_METRIC_BUCKET_SECONDS) * RESIN_METRIC_BUCKET_SECONDS`。
* 采样与聚合都基于单调时钟触发，避免 wall clock 回拨带来的重复窗口。
* 写库幂等：同一主键行使用 upsert，允许重试和重复提交。

#### 启动恢复与容错
* 实时 ring buffer 不恢复（重启后重新采样）。
* 历史统计直接从 `metrics.db` 读取；上一个未完成 bucket 允许丢失（弱一致，可接受）。
* 正常退出执行一次 flush，尽量写入当前可提交窗口。
* `metrics.db` 写失败只影响统计可见性，不影响代理主流程。




## WebAPI
### 概览

* Base URL：`http://<host>:${RESIN_PORT}/api/v1`
* Content-Type：`application/json; charset=utf-8`
* 鉴权：控制面 Admin Token
* 例外：存在少量数据面运维接口使用 `/{proxy_token}/api/v1/...` 形式，不走控制面 Admin Token 头鉴权。

实现 WebAPI 时，严禁在 API 层直接实现业务逻辑。

### 安全与鉴权
#### Admin API Token
* Header：`Authorization: Bearer <admin_token>`
* 失败返回：`401 Unauthorized`

当 `RESIN_ADMIN_TOKEN` 非空时，除了 `/healthz`，所有 `/api/v1/*` 请求都需要鉴权。  
当 `RESIN_ADMIN_TOKEN` 为空字符串时，控制面鉴权关闭。

### 通用约定

#### ID 与类型

* `platform_id`：UUID（不可变；路径与 Query 参数校验为小写 canonical 形式）
* `subscription_id`：UUID（不可变；路径与 Query 参数校验为小写 canonical 形式）
* `node_hash`：128-bit xxHash，**hex 字符串**（32 字符，大小写均可，例如 `"9f2c...e1a0"`）
* `egress_ip`：字符串（IPv4/IPv6）
* `region`：ISO 3166-1 alpha-2 小写（如 `"us"`, `"hk"`）
* `duration`：字符串（Go duration，如 `"30s"`, `"15m"`, `"24h"`）
* `timestamp`：RFC3339Nano（如 `"2026-02-10T12:34:56.123456789Z"`）

#### 响应包装

所有成功响应直接返回资源，例如 `{ "id": "...", "name": "Default", ... }`.

错误响应：

```json
{
  "error": {
    "code": "INVALID_ARGUMENT",
    "message": "sticky_ttl is invalid",
  }
}
```

#### 常见错误码

* `INVALID_ARGUMENT` (400)
* `NOT_FOUND` (404)
* `CONFLICT` (409) — 唯一约束冲突（如 platform name）
* `UNAUTHORIZED` (401)
* `PAYLOAD_TOO_LARGE` (413)
* `INTERNAL` (500)

#### 分页
* Query：`limit`（默认 50，最大 100000）、`offset`
* 响应：
```json
{
  "items": [ ... ],
  "total": 123,
  "limit": 50,
  "offset": 0
}
```

#### 排序
* Query：`sort_by`（排序字段）、`sort_order`（`asc` 或 `desc`，默认 `asc`）
* 每个列表端点定义自己支持的 `sort_by` 字段与默认排序。
* 不传 `sort_by` 时使用端点的默认排序。

#### PATCH 语义

* `PATCH` 使用受限的 JSON 对象 partial patch（**非 RFC 7396 JSON Merge Patch**）
* 更新成功返回更新后的完整资源。

#### 写接口请求体与字段校验约定

* 除明确声明“无请求体”的接口外，请求体必须是 JSON Object。
* 未声明字段、只读字段、类型不匹配一律返回 `400 INVALID_ARGUMENT`。
* 对于本规范中的 `PATCH` 接口，字段值为 `null` 视为非法输入（不支持删除字段）。
* 错误码映射优先使用端点内定义；未单独列出的场景按“常见错误码”处理。

### 系统

#### 健康检查
**GET** `/healthz`（无需鉴权）
返回：`200 OK`

```json
{ "status": "ok" }
```

#### 系统信息

**GET** `/system/info`
返回版本、构建信息、启动时间等。

```json
{
  "version": "1.0.0",
  "git_commit": "abc123",
  "build_time": "2026-02-10T01:02:03Z",
  "started_at": "2026-02-10T12:00:00Z"
}
```

#### 获取全局配置

**GET** `/system/config`

返回：

```json
{
  "request_log_enabled": true,
  "reverse_proxy_log_detail_enabled": false,
  "reverse_proxy_log_req_headers_max_bytes": 4096,
  "reverse_proxy_log_req_body_max_bytes": 1024,
  "reverse_proxy_log_resp_headers_max_bytes": 1024,
  "reverse_proxy_log_resp_body_max_bytes": 1024,
  "max_consecutive_failures": 3,
  "max_latency_test_interval": "1h",
  "max_authority_latency_test_interval": "3h",
  "max_egress_test_interval": "24h",
  "latency_test_url": "https://www.gstatic.com/generate_204",
  "latency_authorities": ["gstatic.com", "google.com", "cloudflare.com", "github.com"],
  "p2c_latency_window": "10m",
  "latency_decay_window": "10m",
  "cache_flush_interval": "5m",
  "cache_flush_dirty_threshold": 1000
}
```

#### 获取全局配置默认值

**GET** `/system/config/default`

返回内置默认配置（编译期默认值），不受当前运行中 `PATCH /system/config` 改动影响。

```json
{
  "request_log_enabled": true,
  "reverse_proxy_log_detail_enabled": false,
  "reverse_proxy_log_req_headers_max_bytes": 4096,
  "reverse_proxy_log_req_body_max_bytes": 1024,
  "reverse_proxy_log_resp_headers_max_bytes": 1024,
  "reverse_proxy_log_resp_body_max_bytes": 1024,
  "max_consecutive_failures": 3,
  "max_latency_test_interval": "1h",
  "max_authority_latency_test_interval": "3h",
  "max_egress_test_interval": "24h",
  "latency_test_url": "https://www.gstatic.com/generate_204",
  "latency_authorities": ["gstatic.com", "google.com", "cloudflare.com", "github.com"],
  "p2c_latency_window": "10m",
  "latency_decay_window": "10m",
  "cache_flush_interval": "5m",
  "cache_flush_dirty_threshold": 1000
}
```

#### 获取环境变量配置快照（只读）

**GET** `/system/config/env`

返回启动时解析的环境变量配置快照（不受运行时 `PATCH /system/config` 影响），并包含以下安全状态字段：
* `admin_token_set` / `proxy_token_set`：Token 是否已配置为非空。
* `admin_token_weak` / `proxy_token_weak`：Token 是否为弱口令。

说明：该接口不会返回 `RESIN_ADMIN_TOKEN` / `RESIN_PROXY_TOKEN` 明文。

#### 更新全局配置

**PATCH** `/system/config`
Body（partial patch 示例）：

```json
{
  "request_log_enabled": true,
  "cache_flush_dirty_threshold": 2000
}
```

字段要求：

* 必填字段：无
* 可改字段：仅允许 `GET /system/config` 返回的全部顶层字段。
* 不可改字段：未在配置对象中声明的任意字段。

关键校验（最小集）：

* duration 字段必须可解析。
* `latency_test_url` 必须是 `http/https` 绝对 URL。

错误码映射（最小集）：

* `400 INVALID_ARGUMENT`：空 patch、字段非法、类型错误、校验失败。

返回：更新后的 config。

### Endpoint

默认接入点的 `id` 固定为 `default`、`source` 为 `environment`、`read_only=true`。自定义接入点使用 UUID，保存于 `state.db`。

```json
{
  "id": "uuid|default",
  "port": 2260,
  "enabled": true,
  "allow_management": true,
  "allow_proxy": true,
  "require_proxy_auth_info": false,
  "allow_http_forward": true,
  "allow_http_reverse": true,
  "allow_socks5": true,
  "source": "environment|database",
  "read_only": false,
  "status": "active|starting|inactive|error",
  "last_error": ""
}
```

`enabled` 表示持久化的期望状态；`status` 与 `last_error` 表示 listener 的实际运行状态。两者可能在 listener 启动失败时不同，例如 `enabled=true`、`status=error`。

* **GET** `/endpoints`：支持 `limit` / `offset` 分页；默认接入点置顶，其余按端口升序排列后分页，返回 `{ "items": [...], "total": 1, "limit": 50, "offset": 0 }`。
* **POST** `/endpoints`：创建自定义接入点。请求可传 `enabled`；省略时默认为 `true` 并立即启动 listener，传 `false` 时只持久化配置且返回 `status=inactive`。
* **GET** `/endpoints/{endpoint_id}`：读取单个接入点。
* **PATCH** `/endpoints/{endpoint_id}`：更新 `enabled`、端口或能力。`enabled` 从 `true` 变为 `false` 时持久化禁用状态并关闭 listener；从 `false` 变为 `true` 时启动 listener，启动失败则回滚本次 patch。patch 后所有字段均未变化时直接返回当前状态，不写数据库、不更新 `updated_at`、不重新应用 listener。端口变更时先确认新 listener 可绑定，再关闭旧 listener；禁用状态下修改其他配置只保存配置，不启动 listener。
* **DELETE** `/endpoints/{endpoint_id}`：删除自定义接入点并关闭 listener。

端口范围为 1-65535 且全局唯一；管理页面与代理至少启用一项；启用代理时至少启用一种代理协议。默认接入点拒绝 PATCH 与 DELETE。

### Platform

#### Platform 模型

```json
{
  "id": "uuid",
  "name": "Default",
  "sticky_ttl": "30m",
  "regex_filters": ["*^sub1/.*", ".*hk.*", "!过期"],
  "region_filters": ["hk","us"],
  "routable_node_count": 123,
  "reverse_proxy_miss_action": "TREAT_AS_EMPTY|REJECT",
  "reverse_proxy_empty_account_behavior": "RANDOM|FIXED_HEADER|ACCOUNT_HEADER_RULE",
  "reverse_proxy_fixed_account_header": "Authorization\nX-Account-Id",
  "allocation_policy": "BALANCED|PREFER_LOW_LATENCY|PREFER_IDLE_IP",
  "passive_circuit_breaker_disabled": false,
  "updated_at": "2026-02-10T12:34:56Z"
}
```

#### 列出平台

**GET** `/platforms?keyword=&limit=&offset=&sort_by=&sort_order=`

支持的 `sort_by`：`name`、`id`、`updated_at`。默认按 `name` `asc` 排序。  
输出时内置 `Default` 平台固定置顶，其余平台按上述排序规则排列。

#### 创建平台

**POST** `/platforms`

Body：

```json
{
  "name": "Platform-A",
  "sticky_ttl": "168h",
  "regex_filters": ["^sub1/.*"],
  "region_filters": ["hk", "us"],
  "reverse_proxy_miss_action": "TREAT_AS_EMPTY",
  "reverse_proxy_empty_account_behavior": "ACCOUNT_HEADER_RULE",
  "reverse_proxy_fixed_account_header": "Authorization\nX-Account-Id",
  "allocation_policy": "BALANCED",
  "passive_circuit_breaker_disabled": false
}
```

字段要求：

* 必填字段：`name`
* 可选字段：`sticky_ttl`、`regex_filters`、`region_filters`、`reverse_proxy_miss_action`、`reverse_proxy_empty_account_behavior`、`reverse_proxy_fixed_account_header`、`allocation_policy`、`passive_circuit_breaker_disabled`
* 不可传字段：`id`、`updated_at`、`routable_node_count`
* 省略可选字段时，平台策略字段使用当前环境变量默认平台设置（`RESIN_DEFAULT_PLATFORM_*`）对应值；`passive_circuit_breaker_disabled` 默认 `false`

关键校验：

* `name`：trim 后需非空、全局唯一；不能为保留名 `Default` 或 `api`（大小写不敏感）；且不能包含 `.:|/\@?#%~`、空格、tab、换行、回车。
* `sticky_ttl`：合法 Go duration。
* `regex_filters`：节点标签过滤规则列表，语义与校验见“节点标签过滤规则”。
* `region_filters`：每项为 ISO 3166-1 alpha-2 小写代码。
* 枚举字段：`reverse_proxy_miss_action` 仅 `TREAT_AS_EMPTY|REJECT`；`reverse_proxy_empty_account_behavior` 仅 `RANDOM|FIXED_HEADER|ACCOUNT_HEADER_RULE`；`allocation_policy` 仅 `BALANCED|PREFER_LOW_LATENCY|PREFER_IDLE_IP`。
* `passive_circuit_breaker_disabled`：布尔值。设为 `true` 后，此 Platform 的用户代理请求失败不会增加节点熔断计数；主动探测不受影响。成功请求仍会清除节点连续失败计数并可恢复熔断节点。
* 组合约束：当 `reverse_proxy_empty_account_behavior=FIXED_HEADER` 时，`reverse_proxy_fixed_account_header` 必填；其值支持多行，每行一个合法 HTTP Header 字段名（会按顺序尝试提取）。

错误码映射（最小集）：

* `400 INVALID_ARGUMENT`：缺少必填、字段非法、类型错误、校验失败。
* `409 CONFLICT`：`name` 冲突或命中保留约束。

返回：`201 Created` + 平台对象

#### 获取平台

**GET** `/platforms/{platform_id}`

#### 更新平台
**PATCH** `/platforms/{platform_id}`

Body（partial patch 示例）：

```json
{
  "name": "Platform-B",
  "sticky_ttl": "72h"
}
```

字段要求：

* 必填字段：无
* 可改字段：`name`、`sticky_ttl`、`regex_filters`、`region_filters`、`reverse_proxy_miss_action`、`reverse_proxy_empty_account_behavior`、`reverse_proxy_fixed_account_header`、`allocation_policy`、`passive_circuit_breaker_disabled`
* 不可改字段：`id`、`updated_at`、`routable_node_count`

关键校验：与“创建平台”一致。

错误码映射（最小集）：

* `400 INVALID_ARGUMENT`：空 patch、不可改字段、字段校验失败。
* `404 NOT_FOUND`：`platform_id` 不存在。
* `409 CONFLICT`：修改目标为 `Default`，或 `name` 与其他平台冲突。

返回：更新后的平台对象。

#### 删除平台

**DELETE** `/platforms/{platform_id}`

请求体：无。

错误码映射（最小集）：

* `404 NOT_FOUND`：`platform_id` 不存在。
* `409 CONFLICT`：删除目标为 `Default` 平台。

返回：`204 No Content`

#### 重置平台为默认配置（Action）

**POST** `/platforms/{platform_id}/actions/reset-to-default`

行为：
* 将目标平台的可配置字段重置为当前环境变量默认平台设置（`RESIN_DEFAULT_PLATFORM_*`）。
* 重置后立即触发该平台可路由视图全量重建。
* 不删除该平台已有租约。

请求体：无。

错误码映射（最小集）：

* `404 NOT_FOUND`：`platform_id` 不存在。

返回：`200 OK` + 平台对象

#### 预览过滤器

**POST** `/platforms/preview-filter?limit=&offset=`

参数二选一：用现有平台配置预览，或传临时过滤器预览。

```json
{
  "platform_id": "uuid"
}
```

```json
{
  "platform_spec": {
    "regex_filters": ["^subA/.*"],
    "region_filters": ["hk", "us"]
  }
}
```

字段要求：

* 必填字段：`platform_id` 与 `platform_spec` 二选一，且只能出现一个。
* `platform_spec` 仅允许字段：`regex_filters`、`region_filters`。

关键校验（最小集）：

* `platform_id`：必须存在。
* `platform_spec.regex_filters`：同 Platform 的 `regex_filters`。
* `platform_spec.region_filters`：每项为 ISO 3166-1 alpha-2 小写代码。

错误码映射（最小集）：

* `400 INVALID_ARGUMENT`：二选一规则不满足、字段非法或校验失败。
* `404 NOT_FOUND`：`platform_id` 不存在。

按 Node 摘要模型返回节点列表。


#### 触发平台可路由视图全量重建（Action）

**POST** `/platforms/{platform_id}/actions/rebuild-routable-view`
API 阻塞到重建完成为止。

请求体：无。

错误码映射（最小集）：

* `404 NOT_FOUND`：`platform_id` 不存在。

返回：

```json
{ "status": "ok" }
```

### Subscription

#### Subscription 模型

```json
{
  "id": "uuid",
  "name": "sub-A",
  "source_type": "remote",
  "url": "https://example.com/sub",
  "content": "",
  "update_interval": "5m",
  "node_count": 1200,
  "healthy_node_count": 980,
  "ephemeral": false,
  "chain_proxy": false,
  "chain_relay": false,
  "ephemeral_node_evict_delay": "72h",
  "enabled": true,
  "default_routing_disabled": false,
  "created_at": "2026-02-10T12:00:00Z",
  "last_checked": "2026-02-10T12:10:00Z",
  "last_updated": "2026-02-10T12:09:58Z",
  "last_error": ""
}
```

`healthy_node_count` 规则：所属订阅启用，节点当前模式的出站就绪且未熔断。

远程订阅可返回只读的 `userinfo`，取自服务商的 `Subscription-Userinfo` 响应头。`upload`、`download`、`total` 的单位是字节，`expire` 为 RFC3339 时间。只有服务商明确返回 `expire=0` 时才有 `never_expires=true`。未提供或无效的字段会省略。

套餐信息只保存在内存中。刷新失败时保留上次成功的结果，成功刷新但没有有效套餐信息时清空。更换订阅地址立即清空，重启后等待首次成功刷新。

* `source_type=remote`：`url` 非空，`content` 为空字符串。
* `source_type=local`：`content` 非空，`url` 为空字符串。
* `chain_proxy`、`chain_relay`：默认 false，同一订阅不可同时为 true；WebUI 的落地、线路角色分别映射到这两个字段。

#### 列出订阅

**GET** `/subscriptions?enabled=&keyword=&limit=&offset=&sort_by=&sort_order=`

支持的 `sort_by`：`name`、`created_at`、`last_checked`、`last_updated`。默认按 `created_at` `asc` 排序。

#### 创建订阅

**POST** `/subscriptions`

Body：

```json
{
  "name": "sub-A",
  "source_type": "remote",
  "url": "https://example.com/sub",
  "update_interval": "5m",
  "enabled": true,
  "default_routing_disabled": false,
  "ephemeral": false,
  "chain_proxy": false,
  "chain_relay": false,
  "ephemeral_node_evict_delay": "72h"
}
```

```json
{
  "name": "sub-local",
  "source_type": "local",
  "content": "vmess://..."
}
```

字段要求：

* 必填字段：`name`，以及按 `source_type` 决定的源字段（`remote` 需要 `url`，`local` 需要 `content`）。
* 可选字段：`source_type`、`url`、`content`、`update_interval`、`enabled`、`default_routing_disabled`、`ephemeral`、`ephemeral_node_evict_delay`、`chain_proxy`、`chain_relay`
* 不可传字段：`id`、`node_count`、`healthy_node_count`、`created_at`、`last_checked`、`last_updated`、`last_error`
* 默认值：`update_interval="5m"`、`enabled=true`、`default_routing_disabled=false`、`ephemeral=false`、`ephemeral_node_evict_delay="72h"`、`chain_proxy=false`、`chain_relay=false`

关键校验（最小集）：

* `name`：trim 后非空。
* `source_type`：枚举 `remote|local`，默认 `remote`。
* `source_type=remote`：`url` 必填，且必须是 `http/https` 绝对 URL；`content` 不允许传非空值。
* `source_type=local`：`content` 必填且 trim 后非空；`url` 不允许传非空值。
* `update_interval`：合法 Go duration，且 `>=30s`。
* `ephemeral_node_evict_delay`：合法 Go duration，且 `>=0s`。
* `chain_proxy`、`chain_relay`：布尔值，不可同时为 true。

错误码映射（最小集）：

* `400 INVALID_ARGUMENT`：缺少必填、字段非法、类型错误、校验失败。

返回：`201 Created` + 订阅对象。

#### 获取订阅

**GET** `/subscriptions/{subscription_id}`

#### 更新订阅

**PATCH** `/subscriptions/{subscription_id}`

Body（partial patch 示例）：

```json
{
  "url": "https://example.com/sub-new",
  "enabled": false
}
```

字段要求：

* 必填字段：无
* 可改字段：`name`、`url`、`content`、`update_interval`、`enabled`、`default_routing_disabled`、`ephemeral`、`ephemeral_node_evict_delay`、`chain_proxy`、`chain_relay`
* 不可改字段：`id`、`source_type`、`node_count`、`healthy_node_count`、`created_at`、`last_checked`、`last_updated`、`last_error`

关键校验：与“创建订阅”一致。

互斥校验作用于 PATCH 合并后的完整订阅配置。由线路直接切换为落地时，须在同一请求中提交 `{"chain_relay": false, "chain_proxy": true}`。

错误码映射（最小集）：

* `400 INVALID_ARGUMENT`：空 patch、不可改字段、字段校验失败。
* `404 NOT_FOUND`：`subscription_id` 不存在。

返回：更新后的订阅对象。

#### 删除订阅

**DELETE** `/subscriptions/{subscription_id}`

请求体：无。

错误码映射（最小集）：

* `404 NOT_FOUND`：`subscription_id` 不存在。

返回：`204 No Content`

#### 手动触发订阅刷新（Action）

**POST** `/subscriptions/{subscription_id}/actions/refresh`
API 阻塞到更新完成为止。

请求体：无。

错误码映射（最小集）：

* `404 NOT_FOUND`：`subscription_id` 不存在。

返回：

```json
{ "status": "ok" }
```

#### 清理订阅中的异常节点（Action）

**POST** `/subscriptions/{subscription_id}/actions/cleanup-circuit-open-nodes`

行为：
* 清理该订阅内满足条件的节点：已熔断节点，或 `has_outbound=false` 且存在 `last_error` 的节点。

请求体：无。

错误码映射（最小集）：

* `400 INVALID_ARGUMENT`：`subscription_id` 非法。
* `404 NOT_FOUND`：`subscription_id` 不存在。

返回：

```json
{
  "cleaned_count": 12
}
```

### 反向代理 Account Header Rules

对应 `account_header_rules(url_prefix PK, headers_json...)`，并支持字典树最长前缀匹配。

#### Rule 模型

```json
{
  "url_prefix": "api.example.com/v1",
  "headers": ["Authorization", "x-api-key"],
  "updated_at": "2026-02-10T12:00:00Z"
}
```

#### 列出规则

**GET** `/account-header-rules?keyword=&limit=&offset=`

#### Upsert 规则（幂等）

**PUT** `/account-header-rules/{url_prefix...}`

url_prefix 不允许包含查询部分与 ? 字符。由于 `url_prefix` 通过路径参数传输，调用方应按 URL Path 规则编码（例如 `api.example.com/v1` 传为 `api.example.com%2Fv1`），服务端解码后参与匹配。

Body：

```json
{ "headers": ["Authorization"] }
```

字段要求：

* 必填字段：`headers`
* 可改字段：`headers`（`url_prefix` 由路径参数提供，不可在 body 修改）

关键校验（最小集）：

* `url_prefix`（path）：decode 后非空，且不能包含 `?`。
* `headers`：非空数组。
* `headers[]`：必须是合法 HTTP Header 名（token）。

错误码映射（最小集）：

* `400 INVALID_ARGUMENT`：字段缺失、类型错误或校验失败。

返回：`201 Created`（创建）或 `200 OK`（覆盖）+ 更新后的 rule。

#### 删除规则

**DELETE** `/account-header-rules/{url_prefix...}`

请求体：无。

错误码映射（最小集）：

* `400 INVALID_ARGUMENT`：`url_prefix` 非法。
* `400 INVALID_ARGUMENT`：不允许删除兜底规则 `*`。
* `404 NOT_FOUND`：规则不存在。

返回：`204 No Content`

#### 调试：给定 URL 解析会命中的规则

**POST** `/account-header-rules:resolve`
Body：

```json
{ "url": "https://api.example.com/v1/orders/123?a=1" }
```

字段要求：

* 必填字段：`url`

关键校验（最小集）：

* `url`：必须是 `http/https` 绝对 URL。

错误码映射（最小集）：

* `400 INVALID_ARGUMENT`：缺少 `url`、类型错误或 URL 非法。

返回：

```json
{
  "matched_url_prefix": "api.example.com/v1",
  "headers": ["Authorization"]
}
```

### Nodes（全局节点池）

#### Node 摘要模型

```json
{
  "node_hash": "....",
  "created_at": "2026-02-10T12:00:00Z",
  "egress_ip": "1.2.3.4",
  "region": "us",
  "failure_count": 0,
  "circuit_open_since": null,
  "last_egress_update": "2026-02-10T12:20:00Z",
  "last_latency_probe_attempt": "2026-02-10T12:21:00Z",
  "last_authority_latency_probe_attempt": "2026-02-10T12:21:00Z",
  "last_egress_update_attempt": "2026-02-10T12:20:00Z",
  "reference_latency_ms": 123.4,
  "tags": [
    {
      "subscription_id": "uuid1",
      "subscription_name": "sub-A",
      "tag": "sub-A/HK-01"
    }
  ],
  "last_error": "..."
}
```

#### NodeTag 模型
```json
{
  "subscription_id": "uuid",
  "subscription_name": "sub-A",
  "tag": "sub-A/HK-01",
}
```

#### 列出节点

**GET** `/nodes`
Query：
* `limit`：默认 50，最大 100000
* `offset`：分页偏移
* `platform_id`：只列出该 Platform 的“可路由集合”内节点（可选）
* `subscription_id`：只列出该订阅持有的节点（可选）
* `tag_keyword`：按节点展示 Tag（`<subscription_name>/<tag>`）做不区分大小写子串匹配（可选）
* `region`：hk/us/...（可选）
* `circuit_open`：true|false（可选）
* `has_outbound`：true|false（可选）
* `egress_ip`：IP 地址（可选）
* `probed_since`：RFC3339Nano（可选），按节点 `LastLatencyProbeAttempt` 过滤
* `sort_by`：排序字段（可选）
* `sort_order`：`asc` 或 `desc`（可选）

支持的 `sort_by`：`tag`、`created_at`、`failure_count`、`region`。其中 `tag` 表示按照节点 tag 排序。如果有多个 tag，按照所属 subscription 创建最早的那个。同 subscription 选字典序最小的。默认按 `tag` `asc` 排序。

`chain_proxy` 表示节点的当前角色是否为链式落地；`relay_node_hash`、`relay_node_tag` 表示当前有效绑定的线路，未分配或绑定失效时省略。读取节点信息只观察绑定，不触发线路分配。

Response：
```json
{
  "total": 1,
  "limit": 50,
  "offset": 0,
  "unique_egress_ips": 1,
  "unique_healthy_egress_ips": 1,
  "items": [
    {
      "node_hash": "9f2c0b1a6d3e4f5c8a9b0c1d2e3f4a5b",
      "created_at": "2026-02-10T12:00:00Z",

      "has_outbound": true,
      "last_error": "...",
      "circuit_open_since": null,
      "failure_count": 0,

      "egress_ip": "1.2.3.4",
      "region": "us",
      "last_egress_update": "2026-02-10T12:20:00Z",
      "last_latency_probe_attempt": "2026-02-10T12:21:00Z",
      "last_authority_latency_probe_attempt": "2026-02-10T12:21:00Z",
      "last_egress_update_attempt": "2026-02-10T12:20:00Z",

      "tags": [
        {
          "subscription_id": "3fa85f64-5717-4562-b3fc-2c963f66afa6",
          "subscription_name": "sub-A",
          "tag": "sub-A/HK-01"
        },
        {
          "subscription_id": "7b2a1c11-2222-4333-8d9f-1a2b3c4d5e6f",
          "subscription_name": "sub-B",
          "tag": "sub-B/HK-Backup"
        }
      ]
    }
  ]
}
```

`unique_egress_ips` 说明：
* 统计对象是“当前过滤条件命中的全部节点”（即分页前结果）。
* 不受 `limit` / `offset` 影响。
* 仅统计有有效 `egress_ip` 的节点（空值不计入）。

`unique_healthy_egress_ips` 说明：unique_egress_ips 中健康的部分。

#### 获取单个节点

**GET** `/nodes/{node_hash}`

#### 触发节点出口探测（Action）

**POST** `/nodes/{node_hash}/actions/probe-egress`

请求体：无。

校验规则：

* `node_hash` 必须为 32 位十六进制字符串（大小写均可）。

错误码映射（最小集）：

* `400 INVALID_ARGUMENT`：`node_hash` 格式非法。
* `404 NOT_FOUND`：节点不存在。

返回 cloudflare.com 在 TD-EWMA 后的延迟 `latency_ewma_ms`、出口 IP `egress_ip` 与地区 `region`。

#### 触发节点延迟探测（Action）

**POST** `/nodes/{node_hash}/actions/probe-latency`

请求体：无。

校验规则：

* `node_hash` 必须为 32 位十六进制字符串（大小写均可）。

错误码映射（最小集）：

* `400 INVALID_ARGUMENT`：`node_hash` 格式非法。
* `404 NOT_FOUND`：节点不存在。

返回 LatencyTestURL 的站点在 TD-EWMA 后的延迟 `latency_ewma_ms`。

### Leases

#### Lease 模型

```json
{
  "platform_id": "uuid",
  "account": "acc1",
  "node_hash": "....",
  "node_tag": "sub-A/HK-01",
  "egress_ip": "1.2.3.4",
  "expiry": "2026-02-10T13:00:00Z",
  "last_accessed": "2026-02-10T12:59:50Z"
}
```

#### 列出租约（按平台）

**GET** `/platforms/{platform_id}/leases?account=&fuzzy=&limit=&offset=&sort_by=&sort_order=`

Query（可选）：
* `account`：账号过滤。默认精确匹配。
* `fuzzy`：是否启用账号模糊匹配，取值仅支持 `true`/`false`。
  * 当 `fuzzy=true` 时，`account` 按“大小写不敏感的包含匹配”过滤。
  * 当未提供 `account` 时，`fuzzy` 不生效。
  * `fuzzy` 非 `true/false` 时返回 `400 INVALID_ARGUMENT`。

支持的 `sort_by`：`account`、`expiry`、`last_accessed`。默认按 `expiry` `asc` 排序。

#### 获取租约

**GET** `/platforms/{platform_id}/leases/{account}`

#### 释放租约（运维手动驱逐）

**DELETE** `/platforms/{platform_id}/leases/{account}`

请求体：无。

校验规则：

* `platform_id` 必须是合法 UUID。
* `account` 路径参数 URL decode 后 trim 非空。

行为：删除租约表项。

错误码映射（最小集）：

* `400 INVALID_ARGUMENT`：路径参数非法。
* `404 NOT_FOUND`：平台不存在或租约不存在。

返回：`204 No Content`

#### 释放全部租约

**DELETE** `/platforms/{platform_id}/leases`

请求体：无。

行为：删除该平台所有租约。

错误码映射（最小集）：

* `400 INVALID_ARGUMENT`：`platform_id` 非法。
* `404 NOT_FOUND`：平台不存在。

返回：`204 No Content`

#### 平台出口 IP 负载统计

**GET** `/platforms/{platform_id}/ip-load?limit=&offset=&sort_by=&sort_order=`

支持的 `sort_by`：`egress_ip`、`lease_count`。默认按 `lease_count` `desc` 排序。

```json
{
  "total": 2,
  "limit": 50,
  "offset": 0,
  "items": [
    { "egress_ip": "1.2.3.4", "lease_count": 120 },
    { "egress_ip": "2.2.2.2", "lease_count": 98 }
  ]
}
```

### Proxy Token Actions（数据面运维）

说明：以下接口不使用 `Authorization: Bearer` 控制面鉴权，而是通过路径中的 `proxy_token` 鉴权。  
当 `RESIN_PROXY_TOKEN` 为空时，该接口仍可用：`proxy_token` 路径段不做值校验（例如 `/any-dummy-token/api/v1/...` 或 `//api/v1/...` 都可命中该接口）。

#### 继承租约（Action）

**POST** `/{proxy_token}/api/v1/{platform_name}/actions/inherit-lease`

Body：

```json
{
  "parent_account": "acc-parent",
  "new_account": "acc-child"
}
```

字段要求：

* 必填字段：`parent_account`、`new_account`
* 路径字段：`platform_name` 为平台名称（非 UUID）

关键校验（最小集）：

* `platform_name`、`parent_account`、`new_account` trim 后必须非空。
* `new_account` 必须与 `parent_account` 不同。
* `parent_account` 必须存在有效租约，且租约未过期。

错误码映射（最小集）：

* `400 INVALID_ARGUMENT`：字段非法或校验失败。
* `404 NOT_FOUND`：平台不存在，或父租约不存在/已过期。

返回：

```json
{ "status": "ok" }
```

### Request Logs

#### 查询日志列表

**GET** `/request-logs`
Query（建议）：
* `from`: 时间窗起始，可选，RFC3339Nano
* `to`: 时间窗结束，可选，RFC3339Nano
* `limit`: 分页大小，可选，默认 50，最大 100000
* `cursor`: 游标分页位置，可选。由上一页返回的 `next_cursor` 透传。
* `platform_id`: 平台ID，可选
* `platform_name`: 平台名称，可选（精确匹配）
* `account`: 账号，可选
* `target_host`: 目标主机，可选
* `egress_ip`: 出口IP，可选
* `proxy_type`: 代理类型，可选。`1=HTTP 正向代理`，`2=反向代理`，`3=SOCKS5 正向代理`
* `net_ok`: 网络是否成功，可选，`true`/`false`
* `http_status`: HTTP状态码，可选
* `fuzzy`: 是否启用模糊匹配，可选，`true`/`false`

`fuzzy=true` 时，`platform_id`、`platform_name`、`account`、`target_host` 使用不区分大小写的子串匹配；不传或 `false` 时为精确匹配。

返回结果按照时间倒序排序。返回摘要（不含 payload）：

```json
{
  "limit": 50,
  "has_more": true,
  "next_cursor": "Mzc2MDkzNDA3MDAwMDAwMDA6Y2RjYjVkZmQtMDQ2MC00ZjIzLWFlZWEtMWEzMjE2NmY2Y2I4",
  "items": [
    {
      "id": "uuid",
      "ts": "2026-02-10T12:34:56.123Z",
      "proxy_type": 2,
      "client_ip": "10.0.0.1",
      "platform_id": "uuid",
      "platform_name": "Default",
      "account": "acc1",
      "target_host": "www.alpha.example:443",
      "target_url": "https://www.alpha.example/search?q=hello",
      "node_hash": "....",
      "node_tag": "sub-A/HK-01",
      "egress_ip": "1.2.3.4",
      "chain_proxy": false,
      "relay_node_hash": "",
      "relay_node_tag": "",
      "duration_ms": 532,
      "first_byte_duration_ms": 120,
      "net_ok": true,
      "http_method": "GET",
      "http_status": 200,
      "resin_error": "",
      "upstream_stage": "",
      "upstream_err_kind": "",
      "upstream_errno": "",
      "upstream_err_msg": "",
      "ingress_bytes": 1024,
      "egress_bytes": 512,
      "payload_present": false,
      "req_headers_len": 0,
      "req_body_len": 0,
      "resp_headers_len": 0,
      "resp_body_len": 0,
      "req_headers_truncated": false,
      "req_body_truncated": false,
      "resp_headers_truncated": false,
      "resp_body_truncated": false
    }
  ]
}
```

说明：当 `proxy_type=3`（SOCKS5 正向代理）时，`target_url=""`、`http_method=""`、`http_status=0`；其余字段仍按统一请求日志契约返回。`first_byte_duration_ms=0` 表示未观测到上游首字节。

#### 获取单条日志

**GET** `/request-logs/{log_id}`

#### 获取 payload

**GET** `/request-logs/{log_id}/payloads`
返回（base64 编码）：

```json
{
  "req_headers_b64": "....",
  "req_body_b64": "....",
  "resp_headers_b64": "....",
  "resp_body_b64": "....",
  "truncated": {
    "req_headers": false,
    "req_body": true,
    "resp_headers": false,
    "resp_body": true
  }
}
```

### GeoIP

#### GeoIP 状态

**GET** `/geoip/status`

```json
{
  "db_mtime": "2026-02-12T07:00:00Z",
  "next_scheduled_update": "2026-02-13T07:00:00Z"
}
```

#### GeoIP 查询（调试）

**GET** `/geoip/lookup?ip=1.2.3.4`

```json
{
  "ip": "1.2.3.4",
  "region": "us"
}
```

#### GeoIP 批量查询（调试）

**POST** `/geoip/lookup`

```json
{
  "ips": ["1.2.3.4", "8.8.8.8"]
}
```

```json
{
  "results": [
    { "ip": "1.2.3.4", "region": "us" },
    { "ip": "8.8.8.8", "region": "us" }
  ]
}
```

#### 触发 GeoIP 立即更新（Action）

**POST** `/geoip/actions/update-now`
API 阻塞到更新完成

请求体：无。

错误码映射（最小集）：

* `500 INTERNAL`：下载或校验失败。

返回：

```json
{ "status": "ok" }
```

### 数据统计（用于 Dashboard）

#### 目标
* 为 Dashboard 提供只读查询接口，不在 API 层做二次聚合业务逻辑。
* 与 MetricsManager 的“实时 ring buffer + 历史 bucket + 一次性快照”三类能力一一对应。
* 保持全局视角与 Platform 视角的边界一致，不支持的维度组合直接返回 `400 INVALID_ARGUMENT`。
* 接口保持原子化，不提供固定聚合总览端点；前端按需组合请求。

#### 通用约定
* Dashboard 端点统一前缀：`/api/v1/metrics`
* 默认返回：
```json
{
  "items": [ ... ]
}
```
* 时间参数：
  * `from`、`to`：RFC3339Nano，可选。
  * 默认：`to=now`，`from=to-1h`。
  * 要求 `from < to`，否则 `400 INVALID_ARGUMENT`。
* `platform_id`：
  * 仅在支持 Platform 维度的端点可用。
  * 指定了不存在的平台时返回 `404 NOT_FOUND`。

#### 实时曲线（内存 ring buffer）

##### 吞吐（全局）
**GET** `/metrics/realtime/throughput?from=&to=`

```json
{
  "step_seconds": 1,
  "items": [
    {
      "ts": "2026-02-12T12:00:01Z",
      "ingress_bps": 12345,
      "egress_bps": 23456
    }
  ]
}
```

##### 连接数（全局）
**GET** `/metrics/realtime/connections?from=&to=`

```json
{
  "step_seconds": 5,
  "items": [
    {
      "ts": "2026-02-12T12:00:05Z",
      "inbound_connections": 220,
      "outbound_connections": 180
    }
  ]
}
```

##### 租约数量（全局/Platform）
**GET** `/metrics/realtime/leases?platform_id=&from=&to=`

* `platform_id` 可选：不传（或空字符串）返回全局聚合，传值返回指定平台。

```json
{
  "platform_id": "",
  "step_seconds": 5,
  "items": [
    {
      "ts": "2026-02-12T12:00:05Z",
      "active_leases": 612
    }
  ]
}
```

#### 历史曲线（`metrics.db` bucket）

##### 流量消耗（全局）
**GET** `/metrics/history/traffic?from=&to=`

```json
{
  "bucket_seconds": 3600,
  "items": [
    {
      "bucket_start": "2026-02-12T11:00:00Z",
      "bucket_end": "2026-02-12T12:00:00Z",
      "ingress_bytes": 123456789,
      "egress_bytes": 223456789
    }
  ]
}
```

##### 请求数与成功率（全局/Platform）
**GET** `/metrics/history/requests?from=&to=&platform_id=`

```json
{
  "bucket_seconds": 3600,
  "items": [
    {
      "bucket_start": "2026-02-12T11:00:00Z",
      "bucket_end": "2026-02-12T12:00:00Z",
      "total_requests": 100000,
      "success_requests": 99700,
      "success_rate": 0.997
    }
  ]
}
```

##### 访问延迟分布（全局/Platform）
**GET** `/metrics/history/access-latency?from=&to=&platform_id=`

```json
{
  "bucket_seconds": 3600,
  "bin_width_ms": 100,
  "overflow_ms": 3000,
  "items": [
    {
      "bucket_start": "2026-02-12T11:00:00Z",
      "bucket_end": "2026-02-12T12:00:00Z",
      "sample_count": 45678,
      "buckets": [
        { "le_ms": 99, "count": 1000 },
        { "le_ms": 199, "count": 2500 },
        ...
        { "le_ms": 2999, "count": 42 }
      ],
      "overflow_count": 8
    }
  ]
}
```

`le_ms` 为桶的闭区间上界（即 `(n+1)*bin_width_ms - 1`）；`>= overflow_ms` 的样本计入 `overflow_count`。

##### 主动探测次数（全局）
**GET** `/metrics/history/probes?from=&to=`

```json
{
  "bucket_seconds": 3600,
  "items": [
    {
      "bucket_start": "2026-02-12T11:00:00Z",
      "bucket_end": "2026-02-12T12:00:00Z",
      "total_count": 12000
    }
  ]
}
```

##### 节点数量（全局）
**GET** `/metrics/history/node-pool?from=&to=`

```json
{
  "bucket_seconds": 3600,
  "items": [
    {
      "bucket_start": "2026-02-12T11:00:00Z",
      "bucket_end": "2026-02-12T12:00:00Z",
      "total_nodes": 1500,
      "healthy_nodes": 1400,
      "egress_ip_count": 420
    }
  ]
}
```

##### 租约平均存活时间分布（Platform）
**GET** `/metrics/history/lease-lifetime?platform_id=&from=&to=`

```json
{
  "platform_id": "uuid",
  "bucket_seconds": 3600,
  "items": [
    {
      "bucket_start": "2026-02-12T11:00:00Z",
      "bucket_end": "2026-02-12T12:00:00Z",
      "sample_count": 3200,
      "p1_ms": 120000,
      "p5_ms": 300000,
      "p50_ms": 7200000
    }
  ]
}
```

#### 一次性快照（实时计算，不落库）

##### 全局节点池快照
**GET** `/metrics/snapshots/node-pool`

```json
{
  "generated_at": "2026-02-12T12:00:00Z",
  "total_nodes": 1500,
  "healthy_nodes": 1400,
  "egress_ip_count": 420,
  "healthy_egress_ip_count": 360
}
```

##### Platform 可路由节点快照
**GET** `/metrics/snapshots/platform-node-pool?platform_id=`

```json
{
  "generated_at": "2026-02-12T12:00:00Z",
  "platform_id": "uuid",
  "routable_node_count": 800,
  "egress_ip_count": 260
}
```

##### 节点延迟分布快照（全局/Platform）
**GET** `/metrics/snapshots/node-latency-distribution?platform_id=`

```json
{
  "generated_at": "2026-02-12T12:00:00Z",
  "scope": "global|platform",
  "bin_width_ms": 100,
  "overflow_ms": 3000,
  "sample_count": 1400,
  "buckets": [
    { "le_ms": 99, "count": 120 },
    { "le_ms": 199, "count": 300 },
    ...
    { "le_ms": 2999, "count": 40 }
  ],
  "overflow_count": 6
}
```

* `platform_id` 仅在 `scope=platform` 时返回。

#### Dashboard 端点与统计项映射
* 吞吐（实时）：`GET /metrics/realtime/throughput`
* 流量消耗（历史）：`GET /metrics/history/traffic`
* 请求数（历史）：`GET /metrics/history/requests`
* 连接数（实时）：`GET /metrics/realtime/connections`
* 主动探测次数（历史）：`GET /metrics/history/probes`
* 节点数量（历史 + 快照）：`GET /metrics/history/node-pool`、`GET /metrics/snapshots/node-pool`
* Platform 节点数量（快照）：`GET /metrics/snapshots/platform-node-pool`
* 节点延迟分布（快照）：`GET /metrics/snapshots/node-latency-distribution`
* 访问延迟（历史）：`GET /metrics/history/access-latency`
* 访问成功率（历史）：`GET /metrics/history/requests`（由 `success_requests / total_requests` 计算）
* 租约数量（实时）：`GET /metrics/realtime/leases`
* 租约平均存活时间分布（历史）：`GET /metrics/history/lease-lifetime`

## 其他细节

### GeoIP 下载与订阅下载的错误重试机制抽象
GeoIP 与订阅的下载都有错误重试的需求。
第一次使用本地网络下载。如果网络层面失败，再尝试两次从 Default 平台随机选代理节点进行下载。不使用任何退避算法，失败立刻重试。
这套机制要抽象出来，不能在 GeoIP 和订阅下载中都单独实现一遍。

## Resin 全局设置
### 环境变量设置项（不支持热更新）
* RESIN_CACHE_DIR：缓存目录。默认 /var/cache/resin
* RESIN_STATE_DIR：配置目录。默认 /var/lib/resin
* RESIN_LOG_DIR：日志目录。默认 /var/log/resin
* RESIN_LISTEN_ADDRESS：Resin 统一监听地址。默认 `0.0.0.0`
* RESIN_PORT：Resin 默认接入点端口（控制面 API + WebUI + HTTP 正向代理 + SOCKS5 正向代理 + 反向代理）。默认 2260；该接入点只读，自定义接入点保存在 `state.db`。
* RESIN_API_MAX_BODY_BYTES：控制面 API（`/api/*`）请求体最大字节数。超限返回 `413 PAYLOAD_TOO_LARGE`。仅作用于控制面，不作用于 HTTP 正向代理 / SOCKS5 正向代理 / 反向代理数据面。默认 1048576（1 MiB）。

核心设置：
* `RESIN_MAX_LATENCY_TABLE_ENTRIES`：每个节点延迟表中“普通站点 LRU 区”的最大表项数。默认 12，最大 32（超限启动失败）。
* `RESIN_PROBE_CONCURRENCY`：节点探测的最大并发数量。默认 1000，最大 10000（超限启动失败）。
* `RESIN_GEOIP_UPDATE_SCHEDULE`：GeoIP 数据库自动更新的 Cron 表达式。默认 "0 7 * * *"。
* `RESIN_DEFAULT_PLATFORM_STICKY_TTL`：默认平台粘性会话时长。默认 "168h"。
* `RESIN_DEFAULT_PLATFORM_REGEX_FILTERS`：默认平台节点标签过滤规则（JSON 字符串数组）。默认 `[]`。
* `RESIN_DEFAULT_PLATFORM_REGION_FILTERS`：默认平台地区过滤器（JSON 字符串数组，小写 ISO 3166-1 alpha-2）。默认 `[]`。
* `RESIN_DEFAULT_PLATFORM_REVERSE_PROXY_MISS_ACTION`：默认平台反代 miss 行为。枚举：`TREAT_AS_EMPTY|REJECT`。默认 `TREAT_AS_EMPTY`。
* `RESIN_DEFAULT_PLATFORM_REVERSE_PROXY_EMPTY_ACCOUNT_BEHAVIOR`：默认平台在反代 Account 为空时的行为。枚举：`RANDOM|FIXED_HEADER|ACCOUNT_HEADER_RULE`。默认 `ACCOUNT_HEADER_RULE`。
* `RESIN_DEFAULT_PLATFORM_REVERSE_PROXY_FIXED_ACCOUNT_HEADER`：默认平台固定提取 Header 列表（多行，每行一个 Header）。仅当上项为 `FIXED_HEADER` 时必须至少提供一个合法 Header。默认 `Authorization`。
* `RESIN_DEFAULT_PLATFORM_ALLOCATION_POLICY`：默认平台分配策略。枚举：`BALANCED|PREFER_LOW_LATENCY|PREFER_IDLE_IP`。默认 `BALANCED`。
* `RESIN_PROBE_TIMEOUT`：单次探测请求超时。默认 "15s"。
* `RESIN_RESOURCE_FETCH_TIMEOUT`：资源下载（订阅/GeoIP）单次尝试超时。默认 "30s"。
* `RESIN_NODE_DNS_UPSTREAMS`：Resin 托管节点域名解析上游，JSON 字符串数组。默认值为 `["https://doh.pub/dns-query","https://dns.alidns.com/dns-query","tls://223.5.5.5?sni=dns.alidns.com","local"]`；设置后完全按数组顺序作为 failover 链。仅作用于内部 sing-box builder 解析节点域名，不影响订阅下载、GeoIP 下载等其他资源下载路径。
  * 支持：`local`、`udp://host[:port]`、`tcp://host[:port]`、`tls://host[:port]?sni=name`、`quic://host[:port]?sni=name`、`https://host[:port][/path]?sni=name&bootstrap=local`、`h3://host[:port][/path]?sni=name&bootstrap=local`。
  * 默认端口由传输类型决定：UDP/TCP 为 53，DoT/DoQ 为 853，DoH/H3 为 443；DoH/H3 默认路径为 `/dns-query`。
* `RESIN_PROXY_BYPASS`：不走代理节点的目标规则，默认空。用分号、逗号或换行分隔；命中规则的 HTTP 正向代理、SOCKS5 正向代理与反向代理请求会由 Resin 本机直连目标。支持精确主机、`*`/`?` 通配符、CIDR 网段与 `<local>`（无点号本地域名），例如 `localhost;127.*;10.*;172.16.0.0/12;192.168.*;<local>`。

日志相关配置：
* `RESIN_REQUEST_LOG_QUEUE_SIZE`：日志写入队列大小。至少是 RESIN_REQUEST_LOG_QUEUE_FLUSH_BATCH_SIZE 的两倍。默认 8192。
* `RESIN_REQUEST_LOG_QUEUE_FLUSH_BATCH_SIZE`：批量写入数据库的大小。默认 4096.
* `RESIN_REQUEST_LOG_QUEUE_FLUSH_INTERVAL`：写库间隔。默认 "5m"。
* `RESIN_REQUEST_LOG_DB_MAX_MB`：SQLite 当前活动日志数据库的最大字节数。默认 512。
* `RESIN_REQUEST_LOG_DB_RETAIN_COUNT`：保留的日志数据库文件总数（滚动日志），默认 2。

认证设置：
* 启动时会先加载当前工作目录下的 `.env` 文件（文件不存在则忽略；格式错误则拒绝启动）；系统或 shell 已设置的环境变量优先于 `.env`。
* `RESIN_AUTH_VERSION`：可选的认证解析版本。未设置或为空时默认 `V1`；非空时仅允许 `V1`。
* `RESIN_ADMIN_TOKEN`：访问 WebAPI 的认证 Token。环境变量必须定义；允许为空字符串。为空时关闭控制面鉴权。
* `RESIN_PROXY_TOKEN`：访问代理的认证 Token。环境变量必须定义；允许为空字符串。为空时关闭 HTTP 正向代理 / 反向代理鉴权，并使 SOCKS5 允许 `NO AUTH`；非空时不能取保留值 `api`、`healthz`、`ui`，不能包含 `.:|/\@?#%~`，且不能包含空格、tab、换行、回车。
  * 对 SOCKS5 而言：当 Token 非空时，RFC1929 密码必须等于 `RESIN_PROXY_TOKEN`；当 Token 为空时，仍可通过 RFC1929 的 `username` 字段传递 `Platform/Account` 身份。
* 当 Token 非空但强度较弱时，WebUI 首页会显示安全告警条幅（不阻止启动）。

数据统计设置：
* `RESIN_METRIC_THROUGHPUT_INTERVAL_SECONDS`：统计网速的时间间隔，默认 2s。
* `RESIN_METRIC_THROUGHPUT_RETENTION_SECONDS`：保留网速统计数据的时间，默认 3600s。
* `RESIN_METRIC_BUCKET_SECONDS`：统计窗口大小，默认 3600s。
* `RESIN_METRIC_CONNECTIONS_INTERVAL_SECONDS`：统计连接数的时间间隔，默认 15s。
* `RESIN_METRIC_CONNECTIONS_RETENTION_SECONDS`：保留连接数统计数据的时间，默认 18000s。
* `RESIN_METRIC_LEASES_INTERVAL_SECONDS`：统计租约数量的时间间隔，默认 5s。
* `RESIN_METRIC_LEASES_RETENTION_SECONDS`：保留租约数量统计数据的时间，默认 18000s。
* `RESIN_METRIC_LATENCY_BIN_WIDTH_MS`：延迟统计桶大小，默认 100ms。
* `RESIN_METRIC_LATENCY_BIN_OVERFLOW_MS`：延迟统计溢出值，默认 3000ms。

### 节点默认 DNS 解析链
Resin 托管节点的默认域名解析使用 `RESIN_NODE_DNS_UPSTREAMS` 的环境变量默认值：
1. `https://doh.pub/dns-query`
2. `https://dns.alidns.com/dns-query`
3. `tls://223.5.5.5?sni=dns.alidns.com`
4. `local`

说明：
* 正常情况下，优先使用前 3 个安全 DNS 上游。
* 当前 3 个安全 DNS 上游全部失败时，降级回退到 `local`，保证节点仍可解析和连通。
* `doh.pub` 与 `dns.alidns.com` 这两个 DoH 域名自身的 bootstrap 解析继续使用 `local`。
* 此默认 DNS 链仅作用于 Resin 内部 sing-box builder 上下文中的默认域名解析；订阅下载、GeoIP 下载等其他下载路径仍保持原有行为。
* 如需私有 DNS，可通过 `RESIN_NODE_DNS_UPSTREAMS` 覆盖默认链。该变量只接受 URI 字符串数组，例如 `["udp://10.0.0.53","local"]`；不支持对象格式，也不透传完整 sing-box DNS 配置。

### 运行时全局设置项（支持热更新）
Resin 支持通过 API (`PATCH /system/config`) 动态调整大部分全局运行参数。配置文件存储于数据库。
以下所有配置项支持热更新。

#### 基础设置
资源下载（订阅/GeoIP）HTTP 请求固定携带 User-Agent。默认值为 `clash.meta`。

不使用 `sing-box` 作为默认 User-Agent 的原因是：sing-box 版本更新较快，部分订阅源返回的 sing-box 专用订阅格式并不一定兼容最新版 sing-box，使用 `clash.meta` 作为默认值更稳定。

#### 请求日志设置
* `RequestLogEnabled`: 是否开启请求日志记录。此开关实时生效。默认 True。
* `ReverseProxyLogDetailEnabled`: 是否记录反向代理的详细日志（请求/响应头与体）。默认 False。
* `ReverseProxyLogReqHeadersMaxBytes`: 记录请求头的最大字节数。默认 4KB。
* `ReverseProxyLogReqBodyMaxBytes`: 记录请求体的最大字节数。默认 1KB。
* `ReverseProxyLogRespHeadersMaxBytes`: 记录响应头的最大字节数。默认 1KB。
* `ReverseProxyLogRespBodyMaxBytes`: 记录响应体的最大字节数。默认 1KB。

#### 健康检查参数
* `MaxConsecutiveFailures`: 触发熔断的连续失败次数阈值。默认 3。
* `MaxLatencyTestInterval`: 节点最大延迟探测间隔。最小 30 秒。默认 1 小时。
* `MaxAuthorityLatencyTestInterval`: 权威域名（如 cloudflare.com）的最大延迟探测间隔。最小 30 秒。默认 3 小时。
* `MaxEgressTestInterval`: 节点出口 IP 探测的最大间隔。最小 30 秒。默认 1 天。

#### 探测设置
* `LatencyTestURL`: 主动延迟探测的目标 URL。默认 `https://www.gstatic.com/generate_204`。一定属于 LatencyAuthorities 之一。如果不属于就加入。
* `LatencyAuthorities`: 权威域名列表。默认 `["gstatic.com", "google.com", "cloudflare.com", "github.com"]`。

#### P2C 选路设置
* `P2CLatencyWindow`: 在 P2C 选路时，仅考虑该时间窗口内更新过的延迟数据。默认 10 分钟。
* `LatencyDecayWindow`: TD-EWMA 算法的时间衰减窗口。默认 10 分钟。

#### 持久化设置
* `CacheFlushInterval`: 运行时脏数据（Cache）刷盘到磁盘的时间间隔。默认 5 分钟。
* `CacheFlushDirtyThreshold`: 触发刷盘的脏数据条目数阈值。默认 1000。

> `EphemeralNodeEvictDelay` 不属于全局配置，已改为订阅级字段 `ephemeral_node_evict_delay`（默认 72h）。


# WebUI 布局

## 总览
WebUI 分为登录态与控制台态。未登录时进入登录页；登录后使用统一的控制台外壳（左侧导航 + 右侧内容区）。

统一 API 请求使用当前会话令牌收到 `401` 时，清除内存与 localStorage 中的管理员令牌，由登录守卫跳转至登录页并保留当前路径为 `next`。显式传入令牌的登录校验失败仅显示错误；旧请求的 `401` 不会清除请求期间已更换的新令牌。

左侧导航包含：
* 总览看板
* 平台管理
* 订阅管理
* 节点池
* 接入点
* 请求头规则
* 请求日志
* 资源
* 系统配置

页面左下角提供语言切换与退出登录入口。

左下角区域包含安全告警（如 Token 为空或强度弱）、语言切换与退出登录按钮。右侧内容区各页面基本采用“页面标题 + 操作区 + 主内容卡片（表格/图表/表单）”结构。

## 总览看板
页面顶部有时间范围选择（最近 1h / 6h / 24h）。

上方是 4 个 KPI 卡片：
* 实时吞吐
* 实时连接数
* 节点健康率
* 活跃租约数

下方是图表网格，包含吞吐趋势、连接峰值、节点延迟分布、节点池趋势、请求统计、流量累计、探测任务量。页面会显示加载/错误提示条。

## 平台管理
顶部是平台列表头部，右侧有搜索、新建、刷新。

主体使用卡片网格展示平台，每张卡片显示平台名称、类型、过滤器数量、租约时长、可路由节点数与更新时间，底部有分页。

点击“新建”会弹出新建平台表单，包含名称、租约时长、反代策略、分配策略、Account 提取 Header、正则过滤与地区过滤。点击平台卡片进入平台详情页。

## 平台详情
页面顶部有“返回列表”和“刷新”按钮。

先展示平台头部信息卡（ID、类型、更新时间、策略摘要），并提供“可路由节点”快捷入口到节点池。

点击平台卡片，进入详细页面。主区域为 Tab：
* 监控：展示平台级 KPI、趋势图、延迟分布、节点快照。
* 配置：编辑平台策略与过滤规则并保存。
* 运维：重置默认配置、清除所有租约、删除平台。

## 订阅管理
整体是“筛选工具栏 + 订阅表格 + 分页”。

工具栏包含状态过滤、关键词搜索、新建、刷新。表格行支持预览节点池、编辑、手动刷新、删除。

订阅支持配置链式代理角色，规则见“链式代理”章节。

点击“新建”弹出订阅创建表单，包含名称、更新间隔、订阅来源（远程 URL / 本地内容）、临时订阅开关、临时节点驱逐延迟、默认不被平台路由开关、启用开关。

点击表格行会打开订阅 Drawer，内含订阅配置编辑（基础信息、错误状态）与运维操作（手动刷新、清理失效节点、删除订阅）。

## 节点池
顶部为多条件过滤区，支持节点名、平台、订阅、区域、出口 IP、状态筛选，并提供刷新/重置按钮。

中部为节点表格，展示节点标签、出口、延迟、探测时间、失败次数、状态、创建时间等，并支持分页。

点击表格行打开节点详情 Drawer，展示节点状态、别名标签与运维操作（出口探测、延迟探测）。

## 接入点
页面以分页的单列卡片按自然阅读顺序展示端口、运行状态、已启用能力和代理认证策略。

默认接入点显示只读锁定状态。自定义接入点提供编辑与删除图标操作。

## 请求头规则
页面顶部工具栏包含搜索、新建、调试、刷新。

主体为规则表格，展示 URL 前缀与 Header 列表。每行可编辑和删除（兜底 `*` 规则不可删除）。

点击“新建”会弹出创建规则弹窗。点击行会打开规则编辑 Drawer。点击“调试”会打开规则测试弹窗，输入 URL 后可查看命中前缀和命中请求头。

## 请求日志
页面标题区有日志开关状态徽标，并可跳转系统配置。

筛选区分两行：时间/平台/账号/目标主机，以及代理类型/出口 IP/网络状态/HTTP 状态，并提供刷新、重置操作。

下方是日志表格（时间、代理、平台账号、目标、HTTP、网络、耗时、流量、节点），使用游标分页。节点信息区分最终出口与前置线路，无法追踪线路时明确标示。

点击日志行打开详情 Drawer，包含日志摘要、诊断信息、目标与节点信息、报文内容（请求/响应 Tab）。

## 资源
页面分两块：
* GeoIP 数据库状态：显示数据库更新时间与下次计划更新时间，支持刷新和“立即更新”。
* 单 IP 查询：输入 IP 后查询地区并展示结果。

## 系统配置
页面采用左右布局：
* 左侧主区：运行时配置表单（基础/健康检查、请求日志、探测与路由、持久化）与静态配置只读信息。
* 右侧侧栏：变更摘要、字段变更列表、Patch JSON 预览（可手动编辑）、保存与重置草稿按钮。

## 登录页
登录页是单卡片布局，输入 Admin Token 后进入控制台。

# 附录

## ExtractDomain 实现
```go
import (
	"net"
	"net/url"
	"strings"

	"golang.org/x/net/publicsuffix"
)

// ExtractDomain 从 host:port 字符串中提取有效的主域名 (eTLD+1)。
//
// 示例:
//
//	"www.alpha.example:443" -> "alpha.example"
//	"api.sina.com.cn"      -> "sina.com.cn"
//	"192.168.1.1:8080"     -> "192.168.1.1"
//	"localhost"            -> "localhost"
//	"[::1]:80"             -> "::1"
func ExtractDomain(target string) string {
	// 如果是 URL (包含 :// 或以 // 开头)，先解析出 Host
	if strings.Contains(target, "://") || strings.HasPrefix(target, "//") {
		if u, err := url.Parse(target); err == nil && u.Host != "" {
			target = u.Host
		}
	}

	host := target

	// 分离端口
	// net.SplitHostPort 可以处理 "host:port" 和 "[ipv6]:port"
	if h, _, err := net.SplitHostPort(host); err == nil {
		host = h
	} else {
		// 如果分离失败（例如没有端口），我们需要手动处理 IPv6 的方括号
		// 例如 "[::1]" -> "::1"
		if strings.HasPrefix(host, "[") && strings.HasSuffix(host, "]") {
			host = host[1 : len(host)-1]
		}
	}

	// 使用 Public Suffix List 提取主域名 (eTLD+1)
	// 如果是 IP 地址、localhost 或顶级后缀（如 "co.uk"），这里会返回 error
	if domain, err := publicsuffix.EffectiveTLDPlusOne(host); err == nil {
		return domain
	}

	// 兜底策略：如果提取失败（比如是 IP 地址或内网域名），直接返回 host
	return host
}
```

## HashFromRawOptions 实现
```go
import (
	"encoding/json"

	"github.com/zeebo/xxh3"
)

// NodeHash is a 16-byte unique identifier for a node.
type NodeHash [16]byte

func hashBytes128(input []byte) NodeHash {
	sum := xxh3.Hash128(input)
	// sum.Bytes() returns [16]byte in LittleEndian
	return NodeHash(sum.Bytes())
}

// HashFromRawOptions calculates canonical node hash from raw uncanonicalized options.
// If JSON parsing fails, it falls back to hashing raw bytes directly.
func HashFromRawOptions(rawOptions []byte) NodeHash {
	var generic map[string]any
	if err := json.Unmarshal(rawOptions, &generic); err == nil {
		delete(generic, "tag")
		if canonical, err := json.Marshal(generic); err == nil {
			return hashBytes128(canonical)
		}
	}
	return hashBytes128(rawOptions)
}
```

## tlsLatencyConn 实现
```go
// tlsLatencyConn 包装 net.Conn 以测量 TLS 握手延迟。
// 它通过劫持并分析流量特征（Client Hello 发出时间 vs Server Hello 收到时间）来估算 RTT。
type tlsLatencyConn struct {
	net.Conn
	// ... fields
	state     uint32 // 0=init, 1=handshake_started, 2=done
	startTime int64
}

func (c *tlsLatencyConn) Write(b []byte) (int, error) {
	// Fast path: 握手已完成
	if atomic.LoadUint32(&c.state) != 0 {
		return c.Conn.Write(b)
	}

	n, err := c.Conn.Write(b)

	// 捕获第一个写入包 (Client Hello)，开始计时
	if n > 0 && err == nil {
		if atomic.CompareAndSwapUint32(&c.state, 0, 1) {
			atomic.StoreInt64(&c.startTime, time.Now().UnixNano())
		}
	}
	return n, err
}

func (c *tlsLatencyConn) Read(b []byte) (int, error) {
	// Fast path: 并非握手阶段
	if atomic.LoadUint32(&c.state) != 1 {
		return c.Conn.Read(b)
	}

	n, err := c.Conn.Read(b)

	// 捕获第一个读取包 (Server Hello)，结束计时
	if n > 0 && err == nil {
		if atomic.CompareAndSwapUint32(&c.state, 1, 2) {
			startNano := atomic.LoadInt64(&c.startTime)
			if startNano > 0 {
				latency := time.Duration(time.Now().UnixNano() - startNano)
				// 异步上报延迟...
				go c.recordLatency(latency)
			}
		}
	}
	return n, err
}
```

## httptrace Latency Probe 实现 (反向代理)
```go
// ReverseProxy 中使用 httptrace 测量 TLS 握手延迟
// 这种方式利用 Go 标准库钩子，无需劫持底层连接
func (p *ReverseProxy) ServeHTTP(w http.ResponseWriter, r *http.Request) {
    // ...
    var tlsStart time.Time
    if protocol == "https" {
        trace := &httptrace.ClientTrace{
            TLSHandshakeStart: func() {
                tlsStart = time.Now()
            },
            TLSHandshakeDone: func(cs tls.ConnectionState, err error) {
                if err == nil && !tlsStart.IsZero() {
                    latency := time.Since(tlsStart)
                    // 异步记录延迟（latency=nil 时仅记录尝试）
                    go p.health.ApplyFeedback(result.NodeHash, result.NodeVersion, node.Feedback{
                        Target: domain, Latency: &latency,
                    })
                }
            },
        }
        requestCtx = httptrace.WithClientTrace(requestCtx, trace)
    }
    // ...
}
```

## GeoIP 查询参考

```go
import (
	"net"
	"net/netip"
	"strings"

	"github.com/oschwald/maxminddb-golang"
)

// 查询 IP 地区：直接调用 maxminddb reader
func lookupRegion(dbPath string, ip netip.Addr) string {
	reader, _ := maxminddb.Open(dbPath)
	defer reader.Close()

	var result struct {
		Country struct {
			ISOCode string `maxminddb:"iso_code"`
		} `maxminddb:"country"`
	}
	_ = reader.Lookup(net.IP(ip.AsSlice()), &result)
	return strings.ToLower(result.Country.ISOCode) // 返回 ISO 3166-1 alpha-2 小写代码，如 "cn", "us"
}
```
