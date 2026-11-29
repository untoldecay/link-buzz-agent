package main

import (
	"embed"
	"io/fs"
	"os"
	"path/filepath"

	"github.com/untoldecay/link-buzz-agent/internal/records"
	"github.com/untoldecay/link-buzz-agent/internal/ui"
)

// The Remote agents plugin for Buzz 1.0 (buzz-plugin/remote-agents). Buzz
// lists agents whose record names its runtime as hosted, which gives them
// direct messages and an Activity tab. Buzz loads a plugin from a folder the
// owner picks, so it is written to a stable folder here and picked there.

//go:embed buzz-plugin/remote-agents/manifest.json buzz-plugin/remote-agents/plugin.js
var pluginFiles embed.FS

const pluginSource = "buzz-plugin/remote-agents"

// PluginDir is where the plugin is written: ~/.link-buzz-agent/remote-agents.
func pluginDir() (string, error) {
	dir, err := records.BackupDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, "remote-agents"), nil
}

// writePlugin writes the plugin's files into dir, replacing older copies.
func writePlugin(dir string) error {
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	entries, err := fs.ReadDir(pluginFiles, pluginSource)
	if err != nil {
		return err
	}
	for _, e := range entries {
		data, err := pluginFiles.ReadFile(pluginSource + "/" + e.Name())
		if err != nil {
			return err
		}
		if err := os.WriteFile(filepath.Join(dir, e.Name()), data, 0o644); err != nil {
			return err
		}
	}
	return nil
}

// installPlugin writes the plugin and walks the owner through adding it in
// Buzz. Adding it again after an update is harmless: Buzz matches its id.
func installPlugin() error {
	dir, err := pluginDir()
	if err != nil {
		return err
	}
	if err := writePlugin(dir); err != nil {
		return err
	}
	ui.Ok("Remote agents plugin written to " + dir)
	return ui.ActionPause([]string{
		"In Buzz 1.0: " + ui.Bold("Settings → Plugins → Manage plugins → Add") + ",",
		"then " + ui.Bold("Browse") + " under Add from folder and pick:",
		"   " + dir,
		"(Use Browse, not drag and drop: a dropped folder is copied and never updates.)",
		"Already added? Quit and reopen Buzz. If Settings still shows the old",
		"version, remove the plugin there and add it again.",
		"",
		"It runs inside Buzz with your account. It reads only the agent activity",
		"Buzz already decrypts for you, and holds no key. Its code is in that folder.",
	})
}

func runInstallPlugin() error {
	ui.Heading("Install the Remote agents plugin for Buzz 1.0")
	return installPlugin()
}
