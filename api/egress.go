package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"time"

	"github.com/cubicle-agent-computer/cubicle/api/audit"
)

// Egress is the control API's client for the egress proxy's admin API. With no URL set,
// sandboxes get no network at all (the namespace default-deny still applies).
type Egress struct {
	URL, Token string
	c          http.Client
}

type Grant struct {
	Name string `json:"name"`
	Host string `json:"host"`
}

type EgressPolicy struct {
	Sandbox string   `json:"sandbox"`
	Mode    string   `json:"mode"`
	Allow   []string `json:"allow"`
	Secrets []Grant  `json:"secrets,omitempty"`
}

type netEvent struct {
	Seq        int       `json:"seq"`
	Time       time.Time `json:"time"`
	Method     string    `json:"method"`
	Host       string    `json:"host"`
	Port       int       `json:"port"`
	Decision   string    `json:"decision"`
	Reason     string    `json:"reason"`
	Status     int       `json:"status"`
	BytesUp    int64     `json:"bytes_up"`
	BytesDown  int64     `json:"bytes_down"`
	DurationMs int64     `json:"duration_ms"`
	TLS        string    `json:"tls"`
	Secrets    []string  `json:"secrets"`
}

func (e *Egress) Enabled() bool { return e != nil && e.URL != "" }

func (e *Egress) do(ctx context.Context, method, path string, body any, out any) error {
	_, err := e.doH(ctx, method, path, body, out)
	return err
}

// doH is do, also returning the response headers.
func (e *Egress) doH(ctx context.Context, method, path string, body any, out any) (http.Header, error) {
	var rd *bytes.Reader
	if body != nil {
		b, _ := json.Marshal(body)
		rd = bytes.NewReader(b)
	} else {
		rd = bytes.NewReader(nil)
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	req, _ := http.NewRequestWithContext(ctx, method, e.URL+path, rd)
	req.Header.Set("Authorization", "Bearer "+e.Token)
	resp, err := e.c.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 300 {
		return nil, fmt.Errorf("egress %s %s: %s", method, path, resp.Status)
	}
	if out != nil {
		return resp.Header, json.NewDecoder(resp.Body).Decode(out)
	}
	return resp.Header, nil
}

// Boot returns the proxy's boot id; it changes when the proxy restarts.
func (e *Egress) Boot(ctx context.Context) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	req, _ := http.NewRequestWithContext(ctx, "GET", e.URL+"/v1/boot", nil)
	req.Header.Set("Authorization", "Bearer "+e.Token)
	resp, err := e.c.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		return "", fmt.Errorf("egress boot: %s", resp.Status)
	}
	b := make([]byte, 64)
	n, _ := resp.Body.Read(b)
	return string(b[:n]), nil
}

// Register returns the boot id of the proxy run that holds the policy ("" if it doesn't say).
func (e *Egress) Register(ctx context.Context, ip string, p EgressPolicy) (string, error) {
	h, err := e.doH(ctx, "PUT", "/v1/sandboxes/"+ip, p, nil)
	if err != nil {
		return "", err
	}
	return h.Get("X-Cubicle-Boot"), nil
}

// Revoke cuts the sandbox's network: policy removed, live connections closed.
func (e *Egress) Revoke(ctx context.Context, ip string) (int, error) {
	var r struct{ Closed int }
	err := e.do(ctx, "DELETE", "/v1/sandboxes/"+ip, nil, &r)
	return r.Closed, err
}

// NetCursor is how far the audit log has read one sandbox's proxy events. Boot is the
// proxy run the numbers belong to ("" for a proxy that doesn't say).
type NetCursor struct {
	Seq  int
	Boot string
}

// Events returns the sandbox's connection events after cur, as audit events, with the
// cursor to use next and one reason per gap: events the proxy dropped before they were read
// (a jump in Seq), or a proxy restart since the last read (whatever it hadn't handed over
// is gone). A restart is detected from the response itself, so the new run's events are
// read from the start.
func (e *Egress) Events(ctx context.Context, sandbox string, cur NetCursor) ([]audit.Event, NetCursor, []string, error) {
	get := func(after int) ([]netEvent, string, error) {
		var evs []netEvent
		h, err := e.doH(ctx, "GET", fmt.Sprintf("/v1/events?sandbox=%s&after=%d", sandbox, after), nil, &evs)
		return evs, h.Get("X-Cubicle-Boot"), err
	}
	evs, boot, err := get(cur.Seq)
	if err != nil {
		return nil, cur, nil, err
	}
	var gaps []string
	if boot != "" && cur.Boot != "" && boot != cur.Boot {
		gaps = append(gaps, "the egress proxy restarted: connection events it had not handed over yet are lost")
		cur.Seq = 0
		var again string
		if evs, again, err = get(0); err != nil {
			return nil, cur, nil, err
		}
		if again != boot {
			return nil, cur, nil, fmt.Errorf("egress proxy restarted again while its events were read")
		}
	}
	if boot != "" {
		cur.Boot = boot
	}
	out := make([]audit.Event, 0, len(evs))
	for _, n := range evs {
		if n.Seq <= cur.Seq {
			continue // already read
		}
		if n.Seq != cur.Seq+1 {
			gaps = append(gaps, fmt.Sprintf("%d connection event(s) were dropped by the egress proxy before they were recorded", n.Seq-cur.Seq-1))
		}
		out = append(out, audit.Event{Type: "network", Time: n.Time, Method: n.Method, Host: n.Host, Port: n.Port,
			Decision: n.Decision, Reason: n.Reason, Status: n.Status, BytesUp: n.BytesUp, BytesDown: n.BytesDown,
			DurationMs: n.DurationMs, TLS: n.TLS, Secrets: n.Secrets})
		cur.Seq = n.Seq
	}
	return out, cur, gaps, nil
}
