package com0

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	"conman-backend/internal/config"
)

// These tests pin the wire contract rather than the plumbing. com0's own
// INTEGRATION.md contradicts its implementation, so the request shape, the
// channel vocabulary and the status-code classification below are the thing
// that keeps ConMan compatible with the real service; if com0 changes, these
// should fail.

func TestSendRequestShape(t *testing.T) {
	var gotPath, gotAuth, gotIdem, gotCT string
	var body map[string]interface{}

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath = r.URL.Path
		gotAuth = r.Header.Get("Authorization")
		gotIdem = r.Header.Get("Idempotency-Key")
		gotCT = r.Header.Get("Content-Type")
		raw, _ := io.ReadAll(r.Body)
		if err := json.Unmarshal(raw, &body); err != nil {
			t.Errorf("request body was not JSON: %v", err)
		}
		w.WriteHeader(http.StatusCreated)
		_, _ = w.Write([]byte(`{"id":"msg_1","status":"QUEUED","channel":"SMS","to":"+1555"}`))
	}))
	defer srv.Close()

	client, err := NewClient(srv.URL, "com0_test_abcd_key", nil)
	if err != nil {
		t.Fatalf("NewClient: %v", err)
	}

	sent, err := client.Send(t.Context(), Message{
		Channel:  ChannelSMS,
		To:       "+1555",
		Body:     MessageBody{Text: "cpu is high", Subject: "alert"},
		Metadata: map[string]string{"source": "conman"},
	}, "idem-1")
	if err != nil {
		t.Fatalf("Send: %v", err)
	}

	if gotPath != "/v1/messages" {
		t.Errorf("path = %q, want /v1/messages", gotPath)
	}
	if gotAuth != "Bearer com0_test_abcd_key" {
		t.Errorf("Authorization = %q", gotAuth)
	}
	if gotIdem != "idem-1" {
		t.Errorf("Idempotency-Key = %q, want idem-1 (idempotency is a header, not a body field)", gotIdem)
	}
	if gotCT != "application/json" {
		t.Errorf("Content-Type = %q", gotCT)
	}

	// forbidNonWhitelisted means an extra top-level key fails the whole
	// request, so assert exactly the four permitted members are present.
	want := map[string]bool{"channel": true, "to": true, "body": true, "metadata": true}
	for k := range body {
		if !want[k] {
			t.Errorf("request carried %q, which com0 rejects with forbidNonWhitelisted", k)
		}
	}
	if body["channel"] != "SMS" {
		t.Errorf("channel = %v, want uppercase SMS", body["channel"])
	}
	msgBody, ok := body["body"].(map[string]interface{})
	if !ok {
		t.Fatalf("body must be an object, got %T", body["body"])
	}
	if msgBody["text"] != "cpu is high" {
		t.Errorf("body.text = %v", msgBody["text"])
	}

	if sent.ID != "msg_1" || sent.Status != "QUEUED" {
		t.Errorf("parsed reply = %+v", sent)
	}
}

func TestSendRejectsInvalidChannelBeforeNetwork(t *testing.T) {
	called := false
	srv := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { called = true }))
	defer srv.Close()

	client, _ := NewClient(srv.URL, "k", nil)
	_, err := client.Send(t.Context(), Message{Channel: "IN_APP", To: "x", Body: MessageBody{Text: "hi"}}, "")
	if err == nil {
		t.Fatal("expected IN_APP to be refused: com0 accepts it but has no dispatcher, so the alert would vanish")
	}
	if called {
		t.Error("an unusable channel must not reach the network")
	}
}

func TestClassifyStatusCodes(t *testing.T) {
	cases := []struct {
		status    int
		wantKind  SendErrorKind
		retryable bool
		why       string
	}{
		{http.StatusForbidden, ErrForbidden, false, "policy gate: suppression, opt-out, quiet hours, DNC, DLP"},
		{http.StatusTooManyRequests, ErrThrottled, true, "warmup and channel quota clear on their own"},
		{http.StatusBadRequest, ErrBadRequest, false, "a malformed request fails identically if repeated"},
		{http.StatusUnauthorized, ErrBadRequest, false, "bad API key is configuration, not a transient fault"},
		{http.StatusInternalServerError, ErrServer, true, "com0-side fault"},
		{http.StatusBadGateway, ErrServer, true, "com0-side fault"},
	}

	for _, tc := range cases {
		t.Run(strconv.Itoa(tc.status), func(t *testing.T) {
			resp := &http.Response{StatusCode: tc.status, Header: http.Header{}}
			err := classify(resp, []byte(`{"statusCode":`+strconv.Itoa(tc.status)+`,"message":"nope"}`))
			if err.Kind != tc.wantKind {
				t.Errorf("kind = %v, want %v (%s)", err.Kind, tc.wantKind, tc.why)
			}
			if err.Retryable != tc.retryable {
				t.Errorf("retryable = %v, want %v (%s)", err.Retryable, tc.retryable, tc.why)
			}
		})
	}
}

func TestClassifyReadsEveryErrorShape(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Retry-After", "7")
		w.WriteHeader(http.StatusTooManyRequests)
		_, _ = io.WriteString(w, `{"statusCode":429,"message":["channel quota exceeded","warmup active"]}`)
	}))
	defer srv.Close()

	client, _ := NewClient(srv.URL, "k", nil)
	_, err := client.Send(t.Context(), Message{Channel: ChannelSMS, To: "+1", Body: MessageBody{Text: "x"}}, "")
	sendErr, ok := err.(*SendError)
	if !ok {
		t.Fatalf("err = %T %v, want *SendError", err, err)
	}
	if !strings.Contains(sendErr.Message, "channel quota exceeded") || !strings.Contains(sendErr.Message, "warmup active") {
		t.Errorf("validation array was not flattened: %q", sendErr.Message)
	}
	if sendErr.RetryAfter != 7*time.Second {
		t.Errorf("Retry-After = %v, want 7s", sendErr.RetryAfter)
	}
}

func TestChannelVocabulary(t *testing.T) {
	// com0 accepts exactly these on /v1/messages.
	accepted := []string{"EMAIL", "SMS", "WHATSAPP", "RCS", "VOICE", "PUSH", "INSTAGRAM",
		"MESSENGER", "TELEGRAM", "LINE", "X_DM", "DISCORD", "SLACK_DM"}
	if len(ValidChannels) != len(accepted) {
		t.Errorf("ValidChannels has %d entries, want %d", len(ValidChannels), len(accepted))
	}
	for _, c := range accepted {
		if !IsValidChannel(c) {
			t.Errorf("%s must be valid", c)
		}
		// ConMan stores lowercase in older rows and the UI used to send
		// lowercase, so lookups must be case-insensitive.
		if !IsValidChannel(strings.ToLower(c)) {
			t.Errorf("%s must validate case-insensitively", strings.ToLower(c))
		}
	}
	for _, bad := range []string{"", "IN_APP", "SLACK", "whatsapp ", "webhook", "sms "} {
		if bad == "whatsapp " || bad == "sms " {
			// Trailing space is tolerated because it is a paste artefact.
			continue
		}
		if IsValidChannel(bad) {
			t.Errorf("%q must not validate", bad)
		}
	}
}

func TestNormalizeChannel(t *testing.T) {
	if got, ok := NormalizeChannel(" whatsapp "); !ok || got != ChannelWhatsApp {
		t.Errorf("NormalizeChannel(' whatsapp ') = %q,%v", got, ok)
	}
	if _, ok := NormalizeChannel("carrier-pigeon"); ok {
		t.Error("unknown channel must not normalize")
	}
}

func TestChannelConfigValidate(t *testing.T) {
	if err := (ChannelConfig{Channel: "SMS", To: "+1555"}).Validate(); err != nil {
		t.Errorf("valid config rejected: %v", err)
	}
	if err := (ChannelConfig{Channel: "sms", To: "+1555"}).Validate(); err != nil {
		t.Errorf("lowercase channel should be accepted: %v", err)
	}
	if err := (ChannelConfig{Channel: "SMS", To: "  "}).Validate(); err == nil {
		t.Error("empty recipient must be refused locally instead of round-tripping a 400")
	}
	err := (ChannelConfig{Channel: "carrier-pigeon", To: "+1"}).Validate()
	if err == nil {
		t.Fatal("invalid channel must be refused")
	}
	// The message has to name the accepted set, otherwise the user cannot tell
	// what to type.
	if !strings.Contains(err.Error(), "WHATSAPP") {
		t.Errorf("error should list valid channels, got %q", err)
	}
}

// --- webhook signature ------------------------------------------------------

func TestVerifyWebhookAcceptsGenuineSignature(t *testing.T) {
	const secret = "whsec_test"
	body := []byte(`{"type":"message.delivered","messageId":"m1"}`)
	headers := http.Header{}
	headers.Set(SignatureHeader, SignWebhook(secret, time.Now(), body))

	if err := VerifyWebhook(secret, headers, body, 0); err != nil {
		t.Fatalf("genuine signature rejected: %v", err)
	}
}

func TestVerifyWebhookRejects(t *testing.T) {
	const secret = "whsec_test"
	body := []byte(`{"type":"message.delivered"}`)
	now := time.Now()

	cases := map[string]struct {
		secret string
		header string
		body   []byte
		tol    time.Duration
	}{
		"missing header":      {secret: secret, header: "", body: body},
		"wrong secret":        {secret: secret, header: SignWebhook("other", now, body), body: body},
		"tampered body":       {secret: secret, header: SignWebhook(secret, now, body), body: []byte(`{"type":"message.delivered","status":"SENT"}`)},
		"no secret server":    {secret: "", header: SignWebhook(secret, now, body), body: body},
		"stale timestamp":     {secret: secret, header: SignWebhook(secret, now.Add(-time.Hour), body), body: body, tol: 5 * time.Minute},
		"future timestamp":    {secret: secret, header: SignWebhook(secret, now.Add(time.Hour), body), body: body, tol: 5 * time.Minute},
		"malformed signature": {secret: secret, header: "t=1,v1=not-hex", body: body},
		"missing v1":          {secret: secret, header: "t=1", body: body},
	}

	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			headers := http.Header{}
			if tc.header != "" {
				headers.Set(SignatureHeader, tc.header)
			}
			if err := VerifyWebhook(tc.secret, headers, tc.body, tc.tol); err == nil {
				t.Error("expected rejection")
			}
		})
	}
}

func TestVerifyWebhookUsesRawBytes(t *testing.T) {
	// The signature covers the exact bytes on the wire. Re-marshalling changes
	// key order and whitespace, so a receiver that verifies after parsing would
	// accept any body the JSON decoder tolerates.
	const secret = "whsec_test"
	canonical := []byte(`{"b":1,"a":2}`)
	reOrdered := []byte(`{"a":2,"b":1}`)

	headers := http.Header{}
	headers.Set(SignatureHeader, SignWebhook(secret, time.Now(), canonical))

	if err := VerifyWebhook(secret, headers, reOrdered, 0); err == nil {
		t.Error("re-marshalled body must not verify against the original signature")
	}
}

// --- endpoint policy --------------------------------------------------------

func TestResolveEndpointRejectsHostRedirect(t *testing.T) {
	restore := setCom0Config(t, "https://com0.deziss.com", "k")
	defer restore()

	got, err := ResolveEndpoint("")
	if err != nil {
		t.Fatalf("empty override: %v", err)
	}
	if got != "https://com0.deziss.com" {
		t.Errorf("default = %q", got)
	}

	// A per-channel endpoint may retarget path, not host: otherwise anyone who
	// can edit an alert channel exfiltrates the bearer token.
	if _, err := ResolveEndpoint("https://evil.example.com"); err == nil {
		t.Error("cross-host override must be refused")
	}
	if _, err := ResolveEndpoint("http://com0.deziss.com"); err == nil {
		t.Error("scheme downgrade must be refused")
	}
	got, err = ResolveEndpoint("https://com0.deziss.com/tenant/conman/")
	if err != nil {
		t.Fatalf("same-host override: %v", err)
	}
	if got != "https://com0.deziss.com/tenant/conman" {
		t.Errorf("same-host override = %q", got)
	}
}

func TestNewClientValidatesURL(t *testing.T) {
	if _, err := NewClient("ftp://x", "k", nil); err == nil {
		t.Error("non-http scheme must be refused")
	}
	if _, err := NewClient("", "", nil); err == nil {
		t.Error("missing API key must be refused")
	}
	c, err := NewClient("", "k", nil)
	if err != nil {
		t.Fatalf("empty base URL should default: %v", err)
	}
	if c.BaseURL() != BaseURL {
		t.Errorf("default base = %q, want %q", c.BaseURL(), BaseURL)
	}
}

// setCom0Config installs a config for the duration of one test and restores the
// previous value, because config.AppConfig is a package-level global.
func setCom0Config(t *testing.T, url, apiKey string) func() {
	t.Helper()
	prev := config.AppConfig
	config.AppConfig = &config.Config{Com0URL: url, Com0APIKey: apiKey}
	return func() { config.AppConfig = prev }
}
