package main

import (
	"bufio"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	"app/analyzer"
)

func TestLANRouterEndpointsAndStatic(t *testing.T) {
	hub := NewStateHub()
	dist := fstest.MapFS{
		"dist/index.html":          {Data: []byte("<html><body>PeekDeck</body></html>")},
		"dist/textures/sample.txt": {Data: []byte("sprite")},
	}
	infoFn := func() ServerInfo {
		return ServerInfo{
			Enabled:       true,
			Port:          7335,
			URLs:          []string{"http://192.168.1.50:7335"},
			ActiveClients: hub.SubscriberCount(),
		}
	}

	srv := httptest.NewServer(newLANRouter(hub, infoFn, buildStaticHandler(dist, false)))
	defer srv.Close()

	// Before any game state exists, endpoints return 204 No Content.
	res, err := http.Get(srv.URL + "/api/state")
	if err != nil {
		t.Fatalf("GET /api/state: %v", err)
	}
	res.Body.Close()
	if res.StatusCode != http.StatusNoContent {
		t.Fatalf("expected 204 before first state, got %d", res.StatusCode)
	}

	res, err = http.Get(srv.URL + "/api/predictions")
	if err != nil {
		t.Fatalf("GET /api/predictions: %v", err)
	}
	res.Body.Close()
	if res.StatusCode != http.StatusNoContent {
		t.Fatalf("expected 204 before first prediction, got %d", res.StatusCode)
	}

	hub.UpdateState(&LiveState{Seed: "53841CZI", Ante: 3, DeckSize: 40})
	hub.UpdatePrediction(&analyzer.PredictionResult{Seed: "53841CZI", CurrentAnte: 3})

	res, err = http.Get(srv.URL + "/api/state")
	if err != nil {
		t.Fatalf("GET /api/state after update: %v", err)
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 after state update, got %d", res.StatusCode)
	}
	var gotState LiveState
	if err := json.NewDecoder(res.Body).Decode(&gotState); err != nil {
		t.Fatalf("decode /api/state: %v", err)
	}
	if gotState.Seed != "53841CZI" || gotState.Ante != 3 || gotState.DeckSize != 40 {
		t.Fatalf("unexpected /api/state payload: %+v", gotState)
	}

	predRes, err := http.Get(srv.URL + "/api/predictions")
	if err != nil {
		t.Fatalf("GET /api/predictions after update: %v", err)
	}
	defer predRes.Body.Close()
	if predRes.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 after prediction update, got %d", predRes.StatusCode)
	}
	var gotPred analyzer.PredictionResult
	if err := json.NewDecoder(predRes.Body).Decode(&gotPred); err != nil {
		t.Fatalf("decode /api/predictions: %v", err)
	}
	if gotPred.Seed != "53841CZI" || gotPred.CurrentAnte != 3 {
		t.Fatalf("unexpected /api/predictions payload: %+v", gotPred)
	}

	infoRes, err := http.Get(srv.URL + "/api/info")
	if err != nil {
		t.Fatalf("GET /api/info: %v", err)
	}
	defer infoRes.Body.Close()
	var gotInfo ServerInfo
	if err := json.NewDecoder(infoRes.Body).Decode(&gotInfo); err != nil {
		t.Fatalf("decode /api/info: %v", err)
	}
	if !gotInfo.Enabled || gotInfo.Port != 7335 || len(gotInfo.URLs) != 1 {
		t.Fatalf("unexpected /api/info payload: %+v", gotInfo)
	}

	pageRes, err := http.Get(srv.URL + "/")
	if err != nil {
		t.Fatalf("GET /: %v", err)
	}
	defer pageRes.Body.Close()
	body, _ := io.ReadAll(pageRes.Body)
	if !strings.Contains(string(body), "PeekDeck") {
		t.Fatalf("expected index.html body, got %q", string(body))
	}
}

func TestLANRouterSSEStream(t *testing.T) {
	hub := NewStateHub()
	hub.UpdateState(&LiveState{Seed: "INITSEED", Ante: 1})
	hub.UpdatePrediction(&analyzer.PredictionResult{Seed: "INITSEED", CurrentAnte: 1})

	srv := httptest.NewServer(newLANRouter(hub, func() ServerInfo { return ServerInfo{} }, http.NotFoundHandler()))
	defer srv.Close()

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, srv.URL+"/api/events", nil)
	if err != nil {
		t.Fatalf("NewRequestWithContext: %v", err)
	}
	res, err := srv.Client().Do(req)
	if err != nil {
		t.Fatalf("GET /api/events: %v", err)
	}
	defer res.Body.Close()

	if ct := res.Header.Get("Content-Type"); !strings.HasPrefix(ct, "text/event-stream") {
		t.Fatalf("expected text/event-stream content-type, got %q", ct)
	}

	reader := bufio.NewReader(res.Body)
	readEvent := func() (string, string) {
		var evName, evData string
		for {
			line, err := reader.ReadString('\n')
			if err != nil {
				t.Fatalf("read SSE line: %v", err)
			}
			line = strings.TrimRight(line, "\r\n")
			if line == "" {
				if evName != "" || evData != "" {
					return evName, evData
				}
				continue
			}
			if strings.HasPrefix(line, "event:") {
				evName = strings.TrimSpace(strings.TrimPrefix(line, "event:"))
			} else if strings.HasPrefix(line, "data:") {
				evData = strings.TrimSpace(strings.TrimPrefix(line, "data:"))
			}
		}
	}

	name1, data1 := readEvent()
	if name1 != "state" || !strings.Contains(data1, "INITSEED") {
		t.Fatalf("expected initial state SSE frame, got event=%q data=%q", name1, data1)
	}
	name2, data2 := readEvent()
	if name2 != "prediction" || !strings.Contains(data2, "INITSEED") {
		t.Fatalf("expected initial prediction SSE frame, got event=%q data=%q", name2, data2)
	}

	// Push live state update while stream is open.
	hub.UpdateState(&LiveState{Seed: "NEXTSEED", Ante: 4})
	name3, data3 := readEvent()
	if name3 != "state" || !strings.Contains(data3, "NEXTSEED") {
		t.Fatalf("expected live state SSE frame, got event=%q data=%q", name3, data3)
	}

	cancel()
	res.Body.Close()

	deadline := time.Now().Add(time.Second)
	for time.Now().Before(deadline) {
		if hub.SubscriberCount() == 0 {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("expected subscriber cleanup after cancel, still have %d", hub.SubscriberCount())
}

func TestBuildStaticHandlerDevProxy(t *testing.T) {
	viteMock := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Proxied-Host", r.Host)
		_, _ = w.Write([]byte("vite-dev-ok"))
	}))
	defer viteMock.Close()

	t.Setenv("MYGO_DEV_URL", viteMock.URL)
	onlyKeep := fstest.MapFS{"dist/.gitkeep": {Data: []byte("")}}
	handler := buildStaticHandler(onlyKeep, true)

	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "http://192.168.1.10:7335/", nil)
	handler.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK || rec.Body.String() != "vite-dev-ok" {
		t.Fatalf("expected dev proxy pass-through, got %d %q", rec.Code, rec.Body.String())
	}
	expectedHost := strings.TrimPrefix(viteMock.URL, "http://")
	if gotHost := rec.Header().Get("X-Proxied-Host"); gotHost != expectedHost {
		t.Fatalf("expected rewritten Host %q for Vite, got %q", expectedHost, gotHost)
	}
}

func TestGetLANURLs(t *testing.T) {
	urls := getLANURLs(7335)
	if len(urls) == 0 {
		t.Fatal("expected at least one LAN or fallback URL")
	}
	for _, u := range urls {
		if !strings.HasPrefix(u, "http://") || !strings.HasSuffix(u, ":7335") {
			t.Fatalf("unexpected URL format: %q", u)
		}
	}
}
