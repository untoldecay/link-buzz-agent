package main

import (
	"bytes"
	"errors"
	"os/exec"
	"runtime"
	"strings"

	"github.com/charmbracelet/huh"
	"github.com/untoldecay/link-buzz-agent/internal/nostr"
	"github.com/untoldecay/link-buzz-agent/internal/ui"
)

// Where Buzz Desktop keeps your own (owner) key in the macOS Keychain: 1.0
// first, then the service used before 1.0. See buzz-app
// crates/credential-store/src/lib.rs (HUMAN_SERVICE, HUMAN_ACCOUNT).
var keychainServices = []string{
	"xyz.block.buzz.desktop.identity",
	"dev.local.buzz.foundation.identity",
}

const keychainAccount = "human"

// ownerKey gets the owner's key without it ever being shown or written:
// from the Keychain on a Mac (macOS asks you to allow it), else typed into a
// hidden prompt.
func ownerKey() (nostr.Key, error) {
	if runtime.GOOS == "darwin" {
		ui.InfoBox([]string{
			"To sign your agent list, this tool needs your own Buzz key.",
			"It reads it from the macOS Keychain, where Buzz keeps it.",
			"",
			"macOS will ask whether " + ui.Bold("security") + " may use",
			"\"" + keychainServices[0] + "\".",
			"Type your Mac password and click " + ui.Bold("Allow") + " (not Always Allow).",
			"",
			ui.Dim("The key stays in this process: never printed, never saved."),
		})
		for _, service := range keychainServices {
			key, err := keychainKey(service)
			if err == nil {
				return key, nil
			}
			if errors.Is(err, errDenied) {
				ui.Warn("the Keychain read was not allowed")
				break
			}
		}
		ui.Warn("could not read your key from the Keychain")
	}
	return promptKey()
}

var errDenied = errors.New("denied")

func keychainKey(service string) (nostr.Key, error) {
	cmd := exec.Command("security", "find-generic-password", "-s", service, "-a", keychainAccount, "-w")
	var out, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &stderr
	if err := cmd.Run(); err != nil {
		if strings.Contains(stderr.String(), "User canceled") || strings.Contains(stderr.String(), "interaction is not allowed") {
			return nostr.Key{}, errDenied
		}
		return nostr.Key{}, err
	}
	key, err := nostr.ParseSecret(out.String())
	out.Reset()
	return key, err
}

func promptKey() (nostr.Key, error) {
	var text string
	err := huh.NewInput().
		Title(ui.BadgeInput + "\n\nYour own Buzz key (nsec1…)").
		Description("Typed or pasted text stays hidden and is never saved.").
		EchoMode(huh.EchoModePassword).
		Value(&text).
		Validate(func(s string) error {
			_, err := nostr.ParseSecret(s)
			return err
		}).
		Run()
	if err != nil {
		return nostr.Key{}, ui.Aborted{Reason: "aborted — nothing was changed"}
	}
	key, err := nostr.ParseSecret(text)
	text = ""
	return key, err
}
