package osops

import (
	"encoding/binary"
	"testing"
)

type testWire struct {
	buf []byte
}

func (w *testWire) align(n int) {
	for len(w.buf)%n != 0 {
		w.buf = append(w.buf, 0)
	}
}

func (w *testWire) u32(v uint32) {
	w.align(4)
	var b [4]byte
	binary.LittleEndian.PutUint32(b[:], v)
	w.buf = append(w.buf, b[:]...)
}

func (w *testWire) u64(v uint64) {
	w.align(8)
	var b [8]byte
	binary.LittleEndian.PutUint64(b[:], v)
	w.buf = append(w.buf, b[:]...)
}

func (w *testWire) str(v string) {
	w.align(4)
	w.u32(uint32(len(v) + 1))
	w.buf = append(w.buf, v...)
	w.buf = append(w.buf, 0)
}

func (w *testWire) sig(v string) {
	w.buf = append(w.buf, byte(len(v)))
	w.buf = append(w.buf, v...)
	w.buf = append(w.buf, 0)
}

func buildUnitsBody() []byte {
	var w testWire
	w.u32(0)
	w.align(8)
	start := len(w.buf)
	w.align(8)
	w.str("cron.service")
	w.str("Regular background program processing daemon")
	w.str("loaded")
	w.str("active")
	w.str("running")
	w.str("")
	w.str("/org/freedesktop/systemd1/unit/cron_2eservice")
	w.u32(0)
	w.str("")
	w.str("/")
	w.align(8)
	w.str("ssh.service")
	w.str("OpenSSH server daemon")
	w.str("loaded")
	w.str("failed")
	w.str("failed")
	w.str("")
	w.str("/org/freedesktop/systemd1/unit/ssh_2eservice")
	w.u32(0)
	w.str("")
	w.str("/")
	binary.LittleEndian.PutUint32(w.buf[0:4], uint32(len(w.buf)-start))
	return w.buf
}

func buildFrame(msgType byte, serial uint32, fields []dbusFieldSpec, body []byte) []byte {
	fbytes, _ := encodeDBusHeaderFields(fields)
	frame := make([]byte, 0, 16+len(fbytes)+8+len(body))
	frame = append(frame, 'l', msgType, 0, 1)
	var tmp [4]byte
	binary.LittleEndian.PutUint32(tmp[:], uint32(len(body)))
	frame = append(frame, tmp[:]...)
	binary.LittleEndian.PutUint32(tmp[:], serial)
	frame = append(frame, tmp[:]...)
	binary.LittleEndian.PutUint32(tmp[:], uint32(len(fbytes)))
	frame = append(frame, tmp[:]...)
	frame = append(frame, fbytes...)
	for len(frame)%8 != 0 {
		frame = append(frame, 0)
	}
	frame = append(frame, body...)
	return frame
}

func TestDBusDecodeListUnitsReply(t *testing.T) {
	body := buildUnitsBody()
	frame := buildFrame(2, 1, []dbusFieldSpec{
		{code: 5, sig: "u", value: uint32(7)},
		{code: 8, sig: "g", value: "a(ssssssouso)"},
	}, body)
	msg, err := parseDBusMessage(frame)
	if err != nil {
		t.Fatal(err)
	}
	if msg.Type != 2 || msg.Signature != "a(ssssssouso)" {
		t.Fatalf("message header mismatch: %+v", msg)
	}
	if replySerial, _ := msg.Fields[5].(uint32); replySerial != 7 {
		t.Fatalf("reply serial mismatch: %+v", msg.Fields)
	}
	val, err := dbusDecodeBody(msg)
	if err != nil {
		t.Fatal(err)
	}
	units, err := decodeSystemdUnits(val)
	if err != nil {
		t.Fatal(err)
	}
	if len(units) != 2 || units[0].Name != "cron.service" || units[0].ActiveState != "active" || units[0].UnitPath != "/org/freedesktop/systemd1/unit/cron_2eservice" {
		t.Fatalf("units decode mismatch: %+v", units)
	}
	if units[1].Name != "ssh.service" || units[1].ActiveState != "failed" || units[1].SubState != "failed" {
		t.Fatalf("second unit mismatch: %+v", units[1])
	}
}

func buildPropsBody() []byte {
	var w testWire
	w.u32(0)
	w.align(8)
	start := len(w.buf)
	w.align(8)
	w.str("Description")
	w.sig("s")
	w.str("Cron daemon")
	w.align(8)
	w.str("ExecMainPID")
	w.sig("u")
	w.u32(741)
	w.align(8)
	w.str("ActiveEnterTimestamp")
	w.sig("t")
	w.u64(1_800_000_000_000_000)
	w.align(8)
	w.str("NRestarts")
	w.sig("u")
	w.u32(2)
	binary.LittleEndian.PutUint32(w.buf[0:4], uint32(len(w.buf)-start))
	return w.buf
}

func TestDBusDecodePropertiesGetAll(t *testing.T) {
	body := buildPropsBody()
	frame := buildFrame(2, 1, []dbusFieldSpec{
		{code: 5, sig: "u", value: uint32(9)},
		{code: 8, sig: "g", value: "a{sv}"},
	}, body)
	msg, err := parseDBusMessage(frame)
	if err != nil {
		t.Fatal(err)
	}
	val, err := dbusDecodeBody(msg)
	if err != nil {
		t.Fatal(err)
	}
	props, ok := val.(map[string]any)
	if !ok {
		t.Fatalf("props not map: %T", val)
	}
	if props["Description"] != "Cron daemon" || props["ExecMainPID"] != uint32(741) || props["NRestarts"] != uint32(2) {
		t.Fatalf("props mismatch: %+v", props)
	}
	if props["ActiveEnterTimestamp"] != uint64(1_800_000_000_000_000) {
		t.Fatalf("timestamp prop mismatch: %+v", props)
	}
}

func TestDBusCallMessageEncoding(t *testing.T) {
	msg, err := dbusBuildCallMessage(dbusRequest{
		Path: "/org/freedesktop/systemd1", Interface: "org.freedesktop.systemd1.Manager",
		Member: "LoadUnit", Dest: "org.freedesktop.systemd1", Args: []string{"cron.service"},
	}, 3)
	if err != nil {
		t.Fatal(err)
	}
	parsed, err := parseDBusMessage(msg)
	if err != nil {
		t.Fatal(err)
	}
	if parsed.Type != 1 || parsed.Signature != "s" {
		t.Fatalf("call header mismatch: %+v", parsed)
	}
	if parsed.Fields[1] != "/org/freedesktop/systemd1" || parsed.Fields[3] != "LoadUnit" || parsed.Fields[6] != "org.freedesktop.systemd1" {
		t.Fatalf("call fields mismatch: %+v", parsed.Fields)
	}
	arg, err := dbusDecodeBody(parsed)
	if err != nil || arg != "cron.service" {
		t.Fatalf("call body mismatch: %v err=%v", arg, err)
	}
}
