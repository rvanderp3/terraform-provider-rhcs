// Copyright Red Hat
// SPDX-License-Identifier: Apache-2.0

package conformance

import (
	"bufio"
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"time"
)

// syntheticClusterID is the cluster identifier the corpus and committed states
// use. Recorded traffic is rewritten to it so a cassette and a state fixture
// refer to the same object.
const syntheticClusterID = "123"

// cassetteHeader is the first line of a cassette: when and where it was
// recorded. A stale cassette is a failure, not a quiet pass.
type cassetteHeader struct {
	Recorded  string `json:"recorded"`
	OCM       string `json:"ocm"`
	ClusterID string `json:"cluster_id,omitempty"`
}

// cassetteEntry is one recorded exchange.
type cassetteEntry struct {
	Method       string `json:"method"`
	Path         string `json:"path"`
	RequestBody  string `json:"request_body,omitempty"`
	Status       int    `json:"status"`
	ResponseBody string `json:"response_body"`
}

// CassetteAge reports how old a cassette is.
func CassetteAge(path string) (time.Duration, error) {
	file, err := os.Open(path)
	if err != nil {
		return 0, err
	}
	defer file.Close()
	scanner := bufio.NewScanner(file)
	scanner.Buffer(make([]byte, 0, 64*1024), 8*1024*1024)
	if !scanner.Scan() {
		return 0, fmt.Errorf("%s: no header line", path)
	}
	var header cassetteHeader
	if err := json.Unmarshal(scanner.Bytes(), &header); err != nil {
		return 0, fmt.Errorf("%s: bad header: %w", path, err)
	}
	recorded, err := time.Parse(time.RFC3339, header.Recorded)
	if err != nil {
		return 0, fmt.Errorf("%s: bad recorded timestamp: %w", path, err)
	}
	return time.Since(recorded), nil
}

// StartCassette replays a recorded cassette. Entries are consumed in order, so
// a path requested twice can answer differently. A cassette older than maxAge
// is refused.
func StartCassette(path string, maxAge time.Duration) (*Stub, error) {
	file, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer file.Close()
	scanner := bufio.NewScanner(file)
	scanner.Buffer(make([]byte, 0, 64*1024), 8*1024*1024)
	if !scanner.Scan() {
		return nil, fmt.Errorf("%s: no header line", path)
	}
	var header cassetteHeader
	if err := json.Unmarshal(scanner.Bytes(), &header); err != nil {
		return nil, fmt.Errorf("%s: bad header: %w", path, err)
	}
	recorded, err := time.Parse(time.RFC3339, header.Recorded)
	if err != nil {
		return nil, fmt.Errorf("%s: bad recorded timestamp: %w", path, err)
	}
	if age := time.Since(recorded); maxAge > 0 && age > maxAge {
		return nil, fmt.Errorf("%s: cassette recorded %s ago, older than %s; re-record it with: conformance record --case <id>",
			path, age.Round(time.Hour), maxAge)
	}
	var entries []cassetteEntry
	for scanner.Scan() {
		line := bytes.TrimSpace(scanner.Bytes())
		if len(line) == 0 {
			continue
		}
		var entry cassetteEntry
		if err := json.Unmarshal(line, &entry); err != nil {
			return nil, fmt.Errorf("%s: bad entry: %w", path, err)
		}
		entries = append(entries, entry)
	}
	if err := scanner.Err(); err != nil {
		return nil, err
	}

	used := make([]bool, len(entries))
	recorder := &Recorder{}
	stub, err := newStubServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := readAll(r)
		recorder.add(Request{Method: r.Method, Path: r.URL.Path, Body: body})
		for i, entry := range entries {
			if used[i] {
				continue
			}
			if entry.Method != "" && entry.Method != r.Method {
				continue
			}
			if !samePattern(entry.Path, r.URL.Path) && entry.Path != r.URL.Path {
				continue
			}
			used[i] = true
			w.Header().Set("Content-Type", "application/json")
			status := entry.Status
			if status == 0 {
				status = http.StatusOK
			}
			w.WriteHeader(status)
			_, _ = io.WriteString(w, entry.ResponseBody)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusNotFound)
		fmt.Fprintf(w, `{"kind":"Error","code":"CLUSTERS-MGMT-404","reason":"cassette exhausted: %s %s"}`, r.Method, r.URL.Path)
	}), recorder)
	if err != nil {
		return nil, err
	}
	return stub, nil
}

// StartRecorder proxies to a real OCM endpoint, recording each exchange.
func StartRecorder(upstreamURL, token string, recorderLog *[]cassetteEntry) (*Stub, error) {
	recorder := &Recorder{}
	stub, err := newStubServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := readAll(r)
		recorder.add(Request{Method: r.Method, Path: r.URL.Path, Body: body})

		target := upstreamURL + r.URL.Path
		if r.URL.RawQuery != "" {
			target += "?" + r.URL.RawQuery
		}
		req, err := http.NewRequest(r.Method, target, bytes.NewReader(body))
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadGateway)
			return
		}
		req.Header = r.Header.Clone()
		req.Header.Del("Authorization")
		req.Header.Set("Authorization", "Bearer "+token)
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadGateway)
			return
		}
		defer resp.Body.Close()
		respBody, _ := io.ReadAll(resp.Body)
		redacted := redactBody(string(respBody))
		*recorderLog = append(*recorderLog, cassetteEntry{
			Method:       r.Method,
			Path:         r.URL.Path,
			RequestBody:  redactBody(string(body)),
			Status:       resp.StatusCode,
			ResponseBody: redacted,
		})
		for key, values := range resp.Header {
			for _, value := range values {
				w.Header().Add(key, value)
			}
		}
		w.WriteHeader(resp.StatusCode)
		_, _ = io.WriteString(w, redacted)
	}), recorder)
	if err != nil {
		return nil, err
	}
	return stub, nil
}

// RecordCassette runs one case against live OCM through the recording proxy and
// writes a redacted cassette with the real cluster ID rewritten to the case's
// synthetic ID. Recording is a credentialed, side-effecting run: it is the
// tier-4 path, not a peer of the offline commands.
func RecordCassette(cfg Config, c Case, outPath string) error {
	if cfg.OCMURL == "" || cfg.OCMToken == "" || cfg.ClusterID == "" {
		return fmt.Errorf("recording needs --ocm-url, --ocm-token and --cluster-id")
	}
	if cfg.ClusterID == syntheticClusterID {
		return fmt.Errorf("refusing to record against the synthetic cluster id %q; pass a real cluster via RHCS_CLUSTER_ID", syntheticClusterID)
	}
	var entries []cassetteEntry
	stub, err := StartRecorder(cfg.OCMURL, cfg.OCMToken, &entries)
	if err != nil {
		return err
	}
	defer stub.Close()
	_, runner, _, cleanup, err := setupCaseWithStub(cfg, c, stub)
	if err != nil {
		return err
	}
	defer cleanup()
	for _, step := range c.Steps {
		if reason := step.SkipIf.reason(cfg.ProviderVersion); reason != "" {
			continue
		}
		if detail := runStep(runner, stub, step); detail != "" {
			return fmt.Errorf("case %s failed while recording: %s", c.ID, detail)
		}
	}
	for i := range entries {
		entries[i] = rewriteClusterID(entries[i], cfg.ClusterID, syntheticClusterID)
	}
	if err := os.MkdirAll(filepath.Dir(outPath), 0o755); err != nil {
		return err
	}
	return writeCassetteFile(outPath, cfg.OCMURL, entries)
}

// writeCassetteFile writes a header plus the given entries.
func writeCassetteFile(path, ocmURL string, entries []cassetteEntry) error {
	file, err := os.Create(path)
	if err != nil {
		return err
	}
	defer file.Close()
	encoder := json.NewEncoder(file)
	if err := encoder.Encode(cassetteHeader{Recorded: time.Now().UTC().Format(time.RFC3339), OCM: ocmURL}); err != nil {
		return err
	}
	for _, entry := range entries {
		if err := encoder.Encode(entry); err != nil {
			return err
		}
	}
	return nil
}

// rewriteClusterID replaces a real cluster identifier with the synthetic one
// the corpus uses, so recorded paths match committed state fixtures.
func rewriteClusterID(entry cassetteEntry, realID, syntheticID string) cassetteEntry {
	if realID == "" {
		return entry
	}
	entry.Path = replaceAll(entry.Path, realID, syntheticID)
	entry.RequestBody = replaceAll(entry.RequestBody, realID, syntheticID)
	entry.ResponseBody = replaceAll(entry.ResponseBody, realID, syntheticID)
	return entry
}

func replaceAll(haystack, old, new string) string {
	if old == "" {
		return haystack
	}
	return string(bytes.ReplaceAll([]byte(haystack), []byte(old), []byte(new)))
}

// redactBody removes credentials from a JSON body.
func redactBody(body string) string {
	var decoded map[string]any
	if err := json.Unmarshal([]byte(body), &decoded); err != nil {
		return body
	}
	redactMap(decoded)
	data, err := json.Marshal(decoded)
	if err != nil {
		return body
	}
	return string(data)
}

func redactMap(value map[string]any) {
	for key, item := range value {
		switch typed := item.(type) {
		case string:
			if isSecretKey(key) {
				value[key] = "REDACTED"
			}
			_ = typed
		case map[string]any:
			redactMap(typed)
		case []any:
			for _, element := range typed {
				if nested, ok := element.(map[string]any); ok {
					redactMap(nested)
				}
			}
		}
	}
}

func isSecretKey(key string) bool {
	switch key {
	case "token", "refresh_token", "access_token", "client_secret", "id_token":
		return true
	}
	return false
}
