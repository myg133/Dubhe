package osops

import (
	"bufio"
	"context"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"math"
	"net"
	"os"
	"strconv"
	"strings"
	"time"
)

const (
	dbusMaxMessageSize    = 16 << 20
	dbusMaxSignatureDepth = 32
	dbusMaxSignatureLen   = 255
	dbusMaxStringLen      = 16 << 20
)

type dbusFieldSpec struct {
	code  byte
	sig   string
	value any
}

type dbusEncoder struct {
	buf []byte
}

func (e *dbusEncoder) align(n int) {
	for len(e.buf)%n != 0 {
		e.buf = append(e.buf, 0)
	}
}

func (e *dbusEncoder) writeByte(v byte) { e.buf = append(e.buf, v) }

func (e *dbusEncoder) writeU32(v uint32) {
	e.align(4)
	e.writeU32NoAlign(v)
}

func (e *dbusEncoder) writeU32NoAlign(v uint32) {
	var b [4]byte
	binary.LittleEndian.PutUint32(b[:], v)
	e.buf = append(e.buf, b[:]...)
}

func (e *dbusEncoder) writeU64(v uint64) {
	e.align(8)
	var b [8]byte
	binary.LittleEndian.PutUint64(b[:], v)
	e.buf = append(e.buf, b[:]...)
}

func (e *dbusEncoder) writeString(v string) {
	e.align(4)
	e.writeU32NoAlign(uint32(len(v)))
	e.buf = append(e.buf, v...)
	e.buf = append(e.buf, 0)
}

func (e *dbusEncoder) writeSignature(v string) {
	e.writeByte(byte(len(v)))
	e.buf = append(e.buf, v...)
	e.buf = append(e.buf, 0)
}

func (e *dbusEncoder) writeValue(sig string, v any) error {
	switch sig {
	case "s", "o":
		s, ok := v.(string)
		if !ok {
			return errors.New("dbus encode: expected string")
		}
		e.writeString(s)
	case "g":
		s, ok := v.(string)
		if !ok {
			return errors.New("dbus encode: expected signature")
		}
		if len(s) > dbusMaxSignatureLen {
			return errors.New("dbus encode: signature too long")
		}
		e.writeSignature(s)
	case "u":
		n, ok := v.(uint32)
		if !ok {
			return errors.New("dbus encode: expected uint32")
		}
		e.writeU32(n)
	case "y":
		n, ok := v.(byte)
		if !ok {
			return errors.New("dbus encode: expected byte")
		}
		e.writeByte(n)
	default:
		return fmt.Errorf("dbus encode: unsupported signature %s", sig)
	}
	return nil
}

func encodeDBusHeaderFields(fields []dbusFieldSpec) ([]byte, error) {
	var e dbusEncoder
	for _, f := range fields {
		e.align(8)
		e.writeByte(f.code)
		e.writeSignature(f.sig)
		if err := e.writeValue(f.sig, f.value); err != nil {
			return nil, err
		}
	}
	return e.buf, nil
}

type dbusDecoder struct {
	data []byte
	pos  int
}

func (d *dbusDecoder) align(n int) {
	if n <= 0 {
		return
	}
	if rem := d.pos % n; rem != 0 {
		d.pos += n - rem
	}
}

func (d *dbusDecoder) need(n int) error {
	if n < 0 || d.pos < 0 || d.pos > len(d.data) || n > len(d.data)-d.pos {
		return errors.New("dbus decode: truncated message")
	}
	return nil
}

func (d *dbusDecoder) readByte() (byte, error) {
	if err := d.need(1); err != nil {
		return 0, err
	}
	v := d.data[d.pos]
	d.pos++
	return v, nil
}

func (d *dbusDecoder) readU16() (uint16, error) {
	d.align(2)
	if err := d.need(2); err != nil {
		return 0, err
	}
	v := binary.LittleEndian.Uint16(d.data[d.pos : d.pos+2])
	d.pos += 2
	return v, nil
}

func (d *dbusDecoder) readU32() (uint32, error) {
	d.align(4)
	if err := d.need(4); err != nil {
		return 0, err
	}
	v := binary.LittleEndian.Uint32(d.data[d.pos : d.pos+4])
	d.pos += 4
	return v, nil
}

func (d *dbusDecoder) readU64() (uint64, error) {
	d.align(8)
	if err := d.need(8); err != nil {
		return 0, err
	}
	v := binary.LittleEndian.Uint64(d.data[d.pos : d.pos+8])
	d.pos += 8
	return v, nil
}

func (d *dbusDecoder) readString() (string, error) {
	n, err := d.readU32()
	if err != nil {
		return "", err
	}
	if uint64(n) > dbusMaxStringLen {
		return "", errors.New("dbus decode: string too long")
	}
	if uint64(n)+1 > uint64(len(d.data)-d.pos) {
		return "", errors.New("dbus decode: truncated string")
	}
	raw := d.data[d.pos : d.pos+int(n)]
	d.pos += int(n)
	nul := d.data[d.pos]
	d.pos++
	if nul != 0 {
		return "", errors.New("dbus decode: string missing nul terminator")
	}
	return string(raw), nil
}

func (d *dbusDecoder) readSignature() (string, error) {
	n, err := d.readByte()
	if err != nil {
		return "", err
	}
	if int(n)+1 > len(d.data)-d.pos {
		return "", errors.New("dbus decode: truncated signature")
	}
	raw := d.data[d.pos : d.pos+int(n)]
	d.pos += int(n)
	nul := d.data[d.pos]
	d.pos++
	if nul != 0 {
		return "", errors.New("dbus decode: signature missing nul terminator")
	}
	sig := string(raw)
	if err := validateSignature(sig); err != nil {
		return "", err
	}
	return sig, nil
}

func isBasicSignatureType(c byte) bool {
	switch c {
	case 'y', 'b', 'n', 'q', 'i', 'u', 'x', 't', 'd', 'h', 's', 'o', 'g', 'v':
		return true
	default:
		return false
	}
}

func isBasicKeyType(c byte) bool {
	switch c {
	case 'y', 'b', 'n', 'q', 'i', 'u', 'x', 't', 'd', 'h', 's', 'o', 'g':
		return true
	default:
		return false
	}
}

func consumeTypeAt(sig string, i int, depth int) (int, error) {
	if depth > dbusMaxSignatureDepth {
		return 0, errors.New("dbus decode: signature nesting too deep")
	}
	if i < 0 || i >= len(sig) {
		return 0, errors.New("dbus decode: truncated signature")
	}
	c := sig[i]
	i++
	switch c {
	case 'y', 'b', 'n', 'q', 'i', 'u', 'x', 't', 'd', 'h', 's', 'o', 'g', 'v':
		return i, nil
	case 'a':
		if i >= len(sig) {
			return 0, errors.New("dbus decode: array missing element type")
		}
		return consumeTypeAt(sig, i, depth+1)
	case '(':
		return consumeStructAt(sig, i, ')', depth+1)
	case '{':
		return consumeDictAt(sig, i, depth+1)
	default:
		return 0, fmt.Errorf("dbus decode: unsupported signature type %q", c)
	}
}

func consumeStructAt(sig string, i int, closing byte, depth int) (int, error) {
	count := 0
	for i < len(sig) && sig[i] != closing {
		if sig[i] == '{' {
			return 0, errors.New("dbus decode: dict entry only allowed in array")
		}
		next, err := consumeTypeAt(sig, i, depth)
		if err != nil {
			return 0, err
		}
		i = next
		count++
	}
	if i >= len(sig) || sig[i] != closing {
		return 0, errors.New("dbus decode: unterminated container signature")
	}
	if count == 0 {
		return 0, errors.New("dbus decode: empty container signature")
	}
	return i + 1, nil
}

func consumeDictAt(sig string, i int, depth int) (int, error) {
	if i >= len(sig) || !isBasicKeyType(sig[i]) {
		return 0, errors.New("dbus decode: invalid dict key type")
	}
	next, err := consumeTypeAt(sig, i, depth+1)
	if err != nil {
		return 0, err
	}
	if next >= len(sig) || sig[next] == '}' {
		return 0, errors.New("dbus decode: invalid dict entry")
	}
	if sig[next] == '{' {
		return 0, errors.New("dbus decode: nested dict entry")
	}
	valEnd, err := consumeTypeAt(sig, next, depth+1)
	if err != nil {
		return 0, err
	}
	if valEnd >= len(sig) || sig[valEnd] != '}' {
		return 0, errors.New("dbus decode: unterminated dict entry")
	}
	return valEnd + 1, nil
}

func validateSignature(sig string) error {
	if len(sig) > dbusMaxSignatureLen {
		return errors.New("dbus decode: signature too long")
	}
	i := 0
	for i < len(sig) {
		if sig[i] == '{' {
			return errors.New("dbus decode: dict entry only allowed in array")
		}
		next, err := consumeTypeAt(sig, i, 0)
		if err != nil {
			return err
		}
		i = next
	}
	return nil
}

func validateSingleType(sig string) error {
	if sig == "" {
		return errors.New("dbus decode: empty signature")
	}
	if err := validateSignature(sig); err != nil {
		return err
	}
	end, _ := consumeTypeAt(sig, 0, 0)
	if end != len(sig) {
		return errors.New("dbus decode: signature has multiple types")
	}
	return nil
}

func dbusAlignOf(sig string) int {
	if sig == "" {
		return 1
	}
	switch sig[0] {
	case 'y', 'g', 'v':
		return 1
	case 'n', 'q':
		return 2
	case 'b', 'i', 'u', 'h', 's', 'o', 'a':
		return 4
	case 'x', 't', 'd', '(', '{':
		return 8
	default:
		return 1
	}
}

func (d *dbusDecoder) decodeBasic(c byte) (any, bool, error) {
	switch c {
	case 'y':
		v, err := d.readByte()
		return v, true, err
	case 'b':
		n, err := d.readU32()
		return n != 0, true, err
	case 'n':
		n, err := d.readU16()
		return int16(n), true, err
	case 'q':
		v, err := d.readU16()
		return v, true, err
	case 'i':
		n, err := d.readU32()
		return int32(n), true, err
	case 'u', 'h':
		v, err := d.readU32()
		return v, true, err
	case 'x':
		n, err := d.readU64()
		return int64(n), true, err
	case 't':
		v, err := d.readU64()
		return v, true, err
	case 'd':
		n, err := d.readU64()
		return math.Float64frombits(n), true, err
	case 's', 'o':
		v, err := d.readString()
		return v, true, err
	case 'g':
		v, err := d.readSignature()
		return v, true, err
	default:
		return nil, false, nil
	}
}

func (d *dbusDecoder) decodeVariant(i int, depth int) (any, int, error) {
	vsig, err := d.readSignature()
	if err != nil {
		return nil, i, err
	}
	if vsig == "" {
		return nil, i, errors.New("dbus decode: empty variant signature")
	}
	v, next, err := d.decode(vsig, 0, depth+1)
	if err != nil {
		return nil, i, err
	}
	if next != len(vsig) {
		return nil, i, errors.New("dbus decode: variant signature has trailing data")
	}
	return v, i, nil
}

func (d *dbusDecoder) decodeContainer(sig string, c byte, i int, depth int) (any, int, error) {
	switch c {
	case 'v':
		return d.decodeVariant(i, depth)
	case 'a':
		if i >= len(sig) {
			return nil, i, errors.New("dbus decode: array missing element type")
		}
		end, err := consumeTypeAt(sig, i, depth+1)
		if err != nil {
			return nil, i, err
		}
		v, err := d.decodeArray(sig[i:end], depth+1)
		return v, end, err
	case '(', '{':
		start := i - 1
		end, err := consumeTypeAt(sig, start, depth+1)
		if err != nil {
			return nil, i, err
		}
		v, err := d.decodeStruct(sig[start:end], depth+1)
		return v, end, err
	default:
		return nil, i, fmt.Errorf("dbus decode: unsupported type %c", c)
	}
}

func (d *dbusDecoder) decode(sig string, i int, depth int) (any, int, error) {
	if depth > dbusMaxSignatureDepth {
		return nil, 0, errors.New("dbus decode: nesting too deep")
	}
	if i < 0 || i >= len(sig) {
		return nil, 0, errors.New("dbus decode: empty signature")
	}
	c := sig[i]
	i++
	if v, ok, err := d.decodeBasic(c); ok || err != nil {
		return v, i, err
	}
	return d.decodeContainer(sig, c, i, depth)
}

func (d *dbusDecoder) decodeType(sig string, idx *int) (any, error) {
	v, next, err := d.decode(sig, *idx, 0)
	if err != nil {
		return nil, err
	}
	*idx = next
	return v, nil
}

func (d *dbusDecoder) decodeStruct(sub string, depth int) ([]any, error) {
	d.align(8)
	i := 1
	out := []any{}
	for i < len(sub) && sub[i] != ')' && sub[i] != '}' {
		end, err := consumeTypeAt(sub, i, depth)
		if err != nil {
			return nil, err
		}
		fieldSig := sub[i:end]
		v, next, err := d.decode(fieldSig, 0, depth)
		if err != nil {
			return nil, err
		}
		if next != len(fieldSig) {
			return nil, errors.New("dbus decode: struct field signature mismatch")
		}
		out = append(out, v)
		i = end
	}
	if i >= len(sub) {
		return nil, errors.New("dbus decode: unterminated struct")
	}
	return out, nil
}

func validateArrayElement(sig string) error {
	if strings.HasPrefix(sig, "{") {
		if len(sig) < 4 || sig[len(sig)-1] != '}' {
			return errors.New("dbus decode: invalid dict signature")
		}
		end, err := consumeDictAt(sig, 1, 0)
		if err != nil {
			return err
		}
		if end != len(sig) {
			return errors.New("dbus decode: dict signature trailing data")
		}
		return nil
	}
	return validateSingleType(sig)
}

func (d *dbusDecoder) decodeArray(elemSig string, depth int) (any, error) {
	if err := validateArrayElement(elemSig); err != nil {
		return nil, err
	}
	byteLen, err := d.readU32()
	if err != nil {
		return nil, err
	}
	align := dbusAlignOf(elemSig)
	d.align(align)
	if d.pos < 0 || d.pos > len(d.data) || uint64(byteLen) > uint64(len(d.data)-d.pos) {
		return nil, errors.New("dbus decode: bad array length")
	}
	end := d.pos + int(byteLen)
	if elemSig == "y" {
		out := append([]byte(nil), d.data[d.pos:end]...)
		d.pos = end
		return out, nil
	}
	if strings.HasPrefix(elemSig, "{") {
		return d.decodeDictArray(elemSig, end, depth)
	}
	out := []any{}
	for d.pos < end {
		d.align(align)
		if d.pos >= end {
			break
		}
		v, next, err := d.decode(elemSig, 0, depth)
		if err != nil {
			return nil, err
		}
		if next != len(elemSig) || d.pos > end {
			return nil, errors.New("dbus decode: array element out of bounds")
		}
		out = append(out, v)
	}
	if d.pos != end {
		return nil, errors.New("dbus decode: array length mismatch")
	}
	return out, nil
}

func (d *dbusDecoder) decodeDictArray(elemSig string, end int, depth int) (any, error) {
	if len(elemSig) < 4 || elemSig[len(elemSig)-1] != '}' {
		return nil, errors.New("dbus decode: invalid dict signature")
	}
	inner := elemSig[1 : len(elemSig)-1]
	keyEnd, err := consumeTypeAt(inner, 0, depth)
	if err != nil {
		return nil, err
	}
	valSig := inner[keyEnd:]
	if valSig == "" {
		return nil, errors.New("dbus decode: dict missing value type")
	}
	keySig := inner[:keyEnd]
	out := map[string]any{}
	for d.pos < end {
		d.align(8)
		if d.pos >= end {
			break
		}
		key, nextKey, err := d.decode(keySig, 0, depth)
		if err != nil {
			return nil, err
		}
		if nextKey != len(keySig) {
			return nil, errors.New("dbus decode: dict key mismatch")
		}
		val, nextVal, err := d.decode(valSig, 0, depth)
		if err != nil {
			return nil, err
		}
		if nextVal != len(valSig) || d.pos > end {
			return nil, errors.New("dbus decode: dict value out of bounds")
		}
		out[fmt.Sprint(key)] = val
	}
	if d.pos != end {
		return nil, errors.New("dbus decode: dict array length mismatch")
	}
	return out, nil
}

type dbusMessage struct {
	Type      byte
	Serial    uint32
	Fields    map[byte]any
	Signature string
	Body      []byte
}

func parseDBusMessage(frame []byte) (dbusMessage, error) {
	if len(frame) < 16 {
		return dbusMessage{}, errors.New("dbus: frame too short")
	}
	if frame[0] != 'l' {
		return dbusMessage{}, errors.New("dbus: unsupported byte order")
	}
	if frame[3] != 1 {
		return dbusMessage{}, errors.New("dbus: unsupported protocol version")
	}
	bodyLen := binary.LittleEndian.Uint32(frame[4:8])
	serial := binary.LittleEndian.Uint32(frame[8:12])
	fieldsLen := binary.LittleEndian.Uint32(frame[12:16])
	if uint64(fieldsLen) > uint64(len(frame)-16) {
		return dbusMessage{}, errors.New("dbus: header fields truncated")
	}
	fieldsEnd := 16 + int(fieldsLen)
	bodyStart := fieldsEnd
	if bodyStart%8 != 0 {
		bodyStart += 8 - bodyStart%8
	}
	if bodyStart > len(frame) || uint64(bodyLen) > uint64(len(frame)-bodyStart) {
		return dbusMessage{}, errors.New("dbus: body truncated")
	}
	msg := dbusMessage{
		Type: frame[1], Serial: serial, Fields: map[byte]any{},
		Body: frame[bodyStart : bodyStart+int(bodyLen)],
	}
	if err := parseDBusHeaderFields(frame[16:fieldsEnd], &msg); err != nil {
		return dbusMessage{}, err
	}
	if sig, ok := msg.Fields[8].(string); ok {
		if err := validateSignature(sig); err != nil {
			return dbusMessage{}, err
		}
		msg.Signature = sig
	}
	if err := validateDBusMessageHeader(&msg); err != nil {
		return dbusMessage{}, err
	}
	return msg, nil
}

func validateDBusMessageHeader(msg *dbusMessage) error {
	if msg.Serial == 0 {
		return errors.New("dbus: missing serial")
	}
	switch msg.Type {
	case 1:
		if _, ok := msg.Fields[1].(string); !ok {
			return errors.New("dbus: method call missing path")
		}
		if _, ok := msg.Fields[3].(string); !ok {
			return errors.New("dbus: method call missing member")
		}
	case 2, 3:
		if _, ok := msg.Fields[5].(uint32); !ok {
			return errors.New("dbus: reply missing reply serial")
		}
	case 4:
	default:
		return errors.New("dbus: invalid message type")
	}
	return nil
}

func parseDBusHeaderFields(fields []byte, msg *dbusMessage) error {
	d := &dbusDecoder{data: fields}
	for d.pos < len(fields) {
		d.align(8)
		if d.pos >= len(fields) {
			break
		}
		code, err := d.readByte()
		if err != nil {
			return err
		}
		sig, err := d.readSignature()
		if err != nil {
			return err
		}
		if err := validateSingleType(sig); err != nil {
			return err
		}
		val, next, err := d.decode(sig, 0, 0)
		if err != nil {
			return err
		}
		if next != len(sig) || d.pos > len(fields) {
			return errors.New("dbus: header field out of bounds")
		}
		msg.Fields[code] = val
	}
	return nil
}

func dbusReadFrame(r *bufio.Reader) ([]byte, error) {
	head := make([]byte, 16)
	if _, err := io.ReadFull(r, head); err != nil {
		return nil, err
	}
	if head[0] != 'l' {
		return nil, errors.New("dbus: unsupported byte order")
	}
	bodyLen := binary.LittleEndian.Uint32(head[4:8])
	fieldsLen := binary.LittleEndian.Uint32(head[12:16])
	if uint64(fieldsLen) > dbusMaxMessageSize || uint64(bodyLen) > dbusMaxMessageSize {
		return nil, errors.New("dbus: frame too large")
	}
	bodyStart := 16 + int(fieldsLen)
	if bodyStart%8 != 0 {
		bodyStart += 8 - bodyStart%8
	}
	total := bodyStart + int(bodyLen)
	if total < 16 || total > dbusMaxMessageSize {
		return nil, errors.New("dbus: invalid frame size")
	}
	buf := make([]byte, total)
	copy(buf, head)
	if _, err := io.ReadFull(r, buf[16:]); err != nil {
		return nil, err
	}
	return buf, nil
}

type dbusConn struct {
	conn   net.Conn
	br     *bufio.Reader
	serial uint32
}

func systemBusAddress() string {
	raw := strings.TrimSpace(os.Getenv("DBUS_SYSTEM_BUS_ADDRESS"))
	if strings.HasPrefix(raw, "unix:path=") {
		return strings.TrimPrefix(strings.Split(raw, ",")[0], "unix:path=")
	}
	return "/run/dbus/system_bus_socket"
}

func applyDBusDeadline(conn net.Conn, ctx context.Context) {
	if deadline, ok := ctx.Deadline(); ok {
		_ = conn.SetDeadline(deadline)
		return
	}
	_ = conn.SetDeadline(time.Now().Add(3 * time.Second))
}

func dialDBus(ctx context.Context, address string) (*dbusConn, error) {
	var d net.Dialer
	conn, err := d.DialContext(ctx, "unix", address)
	if err != nil {
		return nil, err
	}
	applyDBusDeadline(conn, ctx)
	br := bufio.NewReader(conn)
	if err := dbusAuthenticate(conn, br, ctx); err != nil {
		_ = conn.Close()
		return nil, err
	}
	return &dbusConn{conn: conn, br: br}, nil
}

func dbusAuthenticate(conn net.Conn, br *bufio.Reader, ctx context.Context) error {
	if _, err := conn.Write([]byte{0}); err != nil {
		return err
	}
	uid := os.Getuid()
	if uid < 0 {
		uid = 0
	}
	auth := "AUTH EXTERNAL " + hex.EncodeToString([]byte(strconv.Itoa(uid))) + "\r\n"
	if _, err := conn.Write([]byte(auth)); err != nil {
		return err
	}
	line, err := br.ReadString('\n')
	if err != nil {
		return err
	}
	if !strings.HasPrefix(line, "OK") {
		return fmt.Errorf("dbus auth rejected: %s", strings.TrimSpace(line))
	}
	if _, err := conn.Write([]byte("BEGIN\r\n")); err != nil {
		return err
	}
	return nil
}

func (c *dbusConn) nextSerial() uint32 {
	c.serial++
	if c.serial == 0 {
		c.serial = 1
	}
	return c.serial
}

func (c *dbusConn) call(ctx context.Context, req dbusRequest) (any, error) {
	serial := c.nextSerial()
	msg, err := dbusBuildCallMessage(req, serial)
	if err != nil {
		return nil, err
	}
	if _, err := c.conn.Write(msg); err != nil {
		return nil, err
	}
	for {
		frame, err := dbusReadFrame(c.br)
		if err != nil {
			return nil, err
		}
		m, err := parseDBusMessage(frame)
		if err != nil {
			return nil, err
		}
		if m.Type != 2 && m.Type != 3 {
			continue
		}
		replySerial, _ := m.Fields[5].(uint32)
		if replySerial != serial {
			continue
		}
		if m.Type == 3 {
			return nil, dbusErrorMessage(m)
		}
		return dbusDecodeBody(m)
	}
}

func dbusBuildCallMessage(req dbusRequest, serial uint32) ([]byte, error) {
	fields := []dbusFieldSpec{
		{code: 1, sig: "o", value: req.Path},
		{code: 2, sig: "s", value: req.Interface},
		{code: 3, sig: "s", value: req.Member},
		{code: 6, sig: "s", value: req.Dest},
	}
	bodySig := strings.Repeat("s", len(req.Args))
	var body []byte
	if len(req.Args) > 0 {
		fields = append(fields, dbusFieldSpec{code: 8, sig: "g", value: bodySig})
		var enc dbusEncoder
		for _, a := range req.Args {
			enc.writeString(a)
		}
		body = enc.buf
	}
	fbytes, err := encodeDBusHeaderFields(fields)
	if err != nil {
		return nil, err
	}
	msg := make([]byte, 0, 16+len(fbytes)+8+len(body))
	msg = append(msg, 'l', 1, 0, 1)
	var tmp [4]byte
	binary.LittleEndian.PutUint32(tmp[:], uint32(len(body)))
	msg = append(msg, tmp[:]...)
	binary.LittleEndian.PutUint32(tmp[:], serial)
	msg = append(msg, tmp[:]...)
	binary.LittleEndian.PutUint32(tmp[:], uint32(len(fbytes)))
	msg = append(msg, tmp[:]...)
	msg = append(msg, fbytes...)
	headerLen := 16 + len(fbytes)
	for headerLen%8 != 0 {
		msg = append(msg, 0)
		headerLen++
	}
	msg = append(msg, body...)
	return msg, nil
}

type dbusRequest struct {
	Address   string
	Dest      string
	Path      string
	Interface string
	Member    string
	Args      []string
}

func dbusDecodeBody(m dbusMessage) (any, error) {
	if m.Signature == "" {
		return nil, nil
	}
	if err := validateSingleType(m.Signature); err != nil {
		return nil, err
	}
	d := &dbusDecoder{data: m.Body}
	idx := 0
	v, err := d.decodeType(m.Signature, &idx)
	if err != nil {
		return nil, err
	}
	if idx != len(m.Signature) {
		return nil, errors.New("dbus decode: body signature mismatch")
	}
	return v, nil
}

func dbusErrorMessage(m dbusMessage) error {
	name, _ := m.Fields[4].(string)
	text := ""
	if m.Signature != "" {
		if v, err := dbusDecodeBody(m); err == nil {
			text = fmt.Sprint(v)
		}
	}
	if name == "" {
		return fmt.Errorf("dbus error: %s", text)
	}
	return fmt.Errorf("dbus error %s: %s", name, text)
}

func dbusCall(ctx context.Context, req dbusRequest) (any, error) {
	if req.Address == "" {
		req.Address = systemBusAddress()
	}
	dc, err := dialDBus(ctx, req.Address)
	if err != nil {
		return nil, err
	}
	defer dc.conn.Close()
	hello := dbusRequest{
		Dest: "org.freedesktop.DBus", Path: "/org/freedesktop/DBus",
		Interface: "org.freedesktop.DBus", Member: "Hello",
	}
	if _, err := dc.call(ctx, hello); err != nil {
		return nil, fmt.Errorf("dbus hello failed: %w", err)
	}
	return dc.call(ctx, req)
}
