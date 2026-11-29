package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/untoldecay/link-buzz-agent/internal/fakerelay"
	"github.com/untoldecay/link-buzz-agent/internal/nostr"
	"github.com/untoldecay/link-buzz-agent/internal/records"
	"github.com/untoldecay/link-buzz-agent/internal/registry"
)

var (
	vpsAgent  = strings.Repeat("a", 64)
	oldKey    = strings.Repeat("b", 64)
	listedOne = strings.Repeat("c", 64)
)

func mustKey(t *testing.T, hexKey string) nostr.Key {
	t.Helper()
	k, err := nostr.ParseSecret(hexKey)
	if err != nil {
		t.Fatal(err)
	}
	return k
}

func record(t *testing.T, k nostr.Key, created int64, d, content string, extra ...[]string) nostr.Event {
	t.Helper()
	ev := nostr.Event{Kind: records.Kind, CreatedAt: created, Tags: append([][]string{{"d", d}}, extra...), Content: content}
	if err := k.Sign(&ev); err != nil {
		t.Fatal(err)
	}
	return ev
}

// A whole --buzz1 run minus the prompts: sign in, read, relist the chosen
// hidden agents, check, then roll one back.
func TestRelistAgainstRelay(t *testing.T) {
	owner := mustKey(t, strings.Repeat("1", 64))
	vpsContent := `{"name":"Research Agent","persona_id":"p","parallelism":10,"respond_to":"owner-only"}`
	relay := fakerelay.Start(
		record(t, owner, 100, vpsAgent, vpsContent),
		record(t, owner, 100, oldKey, `{"name":"Old Key","parallelism":10,"respond_to":"owner-only"}`),
		record(t, owner, 100, listedOne, `{"name":"ClaudeMini","parallelism":10,"respond_to":"owner-only"}`, []string{"runtime", "buzz.claude-code/claude-code"}),
	)
	defer relay.Close()

	r, err := nostr.Dial(relay.URL)
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	if err := r.Auth(owner); err != nil {
		t.Fatal(err)
	}
	all, err := fetchRecords(r, owner.PubKey())
	if err != nil || len(all) != 3 {
		t.Fatalf("fetchRecords = %d, %v", len(all), err)
	}
	var picks []records.Record
	for _, rec := range all {
		if rec.Pubkey == vpsAgent { // the person unticked the old key
			picks = append(picks, rec)
		}
	}

	now := func() time.Time { return time.Unix(200, 0) }
	if failed := relist(r, owner, picks, "buzz.claude-code/claude-code", now); len(failed) != 0 {
		t.Fatalf("relist failed: %v", failed)
	}
	if missing, err := missingRuntime(r, owner.PubKey(), picks, "buzz.claude-code/claude-code"); err != nil || len(missing) != 0 {
		t.Fatalf("missingRuntime = %v, %v", missing, err)
	}

	if len(relay.Received) != 1 {
		t.Fatalf("relay received %d events, want only the one chosen", len(relay.Received))
	}
	got := relay.Received[0]
	if got.PubKey != owner.PubKey() || got.Content != vpsContent || got.Tag("runtime") != "buzz.claude-code/claude-code" || got.Tag("d") != vpsAgent {
		t.Fatalf("published %+v", got)
	}
	after := records.Latest(relay.Events(), owner.PubKey())
	for _, rec := range after {
		switch rec.Pubkey {
		case oldKey:
			if rec.Runtime != "" || rec.Event.CreatedAt != 100 {
				t.Fatal("the unticked record changed")
			}
		case listedOne:
			if rec.Event.CreatedAt != 100 {
				t.Fatal("an already-listed record changed")
			}
		}
	}

	// Rollback puts the original content and tags back, newer than the relist.
	restore := records.Restore(picks[0].Event, &got, 150)
	if err := owner.Sign(&restore); err != nil {
		t.Fatal(err)
	}
	if err := r.Publish(restore); err != nil {
		t.Fatal(err)
	}
	for _, rec := range records.Latest(relay.Events(), owner.PubKey()) {
		if rec.Pubkey == vpsAgent && (rec.Runtime != "" || rec.Event.Content != vpsContent) {
			t.Fatalf("rollback left %+v", rec)
		}
	}
}

func TestRelistReportsRefusals(t *testing.T) {
	owner := mustKey(t, strings.Repeat("1", 64))
	relay := fakerelay.Start()
	defer relay.Close()
	r, err := nostr.Dial(relay.URL)
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	if err := r.Auth(owner); err != nil {
		t.Fatal(err)
	}
	bad := records.Record{Pubkey: vpsAgent, Event: nostr.Event{Kind: records.Kind, Tags: [][]string{{"d", vpsAgent}}, Content: "not json"}}
	failed := relist(r, owner, []records.Record{bad}, "buzz.goose/goose", time.Now)
	if failed[vpsAgent] == nil {
		t.Fatal("a record that cannot be rewritten should be reported, not published")
	}
	if len(relay.Received) != 0 {
		t.Fatal("something was published")
	}
}

func TestStaleCards(t *testing.T) {
	rows := []registry.Row{
		{"pubkey": strings.ToUpper(vpsAgent), "name": "Research Agent", "private_key_nsec": ""},
		{"pubkey": listedOne, "name": "ClaudeMini", "private_key_nsec": "nsec1keep"},
		{"pubkey": oldKey, "name": "Not chosen", "private_key_nsec": ""},
		{"name": "a definition row"},
	}
	picks := []records.Record{{Pubkey: vpsAgent}, {Pubkey: listedOne}}
	kept, stale := staleCards(rows, picks)
	if len(stale) != 1 || stale[0] != "Research Agent" {
		t.Fatalf("stale = %v", stale)
	}
	if len(kept) != 3 {
		t.Fatalf("kept %d rows, want 3 (a keyed row is never removed)", len(kept))
	}
}

// A second run moves the agents listed under a bundled runtime to the
// plugin's, and never touches a record Buzz 1.0 keeps itself (client-id).
func TestMoveToPluginRuntime(t *testing.T) {
	owner := mustKey(t, strings.Repeat("1", 64))
	content := `{"name":"Research Agent","parallelism":10,"respond_to":"owner-only"}`
	local := record(t, owner, 100, listedOne, `{"name":"Local One","parallelism":10,"respond_to":"owner-only"}`,
		[]string{"runtime", "buzz.claude-code/claude-code"}, []string{"client-id", "c-1"})
	relay := fakerelay.Start(
		record(t, owner, 100, vpsAgent, content, []string{"runtime", "buzz.claude-code/claude-code"}),
		record(t, owner, 100, oldKey, `{"name":"Old Key","parallelism":10,"respond_to":"owner-only"}`),
		local,
	)
	defer relay.Close()
	r, err := nostr.Dial(relay.URL)
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	if err := r.Auth(owner); err != nil {
		t.Fatal(err)
	}
	all, err := fetchRecords(r, owner.PubKey())
	if err != nil {
		t.Fatal(err)
	}
	remote := remoteRecords(all)
	if len(remote) != 2 {
		t.Fatalf("remoteRecords = %d, want the two without a client-id", len(remote))
	}
	ticked := preselected(remote)
	if !ticked[vpsAgent] || ticked[oldKey] {
		t.Fatalf("preselected = %v: the listed agent ticked, the hidden old key not", ticked)
	}
	var picks []records.Record
	for _, rec := range remote {
		if ticked[rec.Pubkey] {
			picks = append(picks, rec)
		}
	}
	if failed := relist(r, owner, picks, records.PluginRuntime, func() time.Time { return time.Unix(200, 0) }); len(failed) != 0 {
		t.Fatal(failed)
	}
	if missing, err := missingRuntime(r, owner.PubKey(), picks, records.PluginRuntime); err != nil || len(missing) != 0 {
		t.Fatalf("missingRuntime = %v, %v", missing, err)
	}
	if missing, _ := missingRuntime(r, owner.PubKey(), picks, "buzz.claude-code/claude-code"); len(missing) != 1 {
		t.Fatal("missingRuntime must check the runtime itself, not just that one is set")
	}
	for _, rec := range records.Latest(relay.Events(), owner.PubKey()) {
		switch rec.Pubkey {
		case vpsAgent:
			if rec.Runtime != records.PluginRuntime || rec.Event.Content != content {
				t.Fatalf("moved record = %+v", rec)
			}
		case listedOne:
			if rec.Event.ID != local.ID {
				t.Fatal("a record Buzz 1.0 keeps changed")
			}
		case oldKey:
			if rec.Runtime != "" {
				t.Fatal("the unticked old key changed")
			}
		}
	}
}

func TestPreselectFirstRun(t *testing.T) {
	ticked := preselected([]records.Record{{Pubkey: vpsAgent}, {Pubkey: oldKey}})
	if !ticked[vpsAgent] || !ticked[oldKey] {
		t.Fatal("with nothing listed yet, every agent starts ticked")
	}
}

func TestWritePluginMatchesSource(t *testing.T) {
	dir := t.TempDir()
	if err := writePlugin(dir); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"manifest.json", "plugin.js"} {
		got, err := os.ReadFile(filepath.Join(dir, name))
		if err != nil {
			t.Fatal(err)
		}
		want, _ := os.ReadFile(filepath.Join("buzz-plugin", "remote-agents", name))
		if string(got) != string(want) {
			t.Fatalf("%s differs from the source", name)
		}
	}
	entries, _ := os.ReadDir(dir)
	if len(entries) != 2 {
		t.Fatalf("plugin folder holds %d files, want only manifest.json and plugin.js", len(entries))
	}
	var manifest struct{ ID string }
	data, _ := os.ReadFile(filepath.Join(dir, "manifest.json"))
	if err := json.Unmarshal(data, &manifest); err != nil || manifest.ID+"/remote" != records.PluginRuntime {
		t.Fatalf("manifest id %q does not match %s", manifest.ID, records.PluginRuntime)
	}
	if !records.ValidRuntime(records.PluginRuntime) {
		t.Fatal("the plugin runtime is not one Buzz accepts")
	}
}

func profile(t *testing.T, agent nostr.Key, created int64, name string, tags ...[]string) nostr.Event {
	t.Helper()
	content, _ := json.Marshal(map[string]string{"display_name": name})
	ev := nostr.Event{Kind: 0, CreatedAt: created, Tags: tags, Content: string(content)}
	if err := agent.Sign(&ev); err != nil {
		t.Fatal(err)
	}
	return ev
}

// An agent created on a server since Buzz 0.X has your attestation on its
// profile but no record: --buzz1 offers it, unticked, and writes its first one.
func TestAddAttestedAgent(t *testing.T) {
	owner := mustKey(t, strings.Repeat("1", 64))
	someone := mustKey(t, strings.Repeat("2", 64))
	fresh, listed, probe, forged, stranger :=
		mustKey(t, strings.Repeat("3", 64)), mustKey(t, strings.Repeat("4", 64)),
		mustKey(t, strings.Repeat("5", 64)), mustKey(t, strings.Repeat("6", 64)), mustKey(t, strings.Repeat("7", 64))
	attest := func(k nostr.Key) []string {
		tag, err := owner.AttestAgent(k.PubKey(), "")
		if err != nil {
			t.Fatal(err)
		}
		return tag
	}
	fake, _ := someone.AttestAgent(forged.PubKey(), "")
	fake[1] = owner.PubKey() // claims you, signed by someone else
	relay := fakerelay.Start(
		record(t, owner, 100, listed.PubKey(), `{"name":"Listed","parallelism":1,"respond_to":"owner-only"}`, []string{"runtime", records.PluginRuntime}),
		profile(t, fresh, 90, "Old Name", attest(fresh)),
		profile(t, fresh, 110, "Outgrey Writer", attest(fresh)),
		profile(t, listed, 100, "Listed", attest(listed)),
		profile(t, probe, 100, "ZZ-TEMPLATE-PROBE", attest(probe)),
		profile(t, forged, 100, "Forged", fake),
		profile(t, stranger, 100, "Someone's agent"),
	)
	defer relay.Close()
	r, err := nostr.Dial(relay.URL)
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	if err := r.Auth(owner); err != nil {
		t.Fatal(err)
	}
	all, err := fetchRecords(r, owner.PubKey())
	if err != nil {
		t.Fatal(err)
	}
	unlisted, err := attestedUnlisted(r, owner.PubKey(), all)
	if err != nil {
		t.Fatal(err)
	}
	if len(unlisted) != 1 || unlisted[0].Pubkey != fresh.PubKey() || unlisted[0].Name != "Outgrey Writer" || !unlisted[0].New {
		t.Fatalf("unlisted = %+v, want only the fresh agent under its newest name", unlisted)
	}
	candidates := append(remoteRecords(all), unlisted...)
	if ticked := preselected(candidates); ticked[fresh.PubKey()] || !ticked[listed.PubKey()] {
		t.Fatalf("preselected = %v: a new agent starts unticked", ticked)
	}
	if ticked := preselected(unlisted); ticked[fresh.PubKey()] {
		t.Fatal("a new agent starts unticked on a first run too")
	}

	if failed := relist(r, owner, unlisted, records.PluginRuntime, func() time.Time { return time.Unix(200, 0) }); len(failed) != 0 {
		t.Fatal(failed)
	}
	if missing, err := missingRuntime(r, owner.PubKey(), unlisted, records.PluginRuntime); err != nil || len(missing) != 0 {
		t.Fatalf("missingRuntime = %v, %v", missing, err)
	}
	for _, rec := range records.Latest(relay.Events(), owner.PubKey()) {
		if rec.Pubkey == fresh.PubKey() && (rec.Name != "Outgrey Writer" || rec.Event.CreatedAt != 200) {
			t.Fatalf("new record = %+v", rec)
		}
	}
}

// The second-Mac case: everything is listed with the plugin and the only
// hidden record is the old key of an agent listed under a new one.
func TestClassifySkipsReplacedKeys(t *testing.T) {
	plugin := []string{"runtime", records.PluginRuntime}
	rec := func(pk, name string, tags ...[]string) records.Record {
		ev := nostr.Event{Kind: records.Kind, Tags: append([][]string{{"d", pk}}, tags...)}
		r := records.Record{Pubkey: pk, Name: name, Event: ev}
		r.Runtime = ev.Tag("runtime")
		return r
	}
	all := []records.Record{
		rec(strings.Repeat("a", 64), "VPS Operator", plugin),
		rec(strings.Repeat("b", 64), "VPS Operator"), // the old key
		rec(strings.Repeat("c", 64), "Canary", plugin),
		rec(strings.Repeat("d", 64), "ClaudeMini", []string{"runtime", "buzz.claude-code/claude-code"}, []string{"client-id", "x"}),
	}
	newKey, _ := records.Unlisted(strings.Repeat("e", 64), "Canary") // attested, named like a listed one
	writer, _ := records.Unlisted(strings.Repeat("f", 64), "Writer")
	rows := classify(all, []records.Record{newKey, writer})
	got := map[string]standing{}
	for _, r := range rows {
		got[r.rec.Pubkey[:1]] = r.state
	}
	want := map[string]standing{"a": onPlugin, "b": replaced, "c": onPlugin, "d": kept, "e": replaced, "f": missing}
	for k, v := range want {
		if got[k] != v {
			t.Fatalf("%s… = %v, want %v (all: %v)", k, got[k], v, got)
		}
	}
	offer := offerable(rows)
	if len(offer) != 3 || allOn(offer, records.PluginRuntime) {
		t.Fatalf("offerable = %d, want a, c and the new Writer", len(offer))
	}
	if !allOn(offerable(classify(all, nil)), records.PluginRuntime) {
		t.Fatal("without new agents, everything offered is already on the plugin: nothing to choose")
	}
}
