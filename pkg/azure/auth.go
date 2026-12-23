// -------------------------------------------------------------------------------------------
// Copyright (c) Microsoft Corporation. All rights reserved.
// Licensed under the MIT License. See License.txt in the project root for license information.
// --------------------------------------------------------------------------------------------

package azure

import (
	"time"

	n "github.com/Azure/azure-sdk-for-go/services/network/mgmt/2021-03-01/network"
	"github.com/Azure/go-autorest/autorest"
	"github.com/Azure/go-autorest/autorest/azure"
	"github.com/Azure/go-autorest/autorest/azure/auth"
	"k8s.io/klog/v2"

	"github.com/Azure/application-gateway-kubernetes-ingress/pkg/azure/defaultazurecredential"
	"github.com/Azure/application-gateway-kubernetes-ingress/pkg/utils"
)

// GetAuthorizerWithRetry return azure.Authorizer
func GetAuthorizerWithRetry(authLocation string, useManagedidentity bool, cpConfig *CloudProviderConfig, maxAuthRetryCount int, retryPause time.Duration) (authorizer autorest.Authorizer, err error) {
	utils.Retry(maxAuthRetryCount, retryPause,
		func() (utils.Retriable, error) {
			// Fetch a new token
			authorizer, err = getAuthorizer(authLocation, useManagedidentity, cpConfig)
			return utils.Retriable(true), err
		})
	if err != nil {
		klog.Errorf("Error getting an authorizer %s", err.Error())
		return nil, err
	}
	return authorizer, nil
}

func getAuthorizer(authLocation string, useManagedidentity bool, cpConfig *CloudProviderConfig) (autorest.Authorizer, error) {
	// Authorizer logic:
	// 1. If a file location is provided, use file for authorizer.
	// 2. If the pod uses an AKS identity binding, use workload identity through the identity binding token proxy.
	// 3. If cloud provider is accessible and user didn't enable managed identity, then use cloud provider client id/secret.
	// 4. Fallback is Default Azure Credentials which will try multiple credentials providers like MSI and Workload identity.
	if authLocation != "" {
		klog.V(1).Infof("Creating authorizer from file referenced by environment variable: %s", authLocation)
		return auth.NewAuthorizerFromFile(n.DefaultBaseURI)
	}

	if defaultazurecredential.UsesIdentityBinding() {
		klog.V(1).Info("Creating authorizer using workload identity with an AKS identity binding")
		return defaultazurecredential.NewIdentityBindingAuthorizer()
	}

	if !useManagedidentity && cpConfig != nil {
		klog.V(1).Info("Creating authorizer using Cluster Service Principal.")
		credAuthorizer := auth.NewClientCredentialsConfig(cpConfig.ClientID, cpConfig.ClientSecret, cpConfig.TenantID)

		// Set active directory endpoint using environment
		azureEnv, _ := azure.EnvironmentFromName(cpConfig.Cloud)
		credAuthorizer.AADEndpoint = azureEnv.ActiveDirectoryEndpoint
		credAuthorizer.Resource = azureEnv.ResourceManagerEndpoint

		return credAuthorizer.Authorizer()
	}

	klog.V(1).Info("Creating authorizer using Default Azure Credentials")
	return defaultazurecredential.NewAuthorizer()
}
