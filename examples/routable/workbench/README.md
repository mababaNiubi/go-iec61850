# Monitor a routable breaker and merging unit in IEDLab

English | [简体中文](README.zh-CN.md)

[routable-lab.scd](routable-lab.scd) defines a breaker position dataset and a two-ASDU current stream. It supplies the control blocks, ordered datasets, revisions and suggested APPIDs. Configure the UDP addresses and provision the lab key in IEDLab.

## Run both streams over loopback UDP

```sh
go run ./cmd/iedlab serve -file examples/routable/workbench/routable-lab.scd -http 127.0.0.1:8080
```

Open the workbench at `127.0.0.1:8080`. You can also start IEDLab without `-file` and select **Import SCL** to upload the example.

| IED and access point | SCL stream | APPID | UDP address |
|---|---|---|---|
| BayIED / S1 | `BayIEDCTRL/LLN0$GO$Position` | `0x1001` | `127.0.0.1:8103` |
| MUA / AP1 | `MUA/AP1/MU/Current` | `0x4001` | `127.0.0.1:8104` |

1. Select the IED and open **Routable streams**. Select its SCL stream, **Subscribe**, and **Unicast**. Enter the address from the table and set the publisher source IP to `127.0.0.1`. Use key ID `17` and the same hexadecimal key for both roles. For this loopback exercise, use `4242424242424242424242424242424242424242424242424242424242424242`.
2. Click **Start route**. Change the role to **Publish**, enter the same destination and key, and start the publisher. The receive card displays a growing authenticated count and the decoded dataset.
3. Open **Data model**. For BayIED, select `BayIEDCTRL/XCBR1.Pos.stVal` and apply the JSON string `"10"` as the acquisition value. Back in **Routable streams**, the subscriber shows the new breaker position and `stNum`. Repeat the route setup for MUA, then set `MUAMU/TCTR1.Amp.instMag.i` to `1234`. Its receive card shows the current, quality, `smpCnt`, and two ASDUs per datagram.
4. To check authentication, stop either subscriber and start it again with the same key ID and a different hexadecimal key. The publisher continues sending, and the subscriber's **HMAC failures** counter grows. Stop the route and restore the matching key to receive current data again.

The SV example uses an unsynchronized software clock at 80 samples per second. The sample data follows the SCL field layout and the values you enter in the model.

## Use a lab multicast interface

Select **IPv4 multicast** and the same interface on the paired routes. Enter an assigned group and UDP port, such as `239.255.90.5:8103` on an isolated test network. Set the subscriber's source IP to the publisher's interface address. Keep the publisher TTL at `1` for a same-subnet exercise.

## Read the diagnostics

| Counter | Meaning |
|---|---|
| Missing SPDUs | Forward gaps between authenticated session sequence numbers. A late packet accepted within the replay window fills its gap. |
| Missing SV samples | Missing sample counts reported by the SV state machine, using the engineered counter modulus. |
| HMAC failures / Unknown key IDs | An invalid authentication tag, or a packet whose key ID is unavailable on this route. |
| Replay / Other / Application rejects | Duplicate or old session packets, route or envelope rejects, and authenticated packets whose application data does not match the subscription. |

Use **Stop** on the route card to release its UDP socket. IEDLab retains sequence and replay state for reopened routes within the current process. Provision fresh keys for another workbench process.

The automated example tests use the same SCL and HTTP endpoints. They exercise a controlled SPDU gap, late arrival, an SV sample gap, and a wrong key.

```sh
go test -v ./internal/workbench -run '^TestRoutableWorkbench'
```

[Workbench HTTP API](../../../docs/workbench.md#routable-goose-and-sv) · [R-session Go API](../../../docs/api/rsession.md)
