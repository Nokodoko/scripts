package main

import (
	"bufio"
	"crypto/rand"
	"crypto/sha1"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"
)

const (
	// devtoolsAddr is Vivaldi's CDP endpoint (memory: Vivaldi ignores CDP tab
	// activation, but Runtime.evaluate works, which is all this needs).
	devtoolsAddr = "127.0.0.1:9222"
	// wsGUID is the RFC 6455 handshake constant.
	wsGUID = "258EAFA5-E914-47DA-95CA-C5AB0DC85B11"
	// cdpTimeout bounds discovery and the dial; cdpEvaluateTimeout is a fresh
	// budget for the round-trip, which may first have to wake the worker.
	cdpTimeout         = 3 * time.Second
	cdpEvaluateTimeout = 5 * time.Second
	cdpListLimit       = 4 << 20
	wsMaxFrame         = 8 << 20

	wsOpText  byte = 0x1
	wsOpClose byte = 0x8
	wsOpPing  byte = 0x9
	wsOpPong  byte = 0xA
)

// vimiumCDP is mechanism (a) (T4 spike, verdict VIABLE): attach to Vimium-C's
// MV3 service worker over CDP and append the exclusion rules directly to
// chrome.storage.local. Any failure — no DevTools endpoint, no worker target,
// a protocol error — is returned as an error so applyVimium falls through to
// the printer.
type vimiumCDP struct {
	ops  *fileOps
	addr string
}

func newVimiumCDP(ops *fileOps) *vimiumCDP { return &vimiumCDP{ops: ops, addr: devtoolsAddr} }

func (c *vimiumCDP) Name() string { return "cdp" }

func (c *vimiumCDP) Apply(rules []vimiumRule, port int) (string, error) {
	target, err := findVimiumWorker(c.addr, cdpTimeout)
	if err != nil {
		return "", err
	}
	if c.ops.dryRun {
		return fmt.Sprintf("[dry-run] would append both rules to chrome.storage.local via %s", target), nil
	}

	conn, err := wsDial(target, cdpTimeout)
	if err != nil {
		return "", err
	}
	defer conn.Close()

	// The dial budget covered the TCP connect and the HTTP upgrade; the
	// round-trip gets its own, since it may have to wake a sleeping MV3
	// service worker before the storage write even starts. Sharing one
	// absolute deadline risked expiring mid-round-trip with the write already
	// landed in the browser but no chrome.runtime.reload() to make it live.
	if err := conn.extendDeadline(cdpEvaluateTimeout); err != nil {
		return "", err
	}
	raw, err := conn.evaluate(1, vimiumExclusionJS(rules), true)
	if err != nil {
		return "", err
	}
	var res struct {
		Added int `json:"added"`
		Total int `json:"total"`
	}
	if err := json.Unmarshal(raw, &res); err != nil {
		return "", fmt.Errorf("decode exclusion result %s: %w", raw, err)
	}
	if res.Added == 0 {
		return fmt.Sprintf("already present (%d rules)", res.Total), nil
	}
	// The worker registers no storage.onChanged listener, so a raw write only
	// takes effect once it restarts. reload() drops this socket — that IS the
	// success path, so the send is fire-and-forget.
	_ = conn.send(cdpRequest{ID: 2, Method: "Runtime.evaluate", Params: cdpEvaluateParams{
		Expression: "chrome.runtime.reload()",
	}})
	return fmt.Sprintf("added %d rule(s) to chrome.storage.local (%d total); reloaded Vimium-C", res.Added, res.Total), nil
}

// vimiumExclusionJS is the idempotent read-append-write evaluated inside the
// Vimium-C service worker: patterns already present are never duplicated and
// rules the user added are never touched (T4 spike recipe).
func vimiumExclusionJS(rules []vimiumRule) string {
	patterns := make([]string, 0, len(rules))
	for _, r := range rules {
		patterns = append(patterns, r.Pattern)
	}
	want, err := json.Marshal(patterns)
	if err != nil { // unreachable: []string always marshals
		want = []byte("[]")
	}
	return `(async()=>{const {exclusionRules:r=[]}=await chrome.storage.local.get("exclusionRules");` +
		`const want=` + string(want) + `;` +
		`const add=want.filter(p=>!r.some(x=>x.pattern===p)).map(p=>({pattern:p,passKeys:""}));` +
		`if(add.length){await chrome.storage.local.set({exclusionRules:[...r,...add]});}` +
		`return {added:add.length,total:r.length+add.length}})()`
}

// cdpTarget is one entry of the DevTools /json/list response.
type cdpTarget struct {
	Type                 string `json:"type"`
	URL                  string `json:"url"`
	WebSocketDebuggerURL string `json:"webSocketDebuggerUrl"`
}

// findVimiumWorker returns the ws:// debugger URL of Vimium-C's service
// worker, the only target whose Runtime can reach chrome.storage.
func findVimiumWorker(addr string, timeout time.Duration) (string, error) {
	client := &http.Client{Timeout: timeout}
	resp, err := client.Get("http://" + addr + "/json/list")
	if err != nil {
		return "", fmt.Errorf("devtools %s unreachable: %w", addr, err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("devtools %s: %s", addr, resp.Status)
	}
	var targets []cdpTarget
	if err := json.NewDecoder(io.LimitReader(resp.Body, cdpListLimit)).Decode(&targets); err != nil {
		return "", fmt.Errorf("devtools %s: %w", addr, err)
	}
	for _, t := range targets {
		if t.Type == "service_worker" && strings.Contains(t.URL, vimiumExtensionID) && t.WebSocketDebuggerURL != "" {
			return t.WebSocketDebuggerURL, nil
		}
	}
	return "", fmt.Errorf("no Vimium-C service worker target at %s", addr)
}

// cdpRequest is one CDP command. Only Runtime.evaluate is ever sent.
type cdpRequest struct {
	ID     int               `json:"id"`
	Method string            `json:"method"`
	Params cdpEvaluateParams `json:"params"`
}

type cdpEvaluateParams struct {
	Expression    string `json:"expression"`
	AwaitPromise  bool   `json:"awaitPromise,omitempty"`
	ReturnByValue bool   `json:"returnByValue,omitempty"`
}

// cdpResponse is the reply shape for Runtime.evaluate, including both failure
// channels (a protocol error and a thrown exception).
type cdpResponse struct {
	ID     int `json:"id"`
	Result struct {
		Result struct {
			Value json.RawMessage `json:"value"`
		} `json:"result"`
		ExceptionDetails *struct {
			Text string `json:"text"`
		} `json:"exceptionDetails"`
	} `json:"result"`
	Error *struct {
		Message string `json:"message"`
	} `json:"error"`
}

// wsConn is a minimal RFC 6455 client: one masked text frame out, one text
// frame in. Stdlib only — CDP's request/response pattern does not justify a
// WebSocket dependency.
type wsConn struct {
	c  net.Conn
	br *bufio.Reader
}

// wsDial performs the HTTP upgrade handshake against a ws:// URL and verifies
// the server's Sec-WebSocket-Accept.
func wsDial(rawURL string, timeout time.Duration) (*wsConn, error) {
	u, err := url.Parse(rawURL)
	if err != nil {
		return nil, fmt.Errorf("parse %s: %w", rawURL, err)
	}
	host := u.Host
	if u.Port() == "" {
		host = net.JoinHostPort(u.Hostname(), "80")
	}
	conn, err := net.DialTimeout("tcp", host, timeout)
	if err != nil {
		return nil, fmt.Errorf("dial %s: %w", host, err)
	}
	if err := conn.SetDeadline(time.Now().Add(timeout)); err != nil {
		_ = conn.Close()
		return nil, err
	}

	var raw [16]byte
	if _, err := rand.Read(raw[:]); err != nil {
		_ = conn.Close()
		return nil, fmt.Errorf("websocket key: %w", err)
	}
	key := base64.StdEncoding.EncodeToString(raw[:])
	req := "GET " + u.RequestURI() + " HTTP/1.1\r\n" +
		"Host: " + host + "\r\n" +
		"Upgrade: websocket\r\n" +
		"Connection: Upgrade\r\n" +
		"Sec-WebSocket-Key: " + key + "\r\n" +
		"Sec-WebSocket-Version: 13\r\n\r\n"
	if _, err := conn.Write([]byte(req)); err != nil {
		_ = conn.Close()
		return nil, fmt.Errorf("websocket handshake: %w", err)
	}

	br := bufio.NewReader(conn)
	resp, err := http.ReadResponse(br, nil)
	if err != nil {
		_ = conn.Close()
		return nil, fmt.Errorf("websocket handshake: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusSwitchingProtocols {
		_ = conn.Close()
		return nil, fmt.Errorf("websocket handshake: %s", resp.Status)
	}
	if got := resp.Header.Get("Sec-WebSocket-Accept"); got != wsAccept(key) {
		_ = conn.Close()
		return nil, fmt.Errorf("websocket handshake: bad Sec-WebSocket-Accept %q", got)
	}
	return &wsConn{c: conn, br: br}, nil
}

// wsAccept computes the server's expected Sec-WebSocket-Accept for a key.
func wsAccept(key string) string {
	sum := sha1.Sum([]byte(key + wsGUID))
	return base64.StdEncoding.EncodeToString(sum[:])
}

// extendDeadline resets the connection's absolute deadline to now+d, giving
// the next exchange its own budget instead of the remainder of the dial's.
func (w *wsConn) extendDeadline(d time.Duration) error {
	if err := w.c.SetDeadline(time.Now().Add(d)); err != nil {
		return fmt.Errorf("websocket deadline: %w", err)
	}
	return nil
}

func (w *wsConn) Close() error {
	_ = w.writeFrame(wsOpClose, nil)
	return w.c.Close()
}

// send marshals and writes one CDP command.
func (w *wsConn) send(req cdpRequest) error {
	payload, err := json.Marshal(req)
	if err != nil {
		return fmt.Errorf("encode cdp request: %w", err)
	}
	return w.writeFrame(wsOpText, payload)
}

// evaluate runs one Runtime.evaluate round-trip and returns the returned
// value. awaitPromise resolves an async expression before the reply is sent.
func (w *wsConn) evaluate(id int, expression string, awaitPromise bool) (json.RawMessage, error) {
	if err := w.send(cdpRequest{ID: id, Method: "Runtime.evaluate", Params: cdpEvaluateParams{
		Expression:    expression,
		AwaitPromise:  awaitPromise,
		ReturnByValue: true,
	}}); err != nil {
		return nil, err
	}
	for {
		payload, err := w.readText()
		if err != nil {
			return nil, err
		}
		var resp cdpResponse
		if err := json.Unmarshal(payload, &resp); err != nil {
			return nil, fmt.Errorf("decode cdp response: %w", err)
		}
		if resp.ID != id {
			continue // an event, or another command's reply
		}
		if resp.Error != nil {
			return nil, fmt.Errorf("cdp error: %s", resp.Error.Message)
		}
		if resp.Result.ExceptionDetails != nil {
			return nil, fmt.Errorf("cdp evaluate threw: %s", resp.Result.ExceptionDetails.Text)
		}
		return resp.Result.Result.Value, nil
	}
}

// readText returns the next text frame's payload, answering pings and
// treating a close frame as end of stream.
func (w *wsConn) readText() ([]byte, error) {
	for {
		opcode, payload, err := decodeFrame(w.br)
		if err != nil {
			return nil, err
		}
		switch opcode {
		case wsOpText:
			return payload, nil
		case wsOpPing:
			if err := w.writeFrame(wsOpPong, payload); err != nil {
				return nil, err
			}
		case wsOpClose:
			return nil, fmt.Errorf("websocket closed by peer")
		}
	}
}

// writeFrame masks and writes one frame; RFC 6455 requires every
// client-to-server frame to be masked.
func (w *wsConn) writeFrame(opcode byte, payload []byte) error {
	var mask [4]byte
	if _, err := rand.Read(mask[:]); err != nil {
		return fmt.Errorf("websocket mask: %w", err)
	}
	if _, err := w.c.Write(encodeFrame(opcode, payload, mask)); err != nil {
		return fmt.Errorf("websocket write: %w", err)
	}
	return nil
}

// encodeFrame builds a masked, unfragmented client frame: FIN + opcode, the
// mask bit, and the 7-, 16-, or 64-bit payload-length form.
func encodeFrame(opcode byte, payload []byte, mask [4]byte) []byte {
	n := len(payload)
	buf := make([]byte, 0, n+14)
	buf = append(buf, 0x80|opcode)
	switch {
	case n < 126:
		buf = append(buf, 0x80|byte(n))
	case n <= 0xFFFF:
		buf = append(buf, 0x80|126, byte(n>>8), byte(n))
	default:
		buf = append(buf, 0x80|127)
		var ext [8]byte
		binary.BigEndian.PutUint64(ext[:], uint64(n))
		buf = append(buf, ext[:]...)
	}
	buf = append(buf, mask[:]...)
	for i := 0; i < n; i++ {
		buf = append(buf, payload[i]^mask[i%4])
	}
	return buf
}

// decodeFrame reads one frame, unmasking it when the mask bit is set.
// Fragmentation is not supported: CDP replies arrive as single frames.
func decodeFrame(r *bufio.Reader) (opcode byte, payload []byte, err error) {
	var head [2]byte
	if _, err := io.ReadFull(r, head[:]); err != nil {
		return 0, nil, fmt.Errorf("websocket read: %w", err)
	}
	opcode = head[0] & 0x0F
	masked := head[1]&0x80 != 0
	n := uint64(head[1] & 0x7F)
	switch n {
	case 126:
		var ext [2]byte
		if _, err := io.ReadFull(r, ext[:]); err != nil {
			return 0, nil, fmt.Errorf("websocket read: %w", err)
		}
		n = uint64(binary.BigEndian.Uint16(ext[:]))
	case 127:
		var ext [8]byte
		if _, err := io.ReadFull(r, ext[:]); err != nil {
			return 0, nil, fmt.Errorf("websocket read: %w", err)
		}
		n = binary.BigEndian.Uint64(ext[:])
	}
	if n > wsMaxFrame {
		return 0, nil, fmt.Errorf("websocket frame too large: %d bytes", n)
	}
	var mask [4]byte
	if masked {
		if _, err := io.ReadFull(r, mask[:]); err != nil {
			return 0, nil, fmt.Errorf("websocket read: %w", err)
		}
	}
	payload = make([]byte, n)
	if _, err := io.ReadFull(r, payload); err != nil {
		return 0, nil, fmt.Errorf("websocket read: %w", err)
	}
	if masked {
		for i := range payload {
			payload[i] ^= mask[i%4]
		}
	}
	return opcode, payload, nil
}
