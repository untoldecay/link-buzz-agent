package nostr_test

import (
	"strings"
	"testing"

	"github.com/untoldecay/link-buzz-agent/internal/fakerelay"
	"github.com/untoldecay/link-buzz-agent/internal/nostr"
)

func key(t *testing.T, hexKey string) nostr.Key {
	t.Helper()
	k, err := nostr.ParseSecret(hexKey)
	if err != nil {
		t.Fatal(err)
	}
	return k
}

func TestAuthQueryPublish(t *testing.T) {
	owner := key(t, strings.Repeat("1", 64))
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
	if len(relay.Authed) != 1 || relay.Authed[0] != owner.PubKey() {
		t.Fatalf("relay saw AUTH from %v", relay.Authed)
	}

	ev := nostr.Event{CreatedAt: 100, Kind: 30177, Tags: [][]string{{"d", strings.Repeat("a", 64)}}, Content: `{"name":"A"}`}
	if err := owner.Sign(&ev); err != nil {
		t.Fatal(err)
	}
	if err := r.Publish(ev); err != nil {
		t.Fatal(err)
	}
	older := nostr.Event{CreatedAt: 50, Kind: 30177, Tags: [][]string{{"d", strings.Repeat("a", 64)}}, Content: `{"name":"old"}`}
	_ = owner.Sign(&older)
	if err := r.Publish(older); err == nil || !strings.Contains(err.Error(), "newer") {
		t.Fatalf("an older replaceable event should be refused, got %v", err)
	}

	got, err := r.Query(map[string]any{"kinds": []int{30177}, "authors": []string{owner.PubKey()}})
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || got[0].ID != ev.ID {
		t.Fatalf("query returned %+v", got)
	}
}

func TestQueryWithoutAuthIsRefused(t *testing.T) {
	relay := fakerelay.Start()
	defer relay.Close()
	r, err := nostr.Dial(relay.URL)
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	if _, err := r.Query(map[string]any{"kinds": []int{1}}); err == nil || !strings.Contains(err.Error(), "auth-required") {
		t.Fatalf("want auth-required, got %v", err)
	}
}

func TestAuthWithWrongRelayURLIsRefused(t *testing.T) {
	relay := fakerelay.Start()
	defer relay.Close()
	r, err := nostr.Dial(relay.URL)
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	r.URL = "wss://somewhere.else" // what the AUTH event claims
	if err := r.Auth(key(t, strings.Repeat("2", 64))); err == nil {
		t.Fatal("AUTH for another relay should be refused")
	}
}
