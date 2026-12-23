# Testing the controller

* [Unit Tests](#unit-tests)
* [E2E Tests](#e2e-tests)
* [Testing Tips](#testing-tips)

## Unit Tests

As is the convention in go, unit tests for the `.go` file you want to test live in the same folder and end with `_test.go`.
We use the `ginkgo`/`gomega`  testing framework for writing the tests.

To execute the tests, use

```bash
go test -v -tags unittest ./...
```

## E2E Tests

E2E tests are going to test the specific scenarios with a real AKS and App Gateway setup with AGIC installed on it.

E2E tests are automatically run every day 3 AM in the morning using an [E2E pipeline](https://dev.azure.com/azure/application-gateway-kubernetes-ingress/_release?_a=releases&view=mine&definitionId=14).

If you have cluster with AGIC installed, you can run e2e tests simply by:

```bash
go test -v -tags e2e ./...
```

You can also execute the `run-e2e.sh` which is used in the E2E pipeline to invoke the tests. This script will install AGIC with the version provided.

```bash
export version="<agic-version>"
export applicationGatewayId="<resource-id>"
export identityResourceId="<agic-identity-resource-id>"
export identityClientId="<agic-identity-client-id>"
export aksResourceGroup="<aks-resource-group>"
export aksClusterName="<aks-cluster-name>"

(cd scripts/e2e && ./run-e2e.sh)
```

Use a single kubeconfig file (default: `$HOME/.kube/config`) and unset `HELM_KUBECONTEXT` and `HELM_KUBEAPISERVER`. Before changing the gateway or cluster, the script checks that the current context's API server matches the public or private FQDN of the specified AKS cluster in the active Azure subscription.

### Identity bindings

`run-e2e.sh` also tests AGIC with an [AKS identity binding](https://learn.microsoft.com/azure/aks/identity-bindings-concepts). This needs a cluster with the OIDC issuer and workload identity enabled, and the `aks-preview` Azure CLI extension, which provides `az aks identity-binding`. The script checks for the extension before it changes anything.

The `e2e` and `e2eingressclass` tests use standard workload identity. After they run, the script binds the AGIC identity to the cluster if it isn't already bound, allows the AGIC service account to use it, and reinstalls AGIC with the `azure.workload.identity/use-identity-binding` pod annotation. It then runs the tests with the `e2eidentitybinding` build tag, which check that AGIC gets its tokens through the identity binding.

## Testing Tips

* If you just want to run a specific set of tests, then an easy way is add `F` (Focus) to the `It`, `Context`, `Describe` directive in the test.
    For example:

    ```go
    FContext("Test obtaining a single certificate for an existing host", func() {
        cb := newConfigBuilderFixture(nil)
        ingress := tests.NewIngressFixture()
        hostnameSecretIDMap := cb.newHostToSecretMap(ingress)
        actualSecret, actualSecretID := cb.getCertificate(ingress, host1, hostnameSecretIDMap)

        It("should have generated the expected secret", func() {
            Expect(*actualSecret).To(Equal("eHl6"))
        })

        It("should have generated the correct secretID struct", func() {
            Expect(*actualSecretID).To(Equal(expectedSecret))
        })
    })
    ```
