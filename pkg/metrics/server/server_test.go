/*
Copyright The Kubernetes Authors.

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

package server

import (
	"context"
	"crypto/tls"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/prometheus/client_golang/prometheus/promhttp"
	certutil "k8s.io/client-go/util/cert"
)

func TestServer(t *testing.T) {
	RegisterFailHandler(Fail)
	RunSpecs(t, "Metrics Server Suite")
}

var _ = Describe("handlerOpts", func() {
	type testCase struct {
		server                    defaultServer
		expectedErrorHandling     promhttp.HandlerErrorHandling
		expectedEnableOpenMetrics bool
	}

	DescribeTable("returns the expected handler options",
		func(tc *testCase) {
			opts := tc.server.handlerOpts()

			Expect(opts.ErrorHandling).To(Equal(tc.expectedErrorHandling))
			Expect(opts.EnableOpenMetrics).To(Equal(tc.expectedEnableOpenMetrics))
		},
		Entry("with defaults", &testCase{
			server:                    defaultServer{},
			expectedErrorHandling:     promhttp.HTTPErrorOnError,
			expectedEnableOpenMetrics: true,
		}),
		Entry("with overrides", &testCase{
			server: defaultServer{
				options: Options{
					HandlerOpts: []func(*promhttp.HandlerOpts){
						func(opts *promhttp.HandlerOpts) {
							opts.ErrorHandling = promhttp.ContinueOnError
							opts.EnableOpenMetrics = false
						},
					},
				},
			},
			expectedErrorHandling:     promhttp.ContinueOnError,
			expectedEnableOpenMetrics: false,
		}),
	)
})

var _ = Describe("metrics server certificate watcher", func() {
	It("returns nil when the server context is cancelled", func(specCtx SpecContext) {
		ctx, cancel := context.WithCancel(specCtx)
		defer cancel()

		dir := GinkgoT().TempDir()
		certPEM, keyPEM, err := certutil.GenerateSelfSignedCertKey("localhost", nil, nil)
		Expect(err).NotTo(HaveOccurred())
		Expect(os.WriteFile(filepath.Join(dir, "tls.crt"), certPEM, 0o600)).To(Succeed())
		Expect(os.WriteFile(filepath.Join(dir, "tls.key"), keyPEM, 0o600)).To(Succeed())

		srv, err := NewServer(Options{
			SecureServing: true,
			BindAddress:   "127.0.0.1:0",
			CertDir:       dir,
		}, nil, nil)
		Expect(err).NotTo(HaveOccurred())

		errCh := make(chan error, 1)
		go func() {
			defer GinkgoRecover()
			errCh <- srv.Start(ctx)
		}()

		Eventually(srv.(*defaultServer).GetBindAddr, 5*time.Second).ShouldNot(BeEmpty())
		cancel()
		Eventually(errCh, 5*time.Second).Should(Receive(BeNil()))
	})

	It("returns an error when the certificate watcher fails", func(specCtx SpecContext) {
		ctx, cancel := context.WithCancel(specCtx)
		defer cancel()

		// The cert watcher is only used when both files exist.
		dir := GinkgoT().TempDir()
		Expect(os.WriteFile(filepath.Join(dir, "tls.crt"), nil, 0o600)).To(Succeed())
		Expect(os.WriteFile(filepath.Join(dir, "tls.key"), nil, 0o600)).To(Succeed())

		srv, err := NewServer(Options{
			SecureServing: true,
			BindAddress:   "127.0.0.1:0",
			CertDir:       dir,
		}, nil, nil)
		Expect(err).NotTo(HaveOccurred())
		watcherErr := errors.New("certificate watcher boom")
		srv.(*defaultServer).newCertWatcher = func(string, string) (certWatcher, error) {
			return &fakeCertWatcher{startErr: watcherErr}, nil
		}

		errCh := make(chan error, 1)
		go func() {
			defer GinkgoRecover()
			errCh <- srv.Start(ctx)
		}()

		Eventually(errCh, 5*time.Second).Should(Receive(MatchError(watcherErr)))
	})
})

var _ = Describe("StartedChecker", func() {
	DescribeTable("is healthy after the server has been started",
		func(specCtx SpecContext, opts Options) {
			ctx, cancel := context.WithCancel(specCtx)
			defer cancel()

			srv, err := NewServer(opts, nil, nil)
			Expect(err).NotTo(HaveOccurred())
			checker := srv.StartedChecker()
			Expect(checker(nil)).NotTo(Succeed())

			errCh := make(chan error, 1)
			go func() {
				defer GinkgoRecover()
				errCh <- srv.Start(ctx)
			}()

			Eventually(func() error { return checker(nil) }, 5*time.Second).Should(Succeed())

			cancel()
			Eventually(errCh, 5*time.Second).Should(Receive(BeNil()))
			Expect(checker(nil)).NotTo(Succeed())
		},
		Entry("insecure", Options{BindAddress: "127.0.0.1:0"}),
		Entry("secure", Options{SecureServing: true, BindAddress: "127.0.0.1:0"}),
		Entry("unspecified host", Options{BindAddress: ":0"}),
	)
})

type fakeCertWatcher struct {
	startErr error
}

func (f *fakeCertWatcher) GetCertificate(*tls.ClientHelloInfo) (*tls.Certificate, error) {
	return &tls.Certificate{}, nil
}

func (f *fakeCertWatcher) Start(context.Context) error {
	return f.startErr
}
