// -------------------------------------------------------------------------------------------
// Copyright (c) Microsoft Corporation. All rights reserved.
// Licensed under the MIT License. See License.txt in the project root for license information.
// --------------------------------------------------------------------------------------------

package k8scontext

import (
	"context"
	"reflect"
	"time"

	"github.com/getlantern/deepcopy"
	"github.com/knative/pkg/apis/istio/v1alpha3"
	"github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	v1 "k8s.io/api/core/v1"
	networking "k8s.io/api/networking/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes"
	testclient "k8s.io/client-go/kubernetes/fake"
	"k8s.io/client-go/tools/cache"

	"github.com/Azure/application-gateway-kubernetes-ingress/pkg/annotations"
	agiccrd "github.com/Azure/application-gateway-kubernetes-ingress/pkg/crd_client/agic_crd_client/clientset/versioned"
	agiccrdFake "github.com/Azure/application-gateway-kubernetes-ingress/pkg/crd_client/agic_crd_client/clientset/versioned/fake"
	mcscrd "github.com/Azure/application-gateway-kubernetes-ingress/pkg/crd_client/azure_multicluster_crd_client/clientset/versioned"
	mcsfake "github.com/Azure/application-gateway-kubernetes-ingress/pkg/crd_client/azure_multicluster_crd_client/clientset/versioned/fake"
	istiocrd "github.com/Azure/application-gateway-kubernetes-ingress/pkg/crd_client/istio_crd_client/clientset/versioned"
	istiofake "github.com/Azure/application-gateway-kubernetes-ingress/pkg/crd_client/istio_crd_client/clientset/versioned/fake"
	"github.com/Azure/application-gateway-kubernetes-ingress/pkg/environment"
	"github.com/Azure/application-gateway-kubernetes-ingress/pkg/metricstore"
	"github.com/Azure/application-gateway-kubernetes-ingress/pkg/tests"
	"github.com/Azure/go-autorest/autorest/to"
)

type gatedSyncInformer struct {
	cache.SharedInformer
	syncAllowed     <-chan struct{}
	hasSyncedCalled chan struct{}
}

func (i *gatedSyncInformer) HasSynced() bool {
	select {
	case i.hasSyncedCalled <- struct{}{}:
	default:
	}

	select {
	case <-i.syncAllowed:
		return true
	default:
		return false
	}
}

var _ = ginkgo.Describe("K8scontext", func() {
	var k8sClient kubernetes.Interface
	var crdClient agiccrd.Interface
	var istioCrdClient istiocrd.Interface
	var multiClusterCrdClient mcscrd.Interface
	var ctxt *Context
	ingressNS := "test-ingress-controller"
	ingressName := "hello-world"
	var stopChannel chan struct{}

	// Create the "test-ingress-controller" namespace.
	// We will create all our resources under this namespace.
	ns := &v1.Namespace{
		ObjectMeta: metav1.ObjectMeta{
			Name: ingressNS,
		},
	}

	// Create the Ingress resource.
	ingressObj := tests.NewIngressTestFixture(ingressNS, ingressName)
	ingress := &ingressObj

	// Create the Ingress resource.
	podObj := tests.NewPodTestFixture(ingressNS, "pod")
	pod := &podObj

	// function to wait until sync
	waitContextSync := func(ctxt *Context, resourceList ...interface{}) {
		exists := make(map[interface{}]string)

		for {
			select {
			case event := <-ctxt.Work:
				for _, resource := range resourceList {
					if reflect.DeepEqual(resource, event.Value) {
						exists[resource] = ""
						break
					}
				}
			case <-time.After(1 * time.Second):
			}

			if len(exists) == len(resourceList) {
				return
			}
		}
	}

	ginkgo.BeforeEach(func() {
		stopChannel = make(chan struct{})

		// Create the mock K8s client.
		k8sClient = testclient.NewSimpleClientset()
		crdClient = agiccrdFake.NewSimpleClientset()
		istioCrdClient = istiofake.NewSimpleClientset()
		multiClusterCrdClient = mcsfake.NewSimpleClientset()

		_, err := k8sClient.CoreV1().Namespaces().Create(context.TODO(), ns, metav1.CreateOptions{})
		Expect(err).ToNot(HaveOccurred(), "Unable to create the namespace %s: %v", ingressNS, err)

		// create ingress in namespace
		_, err = k8sClient.NetworkingV1().Ingresses(ingressNS).Create(context.TODO(), ingress, metav1.CreateOptions{})
		Expect(err).ToNot(HaveOccurred(), "Unabled to create ingress resource due to: %v", err)

		// Create a `k8scontext` to start listening to ingress resources.
		IsNetworkingV1PackageSupported = true
		ctxt = NewContext(k8sClient, crdClient, multiClusterCrdClient, istioCrdClient, []string{ingressNS}, 1000*time.Second, metricstore.NewFakeMetricStore(), environment.GetFakeEnv())

		Expect(ctxt).ShouldNot(BeNil(), "Unable to create `k8scontext`")
	})

	ginkgo.AfterEach(func() {
		close(stopChannel)
	})

	ginkgo.Context("Checking initial cache synchronization", func() {
		ginkgo.It("Should wait for CRD caches in production", func() {
			envVariables := environment.GetFakeEnv()
			envVariables.EnableBrownfieldDeployment = true

			alreadySynced := make(chan struct{})
			close(alreadySynced)
			ctxt.informers.AzureApplicationGatewayRewrite = &gatedSyncInformer{
				SharedInformer: ctxt.informers.AzureApplicationGatewayRewrite,
				syncAllowed:    alreadySynced,
			}

			syncAllowed := make(chan struct{})
			hasSyncedCalled := make(chan struct{}, 1)
			ctxt.informers.AzureIngressProhibitedTarget = &gatedSyncInformer{
				SharedInformer:  ctxt.informers.AzureIngressProhibitedTarget,
				syncAllowed:     syncAllowed,
				hasSyncedCalled: hasSyncedCalled,
			}

			runResult := make(chan error, 1)
			go func() {
				runResult <- ctxt.Run(stopChannel, false, envVariables)
			}()

			Eventually(hasSyncedCalled).Should(Receive())
			Consistently(runResult, 200*time.Millisecond).ShouldNot(Receive())

			close(syncAllowed)
			Eventually(runResult).Should(Receive(BeNil()))
		})
	})

	ginkgo.Context("Checking if we are able to listen to Ingress Resources", func() {
		ginkgo.It("Should be able to retrieve all Ingress Resources", func() {
			// Retrieve the Ingress to make sure it was created.
			ingresses, err := k8sClient.NetworkingV1().Ingresses(ingressNS).List(context.TODO(), metav1.ListOptions{})
			Expect(err).ToNot(HaveOccurred(), "Unabled to retrieve stored ingresses resource due to: %v", err)
			Expect(len(ingresses.Items)).To(Equal(1), "Expected to have a single ingress stored in mock K8s but found: %d ingresses", len(ingresses.Items))

			// Start the informers. This will sync the cache with the latest ingress.
			runErr := ctxt.Run(stopChannel, true, environment.GetFakeEnv())
			Expect(runErr).ToNot(HaveOccurred())

			ingressListInterface := ctxt.Caches.Ingress.List()
			Expect(len(ingressListInterface)).To(Equal(1), "Expected to have a single ingress in the cache but found: %d ingresses", len(ingressListInterface))

			// Retrive the ingresses learnt by the controller.
			testIngresses := ctxt.ListHTTPIngresses()
			Expect(len(testIngresses)).To(Equal(1), "Expected to have a single ingress in the k8scontext but found: %d ingresses", len(testIngresses))

			// Make sure the ingress we got is the ingress we stored.
			Expect(testIngresses[0]).To(Equal(ingress), "Expected to retrieve the same ingress that we inserted, but it seems we found the following ingress: %v", testIngresses[0])

		})

		ginkgo.It("Should be able to follow modifications to the Ingress Resource.", func() {
			ingress.Spec.Rules[0].Host = "hellow-1.com"

			_, err := k8sClient.NetworkingV1().Ingresses(ingressNS).Update(context.TODO(), ingress, metav1.UpdateOptions{})
			Expect(err).ToNot(HaveOccurred(), "Unabled to update ingress resource due to: %v", err)

			// Retrieve the Ingress to make sure it was updated.
			ingresses, err := k8sClient.NetworkingV1().Ingresses(ingressNS).List(context.TODO(), metav1.ListOptions{})
			Expect(err).ToNot(HaveOccurred(), "Unable to retrieve stored ingresses resource due to: %v", err)
			Expect(len(ingresses.Items)).To(Equal(1), "Expected to have a single ingress stored in mock K8s but found: %d ingresses", len(ingresses.Items))

			// Due to the large sync time we don't expect the cache to be synced, till we force sync the cache.
			// Start the informers. This will sync the cache with the latest ingress.
			runErr := ctxt.Run(stopChannel, true, environment.GetFakeEnv())
			Expect(runErr).ToNot(HaveOccurred())

			ingressListInterface := ctxt.Caches.Ingress.List()
			// There should still be only one ingress resource.
			Expect(len(ingressListInterface)).To(Equal(1), "Expected to have a single ingress in the cache but found: %d ingresses", len(ingressListInterface))

			// Retrive the ingresses learnt by the controller.
			testIngresses := ctxt.ListHTTPIngresses()
			Expect(len(testIngresses)).To(Equal(1), "Expected to have a single ingress in the k8scontext but found: %d ingresses", len(testIngresses))
			// Make sure the ingress we got is the ingress we stored.
			Expect(testIngresses[0]).To(Equal(ingress), "Expected to retrieve the same ingress that we inserted, but it seems we found the following ingress: %v", testIngresses[0])

		})

		ginkgo.It("Should be able to follow deletion of the Ingress Resource.", func() {
			err := k8sClient.NetworkingV1().Ingresses(ingressNS).Delete(context.TODO(), ingressName, metav1.DeleteOptions{})
			Expect(err).ToNot(HaveOccurred(), "Unable to delete ingress resource due to: %v", err)

			// Retrieve the Ingress to make sure it was updated.
			ingresses, err := k8sClient.NetworkingV1().Ingresses(ingressNS).List(context.TODO(), metav1.ListOptions{})
			Expect(err).ToNot(HaveOccurred(), "Unable to retrieve stored ingresses resource due to: %v", err)
			Expect(len(ingresses.Items)).To(Equal(0), "Expected to have no ingresses stored in mock K8s but found: %d ingresses", len(ingresses.Items))

			// Due to the large sync time we don't expect the cache to be synced, till we force sync the cache.
			// Start the informers. This will sync the cache with the latest ingress.
			runErr := ctxt.Run(stopChannel, true, environment.GetFakeEnv())
			Expect(runErr).ToNot(HaveOccurred())

			ingressListInterface := ctxt.Caches.Ingress.List()
			// There should still be only one ingress resource.
			Expect(len(ingressListInterface)).To(Equal(0), "Expected to have no ingress in the cache but found: %d ingresses", len(ingressListInterface))

			// Retrive the ingresses learnt by the controller.
			testIngresses := ctxt.ListHTTPIngresses()
			Expect(len(ingressListInterface)).To(Equal(0), "Expected to have no ingress in the k8scontext but found: %d ingresses", len(testIngresses))
		})

		ginkgo.It("Should be following Ingress Resource with Application Gateway specific annotations only.", func() {
			nonAppGWIngress := &networking.Ingress{}
			err := deepcopy.Copy(nonAppGWIngress, ingress)
			Expect(err).ToNot(HaveOccurred())

			nonAppGWIngress.Name = ingressName + "123"
			// Change the `Annotation` so that the controller doesn't see this Ingress.
			nonAppGWIngress.Annotations[annotations.IngressClassKey] = environment.DefaultIngressClassController + "123"

			_, err = k8sClient.NetworkingV1().Ingresses(ingressNS).Create(context.TODO(), nonAppGWIngress, metav1.CreateOptions{})
			Expect(err).ToNot(HaveOccurred(), "Unable to create non-Application Gateway ingress resource due to: %v", err)

			// Retrieve the Ingress to make sure it was updated.
			ingresses, err := k8sClient.NetworkingV1().Ingresses(ingressNS).List(context.TODO(), metav1.ListOptions{})
			Expect(err).ToNot(HaveOccurred(), "Unable to retrieve stored ingresses resource due to: %v", err)
			Expect(len(ingresses.Items)).To(Equal(2), "Expected to have 2 ingresses stored in mock K8s but found: %d ingresses", len(ingresses.Items))

			// Due to the large sync time we don't expect the cache to be synced, till we force sync the cache.
			// Start the informers. This will sync the cache with the latest ingress.
			runErr := ctxt.Run(stopChannel, true, environment.GetFakeEnv())
			Expect(runErr).ToNot(HaveOccurred())

			ingressListInterface := ctxt.Caches.Ingress.List()
			// There should two ingress resource.
			Expect(len(ingressListInterface)).To(Equal(2), "Expected to have 2 ingresses in the cache but found: %d ingresses", len(ingressListInterface))

			// Retrive the ingresses learnt by the controller.
			testIngresses := ctxt.ListHTTPIngresses()
			Expect(len(testIngresses)).To(Equal(1), "Expected to have a 1 ingress in the k8scontext but found: %d ingresses", len(testIngresses))

			// Make sure the ingress we got is the ingress we stored.
			Expect(testIngresses[0]).To(Equal(ingress), "Expected to retrieve the same ingress that we inserted, but it seems we found the following ingress: %v", testIngresses[0])
		})

		ginkgo.It("Should be able to follow add of the Pod Resource.", func() {
			_, err := k8sClient.CoreV1().Pods(ingressNS).Create(context.TODO(), pod, metav1.CreateOptions{})
			Expect(err).ToNot(HaveOccurred(), "Unable to create pod resource due to: %v", err)

			podObj1 := tests.NewPodTestFixture(ingressNS, "pod2")
			pod1 := &podObj1
			pod1.Namespace = "test-ingress-controller"
			pod1.Labels = map[string]string{
				"app":   "pod2",
				"extra": "random",
			}
			_, err = k8sClient.CoreV1().Pods(ingressNS).Create(context.TODO(), pod1, metav1.CreateOptions{})
			Expect(err).ToNot(HaveOccurred(), "Unable to create pod resource due to: %v", err)

			// Retrieve the Pods to make sure it was updated.
			podList, err := k8sClient.CoreV1().Pods(ingressNS).List(context.TODO(), metav1.ListOptions{})
			Expect(err).ToNot(HaveOccurred())
			Expect(podList).ToNot(BeNil())
			Expect(len(podList.Items)).To(Equal(2), "Expected to have two pod stored but found: %d pods", len(podList.Items))

			// Run context
			runErr := ctxt.Run(stopChannel, true, environment.GetFakeEnv())
			Expect(runErr).ToNot(HaveOccurred())

			// Get and check that one of the pods exists.
			_, exists, _ := ctxt.Caches.Pods.Get(pod)
			Expect(exists).To(Equal(true), "Expected to find a pod in the cache: %d pods", len(podList.Items))

			// Search Pod list with a subset matching filter
			service := v1.Service{
				ObjectMeta: metav1.ObjectMeta{
					Name:      "service",
					Namespace: "test-ingress-controller",
				},
				Spec: v1.ServiceSpec{
					Selector: map[string]string{
						"app": "pod2",
					},
				},
			}
			filteredPodList := ctxt.ListPodsByServiceSelector(&service)
			Expect(len(filteredPodList)).To(Equal(1), "Expected to have filtered one pod with matching label: %d pods", len(podList.Items))

			// Search with a different filter
			service = v1.Service{
				ObjectMeta: metav1.ObjectMeta{
					Name: "service",
				},
				Spec: v1.ServiceSpec{
					Selector: map[string]string{
						"app": "pod3",
					},
				},
			}
			filteredPodList = ctxt.ListPodsByServiceSelector(&service)
			Expect(len(filteredPodList)).To(Equal(0), "Expected to find 0 pods with matching label: %d pods", len(podList.Items))

			// Filter with a same pod label but different namespace
			service = v1.Service{
				ObjectMeta: metav1.ObjectMeta{
					Name:      "service",
					Namespace: "different-namespace",
				},
				Spec: v1.ServiceSpec{
					Selector: map[string]string{
						"app": "pod2",
					},
				},
			}
			filteredPodList = ctxt.ListPodsByServiceSelector(&service)
			Expect(len(filteredPodList)).To(Equal(0), "Expected to find 0 pods with matching label but found: %d pods", len(filteredPodList))
		})
	})

	ginkgo.Context("Checking if we are able to skip unrelated pod events", func() {
		ginkgo.It("should be able to select related pods", func() {
			// start context for syncing
			runErr := ctxt.Run(stopChannel, true, environment.GetFakeEnv())
			Expect(runErr).ToNot(HaveOccurred())

			// create a POD with labels
			_, err := k8sClient.CoreV1().Pods(ingressNS).Create(context.TODO(), pod, metav1.CreateOptions{})
			Expect(err).ToNot(HaveOccurred(), "Unable to create pod resource due to: %v", err)

			// create a service with label
			servicePort := tests.NewServicePortsFixture()
			service := tests.NewServiceFixture(*servicePort...)
			service.Namespace = ingressNS
			_, err = k8sClient.CoreV1().Services(ingressNS).Create(context.TODO(), service, metav1.CreateOptions{})
			Expect(err).ToNot(HaveOccurred(), "Unable to create service resource due to: %v", err)

			// wait for sync
			waitContextSync(ctxt, ingress, pod, service)

			// check that ctxt synced the service
			Expect(len(ctxt.ListServices())).To(Equal(1), "Context was not able to sync in time")

			// run IsPodReferencedByAnyIngress: true
			Expect(ctxt.IsPodReferencedByAnyIngress(pod)).To(BeTrue(), "Expected is Pod is selected by the service and ingress.")
		})

		ginkgo.It("should be able to skip unrelated pods", func() {
			// start context for syncing
			runErr := ctxt.Run(stopChannel, true, environment.GetFakeEnv())
			Expect(runErr).ToNot(HaveOccurred())

			// modify the labels on the POD
			pod.Labels = map[string]string{
				"random": "random",
			}
			_, err := k8sClient.CoreV1().Pods(ingressNS).Create(context.TODO(), pod, metav1.CreateOptions{})
			Expect(err).ToNot(HaveOccurred(), "Unable to create pod resource due to: %v", err)

			// create a service with label
			servicePort := tests.NewServicePortsFixture()
			service := tests.NewServiceFixture(*servicePort...)
			service.Namespace = ingressNS
			_, err = k8sClient.CoreV1().Services(ingressNS).Create(context.TODO(), service, metav1.CreateOptions{})
			Expect(err).ToNot(HaveOccurred(), "Unable to create service resource due to: %v", err)

			// wait for sync
			waitContextSync(ctxt, ingress, pod, service)

			// check that ctxt synced the service
			Expect(len(ctxt.ListServices())).To(Equal(1), "Context was not able to sync in time")

			// run IsPodReferencedByAnyIngress: false
			Expect(ctxt.IsPodReferencedByAnyIngress(pod)).To(BeFalse(), "Expected is Pod is not selected by the service and ingress.")
		})
	})

	ginkgo.Context("Checking if we are able to skip unrelated endpoints events", func() {
		ginkgo.It("should be able to select related endpoints", func() {
			// start context for syncing
			runErr := ctxt.Run(stopChannel, true, environment.GetFakeEnv())
			Expect(runErr).ToNot(HaveOccurred())

			endpoints := tests.NewEndpointsFixture()
			endpoints.Namespace = ingressNS

			// create a POD with labels
			_, err := k8sClient.CoreV1().Endpoints(ingressNS).Create(context.TODO(), endpoints, metav1.CreateOptions{})
			Expect(err).ToNot(HaveOccurred(), "Unable to create endpoints resource due to: %v", err)

			// create a service with label
			servicePort := tests.NewServicePortsFixture()
			service := tests.NewServiceFixture(*servicePort...)
			service.Namespace = ingressNS
			_, err = k8sClient.CoreV1().Services(ingressNS).Create(context.TODO(), service, metav1.CreateOptions{})
			Expect(err).ToNot(HaveOccurred(), "Unable to create service resource due to: %v", err)

			// wait for sync
			waitContextSync(ctxt, ingress, service, endpoints)

			// check that ctxt synced the service
			Expect(len(ctxt.ListServices())).To(Equal(1), "Context was not able to sync in time")

			// run IsPodReferencedByAnyIngress: true
			Expect(ctxt.IsEndpointReferencedByAnyIngress(endpoints)).To(BeTrue(), "Expected is endpoints is selected by the service and ingress.")
		})

		ginkgo.It("should be able to skip unrelated endpoints", func() {
			// start context for syncing
			runErr := ctxt.Run(stopChannel, true, environment.GetFakeEnv())
			Expect(runErr).ToNot(HaveOccurred())

			endpoints := tests.NewEndpointsFixture()
			endpoints.Name = "random"
			endpoints.Namespace = ingressNS

			// create a POD with labels
			_, err := k8sClient.CoreV1().Endpoints(ingressNS).Create(context.TODO(), endpoints, metav1.CreateOptions{})
			Expect(err).ToNot(HaveOccurred(), "Unable to create endpoints resource due to: %v", err)

			// create a service with label
			servicePort := tests.NewServicePortsFixture()
			service := tests.NewServiceFixture(*servicePort...)
			service.Namespace = ingressNS
			_, err = k8sClient.CoreV1().Services(ingressNS).Create(context.TODO(), service, metav1.CreateOptions{})
			Expect(err).ToNot(HaveOccurred(), "Unable to create service resource due to: %v", err)

			// wait for sync
			waitContextSync(ctxt, ingress, service, endpoints)

			// check that ctxt synced the service
			Expect(len(ctxt.ListServices())).To(Equal(1), "Context was not able to sync in time")

			// run IsPodReferencedByAnyIngress: true
			Expect(ctxt.IsEndpointReferencedByAnyIngress(endpoints)).To(BeFalse(), "Expected is endpoints is not selected by the service and ingress.")
		})
	})

	ginkgo.Context("Checking AddIngressStatus and RemoveIngressStatus", func() {
		ip := IPAddress("address")
		ginkgo.It("adds IP when not present and then removes", func() {
			// add test
			err := ctxt.UpdateIngressStatus(*ingress, ip)
			Expect(err).ToNot(HaveOccurred())
			updatedIngress, _ := k8sClient.NetworkingV1().Ingresses(ingress.Namespace).Get(context.TODO(), ingress.Name, metav1.GetOptions{})
			Expect(updatedIngress.Status.LoadBalancer.Ingress).Should(ContainElement(networking.IngressLoadBalancerIngress{
				Hostname: "",
				IP:       string(ip),
			}))
			Expect(len(updatedIngress.Status.LoadBalancer.Ingress)).To(Equal(1))
		})

		ginkgo.It("doesn't add IP again when already present", func() {
			// add
			err := ctxt.UpdateIngressStatus(*ingress, ip)
			Expect(err).ToNot(HaveOccurred())
			// add again
			err = ctxt.UpdateIngressStatus(*ingress, ip)
			Expect(err).ToNot(HaveOccurred())
			updatedIngress, _ := k8sClient.NetworkingV1().Ingresses(ingress.Namespace).Get(context.TODO(), ingress.Name, metav1.GetOptions{})
			Expect(updatedIngress.Status.LoadBalancer.Ingress).Should(ContainElement(networking.IngressLoadBalancerIngress{
				Hostname: "",
				IP:       string(ip),
			}))
			Expect(len(updatedIngress.Status.LoadBalancer.Ingress)).To(Equal(1))
		})
	})

	ginkgo.Context("Filtering Ingress Resources", func() {
		ginkgo.It("keep ingress, which does not have rules, but has a default backend", func() {
			ingr := tests.GetVerySimpleIngress()
			ingrList := []*networking.Ingress{
				ingr,
			}
			finalList := ctxt.filterAndSort(ingrList)
			Expect(finalList).To(ContainElement(ingr))
		})
	})

	ginkgo.Context("Check IsIstioGatewayIngress", func() {
		ginkgo.BeforeEach(func() {
			ctxt.ingressClassControllerName = environment.DefaultIngressClassController
		})

		ginkgo.It("returns error when gateway has no annotations", func() {
			gateway := &v1alpha3.Gateway{}
			actual := ctxt.IsIstioGatewayIngress(gateway)
			Expect(actual).To(Equal(false))
		})

		ginkgo.It("returns true with correct annotation", func() {
			gateway := &v1alpha3.Gateway{
				ObjectMeta: metav1.ObjectMeta{
					Annotations: map[string]string{
						annotations.IstioGatewayKey: environment.DefaultIngressClassController,
					},
				},
			}
			actual := ctxt.IsIstioGatewayIngress(gateway)
			Expect(actual).To(Equal(true))
		})
	})

	ginkgo.Context("Check IsApplicationGatewayIngress", func() {
		ginkgo.BeforeEach(func() {
			ctxt.ingressClassControllerName = environment.DefaultIngressClassController
		})

		ginkgo.It("returns error when ingress has no annotations", func() {
			ing := &networking.Ingress{}
			actual := ctxt.IsIngressClass(ing)
			Expect(actual).To(Equal(false))
		})

		ginkgo.It("returns true with correct annotation", func() {
			actual := ctxt.IsIngressClass(ingress)
			Expect(actual).To(Equal(true))
		})

		ginkgo.It("returns true with correct annotation", func() {
			ingress.Annotations[annotations.IngressClassKey] = "custom-class"
			ctxt.ingressClassControllerName = "custom-class"
			actual := ctxt.IsIngressClass(ingress)
			Expect(actual).To(Equal(true))
		})

		ginkgo.It("returns false with incorrect annotation", func() {
			ingress.Annotations[annotations.IngressClassKey] = "custom-class"
			actual := ctxt.IsIngressClass(ingress)
			Expect(ctxt.ingressClassControllerName).To(Equal(environment.DefaultIngressClassController))
			Expect(actual).To(Equal(false))
		})
	})

	ginkgo.Context("Check Ingress Class Resource is used correctly for filtering ingress", func() {
		ginkgo.BeforeEach(func() {
			// create and ingress class in k8s
			ingressClass := tests.GetIngressClass()
			ctxt.kubeClient.NetworkingV1().IngressClasses().Create(context.TODO(), ingressClass, metav1.CreateOptions{})

			// update ingress resource to use ingress class name
			delete(ingress.Annotations, annotations.IngressClassKey)
			ingress.Spec.IngressClassName = to.StringPtr(environment.DefaultIngressClassResourceName)
			_, err := k8sClient.NetworkingV1().Ingresses(ingressNS).Update(context.TODO(), ingress, metav1.UpdateOptions{})
			Expect(err).ToNot(HaveOccurred(), "Unabled to update stored ingresses resource due to: %v", err)

			// configure context to enable ingress class resource
			ctxt.ingressClassResourceEnabled = true
			ctxt.ingressClassResourceName = tests.IngressClassResourceName
			ctxt.ingressClassControllerName = tests.IngressClassController
			ctxt.ingressClassResourceDefault = false
		})

		ginkgo.It("Should not filter ingress based on ingress class resource if feature is disabled", func() {
			// start the informers. This will sync the cache with the latest ingress.
			runErr := ctxt.Run(stopChannel, true, environment.GetFakeEnv())
			Expect(runErr).ToNot(HaveOccurred())

			// disable ingress class feature
			ctxt.ingressClassResourceEnabled = false

			// ensure that ingress is present in the informer cache
			ingressListInterface := ctxt.Caches.Ingress.List()
			Expect(len(ingressListInterface)).To(Equal(1), "Expected to have a single ingress in the cache but found: %d ingresses", len(ingressListInterface))

			// check that IsIngressClass is true for ingress
			Expect(ctxt.IsIngressClass(ingress)).To(BeFalse(), "Expected to not match ingress filter")

			// check that ListHTTPIngresses is able to filter the ingress with the ingress class
			testIngresses := ctxt.ListHTTPIngresses()
			Expect(len(testIngresses)).To(Equal(0), "Expected no ingress in the k8scontext but found: %d ingresses", len(testIngresses))
		})

		ginkgo.It("(backward compatibility) Should filter both Ingress with annotation or matching Ingress Class resource", func() {
			// add another ingress that doesn't match the expected ingress class
			ingressWithIngressClassAnnotation := tests.NewIngressTestFixture(ingressNS, "other-ingress")
			_, err := ctxt.kubeClient.NetworkingV1().Ingresses(ingressNS).Create(context.TODO(), &ingressWithIngressClassAnnotation, metav1.CreateOptions{})
			Expect(err).ToNot(HaveOccurred())

			// start the informers. This will sync the cache with the latest ingress.
			runErr := ctxt.Run(stopChannel, true, environment.GetFakeEnv())
			Expect(runErr).ToNot(HaveOccurred())

			// ensure that ingress is present in the informer cache
			ingressListInterface := ctxt.Caches.Ingress.List()
			Expect(len(ingressListInterface)).To(Equal(2), "Expected to have a single ingress in the cache but found: %d ingresses", len(ingressListInterface))

			// check that IsIngressClass is true for ingress
			Expect(ctxt.IsIngressClass(ingress)).To(BeTrue(), "Expected ingress to be of matching ingress class")
			Expect(ctxt.IsIngressClass(&ingressWithIngressClassAnnotation)).To(BeTrue(), "Expected ingress to be of matching ingress class")

			// check that ListHTTPIngresses is able to filter the ingress with the ingress class
			testIngresses := ctxt.ListHTTPIngresses()
			Expect(len(testIngresses)).To(Equal(2), "Expected to have a single ingress in the k8scontext but found: %d ingresses", len(testIngresses))

			// make sure the ingress we got is the ingress we stored.
			Expect(testIngresses[0]).To(Equal(ingress), "Expected to retrieve the same ingress that we inserted, but it seems we found the following ingress: %v", testIngresses[0])
			Expect(testIngresses[1]).To(Equal(&ingressWithIngressClassAnnotation), "Expected to retrieve the same ingress that we inserted, but it seems we found the following ingress: %v", testIngresses[1])
		})

		ginkgo.It("Should not match other ingress classes", func() {
			// add a second ingress class
			otherIngressClass := tests.GetIngressClass()
			otherIngressClass.Name = "other-ingress-class"
			_, err := ctxt.kubeClient.NetworkingV1().IngressClasses().Create(context.TODO(), otherIngressClass, metav1.CreateOptions{})
			Expect(err).ToNot(HaveOccurred())

			// add a new ingress for this other class
			ingressForOtherIngressClass := tests.GetVerySimpleIngress()
			ingressForOtherIngressClass.Spec.IngressClassName = to.StringPtr(otherIngressClass.Name)

			delete(ingressForOtherIngressClass.Annotations, annotations.IngressClassKey)
			_, err = ctxt.kubeClient.NetworkingV1().Ingresses(ingressNS).Create(context.TODO(), ingressForOtherIngressClass, metav1.CreateOptions{})
			Expect(err).ToNot(HaveOccurred())

			// start the informers. This will sync the cache with the latest ingress.
			runErr := ctxt.Run(stopChannel, true, environment.GetFakeEnv())
			Expect(runErr).ToNot(HaveOccurred())

			// ensure that ingress is present in the informer cache
			ingressListInterface := ctxt.Caches.Ingress.List()
			Expect(len(ingressListInterface)).To(Equal(2), "Expected to have a single ingress in the cache but found: %d ingresses", len(ingressListInterface))

			// check that both ingress classes are present in the informer cache
			classList := ctxt.Caches.IngressClass.List()
			Expect(len(classList)).To(Equal(2), "Expected two ingress classess but found: %d", len(classList))

			// check that IsIngressClass is true for ingress
			Expect(ctxt.IsIngressClass(ingressForOtherIngressClass)).To(BeFalse(), "Expected ingress to not match ingress class")

			// check that ListHTTPIngresses is able to filter the ingress with the ingress class
			testIngresses := ctxt.ListHTTPIngresses()
			Expect(len(testIngresses)).To(Equal(1), "Expected to have a single ingress in the k8scontext but found: %d ingresses", len(testIngresses))

			// make sure the ingress we got is the ingress we stored.
			Expect(testIngresses[0]).To(Equal(ingress), "Expected to retrieve the same ingress that we inserted, but it seems we found the following ingress: %v", testIngresses[0])
		})

		ginkgo.It("should not look up an IngressClass that AGIC does not own", func() {
			runErr := ctxt.Run(stopChannel, true, environment.GetFakeEnv())
			Expect(runErr).ToNot(HaveOccurred())

			// an ingress for a class that does not exist in the cluster, e.g. no nginx controller installed
			ingressForMissingClass := tests.GetVerySimpleIngress()
			ingressForMissingClass.Spec.IngressClassName = to.StringPtr("nginx")
			delete(ingressForMissingClass.Annotations, annotations.IngressClassKey)

			fakeClient := k8sClient.(*testclient.Clientset)
			fakeClient.ClearActions()
			Expect(ctxt.IsIngressClass(ingressForMissingClass)).To(BeFalse(), "Expected ingress to not match ingress class")
			for _, action := range fakeClient.Actions() {
				Expect(action.Matches("get", "ingressclasses")).To(BeFalse(), "Expected no IngressClass lookup for a class AGIC does not own, got %v", action)
			}
		})

		ginkgo.It("should match ingress without ingressClass if AGIC is marked as default", func() {
			// add another ingress that doesn't match the expected ingress class
			ingressWithoutIngressClass := tests.NewIngressTestFixture(ingressNS, "other-ingress")
			delete(ingressWithoutIngressClass.Annotations, annotations.IngressClassKey)
			_, err := ctxt.kubeClient.NetworkingV1().Ingresses(ingressNS).Create(context.TODO(), &ingressWithoutIngressClass, metav1.CreateOptions{})
			Expect(err).ToNot(HaveOccurred())

			// start the informers. This will sync the cache with the latest ingress.
			runErr := ctxt.Run(stopChannel, true, environment.GetFakeEnv())
			Expect(runErr).ToNot(HaveOccurred())

			// mark AGIC as default ingress class
			ctxt.ingressClassResourceDefault = true

			// ensure that ingress is present in the informer cache
			ingressListInterface := ctxt.Caches.Ingress.List()
			Expect(len(ingressListInterface)).To(Equal(2), "Expected to have a single ingress in the cache but found: %d ingresses", len(ingressListInterface))

			// check that IsIngressClass is true for ingress
			Expect(ctxt.IsIngressClass(ingress)).To(BeTrue(), "Expected ingress to be of matching ingress class")
			Expect(ctxt.IsIngressClass(&ingressWithoutIngressClass)).To(BeTrue(), "Expected ingress to be of matching ingress class")

			// check that ListHTTPIngresses is able to filter the ingress with the ingress class
			testIngresses := ctxt.ListHTTPIngresses()
			Expect(len(testIngresses)).To(Equal(2), "Expected to have a single ingress in the k8scontext but found: %d ingresses", len(testIngresses))

			// make sure the ingress we got is the ingress we stored.
			Expect(testIngresses[0]).To(Equal(ingress), "Expected to retrieve the same ingress that we inserted, but it seems we found the following ingress: %v", testIngresses[0])
			Expect(testIngresses[1]).To(Equal(&ingressWithoutIngressClass), "Expected to retrieve the same ingress that we inserted, but it seems we found the following ingress: %v", testIngresses[1])
		})
	})

	ginkgo.Context("Checking when server doesn't support v1/ingress", func() {

		ginkgo.BeforeEach(func() {
			// Create a `k8scontext` to start listening to ingress resources.
			IsNetworkingV1PackageSupported = false
			ctxt = NewContext(k8sClient, crdClient, multiClusterCrdClient, istioCrdClient, []string{ingressNS}, 1000*time.Second, metricstore.NewFakeMetricStore(), environment.GetFakeEnv())

			Expect(ctxt).ShouldNot(BeNil(), "Unable to create `k8scontext`")
		})

		// e2e covers tests that make sure that v1beta1/ingress works with AGIC
		ginkgo.It("should start context successfully", func() {
			// start the informers. This will sync the cache with the latest ingress.
			runErr := ctxt.Run(stopChannel, true, environment.GetFakeEnv())
			Expect(runErr).ToNot(HaveOccurred())

			// ingress class informer should be nil
			Expect(ctxt.informers.IngressClass).To(BeNil())
			Expect(ctxt.Caches.IngressClass).To(BeNil())
		})
	})
})
