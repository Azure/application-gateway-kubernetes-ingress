// -------------------------------------------------------------------------------------------
// Copyright (c) Microsoft Corporation. All rights reserved.
// Licensed under the MIT License. See License.txt in the project root for license information.
// --------------------------------------------------------------------------------------------

//go:build e2eidentitybinding
// +build e2eidentitybinding

package runner

import (
	"context"
	"fmt"

	. "github.com/onsi/ginkgo"
	. "github.com/onsi/gomega"

	versioned "github.com/Azure/application-gateway-kubernetes-ingress/pkg/crd_client/agic_crd_client/clientset/versioned"
	v1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes"
	"k8s.io/klog/v2"
)

const identityBindingAuthorizerLog = "Creating authorizer using workload identity with an AKS identity binding"

var _ = Describe("networking-v1-IdentityBinding", func() {
	var (
		clientset *kubernetes.Clientset
		crdClient *versioned.Clientset
		err       error
	)

	Context("AKS Identity Binding", func() {
		BeforeEach(func() {
			clientset, crdClient, err = getClients()
			Expect(err).To(BeNil())

			// Identity bindings need a recent AKS cluster, so fail rather than skip if the check doesn't pass.
			UseNetworkingV1Ingress = supportsNetworkingV1IngressPackage(clientset)
			Expect(UseNetworkingV1Ingress).To(BeTrue(), "couldn't confirm that the cluster supports networking.k8s.io/v1 Ingress")

			Expect(cleanUp(clientset)).To(Succeed())
		})

		AfterEach(func() {
			Expect(cleanUp(clientset)).To(Succeed())
		})

		It("[identity-binding] AGIC should get tokens through the identity binding after it restarts", func() {
			oldPods, err := listAGICPods(clientset)
			Expect(err).To(BeNil())

			klog.Info("Deleting AGIC Pod")
			err = deleteAGICPod(clientset)
			Expect(err).To(BeNil())

			// AGIC isn't ready until it can read the gateway, so a ready pod has already exchanged a token.
			pod, err := waitForNewAGICPodReady(clientset, oldPods)
			Expect(err).To(BeNil())

			klog.Info("Checking that the AGIC pod uses the identity binding token proxy")
			Expect(getContainerEnvValue(pod, "AZURE_KUBERNETES_TOKEN_PROXY")).ToNot(BeEmpty())

			logs, err := getPodLogs(clientset, pod)
			Expect(err).To(BeNil())
			Expect(logs).To(ContainSubstring(identityBindingAuthorizerLog))

			namespaceName := "e2e-identity-binding"
			ns := &v1.Namespace{
				ObjectMeta: metav1.ObjectMeta{
					Name: namespaceName,
				},
			}
			klog.Info("Creating namespace: ", namespaceName)
			_, err = clientset.CoreV1().Namespaces().Create(context.TODO(), ns, metav1.CreateOptions{})
			Expect(err).To(BeNil())

			appYamlPath := "testdata/networking-v1/identity-binding/app.yaml"
			klog.Info("Applying yaml: ", appYamlPath)
			err = applyYaml(clientset, crdClient, namespaceName, appYamlPath)
			Expect(err).To(BeNil())

			klog.Info("Getting public IP from Ingress...")
			publicIP, err := getPublicIP(clientset, namespaceName)
			Expect(err).NotTo(HaveOccurred())
			Expect(publicIP).NotTo(BeEmpty())

			url := fmt.Sprintf("http://%s/status/200", publicIP)
			_, err = makeGetRequest(url, "identity-binding.e2e", 200, true)
			Expect(err).To(BeNil())
		})
	})
})
