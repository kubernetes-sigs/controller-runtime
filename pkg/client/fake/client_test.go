/*
Copyright 2018 The Kubernetes Authors.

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

package fake

import (
	"context"
	"encoding/json"
	"fmt"
	"strconv"
	"sync"
	"time"

	"github.com/google/go-cmp/cmp"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	appsv1 "k8s.io/api/apps/v1"
	authenticationv1 "k8s.io/api/authentication/v1"
	autoscalingv1 "k8s.io/api/autoscaling/v1"
	coordinationv1 "k8s.io/api/coordination/v1"
	corev1 "k8s.io/api/core/v1"
	networkingv1 "k8s.io/api/networking/v1"
	policyv1 "k8s.io/api/policy/v1"
	policyv1beta1 "k8s.io/api/policy/v1beta1"
	apiextensionsv1 "k8s.io/apiextensions-api/pkg/apis/apiextensions/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/fields"
	"k8s.io/apimachinery/pkg/labels"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/runtime/serializer"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/apimachinery/pkg/util/rand"
	"k8s.io/apimachinery/pkg/util/sets"
	"k8s.io/apimachinery/pkg/watch"
	clientgoapplyconfigurations "k8s.io/client-go/applyconfigurations"
	appsv1applyconfigurations "k8s.io/client-go/applyconfigurations/apps/v1"
	autoscalingv1applyconfigurations "k8s.io/client-go/applyconfigurations/autoscaling/v1"
	corev1applyconfigurations "k8s.io/client-go/applyconfigurations/core/v1"
	networkingv1applyconfigurations "k8s.io/client-go/applyconfigurations/networking/v1"
	"k8s.io/client-go/kubernetes/fake"
	clientgoscheme "k8s.io/client-go/kubernetes/scheme"
	"k8s.io/client-go/testing"

	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"
	"sigs.k8s.io/randfill"
)

const (
	machineIDFromStatusUpdate = "machine-id-from-status-update"
	cidrFromStatusUpdate      = "cidr-from-status-update"
)

var _ = Describe("Fake client", func() {
	var dep *appsv1.Deployment
	var dep2 *appsv1.Deployment
	var cm *corev1.ConfigMap
	var cl client.WithWatch

	BeforeEach(func() {
		replicas := int32(1)
		dep = &appsv1.Deployment{
			Name:            "test-deployment",
			Namespace:       "ns1",
			ResourceVersion: trackerAddResourceVersion,
			Spec: appsv1.DeploymentSpec{
				Replicas: &replicas,
				Strategy: appsv1.DeploymentStrategy{
					Type: appsv1.RecreateDeploymentStrategyType,
				},
			},
		}
		dep2 = &appsv1.Deployment{
			Name:      "test-deployment-2",
			Namespace: "ns1",
			Labels: map[string]string{
				"test-label": "label-value",
			},
			ResourceVersion: trackerAddResourceVersion,
			Spec: appsv1.DeploymentSpec{
				Replicas: &replicas,
			},
		}
		cm = &corev1.ConfigMap{
			Name:            "test-cm",
			Namespace:       "ns2",
			ResourceVersion: trackerAddResourceVersion,
			Data: map[string]string{
				"test-key": "test-value",
			},
		}
	})

	AssertClientWithoutIndexBehavior := func() {
		It("should be able to Get", func(ctx SpecContext) {
			By("Getting a deployment")
			namespacedName := types.NamespacedName{
				Name:      "test-deployment",
				Namespace: "ns1",
			}
			obj := &appsv1.Deployment{}
			err := cl.Get(ctx, namespacedName, obj)
			Expect(err).ToNot(HaveOccurred())
			Expect(obj).To(Equal(dep))
		})

		It("should be able to Get using unstructured", func(ctx SpecContext) {
			By("Getting a deployment")
			namespacedName := types.NamespacedName{
				Name:      "test-deployment",
				Namespace: "ns1",
			}
			obj := &unstructured.Unstructured{}
			obj.SetAPIVersion("apps/v1")
			obj.SetKind("Deployment")
			err := cl.Get(ctx, namespacedName, obj)
			Expect(err).ToNot(HaveOccurred())
		})

		It("should be able to List", func(ctx SpecContext) {
			By("Listing all deployments in a namespace")
			list := &appsv1.DeploymentList{}
			err := cl.List(ctx, list, client.InNamespace("ns1"))
			Expect(err).ToNot(HaveOccurred())
			Expect(list.Items).To(HaveLen(2))
			Expect(list.Items).To(ConsistOf(*dep, *dep2))
		})

		It("should be able to List using unstructured list", func(ctx SpecContext) {
			By("Listing all deployments in a namespace")
			list := &unstructured.UnstructuredList{}
			list.SetAPIVersion("apps/v1")
			list.SetKind("DeploymentList")
			err := cl.List(ctx, list, client.InNamespace("ns1"))
			Expect(err).ToNot(HaveOccurred())
			Expect(list.GroupVersionKind().GroupVersion().String()).To(Equal("apps/v1"))
			Expect(list.GetKind()).To(Equal("DeploymentList"))
			Expect(list.Items).To(HaveLen(2))
		})

		It("should be able to List using unstructured list when setting a non-list kind", func(ctx SpecContext) {
			By("Listing all deployments in a namespace")
			list := &unstructured.UnstructuredList{}
			list.SetAPIVersion("apps/v1")
			list.SetKind("Deployment")
			err := cl.List(ctx, list, client.InNamespace("ns1"))
			Expect(err).ToNot(HaveOccurred())
			Expect(list.GroupVersionKind().GroupVersion().String()).To(Equal("apps/v1"))
			Expect(list.GetKind()).To(Equal("Deployment"))
			Expect(list.Items).To(HaveLen(2))
		})

		It("should be able to retrieve registered objects that got manipulated as unstructured", func(ctx SpecContext) {
			list := func() {
				By("Listing all endpoints in a namespace")
				list := &unstructured.UnstructuredList{}
				list.SetAPIVersion("v1")
				list.SetKind("EndpointsList")
				err := cl.List(ctx, list, client.InNamespace("ns1"))
				Expect(err).ToNot(HaveOccurred())
				Expect(list.GroupVersionKind().GroupVersion().String()).To(Equal("v1"))
				Expect(list.GetKind()).To(Equal("EndpointsList"))
				Expect(list.Items).To(HaveLen(1))
			}

			unstructuredEndpoint := func() *unstructured.Unstructured {
				item := &unstructured.Unstructured{}
				item.SetAPIVersion("v1")
				item.SetKind("Endpoints")
				item.SetName("test-endpoint")
				item.SetNamespace("ns1")
				return item
			}

			By("Adding the object during client initialization")
			cl = NewClientBuilder().WithRuntimeObjects(unstructuredEndpoint()).Build()
			list()
			Expect(cl.Delete(ctx, unstructuredEndpoint())).To(Succeed())

			By("Creating an object")
			item := unstructuredEndpoint()
			err := cl.Create(ctx, item)
			Expect(err).ToNot(HaveOccurred())
			list()

			By("Updating the object")
			item.SetAnnotations(map[string]string{"foo": "bar"})
			err = cl.Update(ctx, item)
			Expect(err).ToNot(HaveOccurred())
			list()

			By("Patching the object")
			old := item.DeepCopy()
			item.SetAnnotations(map[string]string{"bar": "baz"})
			err = cl.Patch(ctx, item, client.MergeFrom(old))
			Expect(err).ToNot(HaveOccurred())
			list()
		})

		It("should be able to Create an unregistered type using unstructured", func(ctx SpecContext) {
			item := &unstructured.Unstructured{}
			item.SetAPIVersion("custom/v1")
			item.SetKind("Image")
			item.SetName("my-item")
			err := cl.Create(ctx, item)
			Expect(err).ToNot(HaveOccurred())
		})

		It("should be able to Get an unregistered type using unstructured", func(ctx SpecContext) {
			By("Creating an object of an unregistered type")
			item := &unstructured.Unstructured{}
			item.SetAPIVersion("custom/v2")
			item.SetKind("Image")
			item.SetName("my-item")
			err := cl.Create(ctx, item)
			Expect(err).ToNot(HaveOccurred())

			By("Getting and the object")
			item = &unstructured.Unstructured{}
			item.SetAPIVersion("custom/v2")
			item.SetKind("Image")
			item.SetName("my-item")
			err = cl.Get(ctx, client.ObjectKeyFromObject(item), item)
			Expect(err).ToNot(HaveOccurred())
		})

		It("should be able to List an unregistered type using unstructured with ListKind", func(ctx SpecContext) {
			list := &unstructured.UnstructuredList{}
			list.SetAPIVersion("custom/v3")
			list.SetKind("ImageList")
			err := cl.List(ctx, list)
			Expect(list.GroupVersionKind().GroupVersion().String()).To(Equal("custom/v3"))
			Expect(list.GetKind()).To(Equal("ImageList"))
			Expect(err).ToNot(HaveOccurred())
		})

		It("should be able to List an unregistered type using unstructured with Kind", func(ctx SpecContext) {
			list := &unstructured.UnstructuredList{}
			list.SetAPIVersion("custom/v4")
			list.SetKind("Image")
			err := cl.List(ctx, list)
			Expect(err).ToNot(HaveOccurred())
			Expect(list.GroupVersionKind().GroupVersion().String()).To(Equal("custom/v4"))
			Expect(list.GetKind()).To(Equal("Image"))
		})

		It("should be able to Update an unregistered type using unstructured", func(ctx SpecContext) {
			By("Creating an object of an unregistered type")
			item := &unstructured.Unstructured{}
			item.SetAPIVersion("custom/v5")
			item.SetKind("Image")
			item.SetName("my-item")
			err := cl.Create(ctx, item)
			Expect(err).ToNot(HaveOccurred())

			By("Updating the object")
			err = unstructured.SetNestedField(item.Object, int64(2), "spec", "replicas")
			Expect(err).ToNot(HaveOccurred())
			err = cl.Update(ctx, item)
			Expect(err).ToNot(HaveOccurred())

			By("Getting the object")
			item = &unstructured.Unstructured{}
			item.SetAPIVersion("custom/v5")
			item.SetKind("Image")
			item.SetName("my-item")
			err = cl.Get(ctx, client.ObjectKeyFromObject(item), item)
			Expect(err).ToNot(HaveOccurred())

			By("Inspecting the object")
			value, found, err := unstructured.NestedInt64(item.Object, "spec", "replicas")
			Expect(err).ToNot(HaveOccurred())
			Expect(found).To(BeTrue())
			Expect(value).To(Equal(int64(2)))
		})

		It("should be able to Patch an unregistered type using unstructured", func(ctx SpecContext) {
			By("Creating an object of an unregistered type")
			item := &unstructured.Unstructured{}
			item.SetAPIVersion("custom/v6")
			item.SetKind("Image")
			item.SetName("my-item")
			err := cl.Create(ctx, item)
			Expect(err).ToNot(HaveOccurred())

			By("Updating the object")
			original := item.DeepCopy()
			err = unstructured.SetNestedField(item.Object, int64(2), "spec", "replicas")
			Expect(err).ToNot(HaveOccurred())
			err = cl.Patch(ctx, item, client.MergeFrom(original))
			Expect(err).ToNot(HaveOccurred())

			By("Getting the object")
			item = &unstructured.Unstructured{}
			item.SetAPIVersion("custom/v6")
			item.SetKind("Image")
			item.SetName("my-item")
			err = cl.Get(ctx, client.ObjectKeyFromObject(item), item)
			Expect(err).ToNot(HaveOccurred())

			By("Inspecting the object")
			value, found, err := unstructured.NestedInt64(item.Object, "spec", "replicas")
			Expect(err).ToNot(HaveOccurred())
			Expect(found).To(BeTrue())
			Expect(value).To(Equal(int64(2)))
		})

		It("should be able to Delete an unregistered type using unstructured", func(ctx SpecContext) {
			By("Creating an object of an unregistered type")
			item := &unstructured.Unstructured{}
			item.SetAPIVersion("custom/v7")
			item.SetKind("Image")
			item.SetName("my-item")
			err := cl.Create(ctx, item)
			Expect(err).ToNot(HaveOccurred())

			By("Deleting the object")
			err = cl.Delete(ctx, item)
			Expect(err).ToNot(HaveOccurred())

			By("Getting the object")
			item = &unstructured.Unstructured{}
			item.SetAPIVersion("custom/v7")
			item.SetKind("Image")
			item.SetName("my-item")
			err = cl.Get(ctx, client.ObjectKeyFromObject(item), item)
			Expect(apierrors.IsNotFound(err)).To(BeTrue())
		})

		It("should be able to retrieve objects by PartialObjectMetadata", func(ctx SpecContext) {
			By("Creating a Resource")
			secret := &corev1.Secret{
				Name:      "foo",
				Namespace: "bar",
			}
			err := cl.Create(ctx, secret)
			Expect(err).ToNot(HaveOccurred())

			By("Fetching the resource using a PartialObjectMeta")
			partialObjMeta := &metav1.PartialObjectMetadata{
				Name:      "foo",
				Namespace: "bar",
			}
			partialObjMeta.SetGroupVersionKind(corev1.SchemeGroupVersion.WithKind("Secret"))

			err = cl.Get(ctx, client.ObjectKeyFromObject(partialObjMeta), partialObjMeta)
			Expect(err).ToNot(HaveOccurred())

			Expect(partialObjMeta.Kind).To(Equal("Secret"))
			Expect(partialObjMeta.APIVersion).To(Equal("v1"))
		})

		It("should be able to Get an unregistered type using PartialObjectMetadata", func(ctx SpecContext) {
			By("Creating an object of an unregistered type")
			item := &metav1.PartialObjectMetadata{
				Name:       "my-item",
				APIVersion: "custom/v9", Kind: "Image",
			}
			err := cl.Create(ctx, item)
			Expect(err).ToNot(HaveOccurred())

			By("Getting and the object")
			item = &metav1.PartialObjectMetadata{
				Name:       "my-item",
				APIVersion: "custom/v9", Kind: "Image",
			}
			err = cl.Get(ctx, client.ObjectKeyFromObject(item), item)
			Expect(err).ToNot(HaveOccurred())
		})

		It("should be able to List an unregistered type using PartialObjectMetadata with ListKind", func(ctx SpecContext) {
			list := &metav1.PartialObjectMetadataList{
				APIVersion: "custom/v10", Kind: "ImageList",
			}
			err := cl.List(ctx, list)
			Expect(list.GroupVersionKind().GroupVersion().String()).To(Equal("custom/v10"))
			Expect(list.Kind).To(Equal("ImageList"))
			Expect(err).ToNot(HaveOccurred())
		})

		It("should be able to List an unregistered type using PartialObjectMetadata with Kind", func(ctx SpecContext) {
			list := &metav1.PartialObjectMetadataList{
				APIVersion: "custom/v11", Kind: "Image",
			}
			err := cl.List(ctx, list)
			Expect(err).ToNot(HaveOccurred())
			Expect(list.GroupVersionKind().GroupVersion().String()).To(Equal("custom/v11"))
			Expect(list.Kind).To(Equal("Image"))
		})

		It("should be able to Patch an unregistered type using PartialObjectMetadata", func(ctx SpecContext) {
			By("Creating an object of an unregistered type")
			item := &metav1.PartialObjectMetadata{
				Name:       "my-item",
				APIVersion: "custom/v13", Kind: "Image",
			}
			err := cl.Create(ctx, item)
			Expect(err).ToNot(HaveOccurred())

			By("Updating the object")
			original := item.DeepCopy()
			item.Annotations = map[string]string{"foo": "bar"}
			err = cl.Patch(ctx, item, client.MergeFrom(original))
			Expect(err).ToNot(HaveOccurred())

			By("Getting the object")
			item = &metav1.PartialObjectMetadata{
				Name:       "my-item",
				APIVersion: "custom/v13", Kind: "Image",
			}
			err = cl.Get(ctx, client.ObjectKeyFromObject(item), item)
			Expect(err).ToNot(HaveOccurred())

			By("Inspecting the object")
			Expect(item.Annotations).To(Equal(map[string]string{"foo": "bar"}))
		})

		It("should be able to Delete an unregistered type using PartialObjectMetadata", func(ctx SpecContext) {
			By("Creating an object of an unregistered type")
			item := &metav1.PartialObjectMetadata{
				Name:       "my-item",
				APIVersion: "custom/v14", Kind: "Image",
			}
			err := cl.Create(ctx, item)
			Expect(err).ToNot(HaveOccurred())

			By("Deleting the object")
			err = cl.Delete(ctx, item)
			Expect(err).ToNot(HaveOccurred())

			By("Getting the object")
			item = &metav1.PartialObjectMetadata{
				Name:       "my-item",
				APIVersion: "custom/v14", Kind: "Image",
			}
			err = cl.Get(ctx, client.ObjectKeyFromObject(item), item)
			Expect(apierrors.IsNotFound(err)).To(BeTrue())
		})

		It("should be able to Get an unregistered type that was initialized using PartialObjectMetadata", func(ctx SpecContext) {
			By("Initializing the client with an object of an unregistered type")
			item := &metav1.PartialObjectMetadata{
				Name:       "my-item",
				APIVersion: "custom/v15", Kind: "Image",
			}
			cl := NewClientBuilder().WithScheme(runtime.NewScheme()).WithObjects(item).Build()

			By("Getting the object")
			item = &metav1.PartialObjectMetadata{
				Name:       "my-item",
				APIVersion: "custom/v15", Kind: "Image",
			}
			err := cl.Get(ctx, client.ObjectKeyFromObject(item), item)
			Expect(err).ToNot(HaveOccurred())
		})

		It("should support filtering by labels and their values", func(ctx SpecContext) {
			By("Listing deployments with a particular label and value")
			list := &appsv1.DeploymentList{}
			err := cl.List(ctx, list, client.InNamespace("ns1"),
				client.MatchingLabels(map[string]string{
					"test-label": "label-value",
				}))
			Expect(err).ToNot(HaveOccurred())
			Expect(list.Items).To(HaveLen(1))
			Expect(list.Items).To(ConsistOf(*dep2))
		})

		It("should support filtering by label existence", func(ctx SpecContext) {
			By("Listing deployments with a particular label")
			list := &appsv1.DeploymentList{}
			err := cl.List(ctx, list, client.InNamespace("ns1"),
				client.HasLabels{"test-label"})
			Expect(err).ToNot(HaveOccurred())
			Expect(list.Items).To(HaveLen(1))
			Expect(list.Items).To(ConsistOf(*dep2))
		})

		It("should be able to Create", func(ctx SpecContext) {
			By("Creating a new configmap")
			newcm := &corev1.ConfigMap{
				Name:      "new-test-cm",
				Namespace: "ns2",
			}
			err := cl.Create(ctx, newcm)
			Expect(err).ToNot(HaveOccurred())

			By("Getting the new configmap")
			namespacedName := types.NamespacedName{
				Name:      "new-test-cm",
				Namespace: "ns2",
			}
			obj := &corev1.ConfigMap{}
			err = cl.Get(ctx, namespacedName, obj)
			Expect(err).ToNot(HaveOccurred())
			Expect(obj).To(Equal(newcm))
			Expect(obj.ObjectMeta.ResourceVersion).To(Equal("1"))
		})

		It("should error on create with set resourceVersion", func(ctx SpecContext) {
			By("Creating a new configmap")
			newcm := &corev1.ConfigMap{
				Name:            "new-test-cm",
				Namespace:       "ns2",
				ResourceVersion: "1",
			}
			err := cl.Create(ctx, newcm)
			Expect(apierrors.IsBadRequest(err)).To(BeTrue())
		})

		It("should not change the submitted object if Create failed", func(ctx SpecContext) {
			By("Trying to create an existing configmap")
			submitted := cm.DeepCopy()
			submitted.ResourceVersion = ""
			submittedReference := submitted.DeepCopy()
			err := cl.Create(ctx, submitted)
			Expect(err).To(HaveOccurred())
			Expect(apierrors.IsAlreadyExists(err)).To(BeTrue())
			Expect(submitted).To(BeComparableTo(submittedReference))
		})

		It("should error on Create with empty Name", func(ctx SpecContext) {
			By("Creating a new configmap")
			newcm := &corev1.ConfigMap{
				Namespace: "ns2",
			}
			err := cl.Create(ctx, newcm)
			Expect(err.Error()).To(Equal("ConfigMap \"\" is invalid: metadata.name: Required value: name is required"))
		})

		It("should error on Update with empty Name", func(ctx SpecContext) {
			By("Creating a new configmap")
			newcm := &corev1.ConfigMap{
				Namespace: "ns2",
			}
			err := cl.Update(ctx, newcm)
			Expect(err.Error()).To(Equal("ConfigMap \"\" is invalid: metadata.name: Required value: name is required"))
		})

		It("should be able to Create with GenerateName", func(ctx SpecContext) {
			By("Creating a new configmap")
			newcm := &corev1.ConfigMap{
				GenerateName: "new-test-cm",
				Namespace:    "ns2",
				Labels: map[string]string{
					"test-label": "label-value",
				},
			}
			err := cl.Create(ctx, newcm)
			Expect(err).ToNot(HaveOccurred())

			By("Listing configmaps with a particular label")
			list := &corev1.ConfigMapList{}
			err = cl.List(ctx, list, client.InNamespace("ns2"),
				client.MatchingLabels(map[string]string{
					"test-label": "label-value",
				}))
			Expect(err).ToNot(HaveOccurred())
			Expect(list.Items).To(HaveLen(1))
			Expect(list.Items[0].Name).NotTo(BeEmpty())
		})

		It("should retry GenerateName on name collision and succeed", func(ctx SpecContext) {
			// Create many objects with the same short GenerateName prefix so that
			// birthday-paradox collisions are highly likely. The retry loop
			// (max 7 attempts per object) must absorb every collision.
			const n = 500
			names := sets.New[string]()
			for i := range n {
				cm := &corev1.ConfigMap{
					GenerateName: "this-generate-name-prefix-is-longer-than-max-generated-name-length-and-will-be-truncated-",
					Namespace:    "ns2",
				}
				Expect(cl.Create(ctx, cm)).To(Succeed(), "create #%d failed", i)
				Expect(cm.Name).NotTo(BeEmpty())
				Expect(cm.Name).To(HaveLen(maxNameLength))
				Expect(names.Has(cm.Name)).To(BeFalse(), "duplicate name %q", cm.Name)
				names.Insert(cm.Name)
			}
		})

		It("should not retry AlreadyExists when Name is set explicitly", func(ctx SpecContext) {
			cm := &corev1.ConfigMap{
				Name:      "explicit-name",
				Namespace: "ns2",
			}
			Expect(cl.Create(ctx, cm)).To(Succeed())

			// Second create with the same explicit name must fail immediately.
			cm2 := &corev1.ConfigMap{
				Name:      "explicit-name",
				Namespace: "ns2",
			}
			err := cl.Create(ctx, cm2)
			Expect(apierrors.IsAlreadyExists(err)).To(BeTrue())
		})

		It("should be able to Update", func(ctx SpecContext) {
			By("Updating a new configmap")
			newcm := &corev1.ConfigMap{
				Name:            "test-cm",
				Namespace:       "ns2",
				ResourceVersion: "",
				Data: map[string]string{
					"test-key": "new-value",
				},
			}
			err := cl.Update(ctx, newcm)
			Expect(err).ToNot(HaveOccurred())

			By("Getting the new configmap")
			namespacedName := types.NamespacedName{
				Name:      "test-cm",
				Namespace: "ns2",
			}
			obj := &corev1.ConfigMap{}
			err = cl.Get(ctx, namespacedName, obj)
			Expect(err).ToNot(HaveOccurred())
			Expect(obj).To(Equal(newcm))
			Expect(obj.ObjectMeta.ResourceVersion).To(Equal("1000"))
		})

		It("should allow updates with non-set ResourceVersion for a resource that allows unconditional updates", func(ctx SpecContext) {
			By("Updating a new configmap")
			newcm := &corev1.ConfigMap{
				Name:      "test-cm",
				Namespace: "ns2",
				Data: map[string]string{
					"test-key": "new-value",
				},
			}
			err := cl.Update(ctx, newcm)
			Expect(err).ToNot(HaveOccurred())

			By("Getting the configmap")
			namespacedName := types.NamespacedName{
				Name:      "test-cm",
				Namespace: "ns2",
			}
			obj := &corev1.ConfigMap{}
			err = cl.Get(ctx, namespacedName, obj)
			Expect(err).ToNot(HaveOccurred())
			Expect(obj).To(Equal(newcm))
			Expect(obj.ObjectMeta.ResourceVersion).To(Equal("1000"))
		})

		It("should allow patch when the patch sets RV to 'null'", func(ctx SpecContext) {
			cl := NewClientBuilder().Build()
			original := &corev1.ConfigMap{
				Name:      "obj",
				Namespace: "ns2"}

			err := cl.Create(ctx, original)
			Expect(err).ToNot(HaveOccurred())

			newObj := &corev1.ConfigMap{
				Name:      original.Name,
				Namespace: original.Namespace,
				Annotations: map[string]string{
					"foo": "bar",
				}}

			Expect(cl.Patch(ctx, newObj, client.MergeFrom(original))).To(Succeed())

			patched := &corev1.ConfigMap{}
			Expect(cl.Get(ctx, client.ObjectKeyFromObject(original), patched)).To(Succeed())
			Expect(patched.Annotations).To(Equal(map[string]string{"foo": "bar"}))
		})

		It("should reject updates with non-set ResourceVersion for a resource that doesn't allow unconditional updates", func(ctx SpecContext) {
			By("Creating a new binding")
			binding := &corev1.Binding{
				Name:      "test-binding",
				Namespace: "ns2",
				Target: corev1.ObjectReference{
					Kind:       "ConfigMap",
					APIVersion: "v1",
					Namespace:  cm.Namespace,
					Name:       cm.Name,
				},
			}
			Expect(cl.Create(ctx, binding)).To(Succeed())

			By("Updating the binding with a new resource lacking resource version")
			newBinding := &corev1.Binding{
				Name:      binding.Name,
				Namespace: binding.Namespace,
				Target: corev1.ObjectReference{
					Namespace: binding.Namespace,
					Name:      "blue",
				},
			}
			Expect(cl.Update(ctx, newBinding)).NotTo(Succeed())
		})

		It("should allow create on update for a resource that allows create on update", func(ctx SpecContext) {
			By("Creating a new lease with update")
			lease := &coordinationv1.Lease{
				Name:      "test-lease",
				Namespace: "ns2",
				Spec:      coordinationv1.LeaseSpec{},
			}
			Expect(cl.Create(ctx, lease)).To(Succeed())

			By("Getting the lease")
			namespacedName := types.NamespacedName{
				Name:      lease.Name,
				Namespace: lease.Namespace,
			}
			obj := &coordinationv1.Lease{}
			Expect(cl.Get(ctx, namespacedName, obj)).To(Succeed())
			Expect(obj).To(Equal(lease))
			Expect(obj.ObjectMeta.ResourceVersion).To(Equal("1"))
		})

		It("should reject create on update for a resource that does not allow create on update", func(ctx SpecContext) {
			By("Attemping to create a new configmap with update")
			newcm := &corev1.ConfigMap{
				Name:      "different-test-cm",
				Namespace: "ns2",
				Data: map[string]string{
					"test-key": "new-value",
				},
			}
			Expect(cl.Update(ctx, newcm)).NotTo(Succeed())
		})

		It("should reject updates with non-matching ResourceVersion", func(ctx SpecContext) {
			By("Updating a new configmap")
			newcm := &corev1.ConfigMap{
				Name:            "test-cm",
				Namespace:       "ns2",
				ResourceVersion: "1",
				Data: map[string]string{
					"test-key": "new-value",
				},
			}
			err := cl.Update(ctx, newcm)
			Expect(apierrors.IsConflict(err)).To(BeTrue())

			By("Getting the configmap")
			namespacedName := types.NamespacedName{
				Name:      "test-cm",
				Namespace: "ns2",
			}
			obj := &corev1.ConfigMap{}
			err = cl.Get(ctx, namespacedName, obj)
			Expect(err).ToNot(HaveOccurred())
			Expect(obj).To(Equal(cm))
			Expect(obj.ObjectMeta.ResourceVersion).To(Equal(trackerAddResourceVersion))
		})

		It("should reject apply with non-matching ResourceVersion", func(ctx SpecContext) {
			cl := NewClientBuilder().WithRuntimeObjects(cm).Build()
			applyCM := corev1applyconfigurations.ConfigMap(cm.Name, cm.Namespace).WithResourceVersion("0")
			err := cl.Apply(ctx, applyCM, client.FieldOwner("test"))
			Expect(apierrors.IsConflict(err)).To(BeTrue())

			obj := &corev1.ConfigMap{}
			err = cl.Get(ctx, client.ObjectKeyFromObject(cm), obj)
			Expect(err).ToNot(HaveOccurred())
			Expect(obj).To(Equal(cm))
			Expect(obj.ObjectMeta.ResourceVersion).To(Equal(trackerAddResourceVersion))
		})

		It("should reject Delete with a mismatched ResourceVersion", func(ctx SpecContext) {
			bogusRV := "bogus"
			By("Deleting with a mismatched ResourceVersion Precondition")
			err := cl.Delete(ctx, dep, client.Preconditions{ResourceVersion: &bogusRV})
			Expect(apierrors.IsConflict(err)).To(BeTrue())

			list := &appsv1.DeploymentList{}
			err = cl.List(ctx, list, client.InNamespace("ns1"))
			Expect(err).ToNot(HaveOccurred())
			Expect(list.Items).To(HaveLen(2))
			Expect(list.Items).To(ConsistOf(*dep, *dep2))
		})

		It("should successfully Delete with a matching ResourceVersion", func(ctx SpecContext) {
			goodRV := trackerAddResourceVersion
			By("Deleting with a matching ResourceVersion Precondition")
			err := cl.Delete(ctx, dep, client.Preconditions{ResourceVersion: &goodRV})
			Expect(err).ToNot(HaveOccurred())

			list := &appsv1.DeploymentList{}
			err = cl.List(ctx, list, client.InNamespace("ns1"))
			Expect(err).ToNot(HaveOccurred())
			Expect(list.Items).To(HaveLen(1))
			Expect(list.Items).To(ConsistOf(*dep2))
		})

		It("should be able to Delete with no ResourceVersion Precondition", func(ctx SpecContext) {
			By("Deleting a deployment")
			err := cl.Delete(ctx, dep)
			Expect(err).ToNot(HaveOccurred())

			By("Listing all deployments in the namespace")
			list := &appsv1.DeploymentList{}
			err = cl.List(ctx, list, client.InNamespace("ns1"))
			Expect(err).ToNot(HaveOccurred())
			Expect(list.Items).To(HaveLen(1))
			Expect(list.Items).To(ConsistOf(*dep2))
		})

		It("should be able to Delete with no opts even if object's ResourceVersion doesn't match server", func(ctx SpecContext) {
			By("Deleting a deployment")
			depCopy := dep.DeepCopy()
			depCopy.ResourceVersion = "bogus"
			err := cl.Delete(ctx, depCopy)
			Expect(err).ToNot(HaveOccurred())

			By("Listing all deployments in the namespace")
			list := &appsv1.DeploymentList{}
			err = cl.List(ctx, list, client.InNamespace("ns1"))
			Expect(err).ToNot(HaveOccurred())
			Expect(list.Items).To(HaveLen(1))
			Expect(list.Items).To(ConsistOf(*dep2))
		})

		It("should handle finalizers in Apply ", func(ctx SpecContext) {
			cl := client.WithFieldOwner(cl, "test")

			By("Creating the object with a finalizer")
			cm := corev1applyconfigurations.ConfigMap("test-cm", "delete-with-finalizers").
				WithFinalizers("finalizers.sigs.k8s.io/test")
			Expect(cl.Apply(ctx, cm)).To(Succeed())

			By("Deleting the object")
			obj := &corev1.ConfigMap{
				Name:      *cm.Name,
				Namespace: *cm.Namespace}
			Expect(cl.Delete(ctx, obj)).NotTo(HaveOccurred())

			By("Getting the object")
			Expect(cl.Get(ctx, client.ObjectKeyFromObject(obj), obj)).NotTo(HaveOccurred())
			Expect(obj.DeletionTimestamp).NotTo(BeNil())

			By("Removing the finalizer through SSA")
			cm.ResourceVersion = nil
			cm.Finalizers = nil
			Expect(cl.Apply(ctx, cm)).NotTo(HaveOccurred())

			By("Getting the object")
			err := cl.Get(ctx, client.ObjectKeyFromObject(obj), &corev1.ConfigMap{})
			Expect(apierrors.IsNotFound(err)).To(BeTrue())
		})

		It("should handle finalizers on Update", func(ctx SpecContext) {
			namespacedName := types.NamespacedName{
				Name:      "test-cm",
				Namespace: "delete-with-finalizers",
			}
			By("Updating a new object")
			newObj := &corev1.ConfigMap{
				Name:       namespacedName.Name,
				Namespace:  namespacedName.Namespace,
				Finalizers: []string{"finalizers.sigs.k8s.io/test"},
				Data: map[string]string{
					"test-key": "new-value",
				},
			}
			err := cl.Create(ctx, newObj)
			Expect(err).ToNot(HaveOccurred())

			By("Deleting the object")
			err = cl.Delete(ctx, newObj)
			Expect(err).ToNot(HaveOccurred())

			By("Getting the object")
			obj := &corev1.ConfigMap{}
			err = cl.Get(ctx, namespacedName, obj)
			Expect(err).ToNot(HaveOccurred())
			Expect(obj.DeletionTimestamp).NotTo(BeNil())

			By("Removing the finalizer")
			obj.Finalizers = []string{}
			err = cl.Update(ctx, obj)
			Expect(err).ToNot(HaveOccurred())

			By("Getting the object")
			obj = &corev1.ConfigMap{}
			err = cl.Get(ctx, namespacedName, obj)
			Expect(apierrors.IsNotFound(err)).To(BeTrue())
		})

		It("should reject changes to deletionTimestamp on Update", func(ctx SpecContext) {
			namespacedName := types.NamespacedName{
				Name:      "test-cm",
				Namespace: "reject-with-deletiontimestamp",
			}
			By("Updating a new object")
			newObj := &corev1.ConfigMap{
				Name:      namespacedName.Name,
				Namespace: namespacedName.Namespace,
				Data: map[string]string{
					"test-key": "new-value",
				},
			}
			err := cl.Create(ctx, newObj)
			Expect(err).ToNot(HaveOccurred())

			By("Getting the object")
			obj := &corev1.ConfigMap{}
			err = cl.Get(ctx, namespacedName, obj)
			Expect(err).ToNot(HaveOccurred())
			Expect(obj.DeletionTimestamp).To(BeNil())

			By("Adding deletionTimestamp")
			now := metav1.Now()
			obj.DeletionTimestamp = &now
			err = cl.Update(ctx, obj)
			Expect(err).To(HaveOccurred())

			By("Deleting the object")
			err = cl.Delete(ctx, newObj)
			Expect(err).ToNot(HaveOccurred())

			By("Changing the deletionTimestamp to new value")
			obj = &corev1.ConfigMap{}
			t := metav1.NewTime(time.Now().Add(time.Second))
			obj.DeletionTimestamp = &t
			err = cl.Update(ctx, obj)
			Expect(err).To(HaveOccurred())

			By("Removing deletionTimestamp")
			obj.DeletionTimestamp = nil
			err = cl.Update(ctx, obj)
			Expect(err).To(HaveOccurred())

		})

		It("should be able to Delete a Collection", func(ctx SpecContext) {
			By("Deleting a deploymentList")
			err := cl.DeleteAllOf(ctx, &appsv1.Deployment{}, client.InNamespace("ns1"))
			Expect(err).ToNot(HaveOccurred())

			By("Listing all deployments in the namespace")
			list := &appsv1.DeploymentList{}
			err = cl.List(ctx, list, client.InNamespace("ns1"))
			Expect(err).ToNot(HaveOccurred())
			Expect(list.Items).To(BeEmpty())
		})

		It("should handle finalizers deleting a collection", func(ctx SpecContext) {
			for i := range 5 {
				namespacedName := types.NamespacedName{
					Name:      fmt.Sprintf("test-cm-%d", i),
					Namespace: "delete-collection-with-finalizers",
				}
				By("Creating a new object")
				newObj := &corev1.ConfigMap{
					Name:       namespacedName.Name,
					Namespace:  namespacedName.Namespace,
					Finalizers: []string{"finalizers.sigs.k8s.io/test"},
					Data: map[string]string{
						"test-key": "new-value",
					},
				}
				err := cl.Create(ctx, newObj)
				Expect(err).ToNot(HaveOccurred())
			}

			By("Deleting the object")
			err := cl.DeleteAllOf(ctx, &corev1.ConfigMap{}, client.InNamespace("delete-collection-with-finalizers"))
			Expect(err).ToNot(HaveOccurred())

			configmaps := corev1.ConfigMapList{}
			err = cl.List(ctx, &configmaps, client.InNamespace("delete-collection-with-finalizers"))
			Expect(err).ToNot(HaveOccurred())

			Expect(configmaps.Items).To(HaveLen(5))
			for _, cm := range configmaps.Items {
				Expect(cm.DeletionTimestamp).NotTo(BeNil())
			}
		})

		It("should be able to watch", func(ctx SpecContext) {
			By("Creating a watch")
			objWatch, err := cl.Watch(ctx, &corev1.ServiceList{})
			Expect(err).NotTo(HaveOccurred())

			defer objWatch.Stop()

			go func() {
				defer GinkgoRecover()
				// It is likely starting a new goroutine is slower than progressing
				// in the outer routine, sleep to make sure this is always true
				time.Sleep(100 * time.Millisecond)

				err := cl.Create(ctx, &corev1.Service{Namespace: "default", Name: "for-watch"})
				Expect(err).ToNot(HaveOccurred())
			}()

			event, ok := <-objWatch.ResultChan()
			Expect(ok).To(BeTrue())
			Expect(event.Type).To(Equal(watch.Added))

			service, ok := event.Object.(*corev1.Service)
			Expect(ok).To(BeTrue())
			Expect(service.Name).To(Equal("for-watch"))
		})

		Context("with the DryRun option", func() {
			It("should not create a new object", func(ctx SpecContext) {
				By("Creating a new configmap with DryRun")
				newcm := &corev1.ConfigMap{
					Name:      "new-test-cm",
					Namespace: "ns2",
				}
				err := cl.Create(ctx, newcm, client.DryRunAll)
				Expect(err).ToNot(HaveOccurred())

				By("Getting the new configmap")
				namespacedName := types.NamespacedName{
					Name:      "new-test-cm",
					Namespace: "ns2",
				}
				obj := &corev1.ConfigMap{}
				err = cl.Get(ctx, namespacedName, obj)
				Expect(err).To(HaveOccurred())
				Expect(apierrors.IsNotFound(err)).To(BeTrue())
				Expect(obj).NotTo(Equal(newcm))
			})

			It("should not Update the object", func(ctx SpecContext) {
				By("Updating a new configmap with DryRun")
				newcm := &corev1.ConfigMap{
					Name:            "test-cm",
					Namespace:       "ns2",
					ResourceVersion: "1",
					Data: map[string]string{
						"test-key": "new-value",
					},
				}
				err := cl.Update(ctx, newcm, client.DryRunAll)
				Expect(err).ToNot(HaveOccurred())

				By("Getting the new configmap")
				namespacedName := types.NamespacedName{
					Name:      "test-cm",
					Namespace: "ns2",
				}
				obj := &corev1.ConfigMap{}
				err = cl.Get(ctx, namespacedName, obj)
				Expect(err).ToNot(HaveOccurred())
				Expect(obj).To(Equal(cm))
				Expect(obj.ObjectMeta.ResourceVersion).To(Equal(trackerAddResourceVersion))
			})

			It("Should not Delete the object", func(ctx SpecContext) {
				By("Deleting a configmap with DryRun with Delete()")
				err := cl.Delete(ctx, cm, client.DryRunAll)
				Expect(err).ToNot(HaveOccurred())

				By("Deleting a configmap with DryRun with DeleteAllOf()")
				err = cl.DeleteAllOf(ctx, cm, client.DryRunAll)
				Expect(err).ToNot(HaveOccurred())

				By("Getting the configmap")
				namespacedName := types.NamespacedName{
					Name:      "test-cm",
					Namespace: "ns2",
				}
				obj := &corev1.ConfigMap{}
				err = cl.Get(ctx, namespacedName, obj)
				Expect(err).ToNot(HaveOccurred())
				Expect(obj).To(Equal(cm))
				Expect(obj.ObjectMeta.ResourceVersion).To(Equal(trackerAddResourceVersion))
			})
		})

		It("should be able to Patch", func(ctx SpecContext) {
			By("Patching a deployment")
			mergePatch, err := json.Marshal(map[string]any{
				"metadata": map[string]any{
					"annotations": map[string]any{
						"foo": "bar",
					},
				},
			})
			Expect(err).NotTo(HaveOccurred())
			err = cl.Patch(ctx, dep, client.RawPatch(types.StrategicMergePatchType, mergePatch))
			Expect(err).NotTo(HaveOccurred())

			By("Getting the patched deployment")
			namespacedName := types.NamespacedName{
				Name:      "test-deployment",
				Namespace: "ns1",
			}
			obj := &appsv1.Deployment{}
			err = cl.Get(ctx, namespacedName, obj)
			Expect(err).NotTo(HaveOccurred())
			Expect(obj.Annotations["foo"]).To(Equal("bar"))
			Expect(obj.ObjectMeta.ResourceVersion).To(Equal("1000"))
		})

		It("should ignore deletionTimestamp without finalizer on Create", func(ctx SpecContext) {
			namespacedName := types.NamespacedName{
				Name:      "test-cm",
				Namespace: "ignore-deletiontimestamp",
			}
			By("Creating a new object")
			now := metav1.Now()
			newObj := &corev1.ConfigMap{
				Name:              namespacedName.Name,
				Namespace:         namespacedName.Namespace,
				Finalizers:        []string{"finalizers.sigs.k8s.io/test"},
				DeletionTimestamp: &now,
				Data: map[string]string{
					"test-key": "new-value",
				},
			}

			err := cl.Create(ctx, newObj)
			Expect(err).ToNot(HaveOccurred())

			By("Getting the object")
			obj := &corev1.ConfigMap{}
			err = cl.Get(ctx, namespacedName, obj)
			Expect(err).ToNot(HaveOccurred())
			Expect(obj.DeletionTimestamp).To(BeNil())

		})

		It("should reject deletionTimestamp without finalizers on Build", func(ctx SpecContext) {
			namespacedName := types.NamespacedName{
				Name:      "test-cm",
				Namespace: "reject-deletiontimestamp-no-finalizers",
			}
			By("Build with a new object without finalizer")
			now := metav1.Now()
			obj := &corev1.ConfigMap{
				Name:              namespacedName.Name,
				Namespace:         namespacedName.Namespace,
				DeletionTimestamp: &now,
				Data: map[string]string{
					"test-key": "new-value",
				},
			}

			Expect(func() { NewClientBuilder().WithObjects(obj).Build() }).To(Panic())

			By("Build with a new object with finalizer")
			newObj := &corev1.ConfigMap{
				Name:              namespacedName.Name,
				Namespace:         namespacedName.Namespace,
				Finalizers:        []string{"finalizers.sigs.k8s.io/test"},
				DeletionTimestamp: &now,
				Data: map[string]string{
					"test-key": "new-value",
				},
			}

			cl := NewClientBuilder().WithObjects(newObj).Build()

			By("Getting the object")
			obj = &corev1.ConfigMap{}
			err := cl.Get(ctx, namespacedName, obj)
			Expect(err).ToNot(HaveOccurred())

		})

		It("should reject changes to deletionTimestamp on Patch", func(ctx SpecContext) {
			namespacedName := types.NamespacedName{
				Name:      "test-cm",
				Namespace: "reject-deletiontimestamp",
			}
			By("Creating a new object")
			now := metav1.Now()
			newObj := &corev1.ConfigMap{
				Name:       namespacedName.Name,
				Namespace:  namespacedName.Namespace,
				Finalizers: []string{"finalizers.sigs.k8s.io/test"},
				Data: map[string]string{
					"test-key": "new-value",
				},
			}
			err := cl.Create(ctx, newObj)
			Expect(err).ToNot(HaveOccurred())

			By("Add a deletionTimestamp")
			obj := &corev1.ConfigMap{
				Name:              namespacedName.Name,
				Namespace:         namespacedName.Namespace,
				Finalizers:        []string{},
				DeletionTimestamp: &now,
			}
			err = cl.Patch(ctx, obj, client.MergeFrom(newObj))
			Expect(err).To(HaveOccurred())

			By("Deleting the object")
			err = cl.Delete(ctx, newObj)
			Expect(err).ToNot(HaveOccurred())

			By("Getting the object")
			obj = &corev1.ConfigMap{}
			err = cl.Get(ctx, namespacedName, obj)
			Expect(err).ToNot(HaveOccurred())
			Expect(obj.DeletionTimestamp).NotTo(BeNil())

			By("Changing the deletionTimestamp to new value")
			newObj = &corev1.ConfigMap{}
			t := metav1.NewTime(time.Now().Add(time.Second))
			newObj.DeletionTimestamp = &t
			err = cl.Patch(ctx, newObj, client.MergeFrom(obj))
			Expect(err).To(HaveOccurred())

			By("Removing deletionTimestamp")
			newObj = &corev1.ConfigMap{
				Name:              namespacedName.Name,
				Namespace:         namespacedName.Namespace,
				DeletionTimestamp: nil,
			}
			err = cl.Patch(ctx, newObj, client.MergeFrom(obj))
			Expect(err).To(HaveOccurred())

		})

		It("should handle finalizers on Patch", func(ctx SpecContext) {
			namespacedName := types.NamespacedName{
				Name:      "test-cm",
				Namespace: "delete-with-finalizers",
			}
			By("Creating a new object")
			newObj := &corev1.ConfigMap{
				Name:       namespacedName.Name,
				Namespace:  namespacedName.Namespace,
				Finalizers: []string{"finalizers.sigs.k8s.io/test"},
				Data: map[string]string{
					"test-key": "new-value",
				},
			}
			err := cl.Create(ctx, newObj)
			Expect(err).ToNot(HaveOccurred())

			By("Deleting the object")
			err = cl.Delete(ctx, newObj)
			Expect(err).ToNot(HaveOccurred())

			By("Removing the finalizer")
			obj := &corev1.ConfigMap{
				Name:       namespacedName.Name,
				Namespace:  namespacedName.Namespace,
				Finalizers: []string{},
			}
			err = cl.Patch(ctx, obj, client.MergeFrom(newObj))
			Expect(err).ToNot(HaveOccurred())

			By("Getting the object")
			obj = &corev1.ConfigMap{}
			err = cl.Get(ctx, namespacedName, obj)
			Expect(apierrors.IsNotFound(err)).To(BeTrue())
		})

		It("should remove finalizers of the object on Patch", func(ctx SpecContext) {
			namespacedName := types.NamespacedName{
				Name:      "test-cm",
				Namespace: "patch-finalizers-in-obj",
			}
			By("Creating a new object")
			obj := &corev1.ConfigMap{
				Name:       namespacedName.Name,
				Namespace:  namespacedName.Namespace,
				Finalizers: []string{"finalizers.sigs.k8s.io/test"},
				Data: map[string]string{
					"test-key": "new-value",
				},
			}
			err := cl.Create(ctx, obj)
			Expect(err).ToNot(HaveOccurred())

			By("Removing the finalizer")
			mergePatch, err := json.Marshal(map[string]any{
				"metadata": map[string]any{
					"$deleteFromPrimitiveList/finalizers": []string{
						"finalizers.sigs.k8s.io/test",
					},
				},
			})
			Expect(err).ToNot(HaveOccurred())
			err = cl.Patch(ctx, obj, client.RawPatch(types.StrategicMergePatchType, mergePatch))
			Expect(err).ToNot(HaveOccurred())

			By("Check the finalizer has been removed in the object")
			Expect(obj.Finalizers).To(BeEmpty())

			By("Check the finalizer has been removed in client")
			newObj := &corev1.ConfigMap{}
			err = cl.Get(ctx, namespacedName, newObj)
			Expect(err).ToNot(HaveOccurred())
			Expect(newObj.Finalizers).To(BeEmpty())
		})

	}

	Context("with default scheme.Scheme", func() {
		BeforeEach(func() {
			cl = NewClientBuilder().
				WithObjects(dep, dep2, cm).
				Build()
		})
		AssertClientWithoutIndexBehavior()
	})

	Context("with given scheme", func() {
		BeforeEach(func() {
			scheme := runtime.NewScheme()
			Expect(corev1.AddToScheme(scheme)).To(Succeed())
			Expect(appsv1.AddToScheme(scheme)).To(Succeed())
			Expect(coordinationv1.AddToScheme(scheme)).To(Succeed())
			cl = NewClientBuilder().
				WithScheme(scheme).
				WithObjects(cm).
				WithLists(&appsv1.DeploymentList{Items: []appsv1.Deployment{*dep, *dep2}}).
				Build()
		})
		AssertClientWithoutIndexBehavior()
	})

	Context("with Indexes", func() {
		depReplicasIndexer := func(obj client.Object) []string {
			dep, ok := obj.(*appsv1.Deployment)
			if !ok {
				panic(fmt.Errorf("indexer function for type %T's spec.replicas field received"+
					" object of type %T, this should never happen", appsv1.Deployment{}, obj))
			}
			indexVal := ""
			if dep.Spec.Replicas != nil {
				indexVal = strconv.Itoa(int(*dep.Spec.Replicas))
			}
			return []string{indexVal}
		}

		depStrategyTypeIndexer := func(obj client.Object) []string {
			dep, ok := obj.(*appsv1.Deployment)
			if !ok {
				panic(fmt.Errorf("indexer function for type %T's spec.strategy.type field received"+
					" object of type %T, this should never happen", appsv1.Deployment{}, obj))
			}
			return []string{string(dep.Spec.Strategy.Type)}
		}

		var cb *ClientBuilder
		BeforeEach(func() {
			cb = NewClientBuilder().
				WithObjects(dep, dep2, cm).
				WithIndex(&appsv1.Deployment{}, "spec.replicas", depReplicasIndexer)
		})

		Context("client has just one Index", func() {
			BeforeEach(func() { cl = cb.Build() })

			Context("behavior that doesn't use an Index", func() {
				AssertClientWithoutIndexBehavior()
			})

			Context("filtered List using field selector", func() {
				It("errors when there's no Index for the GroupVersionResource", func(ctx SpecContext) {
					listOpts := &client.ListOptions{
						FieldSelector: fields.OneTermEqualSelector("key", "val"),
					}
					list := &corev1.ConfigMapList{}
					err := cl.List(ctx, list, listOpts)
					Expect(err).To(HaveOccurred())
					Expect(list.Items).To(BeEmpty())
				})

				It("errors when there's no Index for the GroupVersionResource with UnstructuredList", func(ctx SpecContext) {
					listOpts := &client.ListOptions{
						FieldSelector: fields.OneTermEqualSelector("key", "val"),
					}
					list := &unstructured.UnstructuredList{}
					list.SetAPIVersion("v1")
					list.SetKind("ConfigMapList")
					err := cl.List(ctx, list, listOpts)
					Expect(err).To(HaveOccurred())
					Expect(list.GroupVersionKind().GroupVersion().String()).To(Equal("v1"))
					Expect(list.GetKind()).To(Equal("ConfigMapList"))
					Expect(list.Items).To(BeEmpty())
				})

				It("errors when there's no Index matching the field name", func(ctx SpecContext) {
					listOpts := &client.ListOptions{
						FieldSelector: fields.OneTermEqualSelector("spec.paused", "false"),
					}
					list := &appsv1.DeploymentList{}
					err := cl.List(ctx, list, listOpts)
					Expect(err).To(HaveOccurred())
					Expect(list.Items).To(BeEmpty())
				})

				It("errors when field selector uses two requirements", func(ctx SpecContext) {
					listOpts := &client.ListOptions{
						FieldSelector: fields.AndSelectors(
							fields.OneTermEqualSelector("spec.replicas", "1"),
							fields.OneTermEqualSelector("spec.strategy.type", string(appsv1.RecreateDeploymentStrategyType)),
						)}
					list := &appsv1.DeploymentList{}
					err := cl.List(ctx, list, listOpts)
					Expect(err).To(HaveOccurred())
					Expect(list.Items).To(BeEmpty())
				})

				It("returns two deployments that match the only field selector requirement", func(ctx SpecContext) {
					listOpts := &client.ListOptions{
						FieldSelector: fields.OneTermEqualSelector("spec.replicas", "1"),
					}
					list := &appsv1.DeploymentList{}
					Expect(cl.List(ctx, list, listOpts)).To(Succeed())
					Expect(list.Items).To(ConsistOf(*dep, *dep2))
				})

				It("returns no object because no object matches the only field selector requirement", func(ctx SpecContext) {
					listOpts := &client.ListOptions{
						FieldSelector: fields.OneTermEqualSelector("spec.replicas", "2"),
					}
					list := &appsv1.DeploymentList{}
					Expect(cl.List(ctx, list, listOpts)).To(Succeed())
					Expect(list.Items).To(BeEmpty())
				})

				It("returns deployment that matches both the field and label selectors", func(ctx SpecContext) {
					listOpts := &client.ListOptions{
						FieldSelector: fields.OneTermEqualSelector("spec.replicas", "1"),
						LabelSelector: labels.SelectorFromSet(dep2.Labels),
					}
					list := &appsv1.DeploymentList{}
					Expect(cl.List(ctx, list, listOpts)).To(Succeed())
					Expect(list.Items).To(ConsistOf(*dep2))
				})

				It("returns no object even if field selector matches because label selector doesn't", func(ctx SpecContext) {
					listOpts := &client.ListOptions{
						FieldSelector: fields.OneTermEqualSelector("spec.replicas", "1"),
						LabelSelector: labels.Nothing(),
					}
					list := &appsv1.DeploymentList{}
					Expect(cl.List(ctx, list, listOpts)).To(Succeed())
					Expect(list.Items).To(BeEmpty())
				})

				It("returns no object even if label selector matches because field selector doesn't", func(ctx SpecContext) {
					listOpts := &client.ListOptions{
						FieldSelector: fields.OneTermEqualSelector("spec.replicas", "2"),
						LabelSelector: labels.Everything(),
					}
					list := &appsv1.DeploymentList{}
					Expect(cl.List(ctx, list, listOpts)).To(Succeed())
					Expect(list.Items).To(BeEmpty())
				})

				It("supports adding an index at runtime", func(ctx SpecContext) {
					listOpts := &client.ListOptions{
						FieldSelector: fields.OneTermEqualSelector("metadata.name", "test-deployment-2"),
					}
					list := &appsv1.DeploymentList{}
					err := cl.List(ctx, list, listOpts)
					Expect(err).To(HaveOccurred())
					Expect(err.Error()).To(ContainSubstring("no index with name metadata.name has been registered"))

					err = AddIndex(cl, &appsv1.Deployment{}, "metadata.name", func(obj client.Object) []string {
						return []string{obj.GetName()}
					})
					Expect(err).To(Succeed())

					Expect(cl.List(ctx, list, listOpts)).To(Succeed())
					Expect(list.Items).To(ConsistOf(*dep2))
				})

				It("Is not a datarace to add and use indexes in parallel", func(ctx SpecContext) {
					wg := sync.WaitGroup{}
					wg.Add(2)

					listOpts := &client.ListOptions{
						FieldSelector: fields.OneTermEqualSelector("spec.replicas", "2"),
					}
					go func() {
						defer wg.Done()
						defer GinkgoRecover()
						Expect(cl.List(ctx, &appsv1.DeploymentList{}, listOpts)).To(Succeed())
					}()
					go func() {
						defer wg.Done()
						defer GinkgoRecover()
						err := AddIndex(cl, &appsv1.Deployment{}, "metadata.name", func(obj client.Object) []string {
							return []string{obj.GetName()}
						})
						Expect(err).To(Succeed())
					}()
					wg.Wait()
				})
			})
		})

		Context("client has two Indexes", func() {
			BeforeEach(func() {
				cl = cb.WithIndex(&appsv1.Deployment{}, "spec.strategy.type", depStrategyTypeIndexer).Build()
			})

			Context("behavior that doesn't use an Index", func() {
				AssertClientWithoutIndexBehavior()
			})

			Context("filtered List using field selector", func() {
				It("uses the second index to retrieve the indexed objects when there are matches", func(ctx SpecContext) {
					listOpts := &client.ListOptions{
						FieldSelector: fields.OneTermEqualSelector("spec.strategy.type", string(appsv1.RecreateDeploymentStrategyType)),
					}
					list := &appsv1.DeploymentList{}
					Expect(cl.List(ctx, list, listOpts)).To(Succeed())
					Expect(list.Items).To(ConsistOf(*dep))
				})

				It("uses the second index to retrieve the indexed objects when there are no matches", func(ctx SpecContext) {
					listOpts := &client.ListOptions{
						FieldSelector: fields.OneTermEqualSelector("spec.strategy.type", string(appsv1.RollingUpdateDeploymentStrategyType)),
					}
					list := &appsv1.DeploymentList{}
					Expect(cl.List(ctx, list, listOpts)).To(Succeed())
					Expect(list.Items).To(BeEmpty())
				})

				It("no error when field selector uses two requirements", func(ctx SpecContext) {
					listOpts := &client.ListOptions{
						FieldSelector: fields.AndSelectors(
							fields.OneTermEqualSelector("spec.replicas", "1"),
							fields.OneTermEqualSelector("spec.strategy.type", string(appsv1.RecreateDeploymentStrategyType)),
						)}
					list := &appsv1.DeploymentList{}
					Expect(cl.List(ctx, list, listOpts)).To(Succeed())
					Expect(list.Items).To(ConsistOf(*dep))
				})
			})
		})
	})

	It("should set the ResourceVersion to 999 when adding an object to the tracker", func(ctx SpecContext) {
		cl := NewClientBuilder().WithObjects(&corev1.Secret{Name: "cm"}).Build()

		retrieved := &corev1.Secret{}
		Expect(cl.Get(ctx, types.NamespacedName{Name: "cm"}, retrieved)).To(Succeed())

		reference := &corev1.Secret{
			Name:            "cm",
			ResourceVersion: "999",
		}
		Expect(retrieved).To(Equal(reference))
	})

	It("should use a per-object ResourceVersion counter by default", func(ctx SpecContext) {
		cl := NewClientBuilder().
			WithObjects(&appsv1.Deployment{Name: "test-deployment", Namespace: "ns1"}).
			Build()

		By("Getting the deployment that was added to the tracker")
		obj := &appsv1.Deployment{}
		Expect(cl.Get(ctx, types.NamespacedName{Name: "test-deployment", Namespace: "ns1"}, obj)).To(Succeed())
		Expect(obj.ResourceVersion).To(Equal(trackerAddResourceVersion))

		By("Creating a configMap")
		newCM := &corev1.ConfigMap{Name: "test-cm", Namespace: "ns2"}
		Expect(cl.Create(ctx, newCM)).To(Succeed())
		Expect(newCM.ResourceVersion).To(Equal("1"))

		By("Updating the deployment")
		obj.Labels = map[string]string{"test-label": "label-value"}
		Expect(cl.Update(ctx, obj)).To(Succeed())
		Expect(obj.ResourceVersion).To(Equal("1000"))
	})

	It("should use a single global ResourceVersion counter when WithGlobalResourceVersionCounter is used", func(ctx SpecContext) {
		cl := NewClientBuilder().
			WithGlobalResourceVersionCounter().
			WithObjects(&appsv1.Deployment{Name: "test-deployment", Namespace: "ns1"}).
			Build()

		By("Getting the deployment that was added to the tracker")
		obj := &appsv1.Deployment{}
		Expect(cl.Get(ctx, types.NamespacedName{Name: "test-deployment", Namespace: "ns1"}, obj)).To(Succeed())
		Expect(obj.ResourceVersion).To(Equal("1"))

		By("Creating a configMap")
		newCM := &corev1.ConfigMap{Name: "test-cm", Namespace: "ns2"}
		Expect(cl.Create(ctx, newCM)).To(Succeed())
		Expect(newCM.ResourceVersion).To(Equal("2"))

		By("Updating the deployment")
		obj.Labels = map[string]string{"test-label": "label-value"}
		Expect(cl.Update(ctx, obj)).To(Succeed())
		Expect(obj.ResourceVersion).To(Equal("3"))
	})

	It("should be able to build with given tracker and get resource", func(ctx SpecContext) {
		clientSet := fake.NewClientset(dep)
		cl := NewClientBuilder().WithRuntimeObjects(dep2).WithObjectTracker(clientSet.Tracker()).Build()

		By("Getting a deployment")
		namespacedName := types.NamespacedName{
			Name:      "test-deployment",
			Namespace: "ns1",
		}
		obj := &appsv1.Deployment{}
		err := cl.Get(ctx, namespacedName, obj)
		Expect(err).ToNot(HaveOccurred())
		Expect(obj).To(BeComparableTo(dep))

		By("Getting a deployment from clientSet")
		csDep2, err := clientSet.AppsV1().Deployments("ns1").Get(ctx, "test-deployment-2", metav1.GetOptions{})
		Expect(err).ToNot(HaveOccurred())
		Expect(csDep2).To(Equal(dep2))

		By("Getting a new deployment")
		namespacedName3 := types.NamespacedName{
			Name:      "test-deployment-3",
			Namespace: "ns1",
		}

		dep3 := &appsv1.Deployment{
			Name:      "test-deployment-3",
			Namespace: "ns1",
			Labels: map[string]string{
				"test-label": "label-value",
			},
			ResourceVersion: trackerAddResourceVersion,
		}

		_, err = clientSet.AppsV1().Deployments("ns1").Create(ctx, dep3, metav1.CreateOptions{})
		Expect(err).ToNot(HaveOccurred())

		obj = &appsv1.Deployment{}
		err = cl.Get(ctx, namespacedName3, obj)
		Expect(err).ToNot(HaveOccurred())
		Expect(obj).To(BeComparableTo(dep3))
	})

	It("should not change the status of typed objects that have a status subresource on update", func(ctx SpecContext) {
		obj := &corev1.Pod{
			Name: "pod",
		}
		cl := NewClientBuilder().WithStatusSubresource(obj).WithObjects(obj).Build()

		obj.Status.Phase = "Running"
		Expect(cl.Update(ctx, obj)).To(Succeed())

		Expect(cl.Get(ctx, client.ObjectKeyFromObject(obj), obj)).To(Succeed())

		Expect(obj.Status).To(BeEquivalentTo(corev1.PodStatus{}))
	})

	It("should return a conflict error when an incorrect RV is used on status update", func(ctx SpecContext) {
		obj := &corev1.Node{
			Name:            "node",
			ResourceVersion: trackerAddResourceVersion,
		}
		cl := NewClientBuilder().WithStatusSubresource(obj).WithObjects(obj).Build()

		obj.Status.Phase = corev1.NodeRunning
		obj.ResourceVersion = "invalid"
		err := cl.Status().Update(ctx, obj)
		Expect(apierrors.IsConflict(err)).To(BeTrue())
	})

	It("should not change non-status field of typed objects that have a status subresource on status update", func(ctx SpecContext) {
		obj := &corev1.Node{
			Name: "node",
			Spec: corev1.NodeSpec{
				PodCIDR: "old-cidr",
			},
			Status: corev1.NodeStatus{
				NodeInfo: corev1.NodeSystemInfo{
					MachineID: "machine-id",
				},
			},
		}
		cl := NewClientBuilder().WithStatusSubresource(obj).WithObjects(obj).Build()
		objOriginal := obj.DeepCopy()

		obj.Spec.PodCIDR = cidrFromStatusUpdate
		obj.Annotations = map[string]string{
			"some-annotation-key": "some-annotation-value",
		}
		obj.Labels = map[string]string{
			"some-label-key": "some-label-value",
		}

		obj.Status.NodeInfo.MachineID = machineIDFromStatusUpdate
		Expect(cl.Status().Update(ctx, obj)).NotTo(HaveOccurred())

		actual := &corev1.Node{Name: obj.Name}
		Expect(cl.Get(ctx, client.ObjectKeyFromObject(actual), actual)).NotTo(HaveOccurred())

		objOriginal.APIVersion = actual.APIVersion
		objOriginal.Kind = actual.Kind
		objOriginal.ResourceVersion = actual.ResourceVersion
		objOriginal.Status.NodeInfo.MachineID = machineIDFromStatusUpdate
		Expect(cmp.Diff(objOriginal, actual)).To(BeEmpty())
	})

	It("should be able to update an object after updating an object's status", func(ctx SpecContext) {
		obj := &corev1.Node{
			Name: "node",
			Spec: corev1.NodeSpec{
				PodCIDR: "old-cidr",
			},
			Status: corev1.NodeStatus{
				NodeInfo: corev1.NodeSystemInfo{
					MachineID: "machine-id",
				},
			},
		}
		cl := NewClientBuilder().WithStatusSubresource(obj).WithObjects(obj).Build()
		expectedObj := obj.DeepCopy()

		obj.Status.NodeInfo.MachineID = machineIDFromStatusUpdate
		Expect(cl.Status().Update(ctx, obj)).NotTo(HaveOccurred())

		obj.Annotations = map[string]string{
			"some-annotation-key": "some",
		}
		expectedObj.Annotations = map[string]string{
			"some-annotation-key": "some",
		}
		Expect(cl.Update(ctx, obj)).NotTo(HaveOccurred())

		actual := &corev1.Node{Name: obj.Name}
		Expect(cl.Get(ctx, client.ObjectKeyFromObject(actual), actual)).NotTo(HaveOccurred())

		expectedObj.APIVersion = actual.APIVersion
		expectedObj.Kind = actual.Kind
		expectedObj.ResourceVersion = actual.ResourceVersion
		expectedObj.Status.NodeInfo.MachineID = machineIDFromStatusUpdate
		Expect(cmp.Diff(expectedObj, actual)).To(BeEmpty())
	})

	It("should be able to update an object's status after updating an object", func(ctx SpecContext) {
		obj := &corev1.Node{
			Name: "node",
			Spec: corev1.NodeSpec{
				PodCIDR: "old-cidr",
			},
			Status: corev1.NodeStatus{
				NodeInfo: corev1.NodeSystemInfo{
					MachineID: "machine-id",
				},
			},
		}
		cl := NewClientBuilder().WithStatusSubresource(obj).WithObjects(obj).Build()
		expectedObj := obj.DeepCopy()

		obj.Annotations = map[string]string{
			"some-annotation-key": "some",
		}
		expectedObj.Annotations = map[string]string{
			"some-annotation-key": "some",
		}
		Expect(cl.Update(ctx, obj)).NotTo(HaveOccurred())

		obj.Spec.PodCIDR = cidrFromStatusUpdate
		obj.Status.NodeInfo.MachineID = machineIDFromStatusUpdate
		Expect(cl.Status().Update(ctx, obj)).NotTo(HaveOccurred())

		actual := &corev1.Node{Name: obj.Name}
		Expect(cl.Get(ctx, client.ObjectKeyFromObject(actual), actual)).NotTo(HaveOccurred())

		expectedObj.APIVersion = actual.APIVersion
		expectedObj.Kind = actual.Kind
		expectedObj.ResourceVersion = actual.ResourceVersion
		expectedObj.Status.NodeInfo.MachineID = machineIDFromStatusUpdate
		Expect(cmp.Diff(expectedObj, actual)).To(BeEmpty())
	})

	It("Should only override status fields of typed objects that have a status subresource on status update", func(ctx SpecContext) {
		obj := &corev1.Node{
			Name: "node",
			Spec: corev1.NodeSpec{
				PodCIDR: "old-cidr",
			},
			Status: corev1.NodeStatus{
				NodeInfo: corev1.NodeSystemInfo{
					MachineID: "machine-id",
				},
			},
		}
		cl := NewClientBuilder().WithStatusSubresource(obj).WithObjects(obj).Build()
		objOriginal := obj.DeepCopy()

		obj.Status.Phase = corev1.NodeRunning
		Expect(cl.Status().Update(ctx, obj)).NotTo(HaveOccurred())

		actual := &corev1.Node{Name: obj.Name}
		Expect(cl.Get(ctx, client.ObjectKeyFromObject(actual), actual)).NotTo(HaveOccurred())

		objOriginal.APIVersion = actual.APIVersion
		objOriginal.Kind = actual.Kind
		objOriginal.ResourceVersion = actual.ResourceVersion
		Expect(cmp.Diff(objOriginal, actual)).ToNot(BeEmpty())
		Expect(objOriginal.Status.NodeInfo.MachineID).To(Equal(actual.Status.NodeInfo.MachineID))
		Expect(objOriginal.Status.Phase).ToNot(Equal(actual.Status.Phase))
	})

	It("should be able to change typed objects that have a scale subresource on patch", func(ctx SpecContext) {
		obj := &appsv1.Deployment{
			Name: "deploy",
		}
		cl := NewClientBuilder().WithObjects(obj).Build()
		objOriginal := obj.DeepCopy()

		patch := []byte(fmt.Sprintf(`{"spec":{"replicas":%d}}`, 2))
		Expect(cl.SubResource("scale").Patch(ctx, obj, client.RawPatch(types.MergePatchType, patch))).NotTo(HaveOccurred())

		actual := &appsv1.Deployment{Name: obj.Name}
		Expect(cl.Get(ctx, client.ObjectKeyFromObject(actual), actual)).To(Succeed())

		objOriginal.APIVersion = actual.APIVersion
		objOriginal.Kind = actual.Kind
		objOriginal.ResourceVersion = actual.ResourceVersion
		objOriginal.Spec.Replicas = new(int32(2))
		Expect(cmp.Diff(objOriginal, actual)).To(BeEmpty())
	})

	It("should not change the status of typed objects that have a status subresource on patch", func(ctx SpecContext) {
		obj := &corev1.Pod{
			Name: "node",
		}
		Expect(cl.Create(ctx, obj)).To(Succeed())
		original := obj.DeepCopy()

		obj.Status.Phase = "Running"
		Expect(cl.Patch(ctx, obj, client.MergeFrom(original))).To(Succeed())

		Expect(cl.Get(ctx, client.ObjectKeyFromObject(obj), obj)).To(Succeed())

		Expect(obj.Status).To(BeEquivalentTo(corev1.PodStatus{}))
	})

	It("should not change non-status field of typed objects that have a status subresource on status patch", func(ctx SpecContext) {
		obj := &corev1.Node{
			Name: "node",
			Spec: corev1.NodeSpec{
				PodCIDR: "old-cidr",
			},
		}
		cl := NewClientBuilder().WithStatusSubresource(obj).WithObjects(obj).Build()
		objOriginal := obj.DeepCopy()

		obj.Spec.PodCIDR = cidrFromStatusUpdate
		obj.Status.NodeInfo.MachineID = "machine-id"
		Expect(cl.Status().Patch(ctx, obj, client.MergeFrom(objOriginal))).NotTo(HaveOccurred())

		actual := &corev1.Node{Name: obj.Name}
		Expect(cl.Get(ctx, client.ObjectKeyFromObject(actual), actual)).NotTo(HaveOccurred())

		objOriginal.APIVersion = actual.APIVersion
		objOriginal.Kind = actual.Kind
		objOriginal.ResourceVersion = actual.ResourceVersion
		objOriginal.Status.NodeInfo.MachineID = "machine-id"
		Expect(cmp.Diff(objOriginal, actual)).To(BeEmpty())
	})

	It("should not change the status of objects with status subresource when creating through apply ", func(ctx SpecContext) {
		obj := corev1applyconfigurations.
			Pod("node", "").
			WithStatus(
				corev1applyconfigurations.PodStatus().WithPhase("Running"),
			)

		cl := NewClientBuilder().WithStatusSubresource(&corev1.Pod{}).Build()
		Expect(cl.Apply(ctx, obj, client.FieldOwner("test"))).To(Succeed())

		p := &corev1.Pod{Name: *obj.Name}
		Expect(cl.Get(ctx, client.ObjectKeyFromObject(p), p)).To(Succeed())

		Expect(p.Status).To(BeComparableTo(corev1.PodStatus{}))
	})

	It("should not change the status of objects with status subresource when updating through apply ", func(ctx SpecContext) {

		cl := NewClientBuilder().WithStatusSubresource(&corev1.Pod{}).Build()
		pod := &corev1.Pod{Name: "pod"}
		Expect(cl.Create(ctx, pod)).NotTo(HaveOccurred())

		obj := corev1applyconfigurations.
			Pod(pod.Name, "").
			WithStatus(
				corev1applyconfigurations.PodStatus().WithPhase("Running"),
			)
		Expect(cl.Apply(ctx, obj, client.FieldOwner("test"))).To(Succeed())

		Expect(cl.Get(ctx, client.ObjectKeyFromObject(pod), pod)).To(Succeed())

		Expect(pod.Status).To(BeComparableTo(corev1.PodStatus{}))
	})

	It("should only change status on status apply", func(ctx SpecContext) {
		initial := &corev1.Node{
			Name: "node",
			Spec: corev1.NodeSpec{
				PodCIDR: "old-cidr",
			},
		}
		cl := NewClientBuilder().WithStatusSubresource(&corev1.Node{}).WithObjects(initial).Build()

		ac := corev1applyconfigurations.Node(initial.Name).
			WithSpec(corev1applyconfigurations.NodeSpec().WithPodCIDR(initial.Spec.PodCIDR + "-updated")).
			WithStatus(corev1applyconfigurations.NodeStatus().WithPhase(corev1.NodeRunning))

		Expect(cl.Status().Apply(ctx, ac, client.FieldOwner("test-owner"))).To(Succeed())

		actual := &corev1.Node{Name: initial.Name}
		Expect(cl.Get(ctx, client.ObjectKeyFromObject(actual), actual)).To(Succeed())

		initial.ResourceVersion = actual.ResourceVersion
		initial.Status = actual.Status
		Expect(initial).To(BeComparableTo(actual))
	})

	// https://github.com/kubernetes-sigs/controller-runtime/issues/3732
	It("should apply objects whose kind has no status subresource in the API", func(ctx SpecContext) {
		cl := NewClientBuilder().Build()

		networkPolicy := networkingv1applyconfigurations.NetworkPolicy("deny-all", "default").
			WithSpec(networkingv1applyconfigurations.NetworkPolicySpec())
		Expect(cl.Apply(ctx, networkPolicy, client.FieldOwner("test"))).To(Succeed())

		actual := &networkingv1.NetworkPolicy{}
		Expect(cl.Get(ctx, client.ObjectKey{Namespace: "default", Name: "deny-all"}, actual)).To(Succeed())
		Expect(actual.Spec).To(BeComparableTo(networkingv1.NetworkPolicySpec{}))
	})

	// https://github.com/kubernetes-sigs/controller-runtime/issues/3423
	It("should be able to status apply existing objects that have managedFields set", func(ctx SpecContext) {
		cl := NewClientBuilder().WithStatusSubresource(&corev1.Node{}).Build()
		node := corev1applyconfigurations.Node("a-node").
			WithSpec(corev1applyconfigurations.NodeSpec().WithPodCIDR("some-value"))
		Expect(cl.Apply(ctx, node, client.FieldOwner("test-owner"))).To(Succeed())

		node = node.
			WithStatus(corev1applyconfigurations.NodeStatus().WithPhase(corev1.NodeRunning))

		Expect(cl.Status().Apply(ctx, node, client.FieldOwner("test-owner"))).To(Succeed())
	})

	It("should allow SSA apply on status without object has changed issues", func(ctx SpecContext) {
		testScheme := runtime.NewScheme()
		addChaosPodToScheme(testScheme)

		customResource := &ChaosPod{
			APIVersion: "chaosapps.metamagical.io/v1",
			Kind:       "ChaosPod",
			Name:       "test-chaospod",
			Namespace:  "default",
			Spec: ChaosPodSpec{
				Image: "test-image",
			},
		}
		cl := NewClientBuilder().WithScheme(testScheme).WithStatusSubresource(customResource).WithObjects(customResource).Build()

		// Create an unstructured apply configuration with status but no resourceVersion
		resourceForApply := &unstructured.Unstructured{}
		resourceForApply.SetName("test-chaospod")
		resourceForApply.SetNamespace("default")
		resourceForApply.SetAPIVersion("chaosapps.metamagical.io/v1")
		resourceForApply.SetKind("ChaosPod")
		resourceForApply.SetResourceVersion("")
		Expect(unstructured.SetNestedField(resourceForApply.Object, map[string]any{"phase": "Ready"}, "status")).To(Succeed())

		resourceAC := client.ApplyConfigurationFromUnstructured(resourceForApply)

		err := cl.Status().Apply(ctx, resourceAC, client.FieldOwner("test-owner"), client.ForceOwnership)
		Expect(err).NotTo(HaveOccurred(), "SSA apply on status should succeed when resourceVersion is not set")

		// Verify the status was applied
		finalResource := &ChaosPod{
			APIVersion: "chaosapps.metamagical.io/v1",
			Kind:       "ChaosPod",
			Name:       "test-chaospod",
			Namespace:  "default",
		}
		Expect(cl.Get(ctx, client.ObjectKeyFromObject(finalResource), finalResource)).To(Succeed())
		Expect(finalResource.Status.Phase).To(Equal("Ready"))
	})

	It("should block SSA apply on status when passing the wrong non empty resource version", func(ctx SpecContext) {
		testScheme := runtime.NewScheme()
		addChaosPodToScheme(testScheme)

		customResource := &ChaosPod{
			APIVersion: "chaosapps.metamagical.io/v1",
			Kind:       "ChaosPod",
			Name:       "test-chaospod",
			Namespace:  "default",
			Spec: ChaosPodSpec{
				Image: "test-image",
			},
		}
		cl := NewClientBuilder().WithScheme(testScheme).WithStatusSubresource(customResource).WithObjects(customResource).Build()

		// Create an unstructured apply configuration with status but wrong non empty resourceVersion
		resourceForApply := &unstructured.Unstructured{}
		resourceForApply.SetName("test-chaospod")
		resourceForApply.SetNamespace("default")
		resourceForApply.SetAPIVersion("chaosapps.metamagical.io/v1")
		resourceForApply.SetKind("ChaosPod")
		resourceForApply.SetResourceVersion("bad-resource-version") // forces the error
		Expect(unstructured.SetNestedField(resourceForApply.Object, map[string]any{"phase": "Ready"}, "status")).To(Succeed())

		resourceAC := client.ApplyConfigurationFromUnstructured(resourceForApply)

		// This is expected to fail with the wrong rv value passed in in the applied config
		err := cl.Status().Apply(ctx, resourceAC, client.FieldOwner("test-owner"), client.ForceOwnership)
		Expect(err).To(HaveOccurred(), "SSA apply on status should not succeed when resourceVersion is wrongly set")
		Expect(apierrors.IsConflict(err)).To(BeTrue())
	})

	It("should not be able to manually update the fieldManager through a status update", func(ctx SpecContext) {
		node := &corev1.Node{
			Name: "node",
			Spec: corev1.NodeSpec{
				PodCIDR: "old-cidr",
			},
		}
		cl := NewClientBuilder().WithStatusSubresource(&corev1.Node{}).WithObjects(node).WithReturnManagedFields().Build()
		node.Spec.PodCIDR = "new-cidr"
		Expect(cl.Update(ctx, node, client.FieldOwner("spec-owner"))).To(Succeed())

		node.ManagedFields = []metav1.ManagedFieldsEntry{{}}
		node.Status.Phase = corev1.NodeRunning

		Expect(cl.Status().Update(ctx, node, client.FieldOwner("status-owner"))).To(Succeed())
		Expect(node.ManagedFields).To(HaveLen(2))
		Expect(node.ManagedFields[0].Manager).To(Equal("spec-owner"))
		Expect(node.ManagedFields[1].Manager).To(Equal("status-owner"))
	})

	It("should Unmarshal the schemaless object with int64 to preserve ints", func(ctx SpecContext) {
		gv := schema.GroupVersion{Group: "test", Version: "v1"}
		scheme := runtime.NewScheme()
		scheme.AddKnownTypes(gv, &WithSchemalessSpec{})
		metav1.AddToGroupVersion(scheme, gv)

		spec := Schemaless{
			"key": int64(1),
		}

		obj := &WithSchemalessSpec{
			Name: "a-foo",
			Spec: spec,
		}
		cl := NewClientBuilder().WithScheme(scheme).WithStatusSubresource(obj).WithObjects(obj).Build()

		Expect(cl.Update(ctx, obj)).To(Succeed())
		Expect(obj.Spec).To(BeEquivalentTo(spec))
		Expect(cl.Get(ctx, client.ObjectKeyFromObject(obj), obj)).To(Succeed())
		Expect(obj.Spec).To(BeEquivalentTo(spec))
	})

	It("should Unmarshal the schemaless object with float64 to preserve ints", func(ctx SpecContext) {
		gv := schema.GroupVersion{Group: "test", Version: "v1"}
		scheme := runtime.NewScheme()
		scheme.AddKnownTypes(gv, &WithSchemalessSpec{})
		metav1.AddToGroupVersion(scheme, gv)

		spec := Schemaless{
			"key": 1.1,
		}

		obj := &WithSchemalessSpec{
			Name: "a-foo",
			Spec: spec,
		}
		cl := NewClientBuilder().WithScheme(scheme).WithStatusSubresource(obj).WithObjects(obj).Build()

		Expect(cl.Update(ctx, obj)).To(Succeed())
		Expect(obj.Spec).To(BeEquivalentTo(spec))
		Expect(cl.Get(ctx, client.ObjectKeyFromObject(obj), obj)).To(Succeed())
		Expect(obj.Spec).To(BeEquivalentTo(spec))
	})

	It("works with types that have an embedded struct pointer", func(ctx SpecContext) {
		gv := schema.GroupVersion{Group: "test", Version: "v1"}
		scheme := runtime.NewScheme()
		scheme.AddKnownTypes(gv, &EmbeddedPointerStructCRD{})
		metav1.AddToGroupVersion(scheme, gv)

		c := NewClientBuilder().WithScheme(scheme).Build()

		object := &EmbeddedPointerStructCRD{Name: "eps"}
		Expect(c.Create(ctx, object)).NotTo(HaveOccurred())
	})

	It("should not change the status of unstructured objects that are configured to have a status subresource on update", func(ctx SpecContext) {
		obj := &unstructured.Unstructured{}
		obj.SetAPIVersion("foo/v1")
		obj.SetKind("Foo")
		obj.SetName("a-foo")

		err := unstructured.SetNestedField(obj.Object, map[string]any{"state": "old"}, "status")
		Expect(err).NotTo(HaveOccurred())

		cl := NewClientBuilder().WithStatusSubresource(obj).WithObjects(obj).Build()

		err = unstructured.SetNestedField(obj.Object, map[string]any{"state": "new"}, "status")
		Expect(err).ToNot(HaveOccurred())

		Expect(cl.Update(ctx, obj)).To(Succeed())

		Expect(cl.Get(ctx, client.ObjectKeyFromObject(obj), obj)).To(Succeed())

		Expect(obj.Object["status"]).To(BeEquivalentTo(map[string]any{"state": "old"}))
	})

	It("should not change non-status fields of unstructured objects that are configured to have a status subresource on status update", func(ctx SpecContext) {
		obj := &unstructured.Unstructured{}
		obj.SetAPIVersion("foo/v1")
		obj.SetKind("Foo")
		obj.SetName("a-foo")

		err := unstructured.SetNestedField(obj.Object, "original", "spec")
		Expect(err).NotTo(HaveOccurred())

		cl := NewClientBuilder().WithStatusSubresource(obj).WithObjects(obj).Build()

		err = unstructured.SetNestedField(obj.Object, "from-status-update", "spec")
		Expect(err).NotTo(HaveOccurred())
		err = unstructured.SetNestedField(obj.Object, map[string]any{"state": "new"}, "status")
		Expect(err).ToNot(HaveOccurred())

		Expect(cl.Status().Update(ctx, obj)).To(Succeed())
		Expect(cl.Get(ctx, client.ObjectKeyFromObject(obj), obj)).To(Succeed())

		Expect(obj.Object["status"]).To(BeEquivalentTo(map[string]any{"state": "new"}))
		Expect(obj.Object["spec"]).To(BeEquivalentTo("original"))
	})

	It("should not change the status of known unstructured objects that have a status subresource on update", func(ctx SpecContext) {
		obj := &corev1.Pod{
			Name: "pod",
			Spec: corev1.PodSpec{
				RestartPolicy: corev1.RestartPolicyAlways,
			},
			Status: corev1.PodStatus{
				Phase: corev1.PodPending,
			},
		}
		cl := NewClientBuilder().WithStatusSubresource(obj).WithObjects(obj).Build()

		// update using unstructured
		u := &unstructured.Unstructured{}
		u.SetAPIVersion("v1")
		u.SetKind("Pod")
		u.SetName(obj.Name)
		err := cl.Get(ctx, client.ObjectKeyFromObject(u), u)
		Expect(err).NotTo(HaveOccurred())

		err = unstructured.SetNestedField(u.Object, string(corev1.RestartPolicyNever), "spec", "restartPolicy")
		Expect(err).NotTo(HaveOccurred())
		err = unstructured.SetNestedField(u.Object, string(corev1.PodRunning), "status", "phase")
		Expect(err).NotTo(HaveOccurred())

		Expect(cl.Update(ctx, u)).To(Succeed())

		actual := &corev1.Pod{}
		Expect(cl.Get(ctx, client.ObjectKeyFromObject(obj), actual)).To(Succeed())
		obj.ResourceVersion = actual.ResourceVersion
		// only the spec mutation should persist
		obj.Spec.RestartPolicy = corev1.RestartPolicyNever
		Expect(cmp.Diff(obj, actual)).To(BeEmpty())
	})

	It("should not change non-status field of known unstructured objects that have a status subresource on status update", func(ctx SpecContext) {
		obj := &corev1.Pod{
			Name: "pod",
			Spec: corev1.PodSpec{
				RestartPolicy: corev1.RestartPolicyAlways,
			},
			Status: corev1.PodStatus{
				Phase: corev1.PodPending,
			},
		}
		cl := NewClientBuilder().WithStatusSubresource(obj).WithObjects(obj).Build()

		// status update using unstructured
		u := &unstructured.Unstructured{}
		u.SetAPIVersion("v1")
		u.SetKind("Pod")
		u.SetName(obj.Name)
		err := cl.Get(ctx, client.ObjectKeyFromObject(u), u)
		Expect(err).NotTo(HaveOccurred())

		err = unstructured.SetNestedField(u.Object, string(corev1.RestartPolicyNever), "spec", "restartPolicy")
		Expect(err).NotTo(HaveOccurred())
		err = unstructured.SetNestedField(u.Object, string(corev1.PodRunning), "status", "phase")
		Expect(err).NotTo(HaveOccurred())

		Expect(cl.Status().Update(ctx, u)).To(Succeed())

		actual := &corev1.Pod{}
		Expect(cl.Get(ctx, client.ObjectKeyFromObject(obj), actual)).To(Succeed())
		obj.ResourceVersion = actual.ResourceVersion
		// only the status mutation should persist
		obj.Status.Phase = corev1.PodRunning
		Expect(cmp.Diff(obj, actual)).To(BeEmpty())
	})

	It("should list typed objects after an unstructured status update of an object stored without TypeMeta", func(ctx SpecContext) {
		pod := &corev1.Pod{
			ObjectMeta: metav1.ObjectMeta{
				Name:      "pod",
				Namespace: "ns",
				Labels:    map[string]string{"app": "test"},
			},
			Spec: corev1.PodSpec{
				RestartPolicy: corev1.RestartPolicyAlways,
			},
		}
		cl := NewClientBuilder().WithStatusSubresource(&corev1.Pod{}).WithObjects(pod).Build()

		u := &unstructured.Unstructured{}
		u.SetGroupVersionKind(corev1.SchemeGroupVersion.WithKind("Pod"))
		Expect(cl.Get(ctx, client.ObjectKeyFromObject(pod), u)).To(Succeed())
		Expect(unstructured.SetNestedField(u.Object, string(corev1.PodRunning), "status", "phase")).To(Succeed())
		// Non-status changes made through an unstructured status update must be ignored.
		Expect(unstructured.SetNestedField(u.Object, string(corev1.RestartPolicyNever), "spec", "restartPolicy")).To(Succeed())
		Expect(cl.Status().Update(ctx, u)).To(Succeed())

		got := &corev1.Pod{}
		Expect(cl.Get(ctx, client.ObjectKeyFromObject(pod), got)).To(Succeed())
		Expect(got.Status.Phase).To(Equal(corev1.PodRunning))
		Expect(got.Spec.RestartPolicy).To(Equal(corev1.RestartPolicyAlways))
		Expect(got.Labels).To(Equal(map[string]string{"app": "test"}))

		podList := &corev1.PodList{}
		Expect(cl.List(ctx, podList)).To(Succeed())
		Expect(podList.Items).To(HaveLen(1))
		Expect(podList.Items[0].Name).To(Equal(pod.Name))
		Expect(podList.Items[0].Namespace).To(Equal(pod.Namespace))
		Expect(podList.Items[0].Status.Phase).To(Equal(corev1.PodRunning))
		Expect(podList.Items[0].Spec.RestartPolicy).To(Equal(corev1.RestartPolicyAlways))

		uList := &unstructured.UnstructuredList{}
		uList.SetGroupVersionKind(corev1.SchemeGroupVersion.WithKind("PodList"))
		Expect(cl.List(ctx, uList)).To(Succeed())
		Expect(uList.Items).To(HaveLen(1))
		Expect(uList.Items[0].GetName()).To(Equal(pod.Name))
		Expect(uList.Items[0].GetNamespace()).To(Equal(pod.Namespace))

		// A repeated unstructured status update must also preserve the typed storage.
		Expect(cl.Get(ctx, client.ObjectKeyFromObject(pod), u)).To(Succeed())
		Expect(unstructured.SetNestedField(u.Object, string(corev1.PodSucceeded), "status", "phase")).To(Succeed())
		Expect(cl.Status().Update(ctx, u)).To(Succeed())

		repeatedList := &corev1.PodList{}
		Expect(cl.List(ctx, repeatedList)).To(Succeed())
		Expect(repeatedList.Items).To(HaveLen(1))
		Expect(repeatedList.Items[0].Status.Phase).To(Equal(corev1.PodSucceeded))
		Expect(repeatedList.Items[0].Spec.RestartPolicy).To(Equal(corev1.RestartPolicyAlways))
	})

	It("should keep multiple objects listable and detect conflicts across status updates", func(ctx SpecContext) {
		unstructuredPod := &corev1.Pod{
			ObjectMeta: metav1.ObjectMeta{Name: "pod-unstructured-update", Namespace: "ns"},
			Spec:       corev1.PodSpec{RestartPolicy: corev1.RestartPolicyAlways},
		}
		typedPod := &corev1.Pod{
			TypeMeta:   metav1.TypeMeta{APIVersion: "v1", Kind: "Pod"},
			ObjectMeta: metav1.ObjectMeta{Name: "pod-typed-update", Namespace: "ns"},
			Spec:       corev1.PodSpec{RestartPolicy: corev1.RestartPolicyOnFailure},
		}
		cl := NewClientBuilder().WithObjects(unstructuredPod, typedPod).Build()

		u := &unstructured.Unstructured{}
		u.SetGroupVersionKind(corev1.SchemeGroupVersion.WithKind("Pod"))
		Expect(cl.Get(ctx, client.ObjectKeyFromObject(unstructuredPod), u)).To(Succeed())
		stale := u.DeepCopy()
		Expect(unstructured.SetNestedField(u.Object, string(corev1.PodRunning), "status", "phase")).To(Succeed())
		Expect(cl.Status().Update(ctx, u)).To(Succeed())
		Expect(u.GetResourceVersion()).ToNot(Equal(stale.GetResourceVersion()))

		// A status update using the stale resourceVersion must conflict.
		Expect(unstructured.SetNestedField(stale.Object, string(corev1.PodFailed), "status", "phase")).To(Succeed())
		err := cl.Status().Update(ctx, stale)
		Expect(err).To(HaveOccurred())
		Expect(apierrors.IsConflict(err)).To(BeTrue())

		// A typed status update on the second Pod (with TypeMeta) must keep working.
		typedGet := &corev1.Pod{}
		Expect(cl.Get(ctx, client.ObjectKeyFromObject(typedPod), typedGet)).To(Succeed())
		typedGet.Status.Phase = corev1.PodPending
		Expect(cl.Status().Update(ctx, typedGet)).To(Succeed())

		podList := &corev1.PodList{}
		Expect(cl.List(ctx, podList)).To(Succeed())
		Expect(podList.Items).To(HaveLen(2))
		items := map[string]corev1.Pod{}
		for _, item := range podList.Items {
			items[item.Name] = item
		}
		Expect(items).To(HaveLen(2))
		Expect(items["pod-unstructured-update"].Status.Phase).To(Equal(corev1.PodRunning))
		Expect(items["pod-unstructured-update"].Spec.RestartPolicy).To(Equal(corev1.RestartPolicyAlways))
		Expect(items["pod-typed-update"].Status.Phase).To(Equal(corev1.PodPending))
		Expect(items["pod-typed-update"].Spec.RestartPolicy).To(Equal(corev1.RestartPolicyOnFailure))
	})

	It("should handle unstructured status updates for registered custom resources", func(ctx SpecContext) {
		testScheme := runtime.NewScheme()
		addChaosPodToScheme(testScheme)
		testScheme.AddKnownTypes(chaosPodGV, &ChaosPodList{})

		obj := &ChaosPod{
			ObjectMeta: metav1.ObjectMeta{Name: "chaos-pod", Namespace: "default"},
			Spec:       ChaosPodSpec{Image: "original-image"},
		}
		cl := NewClientBuilder().WithScheme(testScheme).WithStatusSubresource(&ChaosPod{}).WithObjects(obj).Build()

		u := &unstructured.Unstructured{}
		u.SetGroupVersionKind(chaosPodGV.WithKind("ChaosPod"))
		Expect(cl.Get(ctx, client.ObjectKeyFromObject(obj), u)).To(Succeed())
		Expect(unstructured.SetNestedField(u.Object, "Ready", "status", "phase")).To(Succeed())
		Expect(unstructured.SetNestedField(u.Object, "mutated-image", "spec", "image")).To(Succeed())
		Expect(cl.Status().Update(ctx, u)).To(Succeed())

		actual := &ChaosPod{}
		Expect(cl.Get(ctx, client.ObjectKeyFromObject(obj), actual)).To(Succeed())
		Expect(actual.Status.Phase).To(Equal("Ready"))
		Expect(actual.Spec.Image).To(Equal("original-image"))

		list := &ChaosPodList{}
		Expect(cl.List(ctx, list)).To(Succeed())
		Expect(list.Items).To(HaveLen(1))
		Expect(list.Items[0].Name).To(Equal("chaos-pod"))
		Expect(list.Items[0].Status.Phase).To(Equal("Ready"))
		Expect(list.Items[0].Spec.Image).To(Equal("original-image"))
	})

	It("should reject status updates for custom resources without a status subresource", func(ctx SpecContext) {
		testScheme := runtime.NewScheme()
		addChaosPodToScheme(testScheme)

		obj := &ChaosPod{
			ObjectMeta: metav1.ObjectMeta{Name: "chaos-pod", Namespace: "default"},
			Spec:       ChaosPodSpec{Image: "original-image"},
		}
		cl := NewClientBuilder().WithScheme(testScheme).WithObjects(obj).Build()

		u := &unstructured.Unstructured{}
		u.SetGroupVersionKind(chaosPodGV.WithKind("ChaosPod"))
		Expect(cl.Get(ctx, client.ObjectKeyFromObject(obj), u)).To(Succeed())
		Expect(unstructured.SetNestedField(u.Object, "Ready", "status", "phase")).To(Succeed())
		err := cl.Status().Update(ctx, u)
		Expect(err).To(HaveOccurred())
		Expect(apierrors.IsNotFound(err)).To(BeTrue())

		actual := &ChaosPod{}
		Expect(cl.Get(ctx, client.ObjectKeyFromObject(obj), actual)).To(Succeed())
		Expect(actual.Status.Phase).To(BeEmpty())
	})

	It("should handle unstructured status updates and lists for unregistered GVKs", func(ctx SpecContext) {
		testScheme := runtime.NewScheme()
		obj := &unstructured.Unstructured{}
		obj.SetAPIVersion("example.com/v1")
		obj.SetKind("Widget")
		obj.SetName("widget")
		obj.SetNamespace("default")
		Expect(unstructured.SetNestedField(obj.Object, "original", "spec", "value")).To(Succeed())
		Expect(unstructured.SetNestedField(obj.Object, map[string]any{"state": "pending"}, "status")).To(Succeed())

		cl := NewClientBuilder().WithScheme(testScheme).WithStatusSubresource(obj).WithObjects(obj).Build()

		u := &unstructured.Unstructured{}
		u.SetGroupVersionKind(obj.GroupVersionKind())
		Expect(cl.Get(ctx, client.ObjectKeyFromObject(obj), u)).To(Succeed())
		Expect(unstructured.SetNestedField(u.Object, map[string]any{"state": "ready"}, "status")).To(Succeed())
		Expect(unstructured.SetNestedField(u.Object, "mutated", "spec", "value")).To(Succeed())
		Expect(cl.Status().Update(ctx, u)).To(Succeed())

		actual := &unstructured.Unstructured{}
		actual.SetGroupVersionKind(obj.GroupVersionKind())
		Expect(cl.Get(ctx, client.ObjectKeyFromObject(obj), actual)).To(Succeed())
		Expect(actual.Object["status"]).To(BeEquivalentTo(map[string]any{"state": "ready"}))
		Expect(actual.Object["spec"]).To(BeEquivalentTo(map[string]any{"value": "original"}))

		uList := &unstructured.UnstructuredList{}
		uList.SetGroupVersionKind(obj.GroupVersionKind().GroupVersion().WithKind("WidgetList"))
		Expect(cl.List(ctx, uList)).To(Succeed())
		Expect(uList.Items).To(HaveLen(1))
		Expect(uList.Items[0].GetName()).To(Equal("widget"))

		// An object without a GVK cannot be used for a status update.
		invalid := &unstructured.Unstructured{}
		Expect(cl.Status().Update(ctx, invalid)).To(HaveOccurred())
	})

	It("should not change the status of unstructured objects that are configured to have a status subresource on patch", func(ctx SpecContext) {
		obj := &unstructured.Unstructured{}
		obj.SetAPIVersion("foo/v1")
		obj.SetKind("Foo")
		obj.SetName("a-foo")
		cl := NewClientBuilder().WithStatusSubresource(obj).Build()

		Expect(cl.Create(ctx, obj)).To(Succeed())
		original := obj.DeepCopy()

		err := unstructured.SetNestedField(obj.Object, map[string]any{"count": int64(2)}, "status")
		Expect(err).ToNot(HaveOccurred())
		Expect(cl.Patch(ctx, obj, client.MergeFrom(original))).To(Succeed())

		Expect(cl.Get(ctx, client.ObjectKeyFromObject(obj), obj)).To(Succeed())

		Expect(obj.Object["status"]).To(BeNil())

	})

	It("should not change non-status fields of unstructured objects that are configured to have a status subresource on status patch", func(ctx SpecContext) {
		obj := &unstructured.Unstructured{}
		obj.SetAPIVersion("foo/v1")
		obj.SetKind("Foo")
		obj.SetName("a-foo")

		err := unstructured.SetNestedField(obj.Object, "original", "spec")
		Expect(err).NotTo(HaveOccurred())

		cl := NewClientBuilder().WithStatusSubresource(obj).WithObjects(obj).Build()
		original := obj.DeepCopy()

		err = unstructured.SetNestedField(obj.Object, "from-status-update", "spec")
		Expect(err).NotTo(HaveOccurred())
		err = unstructured.SetNestedField(obj.Object, map[string]any{"state": "new"}, "status")
		Expect(err).ToNot(HaveOccurred())

		Expect(cl.Status().Patch(ctx, obj, client.MergeFrom(original))).To(Succeed())
		Expect(cl.Get(ctx, client.ObjectKeyFromObject(obj), obj)).To(Succeed())

		Expect(obj.Object["status"]).To(BeEquivalentTo(map[string]any{"state": "new"}))
		Expect(obj.Object["spec"]).To(BeEquivalentTo("original"))
	})

	It("should return not found on status update of resources that don't have a status subresource", func(ctx SpecContext) {
		obj := &unstructured.Unstructured{}
		obj.SetAPIVersion("foo/v1")
		obj.SetKind("Foo")
		obj.SetName("a-foo")

		cl := NewClientBuilder().WithObjects(obj).Build()

		err := cl.Status().Update(ctx, obj)
		Expect(apierrors.IsNotFound(err)).To(BeTrue())
	})

	evictionTypes := []client.Object{
		&policyv1beta1.Eviction{},
		&policyv1.Eviction{},
	}
	for _, tp := range evictionTypes {
		It("should delete a pod through the eviction subresource", func(ctx SpecContext) {
			pod := &corev1.Pod{Name: "foo"}

			cl := NewClientBuilder().WithObjects(pod).Build()

			err := cl.SubResource("eviction").Create(ctx, pod, tp)
			Expect(err).NotTo(HaveOccurred())

			err = cl.Get(ctx, client.ObjectKeyFromObject(pod), pod)
			Expect(apierrors.IsNotFound(err)).To(BeTrue())
		})

		It("should return not found when attempting to evict a pod that doesn't exist", func(ctx SpecContext) {
			cl := NewClientBuilder().Build()

			pod := &corev1.Pod{Name: "foo"}
			err := cl.SubResource("eviction").Create(ctx, pod, tp)
			Expect(apierrors.IsNotFound(err)).To(BeTrue())
		})

		It("should return not found when attempting to evict something other than a pod", func(ctx SpecContext) {
			ns := &corev1.Namespace{Name: "foo"}
			cl := NewClientBuilder().WithObjects(ns).Build()

			err := cl.SubResource("eviction").Create(ctx, ns, tp)
			Expect(apierrors.IsNotFound(err)).To(BeTrue())
		})

		It("should return an error when using the wrong subresource", func(ctx SpecContext) {
			cl := NewClientBuilder().Build()

			err := cl.SubResource("eviction-subresource").Create(ctx, &corev1.Namespace{}, tp)
			Expect(err).To(HaveOccurred())
		})
	}

	It("should error when creating an eviction with the wrong type", func(ctx SpecContext) {
		cl := NewClientBuilder().Build()
		err := cl.SubResource("eviction").Create(ctx, &corev1.Pod{}, &corev1.Namespace{})
		Expect(apierrors.IsBadRequest(err)).To(BeTrue())
	})

	It("should create a ServiceAccount token through the token subresource", func(ctx SpecContext) {
		sa := &corev1.ServiceAccount{Name: "foo"}
		cl := NewClientBuilder().WithObjects(sa).Build()

		tokenRequest := &authenticationv1.TokenRequest{}
		err := cl.SubResource("token").Create(ctx, sa, tokenRequest)
		Expect(err).NotTo(HaveOccurred())

		Expect(tokenRequest.Status.Token).NotTo(Equal(""))
		Expect(tokenRequest.Status.ExpirationTimestamp).NotTo(Equal(metav1.Time{}))
	})

	It("should return not found when creating a token for a ServiceAccount that doesn't exist", func(ctx SpecContext) {
		sa := &corev1.ServiceAccount{Name: "foo"}
		cl := NewClientBuilder().Build()

		err := cl.SubResource("token").Create(ctx, sa, &authenticationv1.TokenRequest{})
		Expect(err).To(HaveOccurred())
		Expect(apierrors.IsNotFound(err)).To(BeTrue())
	})

	It("should error when creating a token with the wrong subresource type", func(ctx SpecContext) {
		cl := NewClientBuilder().Build()
		err := cl.SubResource("token").Create(ctx, &corev1.ServiceAccount{}, &corev1.Namespace{})
		Expect(err).To(HaveOccurred())
		Expect(apierrors.IsBadRequest(err)).To(BeTrue())
	})

	It("should error when creating a token with the wrong type", func(ctx SpecContext) {
		cl := NewClientBuilder().Build()
		err := cl.SubResource("token").Create(ctx, &corev1.Secret{}, &authenticationv1.TokenRequest{})
		Expect(err).To(HaveOccurred())
		Expect(apierrors.IsNotFound(err)).To(BeTrue())
	})

	It("should leave typemeta empty on typed get", func(ctx SpecContext) {
		cl := NewClientBuilder().WithObjects(&corev1.Pod{
			Namespace: "default",
			Name:      "foo"}).Build()

		var pod corev1.Pod
		Expect(cl.Get(ctx, client.ObjectKey{Namespace: "default", Name: "foo"}, &pod)).NotTo(HaveOccurred())

		Expect(pod.TypeMeta).To(Equal(metav1.TypeMeta{}))
	})

	It("should leave typemeta empty on typed list", func(ctx SpecContext) {
		cl := NewClientBuilder().WithObjects(&corev1.Pod{
			Namespace: "default",
			Name:      "foo"}).Build()

		var podList corev1.PodList
		Expect(cl.List(ctx, &podList)).NotTo(HaveOccurred())
		Expect(podList.ListMeta).To(Equal(metav1.ListMeta{}))
		Expect(podList.Items[0].TypeMeta).To(Equal(metav1.TypeMeta{}))
	})

	It("should allow concurrent patches to a configMap", func(ctx SpecContext) {
		scheme := runtime.NewScheme()
		Expect(corev1.AddToScheme(scheme)).To(Succeed())

		obj := &corev1.ConfigMap{
			Name:            "foo",
			ResourceVersion: "0",
		}
		cl := NewClientBuilder().WithScheme(scheme).WithObjects(obj).Build()

		const tries = 50
		wg := sync.WaitGroup{}
		wg.Add(tries)

		for i := range tries {
			go func() {
				defer wg.Done()
				defer GinkgoRecover()

				newObj := obj.DeepCopy()
				newObj.Data = map[string]string{"foo": strconv.Itoa(i)}
				Expect(cl.Patch(ctx, newObj, client.MergeFrom(obj))).To(Succeed())
			}()
		}
		wg.Wait()

		// While the order is not deterministic, there must be $tries distinct updates
		// that each increment the resource version by one
		Expect(cl.Get(ctx, client.ObjectKey{Name: "foo"}, obj)).To(Succeed())
		Expect(obj.ResourceVersion).To(Equal(strconv.Itoa(tries)))
	})

	It("should not allow concurrent patches to a configMap if the patch contains a ResourceVersion", func(ctx SpecContext) {
		scheme := runtime.NewScheme()
		Expect(corev1.AddToScheme(scheme)).To(Succeed())

		obj := &corev1.ConfigMap{
			Name:            "foo",
			ResourceVersion: "0",
		}
		cl := NewClientBuilder().WithScheme(scheme).WithObjects(obj).Build()
		wg := sync.WaitGroup{}
		wg.Add(5)

		for i := range 5 {
			go func() {
				defer wg.Done()
				defer GinkgoRecover()

				newObj := obj.DeepCopy()
				newObj.ResourceVersion = "1" // include an invalid RV to cause a conflict
				newObj.Data = map[string]string{"foo": strconv.Itoa(i)}
				Expect(apierrors.IsConflict(cl.Patch(ctx, newObj, client.MergeFrom(obj)))).To(BeTrue())
			}()
		}
		wg.Wait()
	})

	It("should allow concurrent updates to an object that allows unconditionalUpdate if the incoming request has no RV", func(ctx SpecContext) {
		scheme := runtime.NewScheme()
		Expect(corev1.AddToScheme(scheme)).To(Succeed())

		obj := &corev1.ConfigMap{
			Name:            "foo",
			ResourceVersion: "0",
		}
		cl := NewClientBuilder().WithScheme(scheme).WithObjects(obj).Build()

		const tries = 50
		wg := sync.WaitGroup{}
		wg.Add(tries)

		for i := range tries {
			go func() {
				defer wg.Done()
				defer GinkgoRecover()

				newObj := obj.DeepCopy()
				newObj.Data = map[string]string{"foo": strconv.Itoa(i)}
				newObj.ResourceVersion = ""
				Expect(cl.Update(ctx, newObj)).To(Succeed())
			}()
		}
		wg.Wait()

		// While the order is not deterministic, there must be $tries distinct updates
		// that each increment the resource version by one
		Expect(cl.Get(ctx, client.ObjectKey{Name: "foo"}, obj)).To(Succeed())
		Expect(obj.ResourceVersion).To(Equal(strconv.Itoa(tries)))
	})

	It("If a create races with an update for an object that allows createOnUpdate, the update should always succeed", func(ctx SpecContext) {
		scheme := runtime.NewScheme()
		Expect(corev1.AddToScheme(scheme)).To(Succeed())

		cl := NewClientBuilder().WithScheme(scheme).Build()

		const tries = 50
		wg := sync.WaitGroup{}
		wg.Add(tries * 2)

		for i := range tries {
			obj := &corev1.Service{
				Name: strconv.Itoa(i),
			}
			go func() {
				defer wg.Done()
				defer GinkgoRecover()

				// this may or may not succeed depending on if we win the race. Either is acceptable,
				// but if it fails, it must fail due to an AlreadyExists.
				err := cl.Create(ctx, obj.DeepCopy())
				if err != nil {
					Expect(apierrors.IsAlreadyExists(err)).To(BeTrue())
				}
			}()

			go func() {
				defer wg.Done()
				defer GinkgoRecover()

				// This must always succeed, regardless of the outcome of the create.
				Expect(cl.Update(ctx, obj.DeepCopy())).To(Succeed())
			}()
		}

		wg.Wait()
	})

	It("If a delete races with an update for an object that allows createOnUpdate, the update should always succeed", func(ctx SpecContext) {
		scheme := runtime.NewScheme()
		Expect(corev1.AddToScheme(scheme)).To(Succeed())

		cl := NewClientBuilder().WithScheme(scheme).Build()

		const tries = 50
		wg := sync.WaitGroup{}
		wg.Add(tries * 2)

		for i := range tries {
			obj := &corev1.Service{
				Name: strconv.Itoa(i),
			}
			Expect(cl.Create(ctx, obj.DeepCopy())).To(Succeed())

			go func() {
				defer wg.Done()
				defer GinkgoRecover()

				Expect(cl.Delete(ctx, obj.DeepCopy())).To(Succeed())
			}()

			go func() {
				defer wg.Done()
				defer GinkgoRecover()

				// This must always succeed, regardless of if the delete came before or
				// after us.
				Expect(cl.Update(ctx, obj.DeepCopy())).To(Succeed())
			}()
		}

		wg.Wait()
	})

	It("If a DeleteAllOf races with a delete, the DeleteAllOf should always succeed", func(ctx SpecContext) {
		scheme := runtime.NewScheme()
		Expect(corev1.AddToScheme(scheme)).To(Succeed())

		cl := NewClientBuilder().WithScheme(scheme).Build()

		const objects = 50
		wg := sync.WaitGroup{}
		wg.Add(objects)

		for i := range objects {
			obj := &corev1.Service{
				Name: strconv.Itoa(i),
			}
			Expect(cl.Create(ctx, obj.DeepCopy())).To(Succeed())
		}

		for i := range objects {
			obj := &corev1.Service{
				Name: strconv.Itoa(i),
			}

			go func() {
				defer wg.Done()
				defer GinkgoRecover()

				// This may or may not succeed depending on if the DeleteAllOf is faster,
				// but if it fails, it should be a not found.
				err := cl.Delete(ctx, obj)
				if err != nil {
					Expect(apierrors.IsNotFound(err)).To(BeTrue())
				}
			}()
		}
		Expect(cl.DeleteAllOf(ctx, &corev1.Service{})).To(Succeed())

		wg.Wait()
	})

	It("If an update races with a scale update, only one of them succeeds", func(ctx SpecContext) {
		scheme := runtime.NewScheme()
		Expect(appsv1.AddToScheme(scheme)).To(Succeed())

		cl := NewClientBuilder().WithScheme(scheme).Build()

		const tries = 5000
		for i := range tries {
			dep := &appsv1.Deployment{
				Name: strconv.Itoa(i),
			}
			Expect(cl.Create(ctx, dep)).To(Succeed())

			wg := sync.WaitGroup{}
			wg.Add(2)
			var updateSucceeded bool
			var scaleSucceeded bool

			go func() {
				defer wg.Done()
				defer GinkgoRecover()

				dep := dep.DeepCopy()
				dep.Annotations = map[string]string{"foo": "bar"}

				// This may or may not fail. If it does fail, it must be a conflict.
				err := cl.Update(ctx, dep)
				if err != nil {
					Expect(apierrors.IsConflict(err)).To(BeTrue())
				} else {
					updateSucceeded = true
				}
			}()

			go func() {
				defer wg.Done()
				defer GinkgoRecover()

				// This may or may not fail. If it does fail, it must be a conflict.
				scale := &autoscalingv1.Scale{Spec: autoscalingv1.ScaleSpec{Replicas: 10}}
				err := cl.SubResource("scale").Update(ctx, dep.DeepCopy(), client.WithSubResourceBody(scale))
				if err != nil {
					Expect(apierrors.IsConflict(err)).To(BeTrue())
				} else {
					scaleSucceeded = true
				}
			}()

			wg.Wait()
			Expect(updateSucceeded).ToNot(Equal(scaleSucceeded))
		}

	})

	It("disallows scale subresources on unsupported built-in types", func(ctx SpecContext) {
		scheme := runtime.NewScheme()
		Expect(corev1.AddToScheme(scheme)).To(Succeed())
		Expect(apiextensionsv1.AddToScheme(scheme)).To(Succeed())

		obj := &corev1.Pod{
			Name: "foo",
		}
		cl := NewClientBuilder().WithScheme(scheme).WithObjects(obj).Build()

		scale := &autoscalingv1.Scale{Spec: autoscalingv1.ScaleSpec{Replicas: 2}}
		expectedErr := "unimplemented scale subresource for resource *v1.Pod"
		Expect(cl.SubResource(subResourceScale).Get(ctx, obj, scale).Error()).To(Equal(expectedErr))
		Expect(cl.SubResource(subResourceScale).Update(ctx, obj, client.WithSubResourceBody(scale)).Error()).To(Equal(expectedErr))
		Expect(cl.SubResource(subResourceScale).Apply(ctx, applyConfigurationFor(cl, obj), client.FieldOwner("test"), &client.SubResourceApplyOptions{
			SubResourceBody: autoscalingv1applyconfigurations.Scale().WithSpec(autoscalingv1applyconfigurations.ScaleSpec().WithReplicas(2)),
		}).Error()).To(Equal(expectedErr))
	})
	It("supports scale subresources on unstructured objects with spec.replicas", func(ctx SpecContext) {
		obj := &unstructured.Unstructured{Object: map[string]any{
			"apiVersion": "apps/v1",
			"kind":       "Deployment",
			"metadata": map[string]any{
				"name":      "foo",
				"namespace": "default",
			},
			"spec": map[string]any{
				"replicas": int64(1),
			},
			"status": map[string]any{
				"replicas": int64(1),
			},
		}}
		cl := NewClientBuilder().WithScheme(runtime.NewScheme()).WithObjects(obj).Build()

		scale := &autoscalingv1.Scale{}
		Expect(cl.SubResource(subResourceScale).Get(ctx, obj, scale)).To(Succeed())
		Expect(scale.Spec.Replicas).To(Equal(int32(1)))
		Expect(scale.Status.Replicas).To(Equal(int32(1)))

		scale.Spec.Replicas = 3
		Expect(cl.SubResource(subResourceScale).Update(ctx, obj, client.WithSubResourceBody(scale))).To(Succeed())

		updated := &unstructured.Unstructured{}
		updated.SetAPIVersion("apps/v1")
		updated.SetKind("Deployment")
		updated.SetName("foo")
		updated.SetNamespace("default")
		Expect(cl.Get(ctx, client.ObjectKeyFromObject(updated), updated)).To(Succeed())
		replicas, found, err := unstructured.NestedInt64(updated.Object, "spec", "replicas")
		Expect(err).NotTo(HaveOccurred())
		Expect(found).To(BeTrue())
		Expect(int32(replicas)).To(Equal(int32(3)))
	})

	It("structured and unstructured scale subresources behave consistently", func(ctx SpecContext) {
		seed := time.Now().UnixMicro()
		GinkgoWriter.Printf("seed: %d\n", seed)
		fuzzer := randfill.NewWithSeed(seed).Funcs(
			func(d *appsv1.Deployment, c randfill.Continue) {
				var replicas, statusReplicas int32
				c.Fill(&replicas)
				c.Fill(&statusReplicas)
				d.TypeMeta = metav1.TypeMeta{APIVersion: "apps/v1", Kind: "Deployment"}
				d.ObjectMeta = metav1.ObjectMeta{Name: "scale-" + rand.String(8), Namespace: "default"}
				d.Spec.Replicas = &replicas
				d.Status.Replicas = statusReplicas
			},
			func(scale *autoscalingv1.Scale, c randfill.Continue) {
				c.Fill(&scale.Spec.Replicas)
			},
		)

		for range 100 {
			dep := &appsv1.Deployment{}
			fuzzer.Fill(dep)

			unstrMap, err := runtime.DefaultUnstructuredConverter.ToUnstructured(dep)
			Expect(err).NotTo(HaveOccurred())
			unstr := &unstructured.Unstructured{Object: unstrMap}
			unstr.SetAPIVersion("apps/v1")
			unstr.SetKind("Deployment")

			structuredCl := NewClientBuilder().WithObjects(dep.DeepCopy()).Build()
			unstructuredCl := NewClientBuilder().WithScheme(runtime.NewScheme()).WithObjects(unstr.DeepCopy()).Build()

			depKey := dep.DeepCopy()
			unstrKey := &unstructured.Unstructured{}
			unstrKey.SetAPIVersion("apps/v1")
			unstrKey.SetKind("Deployment")
			unstrKey.SetName(dep.Name)
			unstrKey.SetNamespace(dep.Namespace)

			scaleTyped, scaleUnstr := &autoscalingv1.Scale{}, &autoscalingv1.Scale{}
			Expect(structuredCl.SubResource(subResourceScale).Get(ctx, depKey, scaleTyped)).To(Succeed())
			Expect(unstructuredCl.SubResource(subResourceScale).Get(ctx, unstrKey, scaleUnstr)).To(Succeed())
			Expect(scaleTyped.Spec.Replicas).To(Equal(scaleUnstr.Spec.Replicas))
			Expect(scaleTyped.Status.Replicas).To(Equal(scaleUnstr.Status.Replicas))

			updateScale := &autoscalingv1.Scale{}
			fuzzer.Fill(updateScale)
			Expect(structuredCl.SubResource(subResourceScale).Update(ctx, depKey, client.WithSubResourceBody(updateScale.DeepCopy()))).To(Succeed())
			Expect(unstructuredCl.SubResource(subResourceScale).Update(ctx, unstrKey, client.WithSubResourceBody(updateScale.DeepCopy()))).To(Succeed())

			Expect(structuredCl.Get(ctx, client.ObjectKeyFromObject(dep), depKey)).To(Succeed())
			Expect(depKey.Spec.Replicas).NotTo(BeNil())
			Expect(*depKey.Spec.Replicas).To(Equal(updateScale.Spec.Replicas))

			Expect(unstructuredCl.Get(ctx, client.ObjectKeyFromObject(dep), unstrKey)).To(Succeed())
			replicas, found, err := unstructured.NestedInt64(unstrKey.Object, "spec", "replicas")
			Expect(err).NotTo(HaveOccurred())
			Expect(found).To(BeTrue())
			Expect(int32(replicas)).To(Equal(updateScale.Spec.Replicas))

			scaleTyped, scaleUnstr = &autoscalingv1.Scale{}, &autoscalingv1.Scale{}
			Expect(structuredCl.SubResource(subResourceScale).Get(ctx, depKey, scaleTyped)).To(Succeed())
			Expect(unstructuredCl.SubResource(subResourceScale).Get(ctx, unstrKey, scaleUnstr)).To(Succeed())
			Expect(scaleTyped.Spec.Replicas).To(Equal(scaleUnstr.Spec.Replicas))
			Expect(scaleTyped.Spec.Replicas).To(Equal(updateScale.Spec.Replicas))
		}
	})

	It("disallows scale subresources on non-existing objects", func(ctx SpecContext) {
		obj := &appsv1.Deployment{
			Name: "foo",
			Spec: appsv1.DeploymentSpec{
				Replicas: new(int32(2)),
			},
		}
		cl := NewClientBuilder().Build()

		scale := &autoscalingv1.Scale{Spec: autoscalingv1.ScaleSpec{Replicas: 2}}
		expectedErr := "deployments.apps \"foo\" not found"
		Expect(cl.SubResource(subResourceScale).Get(ctx, obj, scale).Error()).To(Equal(expectedErr))
		Expect(cl.SubResource(subResourceScale).Update(ctx, obj, client.WithSubResourceBody(scale)).Error()).To(Equal(expectedErr))
		Expect(cl.SubResource(subResourceScale).Apply(ctx, applyConfigurationFor(cl, obj), client.FieldOwner("test"), &client.SubResourceApplyOptions{
			SubResourceBody: autoscalingv1applyconfigurations.Scale().WithSpec(autoscalingv1applyconfigurations.ScaleSpec().WithReplicas(2)),
		}).Error()).To(Equal(expectedErr))
	})

	It("clears typemeta from structured objects on create", func(ctx SpecContext) {
		obj := &corev1.ConfigMap{
			Name:       "foo",
			APIVersion: "v1",
			Kind:       "ConfigMap",
		}
		cl := NewClientBuilder().Build()
		Expect(cl.Create(ctx, obj)).To(Succeed())
		Expect(obj.TypeMeta).To(Equal(metav1.TypeMeta{}))
	})

	It("clears typemeta from structured objects on update", func(ctx SpecContext) {
		obj := &corev1.ConfigMap{
			Name:       "foo",
			APIVersion: "v1",
			Kind:       "ConfigMap",
		}
		cl := NewClientBuilder().WithObjects(obj).Build()
		Expect(cl.Update(ctx, obj)).To(Succeed())
		Expect(obj.TypeMeta).To(Equal(metav1.TypeMeta{}))
	})

	It("clears typemeta from structured objects on patch", func(ctx SpecContext) {
		obj := &corev1.ConfigMap{
			Name: "foo",
		}
		cl := NewClientBuilder().WithObjects(obj).Build()
		original := obj.DeepCopy()
		obj.TypeMeta = metav1.TypeMeta{
			APIVersion: "v1",
			Kind:       "ConfigMap",
		}
		Expect(cl.Patch(ctx, obj, client.MergeFrom(original))).To(Succeed())
		Expect(obj.TypeMeta).To(Equal(metav1.TypeMeta{}))
	})

	It("clears typemeta from structured objects on get", func(ctx SpecContext) {
		obj := &corev1.ConfigMap{
			Name:       "foo",
			APIVersion: "v1",
			Kind:       "ConfigMap",
		}
		cl := NewClientBuilder().WithObjects(obj).Build()
		target := &corev1.ConfigMap{}
		Expect(cl.Get(ctx, client.ObjectKeyFromObject(obj), target)).To(Succeed())
		Expect(target.TypeMeta).To(Equal(metav1.TypeMeta{}))
	})

	It("clears typemeta from structured objects on list", func(ctx SpecContext) {
		obj := &corev1.ConfigMap{
			Name:       "foo",
			APIVersion: "v1",
			Kind:       "ConfigMap",
		}
		cl := NewClientBuilder().WithObjects(obj).Build()
		target := &corev1.ConfigMapList{
			APIVersion: "v1",
			Kind:       "ConfigMap",
		}
		Expect(cl.List(ctx, target)).To(Succeed())
		Expect(target.TypeMeta).To(Equal(metav1.TypeMeta{}))
		Expect(target.Items[0].TypeMeta).To(Equal(metav1.TypeMeta{}))
	})

	It("is threadsafe", func(ctx SpecContext) {
		cl := NewClientBuilder().Build()

		u := func() *unstructured.Unstructured {
			u := &unstructured.Unstructured{}
			u.SetAPIVersion("custom/v1")
			u.SetKind("Version")
			u.SetName("foo")
			return u
		}

		uList := func() *unstructured.UnstructuredList {
			u := &unstructured.UnstructuredList{}
			u.SetAPIVersion("custom/v1")
			u.SetKind("Version")

			return u
		}

		meta := func() *metav1.PartialObjectMetadata {
			return &metav1.PartialObjectMetadata{
				Name:       "foo",
				Namespace:  "default",
				APIVersion: "custom/v1",
				Kind:       "Version",
			}
		}
		metaList := func() *metav1.PartialObjectMetadataList {
			return &metav1.PartialObjectMetadataList{

				APIVersion: "custom/v1",
				Kind:       "Version",
			}
		}

		pod := func() *corev1.Pod {
			return &corev1.Pod{
				Name:      "foo",
				Namespace: "default"}
		}

		ops := []func(){
			func() { _ = cl.Create(ctx, u()) },
			func() { _ = cl.Get(ctx, client.ObjectKeyFromObject(u()), u()) },
			func() { _ = cl.Update(ctx, u()) },
			func() { _ = cl.Patch(ctx, u(), client.RawPatch(types.StrategicMergePatchType, []byte("foo"))) },
			func() { _ = cl.Delete(ctx, u()) },
			func() { _ = cl.DeleteAllOf(ctx, u(), client.HasLabels{"foo"}) },
			func() { _ = cl.List(ctx, uList()) },

			func() { _ = cl.Create(ctx, meta()) },
			func() { _ = cl.Get(ctx, client.ObjectKeyFromObject(meta()), meta()) },
			func() { _ = cl.Update(ctx, meta()) },
			func() { _ = cl.Patch(ctx, meta(), client.RawPatch(types.StrategicMergePatchType, []byte("foo"))) },
			func() { _ = cl.Delete(ctx, meta()) },
			func() { _ = cl.DeleteAllOf(ctx, meta(), client.HasLabels{"foo"}) },
			func() { _ = cl.List(ctx, metaList()) },

			func() { _ = cl.Create(ctx, pod()) },
			func() { _ = cl.Get(ctx, client.ObjectKeyFromObject(pod()), pod()) },
			func() { _ = cl.Update(ctx, pod()) },
			func() { _ = cl.Patch(ctx, pod(), client.RawPatch(types.StrategicMergePatchType, []byte("foo"))) },
			func() { _ = cl.Delete(ctx, pod()) },
			func() { _ = cl.DeleteAllOf(ctx, pod(), client.HasLabels{"foo"}) },
			func() { _ = cl.List(ctx, &corev1.PodList{}) },
		}

		wg := sync.WaitGroup{}
		wg.Add(len(ops))
		for _, op := range ops {
			go func() {
				defer wg.Done()
				op()
			}()
		}

		wg.Wait()
	})

	DescribeTable("mutating operations return the updated object",
		func(ctx SpecContext, mutate func(ctx SpecContext) (*appsv1.Deployment, error)) {
			mutated, err := mutate(ctx)
			Expect(err).NotTo(HaveOccurred())

			var retrieved appsv1.Deployment
			Expect(cl.Get(ctx, client.ObjectKeyFromObject(mutated), &retrieved)).To(Succeed())

			Expect(&retrieved).To(BeComparableTo(mutated))
		},

		Entry("create", func(ctx SpecContext) (*appsv1.Deployment, error) {
			cl = NewClientBuilder().Build()
			dep.ResourceVersion = ""
			return dep, cl.Create(ctx, dep)
		}),
		Entry("update", func(ctx SpecContext) (*appsv1.Deployment, error) {
			cl = NewClientBuilder().WithObjects(dep).Build()
			dep.Labels = map[string]string{"updated-label": "update-test"}
			dep.Spec.Replicas = new(int32(2))
			return dep, cl.Update(ctx, dep)
		}),
		Entry("patch", func(ctx SpecContext) (*appsv1.Deployment, error) {
			cl = NewClientBuilder().WithObjects(dep).Build()
			original := dep.DeepCopy()

			dep.Labels = map[string]string{"updated-label": "update-test"}
			dep.Spec.Replicas = new(int32(2))
			return dep, cl.Patch(ctx, dep, client.MergeFrom(original))
		}),
		Entry("Create through Apply", func(ctx SpecContext) (*appsv1.Deployment, error) {
			ac := appsv1applyconfigurations.Deployment(dep.Name, dep.Namespace).
				WithSpec(appsv1applyconfigurations.DeploymentSpec().WithReplicas(2))

			cl = NewClientBuilder().Build()
			Expect(cl.Apply(ctx, ac, client.FieldOwner("foo"))).To(Succeed())

			return deploymentFromApplyConfiguration(ac), nil
		}),
		Entry("Update through Apply", func(ctx SpecContext) (*appsv1.Deployment, error) {
			ac := appsv1applyconfigurations.Deployment(dep.Name, dep.Namespace).
				WithLabels(map[string]string{"updated-label": "update-test"}).
				WithSpec(appsv1applyconfigurations.DeploymentSpec().WithReplicas(2))

			cl = NewClientBuilder().WithObjects(dep).Build()
			Expect(cl.Apply(ctx, ac, client.FieldOwner("foo"), client.ForceOwnership)).To(Succeed())

			return deploymentFromApplyConfiguration(ac), nil
		}),
		Entry("status Apply", func(ctx SpecContext) (*appsv1.Deployment, error) {
			ac := appsv1applyconfigurations.Deployment(dep.Name, dep.Namespace).
				WithStatus(appsv1applyconfigurations.DeploymentStatus().WithReplicas(2))

			cl = NewClientBuilder().WithObjects(dep).WithStatusSubresource(dep).Build()
			Expect(cl.Status().Apply(ctx, ac, client.FieldOwner("foo"))).To(Succeed())

			return deploymentFromApplyConfiguration(ac), nil
		}),
		Entry("scale Apply", func(ctx SpecContext) (*appsv1.Deployment, error) {
			ac := appsv1applyconfigurations.Deployment(dep.Name, dep.Namespace)
			scale := autoscalingv1applyconfigurations.Scale().
				WithSpec(autoscalingv1applyconfigurations.ScaleSpec().WithReplicas(2))

			cl = NewClientBuilder().WithObjects(dep).Build()
			Expect(cl.SubResource("scale").Apply(ctx, ac, client.FieldOwner("foo"), &client.SubResourceApplyOptions{
				SubResourceBody: scale,
			})).To(Succeed())

			return deploymentFromApplyConfiguration(ac), nil
		}),
	)

	It("supports server-side apply of a client-go resource", func(ctx SpecContext) {
		cl := NewClientBuilder().Build()
		obj := &unstructured.Unstructured{}
		obj.SetAPIVersion("v1")
		obj.SetKind("ConfigMap")
		obj.SetName("foo")
		Expect(unstructured.SetNestedField(obj.Object, map[string]any{"some": "data"}, "data")).To(Succeed())

		Expect(cl.Patch(ctx, obj, client.Apply, client.FieldOwner("foo"))).To(Succeed()) //nolint:staticcheck // will be removed once client.Apply is removed

		cm := &corev1.ConfigMap{Name: "foo"}

		Expect(cl.Get(ctx, client.ObjectKeyFromObject(cm), cm)).To(Succeed())
		Expect(cm.Data).To(Equal(map[string]string{"some": "data"}))

		Expect(unstructured.SetNestedField(obj.Object, map[string]any{"other": "data"}, "data")).To(Succeed())
		Expect(cl.Patch(ctx, obj, client.Apply, client.FieldOwner("foo"))).To(Succeed()) //nolint:staticcheck // will be removed once client.Apply is removed

		Expect(cl.Get(ctx, client.ObjectKeyFromObject(cm), cm)).To(Succeed())
		Expect(cm.Data).To(Equal(map[string]string{"other": "data"}))
	})

	It("supports server-side apply of a custom resource", func(ctx SpecContext) {
		cl := NewClientBuilder().Build()
		obj := &unstructured.Unstructured{}
		obj.SetAPIVersion("custom/v1")
		obj.SetKind("FakeResource")
		obj.SetName("foo")
		result := obj.DeepCopy()

		Expect(unstructured.SetNestedField(obj.Object, map[string]any{"some": "data"}, "spec")).To(Succeed())

		Expect(cl.Patch(ctx, obj, client.Apply, client.FieldOwner("foo"))).To(Succeed()) //nolint:staticcheck // will be removed once client.Apply is removed

		Expect(cl.Get(ctx, client.ObjectKeyFromObject(result), result)).To(Succeed())
		Expect(result.Object["spec"]).To(Equal(map[string]any{"some": "data"}))

		Expect(unstructured.SetNestedField(obj.Object, map[string]any{"other": "data"}, "spec")).To(Succeed())
		Expect(cl.Patch(ctx, obj, client.Apply, client.FieldOwner("foo"))).To(Succeed()) //nolint:staticcheck // will be removed once client.Apply is removed

		Expect(cl.Get(ctx, client.ObjectKeyFromObject(result), result)).To(Succeed())
		Expect(result.Object["spec"]).To(Equal(map[string]any{"other": "data"}))
	})

	It("errors out when doing SSA with managedFields set", func(ctx SpecContext) {
		cl := NewClientBuilder().WithReturnManagedFields().Build()
		obj := &unstructured.Unstructured{}
		obj.SetAPIVersion("v1")
		obj.SetKind("ConfigMap")
		obj.SetName("foo")
		Expect(unstructured.SetNestedField(obj.Object, map[string]any{"some": "data"}, "data")).To(Succeed())

		Expect(cl.Patch(ctx, obj, client.Apply, client.FieldOwner("foo"))).To(Succeed()) //nolint:staticcheck // will be removed once client.Apply is removed

		err := cl.Patch(ctx, obj, client.Apply, client.FieldOwner("foo")) //nolint:staticcheck // will be removed once client.Apply is removed
		Expect(err).To(HaveOccurred())
		Expect(err.Error()).To(ContainSubstring("metadata.managedFields must be nil"))
	})

	It("supports server-side apply using a custom type converter", func(ctx SpecContext) {
		cl := NewClientBuilder().
			WithTypeConverters(clientgoapplyconfigurations.NewTypeConverter(clientgoscheme.Scheme)).
			Build()
		obj := &unstructured.Unstructured{}
		obj.SetAPIVersion("v1")
		obj.SetKind("ConfigMap")
		obj.SetName("foo")

		Expect(unstructured.SetNestedField(obj.Object, map[string]any{"some": "data"}, "data")).To(Succeed())

		Expect(cl.Patch(ctx, obj, client.Apply, client.FieldOwner("foo"))).To(Succeed()) //nolint:staticcheck // will be removed once client.Apply is removed

		cm := &corev1.ConfigMap{Name: "foo"}

		Expect(cl.Get(ctx, client.ObjectKeyFromObject(cm), cm)).To(Succeed())
		Expect(cm.Data).To(Equal(map[string]string{"some": "data"}))

		Expect(unstructured.SetNestedField(obj.Object, map[string]any{"other": "data"}, "data")).To(Succeed())
		Expect(cl.Patch(ctx, obj, client.Apply, client.FieldOwner("foo"))).To(Succeed()) //nolint:staticcheck // will be removed once client.Apply is removed

		Expect(cl.Get(ctx, client.ObjectKeyFromObject(cm), cm)).To(Succeed())
		Expect(cm.Data).To(Equal(map[string]string{"other": "data"}))
	})

	It("returns managedFields if configured to do so", func(ctx SpecContext) {
		cl := NewClientBuilder().WithReturnManagedFields().Build()
		cm := &corev1.ConfigMap{
			Name:      "some-cm",
			Namespace: "default",
			Data: map[string]string{
				"initial": "data",
			},
		}
		Expect(cl.Create(ctx, cm)).NotTo(HaveOccurred())
		Expect(cm.ManagedFields).NotTo(BeNil())

		retrieved := &corev1.ConfigMap{}
		Expect(cl.Get(ctx, client.ObjectKeyFromObject(cm), retrieved)).NotTo(HaveOccurred())
		Expect(retrieved.ManagedFields).NotTo(BeNil())

		cm.Data["another"] = "value"
		cm.SetManagedFields(nil)
		Expect(cl.Update(ctx, cm)).NotTo(HaveOccurred())
		Expect(cm.ManagedFields).NotTo(BeNil())

		cm.SetManagedFields(nil)
		beforePatch := cm.DeepCopy()
		cm.Data["a-third"] = "value"
		Expect(cl.Patch(ctx, cm, client.MergeFrom(beforePatch))).NotTo(HaveOccurred())
		Expect(cm.ManagedFields).NotTo(BeNil())

		u := &unstructured.Unstructured{Object: map[string]any{
			"apiVersion": "v1",
			"kind":       "ConfigMap",
			"metadata": map[string]any{
				"name":      cm.Name,
				"namespace": cm.Namespace,
			},
			"data": map[string]any{
				"ssa": "value",
			},
		}}
		Expect(cl.Patch(ctx, u, client.Apply, client.FieldOwner("foo"))).NotTo(HaveOccurred()) //nolint:staticcheck // will be removed once client.Apply is removed
		_, exists, err := unstructured.NestedFieldNoCopy(u.Object, "metadata", "managedFields")
		Expect(err).NotTo(HaveOccurred())
		Expect(exists).To(BeTrue())

		var list corev1.ConfigMapList
		Expect(cl.List(ctx, &list)).NotTo(HaveOccurred())
		for _, item := range list.Items {
			Expect(item.ManagedFields).NotTo(BeNil())
		}
	})

	It("clears managedFields from objects in a list", func(ctx SpecContext) {
		cl := NewClientBuilder().Build()
		obj := corev1applyconfigurations.
			ConfigMap("foo", "default").
			WithData(map[string]string{"some": "data"})

		Expect(cl.Apply(ctx, obj, &client.ApplyOptions{FieldManager: "test-manager"})).To(Succeed())

		var list corev1.ConfigMapList
		Expect(cl.List(ctx, &list)).NotTo(HaveOccurred())
		for _, item := range list.Items {
			Expect(item.ManagedFields).To(BeNil())
		}
	})

	It("supports server-side apply of a client-go resource via Apply method", func(ctx SpecContext) {
		cl := NewClientBuilder().Build()
		obj := corev1applyconfigurations.
			ConfigMap("foo", "default").
			WithData(map[string]string{"some": "data"})

		Expect(cl.Apply(ctx, obj, &client.ApplyOptions{FieldManager: "test-manager"})).To(Succeed())

		cm := &corev1.ConfigMap{Name: "foo", Namespace: "default"}

		Expect(cl.Get(ctx, client.ObjectKeyFromObject(cm), cm)).To(Succeed())
		Expect(cm.Data).To(BeComparableTo(map[string]string{"some": "data"}))

		// Apply with ResourceVersion set
		obj.Data = map[string]string{"other": "data"}
		Expect(cl.Apply(ctx, obj, &client.ApplyOptions{FieldManager: "test-manager"})).To(Succeed())

		Expect(cl.Get(ctx, client.ObjectKeyFromObject(cm), cm)).To(Succeed())
		Expect(cm.Data).To(BeComparableTo(map[string]string{"other": "data"}))

		// Apply with ResourceVersion unset
		obj.ResourceVersion = new("")
		obj.Data = map[string]string{"another": "data"}
		Expect(cl.Apply(ctx, obj, &client.ApplyOptions{FieldManager: "test-manager"})).To(Succeed())

		Expect(cl.Get(ctx, client.ObjectKeyFromObject(cm), cm)).To(Succeed())
		Expect(cm.Data).To(BeComparableTo(map[string]string{"another": "data"}))
	})

	It("returns a conflict when trying to Create an object with UID set through Apply", func(ctx SpecContext) {
		cl := NewClientBuilder().Build()
		obj := corev1applyconfigurations.
			ConfigMap("foo", "default").
			WithUID("123")

		err := cl.Apply(ctx, obj, &client.ApplyOptions{FieldManager: "test-manager"})
		Expect(err).To(HaveOccurred())
		Expect(apierrors.IsConflict(err)).To(BeTrue())
	})

	It("errors when trying to server-side apply an object without configuring a FieldManager", func(ctx SpecContext) {
		cl := NewClientBuilder().Build()
		obj := corev1applyconfigurations.
			ConfigMap("foo", "default").
			WithData(map[string]string{"some": "data"})

		err := cl.Apply(ctx, obj)
		Expect(err).To(HaveOccurred())
		Expect(apierrors.IsInvalid(err)).To(BeTrue(), "Expected error to be an invalid error")
	})

	It("errors when trying to server-side apply an object with an invalid FieldManager", func(ctx SpecContext) {
		cl := NewClientBuilder().Build()
		obj := corev1applyconfigurations.
			ConfigMap("foo", "default").
			WithData(map[string]string{"some": "data"})

		err := cl.Apply(ctx, obj, client.FieldOwner("\x00"))
		Expect(err).To(HaveOccurred())
		Expect(apierrors.IsInvalid(err)).To(BeTrue(), "Expected error to be an invalid error")
	})

	It("supports server-side apply of a custom resource via Apply method", func(ctx SpecContext) {
		cl := NewClientBuilder().Build()
		obj := &unstructured.Unstructured{}
		obj.SetAPIVersion("custom/v1")
		obj.SetKind("FakeResource")
		obj.SetName("foo")
		result := obj.DeepCopy()

		Expect(unstructured.SetNestedField(obj.Object, map[string]any{"some": "data"}, "spec")).To(Succeed())

		applyConfig := client.ApplyConfigurationFromUnstructured(obj)
		Expect(cl.Apply(ctx, applyConfig, &client.ApplyOptions{FieldManager: "test-manager"})).To(Succeed())

		Expect(cl.Get(ctx, client.ObjectKeyFromObject(result), result)).To(Succeed())
		Expect(result.Object["spec"]).To(Equal(map[string]any{"some": "data"}))

		// Apply with ResourceVersion set
		Expect(unstructured.SetNestedField(obj.Object, map[string]any{"other": "data"}, "spec")).To(Succeed())
		applyConfig2 := client.ApplyConfigurationFromUnstructured(obj)
		Expect(cl.Apply(ctx, applyConfig2, &client.ApplyOptions{FieldManager: "test-manager"})).To(Succeed())

		Expect(cl.Get(ctx, client.ObjectKeyFromObject(result), result)).To(Succeed())
		Expect(result.Object["spec"]).To(Equal(map[string]any{"other": "data"}))

		// Apply with ResourceVersion unset
		obj.SetResourceVersion("")
		Expect(unstructured.SetNestedField(obj.Object, map[string]any{"another": "data"}, "spec")).To(Succeed())
		applyConfig3 := client.ApplyConfigurationFromUnstructured(obj)
		Expect(cl.Apply(ctx, applyConfig3, &client.ApplyOptions{FieldManager: "test-manager"})).To(Succeed())

		Expect(cl.Get(ctx, client.ObjectKeyFromObject(result), result)).To(Succeed())
		Expect(result.Object["spec"]).To(Equal(map[string]any{"another": "data"}))
	})

	It("supports server-side apply of a custom resource via Apply method after List with a non-list kind", func(ctx SpecContext) {
		cl := NewClientBuilder().Build()

		// Previously this List call lead to addToSchemeIfUnknownAndUnstructuredOrPartial adding FakeResource as UnstructuredList to the scheme.
		// This broke the subsequent SSA call as it was trying to create a new FakeResource object as an UnstructuredList.
		// After a fix this List call leads to addToSchemeIfUnknownAndUnstructuredOrPartial adding FakeResourceList as UnstructuredList to the
		// scheme even if the UnstructuredList here is missing the List suffix.
		objList := &unstructured.UnstructuredList{}
		objList.SetAPIVersion("custom/v1")
		objList.SetKind("FakeResource")
		Expect(cl.List(ctx, objList)).To(Succeed())

		obj := &unstructured.Unstructured{}
		obj.SetAPIVersion("custom/v1")
		obj.SetKind("FakeResource")
		obj.SetName("foo")
		result := obj.DeepCopy()

		Expect(unstructured.SetNestedField(obj.Object, map[string]any{"some": "data"}, "spec")).To(Succeed())

		applyConfig := client.ApplyConfigurationFromUnstructured(obj)
		Expect(cl.Apply(ctx, applyConfig, &client.ApplyOptions{FieldManager: "test-manager"})).To(Succeed())

		Expect(cl.Get(ctx, client.ObjectKeyFromObject(result), result)).To(Succeed())
		Expect(result.Object["spec"]).To(Equal(map[string]any{"some": "data"}))

		Expect(unstructured.SetNestedField(obj.Object, map[string]any{"other": "data"}, "spec")).To(Succeed())
		applyConfig2 := client.ApplyConfigurationFromUnstructured(obj)
		Expect(cl.Apply(ctx, applyConfig2, &client.ApplyOptions{FieldManager: "test-manager"})).To(Succeed())

		Expect(cl.Get(ctx, client.ObjectKeyFromObject(result), result)).To(Succeed())
		Expect(result.Object["spec"]).To(Equal(map[string]any{"other": "data"}))
	})

	It("sets the fieldManager in create, patch and update", func(ctx SpecContext) {
		owner := "test-owner"
		cl := client.WithFieldOwner(
			NewClientBuilder().WithReturnManagedFields().Build(),
			owner,
		)

		obj := &corev1.ConfigMap{
			Namespace: "default", Name: "foo",
			Data: map[string]string{"method": "create"},
		}
		Expect(cl.Create(ctx, obj)).NotTo(HaveOccurred())

		Expect(obj.ManagedFields).NotTo(BeEmpty())
		for _, f := range obj.ManagedFields {
			Expect(f.Manager).To(BeEquivalentTo(owner))
		}

		originalObj := obj.DeepCopy()
		obj.Data["method"] = "patch"
		Expect(cl.Patch(ctx, obj, client.MergeFrom(originalObj))).NotTo(HaveOccurred())
		Expect(obj.ManagedFields).NotTo(BeEmpty())
		for _, f := range obj.ManagedFields {
			Expect(f.Manager).To(BeEquivalentTo(owner))
		}

		obj.Data["method"] = "update"
		Expect(cl.Update(ctx, obj)).NotTo(HaveOccurred())
		Expect(obj.ManagedFields).NotTo(BeEmpty())
		for _, f := range obj.ManagedFields {
			Expect(f.Manager).To(BeEquivalentTo(owner))
		}
	})

	It("sets the fieldManager when creating through update", func(ctx SpecContext) {
		owner := "test-owner"
		cl := client.WithFieldOwner(
			NewClientBuilder().WithReturnManagedFields().Build(),
			owner,
		)

		obj := &corev1.Event{Name: "foo"}
		Expect(cl.Update(ctx, obj, client.FieldOwner(owner))).NotTo(HaveOccurred())
		for _, f := range obj.ManagedFields {
			Expect(f.Manager).To(BeEquivalentTo(owner))
		}
	})

	// GH-3484
	It("respects managed fields set on the object on update", func(ctx SpecContext) {
		cl := NewClientBuilder().WithReturnManagedFields().Build()

		obj := &corev1.ConfigMap{
			Name: "cm-1", Namespace: "default",
			Data: map[string]string{"k": "v"},
		}
		Expect(cl.Create(ctx, obj, client.FieldOwner("initial-manager"))).To(Succeed())

		persisted := &corev1.ConfigMap{}
		Expect(cl.Get(ctx, client.ObjectKeyFromObject(obj), persisted)).To(Succeed())
		Expect(persisted.ManagedFields).To(HaveLen(1))
		Expect(persisted.ManagedFields[0].Manager).To(Equal("initial-manager"))

		// This is what the csaupgrade package in client-go does to migrate
		// an object from client-side to server-side apply.
		persisted.ManagedFields[0].Manager = "updated-manager"
		persisted.ManagedFields[0].Operation = metav1.ManagedFieldsOperationApply
		Expect(cl.Update(ctx, persisted)).To(Succeed())

		updated := &corev1.ConfigMap{}
		Expect(cl.Get(ctx, client.ObjectKeyFromObject(obj), updated)).To(Succeed())
		Expect(updated.ManagedFields).To(HaveLen(1))
		Expect(updated.ManagedFields[0].Manager).To(Equal("updated-manager"))
		Expect(updated.ManagedFields[0].Operation).To(Equal(metav1.ManagedFieldsOperationApply))
	})

	// GH-3484
	It("does not retain stored managed fields when the incoming update has an empty slice", func(ctx SpecContext) {
		cl := NewClientBuilder().WithReturnManagedFields().Build()

		obj := &corev1.ConfigMap{
			Name: "cm-1", Namespace: "default",
			Data: map[string]string{"k": "v"},
		}
		Expect(cl.Create(ctx, obj, client.FieldOwner("initial-manager"))).To(Succeed())

		persisted := &corev1.ConfigMap{}
		Expect(cl.Get(ctx, client.ObjectKeyFromObject(obj), persisted)).To(Succeed())
		Expect(persisted.ManagedFields).To(HaveLen(1))

		// Non-nil empty is an explicit clear in apimachinery fieldmanager,
		// not "unset".
		persisted.ManagedFields = []metav1.ManagedFieldsEntry{}
		Expect(cl.Update(ctx, persisted)).To(Succeed())

		updated := &corev1.ConfigMap{}
		Expect(cl.Get(ctx, client.ObjectKeyFromObject(obj), updated)).To(Succeed())
		Expect(updated.ManagedFields).To(BeEmpty())
	})

	// GH-3484
	It("respects managed fields set on the object on merge patch", func(ctx SpecContext) {
		cl := NewClientBuilder().WithReturnManagedFields().Build()

		obj := &corev1.ConfigMap{
			Name: "cm-1", Namespace: "default",
			Data: map[string]string{"k": "v"},
		}
		Expect(cl.Create(ctx, obj, client.FieldOwner("initial-manager"))).To(Succeed())

		base := &corev1.ConfigMap{}
		Expect(cl.Get(ctx, client.ObjectKeyFromObject(obj), base)).To(Succeed())
		Expect(base.ManagedFields).To(HaveLen(1))

		modified := base.DeepCopy()
		modified.ManagedFields[0].Manager = "updated-manager"
		modified.ManagedFields[0].Operation = metav1.ManagedFieldsOperationApply
		Expect(cl.Patch(ctx, modified, client.MergeFrom(base))).To(Succeed())

		patched := &corev1.ConfigMap{}
		Expect(cl.Get(ctx, client.ObjectKeyFromObject(obj), patched)).To(Succeed())
		Expect(patched.ManagedFields).To(HaveLen(1))
		Expect(patched.ManagedFields[0].Manager).To(Equal("updated-manager"))
		Expect(patched.ManagedFields[0].Operation).To(Equal(metav1.ManagedFieldsOperationApply))
	})

	// GH-3484
	It("does not change the object's managed fields when they are set on a scale update", func(ctx SpecContext) {
		cl := NewClientBuilder().WithReturnManagedFields().Build()

		dep := &appsv1.Deployment{
			Name:      "dep",
			Namespace: "default",
			Labels:    map[string]string{"app": "dep"}}
		Expect(cl.Create(ctx, dep, client.FieldOwner("dep-manager"))).To(Succeed())

		before := &appsv1.Deployment{}
		Expect(cl.Get(ctx, client.ObjectKeyFromObject(dep), before)).To(Succeed())

		scale := &autoscalingv1.Scale{
			Name:      dep.Name,
			Namespace: dep.Namespace,
			ManagedFields: []metav1.ManagedFieldsEntry{{
				Manager:    "sneaky-manager",
				Operation:  metav1.ManagedFieldsOperationUpdate,
				APIVersion: "autoscaling/v1",
				FieldsType: "FieldsV1",
				FieldsV1:   metav1.NewFieldsV1(`{"f:spec":{"f:replicas":{}}}`),
			}},
			Spec: autoscalingv1.ScaleSpec{Replicas: 3},
		}
		Expect(cl.SubResource("scale").Update(ctx, before, client.WithSubResourceBody(scale), client.FieldOwner("scale-manager"))).To(Succeed())

		after := &appsv1.Deployment{}
		Expect(cl.Get(ctx, client.ObjectKeyFromObject(dep), after)).To(Succeed())
		Expect(*after.Spec.Replicas).To(Equal(int32(3)))
		Expect(after.ManagedFields).NotTo(BeEmpty())
		for _, mf := range after.ManagedFields {
			Expect(mf.Manager).NotTo(Equal("sneaky-manager"))
		}
	})

	// GH-3267
	It("Doesn't leave stale data when updating an object through SSA", func(ctx SpecContext) {
		obj := corev1applyconfigurations.
			ConfigMap("foo", "default").
			WithData(map[string]string{"some": "data"})

		cl := NewClientBuilder().Build()
		Expect(cl.Apply(ctx, obj, client.FieldOwner("foo"))).NotTo(HaveOccurred())

		obj.WithData(map[string]string{"bar": "baz"})
		Expect(cl.Apply(ctx, obj, client.FieldOwner("foo"))).NotTo(HaveOccurred())
		var cms corev1.ConfigMapList
		Expect(cl.List(ctx, &cms)).NotTo(HaveOccurred())
		Expect(len(cms.Items)).To(BeEquivalentTo(1))
	})

	It("sets resourceVersion on SSA create", func(ctx SpecContext) {
		obj := corev1applyconfigurations.
			ConfigMap("foo", "default").
			WithData(map[string]string{"some": "data"})

		cl := NewClientBuilder().Build()
		Expect(cl.Apply(ctx, obj, client.FieldOwner("foo"))).NotTo(HaveOccurred())
		// Ideally we should only test for it to not be empty, realistically we will
		// break ppl if we ever start setting a different value.
		Expect(obj.ResourceVersion).To(BeEquivalentTo(new("1")))
	})

	It("ignores a passed resourceVersion on SSA create", func(ctx SpecContext) {
		obj := corev1applyconfigurations.
			ConfigMap("foo", "default").
			WithData(map[string]string{"some": "data"}).
			WithResourceVersion("1234")

		cl := NewClientBuilder().Build()
		Expect(cl.Apply(ctx, obj, client.FieldOwner("foo"))).NotTo(HaveOccurred())
		Expect(obj.ResourceVersion).To(BeEquivalentTo(new("1")))
	})

	It("allows to set deletionTimestamp on an object during SSA create", func(ctx SpecContext) {
		now := metav1.Time{Time: time.Now().Round(time.Second)}
		obj := corev1applyconfigurations.
			ConfigMap("foo", "default").
			WithDeletionTimestamp(now).
			WithData(map[string]string{"some": "data"})

		cl := NewClientBuilder().Build()
		Expect(cl.Apply(ctx, obj, client.FieldOwner("foo"))).NotTo(HaveOccurred())

		Expect(obj.DeletionTimestamp).To(BeEquivalentTo(&now))
	})

	It("will silently ignore a deletionTimestamp update through SSA", func(ctx SpecContext) {
		now := metav1.Time{Time: time.Now().Round(time.Second)}
		obj := corev1applyconfigurations.
			ConfigMap("foo", "default").
			WithDeletionTimestamp(now).
			WithFinalizers("foo.bar").
			WithData(map[string]string{"some": "data"})

		cl := NewClientBuilder().Build()
		Expect(cl.Apply(ctx, obj, client.FieldOwner("foo"))).NotTo(HaveOccurred())
		Expect(obj.DeletionTimestamp).To(BeEquivalentTo(&now))

		later := metav1.Time{Time: now.Add(time.Second)}
		obj.DeletionTimestamp = &later
		Expect(cl.Apply(ctx, obj, client.FieldOwner("foo"))).NotTo(HaveOccurred())
		Expect(*obj.DeletionTimestamp).To(BeEquivalentTo(now))
	})

	It("will error out if an object with invalid managedFields is added", func(ctx SpecContext) {
		fieldV1Map := map[string]any{
			"f:metadata": map[string]any{
				"f:name":        map[string]any{},
				"f:labels":      map[string]any{},
				"f:annotations": map[string]any{},
				"f:finalizers":  map[string]any{},
			},
		}
		fieldV1, err := json.Marshal(fieldV1Map)
		Expect(err).NotTo(HaveOccurred())

		obj := &corev1.ConfigMap{
			Name:      "cm-1",
			Namespace: "default",
			ManagedFields: []metav1.ManagedFieldsEntry{{
				Manager:    "my-manager",
				Operation:  metav1.ManagedFieldsOperationUpdate,
				FieldsType: "FieldsV1",
				FieldsV1:   metav1.NewFieldsV1(string(fieldV1)),
			}}}

		Expect(func() {
			NewClientBuilder().WithObjects(obj).Build()
		}).To(PanicWith(MatchError(ContainSubstring("invalid managedFields"))))
	})

	It("allows adding an object with managedFields", func(ctx SpecContext) {
		fieldV1Map := map[string]any{
			"f:metadata": map[string]any{
				"f:name":        map[string]any{},
				"f:labels":      map[string]any{},
				"f:annotations": map[string]any{},
				"f:finalizers":  map[string]any{},
			},
		}
		fieldV1, err := json.Marshal(fieldV1Map)
		Expect(err).NotTo(HaveOccurred())

		obj := &corev1.ConfigMap{
			Name:      "cm-1",
			Namespace: "default",
			ManagedFields: []metav1.ManagedFieldsEntry{{
				Manager:    "my-manager",
				Operation:  metav1.ManagedFieldsOperationUpdate,
				FieldsType: "FieldsV1",
				FieldsV1:   metav1.NewFieldsV1(string(fieldV1)),
				APIVersion: "v1",
			}}}

		NewClientBuilder().WithObjects(obj).Build()
	})

	It("allows adding an object with invalid managedFields when not using the FieldManagedObjectTracker", func(ctx SpecContext) {
		fieldV1Map := map[string]any{
			"f:metadata": map[string]any{
				"f:name":        map[string]any{},
				"f:labels":      map[string]any{},
				"f:annotations": map[string]any{},
				"f:finalizers":  map[string]any{},
			},
		}
		fieldV1, err := json.Marshal(fieldV1Map)
		Expect(err).NotTo(HaveOccurred())

		obj := &corev1.ConfigMap{
			Name:      "cm-1",
			Namespace: "default",
			ManagedFields: []metav1.ManagedFieldsEntry{{
				Manager:    "my-manager",
				Operation:  metav1.ManagedFieldsOperationUpdate,
				FieldsType: "FieldsV1",
				FieldsV1:   metav1.NewFieldsV1(string(fieldV1)),
			}}}

		NewClientBuilder().
			WithObjectTracker(testing.NewObjectTracker(
				clientgoscheme.Scheme,
				serializer.NewCodecFactory(clientgoscheme.Scheme).UniversalDecoder(),
			)).
			WithObjects(obj).
			Build()
	})

	scalableObjs := []client.Object{
		&appsv1.Deployment{
			Name: "foo",
			Spec: appsv1.DeploymentSpec{
				Replicas: new(int32(2)),
			},
		},
		&appsv1.ReplicaSet{
			Name: "foo",
			Spec: appsv1.ReplicaSetSpec{
				Replicas: new(int32(2)),
			},
		},
		&corev1.ReplicationController{
			Name: "foo",
			Spec: corev1.ReplicationControllerSpec{
				Replicas: new(int32(2)),
			},
		},
		&appsv1.StatefulSet{
			Name: "foo",
			Spec: appsv1.StatefulSetSpec{
				Replicas: new(int32(2)),
			},
		},
	}
	for _, obj := range scalableObjs {
		It(fmt.Sprintf("should be able to Get scale subresources for resource %T", obj), func(ctx SpecContext) {
			cl := NewClientBuilder().WithObjects(obj).Build()

			scaleActual := &autoscalingv1.Scale{}
			Expect(cl.SubResource(subResourceScale).Get(ctx, obj, scaleActual)).NotTo(HaveOccurred())

			scaleExpected := &autoscalingv1.Scale{
				Name:            obj.GetName(),
				UID:             obj.GetUID(),
				ResourceVersion: obj.GetResourceVersion(),
				Spec: autoscalingv1.ScaleSpec{
					Replicas: 2,
				},
			}
			Expect(cmp.Diff(scaleExpected, scaleActual)).To(BeEmpty())
		})

		It(fmt.Sprintf("should be able to Update scale subresources for resource %T", obj), func(ctx SpecContext) {
			cl := NewClientBuilder().WithObjects(obj).Build()

			scaleExpected := &autoscalingv1.Scale{Spec: autoscalingv1.ScaleSpec{Replicas: 3}}
			Expect(cl.SubResource(subResourceScale).Update(ctx, obj, client.WithSubResourceBody(scaleExpected))).NotTo(HaveOccurred())

			objActual := obj.DeepCopyObject().(client.Object)
			Expect(cl.Get(ctx, client.ObjectKeyFromObject(objActual), objActual)).To(Succeed())

			objExpected := obj.DeepCopyObject().(client.Object)
			switch expected := objExpected.(type) {
			case *appsv1.Deployment:
				expected.ResourceVersion = objActual.GetResourceVersion()
				expected.Spec.Replicas = new(int32(3))
			case *appsv1.ReplicaSet:
				expected.ResourceVersion = objActual.GetResourceVersion()
				expected.Spec.Replicas = new(int32(3))
			case *corev1.ReplicationController:
				expected.ResourceVersion = objActual.GetResourceVersion()
				expected.Spec.Replicas = new(int32(3))
			case *appsv1.StatefulSet:
				expected.ResourceVersion = objActual.GetResourceVersion()
				expected.Spec.Replicas = new(int32(3))
			}
			Expect(cmp.Diff(objExpected, objActual)).To(BeEmpty())

			scaleActual := &autoscalingv1.Scale{}
			Expect(cl.SubResource(subResourceScale).Get(ctx, obj, scaleActual)).NotTo(HaveOccurred())

			// When we called Update, these were derived but we need them now to compare.
			scaleExpected.Name = scaleActual.Name
			scaleExpected.ResourceVersion = scaleActual.ResourceVersion
			Expect(cmp.Diff(scaleExpected, scaleActual)).To(BeEmpty())
		})

		It(fmt.Sprintf("should be able to Apply scale subresources for resource %T", obj), func(ctx SpecContext) {
			cl := NewClientBuilder().WithObjects(obj).Build()

			scale := autoscalingv1applyconfigurations.Scale().
				WithSpec(autoscalingv1applyconfigurations.ScaleSpec().WithReplicas(3))
			Expect(cl.SubResource(subResourceScale).Apply(ctx,
				applyConfigurationFor(cl, obj),
				client.FieldOwner("test"),
				&client.SubResourceApplyOptions{
					SubResourceBody: scale,
				},
			)).To(Succeed())

			objActual := obj.DeepCopyObject().(client.Object)
			Expect(cl.Get(ctx, client.ObjectKeyFromObject(objActual), objActual)).To(Succeed())

			objExpected := obj.DeepCopyObject().(client.Object)
			switch expected := objExpected.(type) {
			case *appsv1.Deployment:
				expected.ResourceVersion = objActual.GetResourceVersion()
				expected.Spec.Replicas = new(int32(3))
			case *appsv1.ReplicaSet:
				expected.ResourceVersion = objActual.GetResourceVersion()
				expected.Spec.Replicas = new(int32(3))
			case *corev1.ReplicationController:
				expected.ResourceVersion = objActual.GetResourceVersion()
				expected.Spec.Replicas = new(int32(3))
			case *appsv1.StatefulSet:
				expected.ResourceVersion = objActual.GetResourceVersion()
				expected.Spec.Replicas = new(int32(3))
			}
			Expect(cmp.Diff(objExpected, objActual)).To(BeEmpty())

			scaleActual := &autoscalingv1.Scale{}
			Expect(cl.SubResource(subResourceScale).Get(ctx, obj, scaleActual)).NotTo(HaveOccurred())
			Expect(scaleActual.Spec.Replicas).To(Equal(int32(3)))
		})
	}
})

func deploymentFromApplyConfiguration(ac *appsv1applyconfigurations.DeploymentApplyConfiguration) *appsv1.Deployment {
	serialized, err := json.Marshal(ac)
	Expect(err).NotTo(HaveOccurred())

	var dep appsv1.Deployment
	Expect(json.Unmarshal(serialized, &dep)).To(Succeed())

	// ApplyConfigurations always have TypeMeta set as they do not support using the scheme
	// to retrieve gvk.
	dep.TypeMeta = metav1.TypeMeta{}

	return &dep
}

func applyConfigurationFor(cl client.Client, obj client.Object) runtime.ApplyConfiguration {
	gvk, err := cl.GroupVersionKindFor(obj)
	Expect(err).NotTo(HaveOccurred())

	u := &unstructured.Unstructured{}
	u.SetGroupVersionKind(gvk)
	u.SetName(obj.GetName())
	u.SetNamespace(obj.GetNamespace())

	return client.ApplyConfigurationFromUnstructured(u)
}

type Schemaless map[string]any

type WithSchemalessSpec struct {
	metav1.TypeMeta   `json:",inline"`
	metav1.ObjectMeta `json:"metadata,omitempty"`

	Spec Schemaless `json:"spec,omitempty"`
}

func (t *WithSchemalessSpec) DeepCopy() *WithSchemalessSpec {
	w := &WithSchemalessSpec{
		ObjectMeta: *t.ObjectMeta.DeepCopy(),
	}
	w.TypeMeta = metav1.TypeMeta{
		APIVersion: t.APIVersion,
		Kind:       t.Kind,
	}
	t.Spec.DeepCopyInto(&w.Spec)

	return w
}

func (t *WithSchemalessSpec) DeepCopyObject() runtime.Object {
	return t.DeepCopy()
}

// DeepCopyInto is an autogenerated deepcopy function, copying the receiver, writing into out. in must be non-nil.
func (in *Schemaless) DeepCopyInto(out *Schemaless) {
	if *in != nil {
		*out = make(Schemaless, len(*in))
		for key := range *in {
			(*out)[key] = (*in)[key]
		}
	}
}

// DeepCopy copies the receiver, creating a new Schemaless.
func (in *Schemaless) DeepCopy() *Schemaless {
	if in == nil {
		return nil
	}
	out := new(Schemaless)
	in.DeepCopyInto(out)
	return out
}

var _ = Describe("Fake client builder", func() {
	It("panics when an index with the same name and GroupVersionKind is registered twice", func(ctx SpecContext) {
		// We need any realistic GroupVersionKind, the choice of apps/v1 Deployment is arbitrary.
		cb := NewClientBuilder().WithIndex(&appsv1.Deployment{},
			"test-name",
			func(client.Object) []string { return nil })

		Expect(func() {
			cb.WithIndex(&appsv1.Deployment{},
				"test-name",
				func(client.Object) []string { return []string{"foo"} })
		}).To(Panic())
	})

	It("should wrap the fake client with an interceptor when WithInterceptorFuncs is called", func(ctx SpecContext) {
		var called bool
		cli := NewClientBuilder().WithInterceptorFuncs(interceptor.Funcs{
			Get: func(ctx context.Context, client client.WithWatch, key client.ObjectKey, obj client.Object, opts ...client.GetOption) error {
				called = true
				return nil
			},
		}).Build()
		err := cli.Get(ctx, client.ObjectKey{}, &corev1.Pod{})
		Expect(err).NotTo(HaveOccurred())
		Expect(called).To(BeTrue())
	})

	It("supports AddIndex when the client is wrapped with an interceptor", func(ctx SpecContext) {
		cli := NewClientBuilder().WithInterceptorFuncs(interceptor.Funcs{}).Build()

		err := AddIndex(cli, &appsv1.Deployment{}, "metadata.name", func(obj client.Object) []string {
			return []string{obj.GetName()}
		})
		Expect(err).NotTo(HaveOccurred())
	})

	It("should panic when calling build more than once", func() {
		cb := NewClientBuilder()
		anotherCb := cb
		cb.Build()
		Expect(func() {
			anotherCb.Build()
		}).To(Panic())
	})
})

type EmbeddedPointerStructCRD struct {
	metav1.TypeMeta   `json:",inline"`
	metav1.ObjectMeta `json:"metadata,omitzero"`
	*EmbededField     `json:",inline"`
}

type EmbededField struct {
	AnInt int `json:"anInt"`
}

func (in *EmbeddedPointerStructCRD) DeepCopyObject() runtime.Object {
	s, err := json.Marshal(in)
	if err != nil {
		panic(err)
	}
	var out EmbeddedPointerStructCRD
	if err := json.Unmarshal(s, &out); err != nil {
		panic(err)
	}

	return &out
}

var chaosPodGV = schema.GroupVersion{Group: "chaosapps.metamagical.io", Version: "v1"}

func addChaosPodToScheme(scheme *runtime.Scheme) {
	scheme.AddKnownTypes(chaosPodGV, &ChaosPod{})
	metav1.AddToGroupVersion(scheme, chaosPodGV)
}

// ChaosPod is a custom resource type used for testing SSA apply operations
// on custom resources with status subresources.
type ChaosPod struct {
	metav1.TypeMeta   `json:",inline"`
	metav1.ObjectMeta `json:"metadata,omitempty"`

	Spec   ChaosPodSpec   `json:"spec,omitempty"`
	Status ChaosPodStatus `json:"status,omitempty"`
}

// ChaosPodSpec defines the spec for ChaosPod
type ChaosPodSpec struct {
	Image string `json:"image,omitempty"`
}

// ChaosPodStatus defines the status for ChaosPod
type ChaosPodStatus struct {
	Phase string `json:"phase,omitempty"`
}

func (in *ChaosPod) DeepCopyObject() runtime.Object {
	if in == nil {
		return nil
	}
	out := &ChaosPod{}
	out.TypeMeta = in.TypeMeta
	out.ObjectMeta = *in.ObjectMeta.DeepCopy()
	out.Spec = in.Spec
	out.Status = in.Status
	return out
}

// ChaosPodList is the list type for ChaosPod.
type ChaosPodList struct {
	metav1.TypeMeta `json:",inline"`
	metav1.ListMeta `json:"metadata,omitempty"`

	Items []ChaosPod `json:"items"`
}

func (in *ChaosPodList) DeepCopyObject() runtime.Object {
	if in == nil {
		return nil
	}
	out := &ChaosPodList{TypeMeta: in.TypeMeta}
	in.ListMeta.DeepCopyInto(&out.ListMeta)
	out.Items = make([]ChaosPod, len(in.Items))
	for i := range in.Items {
		out.Items[i] = *in.Items[i].DeepCopyObject().(*ChaosPod)
	}
	return out
}
