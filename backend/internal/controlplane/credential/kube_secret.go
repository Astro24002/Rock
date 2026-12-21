package credential

import (
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"regexp"
	"strings"
	"time"
)

var ErrClusterUnavailable = errors.New("K8s 集群连接未配置，请检查 API 地址、CA 和 ServiceAccount Token")

func clusterSetting(key, fallback string) string {
	if value := os.Getenv(key); value != "" {
		return value
	}
	return fallback
}

// MapKubeSecret creates a stable, credential-specific Secret and only updates an object owned by this credential.
func PlatformKubeConnection(namespace string) (KubeConfig, []byte, error) {
	const sa = "/var/run/secrets/kubernetes.io/serviceaccount/"
	cfg := KubeConfig{Endpoint: clusterSetting("ROCK_K8S_API_URL", "https://kubernetes.default.svc"), Namespace: namespace}
	token, err := os.ReadFile(clusterSetting("ROCK_K8S_TOKEN_FILE", sa+"token"))
	if err != nil || len(bytes.TrimSpace(token)) == 0 {
		return cfg, nil, ErrClusterUnavailable
	}
	ca, err := os.ReadFile(clusterSetting("ROCK_K8S_CA_FILE", sa+"ca.crt"))
	if err != nil {
		clear(token)
		return cfg, nil, ErrClusterUnavailable
	}
	cfg.CAPEM = string(ca)
	return cfg, token, nil
}

type KubeConfig struct {
	Endpoint  string `json:"endpoint"`
	Namespace string `json:"namespace"`
	CAPEM     string `json:"ca_pem" gorm:"column:ca_pem"`
	Version   int    `json:"version"`
}

var kubeNamespace = regexp.MustCompile(`^[a-z0-9]([-a-z0-9]*[a-z0-9])?$`)

func (c KubeConfig) Client() (*http.Client, error) {
	origin, err := url.Parse(c.Endpoint)
	if err != nil || len(c.Endpoint) > 2048 || origin.Scheme != "https" || origin.Hostname() == "" || origin.User != nil || origin.RawQuery != "" || origin.Fragment != "" || origin.ForceQuery || len(c.Namespace) > 63 || !kubeNamespace.MatchString(c.Namespace) {
		return nil, ErrClusterUnavailable
	}
	var roots *x509.CertPool
	if c.CAPEM != "" {
		roots = x509.NewCertPool()
		if len(c.CAPEM) > 60000 || !roots.AppendCertsFromPEM([]byte(c.CAPEM)) {
			return nil, ErrClusterUnavailable
		}
	}
	transport := &http.Transport{TLSClientConfig: &tls.Config{RootCAs: roots, MinVersion: tls.VersionTLS12}}
	return &http.Client{Transport: transport, Timeout: 8 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}, nil
}

func MapKubeSecret(ctx context.Context, cfg KubeConfig, token []byte, m Metadata, password []byte) (string, error) {
	client, err := cfg.Client()
	if err != nil {
		return "", err
	}
	defer client.CloseIdleConnections()
	namespace := cfg.Namespace
	name := "rock-cred-" + m.ID.String()
	base := strings.TrimRight(cfg.Endpoint, "/") + "/api/v1/namespaces/" + url.PathEscape(namespace) + "/secrets"
	request := func(method, path string, payload []byte) (*http.Response, error) {
		req, err := http.NewRequestWithContext(ctx, method, path, bytes.NewReader(payload))
		if err != nil {
			return nil, ErrClusterUnavailable
		}
		req.Header.Set("Authorization", "Bearer "+string(bytes.TrimSpace(token)))
		req.Header.Set("Content-Type", "application/json")
		res, err := client.Do(req)
		if err != nil {
			return nil, ErrClusterUnavailable
		}
		return res, nil
	}
	labels := map[string]string{"rock.dev/credential-id": m.ID.String(), "rock.dev/team-id": m.TeamID.String()}
	meta := map[string]any{"name": name, "namespace": namespace, "labels": labels}
	res, err := request(http.MethodGet, base+"/"+name, nil)
	if err != nil {
		return "", err
	}
	defer res.Body.Close()
	method, target := http.MethodPost, base
	switch res.StatusCode {
	case http.StatusOK:
		var object struct {
			Metadata struct {
				ResourceVersion string
				Labels          map[string]string
			}
		}
		if json.NewDecoder(res.Body).Decode(&object) != nil || object.Metadata.ResourceVersion == "" || object.Metadata.Labels["rock.dev/credential-id"] != m.ID.String() || object.Metadata.Labels["rock.dev/team-id"] != m.TeamID.String() {
			return "", errors.New("目标 Secret 已被其他资源占用")
		}
		meta["resourceVersion"] = object.Metadata.ResourceVersion
		method, target = http.MethodPut, base+"/"+name
	case http.StatusNotFound:
	default:
		return "", fmt.Errorf("读取 K8s Secret 失败 (HTTP %d)", res.StatusCode)
	}
	kind, data := "Opaque", map[string]string{"token": string(password)}
	switch m.Kind {
	case GitHTTPS:
		kind, data = "kubernetes.io/basic-auth", map[string]string{"username": m.Username, "password": string(password)}
	case Registry:
		auth := base64.StdEncoding.EncodeToString([]byte(m.Username + ":" + string(password)))
		doc, _ := json.Marshal(map[string]any{"auths": map[string]any{strings.TrimPrefix(m.Endpoint, "https://"): map[string]string{"auth": auth}}})
		kind, data = "kubernetes.io/dockerconfigjson", map[string]string{".dockerconfigjson": string(doc)}
	}
	payload, err := json.Marshal(map[string]any{"apiVersion": "v1", "kind": "Secret", "metadata": meta, "type": kind, "stringData": data})
	if err != nil {
		return "", err
	}
	defer clear(payload)
	res, err = request(method, target, payload)
	if err != nil {
		return "", err
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusCreated && res.StatusCode != http.StatusOK {
		return "", fmt.Errorf("写入 K8s Secret 失败 (HTTP %d)", res.StatusCode)
	}
	return name, nil
}
