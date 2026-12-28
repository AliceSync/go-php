"use strict";

const byId = id => document.getElementById(id);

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

function connected(ok) {
  byId("connection").classList.toggle("offline", !ok);
  byId("connection").querySelector("span").textContent = ok ? "服务在线" : "连接中断";
}

async function request(url, data, method = data ? "POST" : "GET") {
  const controller = new AbortController();
  const timer = setTimeout(() => controller.abort(), 4000);
  try {
    const response = await fetch(url, {
      method,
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

function reason(error, fallback = "试算失败") {
  switch (error) {
    case "offline": return "服务连接失败";
    case "pool_full": return "虚拟机池已满";
    case "deadline_exceeded": return "执行超时";
    case "invalid_order": return "订单参数无效";
    case "canceled": return "请求取消";
    default: return fallback;
  }
}

async function copyText(button, code) {
  const label = button.textContent;
  button.disabled = true;
  try {
    await navigator.clipboard.writeText(code.textContent);
    button.textContent = "已复制";
  } catch {
    window.getSelection().selectAllChildren(code);
    button.textContent = "已选中，请手动复制";
  }
  setTimeout(() => {
    button.textContent = label;
    button.disabled = false;
  }, 1800);
}
