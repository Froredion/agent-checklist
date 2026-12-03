package main

import (
	"errors"
	"fmt"
	"net/url"
	"regexp"
	"sort"
	"strings"
)

// Open in an app (docs/PLAN.md §3): an alert's link is a web address, because phones and email have to open it. A
// computer may have an app that shows the same pages, like a panel's own Mac app. `agentping config set open-in-app
// https://panel.example vmpanel://` makes links under that address open there on this computer instead of in the
// browser: https://panel.example/m/1/session/2 becomes vmpanel://m/1/session/2. It changes only what this computer
// opens; the alert everyone else gets keeps its web address.

const openInAppUsage = "set open-in-app WEB_ADDRESS APP_LINK | unset open-in-app [WEB_ADDRESS]"

var appLinkPrefix = regexp.MustCompile(`^[a-z][a-z0-9+.-]*://([^\s"'<>]*/)?$`)

// appLink is where link opens on this computer: the app's own link when its address is one set with open-in-app
// (the longest match wins), else link as it came.
func appLink(cfg Config, link string) string {
	best := ""
	for web := range cfg.OpenInApp {
		if len(web) <= len(best) || !strings.HasPrefix(link, web) {
			continue
		}
		// https://panel.example must not match https://panel.example.evil.com or a longer first path segment.
		if rest := link[len(web):]; rest == "" || strings.ContainsRune("/?#", rune(rest[0])) {
			best = web
		}
	}
	if best == "" {
		return link
	}
	out := cfg.OpenInApp[best] + strings.TrimPrefix(link[len(best):], "/")
	if !validSessionLink(out) {
		return link
	}
	return out
}

// checkOpenInApp tidies and checks a pair before it's saved.
func checkOpenInApp(web, app string) (string, string, error) {
	u, err := url.Parse(web)
	if err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Host == "" || u.RawQuery != "" || u.Fragment != "" ||
		u.User != nil {
		return "", "", fmt.Errorf("%q isn't a web address: use https://your-panel.example, with no ? or #", web)
	}
	web = strings.TrimRight(web, "/")
	scheme, _, _ := strings.Cut(app, ":")
	if !appLinkPrefix.MatchString(app) || scheme == "http" || scheme == "https" || refusedSchemes[scheme] {
		return "", "", fmt.Errorf("%q isn't an app's link: use its scheme, ending in /, like vmpanel://", app)
	}
	if !validSessionLink(app + "m/1/session/8f2c1d0e-0000-4000-8000-000000000000") {
		return "", "", fmt.Errorf("%q isn't a link this computer would open", app)
	}
	return web, app, nil
}

// openInAppCommand handles what comes after `config set open-in-app` or `config unset open-in-app`.
func openInAppCommand(cfg Config, set bool, args []string) error {
	switch {
	case set && len(args) == 2:
		web, app, err := checkOpenInApp(args[0], args[1])
		if err != nil {
			return err
		}
		if cfg.OpenInApp == nil {
			cfg.OpenInApp = map[string]string{}
		}
		cfg.OpenInApp[web] = app
		if err := saveConfig(cfg); err != nil {
			return err
		}
		fmt.Printf("✓ On this computer, links under %s open as %s…\n", web, app)
	case !set && len(args) == 1:
		web := strings.TrimRight(args[0], "/")
		if _, ok := cfg.OpenInApp[web]; !ok {
			return fmt.Errorf("no open-in-app is set for %s", web)
		}
		delete(cfg.OpenInApp, web)
		if err := saveConfig(cfg); err != nil {
			return err
		}
		fmt.Printf("✓ Links under %s open in the browser again.\n", web)
	case !set && len(args) == 0:
		cfg.OpenInApp = nil
		if err := saveConfig(cfg); err != nil {
			return err
		}
		fmt.Println("✓ Every link opens in the browser again.")
	default:
		return errors.New("usage: agentping config [" + openInAppUsage + "]")
	}
	return nil
}

// printOpenInApp is its part of `agentping config`.
func printOpenInApp(cfg Config) {
	webs := make([]string, 0, len(cfg.OpenInApp))
	for web := range cfg.OpenInApp {
		webs = append(webs, web)
	}
	sort.Strings(webs)
	for _, web := range webs {
		fmt.Printf("open-in-app            %s → %s\n", web, cfg.OpenInApp[web])
	}
}

// appLinkCommand is `agentping app-link URL`: the Agent Checklist desktop app asks it where "Open session" goes here.
func appLinkCommand(args []string) error {
	if len(args) != 1 {
		return errors.New("usage: agentping app-link URL")
	}
	fmt.Println(appLink(loadConfig(), args[0]))
	return nil
}
