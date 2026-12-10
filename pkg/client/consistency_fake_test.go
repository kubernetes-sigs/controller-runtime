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

package client_test

import (
	"context"
	"encoding/json"
	"errors"
	"strconv"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	. "github.com/onsi/gomega"
	appsv1 "k8s.io/api/apps/v1"
	autoscalingv1 "k8s.io/api/autoscaling/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	apimeta "k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/types"
	appsv1applyconfigurations "k8s.io/client-go/applyconfigurations/apps/v1"
	toolscache "k8s.io/client-go/tools/cache"
	"k8s.io/utils/ptr"

	"sigs.k8s.io/controller-runtime/pkg/cache/cacheapi"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"
	"sigs.k8s.io/controller-runtime/pkg/client/internal/writebarrier"
)

type subResourceBodyRepresentation struct {
	name      string
	newObject func(namespace, name string) client.Object
	newList   func() client.ObjectList
}

func newSubResourceBodyRepresentations() []subResourceBodyRepresentation {
	return []subResourceBodyRepresentation{{
		name: "typed",
		newObject: func(namespace, name string) client.Object {
			return &appsv1.Deployment{ObjectMeta: metav1.ObjectMeta{Namespace: namespace, Name: name}}
		},
		newList: func() client.ObjectList { return &appsv1.DeploymentList{} },
	}, {
		name: "unstructured",
		newObject: func(namespace, name string) client.Object {
			obj := &unstructured.Unstructured{}
			obj.SetGroupVersionKind(appsv1.SchemeGroupVersion.WithKind("Deployment"))
			obj.SetNamespace(namespace)
			obj.SetName(name)
			return obj
		},
		newList: func() client.ObjectList {
			list := &unstructured.UnstructuredList{}
			list.SetGroupVersionKind(appsv1.SchemeGroupVersion.WithKind("DeploymentList"))
			return list
		},
	}}
}

func subResourceBodyReplicas(obj client.Object, field string) (int64, error) {
	switch obj := obj.(type) {
	case *appsv1.Deployment:
		if field == "spec" {
			return int64(ptr.Deref(obj.Spec.Replicas, 0)), nil
		}
		return int64(obj.Status.Replicas), nil
	case *unstructured.Unstructured:
		replicas, found, err := unstructured.NestedInt64(obj.Object, field, "replicas")
		if err != nil || !found {
			return 0, errors.New("replicas not found")
		}
		return replicas, nil
	default:
		return 0, errors.New("unsupported object type")
	}
}

// TestConsistentFakeClient uses a callback on the start of a write operation
// to start a read operation, then validates the read operation observes the write.
// It uses a fake cache with a fixed ten seconds delay in synctest, to avoid having to
// wait ten seconds of wallclock time.
//
// It tests the cross product of all write operations and get and list.
func TestConsistentFakeClient(t *testing.T) {
	t.Parallel()

	const namespace = "default"

	deployment := func() *appsv1.Deployment {
		return &appsv1.Deployment{
			Name: "test", Namespace: namespace, UID: "test-uid",
		}
	}

	deploymentWithFinalizer := func() *appsv1.Deployment {
		d := deployment()
		d.SetFinalizers([]string{"test.io/finalizer"})
		return d
	}

	resourceVersion := func(g *WithT, rv string) int64 {
		parsed, err := strconv.ParseInt(rv, 10, 64)
		g.Expect(err).NotTo(HaveOccurred(), "failed to parse resource version %q", rv)
		return parsed
	}

	create := func(ctx context.Context, c client.Client, g *WithT) int64 {
		d := deployment()
		g.Expect(c.Create(ctx, d)).To(Succeed())
		return resourceVersion(g, d.GetResourceVersion())
	}
	update := func(ctx context.Context, c client.Client, g *WithT) int64 {
		d := deployment()
		g.Expect(c.Get(ctx, client.ObjectKeyFromObject(d), d)).To(Succeed())
		d.SetLabels(map[string]string{"updated": "true"})
		g.Expect(c.Update(ctx, d)).To(Succeed())
		return resourceVersion(g, d.GetResourceVersion())
	}
	patch := func(ctx context.Context, c client.Client, g *WithT) int64 {
		d := deployment()
		patch := client.MergeFrom(d.DeepCopyObject().(client.Object))
		d.SetLabels(map[string]string{"patched": "true"})
		g.Expect(c.Patch(ctx, d, patch)).To(Succeed())
		return resourceVersion(g, d.GetResourceVersion())
	}
	apply := func(ctx context.Context, c client.Client, g *WithT) int64 {
		ac := appsv1applyconfigurations.Deployment(deployment().GetName(), namespace).
			WithLabels(map[string]string{"applied": "true"})
		g.Expect(c.Apply(ctx, ac, client.FieldOwner("test"))).To(Succeed())
		return resourceVersion(g, ptr.Deref(ac.ResourceVersion, ""))
	}
	deleteObject := func(ctx context.Context, c client.Client, g *WithT) int64 {
		d := deployment()
		g.Expect(c.Delete(ctx, d)).To(Succeed())
		if err := c.Get(ctx, client.ObjectKeyFromObject(d), d); err != nil {
			g.Expect(apierrors.IsNotFound(err)).To(BeTrue(), "expected a NotFound error, got %v", err)
			return 0
		}
		return resourceVersion(g, d.GetResourceVersion())
	}
	deleteObjectWithoutUID := func(ctx context.Context, c client.Client, g *WithT) int64 {
		d := deployment()
		d.SetUID("")
		g.Expect(c.Delete(ctx, d)).To(Succeed())
		return 0
	}
	deleteObjectWithUIDPrecondition := func(ctx context.Context, c client.Client, g *WithT) int64 {
		d := deployment()
		uid := d.GetUID()
		d.SetUID("")
		g.Expect(c.Delete(ctx, d, client.Preconditions{UID: &uid})).To(Succeed())
		return 0
	}
	updateStatus := func(ctx context.Context, c client.Client, g *WithT) int64 {
		d := deployment()
		g.Expect(c.Get(ctx, client.ObjectKeyFromObject(d), d)).To(Succeed())
		d.Status.Replicas = 5
		g.Expect(c.Status().Update(ctx, d)).To(Succeed())
		return resourceVersion(g, d.GetResourceVersion())
	}
	patchStatus := func(ctx context.Context, c client.Client, g *WithT) int64 {
		d := deployment()
		patch := client.MergeFrom(d.DeepCopyObject().(client.Object))
		d.Status.Replicas = 6
		g.Expect(c.Status().Patch(ctx, d, patch)).To(Succeed())
		return resourceVersion(g, d.GetResourceVersion())
	}
	applyStatus := func(ctx context.Context, c client.Client, g *WithT) int64 {
		ac := appsv1applyconfigurations.Deployment("test", namespace).
			WithStatus(appsv1applyconfigurations.DeploymentStatus().WithReplicas(7))
		g.Expect(c.Status().Apply(ctx, ac, client.FieldOwner("test"))).To(Succeed())
		return resourceVersion(g, ptr.Deref(ac.ResourceVersion, ""))
	}
	updateScale := func(ctx context.Context, c client.Client, g *WithT) int64 {
		d := deployment()
		scale := &autoscalingv1.Scale{Spec: autoscalingv1.ScaleSpec{Replicas: 8}}
		g.Expect(c.SubResource("scale").Update(ctx, d, client.WithSubResourceBody(scale))).To(Succeed())
		return resourceVersion(g, scale.GetResourceVersion())
	}

	get := func(ctx context.Context, c client.Client, g *WithT, writtenRV <-chan int64) {
		result := deployment()
		g.Expect(c.Get(ctx, client.ObjectKeyFromObject(result), result)).To(Succeed())
		g.Expect(resourceVersion(g, result.GetResourceVersion())).To(BeNumerically(">=", <-writtenRV))
	}
	list := func(ctx context.Context, c client.Client, g *WithT, writtenRV <-chan int64) {
		result := &appsv1.DeploymentList{}
		g.Expect(c.List(ctx, result)).To(Succeed())
		g.Expect(result.Items).To(HaveLen(1))
		g.Expect(resourceVersion(g, result.Items[0].GetResourceVersion())).To(BeNumerically(">=", <-writtenRV))
	}
	getDeleted := func(ctx context.Context, c client.Client, g *WithT, _ <-chan int64) {
		d := deployment()
		err := c.Get(ctx, client.ObjectKeyFromObject(d), d)
		g.Expect(apierrors.IsNotFound(err)).To(BeTrue(), "expected a NotFound error, got %v", err)
	}
	listDeleted := func(ctx context.Context, c client.Client, g *WithT, _ <-chan int64) {
		result := &appsv1.DeploymentList{}
		g.Expect(c.List(ctx, result)).To(Succeed())
		g.Expect(result.Items).To(BeEmpty())
	}
	getTerminating := func(ctx context.Context, c client.Client, g *WithT, writtenRV <-chan int64) {
		result := deployment()
		g.Expect(c.Get(ctx, client.ObjectKeyFromObject(result), result)).To(Succeed())
		g.Expect(result.GetDeletionTimestamp()).ToNot(BeNil(), "expected the deletionTimestamp to be set")
		g.Expect(result.GetFinalizers()).To(ConsistOf("test.io/finalizer"))
		g.Expect(resourceVersion(g, result.GetResourceVersion())).To(BeNumerically(">=", <-writtenRV))
	}
	listTerminating := func(ctx context.Context, c client.Client, g *WithT, writtenRV <-chan int64) {
		result := &appsv1.DeploymentList{}
		g.Expect(c.List(ctx, result)).To(Succeed())
		g.Expect(result.Items).To(HaveLen(1))
		g.Expect(result.Items[0].GetDeletionTimestamp()).ToNot(BeNil(), "expected the deletionTimestamp to be set")
		g.Expect(result.Items[0].GetFinalizers()).To(ConsistOf("test.io/finalizer"))
		g.Expect(resourceVersion(g, result.Items[0].GetResourceVersion())).To(BeNumerically(">=", <-writtenRV))
	}

	testCases := []struct {
		name            string
		maybeInitObject func() *appsv1.Deployment
		write           func(ctx context.Context, client client.Client, g *WithT) int64
		read            func(ctx context.Context, client client.Client, g *WithT, writtenRV <-chan int64)
	}{
		{
			name:  "Get after Create",
			write: create,
			read:  get,
		},
		{
			name:  "List after Create",
			write: create,
			read:  list,
		},
		{
			name:            "Get after Update",
			maybeInitObject: deployment,
			write:           update,
			read:            get,
		},
		{
			name:            "List after Update",
			maybeInitObject: deployment,
			write:           update,
			read:            list,
		},
		{
			name:            "Get after Patch",
			maybeInitObject: deployment,
			write:           patch,
			read:            get,
		},
		{
			name:            "List after Patch",
			maybeInitObject: deployment,
			write:           patch,
			read:            list,
		},
		{
			name:  "Get after Apply",
			write: apply,
			read:  get,
		},
		{
			name:  "List after Apply",
			write: apply,
			read:  list,
		},
		{
			name:            "Get after Delete",
			maybeInitObject: deployment,
			write:           deleteObject,
			read:            getDeleted,
		},
		{
			name:            "List after Delete",
			maybeInitObject: deployment,
			write:           deleteObject,
			read:            listDeleted,
		},
		{
			name:            "Get after Delete of an object without uid",
			maybeInitObject: deployment,
			write:           deleteObjectWithoutUID,
			read:            getDeleted,
		},
		{
			name:            "List after Delete of an object without uid",
			maybeInitObject: deployment,
			write:           deleteObjectWithoutUID,
			read:            listDeleted,
		},
		{
			name:            "Get after Delete of an object whose uid is only in the preconditions",
			maybeInitObject: deployment,
			write:           deleteObjectWithUIDPrecondition,
			read:            getDeleted,
		},
		{
			name:            "List after Delete of an object whose uid is only in the preconditions",
			maybeInitObject: deployment,
			write:           deleteObjectWithUIDPrecondition,
			read:            listDeleted,
		},
		{
			name:            "Get after Delete of an object with finalizers",
			maybeInitObject: deploymentWithFinalizer,
			write:           deleteObject,
			read:            getTerminating,
		},
		{
			name:            "List after Delete of an object with finalizers",
			maybeInitObject: deploymentWithFinalizer,
			write:           deleteObject,
			read:            listTerminating,
		},
		{
			name:            "Get after status Update",
			maybeInitObject: deployment,
			write:           updateStatus,
			read:            get,
		},
		{
			name:            "List after status Update",
			maybeInitObject: deployment,
			write:           updateStatus,
			read:            list,
		},
		{
			name:            "Get after status Patch",
			maybeInitObject: deployment,
			write:           patchStatus,
			read:            get,
		},
		{
			name:            "List after status Patch",
			maybeInitObject: deployment,
			write:           patchStatus,
			read:            list,
		},
		{
			name:            "Get after status Apply",
			maybeInitObject: deployment,
			write:           applyStatus,
			read:            get,
		},
		{
			name:            "List after status Apply",
			maybeInitObject: deployment,
			write:           applyStatus,
			read:            list,
		},
		{
			name:            "Get after scale Update",
			maybeInitObject: deployment,
			write:           updateScale,
			read:            get,
		},
		{
			name:            "List after scale Update",
			maybeInitObject: deployment,
			write:           updateScale,
			read:            list,
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			synctest.Test(t, func(t *testing.T) {
				g := NewWithT(t)
				barrier := keyWriteBarrierWithBeginCallback{WriteBarrier: writebarrier.NewWriteBarrier()}

				var initObjects []client.Object
				if tc.maybeInitObject != nil {
					initObjects = []client.Object{tc.maybeInitObject()}
				}
				c := newConsistentFakeClient(t, &barrier, initObjects...)
				synctest.Wait() // wait for cache start to finish

				writtenRV := make(chan int64, 1)
				callBackFinished := make(chan struct{})
				barrier.beginCallback = sync.OnceFunc(func() {
					// Must happen in a goroutine otherwise we deadlock, as we are waiting for the write to finish while
					// blocking it from starting.
					go func() {
						defer close(callBackFinished)

						tc.read(t.Context(), c, g, writtenRV)
					}()
				})
				writtenRV <- tc.write(t.Context(), c, g)

				<-callBackFinished
			})
		})
	}
}

func TestConsistentFakeClientSubResourceBodyResourceVersion(t *testing.T) {
	t.Parallel()

	const namespace = "default"
	representations := newSubResourceBodyRepresentations()
	typed, unstructuredRepresentation := representations[0], representations[1]

	updateScale := func(ctx context.Context, c client.Client, g *WithT, parent client.Object) string {
		parentRV := parent.GetResourceVersion()
		scale := &autoscalingv1.Scale{Spec: autoscalingv1.ScaleSpec{Replicas: 8}}
		g.Expect(c.SubResource("scale").Update(ctx, parent, client.WithSubResourceBody(scale))).To(Succeed())
		g.Expect(parent.GetResourceVersion()).To(Equal(parentRV))
		return scale.GetResourceVersion()
	}
	patchScale := func(ctx context.Context, c client.Client, g *WithT, parent client.Object) string {
		parentRV := parent.GetResourceVersion()
		patch := client.MergeFrom(&autoscalingv1.Scale{})
		scale := &autoscalingv1.Scale{Spec: autoscalingv1.ScaleSpec{Replicas: 8}}
		g.Expect(c.SubResource("scale").Patch(ctx, parent, patch, client.WithSubResourceBody(scale))).To(Succeed())
		g.Expect(parent.GetResourceVersion()).To(Equal(parentRV))
		return scale.GetResourceVersion()
	}
	patchStatus := func(ctx context.Context, c client.Client, g *WithT, parent client.Object) string {
		parentRV := parent.GetResourceVersion()
		body := typed.newObject(namespace, "test").(*appsv1.Deployment)
		patch := client.MergeFrom(body.DeepCopyObject().(client.Object))
		body.Status.Replicas = 9
		g.Expect(c.Status().Patch(ctx, parent, patch, client.WithSubResourceBody(body))).To(Succeed())
		g.Expect(parent.GetResourceVersion()).To(Equal(parentRV))
		return body.GetResourceVersion()
	}
	updateStatus := func(ctx context.Context, c client.Client, g *WithT, parent client.Object) string {
		parent.(*appsv1.Deployment).Status.Replicas = 6
		g.Expect(c.Status().Update(ctx, parent)).To(Succeed())
		return parent.GetResourceVersion()
	}

	assertObject := func(g *WithT, obj client.Object, writtenRV, field string, expected int64) {
		g.Expect(obj.GetResourceVersion()).To(Equal(writtenRV))
		replicas, err := subResourceBodyReplicas(obj, field)
		g.Expect(err).NotTo(HaveOccurred())
		g.Expect(replicas).To(Equal(expected))
	}
	type readFunc func(ctx context.Context, c client.Client, g *WithT, repr subResourceBodyRepresentation, writtenRV, field string, expected int64)
	get := func(ctx context.Context, c client.Client, g *WithT, repr subResourceBodyRepresentation, writtenRV, field string, expected int64) {
		start := time.Now()
		got := repr.newObject(namespace, "test")
		g.Expect(c.Get(ctx, client.ObjectKeyFromObject(got), got)).To(Succeed())
		g.Expect(time.Since(start)).To(Equal(watchDelay), "the read should wait for the cache to observe the body's resource version")
		assertObject(g, got, writtenRV, field, expected)
	}
	list := func(ctx context.Context, c client.Client, g *WithT, repr subResourceBodyRepresentation, writtenRV, field string, expected int64) {
		start := time.Now()
		result := repr.newList()
		g.Expect(c.List(ctx, result, client.InNamespace(namespace))).To(Succeed())
		g.Expect(time.Since(start)).To(Equal(watchDelay), "the read should wait for the cache to observe the body's resource version")
		items, err := apimeta.ExtractList(result)
		g.Expect(err).NotTo(HaveOccurred())
		g.Expect(items).To(HaveLen(1))
		assertObject(g, items[0].(client.Object), writtenRV, field, expected)
	}

	testCases := []struct {
		name           string
		representation subResourceBodyRepresentation
		staleParent    bool
		write          func(ctx context.Context, c client.Client, g *WithT, parent client.Object) string
		read           readFunc
		field          string
		replicas       int64
	}{
		{name: "scale Update with empty parent RV then Get", representation: typed, write: updateScale, read: get, field: "spec", replicas: 8},
		{name: "scale Update with stale parent RV then Get", representation: typed, staleParent: true, write: updateScale, read: get, field: "spec", replicas: 8},
		{name: "status Patch with body and empty parent RV then Get", representation: typed, write: patchStatus, read: get, field: "status", replicas: 9},
		{name: "status Patch with body and stale parent RV then Get", representation: typed, staleParent: true, write: patchStatus, read: get, field: "status", replicas: 9},
		{name: "status Update without body and stale parent RV then Get", representation: typed, staleParent: true, write: updateStatus, read: get, field: "status", replicas: 6},
		{name: "scale Update with empty parent RV then Get", representation: unstructuredRepresentation, write: updateScale, read: get, field: "spec", replicas: 8},
		{name: "scale Update with empty parent RV then List", representation: unstructuredRepresentation, write: updateScale, read: list, field: "spec", replicas: 8},
		{name: "scale Update with stale parent RV then Get", representation: unstructuredRepresentation, staleParent: true, write: updateScale, read: get, field: "spec", replicas: 8},
		{name: "scale Update with stale parent RV then List", representation: unstructuredRepresentation, staleParent: true, write: updateScale, read: list, field: "spec", replicas: 8},
		{name: "scale Patch with empty parent RV then Get", representation: unstructuredRepresentation, write: patchScale, read: get, field: "spec", replicas: 8},
		{name: "scale Patch with empty parent RV then List", representation: unstructuredRepresentation, write: patchScale, read: list, field: "spec", replicas: 8},
		{name: "scale Patch with stale parent RV then Get", representation: unstructuredRepresentation, staleParent: true, write: patchScale, read: get, field: "spec", replicas: 8},
		{name: "scale Patch with stale parent RV then List", representation: unstructuredRepresentation, staleParent: true, write: patchScale, read: list, field: "spec", replicas: 8},
	}

	for _, tc := range testCases {
		t.Run(tc.representation.name+"/"+tc.name, func(t *testing.T) {
			t.Parallel()
			synctest.Test(t, func(t *testing.T) {
				g := NewWithT(t)
				ctx := t.Context()

				c := newConsistentFakeClient(t, writebarrier.NewWriteBarrier(), typed.newObject(namespace, "test"))
				synctest.Wait() // wait for cache start to finish

				parent := tc.representation.newObject(namespace, "test")
				if tc.staleParent {
					// Observe an older RV so a stale RV source would return without waiting.
					g.Expect(c.Get(ctx, client.ObjectKeyFromObject(parent), parent)).To(Succeed())
					parent.SetLabels(map[string]string{"observed": "true"})
					g.Expect(c.Update(ctx, parent)).To(Succeed())
					time.Sleep(watchDelay)
					synctest.Wait()
					g.Expect(c.Get(ctx, client.ObjectKeyFromObject(parent), parent)).To(Succeed())
				}

				writtenRV := tc.write(ctx, c, g, parent)
				g.Expect(writtenRV).NotTo(BeEmpty())
				tc.read(ctx, c, g, tc.representation, writtenRV, tc.field, tc.replicas)
			})
		})
	}
}

func TestConsistentFakeClientMetadataSubResourcePatchResourceVersion(t *testing.T) {
	t.Parallel()

	const namespace = "default"
	gvk := appsv1.SchemeGroupVersion.WithKind("Deployment")

	deployment := func() *appsv1.Deployment {
		return &appsv1.Deployment{
			Name: "test", Namespace: namespace, UID: "test-uid",
		}
	}
	metadataObject := func() *metav1.PartialObjectMetadata {
		obj := &metav1.PartialObjectMetadata{}
		obj.SetGroupVersionKind(gvk)
		obj.SetNamespace(namespace)
		obj.SetName("test")
		return obj
	}

	synctest.Test(t, func(t *testing.T) {
		g := NewWithT(t)
		ctx := t.Context()

		fc := newFakeCache()
		baseClient := fake.NewClientBuilder().
			WithGlobalResourceVersionCounter().
			WithObjects(deployment()).
			WithInterceptorFuncs(fc.interceptorFuncs()).
			Build()
		subResource := &metadataPatchSubResourceClient{
			SubResourceClient: baseClient.SubResource("status"),
			client:            baseClient,
		}
		upstream := &metadataPatchUpstream{
			fakeConsistentClientUpstream: &fakeConsistentClientUpstream{Client: baseClient},
			subResource:                  subResource,
		}
		shouldBypassCache, err := client.NewCacheBypassFunc(upstream.Scheme(), upstream, nil, false)
		g.Expect(err).NotTo(HaveOccurred())
		c := client.NewConsistentClient(
			upstream,
			fc,
			func() writebarrier.WriteBarrier { return writebarrier.NewWriteBarrier() },
			shouldBypassCache,
		)
		synctest.Wait() // wait for cache start to finish

		// Register consistency handlers for both representations and observe an older RV.
		g.Expect(c.Get(ctx, client.ObjectKeyFromObject(deployment()), deployment())).To(Succeed())
		g.Expect(c.Get(ctx, client.ObjectKeyFromObject(metadataObject()), metadataObject())).To(Succeed())
		typed := deployment()
		g.Expect(c.Get(ctx, client.ObjectKeyFromObject(typed), typed)).To(Succeed())
		typed.SetLabels(map[string]string{"observed": "true"})
		g.Expect(c.Update(ctx, typed)).To(Succeed())
		time.Sleep(watchDelay)
		synctest.Wait()

		parent := metadataObject()
		g.Expect(c.Get(ctx, client.ObjectKeyFromObject(parent), parent)).To(Succeed())
		staleRV := parent.GetResourceVersion()
		body := metadataObject()
		body.SetResourceVersion(staleRV)

		patch := client.RawPatch(types.MergePatchType, []byte(`{}`))
		g.Expect(c.SubResource("status").Patch(ctx, parent, patch, client.WithSubResourceBody(body))).To(Succeed())

		newRV := subResource.lastWrittenRV
		g.Expect(newRV).NotTo(BeEmpty())
		g.Expect(newRV).NotTo(Equal(staleRV))
		g.Expect(parent.GetResourceVersion()).To(Equal(newRV), "the metadata client should write the response into the parent")
		g.Expect(body.GetResourceVersion()).To(Equal(staleRV), "the metadata client should not write the response into the body")

		start := time.Now()
		updated := metadataObject()
		g.Expect(c.Get(ctx, client.ObjectKeyFromObject(updated), updated)).To(Succeed())
		g.Expect(time.Since(start)).To(Equal(watchDelay), "the read should wait for the cache to observe the parent's resource version")
		g.Expect(updated.GetResourceVersion()).To(Equal(newRV))
	})
}

func TestConsistentFakeClientDisableReadYourWritesConsistency(t *testing.T) {
	t.Parallel()

	const namespace = "default"

	deployment := func() *appsv1.Deployment {
		return &appsv1.Deployment{
			Name: "test", Namespace: namespace, UID: "test-uid",
		}
	}

	get := func(ctx context.Context, c client.Client, g *WithT) {
		d := deployment()
		g.Expect(c.Get(ctx, client.ObjectKeyFromObject(d), d)).To(Succeed())
	}
	list := func(ctx context.Context, c client.Client, g *WithT) {
		g.Expect(c.List(ctx, &appsv1.DeploymentList{})).To(Succeed())
	}

	testCases := []struct {
		name            string
		maybeInitObject func() *appsv1.Deployment
		write           func(ctx context.Context, client client.Client, g *WithT)
		read            func(ctx context.Context, client client.Client, g *WithT)
	}{
		{
			name: "Get",
			write: func(ctx context.Context, c client.Client, g *WithT) {
				g.Expect(c.Create(ctx, deployment())).To(Succeed())
			},
			read: func(ctx context.Context, c client.Client, g *WithT) {
				d := deployment()
				g.Expect(c.Get(ctx, client.ObjectKeyFromObject(d), d, client.DisableReadYourWritesConsistency)).To(Succeed())
			},
		},
		{
			name: "List",
			write: func(ctx context.Context, c client.Client, g *WithT) {
				g.Expect(c.Create(ctx, deployment())).To(Succeed())
			},
			read: func(ctx context.Context, c client.Client, g *WithT) {
				g.Expect(c.List(ctx, &appsv1.DeploymentList{}, client.DisableReadYourWritesConsistency)).To(Succeed())
			},
		},
		{
			name: "Create",
			write: func(ctx context.Context, c client.Client, g *WithT) {
				g.Expect(c.Create(ctx, deployment(), client.DisableReadYourWritesConsistency)).To(Succeed())
			},
			read: get,
		},
		{
			name:            "Update",
			maybeInitObject: deployment,
			write: func(ctx context.Context, c client.Client, g *WithT) {
				d := deployment()
				d.SetLabels(map[string]string{"updated": "true"})
				g.Expect(c.Update(ctx, d, client.DisableReadYourWritesConsistency)).To(Succeed())
			},
			read: get,
		},
		{
			name:            "Patch",
			maybeInitObject: deployment,
			write: func(ctx context.Context, c client.Client, g *WithT) {
				d := deployment()
				patch := client.MergeFrom(d.DeepCopyObject().(client.Object))
				d.SetLabels(map[string]string{"patched": "true"})
				g.Expect(c.Patch(ctx, d, patch, client.DisableReadYourWritesConsistency)).To(Succeed())
			},
			read: get,
		},
		{
			name: "Apply",
			write: func(ctx context.Context, c client.Client, g *WithT) {
				ac := appsv1applyconfigurations.Deployment(deployment().GetName(), namespace).
					WithLabels(map[string]string{"applied": "true"})
				g.Expect(c.Apply(ctx, ac, client.FieldOwner("test"), client.DisableReadYourWritesConsistency)).To(Succeed())
			},
			read: get,
		},
		{
			name:            "Delete",
			maybeInitObject: deployment,
			write: func(ctx context.Context, c client.Client, g *WithT) {
				g.Expect(c.Delete(ctx, deployment(), client.DisableReadYourWritesConsistency)).To(Succeed())
			},
			read: list,
		},
		{
			name:            "Status Update",
			maybeInitObject: deployment,
			write: func(ctx context.Context, c client.Client, g *WithT) {
				d := deployment()
				d.Status.Replicas = 5
				g.Expect(c.Status().Update(ctx, d, client.DisableReadYourWritesConsistency)).To(Succeed())
			},
			read: get,
		},
		{
			name:            "Status Patch",
			maybeInitObject: deployment,
			write: func(ctx context.Context, c client.Client, g *WithT) {
				d := deployment()
				patch := client.MergeFrom(d.DeepCopyObject().(client.Object))
				d.Status.Replicas = 6
				g.Expect(c.Status().Patch(ctx, d, patch, client.DisableReadYourWritesConsistency)).To(Succeed())
			},
			read: get,
		},
		{
			name:            "Status Apply",
			maybeInitObject: deployment,
			write: func(ctx context.Context, c client.Client, g *WithT) {
				ac := appsv1applyconfigurations.Deployment(deployment().GetName(), namespace).
					WithStatus(appsv1applyconfigurations.DeploymentStatus().WithReplicas(7))
				g.Expect(c.Status().Apply(ctx, ac, client.FieldOwner("test"), client.DisableReadYourWritesConsistency)).To(Succeed())
			},
			read: get,
		},
		{
			name:            "Scale Update",
			maybeInitObject: deployment,
			write: func(ctx context.Context, c client.Client, g *WithT) {
				scale := &autoscalingv1.Scale{Spec: autoscalingv1.ScaleSpec{Replicas: 8}}
				g.Expect(c.SubResource("scale").Update(ctx, deployment(), client.WithSubResourceBody(scale), client.DisableReadYourWritesConsistency)).To(Succeed())
			},
			read: get,
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			synctest.Test(t, func(t *testing.T) {
				g := NewWithT(t)

				var initObjects []client.Object
				if tc.maybeInitObject != nil {
					initObjects = []client.Object{tc.maybeInitObject()}
				}
				c := newConsistentFakeClient(t, writebarrier.NewWriteBarrier(), initObjects...)
				synctest.Wait() // wait for cache start to finish

				tc.write(t.Context(), c, g)

				start := time.Now()
				tc.read(t.Context(), c, g)
				g.Expect(time.Since(start)).To(BeZero())

				// Let the pending cache event be delivered, the bubble can not
				// end while a goroutine in it is still blocked.
				time.Sleep(watchDelay)
			})
		})
	}
}

// TestConsistentFakeClientCacheBypass verifies that reads and writes for a GVK
// configured in CacheOptions.DisableFor never create an informer or wait on the cache.
func TestConsistentFakeClientCacheBypass(t *testing.T) {
	t.Parallel()

	const namespace = "default"

	deployment := func() *appsv1.Deployment {
		return &appsv1.Deployment{
			Name: "test", Namespace: namespace, UID: "test-uid",
		}
	}
	get := func(ctx context.Context, c client.Client, g *WithT) {
		d := deployment()
		g.Expect(c.Get(ctx, client.ObjectKeyFromObject(d), d)).To(Succeed())
	}
	getNotFound := func(ctx context.Context, c client.Client, g *WithT) {
		d := deployment()
		g.Expect(apierrors.IsNotFound(c.Get(ctx, client.ObjectKeyFromObject(d), d))).To(BeTrue())
	}
	list := func(items int) func(context.Context, client.Client, *WithT) {
		return func(ctx context.Context, c client.Client, g *WithT) {
			result := &appsv1.DeploymentList{}
			g.Expect(c.List(ctx, result)).To(Succeed())
			g.Expect(result.Items).To(HaveLen(items))
		}
	}
	create := func(ctx context.Context, c client.Client, g *WithT) {
		g.Expect(c.Create(ctx, deployment())).To(Succeed())
	}
	update := func(ctx context.Context, c client.Client, g *WithT) {
		d := deployment()
		g.Expect(c.Get(ctx, client.ObjectKeyFromObject(d), d)).To(Succeed())
		d.SetLabels(map[string]string{"updated": "true"})
		g.Expect(c.Update(ctx, d)).To(Succeed())
	}
	patch := func(ctx context.Context, c client.Client, g *WithT) {
		d := deployment()
		g.Expect(c.Get(ctx, client.ObjectKeyFromObject(d), d)).To(Succeed())
		patch := client.MergeFrom(d.DeepCopyObject().(client.Object))
		d.SetLabels(map[string]string{"patched": "true"})
		g.Expect(c.Patch(ctx, d, patch)).To(Succeed())
	}
	apply := func(ctx context.Context, c client.Client, g *WithT) {
		ac := appsv1applyconfigurations.Deployment(deployment().GetName(), namespace).
			WithLabels(map[string]string{"applied": "true"})
		g.Expect(c.Apply(ctx, ac, client.FieldOwner("test"))).To(Succeed())
	}
	deleteObject := func(ctx context.Context, c client.Client, g *WithT) {
		g.Expect(c.Delete(ctx, deployment())).To(Succeed())
	}
	updateStatus := func(ctx context.Context, c client.Client, g *WithT) {
		d := deployment()
		g.Expect(c.Get(ctx, client.ObjectKeyFromObject(d), d)).To(Succeed())
		d.Status.Replicas = 5
		g.Expect(c.Status().Update(ctx, d)).To(Succeed())
	}
	patchStatus := func(ctx context.Context, c client.Client, g *WithT) {
		d := deployment()
		g.Expect(c.Get(ctx, client.ObjectKeyFromObject(d), d)).To(Succeed())
		patch := client.MergeFrom(d.DeepCopyObject().(client.Object))
		d.Status.Replicas = 6
		g.Expect(c.Status().Patch(ctx, d, patch)).To(Succeed())
	}
	applyStatus := func(ctx context.Context, c client.Client, g *WithT) {
		ac := appsv1applyconfigurations.Deployment(deployment().GetName(), namespace).
			WithStatus(appsv1applyconfigurations.DeploymentStatus().WithReplicas(7))
		g.Expect(c.Status().Apply(ctx, ac, client.FieldOwner("test"))).To(Succeed())
	}
	updateScale := func(ctx context.Context, c client.Client, g *WithT) {
		scale := &autoscalingv1.Scale{Spec: autoscalingv1.ScaleSpec{Replicas: 8}}
		g.Expect(c.SubResource("scale").Update(ctx, deployment(), client.WithSubResourceBody(scale))).To(Succeed())
	}

	testCases := []struct {
		name  string
		init  *appsv1.Deployment
		write func(context.Context, client.Client, *WithT)
		read  func(context.Context, client.Client, *WithT)
	}{
		{name: "Create/Get", write: create, read: get},
		{name: "Create/List", write: create, read: list(1)},
		{name: "Update/Get", init: deployment(), write: update, read: get},
		{name: "Patch/Get", init: deployment(), write: patch, read: get},
		{name: "Apply/Get", write: apply, read: get},
		{name: "Delete/Get", init: deployment(), write: deleteObject, read: getNotFound},
		{name: "Delete/List", init: deployment(), write: deleteObject, read: list(0)},
		{name: "Status Update/Get", init: deployment(), write: updateStatus, read: get},
		{name: "Status Patch/Get", init: deployment(), write: patchStatus, read: get},
		{name: "Status Apply/Get", init: deployment(), write: applyStatus, read: get},
		{name: "Scale Update/Get", init: deployment(), write: updateScale, read: get},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			synctest.Test(t, func(t *testing.T) {
				g := NewWithT(t)

				var initObjects []client.Object
				if tc.init != nil {
					initObjects = []client.Object{tc.init}
				}
				informers := &unexpectedInformerCache{}
				c := newConsistentFakeClientWithCacheOptions(
					t,
					informers,
					writebarrier.NewWriteBarrier(),
					[]client.Object{&appsv1.Deployment{}},
					false,
					initObjects...,
				)

				tc.write(t.Context(), c, g)

				start := time.Now()
				tc.read(t.Context(), c, g)
				g.Expect(time.Since(start)).To(BeZero())
				g.Expect(informers.calls).To(BeZero())
			})
		})
	}
}

// TestConsistentFakeClientCacheBypassUnstructured verifies the CacheOptions.Unstructured=false
// decision for unstructured reads and writes.
func TestConsistentFakeClientCacheBypassUnstructured(t *testing.T) {
	t.Parallel()

	const namespace = "default"

	newObject := func() *unstructured.Unstructured {
		u := &unstructured.Unstructured{}
		u.SetGroupVersionKind(appsv1.SchemeGroupVersion.WithKind("Deployment"))
		u.SetNamespace(namespace)
		u.SetName("test")
		return u
	}
	newList := func() *unstructured.UnstructuredList {
		list := &unstructured.UnstructuredList{}
		list.SetGroupVersionKind(appsv1.SchemeGroupVersion.WithKind("DeploymentList"))
		return list
	}

	synctest.Test(t, func(t *testing.T) {
		g := NewWithT(t)

		informers := &unexpectedInformerCache{}
		c := newConsistentFakeClientWithCacheOptions(t, informers, writebarrier.NewWriteBarrier(), nil, false)

		start := time.Now()
		err := c.Get(t.Context(), client.ObjectKeyFromObject(newObject()), newObject())
		g.Expect(apierrors.IsNotFound(err)).To(BeTrue())
		list := newList()
		g.Expect(c.List(t.Context(), list)).To(Succeed())
		g.Expect(list.Items).To(BeEmpty())
		g.Expect(time.Since(start)).To(BeZero())

		obj := newObject()
		g.Expect(c.Create(t.Context(), obj)).To(Succeed())
		obj.SetLabels(map[string]string{"updated": "true"})
		g.Expect(c.Update(t.Context(), obj)).To(Succeed())
		g.Expect(c.Get(t.Context(), client.ObjectKeyFromObject(obj), newObject())).To(Succeed())
		list = newList()
		g.Expect(c.List(t.Context(), list)).To(Succeed())
		g.Expect(list.Items).To(HaveLen(1))

		g.Expect(c.Delete(t.Context(), obj)).To(Succeed())
		list = newList()
		g.Expect(c.List(t.Context(), list)).To(Succeed())
		g.Expect(list.Items).To(BeEmpty())

		g.Expect(informers.calls).To(BeZero())
	})
}

// TestConsistentFakeClientTypedApplySharedGoType verifies that a typed apply
// configuration can use its explicit GVK when its Go type has multiple GVKs.
func TestConsistentFakeClientTypedApplySharedGoType(t *testing.T) {
	t.Parallel()
	g := NewWithT(t)

	testScheme := runtime.NewScheme()
	testScheme.AddKnownTypes(appsv1.SchemeGroupVersion, &appsv1.Deployment{})
	testScheme.AddKnownTypes(schema.GroupVersion{Group: appsv1.GroupName, Version: "v1beta1"}, &appsv1.Deployment{})

	var getCalls, applyCalls, beginCalls int
	upstream := fake.NewClientBuilder().
		WithScheme(testScheme).
		WithInterceptorFuncs(interceptor.Funcs{
			Get: func(context.Context, client.WithWatch, client.ObjectKey, client.Object, ...client.GetOption) error {
				getCalls++
				return nil
			},
			Apply: func(_ context.Context, _ client.WithWatch, obj runtime.ApplyConfiguration, _ ...client.ApplyOption) error {
				ac, ok := obj.(*appsv1applyconfigurations.DeploymentApplyConfiguration)
				if !ok {
					return errors.New("unexpected apply configuration type")
				}
				ac.ResourceVersion = ptr.To("1")
				applyCalls++
				return nil
			},
		}).
		Build()

	barrier := &keyWriteBarrierWithBeginCallback{WriteBarrier: writebarrier.NewWriteBarrier()}
	barrier.beginCallback = func() { beginCalls++ }
	c := newConsistentClientForTest(t, upstream, newFakeCache(), barrier, nil, false)

	deployment := &appsv1.Deployment{}
	deployment.SetGroupVersionKind(appsv1.SchemeGroupVersion.WithKind("Deployment"))
	deployment.SetNamespace("default")
	deployment.SetName("test")
	g.Expect(c.Get(t.Context(), client.ObjectKeyFromObject(deployment), deployment)).To(Succeed())
	g.Expect(getCalls).To(Equal(1))

	ac := appsv1applyconfigurations.Deployment("test", "default").
		WithAPIVersion(appsv1.SchemeGroupVersion.String()).
		WithKind("Deployment")
	g.Expect(c.Apply(t.Context(), ac, client.FieldOwner("test"))).To(Succeed())
	g.Expect(applyCalls).To(Equal(1))
	g.Expect(beginCalls).To(Equal(1), "Apply should continue through the consistency write path")
}

// unexpectedInformerCache fails the test if a consistent client requests an informer.
type unexpectedInformerCache struct {
	cacheapi.Informers
	calls int
}

func (c *unexpectedInformerCache) GetInformer(context.Context, cacheapi.Object, ...cacheapi.InformerGetOption) (cacheapi.Informer, error) {
	c.calls++
	return nil, errors.New("GetInformer must not be called when the cache is bypassed")
}

// watchDelay is how long the fake cache lags behind the fake client.
const watchDelay = 10 * time.Second

// newConsistentFakeClient returns a consistent client backed by a fakeclient
// and a fake cache that delivers events with a 10 second delay.
func newConsistentFakeClient(
	t *testing.T,
	barrier writebarrier.WriteBarrier,
	initObjects ...client.Object,
) client.Client {
	t.Helper()

	fc := newFakeCache()
	upstream := fake.NewClientBuilder().
		WithGlobalResourceVersionCounter().
		WithObjects(initObjects...).
		WithInterceptorFuncs(fc.interceptorFuncs()).
		Build()

	return newConsistentClientForTest(t, upstream, fc, barrier, nil, true)
}

// newConsistentFakeClientWithCacheOptions returns a consistent client whose
// cache-bypass decisions use a real base client configured with the given options.
func newConsistentFakeClientWithCacheOptions(
	t *testing.T,
	informers cacheapi.Informers,
	barrier writebarrier.WriteBarrier,
	disableFor []client.Object,
	cacheUnstructured bool,
	initObjects ...client.Object,
) client.Client {
	t.Helper()

	upstream := fake.NewClientBuilder().
		WithGlobalResourceVersionCounter().
		WithObjects(initObjects...).
		Build()

	return newConsistentClientForTest(t, upstream, informers, barrier, disableFor, cacheUnstructured)
}

func newConsistentClientForTest(
	t *testing.T,
	upstream client.Client,
	informers cacheapi.Informers,
	barrier writebarrier.WriteBarrier,
	disableFor []client.Object,
	cacheUnstructured bool,
) client.Client {
	t.Helper()

	shouldBypassCache, err := client.NewCacheBypassFunc(upstream.Scheme(), upstream, disableFor, cacheUnstructured)
	if err != nil {
		t.Fatalf("failed to create cache bypass func: %v", err)
	}

	return client.NewConsistentClient(
		&fakeConsistentClientUpstream{Client: upstream},
		informers,
		func() writebarrier.WriteBarrier { return barrier },
		shouldBypassCache,
	)
}

type fakeConsistentClientUpstream struct {
	client.Client
}

func (u *fakeConsistentClientUpstream) DeleteWithResult(ctx context.Context, obj client.Object, opts ...client.DeleteOption) (*unstructured.Unstructured, error) {
	if err := u.Delete(ctx, obj, opts...); err != nil {
		return nil, err
	}

	gvk, err := u.GroupVersionKindFor(obj)
	if err != nil {
		return nil, err
	}
	result := &unstructured.Unstructured{}
	result.SetGroupVersionKind(gvk)
	if err := u.Get(ctx, client.ObjectKeyFromObject(obj), result); err != nil {
		if apierrors.IsNotFound(err) {
			return &unstructured.Unstructured{}, nil
		}
		return nil, err
	}

	return result, nil
}

type metadataPatchUpstream struct {
	*fakeConsistentClientUpstream
	subResource *metadataPatchSubResourceClient
}

func (u *metadataPatchUpstream) SubResource(string) client.SubResourceClient {
	return u.subResource
}

// metadataPatchSubResourceClient mimics metadataClient.PatchSubResource: the response is
// decoded into the parent object and the supplied body is left untouched.
type metadataPatchSubResourceClient struct {
	client.SubResourceClient

	client        client.Client
	lastWrittenRV string
}

func (c *metadataPatchSubResourceClient) Patch(ctx context.Context, obj client.Object, _ client.Patch, _ ...client.SubResourcePatchOption) error {
	updated := &appsv1.Deployment{}
	if err := c.client.Get(ctx, client.ObjectKeyFromObject(obj), updated); err != nil {
		return err
	}
	updated.SetLabels(map[string]string{"patched": "true"})
	if err := c.client.Update(ctx, updated); err != nil {
		return err
	}

	c.lastWrittenRV = updated.GetResourceVersion()
	obj.SetResourceVersion(c.lastWrittenRV)
	return nil
}

// fakeCache delivers events to eventhandlers from a client using interceptorFuncs
// with a fixed deploy.
type fakeCache struct {
	cacheapi.Informers

	informer *fakeInformer
}

func newFakeCache() *fakeCache {
	return &fakeCache{
		informer: &fakeInformer{},
	}
}

func (c *fakeCache) GetInformer(ctx context.Context, obj cacheapi.Object, opts ...cacheapi.InformerGetOption) (cacheapi.Informer, error) {
	return c.informer, nil
}

func (c *fakeCache) interceptorFuncs() interceptor.Funcs {
	notify := func(event func(h toolscache.ResourceEventHandler)) {
		go func() {
			time.Sleep(watchDelay)
			c.informer.dispatch(event)
		}()
	}

	notifyApply := func(ac runtime.ApplyConfiguration) {
		updated := &appsv1.Deployment{}
		data, err := json.Marshal(ac)
		if err != nil {
			panic(err)
		}
		if err := json.Unmarshal(data, updated); err != nil {
			panic(err)
		}
		notify(func(h toolscache.ResourceEventHandler) { h.OnUpdate(nil, updated) })
	}

	return interceptor.Funcs{
		Create: func(ctx context.Context, cl client.WithWatch, obj client.Object, opts ...client.CreateOption) error {
			if err := cl.Create(ctx, obj, opts...); err != nil {
				return err
			}
			notify(func(h toolscache.ResourceEventHandler) { h.OnAdd(obj, false) })
			return nil
		},
		Update: func(ctx context.Context, cl client.WithWatch, obj client.Object, opts ...client.UpdateOption) error {
			if err := cl.Update(ctx, obj, opts...); err != nil {
				return err
			}
			notify(func(h toolscache.ResourceEventHandler) { h.OnUpdate(nil, obj) })
			return nil
		},
		Patch: func(ctx context.Context, cl client.WithWatch, obj client.Object, patch client.Patch, opts ...client.PatchOption) error {
			if err := cl.Patch(ctx, obj, patch, opts...); err != nil {
				return err
			}
			notify(func(h toolscache.ResourceEventHandler) { h.OnUpdate(nil, obj) })
			return nil
		},
		Apply: func(ctx context.Context, cl client.WithWatch, obj runtime.ApplyConfiguration, opts ...client.ApplyOption) error {
			if err := cl.Apply(ctx, obj, opts...); err != nil {
				return err
			}
			notifyApply(obj)
			return nil
		},
		Delete: func(ctx context.Context, cl client.WithWatch, obj client.Object, opts ...client.DeleteOption) error {
			// The passed object may not have a UID, so fetch the object first to get that
			beforeDelete := &appsv1.Deployment{}
			if err := cl.Get(ctx, client.ObjectKeyFromObject(obj), beforeDelete); err != nil {
				return err
			}

			if err := cl.Delete(ctx, obj, opts...); err != nil {
				return err
			}

			// the fake client doesn't update the passed obj on delete, so fetch it
			// and if that returns something, use it for the event.
			result := &appsv1.Deployment{}
			if err := cl.Get(ctx, client.ObjectKeyFromObject(obj), result); err != nil {
				if !apierrors.IsNotFound(err) {
					panic(err)
				}
				notify(func(h toolscache.ResourceEventHandler) { h.OnDelete(beforeDelete) })
				return nil
			}
			notify(func(h toolscache.ResourceEventHandler) { h.OnUpdate(nil, result) })
			return nil
		},
		SubResourceUpdate: func(ctx context.Context, cl client.Client, subResourceName string, obj client.Object, opts ...client.SubResourceUpdateOption) error {
			parentRV := obj.GetResourceVersion()
			updateOpts := (&client.SubResourceUpdateOptions{}).ApplyOptions(opts)
			if subResourceName == "scale" && updateOpts.SubResourceBody != nil {
				// Only the independent body is sent to the scale endpoint, not the parent's RV.
				obj.SetResourceVersion("")
			}
			if err := cl.SubResource(subResourceName).Update(ctx, obj, opts...); err != nil {
				return err
			}
			eventObj := obj
			if updateOpts.SubResourceBody != nil {
				// The real client decodes the response into the body and leaves obj untouched.
				eventObj = obj.DeepCopyObject().(client.Object)
				updateOpts.SubResourceBody.SetResourceVersion(eventObj.GetResourceVersion())
				obj.SetResourceVersion(parentRV)
			}
			notify(func(h toolscache.ResourceEventHandler) { h.OnUpdate(nil, eventObj) })
			return nil
		},
		SubResourcePatch: func(ctx context.Context, cl client.Client, subResourceName string, obj client.Object, patch client.Patch, opts ...client.SubResourcePatchOption) error {
			parentRV := obj.GetResourceVersion()
			patchOpts := (&client.SubResourcePatchOptions{}).ApplyOptions(opts)
			if subResourceName == "scale" && patchOpts.SubResourceBody != nil {
				// The fake client does not implement scale Patch. Drive its scale Update
				// implementation to model the API server's response into the independent body.
				if scale, isScale := patchOpts.SubResourceBody.(*autoscalingv1.Scale); isScale {
					obj.SetResourceVersion("")
					if err := cl.SubResource(subResourceName).Update(ctx, obj, client.WithSubResourceBody(scale)); err != nil {
						return err
					}
					eventObj := obj.DeepCopyObject().(client.Object)
					scale.SetResourceVersion(eventObj.GetResourceVersion())
					obj.SetResourceVersion(parentRV)
					notify(func(h toolscache.ResourceEventHandler) { h.OnUpdate(nil, eventObj) })
					return nil
				}
			}
			if err := cl.SubResource(subResourceName).Patch(ctx, obj, patch, opts...); err != nil {
				return err
			}
			eventObj := obj
			if patchOpts.SubResourceBody != nil {
				// The real client decodes the response into the body and leaves obj untouched.
				eventObj = patchOpts.SubResourceBody.DeepCopyObject().(client.Object)
				obj.SetResourceVersion(parentRV)
			}
			notify(func(h toolscache.ResourceEventHandler) { h.OnUpdate(nil, eventObj) })
			return nil
		},
		SubResourceApply: func(ctx context.Context, cl client.Client, subResourceName string, obj runtime.ApplyConfiguration, opts ...client.SubResourceApplyOption) error {
			if err := cl.SubResource(subResourceName).Apply(ctx, obj, opts...); err != nil {
				return err
			}
			notifyApply(obj)
			return nil
		},
	}
}

type fakeInformer struct {
	cacheapi.Informer

	mu       sync.Mutex
	handlers []toolscache.ResourceEventHandler
}

func (i *fakeInformer) AddEventHandler(handler toolscache.ResourceEventHandler) (toolscache.ResourceEventHandlerRegistration, error) {
	i.mu.Lock()
	defer i.mu.Unlock()
	i.handlers = append(i.handlers, handler)
	return fakeRegistration{}, nil
}

func (i *fakeInformer) dispatch(event func(h toolscache.ResourceEventHandler)) {
	i.mu.Lock()
	defer i.mu.Unlock()
	for _, h := range i.handlers {
		event(h)
	}
}

type fakeRegistration struct {
	toolscache.ResourceEventHandlerRegistration
}

func (fakeRegistration) HasSyncedChecker() toolscache.DoneChecker { return fakeDoneChecker{} }

type fakeDoneChecker struct {
	toolscache.DoneChecker
}

func (fakeDoneChecker) Done() <-chan struct{} {
	ch := make(chan struct{})
	close(ch)
	return ch
}

type keyWriteBarrierWithBeginCallback struct {
	writebarrier.WriteBarrier
	beginCallback func()
}

func (k *keyWriteBarrierWithBeginCallback) Begin() func() {
	release := k.WriteBarrier.Begin()
	k.beginCallback()
	return release
}
