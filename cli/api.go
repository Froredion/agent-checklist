package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"time"
)

// Hooks and flush send in the background and retry later, so they give up fast; commands a person is waiting on
// (login, install, test) set a longer timeout in main.
var client = &http.Client{Timeout: 5 * time.Second}

// post sends a JSON body to the Worker and decodes the JSON reply into out (if non-nil).
func post(cfg Config, token, path string, body any, out any) (int, error) {
	b, err := json.Marshal(body)
	if err != nil {
		return 0, err
	}
	req, err := http.NewRequest("POST", cfg.URL+path, bytes.NewReader(b))
	if err != nil {
		return 0, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("User-Agent", "agentping/"+version)
	// This CLI keeps a live updates socket (live.go), so it polls rarely. The server answers polls from CLIs without this
	// header with nothing, so old ones stop costing database requests (services/api/src/live.ts).
	req.Header.Set(liveHeader, "1")
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	if path == "/v1/events" && checklistEnabled(cfg) {
		req.Header.Set(checklistHeader, "local")
		req.Header.Set(checklistReviewHeader, checklistReviewAbilities)
	}
	res, err := client.Do(req)
	if err != nil {
		return 0, err
	}
	defer res.Body.Close()
	data, _ := io.ReadAll(io.LimitReader(res.Body, 1<<20))
	if out != nil && len(data) > 0 {
		if err := json.Unmarshal(data, out); err != nil {
			return res.StatusCode, fmt.Errorf("unexpected reply (%d) from %s", res.StatusCode, path)
		}
	}
	return res.StatusCode, nil
}

// apiError is the Worker's {"error": "..."} body.
type apiError struct {
	Error string `json:"error"`
}
