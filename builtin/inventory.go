package builtin

import (
	"errors"
	"sync"
)

type InventoryInstance struct {
	ID             string `json:"id"`
	Status         string `json:"status"`
	CPU            int    `json:"cpu"`
	MemoryGB       int    `json:"memory_gb"`
	Environment    string `json:"environment"`
	CreatedAtMs    int64  `json:"created_at_ms"`
	TerminatedAtMs int64  `json:"terminated_at_ms,omitempty"`
}

type InventorySnapshot struct {
	Backend       string              `json:"backend"`
	StatePath     string              `json:"state_path,omitempty"`
	InstanceCount int                 `json:"instance_count"`
	Running       int                 `json:"running"`
	Terminated    int                 `json:"terminated"`
	Digest        string              `json:"inventory_digest"`
	Instances     []InventoryInstance `json:"instances"`
}

type InventoryProvider func() (InventorySnapshot, error)

var (
	inventoryMu        sync.RWMutex
	inventoryProviders = map[string]InventoryProvider{}
)

func RegisterInventoryProvider(key string, fn InventoryProvider) {
	inventoryMu.Lock()
	if fn == nil {
		delete(inventoryProviders, key)
	} else {
		inventoryProviders[key] = fn
	}
	inventoryMu.Unlock()
}

func SnapshotInventory(key string) (InventorySnapshot, error) {
	inventoryMu.RLock()
	fn := inventoryProviders[key]
	inventoryMu.RUnlock()
	if fn == nil {
		return InventorySnapshot{}, errors.New("simcloud inventory provider unavailable")
	}
	return fn()
}
