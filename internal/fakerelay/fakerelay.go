// Package fakerelay is a small in-memory Nostr relay for tests. Like the Buzz
// relay it demands NIP-42 AUTH before anything else, checks every signature,
// keeps only the newest replaceable event per (kind, pubkey, d) and applies
// NIP-09 address deletions.
package fakerelay

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"

	"github.com/gorilla/websocket"
	"github.com/untoldecay/link-buzz-agent/internal/nostr"
)

// Relay is a running fake relay.
type Relay struct {
	URL      string
	server   *httptest.Server
	mu       sync.Mutex
	events   []nostr.Event
	Received []nostr.Event // every EVENT accepted, in order
	Authed   []string      // pubkeys that passed AUTH
	conns    map[*websocket.Conn]bool
}

// Start runs a fake relay holding the given events.
func Start(seed ...nostr.Event) *Relay {
	r := &Relay{events: seed, conns: map[*websocket.Conn]bool{}}
	r.server = httptest.NewServer(http.HandlerFunc(r.serve))
	r.URL = "ws" + strings.TrimPrefix(r.server.URL, "http")
	return r
}

// Close stops the relay.
func (r *Relay) Close() { r.server.Close() }

// Events returns what the relay currently stores.
func (r *Relay) Events() []nostr.Event {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]nostr.Event(nil), r.events...)
}

// Drop closes every open connection, as a relay or proxy does with one left
// idle too long.
func (r *Relay) Drop() {
	r.mu.Lock()
	defer r.mu.Unlock()
	for conn := range r.conns {
		_ = conn.Close()
	}
}

var upgrader = websocket.Upgrader{CheckOrigin: func(*http.Request) bool { return true }}

func (r *Relay) serve(w http.ResponseWriter, req *http.Request) {
	conn, err := upgrader.Upgrade(w, req, nil)
	if err != nil {
		return
	}
	r.mu.Lock()
	r.conns[conn] = true
	r.mu.Unlock()
	defer func() {
		r.mu.Lock()
		delete(r.conns, conn)
		r.mu.Unlock()
		conn.Close()
	}()
	challenge := fmt.Sprintf("challenge-%p", conn)
	_ = conn.WriteJSON([]any{"AUTH", challenge})
	authed := ""
	for {
		_, data, err := conn.ReadMessage()
		if err != nil {
			return
		}
		var msg []json.RawMessage
		if json.Unmarshal(data, &msg) != nil || len(msg) < 2 {
			continue
		}
		var label string
		_ = json.Unmarshal(msg[0], &label)
		switch label {
		case "AUTH":
			var ev nostr.Event
			_ = json.Unmarshal(msg[1], &ev)
			ok, reason := ev.Kind == 22242 && ev.Tag("relay") == r.URL && ev.Tag("challenge") == challenge, ""
			if err := nostr.Verify(ev); err != nil {
				ok, reason = false, "invalid: "+err.Error()
			} else if !ok {
				reason = "invalid: wrong relay or challenge"
			}
			if ok {
				authed = ev.PubKey
				r.mu.Lock()
				r.Authed = append(r.Authed, ev.PubKey)
				r.mu.Unlock()
			}
			_ = conn.WriteJSON([]any{"OK", ev.ID, ok, reason})
		case "REQ":
			var sub string
			_ = json.Unmarshal(msg[1], &sub)
			if authed == "" {
				_ = conn.WriteJSON([]any{"CLOSED", sub, "auth-required: sign in first"})
				continue
			}
			var filter struct {
				Kinds   []int    `json:"kinds"`
				Authors []string `json:"authors"`
			}
			if len(msg) >= 3 {
				_ = json.Unmarshal(msg[2], &filter)
			}
			for _, ev := range r.Events() {
				if (len(filter.Kinds) == 0 || containsInt(filter.Kinds, ev.Kind)) &&
					(len(filter.Authors) == 0 || containsStr(filter.Authors, ev.PubKey)) {
					_ = conn.WriteJSON([]any{"EVENT", sub, ev})
				}
			}
			_ = conn.WriteJSON([]any{"EOSE", sub})
		case "EVENT":
			var ev nostr.Event
			_ = json.Unmarshal(msg[1], &ev)
			if authed == "" {
				_ = conn.WriteJSON([]any{"OK", ev.ID, false, "auth-required: sign in first"})
				continue
			}
			if err := nostr.Verify(ev); err != nil {
				_ = conn.WriteJSON([]any{"OK", ev.ID, false, "invalid: " + err.Error()})
				continue
			}
			if ok, reason := r.store(ev); !ok {
				_ = conn.WriteJSON([]any{"OK", ev.ID, false, reason})
				continue
			}
			_ = conn.WriteJSON([]any{"OK", ev.ID, true, ""})
		}
	}
}

func (r *Relay) store(ev nostr.Event) (bool, string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.Received = append(r.Received, ev)
	if ev.Kind == 5 {
		for _, t := range ev.Tags {
			if len(t) >= 2 && t[0] == "a" {
				var kept []nostr.Event
				for _, old := range r.events {
					if fmt.Sprintf("%d:%s:%s", old.Kind, old.PubKey, old.Tag("d")) == t[1] && old.CreatedAt <= ev.CreatedAt {
						continue
					}
					kept = append(kept, old)
				}
				r.events = kept
			}
		}
		return true, ""
	}
	if ev.Kind >= 30000 && ev.Kind < 40000 {
		for i, old := range r.events {
			if old.Kind == ev.Kind && old.PubKey == ev.PubKey && old.Tag("d") == ev.Tag("d") {
				if old.CreatedAt >= ev.CreatedAt {
					return false, "duplicate: have a newer version"
				}
				r.events[i] = ev
				return true, ""
			}
		}
	}
	r.events = append(r.events, ev)
	return true, ""
}

func containsInt(list []int, v int) bool {
	for _, x := range list {
		if x == v {
			return true
		}
	}
	return false
}

func containsStr(list []string, v string) bool {
	for _, x := range list {
		if x == v {
			return true
		}
	}
	return false
}
