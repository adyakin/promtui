package api

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

const vmAlertFixture = `{
 "state":"firing","name":"HaproxyHasNoAliveBackends","value":"0",
 "labels":{"alertgroup":"haproxy","alertname":"HaproxyHasNoAliveBackends","instance":"S-NSK90-MS00143.t-global.bcs:7000","job":"consul-sd","proxy":"minio","servicename":"bcs-minio-clicard-01","severity":"critical","sourceservicename":"bcs-vic"},
 "activeAt":"2026-11-24T07:20:00+03:00","id":"4564276932026302966","rule_id":"3452656140727507818","group_id":"2485214638202814937",
 "expression":"haproxy_backend_active_servers{proxy!=\"stats\"} + haproxy_backend_backup_servers == 0"
}`

func TestParseVMAlertRef(t *testing.T) {
	const ids = "?group_id=2485214638202814937&alert_id=4564276932026302966"
	for _, tc := range []struct {
		url     string
		wantErr string
	}{
		{"https://EXAMPLE.com:443/proxy/east/vmalert/alert" + ids, ""},
		{"http://deb:6403/vmalert/alert" + ids, ""},
		{"https://example.com/proxy/east/alert" + ids + "&alert_id=3", "IDs"},
		{"https://example.com/proxy/east/alert?group_id=abc&alert_id=3", "IDs"},
	} {
		ref, err := ParseVMAlertRef(tc.url)
		if (tc.wantErr != "" && (err == nil || !strings.Contains(err.Error(), tc.wantErr))) ||
			(tc.wantErr == "" && (err != nil || ref != (VMAlertRef{"2485214638202814937", "4564276932026302966"}))) {
			t.Fatalf("%s: %v %v", tc.url, ref, err)
		}
	}
}

func TestVMAlertAPI(t *testing.T) {
	ref := VMAlertRef{"2485214638202814937", "4564276932026302966"}
	for _, tc := range []struct {
		name, body string
		wantErr    error
		code       int
	}{
		{"production fixture", vmAlertFixture, nil, 200},
		{"missing fields", `{}`, ErrVMAlertResponse, 200},
		{"numeric id", strings.Replace(vmAlertFixture, `"4564276932026302966"`, `4564276932026302966`, 1), ErrVMAlertResponse, 200},
		{"mismatched id", strings.Replace(vmAlertFixture, `"4564276932026302966"`, `"1"`, 1), ErrVMAlertResponse, 200},
		{"mismatched group", strings.Replace(vmAlertFixture, `"2485214638202814937"`, `"1"`, 1), ErrVMAlertResponse, 200},
		{"invalid time", strings.Replace(vmAlertFixture, `"2026-11-24T07:20:00+03:00"`, `"yesterday"`, 1), ErrVMAlertResponse, 200},
		{"resolved", `{"error":"can't find alert","errorType":404}`, ErrVMAlertNotFound, 404},
		{"redirect refused", "", ErrVMAlertResponse, 302},
		{"authentication", "", ErrVMAlertAuth, 401},
		{"source down", "", ErrVMAlertUnavailable, 503},
	} {
		t.Run(tc.name, func(t *testing.T) {
			srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method != "GET" || r.URL.Path != "/proxy/vmalert/api/v1/alert" ||
					r.URL.Query().Get("group_id") != ref.GroupID || r.URL.Query().Get("alert_id") != ref.AlertID {
					t.Errorf("unexpected request: %v", r.URL)
				}
				w.Header().Set("Location", "/unexpected-redirect")
				w.WriteHeader(tc.code)
				fmt.Fprint(w, tc.body)
			}))
			defer srv.Close()
			c := Client{Base: srv.URL + "/proxy/vmalert/api/v1", HTTP: srv.Client()}
			got, err := c.VMAlert(context.Background(), ref)
			if tc.wantErr != nil {
				if !errors.Is(err, tc.wantErr) {
					t.Fatalf("got %v, want %s", err, tc.wantErr)
				}
				return
			}
			if err != nil || got.RuleID != "3452656140727507818" || !strings.Contains(got.Expression, "haproxy_backend_backup_servers == 0") ||
				got.ActiveAt.UTC().Format(time.RFC3339) != "2026-11-24T04:20:00Z" {
				t.Fatalf("got %+v %v", got, err)
			}
		})
	}
}

func TestVMAlertRequestFailures(t *testing.T) {
	srv := httptest.NewTLSServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		<-r.Context().Done()
	}))
	defer srv.Close()
	ref := VMAlertRef{"2", "4"}
	untrusted := Client{Base: srv.URL, HTTP: &http.Client{}}
	if _, err := untrusted.VMAlert(context.Background(), ref); !errors.Is(err, ErrVMAlertAuth) {
		t.Fatalf("untrusted TLS error: %v", err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()
	trusted := Client{Base: srv.URL, HTTP: srv.Client()}
	if _, err := trusted.VMAlert(ctx, ref); !errors.Is(err, ErrVMAlertTimeout) {
		t.Fatalf("request timeout: %v", err)
	}
}
