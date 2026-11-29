// Package nostr holds the few Nostr primitives this tool needs: nsec
// decoding, NIP-01 event ids and BIP-340 signatures. Kept small and local so
// the code that signs with the owner's key is short enough to read.
package nostr

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"strconv"
	"strings"

	"github.com/btcsuite/btcd/btcec/v2"
	"github.com/btcsuite/btcd/btcec/v2/schnorr"
)

// Event is a signed Nostr event.
type Event struct {
	ID        string     `json:"id"`
	PubKey    string     `json:"pubkey"`
	CreatedAt int64      `json:"created_at"`
	Kind      int        `json:"kind"`
	Tags      [][]string `json:"tags"`
	Content   string     `json:"content"`
	Sig       string     `json:"sig"`
}

// Tag returns the first value of the first tag with this name, or "".
func (e Event) Tag(name string) string {
	for _, t := range e.Tags {
		if len(t) >= 2 && t[0] == name {
			return t[1]
		}
	}
	return ""
}

// Key is a secret key. Its String never prints the secret.
type Key struct{ priv *btcec.PrivateKey }

func (Key) String() string { return "Key(redacted)" }

// ParseSecret accepts an nsec1… string or 64 hex characters.
func ParseSecret(text string) (Key, error) {
	text = strings.TrimSpace(text)
	var raw []byte
	switch {
	case strings.HasPrefix(strings.ToLower(text), "nsec1"):
		hrp, data, err := decodeBech32(text)
		if err != nil || hrp != "nsec" || len(data) != 32 {
			return Key{}, errors.New("not a valid nsec key")
		}
		raw = data
	case len(text) == 64:
		b, err := hex.DecodeString(text)
		if err != nil {
			return Key{}, errors.New("not a valid hex key")
		}
		raw = b
	default:
		return Key{}, errors.New("expected an nsec1… key")
	}
	priv, _ := btcec.PrivKeyFromBytes(raw)
	if priv.Key.IsZero() {
		return Key{}, errors.New("not a valid key")
	}
	return Key{priv: priv}, nil
}

// PubKey is the x-only public key, 64 lowercase hex characters.
func (k Key) PubKey() string {
	return hex.EncodeToString(schnorr.SerializePubKey(k.priv.PubKey()))
}

// Sign fills in the event's pubkey, id and signature.
func (k Key) Sign(e *Event) error {
	if e.Tags == nil {
		e.Tags = [][]string{}
	}
	e.PubKey = k.PubKey()
	id := ID(*e)
	sig, err := schnorr.Sign(k.priv, id[:])
	if err != nil {
		return err
	}
	e.ID = hex.EncodeToString(id[:])
	e.Sig = hex.EncodeToString(sig.Serialize())
	return nil
}

// ID is the NIP-01 event id: sha256 of Serialize(e).
func ID(e Event) [32]byte {
	return sha256.Sum256([]byte(Serialize(e)))
}

// Serialize is the NIP-01 id preimage [0,pubkey,created_at,kind,tags,content].
func Serialize(e Event) string {
	var b strings.Builder
	b.WriteString(`[0,`)
	writeString(&b, e.PubKey)
	b.WriteString(`,` + strconv.FormatInt(e.CreatedAt, 10) + `,` + strconv.Itoa(e.Kind) + `,[`)
	for i, t := range e.Tags {
		if i > 0 {
			b.WriteByte(',')
		}
		b.WriteByte('[')
		for j, v := range t {
			if j > 0 {
				b.WriteByte(',')
			}
			writeString(&b, v)
		}
		b.WriteByte(']')
	}
	b.WriteString(`],`)
	writeString(&b, e.Content)
	b.WriteByte(']')
	return b.String()
}

// Verify checks the event's id and signature.
func Verify(e Event) error {
	id := ID(e)
	if hex.EncodeToString(id[:]) != e.ID {
		return errors.New("event id does not match its content")
	}
	pk, err := hex.DecodeString(e.PubKey)
	if err != nil {
		return err
	}
	pub, err := schnorr.ParsePubKey(pk)
	if err != nil {
		return err
	}
	sb, err := hex.DecodeString(e.Sig)
	if err != nil {
		return err
	}
	sig, err := schnorr.ParseSignature(sb)
	if err != nil {
		return err
	}
	if !sig.Verify(id[:], pub) {
		return errors.New("bad signature")
	}
	return nil
}

// writeString writes a JSON string escaped exactly as NIP-01 specifies:
// only \n \" \\ \r \t \b \f get short escapes, other control characters get
// \u00XX, and everything else (including '<', '&', U+2028) is written as is.
// encoding/json escapes more than that, which would change the id.
func writeString(b *strings.Builder, s string) {
	b.WriteByte('"')
	for _, r := range s {
		switch r {
		case '\n':
			b.WriteString(`\n`)
		case '"':
			b.WriteString(`\"`)
		case '\\':
			b.WriteString(`\\`)
		case '\r':
			b.WriteString(`\r`)
		case '\t':
			b.WriteString(`\t`)
		case '\b':
			b.WriteString(`\b`)
		case '\f':
			b.WriteString(`\f`)
		default:
			if r < 0x20 {
				fmt.Fprintf(b, `\u%04x`, r)
			} else {
				b.WriteRune(r)
			}
		}
	}
	b.WriteByte('"')
}

// NPub encodes a hex public key as npub1….
func NPub(hexKey string) string {
	raw, err := hex.DecodeString(hexKey)
	if err != nil || len(raw) != 32 {
		return ""
	}
	return encodeBech32("npub", raw)
}

const charset = "qpzry9x8gf2tvdw0s3jn54khce6mua7l"

func polymod(values []byte) uint32 {
	gen := [5]uint32{0x3b6a57b2, 0x26508e6d, 0x1ea119fa, 0x3d4233dd, 0x2a1462b3}
	chk := uint32(1)
	for _, v := range values {
		top := chk >> 25
		chk = (chk&0x1ffffff)<<5 ^ uint32(v)
		for i := 0; i < 5; i++ {
			if (top>>uint(i))&1 == 1 {
				chk ^= gen[i]
			}
		}
	}
	return chk
}

func hrpExpand(hrp string) []byte {
	out := make([]byte, 0, len(hrp)*2+1)
	for i := 0; i < len(hrp); i++ {
		out = append(out, hrp[i]>>5)
	}
	out = append(out, 0)
	for i := 0; i < len(hrp); i++ {
		out = append(out, hrp[i]&31)
	}
	return out
}

// decodeBech32 decodes a bech32 (BIP-173) string into its hrp and 8-bit data.
func decodeBech32(s string) (string, []byte, error) {
	if strings.ToLower(s) != s && strings.ToUpper(s) != s {
		return "", nil, errors.New("mixed case")
	}
	s = strings.ToLower(s)
	pos := strings.LastIndexByte(s, '1')
	if pos < 1 || pos+7 > len(s) {
		return "", nil, errors.New("bad separator")
	}
	hrp := s[:pos]
	var data []byte
	for i := pos + 1; i < len(s); i++ {
		d := strings.IndexByte(charset, s[i])
		if d < 0 {
			return "", nil, errors.New("bad character")
		}
		data = append(data, byte(d))
	}
	if polymod(append(hrpExpand(hrp), data...)) != 1 {
		return "", nil, errors.New("bad checksum")
	}
	out, err := convertBits(data[:len(data)-6], 5, 8, false)
	return hrp, out, err
}

func encodeBech32(hrp string, data []byte) string {
	five, _ := convertBits(data, 8, 5, true)
	values := append(hrpExpand(hrp), five...)
	mod := polymod(append(values, 0, 0, 0, 0, 0, 0)) ^ 1
	var b strings.Builder
	b.WriteString(hrp + "1")
	for _, v := range five {
		b.WriteByte(charset[v])
	}
	for i := 0; i < 6; i++ {
		b.WriteByte(charset[(mod>>uint(5*(5-i)))&31])
	}
	return b.String()
}

func convertBits(data []byte, from, to uint, pad bool) ([]byte, error) {
	acc, bits := uint32(0), uint(0)
	maxv := uint32(1)<<to - 1
	var out []byte
	for _, v := range data {
		if uint32(v)>>from != 0 {
			return nil, errors.New("bad data")
		}
		acc = acc<<from | uint32(v)
		bits += from
		for bits >= to {
			bits -= to
			out = append(out, byte(acc>>bits&maxv))
		}
	}
	if pad {
		if bits > 0 {
			out = append(out, byte(acc<<(to-bits)&maxv))
		}
	} else if bits >= from || acc<<(to-bits)&maxv != 0 {
		return nil, errors.New("bad padding")
	}
	return out, nil
}

// NIP-OA: an owner attests an agent by signing, with BIP-340,
// sha256("nostr:agent-auth:" + agent pubkey + ":" + conditions). The agent
// carries the result as the tag ["auth", owner pubkey, conditions, signature].
func ownerAuthHash(agent, conditions string) [32]byte {
	return sha256.Sum256([]byte("nostr:agent-auth:" + agent + ":" + conditions))
}

// AttestAgent is the owner's NIP-OA tag for agent. This tool never asks
// for one; its tests use it to build attested profiles.
func (k Key) AttestAgent(agent, conditions string) ([]string, error) {
	h := ownerAuthHash(agent, conditions)
	sig, err := schnorr.Sign(k.priv, h[:])
	if err != nil {
		return nil, err
	}
	return []string{"auth", k.PubKey(), conditions, hex.EncodeToString(sig.Serialize())}, nil
}

// OwnerAuth reports whether tag is owner's valid NIP-OA attestation of agent.
func OwnerAuth(agent, owner string, tag []string) bool {
	if len(tag) != 4 || tag[0] != "auth" || tag[1] != owner {
		return false
	}
	pk, err := hex.DecodeString(owner)
	if err != nil {
		return false
	}
	pub, err := schnorr.ParsePubKey(pk)
	if err != nil {
		return false
	}
	sb, err := hex.DecodeString(tag[3])
	if err != nil {
		return false
	}
	sig, err := schnorr.ParseSignature(sb)
	if err != nil {
		return false
	}
	h := ownerAuthHash(agent, tag[2])
	return sig.Verify(h[:], pub)
}
