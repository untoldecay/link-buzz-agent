// Command link-buzz-agent gives an externally-hosted agent a card in Buzz
// Desktop and keeps it @-mentionable, without ever copying its private key
// to this machine. For Buzz 1.0 (--buzz1) it adds the runtime field to your
// agent records on the relay; for Buzz 0.X it adds a keyless row to the
// local registry.
//
// Run with no flags for a guided, interactive session. Flags are available
// for scripted use; --all --from <file> links a whole list of agents in one
// pass.
package main

import (
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/charmbracelet/huh"
	"github.com/untoldecay/link-buzz-agent/internal/records"
	"github.com/untoldecay/link-buzz-agent/internal/registry"
	"github.com/untoldecay/link-buzz-agent/internal/ui"
)

func main() {
	var (
		storeFlag        string
		pubkeyFlag       string
		nameFlag         string
		agentCommandFlag string
		agentArgsFlag    string
		respondToFlag    string
		rollbackFlag     bool
		backupFlag       string
		statusFlag       bool
		repairFlag       bool
		allFlag          bool
		fromFlag         string
		versionFlag      bool
		unlinkFlag       bool
		buzz1Flag        bool
		buzz1RollFlag    bool
		forgetFlag       bool
		relayFlag        string
		runtimeFlag      string
		pluginFlag       bool
	)

	flag.StringVar(&storeFlag, "store", "", "path to managed-agents.json (auto-detected by default)")
	flag.StringVar(&pubkeyFlag, "pubkey", "", "agent pubkey, 64-char hex")
	flag.StringVar(&nameFlag, "name", "", "display name")
	flag.StringVar(&agentCommandFlag, "agent-command", "", "informational only")
	flag.StringVar(&agentArgsFlag, "agent-args", "", "space-separated, informational only")
	flag.StringVar(&respondToFlag, "respond-to", "owner-only", "owner-only | allowlist | anyone")
	flag.BoolVar(&rollbackFlag, "rollback", false, "restore a backup (newest by default)")
	flag.StringVar(&backupFlag, "backup", "", "with --rollback: restore this backup file name instead of the newest")
	flag.BoolVar(&statusFlag, "status", false, "show what is registered")
	flag.BoolVar(&repairFlag, "repair", false, "fix an already-linked agent Desktop still tries to start on mention")
	flag.BoolVar(&allFlag, "all", false, "link every agent in the --from list this Desktop doesn't have yet")
	flag.StringVar(&fromFlag, "from", "", "with --all: agent list file (JSON array or \"<pubkey> <name>\" lines)")
	flag.BoolVar(&unlinkFlag, "unlink", false, "with --pubkey: remove a linked agent's row (retired or moved agents)")
	flag.BoolVar(&buzz1Flag, "buzz1", false, "Buzz 1.0: show your remote agents on the Agents page (publishes your agent records)")
	flag.BoolVar(&buzz1RollFlag, "buzz1-rollback", false, "Buzz 1.0: put back the agent records a --buzz1 run replaced (newest backup, or --backup <file>)")
	flag.BoolVar(&forgetFlag, "forget", false, "Buzz 1.0, with --pubkey: remove that agent from your agent list on the relay")
	flag.StringVar(&relayFlag, "relay", "", "Buzz 1.0: your community relay, e.g. wss://buzz.example.com")
	flag.StringVar(&runtimeFlag, "runtime", "", "Buzz 1.0: runtime the records name (default: asks; e.g. "+records.PluginRuntime+")")
	flag.BoolVar(&pluginFlag, "install-plugin", false, "Buzz 1.0: write the Remote agents plugin (direct messages, Activity log) and show how to add it")
	flag.BoolVar(&versionFlag, "version", false, "print the version and exit")
	flag.Parse()

	if versionFlag {
		fmt.Println("link-buzz-agent", version)
		return
	}
	if err := registry.ValidateRespondTo(respondToFlag); err != nil {
		ui.Die("--" + err.Error())
	}
	if fromFlag != "" && !allFlag {
		ui.Die("--from goes with --all")
	}

	buzz1 := buzz1Options{relay: relayFlag, runtime: runtimeFlag, store: storeFlag}
	switch {
	case pluginFlag:
		run(runInstallPlugin())
	case buzz1Flag:
		run(runBuzz1(buzz1))
	case buzz1RollFlag:
		run(runBuzz1Rollback(buzz1, backupFlag))
	case forgetFlag:
		pubkey := strings.ToLower(strings.TrimSpace(pubkeyFlag))
		if err := validatePubkeyHex(pubkey); err != nil {
			ui.Die("--forget needs --pubkey: " + err.Error())
		}
		run(runForget(buzz1, pubkey))
	}

	// Everything below edits Buzz 0.X's local registry.
	if relayFlag != "" || runtimeFlag != "" {
		ui.Die("--relay and --runtime go with --buzz1, --buzz1-rollback or --forget")
	}
	if fromFlag == "" && !allFlag && !statusFlag && !rollbackFlag && !repairFlag && !unlinkFlag && pubkeyFlag == "" && nameFlag == "" {
		run(runFromMenu(storeFlag, buzz1))
	}
	path, err := registry.FindStore(storeFlag)
	if err != nil {
		ui.Die(err.Error())
	}

	switch {
	case statusFlag:
		run(runStatus(path))

	case rollbackFlag:
		run(runRollback(path, backupFlag))

	case repairFlag:
		pubkey, name := pubkeyFlag, nameFlag
		if pubkey == "" || name == "" {
			var promptErr error
			pubkey, name, promptErr = promptRepairTarget()
			if promptErr != nil {
				run(promptErr)
			}
		}
		run(runRepair(path, pubkey, name))

	case unlinkFlag:
		pubkey := strings.ToLower(strings.TrimSpace(pubkeyFlag))
		if err := validatePubkeyHex(pubkey); err != nil {
			ui.Die("--unlink needs --pubkey: " + err.Error())
		}
		run(runUnlink(path, pubkey))

	case allFlag:
		if fromFlag == "" {
			ui.Die("--all needs --from <agent list file>")
		}
		specs, err := loadAgentList(fromFlag, registry.RowSpec{
			AgentCommand: agentCommandFlag,
			AgentArgs:    strings.Fields(agentArgsFlag),
			RespondTo:    respondToFlag,
		})
		if err != nil {
			ui.Die(err.Error())
		}
		run(runLink(path, specs))

	case pubkeyFlag != "" || nameFlag != "":
		spec := registry.RowSpec{
			Pubkey:       strings.ToLower(strings.TrimSpace(pubkeyFlag)),
			Name:         strings.TrimSpace(nameFlag),
			AgentCommand: agentCommandFlag,
			AgentArgs:    strings.Fields(agentArgsFlag),
			RespondTo:    respondToFlag,
		}
		if err := validatePubkeyHex(spec.Pubkey); err != nil {
			ui.Die("--pubkey " + err.Error())
		}
		run(runLink(path, []registry.RowSpec{spec}))
	}
}

// run exits 1 with a styled message on error, 0 otherwise. Kept as one
// choke point so every command path reports failures identically.
func run(err error) {
	if err != nil {
		ui.Die(err.Error())
	}
	os.Exit(0)
}

func runFromMenu(storeFlag string, buzz1 buzz1Options) error {
	choice, err := ui.Select("What would you like to do?",
		huh.NewOption("Buzz 1.0: show my remote agents on the Agents page", "buzz1"),
		huh.NewOption("Buzz 1.0: undo that", "buzz1-rollback"),
		huh.NewOption("Buzz 1.0: install or update the Remote agents plugin", "plugin"),
		huh.NewOption("Buzz 0.X: link a new agent", "link"),
		huh.NewOption("Buzz 0.X: link every agent in a list file", "all"),
		huh.NewOption("Buzz 0.X: check what's registered", "status"),
		huh.NewOption("Buzz 0.X: repair an already-linked agent", "repair"),
		huh.NewOption("Buzz 0.X: rollback a previous change", "rollback"),
		huh.NewOption("Quit", "quit"),
	)
	if err != nil {
		return err
	}

	switch choice {
	case "quit":
		fmt.Println("Nothing changed.")
		return nil
	case "buzz1":
		return runBuzz1(buzz1)
	case "buzz1-rollback":
		return runBuzz1Rollback(buzz1, "")
	case "plugin":
		return runInstallPlugin()
	}
	path, err := registry.FindStore(storeFlag)
	if err != nil {
		return err
	}
	switch choice {
	case "link":
		spec, err := promptLinkSpec(registry.RowSpec{RespondTo: "owner-only"})
		if err != nil {
			return err
		}
		return runLink(path, []registry.RowSpec{spec})
	case "all":
		file, err := ui.Input("Path to the agent list file", "e.g. ~/outgrey-agents.json")
		if err != nil {
			return err
		}
		specs, err := loadAgentList(file, registry.RowSpec{RespondTo: "owner-only"})
		if err != nil {
			return err
		}
		return runLink(path, specs)
	case "status":
		return runStatus(path)
	case "repair":
		pubkey, name, err := promptRepairTarget()
		if err != nil {
			return err
		}
		return runRepair(path, pubkey, name)
	case "rollback":
		return runRollback(path, "")
	}
	return nil
}

// version is set at release time with -ldflags "-X main.version=…".
var version = "dev"

func loadAgentList(file string, defaults registry.RowSpec) ([]registry.RowSpec, error) {
	file = strings.TrimSpace(file)
	if strings.HasPrefix(file, "~/") {
		if home, err := os.UserHomeDir(); err == nil {
			file = filepath.Join(home, file[2:])
		}
	}
	data, err := os.ReadFile(file)
	if err != nil {
		return nil, fmt.Errorf("agent list: %w", err)
	}
	specs, err := registry.ParseAgentList(data, defaults)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", file, err)
	}
	return specs, nil
}
