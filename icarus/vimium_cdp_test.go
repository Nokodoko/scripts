package main

import (
	"bufio"
	"bytes"
	"encoding/json"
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

// TestVimiumCDPUnreachable proves an absent DevTools endpoint is an error
// (which applyVimium turns into a fallback), never a panic or a hang.
func TestVimiumCDPUnreachable(t *testing.T) {
	c := &vimiumCDP{ops: &fileOps{out: &bytes.Buffer{}}, addr: "127.0.0.1:1"}
	if _, err := c.Apply(vimiumRules(7658), 7658); err == nil {
		t.Fatal("Apply succeeded against a dead endpoint")
	}
}
