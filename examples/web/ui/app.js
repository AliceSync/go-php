"use strict";

const byId = id => document.getElementById(id);
const form = byId("order");
const rows = Array.from(form.querySelectorAll(".item"));
const tiers = {regular: "普通顾客", silver: "银卡会员", gold: "金卡会员"};
const clock = new Intl.DateTimeFormat("zh-CN", {hour12: false, hour: "2-digit", minute: "2-digit", second: "2-digit"});
const money = new Intl.NumberFormat("zh-CN", {minimumFractionDigits: 2, maximumFractionDigits: 2});
const amount = cents => money.format(cents / 100);
const label = id => "VM " + String(id).padStart(2, "0");
const batchSize = 12;
let busy = false;
let lastSlot = 0;

function span(text, className = "") {
  const node = document.createElement("span");
  node.textContent = text;
  node.className = className;
  return node;
}

function timing(ns) {
  if (ns >= 1e6) return [(ns / 1e6).toFixed(2), "ms"];
  if (ns >= 1000) return [(ns / 1000).toFixed(1), "μs"];
  return [String(ns), "ns"];
}

function showTime(id, ns) {
  const [value, unit] = timing(ns);
  const small = document.createElement("small");
  small.textContent = unit;
  byId(id).replaceChildren(value, small);
}

function message(text) {
  byId("message").textContent = text;
  byId("message").hidden = !text;
}

function connected(ok) {
  byId("connection").classList.toggle("offline", !ok);
  byId("connection").querySelector("span").textContent = ok ? "服务在线" : "连接中断";
}

function renderPool(s) {
  byId("idle").textContent = s.idle + " / " + s.size + " 空闲";
  byId("queue").textContent = "排队 " + s.waiting + " / " + s.max_waiting;
  byId("last-slot").textContent = lastSlot ? "最近执行 · " + label(lastSlot) : "尚未执行";
  const slots = [];
  // For larger deployments show a window that includes the last executing slot.
  const end = Math.min(s.size, Math.max(lastSlot, 8));
  for (let id = Math.max(1, end - 7); id <= end; id++) {
    slots.push(span(label(id), "slot" + (lastSlot === id ? " chosen" : "")));
  }
  byId("slots").replaceChildren(...slots);
}

async function request(url, data) {
  const controller = new AbortController();
  const timer = setTimeout(() => controller.abort(), 4000);
  try {
    const response = await fetch(url, {
      method: data ? "POST" : "GET",
      headers: data ? {"Content-Type": "application/json"} : {},
      body: data ? JSON.stringify(data) : undefined,
      signal: controller.signal, credentials: "omit", cache: "no-store",
    });
    const result = await response.json();
    connected(true);
    if (!response.ok) return {error: result.error || "server_error"};
    return result;
  } catch {
    connected(false);
    return {error: "offline"};
  } finally {
    clearTimeout(timer);
  }
}

async function refresh() {
  const info = await request("/api/pool");
  if (!info.error) renderPool(info);
}

function badge(text, style = "") {
  byId("badge").className = "badge " + style;
  byId("badge").textContent = text;
}

function resetQuote() {
  for (const id of ["subtotal", "member", "promotion", "shipping", "total"]) {
    byId(id).textContent = "—";
  }
  byId("saved").hidden = true;
  badge("待试算");
  message("");
}

function showQuote({quote: q, vm, pool}) {
  byId("total").textContent = amount(q.total);
  byId("subtotal").textContent = "¥" + amount(q.subtotal);
  byId("member").textContent = (q.member ? "−" : "") + "¥" + amount(q.member);
  byId("promotion").textContent = (q.promotion ? "−" : "") + "¥" + amount(q.promotion);
  byId("shipping").textContent = q.shipping ? "¥" + amount(q.shipping) : "免运费";
  byId("saved").textContent = "已省 ¥" + amount(q.member + q.promotion);
  byId("saved").hidden = !q.member && !q.promotion;
  lastSlot = vm.slot;
  showTime("duration", vm.execution_ns);
  showTime("wait", vm.wait_ns);
  byId("steps").textContent = vm.steps;
  renderPool(pool);
  badge("已完成", "ok");
}

function historyRow(order, result) {
  const count = Object.values(order.items).reduce((sum, n) => sum + n, 0);
  const record = byId("history").insertRow(0);
  const fields = [clock.format(new Date()), result.vm ? label(result.vm.slot) : "—",
    result.quote ? "¥" + amount(result.quote.total) : "—", result.error ? reason(result.error) : "成功",
    tiers[order.tier], count + " 件", result.vm ? timing(result.vm.execution_ns).join(" ") : "—",
    result.vm?.steps ?? "—"];
  for (const value of fields) record.insertCell().textContent = value;
  if (result.error) record.cells[3].className = "failed";
  if (byId("history").rows.length > 30) byId("history").deleteRow(-1);
  byId("empty").hidden = true;
  byId("clear").disabled = false;
}

function reason(error) {
  switch (error) {
    case "offline": return "服务连接失败";
    case "pool_full": return "虚拟机池已满";
    case "deadline_exceeded": return "执行超时";
    case "invalid_order": return "订单参数无效";
    case "canceled": return "请求取消";
    default: return "试算失败";
  }
}

function updateLines() {
  for (const row of rows) {
    const input = row.querySelector("input");
    const n = input.valueAsNumber;
    const [minus, plus] = row.querySelectorAll("button");
    minus.disabled = busy || n <= 0;
    plus.disabled = busy || n >= Number(input.max);
    row.querySelector("output").textContent = input.validity.valid && Number.isInteger(n)
      ? "¥" + amount(n * Number(row.dataset.price)) : "—";
  }
}

function setBusy(active) {
  busy = active;
  for (const el of form.querySelectorAll("input,button")) el.disabled = active;
  byId("batch").disabled = active;
  byId("again").disabled = active;
  byId("run").querySelector("span").textContent = active ? "试算中…" : "运行试算";
  updateLines();
}

function getOrder() {
  if (!form.reportValidity()) return null;
  const items = {};
  for (const row of rows) {
    const n = row.querySelector("input").valueAsNumber;
    if (n > 0) items[row.dataset.sku] = n;
  }
  if (!Object.keys(items).length) {
    message("请至少选择一件商品。");
    return null;
  }
  return {tier: form.elements.tier.value, delivery: form.elements.delivery.value, items};
}

async function run(batch = false) {
  if (busy) return;
  const order = getOrder();
  if (!order) return;
  setBusy(true);
  message("");
  badge("计算中…");
  try {
    const count = batch ? batchSize : 1;
    if (batch) {
      byId("batch-rows").replaceChildren();
      byId("batch-summary").textContent = "正在发送 " + count + " 次请求…";
      byId("batch-time").textContent = "";
      if (!byId("parallel").open) byId("parallel").showModal();
    }
    const t0 = performance.now();
    const results = [];
    await Promise.all(Array.from({length: count}, async () => {
      const result = await request("/api/quote", order);
      results.push(result);
      historyRow(order, result);
    }));
    const elapsed = performance.now() - t0;
    const ok = results.filter(r => !r.error);
    const consistent = ok.every(r => JSON.stringify(r.quote) === JSON.stringify(ok[0].quote));
    if (ok.length && consistent) {
      showQuote(ok[ok.length - 1]);
      if (ok.length < count) badge("部分完成");
    } else {
      resetQuote();
      badge("未完成", "error");
      message(ok.length ? "试算结果不一致，请检查计价规则。" : reason(results[0].error) + "，请稍后重试。");
    }
    if (batch) {
      const slots = new Set(ok.map(r => r.vm.slot)).size;
      const check = ok.length < 2 ? "无法比较" : consistent ? "金额一致" : "金额不一致";
      byId("batch-summary").textContent = ok.length + " / " + count + " 成功 · " + slots + " 个槽位 · " + check;
      byId("batch-time").textContent = "浏览器总耗时 " + elapsed.toFixed(1) + " ms";
      results.forEach((r, i) => {
        const row = document.createElement("div");
        row.className = "batch-row" + (r.error ? " bad" : "");
        row.append(span(String(i + 1).padStart(2, "0")), span(r.vm ? label(r.vm.slot) : "—"),
          span(r.quote ? "¥" + amount(r.quote.total) : "—"),
          span(r.vm ? timing(r.vm.execution_ns).join(" ") : "—"),
          span(r.error ? reason(r.error) : "成功"));
        byId("batch-rows").append(row);
      });
    }
    if (batch || !ok.length) await refresh();
  } finally {
    setBusy(false);
  }
}

for (const row of rows) {
  for (const button of row.querySelectorAll("button")) {
    button.addEventListener("click", () => {
      const input = row.querySelector("input");
      input.stepUp(Number(button.dataset.step));
      input.dispatchEvent(new Event("input", {bubbles: true}));
    });
  }
}
form.addEventListener("input", () => { updateLines(); resetQuote(); });
form.addEventListener("submit", e => { e.preventDefault(); run(); });
byId("reset-order").addEventListener("click", () => {
  form.reset();
  updateLines();
  resetQuote();
  run();
});
byId("clear").addEventListener("click", () => {
  byId("history").replaceChildren();
  byId("clear").disabled = true;
  byId("empty").hidden = false;
});
byId("batch").addEventListener("click", () => run(true));
byId("again").addEventListener("click", () => run(true));
byId("view-rule").addEventListener("click", () => byId("rules").showModal());
for (const close of document.querySelectorAll("[data-close]")) {
  close.addEventListener("click", () => close.closest("dialog").close());
}
byId("copy").addEventListener("click", async () => {
  const code = document.querySelector("#rules code");
  try {
    await navigator.clipboard.writeText(code.textContent);
    byId("copy").textContent = "已复制";
  } catch {
    window.getSelection().selectAllChildren(code);
    byId("copy").textContent = "已选中，请手动复制";
  }
  setTimeout(() => { byId("copy").textContent = "复制代码"; }, 2400);
});

for (let i = 0; i < 26; i++) {
  const line = document.createElementNS("http://www.w3.org/2000/svg", "use");
  line.setAttribute("href", "#strand");
  line.setAttribute("transform", "rotate(" + (i * 1.5 - 15) + " 197 90) translate(0 " + (i * 2 - 10) + ")");
  byId("strands").append(line);
}
document.addEventListener("visibilitychange", () => {
  if (!document.hidden && !busy) refresh();
});
updateLines();
run();
