package osops

import (
	"encoding/binary"
	"errors"
	"fmt"
	"os"
	"sort"
	"strconv"
	"strings"
)

const (
	journalObjectData  = 1
	journalObjectEntry = 3
	journalHeaderSize  = 272
	journalMaxFiles    = 32
)

type journalFileEntry struct {
	record    JournalRecord
	seq       uint64
	tsUs      uint64
	offset    uint64
	fileOrder int
}

func journalCursor(seq, tsUs, offset uint64) string {
	return fmt.Sprintf("s=%x;i=0;b=0;m=0;t=%x;x=%x", seq, tsUs, offset)
}

func parseJournalCursor(cursor string) (ts uint64, x uint64, hasT bool, hasX bool) {
	for _, part := range strings.Split(cursor, ";") {
		k, v, ok := strings.Cut(strings.TrimSpace(part), "=")
		if !ok {
			continue
		}
		switch k {
		case "t":
			n, err := strconv.ParseUint(v, 16, 64)
			if err == nil {
				ts, hasT = n, true
			}
		case "x":
			n, err := strconv.ParseUint(v, 16, 64)
			if err == nil {
				x, hasX = n, true
			}
		}
	}
	return ts, x, hasT, hasX
}

func isJournalFile(name string) bool {
	return strings.HasSuffix(name, ".journal")
}

func journalSubFiles(dir string, entries []os.DirEntry) []string {
	var out []string
	for _, e := range entries {
		if !e.IsDir() && isJournalFile(e.Name()) {
			out = append(out, dir+"/"+e.Name())
		}
	}
	return out
}

func journalFilesInDir(fs FS, dir string) ([]string, bool) {
	entries, err := fs.ReadDir(dir)
	if err != nil {
		return nil, false
	}
	var files []string
	for _, e := range entries {
		p := dir + "/" + e.Name()
		if e.IsDir() {
			sub, err := fs.ReadDir(p)
			if err != nil {
				continue
			}
			files = append(files, journalSubFiles(p, sub)...)
		} else if isJournalFile(e.Name()) {
			files = append(files, p)
		}
	}
	return files, true
}

func listJournalFiles(fs FS, dirs []string) ([]string, bool) {
	foundDir := false
	var files []string
	for _, dir := range dirs {
		got, ok := journalFilesInDir(fs, dir)
		if !ok {
			continue
		}
		foundDir = true
		files = append(files, got...)
	}
	sort.Strings(files)
	if len(files) > journalMaxFiles {
		files = files[len(files)-journalMaxFiles:]
	}
	return files, foundDir
}

func readAtExact(f File, buf []byte, off int64) error {
	_, err := f.ReadAt(buf, off)
	return err
}

func journalHeaderStart(f File, size int64) (int64, error) {
	bufLen := int64(journalHeaderSize)
	if size < bufLen {
		bufLen = size
	}
	if bufLen < 16 {
		return 0, errors.New("journal file too small")
	}
	buf := make([]byte, bufLen)
	if err := readAtExact(f, buf, 0); err != nil {
		return 0, err
	}
	if string(buf[:8]) != "LPKSHHRH" {
		return 0, errors.New("bad journal signature")
	}
	if bufLen < 96 {
		return journalHeaderSize, nil
	}
	hs := binary.LittleEndian.Uint64(buf[88:96])
	if hs < 16 || hs > uint64(size) {
		return 0, errors.New("bad journal header size")
	}
	return int64(hs), nil
}

func readJournalData(f File, fileSize int64, off int64) (string, string, bool) {
	if off < 0 || off+24 > fileSize {
		return "", "", false
	}
	var hdr [24]byte
	if err := readAtExact(f, hdr[:], off); err != nil {
		return "", "", false
	}
	if hdr[0] != journalObjectData {
		return "", "", false
	}
	if hdr[1]&0x07 != 0 {
		return "", "", false
	}
	dataSize := int64(binary.LittleEndian.Uint64(hdr[8:16]))
	if dataSize < 24 || off+dataSize > fileSize {
		return "", "", false
	}
	payloadLen := dataSize - 24
	if payloadLen > 256*1024 {
		return "", "", false
	}
	payload := make([]byte, payloadLen)
	if payloadLen > 0 {
		if err := readAtExact(f, payload, off+24); err != nil {
			return "", "", false
		}
	}
	for len(payload) > 0 && payload[len(payload)-1] == 0 {
		payload = payload[:len(payload)-1]
	}
	field, value, ok := strings.Cut(string(payload), "=")
	if !ok || field == "" {
		return "", "", false
	}
	return field, value, true
}

type journalEntryFields map[string]string

func (m journalEntryFields) put(field, value string) {
	if _, exists := m[field]; !exists {
		m[field] = value
	}
}

func readJournalEntry(f File, fileSize int64, off int64, seq uint64, realtimeUs uint64, fields journalEntryFields) (journalFileEntry, bool) {
	if len(fields) == 0 {
		return journalFileEntry{}, false
	}
	if v := fields["__REALTIME_TIMESTAMP"]; v != "" {
		if n, err := strconv.ParseUint(v, 10, 64); err == nil && n > 0 {
			realtimeUs = n
		}
	}
	unit := fields["UNIT"]
	if unit == "" {
		unit = fields["_SYSTEMD_UNIT"]
	}
	comm := fields["_COMM"]
	identifier := fields["SYSLOG_IDENTIFIER"]
	if identifier == "" {
		identifier = comm
	}
	tsUs := int64(realtimeUs)
	rec := JournalRecord{
		Cursor:      journalCursor(seq, realtimeUs, uint64(off)),
		TimestampUs: tsUs,
		TimestampMs: tsUs / 1000,
		Unit:        unit,
		Comm:        comm,
		PID:         fields["_PID"],
		Identifier:  identifier,
		Priority:    fields["PRIORITY"],
		Message:     TruncateText(fields["MESSAGE"], MaxJournalMessageRunes),
	}
	return journalFileEntry{
		record: rec, seq: seq, tsUs: realtimeUs, offset: uint64(off),
	}, true
}

func parseJournalEntryObject(f File, fileSize, off, size int64) (journalFileEntry, bool) {
	if size < 60 || off+size > fileSize {
		return journalFileEntry{}, false
	}
	buf := make([]byte, size)
	if err := readAtExact(f, buf, off); err != nil {
		return journalFileEntry{}, false
	}
	seq := binary.LittleEndian.Uint64(buf[16:24])
	realtime := binary.LittleEndian.Uint64(buf[24:32])
	items := (size - 60) / 8
	fields := journalEntryFields{}
	for i := int64(0); i < items; i++ {
		start := 60 + i*8
		item := binary.LittleEndian.Uint64(buf[start : start+8])
		if item == 0 {
			continue
		}
		dataOff := int64(item >> 16)
		field, value, ok := readJournalData(f, fileSize, dataOff)
		if ok {
			fields.put(field, value)
		}
	}
	return readJournalEntry(f, fileSize, off, seq, realtime, fields)
}

func scanJournalFile(fs FS, path string, fileOrder int, out *[]journalFileEntry) error {
	f, err := fs.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return err
	}
	size := info.Size()
	offset, err := journalHeaderStart(f, size)
	if err != nil {
		return err
	}
	for offset+16 <= size {
		var hdr [16]byte
		if err := readAtExact(f, hdr[:], offset); err != nil {
			break
		}
		objType := hdr[0]
		objSize := int64(binary.LittleEndian.Uint64(hdr[8:16]))
		if objSize < 16 || offset+objSize > size {
			break
		}
		if objType == journalObjectEntry {
			if entry, ok := parseJournalEntryObject(f, size, offset, objSize); ok {
				entry.fileOrder = fileOrder
				*out = append(*out, entry)
			}
		}
		offset += objSize
	}
	return nil
}

func collectJournalEntries(fs FS) ([]journalFileEntry, error) {
	files, foundDir := listJournalFiles(fs, []string{JournalRunDir, JournalVarDir})
	if !foundDir {
		return nil, errors.New("journal unavailable: no journal directory")
	}
	var out []journalFileEntry
	for i, path := range files {
		_ = scanJournalFile(fs, path, i, &out)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].tsUs != out[j].tsUs {
			return out[i].tsUs < out[j].tsUs
		}
		if out[i].fileOrder != out[j].fileOrder {
			return out[i].fileOrder < out[j].fileOrder
		}
		return out[i].offset < out[j].offset
	})
	return out, nil
}

func journalUnitMatches(e journalFileEntry, q JournalQuery) bool {
	if q.Unit != "" && e.record.Unit != q.Unit {
		return false
	}
	if len(q.Units) == 0 {
		return true
	}
	for _, u := range q.Units {
		if e.record.Unit == u {
			return true
		}
	}
	return false
}

func journalTimeMatches(e journalFileEntry, q JournalQuery) bool {
	if q.SinceMs > 0 && e.record.TimestampMs < q.SinceMs {
		return false
	}
	if q.UntilMs > 0 && e.record.TimestampMs > q.UntilMs {
		return false
	}
	return true
}

func journalCursorMatches(e journalFileEntry, hasCursor bool, cursorTs, cursorX uint64, hasCursorX bool) bool {
	if !hasCursor {
		return true
	}
	if hasCursorX {
		return e.tsUs > cursorTs || (e.tsUs == cursorTs && e.offset > cursorX)
	}
	return e.tsUs > cursorTs
}

func entryMatchesQuery(e journalFileEntry, q JournalQuery, hasCursor bool, cursorTs, cursorX uint64, hasCursorX bool) bool {
	return journalUnitMatches(e, q) && journalTimeMatches(e, q) && journalCursorMatches(e, hasCursor, cursorTs, cursorX, hasCursorX)
}

func queryLocalJournal(fs FS, q JournalQuery) ([]JournalRecord, error) {
	entries, err := collectJournalEntries(fs)
	if err != nil {
		return nil, err
	}
	cursorTs, cursorX, hasT, hasX := parseJournalCursor(q.AfterCursor)
	out := make([]JournalRecord, 0, len(entries))
	for _, e := range entries {
		if !entryMatchesQuery(e, q, hasT, cursorTs, cursorX, hasX) {
			continue
		}
		out = append(out, e.record)
	}
	if q.Limit > 0 && len(out) > q.Limit {
		out = out[len(out)-q.Limit:]
	}
	return out, nil
}
