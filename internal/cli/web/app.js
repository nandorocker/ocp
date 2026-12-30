"use strict";

const NAMES = { opencode: "OpenCode", claude: "Claude Code", codex: "Codex", grok: "Grok", antigravity: "Antigravity" };
const GROUPS = [["instructions", "Instructions"], ["skills", "Skills"], ["mcp", "MCP servers"], ["agents", "Agents"], ["plugins", "Plugins"]];
const $ = id => document.getElementById(id);

let state = null;
let edits = new Map(); // entry id -> its new limits
let busy = false;
let showAll = false;
let file = null;

function el(tag, props = {}, ...children) {
  const node = document.createElement(tag);
  for (const [key, value] of Object.entries(props)) {
    if (key.startsWith("on")) node.addEventListener(key.slice(2), value);
    else if (key in node && key !== "list") node[key] = value;
    else node.setAttribute(key, value);
  }
  node.append(...children.filter(c => c != null));
  return node;
}

function icon(name) {
  const svg = document.createElementNS("http://www.w3.org/2000/svg", "svg");
  svg.setAttribute("class", "icon");
  svg.setAttribute("aria-hidden", "true");
  const use = document.createElementNS("http://www.w3.org/2000/svg", "use");
  use.setAttribute("href", `#i-${name}`);
  svg.append(use);
  return svg;
}

// Colours are set through CSSOM, which the page's content policy allows.
function tint(node, harness) { node.style.setProperty("--c", `var(--${harness})`); return node; }

async function call(path, body) {
  const response = await fetch(path, body === undefined ? {} : {
    method: "POST", headers: { "Content-Type": "application/json", "X-OCP": "panel" }, body: JSON.stringify(body),
  });
  const text = await response.text();
  let data;
  try { data = JSON.parse(text); } catch { data = { error: text.trim() }; }
  if (!response.ok) throw new Error(data.error || `The panel answered ${response.status}`);
  return data;
}

function ago(when) {
  const s = (Date.now() - new Date(when)) / 1000;
  if (s < 60) return "just now";
  if (s < 3600) return `${Math.floor(s / 60)} min ago`;
  if (s < 172800) return `${Math.floor(s / 3600)} h ago`;
  return `${Math.floor(s / 86400)} days ago`;
}
const list = names => new Intl.ListFormat("en").format(names);

let toastTimer;
function toast(text) {
  $("toast").textContent = text;
  $("toast").hidden = false;
  clearTimeout(toastTimer);
  toastTimer = setTimeout(() => { $("toast").hidden = true; }, 6000);
}

function ask(title, text, action) {
  $("ask-title").textContent = title;
  $("ask-text").textContent = text;
  $("ask-yes").textContent = action;
  $("ask").showModal();
  return new Promise(resolve => {
    const done = answer => { $("ask").onclose = null; $("ask").close(); resolve(answer); };
    $("ask-yes").onclick = () => done(true);
    $("ask-no").onclick = () => done(false);
    $("ask").onclose = () => done(false);
  });
}

// ---- limits ----------------------------------------------------------------

const limits = entry => edits.get(entry.id) || entry.only;
const enabled = () => state.harnesses.map(h => h.name);
const gets = (only, harness) => !only.harness?.length || only.harness.includes(harness);
const same = (a, b) => JSON.stringify([[...a.harness || []].sort(), [...a.machine || []].sort()]) === JSON.stringify([[...b.harness || []].sort(), [...b.machine || []].sort()]);

function setLimits(entry, only) {
  if (same(only, entry.only)) edits.delete(entry.id); else edits.set(entry.id, only);
  drawBay();
  drawPending();
}

function toggle(entry, harness) {
  const only = limits(entry);
  const on = enabled().filter(h => h === harness ? !gets(only, h) : gets(only, h));
  if (!on.length) return toast("An entry needs at least one harness. To take it away everywhere, remove it.");
  // Everything plugged in means no limit, so a harness added later gets it too.
  const others = (only.harness || []).filter(h => !enabled().includes(h));
  const harnesses = on.length === enabled().length ? [] : [...on, ...others];
  setLimits(entry, { ...only, harness: harnesses });
}

// ---- drawing ---------------------------------------------------------------

function draw() {
  const machines = state.machines;
  const wrong = machines.filter(m => m.state === "problem");
  const behind = machines.filter(m => m.state === "behind");
  const known = machines.filter(m => m.seen);
  const last = state.last_sync;
  let headline;
  if (state.error) headline = "The setup has a mistake in it";
  else if (wrong.length) headline = `${list(wrong.map(m => m.machine))} could not apply the setup`;
  else if (behind.length) headline = `${list(behind.map(m => m.machine))} ${behind.length > 1 ? "have" : "has"} yet to pick up the latest setup`;
  else if (known.length > 1) headline = `${list(known.map(m => m.machine))} have the same setup`;
  else headline = `${state.machine || "This machine"} has the latest setup`;
  $("headline").textContent = headline;
  const auto = state.auto === "off" ? "Automatic sync is off." : `Syncs by itself ${state.auto}.`;
  $("summary").textContent = `${auto}${last ? ` Last sync here ${ago(last.time)}.` : ""}`;
  const problem = state.error || last?.error || "";
  $("problem").textContent = problem;
  $("problem").hidden = !problem;
  drawBay();
  drawMachines();
  drawHistory();
  $("files").replaceChildren(...state.files.map(name => el("li", {}, el("button", { type: "button", className: "link", textContent: name, onclick: () => openFile(name) }))));
  drawPending();
}

function drawBay() {
  const focused = document.activeElement?.dataset?.key;
  const harnesses = state.harnesses;
  const head = el("tr", {}, el("th", { scope: "col" }, el("span", { className: "hidden", textContent: "Entry" })),
    ...harnesses.map(h => tint(el("th", { scope: "col" }, el("i"), NAMES[h.name] || h.name, h.installed ? null : el("small", { textContent: "not installed" })), h.name)),
    el("th", { scope: "col", className: "where" }, el("span", { className: "hidden", textContent: "Machine" })),
    el("th", { scope: "col", className: "drop" }, el("span", { className: "hidden", textContent: "Remove" })));
  const rows = [];
  for (const [section, title] of GROUPS) {
    const entries = state.entries.filter(e => e.section === section);
    if (!entries.length) continue;
    rows.push(el("tr", { className: "group" }, el("th", { scope: "rowgroup", colSpan: harnesses.length + 3 }, icon(section), title, el("span", { className: "count", textContent: entries.length }))));
    for (const entry of entries) rows.push(drawRow(entry, harnesses));
  }
  if (!rows.length && !state.error) rows.push(el("tr", {}, el("td", { colSpan: harnesses.length + 3, className: "quiet", textContent: "Nothing here yet. Open ocp.yaml under Files to add the first instruction, skill or MCP server." })));
  const notes = state.last_sync?.warnings || [];
  $("notes").hidden = !notes.length;
  $("notes-title").textContent = notes.length === 1 ? "1 thing a harness on this machine could not take" : `${notes.length} things a harness on this machine could not take`;
  $("notes-list").replaceChildren(...notes.map(n => el("li", { textContent: n })));
  $("bay").replaceChildren(el("thead", {}, head), el("tbody", {}, ...rows));
  if (focused) [...document.querySelectorAll("[data-key]")].find(n => n.dataset.key === focused)?.focus();
}

function drawRow(entry, harnesses) {
  const [name, from] = label(entry);
  const only = limits(entry);
  // Plugins are OpenCode's own, so the cable stops there.
  const fits = h => entry.section !== "plugins" || h === "opencode";
  const lastOn = harnesses.reduce((at, h, i) => fits(h.name) && gets(only, h.name) ? i : at, -1);
  const cells = harnesses.map((h, i) => {
    const cell = tint(el("td", { className: `jack${i === lastOn ? " end" : i > lastOn ? " past" : ""}` }), h.name);
    if (!fits(h.name)) return cell;
    const on = gets(only, h.name);
    const refused = on && gets(entry.only, h.name) ? refusal(entry, name, h.name) : "";
    const port = el("button", {
      type: "button", className: `port${on !== gets(entry.only, h.name) ? " changed" : ""}${refused ? " refused" : ""}`, title: refused || `${NAMES[h.name]}: ${on ? "gets it" : "left out"}`,
      "aria-pressed": String(on), "aria-label": `${name} in ${NAMES[h.name]}${refused ? ", not possible" : ""}`, onclick: () => toggle(entry, h.name), disabled: entry.section === "plugins",
    });
    port.dataset.key = `${entry.id}|${h.name}`;
    cell.append(port);
    return cell;
  });
  return el("tr", { className: "row" }, el("th", { scope: "row" }, name, from ? el("small", { textContent: from }) : null), ...cells,
    el("td", { className: "where" }, where(entry, name, only)),
    el("td", { className: "drop" }, el("button", { type: "button", className: "remove", title: "Remove", "aria-label": `Remove ${name}`, onclick: () => remove(entry, name) }, icon("close"))));
}

function where(entry, name, only) {
  if (entry.machine) return el("span", { className: "quiet", textContent: entry.machine, title: `Declared for ${entry.machine} only` });
  const current = (only.machine || []).join(", ");
  const options = ["", ...state.machines.map(m => m.machine)];
  if (!options.includes(current)) options.push(current);
  const select = el("select", { "aria-label": `Machines for ${name}`, className: same({ machine: only.machine }, { machine: entry.only.machine }) ? "" : "changed" },
    ...options.map(o => el("option", { value: o, textContent: o || "Every machine", selected: o === current })));
  select.onchange = () => setLimits(entry, { ...only, machine: select.value ? select.value.split(", ") : [] });
  select.dataset.key = `${entry.id}|where`;
  return select;
}

// What this harness said about an entry it could not take, on this machine.
function refusal(entry, name, harness) {
  if (entry.machine && entry.machine !== state.machine) return "";
  return (state.last_sync?.warnings || []).find(w => w.startsWith(harness + ":") && w.includes("skipped") && w.includes(`"${name}"`)) || "";
}

// A Git skill reads as its own name, with the repository below it.
function label(entry) {
  if (["instructions", "agents"].includes(entry.section) && entry.name.includes("/")) {
    const cut = entry.name.lastIndexOf("/");
    return [entry.name.slice(cut + 1), entry.name.slice(0, cut)];
  }
  if (entry.section !== "skills" || !/^(github:|https?:|git@|ssh:)/.test(entry.name)) return [entry.name, ""];
  const clean = entry.name.replace(/^github:|^https?:\/\/(github\.com\/)?/, "");
  const [repo, sub] = clean.split("//");
  if (!sub) return [repo.split("/").pop(), repo];
  return [sub.split("@")[0].split("/").pop(), repo + (sub.includes("@") ? ` at ${sub.split("@")[1]}` : "")];
}

function drawMachines() {
  const words = { current: "up to date", behind: "on another version of the setup", problem: "could not apply it", unknown: "not heard from yet" };
  $("machines").replaceChildren(...state.machines.map(m => {
    const plugs = el("span", { className: "plugs", role: "img", "aria-label": m.harnesses.map(h => NAMES[h] || h).join(", ") || "no harness", title: m.harnesses.map(h => NAMES[h] || h).join(", ") },
      ...m.harnesses.map(h => tint(el("i"), h)));
    return el("li", { className: `state-${m.state}` },
      el("div", { className: "name" }, el("strong", { textContent: m.machine }), icon({ current: "check", problem: "alert" }[m.state] || "clock")),
      el("p", { className: "word", textContent: words[m.state] }),
      m.state === "problem" && !m.current ? el("p", { className: "quiet", textContent: m.error }) : null,
      el("div", { className: "foot" }, m.harnesses.length ? plugs : el("span"),
        el("span", { className: "when", textContent: m.current ? "this machine" : m.seen ? `${ago(m.time)}${m.auto ? "" : ", syncs by hand"}` : "" })));
  }));
}

function drawHistory() {
  if (!state.history.length) {
    $("history").replaceChildren(el("li", { className: "quiet", textContent: state.git ? "No changes yet." : "Keep the source in Git to see changes and undo them." }));
    return;
  }
  const shown = showAll ? state.history : state.history.slice(0, 6);
  $("history").replaceChildren(...shown.map((c, i) => el("li", { className: c.undone ? "undone" : "" },
    el("p", { textContent: c.subject, title: (c.files || []).join("\n") }),
    el("p", { className: "when", textContent: c.undone ? `${ago(c.time)}, undone` : ago(c.time) }),
    c.undone || (i === state.history.length - 1 && state.history.length < 30) ? null : el("button", { type: "button", textContent: c.undoes ? "Redo" : "Undo", "aria-label": `${c.undoes ? "Redo" : "Undo"}: ${c.subject}`, onclick: () => undo(c) }))),
  ...(state.history.length > 6 ? [el("li", {}, el("button", { type: "button", id: "more", textContent: showAll ? "Show fewer" : "Show more", onclick: () => { showAll = !showAll; drawHistory(); } }))] : []));
}

function drawPending() {
  $("pending").hidden = !edits.size;
  $("pending-text").textContent = edits.size === 1 ? "1 change not applied yet" : `${edits.size} changes not applied yet`;
}

// ---- actions ---------------------------------------------------------------

async function load() {
  const before = state?.hash;
  state = await call("api/state");
  // Entries are known by their place in the file, so marks do not outlive it.
  if (edits.size && before !== state.hash) {
    edits.clear();
    toast("ocp.yaml changed in the meantime, so your marked changes were discarded.");
  }
  draw();
}

// Every action shows what it is doing, then the state it left behind.
async function act(button, doing, done, path, body) {
  if (busy) return false;
  busy = true;
  let result = true;
  const text = button.textContent;
  button.textContent = doing;
  button.disabled = true;
  try {
    await call(path, body);
    edits.clear();
  } catch (error) {
    result = error;
  }
  await load().catch(error => toast(error.message));
  busy = false;
  button.textContent = text;
  button.disabled = false;
  // The file editor shows its own errors.
  if (result === true) toast(done);
  else if (!$("editor").open) toast(result.message);
  return result;
}

$("sync").onclick = async () => {
  if (edits.size && !await ask("Sync without your changes?", "The changes you marked are not applied yet and would be discarded.", "Sync now")) return;
  act($("sync"), "Syncing", "Synced", "api/sync", {});
};
$("apply").onclick = () => act($("apply"), "Applying", "Applied", "api/limits", { hash: state.hash, changes: [...edits].map(([id, only]) => ({ id, only })) });
$("discard").onclick = () => { edits.clear(); draw(); };

async function undo(change) {
  const word = change.undoes ? "Redo" : "Undo";
  if (await ask(`${word} this change?`, `“${change.subject}” is reversed here and on every machine that syncs. Later changes stay.`, word))
    act($("sync"), `${word}ing`, change.undoes ? "Redone" : "Undone", "api/undo", { id: change.id });
}

async function remove(entry, name) {
  if (edits.size) return toast("Apply or discard your other changes first.");
  if (await ask(`Remove ${name}?`, `It goes away ${entry.machine ? `on ${entry.machine}` : "in every harness, on every machine"}. You can undo this under Changes.`, "Remove"))
    act($("sync"), "Removing", "Removed", "api/remove", { hash: state.hash, id: entry.id });
}

async function openFile(name) {
  try { file = await call(`api/file?name=${encodeURIComponent(name)}`); } catch (error) { return toast(error.message); }
  $("editor-name").textContent = name;
  $("editor-text").value = file.text;
  $("editor-error").hidden = true;
  $("editor").showModal();
  $("editor-text").setSelectionRange(0, 0);
  $("editor-text").focus();
}
async function closeFile() {
  if ($("editor-text").value !== file.text && !await ask("Close without saving?", `Your edits to ${file.name} would be lost.`, "Close without saving")) return;
  $("editor").close();
}
$("editor").addEventListener("cancel", event => { event.preventDefault(); closeFile(); });
$("editor-close").onclick = closeFile;
$("editor-save").onclick = async () => {
  const result = await act($("editor-save"), "Saving", "Saved and applied", "api/file", { name: file.name, text: $("editor-text").value, hash: file.hash });
  if (result === true) return $("editor").close();
  if (!result) return;
  $("editor-error").textContent = result.message;
  $("editor-error").hidden = false;
  // Saved but not applied: a retry has to start from the saved text.
  const now = await call(`api/file?name=${encodeURIComponent(file.name)}`).catch(() => null);
  if (now && now.text === $("editor-text").value) file = now;
};

window.addEventListener("beforeunload", event => { if (edits.size) event.preventDefault(); });
setInterval(() => { if (state && !busy && !edits.size && !document.hidden && !document.querySelector("dialog[open]") && document.activeElement?.tagName !== "SELECT") load().catch(() => {}); }, 30000);
load().catch(error => { $("headline").textContent = "The setup could not be read"; $("problem").textContent = error.message; $("problem").hidden = false; });
