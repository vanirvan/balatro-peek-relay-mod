package main

import (
	"encoding/json"
	"fmt"
	"io/fs"
	"log"
	"net"
	"net/http"
	"net/http/httputil"
	"net/url"
	"os"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/egoist/mygo"
)

const defaultLANPort = 7335

// ServerInfo describes the LAN HTTP/SSE server state for the desktop QR modal and /api/info.
type ServerInfo struct {
	Enabled       bool     `json:"enabled"`
	Port          int      `json:"port"`
	URLs          []string `json:"urls"`
	ActiveClients int      `json:"active_clients"`
	Error         string   `json:"error,omitempty"`
}

// LANServer serves the embedded (or dev-proxied) frontend and live SSE updates over LAN.
type LANServer struct {
	hub *StateHub

	mu     sync.RWMutex
	port   int
	errMsg string
	srv    *http.Server
	ln     net.Listener
}

// NewLANServer constructs an unstarted LANServer bound to hub.
func NewLANServer(hub *StateHub) *LANServer {
	return &LANServer{hub: hub}
}

// StartLANServer binds 0.0.0.0:<port> (default 7335) and starts serving HTTP + SSE requests.
func StartLANServer(hub *StateHub) *LANServer {
	s := NewLANServer(hub)
	s.Start()
	return s
}

// Start binds the TCP port and starts serving HTTP + SSE requests in the background.
func (s *LANServer) Start() {
	s.startWithFS(embeddedDist, mygo.IsDev())
}

func (s *LANServer) startWithFS(distFS fs.FS, isDev bool) {
	desiredPort := defaultLANPort
	portExplicit := false
	if raw := strings.TrimSpace(os.Getenv("PEEKDECK_PORT")); raw != "" {
		if p, err := strconv.Atoi(raw); err == nil && p > 0 && p <= 65535 {
			desiredPort = p
			portExplicit = true
		}
	}

	ln, err := net.Listen("tcp", fmt.Sprintf("0.0.0.0:%d", desiredPort))
	if err != nil && !portExplicit {
		// Fall back to an ephemeral port if default port 7335 is occupied.
		if fallbackLn, fallbackErr := net.Listen("tcp", "0.0.0.0:0"); fallbackErr == nil {
			ln = fallbackLn
			err = nil
		}
	}
	if err != nil {
		s.mu.Lock()
		s.errMsg = err.Error()
		s.mu.Unlock()
		log.Printf("LAN server disabled: %v", err)
		return
	}

	s.mu.Lock()
	if tcpAddr, ok := ln.Addr().(*net.TCPAddr); ok {
		s.port = tcpAddr.Port
	}
	s.ln = ln

	staticHandler := buildStaticHandler(distFS, isDev)
	router := newLANRouter(s.hub, s.Info, staticHandler)

	s.srv = &http.Server{
		Handler:           router,
		ReadHeaderTimeout: 5 * time.Second,
		// Keep WriteTimeout disabled so long-lived SSE streams do not time out.
		WriteTimeout: 0,
	}
	srv := s.srv
	s.mu.Unlock()

	go func() {
		if serveErr := srv.Serve(ln); serveErr != nil && serveErr != http.ErrServerClosed {
			s.mu.Lock()
			s.errMsg = serveErr.Error()
			s.mu.Unlock()
			log.Printf("LAN server error: %v", serveErr)
		}
	}()
}

// Info returns the current LAN server status, reachable URLs, and connected client count.
func (s *LANServer) Info() ServerInfo {
	if s == nil {
		return ServerInfo{Enabled: false, URLs: []string{}}
	}

	s.mu.RLock()
	port := s.port
	errMsg := s.errMsg
	enabled := s.ln != nil && errMsg == ""
	s.mu.RUnlock()

	urls := []string{}
	if enabled && port > 0 {
		urls = getLANURLs(port)
	}

	active := 0
	if s.hub != nil {
		active = s.hub.SubscriberCount()
	}

	return ServerInfo{
		Enabled:       enabled,
		Port:          port,
		URLs:          urls,
		ActiveClients: active,
		Error:         errMsg,
	}
}

// Close shuts down the LAN HTTP listener if active.
func (s *LANServer) Close() {
	if s == nil || s.srv == nil {
		return
	}
	_ = s.srv.Close()
}

func newLANRouter(hub *StateHub, infoFn func() ServerInfo, staticHandler http.Handler) http.Handler {
	mux := http.NewServeMux()

	mux.HandleFunc("GET /api/state", func(w http.ResponseWriter, r *http.Request) {
		stateJSON, _ := hub.Snapshot()
		if len(stateJSON) == 0 {
			w.WriteHeader(http.StatusNoContent)
			return
		}
		writeJSONBytes(w, stateJSON)
	})

	mux.HandleFunc("GET /api/predictions", func(w http.ResponseWriter, r *http.Request) {
		_, predJSON := hub.Snapshot()
		if len(predJSON) == 0 {
			w.WriteHeader(http.StatusNoContent)
			return
		}
		writeJSONBytes(w, predJSON)
	})

	mux.HandleFunc("GET /api/info", func(w http.ResponseWriter, r *http.Request) {
		raw, err := json.Marshal(infoFn())
		if err != nil {
			http.Error(w, "failed to encode server info", http.StatusInternalServerError)
			return
		}
		writeJSONBytes(w, raw)
	})

	mux.HandleFunc("GET /api/events", func(w http.ResponseWriter, r *http.Request) {
		flusher, ok := w.(http.Flusher)
		if !ok {
			http.Error(w, "streaming unsupported", http.StatusInternalServerError)
			return
		}

		// Subscribe before reading the snapshot so no update is missed between snapshot and stream.
		ch, unsub := hub.Subscribe()
		defer unsub()

		w.Header().Set("Content-Type", "text/event-stream")
		w.Header().Set("Cache-Control", "no-cache")
		w.Header().Set("Connection", "keep-alive")
		w.Header().Set("X-Accel-Buffering", "no")

		stateJSON, predJSON := hub.Snapshot()
		if len(stateJSON) > 0 {
			if err := writeSSEFrame(w, flusher, "state", stateJSON); err != nil {
				return
			}
		}
		if len(predJSON) > 0 {
			if err := writeSSEFrame(w, flusher, "prediction", predJSON); err != nil {
				return
			}
		}
		if len(stateJSON) == 0 && len(predJSON) == 0 {
			if _, err := fmt.Fprint(w, ": connected\n\n"); err != nil {
				return
			}
			flusher.Flush()
		}

		keepalive := time.NewTicker(15 * time.Second)
		defer keepalive.Stop()

		for {
			select {
			case <-r.Context().Done():
				return
			case ev, open := <-ch:
				if !open {
					return
				}
				if err := writeSSEFrame(w, flusher, ev.Type, ev.Data); err != nil {
					return
				}
			case <-keepalive.C:
				if _, err := fmt.Fprint(w, ": ping\n\n"); err != nil {
					return
				}
				flusher.Flush()
			}
		}
	})

	mux.Handle("/", staticHandler)
	return mux
}

func writeJSONBytes(w http.ResponseWriter, payload []byte) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	_, _ = w.Write(payload)
}

func writeSSEFrame(w http.ResponseWriter, flusher http.Flusher, eventName string, data []byte) error {
	if _, err := fmt.Fprintf(w, "event: %s\ndata: %s\n\n", eventName, data); err != nil {
		return err
	}
	flusher.Flush()
	return nil
}

func buildStaticHandler(distFS fs.FS, isDev bool) http.Handler {
	if distFS != nil {
		if sub, err := fs.Sub(distFS, "dist"); err == nil {
			if info, statErr := fs.Stat(sub, "index.html"); statErr == nil && !info.IsDir() {
				fileServer := http.FileServer(http.FS(sub))
				return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					if r.URL.Path == "/" || r.URL.Path == "/index.html" {
						w.Header().Set("Cache-Control", "no-cache")
					}
					fileServer.ServeHTTP(w, r)
				})
			}
		}
	}

	if isDev {
		devOrigin := strings.TrimSpace(os.Getenv("MYGO_DEV_URL"))
		if devOrigin == "" {
			devOrigin = "http://127.0.0.1:5173"
		}
		if target, err := url.Parse(devOrigin); err == nil {
			proxy := httputil.NewSingleHostReverseProxy(target)
			origDirector := proxy.Director
			proxy.Director = func(req *http.Request) {
				origDirector(req)
				// Vite checks Host against allowed hosts, so present the local dev host.
				req.Host = target.Host
			}
			return proxy
		}
	}

	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "Frontend assets not built. Run `bun run build` in app/.", http.StatusServiceUnavailable)
	})
}

type rankedIP struct {
	ip       string
	priority int
}

func getLANURLs(port int) []string {
	ifaces, err := net.Interfaces()
	if err != nil {
		return []string{fmt.Sprintf("http://127.0.0.1:%d", port)}
	}

	seen := make(map[string]struct{})
	candidates := make([]rankedIP, 0, 4)

	for _, iface := range ifaces {
		if iface.Flags&net.FlagUp == 0 || iface.Flags&net.FlagLoopback != 0 {
			continue
		}
		addrs, addrErr := iface.Addrs()
		if addrErr != nil {
			continue
		}
		virtual := isVirtualInterface(iface.Name)
		for _, addr := range addrs {
			ip := extractIPv4(addr)
			if ip == nil || ip.IsLoopback() || ip.IsLinkLocalUnicast() || ip.IsMulticast() || ip.IsUnspecified() {
				continue
			}
			ipStr := ip.String()
			if _, dup := seen[ipStr]; dup {
				continue
			}
			seen[ipStr] = struct{}{}

			prio := 2
			if !virtual && isPrivateRFC1918(ip) {
				prio = 0
			} else if !virtual {
				prio = 1
			} else if isPrivateRFC1918(ip) {
				prio = 3
			}
			candidates = append(candidates, rankedIP{ip: ipStr, priority: prio})
		}
	}

	sort.SliceStable(candidates, func(i, j int) bool {
		return candidates[i].priority < candidates[j].priority
	})

	urls := make([]string, 0, len(candidates)+1)
	for _, c := range candidates {
		urls = append(urls, fmt.Sprintf("http://%s:%d", c.ip, port))
	}
	if len(urls) == 0 {
		urls = append(urls, fmt.Sprintf("http://127.0.0.1:%d", port))
	}
	return urls
}

func extractIPv4(addr net.Addr) net.IP {
	switch v := addr.(type) {
	case *net.IPNet:
		return v.IP.To4()
	case *net.IPAddr:
		return v.IP.To4()
	default:
		return nil
	}
}

func isPrivateRFC1918(ip net.IP) bool {
	v4 := ip.To4()
	if v4 == nil {
		return false
	}
	if v4[0] == 10 {
		return true
	}
	if v4[0] == 172 && v4[1] >= 16 && v4[1] <= 31 {
		return true
	}
	return v4[0] == 192 && v4[1] == 168
}

func isVirtualInterface(name string) bool {
	lower := strings.ToLower(name)
	for _, token := range []string{"vethernet", "wsl", "docker", "vmware", "virtualbox", "vbox", "hyper-v", "tun", "tap"} {
		if strings.Contains(lower, token) {
			return true
		}
	}
	return false
}
