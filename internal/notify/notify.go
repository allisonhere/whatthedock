// Package notify delivers short alerts (container problems, image updates,
// auto-update results) to ntfy, a generic JSON webhook, and the desktop.
package notify

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os/exec"
	"strings"
	"time"
)

type Priority int

const (
	Normal Priority = iota
	High
)

// Message is one alert. Kind is a machine-readable category ("problem",
// "update", "autoupdate", "test") passed through to webhooks.
type Message struct {
	Title, Body string
	Priority    Priority
	Tags        []string
	Kind        string
}

// Config selects the channels. Empty fields are disabled.
type Config struct {
	NtfyURL    string // full topic URL, e.g. https://ntfy.sh/my-topic
	NtfyToken  string // optional access token
	WebhookURL string
	Desktop    bool
}

type Sender interface {
	Send(context.Context, Message) error
}

// Multi fans a message out to every configured channel.
type Multi struct{ senders []Sender }

func (m Multi) Enabled() bool { return len(m.senders) > 0 }

// Send delivers to every channel and joins their errors, so one broken
// channel doesn't silence the others.
func (m Multi) Send(ctx context.Context, msg Message) error {
	var errs []error
	for _, s := range m.senders {
		if err := s.Send(ctx, msg); err != nil {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}

var client = &http.Client{Timeout: 10 * time.Second}

// New validates cfg and builds the channel set.
func New(cfg Config) (Multi, error) {
	var m Multi
	if raw := strings.TrimSpace(cfg.NtfyURL); raw != "" {
		n, err := newNtfy(raw, strings.TrimSpace(cfg.NtfyToken))
		if err != nil {
			return Multi{}, err
		}
		m.senders = append(m.senders, n)
	}
	if raw := strings.TrimSpace(cfg.WebhookURL); raw != "" {
		u, err := httpURL(raw)
		if err != nil {
			return Multi{}, fmt.Errorf("webhook URL: %w", err)
		}
		m.senders = append(m.senders, webhook{url: u.String()})
	}
	if cfg.Desktop {
		m.senders = append(m.senders, desktop{run: runCommand})
	}
	return m, nil
}

func httpURL(raw string) (*url.URL, error) {
	u, err := url.Parse(raw)
	if err != nil {
		return nil, withoutURL(err)
	}
	if (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return nil, errors.New("must be an http(s) URL")
	}
	return u, nil
}

// withoutURL drops the URL that net/url and net/http put in their errors. A
// webhook URL or ntfy topic is a secret, and these errors get logged.
func withoutURL(err error) error {
	var urlErr *url.Error
	if errors.As(err, &urlErr) {
		return urlErr.Err
	}
	return err
}

type ntfy struct{ server, topic, token string }

func newNtfy(raw, token string) (ntfy, error) {
	u, err := httpURL(raw)
	if err != nil {
		return ntfy{}, fmt.Errorf("ntfy URL: %w", err)
	}
	path := strings.TrimRight(u.Path, "/")
	slash := strings.LastIndex(path, "/")
	topic := path[slash+1:]
	if topic == "" {
		return ntfy{}, errors.New("ntfy URL needs a topic, like https://ntfy.sh/my-topic")
	}
	u.Path = path[:slash] + "/"
	u.RawQuery, u.Fragment = "", ""
	return ntfy{server: u.String(), topic: topic, token: token}, nil
}

// Send uses ntfy's JSON publishing (POST to the server root) so titles and
// bodies can carry any UTF-8, which header-based publishing can't.
func (n ntfy) Send(ctx context.Context, msg Message) error {
	priority := 3
	if msg.Priority == High {
		priority = 4
	}
	payload := map[string]any{"topic": n.topic, "title": msg.Title, "message": msg.Body, "priority": priority}
	if len(msg.Tags) > 0 {
		payload["tags"] = msg.Tags
	}
	headers := map[string]string{}
	if n.token != "" {
		headers["Authorization"] = "Bearer " + n.token
	}
	return postJSON(ctx, "ntfy", n.server, payload, headers)
}

type webhook struct{ url string }

// Send posts one JSON object whose fields cover the common receivers
// without per-service configuration: Gotify (title/message/priority),
// Slack and Mattermost (text), Discord (content), and anything custom
// (kind, tags).
func (w webhook) Send(ctx context.Context, msg Message) error {
	priority := 5
	if msg.Priority == High {
		priority = 8
	}
	line := msg.Title
	if msg.Body != "" {
		line += ": " + msg.Body
	}
	payload := map[string]any{
		"title": msg.Title, "message": msg.Body, "priority": priority,
		"text": line, "content": line, "kind": msg.Kind, "tags": msg.Tags,
	}
	return postJSON(ctx, "webhook", w.url, payload, nil)
}

func postJSON(ctx context.Context, channel, target string, payload any, headers map[string]string) error {
	data, err := json.Marshal(payload)
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, target, bytes.NewReader(data))
	if err != nil {
		return fmt.Errorf("%s: %w", channel, withoutURL(err))
	}
	req.Header.Set("Content-Type", "application/json")
	for key, value := range headers {
		req.Header.Set(key, value)
	}
	resp, err := client.Do(req)
	if err != nil {
		return fmt.Errorf("%s: %w", channel, withoutURL(err))
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 64<<10))
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		return fmt.Errorf("%s: server answered %s", channel, resp.Status)
	}
	return nil
}

type desktop struct {
	run func(ctx context.Context, name string, args ...string) error
}

func (d desktop) Send(ctx context.Context, msg Message) error {
	urgency := "normal"
	if msg.Priority == High {
		urgency = "critical"
	}
	if err := d.run(ctx, "notify-send", "--app-name=WhatTheDock", "--urgency="+urgency, "--", msg.Title, msg.Body); err != nil {
		return fmt.Errorf("desktop: %w", err)
	}
	return nil
}

func runCommand(ctx context.Context, name string, args ...string) error {
	return exec.CommandContext(ctx, name, args...).Run()
}
