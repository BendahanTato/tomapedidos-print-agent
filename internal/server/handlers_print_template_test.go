package server

import (
	"bytes"
	"encoding/json"
	"net/http"
	"os"
	"testing"
)

func makeTemplateJob(t *testing.T, id string, render json.RawMessage) map[string]any {
	t.Helper()
	job := map[string]any{
		"job_id":     id,
		"printer_id": "cocina",
		"template":   "kitchen",
		"header":     map[string]any{"order_number": 105, "customer_name": "Gonzalo", "created_at": "2026-12-15T12:30:00.000Z"},
		"items":      []map[string]any{{"qty": 2, "name": "Pizza"}},
		"footer":     "Gracias",
		"options":    map[string]any{"cut": "partial", "copies": 1, "feed_lines_before": 3},
	}
	if render != nil {
		job["render"] = render
	}
	return job
}

func TestPrintBatchTemplateModes(t *testing.T) {
	ts, _, _, _ := setupTestServer(t)
	valid, err := os.ReadFile("testdata/render.envelope.json")
	if err != nil {
		t.Fatal(err)
	}
	invalid, err := os.ReadFile("testdata/invalid-render.json")
	if err != nil {
		t.Fatal(err)
	}
	body, err := json.Marshal(BatchRequest{Jobs: []PrintJob{}})
	if err != nil {
		t.Fatal(err)
	}
	payload := map[string]any{"jobs": []map[string]any{
		makeTemplateJob(t, "legacy-job", nil),
		makeTemplateJob(t, "declarative-job", json.RawMessage(valid)),
		makeTemplateJob(t, "invalid-job", json.RawMessage(invalid)),
	}}
	body, err = json.Marshal(payload)
	if err != nil {
		t.Fatal(err)
	}
	resp, err := http.Post(ts.URL+"/print/batch", "application/json", bytes.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusAccepted {
		t.Fatalf("status = %d, want 202", resp.StatusCode)
	}
	var parsed BatchResponse
	if err := json.NewDecoder(resp.Body).Decode(&parsed); err != nil {
		t.Fatal(err)
	}
	want := []string{"legacy", "declarative_v1", "legacy_fallback"}
	if len(parsed.Jobs) != len(want) {
		t.Fatalf("got %d jobs, want %d", len(parsed.Jobs), len(want))
	}
	for i, expected := range want {
		if parsed.Jobs[i].RenderMode != expected {
			t.Fatalf("job %d render_mode = %q, want %q", i, parsed.Jobs[i].RenderMode, expected)
		}
	}
	if parsed.Jobs[1].TemplateID != "builtin.kitchen.v1" {
		t.Fatalf("declarative template id = %q", parsed.Jobs[1].TemplateID)
	}
	if len(parsed.Jobs[2].Warnings) == 0 {
		t.Fatal("expected fallback warning")
	}
}

func TestHealthDeclaresTemplateCapabilities(t *testing.T) {
	ts, _, _, _ := setupTestServer(t)
	resp, err := http.Get(ts.URL + "/health")
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d", resp.StatusCode)
	}
	var health HealthResponse
	if err := json.NewDecoder(resp.Body).Decode(&health); err != nil {
		t.Fatal(err)
	}
	if len(health.Capabilities.DeclarativeTemplates) != 1 || health.Capabilities.DeclarativeTemplates[0] != "1" {
		t.Fatalf("capabilities = %+v", health.Capabilities)
	}
}

func TestRenderMetadataIsSnapshotStable(t *testing.T) {
	ts, _, q, _ := setupTestServer(t)
	valid, err := os.ReadFile("testdata/render.envelope.json")
	if err != nil {
		t.Fatal(err)
	}
	payload := map[string]any{"jobs": []map[string]any{makeTemplateJob(t, "snapshot-job", json.RawMessage(valid))}}
	body, err := json.Marshal(payload)
	if err != nil {
		t.Fatal(err)
	}
	resp, err := http.Post(ts.URL+"/print/batch", "application/json", bytes.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	var parsed BatchResponse
	if err := json.NewDecoder(resp.Body).Decode(&parsed); err != nil {
		t.Fatal(err)
	}
	job, ok := q.Get(parsed.Jobs[0].JobID)
	if !ok {
		t.Fatal("job was not queued")
	}
	if len(job.Payload) == 0 || !bytes.HasPrefix(job.Payload, []byte{0x1b, 0x40}) {
		t.Fatalf("queue payload is not rendered ESC/POS: %x", job.Payload)
	}
	if parsed.Jobs[0].TemplateRevision != 1 {
		t.Fatalf("revision = %d", parsed.Jobs[0].TemplateRevision)
	}
}
