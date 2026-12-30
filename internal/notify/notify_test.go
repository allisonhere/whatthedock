package notify

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
)

type captured struct {
	path, auth, contentType string
	body                    map[string]any
}

func captureServer(t *testing.T, status int) (*httptest.Server, func() []captured) {
	t.Helper()
	var mu sync.Mutex
	var got []captured
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		c := captured{path: r.URL.Path, auth: r.Header.Get("Authorization"), contentType: r.Header.Get("Content-Type")}
		_ = json.Unmarshal(raw, &c.body)
		mu.Lock()
		got = append(got, c)
		mu.Unlock()
		w.WriteHeader(status)
	}))
	t.Cleanup(srv.Close)
	return srv, func() []captured {
		mu.Lock()
		defer mu.Unlock()
		return append([]captured(nil), got...)
	}
}

func TestNtfyPublishesJSONToServerRootWithTopic(t *testing.T) {
	srv, got := captureServer(t, http.StatusOK)
	sender, err := New(Config{NtfyURL: srv.URL + "/prefix/my-topic", NtfyToken: "tk_secret"})
	if err != nil {
		t.Fatal(err)
	}
	msg := Message{Title: "radarr died ☠", Body: "exit code 137", Priority: High, Tags: []string{"warning"}}
	if err := sender.Send(context.Background(), msg); err != nil {
		t.Fatal(err)
	}
	reqs := got()
	if len(reqs) != 1 {
		t.Fatalf("requests = %d, want 1", len(reqs))
	}
	r := reqs[0]
	if r.path != "/prefix" && r.path != "/prefix/" {
		t.Fatalf("path = %q, want the server root without the topic", r.path)
	}
	if r.auth != "Bearer tk_secret" {
		t.Fatalf("auth = %q", r.auth)
	}
	if r.body["topic"] != "my-topic" || r.body["title"] != msg.Title || r.body["message"] != msg.Body {
		t.Fatalf("body = %v", r.body)
	}
	if r.body["priority"] != float64(4) {
		t.Fatalf("priority = %v, want 4 for High", r.body["priority"])
	}
}

func TestWebhookPayloadServesCommonServices(t *testing.T) {
	srv, got := captureServer(t, http.StatusNoContent)
	sender, err := New(Config{WebhookURL: srv.URL + "/hook"})
	if err != nil {
		t.Fatal(err)
	}
	if err := sender.Send(context.Background(), Message{Title: "Update available", Body: "nginx 1.27 → 1.28", Kind: "update"}); err != nil {
		t.Fatal(err)
	}
	body := got()[0].body
	for _, key := range []string{"title", "message", "text", "content", "kind"} {
		if _, ok := body[key]; !ok {
			t.Fatalf("webhook body lacks %q: %v", key, body)
		}
	}
	if !strings.Contains(body["text"].(string), "Update available") || body["priority"] != float64(5) {
		t.Fatalf("body = %v", body)
	}
}

func TestSendReportsHTTPFailures(t *testing.T) {
	srv, _ := captureServer(t, http.StatusForbidden)
	sender, err := New(Config{WebhookURL: srv.URL})
	if err != nil {
		t.Fatal(err)
	}
	if err := sender.Send(context.Background(), Message{Title: "x"}); err == nil || !strings.Contains(err.Error(), "403") {
		t.Fatalf("err = %v, want a 403 failure", err)
	}
}

func TestNewValidatesURLs(t *testing.T) {
	for _, cfg := range []Config{{NtfyURL: "ntfy.sh/topic"}, {NtfyURL: "https://ntfy.sh/"}, {WebhookURL: "ftp://x/y"}} {
		if _, err := New(cfg); err == nil {
			t.Fatalf("New(%+v) accepted an invalid URL", cfg)
		}
	}
	sender, err := New(Config{})
	if err != nil || sender.Enabled() {
		t.Fatalf("empty config: enabled=%v err=%v, want disabled", sender.Enabled(), err)
	}
}

func TestDesktopUsesNotifySend(t *testing.T) {
	var args []string
	d := desktop{run: func(_ context.Context, name string, a ...string) error {
		args = append([]string{name}, a...)
		return nil
	}}
	if err := d.Send(context.Background(), Message{Title: "t", Body: "b", Priority: High}); err != nil {
		t.Fatal(err)
	}
	want := []string{"notify-send", "--app-name=WhatTheDock", "--urgency=critical", "--", "t", "b"}
	if strings.Join(args, "|") != strings.Join(want, "|") {
		t.Fatalf("args = %q, want %q", args, want)
	}
}

// The URL is the credential for Slack- and Discord-style webhooks and for
// ntfy topics, and these errors end up in the log.
func TestErrorsNeverContainTheURL(t *testing.T) {
	srv := httptest.NewServer(http.NotFoundHandler())
	srv.Close() // refuses connections from here on
	ctx := context.Background()
	errs := map[string]error{
		"webhook send":    webhook{url: srv.URL + "/s3cret"}.Send(ctx, Message{}),
		"ntfy send":       ntfy{server: srv.URL + "/s3cret/", topic: "t"}.Send(ctx, Message{}),
		"webhook request": webhook{url: "http://host/s3cret\x7f"}.Send(ctx, Message{}),
	}
	for name, cfg := range map[string]Config{
		"unparseable webhook": {WebhookURL: "https://host/s3cret\x7f"},
		"webhook scheme":      {WebhookURL: "ftp://host/s3cret"},
		"unparseable ntfy":    {NtfyURL: "https://host/s3cret\x7f"},
		"ntfy without topic":  {NtfyURL: "https://s3cret@host/"},
	} {
		_, errs[name] = New(cfg)
	}
	for name, err := range errs {
		if err == nil || strings.Contains(err.Error(), "s3cret") {
			t.Errorf("%s: err = %v, want an error without the URL", name, err)
		}
	}
}
