// SPDX-License-Identifier: GPL-3.0-or-later
const labels = {
  configure: ["Configure a UDP route", "配置 UDP 路由"],
  stream: ["SCL stream", "SCL 数据流"],
  role: ["Role", "角色"],
  subscribe: ["Subscribe", "订阅"],
  publish: ["Publish", "发布"],
  delivery: ["UDP delivery", "UDP 传输"],
  unicast: ["Unicast", "单播"],
  multicast: ["IPv4 multicast", "IPv4 组播"],
  group: ["Multicast group and port", "组播地址与端口"],
  listen: ["Listen address", "监听地址"],
  destination: ["Destination address", "目标地址"],
  peer: ["Publisher source IP or IP:port", "发布端源 IP 或 IP:端口"],
  bind: ["Publisher bind address (optional)", "发布端绑定地址（可选）"],
  nic: ["Multicast interface", "组播网卡"],
  key: ["HMAC key (hex)", "HMAC 密钥（十六进制）"],
  keyId: ["Key ID", "密钥 ID"],
  frequency: ["Nominal SV frequency", "SV 标称频率"],
  markSimulation: ["Mark simulation traffic", "添加仿真标志"],
  allowSimulation: ["Accept simulation flag", "接收带仿真标志的报文"],
  noDevice: ["Import SCL and select the IED that declares the stream.", "导入 SCL 并选择声明该数据流的 IED。"],
  noStreams: ["This access point has no GOOSE or SV streams.", "此访问点没有 GOOSE 或 SV 数据流。"],
  loading: ["Loading SCL streams…", "正在读取 SCL 数据流…"],
  start: ["Start route", "启动路由"],
  started: ["UDP route started", "UDP 路由已启动"],
  stop: ["Stop", "停止"],
  stopped: ["Stopped", "已停止"],
  running: ["Running", "运行中"],
  error: ["Error", "错误"],
  active: ["UDP routes", "UDP 路由"],
  noRoutes: ["No UDP routes yet.", "暂无 UDP 路由。"],
  waiting: ["Waiting for stream data.", "等待数据。"],
  local: ["Local", "本地"],
  source: ["Source", "来源"],
  sent: ["Sent datagrams", "已发报文"],
  authenticated: ["Authenticated", "通过认证"],
  missingDatagrams: ["Missing SPDUs", "SPDU 缺口"],
  missingSamples: ["Missing SV samples", "SV 样本缺口"],
  outOfOrder: ["Out of order", "乱序"],
  authFailures: ["HMAC failures", "HMAC 验证失败"],
  unknownKeys: ["Unknown key IDs", "未知密钥 ID"],
  replays: ["Replay rejections", "重放拒绝"],
  otherRejected: ["Other route rejects", "其他报文拒绝"],
  applicationErrors: ["Application rejects", "应用数据拒绝"],
  lastRejection: ["Last rejection", "最近拒绝"],
  invalidAppid: ["APPID must be a 16-bit decimal or hexadecimal value.", "APPID 必须为 16 位十进制值或以 0x 开头的十六进制值。"],
  invalidKey: ["Enter a 16–64 byte key in hexadecimal.", "请输入 16–64 字节的十六进制密钥。"],
  field: ["Dataset member", "数据集成员"],
  type: ["Type", "类型"],
  value: ["Value", "值"],
  observed: ["Observed", "观察时间"],
  sourceTime: ["Source time", "源时间"],
  validUntil: ["Valid until", "有效至"],
  expired: ["Expired", "已过期"],
  published: ["Published", "已发布"],
  "state-changed": ["State changed", "状态变化"],
  retransmission: ["Retransmission", "重发"],
  recovered: ["Recovered", "已恢复"],
  sample: ["Sample", "采样"],
  "sample-gap": ["Sample gap", "丢样"],
};

export function createRoutableUI({api, state, esc, guard, notify, locale}) {
  const el = (name) => document.getElementById("routable-" + name);
  const text = (name) => labels[name]?.[locale() === "zh" ? 1 : 0] ?? name;
  const formatAppID = (appid) => "0x" + appid.toString(16).padStart(4, "0").toUpperCase();
  const value = (name) => el(name).value.trim();
  const time = (value) => new Date(value).toLocaleString(locale() === "zh" ? "zh-CN" : "en");
  let streams = [];
  let selectedDevice = "";
  let loadedDevice = "";
  let ticket = 0;
  let refreshing = false;
  let routes = [];
  const cards = new Map();

  function syncForm() {
    const stream = streams.find((stream) => stream.reference === el("stream").value);
    const device = state.devices.find(({id}) => id === state.deviceId);
    const publish = value("role") === "publish";
    const multicast = value("delivery") === "multicast";
    el("fields").disabled = !stream || loadedDevice !== state.deviceId;
    el("model").textContent = !state.deviceId ? text("noDevice") :
      loadedDevice !== state.deviceId ? text("loading") :
      stream ? [device?.ied, stream.dataSet].filter(Boolean).join(" · ") : text("noStreams");
    el("address-label").textContent = text(multicast ? "group" : publish ? "destination" : "listen");
    el("address").placeholder = multicast ? "239.255.90.5:8103" : "127.0.0.1:8103";
    el("simulation-label").textContent = text(publish ? "markSimulation" : "allowSimulation");
    for (const [name, enabled] of [
      ["peer", !publish], ["bind", publish], ["interface", multicast],
      ["ttl", multicast && publish], ["frequency", stream?.service === "R-SV"],
    ]) {
      el(name + "-field").classList.toggle("hidden", !enabled);
      el(name).disabled = !enabled;
    }
    el("interface").required = multicast;
  }

  function selectStream() {
    const stream = streams.find((stream) => stream.reference === el("stream").value);
    el("appid").value = stream ? formatAppID(stream.appid) : "";
    syncForm();
  }

  function renderReading(reading) {
    if (!reading) return '<p class="form-note">' + esc(text("waiting")) + "</p>";
    const scalars = [
      ["stNum", reading.stNum], ["sqNum", reading.sqNum], ["smpCnt", reading.smpCnt],
      ["smpSynch", reading.smpSynch], ["ASDUs", reading.asdus],
      [text("observed"), time(reading.time)],
    ];
    if (reading.sourceTime) scalars.push([text("sourceTime"), time(reading.sourceTime)]);
    if (reading.validUntil) scalars.push([text("validUntil"), time(reading.validUntil)]);
    return '<p class="form-note"><b>' + esc(text(reading.kind)) + "</b> · " +
      scalars.filter(([, value]) => value !== undefined).map(([name, value]) => esc(name) + " " + esc(value)).join(" · ") +
      '</p><div class="routable-data"><table><thead><tr><th scope="col">' +
      esc(text("field")) + '</th><th scope="col">' + esc(text("type")) + '</th><th scope="col">' +
      esc(text("value")) + "</th></tr></thead><tbody>" + reading.values.map((row) =>
        "<tr><td>" + esc(row.name) + "</td><td>" + esc(row.type) + "</td><td>" + esc(row.display) + "</td></tr>"
      ).join("") + "</tbody></table></div>";
  }

  function renderRoutes() {
    el("status").textContent = routes.length ? "" : text("noRoutes");
    for (const [id, card] of cards) {
      if (!routes.some((route) => route.id === id)) {
        card.remove();
        cards.delete(id);
      }
    }
    for (const route of routes) {
      let card = cards.get(route.id);
      if (!card) {
        card = document.createElement("article");
        card.className = "stream-card";
        card.dataset.route = route.id;
        card.innerHTML = '<header class="routable-heading"><h4></h4><button class="button secondary" type="button"></button></header><div class="routable-live"></div>';
        const button = card.querySelector("button");
        button.onclick = guard(async () => {
          button.disabled = true;
          try {
            await api("/routable/routes/" + encodeURIComponent(route.id), {method: "DELETE"});
            await refresh();
          } finally {
            button.disabled = false;
          }
        });
        el("routes").append(card);
        cards.set(route.id, card);
      }
      card.querySelector("h4").textContent = route.stream.service + " · " + text(route.role) + " · " + route.stream.reference;
      card.querySelector("button").textContent = text("stop");
      const stats = route.stats;
      const metrics = route.role === "publish" ? ["sent"] :
        ["authenticated", "missingDatagrams", "outOfOrder", "authFailures", "unknownKeys", "replays", "otherRejected", "applicationErrors"];
      if (route.role === "subscribe" && route.stream.service === "R-SV") metrics.push("missingSamples");
      const address = [
        text(route.state), route.owner, text(route.delivery), route.address,
        text("local") + " " + route.local, route.peer && text("source") + " " + route.peer,
        route.interface, route.ttl && "TTL " + route.ttl, "APPID " + formatAppID(route.stream.appid),
        text("keyId") + " " + route.keyId,
      ].filter(Boolean).join(" · ");
      const reject = route.lastRejection;
      const live = '<p class="form-note routable-address">' + esc(address) + '</p><div class="routable-metrics">' +
        metrics.map((key) => "<div><b>" + esc(stats[key]) + "</b><span>" + esc(text(key)) + "</span></div>").join("") +
        (stats.lastSpdu === undefined ? "" : "<div><b>" + esc(stats.lastSpdu) + "</b><span>SPDU</span></div>") +
        "</div>" + (route.error ? '<p class="form-note">' + esc(route.error) + "</p>" : "") +
        (reject ? '<p class="form-note">' + esc(text("lastRejection") + " · " + time(reject.time) +
          " · " + (reject.peer ? reject.peer + " · " : "") + reject.reason) + "</p>" : "") +
        renderReading(route.last);
      const liveBox = card.querySelector(".routable-live");
      if (liveBox.dataset.render !== live) {
        liveBox.innerHTML = live;
        liveBox.dataset.render = live;
      }
    }
  }

  async function refresh() {
    if (refreshing) return;
    refreshing = true;
    try {
      routes = await api("/routable/routes");
      if (state.tab === "routable") renderRoutes();
    } finally {
      refreshing = false;
    }
  }

  async function open() {
    const id = state.deviceId;
    if (id !== selectedDevice) {
      selectedDevice = id;
      streams = [];
      loadedDevice = "";
      el("stream").replaceChildren();
      el("key").value = "";
    }
    syncForm();
    const request = ++ticket;
    const profiles = id && id !== loadedDevice ? api("/devices/" + encodeURIComponent(id) + "/routable-streams") : Promise.resolve(streams);
    const [available, interfaces] = await Promise.all([profiles, api("/routable/interfaces"), refresh()]);
    if (request !== ticket || id !== state.deviceId) return;
    if (loadedDevice !== id) {
      streams = available;
      loadedDevice = id;
      el("stream").replaceChildren(...streams.map((stream) =>
        new Option(stream.service + " · " + stream.reference, stream.reference)
      ));
      selectStream();
    }
    const oldInterface = el("interface").value;
    el("interface").replaceChildren(...interfaces.map(({name, ip}) => {
      const option = new Option(name + " · " + ip, ip);
      option.dataset.name = name;
      return option;
    }));
    if (interfaces.some((iface) => iface.ip === oldInterface)) el("interface").value = oldInterface;
    syncForm();
  }

  el("role").onchange = syncForm;
  el("delivery").onchange = () => {
    const address = el("address");
    if (value("delivery") === "multicast" && address.value === "127.0.0.1:8103")
      address.value = "239.255.90.5:8103";
    if (value("delivery") === "unicast" && address.value === "239.255.90.5:8103")
      address.value = "127.0.0.1:8103";
    syncForm();
  };
  el("stream").onchange = selectStream;
  el("form").onsubmit = guard(async (event) => {
    event.preventDefault();
    if (loadedDevice !== state.deviceId || el("fields").disabled) return;
    const app = value("appid");
    const appid = Number(app);
    if (!/^(?:0[xX][a-fA-F0-9]+|[0-9]+)$/.test(app) || appid > 65535)
      throw new Error(text("invalidAppid"));
    const keyHex = value("key");
    if (!/^(?:[a-fA-F0-9]{2}){16,64}$/.test(keyHex))
      throw new Error(text("invalidKey"));
    const publish = value("role") === "publish";
    const multicast = value("delivery") === "multicast";
    const iface = el("interface").selectedOptions[0];
    const bind = publish ? value("bind") || (multicast && iface ? iface.value + ":0" : "") : "";
    el("start").disabled = true;
    try {
      await api("/devices/" + encodeURIComponent(loadedDevice) + "/routable-routes", {
        method: "POST",
        body: {
          stream: value("stream"), role: value("role"), delivery: value("delivery"), address: value("address"),
          bind, peer: publish ? "" : value("peer"), interface: multicast ? iface?.dataset.name ?? "" : "",
          ttl: multicast && publish ? Number(value("ttl")) : 0,
          appid, keyId: Number(value("key-id")), keyHex, nominalFrequency: Number(value("frequency")),
          simulation: el("simulation").checked,
        },
      });
      el("key").value = "";
      notify(text("started"));
      await refresh();
    } finally {
      el("start").disabled = false;
    }
  });

  // High-rate SV never writes one journal event per sample. Poll only while
  // the panel is visible and keep each card's Stop button outside live updates.
  setInterval(() => {
    if (state.tab === "routable" && !document.hidden)
      refresh().catch((error) => { el("status").textContent = error.message; });
  }, 750);

  return {
    open,
    languageChanged() {
      document.querySelectorAll("[data-routable-text]").forEach((node) => {
        node.textContent = text(node.dataset.routableText);
      });
      syncForm();
      if (state.tab === "routable") renderRoutes();
    },
  };
}
