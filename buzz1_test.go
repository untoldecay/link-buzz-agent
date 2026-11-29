package main

import (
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
	if missing, err := missingRuntime(r, owner.PubKey(), picks); err != nil || len(missing) != 0 {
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
