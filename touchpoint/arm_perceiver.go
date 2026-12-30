package touchpoint

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"os"
	"path"
	"sort"
	"strconv"
	"strings"

	"agentos/shared/sign"
)

const (
	SourceKindArmPowerNet              = "chroot-power-net-poll"
	SourceKindArmCron                  = "chroot-cron-poll"
	DefaultArmPowerNetIntervalMs int64 = 30000
	DefaultArmCronIntervalMs     int64 = 60000
	EventTypeArmPowerNetSample         = "os.power.net.sample"
	EventTypeArmPowerNetChanged        = "os.power.net.changed"
	EventTypeArmCronState              = "os.cron.state"
	EventTypeArmCronChanged            = "os.cron.changed"
	ArmEntityPowerNet                  = "power-net"
	ArmEntityCron                      = "cron"
)

var (
	armSysRootPath  = "/sys"
	armNetDevPath   = "/proc/net/dev"
	armCronFiles    = []string{"/etc/crontab", "/var/spool/cron/crontabs/root"}
	armCronDirPath  = "/etc/cron.d"
	armBatteryRoot  = "class/power_supply/battery"
	armPowerDCRoot  = "class/power_supply/dc"
	armPowerUSBRoot = "class/power_supply/usb"
	armNetClassRoot = "class/net"
)

func applyArmSourceDefaults(s *SourceConfig) {
	switch s.Kind {
	case SourceKindArmPowerNet:
		if s.IntervalMs == 0 {
			s.IntervalMs = DefaultArmPowerNetIntervalMs
		}
	case SourceKindArmCron:
		if s.IntervalMs == 0 {
			s.IntervalMs = DefaultArmCronIntervalMs
		}
	}
}

func validateArmSource(s SourceConfig) error {
	if s.IntervalMs <= 0 {
		return fmt.Errorf("touchpoint: sources.%s interval_ms must be > 0", s.Source)
	}
	return nil
}

type armPowerNetSample struct {
	BatteryStatus   string
	BatteryCapacity int
	BatteryTempC    float64
	WirelessOnline  int
	UsbOnline       int
	Wlan0Operstate  string
	Tun0Operstate   string
	Wlan0RxBytes    int64
	Wlan0TxBytes    int64
	Tun0RxBytes     int64
	Tun0TxBytes     int64
}

func armReadTrimmed(path string) string {
	raw, err := os.ReadFile(path)
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(raw))
}

func armReadInt(path string) int {
	n, _ := strconv.Atoi(armReadTrimmed(path))
	return n
}

func armParseNetDev(text string) map[string][2]int64 {
	out := map[string][2]int64{}
	for _, line := range strings.Split(text, "\n") {
		name, rest, ok := strings.Cut(line, ":")
		if !ok {
			continue
		}
		fields := strings.Fields(rest)
		if len(fields) < 9 {
			continue
		}
		rx, err1 := strconv.ParseInt(fields[0], 10, 64)
		tx, err2 := strconv.ParseInt(fields[8], 10, 64)
		if err1 != nil || err2 != nil {
			continue
		}
		out[strings.TrimSpace(name)] = [2]int64{rx, tx}
	}
	return out
}

func collectArmPowerNet() (armPowerNetSample, bool) {
	s := armPowerNetSample{
		BatteryStatus:   armReadTrimmed(path.Join(armSysRootPath, armBatteryRoot, "status")),
		BatteryCapacity: armReadInt(path.Join(armSysRootPath, armBatteryRoot, "capacity")),
		BatteryTempC:    float64(armReadInt(path.Join(armSysRootPath, armBatteryRoot, "temp"))) / 10.0,
		WirelessOnline:  armReadInt(path.Join(armSysRootPath, armPowerDCRoot, "online")),
		UsbOnline:       armReadInt(path.Join(armSysRootPath, armPowerUSBRoot, "online")),
		Wlan0Operstate:  armReadTrimmed(path.Join(armSysRootPath, armNetClassRoot, "wlan0", "operstate")),
		Tun0Operstate:   armReadTrimmed(path.Join(armSysRootPath, armNetClassRoot, "tun0", "operstate")),
	}
	if s.BatteryStatus == "" && s.BatteryCapacity == 0 && s.Wlan0Operstate == "" && s.Tun0Operstate == "" {
		return armPowerNetSample{}, false
	}
	if raw, err := os.ReadFile(armNetDevPath); err == nil {
		counters := armParseNetDev(string(raw))
		if c, ok := counters["wlan0"]; ok {
			s.Wlan0RxBytes, s.Wlan0TxBytes = c[0], c[1]
		}
		if c, ok := counters["tun0"]; ok {
			s.Tun0RxBytes, s.Tun0TxBytes = c[0], c[1]
		}
	}
	return s, true
}

func armPowerNetStateKey(s armPowerNetSample) string {
	return fmt.Sprintf("%s|%d|%d|%s|%s", s.BatteryStatus, s.WirelessOnline, s.UsbOnline, s.Wlan0Operstate, s.Tun0Operstate)
}

func armPowerNetPayload(evType string, s armPowerNetSample, nowMs int64) map[string]any {
	return map[string]any{
		"type": evType, "event_type": evType, "entity_type": ArmEntityPowerNet, "entity_id": ArmEntityPowerNet,
		"battery_status": s.BatteryStatus, "battery_capacity_pct": s.BatteryCapacity, "battery_temp_c": s.BatteryTempC,
		"wireless_online": s.WirelessOnline, "usb_online": s.UsbOnline,
		"wlan0_operstate": s.Wlan0Operstate, "tun0_operstate": s.Tun0Operstate,
		"wlan0_rx_bytes": s.Wlan0RxBytes, "wlan0_tx_bytes": s.Wlan0TxBytes,
		"tun0_rx_bytes": s.Tun0RxBytes, "tun0_tx_bytes": s.Tun0TxBytes,
		"observed_at_ms": nowMs,
	}
}

func (t *Touchpoint) observeArmPowerNet(src SourceConfig, sample armPowerNetSample, nowMs int64) {
	stateKey := armPowerNetStateKey(sample)
	kvKey := "perceiver:" + src.Source + ":pn_state"
	prev, _ := t.store.GetKV(kvKey)
	evType := ""
	switch {
	case prev == "":
		evType = EventTypeArmPowerNetSample
	case prev != stateKey:
		evType = EventTypeArmPowerNetChanged
	default:
		return
	}
	_ = t.store.PutKV(kvKey, stateKey)
	payload := armPowerNetPayload(evType, sample, nowMs)
	dedup := sign.DigestBytes([]byte(fmt.Sprintf("%s|%s|%s|%d", src.Source, evType, stateKey, nowMs)))
	t.appendOSSourceEvent(src, t.buildOSSourceEvent(src, evType, ArmEntityPowerNet, nowMs, payload, dedup))
}

func (t *Touchpoint) pollArmPowerNetSource(ctx context.Context, src SourceConfig) {
	if ctx.Err() != nil {
		return
	}
	sample, ok := collectArmPowerNet()
	if !ok {
		return
	}
	t.observeArmPowerNet(src, sample, t.now().UnixMilli())
}

func armCronDigest(files []string, dir string) (string, int, bool) {
	entries := append([]string(nil), files...)
	if dir != "" {
		if dirEntries, err := os.ReadDir(dir); err == nil {
			for _, e := range dirEntries {
				if e.IsDir() || strings.HasPrefix(e.Name(), ".") {
					continue
				}
				entries = append(entries, path.Join(dir, e.Name()))
			}
		}
	}
	sort.Strings(entries)
	h := sha256.New()
	count := 0
	for _, p := range entries {
		raw, err := os.ReadFile(p)
		if err != nil {
			continue
		}
		count++
		h.Write([]byte(p))
		h.Write([]byte{0})
		h.Write(raw)
		h.Write([]byte{0})
	}
	if count == 0 {
		return "", 0, false
	}
	return "sha256:" + hex.EncodeToString(h.Sum(nil)), count, true
}

func (t *Touchpoint) observeArmCron(src SourceConfig, digest string, count int, nowMs int64) {
	kvKey := "perceiver:" + src.Source + ":cron_state"
	prev, _ := t.store.GetKV(kvKey)
	evType := ""
	switch {
	case prev == "":
		evType = EventTypeArmCronState
	case prev != digest:
		evType = EventTypeArmCronChanged
	default:
		return
	}
	_ = t.store.PutKV(kvKey, digest)
	payload := map[string]any{
		"type": evType, "event_type": evType, "entity_type": ArmEntityCron, "entity_id": ArmEntityCron,
		"state_digest": digest, "cron_file_count": count, "observed_at_ms": nowMs,
	}
	dedup := sign.DigestBytes([]byte(fmt.Sprintf("%s|%s|%s|%d", src.Source, evType, digest, nowMs)))
	t.appendOSSourceEvent(src, t.buildOSSourceEvent(src, evType, ArmEntityCron, nowMs, payload, dedup))
}

func (t *Touchpoint) pollArmCronSource(ctx context.Context, src SourceConfig) {
	if ctx.Err() != nil {
		return
	}
	digest, count, ok := armCronDigest(armCronFiles, armCronDirPath)
	if !ok {
		return
	}
	t.observeArmCron(src, digest, count, t.now().UnixMilli())
}
