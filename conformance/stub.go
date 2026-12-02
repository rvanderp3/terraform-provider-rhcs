// Copyright Red Hat
// SPDX-License-Identifier: Apache-2.0

package conformance

import (
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

// ssoTokenPath is where the provider asks for an access token by default.
const ssoTokenPath = "/auth/realms/redhat-external/protocol/openid-connect/token"

// stubJWT is a syntactically valid, long-lived token. The provider decodes
// configured tokens as JWTs, so a plain string is rejected before any request
// is made.
var stubJWT = func() string {
	encode := func(v any) string {
		data, _ := json.Marshal(v)
		return base64.RawURLEncoding.EncodeToString(data)
	}
	exp := time.Now().Add(24 * time.Hour).Unix()
	return encode(map[string]string{"alg": "none", "typ": "JWT"}) + "." +
		encode(map[string]any{"exp": exp, "iat": time.Now().Unix(), "sub": "conformance"}) + ".sig"
}()

// Request is one HTTP call the provider made against the stub.
type Request struct {
	Method string
	Path   string
	Body   []byte
}

// Recorder collects requests in order.
type Recorder struct {
	mu   sync.Mutex
	reqs []Request
}

// Requests returns a copy of the recorded requests.
func (r *Recorder) Requests() []Request {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := make([]Request, len(r.reqs))
	copy(out, r.reqs)
	return out
}

// Reset drops everything recorded so far.
func (r *Recorder) Reset() {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.reqs = nil
}

func (r *Recorder) add(req Request) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.reqs = append(r.reqs, req)
}

// Stub is a TLS OCM stand-in that serves per-case fixtures. It is a real TCP
// listener so the terraform provider, an external process, can reach it.
type Stub struct {
	URL      string
	CAFile   string
	Recorder *Recorder

	server *httptest.Server
	caDir  string
}

// StartStub serves fixtures until Close. Fixture bodies that are not inline
// JSON are read from baseDir.
func StartStub(fixtures []Fixture, baseDir string) (*Stub, error) {
	rec := &Recorder{}
	routes, err := buildRoutes(fixtures, baseDir)
	if err != nil {
		return nil, err
	}
	// Every case gets the SSO token endpoint: the provider refreshes its
	// cluster client token even when one is configured.
	tokenRoute := route{
		method:   "POST",
		segments: splitPath(ssoTokenPath),
		status:   200,
		body:     []byte(`{"access_token":"` + stubJWT + `","expires_in":900,"token_type":"Bearer"}`),
	}
	routes = append([]route{tokenRoute}, routes...)

	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := readAll(r)
		rec.add(Request{Method: r.Method, Path: r.URL.Path, Body: body})
		for _, route := range routes {
			if route.matches(r.Method, r.URL.Path) {
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(route.status)
				_, _ = w.Write(route.body)
				return
			}
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusNotFound)
		payload, _ := json.Marshal(map[string]string{
			"kind":   "Error",
			"code":   "CLUSTERS-MGMT-404",
			"reason": fmt.Sprintf("unmatched fixture: %s %s", r.Method, r.URL.Path),
		})
		_, _ = w.Write(payload)
	})

	return newStubServer(handler, rec)
}

// newStubServer wraps a handler in a TLS listener and exports its CA.
func newStubServer(handler http.Handler, rec *Recorder) (*Stub, error) {
	server := httptest.NewUnstartedServer(handler)
	server.StartTLS()

	caDir, err := os.MkdirTemp("", "conformance-ca-*")
	if err != nil {
		server.Close()
		return nil, err
	}
	caFile := filepath.Join(caDir, "ca.pem")
	cert := server.Certificate()
	if cert == nil {
		server.Close()
		return nil, fmt.Errorf("stub started without a certificate")
	}
	pemBytes := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: cert.Raw})
	if err := os.WriteFile(caFile, pemBytes, 0o600); err != nil {
		server.Close()
		return nil, err
	}

	return &Stub{URL: server.URL, CAFile: caFile, Recorder: rec, server: server, caDir: caDir}, nil
}

// Close stops the server and removes the CA file.
func (s *Stub) Close() {
	if s.server != nil {
		s.server.Close()
	}
	if s.caDir != "" {
		_ = os.RemoveAll(s.caDir)
	}
}

type route struct {
	method   string
	segments []string
	status   int
	body     []byte
}

func (r route) matches(method, target string) bool {
	if r.method != "" && !strings.EqualFold(r.method, method) {
		return false
	}
	got := splitPath(target)
	if len(got) != len(r.segments) {
		return false
	}
	for i, want := range r.segments {
		if strings.HasPrefix(want, "{") && strings.HasSuffix(want, "}") {
			if got[i] == "" {
				return false
			}
			continue
		}
		if got[i] != want {
			return false
		}
	}
	return true
}

func splitPath(p string) []string {
	p = strings.Trim(path.Clean(p), "/")
	if p == "" {
		return nil
	}
	return strings.Split(p, "/")
}

func buildRoutes(fixtures []Fixture, baseDir string) ([]route, error) {
	routes := make([]route, 0, len(fixtures))
	for _, f := range fixtures {
		body, err := fixtureBody(f.Respond.Body, baseDir)
		if err != nil {
			return nil, fmt.Errorf("fixture %s %s: %w", f.Method, f.Path, err)
		}
		status := f.Respond.Status
		if status == 0 {
			status = http.StatusOK
		}
		routes = append(routes, route{
			method:   f.Method,
			segments: splitPath(f.Path),
			status:   status,
			body:     body,
		})
	}
	return routes, nil
}

func fixtureBody(body, baseDir string) ([]byte, error) {
	trimmed := strings.TrimSpace(body)
	if strings.HasPrefix(trimmed, "{") || strings.HasPrefix(trimmed, "[") {
		return []byte(trimmed), nil
	}
	return os.ReadFile(filepath.Join(baseDir, body))
}

func readAll(r *http.Request) ([]byte, error) {
	if r.Body == nil {
		return nil, nil
	}
	defer r.Body.Close()
	buf := make([]byte, 0, 1024)
	tmp := make([]byte, 1024)
	for {
		n, err := r.Body.Read(tmp)
		buf = append(buf, tmp[:n]...)
		if err != nil {
			return buf, nil
		}
	}
}
