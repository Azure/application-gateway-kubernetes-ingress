- [How to try](#how-to-try)
- [v1.9.18](#v1918)
  - [Fixes](#fixes)
- [v1.9.17](#v1917)
  - [Fixes](#fixes)
- [v1.9.16](#v1916)
  - [Fixes](#fixes)
- [v1.9.0](#v170-rc1)
  - [Features](#features)
  - [Fixes](#fixes)

# v1.9.18

## Fixes
* [#1827](https://github.com/Azure/application-gateway-kubernetes-ingress/pull/1827) Update Go to 1.27.5 (security fixes to `encoding/json`, `mime`, `mime/multipart` and `net/http`), `github.com/go-openapi/swag` to v0.27.3 (CVE-2026-93450), `golang.org/x/net` to v0.64.0 (CVE-2026-97044, CVE-2026-97047), and the Azure Linux distroless base image to 3.0.20261128 (OpenSSL 3.3.7-9: CVE-2026-107493, CVE-2026-107496, CVE-2026-88822, CVE-2026-88823, CVE-2026-95692).

# v1.9.17

## Fixes
* [#1825](https://github.com/Azure/application-gateway-kubernetes-ingress/pull/1825) Update Go to 1.27.4 (CVE-2026-97054), `golang.org/x/crypto` to v0.58.1-0.20261009181718-2f1f834330b2 (GO-2026-5932), and the Azure Linux distroless base image to 3.0.20261116.

# v1.9.16

## Fixes
* [#1820](https://github.com/Azure/application-gateway-kubernetes-ingress/pull/1820) Update `golang.org/x/net` to v0.62.0.

# v1.9.0

## Features
* [#1703](https://github.com/Azure/application-gateway-kubernetes-ingress/pull/1703) Application Gateway subnet delegation support

## How to try:
```bash
# Add helm repo / update AGIC repo
helm repo add application-gateway-kubernetes-ingress https://appgwingress.blob.core.windows.net/ingress-azure-helm-package/
helm repo update

# Install
helm install \
  <release-name> \
  -f helm-config.yaml \
  application-gateway-kubernetes-ingress/ingress-azure \
  --version 1.9.0

# or

# Upgrade
# https://github.com/Azure/application-gateway-kubernetes-ingress/blob/master/docs/how-tos/helm-upgrade.md
# --reuse-values   when upgrading, reuse the last release's values and merge in any overrides from the command line via --set and -f. If '--reset-values' is specified, this is ignored

# Install CRDs separately as helm upgrade doesn't install CRDs.
kubectl apply -f https://raw.githubusercontent.com/Azure/application-gateway-kubernetes-ingress/master/helm/ingress-azure/crds/azureapplicationgatewayrewrite.yaml

helm upgrade \
  <release-name> \
  application-gateway-kubernetes-ingress/ingress-azure \
  --reuse-values
  --version 1.9.0
```
