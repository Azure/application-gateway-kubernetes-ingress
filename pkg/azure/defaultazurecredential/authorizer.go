package defaultazurecredential

import (
	"context"
	"fmt"
	"os"

	"github.com/Azure/azure-sdk-for-go/sdk/azcore"
	"github.com/Azure/azure-sdk-for-go/sdk/azcore/policy"
	"github.com/Azure/azure-sdk-for-go/sdk/azidentity"
	"github.com/Azure/go-autorest/autorest"
	"github.com/Azure/go-autorest/autorest/azure"
	"k8s.io/klog/v2"
)

// azureKubernetesTokenProxyEnv is set by the Azure workload identity webhook on pods that use an AKS identity binding.
const azureKubernetesTokenProxyEnv = "AZURE_KUBERNETES_TOKEN_PROXY"

// NewAuthorizer returns an autorest.Authorizer that uses the DefaultAzureCredential
// from the Azure SDK for Go.
//
// DefaultAzureCredential uses the following credential types in order in version 1.3 or higher.
//   - [EnvironmentCredential]
//   - [WorkloadIdentityCredential], if environment variable configuration is set by the Azure workload
//     identity webhook. Use [WorkloadIdentityCredential] directly when not using the webhook or needing
//     more control over its configuration.
//   - [ManagedIdentityCredential]
//   - [AzureCLICredential]
func NewAuthorizer() (autorest.Authorizer, error) {
	cred, err := azidentity.NewDefaultAzureCredential(&azidentity.DefaultAzureCredentialOptions{})
	if err != nil {
		return nil, err
	}

	return newBearerAuthorizer(cred), nil
}

// UsesIdentityBinding reports whether the pod is configured to get tokens through an AKS identity binding.
func UsesIdentityBinding() bool {
	return os.Getenv(azureKubernetesTokenProxyEnv) != ""
}

// NewIdentityBindingAuthorizer returns an autorest.Authorizer that uses workload identity through the AKS identity
// binding token proxy. DefaultAzureCredential does not support identity bindings, so this uses
// WorkloadIdentityCredential directly. It never falls back to another credential, such as the node's managed
// identity, so a misconfigured binding fails instead of silently using a different identity.
//
// See https://learn.microsoft.com/azure/aks/identity-bindings-concepts.
func NewIdentityBindingAuthorizer() (autorest.Authorizer, error) {
	cred, err := azidentity.NewWorkloadIdentityCredential(&azidentity.WorkloadIdentityCredentialOptions{
		EnableAzureProxy: true,
	})
	if err != nil {
		return nil, err
	}

	return newBearerAuthorizer(cred), nil
}

func newBearerAuthorizer(cred azcore.TokenCredential) autorest.Authorizer {
	scope := tokenScopeFromEnvironment()
	klog.V(7).Infof("Fetching token with scope %s", scope)
	return autorest.NewBearerAuthorizer(&tokenCredentialWrapper{
		cred:  cred,
		scope: scope,
	})
}

func tokenScopeFromEnvironment() string {
	cloud := os.Getenv("AZURE_ENVIRONMENT")
	env, err := azure.EnvironmentFromName(cloud)
	if err != nil {
		env = azure.PublicCloud
	}

	return fmt.Sprintf("%s.default", env.TokenAudience)
}

type tokenCredentialWrapper struct {
	cred  azcore.TokenCredential
	scope string
}

func (w *tokenCredentialWrapper) OAuthToken() string {
	klog.V(7).Info("Getting Azure token")

	token, err := w.cred.GetToken(context.Background(), policy.TokenRequestOptions{
		Scopes: []string{w.scope},
	})

	if err != nil {
		klog.Error("Error getting Azure token: ", err)
		return ""
	}

	return token.Token
}
