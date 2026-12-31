"use strict";

// How an entry's `only:` in ocp.yaml is changed. A plan is the same thing as a
// table: which harnesses get the entry on each machine.
//   rows  machine -> set of harnesses, for every machine known
//   rest  the set for machines nobody has named yet
//   base  what a machine gets when the entry is turned on there
// Entries declared inside a machine's overlay have no rows, just the rest.

function openPlan(only, columns, machines) {
  const base = new Set(only.harness?.length ? only.harness : columns);
  const limited = only.machine?.length > 0;
  const by = only.by_machine || {};
  const row = m => {
    if (!by[m]) return !limited || only.machine.includes(m) ? base : [];
    return by[m][0] === "all" ? columns : by[m][0] === "none" ? [] : by[m];
  };
  const names = machines.length ? new Set([...machines, ...only.machine || [], ...Object.keys(by)]) : [];
  return { base, rest: new Set(limited ? [] : base), rows: new Map([...names].map(m => [m, new Set(row(m))])) };
}

const copyPlan = p => ({ base: p.base, rest: new Set(p.rest), rows: new Map([...p.rows].map(([m, row]) => [m, new Set(row)])) });
const gets = (plan, machine, harness) => (plan.rows.get(machine) || plan.rest).has(harness);
const nowhere = plan => plan.rows.size ? [...plan.rows.values()].every(row => !row.size) : !plan.rest.size;

const covers = (row, columns) => columns.every(h => row.has(h));
const rowKey = (row, columns) => covers(row, columns) ? "all" : [...row].sort().join();

function samePlan(a, b, columns) {
  return rowKey(a.rest, columns) === rowKey(b.rest, columns) && [...a.rows].every(([m, row]) => rowKey(row, columns) === rowKey(b.rows.get(m), columns));
}

// An empty machine stands for all of them, those added later too.
function setHarness(plan, machine, harness, on) {
  for (const row of machine ? [plan.rows.get(machine)] : [plan.rest, ...plan.rows.values()]) on ? row.add(harness) : row.delete(harness);
}

function setMachine(plan, machine, on) {
  plan.rows.set(machine, new Set(!on ? [] : plan.rest.size ? plan.rest : plan.base));
}

function setAll(plan, on) {
  plan.rest = new Set(on ? plan.base : []);
  for (const m of plan.rows.keys()) plan.rows.set(m, new Set(plan.rest));
}

// closePlan writes the shortest `only:` that says the same.
function closePlan(plan, columns) {
  const key = row => rowKey(row, columns);
  const names = row => [...columns.filter(h => row.has(h)), ...[...row].filter(h => !columns.includes(h))];
  const rows = [...plan.rows];
  let common = plan.rest;
  const only = {};
  // Every machine alike is the rule, not a list of exceptions.
  if (rows.length && rows.every(([, row]) => key(row) === key(rows[0][1]))) common = rows[0][1];
  let rest = rows;
  if (!common.size) {
    const votes = new Map();
    for (const [, row] of rows) if (row.size) votes.set(key(row), (votes.get(key(row)) || 0) + (key(row) === key(plan.base) ? 1.5 : 1));
    const best = [...votes].sort((a, b) => b[1] - a[1])[0]?.[0];
    const chosen = rows.filter(([, row]) => row.size && key(row) === best);
    common = chosen[0]?.[1] || common;
    only.machine = chosen.map(([m]) => m);
    rest = rows.filter(([, row]) => row.size);
  }
  if (!covers(common, columns)) only.harness = names(common);
  const different = rest.filter(([, row]) => key(row) !== key(common));
  if (different.length) only.by_machine = Object.fromEntries(different.map(([m, row]) => [m, !row.size ? ["none"] : covers(row, columns) ? ["all"] : names(row)]));
  return only;
}
