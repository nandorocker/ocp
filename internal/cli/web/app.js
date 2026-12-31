"use strict";

const NAMES = { opencode: "OpenCode", claude: "Claude Code", codex: "Codex", grok: "Grok", antigravity: "Antigravity" };
const GROUPS = [["instructions", "Instructions"], ["skills", "Skills"], ["mcp", "MCP servers"], ["agents", "Agents"], ["plugins", "Plugins"]];
const $ = id => document.getElementById(id);

let state = null;
let edits = new Map(); // entry id -> its plan, see limits.js
let scope = decodeURIComponent(location.hash.slice(1)); // the machine being looked at, or "" for all
let views = new Map(); // entry id -> the machine its row shows, when that is not the scope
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

const columns = entry => entry.section === "plugins" ? ["opencode"] : state.harnesses.map(h => h.name);
const known = entry => entry.machine ? [] : state.machines.map(m => m.machine);
const original = entry => openPlan(entry.only, columns(entry), known(entry));
const planOf = entry => edits.get(entry.id) || original(entry);
const uses = (machine, harness) => state.machines.find(m => m.machine === machine)?.uses.includes(harness);
// The machine a row shows, or "" for all of them. Looking never changes anything.
const viewOf = entry => entry.machine || (views.has(entry.id) ? views.get(entry.id) : scope);
// The machines a switch speaks for: the one in view, or all that have the harness.
function audience(entry, harness) {
  if (viewOf(entry)) return [viewOf(entry)];
  const having = known(entry).filter(m => uses(m, harness));
  return having.length ? having : known(entry);
}
const reaches = (entry, plan, machine) => columns(entry).some(h => uses(machine, h) && gets(plan, machine, h));

function change(entry, edit) {
  const plan = copyPlan(planOf(entry));
  edit(plan);
  if (samePlan(plan, original(entry), columns(entry))) edits.delete(entry.id); else edits.set(entry.id, plan);
  drawBay();
  drawPending();
}

function toggle(entry, harness) {
  change(entry, plan => {
    const on = !audience(entry, harness).every(m => gets(plan, m, harness));
    setHarness(plan, entry.machine ? "" : viewOf(entry), harness, on);
  });
}

// The whole row at once, on the machine it shows or on all of them.
function toggleRow(entry) {
  change(entry, plan => {
    const machine = viewOf(entry);
    const on = !(machine ? [machine] : known(entry)).some(m => reaches(entry, plan, m));
    if (entry.machine) plan.rest = new Set(on ? plan.base : []);
    else if (!machine) setAll(plan, on);
    else {
      setMachine(plan, machine, on);
      if (on && !reaches(entry, plan, machine)) plan.rows.set(machine, new Set(columns(entry)));
    }
  });
}

// ---- drawing ---------------------------------------------------------------

const STATES = { problem: ["failed", "alert"], silent: ["silent", "silent"], behind: ["update pending", "clock"], unknown: ["never reported", "clock"], current: ["up to date", "check"] };
const count = (n, word) => `${n} ${word}${n === 1 ? "" : "s"}`;
const some = names => names.length > 3 ? count(names.length, "machine") : list(names);

// Drawing replaces nodes, so whoever had the focus gets it back.
function keepFocus(root, draw) {
  const key = root.contains(document.activeElement) ? document.activeElement.dataset.key : null;
  draw();
  if (key) [...root.querySelectorAll("[data-key]")].find(n => n.dataset.key === key)?.focus({ preventScroll: true });
}

function draw() {
  if (scope && !state.machines.some(m => m.machine === scope)) scope = "";
  const machines = state.machines;
  const total = machines.length;
  const in_ = name => machines.filter(m => m.state === name);
  const bad = in_("problem").length + in_("silent").length;
  const behind = in_("behind").length;
  const current = in_("current").length;
  let headline;
  if (state.error) headline = "The setup has a mistake in it";
  else if (total < 2) headline = bad ? "This machine needs attention" : behind ? "This machine has an update pending" : "This machine is up to date";
  else if (bad) headline = `${bad} of ${total} machines ${bad === 1 ? "needs" : "need"} attention`;
  else if (current === total) headline = `All ${total} machines are up to date`;
  else headline = `${current} of ${total} machines ${current === 1 ? "is" : "are"} up to date`;
  $("headline").textContent = headline;
  $("summary").replaceChildren(...summary());
  $("problem").textContent = state.error || "";
  $("problem").hidden = !state.error;
  drawMachines();
  drawScope();
  drawBay();
  drawHistory();
  $("files").replaceChildren(...state.files.map(name => el("li", {}, el("button", { type: "button", className: "link", textContent: name, onclick: () => openFile(name) }))));
  drawPending();
}

// One figure per state, and one for the machines yet to answer a sync request.
function summary() {
  const machines = state.machines;
  if (machines.length < 2) return [machines[0]?.auto ? "Syncs by itself." : "Automatic sync is off."];
  const figure = (name, image, n, word, title = "") => n ? [el("span", { className: `state-${name}`, title }, icon(image), el("b", { textContent: n }), ` ${word}`)] : [];
  const waiting = machines.filter(m => m.asked);
  const recent = waiting.filter(m => Date.now() - new Date(m.asked) < 3600000).length;
  return [
    ...Object.entries(STATES).flatMap(([name, [word, image]]) => figure(name, image, machines.filter(m => m.state === name).length, word)),
    ...figure("asked", "sync", recent, "waiting to sync", "Machines sync at their next run, usually within 15 minutes"),
    ...figure("asked", "sync", waiting.length - recent, "did not answer", "Asked to sync more than an hour ago"),
  ];
}

function choose(machine) {
  scope = machine;
  views.clear();
  history.replaceState(null, "", machine ? `#${encodeURIComponent(machine)}` : location.pathname);
  drawMachines();
  drawScope();
  drawBay();
}

const TABS = [
  ["", "All", () => true],
  ["bad", "Needs attention", m => m.state === "problem" || m.state === "silent"],
  ["behind", "Update pending", m => m.state === "behind"],
  ["unknown", "Never reported", m => m.state === "unknown"],
  ["current", "Up to date", m => m.state === "current"],
];
let tab = "";

// The name, with the part that was searched for highlighted.
function marked(name, text) {
  const at = name.toLowerCase().indexOf(text);
  return el("span", {}, ...text && at >= 0 ? [name.slice(0, at), el("mark", { textContent: name.slice(at, at + text.length) }), name.slice(at + text.length)] : [name]);
}

// The drawer under the headline: every machine, worst first. It starts closed.
function drawMachines() {
  const total = state.machines.length;
  openDrawer(total > 1 && !$("drawer").inert);
  $("drawer-toggle").disabled = total < 2;
  $("finder").hidden = total < 9;
  if ($("finder").hidden) $("find").value = "";
  $("find-clear").hidden = !$("find").value;
  const tabs = TABS.filter(([key, , has]) => !key || state.machines.some(has));
  if (!tabs.some(([key]) => key === tab)) tab = "";
  keepFocus($("tabs"), () => $("tabs").replaceChildren(...tabs.map(([key, name, has]) => {
    const button = el("button", { type: "button", "aria-pressed": String(tab === key), onclick: () => { tab = key; $("machines").scrollTop = 0; drawMachines(); } }, name, el("b", { textContent: state.machines.filter(has).length }));
    button.dataset.key = `tab|${key}`;
    return button;
  })));
  const order = Object.keys(STATES);
  const text = $("find").value.trim().toLowerCase();
  const shown = state.machines.filter(TABS.find(([key]) => key === tab)[2]).filter(m => m.machine.toLowerCase().includes(text))
    .sort((a, b) => order.indexOf(a.state) - order.indexOf(b.state) || a.machine.localeCompare(b.machine));
  const at = $("machines").scrollTop;
  $("machines").classList.toggle("many", total > 8);
  keepFocus($("machines"), () => $("machines").replaceChildren(...shown.map(m => {
    const word = STATES[m.state][0] + (m.asked ? ", asked to sync" : "");
    const button = el("button", { type: "button", className: `state-${m.state}`, title: m.error ? `${word}: ${m.error}` : word, "aria-pressed": String(scope === m.machine), onclick: () => choose(scope === m.machine ? "" : m.machine) },
      icon(m.asked ? "sync" : STATES[m.state][1]), marked(m.machine, text), el("span", { className: "hidden", textContent: word }), el("small", { textContent: m.seen ? ago(m.time) : "" }));
    button.dataset.key = `machine|${m.machine}`;
    return el("li", {}, button);
  })));
  if (!shown.length) $("machines").append(el("li", { className: "quiet none", textContent: "No machine here has that name." }));
  $("machines").scrollTop = at;
}

function openDrawer(open) {
  $("drawer").inert = !open;
  $("drawer").classList.toggle("open", open);
  $("drawer-toggle").setAttribute("aria-expanded", String(open));
  $("drawer-toggle").title = open ? "Hide the machines" : "Show the machines";
}

function drawScope() {
  const m = state.machines.find(m => m.machine === scope) || (state.machines.length === 1 ? state.machines[0] : null);
  const here = state.machines.find(m => m.current);
  $("bay-title").textContent = m ? m.machine : "All machines";
  if (m) {
    const word = STATES[m.state][0];
    const facts = [word[0].toUpperCase() + word.slice(1)];
    if (m.seen) facts.push(`last report ${ago(m.time)}`, m.auto ? "syncs by itself" : "synced by hand");
    if (m.os) facts.push({ darwin: "macOS", linux: "Linux" }[m.os] || m.os);
    if (m.version) facts.push(`OCP ${m.version}`);
    $("scope-text").textContent = facts.join(" · ");
  } else $("scope-text").textContent = "Switches change every machine. To change one machine, choose it in the row's menu, or in the top menu for all rows.";
  $("scope-problem").textContent = m?.error || "";
  $("scope-problem").hidden = !m?.error;
  if (m?.asked) $("scope-text").textContent += ` · asked to sync ${ago(m.asked)}`;
  $("show-all").hidden = !scope;
  if (busy) return;
  // One synced by hand has nothing running that could be asked.
  $("sync").hidden = !m || state.machines.length < 2 || !m.current && !m.auto;
  $("sync").textContent = `Sync ${m?.machine}`;
  $("sync").title = m?.current ? "Syncs this machine now" : "Asks it to sync at its next run, usually within 15 minutes";
  $("sync-all").textContent = state.machines.length > 1 ? "Sync all" : "Sync now";
  $("sync-all").title = state.machines.length > 1 ? `Syncs ${here?.machine || "this machine"} now and asks the others to sync at their next run, usually within 15 minutes` : "Gets the latest setup and applies it";
}

function drawBay() { keepFocus($("bay"), fillBay); }

function fillBay() {
  const machine = state.machines.find(m => m.machine === scope);
  const harnesses = state.harnesses;
  // Columns stay put between machines; one a machine does not use is empty.
  const used = h => !machine || machine.uses.includes(h.name);
  const installed = h => machine && !machine.current ? !machine.seen || machine.harnesses.includes(h.name) : h.installed || !machine;
  const head = el("tr", {}, el("th", { scope: "col" }, el("span", { className: "hidden", textContent: "Entry" })),
    ...harnesses.map(h => tint(el("th", { scope: "col" }, el("i"), NAMES[h.name] || h.name, used(h) && installed(h) ? null : el("small", { textContent: used(h) ? "not installed" : "not used" })), h.name)),
    el("th", { scope: "col", className: "where" }, picker("top", "Machine shown in every row", scope, state.machines.map(m => [m.machine, m.machine]), choose)),
    el("th", { scope: "col", className: "drop" }, el("span", { className: "hidden", textContent: "Remove" })));
  // An entry a machine declares itself takes the place of the shared one.
  const replaced = e => scope && !e.machine && state.entries.some(o => o.machine === scope && o.section === e.section && o.name === e.name);
  const visible = state.entries.filter(e => (!scope || !e.machine || e.machine === scope) && !replaced(e));
  const rows = [];
  for (const [section, title] of GROUPS) {
    const entries = visible.filter(e => e.section === section);
    if (!entries.length) continue;
    rows.push(el("tr", { className: "group" }, el("th", { scope: "rowgroup", colSpan: harnesses.length + 3 }, icon(section), title, el("span", { className: "count", textContent: entries.length }))));
    for (const entry of entries) rows.push(drawRow(entry, harnesses));
  }
  if (!rows.length && !state.error) rows.push(el("tr", {}, el("td", { colSpan: harnesses.length + 3, className: "quiet", textContent: "Nothing here yet. Open ocp.yaml under Files to add the first instruction, skill or MCP server." })));
  const notes = !scope || machine?.current ? state.last_sync?.warnings || [] : [];
  $("notes").hidden = !notes.length;
  $("notes-title").textContent = `${count(notes.length, "thing")} a harness on ${state.machine || "this machine"} could not take`;
  $("notes-list").replaceChildren(...notes.map(n => el("li", { textContent: n })));
  $("bay").replaceChildren(el("thead", {}, head), el("tbody", {}, ...rows));
}

function drawRow(entry, harnesses) {
  const [name, from] = label(entry);
  const plan = planOf(entry);
  const before = original(entry);
  // Plugins are OpenCode's own, so the cable stops there.
  const place = viewOf(entry);
  const fits = h => columns(entry).includes(h) && (!place || uses(place, h));
  const on = h => audience(entry, h).filter(m => gets(plan, m, h));
  const lastOn = harnesses.reduce((at, h, i) => fits(h.name) && on(h.name).length ? i : at, -1);
  const cells = harnesses.map((h, i) => {
    const cell = tint(el("td", { className: `jack${i === lastOn ? " end" : i > lastOn ? " past" : ""}` }), h.name);
    if (!fits(h.name)) return cell;
    const all = audience(entry, h.name);
    const having = on(h.name);
    const pressed = !having.length ? "false" : having.length === all.length ? "true" : "mixed";
    const changed = all.some(m => gets(plan, m, h.name) !== gets(before, m, h.name));
    const refused = having.length && !changed ? refusal(entry, name, h.name) : "";
    const says = pressed === "mixed" ? `on ${some(having)}, not on ${some(all.filter(m => !having.includes(m)))}` : `${pressed === "true" ? "on" : "off"}${place ? ` on ${place}` : all.length > 1 ? " on every machine" : ""}`;
    const port = el("button", {
      type: "button", className: `port${changed ? " changed" : ""}${refused ? " refused" : ""}`, title: refused || `${NAMES[h.name]}: ${says}${changed ? " (not applied yet)" : ""}`,
      "aria-pressed": pressed, "aria-label": `${name} in ${NAMES[h.name]}, ${refused ? "not possible" : says}`, onclick: () => toggle(entry, h.name),
    });
    port.dataset.key = `${entry.id}|${h.name}`;
    cell.append(port);
    return cell;
  });
  return el("tr", { className: "row" }, el("th", { scope: "row" }, name, from ? el("small", { textContent: from }) : null), ...cells,
    el("td", { className: "where" }, where(entry, name, plan)),
    el("td", { className: "drop" }, rowSwitch(entry, name, plan), el("button", { type: "button", className: "remove", title: "Remove", "aria-label": `Remove ${name}`, onclick: () => remove(entry, name) }, icon("close"))));
}

function picker(key, title, value, machines, pick) {
  if (state.machines.length < 2) return null;
  const select = el("select", { "aria-label": title, className: value ? "one" : "" },
    ...[["", "Every machine"], ...machines].map(([m, text]) => el("option", { value: m, textContent: text, selected: m === value })));
  select.onchange = () => pick(select.value);
  select.dataset.key = `${key}|picker`;
  return select;
}

// The menu says which machine the row shows. Its own words tell where the entry
// is off or set up differently, so nobody has to try all of them.
function where(entry, name, plan) {
  if (state.machines.length < 2) return null;
  if (entry.machine) return el("span", { className: "quiet", textContent: `${entry.machine} only`, title: `Declared for ${entry.machine} in ocp.yaml` });
  const all = known(entry);
  const usual = plan.rest.size ? plan.rest : plan.base;
  const off = all.filter(m => !reaches(entry, plan, m));
  const differs = all.filter(m => !off.includes(m) && columns(entry).some(h => uses(m, h) && gets(plan, m, h) !== usual.has(h)));
  const select = picker(entry.id, `Machine shown for ${name}`, viewOf(entry), all.map(m => [m, m + (off.includes(m) ? " (off)" : differs.includes(m) ? " *" : "")]), machine => {
    if (machine === scope) views.delete(entry.id); else views.set(entry.id, machine);
    drawBay();
  });
  // An asterisk marks machines set up differently, and the row that has any.
  if (differs.length) {
    select.options[0].textContent += " *";
    select.title = `* Different on ${some(differs)}`;
    select.setAttribute("aria-description", `Different on ${some(differs)}`);
  }
  let note = "";
  if (!viewOf(entry)) {
    const on = all.length - off.length;
    if (!on) note = "off everywhere";
    else if (off.length) note = on === 1 ? `on ${all.find(m => !off.includes(m))} only` : off.length === 1 ? `not on ${off[0]}` : `on ${on} of ${all.length}`;
  }
  return el("div", {}, select, note ? el("small", { textContent: note, title: note }) : null);
}

function rowSwitch(entry, name, plan) {
  const machine = viewOf(entry);
  const on = (machine ? [machine] : known(entry)).some(m => reaches(entry, plan, m));
  const says = `Turn ${on ? "off" : "on"} ${machine ? `on ${machine}` : "on every machine"}`;
  const button = el("button", { type: "button", className: "remove power", title: says, "aria-label": `${name}: ${says}`, onclick: () => toggleRow(entry) }, icon("power"));
  button.dataset.key = `${entry.id}|power`;
  return button;
}

// What this harness said about an entry it could not take, on this machine.
function refusal(entry, name, harness) {
  if ((viewOf(entry) || state.machine) !== state.machine) return "";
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

// Says what a marked change does, such as "off in Codex on cosmonaut".
function describe(entry) {
  const plan = planOf(entry);
  const before = original(entry);
  const name = label(entry)[0];
  const all = entry.machine ? [entry.machine] : known(entry);
  if (nowhere(plan)) return `${name}: off everywhere. Turn it on somewhere, or remove it.`;
  const groups = new Map(); // direction and machines -> harnesses
  for (const h of columns(entry)) for (const on of [true, false]) {
    const machines = all.filter(m => gets(plan, m, h) === on && gets(before, m, h) !== on);
    if (!machines.length) continue;
    const key = JSON.stringify([on, machines]);
    groups.set(key, [...groups.get(key) || [], NAMES[h]]);
  }
  const parts = [...groups].map(([key, harnesses]) => {
    const [on, machines] = JSON.parse(key);
    const which = harnesses.length === columns(entry).length ? "" : ` in ${list(harnesses)}`;
    return `${on ? "on" : "off"}${which} on ${machines.length === all.length && all.length > 1 ? "every machine" : some(machines)}`;
  });
  return `${name}: ${parts.join("; ") || "changed for machines added later"}`;
}

function drawPending() {
  const changed = state.entries.filter(e => edits.has(e.id));
  const stuck = changed.filter(e => nowhere(edits.get(e.id)));
  // What blocks Apply is said first.
  const lines = [...stuck, ...changed.filter(e => !stuck.includes(e))].map(describe);
  $("pending").hidden = !lines.length;
  $("pending-text").replaceChildren(...lines.slice(0, 3).map(text => el("li", { textContent: text })), ...(lines.length > 3 ? [el("li", { textContent: `and ${lines.length - 3} more` })] : []));
  $("apply").disabled = busy || stuck.length > 0;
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
  if (before !== state.hash) views.clear();
  draw();
}

// Every action shows what it is doing, then the state it left behind.
async function act(button, doing, done, path, body) {
  if (busy) return false;
  busy = true;
  let result = true;
  const text = button?.textContent;
  if (button) {
    button.textContent = doing;
    button.disabled = true;
  } else toast(doing);
  try {
    await call(path, body);
    edits.clear();
  } catch (error) {
    result = error;
  }
  await load().catch(error => toast(error.message));
  busy = false;
  if (button) {
    button.textContent = text;
    button.disabled = false;
  }
  if (state) { drawScope(); drawPending(); }
  // The file editor shows its own errors.
  if (result === true) toast(done);
  else if (!$("editor").open) toast(result.message);
  return result;
}

async function sync(button, name, done) {
  if (edits.size && !await ask("Sync without your changes?", "The changes you marked are not applied yet and would be discarded.", "Sync")) return;
  act(button, "Syncing", done, "api/sync", { name });
}
$("drawer-toggle").onclick = () => openDrawer($("drawer").inert);

// The search is a round button until it is needed, as on the Windy landing page.
function openFinder(open) {
  $("finder").classList.toggle("open", open);
  $("find-open").disabled = open;
  if (open) $("find").focus();
}
function find(text) {
  $("find").value = text;
  $("machines").scrollTop = 0;
  drawMachines();
}
$("find-open").onclick = () => openFinder(true);
$("find").oninput = () => find($("find").value);
$("find-clear").onclick = () => { $("find").focus(); find(""); };
$("find").onkeydown = event => { if (event.key === "Escape") { event.preventDefault(); find(""); openFinder(false); $("find-open").focus(); } };
$("finder").addEventListener("focusout", event => { if (!$("finder").contains(event.relatedTarget) && !$("find").value) openFinder(false); });
$("sync-all").onclick = () => {
  const others = state.machines.filter(m => !m.current && m.auto).length;
  sync($("sync-all"), "", others ? `${state.machine || "This machine"} is synced. Asked ${count(others, "other machine")} to sync.` : "Synced");
};
$("show-all").onclick = () => choose("");
$("sync").onclick = () => {
  const m = state.machines.find(m => m.machine === scope);
  sync($("sync"), m.machine, m.current ? `${m.machine} is synced` : `Asked ${m.machine} to sync`);
};
$("apply").onclick = async () => {
  const changes = state.entries.filter(e => edits.has(e.id)).map(e => ({ id: e.id, only: closePlan(edits.get(e.id), columns(e)) }));
  // An older OCP refuses a file with by_machine in it and stops syncing.
  const others = state.machines.filter(m => m.seen && m.version !== state.version).map(m => m.machine);
  if (others.length && changes.some(c => c.only.by_machine) &&
    !await ask("Update OCP there first?", `${some(others)} ${others.length > 1 ? "run" : "runs"} another version of OCP. A version without per-machine switches cannot read this change, and stops syncing until it is updated.`, "Apply anyway")) return;
  act($("apply"), "Applying", "Applied", "api/limits", { hash: state.hash, changes });
};
$("discard").onclick = () => { edits.clear(); draw(); };

async function undo(change) {
  const word = change.undoes ? "Redo" : "Undo";
  if (await ask(`${word} this change?`, `“${change.subject}” is reversed here and on every machine that syncs. Later changes stay.`, word))
    act(null, `${word}ing`, change.undoes ? "Redone" : "Undone", "api/undo", { id: change.id });
}

async function remove(entry, name) {
  if (edits.size) return toast("Apply or discard your other changes first.");
  if (await ask(`Remove ${name}?`, `It goes away ${entry.machine ? `on ${entry.machine}` : "in every harness, on every machine"}. You can undo this under Changes.`, "Remove"))
    act(null, "Removing", "Removed", "api/remove", { hash: state.hash, id: entry.id });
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

// While machines are being waited for, their answers are fetched too.
setInterval(() => { if (state && !busy && !document.hidden && state.machines.some(m => m.asked && Date.now() - new Date(m.asked) < 3600000)) call("api/refresh", {}).catch(() => {}); }, 30000);
window.addEventListener("beforeunload", event => { if (edits.size) event.preventDefault(); });
setInterval(() => { if (state && !busy && !edits.size && !document.hidden && !document.querySelector("dialog[open]")) load().catch(() => {}); }, 30000);
load().catch(error => { $("headline").textContent = "The setup could not be read"; $("problem").textContent = error.message; $("problem").hidden = false; });
