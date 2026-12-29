package northbound

import (
	"agentos/core/hub"
)

func (s *Server) callbackBackend() hub.CallbackBackend {
	return s.callback
}

func (s *Server) CallbackBackend() hub.CallbackBackend {
	return s.callback
}

func (s *Server) callbackEnabled() bool {
	return s.callback != nil && s.callback.CallbackEnabled()
}

func fallbackCallbackNotify(decl *hub.CallbackDeclaration) *hub.CallbackNotify {
	if decl == nil || decl.Notify == nil {
		return nil
	}
	cp := *decl.Notify
	return &cp
}

func (s *Server) registerHelloCallback(ident hub.Identity, payload HelloPayload, traceID string) (*hub.CallbackWelcome, *hub.HubError) {
	if payload.Callback == nil {
		return nil, nil
	}
	if s.callback == nil {
		return &hub.CallbackWelcome{
			State: hub.CallbackStateRejected, Reason: "disabled", Notify: fallbackCallbackNotify(payload.Callback),
		}, nil
	}
	res, herr := s.callback.CallbackRegister(s.ctx, ident, hub.CallbackRegisterRequest{
		ClientID: payload.ClientID, Source: hub.CallbackSourceNative, WireProfile: hub.CallbackProfileNative,
		CorrelationID: traceID, Declaration: *payload.Callback,
	})
	if herr != nil {
		return nil, herr
	}
	welcome := res.Welcome
	return &welcome, nil
}

func (s *Server) onCallbackStatus(ev hub.CallbackStatusEvent) {
	if ev.CallbackID == "" {
		return
	}
	for _, sess := range s.store.ListSessions() {
		if sess.Identity.Subject != ev.Subject || sess.ClientID != ev.ClientID {
			continue
		}
		env, err := NewEnvelope(TypeCallbackStatus, sess.ID, "", "", map[string]any{
			"callback_id": ev.CallbackID, "state": ev.State, "reason": ev.Reason, "expires_at_ms": ev.ExpiresAtMs,
		})
		if err != nil {
			continue
		}
		if raw, merr := MarshalEnvelope(env); merr == nil {
			select {
			case sess.Out <- raw:
				continue
			default:
			}
		}
		sess.AppendPull(PullEvent{
			Type: env.Type, Topic: "callback", TsMs: env.TsMs, SessionID: sess.ID, Payload: env.Payload,
		})
	}
}
