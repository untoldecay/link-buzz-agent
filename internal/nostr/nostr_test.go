package nostr

import (
	"fmt"
	"strings"
	"testing"
)

// NIP-19's published example key.
const (
	exampleNsec = "nsec1vl029mgpspedva04g90vltkh6fvh240zqtv9k0t9af8935ke9laqsnlfe5"
	exampleHex  = "67dea2ed018072d675f5415ecfaed7d2597555e202d85b3d65ea4e58d2d92ffa"
	exampleNpub = "npub10elfcs4fr0l0r8af98jlmgdh9c8tcxjvz9qkw038js35mp4dma8qzvjptg"
	npubHex     = "7e7e9c42a91bfef19fa929e5fda1b72e0ebc1a4c1141673e2794234d86addf4e"
)

func TestParseSecretNsecMatchesHex(t *testing.T) {
	a, err := ParseSecret(exampleNsec)
	if err != nil {
		t.Fatal(err)
	}
	b, err := ParseSecret(exampleHex)
	if err != nil {
		t.Fatal(err)
	}
	if a.PubKey() != b.PubKey() || len(a.PubKey()) != 64 {
		t.Fatalf("nsec and hex give different keys: %s vs %s", a.PubKey(), b.PubKey())
	}
	if _, err := ParseSecret("  " + exampleNsec + "\n"); err != nil {
		t.Fatalf("surrounding whitespace (as the Keychain prints it) should be fine: %v", err)
	}
}

func TestParseSecretRejects(t *testing.T) {
	for _, bad := range []string{
		"",
		exampleNpub,                            // a public key is not a secret
		exampleNsec[:len(exampleNsec)-1] + "q", // checksum broken
		strings.Repeat("0", 64),                // zero key
		"nsec1",
		"not a key",
	} {
		if _, err := ParseSecret(bad); err == nil {
			t.Errorf("ParseSecret(%q) accepted", bad)
		}
	}
}

func TestNPub(t *testing.T) {
	if got := NPub(npubHex); got != exampleNpub {
		t.Fatalf("NPub = %s, want %s", got, exampleNpub)
	}
	if NPub("zz") != "" {
		t.Fatal("bad hex should give empty npub")
	}
}

func TestKeyNeverPrints(t *testing.T) {
	k, _ := ParseSecret(exampleHex)
	for _, s := range []string{fmt.Sprint(k), fmt.Sprintf("%v", k), fmt.Sprintf("%+v", k), k.String()} {
		if strings.Contains(s, exampleHex[:16]) || s != "Key(redacted)" {
			t.Fatalf("key printed as %q", s)
		}
	}
}

func TestSignVerify(t *testing.T) {
	k, _ := ParseSecret(exampleHex)
	ev := Event{CreatedAt: 1700000000, Kind: 30177, Tags: [][]string{{"d", npubHex}, {"runtime", "buzz.goose/goose"}}, Content: `{"name":"A <b> &  "}`}
	if err := k.Sign(&ev); err != nil {
		t.Fatal(err)
	}
	if ev.PubKey != k.PubKey() || len(ev.ID) != 64 || len(ev.Sig) != 128 {
		t.Fatalf("incomplete event: %+v", ev)
	}
	if err := Verify(ev); err != nil {
		t.Fatal(err)
	}
	tampered := ev
	tampered.Content = `{"name":"B"}`
	if Verify(tampered) == nil {
		t.Fatal("tampered content verified")
	}
	resigned := ev
	resigned.ID = tampered.ID
	resigned.Sig = strings.Repeat("0", 128)
	if Verify(resigned) == nil {
		t.Fatal("bad signature verified")
	}
}

func TestSerializeEscapesLikeNIP01(t *testing.T) {
	ev := Event{
		PubKey:    "ab",
		CreatedAt: 5,
		Kind:      1,
		Tags:      [][]string{{"t", "a\"b"}, {}},
		Content:   "line\nquote\" back\\ tab\t cr\r bs\b ff\f nul\x00 <html> &   é",
	}
	want := `[0,"ab",5,1,[["t","a\"b"],[]],"line\nquote\" back\\ tab\t cr\r bs\b ff\f nul\u0000 <html> & ` + " " + ` é"]`
	if got := Serialize(ev); got != want {
		t.Fatalf("Serialize:\n got %s\nwant %s", got, want)
	}
	if got := Serialize(Event{Kind: 1}); got != `[0,"",0,1,[],""]` {
		t.Fatalf("empty event: %s", got)
	}
}

func TestRelayURL(t *testing.T) {
	for in, want := range map[string]string{
		"buzz.example.com":           "wss://buzz.example.com",
		"https://buzz.example.com/":  "wss://buzz.example.com",
		"wss://buzz.example.com":     "wss://buzz.example.com",
		" wss://buzz.example.com/x/": "wss://buzz.example.com/x",
		"http://localhost:8080":      "ws://localhost:8080",
	} {
		got, err := RelayURL(in)
		if err != nil || got != want {
			t.Errorf("RelayURL(%q) = %q, %v; want %q", in, got, err, want)
		}
	}
	for _, bad := range []string{"", "ftp://x", "wss://"} {
		if _, err := RelayURL(bad); err == nil {
			t.Errorf("RelayURL(%q) accepted", bad)
		}
	}
}

func TestOwnerAuth(t *testing.T) {
	owner, _ := ParseSecret(strings.Repeat("1", 64))
	other, _ := ParseSecret(strings.Repeat("2", 64))
	agent := strings.Repeat("a", 64)
	tag, err := owner.AttestAgent(agent, "")
	if err != nil {
		t.Fatal(err)
	}
	if !OwnerAuth(agent, owner.PubKey(), tag) {
		t.Fatal("a valid attestation was refused")
	}
	if OwnerAuth(strings.Repeat("b", 64), owner.PubKey(), tag) {
		t.Fatal("an attestation of another agent was accepted")
	}
	if OwnerAuth(agent, other.PubKey(), tag) {
		t.Fatal("an attestation was accepted for another owner")
	}
	forged, _ := other.AttestAgent(agent, "")
	forged[1] = owner.PubKey()
	if OwnerAuth(agent, owner.PubKey(), forged) {
		t.Fatal("a tag signed by someone else was accepted")
	}
	changed := append([]string(nil), tag...)
	changed[2] = "kind=1"
	if OwnerAuth(agent, owner.PubKey(), changed) {
		t.Fatal("changed conditions were accepted")
	}
}
