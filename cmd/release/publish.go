package main

import (
	"os"
	"os/exec"

	tea "github.com/charmbracelet/bubbletea"
)

// publishTargets are the package channels ./publish.sh knows, in the order
// the done screen offers them.
var publishTargets = []struct{ key, target, label string }{
	{"a", "aur", "AUR"},
	{"h", "homebrew", "Homebrew"},
}

// publishCommand runs the repo-root publish script for one channel. It
// needs the real terminal: it shows a diff, asks before pushing, and SSH
// may prompt for a key passphrase.
func publishCommand(target, version string) *exec.Cmd {
	return exec.Command("./publish.sh", target, version)
}

type publishDoneMsg struct {
	target string
	err    error
}

// canPublish reports whether the done screen should offer package
// publishing: only after a real, successful release, because both packages
// read the published checksums file.
func (m model) canPublish() bool {
	return m.screen == screenDone && !m.failed && !m.dryRun && m.versionInput != ""
}

// startPublish suspends the TUI and runs ./publish.sh for target.
func (m model) startPublish(target string) tea.Cmd {
	return tea.ExecProcess(publishCommand(target, m.versionInput), func(err error) tea.Msg {
		return publishDoneMsg{target: target, err: err}
	})
}

func (m model) applyPublish(msg publishDoneMsg) model {
	if m.published == nil {
		m.published = map[string]string{}
	}
	label := msg.target
	for _, t := range publishTargets {
		if t.target == msg.target {
			label = t.label
		}
	}
	if msg.err != nil {
		m.published[msg.target] = "failed: " + msg.err.Error()
		m.log = append(m.log, label+": not published ("+msg.err.Error()+")")
	} else {
		m.published[msg.target] = "published"
		m.log = append(m.log, label+": done")
	}
	return m
}

// runPublishAuto is -auto's publishing: each requested channel runs with the
// terminal attached, after a successful release.
func runPublishAuto(version string, targets []string) error {
	for _, target := range targets {
		cmd := publishCommand(target, version)
		cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, os.Stdout, os.Stderr
		if err := cmd.Run(); err != nil {
			return err
		}
	}
	return nil
}
