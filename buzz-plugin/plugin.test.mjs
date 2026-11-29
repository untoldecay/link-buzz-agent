// node --test buzz-plugin
import { test } from "node:test";
import assert from "node:assert/strict";
import { apply, buildLog, activityTab, inject, TYPE_ID } from "./remote-agents/plugin.js";
import { readFileSync } from "node:fs";

const AGENT = "a".repeat(64);
const OTHER = "b".repeat(64);
const CHANNEL = "11111111-2222-3333-4444-555555555555";

let seq = 0;
const frame = (kind, payload, extra = {}) => ({
  seq: ++seq,
  timestamp: new Date(Date.UTC(2026, 10, 29, 17, 0, seq)).toISOString(),
  kind,
  agentIndex: null,
  channelId: CHANNEL,
  sessionId: "s1",
  turnId: "t1",
  payload,
  ...extra,
});
const update = (u) => frame("acp_read", { jsonrpc: "2.0", method: "session/update", params: { sessionId: "s1", update: u } });
const record = (agent, value, receivedAt = 0) => ({
  id: String(++seq).padStart(64, "0"),
  agent,
  createdAt: 0,
  plaintext: JSON.stringify(value),
  receivedAt,
  kind: value.kind,
  channelIds: [CHANNEL],
});

function turnFrames() {
  return [
    frame("turn_started", { source: "channel", triggeringEventIds: [] }, { startedAt: "2026-11-29T17:00:00Z" }),
    frame("acp_write", {
      jsonrpc: "2.0", id: 1, method: "session/prompt",
      params: { sessionId: "s1", prompt: [
        { type: "text", text: "[Context]\nScope: channel" },
        { type: "text", text: "[Buzz event: @mention]\nEvent ID: x\nKind: 9\nContent: check the disk" },
      ] },
    }),
    update({ sessionUpdate: "agent_thought_chunk", messageId: "m1", content: { type: "text", text: "Let me " } }),
    update({ sessionUpdate: "agent_thought_chunk", messageId: "m1", content: { type: "text", text: "look." } }),
    update({ sessionUpdate: "tool_call", toolCallId: "tc1", title: "terminal: df -h", kind: "execute", status: "in_progress",
      content: [{ type: "content", content: { type: "text", text: "df -h" } }] }),
    update({ sessionUpdate: "tool_call_update", toolCallId: "tc1", status: "completed",
      content: [{ type: "content", content: { type: "text", text: "/dev/sda1 40% used" } }] }),
    update({ sessionUpdate: "agent_message_chunk", messageId: "m2", content: { type: "text", text: "Disk is 40% full." } }),
    frame("turn_completed", {}),
  ];
}

test("builds one turn from single frames (Hermes plugin)", () => {
  const log = buildLog(turnFrames().map((f) => record(AGENT, f)), AGENT);
  assert.equal(log.length, 1);
  const [turn] = log;
  assert.equal(turn.state, "done");
  assert.equal(turn.channelId, CHANNEL);
  assert.equal(turn.prompt, "check the disk");
  assert.deepEqual(turn.items.map((i) => i.type), ["thought", "tool", "message"]);
  assert.equal(turn.items[0].text, "Let me look.");
  assert.equal(turn.items[1].status, "completed");
  assert.equal(turn.items[1].title, "terminal: df -h");
  assert.equal(turn.items[1].output, "/dev/sda1 40% used");
  assert.equal(turn.items[2].text, "Disk is 40% full.");
});

test("reads buzz-acp batches the same way", () => {
  const batch = { seq: 99, timestamp: "2026-11-29T17:01:00Z", kind: "batch", payload: { events: turnFrames() } };
  const [turn] = buildLog([record(AGENT, batch)], AGENT);
  assert.equal(turn.items.length, 3);
  assert.equal(turn.state, "done");
});

test("keeps other agents, bad records and turnless frames out", () => {
  const records = [
    record(OTHER, frame("turn_started", {}, { turnId: "other" })),
    { ...record(AGENT, frame("turn_started", {})), plaintext: "not json" },
    record(AGENT, frame("control_result", { type: "cancel_turn" }, { turnId: null })),
  ];
  assert.deepEqual(buildLog(records, AGENT), []);
});

test("marks failures and orders turns newest first", () => {
  const first = record(AGENT, frame("turn_started", {}, { turnId: "old", startedAt: "2026-11-29T10:00:00Z" }));
  const second = record(AGENT, frame("turn_started", {}, { turnId: "new", startedAt: "2026-11-29T12:00:00Z" }));
  const error = record(AGENT, frame("turn_error", { outcome: "failed", error: "rate limited" }, { turnId: "new" }));
  const log = buildLog([first, second, error], AGENT);
  assert.deepEqual(log.map((t) => t.turnId), ["new", "old"]);
  assert.equal(log[0].state, "failed");
  assert.equal(log[0].error, "rate limited");
  assert.equal(log[1].state, "working");
});

test("an update for an unseen tool call still shows the tool", () => {
  const [turn] = buildLog([record(AGENT, update({ sessionUpdate: "tool_call_update", toolCallId: "x", status: "failed" }))], AGENT);
  assert.equal(turn.items[0].type, "tool");
  assert.equal(turn.items[0].status, "failed");
});

test("registers a hosted type Buzz accepts, with no way to create, rename or stop", async () => {
  let type;
  apply({ react: {}, relay: {}, agents: { register: (t) => (type = t) } });
  assert.deepEqual(inject, ["react", "relay", "agents"]);
  assert.equal(type.id, TYPE_ID);
  assert.match(type.id, /^[a-z0-9][a-z0-9._-]*$/);
  assert.ok(type.title && typeof type.defaults === "function");
  // service.ts register: a hosted type has these four, and no run/models/timeoutMs.
  for (const step of ["provision", "activate", "profile", "remove"]) assert.equal(typeof type.remote[step], "function");
  assert.equal(type.run, undefined);
  assert.equal(type.models, undefined);
  assert.equal(type.timeoutMs, undefined);
  assert.equal(type.remote.interrupt, undefined);
  await assert.rejects(type.remote.provision({}), /set up on their server/);
  await assert.rejects(type.remote.activate({}), /set up on their server/);
  await assert.rejects(type.remote.profile({}), /Rename it on its server/);
  await type.remote.remove({});
  assert.equal(type.tabs[0].role, "activity");
});

test("manifest has only the fields Buzz allows", () => {
  const manifest = JSON.parse(readFileSync(new URL("./remote-agents/manifest.json", import.meta.url)));
  assert.deepEqual(Object.keys(manifest).sort(), ["apiVersion", "description", "id", "name"]);
  assert.equal(manifest.apiVersion, 1);
  assert.match(manifest.id, /^[a-z][a-z0-9.-]*$/);
  assert.equal(`${manifest.id}/${TYPE_ID}`, "linkbuzz.remote-agents/remote");
});

// A React stand-in: renders function components to a tree of host elements.
function fakeReact() {
  const effects = [];
  const React = {
    createElement: (type, props, ...children) => ({ type, props: props ?? {}, children: children.flat() }),
    useSyncExternalStore: (subscribe, get) => (subscribe(() => {}), get()),
    useEffect: (fn) => effects.push(fn),
    useCallback: (fn) => fn,
    useMemo: (fn) => fn(),
  };
  const render = (node) => {
    if (node == null || typeof node !== "object") return node;
    if (typeof node.type === "function") return render(node.type({ ...node.props, children: node.children }));
    return { ...node, children: node.children.map(render) };
  };
  const text = (node) =>
    node == null ? "" : typeof node !== "object" ? String(node) : node.children.map(text).join(" ");
  return { React, effects, render, text };
}

test("the Activity tab shows the log and holds an activity lease", () => {
  const { React, effects, render, text } = fakeReact();
  let leases = 0;
  const records = turnFrames().map((f) => record(AGENT, f));
  const snapshot = { status: "listening", records };
  const relay = {
    snapshot: () => ({ status: "ready", session: { agentActivity: {
      activate: () => (leases++, () => leases--),
      subscribe: () => () => {},
      snapshot: () => snapshot,
    } } }),
    subscribe: () => () => {},
  };
  const Tab = activityTab(React, relay);
  const opened = [];
  const tree = render(React.createElement(Tab, { agent: { pubkey: AGENT }, openConversation: (c) => opened.push(c) }));
  const shown = text(tree);
  for (const want of ["Done", "check the disk", "Let me look.", "✓ terminal: df -h", "/dev/sda1 40% used", "Disk is 40% full."])
    assert.ok(shown.includes(want), `missing ${want}`);
  const release = effects[0]();
  assert.equal(leases, 1);
  release();
  assert.equal(leases, 0);
  const find = (node) =>
    node && typeof node === "object" && (node.type === "button" ? node : node.children.map(find).find(Boolean));
  find(tree).props.onClick();
  assert.deepEqual(opened, [CHANNEL]);
});

test("the Activity tab says so when the community is not connected", () => {
  const { React, render, text } = fakeReact();
  const relay = { snapshot: () => ({ status: "connecting" }), subscribe: () => () => {} };
  const shown = text(render(React.createElement(activityTab(React, relay), { agent: { pubkey: AGENT } })));
  assert.ok(shown.includes("Not connected"));
});
