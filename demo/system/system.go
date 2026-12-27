package system

import (
	"encoding/json"
	"fmt"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	MinSeverity              = 1
	MaxSeverity              = 4
	DefaultSeverity          = 3
	AlertStatusFiring        = "firing"
	TicketStatusOpen         = "open"
	TicketStatusAcknowledged = "acknowledged"
	TicketStatusClosed       = "closed"
	ActionTypeAck            = "ack"
	ActionTypeClose          = "close"
	ActionTypeReopen         = "reopen"
)

type Alert struct {
	ID        string `json:"id"`
	Seq       int64  `json:"seq"`
	Title     string `json:"title"`
	Severity  int    `json:"severity"`
	Service   string `json:"service"`
	Status    string `json:"status"`
	TicketID  string `json:"ticket_id"`
	CreatedAt int64  `json:"created_at_ms"`
	UpdatedAt int64  `json:"updated_at_ms"`
}

type Action struct {
	Type   string `json:"type"`
	Actor  string `json:"actor"`
	Note   string `json:"note,omitempty"`
	AtMs   int64  `json:"at_ms"`
	CallNo int64  `json:"call_no"`
}

type Ticket struct {
	ID        string   `json:"id"`
	AlertID   string   `json:"alert_id"`
	Title     string   `json:"title"`
	Status    string   `json:"status"`
	CreatedAt int64    `json:"created_at_ms"`
	UpdatedAt int64    `json:"updated_at_ms"`
	AckedBy   string   `json:"acked_by,omitempty"`
	AckedAt   int64    `json:"acked_at_ms,omitempty"`
	ClosedBy  string   `json:"closed_by,omitempty"`
	ClosedAt  int64    `json:"closed_at_ms,omitempty"`
	Actions   []Action `json:"actions"`
}

type System struct {
	mu        sync.Mutex
	seq       int64
	alertSeq  int64
	ticketSeq int64
	alerts    map[string]*Alert
	tickets   map[string]*Ticket
	now       func() time.Time
}

func New() *System {
	return &System{
		alerts:  map[string]*Alert{},
		tickets: map[string]*Ticket{},
		now:     time.Now,
	}
}

func (s *System) nowMs() int64 { return s.now().UnixMilli() }

func (s *System) CreateAlert(title string, severity int, service string) (Alert, Ticket) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if severity < MinSeverity || severity > MaxSeverity {
		severity = DefaultSeverity
	}
	now := s.nowMs()
	s.seq++
	s.alertSeq++
	s.ticketSeq++
	alertID := fmt.Sprintf("ALT-%04d", s.alertSeq)
	ticketID := fmt.Sprintf("TKT-%04d", s.ticketSeq)
	if strings.TrimSpace(title) == "" {
		title = "unspecified alert"
	}
	if strings.TrimSpace(service) == "" {
		service = "unknown"
	}
	t := &Ticket{
		ID:        ticketID,
		AlertID:   alertID,
		Title:     title,
		Status:    TicketStatusOpen,
		CreatedAt: now,
		UpdatedAt: now,
		Actions:   []Action{},
	}
	a := &Alert{
		ID:        alertID,
		Seq:       s.seq,
		Title:     title,
		Severity:  severity,
		Service:   service,
		Status:    AlertStatusFiring,
		TicketID:  ticketID,
		CreatedAt: now,
		UpdatedAt: now,
	}
	s.alerts[alertID] = a
	s.tickets[ticketID] = t
	return *a, copyTicket(t)
}

func copyTicket(t *Ticket) Ticket {
	c := *t
	c.Actions = append([]Action(nil), t.Actions...)
	return c
}

func copyAlert(a *Alert) Alert { return *a }

func (s *System) AlertsAfter(afterSeq int64) ([]Alert, int64) {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]Alert, 0, len(s.alerts))
	for _, a := range s.alerts {
		if a.Seq > afterSeq {
			out = append(out, copyAlert(a))
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Seq < out[j].Seq })
	return out, s.seq
}

func (s *System) GetAlert(id string) (Alert, *Ticket, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	a, ok := s.alerts[id]
	if !ok {
		return Alert{}, nil, false
	}
	t := copyTicket(s.tickets[a.TicketID])
	return copyAlert(a), &t, true
}

func (s *System) GetTicket(id string) (Ticket, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	t, ok := s.tickets[id]
	if !ok {
		return Ticket{}, false
	}
	return copyTicket(t), true
}

type ErrTicketState struct {
	ID     string
	Status string
	Op     string
}

func (e *ErrTicketState) Error() string {
	return fmt.Sprintf("ticket %s is %s; cannot %s", e.ID, e.Status, e.Op)
}

type ErrTicketNotFound struct{ ID string }

func (e *ErrTicketNotFound) Error() string { return "ticket not found: " + e.ID }

func (s *System) AckTicket(id, actor, note string) (Ticket, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	t, ok := s.tickets[id]
	if !ok {
		return Ticket{}, &ErrTicketNotFound{ID: id}
	}
	if t.Status != TicketStatusOpen {
		return Ticket{}, &ErrTicketState{ID: id, Status: t.Status, Op: ActionTypeAck}
	}
	now := s.nowMs()
	s.seq++
	t.Status = TicketStatusAcknowledged
	t.AckedBy = actor
	t.AckedAt = now
	t.UpdatedAt = now
	t.Actions = append(t.Actions, Action{Type: ActionTypeAck, Actor: actor, Note: note, AtMs: now, CallNo: s.seq})
	return copyTicket(t), nil
}

func (s *System) CloseTicket(id, actor, resolution string) (Ticket, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	t, ok := s.tickets[id]
	if !ok {
		return Ticket{}, &ErrTicketNotFound{ID: id}
	}
	if t.Status == TicketStatusClosed {
		return Ticket{}, &ErrTicketState{ID: id, Status: t.Status, Op: ActionTypeClose}
	}
	now := s.nowMs()
	s.seq++
	t.Status = TicketStatusClosed
	t.ClosedBy = actor
	t.ClosedAt = now
	t.UpdatedAt = now
	t.Actions = append(t.Actions, Action{Type: ActionTypeClose, Actor: actor, Note: resolution, AtMs: now, CallNo: s.seq})
	return copyTicket(t), nil
}

func (s *System) ReopenTicket(id, actor, note string) (Ticket, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	t, ok := s.tickets[id]
	if !ok {
		return Ticket{}, &ErrTicketNotFound{ID: id}
	}
	if t.Status != TicketStatusAcknowledged {
		return Ticket{}, &ErrTicketState{ID: id, Status: t.Status, Op: ActionTypeReopen}
	}
	now := s.nowMs()
	s.seq++
	t.Status = TicketStatusOpen
	t.AckedBy = ""
	t.AckedAt = 0
	t.UpdatedAt = now
	t.Actions = append(t.Actions, Action{Type: ActionTypeReopen, Actor: actor, Note: note, AtMs: now, CallNo: s.seq})
	return copyTicket(t), nil
}

func (s *System) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, http.StatusOK, map[string]any{"status": "ok"})
	})
	mux.HandleFunc("POST /api/alerts", s.handleCreateAlert)
	mux.HandleFunc("GET /api/alerts", s.handleListAlerts)
	mux.HandleFunc("GET /api/alerts/{id}", s.handleGetAlert)
	mux.HandleFunc("GET /api/tickets/{id}", s.handleGetTicket)
	mux.HandleFunc("POST /api/tickets/{id}/ack", s.handleAckTicket)
	mux.HandleFunc("POST /api/tickets/{id}/reopen", s.handleReopenTicket)
	mux.HandleFunc("POST /api/tickets/{id}/close", s.handleCloseTicket)
	return mux
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func writeErr(w http.ResponseWriter, status int, code, msg string) {
	writeJSON(w, status, map[string]any{"error": code, "message": msg})
}

func (s *System) handleCreateAlert(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Title    string `json:"title"`
		Severity int    `json:"severity"`
		Service  string `json:"service"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeErr(w, http.StatusBadRequest, "bad_request", err.Error())
		return
	}
	a, t := s.CreateAlert(req.Title, req.Severity, req.Service)
	writeJSON(w, http.StatusCreated, map[string]any{"alert": a, "ticket": t})
}

func (s *System) handleListAlerts(w http.ResponseWriter, r *http.Request) {
	afterSeq := int64(0)
	if v := r.URL.Query().Get("after_seq"); v != "" {
		n, err := strconv.ParseInt(v, 10, 64)
		if err != nil || n < 0 {
			writeErr(w, http.StatusBadRequest, "bad_request", "invalid after_seq")
			return
		}
		afterSeq = n
	}
	alerts, latest := s.AlertsAfter(afterSeq)
	writeJSON(w, http.StatusOK, map[string]any{"alerts": alerts, "latest_seq": latest})
}

func (s *System) handleGetAlert(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	a, t, ok := s.GetAlert(id)
	if !ok {
		writeErr(w, http.StatusNotFound, "not_found", "alert not found")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"alert": a, "ticket": t})
}

func (s *System) handleGetTicket(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	t, ok := s.GetTicket(id)
	if !ok {
		writeErr(w, http.StatusNotFound, "not_found", "ticket not found")
		return
	}
	writeJSON(w, http.StatusOK, t)
}

func (s *System) handleAckTicket(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	var req struct {
		Actor string `json:"actor"`
		Note  string `json:"note"`
	}
	_ = json.NewDecoder(r.Body).Decode(&req)
	t, err := s.AckTicket(id, req.Actor, req.Note)
	if err != nil {
		writeTicketErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, t)
}

func (s *System) handleReopenTicket(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	var req struct {
		Actor string `json:"actor"`
		Note  string `json:"note"`
	}
	_ = json.NewDecoder(r.Body).Decode(&req)
	t, err := s.ReopenTicket(id, req.Actor, req.Note)
	if err != nil {
		writeTicketErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, t)
}

func (s *System) handleCloseTicket(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	var req struct {
		Actor      string `json:"actor"`
		Resolution string `json:"resolution"`
	}
	_ = json.NewDecoder(r.Body).Decode(&req)
	t, err := s.CloseTicket(id, req.Actor, req.Resolution)
	if err != nil {
		writeTicketErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, t)
}

func writeTicketErr(w http.ResponseWriter, err error) {
	switch e := err.(type) {
	case *ErrTicketNotFound:
		writeErr(w, http.StatusNotFound, "not_found", e.Error())
	case *ErrTicketState:
		writeErr(w, http.StatusConflict, "invalid_state", e.Error())
	default:
		writeErr(w, http.StatusInternalServerError, "internal", err.Error())
	}
}
