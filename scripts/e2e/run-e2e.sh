#!/bin/bash
set -ex

. helper.sh

# Fail before changing the gateway or cluster if the identity binding tests can't run.
ValidateIdentityBindingCluster
ValidateIdentityBindingIdentity

SetupApplicationGateway

InstallAGIC

# run test
go mod init || true
go mod tidy
go test -v -timeout 240m -tags e2e ./... || true
mv ./cmd/runner/report.xml report.e2e.xml

# install with custom tag
InstallAGIC "custom-ingress-class"

go test -v -timeout 240m -tags e2eingressclass ./... || true
mv ./cmd/runner/report.xml report.e2eingressclass.xml

# install with an AKS identity binding
InstallAGICWithIdentityBinding

# Keep the exit status, because the report check below doesn't catch panics or timeouts.
identityBindingTestsFailed=false
go test -v -timeout 240m -tags e2eidentitybinding ./... || identityBindingTestsFailed=true
mv ./cmd/runner/report.xml report.e2eidentitybinding.xml || true

if [[ "${identityBindingTestsFailed}" == "true" ]]; then
    echo "The identity binding tests failed"
    exit 1
fi

EvaluateTestStatus
