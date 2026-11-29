// Package records reads and rewrites the owner's kind 30177 agent records,
// the relay-side list Buzz 1.0 builds its Agents page from.
//
// Buzz 1.0 (block/buzz-app) lists an agent that has no key on this device
// only when the owner's record for it carries a `runtime` tag
// (src/features/agents/service.ts listedAgents/listingsOf). Records written by
// Buzz 0.X have no such tag, so 1.0 hides those agents. Adding the tag, with
// the record's content left as it was, is all this package does.
package records

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"time"

	"github.com/untoldecay/link-buzz-agent/internal/nostr"
)

// Kind is the replaceable agent-record kind; `d` is the agent's pubkey.
const Kind = 30177

// Runtime is one agent type Buzz 1.0 knows, as `pluginId/typeId`.
type Runtime struct{ ID, Label string }

// PluginRuntime is the hosted type of the Remote agents plugin (buzz-plugin/).
// Buzz lists an agent of it as hosted: it can be messaged directly and has
// an Activity tab, as long as the plugin is installed and on.
const PluginRuntime = "linkbuzz.remote-agents/remote"

// Runtimes are the types a record can name. With a bundled local type
// (Claude Code and the rest) the Agents page says "On another device" for a
// type installed on the viewing Mac and "Harness unavailable" otherwise; it
// is a label there: nothing on this Mac runs the agent, which has no key here.
var Runtimes = []Runtime{
	{PluginRuntime, "Remote agents plugin (direct messages and Activity log)"},
	{"buzz.claude-code/claude-code", "Claude Code"},
	{"buzz.goose/goose", "Goose"},
	{"buzz.codex/codex", "Codex"},
	{"buzz.pi/pi", "Pi"},
}

var (
	runtimePattern = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]*/[a-z0-9][a-z0-9._-]*$`)
	hexKey         = regexp.MustCompile(`^[0-9a-f]{64}$`)
)

// ValidRuntime reports whether 1.0 would accept this runtime tag value.
func ValidRuntime(id string) bool { return runtimePattern.MatchString(id) }

// Record is the owner's current record of one agent.
type Record struct {
	Pubkey  string
	Name    string
	Runtime string
	Event   nostr.Event
	// New marks an agent you attested that has no record yet: Event is then
	// an unsigned stand-in holding only its d tag and name.
	New bool
}

// Unlisted stands in for the missing record of an agent you attested, so
// WithRuntime builds its first record the way Buzz 1.0 does.
func Unlisted(agent, name string) (Record, error) {
	content, err := json.Marshal(map[string]string{"name": name})
	if err != nil {
		return Record{}, err
	}
	ev := nostr.Event{Kind: Kind, Tags: [][]string{{"d", agent}}, Content: string(content)}
	return Record{Pubkey: agent, Name: name, Event: ev, New: true}, nil
}

// Latest keeps, per agent, the newest valid record signed by owner.
func Latest(events []nostr.Event, owner string) []Record {
	best := map[string]nostr.Event{}
	for _, ev := range events {
		d := ev.Tag("d")
		if ev.Kind != Kind || ev.PubKey != owner || !hexKey.MatchString(d) {
			continue
		}
		cur, ok := best[d]
		// NIP-01: newest wins; on a tie, the lowest id.
		if !ok || ev.CreatedAt > cur.CreatedAt || (ev.CreatedAt == cur.CreatedAt && ev.ID < cur.ID) {
			best[d] = ev
		}
	}
	var out []Record
	for d, ev := range best {
		out = append(out, Record{Pubkey: d, Name: nameOf(ev.Content), Runtime: ev.Tag("runtime"), Event: ev})
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Name != out[j].Name {
			return out[i].Name < out[j].Name
		}
		return out[i].Pubkey < out[j].Pubkey
	})
	return out
}

// Local reports whether Buzz 1.0 wrote the record for an agent whose key it
// holds on some computer: it tags those with the client-id of that install,
// and that install lists the agent itself.
func (r Record) Local() bool { return r.Event.Tag("client-id") != "" }

func nameOf(content string) string {
	var c struct {
		Name string `json:"name"`
	}
	_ = json.Unmarshal([]byte(content), &c)
	return c.Name
}

// WithRuntime builds the unsigned replacement of prior with the runtime tag
// set. The content is kept byte for byte when it already has the two fields
// another desktop requires (parallelism, respond_to); otherwise they are
// defaulted the way Buzz 1.0 does (relay-removal.ts publishAgentRecord).
func WithRuntime(prior nostr.Event, runtime string, now int64) (nostr.Event, error) {
	if !ValidRuntime(runtime) {
		return nostr.Event{}, fmt.Errorf("not a runtime Buzz accepts: %q", runtime)
	}
	content, err := completeContent(prior.Content)
	if err != nil {
		return nostr.Event{}, err
	}
	tags := [][]string{{"d", prior.Tag("d")}, {"runtime", runtime}}
	for _, t := range prior.Tags {
		if len(t) == 0 || t[0] == "d" || t[0] == "runtime" || t[0] == "client-id" {
			continue
		}
		tags = append(tags, append([]string(nil), t...))
	}
	return nostr.Event{Kind: Kind, CreatedAt: after(prior, now), Tags: tags, Content: content}, nil
}

// Restore builds the unsigned re-publication of a backed-up record, with
// the tags and content it had, so a rollback replaces the newer record.
func Restore(prior nostr.Event, current *nostr.Event, now int64) nostr.Event {
	tags := make([][]string, len(prior.Tags))
	for i, t := range prior.Tags {
		tags[i] = append([]string(nil), t...)
	}
	created := after(prior, now)
	if current != nil && created <= current.CreatedAt {
		created = current.CreatedAt + 1
	}
	return nostr.Event{Kind: Kind, CreatedAt: created, Tags: tags, Content: prior.Content}
}

// Forget builds the unsigned NIP-09 deletion of the owner's record of agent.
func Forget(owner, agent string, now int64) nostr.Event {
	return nostr.Event{
		Kind:      5,
		CreatedAt: now,
		Tags:      [][]string{{"a", fmt.Sprintf("%d:%s:%s", Kind, owner, agent)}},
	}
}

// A replaceable event only replaces one with an older created_at.
func after(prior nostr.Event, now int64) int64 {
	if now <= prior.CreatedAt {
		return prior.CreatedAt + 1
	}
	return now
}

func completeContent(content string) (string, error) {
	dec := json.NewDecoder(bytes.NewReader([]byte(content)))
	dec.UseNumber()
	var fields map[string]any
	if err := dec.Decode(&fields); err != nil || fields == nil {
		return "", errors.New("the record's content is not a JSON object; refusing to rewrite it")
	}
	if name, _ := fields["name"].(string); name == "" {
		return "", errors.New("the record has no name; refusing to rewrite it")
	}
	_, hasPar := fields["parallelism"]
	_, hasResp := fields["respond_to"]
	if hasPar && hasResp {
		return content, nil
	}
	if !hasPar {
		fields["parallelism"] = 1
	}
	if !hasResp {
		fields["respond_to"] = "owner-only"
	}
	var b bytes.Buffer
	enc := json.NewEncoder(&b)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(fields); err != nil {
		return "", err
	}
	return string(bytes.TrimRight(b.Bytes(), "\n")), nil
}

// Backup is what a run saves before it publishes: the records it replaces.
type Backup struct {
	Relay   string        `json:"relay"`
	Owner   string        `json:"owner"`
	SavedAt string        `json:"saved_at"`
	Records []nostr.Event `json:"records"`
}

// BackupDir is where record backups live: ~/.link-buzz-agent.
func BackupDir() (string, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(home, ".link-buzz-agent"), nil
}

// SaveBackup writes the backup next to earlier ones and returns its path.
func SaveBackup(dir string, b Backup, now time.Time) (string, error) {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", err
	}
	b.SavedAt = now.UTC().Format(time.RFC3339)
	data, err := json.MarshalIndent(b, "", "  ")
	if err != nil {
		return "", err
	}
	path := filepath.Join(dir, "records-"+now.Format("20060102T150405")+".json")
	if err := os.WriteFile(path, append(data, '\n'), 0o600); err != nil {
		return "", err
	}
	return path, nil
}

// Backups lists record backups, newest first.
func Backups(dir string) []string {
	matches, _ := filepath.Glob(filepath.Join(dir, "records-*.json"))
	sort.Sort(sort.Reverse(sort.StringSlice(matches)))
	return matches
}

// LoadBackup reads a backup and checks every record in it is a signed
// record of its owner, so a hand-edited file cannot slip in anything else.
func LoadBackup(path string) (Backup, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return Backup{}, err
	}
	var b Backup
	if err := json.Unmarshal(data, &b); err != nil {
		return Backup{}, fmt.Errorf("%s: %w", path, err)
	}
	for _, ev := range b.Records {
		if ev.Kind != Kind || ev.PubKey != b.Owner || nostr.Verify(ev) != nil {
			return Backup{}, fmt.Errorf("%s holds a record that is not a signed agent record of %s…", path, b.Owner[:min(12, len(b.Owner))])
		}
	}
	return b, nil
}
