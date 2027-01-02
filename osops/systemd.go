package osops

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"time"
)

type SystemdUnit struct {
	Name        string
	Description string
	LoadState   string
	ActiveState string
	SubState    string
	UnitPath    string
}

type SystemdClient interface {
	ListUnits(ctx context.Context) ([]SystemdUnit, error)
	LoadUnit(ctx context.Context, unit string) (string, error)
	UnitProperties(ctx context.Context, unitPath string) (map[string]any, error)
}

type DBusSystemd struct {
	Address string
}

func (d *DBusSystemd) address() string {
	if d != nil && d.Address != "" {
		return d.Address
	}
	return systemBusAddress()
}

func (d *DBusSystemd) ListUnits(ctx context.Context) ([]SystemdUnit, error) {
	reply, err := dbusCall(ctx, dbusRequest{
		Address: d.address(), Dest: "org.freedesktop.systemd1",
		Path: "/org/freedesktop/systemd1", Interface: "org.freedesktop.systemd1.Manager", Member: "ListUnits",
	})
	if err != nil {
		return nil, err
	}
	return decodeSystemdUnits(reply)
}

func decodeSystemdUnits(reply any) ([]SystemdUnit, error) {
	arr, ok := reply.([]any)
	if !ok {
		return nil, errors.New("systemd ListUnits: unexpected reply")
	}
	out := make([]SystemdUnit, 0, len(arr))
	for _, item := range arr {
		fields, ok := item.([]any)
		if !ok || len(fields) < 10 {
			continue
		}
		out = append(out, SystemdUnit{
			Name: anyString(fields[0]), Description: anyString(fields[1]),
			LoadState: anyString(fields[2]), ActiveState: anyString(fields[3]),
			SubState: anyString(fields[4]), UnitPath: anyString(fields[6]),
		})
	}
	return out, nil
}

func (d *DBusSystemd) LoadUnit(ctx context.Context, unit string) (string, error) {
	reply, err := dbusCall(ctx, dbusRequest{
		Address: d.address(), Dest: "org.freedesktop.systemd1",
		Path: "/org/freedesktop/systemd1", Interface: "org.freedesktop.systemd1.Manager", Member: "LoadUnit",
		Args: []string{unit},
	})
	if err != nil {
		return "", err
	}
	path, ok := reply.(string)
	if !ok || path == "" {
		return "", fmt.Errorf("systemd LoadUnit: unexpected reply for %s", unit)
	}
	return path, nil
}

func (d *DBusSystemd) getProperties(ctx context.Context, unitPath, iface string) (map[string]any, error) {
	reply, err := dbusCall(ctx, dbusRequest{
		Address: d.address(), Dest: "org.freedesktop.systemd1",
		Path: unitPath, Interface: "org.freedesktop.DBus.Properties", Member: "GetAll",
		Args: []string{iface},
	})
	if err != nil {
		return nil, err
	}
	props, ok := reply.(map[string]any)
	if !ok {
		return nil, errors.New("systemd GetAll: unexpected reply")
	}
	return props, nil
}

func (d *DBusSystemd) UnitProperties(ctx context.Context, unitPath string) (map[string]any, error) {
	props, err := d.getProperties(ctx, unitPath, "org.freedesktop.systemd1.Unit")
	if err != nil {
		return nil, err
	}
	extra, err := d.getProperties(ctx, unitPath, "org.freedesktop.systemd1.Service")
	if err == nil {
		for k, v := range extra {
			if _, exists := props[k]; !exists {
				props[k] = v
			}
		}
	}
	return props, nil
}

func anyString(v any) string {
	switch t := v.(type) {
	case string:
		return t
	case uint64:
		return strconv.FormatUint(t, 10)
	case uint32:
		return strconv.FormatUint(uint64(t), 10)
	case int64:
		return strconv.FormatInt(t, 10)
	case int32:
		return strconv.FormatInt(int64(t), 10)
	case int:
		return strconv.Itoa(t)
	case bool:
		return strconv.FormatBool(t)
	default:
		return ""
	}
}

func formatSystemdTimestamp(v any) string {
	switch t := v.(type) {
	case uint64:
		if t == 0 {
			return ""
		}
		usec := int64(t)
		return time.Unix(usec/1_000_000, (usec%1_000_000)*1000).Format("Mon 2006-01-02 15:04:05 MST")
	case int64:
		if t <= 0 {
			return ""
		}
		return time.Unix(t/1_000_000, (t%1_000_000)*1000).Format("Mon 2006-01-02 15:04:05 MST")
	case string:
		return t
	default:
		return ""
	}
}
