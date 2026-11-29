package records

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/untoldecay/link-buzz-agent/internal/nostr"
)

var (
	agentA = strings.Repeat("a", 64)
	agentB = strings.Repeat("b", 64)
)

func ownerKey(t *testing.T) nostr.Key {
	t.Helper()
	k, err := nostr.ParseSecret(strings.Repeat("1", 64))
	if err != nil {
		t.Fatal(err)
	}
	return k
}

func signed(t *testing.T, k nostr.Key, ev nostr.Event) nostr.Event {
	t.Helper()
	if ev.Kind == 0 {
		ev.Kind = Kind
	}
	if err := k.Sign(&ev); err != nil {
		t.Fatal(err)
	}
	return ev
}

func TestLatestKeepsNewestValidRecordPerAgent(t *testing.T) {
	owner := ownerKey(t)
	other, _ := nostr.ParseSecret(strings.Repeat("2", 64))
	events := []nostr.Event{
		signed(t, owner, nostr.Event{CreatedAt: 10, Tags: [][]string{{"d", agentA}}, Content: `{"name":"A old"}`}),
		signed(t, owner, nostr.Event{CreatedAt: 20, Tags: [][]string{{"d", agentA}, {"runtime", "buzz.goose/goose"}}, Content: `{"name":"A"}`}),
		signed(t, owner, nostr.Event{CreatedAt: 5, Tags: [][]string{{"d", agentB}}, Content: `{"name":"B"}`}),
		signed(t, other, nostr.Event{CreatedAt: 99, Tags: [][]string{{"d", agentB}}, Content: `{"name":"not yours"}`}),
		signed(t, owner, nostr.Event{CreatedAt: 99, Tags: [][]string{{"d", "NOT-HEX"}}, Content: `{"name":"bad d"}`}),
		signed(t, owner, nostr.Event{Kind: 30175, CreatedAt: 99, Tags: [][]string{{"d", agentB}}, Content: `{"name":"other kind"}`}),
	}
	got := Latest(events, owner.PubKey())
	if len(got) != 2 {
		t.Fatalf("got %d records: %+v", len(got), got)
	}
	if got[0].Name != "A" || got[0].Runtime != "buzz.goose/goose" || got[0].Pubkey != agentA {
		t.Fatalf("A: %+v", got[0])
	}
	if got[1].Name != "B" || got[1].Runtime != "" {
		t.Fatalf("B: %+v", got[1])
	}
}

func TestWithRuntimeKeepsContentAndOtherTags(t *testing.T) {
	owner := ownerKey(t)
	content := `{"name":"Research Agent","persona_id":"x","parallelism":10,"respond_to":"owner-only"}`
	prior := signed(t, owner, nostr.Event{CreatedAt: 1000, Tags: [][]string{
		{"d", agentA}, {"client-id", "old-client"}, {"runtime", "stale/stale"}, {"x-extra", "1", "2"},
	}, Content: content})

	ev, err := WithRuntime(prior, "buzz.claude-code/claude-code", 2000)
	if err != nil {
		t.Fatal(err)
	}
	if ev.Content != content {
		t.Fatalf("content changed:\n%s", ev.Content)
	}
	want := [][]string{{"d", agentA}, {"runtime", "buzz.claude-code/claude-code"}, {"x-extra", "1", "2"}}
	if !equalTags(ev.Tags, want) {
		t.Fatalf("tags = %v, want %v", ev.Tags, want)
	}
	if ev.Kind != Kind || ev.CreatedAt != 2000 || ev.ID != "" || ev.Sig != "" {
		t.Fatalf("unexpected event: %+v", ev)
	}
	prior.Tags[3][1] = "mutated"
	if ev.Tags[2][1] != "1" {
		t.Fatal("WithRuntime shares tag slices with the prior event")
	}
}

func TestWithRuntimeIsNewerThanPrior(t *testing.T) {
	prior := nostr.Event{Kind: Kind, CreatedAt: 5000, Tags: [][]string{{"d", agentA}}, Content: `{"name":"A","parallelism":1,"respond_to":"owner-only"}`}
	ev, err := WithRuntime(prior, "buzz.goose/goose", 4000) // clock behind the record
	if err != nil {
		t.Fatal(err)
	}
	if ev.CreatedAt != 5001 {
		t.Fatalf("created_at = %d, want 5001", ev.CreatedAt)
	}
}

func TestWithRuntimeDefaultsMissingFields(t *testing.T) {
	prior := nostr.Event{Kind: Kind, CreatedAt: 1, Tags: [][]string{{"d", agentA}}, Content: `{"name":"A <&>","big":12345678901234567890}`}
	ev, err := WithRuntime(prior, "buzz.goose/goose", 10)
	if err != nil {
		t.Fatal(err)
	}
	var c map[string]any
	dec := json.NewDecoder(strings.NewReader(ev.Content))
	dec.UseNumber()
	if err := dec.Decode(&c); err != nil {
		t.Fatal(err)
	}
	if c["name"] != "A <&>" || c["respond_to"] != "owner-only" || c["parallelism"].(json.Number) != "1" {
		t.Fatalf("content = %s", ev.Content)
	}
	if c["big"].(json.Number) != "12345678901234567890" {
		t.Fatalf("big number drifted: %s", ev.Content)
	}
	if strings.Contains(ev.Content, "\\u003c") || !strings.Contains(ev.Content, "<&>") {
		t.Fatalf("HTML-escaped content: %s", ev.Content)
	}
}

func TestWithRuntimeRefuses(t *testing.T) {
	good := nostr.Event{Kind: Kind, Tags: [][]string{{"d", agentA}}, Content: `{"name":"A"}`}
	for _, rt := range []string{"", "claude-code", "Buzz.Goose/goose", "a/b/c", "/x", "a/"} {
		if _, err := WithRuntime(good, rt, 1); err == nil {
			t.Errorf("runtime %q accepted", rt)
		}
	}
	for _, content := range []string{"", "[]", "null", `"str"`, `{"name":""}`, `{"other":1}`} {
		bad := good
		bad.Content = content
		if _, err := WithRuntime(bad, "buzz.goose/goose", 1); err == nil {
			t.Errorf("content %q accepted", content)
		}
	}
}

func TestKnownRuntimesAreValid(t *testing.T) {
	for _, rt := range Runtimes {
		if !ValidRuntime(rt.ID) {
			t.Errorf("%s is not valid", rt.ID)
		}
	}
}

func TestRestoreAndForget(t *testing.T) {
	prior := nostr.Event{Kind: Kind, CreatedAt: 100, Tags: [][]string{{"d", agentA}}, Content: `{"name":"A"}`}
	current := nostr.Event{Kind: Kind, CreatedAt: 300, Tags: [][]string{{"d", agentA}, {"runtime", "buzz.goose/goose"}}}
	ev := Restore(prior, &current, 200) // clock behind the newer record
	if ev.CreatedAt != 301 || ev.Content != prior.Content || !equalTags(ev.Tags, prior.Tags) {
		t.Fatalf("Restore = %+v", ev)
	}
	if ev := Restore(prior, nil, 500); ev.CreatedAt != 500 {
		t.Fatalf("Restore without current: %d", ev.CreatedAt)
	}
	f := Forget("owner", agentA, 7)
	if f.Kind != 5 || !equalTags(f.Tags, [][]string{{"a", "30177:owner:" + agentA}}) || f.CreatedAt != 7 {
		t.Fatalf("Forget = %+v", f)
	}
}

func TestBackupRoundTripAndTamper(t *testing.T) {
	owner := ownerKey(t)
	dir := t.TempDir()
	rec := signed(t, owner, nostr.Event{CreatedAt: 1, Tags: [][]string{{"d", agentA}}, Content: `{"name":"A"}`})
	path, err := SaveBackup(dir, Backup{Relay: "wss://r", Owner: owner.PubKey(), Records: []nostr.Event{rec}}, time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC))
	if err != nil {
		t.Fatal(err)
	}
	if info, _ := os.Stat(path); info.Mode().Perm() != 0o600 {
		t.Fatalf("backup mode %v", info.Mode().Perm())
	}
	if got := Backups(dir); len(got) != 1 || got[0] != path {
		t.Fatalf("Backups = %v", got)
	}
	b, err := LoadBackup(path)
	if err != nil || len(b.Records) != 1 || b.Records[0].ID != rec.ID || b.Relay != "wss://r" {
		t.Fatalf("LoadBackup = %+v, %v", b, err)
	}

	data, _ := os.ReadFile(path)
	tampered := filepath.Join(dir, "records-tampered.json")
	_ = os.WriteFile(tampered, []byte(strings.Replace(string(data), `\"name\":\"A\"`, `\"name\":\"Z\"`, 1)), 0o600)
	if _, err := LoadBackup(tampered); err == nil {
		t.Fatal("tampered backup accepted")
	}
}

func equalTags(a, b [][]string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if strings.Join(a[i], "\x00") != strings.Join(b[i], "\x00") || len(a[i]) != len(b[i]) {
			return false
		}
	}
	return true
}

func TestLocal(t *testing.T) {
	mine := Record{Event: nostr.Event{Tags: [][]string{{"d", "x"}, {"runtime", "buzz.pi/pi"}, {"client-id", "c"}}}}
	remote := Record{Event: nostr.Event{Tags: [][]string{{"d", "x"}, {"runtime", "buzz.pi/pi"}}}}
	if !mine.Local() || remote.Local() {
		t.Fatal("Local must follow the client-id tag Buzz 1.0 writes")
	}
}

func TestUnlistedBuildsAFirstRecord(t *testing.T) {
	rec, err := Unlisted(strings.Repeat("a", 64), `New "Agent"`)
	if err != nil {
		t.Fatal(err)
	}
	ev, err := WithRuntime(rec.Event, PluginRuntime, 500)
	if err != nil {
		t.Fatal(err)
	}
	var c map[string]any
	if err := json.Unmarshal([]byte(ev.Content), &c); err != nil {
		t.Fatal(err)
	}
	if c["name"] != `New "Agent"` || c["respond_to"] != "owner-only" || c["parallelism"] != float64(1) {
		t.Fatalf("content = %s", ev.Content)
	}
	if ev.Tag("d") != rec.Pubkey || ev.Tag("runtime") != PluginRuntime || ev.CreatedAt != 500 || len(ev.Tags) != 2 {
		t.Fatalf("event = %+v", ev)
	}
}
