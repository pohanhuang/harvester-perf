package cluster

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"math/big"
	"net"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	"k8s.io/client-go/tools/clientcmd"
)

// testCA returns a self-signed CA as PEM cert and PEM EC key.
func testCA(t *testing.T, cn string) (*x509.Certificate, []byte, []byte) {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	tmpl := &x509.Certificate{
		SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: cn},
		NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(time.Hour),
		IsCA: true, BasicConstraintsValid: true, KeyUsage: x509.KeyUsageCertSign,
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	cert, _ := x509.ParseCertificate(der)
	kder, _ := x509.MarshalECPrivateKey(key)
	return cert, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}),
		pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: kder})
}

func bootstrapServer(t *testing.T, token string, body map[string]any) (addr string, port int) {
	t.Helper()
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if u, p, ok := r.BasicAuth(); !ok || u != "server" || p != token || r.URL.Path != "/v1-rke2/server-bootstrap" {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		_ = json.NewEncoder(w).Encode(body)
	}))
	t.Cleanup(srv.Close)
	host, p, _ := net.SplitHostPort(strings.TrimPrefix(srv.URL, "https://"))
	port, _ = strconv.Atoi(p)
	return host, port
}

func content(b []byte) map[string]string {
	return map[string]string{"Content": base64.StdEncoding.EncodeToString(b)}
}

func TestKubeconfig(t *testing.T) {
	_, serverCA, _ := testCA(t, "server-ca")
	clientCA, clientCAPEM, clientKeyPEM := testCA(t, "client-ca")
	body := map[string]any{"ServerCA": content(serverCA), "ClientCA": content(clientCAPEM), "ClientCAKey": content(clientKeyPEM)}
	addr, port := bootstrapServer(t, "s3cret", body)
	ctx := context.Background()

	b, err := Kubeconfig(ctx, http.DefaultClient, "hvperf-1", addr, "s3cret", port, 6443, 7*24*time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	cfg, err := clientcmd.Load(b)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.CurrentContext != "hvperf-1" || cfg.Clusters["hvperf-1"].Server != "https://"+addr+":6443" ||
		string(cfg.Clusters["hvperf-1"].CertificateAuthorityData) != string(serverCA) {
		t.Fatalf("cluster entry: %+v", cfg.Clusters["hvperf-1"])
	}
	user := cfg.AuthInfos["admin"]
	blk, _ := pem.Decode(user.ClientCertificateData)
	cert, err := x509.ParseCertificate(blk.Bytes)
	if err != nil {
		t.Fatal(err)
	}
	if err := cert.CheckSignatureFrom(clientCA); err != nil {
		t.Fatalf("not signed by client CA: %v", err)
	}
	if cert.Subject.CommonName != "admin" || len(cert.Subject.Organization) != 1 || cert.Subject.Organization[0] != "system:masters" {
		t.Fatalf("subject %v", cert.Subject)
	}
	if len(cert.ExtKeyUsage) != 1 || cert.ExtKeyUsage[0] != x509.ExtKeyUsageClientAuth {
		t.Fatalf("ext key usage %v", cert.ExtKeyUsage)
	}
	if d := time.Until(cert.NotAfter); d < 6*24*time.Hour || d > 8*24*time.Hour {
		t.Fatalf("lifetime %v", d)
	}
	if _, err := clientcmd.RESTConfigFromKubeConfig(b); err != nil {
		t.Fatalf("not a usable kubeconfig: %v", err)
	}

	t.Run("bad token does not leak", func(t *testing.T) {
		_, err := Kubeconfig(ctx, http.DefaultClient, "hvperf-1", addr, "wrong-token", port, 6443, time.Hour)
		if err == nil || strings.Contains(err.Error(), "wrong-token") {
			t.Fatalf("want error without the token, got %v", err)
		}
	})
	t.Run("missing key", func(t *testing.T) {
		addr, port := bootstrapServer(t, "tok", map[string]any{"ServerCA": content(serverCA), "ClientCA": content(clientCAPEM)})
		if _, err := Kubeconfig(ctx, http.DefaultClient, "x", addr, "tok", port, 6443, time.Hour); err == nil || !strings.Contains(err.Error(), "ClientCAKey") {
			t.Fatalf("got %v", err)
		}
	})
}
