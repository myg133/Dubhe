package scaffold

const uiDesktopGlueGo = `package anchor

import (
	"encoding/json"
	"os"
	"sync"
	"time"
)

var (
	desktopSvcMu       sync.Mutex
	desktopConfigFile  = "deploy/touchpoint.json"
	desktopSvc         *DesktopService
	desktopSvcErr      error
	desktopSvcResolved bool
)

func SetDesktopConfig(path string) {
	desktopSvcMu.Lock()
	defer desktopSvcMu.Unlock()
	desktopConfigFile = path
	desktopSvc = nil
	desktopSvcErr = nil
	desktopSvcResolved = false
}

func (b *Backend) desktopService() (*DesktopService, error) {
	desktopSvcMu.Lock()
	defer desktopSvcMu.Unlock()
	if desktopSvcResolved {
		return desktopSvc, desktopSvcErr
	}
	path := desktopConfigFile
	if env := os.Getenv("AGENTOS_ANCHOR_DESKTOP_CONFIG"); env != "" {
		path = env
	}
	cfg, err := DesktopLoadConfig(path)
	if err != nil {
		reason := DesktopReasonDesktopUnavailable
		if auditPath := DesktopPeekAuditFile(path); auditPath != "" {
			if aerr := desktopAuditInit(NewDesktopAuditLog(auditPath), time.Now(), reason); aerr != nil {
				desktopSvcErr = aerr
				desktopSvcResolved = true
				return nil, desktopSvcErr
			}
		}
		desktopSvcErr = desktopErr(reason, "")
		desktopSvcResolved = true
		return nil, desktopSvcErr
	}
	svc, err := NewDesktopService(cfg, DesktopOptions{Audit: NewDesktopAuditLog(cfg.AuditFile), Now: time.Now})
	desktopSvc = svc
	if err != nil {
		if desktopReasonCode(err) == "" || desktopReasonCode(err) == "error" {
			desktopSvcErr = desktopErr(DesktopReasonDesktopUnavailable, "")
		} else {
			desktopSvcErr = err
		}
	} else {
		desktopSvcErr = nil
	}
	desktopSvcResolved = true
	return svc, desktopSvcErr
}

func desktopToMap(v any) (map[string]any, error) {
	raw, err := json.Marshal(v)
	if err != nil {
		return nil, err
	}
	out := map[string]any{}
	if err := json.Unmarshal(raw, &out); err != nil {
		return nil, err
	}
	return out, nil
}

func (b *Backend) CallDesktopWindowList(args map[string]any) (map[string]any, error) {
	svc, err := b.desktopService()
	if err != nil {
		return nil, err
	}
	res, err := svc.WindowList(args)
	if err != nil {
		return nil, err
	}
	return desktopToMap(res)
}

func (b *Backend) CallDesktopProcessList(args map[string]any) (map[string]any, error) {
	svc, err := b.desktopService()
	if err != nil {
		return nil, err
	}
	res, err := svc.ProcessList(args)
	if err != nil {
		return nil, err
	}
	return desktopToMap(res)
}

func (b *Backend) CallDesktopScreenshot(args map[string]any) (map[string]any, error) {
	svc, err := b.desktopService()
	if err != nil {
		return nil, err
	}
	res, err := svc.Screenshot(args)
	if err != nil {
		return nil, err
	}
	return desktopToMap(res)
}

{{INPUT_BLOCK_BEGIN}}
func (b *Backend) CallDesktopWindowFocus(args map[string]any, meta AuditMeta) (map[string]any, error) {
	svc, err := b.desktopService()
	if err != nil {
		return nil, err
	}
	res, err := svc.WindowFocus(args, meta)
	if err != nil {
		return nil, err
	}
	return desktopToMap(res)
}

func (b *Backend) CallDesktopMouseClick(args map[string]any, meta AuditMeta) (map[string]any, error) {
	svc, err := b.desktopService()
	if err != nil {
		return nil, err
	}
	res, err := svc.MouseClick(args, meta)
	if err != nil {
		return nil, err
	}
	return desktopToMap(res)
}

func (b *Backend) CallDesktopMouseDrag(args map[string]any, meta AuditMeta) (map[string]any, error) {
	svc, err := b.desktopService()
	if err != nil {
		return nil, err
	}
	res, err := svc.MouseDrag(args, meta)
	if err != nil {
		return nil, err
	}
	return desktopToMap(res)
}

func (b *Backend) CallDesktopMouseScroll(args map[string]any, meta AuditMeta) (map[string]any, error) {
	svc, err := b.desktopService()
	if err != nil {
		return nil, err
	}
	res, err := svc.MouseScroll(args, meta)
	if err != nil {
		return nil, err
	}
	return desktopToMap(res)
}

func (b *Backend) CallDesktopKeyPress(args map[string]any, meta AuditMeta) (map[string]any, error) {
	svc, err := b.desktopService()
	if err != nil {
		return nil, err
	}
	res, err := svc.KeyPress(args, meta)
	if err != nil {
		return nil, err
	}
	return desktopToMap(res)
}

func (b *Backend) CallDesktopTypeText(args map[string]any, meta AuditMeta) (map[string]any, error) {
	svc, err := b.desktopService()
	if err != nil {
		return nil, err
	}
	res, err := svc.TypeText(args, meta)
	if err != nil {
		return nil, err
	}
	return desktopToMap(res)
}
{{INPUT_BLOCK_END}}
`
