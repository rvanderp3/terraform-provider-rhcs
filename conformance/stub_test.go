// Copyright Red Hat
// SPDX-License-Identifier: Apache-2.0

package conformance

import (
	"crypto/tls"
	"crypto/x509"
	"io"
	"net/http"
	"os"
	"strings"
	"testing"
)

func stubClient(t *testing.T, s *Stub) *http.Client {
	t.Helper()
	pem, err := os.ReadFile(s.CAFile)
	if err != nil {
		t.Fatal(err)
	}
	pool := x509.NewCertPool()
	if !pool.AppendCertsFromPEM(pem) {
		t.Fatal("bad CA pem")
	}
	return &http.Client{Transport: &http.Transport{TLSClientConfig: &tls.Config{RootCAs: pool}}}
}

func get(t *testing.T, client *http.Client, url string) (int, string) {
	t.Helper()
	resp, err := client.Get(url)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, string(body)
}

func TestStubServesFixtureAndRecords(t *testing.T) {
	stub, err := StartStub([]Fixture{{
		Method:  "GET",
		Path:    "/api/clusters_mgmt/v1/clusters/123",
		Respond: Respond{Status: 200, Body: `{"kind":"Cluster","id":"123"}`},
	}}, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer stub.Close()

	status, body := get(t, stubClient(t, stub), stub.URL+"/api/clusters_mgmt/v1/clusters/123")
	if status != 200 || body != `{"kind":"Cluster","id":"123"}` {
		t.Fatalf("status=%d body=%q", status, body)
	}
	reqs := stub.Recorder.Requests()
	if len(reqs) != 1 || reqs[0].Method != "GET" || reqs[0].Path != "/api/clusters_mgmt/v1/clusters/123" {
		t.Fatalf("requests %+v", reqs)
	}
}

func TestStubWildcardMatchesOneSegment(t *testing.T) {
	stub, err := StartStub([]Fixture{{
		Method:  "PATCH",
		Path:    "/api/clusters_mgmt/v1/clusters/{id}/autoscaler",
		Respond: Respond{Status: 200, Body: `{"ok":true}`},
	}}, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer stub.Close()
	client := stubClient(t, stub)

	req, _ := http.NewRequest("PATCH", stub.URL+"/api/clusters_mgmt/v1/clusters/abc/autoscaler", strings.NewReader(`{}`))
	resp, err := client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != 200 {
		t.Fatalf("wildcard did not match: %d", resp.StatusCode)
	}

	status, _ := get(t, client, stub.URL+"/api/clusters_mgmt/v1/clusters/abc/autoscaler/extra")
	if status != 404 {
		t.Fatalf("wildcard matched more than one segment: %d", status)
	}
}

func TestStubUnmatchedRequestIsRecordedAnd404(t *testing.T) {
	stub, err := StartStub(nil, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer stub.Close()

	status, body := get(t, stubClient(t, stub), stub.URL+"/api/clusters_mgmt/v1/clusters/999")
	if status != 404 {
		t.Fatalf("status %d", status)
	}
	if !strings.Contains(body, "GET /api/clusters_mgmt/v1/clusters/999") {
		t.Fatalf("404 body must name method and path: %s", body)
	}
	if reqs := stub.Recorder.Requests(); len(reqs) != 1 {
		t.Fatalf("unmatched request must be recorded, got %+v", reqs)
	}
}

func TestStubBodyFromFileIsResolvedUnderBaseDir(t *testing.T) {
	dir := t.TempDir()
	writeFile(t, dir+"/cluster.json", `{"kind":"Cluster","id":"from-file"}`)

	stub, err := StartStub([]Fixture{{
		Method:  "GET",
		Path:    "/api/clusters_mgmt/v1/clusters/123",
		Respond: Respond{Status: 200, Body: "cluster.json"},
	}}, dir)
	if err != nil {
		t.Fatal(err)
	}
	defer stub.Close()

	_, body := get(t, stubClient(t, stub), stub.URL+"/api/clusters_mgmt/v1/clusters/123")
	if !strings.Contains(body, "from-file") {
		t.Fatalf("file body not used: %s", body)
	}
}
