"use strict";

const catalog = byId("catalog").content;
const entry = catalog.querySelector("code");
const examples = Array.from(catalog.querySelectorAll("section"));
const scenarios = Array.from(byId("scenarios").querySelectorAll("button"));
let current;
let generation = 0;

function pressed(button, selected) {
  button.setAttribute("aria-pressed", String(selected));
}

// Color only the bundled files. Keep text nodes intact for copying, with
// line numbers in CSS. No source or response is parsed as HTML.
function source(code) {
  const lines = code.textContent.split("\n");
  const tokens = /\/\/.*|'(?:\\.|[^'\\])*'|\$\w+|<\?php|\b(?:declare|namespace|interface|trait|final|abstract|extends|implements|class|function|fn|use|as|public|private|protected|static|return|int|array|string|void|foreach|while|if|yield|from|try|catch|finally|throw|new|enum|case|match|default|true|false|null|require|require_once|self)\b|\b\d+\b|\b\w+(?=\()/g;
  const display = byId("code");
  display.replaceChildren();
  lines.forEach((line, i) => {
    if (i) display.append("\n");
    if (!line && i === lines.length - 1) return;
    const row = span("", "line-text");
    let end = 0;
    for (const m of line.matchAll(tokens)) {
      const s = m[0];
      row.append(line.slice(end, m.index));
      end = m.index + s.length;
      const color = s.startsWith("//") ? "comment" : s[0] === "'" ? "string" :
        s[0] === "$" ? "variable" : /^\d/.test(s) ? "number" :
        line[end] === "(" && !["fn", "declare"].includes(s) ? "fn" : "keyword";
      row.append(span(s, color));
    }
    row.append(line.slice(end));
    display.append(row);
  });
  display.parentElement.scrollTo(0, 0);
}

function showJSON(target, value) {
  const lines = Object.entries(value).map(([key, v]) => {
    let body = JSON.stringify(v);
    if (body.length > 34 && v && typeof v === "object") {
      const list = Array.isArray(v);
      const members = list ? v.map(x => JSON.stringify(x)) :
        Object.entries(v).map(([k, x]) => JSON.stringify(k) + ": " + JSON.stringify(x));
      body = (list ? "[" : "{") + "\n    " + members.join(",\n    ") + "\n  " + (list ? "]" : "}");
    }
    return "  " + JSON.stringify(key) + ": " + body;
  });
  const text = "{\n" + lines.join(",\n") + "\n}";
  target.replaceChildren();
  let end = 0;
  for (const m of text.matchAll(/"(?:\\.|[^"\\])*"|-?\d+/g)) {
    target.append(text.slice(end, m.index));
    end = m.index + m[0].length;
    target.append(span(m[0], m[0][0] !== '"' ? "number" : text[end] === ":" ? "key" : "string"));
  }
  target.append(text.slice(end));
}

function statusLabel(text, kind) {
  byId("state").textContent = text;
  byId("state").className = "badge " + kind;
}

async function execute() {
  const turn = ++generation;
  const id = current.dataset.id;
  statusLabel("执行中", "");
  byId("execute").disabled = true;
  for (const name of ["output", "elapsed", "steps", "depth", "slot", "cost"]) {
    byId(name).textContent = "—";
  }
  const reply = await request("/api/examples/" + id, null, "POST");
  if (turn !== generation) return;
  byId("execute").disabled = false;
  if (reply.error || reply.id !== id || !reply.vm || !reply.result) {
    statusLabel("执行失败", "error");
    byId("output").textContent = reason(reply.error, "示例执行失败");
    return;
  }
  const vm = reply.vm;
  showJSON(byId("output"), reply.result);
  statusLabel("执行完成", "ok");
  showTime("elapsed", vm.execution_ns);
  byId("steps").textContent = vm.steps;
  byId("depth").textContent = vm.peak_depth;
  byId("slot").textContent = "示例池 · VM " + String(vm.slot).padStart(2, "0");
  byId("cost").textContent = "内存计费 " + (vm.memory_charged / 1024).toFixed(2) + " KiB";
}

function pick(variant) {
  current = variant;
  for (const button of byId("variants").children) {
    pressed(button, button.dataset.id === variant.dataset.id);
  }
  showJSON(byId("input"), JSON.parse(variant.textContent));
  byId("command").textContent = "go run ./examples/showcase " + variant.dataset.id;
  history.replaceState(null, "", "#" + variant.dataset.id);
  execute();
}

function select(example, id) {
  for (const button of scenarios) pressed(button, button.dataset.name === example.dataset.name);
  byId("note").textContent = example.querySelector("p").textContent;
  const files = byId("files");
  files.replaceChildren();
  for (const file of [...example.querySelectorAll("code"), entry]) {
    const button = document.createElement("button");
    button.textContent = file.dataset.file;
    button.addEventListener("click", () => {
      for (const tab of files.children) pressed(tab, tab === button);
      source(file);
    });
    files.append(button);
  }
  files.firstElementChild.click();

  const variants = Array.from(example.querySelectorAll("div"));
  byId("variants").replaceChildren(...variants.map(v => {
    const button = document.createElement("button");
    button.dataset.id = v.dataset.id;
    button.textContent = v.dataset.label;
    button.addEventListener("click", () => pick(v));
    return button;
  }));
  pick(variants.find(v => v.dataset.id === id) || variants[0]);
}

function openPreset() {
  const id = location.hash.slice(1);
  select(examples.find(x => x.dataset.name === id.split("/")[0]) || examples[0], id);
}

scenarios.forEach((button, i) => button.addEventListener("click", () => select(examples[i])));
byId("execute").addEventListener("click", execute);
byId("copy-code").addEventListener("click", () => copyText(byId("copy-code"), byId("code")));
byId("copy-command").addEventListener("click", () => copyText(byId("copy-command"), byId("command")));
window.addEventListener("hashchange", openPreset);
openPreset();
