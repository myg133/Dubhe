package northbound

import (
	"bufio"
	"context"
	"crypto/rand"
	"crypto/sha1"
	"crypto/tls"
	"encoding/base64"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"
)

const wsGUID = "258EAFA5-E914-47DA-95CA-C5AB0DC85B11"

var (
	ErrWSClosed   = errors.New("websocket closed")
	ErrWSProtocol = errors.New("websocket protocol error")
)

type ErrWSMessageTooLarge struct {
	Limit int
}

func (e *ErrWSMessageTooLarge) Error() string {
	return fmt.Sprintf("websocket message exceeds %d bytes", e.Limit)
}

type WSConn struct {
	conn            net.Conn
	br              *bufio.Reader
	bw              *bufio.Writer
	isServer        bool
	maxMessageBytes int
	writeMu         sync.Mutex
	closeOnce       sync.Once
	closed          chan struct{}
}

func wsAcceptKey(key string) string {
	h := sha1.New()
	h.Write([]byte(key + wsGUID))
	return base64.StdEncoding.EncodeToString(h.Sum(nil))
}

func wsHeaderHasToken(h http.Header, name, token string) bool {
	for _, v := range h.Values(name) {
		for _, part := range strings.Split(v, ",") {
			if strings.EqualFold(strings.TrimSpace(part), token) {
				return true
			}
		}
	}
	return false
}

func UpgradeWS(w http.ResponseWriter, r *http.Request, maxMessageBytes int) (*WSConn, error) {
	if r.Method != http.MethodGet {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return nil, errors.New("websocket upgrade requires GET")
	}
	if !wsHeaderHasToken(r.Header, "Connection", "upgrade") || !strings.EqualFold(r.Header.Get("Upgrade"), "websocket") {
		http.Error(w, "bad upgrade request", http.StatusBadRequest)
		return nil, errors.New("missing websocket upgrade headers")
	}
	key := strings.TrimSpace(r.Header.Get("Sec-WebSocket-Key"))
	if key == "" || !strings.EqualFold(strings.TrimSpace(r.Header.Get("Sec-WebSocket-Version")), "13") {
		http.Error(w, "bad websocket version", http.StatusBadRequest)
		return nil, errors.New("invalid websocket handshake headers")
	}
	hj, ok := w.(http.Hijacker)
	if !ok {
		http.Error(w, "hijack unavailable", http.StatusInternalServerError)
		return nil, errors.New("response writer does not support hijacking")
	}
	conn, rw, err := hj.Hijack()
	if err != nil {
		return nil, err
	}
	resp := "HTTP/1.1 101 Switching Protocols\r\n" +
		"Upgrade: websocket\r\n" +
		"Connection: Upgrade\r\n" +
		"Sec-WebSocket-Accept: " + wsAcceptKey(key) + "\r\n\r\n"
	if _, err := rw.WriteString(resp); err != nil {
		_ = conn.Close()
		return nil, err
	}
	if err := rw.Flush(); err != nil {
		_ = conn.Close()
		return nil, err
	}
	return &WSConn{conn: conn, br: rw.Reader, bw: rw.Writer, isServer: true, maxMessageBytes: maxMessageBytes, closed: make(chan struct{})}, nil
}

func DialWS(ctx context.Context, rawURL string, tlsCfg *tls.Config, headers http.Header) (*WSConn, *http.Response, error) {
	u, err := url.Parse(rawURL)
	if err != nil {
		return nil, nil, err
	}
	if u.Scheme != "ws" && u.Scheme != "wss" {
		return nil, nil, fmt.Errorf("unsupported websocket scheme %q", u.Scheme)
	}
	host := u.Host
	if !strings.Contains(host, ":") {
		if u.Scheme == "wss" {
			host += ":443"
		} else {
			host += ":80"
		}
	}
	hostName := u.Hostname()
	d := &net.Dialer{Timeout: 10 * time.Second}
	var conn net.Conn
	if u.Scheme == "wss" {
		cfg := &tls.Config{MinVersion: tls.VersionTLS12, ServerName: hostName}
		if tlsCfg != nil {
			cfg = tlsCfg.Clone()
			if cfg.ServerName == "" {
				cfg.ServerName = hostName
			}
			if cfg.MinVersion == 0 {
				cfg.MinVersion = tls.VersionTLS12
			}
		}
		raw, derr := d.DialContext(ctx, "tcp", host)
		if derr != nil {
			return nil, nil, derr
		}
		tconn := tls.Client(raw, cfg)
		if herr := tconn.HandshakeContext(ctx); herr != nil {
			_ = raw.Close()
			return nil, nil, herr
		}
		conn = tconn
	} else {
		raw, derr := d.DialContext(ctx, "tcp", host)
		if derr != nil {
			return nil, nil, derr
		}
		conn = raw
	}
	var keyBytes [16]byte
	_, _ = rand.Read(keyBytes[:])
	key := base64.StdEncoding.EncodeToString(keyBytes[:])
	path := u.RequestURI()
	if path == "" {
		path = "/"
	}
	var sb strings.Builder
	sb.WriteString("GET " + path + " HTTP/1.1\r\n")
	sb.WriteString("Host: " + u.Host + "\r\n")
	sb.WriteString("Upgrade: websocket\r\n")
	sb.WriteString("Connection: Upgrade\r\n")
	sb.WriteString("Sec-WebSocket-Key: " + key + "\r\n")
	sb.WriteString("Sec-WebSocket-Version: 13\r\n")
	for k, vals := range headers {
		for _, v := range vals {
			sb.WriteString(k + ": " + v + "\r\n")
		}
	}
	sb.WriteString("\r\n")
	if _, err := conn.Write([]byte(sb.String())); err != nil {
		_ = conn.Close()
		return nil, nil, err
	}
	br := bufio.NewReader(conn)
	req := &http.Request{Method: http.MethodGet}
	resp, err := http.ReadResponse(br, req)
	if err != nil {
		_ = conn.Close()
		return nil, nil, err
	}
	if resp.StatusCode != http.StatusSwitchingProtocols {
		_ = conn.Close()
		return nil, resp, fmt.Errorf("websocket upgrade failed: HTTP %d", resp.StatusCode)
	}
	if !strings.EqualFold(strings.TrimSpace(resp.Header.Get("Sec-WebSocket-Accept")), wsAcceptKey(key)) {
		_ = conn.Close()
		return nil, resp, errors.New("websocket accept key mismatch")
	}
	return &WSConn{conn: conn, br: br, bw: bufio.NewWriter(conn), isServer: false, maxMessageBytes: 1 << 20, closed: make(chan struct{})}, resp, nil
}

func (c *WSConn) SetReadDeadline(t time.Time) error { return c.conn.SetReadDeadline(t) }

func (c *WSConn) Close() error {
	var err error
	c.closeOnce.Do(func() {
		close(c.closed)
		err = c.conn.Close()
	})
	return err
}

func (c *WSConn) writeFrame(opcode byte, payload []byte) error {
	c.writeMu.Lock()
	defer c.writeMu.Unlock()
	var header []byte
	header = append(header, 0x80|opcode)
	maskBit := byte(0)
	if !c.isServer {
		maskBit = 0x80
	}
	n := len(payload)
	switch {
	case n < 126:
		header = append(header, maskBit|byte(n))
	case n <= 0xffff:
		header = append(header, maskBit|126)
		var b [2]byte
		binary.BigEndian.PutUint16(b[:], uint16(n))
		header = append(header, b[:]...)
	default:
		header = append(header, maskBit|127)
		var b [8]byte
		binary.BigEndian.PutUint64(b[:], uint64(n))
		header = append(header, b[:]...)
	}
	body := payload
	if !c.isServer {
		var mk [4]byte
		_, _ = rand.Read(mk[:])
		header = append(header, mk[:]...)
		body = make([]byte, len(payload))
		for i := range payload {
			body[i] = payload[i] ^ mk[i%4]
		}
	}
	if _, err := c.bw.Write(header); err != nil {
		return err
	}
	if len(body) > 0 {
		if _, err := c.bw.Write(body); err != nil {
			return err
		}
	}
	return c.bw.Flush()
}

func (c *WSConn) WriteText(payload []byte) error {
	return c.writeFrame(0x1, payload)
}

func (c *WSConn) writeControl(opcode byte, payload []byte) error {
	return c.writeFrame(opcode, payload)
}

func (c *WSConn) WriteClose(code uint16, reason string) error {
	buf := make([]byte, 2+len(reason))
	binary.BigEndian.PutUint16(buf[:2], code)
	copy(buf[2:], reason)
	return c.writeFrame(0x8, buf)
}

func (c *WSConn) readFrame() (fin bool, opcode byte, payload []byte, err error) {
	var h [2]byte
	if _, err = io.ReadFull(c.br, h[:]); err != nil {
		return
	}
	fin = h[0]&0x80 != 0
	opcode = h[0] & 0x0f
	masked := h[1]&0x80 != 0
	length := uint64(h[1] & 0x7f)
	switch length {
	case 126:
		var b [2]byte
		if _, err = io.ReadFull(c.br, b[:]); err != nil {
			return
		}
		length = uint64(binary.BigEndian.Uint16(b[:]))
	case 127:
		var b [8]byte
		if _, err = io.ReadFull(c.br, b[:]); err != nil {
			return
		}
		length = binary.BigEndian.Uint64(b[:])
	}
	if c.isServer && !masked {
		err = ErrWSProtocol
		return
	}
	if !c.isServer && masked {
		err = ErrWSProtocol
		return
	}
	limit := c.maxMessageBytes
	if limit <= 0 {
		limit = 1 << 20
	}
	var mask [4]byte
	if masked {
		if _, err = io.ReadFull(c.br, mask[:]); err != nil {
			return
		}
	}
	if length > uint64(limit) {
		if length <= 1<<24 {
			_, _ = io.CopyN(io.Discard, c.br, int64(length))
		}
		err = &ErrWSMessageTooLarge{Limit: limit}
		return
	}
	payload = make([]byte, length)
	if length > 0 {
		if _, err = io.ReadFull(c.br, payload); err != nil {
			return
		}
	}
	if masked {
		for i := range payload {
			payload[i] ^= mask[i%4]
		}
	}
	return
}

func (c *WSConn) ReadText() ([]byte, error) {
	var buf []byte
	inMessage := false
	for {
		fin, opcode, payload, err := c.readFrame()
		if err != nil {
			return nil, err
		}
		switch opcode {
		case 0x9:
			_ = c.writeControl(0xA, payload)
			continue
		case 0xA:
			continue
		case 0x8:
			_ = c.writeControl(0x8, nil)
			return nil, ErrWSClosed
		case 0x1:
			if inMessage {
				return nil, ErrWSProtocol
			}
			buf = append(buf[:0], payload...)
			inMessage = true
		case 0x2:
			return nil, ErrWSProtocol
		case 0x0:
			if !inMessage {
				return nil, ErrWSProtocol
			}
			if len(buf)+len(payload) > c.maxMessageBytes && c.maxMessageBytes > 0 {
				return nil, &ErrWSMessageTooLarge{Limit: c.maxMessageBytes}
			}
			buf = append(buf, payload...)
		default:
			return nil, ErrWSProtocol
		}
		if fin && inMessage {
			return buf, nil
		}
	}
}
