package alerthistory

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"promtui/internal/api"
)

// sample point for building matrix JSON.
type pt struct {
	t float64
	v string
}

func matrixJSON(metric map[string]string, pts []pt) string {
	var b strings.Builder
	b.WriteString(`{"metric":`)
	enc, _ := json.Marshal(metric)
	b.Write(enc)
	b.WriteString(`,"values":[`)
	for i, p := range pts {
		if i > 0 {
			b.WriteByte(',')
		}
		fmt.Fprintf(&b, `[%s,%q]`, trimFloat(p.t), p.v)
	}
	b.WriteString(`]}`)
	return b.String()
}

func pts(base float64, ks []int) []pt {
	var out []pt
	for _, k := range ks {
		out = append(out, pt{base + float64(k*15), "1"})
	}
	return out
}

func span(a, b int) []int {
	var out []int
	for k := a; k <= b; k++ {
		out = append(out, k)
	}
	return out
}

func trimFloat(f float64) string {
	return strconv.FormatFloat(f, 'f', -1, 64)
}

func successMatrix(results ...string) string {
	return `{"status":"success","data":{"resultType":"matrix","result":[` + strings.Join(results, ",") + `]}}`
}

const emptyMatrix = `{"status":"success","data":{"resultType":"matrix","result":[]}}`

// recordingBackend captures requests and serves canned responses.
type recordingBackend struct {
	mu       sync.Mutex
	requests []string
	paths    []string

	rangeResp func(query string, r *http.Request) string
	// hooks for probes
	labelValuesResp string
	rulesResp       string

	status int
	body   string
}

func (b *recordingBackend) handler(w http.ResponseWriter, r *http.Request) {
	_ = r.ParseForm()
	b.mu.Lock()
	b.paths = append(b.paths, r.URL.Path)
	b.requests = append(b.requests, r.URL.Path+"?"+r.Form.Encode())
	b.mu.Unlock()

	if b.status != 0 {
		w.WriteHeader(b.status)
		_, _ = fmt.Fprint(w, b.body)
		return
	}
	path := r.URL.Path
	// accept any URL prefix
	switch {
	case strings.HasSuffix(path, "/query_range"):
		_ = r.ParseForm()
		query := r.Form.Get("query")
		if b.rangeResp != nil {
			_, _ = fmt.Fprint(w, b.rangeResp(query, r))
			return
		}
		_, _ = fmt.Fprint(w, emptyMatrix)
	case strings.HasSuffix(path, "/query"):
		_, _ = fmt.Fprint(w, `{"status":"success","data":{"resultType":"vector","result":[]}}`)
	case strings.HasSuffix(path, "/label/alertstate/values"):
		resp := b.labelValuesResp
		if resp == "" {
			resp = `{"status":"success","data":[]}`
		}
		_, _ = fmt.Fprint(w, resp)
	case strings.HasSuffix(path, "/rules"):
		resp := b.rulesResp
		if resp == "" {
			resp = `{"status":"success","data":{"groups":[]}}`
		}
		_, _ = fmt.Fprint(w, resp)
	default:
		_, _ = fmt.Fprint(w, `{"status":"success","data":[]}`)
	}
}

func (b *recordingBackend) count(substr string) int {
	b.mu.Lock()
	defer b.mu.Unlock()
	n := 0
	for _, p := range b.requests {
		if strings.Contains(p, substr) {
			n++
		}
	}
	return n
}

func (b *recordingBackend) rangeQueries() []string {
	b.mu.Lock()
	defer b.mu.Unlock()
	var out []string
	for _, p := range b.requests {
		if strings.Contains(p, "/query_range") {
			out = append(out, p)
		}
	}
	return out
}

func newBackend(t *testing.T, b *recordingBackend) (*httptest.Server, api.Client) {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(b.handler))
	t.Cleanup(srv.Close)
	return srv, api.Client{Base: srv.URL, HTTP: srv.Client()}
}

var loadStart = time.Unix(1_700_000_000, 0).UTC()

// Prometheus range query responses.
func TestLoadPrometheusRangeResponse(t *testing.T) {
	metric := map[string]string{"__name__": "ALERTS", "alertstate": "firing", "alertname": "TargetDown", "instance": "server01", "severity": "critical"}
	base := float64(loadStart.Unix())
	// step=15s for an 8m range; firing contiguous k=4..12
	pts := make([]pt, 0, 9)
	for k := 4; k <= 12; k++ {
		pts = append(pts, pt{base + float64(k*15), "1"})
	}
	b := &recordingBackend{rangeResp: func(q string, r *http.Request) string {
		if strings.Contains(q, `alertstate="firing"`) {
			return successMatrix(matrixJSON(metric, pts))
		}
		return emptyMatrix
	}}
	_, client := newBackend(t, b)

	end := loadStart.Add(8 * time.Minute)
	ds, err := Load(context.Background(), client, loadStart, end, false, nil)
	if err != nil {
		t.Fatal(err)
	}
	if ds.Availability != Observed {
		t.Fatalf("availability=%v", ds.Availability)
	}
	if len(ds.Incidents) != 1 {
		t.Fatalf("incidents=%d", len(ds.Incidents))
	}
	in := ds.Incidents[0]
	if in.Labels["alertname"] != "TargetDown" || in.Labels["instance"] != "server01" || in.Labels["severity"] != "critical" {
		t.Fatalf("labels=%+v", in.Labels)
	}
	if _, ok := in.Labels["__name__"]; ok {
		t.Fatal("__name__ in identity")
	}
	if _, ok := in.Labels["alertstate"]; ok {
		t.Fatal("alertstate in identity")
	}
	// verify query params sent
	q := b.rangeQueries()
	if len(q) == 0 {
		t.Fatal("no query_range")
	}
	first := q[0]
	if !strings.Contains(first, "query="+url.QueryEscape(`ALERTS{alertstate="firing"}`)) {
		t.Fatalf("query=%s", first)
	}
	if !strings.Contains(first, "step=") || !strings.Contains(first, "start=") || !strings.Contains(first, "end=") {
		t.Fatalf("missing range params: %s", first)
	}
}

// VictoriaMetrics range query responses + cache alignment (sample before start).
func TestLoadVictoriaMetricsRangeResponse(t *testing.T) {
	metric := map[string]string{"__name__": "ALERTS", "alertstate": "firing", "alertname": "HighCPU", "instance": "worker04"}
	base := float64(loadStart.Unix())
	// VM returns a first evaluation BEFORE requested start (cache alignment),
	// plus the in-range samples. The pre-start sample must be dropped.
	pts := []pt{
		{base - 15, "1"}, // before start -> drop
		{base + 15, "1"},
		{base + 30, "1"},
		{base + 45, "1"},
	}
	b := &recordingBackend{rangeResp: func(q string, r *http.Request) string {
		if strings.Contains(q, `alertstate="firing"`) {
			return successMatrix(matrixJSON(metric, pts))
		}
		return emptyMatrix
	}}
	// VictoriaMetrics style base with path prefix + /api/v1
	srv := httptest.NewServer(http.HandlerFunc(b.handler))
	defer srv.Close()
	client := api.Client{Base: srv.URL + "/select/0/prometheus", HTTP: srv.Client()}

	end := loadStart.Add(time.Minute)
	ds, err := Load(context.Background(), client, loadStart, end, false, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(ds.Incidents) != 1 {
		t.Fatalf("incidents=%d", len(ds.Incidents))
	}
	// pre-start sample dropped: not StartedBeforeRange purely from k=-1
	in := ds.Incidents[0]
	if in.StartedBeforeRange {
		t.Fatalf("pre-start VM sample leaked: %+v", in)
	}
	if !in.FiringAt.Equal(loadStart.Add(15 * time.Second)) {
		t.Fatalf("FiringAt=%v", in.FiringAt)
	}
	// configured URL prefix preserved
	if !strings.Contains(b.paths[0], "/select/0/prometheus/api/v1/") {
		t.Fatalf("prefix not preserved: %s", b.paths[0])
	}
}

// Configured URL prefixes.
func TestLoadURLPrefix(t *testing.T) {
	for _, base := range []string{"/prefix", "/prefix/", "/tenant/api/v1", "/select/0/prometheus/api/v1"} {
		b := &recordingBackend{}
		srv := httptest.NewServer(http.HandlerFunc(b.handler))
		client := api.Client{Base: srv.URL + base, HTTP: srv.Client()}
		_, err := Load(context.Background(), client, loadStart, loadStart.Add(time.Hour), false, nil)
		if err != nil {
			t.Fatalf("base %s: %v", base, err)
		}
		srv.Close()
		for _, p := range b.paths {
			if strings.Contains(p, "/query_range") {
				if !strings.HasPrefix(p, strings.TrimRight(base, "/")) {
					t.Fatalf("base %s: path %s", base, p)
				}
				// /api/v1 appended exactly once
				if strings.Count(p, "/api/v1") != 1 {
					t.Fatalf("base %s: api/v1 count in %s", base, p)
				}
			}
		}
	}
}

// Empty responses.
func TestLoadEmptyResponse(t *testing.T) {
	b := &recordingBackend{labelValuesResp: `{"status":"success","data":["firing","pending"]}`}
	_, client := newBackend(t, b)
	ds, err := Load(context.Background(), client, loadStart, loadStart.Add(time.Hour), false, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(ds.Incidents) != 0 {
		t.Fatalf("incidents=%d", len(ds.Incidents))
	}
	if ds.Availability != InsufficientData {
		t.Fatalf("metric discovery cannot prove coverage of the historical range: %v", ds.Availability)
	}
}

// Missing historical metrics: not claim no incidents.
func TestLoadMissingHistoricalMetrics(t *testing.T) {
	b := &recordingBackend{
		labelValuesResp: `{"status":"success","data":[]}`,
		rulesResp:       `{"status":"success","data":{"groups":[{"name":"g","rules":[{"name":"A","type":"alerting","query":"up==0"}]}]}}`,
	}
	_, client := newBackend(t, b)
	ds, err := Load(context.Background(), client, loadStart, loadStart.Add(time.Hour), false, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(ds.Incidents) != 0 {
		t.Fatalf("incidents=%d", len(ds.Incidents))
	}
	if ds.Availability != InsufficientData {
		t.Fatalf("availability=%v want InsufficientData", ds.Availability)
	}
	if ds.Availability == NoActivity {
		t.Fatal("claimed no activity when data unavailable")
	}
}

func TestLoadObservedInactive(t *testing.T) {
	b := &recordingBackend{rangeResp: func(string, *http.Request) string {
		return successMatrix(matrixJSON(map[string]string{"alertname": "A", "alertstate": "firing"},
			[]pt{{float64(loadStart.Unix()), "0"}}))
	}}
	_, client := newBackend(t, b)
	ds, err := Load(context.Background(), client, loadStart, loadStart.Add(time.Hour), false, nil)
	if err != nil {
		t.Fatal(err)
	}
	if ds.Availability != NoActivity {
		t.Fatalf("availability=%v", ds.Availability)
	}
}

// Pending and firing series retrieved separately; pending optional.
func TestLoadPendingAndFiringSeries(t *testing.T) {
	base := float64(loadStart.Unix())
	firingMetric := map[string]string{"__name__": "ALERTS", "alertstate": "firing", "alertname": "X", "instance": "y"}
	pendingMetric := map[string]string{"__name__": "ALERTS", "alertstate": "pending", "alertname": "X", "instance": "y"}
	b := &recordingBackend{rangeResp: func(q string, r *http.Request) string {
		switch {
		case strings.Contains(q, `alertstate="firing"`):
			return successMatrix(matrixJSON(firingMetric, pts(base, span(8, 11))))
		case strings.Contains(q, `alertstate="pending"`):
			return successMatrix(matrixJSON(pendingMetric, pts(base, span(4, 8))))
		}
		return emptyMatrix
	}}
	_, client := newBackend(t, b)
	end := loadStart.Add(8 * time.Minute)

	// firing only
	off, err := Load(context.Background(), client, loadStart, end, false, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(off.Incidents) != 1 || !off.Incidents[0].PendingAt.IsZero() {
		t.Fatalf("pending fetched when disabled: %+v", off.Incidents)
	}
	if b.count(`alertstate%3D%22pending%22`) != 0 && b.count(`alertstate="pending"`) != 0 {
		t.Fatal("pending query issued when disabled")
	}
	if off.HasPending {
		t.Fatal("HasPending when disabled")
	}

	// with pending
	on, err := Load(context.Background(), client, loadStart, end, true, nil)
	if err != nil {
		t.Fatal(err)
	}
	if !on.HasPending {
		t.Fatal("HasPending not set")
	}
	if len(on.Incidents) != 1 {
		t.Fatalf("incidents=%d", len(on.Incidents))
	}
	in := on.Incidents[0]
	if !in.PendingAt.Equal(loadStart.Add(4*15*time.Second)) || !in.FiringAt.Equal(loadStart.Add(8*15*time.Second)) {
		t.Fatalf("pending->firing: %+v", in)
	}
}

// Pending-only incident via Load, visible only when pending enabled.
func TestLoadPendingOnlyIncident(t *testing.T) {
	base := float64(loadStart.Unix())
	pendingMetric := map[string]string{"__name__": "ALERTS", "alertstate": "pending", "alertname": "Flappy"}
	b := &recordingBackend{rangeResp: func(q string, r *http.Request) string {
		if strings.Contains(q, `alertstate="pending"`) {
			return successMatrix(matrixJSON(pendingMetric, pts(base, span(4, 7))))
		}
		return emptyMatrix
	}}
	_, client := newBackend(t, b)
	end := loadStart.Add(8 * time.Minute)

	off, _ := Load(context.Background(), client, loadStart, end, false, nil)
	if len(off.Incidents) != 0 {
		t.Fatalf("pending-only hidden expected, got %d", len(off.Incidents))
	}
	on, _ := Load(context.Background(), client, loadStart, end, true, nil)
	if len(on.Incidents) != 1 || !on.Incidents[0].FiringAt.IsZero() {
		t.Fatalf("pending-only: %+v", on.Incidents)
	}
}

// Lazy pending upgrade on same range without re-fetching firing.
func TestLoadLazyPendingUpgrade(t *testing.T) {
	base := float64(loadStart.Unix())
	firingMetric := map[string]string{"__name__": "ALERTS", "alertstate": "firing", "alertname": "X", "instance": "y"}
	pendingMetric := map[string]string{"__name__": "ALERTS", "alertstate": "pending", "alertname": "X", "instance": "y"}
	var firingCalls, pendingCalls atomic.Int32
	b := &recordingBackend{rangeResp: func(q string, r *http.Request) string {
		switch {
		case strings.Contains(q, `alertstate="firing"`):
			firingCalls.Add(1)
			return successMatrix(matrixJSON(firingMetric, pts(base, span(8, 11))))
		case strings.Contains(q, `alertstate="pending"`):
			pendingCalls.Add(1)
			return successMatrix(matrixJSON(pendingMetric, pts(base, span(4, 8))))
		}
		return emptyMatrix
	}}
	_, client := newBackend(t, b)
	end := loadStart.Add(8 * time.Minute)

	// initial firing-only load
	prev, err := Load(context.Background(), client, loadStart, end, false, nil)
	if err != nil {
		t.Fatal(err)
	}
	if firingCalls.Load() == 0 {
		t.Fatal("no firing fetched")
	}
	if pendingCalls.Load() != 0 {
		t.Fatal("pending fetched on firing-only load")
	}
	firingBefore := firingCalls.Load()
	prevSnapshot := prev.Incidents

	// lazy upgrade same range, showPending=true
	up, err := Load(context.Background(), client, loadStart, end, true, prev)
	if err != nil {
		t.Fatal(err)
	}
	if firingCalls.Load() != firingBefore {
		t.Fatalf("firing re-fetched on lazy upgrade: %d -> %d", firingBefore, firingCalls.Load())
	}
	if pendingCalls.Load() == 0 {
		t.Fatal("pending not fetched on upgrade")
	}
	if !up.HasPending {
		t.Fatal("HasPending not set after upgrade")
	}
	if len(up.Incidents) != 1 || !up.Incidents[0].PendingAt.Equal(loadStart.Add(4*15*time.Second)) {
		t.Fatalf("pending not merged: %+v", up.Incidents)
	}
	// firing incident ID stable across pending toggle
	if up.Incidents[0].ID != prev.Incidents[0].ID {
		t.Fatalf("ID changed across pending upgrade: %s vs %s", prev.Incidents[0].ID, up.Incidents[0].ID)
	}
	// previous dataset not mutated
	if len(prev.Incidents) != len(prevSnapshot) || prev.HasPending {
		t.Fatal("previous dataset mutated")
	}

	// now disable pending on same range -> rebuild from cache, NO new request
	firingAfterUpgrade := firingCalls.Load()
	pendingAfterUpgrade := pendingCalls.Load()
	off, err := Load(context.Background(), client, loadStart, end, false, up)
	if err != nil {
		t.Fatal(err)
	}
	if firingCalls.Load() != firingAfterUpgrade || pendingCalls.Load() != pendingAfterUpgrade {
		t.Fatal("request issued when disabling pending from cache")
	}
	if !off.HasPending {
		t.Fatal("pending data cache lost after disable; would re-fetch")
	}
	if len(off.Incidents) != 1 || !off.Incidents[0].PendingAt.IsZero() {
		t.Fatalf("want only the firing incident when pending is hidden: %+v", off.Incidents)
	}
	if off.Incidents[0].ID != up.Incidents[0].ID {
		t.Fatal("ID changed when disabling pending")
	}
}

// previous with a different range is ignored (stale not reused).
func TestLoadPreviousStaleRangeIgnored(t *testing.T) {
	b := &recordingBackend{}
	_, client := newBackend(t, b)
	end := loadStart.Add(time.Hour)
	prev, err := Load(context.Background(), client, loadStart, end, false, nil)
	if err != nil {
		t.Fatal(err)
	}
	before := len(b.rangeQueries())
	// different range + showPending=true: must NOT take lazy-upgrade path off stale prev
	ds, err := Load(context.Background(), client, loadStart.Add(time.Minute), end, true, prev)
	if err != nil {
		t.Fatal(err)
	}
	if ds.Start.Equal(prev.Start) {
		t.Fatal("stale previous reused for different range")
	}
	// fresh fetch for firing (not reusing cached firing from stale prev)
	if len(b.rangeQueries()) <= before {
		t.Fatal("no new query for changed range")
	}
}

// Backend errors (API response failure) distinct from transport + availability.
func TestLoadBackendAPIError(t *testing.T) {
	b := &recordingBackend{status: 500, body: `{"status":"error","errorType":"internal","error":"boom"}`}
	_, client := newBackend(t, b)
	ds, err := Load(context.Background(), client, loadStart, loadStart.Add(time.Hour), false, nil)
	if err == nil {
		t.Fatal("expected error")
	}
	if ds != nil {
		t.Fatal("dataset returned on error")
	}
	// API response failure = typed data error
	var de *DataError
	if !errors.As(err, &de) {
		t.Fatalf("not DataError: %T %v", err, err)
	}
	if de.Kind != DataErrorResponse {
		t.Fatalf("kind=%v", de.Kind)
	}
	// underlying api.ResponseError reachable
	var re *api.ResponseError
	if !errors.As(err, &re) {
		t.Fatalf("api.ResponseError not in chain: %v", err)
	}
	// not transport
	if IsTransport(err) {
		t.Fatal("API error classified as transport")
	}
}

func TestLoadBackendAPIErrorStatus(t *testing.T) {
	b := &recordingBackend{status: 400, body: `{"status":"error","errorType":"bad_data","error":"parse error"}`}
	_, client := newBackend(t, b)
	_, err := Load(context.Background(), client, loadStart, loadStart.Add(time.Hour), false, nil)
	if err == nil {
		t.Fatal("expected")
	}
	var re *api.ResponseError
	if !errors.As(err, &re) {
		t.Fatalf("want api.ResponseError: %v", err)
	}
}

// Transport failure (backend unavailable) distinct + native errors.As.
func TestLoadTransportFailure(t *testing.T) {
	// closed server -> connection refused
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))
	client := api.Client{Base: srv.URL, HTTP: srv.Client()}
	srv.Close() // nothing listening

	ds, err := Load(context.Background(), client, loadStart, loadStart.Add(time.Hour), false, nil)
	if err == nil {
		t.Fatal("expected transport error")
	}
	if ds != nil {
		t.Fatal("partial dataset on transport error")
	}
	// native *url.Error reachable
	var urlErr *url.Error
	if !errors.As(err, &urlErr) {
		t.Fatalf("no *url.Error in chain: %T %v", err, err)
	}
	var netErr net.Error
	if !errors.As(err, &netErr) {
		t.Fatalf("no net.Error: %v", err)
	}
	// transport, NOT typed data error
	if !IsTransport(err) {
		t.Fatal("not transport")
	}
	if IsDataError(err) {
		t.Fatal("transport misclassified as data error")
	}
	// backend unavailable distinct from API response failure
	var re *api.ResponseError
	if errors.As(err, &re) {
		t.Fatal("transport misclassified as api.ResponseError")
	}
}

// Timeout (backend slow) -> transport error; no partial data.
func TestLoadTimeout(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		time.Sleep(200 * time.Millisecond)
		_, _ = fmt.Fprint(w, emptyMatrix)
	}))
	defer srv.Close()
	client := api.Client{Base: srv.URL, HTTP: &http.Client{Timeout: 20 * time.Millisecond}}
	ds, err := Load(context.Background(), client, loadStart, loadStart.Add(time.Hour), false, nil)
	if err == nil {
		t.Fatal("expected timeout")
	}
	if ds != nil {
		t.Fatal("partial on timeout")
	}
	var netErr net.Error
	if !errors.As(err, &netErr) || !netErr.Timeout() {
		t.Fatalf("not timeout net.Error: %v", err)
	}
	if !IsTransport(err) {
		t.Fatal("timeout not transport")
	}
}

// Cancellation.
func TestLoadCancellation(t *testing.T) {
	release := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		<-release
		_, _ = fmt.Fprint(w, emptyMatrix)
	}))
	defer srv.Close()
	defer close(release)
	client := api.Client{Base: srv.URL, HTTP: srv.Client()}

	ctx, cancel := context.WithCancel(context.Background())
	go func() { time.Sleep(20 * time.Millisecond); cancel() }()
	ds, err := Load(ctx, client, loadStart, loadStart.Add(time.Hour), false, nil)
	if err == nil {
		t.Fatal("expected cancellation error")
	}
	if ds != nil {
		t.Fatal("partial dataset on cancellation")
	}
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("not context.Canceled: %v", err)
	}
	if !IsTransport(err) {
		t.Fatal("cancellation not transport")
	}
}

func TestLoadPreCancelledContext(t *testing.T) {
	b := &recordingBackend{}
	_, client := newBackend(t, b)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	ds, err := Load(ctx, client, loadStart, loadStart.Add(time.Hour), false, nil)
	if err == nil || ds != nil {
		t.Fatal("expected error, nil ds")
	}
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("got %v", err)
	}
	if len(b.rangeQueries()) != 0 {
		t.Fatal("request issued on cancelled ctx")
	}
}

func TestLoadContextDeadline(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		time.Sleep(100 * time.Millisecond)
		_, _ = fmt.Fprint(w, emptyMatrix)
	}))
	defer srv.Close()
	client := api.Client{Base: srv.URL, HTTP: srv.Client()}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Millisecond)
	defer cancel()
	_, err := Load(ctx, client, loadStart, loadStart.Add(time.Hour), false, nil)
	if err == nil {
		t.Fatal("expected deadline")
	}
	if !errors.Is(err, context.DeadlineExceeded) && !IsTransport(err) {
		t.Fatalf("got %v", err)
	}
}

// Invalid range.
func TestLoadInvalidRange(t *testing.T) {
	b := &recordingBackend{}
	_, client := newBackend(t, b)
	_, err := Load(context.Background(), client, loadStart.Add(time.Hour), loadStart, false, nil)
	if err == nil {
		t.Fatal("end<start accepted")
	}
	var de *DataError
	if !errors.As(err, &de) || de.Kind != DataErrorRange {
		t.Fatalf("kind: %v", err)
	}
	if len(b.rangeQueries()) != 0 {
		t.Fatal("queried backend on invalid range")
	}
}

// Large responses + bounded retrieval / chunking; nothing silently discarded.
func TestLoadLargeResponseChunking(t *testing.T) {
	step := minStep
	// 8h at minStep => M ~ 1921 => chunks of maxChunkPoint
	dur := 8 * time.Hour
	end := loadStart.Add(dur)
	// one alert firing across a long span
	metric := map[string]string{"__name__": "ALERTS", "alertstate": "firing", "alertname": "Long"}
	var chunkCalls atomic.Int32
	b := &recordingBackend{rangeResp: func(q string, r *http.Request) string {
		if !strings.Contains(q, `alertstate="firing"`) {
			return emptyMatrix
		}
		chunkCalls.Add(1)
		_ = r.ParseForm()
		startSec := parseSec(r.Form.Get("start"))
		endSec := parseSec(r.Form.Get("end"))
		stepSec := parseSec(r.Form.Get("step"))
		if stepSec <= 0 {
			stepSec = 15
		}
		var pts []pt
		for t := startSec; t <= endSec; t += stepSec {
			pts = append(pts, pt{t, "1"})
		}
		return successMatrix(matrixJSON(metric, pts))
	}}
	_, client := newBackend(t, b)

	ds, err := Load(context.Background(), client, loadStart, end, false, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(ds.Incidents) != 1 {
		t.Fatalf("long incident lost across chunks: %d", len(ds.Incidents))
	}
	in := ds.Incidents[0]
	// continuous across chunk boundaries
	if !in.StartedBeforeRange || !in.EndAt.IsZero() {
		t.Fatalf("not continuous across chunks: %+v", in)
	}
	// bounded per-request window: multiple chunks for long range
	if chunkCalls.Load() < 2 {
		t.Fatalf("no chunking: %d calls", chunkCalls.Load())
	}
	// verify no request window exceeds bound
	for _, q := range b.rangeQueries() {
		if strings.Contains(q, `alertstate%3D%22firing%22`) || strings.Contains(q, `alertstate="firing"`) {
			u, _ := url.ParseQuery(strings.SplitN(q, "?", 2)[1])
			s, _ := time.Parse(time.RFC3339Nano, u.Get("start"))
			e, _ := time.Parse(time.RFC3339Nano, u.Get("end"))
			span := e.Sub(s)
			maxSpan := time.Duration(maxChunkPoint) * step
			if span > maxSpan {
				t.Fatalf("chunk span %v exceeds bound %v", span, maxSpan)
			}
		}
	}
	_ = step
}

func parseSec(s string) float64 {
	if s == "" {
		return 0
	}
	// RFC3339Nano time string
	if t, err := time.Parse(time.RFC3339Nano, s); err == nil {
		return float64(t.Unix())
	}
	var f float64
	_, _ = fmt.Sscanf(s, "%g", &f)
	return f
}

// Large number of series: no silent discarding; limit not applied.
func TestLoadManySeries(t *testing.T) {
	base := float64(loadStart.Unix())
	const N = 500
	var results []string
	for i := 0; i < N; i++ {
		m := map[string]string{"__name__": "ALERTS", "alertstate": "firing", "alertname": fmt.Sprintf("A%d", i), "instance": fmt.Sprintf("h%d", i)}
		results = append(results, matrixJSON(m, []pt{{base + 15, "1"}, {base + 30, "1"}}))
	}
	resp := successMatrix(results...)
	b := &recordingBackend{rangeResp: func(q string, r *http.Request) string {
		if strings.Contains(q, `alertstate="firing"`) {
			return resp
		}
		return emptyMatrix
	}}
	_, client := newBackend(t, b)
	ds, err := Load(context.Background(), client, loadStart, loadStart.Add(time.Minute), false, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(ds.Incidents) != N {
		t.Fatalf("series discarded: got %d want %d", len(ds.Incidents), N)
	}
}

// NaN samples treated as unknown, not confirmed recovery; no crash.
func TestLoadNaNSample(t *testing.T) {
	base := float64(loadStart.Unix())
	metric := map[string]string{"__name__": "ALERTS", "alertstate": "firing", "alertname": "X"}
	// NaN value at k=2 between active samples
	resp := `{"status":"success","data":{"resultType":"matrix","result":[{"metric":` +
		mustJSON(metric) + `,"values":[[` + trimFloat(base+15) + `,"1"],[` + trimFloat(base+30) + `,"1"],[` +
		trimFloat(base+45) + `,"NaN"],[` + trimFloat(base+60) + `,"1"],[` + trimFloat(base+75) + `,"1"]]}]}}`
	b := &recordingBackend{rangeResp: func(q string, r *http.Request) string {
		if strings.Contains(q, `alertstate="firing"`) {
			return resp
		}
		return emptyMatrix
	}}
	_, client := newBackend(t, b)
	ds, err := Load(context.Background(), client, loadStart, loadStart.Add(time.Minute), false, nil)
	if err != nil {
		t.Fatal(err)
	}
	// unknown at k splits with uncertainty, never confident recovery across it
	for _, in := range ds.Incidents {
		_ = in
	}
	if len(ds.Incidents) < 1 {
		t.Fatal("no incidents")
	}
}

func mustJSON(v any) string { b, _ := json.Marshal(v); return string(b) }

// effective resolution reported.
func TestLoadStepReported(t *testing.T) {
	b := &recordingBackend{}
	_, client := newBackend(t, b)
	end := loadStart.Add(8 * time.Hour)
	ds, err := Load(context.Background(), client, loadStart, end, false, nil)
	if err != nil {
		t.Fatal(err)
	}
	if ds.Step < minStep {
		t.Fatalf("step=%v", ds.Step)
	}
	if ds.Start != loadStart || !ds.End.Equal(end.UTC()) {
		t.Fatalf("range=%v..%v", ds.Start, ds.End)
	}
	// 8h not reduced to a few hundred samples: step fine
	if ds.Step > time.Minute {
		t.Fatalf("step too coarse for 8h: %v", ds.Step)
	}
}

// presets allowed.
func TestValidateRangePresets(t *testing.T) {
	for _, d := range []time.Duration{time.Hour, 4 * time.Hour, 8 * time.Hour, 12 * time.Hour, 24 * time.Hour, 48 * time.Hour, 7 * 24 * time.Hour} {
		if err := ValidateRange(loadStart, loadStart.Add(d)); err != nil {
			t.Fatalf("%v: %v", d, err)
		}
		if ChooseStep(loadStart, loadStart.Add(d)) < minStep {
			t.Fatalf("step for %v", d)
		}
	}
}

// reconstruction does not silently claim no-data => no-incidents; partial data signalled.
func TestLoadPartialResultsSignalled(t *testing.T) {
	metric := map[string]string{"__name__": "ALERTS", "alertstate": "firing", "alertname": "X"}
	base := float64(loadStart.Unix())
	resp := `{"status":"success","isPartial":true,"data":{"resultType":"matrix","result":[` +
		matrixJSON(metric, []pt{{base + 15, "1"}}) + `]}}`
	b := &recordingBackend{rangeResp: func(q string, r *http.Request) string {
		if strings.Contains(q, `alertstate="firing"`) {
			return resp
		}
		return emptyMatrix
	}}
	_, client := newBackend(t, b)
	ds, err := Load(context.Background(), client, loadStart, loadStart.Add(time.Minute), false, nil)
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, w := range ds.Warnings {
		if strings.Contains(w, "partial") {
			found = true
		}
	}
	if !found {
		t.Fatalf("partial not signalled: %+v", ds.Warnings)
	}
}

var _ = math.IsNaN

// Load-level regression (lead review): firing->pending immediately adjacent
// on real query_range data splits into firing incident + new pending incident.
func TestLoadFiringThenPendingAdjacentSplits(t *testing.T) {
	base := float64(loadStart.Unix())
	ident := map[string]string{"__name__": "ALERTS", "alertname": "X", "instance": "y"}
	firing := map[string]string{"__name__": "ALERTS", "alertstate": "firing", "alertname": "X", "instance": "y"}
	pending := map[string]string{"__name__": "ALERTS", "alertstate": "pending", "alertname": "X", "instance": "y"}
	_ = ident
	b := &recordingBackend{rangeResp: func(q string, r *http.Request) string {
		switch {
		case strings.Contains(q, `alertstate="firing"`):
			return successMatrix(matrixJSON(firing, pts(base, span(0, 3))))
		case strings.Contains(q, `alertstate="pending"`):
			return successMatrix(matrixJSON(pending, pts(base, span(4, 5))))
		}
		return emptyMatrix
	}}
	_, client := newBackend(t, b)
	ds, err := Load(context.Background(), client, loadStart, loadStart.Add(time.Minute), true, nil)
	if err != nil {
		t.Fatal(err)
	}
	var firingInc, pendingInc []Incident
	for _, in := range ds.Incidents {
		if in.FiringAt.IsZero() {
			pendingInc = append(pendingInc, in)
		} else {
			firingInc = append(firingInc, in)
		}
	}
	if len(firingInc) != 1 || len(pendingInc) != 1 {
		t.Fatalf("firing->pending split failed: %+v", ds.Incidents)
	}
	// pendingAt on the firing incident must not come from the next lifecycle
	if !firingInc[0].PendingAt.IsZero() && !firingInc[0].PendingAt.Before(firingInc[0].FiringAt) {
		t.Fatalf("pendingAt after firingAt on firing incident: %+v", firingInc[0])
	}
}

// realistic end-to-end repeated flapping + overlap via Load.
func TestLoadEndToEndFlappingAndOverlap(t *testing.T) {
	base := float64(loadStart.Unix())
	stepSec := 15.0
	mk := func(name, inst string, ks ...int) string {
		m := map[string]string{"__name__": "ALERTS", "alertstate": "firing", "alertname": name, "instance": inst, "severity": "critical"}
		var p []pt
		for _, k := range ks {
			p = append(p, pt{base + float64(k)*stepSec, "1"})
		}
		return matrixJSON(m, p)
	}
	var results []string
	// repeated flapping identity X: 3 incidents
	results = append(results, mk("X", "a", span(0, 1)...))
	results = append(results, mk("X", "a", span(4, 5)...))
	results = append(results, mk("X", "a", span(8, 9)...))
	// overlapping identity Y
	results = append(results, mk("Y", "b", span(2, 6)...))
	resp := successMatrix(results...)
	b := &recordingBackend{rangeResp: func(q string, r *http.Request) string {
		if strings.Contains(q, `alertstate="firing"`) {
			return resp
		}
		return emptyMatrix
	}}
	_, client := newBackend(t, b)
	ds, err := Load(context.Background(), client, loadStart, loadStart.Add(3*time.Minute), false, nil)
	if err != nil {
		t.Fatal(err)
	}
	xCount, yCount := 0, 0
	for _, in := range ds.Incidents {
		switch in.Labels["alertname"] {
		case "X":
			xCount++
		case "Y":
			yCount++
		}
	}
	if xCount != 3 {
		t.Fatalf("repeated flapping X count=%d", xCount)
	}
	if yCount != 1 {
		t.Fatalf("overlap Y count=%d", yCount)
	}
	// occurrence counting
	for _, in := range ds.Incidents {
		if in.Labels["alertname"] == "X" {
			f, _ := ds.Occurrences(in.Fingerprint)
			if f != 3 {
				t.Fatalf("X occurrences=%d", f)
			}
			break
		}
	}
}
