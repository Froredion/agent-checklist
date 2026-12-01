package main

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"math/big"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
)

// machineKey identifies this computer to the server, so signing in again reuses its machine instead of adding one.
// It's a hash of the OS's hardware or install id, so the id itself never leaves the computer. Where there's none, a
// random key is kept in the config dir.
func machineKey() string {
	id := hardwareID()
	if id == "" {
		path := filepath.Join(configDir(), "machine_key")
		if b, err := os.ReadFile(path); err == nil && len(strings.TrimSpace(string(b))) >= 16 {
			return strings.TrimSpace(string(b))
		}
		id = randomBase62(32)
		if os.MkdirAll(configDir(), 0o700) == nil {
			_ = os.WriteFile(path, []byte(id+"\n"), 0o600)
		}
		return id
	}
	return machineKeyOf(id)
}

// machineKeyOf is the key for a hardware id. The desktop app makes the same one (apps/desktop/src-tauri/src/lib.rs:
// machine_key_of), which is how the server knows its sign-in and this computer are one; change both or neither.
func machineKeyOf(id string) string {
	sum := sha256.Sum256([]byte("agent-ping machine key\x00" + id))
	return hex.EncodeToString(sum[:])
}

var (
	ioPlatformUUID = regexp.MustCompile(`"IOPlatformUUID" = "([^"]+)"`)
	machineGUID    = regexp.MustCompile(`MachineGuid\s+REG_SZ\s+(\S+)`)
)

func hardwareID() string {
	switch runtime.GOOS {
	case "darwin":
		out, err := exec.Command("ioreg", "-rd1", "-c", "IOPlatformExpertDevice").Output()
		if m := ioPlatformUUID.FindSubmatch(out); err == nil && m != nil {
			return string(m[1])
		}
	case "windows":
		out, err := exec.Command("reg", "query", `HKLM\SOFTWARE\Microsoft\Cryptography`, "/v", "MachineGuid").Output()
		if m := machineGUID.FindSubmatch(out); err == nil && m != nil {
			return string(m[1])
		}
	default:
		for _, p := range []string{"/etc/machine-id", "/var/lib/dbus/machine-id"} {
			if b, err := os.ReadFile(p); err == nil && len(strings.TrimSpace(string(b))) > 0 {
				return strings.TrimSpace(string(b))
			}
		}
	}
	return ""
}

const base62 = "0123456789ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz"

func randomBase62(n int) string {
	b := make([]byte, n)
	max := big.NewInt(int64(len(base62)))
	for i := range b {
		v, _ := rand.Int(rand.Reader, max)
		b[i] = base62[v.Int64()]
	}
	return string(b)
}
