package mcp

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"
)

func TestMaskCommandLinesAndAddresses(t *testing.T) {
	in := `{"Path":"/app","Args":["--db-password","hunter2","--token=hunter2","--verbose","serve"],
	"Config":{"Cmd":["sh","-c","app --api-key hunter2 --port 80 && API_TOKEN='hunter2' run"],
	"Labels":{"url":"postgres://app:hunter2@db/x","team":"core"},"Entrypoint":["secret-server","serve"]},
	"command":"worker --secret=hunter2 --queue mail"}`
	var v any
	if err := json.Unmarshal([]byte(in), &v); err != nil {
		t.Fatal(err)
	}
	b, _ := json.Marshal(maskSecrets(v))
	out := strings.ReplaceAll(string(b), `\u0026`, "&")
	if strings.Contains(out, "hunter2") {
		t.Fatalf("a secret is left: %s", out)
	}
	for _, kept := range []string{"--verbose", "serve", "--port 80", "postgres://app:***@db/x", "core", "secret-server", "--queue mail"} {
		if !strings.Contains(out, kept) {
			t.Errorf("%q is gone: %s", kept, out)
		}
	}
}

// A proxy on the same machine connects over loopback and passes on the site's own Host.
func TestBehindAProxyOnTheSameMachine(t *testing.T) {
	url, stop := setup(t, false, nil)
	defer stop()
	req, err := http.NewRequest(http.MethodPost, url, strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"tools/list"}`))
	if err != nil {
		t.Fatal(err)
	}
	req.Host = "conman.example.com"
	req.Header.Set("Authorization", "Bearer "+goodKey)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json, text/event-stream")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("answered %d", resp.StatusCode)
	}
}
