/*
Copyright 2026 The Kubernetes Authors.

Licensed under the Apache License, Version 2.0 (the "License");
you may not use this file except in compliance with the License.
You may obtain a copy of the License at

    http://www.apache.org/licenses/LICENSE-2.0

Unless required by applicable law or agreed to in writing, software
distributed under the License is distributed on an "AS IS" BASIS,
WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
See the License for the specific language governing permissions and
limitations under the License.
*/

package admission_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	admissionv1 "k8s.io/api/admission/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"sigs.k8s.io/controller-runtime/pkg/metrics"
	"sigs.k8s.io/controller-runtime/pkg/webhook"
	"sigs.k8s.io/controller-runtime/pkg/webhook/admission"
)

const (
	admissionMetric = "controller_runtime_webhook_admission_responses_total"
	transportMetric = "controller_runtime_webhook_requests_total"
	validReview     = `{"apiVersion":"admission.k8s.io/v1","kind":"AdmissionReview","request":{"uid":"test"}}`
)

func TestAdmissionResponseMetrics(t *testing.T) {
	for _, tc := range []struct {
		name        string
		body        string
		contentType string
		response    admission.Response
		wantCode    int32
		wantLabel   string
	}{
		{"allowed", validReview, "application/json", admission.Allowed(""), 200, "200"},
		{"denied", validReview, "application/json", admission.Denied(""), 403, "403"},
		{"rate limited", validReview, "application/json", admission.Errored(429, errors.New("limited")), 429, "429"},
		{"internal error", validReview, "application/json", admission.Errored(500, errors.New("failed")), 500, "500"},
		{"missing result", validReview, "application/json", admission.Response{Allowed: true}, 200, "200"},
		{"zero status", validReview, "application/json", responseWithCode(0), 200, "200"},
		{"min valid", validReview, "application/json", responseWithCode(100), 100, "100"},
		{"max valid", validReview, "application/json", responseWithCode(599), 599, "599"},
		{"too low", validReview, "application/json", responseWithCode(99), 99, "unknown"},
		{"too high", validReview, "application/json", responseWithCode(600), 600, "unknown"},
		{"negative", validReview, "application/json", responseWithCode(-2147483648), -2147483648, "unknown"},
		{"huge", validReview, "application/json", responseWithCode(2147483647), 2147483647, "unknown"},
		{"malformed", "{", "application/json", admission.Response{}, 400, "400"},
		{"empty", "", "application/json", admission.Response{}, 400, "400"},
		{"empty nonnil stream", "", "application/json", admission.Response{}, 200, "200"},
		{"wrong content type", validReview, "text/plain", admission.Response{}, 400, "400"},
		{"oversized", strings.Repeat("x", 7*1024*1024), "application/json", admission.Response{}, 413, "413"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			path := "/" + t.Name() + "/"
			hook := &admission.Webhook{
				Handler: admission.HandlerFunc(func(context.Context, admission.Request) admission.Response { return tc.response }),
				// A user callback may replace the context; the metrics still use the registered path.
				WithContextFunc: func(context.Context, *http.Request) context.Context { return t.Context() },
			}
			server := webhook.NewServer(webhook.Options{})
			server.Register(path, hook)
			beforeAdmission := metricCodes(t, admissionMetric, path)
			beforeTransport := metricCodes(t, transportMetric, path)
			req := httptest.NewRequest(http.MethodPost, path+"suffix", strings.NewReader(tc.body))
			// httptest.NewRequest with an empty reader still has a non-nil body.
			if tc.name == "empty" {
				req.Body = http.NoBody
			}
			req.Header.Set("Content-Type", tc.contentType)
			rec := httptest.NewRecorder()
			server.WebhookMux().ServeHTTP(rec, req)
			if rec.Code != http.StatusOK {
				t.Fatalf("HTTP status = %d, want 200", rec.Code)
			}
			var review admissionv1.AdmissionReview
			if err := json.Unmarshal(rec.Body.Bytes(), &review); err != nil {
				t.Fatal(err)
			}
			if review.Response == nil || review.Response.Result == nil || review.Response.Result.Code != tc.wantCode {
				t.Fatalf("response = %s, want admission code %d", rec.Body, tc.wantCode)
			}
			assertMetricDelta(t, admissionMetric, path, beforeAdmission, map[string]float64{tc.wantLabel: 1})
			assertMetricDelta(t, transportMetric, path, beforeTransport, map[string]float64{"200": 1})
		})
	}
}

func TestStandaloneAdmissionResponseMetrics(t *testing.T) {
	hook := &admission.Webhook{Handler: admission.HandlerFunc(func(context.Context, admission.Request) admission.Response { return admission.Denied("") })}
	for _, path := range []string{"/standalone-one", "/standalone-two", ""} {
		t.Run(fmt.Sprintf("metrics path %q", path), func(t *testing.T) {
			handler, err := admission.StandaloneWebhook(hook, admission.StandaloneOptions{MetricsPath: path})
			if err != nil {
				t.Fatal(err)
			}
			before := metricCodes(t, admissionMetric, path)
			rawPath := "/actual-url-not-metric-label"
			beforeRaw := metricCodes(t, admissionMetric, rawPath)
			req := httptest.NewRequest(http.MethodPost, rawPath, strings.NewReader(validReview))
			req.Header.Set("Content-Type", "application/json")
			rec := httptest.NewRecorder()
			handler.ServeHTTP(rec, req)
			if rec.Code != 200 {
				t.Fatalf("HTTP status = %d", rec.Code)
			}
			want := map[string]float64{}
			if path != "" {
				want["403"] = 1
			}
			assertMetricDelta(t, admissionMetric, path, before, want)
			assertMetricDelta(t, admissionMetric, rawPath, beforeRaw, map[string]float64{})
		})
	}
}

func TestNonAdmissionHandlerHasNoAdmissionResponseMetrics(t *testing.T) {
	path := "/non-admission-handler"
	server := webhook.NewServer(webhook.Options{})
	server.Register(path, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(500) }))
	beforeAdmission := metricCodes(t, admissionMetric, path)
	beforeTransport := metricCodes(t, transportMetric, path)
	rec := httptest.NewRecorder()
	server.WebhookMux().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, path, nil))
	if rec.Code != 500 {
		t.Fatalf("HTTP status=%d", rec.Code)
	}
	assertMetricDelta(t, admissionMetric, path, beforeAdmission, map[string]float64{})
	assertMetricDelta(t, transportMetric, path, beforeTransport, map[string]float64{"500": 1})
}

func TestAdmissionResponseMetricsOnWriteFailure(t *testing.T) {
	for _, tc := range []struct {
		name     string
		failures int
		partial  int
		want     map[string]float64
	}{
		{"fallback written", 1, 0, map[string]float64{"500": 1}},
		{"partial first write", 1, 5, map[string]float64{}},
		{"both writes fail", 2, 0, map[string]float64{}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			path := "/" + t.Name()
			hook := &admission.Webhook{Handler: admission.HandlerFunc(func(context.Context, admission.Request) admission.Response { return admission.Allowed("") })}
			handler, err := admission.StandaloneWebhook(hook, admission.StandaloneOptions{MetricsPath: path})
			if err != nil {
				t.Fatal(err)
			}
			before := metricCodes(t, admissionMetric, path)
			beforeTransport := metricCodes(t, transportMetric, path)
			req := httptest.NewRequest(http.MethodPost, path, strings.NewReader(validReview))
			req.Header.Set("Content-Type", "application/json")
			w := &failingResponseWriter{ResponseRecorder: httptest.NewRecorder(), failures: tc.failures, partial: tc.partial}
			handler.ServeHTTP(w, req)
			if w.writes != 2 {
				t.Fatalf("writes = %d, want 2", w.writes)
			}
			if w.Code != http.StatusOK {
				t.Fatalf("HTTP status = %d, want 200", w.Code)
			}
			if tc.failures == 1 {
				data := w.Body.Bytes()
				if tc.partial > 0 {
					if json.Valid(data) {
						t.Fatalf("partial write followed by fallback should not produce valid JSON: %q", data)
					}
					if len(data) <= tc.partial {
						t.Fatalf("fallback did not write response bytes: %q", data)
					}
					// The fallback is still attempted and its bytes must remain unchanged.
					data = data[tc.partial:]
				}
				var review admissionv1.AdmissionReview
				if err := json.Unmarshal(data, &review); err != nil {
					t.Fatal(err)
				}
				if review.Response == nil || review.Response.Result == nil || review.Response.Result.Code != 500 {
					t.Fatalf("fallback response = %v", review.Response)
				}
			} else if w.Body.Len() != 0 {
				t.Fatalf("unexpected response bytes after two failed writes: %q", w.Body)
			}
			assertMetricDelta(t, admissionMetric, path, before, tc.want)
			assertMetricDelta(t, transportMetric, path, beforeTransport, map[string]float64{"200": 1})
		})
	}
}

func TestAdmissionResponseMetricsConcurrentAliases(t *testing.T) {
	type contextKey struct{}
	const requests = 50
	pathA, pathB := "/"+t.Name()+"/a/", "/"+t.Name()+"/b/"
	hook := &admission.Webhook{
		WithContextFunc: func(_ context.Context, r *http.Request) context.Context {
			return context.WithValue(t.Context(), contextKey{}, r.URL.Path)
		},
		Handler: admission.HandlerFunc(func(ctx context.Context, req admission.Request) admission.Response {
			if req.UID != "test" {
				t.Errorf("request UID = %s, want test", req.UID)
			}
			switch ctx.Value(contextKey{}) {
			case pathA + "suffix":
				return admission.Allowed("")
			case pathB + "suffix":
				return admission.Denied("")
			default:
				t.Errorf("unexpected user context: %v", ctx.Value(contextKey{}))
				return admission.Errored(500, errors.New("unexpected context"))
			}
		}),
	}
	server := webhook.NewServer(webhook.Options{})
	server.Register(pathA, hook)
	server.Register(pathB, hook)
	beforeA, beforeB := metricCodes(t, admissionMetric, pathA), metricCodes(t, admissionMetric, pathB)
	transportA, transportB := metricCodes(t, transportMetric, pathA), metricCodes(t, transportMetric, pathB)
	var wg sync.WaitGroup
	for range requests {
		for _, path := range []string{pathA, pathB} {
			wg.Go(func() {
				req := httptest.NewRequest(http.MethodPost, path+"suffix", strings.NewReader(validReview))
				req.Header.Set("Content-Type", "application/json")
				rec := httptest.NewRecorder()
				server.WebhookMux().ServeHTTP(rec, req)
				var review admissionv1.AdmissionReview
				if err := json.Unmarshal(rec.Body.Bytes(), &review); err != nil {
					t.Error(err)
					return
				}
				wantCode := int32(http.StatusOK)
				if path == pathB {
					wantCode = http.StatusForbidden
				}
				if rec.Code != http.StatusOK || review.Response == nil || review.Response.Result == nil ||
					review.Response.UID != "test" || review.Response.Result.Code != wantCode {
					t.Errorf("HTTP status %d, response %s, want HTTP 200 and admission code %d", rec.Code, rec.Body, wantCode)
				}
			})
		}
	}
	wg.Wait()
	assertMetricDelta(t, admissionMetric, pathA, beforeA, map[string]float64{"200": requests})
	assertMetricDelta(t, admissionMetric, pathB, beforeB, map[string]float64{"403": requests})
	assertMetricDelta(t, transportMetric, pathA, transportA, map[string]float64{"200": requests})
	assertMetricDelta(t, transportMetric, pathB, transportB, map[string]float64{"200": requests})
}

func responseWithCode(code int32) admission.Response {
	return admission.Response{Result: &metav1.Status{Code: code}}
}

type failingResponseWriter struct {
	*httptest.ResponseRecorder
	failures int
	writes   int
	partial  int
}

func (w *failingResponseWriter) Write(b []byte) (int, error) {
	w.writes++
	if w.writes <= w.failures {
		if w.writes == 1 && w.partial > 0 {
			n, err := w.ResponseRecorder.Write(b[:w.partial])
			if err != nil {
				return n, err
			}
			return n, errors.New("partial write")
		}
		return 0, errors.New("broken pipe")
	}
	return w.ResponseRecorder.Write(b)
}

func metricCodes(t *testing.T, name, path string) map[string]float64 {
	t.Helper()
	families, err := metrics.Registry.Gather()
	if err != nil {
		t.Fatal(err)
	}
	out := map[string]float64{}
	for _, family := range families {
		if family.GetName() != name {
			continue
		}
		for _, metric := range family.GetMetric() {
			labels := map[string]string{}
			for _, label := range metric.GetLabel() {
				labels[label.GetName()] = label.GetValue()
			}
			if labels["webhook"] != path {
				continue
			}
			if len(labels) != 2 || labels["code"] == "" {
				t.Fatalf("unexpected labels in metric %s: %v", name, labels)
			}
			out[labels["code"]] = metric.GetCounter().GetValue()
		}
	}
	return out
}

func assertMetricDelta(t *testing.T, name, path string, before, want map[string]float64) {
	t.Helper()
	after := metricCodes(t, name, path)
	delta := map[string]float64{}
	for code, count := range after {
		if change := count - before[code]; change != 0 {
			delta[code] = change
		}
	}
	if !maps.Equal(delta, want) {
		t.Errorf("%s{%q} delta = %v, want %v", name, path, delta, want)
	}
}
