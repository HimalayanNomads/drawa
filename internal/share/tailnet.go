package share

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"mime"
	"net"
	"net/http"
	"net/netip"
	"strconv"
	"strings"
	"time"

	"drawa/internal/tailnet"
)

// tailnetServer is the host's tool server for guests on the same tailnet: its own listener on this machine's
// Tailscale address only (never the LAN, never the UI port), WireGuard encrypting the traffic, every request
// carrying the guest's bearer token.
type tailnetServer struct {
	srv  *http.Server
	addr string
}

// listenState is the Host's tailnet listener, if it opened one.
type listenState struct {
	tailnet *tailnetServer
}

func init() {
	onStop = append(onStop, func(h *Host) {
		h.mu.Lock()
		t := h.tailnet
		h.mu.Unlock()
		if t != nil {
			t.close()
		}
	})
}

// TailnetAddr is where guests on the tailnet reach this host ("": not listening).
func (h *Host) TailnetAddr() string {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.tailnet == nil {
		return ""
	}
	return h.tailnet.addr
}

func (t *tailnetServer) close() {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	t.srv.Shutdown(ctx)
}

// ListenTailnet opens the tailnet listener if this machine is on a tailnet; "" when it isn't.
func (h *Host) ListenTailnet() (string, error) {
	addrs := tailnet.Addrs()
	if len(addrs) == 0 {
		return "", nil
	}
	return h.listenOn(net.JoinHostPort(addrs[0].String(), "0"))
}

func (h *Host) listenOn(address string) (string, error) {
	ln, err := net.Listen("tcp", address)
	if err != nil {
		return "", err
	}
	t := &tailnetServer{addr: ln.Addr().String()}
	t.srv = &http.Server{Handler: h.tailnetHandler(t.addr), ReadHeaderTimeout: 5 * time.Second, ReadTimeout: 30 * time.Second}
	go t.srv.Serve(ln)
	h.mu.Lock()
	h.tailnet = t
	h.mu.Unlock()
	return t.addr, nil
}

// fromTailnet: a request's peer is on Tailscale's ranges (or this machine, for tests and a local guest).
func fromTailnet(remote string) bool {
	addrPort, err := netip.ParseAddrPort(remote)
	if err != nil {
		return false
	}
	ip := addrPort.Addr().Unmap()
	return ip.IsLoopback() || tailnet.Contains(ip)
}

// maxCall fits the biggest call, a 1 MB diff or conversation, with every character escaped to six.
const maxCall = 8 << 20

func writeJSON(w http.ResponseWriter, status int, value any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	json.NewEncoder(w).Encode(value)
}

func (h *Host) tailnetHandler(addr string) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		if r.Host != addr { // DNS rebinding: only the address the invite named
			writeJSON(w, http.StatusForbidden, map[string]string{"error": "wrong host"})
			return
		}
		if !fromTailnet(r.RemoteAddr) { // the listener is on the Tailscale address, but say so rather than assume it
			writeJSON(w, http.StatusForbidden, map[string]string{"error": "only machines on the tailnet"})
			return
		}
		if r.Header.Get("Origin") != "" || r.Header.Get("Sec-Fetch-Site") == "cross-site" {
			writeJSON(w, http.StatusForbidden, map[string]string{"error": "server requests only"})
			return
		}
		token, _ := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
		if _, err := h.lookup(token, r.URL.Path == "/v1/hello"); err != nil {
			w.Header().Set("WWW-Authenticate", "Bearer")
			writeJSON(w, http.StatusUnauthorized, map[string]string{"error": err.Error()})
			return
		}
		if r.Method == http.MethodPost {
			if mt, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type")); mt != "application/json" {
				writeJSON(w, http.StatusUnsupportedMediaType, map[string]string{"error": "expected application/json"})
				return
			}
		}
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/v1/hello":
			guest, token, err := h.Connected(token, "tailnet")
			if err != nil {
				writeJSON(w, http.StatusUnauthorized, map[string]string{"error": err.Error()})
				return
			}
			writeJSON(w, http.StatusOK, map[string]any{"project": h.Name, "guest": guest.ID, "role": guest.Role, "token": token})
		case r.Method == http.MethodPost && r.URL.Path == "/v1/call":
			var body struct {
				Tool string         `json:"tool"`
				Args map[string]any `json:"args"`
			}
			if json.NewDecoder(io.LimitReader(r.Body, maxCall)).Decode(&body) != nil {
				writeJSON(w, http.StatusBadRequest, map[string]string{"error": "bad call"})
				return
			}
			w.Header().Set("Content-Type", "application/x-ndjson")
			w.WriteHeader(http.StatusOK)
			rc := http.NewResponseController(w)
			encoder := json.NewEncoder(w)
			h.Call(r.Context(), token, body.Tool, body.Args, func(chunk Chunk) error {
				rc.SetWriteDeadline(time.Now().Add(30 * time.Second))
				if err := encoder.Encode(chunk); err != nil {
					return err
				}
				return rc.Flush()
			})
		case r.Method == http.MethodGet && r.URL.Path == "/v1/events":
			after, _ := strconv.Atoi(r.URL.Query().Get("after"))
			h.Polled(token)
			events, err := h.Events(r.Context(), token, after, 25*time.Second)
			if err != nil && !errors.Is(err, context.Canceled) {
				writeJSON(w, http.StatusUnauthorized, map[string]string{"error": err.Error()})
				return
			}
			if events == nil {
				events = []Event{}
			}
			writeJSON(w, http.StatusOK, map[string]any{"events": events})
		default:
			writeJSON(w, http.StatusNotFound, map[string]string{"error": "not found"})
		}
	})
}
