package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/charmbracelet/huh"
	"github.com/untoldecay/link-buzz-agent/internal/nostr"
	"github.com/untoldecay/link-buzz-agent/internal/records"
	"github.com/untoldecay/link-buzz-agent/internal/registry"
	"github.com/untoldecay/link-buzz-agent/internal/ui"
)

// Buzz 1.0 no longer reads managed-agents.json for its Agents page. It lists
// an agent that has no key on this Mac from the owner's kind 30177 record of
// it on the relay, and only when that record names a runtime. Records made by
// Buzz 0.X name none, so 1.0 hides those agents. runBuzz1 adds the runtime
// tag to them, signed with your own key; it never touches an agent's key.

type buzz1Options struct {
	relay   string
	runtime string
	store   string // managed-agents.json override, for the card clean-up
}

func runBuzz1(opts buzz1Options) error {
	const total = 5
	ui.Heading("List your remote agents in Buzz 1.0")
	ui.Info("Buzz 1.0 shows an agent that runs elsewhere (a server, another Mac)")
	ui.Info("from your agent list on the relay, by the runtime each entry names.")
	ui.Info("Agents set up with Buzz 0.X name none, so 1.0 hides them. This sets it;")
	ui.Info("with the Remote agents plugin they also get direct messages and a live log.")
	ui.Info(ui.Dim("Only public records change. No agent key is read, copied or needed."))

	ui.Step(1, total, "Connect as you")
	relay, key, err := connect(opts.relay)
	if err != nil {
		return err
	}
	defer relay.Close()
	owner := key.PubKey()

	ui.Step(2, total, "Read your agent list")
	all, err := fetchRecords(relay, owner)
	if err != nil {
		return err
	}
	unlisted, err := attestedUnlisted(relay, owner, all)
	if err != nil {
		ui.Warn("could not look for agents missing from your list: " + err.Error())
	}
	if len(all) == 0 && len(unlisted) == 0 {
		return fmt.Errorf("you have no agent records on %s. Nothing to do", relay.URL)
	}
	rows := classify(all, unlisted)
	showRows(rows)
	candidates := offerable(rows)
	if len(candidates) == 0 {
		ui.Ok("nothing to list: every agent is kept by Buzz 1.0 itself or skipped")
		return nil
	}

	ui.Step(3, total, "Choose")
	if opts.runtime == "" && allOn(candidates, records.PluginRuntime) {
		ui.Ok(fmt.Sprintf("all %s already listed with the Remote agents plugin. Nothing to publish.",
			plural(len(candidates), "1 agent is", fmt.Sprintf("%d agents are", len(candidates)))))
		ui.Info("Your list is on the relay, so every Mac signed in to Buzz 1.0 as you")
		ui.Info("shows these cards. A Mac only needs the plugin added once.")
		if err := ui.Confirm("Write the plugin and show how to add it to Buzz on this Mac?"); err != nil {
			return nil
		}
		return installPlugin()
	}
	runtimeID, err := pickRuntime(opts.runtime)
	if err != nil {
		return err
	}
	if runtimeID == records.PluginRuntime {
		if err := installPlugin(); err != nil {
			return err
		}
	}
	var todo []records.Record
	for _, rec := range candidates {
		if rec.Runtime != runtimeID {
			todo = append(todo, rec)
		}
	}
	if len(todo) == 0 {
		ui.Ok("every agent is already listed with " + runtimeID + ". Nothing to publish")
		return nil
	}
	picks, err := pickRecords(todo)
	if err != nil {
		return err
	}
	if len(picks) == 0 {
		ui.Ok("none chosen. Nothing was published")
		return nil
	}

	ui.Step(4, total, "Back up, then publish")
	dir, err := records.BackupDir()
	if err != nil {
		return err
	}
	var prior []nostr.Event
	added := 0
	for _, rec := range picks {
		if rec.New {
			added++ // nothing to back up: --forget removes it again
			continue
		}
		prior = append(prior, rec.Event)
	}
	// No backup when only new records go out: --buzz1-rollback restores the
	// newest backup, and an empty one would hide the last real one.
	backup := ""
	if len(prior) > 0 {
		backup, err = records.SaveBackup(dir, records.Backup{Relay: relay.URL, Owner: owner, Records: prior}, time.Now())
		if err != nil {
			return err
		}
		ui.Ok(fmt.Sprintf("%d current records backed up", len(prior)))
		ui.Info(ui.Dim(backup))
	}
	if err := ui.Confirm(fmt.Sprintf("Publish %s with runtime %s?", plural(len(picks), "1 record", fmt.Sprintf("%d records", len(picks))), runtimeID)); err != nil {
		return err
	}
	failed := relist(relay, key, picks, runtimeID, time.Now)
	for _, rec := range picks {
		if err, bad := failed[rec.Pubkey]; bad {
			ui.Warn(fmt.Sprintf("%s: %v", displayName(rec.Name), err))
		} else {
			ui.Ok(displayName(rec.Name) + " published")
		}
	}

	ui.Step(5, total, "Check")
	missing, err := missingRuntime(relay, owner, picks, runtimeID)
	if err != nil {
		return err
	}
	if len(missing) > 0 {
		return fmt.Errorf("the relay still shows no runtime for %s. Undo with: link-buzz-agent --buzz1-rollback", strings.Join(missing, ", "))
	}
	ui.Ok("the relay now lists every chosen agent with its runtime")

	cleanOldCards(opts.store, picks)

	if err := ui.ActionPause(checkSteps(runtimeID, picks[0].Name)); err != nil {
		return err
	}
	fmt.Println()
	fmt.Println(ui.Bold("Done."))
	if backup != "" {
		ui.Info("Undo:         link-buzz-agent --buzz1-rollback --relay " + relay.URL)
		ui.Info("Backup kept:  " + ui.Dim(backup))
	}
	if added > 0 {
		ui.Info("Added agents: link-buzz-agent --forget --pubkey <key> removes one again")
	}
	return nil
}

// connect asks for the relay, gets your key and signs in to the relay.
func connect(relayFlag string) (*nostr.Relay, nostr.Key, error) {
	text := relayFlag
	if text == "" {
		var err error
		text, err = ui.Input("Your Buzz relay (the community's address)", "e.g. wss://buzz.example.com")
		if err != nil {
			return nil, nostr.Key{}, err
		}
	}
	url, err := nostr.RelayURL(text)
	if err != nil {
		return nil, nostr.Key{}, err
	}
	key, err := ownerKey()
	if err != nil {
		return nil, nostr.Key{}, err
	}
	ui.Ok("your key: " + shortKey(nostr.NPub(key.PubKey())) + "… (" + shortKey(key.PubKey()) + "…)")
	relay, err := nostr.Dial(url)
	if err != nil {
		return nil, nostr.Key{}, err
	}
	if err := relay.Auth(key); err != nil {
		relay.Close()
		return nil, nostr.Key{}, err
	}
	ui.Ok("signed in to " + url)
	return relay, key, nil
}

func fetchRecords(relay *nostr.Relay, owner string) ([]records.Record, error) {
	events, err := relay.Query(map[string]any{"kinds": []int{records.Kind}, "authors": []string{owner}, "limit": 500})
	if err != nil {
		return nil, err
	}
	return records.Latest(events, owner), nil
}

// relist publishes each pick with the runtime tag; it returns the failures.
func relist(relay *nostr.Relay, key nostr.Key, picks []records.Record, runtimeID string, now func() time.Time) map[string]error {
	failed := map[string]error{}
	for _, rec := range picks {
		ev, err := records.WithRuntime(rec.Event, runtimeID, now().Unix())
		if err == nil {
			err = key.Sign(&ev)
		}
		if err == nil {
			err = relay.Publish(ev)
		}
		if err != nil {
			failed[rec.Pubkey] = err
		}
	}
	return failed
}

func missingRuntime(relay *nostr.Relay, owner string, picks []records.Record, runtimeID string) ([]string, error) {
	after, err := fetchRecords(relay, owner)
	if err != nil {
		return nil, err
	}
	have := map[string]bool{}
	for _, rec := range after {
		if rec.Runtime == runtimeID {
			have[rec.Pubkey] = true
		}
	}
	var missing []string
	for _, rec := range picks {
		if !have[rec.Pubkey] {
			missing = append(missing, displayName(rec.Name))
		}
	}
	return missing, nil
}

// attestedUnlisted finds the agents you attested (their profile carries your
// valid NIP-OA "auth" tag) that your list has no record of: an agent created
// on a server since Buzz 0.X, which wrote the record when a card was added.
func attestedUnlisted(relay *nostr.Relay, owner string, all []records.Record) ([]records.Record, error) {
	profiles, err := relay.Query(map[string]any{"kinds": []int{0}, "limit": 5000})
	if err != nil {
		return nil, err
	}
	return unlistedAgents(profiles, owner, all), nil
}

func unlistedAgents(profiles []nostr.Event, owner string, all []records.Record) []records.Record {
	known := map[string]bool{}
	for _, rec := range all {
		known[rec.Pubkey] = true
	}
	newest := map[string]nostr.Event{}
	for _, ev := range profiles {
		if ev.Kind != 0 || known[ev.PubKey] || ev.PubKey == owner || nostr.Verify(ev) != nil {
			continue
		}
		if cur, ok := newest[ev.PubKey]; !ok || ev.CreatedAt > cur.CreatedAt {
			newest[ev.PubKey] = ev
		}
	}
	var out []records.Record
	for pubkey, ev := range newest {
		attested := false
		for _, tag := range ev.Tags {
			if nostr.OwnerAuth(pubkey, owner, tag) {
				attested = true
			}
		}
		name := profileName(ev.Content)
		if !attested || name == "" || strings.HasPrefix(name, probeName) {
			continue
		}
		if rec, err := records.Unlisted(pubkey, name); err == nil {
			out = append(out, rec)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}

func profileName(content string) string {
	var p struct {
		DisplayName string `json:"display_name"`
		Name        string `json:"name"`
	}
	_ = json.Unmarshal([]byte(content), &p)
	if p.DisplayName != "" {
		return p.DisplayName
	}
	return p.Name
}

// standing is what --buzz1 makes of one agent, shown in step 2.
type standing int

const (
	onPlugin  standing = iota // listed with the Remote agents plugin
	otherType                 // listed with another agent type
	hidden                    // on your list with no type: Buzz 1.0 hides it
	missing                   // attested by you, not on your list
	replaced                  // an older key: another agent of that name is listed
	kept                      // Buzz 1.0 keeps it on one of your computers
)

var standingTitle = map[standing]string{
	onPlugin:  "Listed with the Remote agents plugin",
	otherType: "Listed with another agent type",
	hidden:    "Hidden in Buzz 1.0 (on your list, no type)",
	missing:   "Not on your list yet (you attested them)",
	replaced:  "Old keys, skipped (an agent of that name is listed)",
	kept:      "Kept by Buzz 1.0 on one of your computers, left alone",
}

type row struct {
	rec   records.Record
	state standing
	note  string
}

// classify sorts your records and the attested agents missing from them.
// A hidden or missing agent named like a listed one is an older key of it
// (a rotation keeps the name), so it is skipped rather than offered.
func classify(all, unlisted []records.Record) []row {
	listedAs := map[string]string{}
	for _, rec := range all {
		if rec.Runtime != "" && rec.Name != "" {
			listedAs[rec.Name] = rec.Pubkey
		}
	}
	var rows []row
	add := func(rec records.Record, state standing) {
		r := row{rec: rec, state: state}
		if state == hidden || state == missing {
			if pk, ok := listedAs[rec.Name]; ok && pk != rec.Pubkey {
				r.state, r.note = replaced, "now "+shortKey(pk)+"…"
			}
		}
		rows = append(rows, r)
	}
	for _, rec := range all {
		switch {
		case rec.Local():
			add(rec, kept)
		case rec.Name == "":
			continue
		case rec.Runtime == records.PluginRuntime:
			add(rec, onPlugin)
		case rec.Runtime != "":
			r := rec
			add(r, otherType)
			rows[len(rows)-1].note = rec.Runtime
		default:
			add(rec, hidden)
		}
	}
	for _, rec := range unlisted {
		add(rec, missing)
	}
	return rows
}

func showRows(rows []row) {
	for st := onPlugin; st <= kept; st++ {
		var lines []string
		for _, r := range rows {
			if r.state != st {
				continue
			}
			line := fmt.Sprintf("  %-24s %s…", displayName(r.rec.Name), shortKey(r.rec.Pubkey))
			if r.note != "" {
				line += "  " + ui.Dim(r.note)
			}
			lines = append(lines, line)
		}
		if len(lines) == 0 {
			continue
		}
		ui.Info(ui.Bold(standingTitle[st]))
		for _, l := range lines {
			ui.Info(l)
		}
	}
}

// offerable are the agents --buzz1 may (re)list: not kept, not replaced.
func offerable(rows []row) []records.Record {
	var out []records.Record
	for _, r := range rows {
		if r.state != kept && r.state != replaced {
			out = append(out, r.rec)
		}
	}
	return out
}

func allOn(recs []records.Record, runtimeID string) bool {
	for _, rec := range recs {
		if rec.Runtime != runtimeID {
			return false
		}
	}
	return true
}

// remoteRecords are the named records of agents no Buzz 1.0 install keeps:
// the ones this tool lists. A record 1.0 wrote itself carries a client-id,
// and that install lists its agent; rewriting it would take it over.
func remoteRecords(all []records.Record) []records.Record {
	var out []records.Record
	for _, rec := range all {
		if !rec.Local() && rec.Name != "" {
			out = append(out, rec)
		}
	}
	return out
}

// preselected ticks the agents already listed in 1.0, the ones chosen in an
// earlier run. On a first run (none listed yet) it ticks them all.
func preselected(recs []records.Record) map[string]bool {
	listed := false
	for _, rec := range recs {
		if rec.Runtime != "" {
			listed = true
		}
	}
	out := map[string]bool{}
	for _, rec := range recs {
		// An agent not on your list yet may be one you retired: you pick it.
		out[rec.Pubkey] = !rec.New && (!listed || rec.Runtime != "")
	}
	return out
}

// checkSteps is what to look at in Buzz once the records are published.
func checkSteps(runtimeID, name string) []string {
	if runtimeID == records.PluginRuntime {
		return []string{
			"1. In Buzz 1.0, open " + ui.Bold("Agents") + ". Each chosen agent should say",
			"   \"Runs on its server\". If it says \"Harness unavailable\", check the Remote",
			"   agents plugin is on in Settings → Plugins, then quit and reopen Buzz.",
			"",
			"2. " + ui.Bold("New message") + ", type " + ui.Bold(name) + ": it is offered for a direct message.",
			"",
			"3. Open the agent's " + ui.Bold("Activity") + " tab, then mention it somewhere:",
			"   its turn shows there live (thoughts, tools, answer).",
		}
	}
	return []string{
		"1. In Buzz 1.0, open " + ui.Bold("Agents") + ". Each chosen agent should show",
		"   \"On another device\" (or \"Harness unavailable\" if this Mac lacks " + runtimeID + ").",
		"   If not, quit Buzz and open it again.",
		"",
		"2. In a channel the agent is not in, type " + ui.Bold("@"+strings.ToLower(name)) + ".",
		"   It should be offered; picking it invites it to the channel.",
	}
}

func pickRecords(candidates []records.Record) ([]records.Record, error) {
	ticked := preselected(candidates)
	var options []huh.Option[string]
	for _, rec := range candidates {
		label := fmt.Sprintf("%-24s %s…", rec.Name, shortKey(rec.Pubkey))
		switch {
		case rec.New:
			label += "  " + ui.Dim("(not on your list yet)")
		case rec.Runtime == "":
			label += "  " + ui.Dim("(hidden now)")
		}
		options = append(options, huh.NewOption(label, rec.Pubkey).Selected(ticked[rec.Pubkey]))
	}
	var chosen []string
	err := huh.NewMultiSelect[string]().
		Title(ui.BadgeInput + "\n\nWhich agents should Buzz 1.0 show?").
		Description("Space toggles, Enter confirms; nothing ticked publishes nothing.\n" +
			"Untick retired agents and old keys.\n" +
			"Tick an agent not on your list yet to add it, if it is one you run now.\n" +
			"Leave out an agent whose key is in Buzz on another Mac: that Mac lists it itself.").
		Options(options...).
		Value(&chosen).
		Run()
	if err != nil {
		return nil, ui.Aborted{Reason: "aborted — nothing was changed"}
	}
	keep := map[string]bool{}
	for _, pk := range chosen {
		keep[pk] = true
	}
	var picks []records.Record
	for _, rec := range candidates {
		if keep[rec.Pubkey] {
			picks = append(picks, rec)
		}
	}
	return picks, nil
}

func pickRuntime(flagValue string) (string, error) {
	if flagValue != "" {
		if !records.ValidRuntime(flagValue) {
			return "", fmt.Errorf("--runtime %q is not of the form plugin/type, e.g. %s", flagValue, records.Runtimes[0].ID)
		}
		return flagValue, nil
	}
	var options []huh.Option[string]
	for _, rt := range records.Runtimes {
		options = append(options, huh.NewOption(rt.Label+"  "+ui.Dim(rt.ID), rt.ID))
	}
	choice, err := ui.Select(ui.BadgeInput+"\n\nWhich agent type should the cards show?\n"+
		ui.Dim("A label only: this Mac has no key, so it never runs them. Pick one Buzz has installed."),
		options...)
	return choice, err
}

// cleanOldCards offers to remove the keyless Buzz 0.X cards of the agents
// just listed: 1.0 reads them only to offer an "Import" that cannot work.
func cleanOldCards(storeFlag string, picks []records.Record) {
	path, err := registry.FindStore(storeFlag)
	if err != nil {
		return // no 0.X registry on this Mac: nothing to clean
	}
	rows, err := registry.LoadStore(path)
	if err != nil {
		return
	}
	kept, stale := staleCards(rows, picks)
	if len(stale) == 0 {
		return
	}
	fmt.Println()
	ui.Info("Buzz 0.X still has keyless cards for " + strings.Join(stale, ", ") + ".")
	ui.Info("Buzz 1.0 reads them only to offer an \"Import\" that cannot work.")
	if err := ui.Confirm("Remove those old cards (backup first)? Quit Buzz 0.X first if it is open"); err != nil {
		ui.Info(ui.Dim("kept them"))
		return
	}
	backup := registry.BackupPath(path, time.Now().Format("20060102T150405"))
	if err := registry.CopyFile(path, backup); err != nil {
		ui.Warn("no backup, so nothing removed: " + err.Error())
		return
	}
	if err := registry.WriteStore(path, kept); err != nil {
		ui.Warn("could not write " + path + ": " + err.Error())
		return
	}
	ui.Ok(fmt.Sprintf("removed %d old cards; undo with: link-buzz-agent --rollback", len(stale)))
}

// staleCards splits the registry into the rows to keep and the names of the
// keyless cards of agents now listed on the relay. Rows holding a key were
// made by Desktop itself and are always kept.
func staleCards(rows []registry.Row, picks []records.Record) ([]registry.Row, []string) {
	listed := map[string]bool{}
	for _, rec := range picks {
		listed[rec.Pubkey] = true
	}
	var stale []string
	var kept []registry.Row
	for _, r := range rows {
		pk, _ := r["pubkey"].(string)
		nsec, _ := r["private_key_nsec"].(string)
		if listed[strings.ToLower(pk)] && nsec == "" {
			stale = append(stale, fmt.Sprint(r["name"]))
			continue
		}
		kept = append(kept, r)
	}
	return kept, stale
}

// runBuzz1Rollback republishes the records a run backed up, as they were.
func runBuzz1Rollback(opts buzz1Options, backupFile string) error {
	ui.Heading("Undo a Buzz 1.0 listing")
	dir, err := records.BackupDir()
	if err != nil {
		return err
	}
	path := backupFile
	if path == "" {
		list := records.Backups(dir)
		if len(list) == 0 {
			return fmt.Errorf("no record backups in %s", dir)
		}
		path = list[0]
	}
	b, err := records.LoadBackup(path)
	if err != nil {
		return err
	}
	ui.Info("backup: " + path)
	for _, ev := range b.Records {
		rec := records.Latest([]nostr.Event{ev}, b.Owner)[0]
		ui.Info(fmt.Sprintf("%-24s %s…  runtime: %q", displayName(rec.Name), shortKey(rec.Pubkey), rec.Runtime))
	}
	relayFlag := opts.relay
	if relayFlag == "" {
		relayFlag = b.Relay
	}
	relay, key, err := connect(relayFlag)
	if err != nil {
		return err
	}
	defer relay.Close()
	if key.PubKey() != b.Owner {
		return errors.New("this backup belongs to another Buzz account; nothing was changed")
	}
	current, err := fetchRecords(relay, b.Owner)
	if err != nil {
		return err
	}
	now := map[string]nostr.Event{}
	for _, rec := range current {
		now[rec.Pubkey] = rec.Event
	}
	if err := ui.Confirm(fmt.Sprintf("Put back these %d records as they were?", len(b.Records))); err != nil {
		return err
	}
	for _, prior := range b.Records {
		var cur *nostr.Event
		if ev, ok := now[prior.Tag("d")]; ok {
			cur = &ev
		}
		ev := records.Restore(prior, cur, time.Now().Unix())
		if err := key.Sign(&ev); err != nil {
			return err
		}
		if err := relay.Publish(ev); err != nil {
			ui.Warn(fmt.Sprintf("%s…: %v", shortKey(prior.Tag("d")), err))
			continue
		}
		ui.Ok(shortKey(prior.Tag("d")) + "… restored")
	}
	return nil
}

// runForget deletes your record of one agent, e.g. a retired or rotated key,
// so no desktop lists it any more. The agent and its key are not touched.
func runForget(opts buzz1Options, pubkey string) error {
	ui.Heading("Remove an agent from your Buzz agent list")
	relay, key, err := connect(opts.relay)
	if err != nil {
		return err
	}
	defer relay.Close()
	owner := key.PubKey()
	all, err := fetchRecords(relay, owner)
	if err != nil {
		return err
	}
	var target *records.Record
	for i := range all {
		if all[i].Pubkey == pubkey {
			target = &all[i]
		}
	}
	if target == nil {
		return fmt.Errorf("your list has no record of %s…. Nothing to remove", shortKey(pubkey))
	}
	dir, err := records.BackupDir()
	if err != nil {
		return err
	}
	backup, err := records.SaveBackup(dir, records.Backup{Relay: relay.URL, Owner: owner, Records: []nostr.Event{target.Event}}, time.Now())
	if err != nil {
		return err
	}
	ui.Info(ui.Dim("backed up to " + backup))
	if err := ui.Confirm(fmt.Sprintf("Remove %s (%s…) from your agent list?", displayName(target.Name), shortKey(pubkey))); err != nil {
		return err
	}
	ev := records.Forget(owner, pubkey, time.Now().Unix())
	if err := key.Sign(&ev); err != nil {
		return err
	}
	if err := relay.Publish(ev); err != nil {
		return err
	}
	ui.Ok(displayName(target.Name) + " removed from your agent list")
	ui.Info("Undo: link-buzz-agent --buzz1-rollback --backup " + backup)
	return nil
}

func displayName(name string) string {
	if name == "" {
		return "(unnamed)"
	}
	return name
}
