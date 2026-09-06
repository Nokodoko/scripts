package main

import (
	"bufio"
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// TestFrameRoundTrip covers all three RFC 6455 payload-length forms — 7-bit,
// the 16-bit extension, and the 64-bit extension — through the encoder and
// back out of the decoder.
func TestFrameRoundTrip(t *testing.T) {
	tests := []struct {
		name   string
		size   int
		opcode byte
	}{
		{"empty", 0, wsOpText},
		{"7-bit length", 125, wsOpText},
		{"16-bit extension boundary", 126, wsOpText},
		{"16-bit extension max", 0xFFFF, wsOpText},
		{"64-bit extension", 0x10000, wsOpText},
		{"control frame", 4, wsOpPong},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			payload := make([]byte, tc.size)
			for i := range payload {
				payload[i] = byte(i % 251)
			}
			mask := [4]byte{0xDE, 0xAD, 0xBE, 0xEF}
			frame := encodeFrame(tc.opcode, payload, mask)
			if frame[0] != 0x80|tc.opcode {
				t.Fatalf("first byte = %#x, want FIN + opcode %#x", frame[0], tc.opcode)
			}
			if frame[1]&0x80 == 0 {
				t.Fatal("client frame is not masked")
			}
			gotOp, got, err := decodeFrame(bufio.NewReader(bytes.NewReader(frame)))
			if err != nil {
				t.Fatalf("decodeFrame: %v", err)
			}
			if gotOp != tc.opcode {
				t.Fatalf("opcode = %#x, want %#x", gotOp, tc.opcode)
			}
			if !bytes.Equal(got, payload) {
				t.Fatalf("payload round-trip differs (%d bytes in, %d out)", len(payload), len(got))
			}
		})
	}
}

// TestDecodeFrameUnmasked covers the server-to-client direction: an unmasked
// frame using the 16-bit length extension, hand-built the way CDP sends it.
func TestDecodeFrameUnmasked(t *testing.T) {
	payload := bytes.Repeat([]byte("x"), 300)
	frame := append([]byte{0x81, 126, 0x01, 0x2C}, payload...)
	op, got, err := decodeFrame(bufio.NewReader(bytes.NewReader(frame)))
	if err != nil {
		t.Fatalf("decodeFrame: %v", err)
	}
	if op != wsOpText {
		t.Fatalf("opcode = %#x, want text", op)
	}
	if !bytes.Equal(got, payload) {
		t.Fatalf("payload = %d bytes, want %d", len(got), len(payload))
	}
}

// TestDecodeFrameRejectsHugeFrame proves the 64-bit length is bounded, so a
// hostile or corrupt header cannot make icky allocate without limit.
func TestDecodeFrameRejectsHugeFrame(t *testing.T) {
	frame := []byte{0x81, 127, 0xFF, 0xFF, 0xFF, 0xFF, 0xFF, 0xFF, 0xFF, 0xFF}
	if _, _, err := decodeFrame(bufio.NewReader(bytes.NewReader(frame))); err == nil {
		t.Fatal("decodeFrame accepted an oversized frame")
	}
}

// TestWSAccept locks the RFC 6455 handshake digest against the spec's own
// example key.
func TestWSAccept(t *testing.T) {
	if got, want := wsAccept("dGhlIHNhbXBsZSBub25jZQ=="), "s3pPLMBiTxaQ9kYGzzhZRbK+xOo="; got != want {
		t.Fatalf("wsAccept = %q, want %q", got, want)
	}
}

// TestVimiumExclusionJS checks the evaluated payload carries both patterns
// for the port, reads and writes chrome.storage.local's exclusionRules, and
// filters what is already there instead of overwriting it.
func TestVimiumExclusionJS(t *testing.T) {
	js := vimiumExclusionJS(vimiumRules(7658))
	for _, want := range []string{
		`":http://localhost:7658/"`,
		`":http://127.0.0.1:7658/"`,
		`chrome.storage.local.get("exclusionRules")`,
		`chrome.storage.local.set({exclusionRules:[...r,...add]})`,
		`want.filter(p=>!r.some(x=>x.pattern===p))`,
		`passKeys:""`,
	} {
		if !strings.Contains(js, want) {
			t.Fatalf("exclusion JS does not contain %q:\n%s", want, js)
		}
	}
	// The expression must be a self-invoking async IIFE so awaitPromise has
	// something to resolve.
	if !strings.HasPrefix(js, "(async()=>{") || !strings.HasSuffix(js, "})()") {
		t.Fatalf("exclusion JS is not an async IIFE:\n%s", js)
	}
}

// TestFindVimiumWorker covers target selection against a stub /json/list:
// only Vimium-C's service worker qualifies.
func TestFindVimiumWorker(t *testing.T) {
	targets := []cdpTarget{
		{Type: "page", URL: "http://localhost:7654/", WebSocketDebuggerURL: "ws://x/page"},
		{Type: "background_page", URL: "chrome-extension://" + vimiumExtensionID + "/front/offscreen.html", WebSocketDebuggerURL: "ws://x/off"},
		{Type: "service_worker", URL: "chrome-extension://otherextensionidhere/worker.js", WebSocketDebuggerURL: "ws://x/other"},
		{Type: "service_worker", URL: "chrome-extension://" + vimiumExtensionID + "/background/worker.js", WebSocketDebuggerURL: "ws://x/vimium"},
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/json/list" {
			http.NotFound(w, r)
			return
		}
		_ = json.NewEncoder(w).Encode(targets)
	}))
	defer srv.Close()
	addr := strings.TrimPrefix(srv.URL, "http://")

	got, err := findVimiumWorker(addr, time.Second)
	if err != nil {
		t.Fatalf("findVimiumWorker: %v", err)
	}
	if got != "ws://x/vimium" {
		t.Fatalf("findVimiumWorker = %q, want the Vimium-C worker", got)
	}

	targets = targets[:3]
	if _, err := findVimiumWorker(addr, time.Second); err == nil {
		t.Fatal("findVimiumWorker accepted a list with no Vimium-C worker")
	}
}

// TestVimiumCDPApply drives the whole mechanism against a real socket: the
// /json/list discovery, the RFC 6455 handshake, the Runtime.evaluate
// round-trip, and the rule that chrome.runtime.reload() is sent only when the
// evaluate actually added something.
func TestVimiumCDPApply(t *testing.T) {
	tests := []struct {
		name       string
		value      string
		wantOut    string
		wantReload bool
	}{
		{"adds both rules and reloads", `{"added":2,"total":11}`, "added 2 rule(s)", true},
		{"already present, no reload", `{"added":0,"total":9}`, "already present (9 rules)", false},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			srv, seen, done := cdpStubServer(t, tc.value)
			defer srv.Close()

			c := &vimiumCDP{ops: &fileOps{out: &bytes.Buffer{}}, addr: strings.TrimPrefix(srv.URL, "http://")}
			outcome, err := c.Apply(vimiumRules(7658), 7658)
			if err != nil {
				t.Fatalf("Apply: %v", err)
			}
			if !strings.Contains(outcome, tc.wantOut) {
				t.Fatalf("outcome %q does not contain %q", outcome, tc.wantOut)
			}

			<-done // Apply's deferred Close ends the server's read loop
			close(seen)
			var reqs []cdpRequest
			for r := range seen {
				reqs = append(reqs, r)
			}
			if len(reqs) == 0 {
				t.Fatal("the server saw no command at all")
			}
			if !strings.Contains(reqs[0].Params.Expression, ":http://localhost:7658/") {
				t.Fatalf("first command did not carry the rules: %q", reqs[0].Params.Expression)
			}
			if !reqs[0].Params.AwaitPromise || !reqs[0].Params.ReturnByValue {
				t.Fatal("the evaluate did not ask to await the promise and return by value")
			}

			reloaded := false
			for _, r := range reqs[1:] {
				if strings.Contains(r.Params.Expression, "chrome.runtime.reload()") {
					reloaded = true
				}
			}
			if reloaded != tc.wantReload {
				t.Fatalf("chrome.runtime.reload() sent = %v, want %v", reloaded, tc.wantReload)
			}
		})
	}
}

// cdpStubServer serves /json/list with a Vimium-C worker target and upgrades
// every other path to a WebSocket that answers each Runtime.evaluate with
// value. Commands it receives go to the returned channel; done closes when
// the client hangs up.
func cdpStubServer(t *testing.T, value string) (*httptest.Server, chan cdpRequest, chan struct{}) {
	t.Helper()
	seen := make(chan cdpRequest, 8)
	done := make(chan struct{})

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/json/list" {
			_ = json.NewEncoder(w).Encode([]cdpTarget{{
				Type:                 "service_worker",
				URL:                  "chrome-extension://" + vimiumExtensionID + "/background/worker.js",
				WebSocketDebuggerURL: "ws://" + r.Host + "/devtools/worker",
			}})
			return
		}
		hj, ok := w.(http.Hijacker)
		if !ok {
			t.Error("httptest response is not hijackable")
			return
		}
		conn, brw, err := hj.Hijack()
		if err != nil {
			t.Errorf("hijack: %v", err)
			return
		}
		defer conn.Close()
		defer close(done)

		if _, err := conn.Write([]byte("HTTP/1.1 101 Switching Protocols\r\nUpgrade: websocket\r\n" +
			"Connection: Upgrade\r\nSec-WebSocket-Accept: " +
			wsAccept(r.Header.Get("Sec-WebSocket-Key")) + "\r\n\r\n")); err != nil {
			return
		}
		for {
			opcode, payload, err := decodeFrame(brw.Reader)
			if err != nil || opcode == wsOpClose {
				return
			}
			if opcode != wsOpText {
				continue
			}
			var req cdpRequest
			if err := json.Unmarshal(payload, &req); err != nil {
				t.Errorf("server could not decode the command: %v", err)
				return
			}
			seen <- req
			if strings.Contains(req.Params.Expression, "chrome.runtime.reload()") {
				continue // fire-and-forget: the real worker never replies
			}
			reply := fmt.Sprintf(`{"id":%d,"result":{"result":{"type":"object","value":%s}}}`, req.ID, value)
			if _, err := conn.Write(serverFrame([]byte(reply))); err != nil {
				return
			}
		}
	}))
	return srv, seen, done
}

// serverFrame builds an UNMASKED text frame: server-to-client frames must not
// be masked, so encodeFrame (which always masks) cannot be reused here.
func serverFrame(payload []byte) []byte {
	frame := []byte{0x80 | wsOpText}
	if n := len(payload); n < 126 {
		frame = append(frame, byte(n))
	} else {
		frame = append(frame, 126, byte(n>>8), byte(n))
	}
	return append(frame, payload...)
}

// TestVimiumCDPUnreachable proves an absent DevTools endpoint is an error
// (which applyVimium turns into a fallback), never a panic or a hang.
func TestVimiumCDPUnreachable(t *testing.T) {
	c := &vimiumCDP{ops: &fileOps{out: &bytes.Buffer{}}, addr: "127.0.0.1:1"}
	if _, err := c.Apply(vimiumRules(7658), 7658); err == nil {
		t.Fatal("Apply succeeded against a dead endpoint")
	}
}
