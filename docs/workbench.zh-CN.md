# IEDLab 调试工作台

选定 IED 后打开“工程选点与报告”。一次设备路径可以筛选关联测点，可导出点表或与当前 MMS 连接核对类型和数据集顺序。报告卡片通过真实 MMS 订阅 URCB/BRCB 并总召，日志显示成员、包含原因和 EntryID。BRCB 可填写十六进制续传游标。运行时不支持的 DO 会显示诊断，工程目录仍可查看。

[English](workbench.md) | 简体中文

IEDLab 将命令行调试和浏览器工作台整合为一个 Go 程序。前端静态文件嵌入可执行文件，支持离线使用。应用从当前源码工作树运行。

## 先跑一个完整流程

```sh
go run ./cmd/iedlab serve -http 127.0.0.1:8080
```

打开 `http://127.0.0.1:8080`，点击 **Load sample / 载入示例**，选择 **BayIED / S1**，再点击 **Start simulator / 启动模拟设备**。示例模型与 SCD 用例共用 [internal/sample/bay.scd](../internal/sample/bay.scd)。

1. 监听地址填写 `127.0.0.1:8102`，也可以用端口 `0` 自动选择空闲端口。
2. 第一次保留 GOOSE **Memory** 模式。工作台实际编码 Ethernet 帧，再经内存链路收包，交给 GOOSE 订阅状态机验证。
3. 选中 `XCBR1.Pos.stVal`，在右侧点击 **OPEN / CLOSE**。网页操作会建立到模拟服务端的 MMS 连接，发送完整 Oper，再显示模型反馈。
4. 勾选 **Block controls / 闭锁控制** 后再执行，查看日志里的拒绝原因。
5. 选择 `MMXU1.TotW.mag.f`，填入 JSON 数字，点击 **Apply value / 应用采集值**。值、现有品质和新时标在同一批采集中生效。
6. 点击 **Connect client / 连接 MMS 客户端**，展开 `BayIEDCTRL` 域，选择 `MMXU1$MX$TotW$mag$f`。这次读值通过实际 TCP 请求完成，日志会显示服务端访问。
7. 在 **Datasets & GOOSE** 页查看 FCDA 顺序、APPID、VLAN、重传时间和 ExtRef 输入绑定。
8. 选中测量点（如 `MMXU1.TotW.mag.f`），在检查器 **数值模拟 / VALUE SIMULATION** 区选择模式：范围随机、累加/累减、正弦或粘贴序列值。运行中的点带 `SIM` 徽标；录波文件在 **录波回放** 页导入后把通道映射到点位即可回放。

左侧逻辑节点树可过滤点表，搜索框同时匹配对象引用和 MMS item。勾选 **Structures** 可以查看结构，结构按有序 JSON 数组编辑。右上角语言按钮切换主要界面的中英文。

## 导入自己的工程文件

点击 **导入 SCL**，将文件拖入页面，或在启动时预载。

```sh
go run ./cmd/iedlab serve -file path/to/model.scd
```

解析器按已实现的 SCL 范围接受 SCD、ICD、CID 文件。选中源 IED 和服务端 AP 后即可浏览。导入文档和独立设备实例保存在进程内，重启后需要重新导入或使用启动参数预载。

点名、声明类型、静态数据集和 GSE 地址由现有 `scl` 包解析。文件错误及超出支持范围的配置会直接显示原因。纯客户端 AP 可查看它声明的 GOOSE 输入。

## R-GOOSE 与 R-SV

导入 SCL，选择声明数据流的 IED/AP，打开 **可路由流**。SCL 提供数据集布局、流标识、配置版本和建议 APPID，支持普通控制块和显式声明 `R-GOOSE`、`R-SV` Protocol 的控制块。UDP 地址、实际 APPID 和 HMAC 密钥通过表单填写。发布端采集模型现值，编辑测点或运行数值模拟都会更新 UDP 流。订阅端验证来源和 HMAC 后显示解码数据、会话序号、采样计数与拒绝统计。[单播与组播示例](../examples/routable/workbench/README.zh-CN.md)

| HTTP 请求 | 用途 |
|---|---|
| `GET /api/devices/{id}/routable-streams` | 查找所选设备的数据流引用、数据集、confRev 和建议 APPID |
| `GET /api/routable/interfaces` | 列出可用于 IPv4 组播的网卡和地址 |
| `POST /api/devices/{id}/routable-routes` | 传入 `stream`、`role`、`delivery`、`address`、数字 `appid`、`keyId` 和 `keyHex` 启动一条发布或订阅路由 |
| `GET /api/routable/routes` | 查询端点状态、最新数据、计数及最近拒绝原因 |
| `DELETE /api/routable/routes/{id}` | 停止路由并释放 UDP 套接字 |

订阅时 `role` 填 `subscribe`，`peer` 填发布端源 IP 或 IP:端口。发布时 `role` 填 `publish`，可用 `bind` 固定本地 IP 或源端口。组播使用 `delivery: "multicast"`，在 `address` 输入 IPv4 组地址和端口，指定 `interface`。发布端 `ttl` 默认为 1。`simulation` 用于添加或接纳仿真报文标志。按周期采样的 SV 可用 `nominalFrequency` 选择 50 或 60 Hz。密钥只在创建时传给运行端点，状态接口只返回密钥 ID。

会话采用版本 2 和 HMAC-SHA-256-128。工作台进程内重新打开路由时保留序号检查点和接收防重放窗口。[R-session API](api/rsession.zh-CN.md)

## 只用命令行运行

```sh
go run ./cmd/iedlab simulate -file internal/sample/bay.scd -ied BayIED -ap S1 -listen 127.0.0.1:8102 -goose memory
go run ./cmd/iedlab inspect -file internal/sample/bay.scd -ied BayIED -ap S1 -match XCBR1.Pos
go run ./cmd/iedlab inspect -file internal/sample/bay.scd -ied StationHMI -ap S1 -inputs
```

`simulate` 与网页复用同一套运行逻辑，提供 MMS 模型服务、兼容的直接二进制控制及 GOOSE 发布。按 Ctrl+C 会关闭监听端口、连接和帧处理任务。`-controls=false` 可禁用模拟控制执行。

接真实二层网络时，在网页中选择 **Ethernet** 并指定网卡，或给命令行传 `-goose ethernet -interface <网卡>`。源 MAC 来自实际适配器。Npcap、Linux raw socket 权限和 VLAN 行为见[平台说明](platforms.zh-CN.md)。

## 连接现有 IED

打开 **MMS 客户端**，输入明确的 `host:port` 后连接。如果选中了 SCL 模型，将采用模型中的对端 ISO 选择子。展开设备实际返回的 Domain 和对象名，选中变量可读取声明类型与当前值。

远端编辑框会发送实际 MMS Write。按显示的类型填写数据，最终权限由对端设备检查。模型检查器中的 ST/MX 编辑用于本地模拟采集。

整数用十进制 JSON 字符串保留 INT64/UINT64 精度，位串使用 `"01"`，字节串使用十六进制字符串，时间使用 RFC3339，结构和数组使用有序 JSON 数组。

## 学习和调试时看哪里

| 代码 | 断点或自定义入口 |
|---|---|
| [cmd/iedlab/app.go](../cmd/iedlab/app.go) | 网页服务与无界面模拟器的启动、取消和退出 |
| [internal/workbench/http.go](../internal/workbench/http.go) | HTTP 请求、边界检查、同源策略、SSE 日志流 |
| [internal/workbench/manager.go](../internal/workbench/manager.go) | SCL 导入、选择模型、读取快照、提交本地采集 |
| [internal/workbench/simulation.go](../internal/workbench/simulation.go) | `Start`、`bindControls`、`Operate` 分别跟踪服务启动、执行反馈、实际 TCP 控制 |
| [internal/workbench/client.go](../internal/workbench/client.go) | 对端连接、目录、声明类型、读写 |
| [internal/workbench/value.go](../internal/workbench/value.go) | JSON 与 MMS 值的转换、整数精度和类型检查 |
| [internal/workbench/web/app.js](../internal/workbench/web/app.js) | 在 `api`、`selectDevice`、`savePoint`、`operate` 里跟踪网页交互 |
| [examples/scd/breaker/process.go](../examples/scd/breaker/process.go) | 把采集、闭锁和执行结果接到真实设备驱动的接口 |

`bindControls` 是工作台的虚拟执行器，通过 OnControl 处理已建模的 SPC/DPC 控制，先检查会话闭锁，再更新匹配的 ST 反馈。接硬件时用 OnControl 或普通直控接口 OnOperate 绑定驱动，用 Update 上送独立反馈。[SCD API 与常用路径](api/scl.zh-CN.md)

```mermaid
flowchart LR
    Browser[浏览器界面] --> HTTP[HTTP API]
    CLI[iedlab 命令行] --> Runtime[工作台运行逻辑]
    HTTP --> Runtime
    Runtime --> Model[SCL 设备模型]
    Model --> MMS[MMS TCP 服务端]
    Model --> GOOSE[GOOSE 发布]
    Client[MMS 客户端] --> MMS
    Runtime --> Client
```

## HTTP 调用入口

除原始 SCL 上传外使用 JSON。成功返回资源，错误格式为 `{"error":"具体原因"}`。

| 路径 | 用法 |
|---|---|
| `POST /api/models` | 上传 SCL 正文字节，可带 URL 编码的 `X-File-Name` 请求头，最大 16 MiB |
| `POST /api/models/sample` / `GET /api/state` | 载入示例 / 查询文档、实例、连接与日志 |
| `POST /api/devices` | 选择 `{"Model":"id","IED":"BayIED","AP":"S1"}` |
| `GET /api/devices/{id}` | 查询点值、类型、数据集、流和控制 |
| `POST /api/devices/{id}/values` | 提交 `{"Reference":"…","FC":"MX","Value":42}` |
| `POST /api/devices/{id}/simulation` | 用 `{"listen":"127.0.0.1:8102","goose":"memory","controls":true}` 启动 |
| `DELETE /api/devices/{id}/simulation` | 停止 IED 并释放资源 |
| `POST /api/devices/{id}/operate` | 通过 MMS 执行 `{"Reference":"…Pos.Oper","Value":true}` |
| `POST /api/devices/{id}/interlock` | 设置 `{"Blocked":true}` |
| `POST /api/connections` | 连接 `{"Address":"host:port","Device":"可选模型实例 id"}` |
| `GET /api/connections/{id}/domains`、`names?domain=…`、`value?domain=…&item=…` | 远端目录和读值 |
| `POST /api/connections/{id}/value` | 写入 `{"Domain":"…","Item":"…","Value":42}` |
| `GET /api/events` | 通过 SSE 接收有界事件日志 |
| `GET /api/models/{id}/project` | 子网、ServerAt、一次设备及支持范围内的语义诊断 |
| `POST /api/models/compare` | 对比 `{"Before":"模型 id","After":"模型 id","IED":"BayIED","AP":"S1"}` |
| `GET /api/models/{id}/inputs?ied=BayIED&ap=S1` | 按作用域查询 ExtRef，支持纯客户端接入点 |
| `GET /api/connections/{id}/discover?domain=可选LD` | 无 SCL 在线发现类型、数据集、RCB 和 SGCB |
| `POST /api/connections/{id}/reports` | 订阅：`{"Domain":"BayIEDCTRL","Item":"LLN0$BR$history01","Options":{"Buffer":64,"GI":false}}` |
| `DELETE /api/connections/{id}/reports?domain=BayIEDCTRL&item=LLN0%24BR%24history01` | 停止指定报告块订阅 |
| `POST /api/connections/{id}/snapshot` | 现值读取：`{"Domain":"BayIEDCTRL","Item":"LLN0$dsEvents"}`，数值以 `confirmed-read` 来源写入 report-history |
| `GET /api/connections/{id}/report-history?after=0` | 读取有界结构化历史；after 是本地记录序号，不是 BRCB EntryID |
| `POST /api/connections/{id}/controls` | `{"Reference":"BayIEDCTRL/XCBR1.Pos","Action":"operate","Value":true,"Options":{"InterlockCheck":true}}`；Action 也支持 select、cancel |
| `GET /api/connections/{id}/settings?domain=BayIEDCTRL` | 读取指定 Domain 的 NumOfSG、ActSG、EditSG |
| `POST /api/connections/{id}/settings` | 编辑确认：`{"Domain":"BayIEDCTRL","Group":2,"Values":{"PTOC1.StrVal.setMag.f":12},"Activate":false}`；激活已有组用 ActivateOnly=true，无需 Values |
| `GET /api/devices/{id}/generators` | 查询数值模拟任务列表 |
| `POST /api/devices/{id}/generators` | 创建或替换：`{"Reference":"…MMXU1.TotW.mag.f","FC":"MX","Mode":"random","IntervalMS":1000,"Min":100,"Max":200}` |
| `DELETE /api/devices/{id}/generators?reference=…&fc=MX` | 停止单个任务；不带查询参数则全部停止 |
| `POST /api/recordings` | multipart 上传 COMTRADE `cfg` + `dat` 文件对（上限 64 MiB，仅存内存） |
| `GET /api/recordings` / `GET /api/recordings/{id}` | 列出或查看已导入录波 |
| `DELETE /api/recordings/{id}` | 删除录波，同时停止依赖它的回放任务 |
| `GET /api/controls?after=0` | 结构化控制历史（`control.record` 事件） |
| `GET /api/connections/{id}/files?spec=fault&max=64` | 列出对端虚拟文件（只读 MMS 文件服务） |
| `POST /api/connections/{id}/recordings` | 取回远端 COMTRADE 文件对 `{"CFG":"fault.cfg","DAT":"fault.dat"}` 存入录波库，可直接回放 |
| `POST /api/connections/{id}/bindings` | 绑定 `{"Domain":"…","Item":"LLN0$dsPos","VerifyEachRead":true}`；`GET` 列表，`POST …/bindings/read` 按代际读取，`DELETE` 解绑 |
| `POST /api/connections/{id}/datasets` | 创建动态数据集 `{"Domain":"…","Item":"LLN0$dsDyn","Members":[{"Domain":"…","Item":"XCBR1$ST$Pos$stVal"}]}` |
| `DELETE /api/connections/{id}/datasets?domain=…&item=…` | 删除远端可删除的列表 |
| `POST /api/connections/{id}/rcb` | 重绑定停用的 RCB：`{"Domain":"…","Item":"LLN0$RP$events01","DataSetDomain":"…","DataSetItem":"LLN0$dsDyn","RptID":""}`；由对端递增 ConfRev |
| `POST /api/connections/{id}/selection/verify` | 重验证选点文档；逐点返回 ok/missing/type-changed |

控制和定值操作会在正常 JSON 响应中保留部分成功证据；即使 HTTP 200，也要检查 `result` 和 `error`。Acknowledged 不代表物理反馈。操作已保存的选择时复用选择阶段的值和选项。表中路径只是示例，提交前应发现或检查目标的真实声明。

断线续传的 `Options.ResumeEntryID` 在 JSON 中是 base64 字节串，`"AAAAAAAAAAA="` 表示从保留历史起点读取；界面接收十六进制并转换。不能与 PurgeBuffer 同用。每个连接最多保留 500 条记录，关闭连接或工作台后丢失。`Oldest`、`Last`、`gap` 描述本地保留范围，与服务端 EntryID、报告序号不同。现值读取会新增记录，但不推进 BRCB 游标。

### 数值发生器

发生器让一个 ST/MX 点位按设定规律持续走本地采集通道更新，模拟器或整站运行时报告、GOOSE、SV 自动跟随变化。发生器与传输层解耦：模拟器停止后继续运行，重启后配置和状态保留。限制：每台 IED 64 个，`IntervalMS` 范围 100–3,600,000，内联序列最多 4096 个值。

| 模式 | 字段 | 行为 |
|---|---|---|
| `random` | `Min`、`Max` | 每个间隔在范围内均匀随机（数值点） |
| `ramp` | `Step`（负数为累减）、可选 `Min`/`Max`、`Wrap` | 当前值每步加 Step；Wrap 在边界回绕到另一端，否则钳停在边界 |
| `sine` | `Base`、`Amplitude`、`FrequencyHz`、可选 `PhaseDeg` | `Base + Amplitude·sin(2πft + φ)` |
| `sequence` | `Values`（逐项 JSON 值）或 `Recording`+`Channel`+`Decimation`，`Loop` | 按顺序逐个输出；整数点四舍五入，无符号点负值钳 0；不开 Loop 时播完保留末值并停止 |

仅改 `Paused` 重新提交同一配置，可在不重置动画状态的情况下暂停/恢复。检查器的“数值模拟”区直接编辑选中点位；运行中的行带有 `SIM` 徽标。日志类型 `simulation.generator` 只记录生命周期事件，不会按周期刷屏。

### 录波回放

导入 COMTRADE 1991/1999/2013 录波（ASCII、BINARY、BINARY32、FLOAT32 数据格式），把任意通道以 `sequence` 发生器映射到模型点位即可回放。模拟通道要求数值点；数字通道可映射到 BOOL、INT32/INT64 或 Dbpos 状态点（断路器位置按开/合回放）。原生采样率高于回放间隔时用 `Decimation` 抽点。录波保存在内存中，最多 8 个、每个不超过 4M 通道采样点。删除录波会先停止其回放任务。

### 控制历史

每次控制动作——本地操作/拒绝/闭锁与远端 select/operate/cancel，以及带发起者和 ctlNum 的执行器反馈——都以结构化 `control.record` 事件记录，并可通过 `GET /api/controls` 查询。日志面板的 **控制记录** 视图以表格呈现并支持导出 JSON。MMS 读按设备每秒聚合为一条 `mms.read ×N`，轮询客户端不会刷爆日志；写操作保持逐条记录。


## 构建和底层诊断

```sh
go build -o _local/bin/iedlab ./cmd/iedlab
go run ./cmd/iedlab protocol goose-publisher -output-frame _local/frames/goose.bin
go run ./cmd/iedlab protocol goose-subscriber -input-frame _local/frames/goose.bin
```

构建脚本现在输出一个 `iedlab` 程序。原来的六个协议命令统一归入 `iedlab protocol`，保留诊断参数。`scdinspect` 合并为 `iedlab inspect`。独立 API 示例继续供学习库调用。

协议生命周期已移入公开的 [simulator 包](../simulator/runtime.go)，客户端控制使用公开的 [ied 包](api/ied.zh-CN.md)。其他程序可以直接导入，无需引用 `internal/workbench`。

点击“整站示例 → 启动整站”，多个 IED 会共享 GOOSE/SV 软件总线，输入面板显示 ExtRef 值。MU 默认发布可编辑的当前模型值，声明为未同步；设备计算逻辑需显式实现。CLI：`iedlab simulate -station -file station.scd`。参见[整站接入](api/engineering.zh-CN.md)。

## 在线服务和工程网络

MMS 客户端连接后选择“发现在线服务”，无需 SCL 即可使用报告、控制和定值组。
报告卡支持订阅、总召、续传、停止及独立现值读取。结构化记录显示来源、EntryID、
序号、分段、缺口和值，JSON 导出保留本会话最近 500 条记录，数据存于进程内。
控制过程保留选择、接受和执行终结证据。定值可编辑确认，并明确激活已有组。
工程页显示子网与 ServerAt 接入端口，可比较已导入版本的同一 IED/AP。
整站输入卡显示品质、同步标志、接收时间、网络、有效状态和超时。
