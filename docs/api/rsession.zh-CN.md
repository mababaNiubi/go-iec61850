# R-GOOSE 与 R-SV

[English](rsession.md) | 简体中文

`rsession` 为 R-GOOSE、R-SV 提供 UDP/IP 会话。每个报文承载一个 GOOSE 或 SV APDU。当前源码实现会话版本 2、HMAC-SHA-256-128 和静态密钥配置。HMAC 覆盖会话头、流标识和 APDU，验证完整性和来源。APDU 在网络上保持明文。

## 运行本机发布与监控示例

```sh
go run ./examples/routable
```

```text
R-GOOSE spdu=0 stNum=1 sqNum=0 closed=false
R-GOOSE spdu=1 stNum=2 sqNum=0 closed=true
R-SV spdu=0 svID=BayMU smpCnt=0 current=1250 mA quality=0x0
R-SV spdu=0 svID=BayMU smpCnt=1 current=1260 mA quality=0x0
```

示例打开回环 UDP 套接字，为每条流生成临时密钥。部署时发布端与订阅端可以独立运行。两端使用一致的 APPID、密钥 ID、密钥以及工程数据集或采样布局。[完整注释代码](../../examples/routable/main.go)

当前源码可通过 `system.DeviceWithOptions(ied, ap, scl.DeviceOptions{AllowRoutableStreams: true})` 直接绑定 SCL，再查询 `GOOSEPDUStreams()` 和 `SVPDUProfiles()`。GOOSE 流可用 `RunPDUs(ctx, sender.SendAPDU)` 上送模型数据集变化。SV 可将 `simulator.ModelSVSource(model, profile)` 返回的采样源交给 `simulator.RunSampledValuesPDUs`，发送回调用 `sender.SendSV`。工作台复用这套绑定。[IEDLab 示例](../../examples/routable/workbench/README.zh-CN.md)

## 配置 UDP 路由

| API | 配置与资源归属 |
|---|---|
| `rsession.NewSender(conn, cfg)` | 传入 `net.ListenUDP` 创建的未连接 UDP 套接字，设置 `Remote`、`Service`、`APPID`、`Key`。 |
| `rsession.NewReceiver(conn, cfg)` | 套接字绑定目的 UDP 端口。设置 `Peer` 为发布端源 IP 和源端口。源端口为零时接纳该 IP 的任意源端口。配置服务、APPID、接收密钥和防重放窗口。 |
| `rsession.ListenMulticast(group, iface)` | 在指定 `*net.Interface` 上加入 IPv4 组地址和端口，用返回的套接字创建接收端。 |
| `rsession.ConfigureMulticast(conn, localIP, ttl)` | Linux 和 Windows 上发送组播前设置出站 IPv4 接口地址和 TTL。TTL 设为 1 时流量限制在本地子网。 |

套接字由应用关闭。退出时先取消发布或接收任务，等待它返回，再关闭或复用套接字。每个端点独占对应的读或写 deadline。默认 UDP 载荷预算为 1,400 字节，包含会话头与 HMAC。可以通过两端的 `MaxDatagram` 匹配实际路径 MTU。

单播需要固定源端口时，在 `net.ListenUDP` 中绑定该端口，并将源 IP、端口填入接收配置的 `Peer`。组播时，发布端的 `Remote` 使用工程给定的组地址和端口，接收端按实际发布者的源 IP 和端口过滤。

## 上送与监控过程数据

| 场景 | 调用方法 |
|---|---|
| 发布断路器状态，变化后自动重发 | `sender.NewGOOSEPublisher(goose.PDUPublisherConfig{PDU: initial, Types: types})` 创建发布器，`pub.Run(ctx)` 持续调度，业务变化通过 `pub.Update(values)` 输入。发布器管理 `stNum`、`sqNum`、事件时间与 TAL。 |
| 订阅状态、检测 TAL 过期 | 用 GoCBRef、datSet、confRev 和数据集类型创建 `goose.NewPDUSubscriber`。执行 `receiver.RunGOOSE(ctx, sub)`，消费 `sub.Events()`。通过 `goose.Expired` 判断现值失效。 |
| 发送采样 | 按工程给定的 `sv.Layout` 或 `sv.SampleData` 编码采样。已由采集侧维护节拍和计数时，直接调用 `sender.SendSV(ctx, pdu)`。软件定时和计数可交给 `sender.NewSVPublisher`。 |
| 接收采样、识别丢样和超时 | 用 svID、confRev、载荷长度、计数模数和同步策略创建 `sv.NewPDUSubscriber`，执行 `receiver.RunSV(ctx, sub)`。从事件的 `ASDU` 读取完整样本。 |
| 复用工程定义的 SV 模型 | 用 `profile.NewPDU()` 分配 ASDU，采集侧填写样本和同步信息。通过 `profile.PDUSubscriptionConfig(options)` 得到订阅参数，用 `profile.ValidatePDU(pdu)` 在进入业务处理前对照 ASDU 数量和工程声明。 |

单次读取用 `receiver.Read(ctx)`，返回已认证的 `Received`，其中 `Goose` 或 `Samples` 有值，可直接交给 `sub.ProcessPDU`。长期运行的帮助方法复用协议检查，并通过事件报告过期。源地址、APPID、密钥 ID 取自 `Received` 的会话字段，业务订阅事件中的帧容器承载 APDU。

## 密钥、重启与切换

- `Key.ID` 为非零值，`Secret` 为 16–64 字节。通过 `ValidFrom`、`ValidUntil` 在本地判断密钥有效期，会话头里的时间字段用于观察。
- 同一发布者、协议、APPID 与密钥 ID 使用一个 `ReplayWindow`。窗口允许最多 63 个序号位置的乱序补到，拒绝重复和过旧报文。使用原密钥重新打开接收端时，复用窗口或恢复检查点。
- 重启后继续使用原密钥时，用 `SaveNext` 保存的序号恢复 `FirstSequence`，并从 `NewReplayWindow` 的回调保存值恢复接收状态。回调在发送或交付前提交。发送返回错误时也可能已消耗序号。检查点不可用时使用新密钥和新窗口。
- 在线切换时，先在接收端配置新密钥及独立窗口，再执行 `sender.RotateKey(ctx, newKey, saveNext)`。新密钥从会话序号 0 开始，正在运行的 GOOSE/SV 发布器保留业务计数。旧密钥通过本地有效期退出，切换应在 32 位会话序号耗尽前完成。

`Receive` 逐包返回结果，可用 `errors.Is` 检查拒绝原因。`Read` 跳过拒绝报文，`ReceiverConfig.OnReject` 可记录短小的诊断事件。密钥、签名、重放、路由、APDU 校验及模拟报文策略均在交付前生效。

## 互通范围

本次验证的配置是会话版本 2、单 APDU 和 16 字节 HMAC 标签，密钥通过外部方式配置。版本 1、加密、其他签名算法、自动密钥分发和单报文内多 APDU 属于其他配置。一个 SV APDU 可以包含多个 ASDU。

libiec61850 v1.6.2.1 接收端采用 APDU 净长度，对应默认的 `LengthAPDU`。该版本的发送端会计入两字节长度字段。Go 接收端校验报文结构和原始字节的 HMAC 后支持这两种计数。在目标对端明确要求时可设置 `LengthWithField`。[固定版本的 C 会话源码](https://github.com/mz-automation/libiec61850/blob/6e7a603c771d6124cd3cafea7ec38b7e0f2e7aaf/src/r_session/r_session.c)

本地验证涵盖两种协议的 Go 发 C 收、C 发 Go 收，断言 GOOSE 状态及数据值，并校验同一 SV 报文内两个 ASDU。实测结果适用于所列配置和对端版本，复跑见[独立对端测试](../development.zh-CN.md#r-goose-与-r-sv-互通测试)。[IEC TR 61850-90-5:2012](https://webstore.iec.ch/en/publication/6026) · [IEC 62351-6:2020](https://webstore.iec.ch/en/publication/63742)
