package osops

import (
	"bufio"
	"context"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"math"
	"net"
	"os"
	"strconv"
	"strings"
	"time"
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
	var b [4]byte
	binary.LittleEndian.PutUint32(b[:], v)
	e.buf = append(e.buf, b[:]...)
}

func (e *dbusEncoder) writeString(v string) {
	e.align(4)
	e.writeU32NoAlign(uint32(len(v) + 1))
	e.buf = append(e.buf, v...)
	e.buf = append(e.buf, 0)
}

func (e *dbusEncoder) writeU32NoAlign(v uint32) {
	var b [4]byte
	binary.LittleEndian.PutUint32(b[:], v)
	e.buf = append(e.buf, b[:]...)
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
	rem := d.pos % n
	if rem != 0 {
		d.pos += n - rem
	}
}

func (d *dbusDecoder) need(n int) error {
	if n < 0 || d.pos+n > len(d.data) {
		return errors.New("dbus decode: truncated")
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
	if n == 0 {
		return "", nil
	}
	if err := d.need(int(n)); err != nil {
		return "", err
	}
	raw := d.data[d.pos : d.pos+int(n)]
	d.pos += int(n)
	raw = raw[:len(raw)-1]
	return string(raw), nil
}

func (d *dbusDecoder) readSignature() (string, error) {
	n, err := d.readByte()
	if err != nil {
		return "", err
	}
	if n == 0 {
		return "", nil
	}
	if err := d.need(int(n)); err != nil {
		return "", err
	}
	raw := d.data[d.pos : d.pos+int(n)]
	d.pos += int(n)
	if d.pos < len(d.data) {
		d.pos++
	}
	return string(raw), nil
}

func consumeCompleteType(sig string, idx *int) string {
	start := *idx
	consumeType(sig, idx)
	return sig[start:*idx]
}

func consumeType(sig string, idx *int) {
	if *idx >= len(sig) {
		return
	}
	c := sig[*idx]
	*idx++
	switch c {
	case 'a':
		consumeType(sig, idx)
	case '(':
		for *idx < len(sig) && sig[*idx] != ')' {
			consumeType(sig, idx)
		}
		*idx++
	case '{':
		for *idx < len(sig) && sig[*idx] != '}' {
			consumeType(sig, idx)
		}
		*idx++
	}
}

func dbusAlignOf(sig string) int {
	if sig == "" {
		return 1
	}
	switch sig[0] {
	case 'y', 'g':
		return 1
	case 'n', 'q':
		return 2
	case 'b', 'i', 'u', 's', 'o', 'a', 'h':
		return 4
	case 'x', 't', 'd', '(', '{':
		return 8
	default:
		return 1
	}
}

func (d *dbusDecoder) decodeStruct(sig string) ([]any, error) {
	d.align(8)
	var out []any
	idx := 1
	for idx < len(sig) && sig[idx] != ')' && sig[idx] != '}' {
		fieldSig := consumeCompleteType(sig, &idx)
		fieldIdx := 0
		v, err := d.decodeType(fieldSig, &fieldIdx)
		if err != nil {
			return nil, err
		}
		out = append(out, v)
	}
	return out, nil
}

func (d *dbusDecoder) decodeArray(elemSig string) (any, error) {
	byteLen, err := d.readU32()
	if err != nil {
		return nil, err
	}
	align := dbusAlignOf(elemSig)
	d.align(align)
	end := d.pos + int(byteLen)
	if end > len(d.data) {
		return nil, errors.New("dbus decode: bad array length")
	}
	if elemSig == "y" {
		out := append([]byte(nil), d.data[d.pos:end]...)
		d.pos = end
		return out, nil
	}
	if strings.HasPrefix(elemSig, "{") {
		out := map[string]any{}
		inner := elemSig[1 : len(elemSig)-1]
		for d.pos < end {
			d.align(8)
			idx := 0
			key, err := d.decodeType(inner, &idx)
			if err != nil {
				return nil, err
			}
			valSig := consumeCompleteType(inner, &idx)
			valIdx := 0
			val, err := d.decodeType(valSig, &valIdx)
			if err != nil {
				return nil, err
			}
			out[fmt.Sprint(key)] = val
		}
		d.pos = end
		return out, nil
	}
	out := []any{}
	for d.pos < end {
		d.align(align)
		idx := 0
		v, err := d.decodeType(elemSig, &idx)
		if err != nil {
			return nil, err
		}
		out = append(out, v)
	}
	d.pos = end
	return out, nil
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
	case 'u':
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

func (d *dbusDecoder) decodeType(sig string, idx *int) (any, error) {
	if *idx >= len(sig) {
		return nil, errors.New("dbus decode: empty signature")
	}
	c := sig[*idx]
	*idx++
	if v, ok, err := d.decodeBasic(c); ok || err != nil {
		return v, err
	}
	switch c {
	case 'v':
		vsig, err := d.readSignature()
		if err != nil {
			return nil, err
		}
		inner := 0
		return d.decodeType(vsig, &inner)
	case 'a':
		elemSig := consumeCompleteType(sig, idx)
		return d.decodeArray(elemSig)
	case '(':
		start := *idx - 1
		end := idx
		consumeStructSig(sig, end)
		sub := sig[start:*end]
		*idx = *end
		return d.decodeStruct(sub)
	case '{':
		start := *idx - 1
		end := idx
		consumeStructSig(sig, end)
		sub := sig[start:*end]
		*idx = *end
		return d.decodeStruct(sub)
	default:
		return nil, fmt.Errorf("dbus decode: unsupported type %c", c)
	}
}

func consumeStructSig(sig string, idx *int) {
	for *idx < len(sig) && sig[*idx] != ')' && sig[*idx] != '}' {
		consumeType(sig, idx)
	}
	if *idx < len(sig) {
		*idx++
	}
}

type dbusMessage struct {
	Type      byte
	Serial    uint32
	Fields    map[byte]any
	Signature string
	Body      []byte
}

func parseDBusMessage(frame []byte) (dbusMessage, error) {
	if len(frame) < 16 || frame[0] != 'l' {
		return dbusMessage{}, errors.New("dbus: bad frame header")
	}
	bodyLen := binary.LittleEndian.Uint32(frame[4:8])
	serial := binary.LittleEndian.Uint32(frame[8:12])
	fieldsLen := int(binary.LittleEndian.Uint32(frame[12:16]))
	bodyStart := 16 + fieldsLen
	if bodyStart%8 != 0 {
		bodyStart += 8 - bodyStart%8
	}
	if bodyStart+int(bodyLen) > len(frame) {
		return dbusMessage{}, errors.New("dbus: truncated frame")
	}
	fields := frame[16 : 16+fieldsLen]
	msg := dbusMessage{Type: frame[1], Serial: serial, Fields: map[byte]any{}, Body: frame[bodyStart : bodyStart+int(bodyLen)]}
	if err := parseDBusHeaderFields(fields, &msg); err != nil {
		return dbusMessage{}, err
	}
	if sig, ok := msg.Fields[8].(string); ok {
		msg.Signature = sig
	}
	return msg, nil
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
		idx := 0
		val, err := d.decodeType(sig, &idx)
		if err != nil {
			return err
		}
		msg.Fields[code] = val
	}
	return nil
}

func dbusReadFrame(r *bufio.Reader) ([]byte, error) {
	head := make([]byte, 16)
	if _, err := readFull(r, head); err != nil {
		return nil, err
	}
	bodyLen := binary.LittleEndian.Uint32(head[4:8])
	fieldsLen := binary.LittleEndian.Uint32(head[12:16])
	bodyStart := 16 + int(fieldsLen)
	if bodyStart%8 != 0 {
		bodyStart += 8 - bodyStart%8
	}
	total := bodyStart + int(bodyLen)
	if total < 16 || total > 16<<20 {
		return nil, errors.New("dbus: invalid frame size")
	}
	buf := make([]byte, total)
	copy(buf, head)
	if _, err := readFull(r, buf[16:]); err != nil {
		return nil, err
	}
	return buf, nil
}

func readFull(r *bufio.Reader, buf []byte) (int, error) {
	total := 0
	for total < len(buf) {
		n, err := r.Read(buf[total:])
		total += n
		if err != nil {
			return total, err
		}
	}
	return total, nil
}

type dbusConn struct {
	conn net.Conn
	br   *bufio.Reader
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
	if _, err := conn.Write([]byte{0}); err != nil {
		_ = conn.Close()
		return nil, err
	}
	uid := os.Getuid()
	if uid < 0 {
		uid = 0
	}
	auth := "AUTH EXTERNAL " + hex.EncodeToString([]byte(strconv.Itoa(uid))) + "\r\n"
	if _, err := conn.Write([]byte(auth)); err != nil {
		_ = conn.Close()
		return nil, err
	}
	br := bufio.NewReader(conn)
	line, err := br.ReadString('\n')
	if err != nil || !strings.HasPrefix(line, "OK") {
		_ = conn.Close()
		if err != nil {
			return nil, err
		}
		return nil, fmt.Errorf("dbus auth rejected: %s", strings.TrimSpace(line))
	}
	if _, err := conn.Write([]byte("BEGIN\r\n")); err != nil {
		_ = conn.Close()
		return nil, err
	}
	return &dbusConn{conn: conn, br: br}, nil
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
	d := &dbusDecoder{data: m.Body}
	idx := 0
	return d.decodeType(m.Signature, &idx)
}

func dbusErrorMessage(m dbusMessage) error {
	name, _ := m.Fields[4].(string)
	body, _ := dbusDecodeBody(m)
	text := fmt.Sprint(body)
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
	serial := uint32(1)
	msg, err := dbusBuildCallMessage(req, serial)
	if err != nil {
		return nil, err
	}
	if _, err := dc.conn.Write(msg); err != nil {
		return nil, err
	}
	for {
		frame, err := dbusReadFrame(dc.br)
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
