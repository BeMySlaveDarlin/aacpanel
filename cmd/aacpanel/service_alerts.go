package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"aacpanel/internal/notify"
	"aacpanel/internal/store"
)

const (
	serviceAlertBodyMax = 1000
	serviceAlertLinkMax = 500
	serviceAlertReqMax  = 16 << 10
	serviceAlertHourCap = 60
)

var serviceSourceRE = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,63}$`)

type serviceAlertReq struct {
	Source string `json:"source"`
	Level  string `json:"level"`
	Body   string `json:"body"`
	Link   string `json:"link,omitempty"`
}

func validateServiceAlert(raw serviceAlertReq) (store.ServiceAlertInput, error) {
	if !serviceSourceRE.MatchString(raw.Source) {
		return store.ServiceAlertInput{}, errors.New("source must match [A-Za-z0-9][A-Za-z0-9._-]{0,63}")
	}
	if raw.Level != "warning" && raw.Level != "critical" {
		return store.ServiceAlertInput{}, errors.New("level must be critical or warning")
	}
	var b strings.Builder
	b.Grow(len(raw.Body))
	for _, r := range raw.Body {
		if r != '\n' && unicode.IsControl(r) {
			continue
		}
		b.WriteRune(r)
	}
	body := strings.TrimSpace(b.String())
	if body == "" {
		return store.ServiceAlertInput{}, errors.New("text must not be empty")
	}
	if utf8.RuneCountInString(body) > serviceAlertBodyMax {
		return store.ServiceAlertInput{}, fmt.Errorf("text exceeds the %d-character limit", serviceAlertBodyMax)
	}
	link := strings.TrimSpace(raw.Link)
	if link != "" {
		if len(link) > serviceAlertLinkMax {
			return store.ServiceAlertInput{}, fmt.Errorf("link exceeds the %d-byte limit", serviceAlertLinkMax)
		}
		if !strings.HasPrefix(link, "https://") {
			return store.ServiceAlertInput{}, errors.New("link must start with https://")
		}
		for _, r := range link {
			if r <= 0x20 || r == 0x7f || unicode.IsControl(r) {
				return store.ServiceAlertInput{}, errors.New("link must not contain whitespace or control characters")
			}
		}
		u, err := url.Parse(link)
		if err != nil || u.Scheme != "https" || u.Host == "" || u.Hostname() == "" || u.User != nil {
			return store.ServiceAlertInput{}, errors.New("link must be an https:// URL with a host and no credentials")
		}
	}
	return store.ServiceAlertInput{Source: raw.Source, Level: raw.Level, Body: body, Link: link}, nil
}

func (s *Server) apiServiceAlertCreate(w http.ResponseWriter, r *http.Request) {
	var raw serviceAlertReq
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, serviceAlertReqMax))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&raw); err != nil {
		var maxErr *http.MaxBytesError
		if errors.As(err, &maxErr) {
			http.Error(w, "request body is too large", http.StatusRequestEntityTooLarge)
			return
		}
		http.Error(w, "invalid request body: "+err.Error(), http.StatusBadRequest)
		return
	}
	input, err := validateServiceAlert(raw)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	if s.db == nil {
		http.Error(w, "service alerts are unavailable: the database is not configured", http.StatusServiceUnavailable)
		return
	}
	id, err := s.db.RecordServiceAlert(r.Context(), input, serviceAlertHourCap)
	if errors.Is(err, store.ErrRateLimited) {
		http.Error(w, fmt.Sprintf("rate limit exceeded for source %s (%d per hour)", input.Source, serviceAlertHourCap), http.StatusTooManyRequests)
		return
	}
	if err != nil {
		log.Printf("service alerts: recording %s: %v", input.Source, err)
		http.Error(w, "service alerts are unavailable: the database did not accept the alert", http.StatusServiceUnavailable)
		return
	}
	// Send only after the row commits so a failed database write never produces a push.
	if s.push != nil {
		prefix, sev := "Warning", notify.Warning
		if input.Level == "critical" {
			prefix, sev = "Critical", notify.Critical
		}
		s.push.Send(notify.Message{
			Title:    prefix + " · " + input.Source,
			Body:     input.Body,
			Tag:      fmt.Sprintf("service:%d", id),
			Severity: sev,
			Kind:     notify.KindService,
			Source:   notify.Source{Service: input.Source, Name: input.Source},
			Link:     input.Link,
		})
	}
	writeStatusJSON(w, http.StatusCreated, map[string]any{"id": id})
}

func (s *Server) apiServiceAlertAck(w http.ResponseWriter, r *http.Request) {
	if s.db == nil {
		http.Error(w, "alerts are unavailable: the database is not configured", http.StatusServiceUnavailable)
		return
	}
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil || id <= 0 {
		http.Error(w, "a service alert id is required", http.StatusBadRequest)
		return
	}
	ok, err := s.db.AckServiceAlert(r.Context(), id)
	if err != nil {
		historyError(w, err)
		return
	}
	writeJSON(w, map[string]any{"acked": ok})
}
