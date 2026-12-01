package main

import (
	"crypto/ed25519"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// A release is described by SHA256SUMS, signed with our release key in SHA256SUMS.sig (docs/PLAN.md §5). The key isn't
// on the site, so someone who takes over agent-ping.com can't make a release this CLI accepts, on any platform. Besides
// the checksums the file carries the release's version and serial, a number that only goes up:
//
//	# version 522f452
//	# serial 1793947851
//
// Those lines mean nothing to the install scripts and to older CLIs, which only read lines of two fields.

// The public half of ~/.config/agent-ping-release/release-signing.key. Tests set their own with -ldflags.
var releasePublicKey = "zR9c77reDZskuyeeQeSKxf24KISEROrRg/eCkgcijQQ="

// The serial of this build, set by release.sh. Only a higher one installs, so old signed releases can't be served again
// to bring back what a later one fixed. To roll back, release the older code again: it gets a new serial.
var releaseSerial = ""

var (
	manifestVersion = regexp.MustCompile(`^# version (\S+)$`)
	manifestSerial  = regexp.MustCompile(`^# serial (\d{1,18})$`)
)

type releaseManifest struct {
	version string
	serial  int64
	sums    map[string]string // file name to lowercase sha256
}

func fetchSmall(url string, limit int64) ([]byte, error) {
	req, err := http.NewRequest("GET", url, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", "agentping/"+version)
	res, err := (&http.Client{Timeout: 20 * time.Second}).Do(req)
	if err != nil {
		return nil, err
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("couldn't read %s (%s)", url, res.Status)
	}
	return io.ReadAll(io.LimitReader(res.Body, limit))
}

// fetchManifest reads base/SHA256SUMS and returns it only if our key signed those exact bytes.
func fetchManifest(base string) (*releaseManifest, error) {
	data, err := fetchSmall(base+"/SHA256SUMS", 64*1024)
	if err != nil {
		return nil, err
	}
	sig, err := fetchSmall(base+"/SHA256SUMS.sig", 1024)
	if err != nil {
		return nil, err
	}
	if err := checkManifestSignature(data, sig); err != nil {
		return nil, err
	}
	return parseManifest(data), nil
}

func checkManifestSignature(data, sig []byte) error {
	pub, err := base64.StdEncoding.DecodeString(releasePublicKey)
	if err != nil || len(pub) != ed25519.PublicKeySize {
		return errors.New("this build has no release key")
	}
	raw, err := base64.StdEncoding.DecodeString(strings.TrimSpace(string(sig)))
	if err != nil || !ed25519.Verify(pub, data, raw) {
		return errors.New("the release isn't signed with our key; not installing")
	}
	return nil
}

func parseManifest(data []byte) *releaseManifest {
	m := &releaseManifest{sums: map[string]string{}}
	for _, line := range strings.Split(string(data), "\n") {
		line = strings.TrimRight(line, "\r")
		if v := manifestVersion.FindStringSubmatch(line); v != nil {
			m.version = v[1]
		} else if v := manifestSerial.FindStringSubmatch(line); v != nil {
			m.serial, _ = strconv.ParseInt(v[1], 10, 64)
		} else if f := strings.Fields(line); len(f) == 2 {
			m.sums[strings.TrimPrefix(f[1], "*")] = strings.ToLower(f[0])
		}
	}
	return m
}

func currentSerial() int64 {
	n, _ := strconv.ParseInt(releaseSerial, 10, 64)
	return n
}
