// Remote agents: a Buzz 1.0 plugin for agents that run on your own server.
//
// Buzz 1.0 lists an agent whose key is not on this computer from your kind
// 30177 record of it. With a runtime no plugin provides, it shows the agent as
// "On another device": no direct messages and no Activity tab. This plugin
// provides the runtime `linkbuzz.remote-agents/remote` as a hosted type, so
// agents listed under it (link-buzz-agent --buzz1) can be messaged, and their
// Activity tab shows the live log they send (kind 24200 observer frames, which
// Buzz itself decrypts). The plugin never holds or asks for any key, and never
// creates, renames or stops an agent: that happens on its server.

export const inject = ["react", "relay", "agents"];

export const TYPE_ID = "remote";
const CLIP = 20000;
const MAX_ITEMS = 400;

const SET_UP_ON_SERVER =
  "Agents of this type are set up on their server, then listed here with link-buzz-agent --buzz1.";

export function apply(ctx) {
  const React = ctx.react;
  ctx.agents.register({
    id: TYPE_ID,
    title: "On a server",
    description:
      "An agent that runs on your own server. Set it up there, then list it here with link-buzz-agent.",
    defaults: () => ({ config: {} }),
    summary: () => "Runs on its server",
    tabs: [
      {
        id: "activity",
        title: "Activity",
        role: "activity",
        component: activityTab(React, ctx.relay),
      },
    ],
    remote: {
      provision: async () => {
        throw new Error(SET_UP_ON_SERVER);
      },
      activate: async () => {
        throw new Error(SET_UP_ON_SERVER);
      },
      profile: async () => {
        throw new Error(
          "Rename it on its server: this computer has no key for it.",
        );
      },
      // Delete removes the agent from your list here. It keeps running on its
      // server; list it again with link-buzz-agent --buzz1.
      remove: async () => {},
    },
  });
}

// ── log ──

function textOf(value) {
  if (typeof value === "string") return value;
  if (Array.isArray(value)) return value.map(textOf).filter(Boolean).join("\n");
  if (value && typeof value === "object") {
    if (typeof value.text === "string") return value.text;
    if (value.content !== undefined) return textOf(value.content);
  }
  return "";
}

const clip = (text) =>
  text.length > CLIP ? text.slice(0, CLIP) + "\n… (cut)" : text;

function time(text, fallback) {
  const at = Date.parse(text);
  return Number.isFinite(at) ? at : fallback;
}

/** What a session/prompt asked: buzz-acp's "Content:" line, else its text. */
function promptText(params) {
  const blocks = Array.isArray(params?.prompt) ? params.prompt : [];
  const text = blocks.map(textOf).join("\n");
  const content = text.lastIndexOf("\nContent: ");
  return clip((content >= 0 ? text.slice(content + 10) : text).trim());
}

function addChunk(turn, type, messageId, text) {
  const last = turn.items[turn.items.length - 1];
  const same = turn.items.findLast?.(
    (item) => item.type === type && messageId && item.messageId === messageId,
  );
  const into = same ?? (last?.type === type && !messageId ? last : undefined);
  if (into) into.text = clip(into.text + text);
  else if (turn.items.length < MAX_ITEMS)
    turn.items.push({ type, messageId, text: clip(text) });
}

function sessionUpdate(turn, update) {
  switch (update?.sessionUpdate) {
    case "agent_thought_chunk":
      return addChunk(turn, "thought", update.messageId, textOf(update.content));
    case "agent_message_chunk":
      return addChunk(turn, "message", update.messageId, textOf(update.content));
    case "tool_call": {
      if (turn.items.length >= MAX_ITEMS) return;
      turn.items.push({
        type: "tool",
        id: update.toolCallId,
        title: update.title || update.kind || "tool",
        status: update.status || "pending",
        output: clip(textOf(update.content)),
      });
      return;
    }
    case "tool_call_update": {
      const tool = turn.items.findLast?.(
        (item) => item.type === "tool" && item.id === update.toolCallId,
      );
      if (!tool) return sessionUpdate(turn, { ...update, sessionUpdate: "tool_call" });
      if (update.title) tool.title = update.title;
      if (update.status) tool.status = update.status;
      const output = textOf(update.content);
      if (output) tool.output = clip(output);
      return;
    }
    case "plan": {
      const entries = Array.isArray(update.entries) ? update.entries : [];
      const text = entries
        .map((e) => `${e.status === "completed" ? "✓" : "·"} ${textOf(e.content ?? e)}`)
        .join("\n");
      if (text && turn.items.length < MAX_ITEMS)
        turn.items.push({ type: "plan", text: clip(text) });
      return;
    }
  }
}

function fold(turns, frame, receivedAt) {
  if (!frame || typeof frame !== "object" || typeof frame.turnId !== "string" || !frame.turnId)
    return;
  const at = time(frame.timestamp, receivedAt);
  let turn = turns.get(frame.turnId);
  if (!turn) {
    turn = {
      turnId: frame.turnId,
      channelId: frame.channelId ?? null,
      startedAt: time(frame.startedAt, at),
      updatedAt: at,
      state: "working",
      prompt: "",
      items: [],
    };
    turns.set(frame.turnId, turn);
  }
  turn.updatedAt = Math.max(turn.updatedAt, at);
  if (!turn.channelId && frame.channelId) turn.channelId = frame.channelId;
  const payload = frame.payload;
  switch (frame.kind) {
    case "turn_started":
      turn.startedAt = time(frame.startedAt, at);
      return;
    case "acp_write":
      if (payload?.method === "session/prompt" && !turn.prompt)
        turn.prompt = promptText(payload.params);
      return;
    case "acp_read":
      if (payload?.method === "session/update")
        sessionUpdate(turn, payload.params?.update);
      return;
    case "turn_completed":
      turn.state = payload?.outcome === "cancelled" ? "stopped" : "done";
      if (payload?.outcome === "failed" || payload?.outcome === "terminated")
        turn.state = "failed";
      turn.endedAt = at;
      return;
    case "turn_error":
    case "agent_panic":
      turn.state = "failed";
      turn.error = clip(textOf(payload?.error ?? payload?.message ?? ""));
      turn.endedAt = at;
      return;
  }
}

/** The agent's turns, newest first, from the activity records Buzz decrypted. */
export function buildLog(records, pubkey) {
  const turns = new Map();
  for (const record of records ?? []) {
    if (record.agent !== pubkey) continue;
    let frame;
    try {
      frame = JSON.parse(record.plaintext);
    } catch {
      continue;
    }
    const frames =
      frame?.kind === "batch" && Array.isArray(frame.payload?.events)
        ? frame.payload.events
        : [frame];
    for (const inner of frames) fold(turns, inner, record.receivedAt);
  }
  return [...turns.values()].sort((a, b) => b.startedAt - a.startedAt);
}

// ── view ──

const STATE = {
  working: "● Working",
  done: "Done",
  stopped: "Stopped",
  failed: "Failed",
};
const TOOL = { completed: "✓", failed: "✗", in_progress: "…", pending: "…" };

const pre = {
  whiteSpace: "pre-wrap",
  wordBreak: "break-word",
  margin: "4px 0",
  font: "inherit",
};
const dim = { ...pre, opacity: 0.65, fontStyle: "italic" };
const mono = { ...pre, fontFamily: "ui-monospace, Menlo, monospace", fontSize: "0.85em", maxHeight: 320, overflow: "auto" };

export function activityTab(React, relay) {
  const h = React.createElement;
  const session = () => {
    const snapshot = relay.snapshot();
    return snapshot.status === "ready" ? snapshot.session : undefined;
  };
  const subscribeRelay = (listener) => relay.subscribe(listener);
  const none = () => () => {};

  function Item({ item }) {
    if (item.type === "thought") return h("div", { style: dim }, item.text);
    if (item.type === "message") return h("div", { style: pre }, item.text);
    if (item.type === "plan") return h("div", { style: mono }, item.text);
    return h(
      "details",
      { style: { margin: "4px 0" } },
      h("summary", null, `${TOOL[item.status] ?? "·"} ${item.title}`),
      item.output ? h("div", { style: mono }, item.output) : null,
    );
  }

  function Turn({ turn, openConversation }) {
    const when = new Date(turn.startedAt).toLocaleString();
    return h(
      "section",
      {
        className: "ui-card",
        style: { padding: 12, marginBottom: 12 },
        "data-turn": turn.turnId,
      },
      h(
        "div",
        { style: { display: "flex", gap: 8, flexWrap: "wrap", alignItems: "baseline" } },
        h("strong", null, STATE[turn.state] ?? turn.state),
        h("span", { style: { opacity: 0.65 } }, when),
        turn.channelId && openConversation
          ? h(
              "button",
              { type: "button", onClick: () => openConversation(turn.channelId) },
              "Open conversation",
            )
          : null,
      ),
      turn.prompt
        ? h("details", null, h("summary", null, "Request"), h("div", { style: pre }, turn.prompt))
        : null,
      ...turn.items.map((item, index) => h(Item, { key: index, item })),
      turn.error ? h("div", { style: { ...pre, color: "var(--color-danger, #d33)" } }, turn.error) : null,
    );
  }

  return function RemoteActivity({ agent, openConversation }) {
    const current = React.useSyncExternalStore(subscribeRelay, session);
    const activity = current?.agentActivity;
    // Buzz drops activity frames while nobody holds a lease.
    React.useEffect(() => activity?.activate?.(), [activity]);
    const subscribe = React.useCallback(
      (listener) => (activity ? activity.subscribe(listener) : none()),
      [activity],
    );
    const snapshot = React.useSyncExternalStore(subscribe, () => activity?.snapshot());
    const turns = React.useMemo(
      () => buildLog(snapshot?.records, agent.pubkey),
      [snapshot, agent.pubkey],
    );
    const note = h(
      "p",
      { style: { opacity: 0.65, marginTop: 0 } },
      "The live log this agent sends while it works. Buzz keeps it only while the app is open.",
    );
    if (!activity)
      return h("div", { style: { padding: 12 } }, note, h("p", null, "Not connected to the community."));
    const status =
      snapshot && snapshot.status !== "listening"
        ? h("p", null, `Activity is ${snapshot.status}.`)
        : null;
    return h(
      "div",
      { style: { padding: 12 } },
      note,
      status,
      turns.length
        ? turns.map((turn) => h(Turn, { key: turn.turnId, turn, openConversation }))
        : h("p", null, "Nothing yet. Mention the agent and its next turn shows here."),
    );
  };
}
