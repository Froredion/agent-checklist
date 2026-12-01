// releasekey makes and uses the key that signs SHA256SUMS (docs/PLAN.md §5). Installed CLIs carry the public half
// (releasePublicKey in manifest.go) and refuse a release it didn't sign.
//
//	go run ./tools/releasekey keygen KEYFILE              # writes KEYFILE (0600), prints the public key
//	go run ./tools/releasekey sign KEYFILE FILE PUBLICKEY # writes FILE.sig; refuses if the key isn't that public key's
package main

import (
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"fmt"
	"os"
	"strings"
)

func main() {
	if err := run(os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, "releasekey:", err)
		os.Exit(1)
	}
}

func run(args []string) error {
	switch {
	case len(args) == 2 && args[0] == "keygen":
		pub, priv, err := ed25519.GenerateKey(rand.Reader)
		if err != nil {
			return err
		}
		// O_EXCL: replacing this key would leave every installed CLI unable to update.
		f, err := os.OpenFile(args[1], os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
		if err != nil {
			return err
		}
		defer f.Close()
		if _, err := f.WriteString(base64.StdEncoding.EncodeToString(priv.Seed()) + "\n"); err != nil {
			return err
		}
		fmt.Println(base64.StdEncoding.EncodeToString(pub))
		return nil
	case len(args) == 4 && args[0] == "sign":
		b, err := os.ReadFile(args[1])
		if err != nil {
			return err
		}
		seed, err := base64.StdEncoding.DecodeString(strings.TrimSpace(string(b)))
		if err != nil || len(seed) != ed25519.SeedSize {
			return fmt.Errorf("%s isn't a release key", args[1])
		}
		priv := ed25519.NewKeyFromSeed(seed)
		pub := base64.StdEncoding.EncodeToString(priv.Public().(ed25519.PublicKey))
		if pub != args[3] {
			return fmt.Errorf("%s doesn't match the public key the CLI carries, so nothing could install this release", args[1])
		}
		data, err := os.ReadFile(args[2])
		if err != nil {
			return err
		}
		sig := base64.StdEncoding.EncodeToString(ed25519.Sign(priv, data))
		return os.WriteFile(args[2]+".sig", []byte(sig+"\n"), 0o644)
	}
	return fmt.Errorf("usage: releasekey keygen KEYFILE | sign KEYFILE FILE PUBLICKEY")
}
