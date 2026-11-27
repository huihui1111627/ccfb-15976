package web

import (
	"encoding/json"
	"lagsim/internal/sim"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func newTestServer(t *testing.T) *Server {
	t.Helper()
	SetResetFactory(func(seed int64) *sim.Sim { return sim.BuildDemo(seed) })
	return NewServer(sim.BuildDemo(42))
}

func post(t *testing.T, h http.Handler, path, body string) map[string]any {
	t.Helper()
	req := httptest.NewRequest(http.MethodPost, path, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("%s 返回 %d: %s", path, rec.Code, rec.Body.String())
	}
	var out map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatalf("响应非 JSON: %v", err)
	}
	return out
}

func TestSnapshotAndTick(t *testing.T) {
	srv := newTestServer(t)
	out := post(t, srv.Handler(), "/api/tick", `{"n":10}`)
	if tick, _ := out["tick"].(float64); tick != 10 {
		t.Fatalf("tick 应为 10，实际 %v", out["tick"])
	}
	devs, _ := out["devices"].([]any)
	if len(devs) != 3 {
		t.Fatalf("应有 3 台设备，实际 %d", len(devs))
	}
}

func TestIndexServed(t *testing.T) {
	srv := newTestServer(t)
	req := httptest.NewRequest(http.MethodGet, "/", nil)
	rec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "链路聚合") {
		t.Fatal("首页未正确返回")
	}
}

func TestCableFaultAndRecovery(t *testing.T) {
	srv := newTestServer(t)
	post(t, srv.Handler(), "/api/tick", `{"n":10}`)
	// 断线
	out := post(t, srv.Handler(), "/api/cable", `{"id":"F1","up":false}`)
	post(t, srv.Handler(), "/api/tick", `{"n":8}`)
	out = srv.snapshotMap(t)
	for _, d := range out["devices"].([]any) {
		dm := d.(map[string]any)
		if dm["name"] != "D1-中控室" {
			continue
		}
		for _, pa := range dm["ports"].([]any) {
			pm := pa.(map[string]any)
			if pm["name"] == "Gi1/0/1" && pm["ready"] == true {
				t.Fatal("断线后 Gi1/0/1 不应 Ready")
			}
		}
	}
	// 恢复
	post(t, srv.Handler(), "/api/cable", `{"id":"F1","up":true}`)
	post(t, srv.Handler(), "/api/tick", `{"n":10}`)
}

func TestReset(t *testing.T) {
	srv := newTestServer(t)
	post(t, srv.Handler(), "/api/tick", `{"n":15}`)
	out := post(t, srv.Handler(), "/api/reset", `{"seed":7}`)
	if tick, _ := out["tick"].(float64); tick != 0 {
		t.Fatalf("重置后 tick 应为 0，实际 %v", out["tick"])
	}
}

func (s *Server) snapshotMap(t *testing.T) map[string]any {
	t.Helper()
	req := httptest.NewRequest(http.MethodGet, "/api/snapshot", nil)
	rec := httptest.NewRecorder()
	s.Handler().ServeHTTP(rec, req)
	var out map[string]any
	_ = json.Unmarshal(rec.Body.Bytes(), &out)
	return out
}
