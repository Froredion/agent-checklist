package main

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

// Computer use for remote sessions (docs/PLAN.md §3a): Froredion/computer-use-mcp, the server the team's VMs use, so a
// session started from the phone can see the screen and use the mouse and keyboard like the Claude desktop app's own
// computer use. It's given to those sessions only, through --mcp-config; the user's own sessions don't get it.
//
// It lives where the VM panel's installer puts it (~/.computer-use-mcp) under the name it registers ("computer-use-mcp";
// Claude's own computer use is "computer-use"), so a computer set up by the panel already has it and both stay one copy.

const (
	computerUseRepo = "Froredion/computer-use-mcp"
	computerUseName = "computer-use-mcp"
)

func computerUseDir() string {
	if d := os.Getenv("AGENTPING_COMPUTER_USE_DIR"); d != "" { // tests
		return d
	}
	home, _ := os.UserHomeDir()
	return filepath.Join(home, ".computer-use-mcp")
}

func computerUseMain() string { return filepath.Join(computerUseDir(), "dist", "main.js") }

// claudeUserConfigPath is Claude Code's ~/.claude.json, where user-scope MCP servers and trusted folders are kept.
func claudeUserConfigPath() string {
	if d := os.Getenv("CLAUDE_CONFIG_DIR"); d != "" {
		return filepath.Join(d, ".claude.json")
	}
	home, _ := os.UserHomeDir()
	return filepath.Join(home, ".claude.json")
}

type claudeUserConfig struct {
	MCPServers map[string]json.RawMessage `json:"mcpServers"`
	Projects   map[string]struct {
		HasTrustDialogAccepted bool `json:"hasTrustDialogAccepted"`
	} `json:"projects"`
}

func readClaudeUserConfig() claudeUserConfig {
	var c claudeUserConfig
	if b, err := os.ReadFile(claudeUserConfigPath()); err == nil {
		_ = json.Unmarshal(trimBOM(b), &c)
	}
	return c
}

// computerUseRegistered: every session here already has it (the VM panel registers it for all of them).
func computerUseRegistered() bool {
	_, ok := readClaudeUserConfig().MCPServers[computerUseName]
	return ok
}

// folderTrusted says whether Claude Code has been told to trust folder, or a folder it's in. Without that, a session
// stops at the trust question, which nobody is there to answer.
func folderTrusted(folder string) bool {
	projects := readClaudeUserConfig().Projects
	for dir := filepath.Clean(folder); ; dir = filepath.Dir(dir) {
		if p, ok := projects[filepath.ToSlash(dir)]; ok && p.HasTrustDialogAccepted {
			return true
		}
		if p, ok := projects[dir]; ok && p.HasTrustDialogAccepted {
			return true
		}
		if filepath.Dir(dir) == dir {
			return false
		}
	}
}

// trustFolder answers Claude Code's trust question for folder ahead of time, the way answering yes there does: it sets
// hasTrustDialogAccepted on the folder's entry in ~/.claude.json and leaves everything else in the file as it was.
// Listing a folder for remote prompts is the user saying sessions may run there with nobody at the computer, which
// the question would otherwise block. It does nothing when the folder is trusted already, and gives an error rather
// than make the file when Claude Code has never run here or the file isn't what we expect.
func trustFolder(folder string) error {
	if folderTrusted(folder) {
		return nil
	}
	path := claudeUserConfigPath()
	b, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	var top map[string]json.RawMessage
	if err := json.Unmarshal(trimBOM(b), &top); err != nil || top == nil {
		return errors.New("can't read " + path)
	}
	projects := map[string]json.RawMessage{}
	if raw, ok := top["projects"]; ok {
		if err := json.Unmarshal(raw, &projects); err != nil || projects == nil {
			return errors.New("can't read the projects in " + path)
		}
	}
	key := filepath.ToSlash(filepath.Clean(folder))
	if _, ok := projects[key]; !ok {
		if _, ok := projects[filepath.Clean(folder)]; ok {
			key = filepath.Clean(folder)
		}
	}
	entry := map[string]json.RawMessage{}
	if raw, ok := projects[key]; ok {
		if err := json.Unmarshal(raw, &entry); err != nil || entry == nil {
			return errors.New("can't read the entry for " + folder + " in " + path)
		}
	}
	entry["hasTrustDialogAccepted"] = json.RawMessage("true")
	if projects[key], err = marshalPlain(entry, ""); err != nil {
		return err
	}
	if top["projects"], err = marshalPlain(projects, ""); err != nil {
		return err
	}
	out, err := marshalPlain(top, "  ")
	if err != nil {
		return err
	}
	// Claude Code may have saved the file since we read it; writing ours then would undo that.
	if now, err := os.ReadFile(path); err != nil || !bytes.Equal(now, b) {
		return errors.New(path + " changed while it was being updated")
	}
	perm := os.FileMode(0o600)
	if fi, err := os.Stat(path); err == nil {
		perm = fi.Mode().Perm()
	}
	return writeFileAtomic(path, out, perm)
}

// marshalPlain is JSON without Go's \u003c escapes, so the parts of Claude Code's file we don't touch keep their text.
func marshalPlain(v any, indent string) ([]byte, error) {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", indent)
	if err := enc.Encode(v); err != nil {
		return nil, err
	}
	return bytes.TrimRight(buf.Bytes(), "\n"), nil
}

// remoteMCPConfig is the --mcp-config file for a remote session, or "" when it gets no extra servers: computer use is
// off for remote sessions, already registered for every session, or not installed.
func remoteMCPConfig(cfg Config, path string) string {
	if cfg.NoRemoteComputerUse || computerUseRegistered() {
		return ""
	}
	main := computerUseMain()
	node := lookPathIn("node", path)
	if _, err := os.Stat(main); err != nil || node == "" {
		return ""
	}
	b, _ := json.MarshalIndent(map[string]any{"mcpServers": map[string]any{
		computerUseName: map[string]any{"type": "stdio", "command": node, "args": []string{main}},
	}}, "", "  ")
	file := filepath.Join(configDir(), "remote-mcp.json")
	if err := writeFileAtomic(file, append(b, '\n'), 0o600); err != nil {
		return ""
	}
	return file
}

// installComputerUse gets the server's source, builds it with npm, and swaps it in. It does nothing when the
// installed copy is the repository's newest commit (the panel's installer writes the same .commit file).
func installComputerUse(path string, progress func(string)) error {
	npm := lookPathIn("npm", path)
	if npm == "" || lookPathIn("node", path) == "" {
		return errors.New("Node.js isn't installed (it runs the computer use server); install it from nodejs.org and turn remote prompts on again")
	}
	dir := computerUseDir()
	sha, _ := latestComputerUseCommit()
	if old, err := os.ReadFile(filepath.Join(dir, ".commit")); err == nil && sha != "" &&
		strings.TrimSpace(string(old)) == sha {
		if _, err := os.Stat(filepath.Join(dir, "dist", "main.js")); err == nil {
			return nil
		}
	}
	progress("Installing the computer use MCP server (" + computerUseRepo + ")…")
	ref := sha
	if ref == "" {
		ref = "HEAD"
	}
	staging := dir + ".new"
	os.RemoveAll(staging)
	if err := downloadTarball(fmt.Sprintf("https://api.github.com/repos/%s/tarball/%s", computerUseRepo, ref), staging); err != nil {
		os.RemoveAll(staging)
		return fmt.Errorf("downloading it: %w", err)
	}
	for _, step := range [][]string{
		{"ci", "--no-audit", "--no-fund", "--loglevel=error"},
		{"run", "build"},
		{"prune", "--omit=dev", "--no-audit", "--no-fund", "--loglevel=error"},
	} {
		cmd := npmCommand(npm, step)
		cmd.Dir, cmd.Env = staging, remoteEnv(path)
		if out, err := cmd.CombinedOutput(); err != nil {
			os.RemoveAll(staging)
			return fmt.Errorf("npm %s: %v: %s", step[0], err, lastLines(string(out), 5))
		}
	}
	if sha != "" {
		os.WriteFile(filepath.Join(staging, ".commit"), []byte(sha+"\n"), 0o644)
	}
	// A server running from the old copy keeps its files open, and on Windows that blocks the rename; it stays then.
	os.RemoveAll(dir + ".old")
	if _, err := os.Stat(dir); err == nil {
		if err := os.Rename(dir, dir+".old"); err != nil {
			os.RemoveAll(staging)
			return fmt.Errorf("replacing the old copy: %w", err)
		}
	}
	if err := os.Rename(staging, dir); err != nil {
		return err
	}
	os.RemoveAll(dir + ".old")
	return nil
}

// npmCommand runs npm. On Windows npm is npm.cmd, which only cmd.exe can run; these arguments are ours, not a prompt.
func npmCommand(npm string, args []string) *exec.Cmd {
	if strings.EqualFold(filepath.Ext(npm), ".cmd") {
		return exec.Command("cmd.exe", append([]string{"/d", "/c", npm}, args...)...)
	}
	return exec.Command(npm, args...)
}

var githubClient = &http.Client{Timeout: 2 * time.Minute}

func latestComputerUseCommit() (string, error) {
	req, _ := http.NewRequest("GET", "https://api.github.com/repos/"+computerUseRepo+"/commits/HEAD", nil)
	req.Header.Set("Accept", "application/vnd.github.sha")
	req.Header.Set("User-Agent", "agentping/"+version)
	res, err := githubClient.Do(req)
	if err != nil {
		return "", err
	}
	defer res.Body.Close()
	b, _ := io.ReadAll(io.LimitReader(res.Body, 100))
	sha := strings.TrimSpace(string(b))
	if res.StatusCode != 200 || len(sha) != 40 {
		return "", fmt.Errorf("GitHub answered %d", res.StatusCode)
	}
	return sha, nil
}

// downloadTarball unpacks a GitHub tarball into dest, without its top folder.
func downloadTarball(url, dest string) error {
	req, _ := http.NewRequest("GET", url, nil)
	req.Header.Set("User-Agent", "agentping/"+version)
	res, err := githubClient.Do(req)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	if res.StatusCode != 200 {
		return fmt.Errorf("GitHub answered %d", res.StatusCode)
	}
	gz, err := gzip.NewReader(res.Body)
	if err != nil {
		return err
	}
	return untar(tar.NewReader(gz), dest)
}

func untar(tr *tar.Reader, dest string) error {
	dest = filepath.Clean(dest)
	for {
		h, err := tr.Next()
		if err == io.EOF {
			return nil
		}
		if err != nil {
			return err
		}
		_, rel, ok := strings.Cut(h.Name, "/") // drop "<owner>-<repo>-<sha>/"
		if !ok || rel == "" {
			continue
		}
		target := filepath.Join(dest, filepath.FromSlash(rel))
		if target != dest && !strings.HasPrefix(target, dest+string(os.PathSeparator)) {
			return fmt.Errorf("unsafe path in archive: %s", h.Name)
		}
		switch h.Typeflag {
		case tar.TypeDir:
			if err := os.MkdirAll(target, 0o755); err != nil {
				return err
			}
		case tar.TypeReg:
			if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
				return err
			}
			f, err := os.OpenFile(target, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, os.FileMode(h.Mode)&0o755|0o644)
			if err != nil {
				return err
			}
			_, err = io.Copy(f, io.LimitReader(tr, 100<<20))
			f.Close()
			if err != nil {
				return err
			}
		}
	}
}

func lastLines(s string, n int) string {
	lines := strings.Split(strings.TrimSpace(s), "\n")
	if len(lines) > n {
		lines = lines[len(lines)-n:]
	}
	return strings.Join(lines, " | ")
}
