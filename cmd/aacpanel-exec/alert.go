package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"aacpanel/internal/session"
)

const (
	alertTimeout  = 10 * time.Second
	alertStdinMax = 64 << 10
	alertUsage    = "usage: aacpanel-exec alert --source <name> --level critical|warning [--link https://...] <text|->"
)

func runAlert(args []string, in io.Reader, out, stderr io.Writer) int {
	if len(args) == 0 {
		fmt.Fprintln(stderr, alertUsage)
		return 2
	}
	flags := flag.NewFlagSet("alert", flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	source := flags.String("source", "", "source name")
	level := flags.String("level", "", "severity: critical or warning")
	link := flags.String("link", "", "optional https:// link opened on tap")
	if err := flags.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			fmt.Fprintln(stderr, alertUsage)
			flags.SetOutput(stderr)
			flags.PrintDefaults()
			return 2
		}
		fmt.Fprintln(stderr, singleLine(err.Error()))
		return 2
	}
	seen := map[string]bool{}
	flags.Visit(func(f *flag.Flag) { seen[f.Name] = true })
	if !seen["source"] || !seen["level"] || flags.NArg() != 1 {
		fmt.Fprintln(stderr, alertUsage)
		return 2
	}

	body := flags.Arg(0)
	if body == "-" {
		raw, err := io.ReadAll(io.LimitReader(in, alertStdinMax))
		if err != nil {
			fmt.Fprintln(stderr, "read stdin: "+singleLine(err.Error()))
			return 1
		}
		body = string(raw)
	}

	payload, err := json.Marshal(struct {
		Source string `json:"source"`
		Level  string `json:"level"`
		Body   string `json:"body"`
		Link   string `json:"link,omitempty"`
	}{
		Source: *source,
		Level:  *level,
		Body:   body,
		Link:   *link,
	})
	if err != nil {
		fmt.Fprintln(stderr, singleLine(err.Error()))
		return 2
	}

	ctx, cancel := context.WithTimeout(context.Background(), alertTimeout)
	defer cancel()
	url := strings.TrimRight(session.PanelURL(), "/") + "/api/service-alerts"
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewReader(payload))
	if err != nil {
		fmt.Fprintln(stderr, singleLine(err.Error()))
		return 1
	}
	req.Header.Set("Content-Type", "application/json")

	client := &http.Client{Timeout: alertTimeout}
	resp, err := client.Do(req)
	if err != nil {
		fmt.Fprintln(stderr, "the panel did not answer: "+singleLine(err.Error()))
		return 1
	}
	defer resp.Body.Close()

	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 4<<10))
	if resp.StatusCode == http.StatusOK || resp.StatusCode == http.StatusCreated {
		var reply struct {
			ID int64 `json:"id"`
		}
		if err := json.Unmarshal(raw, &reply); err != nil || reply.ID <= 0 {
			fmt.Fprintln(stderr, "the panel returned an unexpected alert reply")
			return 1
		}
		fmt.Fprintln(out, reply.ID)
		return 0
	}

	reason := singleLine(string(raw))
	if reason == "" {
		reason = resp.Status
	}
	fmt.Fprintln(stderr, reason)
	if resp.StatusCode == http.StatusBadRequest || resp.StatusCode == http.StatusRequestEntityTooLarge {
		return 2
	}
	return 1
}

func singleLine(s string) string {
	return strings.Join(strings.Fields(s), " ")
}
