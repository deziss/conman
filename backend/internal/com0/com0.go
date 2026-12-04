// Package com0 is the ConMan client for the com0 messaging gateway.
//
// The contract here was verified against the live deployment and against
// com0's own `message.controller.ts`, not against its INTEGRATION.md — that
// document advertises `pub_live_*` keys, a `/v1/tenants/:id/messages` path and
// flat `text`/`subject`/`html` fields, none of which the service accepts.
// Sending what the docs describe produces 400s, so the controller is the
// reference.
//
//	POST {base}/v1/messages   Authorization: Bearer <key>
//
// The API-key surface is deliberately narrow: /messages, /messages/batch,
// /agents/*, /inbox/preferences and /projects/:id/inbox/*. There is no message
// read or status endpoint, so delivery truth only arrives over webhooks
// (see VerifyWebhook).
package com0

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

// BaseURL is where com0 is reachable when nothing is configured.
const BaseURL = "https://com0.deziss.com"

// Channel is a com0 delivery channel. The set is closed and uppercase-only:
// com0 rejects anything else with a validation error, so an invalid value is a
// configuration bug rather than a runtime condition.
type Channel string

const (
	ChannelEmail     Channel = "EMAIL"
	ChannelSMS       Channel = "SMS"
	ChannelWhatsApp  Channel = "WHATSAPP"
	ChannelRCS       Channel = "RCS"
	ChannelVoice     Channel = "VOICE"
	ChannelPush      Channel = "PUSH"
	ChannelInstagram Channel = "INSTAGRAM"
	ChannelMessenger Channel = "MESSENGER"
	ChannelTelegram  Channel = "TELEGRAM"
	ChannelLine      Channel = "LINE"
	ChannelXDM       Channel = "X_DM"
	ChannelDiscord   Channel = "DISCORD"
	ChannelSlackDM   Channel = "SLACK_DM"
)

// ValidChannels are the channels com0 accepts on /v1/messages.
//
// IN_APP is deliberately absent: com0 accepts it on the request but has no
// dispatcher behind it, so a message sent that way is accepted and never
// delivered. Offering it in ConMan would mean alerts that silently vanish.
var ValidChannels = []Channel{
	ChannelEmail, ChannelSMS, ChannelWhatsApp, ChannelRCS, ChannelVoice,
	ChannelPush, ChannelInstagram, ChannelMessenger, ChannelTelegram,
	ChannelLine, ChannelXDM, ChannelDiscord, ChannelSlackDM,
}

// IsValidChannel reports whether a channel name is one ConMan may send to.
// Comparison is case-insensitive because the UI and stored configs are not
// consistent about case.
func IsValidChannel(name string) bool {
	up := strings.ToUpper(strings.TrimSpace(name))
	for _, c := range ValidChannels {
		if string(c) == up {
			return true
		}
	}
	return false
}

// NormalizeChannel uppercases a channel name, returning false when com0 would
// reject it.
func NormalizeChannel(name string) (Channel, bool) {
	up := strings.ToUpper(strings.TrimSpace(name))
	for _, c := range ValidChannels {
		if string(c) == up {
			return c, true
		}
	}
	return "", false
}

// Message is the /v1/messages request body.
//
// Only these fields exist: com0 runs with `forbidNonWhitelisted`, so adding
// `subject`, `text`, `attachments`, `template`, `provider` or `idempotencyKey`
// makes the whole request fail validation. Idempotency is a header, and the
// per-channel payload is an object whose `text` member is what gets read.
type Message struct {
	Channel  Channel           `json:"channel"`
	To       string            `json:"to"`
	Body     MessageBody       `json:"body"`
	Metadata map[string]string `json:"metadata,omitempty"`
}

// MessageBody is the channel payload. Extra members are permitted and are
// ignored by channels that do not use them, which is how one ConMan alert
// template can serve email (needs a subject) and SMS (must stay short).
type MessageBody struct {
	Text    string `json:"text"`
	Subject string `json:"subject,omitempty"`
}

// SentMessage is the subset of the 201 response ConMan needs.
type SentMessage struct {
	ID        string    `json:"id"`
	Status    string    `json:"status"`
	Channel   Channel   `json:"channel"`
	To        string    `json:"to"`
	CreatedAt time.Time `json:"createdAt"`
}

// Client sends messages through com0.
type Client struct {
	baseURL string
	apiKey  string
	http    *http.Client
}

// NewClient builds a client. baseURL may be empty (uses BaseURL). httpClient
// may be nil, in which case a defaulted transport is used — ConMan passes its
// own SSRF-guarded client instead.
func NewClient(baseURL, apiKey string, httpClient *http.Client) (*Client, error) {
	if strings.TrimSpace(apiKey) == "" {
		return nil, errors.New("com0: API key is required")
	}
	if strings.TrimSpace(baseURL) == "" {
		baseURL = BaseURL
	}
	u, err := url.Parse(strings.TrimRight(baseURL, "/"))
	if err != nil {
		return nil, fmt.Errorf("com0: invalid URL: %w", err)
	}
	if u.Scheme != "http" && u.Scheme != "https" {
		return nil, fmt.Errorf("com0: unsupported URL scheme %q", u.Scheme)
	}
	if u.Host == "" {
		return nil, errors.New("com0: URL has no host")
	}
	if httpClient == nil {
		httpClient = &http.Client{Timeout: 15 * time.Second}
	}
	return &Client{baseURL: u.String(), apiKey: apiKey, http: httpClient}, nil
}

// BaseURL reports the endpoint the client is configured for.
func (c *Client) BaseURL() string { return c.baseURL }

// Send posts a message. idempotencyKey, when non-empty, is sent as the
// `Idempotency-Key` header so a retried alert cannot double-send.
//
// Failures are returned as *SendError carrying the classification the caller
// needs: com0 answers permanent policy rejections with 403 and retryable ones
// with 429, and treating a permanent suppression as retryable would burn quota
// on a message that can never go out.
func (c *Client) Send(ctx context.Context, msg Message, idempotencyKey string) (*SentMessage, error) {
	if !IsValidChannel(string(msg.Channel)) {
		return nil, &SendError{Kind: ErrBadRequest, Message: fmt.Sprintf("unsupported channel %q", msg.Channel)}
	}
	if strings.TrimSpace(msg.To) == "" {
		return nil, &SendError{Kind: ErrBadRequest, Message: "recipient is empty"}
	}
	if strings.TrimSpace(msg.Body.Text) == "" {
		return nil, &SendError{Kind: ErrBadRequest, Message: "message body is empty"}
	}

	payload, err := json.Marshal(msg)
	if err != nil {
		return nil, err
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.baseURL+"/v1/messages", bytes.NewReader(payload))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+c.apiKey)
	if idempotencyKey != "" {
		req.Header.Set("Idempotency-Key", idempotencyKey)
	}

	resp, err := c.http.Do(req)
	if err != nil {
		return nil, &SendError{Kind: ErrNetwork, Message: err.Error(), Retryable: true}
	}
	defer resp.Body.Close()

	body, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))

	if resp.StatusCode >= 400 {
		return nil, classify(resp, body)
	}

	var doc struct {
		ID        string    `json:"id"`
		Status    string    `json:"status"`
		Channel   Channel   `json:"channel"`
		To        string    `json:"to"`
		CreatedAt time.Time `json:"createdAt"`
	}
	if err := json.Unmarshal(body, &doc); err != nil {
		// A 201 we cannot parse is still probably a queued message, but we
		// cannot report its id, so surface it rather than pretend.
		return nil, &SendError{Kind: ErrBadRequest, Status: resp.StatusCode, Message: "com0 reply was not valid JSON"}
	}
	return &SentMessage{ID: doc.ID, Status: doc.Status, Channel: doc.Channel, To: doc.To, CreatedAt: doc.CreatedAt}, nil
}

// SendErrorKind categorises a com0 failure so callers can decide between
// "give up", "back off" and "fix the configuration".
type SendErrorKind int

const (
	// ErrNetwork means com0 was unreachable: the message may or may not have
	// been accepted, so a retry must reuse the same idempotency key.
	ErrNetwork SendErrorKind = iota
	// ErrBadRequest is a 4xx other than the ones below: the request is wrong
	// (bad channel, bad payload) and will fail identically if repeated.
	ErrBadRequest
	// ErrForbidden is one of com0's synchronous policy gates (suppression,
	// opt-out, quiet hours, geo-fence, do-not-contact, DLP, DEAD state).
	// These are permanent for this recipient and this message.
	ErrForbidden
	// ErrThrottled is 429 from warmup or channel quota. Waiting helps.
	ErrThrottled
	// ErrServer is 5xx: com0-side fault, retry later.
	ErrServer
)

func (k SendErrorKind) String() string {
	switch k {
	case ErrNetwork:
		return "network"
	case ErrBadRequest:
		return "bad request"
	case ErrForbidden:
		return "blocked by policy"
	case ErrThrottled:
		return "throttled"
	case ErrServer:
		return "com0 server error"
	}
	return "unknown"
}

// SendError is a com0 send failure with its retry classification attached.
type SendError struct {
	Kind       SendErrorKind
	Status     int
	Code       string
	Message    string
	Retryable  bool
	RequestID  string
	RetryAfter time.Duration
}

func (e *SendError) Error() string {
	if e.Code != "" {
		return fmt.Sprintf("com0: %s (%s, HTTP %d, code %s)", e.Message, e.Kind, e.Status, e.Code)
	}
	return fmt.Sprintf("com0: %s (%s, HTTP %d)", e.Message, e.Kind, e.Status)
}

// IsRetryable reports whether resending could ever succeed. Permanent policy
// blocks are the important case: an alerting loop that retries a suppressed
// recipient generates load forever and delivers nothing.
func (e *SendError) IsRetryable() bool { return e != nil && e.Retryable }

// classify maps a com0 HTTP failure onto a SendError.
func classify(resp *http.Response, body []byte) *SendError {
	out := &SendError{Status: resp.StatusCode, RequestID: resp.Header.Get("X-Request-Id")}

	// com0's error bodies vary: NestJS HttpExceptions give
	// {"statusCode":403,"message":"..."}, policy gates give
	// {"error":"...","code":"..."}, and validation failures give a message
	// array. Read all of them defensively.
	var doc struct {
		StatusCode int         `json:"statusCode"`
		Message    interface{} `json:"message"`
		Error      interface{} `json:"error"`
		Code       string      `json:"code"`
	}
	_ = json.Unmarshal(body, &doc)
	out.Code = doc.Code
	out.Message = firstString(doc.Message, doc.Error)
	if out.Message == "" {
		out.Message = http.StatusText(resp.StatusCode)
	}
	if ra := resp.Header.Get("Retry-After"); ra != "" {
		if secs, err := strconv.Atoi(ra); err == nil && secs > 0 {
			out.RetryAfter = time.Duration(secs) * time.Second
		}
	}

	switch {
	case resp.StatusCode == http.StatusTooManyRequests:
		// Warmup and per-channel quota. Transient by design.
		out.Kind = ErrThrottled
		out.Retryable = true
	case resp.StatusCode == http.StatusForbidden:
		// Every 403 on this endpoint is a policy gate, and none of them clear
		// on their own.
		out.Kind = ErrForbidden
		out.Retryable = false
	case resp.StatusCode >= 500:
		out.Kind = ErrServer
		out.Retryable = true
	default:
		out.Kind = ErrBadRequest
		out.Retryable = false
	}
	return out
}

func firstString(values ...interface{}) string {
	for _, v := range values {
		switch t := v.(type) {
		case string:
			if strings.TrimSpace(t) != "" {
				return t
			}
		case []interface{}:
			parts := make([]string, 0, len(t))
			for _, item := range t {
				if s, ok := item.(string); ok {
					parts = append(parts, s)
				}
			}
			if len(parts) > 0 {
				return strings.Join(parts, "; ")
			}
		}
	}
	return ""
}

// --- webhooks ---------------------------------------------------------------

// Com0 signs deliveries as `Com0-Signature: t=<unix-seconds>,v1=<hex hmac>`
// over the string `t + "." + rawBody`, keyed with the webhook's signing secret.
// It also sends X-Com0-Topic, X-Com0-Delivery-Id and X-Com0-Webhook-Id.
const (
	SignatureHeader = "Com0-Signature"
	TopicHeader     = "X-Com0-Topic"
	DeliveryHeader  = "X-Com0-Delivery-Id"
	WebhookIDHeader = "X-Com0-Webhook-Id"

	// DefaultTolerance is how far a webhook timestamp may be from now before
	// the delivery is refused. Without it a captured payload could be replayed
	// indefinitely.
	DefaultTolerance = 5 * time.Minute
)

// ErrBadSignature means the payload was not produced by com0 (or was tampered
// with). Callers must answer 401 and must not act on the body.
var ErrBadSignature = errors.New("com0: webhook signature did not verify")

// VerifyWebhook checks the Com0-Signature header over the raw body.
//
// The comparison is constant-time and the body is used byte-for-byte: parsing
// and re-serialising the JSON changes key order and whitespace, which breaks
// the HMAC.
func VerifyWebhook(secret string, headers http.Header, rawBody []byte, tolerance time.Duration) error {
	header := strings.TrimSpace(headers.Get(SignatureHeader))
	if header == "" {
		return fmt.Errorf("%w: header absent", ErrBadSignature)
	}
	if strings.TrimSpace(secret) == "" {
		return errors.New("com0: no webhook secret configured")
	}
	if tolerance <= 0 {
		tolerance = DefaultTolerance
	}

	var ts, v1 string
	for _, part := range strings.Split(header, ",") {
		key, value, ok := strings.Cut(strings.TrimSpace(part), "=")
		if !ok {
			continue
		}
		switch strings.TrimSpace(key) {
		case "t":
			ts = strings.Trim(strings.TrimSpace(value), `"`)
		case "v1":
			v1 = strings.Trim(strings.TrimSpace(value), `"`)
		}
	}
	if ts == "" || v1 == "" {
		return fmt.Errorf("%w: header is missing t or v1", ErrBadSignature)
	}

	secs, err := strconv.ParseInt(ts, 10, 64)
	if err != nil {
		return fmt.Errorf("%w: timestamp %q is not unix seconds", ErrBadSignature, ts)
	}
	age := time.Since(time.Unix(secs, 0))
	if age < 0 {
		// A future timestamp is as suspicious as an old one, and clock skew
		// should not buy an unlimited replay window.
		age = -age
	}
	if age > tolerance {
		return fmt.Errorf("%w: delivery is %s old, outside the %s window", ErrBadSignature, age.Round(time.Second), tolerance)
	}

	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write([]byte(ts))
	mac.Write([]byte("."))
	mac.Write(rawBody)
	expected := mac.Sum(nil)

	received, err := hex.DecodeString(v1)
	if err != nil {
		return fmt.Errorf("%w: signature is not hex", ErrBadSignature)
	}
	if !hmac.Equal(received, expected) {
		return ErrBadSignature
	}
	return nil
}

// SignWebhook produces the header value com0 would send. It exists so the
// receiving side can be tested against a known-good signature instead of a
// hand-written constant that could be wrong in the same way twice.
func SignWebhook(secret string, timestamp time.Time, rawBody []byte) string {
	ts := strconv.FormatInt(timestamp.Unix(), 10)
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write([]byte(ts))
	mac.Write([]byte("."))
	mac.Write(rawBody)
	return fmt.Sprintf("t=%s,v1=%s", ts, hex.EncodeToString(mac.Sum(nil)))
}
