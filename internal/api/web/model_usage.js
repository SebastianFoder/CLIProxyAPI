"use strict";

const byId = (id) => document.getElementById(id);
const integer = new Intl.NumberFormat();
const usd = new Intl.NumberFormat(undefined, {
  style: "currency", currency: "USD", maximumFractionDigits: 4
});
const totalsFields = [
  "requests", "input_tokens", "cached_input_tokens", "output_tokens", "reasoning_tokens",
  "total_tokens", "estimated_usd", "priced_requests", "unpriced_requests"
];
let managementKey = "";
let snapshot;
let pending;

function sum(into, row) {
  for (const field of totalsFields) {
    into[field] = (into[field] || 0) + row[field];
  }
  return into;
}

function estimatedCost(row) {
  if (!row.priced_requests) return "—";
  return row.estimated_usd > 0 && row.estimated_usd < 0.0001
    ? "< " + usd.format(0.0001)
    : usd.format(row.estimated_usd);
}

function render() {
  const { rows } = snapshot;
  const byEffort = byId("group").value === "effort";
  const sortBy = byId("sort").value;
  const totals = rows.reduce(sum, {});
  const groups = new Map();
  for (const row of rows) {
    const key = JSON.stringify([row.provider, row.model, byEffort ? row.effort : ""]);
    if (!groups.has(key)) {
      groups.set(key, { provider: row.provider, model: row.model, effort: row.effort });
    }
    sum(groups.get(key), row);
  }
  const sorted = [...groups.values()].sort((a, b) => {
    if (sortBy === "estimated_usd") {
      const coverage = Number(b.priced_requests > 0) - Number(a.priced_requests > 0);
      if (coverage) return coverage;
    }
    return b[sortBy] - a[sortBy] || a.model.localeCompare(b.model)
      || a.provider.localeCompare(b.provider) || a.effort.localeCompare(b.effort);
  });
  byId("totalRequests").textContent = integer.format(totals.requests || 0);
  byId("totalTokens").textContent = integer.format(totals.total_tokens || 0);
  byId("totalCost").textContent = estimatedCost(totals);
  byId("effortHead").hidden = !byEffort;
  const unpriced = totals.unpriced_requests || 0;
  const first = rows.reduce((earliest, row) => Math.min(earliest, Date.parse(row.first_recorded_at)), Infinity);
  byId("coverage").textContent = [
    Number.isFinite(first) ? "Since " + new Date(first).toLocaleDateString() : "",
    unpriced ? integer.format(unpriced) + " unpriced token-bearing requests" : ""
  ].filter(Boolean).join(" · ");

  const maxTokens = sorted.reduce((largest, row) => Math.max(largest, row.total_tokens), 1);
  const tableRows = document.createDocumentFragment();
  for (const row of sorted) {
    const tr = tableRows.appendChild(document.createElement("tr"));
    const model = tr.insertCell();
    model.textContent = row.model;
    if (row.provider) model.appendChild(document.createElement("small")).textContent = row.provider;
    if (byEffort) {
      const effort = tr.insertCell();
      effort.className = "effort";
      effort.textContent = row.effort || "Unspecified";
    }
    for (const field of totalsFields.slice(0, 7)) {
      const cell = tr.insertCell();
      cell.textContent = integer.format(row[field]);
      if (field === "total_tokens" && row.total_tokens > 0) {
        const meter = cell.appendChild(document.createElement("meter"));
        meter.max = maxTokens;
        meter.value = row.total_tokens;
        meter.setAttribute("aria-label", "Tokens relative to the most-used row");
      }
    }
    const cost = tr.insertCell();
    cost.textContent = estimatedCost(row);
    if (row.unpriced_requests > 0) {
      cost.appendChild(document.createElement("small")).textContent =
        integer.format(row.unpriced_requests) + " unpriced";
    }
  }
  byId("rows").replaceChildren(tableRows);
}

function lock() {
  pending?.abort();
  managementKey = "";
  snapshot = undefined;
  byId("unlock").hidden = false;
  byId("actions").hidden = true;
  byId("dashboard").hidden = true;
  byId("status").textContent = "";
  byId("rows").replaceChildren();
  byId("key").focus();
}

async function load() {
  pending?.abort();
  const controller = new AbortController();
  pending = controller;
  const status = byId("status");
  byId("refresh").disabled = true;
  status.textContent = "Loading usage…";
  try {
    const response = await fetch("/v8/management/observability/usage/models", {
      headers: { Authorization: "Bearer " + managementKey },
      cache: "no-store",
      signal: controller.signal
    });
    if (response.status === 401 || response.status === 403) {
      lock();
      status.textContent = "Management authentication failed or access is restricted.";
      return;
    }
    if (!response.ok) throw new Error("Usage is unavailable (HTTP " + response.status + ").");
    snapshot = await response.json();
    byId("unlock").hidden = true;
    byId("actions").hidden = false;
    byId("dashboard").hidden = snapshot.rows.length === 0;
    status.textContent = snapshot.enabled
      ? (snapshot.rows.length ? "" : "No model usage recorded yet.")
      : "Collection is paused. Set observability.usage.usage-statistics-enabled to true to record new requests.";
    render();
  } catch (error) {
    if (!controller.signal.aborted) {
      status.textContent = error.message || "Usage could not be loaded.";
    }
  } finally {
    if (pending === controller) byId("refresh").disabled = false;
  }
}

byId("unlock").addEventListener("submit", (event) => {
  event.preventDefault();
  managementKey = byId("key").value;
  byId("key").value = "";
  load();
});
byId("refresh").addEventListener("click", load);
byId("lock").addEventListener("click", lock);
byId("group").addEventListener("change", render);
byId("sort").addEventListener("change", render);
