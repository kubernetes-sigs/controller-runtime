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

package manager

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/meta"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/client-go/rest"
	"k8s.io/client-go/tools/leaderelection/resourcelock"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/cluster"
	"sigs.k8s.io/controller-runtime/pkg/leaderelection"
	metricsserver "sigs.k8s.io/controller-runtime/pkg/metrics/server"
	"sigs.k8s.io/controller-runtime/pkg/recorder"
)

func TestManagerUserAgentID(t *testing.T) {
	server, requests := newUserAgentTestServer(t, `{"apiVersion":"v1","kind":"ConfigMap","metadata":{"name":"test","namespace":"default"}}`)
	shared := &rest.Config{Host: server.URL}
	custom := &rest.Config{Host: server.URL, UserAgent: "configured/1.0"}
	defaultUA := rest.DefaultKubernetesUserAgent()
	_, suffix, ok := strings.Cut(defaultUA, "/")
	if !ok {
		t.Fatalf("unexpected default User-Agent: %q", defaultUA)
	}

	for _, tt := range []struct {
		name     string
		config   *rest.Config
		id       string
		want     string
		wantCopy bool
	}{
		{name: "unchanged default", config: shared, want: defaultUA},
		{name: "first manager ID", config: shared, id: "first-manager", want: "first-manager/" + suffix, wantCopy: true},
		{name: "second manager ID", config: shared, id: "second-manager", want: "second-manager/" + suffix, wantCopy: true},
		{name: "default after custom managers", config: shared, want: defaultUA},
		{name: "explicit user agent", config: custom, id: "ignored", want: custom.UserAgent},
		{name: "explicit user agent without ID", config: custom, want: custom.UserAgent},
	} {
		t.Run(tt.name, func(t *testing.T) {
			original := tt.config.UserAgent
			opts := userAgentTestOptions(t)
			opts.UserAgentID = tt.id
			mgr, err := New(tt.config, opts)
			if err != nil {
				t.Fatal(err)
			}
			if err := mgr.GetAPIReader().Get(t.Context(), client.ObjectKey{Namespace: "default", Name: "test"}, &corev1.ConfigMap{}); err != nil {
				t.Fatal(err)
			}
			assertUserAgentRequest(t, requests, "GET", tt.want)
			obj := &corev1.ConfigMap{}
			obj.Namespace = "default"
			obj.Name = "test"
			if err := mgr.GetClient().Create(t.Context(), obj); err != nil {
				t.Fatal(err)
			}
			assertUserAgentRequest(t, requests, "POST", tt.want)
			if tt.config.UserAgent != original {
				t.Errorf("caller config mutated: %q, want %q", tt.config.UserAgent, original)
			}
			if tt.wantCopy {
				if mgr.GetConfig() == tt.config || mgr.GetConfig().UserAgent != tt.want {
					t.Errorf("manager config did not expose independent ID: %q", mgr.GetConfig().UserAgent)
				}
			} else if mgr.GetConfig() != tt.config {
				t.Error("manager changed the existing GetConfig identity without applying an ID")
			}
		})
	}

	// The standalone cluster using the same original config retains its own defaults.
	opts := userAgentTestOptions(t)
	standalone, err := cluster.New(shared, func(o *cluster.Options) { o.Scheme = opts.Scheme; o.MapperProvider = opts.MapperProvider })
	if err != nil {
		t.Fatal(err)
	}
	if err := standalone.GetAPIReader().Get(t.Context(), client.ObjectKey{Namespace: "default", Name: "test"}, &corev1.ConfigMap{}); err != nil {
		t.Fatal(err)
	}
	assertUserAgentRequest(t, requests, "GET", defaultUA)
}

func TestManagerUserAgentIDLeaderElectionConfig(t *testing.T) {
	server, requests := newUserAgentTestServer(t, `{"apiVersion":"v1","kind":"ConfigMap","metadata":{"name":"test","namespace":"default"}}`)
	leaderServer, leaderRequests := newUserAgentTestServer(t, `{"apiVersion":"coordination.k8s.io/v1","kind":"Lease","metadata":{"name":"test-leader","namespace":"default"}}`)
	config := &rest.Config{Host: server.URL}
	leaderConfig := &rest.Config{Host: leaderServer.URL, UserAgent: "leader-config/2.0"}
	opts := userAgentTestOptions(t)
	opts.UserAgentID = "custom-manager"
	opts.LeaderElection = true
	opts.LeaderElectionID = "test-leader"
	opts.LeaderElectionNamespace = "default"
	opts.LeaderElectionConfig = leaderConfig
	opts.newResourceLock = func(config *rest.Config, provider recorder.Provider, lockOpts leaderelection.Options) (resourcelock.Interface, error) {
		if config.Host != leaderConfig.Host || config.UserAgent != leaderConfig.UserAgent || config == leaderConfig {
			t.Errorf("independent leader config was not preserved: host=%q user-agent=%q", config.Host, config.UserAgent)
		}
		return leaderelection.NewResourceLock(config, provider, lockOpts)
	}
	mgr, err := New(config, opts)
	if err != nil {
		t.Fatal(err)
	}
	_, suffix, _ := strings.Cut(rest.DefaultKubernetesUserAgent(), "/")
	if err := mgr.GetAPIReader().Get(t.Context(), client.ObjectKey{Namespace: "default", Name: "test"}, &corev1.ConfigMap{}); err != nil {
		t.Fatal(err)
	}
	assertUserAgentRequest(t, requests, "GET", "custom-manager/"+suffix)
	if _, _, err := mgr.(*controllerManager).resourceLock.Get(t.Context()); err != nil {
		t.Fatal(err)
	}
	// Existing lease transport uses client-go AddUserAgent, independently of manager ID.
	assertUserAgentRequest(t, leaderRequests, "GET", rest.DefaultKubernetesUserAgent()+"/leader-election")
	if leaderConfig.UserAgent != "leader-config/2.0" || config.UserAgent != "" {
		t.Error("caller configuration was mutated")
	}
}

type userAgentRequest struct{ method, userAgent string }

func newUserAgentTestServer(t *testing.T, response string) (*httptest.Server, <-chan userAgentRequest) {
	t.Helper()
	requests := make(chan userAgentRequest, 8)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests <- userAgentRequest{method: r.Method, userAgent: r.UserAgent()}
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, response)
	}))
	t.Cleanup(server.Close)
	return server, requests
}

func assertUserAgentRequest(t *testing.T, requests <-chan userAgentRequest, method, want string) {
	t.Helper()
	select {
	case got := <-requests:
		if got.method != method || got.userAgent != want {
			t.Errorf("request = %+v, want %s User-Agent %q", got, method, want)
		}
	default:
		t.Error("request was not received")
	}
}

func userAgentTestOptions(t *testing.T) Options {
	t.Helper()
	scheme := runtime.NewScheme()
	if err := corev1.AddToScheme(scheme); err != nil {
		t.Fatal(err)
	}
	return Options{Scheme: scheme, Metrics: metricsserver.Options{BindAddress: "0"}, MapperProvider: func(*rest.Config, *http.Client) (meta.RESTMapperWithContext, error) {
		mapper := meta.NewDefaultRESTMapper([]schema.GroupVersion{corev1.SchemeGroupVersion})
		mapper.Add(corev1.SchemeGroupVersion.WithKind("ConfigMap"), meta.RESTScopeNamespace)
		return mapper, nil
	}}
}
