// Copyright Red Hat
// SPDX-License-Identifier: Apache-2.0

package conformance

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func writeCassette(t *testing.T, recorded time.Time, entries ...string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "case.jsonl")
	lines := []string{`{"recorded":"` + recorded.Format(time.RFC3339) + `","ocm":"https://api.openshift.com","cluster_id":"REAL-ID"}`}
	lines = append(lines, entries...)
	writeFile(t, path, strings.Join(lines, "\n")+"\n")
	return path
}

func TestCassetteReplaysInOrder(t *testing.T) {
	path := writeCassette(t, time.Now(),
		`{"method":"GET","path":"/api/clusters_mgmt/v1/clusters/123","status":200,"response_body":"{\"n\":1}"}`,
		`{"method":"GET","path":"/api/clusters_mgmt/v1/clusters/123","status":200,"response_body":"{\"n\":2}"}`,
	)
	stub, err := StartCassette(path, 30*24*time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	defer stub.Close()
	client := stubClient(t, stub)

	_, first := get(t, client, stub.URL+"/api/clusters_mgmt/v1/clusters/123")
	_, second := get(t, client, stub.URL+"/api/clusters_mgmt/v1/clusters/123")
	if first != `{"n":1}` || second != `{"n":2}` {
		t.Fatalf("replay order wrong: %q then %q", first, second)
	}
}

func TestCassetteReplayExhaustionIs404(t *testing.T) {
	path := writeCassette(t, time.Now(),
		`{"method":"GET","path":"/api/once","status":200,"response_body":"{}"}`,
	)
	stub, err := StartCassette(path, 30*24*time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	defer stub.Close()
	client := stubClient(t, stub)
	if status, _ := get(t, client, stub.URL+"/api/once"); status != 200 {
		t.Fatalf("first replay status %d", status)
	}
	if status, _ := get(t, client, stub.URL+"/api/once"); status != 404 {
		t.Fatalf("second replay must be 404, got %d", status)
	}
}

func TestStaleCassetteIsAnError(t *testing.T) {
	path := writeCassette(t, time.Now().Add(-40*24*time.Hour),
		`{"method":"GET","path":"/api/x","status":200,"response_body":"{}"}`,
	)
	_, err := StartCassette(path, 30*24*time.Hour)
	if err == nil {
		t.Fatal("expected staleness error")
	}
	if !strings.Contains(err.Error(), "re-record") {
		t.Fatalf("error must name the remedy, got %v", err)
	}
}

func TestCassetteMissingHeaderIsAnError(t *testing.T) {
	path := filepath.Join(t.TempDir(), "empty.jsonl")
	writeFile(t, path, "\n")
	if _, err := StartCassette(path, 24*time.Hour); err == nil {
		t.Fatal("expected error for a cassette without a header")
	}
}

func TestRedactionRemovesTokens(t *testing.T) {
	body := `{"access_token":"secret-1","refresh_token":"secret-2","client_secret":"secret-3","id":"keep"}`
	redacted := redactBody(body)
	for _, secret := range []string{"secret-1", "secret-2", "secret-3"} {
		if strings.Contains(redacted, secret) {
			t.Fatalf("secret survived redaction: %s", redacted)
		}
	}
	if !strings.Contains(redacted, "keep") {
		t.Fatalf("redaction removed non-secret data: %s", redacted)
	}
}

func TestRecordRewritesClusterID(t *testing.T) {
	entry := cassetteEntry{
		Method:       "GET",
		Path:         "/api/clusters_mgmt/v1/clusters/REAL-ID/autoscaler",
		RequestBody:  `{"cluster":"REAL-ID"}`,
		ResponseBody: `{"id":"REAL-ID","href":"/api/clusters_mgmt/v1/clusters/REAL-ID"}`,
	}
	got := rewriteClusterID(entry, "REAL-ID", "123")
	if strings.Contains(got.Path+got.RequestBody+got.ResponseBody, "REAL-ID") {
		t.Fatalf("cluster id survived the rewrite: %+v", got)
	}
	if !strings.Contains(got.ResponseBody, `"123"`) {
		t.Fatalf("rewrite did not apply: %+v", got)
	}
}

func TestCassetteRoundTrip(t *testing.T) {
	path := filepath.Join(t.TempDir(), "c.jsonl")
	entries := []cassetteEntry{
		{Method: "GET", Path: "/api/x", Status: 200, ResponseBody: `{"a":1}`},
	}
	if err := writeCassetteFile(path, "https://api.openshift.com", entries); err != nil {
		t.Fatal(err)
	}
	age, err := CassetteAge(path)
	if err != nil {
		t.Fatal(err)
	}
	if age < 0 || age > time.Minute {
		t.Fatalf("age %v", age)
	}
	if _, err := os.Stat(path); err != nil {
		t.Fatal(err)
	}
}

func TestRecordRefusesSyntheticClusterID(t *testing.T) {
	err := RecordCassette(Config{OCMURL: "https://example", OCMToken: "t", ClusterID: "123"}, Case{ID: "x"}, "out.jsonl")
	if err == nil || !strings.Contains(err.Error(), "RHCS_CLUSTER_ID") {
		t.Fatalf("expected refusal naming RHCS_CLUSTER_ID, got %v", err)
	}
}

func TestRecordRefusesWithoutCredentials(t *testing.T) {
	if err := RecordCassette(Config{}, Case{ID: "x"}, "out.jsonl"); err == nil {
		t.Fatal("expected credentials error")
	}
}
