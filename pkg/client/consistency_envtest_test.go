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
	"fmt"
	"sync/atomic"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	appsv1 "k8s.io/api/apps/v1"
	autoscalingv1 "k8s.io/api/autoscaling/v1"
	corev1 "k8s.io/api/core/v1"
	policyv1 "k8s.io/api/policy/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	apimeta "k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/labels"
	"k8s.io/apimachinery/pkg/runtime"
	corev1ac "k8s.io/client-go/applyconfigurations/core/v1"
	kscheme "k8s.io/client-go/kubernetes/scheme"
	"k8s.io/utils/ptr"

	"sigs.k8s.io/controller-runtime/pkg/cache"
	"sigs.k8s.io/controller-runtime/pkg/cache/cacheapi"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

var _ = Describe("ConsistentClient", func() {
	var counter atomic.Uint64

	type writeResult struct {
		name            string
		deleted         bool
		resourceVersion string
	}

	type objectRepresentation struct {
		name        string
		newObject   func() client.Object
		newList     func() client.ObjectList
		applyConfig func(namespace, name string, annotations map[string]string) (runtime.ApplyConfiguration, func() string)
	}

	configMapGVK := corev1.SchemeGroupVersion.WithKind("ConfigMap")

	representations := []objectRepresentation{{
		name:      "typed",
		newObject: func() client.Object { return &corev1.ConfigMap{} },
		newList:   func() client.ObjectList { return &corev1.ConfigMapList{} },
		applyConfig: func(namespace, name string, annotations map[string]string) (runtime.ApplyConfiguration, func() string) {
			ac := corev1ac.ConfigMap(name, namespace).WithAnnotations(annotations)
			return ac, func() string { return ptr.Deref(ac.ResourceVersion, "") }
		},
	}, {
		name: "unstructured",
		newObject: func() client.Object {
			u := &unstructured.Unstructured{}
			u.SetGroupVersionKind(configMapGVK)
			return u
		},
		newList: func() client.ObjectList {
			l := &unstructured.UnstructuredList{}
			l.SetGroupVersionKind(configMapGVK.GroupVersion().WithKind(configMapGVK.Kind + "List"))
			return l
		},
		applyConfig: func(namespace, name string, annotations map[string]string) (runtime.ApplyConfiguration, func() string) {
			u := &unstructured.Unstructured{}
			u.SetGroupVersionKind(configMapGVK)
			u.SetNamespace(namespace)
			u.SetName(name)
			u.SetAnnotations(annotations)
			return client.ApplyConfigurationFromUnstructured(u), u.GetResourceVersion
		},
	}}

	for _, repr := range representations {
		Context(repr.name, func() {
			var (
				cl     client.Client
				ctx    context.Context
				cancel context.CancelFunc
			)

			BeforeEach(func(specCtx SpecContext) {
				// NB: Don't derive from the BeforeEach's context, Ginkgo cancels it when the
				// node returns and it thus would not outlive it, stopping the cache's watches.
				ctx, cancel = context.WithCancel(context.WithoutCancel(specCtx))

				c, err := cache.New(cfg, cache.Options{Scheme: kscheme.Scheme})
				Expect(err).NotTo(HaveOccurred())

				// Set up informers for types used through the consistent client.
				_, err = c.GetInformer(ctx, repr.newObject())
				Expect(err).NotTo(HaveOccurred())
				_, err = c.GetInformer(ctx, &corev1.Namespace{})
				Expect(err).NotTo(HaveOccurred())

				go func() {
					defer GinkgoRecover()
					Expect(c.Start(ctx)).To(Succeed())
				}()
				Expect(c.WaitForCacheSync(ctx)).To(BeTrue())

				cl, err = client.New(cfg, client.Options{
					Scheme: kscheme.Scheme,
					Cache: &client.CacheOptions{
						Reader:                          c,
						EnableReadYourWritesConsistency: new(true),
					},
				})
				Expect(err).NotTo(HaveOccurred())
			})

			AfterEach(func() {
				cancel()
			})

			newConfigMap := func(ns string) client.Object {
				cm := repr.newObject()
				cm.SetNamespace(ns)
				cm.SetName(fmt.Sprintf("consistency-test-%d", counter.Add(1)))
				cm.SetAnnotations(map[string]string{"key": "value"})
				return cm
			}

			DescribeTable("write then read",
				func(ctx context.Context, write func(ctx context.Context, cl client.Client, cm client.Object) (writeResult, error)) {
					ns := &corev1.Namespace{Name: fmt.Sprintf("consistency-wtr-%d", counter.Add(1))}
					Expect(cl.Create(ctx, ns)).To(Succeed())
					DeferCleanup(func(ctx context.Context) {
						Expect(client.IgnoreNotFound(cl.Delete(ctx, ns))).To(Succeed())
					})

					cm := newConfigMap(ns.Name)
					Expect(cl.Create(ctx, cm)).To(Succeed())
					DeferCleanup(func(ctx context.Context) {
						Expect(client.IgnoreNotFound(cl.Delete(ctx, cm))).To(Succeed())
					})

					result, err := write(ctx, cl, cm)
					Expect(err).NotTo(HaveOccurred())

					done := make(chan struct{})

					go func() {
						defer GinkgoRecover()
						defer func() { done <- struct{}{} }()

						if result.deleted {
							err := cl.Get(ctx, client.ObjectKeyFromObject(cm), repr.newObject())
							Expect(apierrors.IsNotFound(err)).To(BeTrue(), "expected NotFound after delete, got: %v", err)
						} else {
							got := repr.newObject()
							Expect(cl.Get(ctx, client.ObjectKeyFromObject(cm), got)).To(Succeed())
							Expect(got.GetName()).To(Equal(result.name))
							Expect(got.GetResourceVersion()).To(Equal(result.resourceVersion))
						}
					}()

					go func() {
						defer GinkgoRecover()
						defer func() { done <- struct{}{} }()

						list := repr.newList()
						Expect(cl.List(ctx, list, client.InNamespace(ns.Name))).To(Succeed())
						items, err := apimeta.ExtractList(list)
						Expect(err).NotTo(HaveOccurred())

						if result.deleted {
							Expect(items).To(BeEmpty(), "list should be empty after delete")
						} else {
							Expect(items).To(HaveLen(1), "list should contain exactly one ConfigMap")
							item := items[0].(client.Object)
							Expect(item.GetName()).To(Equal(result.name))
							Expect(item.GetResourceVersion()).To(Equal(result.resourceVersion))
						}
					}()

					<-done
					<-done
				},

				Entry("create", func(ctx context.Context, cl client.Client, cm client.Object) (writeResult, error) {
					return writeResult{
						name:            cm.GetName(),
						resourceVersion: cm.GetResourceVersion(),
					}, nil // already created in the setup
				}),

				Entry("update", func(ctx context.Context, cl client.Client, cm client.Object) (writeResult, error) {
					got := repr.newObject()
					if err := cl.Get(ctx, client.ObjectKeyFromObject(cm), got); err != nil {
						return writeResult{}, err
					}
					got.SetAnnotations(map[string]string{"key": "updated"})
					if err := cl.Update(ctx, got); err != nil {
						return writeResult{}, err
					}
					return writeResult{
						name:            cm.GetName(),
						resourceVersion: got.GetResourceVersion(),
					}, nil
				}),

				Entry("patch", func(ctx context.Context, cl client.Client, cm client.Object) (writeResult, error) {
					got := repr.newObject()
					if err := cl.Get(ctx, client.ObjectKeyFromObject(cm), got); err != nil {
						return writeResult{}, err
					}
					patch := client.MergeFrom(got.DeepCopyObject().(client.Object))
					got.SetAnnotations(map[string]string{"key": "value", "patched": "yes"})
					if err := cl.Patch(ctx, got, patch); err != nil {
						return writeResult{}, err
					}
					return writeResult{
						name:            cm.GetName(),
						resourceVersion: got.GetResourceVersion(),
					}, nil
				}),

				Entry("apply", func(ctx context.Context, cl client.Client, cm client.Object) (writeResult, error) {
					ac, resourceVersion := repr.applyConfig(cm.GetNamespace(), cm.GetName(), map[string]string{"key": "applied"})
					if err := cl.Apply(ctx, ac, client.FieldOwner("consistency-test"), client.ForceOwnership); err != nil {
						return writeResult{}, err
					}
					return writeResult{
						name:            cm.GetName(),
						resourceVersion: resourceVersion(),
					}, nil
				}),

				Entry("delete", func(ctx context.Context, cl client.Client, cm client.Object) (writeResult, error) {
					if err := cl.Delete(ctx, cm); err != nil {
						return writeResult{}, err
					}
					return writeResult{
						name:    cm.GetName(),
						deleted: true,
					}, nil
				}),
			)

			Describe("Delete object with finalizer then Get", func() {
				It("should observe the updated object with deletion timestamp after delete", func() {
					cm := newConfigMap("default")
					cm.SetFinalizers([]string{"test.io/hold"})
					Expect(cl.Create(ctx, cm)).To(Succeed())
					DeferCleanup(func(ctx context.Context) {
						got := repr.newObject()
						if err := cl.Get(ctx, client.ObjectKeyFromObject(cm), got); err == nil {
							got.SetFinalizers(nil)
							Expect(cl.Update(ctx, got)).To(Succeed())
						}
					})

					got := repr.newObject()
					Expect(cl.Get(ctx, client.ObjectKeyFromObject(cm), got)).To(Succeed())

					Expect(cl.Delete(ctx, cm)).To(Succeed())

					afterDelete := repr.newObject()
					Expect(cl.Get(ctx, client.ObjectKeyFromObject(cm), afterDelete)).To(Succeed())
					Expect(afterDelete.GetDeletionTimestamp()).NotTo(BeNil(), "should have a deletion timestamp")
				})
			})
		})
	}

	Describe("SubResource Create", func() {
		var (
			cl     client.Client
			ctx    context.Context
			cancel context.CancelFunc
		)

		BeforeEach(func(specCtx SpecContext) {
			// NB: Don't derive from the BeforeEach's context, Ginkgo cancels it when the
			// node returns and it thus would not outlive it, stopping the cache's watches.
			ctx, cancel = context.WithCancel(context.WithoutCancel(specCtx))

			c, err := cache.New(cfg, cache.Options{Scheme: kscheme.Scheme})
			Expect(err).NotTo(HaveOccurred())

			_, err = c.GetInformer(ctx, &corev1.Pod{})
			Expect(err).NotTo(HaveOccurred())
			_, err = c.GetInformer(ctx, &corev1.Namespace{})
			Expect(err).NotTo(HaveOccurred())

			go func() {
				defer GinkgoRecover()
				Expect(c.Start(ctx)).To(Succeed())
			}()
			Expect(c.WaitForCacheSync(ctx)).To(BeTrue())

			cl, err = client.New(cfg, client.Options{
				Scheme: kscheme.Scheme,
				Cache: &client.CacheOptions{
					Reader:                          c,
					EnableReadYourWritesConsistency: new(true),
				},
			})
			Expect(err).NotTo(HaveOccurred())
		})

		AfterEach(func() {
			cancel()
		})

		It("evicts a pod without erroring", func() {
			ns := &corev1.Namespace{Name: fmt.Sprintf("consistency-evict-%d", counter.Add(1))}
			Expect(cl.Create(ctx, ns)).To(Succeed())
			DeferCleanup(func(ctx context.Context) {
				Expect(client.IgnoreNotFound(cl.Delete(ctx, ns))).To(Succeed())
			})

			pod := &corev1.Pod{
				Namespace: ns.Name, Name: fmt.Sprintf("consistency-evict-%d", counter.Add(1)),
				Spec: corev1.PodSpec{
					Containers: []corev1.Container{{Name: "c", Image: "example.com/does-not-matter"}},
				},
			}
			Expect(cl.Create(ctx, pod)).To(Succeed())

			// This is the scenario from https://github.com/kubernetes-sigs/controller-runtime/issues/3590:
			// the eviction response is decoded into a policy/v1.Eviction, not the Pod, so the client
			// must not try to read a resource version to wait for off the Pod after this write.
			eviction := &policyv1.Eviction{Namespace: pod.Namespace, Name: pod.Name}
			Expect(cl.SubResource("eviction").Create(ctx, pod, eviction)).To(Succeed())
		})
	})

	Describe("SubResource independent body", func() {
		var (
			cl     client.Client
			ctx    context.Context
			cancel context.CancelFunc
		)

		BeforeEach(func(specCtx SpecContext) {
			// NB: Don't derive from the BeforeEach's context, Ginkgo cancels it when the
			// node returns and it thus would not outlive it, stopping the cache's watches.
			ctx, cancel = context.WithCancel(context.WithoutCancel(specCtx))

			c, err := cache.New(cfg, cache.Options{Scheme: kscheme.Scheme})
			Expect(err).NotTo(HaveOccurred())

			_, err = c.GetInformer(ctx, &appsv1.Deployment{})
			Expect(err).NotTo(HaveOccurred())
			unstructuredDeployment := &unstructured.Unstructured{}
			unstructuredDeployment.SetGroupVersionKind(appsv1.SchemeGroupVersion.WithKind("Deployment"))
			_, err = c.GetInformer(ctx, unstructuredDeployment)
			Expect(err).NotTo(HaveOccurred())
			_, err = c.GetInformer(ctx, &corev1.Namespace{})
			Expect(err).NotTo(HaveOccurred())

			go func() {
				defer GinkgoRecover()
				Expect(c.Start(ctx)).To(Succeed())
			}()
			Expect(c.WaitForCacheSync(ctx)).To(BeTrue())

			cl, err = client.New(cfg, client.Options{
				Scheme: kscheme.Scheme,
				Cache: &client.CacheOptions{
					Reader:                          c,
					Unstructured:                    true,
					EnableReadYourWritesConsistency: new(true),
				},
			})
			Expect(err).NotTo(HaveOccurred())
		})

		AfterEach(func() {
			cancel()
		})

		representations := newSubResourceBodyRepresentations()

		deployment := func(namespace, name string) *appsv1.Deployment {
			return &appsv1.Deployment{
				ObjectMeta: metav1.ObjectMeta{Namespace: namespace, Name: name},
				Spec: appsv1.DeploymentSpec{
					Replicas: ptr.To[int32](1),
					Selector: &metav1.LabelSelector{MatchLabels: map[string]string{"app": "scale-test"}},
					Template: corev1.PodTemplateSpec{
						ObjectMeta: metav1.ObjectMeta{Labels: map[string]string{"app": "scale-test"}},
						Spec: corev1.PodSpec{
							Containers: []corev1.Container{{Name: "pause", Image: "registry.k8s.io/pause:3.10"}},
						},
					},
				},
			}
		}

		type scaleWrite func(ctx context.Context, cl client.Client, parent client.Object) *autoscalingv1.Scale
		updateScale := func(ctx context.Context, cl client.Client, parent client.Object) *autoscalingv1.Scale {
			scale := &autoscalingv1.Scale{Spec: autoscalingv1.ScaleSpec{Replicas: 2}}
			Expect(cl.SubResource("scale").Update(ctx, parent, client.WithSubResourceBody(scale))).To(Succeed())
			return scale
		}
		patchScale := func(ctx context.Context, cl client.Client, parent client.Object) *autoscalingv1.Scale {
			patch := client.MergeFrom(&autoscalingv1.Scale{})
			scale := &autoscalingv1.Scale{Spec: autoscalingv1.ScaleSpec{Replicas: 2}}
			Expect(cl.SubResource("scale").Patch(ctx, parent, patch, client.WithSubResourceBody(scale))).To(Succeed())
			return scale
		}

		expectScaled := func(obj client.Object, resourceVersion string) {
			Expect(obj.GetResourceVersion()).To(Equal(resourceVersion))
			replicas, err := subResourceBodyReplicas(obj, "spec")
			Expect(err).NotTo(HaveOccurred())
			Expect(replicas).To(Equal(int64(2)))
		}

		type scaleRead func(ctx context.Context, cl client.Client, repr subResourceBodyRepresentation, key client.ObjectKey, resourceVersion string)
		get := func(ctx context.Context, cl client.Client, repr subResourceBodyRepresentation, key client.ObjectKey, resourceVersion string) {
			got := repr.newObject(key.Namespace, key.Name)
			Expect(cl.Get(ctx, key, got)).To(Succeed())
			expectScaled(got, resourceVersion)
		}
		list := func(ctx context.Context, cl client.Client, repr subResourceBodyRepresentation, key client.ObjectKey, resourceVersion string) {
			result := repr.newList()
			Expect(cl.List(ctx, result, client.InNamespace(key.Namespace))).To(Succeed())
			items, err := apimeta.ExtractList(result)
			Expect(err).NotTo(HaveOccurred())
			Expect(items).To(HaveLen(1))
			expectScaled(items[0].(client.Object), resourceVersion)
		}
		getAndList := func(ctx context.Context, cl client.Client, repr subResourceBodyRepresentation, key client.ObjectKey, resourceVersion string) {
			get(ctx, cl, repr, key, resourceVersion)
			list(ctx, cl, repr, key, resourceVersion)
		}

		DescribeTable("should observe the scale write through the consistent client",
			func(specCtx SpecContext, repr subResourceBodyRepresentation, staleParent bool, write scaleWrite, read scaleRead) {
				name := fmt.Sprintf("consistency-scale-%s-%d", repr.name, counter.Add(1))
				ns := &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: name}}
				Expect(cl.Create(specCtx, ns)).To(Succeed())
				DeferCleanup(func(ctx context.Context) {
					Expect(client.IgnoreNotFound(cl.Delete(ctx, ns))).To(Succeed())
				})

				dep := deployment(ns.Name, name)
				Expect(cl.Create(specCtx, dep)).To(Succeed())
				key := client.ObjectKeyFromObject(dep)
				DeferCleanup(func(ctx context.Context) {
					err := clientset.AppsV1().Deployments(ns.Name).Delete(ctx, dep.Name, metav1.DeleteOptions{})
					Expect(client.IgnoreNotFound(err)).To(Succeed())
				})

				parent := repr.newObject(ns.Name, name)
				if staleParent {
					current := &appsv1.Deployment{}
					Expect(cl.Get(specCtx, key, current)).To(Succeed())
					parent.SetResourceVersion(current.GetResourceVersion())
					staleRV := parent.GetResourceVersion()
					current.SetLabels(map[string]string{"updated": "true"})
					Expect(cl.Update(specCtx, current)).To(Succeed())
					Expect(current.GetResourceVersion()).NotTo(Equal(staleRV))
				}

				scale := write(specCtx, cl, parent)
				Expect(scale.GetResourceVersion()).NotTo(BeEmpty())
				if staleParent {
					Expect(scale.GetResourceVersion()).NotTo(Equal(parent.GetResourceVersion()))
				}

				// Reads are served by the cache, so this immediately observes the scale write
				// only if consistency waited for the RV returned in the independent body.
				read(specCtx, cl, repr, key, scale.GetResourceVersion())
			},
			Entry("typed scale Update with an empty parent RV", representations[0], false, updateScale, get),
			Entry("typed scale Update with a stale parent RV", representations[0], true, updateScale, get),
			Entry("typed scale Patch with an empty parent RV", representations[0], false, patchScale, get),
			Entry("typed scale Patch with a stale parent RV", representations[0], true, patchScale, get),
			Entry("unstructured scale Update with an empty parent RV", representations[1], false, updateScale, getAndList),
			Entry("unstructured scale Update with a stale parent RV", representations[1], true, updateScale, getAndList),
			Entry("unstructured scale Patch with an empty parent RV", representations[1], false, patchScale, getAndList),
			Entry("unstructured scale Patch with a stale parent RV", representations[1], true, patchScale, getAndList),
		)
	})
})

var _ = Describe("ConsistentClient cache bypass", func() {
	var counter atomic.Uint64

	var (
		ctx    context.Context
		cancel context.CancelFunc
		c      *countingInformerCache
		cl     client.Client
	)

	BeforeEach(func(specCtx SpecContext) {
		// Don't derive from the per-spec context: cancelling it at the end of setup
		// would stop the cache before the test runs.
		ctx, cancel = context.WithCancel(context.WithoutCancel(specCtx))

		// Start the cache without creating any informers. A cache-bypassing
		// ConfigMap write or read must not trigger an informer creation.
		c = startCountingInformerCache(ctx, cache.Options{Scheme: kscheme.Scheme})

		var err error
		cl, err = client.New(cfg, client.Options{
			Scheme: kscheme.Scheme,
			Cache: &client.CacheOptions{
				Reader:                          c,
				DisableFor:                      []client.Object{&corev1.ConfigMap{}},
				EnableReadYourWritesConsistency: new(true),
			},
		})
		Expect(err).NotTo(HaveOccurred())
	})

	AfterEach(func() {
		cancel()
	})

	It("does not request an informer for bypassed ConfigMaps", func() {
		nsName := createCacheBypassNamespace(ctx, "consistency-cache-bypass", counter.Add(1))
		cm := newCacheBypassConfigMap(nsName, fmt.Sprintf("configmap-%d", counter.Add(1)), nil)

		Expect(cl.Create(ctx, cm)).To(Succeed())
		Expect(c.getInformerCalls.Load()).To(BeZero(), "Create must not request an informer")

		got := &corev1.ConfigMap{}
		Expect(cl.Get(ctx, client.ObjectKeyFromObject(cm), got)).To(Succeed())
		Expect(got.Data).To(Equal(map[string]string{"key": "value"}))
		Expect(c.getInformerCalls.Load()).To(BeZero(), "Get must not request an informer")

		list := &corev1.ConfigMapList{}
		Expect(cl.List(ctx, list, client.InNamespace(nsName))).To(Succeed())
		Expect(list.Items).To(HaveLen(1))
		Expect(c.getInformerCalls.Load()).To(BeZero(), "List must not request an informer")

		got.Data["key"] = "updated"
		Expect(cl.Update(ctx, got)).To(Succeed())
		Expect(c.getInformerCalls.Load()).To(BeZero(), "Update must not request an informer")

		Expect(cl.Delete(ctx, cm)).To(Succeed())
		Expect(c.getInformerCalls.Load()).To(BeZero(), "Delete must not request an informer")

		err := cl.Get(ctx, client.ObjectKeyFromObject(cm), &corev1.ConfigMap{})
		Expect(apierrors.IsNotFound(err)).To(BeTrue(), "expected NotFound after delete, got: %v", err)
		Expect(c.getInformerCalls.Load()).To(BeZero(), "Get after Delete must not request an informer")
	})
})

var _ = Describe("ConsistentClient cache bypass with a filtered cache", func() {
	var counter atomic.Uint64

	var (
		ctx    context.Context
		cancel context.CancelFunc
		c      *countingInformerCache
		cl     client.Client
	)

	BeforeEach(func(specCtx SpecContext) {
		ctx, cancel = context.WithCancel(context.WithoutCancel(specCtx))

		configMapForCache := &unstructured.Unstructured{}
		configMapForCache.SetGroupVersionKind(corev1.SchemeGroupVersion.WithKind("ConfigMap"))
		c = startCountingInformerCache(ctx, cache.Options{
			Scheme: kscheme.Scheme,
			ByObject: map[client.Object]cache.ByObject{
				configMapForCache: {
					Label: labels.SelectorFromSet(labels.Set{"managed": "true"}),
				},
			},
		})

		var err error
		cl, err = client.New(cfg, client.Options{
			Scheme: kscheme.Scheme,
			Cache: &client.CacheOptions{
				Reader:                          c,
				Unstructured:                    false,
				EnableReadYourWritesConsistency: new(true),
			},
		})
		Expect(err).NotTo(HaveOccurred())
	})

	AfterEach(func() {
		cancel()
	})

	It("reads an object excluded by the cache selector directly from the API server", func() {
		nsName := createCacheBypassNamespace(ctx, "consistency-filtered-cache", counter.Add(1))
		typedConfigMap := newCacheBypassConfigMap(
			nsName,
			fmt.Sprintf("configmap-%d", counter.Add(1)),
			map[string]string{"managed": "false"},
		)
		raw, err := runtime.DefaultUnstructuredConverter.ToUnstructured(typedConfigMap)
		Expect(err).NotTo(HaveOccurred())
		configMap := &unstructured.Unstructured{Object: raw}
		configMap.SetGroupVersionKind(corev1.SchemeGroupVersion.WithKind("ConfigMap"))
		DeferCleanup(func(ctx context.Context) {
			err := clientset.CoreV1().ConfigMaps(nsName).Delete(ctx, configMap.GetName(), metav1.DeleteOptions{})
			Expect(client.IgnoreNotFound(err)).To(Succeed())
		})

		// The cache's list/watch selector excludes this object, so a consistency
		// gate waiting for its resource version would never observe it. Use an
		// unstructured apply configuration to track the write and reads under
		// the same representation.
		Expect(cl.Apply(ctx, client.ApplyConfigurationFromUnstructured(configMap), client.FieldOwner("test"))).To(Succeed())

		got := &unstructured.Unstructured{}
		got.SetGroupVersionKind(configMap.GroupVersionKind())
		getCtx, getCancel := context.WithTimeout(ctx, 2*time.Second)
		defer getCancel()
		Expect(cl.Get(getCtx, client.ObjectKeyFromObject(configMap), got)).To(Succeed())
		Expect(got.GetName()).To(Equal(configMap.GetName()))

		list := &unstructured.UnstructuredList{}
		list.SetGroupVersionKind(corev1.SchemeGroupVersion.WithKind("ConfigMapList"))
		listCtx, listCancel := context.WithTimeout(ctx, 2*time.Second)
		defer listCancel()
		Expect(cl.List(listCtx, list, client.InNamespace(nsName))).To(Succeed())
		Expect(list.Items).To(HaveLen(1))

		Expect(c.getInformerCalls.Load()).To(BeZero())
	})
})

func startCountingInformerCache(ctx context.Context, opts cache.Options) *countingInformerCache {
	realCache, err := cache.New(cfg, opts)
	Expect(err).NotTo(HaveOccurred())

	c := &countingInformerCache{Cache: realCache}
	go func() {
		defer GinkgoRecover()
		Expect(c.Start(ctx)).To(Succeed())
	}()
	Expect(c.WaitForCacheSync(ctx)).To(BeTrue())
	return c
}

func createCacheBypassNamespace(ctx context.Context, prefix string, id uint64) string {
	nsName := fmt.Sprintf("%s-%d", prefix, id)
	_, err := clientset.CoreV1().Namespaces().Create(ctx, &corev1.Namespace{
		ObjectMeta: metav1.ObjectMeta{Name: nsName},
	}, metav1.CreateOptions{})
	Expect(err).NotTo(HaveOccurred())
	DeferCleanup(func(ctx context.Context) {
		Expect(client.IgnoreNotFound(clientset.CoreV1().Namespaces().Delete(ctx, nsName, metav1.DeleteOptions{}))).To(Succeed())
	})
	return nsName
}

func newCacheBypassConfigMap(namespace, name string, objectLabels map[string]string) *corev1.ConfigMap {
	return &corev1.ConfigMap{
		ObjectMeta: metav1.ObjectMeta{
			Namespace: namespace,
			Name:      name,
			Labels:    objectLabels,
		},
		Data: map[string]string{"key": "value"},
	}
}

type countingInformerCache struct {
	cache.Cache
	getInformerCalls atomic.Int32
}

var _ client.Reader = &countingInformerCache{}
var _ cacheapi.Informers = &countingInformerCache{}

func (c *countingInformerCache) GetInformer(ctx context.Context, obj client.Object, opts ...cache.InformerGetOption) (cache.Informer, error) {
	c.getInformerCalls.Add(1)
	return c.Cache.GetInformer(ctx, obj, opts...)
}
