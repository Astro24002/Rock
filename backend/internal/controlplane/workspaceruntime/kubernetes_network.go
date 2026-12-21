package workspaceruntime

import (
	"context"
	"encoding/json"
	"net/http"
	"net/netip"
	"reflect"

	"rock/internal/controlplane/workspace"
)

// KubernetesNetwork limits initial Workspace networking to authorized control
// plane peers, cluster DNS and explicit external HTTPS destinations.
type KubernetesNetwork struct {
	AccessNamespace string            `json:"access_namespace"`
	DNSNamespace    string            `json:"dns_namespace"`
	DNSLabels       map[string]string `json:"dns_labels"`
	HTTPSCIDRs      []string          `json:"https_cidrs"`
	PodCIDRs        []string          `json:"pod_cidrs"`
	ProtectedCIDRs  []string          `json:"protected_cidrs"`
}

type kubeNetworkPolicy struct {
	APIVersion string `json:"apiVersion"`
	Kind       string `json:"kind"`
	Metadata   struct {
		Name              string            `json:"name"`
		Namespace         string            `json:"namespace"`
		UID               string            `json:"uid,omitempty"`
		Labels            map[string]string `json:"labels"`
		Annotations       map[string]string `json:"annotations"`
		DeletionTimestamp *string           `json:"deletionTimestamp,omitempty"`
		OwnerReferences   []json.RawMessage `json:"ownerReferences,omitempty"`
	} `json:"metadata"`
	Spec map[string]any `json:"spec"`
}

const baselinePolicyName = "rock-workspace-default-deny"

func (k *Kubernetes) checkBaselinePolicy(ctx context.Context, client *http.Client) error {
	policy, status, err := k.policyRequest(ctx, client, http.MethodGet, baselinePolicyName, nil)
	if err != nil {
		return err
	}
	if status != http.StatusOK || policy.APIVersion != "networking.k8s.io/v1" || policy.Kind != "NetworkPolicy" ||
		policy.Metadata.Name != baselinePolicyName || policy.Metadata.Namespace != k.Storage.Config.Namespace ||
		policy.Metadata.UID == "" || policy.Metadata.DeletionTimestamp != nil {
		return Fail("WORKSPACE_NETWORK_BASELINE_MISSING")
	}
	selector, ok := policy.Spec["podSelector"].(map[string]any)
	types, typeOK := policy.Spec["policyTypes"].([]any)
	if !ok || len(selector) != 0 || !typeOK || len(types) != 2 || !((types[0] == "Ingress" && types[1] == "Egress") || (types[0] == "Egress" && types[1] == "Ingress")) {
		return Fail("WORKSPACE_NETWORK_BASELINE_INVALID")
	}
	for _, direction := range []string{"ingress", "egress"} {
		if rules, exists := policy.Spec[direction]; exists && rules != nil {
			list, ok := rules.([]any)
			if !ok || len(list) != 0 {
				return Fail("WORKSPACE_NETWORK_BASELINE_INVALID")
			}
		}
	}
	return nil
}

func (n KubernetesNetwork) validate(namespace string) error {
	validNamespace := func(value string) bool {
		return len(value) <= 63 && storageClassSegment.MatchString(value) && value != namespace
	}
	if !validNamespace(n.AccessNamespace) || !validNamespace(n.DNSNamespace) || len(n.DNSLabels) == 0 ||
		len(n.HTTPSCIDRs) == 0 || len(n.PodCIDRs) == 0 || len(n.ProtectedCIDRs) == 0 {
		return Fail("WORKSPACE_NETWORK_CONFIGURATION_INVALID")
	}
	// The operator supplies the cluster Pod, Service and API ranges. Always
	// exclude loopback, link-local and multicast destinations as well.
	protected := []netip.Prefix{
		netip.MustParsePrefix("127.0.0.0/8"), netip.MustParsePrefix("169.254.0.0/16"), netip.MustParsePrefix("224.0.0.0/4"),
		netip.MustParsePrefix("::1/128"), netip.MustParsePrefix("fe80::/10"), netip.MustParsePrefix("ff00::/8"),
	}
	for _, raw := range append(append([]string{}, n.PodCIDRs...), n.ProtectedCIDRs...) {
		prefix, err := netip.ParsePrefix(raw)
		if err != nil || prefix.Addr().Is4In6() || prefix != prefix.Masked() {
			return Fail("WORKSPACE_NETWORK_CONFIGURATION_INVALID")
		}
		protected = append(protected, prefix)
	}
	for _, raw := range n.HTTPSCIDRs {
		prefix, err := netip.ParsePrefix(raw)
		if err != nil || prefix.Addr().Is4In6() || prefix != prefix.Masked() || !prefix.Addr().IsGlobalUnicast() {
			return Fail("WORKSPACE_NETWORK_CONFIGURATION_INVALID")
		}
		for _, blocked := range protected {
			if prefix.Overlaps(blocked) {
				return Fail("WORKSPACE_NETWORK_CONFIGURATION_INVALID")
			}
		}
	}
	return nil
}

func (n KubernetesNetwork) podAddress(raw string) (string, bool) {
	ip, err := netip.ParseAddr(raw)
	if err != nil || ip.Is4In6() || !ip.IsGlobalUnicast() || ip.IsLoopback() || ip.IsLinkLocalUnicast() || ip.Zone() != "" {
		return "", false
	}
	for _, rawPrefix := range n.PodCIDRs {
		prefix, err := netip.ParsePrefix(rawPrefix)
		if err == nil && prefix.Contains(ip) {
			return ip.String(), true
		}
	}
	return "", false
}

func (k *Kubernetes) desiredNetworkPolicy(in Input) (kubeNetworkPolicy, error) {
	var policy kubeNetworkPolicy
	claim, err := k.Storage.desiredClaim(in.Workspace)
	if err != nil {
		return policy, err
	}
	if err := k.Network.validate(k.Storage.Config.Namespace); err != nil {
		return policy, err
	}
	if in.Workspace.Runtime.VolumeUID == "" {
		return policy, Fail("WORKSPACE_VOLUME_MISSING")
	}
	policy.APIVersion, policy.Kind = "networking.k8s.io/v1", "NetworkPolicy"
	policy.Metadata.Name, policy.Metadata.Namespace = claim.Metadata.Name, claim.Metadata.Namespace
	policy.Metadata.Labels = claim.Metadata.Labels
	policy.Metadata.Annotations = map[string]string{claimAnnotation: in.Workspace.Runtime.VolumeUID}
	peer := func(namespace string, labels map[string]string) map[string]any {
		return map[string]any{
			"namespaceSelector": map[string]any{"matchLabels": map[string]string{"kubernetes.io/metadata.name": namespace}},
			"podSelector":       map[string]any{"matchLabels": labels},
		}
	}
	port := func(protocol string, number int) map[string]any {
		return map[string]any{"protocol": protocol, "port": number}
	}
	external := make([]map[string]any, 0, len(k.Network.HTTPSCIDRs))
	for _, cidr := range k.Network.HTTPSCIDRs {
		external = append(external, map[string]any{"ipBlock": map[string]string{"cidr": cidr}})
	}
	policy.Spec = map[string]any{
		"podSelector": map[string]any{"matchLabels": claim.Metadata.Labels},
		"policyTypes": []string{"Ingress", "Egress"},
		"ingress": []map[string]any{{
			"from":  []map[string]any{peer(k.Network.AccessNamespace, map[string]string{"rock.dev/workspace-access": "true"})},
			"ports": []map[string]any{port("TCP", in.Configuration.IDEPort), port("TCP", in.Configuration.SSHPort)},
		}},
		"egress": []map[string]any{
			{"to": []map[string]any{peer(k.Network.DNSNamespace, k.Network.DNSLabels)}, "ports": []map[string]any{port("UDP", 53), port("TCP", 53)}},
			{"to": external, "ports": []map[string]any{port("TCP", 443)}},
		},
	}
	return policy, nil
}

func (k *Kubernetes) ownsPolicy(policy kubeNetworkPolicy, w workspace.Workspace) bool {
	claim, err := k.Storage.desiredClaim(w)
	if err != nil || policy.APIVersion != "networking.k8s.io/v1" || policy.Kind != "NetworkPolicy" ||
		policy.Metadata.Name != claim.Metadata.Name || policy.Metadata.Namespace != claim.Metadata.Namespace ||
		policy.Metadata.UID == "" || len(policy.Metadata.OwnerReferences) != 0 || w.Runtime.VolumeUID == "" ||
		policy.Metadata.Annotations[claimAnnotation] != w.Runtime.VolumeUID ||
		(w.Runtime.NetworkPolicyUID != "" && policy.Metadata.UID != w.Runtime.NetworkPolicyUID) {
		return false
	}
	for key, value := range claim.Metadata.Labels {
		if policy.Metadata.Labels[key] != value {
			return false
		}
	}
	return true
}

func (k *Kubernetes) policyRequest(ctx context.Context, client *http.Client, method, name string, body any) (kubeNetworkPolicy, int, error) {
	var policy kubeNetworkPolicy
	path := "/apis/networking.k8s.io/v1/namespaces/" + k.Storage.Config.Namespace + "/networkpolicies"
	if name != "" {
		path += "/" + name
	}
	status, err := k.resourceRequest(ctx, client, method, path, body, &policy, "WORKSPACE_NETWORK_REQUEST_FAILED", "WORKSPACE_NETWORK_RESPONSE_INVALID")
	return policy, status, err
}

func (k *Kubernetes) ensurePolicy(ctx context.Context, client *http.Client, in Input) (string, error) {
	if err := k.checkBaselinePolicy(ctx, client); err != nil {
		return "", err
	}
	desired, err := k.desiredNetworkPolicy(in)
	if err != nil {
		return "", err
	}
	name := desired.Metadata.Name
	current, status, err := k.policyRequest(ctx, client, http.MethodGet, name, nil)
	if err != nil {
		return "", err
	}
	if status == http.StatusNotFound {
		if in.Workspace.Runtime.NetworkPolicyUID != "" || in.Workspace.Runtime.InstanceID != "" {
			return "", Fail("WORKSPACE_NETWORK_MISSING")
		}
		current, status, err = k.policyRequest(ctx, client, http.MethodPost, "", desired)
		if err != nil {
			return "", err
		}
		if status == http.StatusConflict {
			current, status, err = k.policyRequest(ctx, client, http.MethodGet, name, nil)
			if err != nil {
				return "", err
			}
		}
	}
	var spec map[string]any
	data, err := json.Marshal(desired.Spec)
	if err != nil || json.Unmarshal(data, &spec) != nil {
		return "", Fail("WORKSPACE_NETWORK_CONFIGURATION_INVALID")
	}
	if (status != http.StatusOK && status != http.StatusCreated) || !k.ownsPolicy(current, in.Workspace) ||
		current.Metadata.DeletionTimestamp != nil || !reflect.DeepEqual(current.Spec, spec) {
		return "", Fail("WORKSPACE_RESOURCE_CONFLICT")
	}
	return current.Metadata.UID, nil
}

func (k *Kubernetes) recyclePolicy(ctx context.Context, client *http.Client, in Input, observe func(workspace.Runtime) error) (workspace.Runtime, error) {
	value := in.Workspace.Runtime
	name := "rock-ws-" + in.Workspace.ID.String()
	policy, status, err := k.policyRequest(ctx, client, http.MethodGet, name, nil)
	if err != nil || status == http.StatusNotFound {
		return value, err
	}
	if status != http.StatusOK || !k.ownsPolicy(policy, in.Workspace) {
		return value, Fail("WORKSPACE_RESOURCE_CONFLICT")
	}
	value.NetworkPolicyUID = policy.Metadata.UID
	if err := observe(value); err != nil {
		return value, err
	}
	in.Workspace.Runtime = value
	if policy.Metadata.DeletionTimestamp == nil {
		options := map[string]any{"apiVersion": "v1", "kind": "DeleteOptions", "preconditions": map[string]string{"uid": policy.Metadata.UID}}
		_, status, err = k.policyRequest(ctx, client, http.MethodDelete, name, options)
		if err != nil {
			return value, err
		}
		if status == http.StatusConflict {
			return value, Fail("WORKSPACE_RESOURCE_CONFLICT")
		}
	}
	wait, cancel := context.WithTimeout(ctx, k.timeout())
	defer cancel()
	for {
		policy, status, err = k.policyRequest(wait, client, http.MethodGet, name, nil)
		if err != nil || status == http.StatusNotFound {
			return value, err
		}
		if status != http.StatusOK || !k.ownsPolicy(policy, in.Workspace) {
			return value, Fail("WORKSPACE_RESOURCE_CONFLICT")
		}
		if err := delay(wait, k.interval()); err != nil {
			return value, err
		}
	}
}
