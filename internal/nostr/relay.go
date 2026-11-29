package nostr

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"strings"
	"time"

	"github.com/gorilla/websocket"
)

// Relay is one websocket to a relay, used one request at a time. Once signed
// in, it opens a new one and signs in again when the old one was closed, as
// relays and proxies do with a connection left idle while someone answers a
// prompt.
type Relay struct {
	URL     string
	conn    *websocket.Conn
	Timeout time.Duration
	key     *Key
}

// RefusedError is the relay's own answer, as opposed to a lost connection.
type RefusedError struct{ What, Reason string }

func (e *RefusedError) Error() string {
	return fmt.Sprintf("the relay refused %s: %s", e.What, e.Reason)
}

// RelayURL normalizes what a person types (https://host, host, wss://host/)
// into the wss:// URL the relay checks in NIP-42 AUTH.
func RelayURL(text string) (string, error) {
	text = strings.TrimSpace(text)
	if text == "" {
		return "", errors.New("empty relay URL")
	}
	if !strings.Contains(text, "://") {
		text = "wss://" + text
	}
	u, err := url.Parse(text)
	if err != nil || u.Host == "" {
		return "", fmt.Errorf("not a relay URL: %q", text)
	}
	switch u.Scheme {
	case "https", "wss":
		u.Scheme = "wss"
	case "http", "ws":
		u.Scheme = "ws"
	default:
		return "", fmt.Errorf("not a relay URL: %q", text)
	}
	return u.Scheme + "://" + u.Host + strings.TrimRight(u.Path, "/"), nil
}

// Dial opens the websocket.
func Dial(relayURL string) (*Relay, error) {
	conn, err := dial(relayURL)
	if err != nil {
		return nil, err
	}
	return &Relay{URL: relayURL, conn: conn, Timeout: 20 * time.Second}, nil
}

func dial(relayURL string) (*websocket.Conn, error) {
	d := websocket.Dialer{HandshakeTimeout: 15 * time.Second}
	conn, _, err := d.Dial(relayURL, nil)
	if err != nil {
		return nil, fmt.Errorf("could not connect to %s: %w", relayURL, err)
	}
	return conn, nil
}

// reconnect replaces the websocket and signs in again with the same key.
func (r *Relay) reconnect() error {
	conn, err := dial(r.URL)
	if err != nil {
		return err
	}
	_ = r.conn.Close()
	r.conn = conn
	return r.auth(*r.key)
}

// retry runs do, and once more on a new connection if the old one failed.
// Sending the same signed event twice is harmless.
func (r *Relay) retry(do func() error) error {
	err := do()
	var refused *RefusedError
	if err == nil || r.key == nil || errors.As(err, &refused) {
		return err
	}
	if rerr := r.reconnect(); rerr != nil {
		return fmt.Errorf("%w (reconnecting: %v)", err, rerr)
	}
	return do()
}

// Close closes the websocket.
func (r *Relay) Close() error { return r.conn.Close() }

func (r *Relay) send(msg ...any) error {
	return r.conn.WriteJSON(msg)
}

// read returns the next relay message as its raw JSON elements.
func (r *Relay) read(deadline time.Time) ([]json.RawMessage, string, error) {
	if err := r.conn.SetReadDeadline(deadline); err != nil {
		return nil, "", err
	}
	_, data, err := r.conn.ReadMessage()
	if err != nil {
		return nil, "", err
	}
	var msg []json.RawMessage
	if err := json.Unmarshal(data, &msg); err != nil || len(msg) == 0 {
		return nil, "", nil // not a Nostr message; skip it
	}
	var label string
	_ = json.Unmarshal(msg[0], &label)
	return msg, label, nil
}

func str(raw json.RawMessage) string {
	var s string
	_ = json.Unmarshal(raw, &s)
	return s
}

// Auth answers the relay's NIP-42 challenge as key.
func (r *Relay) Auth(key Key) error {
	if err := r.auth(key); err != nil {
		return err
	}
	r.key = &key
	return nil
}

func (r *Relay) auth(key Key) error {
	deadline := time.Now().Add(r.Timeout)
	var challenge string
	for challenge == "" {
		msg, label, err := r.read(deadline)
		if err != nil {
			return fmt.Errorf("the relay sent no AUTH challenge: %w", err)
		}
		if label == "AUTH" && len(msg) >= 2 {
			challenge = str(msg[1])
		}
	}
	ev := Event{
		CreatedAt: time.Now().Unix(),
		Kind:      22242,
		Tags:      [][]string{{"relay", r.URL}, {"challenge", challenge}},
	}
	if err := key.Sign(&ev); err != nil {
		return err
	}
	if err := r.send("AUTH", ev); err != nil {
		return err
	}
	return r.waitOK(ev.ID, "AUTH", deadline)
}

func (r *Relay) waitOK(id, what string, deadline time.Time) error {
	for {
		msg, label, err := r.read(deadline)
		if err != nil {
			return fmt.Errorf("no answer to %s: %w", what, err)
		}
		if label == "OK" && len(msg) >= 3 && str(msg[1]) == id {
			var ok bool
			_ = json.Unmarshal(msg[2], &ok)
			if !ok {
				reason := ""
				if len(msg) >= 4 {
					reason = str(msg[3])
				}
				return &RefusedError{What: what, Reason: reason}
			}
			return nil
		}
	}
}

// Query sends one REQ and returns its stored events (up to EOSE).
func (r *Relay) Query(filter map[string]any) ([]Event, error) {
	var out []Event
	err := r.retry(func() (err error) {
		out, err = r.query(filter)
		return err
	})
	return out, err
}

func (r *Relay) query(filter map[string]any) ([]Event, error) {
	sub := fmt.Sprintf("lba-%d", time.Now().UnixNano())
	if err := r.send("REQ", sub, filter); err != nil {
		return nil, err
	}
	deadline := time.Now().Add(r.Timeout)
	var out []Event
	for {
		msg, label, err := r.read(deadline)
		if err != nil {
			return nil, fmt.Errorf("the relay did not finish the query: %w", err)
		}
		if len(msg) < 2 || str(msg[1]) != sub {
			continue
		}
		switch label {
		case "EVENT":
			if len(msg) < 3 {
				continue
			}
			var ev Event
			if err := json.Unmarshal(msg[2], &ev); err == nil {
				out = append(out, ev)
			}
		case "EOSE":
			_ = r.send("CLOSE", sub)
			return out, nil
		case "CLOSED":
			reason := ""
			if len(msg) >= 3 {
				reason = str(msg[2])
			}
			return nil, &RefusedError{What: "the query", Reason: reason}
		}
	}
}

// Publish sends a signed event and waits for the relay to accept it.
func (r *Relay) Publish(ev Event) error {
	tries := 0
	err := r.retry(func() error {
		tries++
		if err := r.send("EVENT", ev); err != nil {
			return err
		}
		return r.waitOK(ev.ID, fmt.Sprintf("event %s…", ev.ID[:12]), time.Now().Add(r.Timeout))
	})
	// A retry of an event the lost connection did deliver is a duplicate.
	var refused *RefusedError
	if tries > 1 && errors.As(err, &refused) && strings.HasPrefix(refused.Reason, "duplicate:") {
		return nil
	}
	return err
}
