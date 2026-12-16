package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"strconv"
	"sync"
	"testing"
)

// fakeChild 模拟一个组实例的本地接口，验证总控的调用顺序和字段名。
type fakeChild struct {
	mu    sync.Mutex
	calls []string
	state map[string]any
}

func (f *fakeChild) handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("/api/state", func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		defer f.mu.Unlock()
		f.calls = append(f.calls, "state")
		_ = json.NewEncoder(w).Encode(f.state)
	})
	mux.HandleFunc("/api/unlock", func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		defer f.mu.Unlock()
		f.calls = append(f.calls, "unlock")
		var b struct {
			Password string `json:"password"`
		}
		_ = json.NewDecoder(r.Body).Decode(&b)
		if b.Password != "pw" {
			w.WriteHeader(400)
			_ = json.NewEncoder(w).Encode(map[string]string{"error": "密码不对"})
			return
		}
		f.state["locked"] = false
		_ = json.NewEncoder(w).Encode(map[string]any{"ok": true})
	})
	for _, p := range []string{"/api/roster/add", "/api/delegate", "/api/prepare", "/api/batch/start", "/api/batch/harvest"} {
		path := p
		mux.HandleFunc(path, func(w http.ResponseWriter, r *http.Request) {
			f.mu.Lock()
			defer f.mu.Unlock()
			f.calls = append(f.calls, path)
			_ = json.NewEncoder(w).Encode(map[string]any{"ok": true})
		})
	}
	return mux
}

func TestPrepareChildSequence(t *testing.T) {
	f := &fakeChild{state: map[string]any{
		"locked":   true,
		"config":   map[string]any{"impl": "0x0000000000000000000000000000000000000009"},
		"settings": map[string]any{"contract": "0x0000000000000000000000000000000000000009"},
		"seats":    []map[string]any{{"address": "0x0000000000000000000000000000000000000001"}, {"address": "0x0000000000000000000000000000000000000002"}},
		"overview": map[string]any{"total": 0},
		"master":   "0x0000000000000000000000000000000000000001",
		"batch":    map[string]any{"running": false},
	}}
	srv := httptest.NewServer(f.handler())
	defer srv.Close()
	port, _ := strconv.Atoi(srv.URL[len("http://127.0.0.1:"):])

	s := &Server{ag: newAllGroups(), st: NewState()}
	c := &agChild{name: "组A", port: port, token: "t"}
	rd, err := s.prepareChildReady(context.Background(), c, "pw")
	if err != nil {
		t.Fatalf("prepareChildReady: %v", err)
	}
	if err := s.startChildBatch(context.Background(), c, rd.addrs, 12); err != nil {
		t.Fatalf("startChildBatch: %v", err)
	}
	f.mu.Lock()
	got := fmt.Sprint(f.calls)
	f.mu.Unlock()
	want := "[state unlock state /api/delegate state /api/roster/add /api/prepare /api/batch/start]"
	if got != want {
		t.Fatalf("调用顺序不对：\n got %s\nwant %s", got, want)
	}
}

func TestPrepareChildBadPassword(t *testing.T) {
	f := &fakeChild{state: map[string]any{"locked": true, "seats": []any{}, "overview": map[string]any{"total": 0}}}
	srv := httptest.NewServer(f.handler())
	defer srv.Close()
	port, _ := strconv.Atoi(srv.URL[len("http://127.0.0.1:"):])
	s := &Server{ag: newAllGroups(), st: NewState()}
	c := &agChild{name: "组A", port: port, token: "t"}
	_, err := s.prepareChildReady(context.Background(), c, "bad")
	if err == nil {
		t.Fatal("密码不对时应当报错")
	}
}

func TestAGStateDecode(t *testing.T) {
	raw := `{"locked":false,"seats":[{"address":"0xabc"}],"overview":{"total":24},
	"batch":{"running":true,"round":3,"rounds":12,"step":"整批模拟 24 个账号及 Gas","entered":72,"reason":""}}`
	var st agState
	if err := json.Unmarshal([]byte(raw), &st); err != nil {
		t.Fatal(err)
	}
	if len(st.Seats) != 1 || st.Seats[0].Address != "0xabc" {
		t.Fatalf("seats 解析不对：%+v", st.Seats)
	}
	if st.Overview.Total != 24 || !st.Batch.Running || st.Batch.Round != 3 || st.Batch.Entered != 72 {
		t.Fatalf("state 解析不对：%+v", st)
	}
}

func TestAllGroupsUpdateAndSnapshot(t *testing.T) {
	a := newAllGroups()
	a.runs = []*agRun{{Name: "组1", Self: true, Phase: "排队"}, {Name: "组2", Phase: "排队"}}
	a.update("组2", func(r *agRun) { r.Phase = "打场"; r.Round = 5 })
	running, runs := a.snapshot()
	if running || len(runs) != 2 {
		t.Fatalf("snapshot: %v %v", running, runs)
	}
	if runs[1].Phase != "打场" || runs[1].Round != 5 {
		t.Fatalf("update 没生效：%+v", runs[1])
	}
}

func TestFreePortReturnsUsablePort(t *testing.T) {
	p, err := freePort()
	if err != nil {
		t.Fatalf("freePort: %v", err)
	}
	ln, err := net.Listen("tcp", fmt.Sprintf("127.0.0.1:%d", p))
	if err != nil {
		t.Fatalf("端口 %d 不可用：%v", p, err)
	}
	_ = ln.Close()
}
