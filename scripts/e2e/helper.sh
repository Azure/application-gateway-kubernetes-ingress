function DeleteOtherAGICVersions() {
    [[ -z "${version}" ]] && (
        echo "version is not set"
        exit 1
    )

    list=$(helm ls --all --short -n agic | grep -v agic-${version})
    if [[ $list != "" ]]; then
        helm delete $list -n agic
    fi
}

function InstallAGIC() {
    [[ -z "${version}" ]] && (
        echo "version is not set"
        exit 1
    )

   [[ -z "${applicationGatewayId}" ]] && (
        echo "applicationGatewayId is not set"
        exit 1
    )
    [[ -z "${identityResourceId}" ]] && (
        echo "identityResourceId is not set"
        exit 1
    )
    [[ -z "${identityClientId}" ]] && (
        echo "identityClientId is not set"
        exit 1
    )

    DeleteOtherAGICVersions || true

    kubectl create namespace agic || true

    # clean up brownfield namespace if exist
    kubectl delete ns test-brownfield-ns || true

    echo "Installing BuildId ${version}"

    helm repo add staging https://appgwingress.blob.core.windows.net/ingress-azure-helm-package-staging/
    helm repo update

    # AAD pod identity is taking time to assign identity. Timeout is set to 120 sec
    helm upgrade --install agic-${version} staging/ingress-azure \
        -f ./helm-config-with-prohibited-rules.yaml \
        --set appgw.applicationGatewayID=${applicationGatewayId} \
        --set armAuth.type=workloadIdentity \
        --set armAuth.identityClientID=${identityClientId} \
        --set kubernetes.ingressClass="$1" \
        "${@:2}" \
        --timeout 120s \
        --wait \
        -n agic \
        --version ${version}
}

# InstallAGICWithIdentityBinding installs AGIC so that it gets its tokens through an AKS identity binding.
function InstallAGICWithIdentityBinding() {
    SetupIdentityBinding

    InstallAGIC "" --set-string 'kubernetes.podAnnotations.azure\.workload\.identity/use-identity-binding=true'
}

# Verify the API server rather than the context name, which can be a local alias.
function ValidateIdentityBindingCluster() {
    if [[ -z "${aksResourceGroup}" || -z "${aksClusterName}" ]]; then
        echo "Set aksResourceGroup and aksClusterName for identity binding tests" >&2
        return 1
    fi
    if ! az aks identity-binding --help >/dev/null 2>&1; then
        echo "az aks identity-binding isn't available. Install the aks-preview Azure CLI extension" >&2
        return 1
    fi
    if [[ -n "${HELM_KUBECONTEXT}" || -n "${HELM_KUBEAPISERVER}" ]]; then
        echo "Unset HELM_KUBECONTEXT and HELM_KUBEAPISERVER so Helm uses the current kubectl context" >&2
        return 1
    fi

    # The Go runner reads one file and runs from a different working directory.
    export KUBECONFIG="${KUBECONFIG:-${HOME}/.kube/config}"
    if [[ "${KUBECONFIG}" == *:* ]]; then
        echo "Set KUBECONFIG to a single file for identity binding tests" >&2
        return 1
    fi
    if [[ "${KUBECONFIG}" != /* ]]; then
        export KUBECONFIG="${PWD}/${KUBECONFIG}"
    fi

    local server hosts host
    server=$(kubectl config view --minify -o jsonpath='{.clusters[0].cluster.server}') || return 1
    server=${server%/}
    hosts=$(az aks show --resource-group "${aksResourceGroup}" --name "${aksClusterName}" \
        --query '[fqdn, privateFqdn] | [?@]' -o tsv) || return 1
    while IFS= read -r host; do
        if [[ -n "${host}" && "${server%:443}" == "https://${host}" ]]; then
            return 0
        fi
    done <<< "${hosts}"

    echo "The current Kubernetes API server does not match AKS cluster ${aksResourceGroup}/${aksClusterName}. Check KUBECONFIG." >&2
    return 1
}

# SetupIdentityBinding creates the binding from identityResourceId, but finds it, names it and grants RBAC with
# identityClientId, so check they're the same identity before changing anything.
function ValidateIdentityBindingIdentity() {
    local resolvedClientId
    resolvedClientId=$(az identity show --ids "${identityResourceId}" --query clientId -o tsv) || return 1
    if [[ -z "${resolvedClientId}" || "${resolvedClientId,,}" != "${identityClientId,,}" ]]; then
        echo "identityClientId doesn't match the client ID of the identity in identityResourceId" >&2
        return 1
    fi

    # The binding lookup and the RBAC rule compare client IDs exactly, so use the form Azure returns.
    identityClientId="${resolvedClientId,,}"
}

# SetupIdentityBinding binds the AGIC identity to the cluster with an AKS identity binding and allows the
# service account of the AGIC release installed by InstallAGIC to use it.
function SetupIdentityBinding() {
    [[ -z "${version}" ]] && (
        echo "version is not set"
        exit 1
    )
    [[ -z "${identityResourceId}" ]] && (
        echo "identityResourceId is not set"
        exit 1
    )
    [[ -z "${identityClientId}" ]] && (
        echo "identityClientId is not set"
        exit 1
    )
    existingBindings=$(az aks identity-binding list \
        --resource-group "${aksResourceGroup}" \
        --cluster-name "${aksClusterName}" \
        --query "length([?properties.managedIdentity.clientId=='${identityClientId}'])" \
        -o tsv)
    if [[ "${existingBindings}" == "0" ]]; then
        # One binding per identity, so a rerun with a different identity doesn't replace an earlier binding.
        # Binding names are lowercase letters and digits.
        bindingName="agice2e$(echo "${identityClientId}" | tr -d '-' | tr '[:upper:]' '[:lower:]')"
        az aks identity-binding create \
            --resource-group "${aksResourceGroup}" \
            --cluster-name "${aksClusterName}" \
            --name "${bindingName}" \
            --managed-identity-resource-id "${identityResourceId}"
    fi

    kubectl create namespace agic || true

    # Get the service account name from the chart so it matches what InstallAGIC creates.
    helm repo add staging https://appgwingress.blob.core.windows.net/ingress-azure-helm-package-staging/
    helm repo update
    serviceAccountName=$(helm template agic-${version} staging/ingress-azure \
        -f ./helm-config-with-prohibited-rules.yaml \
        --set appgw.applicationGatewayID=${applicationGatewayId} \
        --set armAuth.type=workloadIdentity \
        --set armAuth.identityClientID=${identityClientId} \
        --show-only templates/serviceaccount.yaml \
        --version ${version} | awk '/^  name: /{print $2; exit}')
    if [[ -z "${serviceAccountName}" ]]; then
        echo "Couldn't get the AGIC service account name from the chart"
        exit 1
    fi

    kubectl apply -f - <<EOF
apiVersion: rbac.authorization.k8s.io/v1
kind: ClusterRole
metadata:
  name: agic-e2e-use-managed-identity
rules:
  - apiGroups: ["cid.wi.aks.azure.com"]
    resources: ["${identityClientId}"]
    verbs: ["use-managed-identity"]
---
apiVersion: rbac.authorization.k8s.io/v1
kind: ClusterRoleBinding
metadata:
  name: agic-e2e-use-managed-identity
roleRef:
  apiGroup: rbac.authorization.k8s.io
  kind: ClusterRole
  name: agic-e2e-use-managed-identity
subjects:
  - kind: ServiceAccount
    name: ${serviceAccountName}
    namespace: agic
EOF

    # After the first identity binding on a cluster, AKS updates the workload identity webhook. Pods that the previous
    # webhook mutates don't get the identity binding settings and can't get tokens, so wait for the updated webhook.
    for i in $(seq 1 60); do
        injectedEnv=$(kubectl run identity-binding-webhook-probe \
            --namespace agic \
            --image mcr.microsoft.com/azurelinux/base/core:3.0 \
            --restart Never \
            --labels azure.workload.identity/use=true \
            --annotations azure.workload.identity/use-identity-binding=true \
            --dry-run=server \
            -o jsonpath='{.spec.containers[*].env[*].name}' 2>/dev/null || true)
        if [[ " ${injectedEnv} " == *" AZURE_KUBERNETES_TOKEN_PROXY "* ]]; then
            return 0
        fi

        echo "Waiting for the workload identity webhook to support identity bindings... ${i}"
        sleep 10
    done

    echo "The workload identity webhook doesn't inject identity binding settings. Check that the cluster has the OIDC issuer and workload identity enabled"
    exit 1
}

function SetupApplicationGateway() {
    [[ -z "${version}" ]] && (
        echo "version is not set"
        exit 1
    )
    [[ -z "${applicationGatewayId}" ]] && (
        echo "applicationGatewayId is not set"
        exit 1
    )
    [[ -z "${identityResourceId}" ]] && (
        echo "identityResourceId is not set"
        exit 1
    )
    [[ -z "${identityClientId}" ]] && (
        echo "identityClientId is not set"
        exit 1
    )

    gatewayName=$(echo $applicationGatewayId | cut -d'/' -f9)
    groupName=$(echo $applicationGatewayId | cut -d'/' -f5)

    az network application-gateway probe create \
        --gateway-name $gatewayName \
        --resource-group $groupName \
        --name msProbe \
        --path / \
        --protocol Https \
        --host www.microsoft.com \
        --interval 30 \
        --timeout 30 \
        --threshold 3

    az network application-gateway http-settings create \
        --gateway-name $gatewayName \
        --resource-group $groupName \
        --name msSettings \
        --port 443 \
        --protocol Https \
        --cookie-based-affinity Disabled \
        --timeout 30 \
        --probe msProbe \
        --path "/"

    az network application-gateway address-pool create \
        --gateway-name $gatewayName \
        --resource-group $groupName \
        --name msPool \
        --servers www.microsoft.com
    
    az network application-gateway address-pool create \
        --gateway-name $gatewayName \
        --resource-group $groupName \
        --name msEmpty
    
    az network application-gateway url-path-map create \
        --gateway-name $gatewayName \
        --resource-group $groupName \
        --name msPathMap \
        --rule-name msPathRule \
        --paths "/landing/*" \
        --address-pool msPool \
        --default-address-pool msEmpty \
        --http-settings msSettings \
        --default-http-settings msSettings

    az network application-gateway http-listener create \
        --gateway-name $gatewayName \
        --resource-group $groupName \
        --name msListener \
        --frontend-ip appGatewayFrontendIP \
        --frontend-port fake-prod-fp-80 \
        --host-names www.microsoft.com \

    az network application-gateway rule create \
        --gateway-name $gatewayName \
        --resource-group $groupName \
        --name msRule \
        --http-settings msSettings \
        --address-pool msPool \
        --http-listener msListener \
        --rule-type  PathBasedRouting \
        --url-path-map msPathMap \
        --priority 1
}

function EvaluateTestStatus() {
    failedCount=$(grep "type=\"Failure\"" report.*.xml | wc -l | cut -d' ' -f8)
    if [[ failedCount -ne 0 ]]; then
        exit 1
    fi

    exit 0
}
