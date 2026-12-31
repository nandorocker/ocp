"use strict";
const assert = require("node:assert");
const fs = require("node:fs");
const path = require("node:path");
const source = fs.readFileSync(path.join(__dirname, "../web/limits.js"), "utf8");
const { openPlan, gets, nowhere, setHarness, setMachine, setAll, closePlan, copyPlan, samePlan } =
  new Function(source + "; return { openPlan, gets, nowhere, setHarness, setMachine, setAll, closePlan, copyPlan, samePlan };")();

const H = ["claude", "codex", "grok"];
const M = ["mac", "old", "windy"];
function check(only, edit, want, columns = H, machines = M) {
  const plan = openPlan(only, columns, machines);
  edit(plan);
  const got = closePlan(plan, columns);
  assert.deepStrictEqual(got, want);
  // What is written reads back as the same table.
  const back = openPlan(got, columns, machines);
  assert(samePlan({ ...plan, rest: back.rest }, back, columns), JSON.stringify(got));
}
const off = (m, h) => p => setHarness(p, m, h, false);
const on = (m, h) => p => setHarness(p, m, h, true);
const all = (...edits) => p => edits.forEach(e => e(p));

// One machine's switch leaves the others alone.
check({}, off("mac", "codex"), { by_machine: { mac: ["claude", "grok"] } });
check({}, all(off("mac", "codex"), on("mac", "codex")), {});
check({}, off("", "codex"), { harness: ["claude", "grok"] });
// Every machine changed one by one is the same as all of them at once.
check({}, all(...M.map(m => off(m, "codex"))), { harness: ["claude", "grok"] });
check({ by_machine: { mac: ["none"] } }, on("", "codex"), { by_machine: { mac: ["codex"] } });
// Whole machines.
check({}, p => setMachine(p, "mac", false), { by_machine: { mac: ["none"] } });
check({ harness: ["claude"] }, all(p => setAll(p, false), p => setMachine(p, "windy", true)), { machine: ["windy"], harness: ["claude"] });
check({ machine: ["windy"] }, p => setMachine(p, "mac", true), { machine: ["mac", "windy"] });
check({ machine: ["windy"] }, on("mac", "grok"), { machine: ["windy"], by_machine: { mac: ["grok"] } });
check({ machine: ["windy"] }, p => setAll(p, true), {});
// Names the panel does not show are kept.
check({ harness: ["claude", "antigravity"] }, on("", "grok"), { harness: ["claude", "grok", "antigravity"] });
check({ machine: ["windy", "gone"] }, off("windy", "codex"), { machine: ["gone"], by_machine: { windy: ["claude", "grok"] } });
// Entries of one machine's overlay, and plugins.
check({}, off("", "codex"), { harness: ["claude", "grok"] }, H, []);
check({}, p => setMachine(p, "mac", false), { by_machine: { mac: ["none"] } }, ["opencode"]);

const plan = openPlan({}, H, M);
const copy = copyPlan(plan);
for (const m of M) setMachine(copy, m, false);
assert(nowhere(copy) && !nowhere(plan) && gets(plan, "mac", "claude"));
