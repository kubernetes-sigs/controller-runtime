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

package client

import (
	"testing"

	. "github.com/onsi/gomega"
	appsv1 "k8s.io/api/apps/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/types"
	appsv1applyconfigurations "k8s.io/client-go/applyconfigurations/apps/v1"
	clientgoscheme "k8s.io/client-go/kubernetes/scheme"
)

func TestWriteTargetFor(t *testing.T) {
	const (
		name      = "test-deployment"
		namespace = "default"
		rv        = "42"
	)
	deploymentGVK := appsv1.SchemeGroupVersion.WithKind("Deployment")

	deployment := func() *appsv1.Deployment {
		return &appsv1.Deployment{
			Name: name, Namespace: namespace, ResourceVersion: rv,
		}
	}

	partialObjectMetadataDeployment := func() *metav1.PartialObjectMetadata {
		return &metav1.PartialObjectMetadata{
			APIVersion: deploymentGVK.GroupVersion().String(), Kind: deploymentGVK.Kind,
			Name: name, Namespace: namespace, ResourceVersion: rv,
		}
	}

	deploymentApplyConfiguration := func() *appsv1applyconfigurations.DeploymentApplyConfiguration {
		return appsv1applyconfigurations.Deployment(name, namespace).WithResourceVersion(rv)
	}

	unstructuredDeployment := func() *unstructured.Unstructured {
		u := &unstructured.Unstructured{}
		u.SetGroupVersionKind(deploymentGVK)
		u.SetName(name)
		u.SetNamespace(namespace)
		u.SetResourceVersion(rv)
		return u
	}

	testCases := []struct {
		name       string
		obj        any
		expectRepr representationID
		expectErr  bool
	}{
		{
			name:       "typed object",
			obj:        deployment(),
			expectRepr: representationIDTyped,
		},
		{
			name:       "unstructured object",
			obj:        unstructuredDeployment(),
			expectRepr: representationIDUnstructured,
		},
		{
			name:       "partial object metadata",
			obj:        partialObjectMetadataDeployment(),
			expectRepr: representationIDPartialObjectMetadata,
		},
		{
			name:       "unstructured apply configuration",
			obj:        &unstructuredApplyConfiguration{Unstructured: unstructuredDeployment()},
			expectRepr: representationIDUnstructured,
		},
		{
			name:       "typed apply configuration",
			obj:        deploymentApplyConfiguration(),
			expectRepr: representationIDTyped,
		},
		{
			name:      "unsupported type",
			obj:       struct{}{},
			expectErr: true,
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			g := NewWithT(t)

			target, key, cacheObj, getMetadata, err := writeTargetFor(tc.obj, clientgoscheme.Scheme)
			if tc.expectErr {
				g.Expect(err).To(HaveOccurred())
				return
			}
			g.Expect(err).NotTo(HaveOccurred())
			g.Expect(target).To(Equal(gvkAndRepresentation{gvk: deploymentGVK, representation: tc.expectRepr}))
			g.Expect(key).To(Equal(types.NamespacedName{Namespace: namespace, Name: name}))
			g.Expect(cacheObj).NotTo(BeNil())

			actualMeta, err := getMetadata()
			g.Expect(err).NotTo(HaveOccurred())
			g.Expect(actualMeta.resourceVersion).To(Equal(rv))
		})
	}
}
