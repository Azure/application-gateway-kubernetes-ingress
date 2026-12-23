package defaultazurecredential

import (
	"encoding/json"
	"encoding/pem"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/Azure/go-autorest/autorest"
)

const (
	testClientID      = "11111111-1111-1111-1111-111111111111"
	testTenantID      = "22222222-2222-2222-2222-222222222222"
	testAssertion     = "projected-service-account-token"
	testProxyToken    = "token-from-identity-binding-proxy"
	azureClientID     = "AZURE_CLIENT_ID"
	azureTenantID     = "AZURE_TENANT_ID"
	azureTokenFile    = "AZURE_FEDERATED_TOKEN_FILE"
	azureKubernetesCA = "AZURE_KUBERNETES_CA_DATA"
	azureEnvironment  = "AZURE_ENVIRONMENT"
)

func TestUsesIdentityBinding(t *testing.T) {
	t.Setenv(azureKubernetesTokenProxyEnv, "")
	if UsesIdentityBinding() {
		t.Error("expected no identity binding without " + azureKubernetesTokenProxyEnv)
	}

	t.Setenv(azureKubernetesTokenProxyEnv, "https://identity-binding-proxy.example")
	if !UsesIdentityBinding() {
		t.Error("expected identity binding when " + azureKubernetesTokenProxyEnv + " is set")
	}
}

func TestNewIdentityBindingAuthorizerGetsTokenFromProxy(t *testing.T) {
	var tokenRequests atomic.Int32
	proxy, caPEM := startIdentityBindingProxy(t, func(w http.ResponseWriter, r *http.Request) {
		tokenRequests.Add(1)
		if err := r.ParseForm(); err != nil {
			t.Errorf("parse token request: %v", err)
		}
		if got := r.PostForm.Get("client_assertion"); got != testAssertion {
			t.Errorf("client_assertion = %q, want the projected service account token", got)
		}
		if got := r.PostForm.Get("client_id"); got != testClientID {
			t.Errorf("client_id = %q, want %q", got, testClientID)
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"access_token":"` + testProxyToken + `","expires_in":3600,"token_type":"Bearer"}`))
	})
	setWorkloadIdentityEnv(t)
	t.Setenv(azureKubernetesTokenProxyEnv, proxy.URL)
	t.Setenv(azureKubernetesCA, caPEM)

	authorizer, err := NewIdentityBindingAuthorizer()
	if err != nil {
		t.Fatalf("NewIdentityBindingAuthorizer: %v", err)
	}

	req, err := autorest.Prepare(&http.Request{Header: http.Header{}}, authorizer.WithAuthorization())
	if err != nil {
		t.Fatalf("authorize request: %v", err)
	}
	if got, want := req.Header.Get("Authorization"), "Bearer "+testProxyToken; got != want {
		t.Errorf("Authorization header = %q, want %q", got, want)
	}
	if got := tokenRequests.Load(); got != 1 {
		t.Errorf("identity binding proxy received %d token requests, want 1", got)
	}
}

func TestNewIdentityBindingAuthorizerRequiresWorkloadIdentityConfig(t *testing.T) {
	setWorkloadIdentityEnv(t)
	t.Setenv(azureKubernetesTokenProxyEnv, "https://identity-binding-proxy.example")
	os.Unsetenv(azureTokenFile)

	if _, err := NewIdentityBindingAuthorizer(); err == nil {
		t.Error("expected an error without a projected service account token file")
	}
}

func TestTokenScopeFromEnvironment(t *testing.T) {
	scope := map[string]string{
		"AZUREPUBLICCLOUD":       "https://management.azure.com/.default",
		"AZURECHINACLOUD":        "https://management.chinacloudapi.cn/.default",
		"AZUREUSGOVERNMENTCLOUD": "https://management.usgovcloudapi.net/.default",
	}

	for env, expectedScope := range scope {
		os.Setenv("AZURE_ENVIRONMENT", env)
		scope := tokenScopeFromEnvironment()
		if scope != expectedScope {
			t.Errorf("Expected scope %s, got %s", expectedScope, scope)
		}
	}
}

// setWorkloadIdentityEnv sets the variables the workload identity webhook injects, with a projected token file.
func setWorkloadIdentityEnv(t *testing.T) {
	t.Helper()
	tokenFile := filepath.Join(t.TempDir(), "azure-identity-token")
	if err := os.WriteFile(tokenFile, []byte(testAssertion), 0o600); err != nil {
		t.Fatalf("write token file: %v", err)
	}
	t.Setenv(azureClientID, testClientID)
	t.Setenv(azureTenantID, testTenantID)
	t.Setenv(azureTokenFile, tokenFile)
	t.Setenv(azureEnvironment, "AZUREPUBLICCLOUD")
	t.Setenv("AZURE_KUBERNETES_CA_FILE", "")
	t.Setenv("AZURE_KUBERNETES_SNI_NAME", "")
}

// startIdentityBindingProxy starts a TLS server standing in for the AKS identity binding proxy. It serves the Entra
// discovery documents and hands token requests to tokenHandler. It returns the server and its CA certificate in PEM.
func startIdentityBindingProxy(t *testing.T, tokenHandler http.HandlerFunc) (*httptest.Server, string) {
	t.Helper()
	mux := http.NewServeMux()
	server := httptest.NewTLSServer(mux)
	t.Cleanup(server.Close)

	writeJSON := func(w http.ResponseWriter, v any) {
		w.Header().Set("Content-Type", "application/json")
		if err := json.NewEncoder(w).Encode(v); err != nil {
			t.Errorf("encode response: %v", err)
		}
	}
	mux.HandleFunc("/common/discovery/instance", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, map[string]any{
			"tenant_discovery_endpoint": "https://" + r.Host + "/" + testTenantID + "/v2.0/.well-known/openid-configuration",
			"api-version":               "1.1",
			"metadata": []map[string]any{{
				"preferred_network": r.Host,
				"preferred_cache":   r.Host,
				"aliases":           []string{r.Host},
			}},
		})
	})
	mux.HandleFunc("/{tenant}/v2.0/.well-known/openid-configuration", func(w http.ResponseWriter, r *http.Request) {
		base := "https://" + r.Host + "/" + r.PathValue("tenant")
		writeJSON(w, map[string]any{
			"token_endpoint":                server.URL + "/token",
			"issuer":                        base + "/v2.0",
			"authorization_endpoint":        base + "/oauth2/v2.0/authorize",
			"device_authorization_endpoint": base + "/oauth2/v2.0/devicecode",
		})
	})
	mux.HandleFunc("/token", tokenHandler)
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		t.Errorf("unexpected request to the identity binding proxy: %s %s", r.Method, r.URL.Path)
		http.NotFound(w, r)
	})

	caPEM := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: server.Certificate().Raw})
	return server, strings.TrimSpace(string(caPEM))
}
