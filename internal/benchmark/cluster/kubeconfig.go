package cluster

import (
	"context"
	"crypto"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"math/big"
	"net"
	"net/http"
	"strconv"
	"strings"
	"time"

	"k8s.io/client-go/tools/clientcmd"
	clientcmdapi "k8s.io/client-go/tools/clientcmd/api"
)

// Kubeconfig builds an admin kubeconfig for a seeder-installed cluster the way
// seeder does (pkg/util/client.go GenerateKubeConfig): fetch the RKE2 CAs from
// https://<addr>:<bootstrapPort>/v1-rke2/server-bootstrap with the Cluster token,
// then sign a client cert (O=system:masters, CN=admin) with the client CA.
// Seeder does not store this kubeconfig anywhere.
func Kubeconfig(ctx context.Context, httpc *http.Client, name, addr, token string, bootstrapPort, apiPort int, lifetime time.Duration) ([]byte, error) {
	cas, err := fetchBootstrap(ctx, httpc, addr, token, bootstrapPort)
	if err != nil {
		return nil, err
	}
	caBlock, _ := pem.Decode(cas["ClientCA"])
	if caBlock == nil {
		return nil, errors.New("server-bootstrap ClientCA is not PEM")
	}
	ca, err := x509.ParseCertificate(caBlock.Bytes)
	if err != nil {
		return nil, fmt.Errorf("parse ClientCA: %w", err)
	}
	caKey, err := parseKey(cas["ClientCAKey"])
	if err != nil {
		return nil, fmt.Errorf("parse ClientCAKey: %w", err)
	}

	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return nil, err
	}
	serial, err := rand.Int(rand.Reader, new(big.Int).Lsh(big.NewInt(1), 127))
	if err != nil {
		return nil, err
	}
	now := time.Now()
	tmpl := &x509.Certificate{
		SerialNumber: serial,
		Subject:      pkix.Name{CommonName: "admin", Organization: []string{"system:masters"}},
		NotBefore:    now.Add(-5 * time.Minute),
		NotAfter:     now.Add(lifetime),
		KeyUsage:     x509.KeyUsageDigitalSignature,
		ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth},
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, ca, &key.PublicKey, caKey)
	if err != nil {
		return nil, fmt.Errorf("sign admin cert: %w", err)
	}
	keyDER, err := x509.MarshalECPrivateKey(key)
	if err != nil {
		return nil, err
	}

	cfg := clientcmdapi.NewConfig()
	cfg.Clusters[name] = &clientcmdapi.Cluster{
		Server:                   "https://" + net.JoinHostPort(addr, strconv.Itoa(apiPort)),
		CertificateAuthorityData: cas["ServerCA"],
	}
	cfg.AuthInfos["admin"] = &clientcmdapi.AuthInfo{
		ClientCertificateData: pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}),
		ClientKeyData:         pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: keyDER}),
	}
	cfg.Contexts[name] = &clientcmdapi.Context{Cluster: name, AuthInfo: "admin"}
	cfg.CurrentContext = name
	return clientcmd.Write(*cfg)
}

// fetchBootstrap returns the decoded ServerCA, ClientCA and ClientCAKey. Errors
// never contain the token.
func fetchBootstrap(ctx context.Context, httpc *http.Client, addr, token string, port int) (map[string][]byte, error) {
	url := "https://" + net.JoinHostPort(addr, strconv.Itoa(port)) + "/v1-rke2/server-bootstrap"
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, err
	}
	req.SetBasicAuth("server", token)
	// the bootstrap endpoint is served with the cluster's own CA, which we do not have yet
	c := *httpc
	c.Timeout = 10 * time.Second
	c.Transport = &http.Transport{TLSClientConfig: &tls.Config{InsecureSkipVerify: true}} //nolint:gosec
	resp, err := c.Do(req)
	if err != nil {
		return nil, fmt.Errorf("fetch %s: %s", url, strings.ReplaceAll(err.Error(), token, "***"))
	}
	//nolint: errcheck
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return nil, fmt.Errorf("read %s: %w", url, err)
	}
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("fetch %s: %s", url, resp.Status)
	}
	var raw map[string]struct{ Content string }
	if err := json.Unmarshal(body, &raw); err != nil {
		return nil, fmt.Errorf("decode server-bootstrap: %w", err)
	}
	out := map[string][]byte{}
	for _, k := range []string{"ServerCA", "ClientCA", "ClientCAKey"} {
		v, ok := raw[k]
		if !ok || v.Content == "" {
			return nil, fmt.Errorf("server-bootstrap response has no %s", k)
		}
		b, err := base64.StdEncoding.DecodeString(v.Content)
		if err != nil {
			return nil, fmt.Errorf("decode %s: %w", k, err)
		}
		out[k] = b
	}
	return out, nil
}

func parseKey(b []byte) (crypto.Signer, error) {
	blk, _ := pem.Decode(b)
	if blk == nil {
		return nil, errors.New("not PEM")
	}
	if k, err := x509.ParseECPrivateKey(blk.Bytes); err == nil {
		return k, nil
	}
	if k, err := x509.ParsePKCS1PrivateKey(blk.Bytes); err == nil {
		return k, nil
	}
	k, err := x509.ParsePKCS8PrivateKey(blk.Bytes)
	if err != nil {
		return nil, err
	}
	s, ok := k.(crypto.Signer)
	if !ok {
		return nil, fmt.Errorf("unsupported key type %T", k)
	}
	return s, nil
}
