package main

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
)

const remoteConfigUsage = "set remote-prompts on|off | add remote-folder [PATH] | remove remote-folder PATH | " +
	"set remote-computer-use on|off"

// remoteConfigCommand handles `config set remote-prompts`, `config add|remove remote-folder` and
// `config set remote-computer-use`.
func remoteConfigCommand(cfg Config, args []string, in io.Reader, out io.Writer) error {
	usage := errors.New("usage: agentping config [" + remoteConfigUsage + "]")
	switch {
	case len(args) == 3 && args[0] == "set" && args[1] == "remote-prompts" && args[2] == "on":
		return remotePromptsOn(cfg, in, out)
	case len(args) == 3 && args[0] == "set" && args[1] == "remote-prompts" && args[2] == "off":
		cfg.RemotePrompts = false
		if err := saveConfig(cfg); err != nil {
			return err
		}
		fmt.Fprintln(out, "✓ The app can no longer start sessions on this computer. Sessions it started keep running.")
		return nil
	case len(args) == 3 && args[0] == "set" && args[1] == "remote-computer-use" && (args[2] == "on" || args[2] == "off"):
		cfg.NoRemoteComputerUse = args[2] == "off"
		if !cfg.NoRemoteComputerUse && cfg.RemotePrompts {
			setUpComputerUse(out)
		}
		if err := saveConfig(cfg); err != nil {
			return err
		}
		if cfg.NoRemoteComputerUse {
			fmt.Fprintln(out, "✓ Sessions the app starts won't get computer use.")
		} else {
			fmt.Fprintln(out, "✓ Sessions the app starts get computer use (screen, mouse and keyboard).")
		}
		return nil
	case (len(args) == 2 || len(args) == 3) && args[0] == "add" && args[1] == "remote-folder":
		folder, err := folderArg(args[2:])
		if err != nil {
			return err
		}
		if fi, err := os.Stat(folder); err != nil || !fi.IsDir() {
			return fmt.Errorf("%s isn't a folder", folder)
		}
		if !slices.Contains(cfg.RemoteFolders, folder) {
			cfg.RemoteFolders = append(cfg.RemoteFolders, folder)
		}
		if err := saveConfig(cfg); err != nil {
			return err
		}
		fmt.Fprintln(out, "✓ The app can start sessions in", folder)
		ensureTrusted(out, folder)
		if !cfg.RemotePrompts {
			fmt.Fprintln(out, "  Remote prompts are off; turn them on with: agentping config set remote-prompts on")
		}
		return nil
	case len(args) == 3 && args[0] == "remove" && args[1] == "remote-folder":
		folder, err := folderArg(args[2:])
		if err != nil {
			return err
		}
		i := slices.Index(cfg.RemoteFolders, folder)
		if i < 0 {
			return fmt.Errorf("%s isn't one of the folders (agentping config lists them)", folder)
		}
		cfg.RemoteFolders = slices.Delete(cfg.RemoteFolders, i, i+1)
		if err := saveConfig(cfg); err != nil {
			return err
		}
		fmt.Fprintln(out, "✓ Removed", folder)
		return nil
	}
	return usage
}

// folderArg is the absolute, cleaned form of the folder given, or the current one.
func folderArg(args []string) (string, error) {
	folder := "."
	if len(args) == 1 {
		folder = args[0]
	}
	if strings.HasPrefix(folder, "~") {
		home, _ := os.UserHomeDir()
		folder = filepath.Join(home, strings.TrimPrefix(folder, "~"))
	}
	abs, err := filepath.Abs(folder)
	if err != nil {
		return "", err
	}
	if resolved, err := filepath.EvalSymlinks(abs); err == nil {
		abs = resolved
	}
	return abs, nil
}

func remotePromptsOn(cfg Config, in io.Reader, out io.Writer) error {
	fmt.Fprintln(out, "Remote prompts let the Agent Checklist app start Claude Code sessions on this computer, in folders you")
	fmt.Fprintln(out, "list, with Remote Control on so you can follow them from claude.ai or the Claude app. Anyone who")
	fmt.Fprintln(out, "can sign in to your Agent Checklist account could run prompts here, with your files and your Claude")
	fmt.Fprintln(out, "Code permission settings, and with computer use unless you turn that off. Claude Code is told to")
	fmt.Fprintln(out, "trust each folder you list, since nobody is at the computer to answer when it asks.")
	if f, ok := in.(*os.File); !ok || isTerminal(f) {
		fmt.Fprint(out, "Turn remote prompts on? [y/N] ")
		line, _ := bufio.NewReader(in).ReadString('\n')
		if a := strings.ToLower(strings.TrimSpace(line)); a != "y" && a != "yes" {
			fmt.Fprintln(out, "Left off.")
			return nil
		}
	}
	cfg.RemotePrompts = true
	if !cfg.NoRemoteComputerUse {
		setUpComputerUse(out)
	}
	if err := saveConfig(cfg); err != nil {
		return err
	}
	fmt.Fprintln(out, "✓ Remote prompts are on.")
	if findClaude(sessionPath()) == "" {
		fmt.Fprintln(out, "! Claude Code isn't installed here, or agentping can't find it; sessions won't start until it is.")
	}
	if len(cfg.RemoteFolders) == 0 {
		fmt.Fprintln(out, "  Now list a folder the app may use: agentping config add remote-folder ~/code/my-app")
	}
	for _, f := range cfg.RemoteFolders {
		ensureTrusted(out, f)
	}
	if watcherVersion() == "" {
		fmt.Fprintln(out, "! agentping watch isn't running, and it's what starts the sessions: agentping watch --install")
	}
	return nil
}

// setUpComputerUse installs the computer use server for remote sessions, or says why it couldn't. Remote prompts work
// without it.
func setUpComputerUse(out io.Writer) {
	if computerUseRegistered() {
		fmt.Fprintln(out, "✓ Computer use: Claude Code already has the computer-use-mcp server.")
		return
	}
	err := installComputerUse(sessionPath(), func(msg string) { fmt.Fprintln(out, "  "+msg) })
	if err != nil {
		fmt.Fprintln(out, "! Computer use isn't set up:", err)
		fmt.Fprintln(out, "  Sessions start without it. Try again with: agentping config set remote-computer-use on")
		return
	}
	fmt.Fprintln(out, "✓ Computer use: sessions the app starts get", computerUseRepo, "(screen, mouse, keyboard).")
	if runtime.GOOS == "darwin" {
		fmt.Fprintln(out, "  macOS asks once for Accessibility and Screen Recording, the first time a session uses it.")
	}
}

// ensureTrusted answers Claude Code's trust question for a folder the user listed, and says so; when it can't, it
// says what to do instead.
func ensureTrusted(out io.Writer, folder string) {
	if folderTrusted(folder) {
		return
	}
	if err := trustFolder(folder); err == nil {
		fmt.Fprintf(out, "✓ Told Claude Code to trust %s, so sessions don't stop at that question.\n", folder)
		return
	}
	fmt.Fprintf(out, "! Claude Code hasn't been told to trust %s. Open claude there once and answer yes, or sessions\n"+
		"  started from the app stop at that question.\n", folder)
}
