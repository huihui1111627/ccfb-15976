package web

import (
	"encoding/json"
	"lagsim/internal/sim"
	"net/http"
	"sync"
)

// Server 持有仿真实例并提供 HTTP API 与静态页面。
type Server struct {
	mu  sync.Mutex
	sim *sim.Sim
	mux *http.ServeMux
}

func NewServer(s *sim.Sim) *Server {
	srv := &Server{sim: s, mux: http.NewServeMux()}
	srv.routes()
	return srv
}

func (s *Server) Handler() http.Handler { return s.mux }

func (s *Server) routes() {
	s.mux.HandleFunc("GET /api/snapshot", s.handleSnapshot)
	s.mux.HandleFunc("POST /api/tick", s.handleTick)
	s.mux.HandleFunc("POST /api/run", s.handleRun)
	s.mux.HandleFunc("POST /api/pause", s.handlePause)
	s.mux.HandleFunc("POST /api/reset", s.handleReset)
	s.mux.HandleFunc("POST /api/cable", s.handleCable)
	s.mux.HandleFunc("POST /api/rewire", s.handleRewire)
	s.mux.HandleFunc("POST /api/port", s.handlePort)
	s.mux.HandleFunc("POST /api/group", s.handleGroup)
	s.mux.HandleFunc("GET /", s.handleIndex)
}

func writeJSON(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	_ = json.NewEncoder(w).Encode(v)
}

func writeErr(w http.ResponseWriter, code int, err error) {
	w.WriteHeader(code)
	writeJSON(w, map[string]string{"error": err.Error()})
}

func (s *Server) handleSnapshot(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	defer s.mu.Unlock()
	writeJSON(w, s.sim.Snapshot())
}

type tickReq struct {
	N int `json:"n"`
}

func (s *Server) handleTick(w http.ResponseWriter, r *http.Request) {
	var req tickReq
	_ = json.NewDecoder(r.Body).Decode(&req)
	if req.N <= 0 {
		req.N = 1
	}
	s.mu.Lock()
	for i := 0; i < req.N; i++ {
		s.sim.Step()
	}
	snap := s.sim.Snapshot()
	s.mu.Unlock()
	writeJSON(w, snap)
}

func (s *Server) handleRun(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	s.sim.AutoTraffic = true
	s.sim.Paused = false
	s.mu.Unlock()
	writeJSON(w, map[string]bool{"ok": true})
}

func (s *Server) handlePause(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	s.sim.Paused = !s.sim.Paused
	paused := s.sim.Paused
	s.mu.Unlock()
	writeJSON(w, map[string]bool{"paused": paused})
}

// reset 由外部注入的工厂重建仿真，避免 web 包依赖具体种子。
var resetFactory func(seed int64) *sim.Sim

func SetResetFactory(f func(seed int64) *sim.Sim) { resetFactory = f }

type resetReq struct {
	Seed int64 `json:"seed"`
}

func (s *Server) handleReset(w http.ResponseWriter, r *http.Request) {
	var req resetReq
	_ = json.NewDecoder(r.Body).Decode(&req)
	if resetFactory == nil {
		writeErr(w, http.StatusBadRequest, errNoFactory)
		return
	}
	s.mu.Lock()
	s.sim = resetFactory(req.Seed)
	snap := s.sim.Snapshot()
	s.mu.Unlock()
	writeJSON(w, snap)
}

type cableReq struct {
	ID      string   `json:"id"`
	Up      *bool    `json:"up"`
	ErrRate *float64 `json:"errRate"`
}

func (s *Server) handleCable(w http.ResponseWriter, r *http.Request) {
	var req cableReq
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if req.Up != nil {
		if err := s.sim.SetCableUp(req.ID, *req.Up); err != nil {
			writeErr(w, http.StatusBadRequest, err)
			return
		}
	}
	if req.ErrRate != nil {
		if err := s.sim.SetCableErrRate(req.ID, *req.ErrRate); err != nil {
			writeErr(w, http.StatusBadRequest, err)
			return
		}
	}
	writeJSON(w, s.sim.Snapshot())
}

type rewireReq struct {
	Cable string         `json:"cable"`
	Side  string         `json:"side"`
	EP    sim.Endpoint   `json:"ep"`
}

func (s *Server) handleRewire(w http.ResponseWriter, r *http.Request) {
	var req rewireReq
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.sim.Rewire(req.Cable, req.Side, req.EP); err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	writeJSON(w, s.sim.Snapshot())
}

type portReq struct {
	Device  string `json:"device"`
	Port    string `json:"port"`
	Enabled *bool  `json:"enabled"`
	Group   *int   `json:"group"`
	Speed   *int   `json:"speed"`
	Duplex  *string `json:"duplex"`
}

func (s *Server) handlePort(w http.ResponseWriter, r *http.Request) {
	var req portReq
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if req.Enabled != nil {
		if err := s.sim.SetPortEnabled(req.Device, req.Port, *req.Enabled); err != nil {
			writeErr(w, http.StatusBadRequest, err)
			return
		}
	}
	if req.Group != nil {
		if err := s.sim.SetPortGroup(req.Device, req.Port, *req.Group); err != nil {
			writeErr(w, http.StatusBadRequest, err)
			return
		}
	}
	if req.Speed != nil && req.Duplex != nil {
		if err := s.sim.SetPortSpeedDuplex(req.Device, req.Port, *req.Speed, *req.Duplex); err != nil {
			writeErr(w, http.StatusBadRequest, err)
			return
		}
	}
	writeJSON(w, s.sim.Snapshot())
}

type groupReq struct {
	Device      string `json:"device"`
	Group       int    `json:"group"`
	MinLinks    int    `json:"minLinks"`
	ActiveLimit int    `json:"activeLimit"`
}

func (s *Server) handleGroup(w http.ResponseWriter, r *http.Request) {
	var req groupReq
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	s.mu.Lock()
	s.sim.SetGroupConfig(req.Device, req.Group, req.MinLinks, req.ActiveLimit)
	snap := s.sim.Snapshot()
	s.mu.Unlock()
	writeJSON(w, snap)
}

var errNoFactory = &simpleErr{"未配置重置工厂"}

type simpleErr struct{ msg string }

func (e *simpleErr) Error() string { return e.msg }
