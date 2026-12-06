# Routable GOOSE and Sampled Values

English | [简体中文](rsession.zh-CN.md)

`rsession` is the UDP/IP transport for R-GOOSE and R-SV. It carries one GOOSE or SV APDU per authenticated datagram. The source tree implements session version 2 with HMAC-SHA-256-128 and statically provisioned keys. The HMAC covers the session header, stream identifiers and APDU. It provides integrity and authentication. The APDU remains visible on the network.

## Run a local publisher and monitor

```sh
go run ./examples/routable
```

```text
R-GOOSE spdu=0 stNum=1 sqNum=0 closed=false
R-GOOSE spdu=1 stNum=2 sqNum=0 closed=true
R-SV spdu=0 svID=BayMU smpCnt=0 current=1250 mA quality=0x0
R-SV spdu=0 svID=BayMU smpCnt=1 current=1260 mA quality=0x0
```

The example opens loopback UDP sockets and generates a fresh key for each stream. The publisher and monitor can also run in different processes. Use the same APPID, key ID and secret on both ends, along with the engineered dataset or SV layout. [Annotated runnable code](../../examples/routable/main.go)

To bind SCL directly from the current source, use `system.DeviceWithOptions(ied, ap, scl.DeviceOptions{AllowRoutableStreams: true})`. Read the resulting device's `GOOSEPDUStreams()` and `SVPDUProfiles()`. A GOOSE stream's `RunPDUs(ctx, sender.SendAPDU)` publishes changes from the modeled dataset. For SV, create a source with `simulator.ModelSVSource(model, profile)`, then call `simulator.RunSampledValuesPDUs(ctx, source, sender.SendSV)`. The workbench uses this model binding. [IEDLab example](../../examples/routable/workbench/README.md)

## Configure the UDP route

| API | Configuration and ownership |
|---|---|
| `rsession.NewSender(conn, cfg)` | Pass an unconnected `*net.UDPConn` from `net.ListenUDP`. Set `Remote`, `Service`, `APPID` and `Key`. |
| `rsession.NewReceiver(conn, cfg)` | Bind the destination UDP port. Set `Peer` to the publisher's IP and source port. Port zero accepts any source port at that IP. Set the service, APPID and receive keys with replay windows. |
| `rsession.ListenMulticast(group, iface)` | Join an IPv4 group and port on an explicit `*net.Interface`. Use its returned socket to create the receiver. |
| `rsession.ConfigureMulticast(conn, localIP, ttl)` | Set the publisher's outbound IPv4 interface address and TTL on Linux and Windows before sending to a multicast destination. TTL 1 bounds traffic to the local subnet. |

The application closes its sockets. Cancel a running publisher or receiver and wait for its goroutine to return before closing or reusing its socket. Each endpoint owns its side of the socket deadline. The default UDP payload budget is 1,400 bytes, including the session header and HMAC. Set `MaxDatagram` on both sides to fit the path MTU.

For unicast with a fixed sender port, bind it in `net.ListenUDP` and give that IP/port to `ReceiverConfig.Peer`. For multicast, the publisher's `Remote` is the group address and port. The receiver still filters on the publisher's source IP/port. Use the group and port engineered for the deployment.

## Publish and monitor process data

| Scenario | Calls |
|---|---|
| Publish a GOOSE dataset and retransmit it | `sender.NewGOOSEPublisher(goose.PDUPublisherConfig{PDU: initial, Types: types})`. Run the publisher with `pub.Run(ctx)` and feed dataset changes through `pub.Update(values)`. GOOSE manages `stNum`, `sqNum`, timestamp and TAL. |
| Monitor breaker status and expiry | Create `goose.NewPDUSubscriber` with GoCBRef, datSet, confRev and dataset types. Run `receiver.RunGOOSE(ctx, sub)` and consume `sub.Events()`. `goose.Expired` marks expiry of the last accepted state. |
| Send acquired SV samples | Pack samples with the declared `sv.Layout` or checked `sv.SampleData` helpers. Call `sender.SendSV(ctx, pdu)` when acquisition owns sample cadence and counters. Use `sender.NewSVPublisher` for the SDK's software cadence and counter handling. |
| Monitor SV stream identity, gaps and timeout | Create `sv.NewPDUSubscriber` with svID, confRev, payload size, counter modulus and synchronization policy. Run `receiver.RunSV(ctx, sub)` and consume `sub.Events()`. Sample metadata is available in `event.ASDU`. |
| Reuse an engineered SV profile | Use `profile.NewPDU()` to allocate ASDUs and populate them from acquisition. Use `profile.PDUSubscriptionConfig(options)` to derive the subscriber settings and `profile.ValidatePDU(pdu)` to check the complete profile before application processing. |

For a one-shot read, `receiver.Read(ctx)` returns the authenticated `Received` with either `Goose` or `Samples` set. The caller can then use `sub.ProcessPDU` directly. The long-running helpers apply the same checks and emit expiry events. Source addresses, APPID and key ID are session metadata in `Received`. Application subscriber events carry the APDU in their frame container.

## Provision keys and recover after restart

- `Key.ID` is nonzero and `Secret` contains 16–64 bytes. Set `ValidFrom` and `ValidUntil` to enforce local validity periods. Key timing values received on the wire are informational.
- Keep one `ReplayWindow` per publisher, service, APPID and key ID. It accepts up to 63 positions of reordering and rejects duplicate or older session sequences. Reopening a receiver with the same key requires that window or its persisted checkpoint.
- To reuse a key after process restart, restore the sender's `FirstSequence` from `SaveNext` and the receiver's state from `NewReplayWindow`'s checkpoint callback. The callbacks commit before send or delivery. An attempted write can consume a sequence even when it reports an error. Use a fresh key and fresh windows if the checkpoints are unavailable.
- For a live rotation, provision the new key and a distinct window on receivers before calling `sender.RotateKey(ctx, newKey, saveNext)`. Start the new key at sequence zero. Existing GOOSE/SV publishers retain their application counters. Use local validity intervals for an overlap window and retire the previous key. Rotate before exhausting the 32-bit session sequence.

Use `Receive` to inspect rejection reasons with `errors.Is`, or `Read` to skip rejected datagrams and observe them through `ReceiverConfig.OnReject`. Wrong keys, invalid tags, replays, unexpected routes, malformed APDUs and simulation traffic rejected by policy are discarded before delivery. Keep this callback short, especially on a high-rate SV route.

## Compatibility profile

The implemented profile uses session version 2, one APDU per datagram, and a 16-byte HMAC tag. Use external provisioning for shared keys. Version 1, encryption, other signature algorithms, automated key distribution and multi-APDU session datagrams are outside this profile. One SV APDU can contain multiple ASDUs.

The pinned libiec61850 v1.6.2.1 receiver accepts the APDU length in bytes, the default `LengthAPDU` mode. Its sender includes the two-byte length field itself. The Go receiver accepts both lengths within a valid envelope and verifies the exact wire bytes. Use `LengthWithField` only when required by the target peer. [Pinned libiec61850 R-session source](https://github.com/mz-automation/libiec61850/blob/6e7a603c771d6124cd3cafea7ec38b7e0f2e7aaf/src/r_session/r_session.c)

Local tests verify Go-to-C and C-to-Go UDP unicast for both protocols, including GOOSE state and values and two SV ASDUs per datagram. See [running the independent peer tests](../development.md#r-goose-and-r-sv-interoperability). These results apply to this profile and pinned implementation. [IEC TR 61850-90-5:2012](https://webstore.iec.ch/en/publication/6026) · [IEC 62351-6:2020](https://webstore.iec.ch/en/publication/63742)
