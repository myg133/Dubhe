package osops

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"os"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/klauspost/compress/zstd"
)

const (
	journalObjectData          = 1
	journalObjectEntry         = 3
	journalHeaderMinSize       = 208
	journalHeaderReadSize      = 280
	journalHeaderMaxSize       = 4096
	journalIncompatCompact     = 1 << 4
	journalIncompatKnownMask   = 0x1f
	journalDataHeaderRegular   = 64
	journalDataHeaderCompact   = 72
	journalEntryHeaderSize     = 64
	journalEntryItemRegular    = 16
	journalEntryItemCompact    = 4
	journalMaxDataObjectBytes  = 8 << 20
	journalCompressedFlagsMask = 0x07
	journalCompressedXZ        = 1 << 0
	journalCompressedLZ4       = 1 << 1
	journalCompressedZSTD      = 1 << 2
)

type journalHeader struct {
	headerSize       int64
	incompatible     uint32
	compact          bool
	tailObjectOffset int64
	nEntries         uint64
	headRealtimeUs   uint64
	tailRealtimeUs   uint64
}

type journalFileInfo struct {
	path    string
	name    string
	active  bool
	modTime time.Time
}

type journalCandidate struct {
	info   journalFileInfo
	header journalHeader
}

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
	return strings.HasSuffix(name, ".journal") || strings.HasSuffix(name, ".journal~")
}

func journalFileFromEntry(dir string, e os.DirEntry) journalFileInfo {
	info := journalFileInfo{
		path: dir + "/" + e.Name(), name: e.Name(),
		active: e.Name() == "system.journal",
	}
	if fi, err := e.Info(); err == nil && fi != nil {
		info.modTime = fi.ModTime()
	}
	return info
}

func journalFilesFromEntries(dir string, entries []os.DirEntry) []journalFileInfo {
	var out []journalFileInfo
	for _, e := range entries {
		if !e.IsDir() && isJournalFile(e.Name()) {
			out = append(out, journalFileFromEntry(dir, e))
		}
	}
	return out
}

func journalFilesInDir(fs FS, dir string) ([]journalFileInfo, bool) {
	entries, err := fs.ReadDir(dir)
	if err != nil {
		return nil, false
	}
	var files []journalFileInfo
	for _, e := range entries {
		p := dir + "/" + e.Name()
		if e.IsDir() {
			sub, err := fs.ReadDir(p)
			if err != nil {
				continue
			}
			files = append(files, journalFilesFromEntries(p, sub)...)
		} else if isJournalFile(e.Name()) {
			files = append(files, journalFileFromEntry(dir, e))
		}
	}
	return files, true
}

func listJournalFiles(fs FS, dirs []string) ([]journalFileInfo, bool) {
	foundDir := false
	var files []journalFileInfo
	for _, dir := range dirs {
		got, ok := journalFilesInDir(fs, dir)
		if !ok {
			continue
		}
		foundDir = true
		files = append(files, got...)
	}
	sort.SliceStable(files, func(i, j int) bool {
		if files[i].active != files[j].active {
			return files[i].active
		}
		if !files[i].modTime.Equal(files[j].modTime) {
			return files[i].modTime.After(files[j].modTime)
		}
		return files[i].name > files[j].name
	})
	return files, foundDir
}

func readAtExact(f File, buf []byte, off int64) error {
	if off < 0 {
		return errors.New("negative read offset")
	}
	n, err := f.ReadAt(buf, off)
	if err != nil && n < len(buf) {
		return err
	}
	if n != len(buf) {
		return errors.New("short read")
	}
	return nil
}

func validateHeaderOffsets(hdr journalHeader, size int64) error {
	if hdr.tailObjectOffset != 0 {
		if hdr.tailObjectOffset < hdr.headerSize || hdr.tailObjectOffset+16 > size {
			return fmt.Errorf("invalid journal tail object offset %d", hdr.tailObjectOffset)
		}
	}
	if hdr.nEntries > 0 && hdr.tailObjectOffset == 0 {
		return errors.New("journal header has entries but no tail object")
	}
	return nil
}

func parseJournalHeader(buf []byte, size int64) (journalHeader, error) {
	if string(buf[:8]) != "LPKSHHRH" {
		return journalHeader{}, errors.New("bad journal signature")
	}
	if len(buf) < 160 {
		return journalHeader{}, errors.New("journal header too small")
	}
	incompatible := binary.LittleEndian.Uint32(buf[12:16])
	if incompatible&^uint32(journalIncompatKnownMask) != 0 {
		return journalHeader{}, fmt.Errorf("unsupported journal incompatible flags 0x%x", incompatible)
	}
	headerSize := int64(binary.LittleEndian.Uint64(buf[88:96]))
	if headerSize < journalHeaderMinSize || headerSize > size || headerSize > journalHeaderMaxSize || headerSize%8 != 0 {
		return journalHeader{}, fmt.Errorf("invalid journal header size %d", headerSize)
	}
	hdr := journalHeader{
		headerSize: headerSize, incompatible: incompatible,
		compact: incompatible&journalIncompatCompact != 0,
	}
	hdr.tailObjectOffset = int64(binary.LittleEndian.Uint64(buf[136:144]))
	hdr.nEntries = binary.LittleEndian.Uint64(buf[152:160])
	hdr.headRealtimeUs = binary.LittleEndian.Uint64(buf[184:192])
	hdr.tailRealtimeUs = binary.LittleEndian.Uint64(buf[192:200])
	if err := validateHeaderOffsets(hdr, size); err != nil {
		return journalHeader{}, err
	}
	return hdr, nil
}

func readJournalHeader(f File, size int64) (journalHeader, error) {
	if size < journalHeaderMinSize {
		return journalHeader{}, errors.New("journal file too small")
	}
	readLen := int64(journalHeaderReadSize)
	if size < readLen {
		readLen = size
	}
	buf := make([]byte, readLen)
	if err := readAtExact(f, buf, 0); err != nil {
		return journalHeader{}, err
	}
	return parseJournalHeader(buf, size)
}

func align8Int64(v int64) int64 {
	if v%8 == 0 {
		return v
	}
	return v + 8 - v%8
}

func journalDataHeaderLen(hdr journalHeader) int64 {
	if hdr.compact {
		return journalDataHeaderCompact
	}
	return journalDataHeaderRegular
}

func readJournalData(f File, fileSize int64, hdr journalHeader, off int64) (string, string, error) {
	if off < hdr.headerSize || off+16 > fileSize {
		return "", "", fmt.Errorf("journal data object offset out of range: %d", off)
	}
	var oh [16]byte
	if err := readAtExact(f, oh[:], off); err != nil {
		return "", "", err
	}
	if oh[0] != journalObjectData {
		return "", "", fmt.Errorf("journal data object expected at %d, got type %d", off, oh[0])
	}
	flags := oh[1]
	objSize := int64(binary.LittleEndian.Uint64(oh[8:16]))
	if objSize < 16 || objSize > fileSize-off {
		return "", "", fmt.Errorf("journal data object invalid size %d at %d", objSize, off)
	}
	if flags&^byte(journalCompressedFlagsMask) != 0 {
		return "", "", fmt.Errorf("journal data object unsupported flags 0x%x at %d", flags, off)
	}
	dataHdr := journalDataHeaderLen(hdr)
	if objSize < dataHdr {
		return "", "", fmt.Errorf("journal data object too small %d at %d", objSize, off)
	}
	payloadLen := objSize - dataHdr
	if payloadLen > journalMaxDataObjectBytes {
		return "", "", fmt.Errorf("journal data object too large %d at %d", payloadLen, off)
	}
	payload := make([]byte, payloadLen)
	if payloadLen > 0 {
		if err := readAtExact(f, payload, off+dataHdr); err != nil {
			return "", "", err
		}
	}
	payload, err := decodeJournalDataPayload(payload, flags&journalCompressedFlagsMask, off)
	if err != nil {
		return "", "", err
	}
	field, value, ok := strings.Cut(string(payload), "=")
	if !ok || field == "" {
		return "", "", fmt.Errorf("journal data object payload malformed at %d", off)
	}
	return field, value, nil
}

func decodeJournalDataPayload(payload []byte, flags byte, off int64) ([]byte, error) {
	if flags == 0 {
		return payload, nil
	}
	if flags&(flags-1) != 0 {
		return nil, fmt.Errorf("journal data object has invalid compressed flags 0x%x at %d", flags, off)
	}
	switch flags {
	case journalCompressedZSTD:
		return decodeJournalZSTD(payload, off)
	case journalCompressedXZ:
		return nil, fmt.Errorf("journal data object compressed with unsupported format xz (flags=0x%x) at %d", flags, off)
	case journalCompressedLZ4:
		return nil, fmt.Errorf("journal data object compressed with unsupported format lz4 (flags=0x%x) at %d", flags, off)
	default:
		return nil, fmt.Errorf("journal data object compressed with unsupported format (flags=0x%x) at %d", flags, off)
	}
}

func decodeJournalZSTD(payload []byte, off int64) ([]byte, error) {
	dec, err := zstd.NewReader(bytes.NewReader(payload),
		zstd.WithDecoderConcurrency(1),
		zstd.WithDecoderLowmem(true),
		zstd.WithDecoderMaxWindow(uint64(journalMaxDataObjectBytes)),
		zstd.WithDecoderMaxMemory(uint64(journalMaxDataObjectBytes)),
	)
	if err != nil {
		return nil, fmt.Errorf("journal data object compressed zstd decoder init failed at %d: %w", off, err)
	}
	defer dec.Close()
	out, err := io.ReadAll(io.LimitReader(dec, journalMaxDataObjectBytes+1))
	if err != nil {
		return nil, fmt.Errorf("journal data object compressed zstd decode failed at %d: %w", off, err)
	}
	if len(out) > journalMaxDataObjectBytes {
		return nil, fmt.Errorf("journal data object compressed zstd payload too large at %d", off)
	}
	return out, nil
}

func buildJournalEntry(off int64, seq, realtime uint64, fields map[string]string) journalFileEntry {
	if v := fields["__REALTIME_TIMESTAMP"]; v != "" {
		if n, err := strconv.ParseUint(v, 10, 64); err == nil && n > 0 {
			realtime = n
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
	tsUs := int64(realtime)
	rec := JournalRecord{
		Cursor:      journalCursor(seq, realtime, uint64(off)),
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
		record: rec, seq: seq, tsUs: realtime, offset: uint64(off),
	}
}

func parseJournalEntryObject(f File, fileSize, off, objSize int64, hdr journalHeader, fileOrder int) (journalFileEntry, error) {
	if objSize < journalEntryHeaderSize || off+objSize > fileSize {
		return journalFileEntry{}, fmt.Errorf("invalid journal entry object size %d at %d", objSize, off)
	}
	buf := make([]byte, objSize)
	if err := readAtExact(f, buf, off); err != nil {
		return journalFileEntry{}, err
	}
	seq := binary.LittleEndian.Uint64(buf[16:24])
	realtime := binary.LittleEndian.Uint64(buf[24:32])
	itemWidth := int64(journalEntryItemRegular)
	if hdr.compact {
		itemWidth = journalEntryItemCompact
	}
	if (objSize-journalEntryHeaderSize)%itemWidth != 0 {
		return journalFileEntry{}, fmt.Errorf("journal entry item table misaligned at %d", off)
	}
	nItems := (objSize - journalEntryHeaderSize) / itemWidth
	fields := map[string]string{}
	for i := int64(0); i < nItems; i++ {
		pos := journalEntryHeaderSize + i*itemWidth
		var dataOff int64
		if hdr.compact {
			dataOff = int64(binary.LittleEndian.Uint32(buf[pos : pos+4]))
		} else {
			dataOff = int64(binary.LittleEndian.Uint64(buf[pos : pos+8]))
		}
		if dataOff <= 0 {
			return journalFileEntry{}, fmt.Errorf("journal entry invalid item offset at %d", off)
		}
		field, value, err := readJournalData(f, fileSize, hdr, dataOff)
		if err != nil {
			return journalFileEntry{}, fmt.Errorf("journal entry at %d item %d: %w", off, i, err)
		}
		if _, exists := fields[field]; !exists {
			fields[field] = value
		}
	}
	entry := buildJournalEntry(off, seq, realtime, fields)
	entry.fileOrder = fileOrder
	return entry, nil
}

func readJournalObject(f File, path string, size, offset int64, hdr journalHeader, fileOrder int) (journalFileEntry, int64, bool, error) {
	if offset+16 > size {
		return journalFileEntry{}, 0, false, fmt.Errorf("journal %s: truncated object header at %d", path, offset)
	}
	var oh [16]byte
	if err := readAtExact(f, oh[:], offset); err != nil {
		return journalFileEntry{}, 0, false, fmt.Errorf("journal %s: read object at %d: %w", path, offset, err)
	}
	objType := oh[0]
	objSize := int64(binary.LittleEndian.Uint64(oh[8:16]))
	if objSize < 16 || objSize > size-offset {
		return journalFileEntry{}, 0, false, fmt.Errorf("journal %s: invalid object size %d at %d", path, objSize, offset)
	}
	if objType != journalObjectEntry {
		return journalFileEntry{}, objSize, false, nil
	}
	entry, err := parseJournalEntryObject(f, size, offset, objSize, hdr, fileOrder)
	if err != nil {
		return journalFileEntry{}, 0, false, fmt.Errorf("journal %s: %w", path, err)
	}
	return entry, objSize, true, nil
}

func scanJournalFile(fs FS, cand journalCandidate, fileOrder int, out *[]journalFileEntry) error {
	info := cand.info
	hdr := cand.header
	if hdr.nEntries == 0 {
		return nil
	}
	f, err := fs.Open(info.path)
	if err != nil {
		return fmt.Errorf("journal %s: %w", info.path, err)
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		return fmt.Errorf("journal %s: %w", info.path, err)
	}
	size := st.Size()
	var parsed uint64
	offset := hdr.headerSize
	for offset <= hdr.tailObjectOffset {
		entry, objSize, isEntry, err := readJournalObject(f, info.path, size, offset, hdr, fileOrder)
		if err != nil {
			return err
		}
		if isEntry {
			*out = append(*out, entry)
			parsed++
		}
		if offset == hdr.tailObjectOffset {
			break
		}
		next := align8Int64(offset + objSize)
		if next <= offset || next > hdr.tailObjectOffset {
			return fmt.Errorf("journal %s: invalid next object offset %d after %d", info.path, next, offset)
		}
		offset = next
	}
	if parsed != hdr.nEntries {
		return fmt.Errorf("journal %s: parsed %d entries, header declares %d", info.path, parsed, hdr.nEntries)
	}
	return nil
}

func readJournalCandidate(fs FS, info journalFileInfo) (journalCandidate, error) {
	f, err := fs.Open(info.path)
	if err != nil {
		return journalCandidate{}, fmt.Errorf("journal %s: %w", info.path, err)
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		return journalCandidate{}, fmt.Errorf("journal %s: %w", info.path, err)
	}
	hdr, err := readJournalHeader(f, st.Size())
	if err != nil {
		return journalCandidate{}, fmt.Errorf("journal %s: %w", info.path, err)
	}
	return journalCandidate{info: info, header: hdr}, nil
}

func journalWindowBounds(q JournalQuery) (bool, uint64, uint64) {
	if q.SinceMs <= 0 && q.UntilMs <= 0 {
		return false, 0, 0
	}
	sinceUs := uint64(0)
	if q.SinceMs > 0 {
		sinceUs = uint64(q.SinceMs) * 1000
	}
	untilUs := ^uint64(0)
	if q.UntilMs > 0 {
		untilUs = uint64(q.UntilMs)*1000 + 999
	}
	return true, sinceUs, untilUs
}

func headerHasNoRealtimeRange(hdr journalHeader) bool {
	return hdr.headRealtimeUs == 0 || hdr.tailRealtimeUs == 0
}

func headerIntersectsWindow(hdr journalHeader, sinceUs, untilUs uint64) bool {
	if hdr.nEntries == 0 {
		return false
	}
	if headerHasNoRealtimeRange(hdr) {
		return true
	}
	if hdr.tailRealtimeUs < sinceUs || hdr.headRealtimeUs > untilUs {
		return false
	}
	return true
}

func sortJournalCandidates(candidates []journalCandidate) {
	sort.SliceStable(candidates, func(i, j int) bool {
		if candidates[i].header.headRealtimeUs != candidates[j].header.headRealtimeUs {
			return candidates[i].header.headRealtimeUs < candidates[j].header.headRealtimeUs
		}
		if candidates[i].info.active != candidates[j].info.active {
			return !candidates[i].info.active
		}
		return candidates[i].info.name < candidates[j].info.name
	})
}

func selectJournalCandidates(fs FS, dirs []string, q JournalQuery, nowMs int64) ([]journalCandidate, error) {
	if q.SinceMs > nowMs {
		return nil, fmt.Errorf("journal has no files covering requested window since_ms=%d until_ms=%d", q.SinceMs, q.UntilMs)
	}
	files, foundDir := listJournalFiles(fs, dirs)
	if !foundDir || len(files) == 0 {
		return nil, errors.New("journal files unavailable: no journal directory or files")
	}
	candidates := make([]journalCandidate, 0, len(files))
	for _, info := range files {
		cand, err := readJournalCandidate(fs, info)
		if err != nil {
			return nil, err
		}
		candidates = append(candidates, cand)
	}
	windowed, sinceUs, untilUs := journalWindowBounds(q)
	if !windowed {
		sortJournalCandidates(candidates)
		return candidates, nil
	}
	selected := make([]journalCandidate, 0, len(candidates))
	for _, cand := range candidates {
		if headerIntersectsWindow(cand.header, sinceUs, untilUs) {
			selected = append(selected, cand)
		}
	}
	if len(selected) == 0 {
		return nil, nil
	}
	sortJournalCandidates(selected)
	return selected, nil
}

func collectJournalEntries(fs FS, dirs []string, q JournalQuery, nowMs int64) ([]journalFileEntry, error) {
	selected, err := selectJournalCandidates(fs, dirs, q, nowMs)
	if err != nil {
		return nil, err
	}
	if len(selected) == 0 {
		return nil, nil
	}
	var out []journalFileEntry
	for i, cand := range selected {
		if err := scanJournalFile(fs, cand, i, &out); err != nil {
			return nil, err
		}
	}
	windowed, _, _ := journalWindowBounds(q)
	if len(out) == 0 {
		if windowed {
			return nil, nil
		}
		return nil, errors.New("journal contains no entries")
	}
	sort.SliceStable(out, func(i, j int) bool {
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

func queryLocalJournal(fs FS, dirs []string, q JournalQuery, nowMs int64) ([]JournalRecord, error) {
	entries, err := collectJournalEntries(fs, dirs, q, nowMs)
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
