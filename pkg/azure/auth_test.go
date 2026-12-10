package azure

import (
	"os"
	"time"

	"github.com/Azure/go-autorest/autorest/azure/auth"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

var _ = Describe("Auth Tests", func() {
	When("test getAuthorizer fails", func() {
		BeforeEach(func() {
			os.Setenv(auth.ClientID, "invalid-client-id")
			os.Setenv(auth.Resource, "wwww.example.com")
			os.Unsetenv(auth.TenantID)
			os.Unsetenv(auth.ClientSecret)
		})
		It("getAuthorizer should try and get some authorizer but fail", func() {
			authorizer, err := getAuthorizer("", false, nil)
			Skip("The following tests fail because of the way MSI is setup on Azure Pipelines")
			Ω(err).To(HaveOccurred())
			Ω(authorizer).To(BeNil())
		})
		It("getAuthorizerWithRetry should try and get some authorizer but fail", func() {
			authorizer, err := GetAuthorizerWithRetry("", false, nil, 0, time.Duration(10))
			Skip("The following tests fail because of the way MSI is setup on Azure Pipelines")
			Ω(err).To(HaveOccurred())
			Ω(authorizer).To(BeNil())
		})
	})
	When("authorizer succeeds", func() {
		BeforeEach(func() {
			os.Setenv(auth.ClientID, "guid1")
			os.Setenv(auth.TenantID, "guid2")
			os.Setenv(auth.Resource, "https://management.azure.com/")
			os.Setenv(auth.ClientSecret, "fake-secret")
		})
		It("getAuthorizer should try and get some authorizer", func() {
			authorizer, err := getAuthorizer("", false, nil)
			Ω(err).ToNot(HaveOccurred())
			Ω(authorizer).ToNot(BeNil())
		})

		It("getAuthorizerWithRetry should try and get some authorizer", func() {
			authorizer, err := GetAuthorizerWithRetry("", false, nil, 0, time.Duration(10))
			Ω(err).ToNot(HaveOccurred())
			Ω(authorizer).ToNot(BeNil())
		})

		AfterEach(func() {
			os.Unsetenv(auth.ClientID)
			os.Unsetenv(auth.TenantID)
			os.Unsetenv(auth.ClientSecret)
		})
	})

	When("the pod uses an AKS identity binding", func() {
		const tokenProxyEnv = "AZURE_KUBERNETES_TOKEN_PROXY"
		const tokenFileEnv = "AZURE_FEDERATED_TOKEN_FILE"

		BeforeEach(func() {
			tokenFile, err := os.CreateTemp("", "azure-identity-token")
			Ω(err).ToNot(HaveOccurred())
			Ω(tokenFile.Close()).To(Succeed())
			DeferCleanup(os.Remove, tokenFile.Name())

			GinkgoT().Setenv(auth.ClientID, "guid1")
			GinkgoT().Setenv(auth.TenantID, "guid2")
			GinkgoT().Setenv(tokenFileEnv, tokenFile.Name())
			GinkgoT().Setenv(tokenProxyEnv, "https://identity-binding-proxy.example")
			GinkgoT().Setenv("AZURE_KUBERNETES_CA_FILE", "")
			GinkgoT().Setenv("AZURE_KUBERNETES_CA_DATA", "")
			GinkgoT().Setenv("AZURE_KUBERNETES_SNI_NAME", "")
		})

		It("getAuthorizer should use the identity binding authorizer", func() {
			authorizer, err := getAuthorizer("", true, nil)
			Ω(err).ToNot(HaveOccurred())
			Ω(authorizer).ToNot(BeNil())
		})

		It("getAuthorizer should fail rather than fall back to other credentials when workload identity is incomplete", func() {
			Ω(os.Unsetenv(tokenFileEnv)).To(Succeed())
			authorizer, err := getAuthorizer("", true, nil)
			Ω(err).To(HaveOccurred())
			Ω(authorizer).To(BeNil())
		})

		It("should prefer the identity binding over the cluster service principal", func() {
			cpConfig := &CloudProviderConfig{
				Cloud:        "AzurePublicCloud",
				ClientID:     "cluster-client",
				ClientSecret: "fake-secret",
				TenantID:     "cluster-tenant",
			}
			Ω(os.Unsetenv(tokenFileEnv)).To(Succeed())
			authorizer, err := getAuthorizer("", false, cpConfig)
			Ω(err).To(MatchError(ContainSubstring("no token file specified")))
			Ω(authorizer).To(BeNil())
		})
	})

})
