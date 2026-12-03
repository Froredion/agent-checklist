package main

import (
	"bufio"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/url"
	"os"
	"os/exec"
	"runtime"
	"strings"
	"time"
)

// login is the device-code flow (docs/PLAN.md §5, like `gh auth login`): get a code, have the human approve it at
// /activate, then poll for this computer's machine token. The token is made here and sent with each poll, so a
// poll whose reply is lost can simply be repeated.
func login(args []string) error {
	fs := flag.NewFlagSet("login", flag.ExitOnError)
	name := fs.String("name", "", "name for this computer (default: its computer name)")
	email := fs.String("email", "", "your Agent Checklist email, to approve from the app on your phone")
	pair := fs.String("pair", "", "the code in a link from the Agent Checklist app; connects without asking for approval")
	fs.Parse(args)

	cfg := loadConfig()
	if *email == "" {
		*email = cfg.Email
	}
	askEmail := func() {
		if *email == "" && isTerminal(os.Stdin) {
			fmt.Print("Your Agent Checklist email, to approve from a notification on your phone (Enter to use a QR code instead): ")
			line, _ := bufio.NewReader(os.Stdin).ReadString('\n')
			*email = strings.TrimSpace(line)
		}
	}
	if *pair == "" {
		askEmail()
	}
	hostname := *name
	if hostname == "" {
		hostname = computerName()
	}

	var code deviceCode
	start := func(pairCode string) error {
		code = deviceCode{}
		st, err := post(cfg, "", "/v1/device/code", map[string]string{
			"platform": runtime.GOOS, "hostname": hostname, "machine_key": machineKey(), "email": *email,
			"pair_code": pairCode,
		}, &code)
		if err != nil {
			return fmt.Errorf("couldn't reach %s: %w", cfg.URL, err)
		}
		if st == 429 {
			return errors.New("too many sign-ins from this network; wait a minute and run this again")
		}
		if st != 200 || code.DeviceCode == "" {
			return fmt.Errorf("couldn't start sign-in (%d %s)", st, code.Error)
		}
		return nil
	}
	if *pair != "" {
		ok, err := confirmPairing(cfg, *pair, os.Stdin)
		if err != nil {
			return err
		}
		if !ok {
			*pair = "" // expired, used or wrong: approving by hand still works
			fmt.Println("That link has expired or was already used, so this computer needs approving instead.")
			askEmail()
		}
	}
	if err := start(*pair); err != nil {
		return err
	}
	// Spent between asking and now: same way out.
	if *pair != "" && !code.Paired {
		fmt.Println("That link has expired or was already used, so this computer needs approving instead.")
		askEmail()
		if err := start(""); err != nil {
			return err
		}
	}

	if code.Paired {
		if code.Email != "" {
			*email = code.Email
		}
	} else {
		showApproval(code, *email != "")
	}
	if !code.Paired {
		fmt.Println("Waiting for you to approve this computer...")
	}

	token := "pb_m_" + randomBase62(43)
	interval := time.Duration(max(code.Interval, 1)) * time.Second
	deadline := time.Now().Add(time.Duration(code.ExpiresIn) * time.Second)
	for first := true; time.Now().Before(deadline); first = false {
		if !first || !code.Paired { // a paired computer is already approved
			time.Sleep(interval)
		}
		var tok struct {
			AccessToken string `json:"access_token"`
			MachineID   string `json:"machine_id"`
			MachineName string `json:"machine_name"`
			apiError
		}
		st, err := post(cfg, "", "/v1/device/token", map[string]string{"device_code": code.DeviceCode, "token": token}, &tok)
		if os.Getenv("AGENTPING_DEBUG") != "" {
			fmt.Fprintf(os.Stderr, "poll: %d %q %v\n", st, tok.Error, err)
		}
		if err != nil {
			continue // a network blip while waiting; try again
		}
		switch {
		case st == 200 && tok.AccessToken != "":
			// Remote prompts were turned on for whoever this computer was connected as. The server gives the same
			// computer the same id when the same account signs in again, so another id means another account (or a
			// computer removed there and added again): the choice doesn't carry over.
			remoteOff := cfg.RemotePrompts && tok.MachineID != cfg.MachineID
			if remoteOff {
				cfg.RemotePrompts = false
			}
			cfg.MachineID, cfg.MachineName = tok.MachineID, tok.MachineName
			if *email != "" {
				cfg.Email = *email
			}
			where, err := saveToken(&cfg, tok.AccessToken)
			if err != nil {
				return fmt.Errorf("signed in, but couldn't save the token: %w", err)
			}
			if err := saveConfig(cfg); err != nil {
				return err
			}
			if code.Paired && code.Email != "" {
				fmt.Printf("✓ Connected as %q to the account %s. Token saved in %s.\n", tok.MachineName, code.Email, where)
			} else {
				fmt.Printf("✓ Connected as %q. Token saved in %s.\n", tok.MachineName, where)
			}
			if remoteOff {
				fmt.Println("! Remote prompts were on for the account this computer was connected to before, and are off now.")
				fmt.Println("  To let this account's app start sessions here: agentping config set remote-prompts on")
			}
			fmt.Println("Next: agentping install")
			return nil
		case tok.Error == "authorization_pending":
		case tok.Error == "slow_down" || st == 429:
			interval += 5 * time.Second
		case tok.Error == "access_denied":
			return errors.New("the request was denied in the browser")
		case tok.Error == "expired_token":
			return errors.New("the code expired or was already used; run agentping login again")
		default:
			return fmt.Errorf("sign-in failed (%d %s); run agentping login again", st, tok.Error)
		}
	}
	return errors.New("the code expired; run agentping login again")
}

// showApproval tells the human how to approve this computer. A QR code comes first where one can be drawn, and then no
// browser opens by itself, because the browser would cover the code.
func showApproval(code deviceCode, notified bool) {
	scannable := canDrawQR()
	if scannable {
		fmt.Print("Scan this with your phone's camera to approve this computer:\n\n")
		scannable = printQR(os.Stdout, code.VerificationURIComplete)
		fmt.Println()
	}
	switch {
	case notified:
		fmt.Printf("Or tap the notification in the Agent Checklist app if it shows this code:\n\n    %s\n\n"+
			"No phone? Open %s and enter the code.\n", code.UserCode, code.VerificationURI)
	case scannable:
		fmt.Printf("No phone? Open %s\nCheck that it shows this code:\n\n    %s\n\n",
			code.VerificationURIComplete, code.UserCode)
	default:
		fmt.Printf("Open %s and enter this code:\n\n    %s\n\n", code.VerificationURI, code.UserCode)
		if openBrowser(code.VerificationURIComplete) == nil {
			fmt.Println("(opened it in your browser)")
		}
	}
}

// confirmPairing names the account a pairing link belongs to and asks before spending it, because the link could have
// come from anyone, and whoever made it would receive this computer's alerts. The answer false means the link is no
// good; answering no is an error, so install stops there. A piped stdin can answer, but with nothing to read it's a no.
func confirmPairing(cfg Config, code string, in io.Reader) (bool, error) {
	var preview struct {
		Email string `json:"email"`
		apiError
	}
	st, err := post(cfg, "", "/v1/pair/preview", map[string]string{"pair_code": code}, &preview)
	if err != nil {
		return false, fmt.Errorf("couldn't reach %s: %w", cfg.URL, err)
	}
	if st == 429 {
		return false, errors.New("too many tries; wait a minute and run this again")
	}
	if st != 200 || preview.Email == "" {
		return false, nil
	}
	fmt.Printf("This link connects this computer to the Agent Checklist account:\n\n    %s\n\n"+
		"Its alerts, with session titles and the commands waiting for approval, will go to that account.\n"+
		"Is this your account? [y/N] ", preview.Email)
	line, _ := bufio.NewReader(in).ReadString('\n')
	if !isYes(line) {
		return false, errors.New("not connected. If someone sent you this link, it was for their account")
	}
	return true, nil
}

func isYes(line string) bool {
	answer := strings.ToLower(strings.TrimSpace(line))
	return answer == "y" || answer == "yes"
}

type deviceCode struct {
	DeviceCode              string `json:"device_code"`
	UserCode                string `json:"user_code"`
	VerificationURI         string `json:"verification_uri"`
	VerificationURIComplete string `json:"verification_uri_complete"`
	ExpiresIn               int    `json:"expires_in"`
	Interval                int    `json:"interval"`
	Paired                  bool   `json:"paired"`
	Email                   string `json:"email"`
	apiError
}

func logout() error {
	cfg := loadConfig()
	if err := deleteToken(); err != nil {
		return err
	}
	name := cfg.MachineName
	cfg.MachineID, cfg.MachineName, cfg.TokenInFile = "", "", false
	if err := saveConfig(cfg); err != nil {
		return err
	}
	if name != "" {
		fmt.Printf("✓ Forgot the token for %q. Remove the computer in the Agent Checklist app to revoke it.\n", name)
	} else {
		fmt.Println("✓ Logged out.")
	}
	return nil
}

// computerName is the name people know the machine by: "Erickson's MacBook Pro" on a Mac, else the hostname.
func computerName() string {
	if runtime.GOOS == "darwin" {
		if out, err := exec.Command("scutil", "--get", "ComputerName").Output(); err == nil {
			if n := strings.TrimSpace(string(out)); n != "" {
				return n
			}
		}
	}
	h, _ := os.Hostname()
	return strings.TrimSuffix(h, ".local")
}

// openBrowser opens a web page. The address comes from the server, so anything that isn't http(s) is refused: the
// system's opener would otherwise run a file or start another app for it.
func openBrowser(url string) error {
	if os.Getenv("AGENTPING_NO_BROWSER") != "" {
		return errors.New("browser disabled")
	}
	if !webURL(url) {
		return errors.New("not a web address")
	}
	switch runtime.GOOS {
	case "darwin":
		return exec.Command("open", url).Start()
	case "windows":
		return exec.Command("rundll32", "url.dll,FileProtocolHandler", url).Start()
	default:
		if os.Getenv("DISPLAY") == "" && os.Getenv("WAYLAND_DISPLAY") == "" {
			return errors.New("no display")
		}
		return exec.Command("xdg-open", url).Start()
	}
}

// webURL reports whether s is a plain http(s) address with a host and nothing a shell or opener could read as an option.
func webURL(s string) bool {
	u, err := url.Parse(s)
	if err != nil || u.Host == "" || (u.Scheme != "https" && u.Scheme != "http") {
		return false
	}
	return !strings.ContainsAny(s, " \t\r\n\"'`")
}
