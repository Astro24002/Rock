package resources

import (
	"context"
	"encoding/json"
	"strconv"

	"github.com/google/uuid"
)

var infrastructureGroups = map[string]string{
	"services": "/api/v1", "ingresses": "/apis/networking.k8s.io/v1",
	"configmaps": "/api/v1", "secrets": "/api/v1", "persistentvolumeclaims": "/api/v1",
}

func IsInfrastructure(kind string) bool { return infrastructureGroups[kind] != "" }

func (r *Reader) ListInfrastructure(ctx context.Context, team uuid.UUID, ns, kind string) ([]Infrastructure, error) {
	return readList(ctx, r, team, ns, kind, infrastructureGroups[kind], infrastructureObject.view, func(v *Infrastructure, row []WideCell) { v.Wide = row })
}

// Configuration lists expose identity and printer columns, never field contents.
type Infrastructure struct {
	Wide        []WideCell `json:"wide,omitempty"`
	UID         uuid.UUID  `json:"uid"`
	Name        string     `json:"name"`
	Created     string     `json:"created"`
	Terminating bool       `json:"terminating,omitempty"`

	ServiceType     string        `json:"service_type,omitempty"`
	IPFamilies      []string      `json:"ip_families,omitempty"`
	SessionAffinity string        `json:"session_affinity,omitempty"`
	InternalPolicy  string        `json:"internal_traffic_policy,omitempty"`
	ExternalPolicy  string        `json:"external_traffic_policy,omitempty"`
	ClusterIPs      []string      `json:"cluster_ips,omitempty"`
	ExternalName    string        `json:"external_name,omitempty"`
	Ports           []ServicePort `json:"ports,omitempty"`
	Addresses       []string      `json:"addresses,omitempty"`
	IngressClass    string        `json:"ingress_class,omitempty"`
	TLSHosts        []string      `json:"tls_hosts,omitempty"`
	Routes          []Route       `json:"routes,omitempty"`

	Phase        string   `json:"phase,omitempty"`
	StorageClass string   `json:"storage_class,omitempty"`
	AccessModes  []string `json:"access_modes,omitempty"`
	Requested    string   `json:"requested,omitempty"`
	Capacity     string   `json:"capacity,omitempty"`
	Volume       string   `json:"volume,omitempty"`
	VolumeMode   string   `json:"volume_mode,omitempty"`
}

type ServicePort struct {
	Name       string `json:"name,omitempty"`
	Port       int    `json:"port"`
	Protocol   string `json:"protocol"`
	TargetPort string `json:"target_port,omitempty"`
	NodePort   int    `json:"node_port,omitempty"`
}

type Route struct {
	Host     string `json:"host,omitempty"`
	Path     string `json:"path,omitempty"`
	PathType string `json:"path_type,omitempty"`
	Service  string `json:"service,omitempty"`
	Port     string `json:"port,omitempty"`
	Default  bool   `json:"default,omitempty"`
}

type ingressBackend struct {
	Service struct {
		Name string
		Port struct {
			Name   string
			Number int
		}
	}
}

func (b ingressBackend) route() Route {
	port := b.Service.Port.Name
	if b.Service.Port.Number > 0 {
		port = strconv.Itoa(b.Service.Port.Number)
	}
	return Route{Service: b.Service.Name, Port: port}
}

type infrastructureObject struct {
	Metadata identity
	Spec     struct {
		Selector                                                      map[string]string
		Type, ClusterIP, ExternalName                                 string
		ClusterIPs, ExternalIPs                                       []string
		IPFamilies                                                    []string
		SessionAffinity, InternalTrafficPolicy, ExternalTrafficPolicy string
		Ports                                                         []struct {
			Name, Protocol string
			Port, NodePort int
			TargetPort     json.RawMessage
		}
		IngressClassName string
		TLS              []struct{ Hosts []string }
		DefaultBackend   *ingressBackend
		Rules            []struct {
			Host string
			HTTP struct {
				Paths []struct {
					Path, PathType string
					Backend        ingressBackend
				}
			}
		}
		StorageClassName, VolumeName, VolumeMode string
		AccessModes                              []string
		Resources                                struct{ Requests struct{ Storage string } }
	}
	Status struct {
		LoadBalancer struct {
			Ingress []struct{ IP, Hostname string }
		}
		Phase    string
		Capacity struct{ Storage string }
	}
}

func (o infrastructureObject) view(kind string) (identity, Infrastructure) {
	m, s := o.Metadata, o.Spec
	v := Infrastructure{UID: m.UID, Name: m.Name, Created: m.CreationTimestamp, Terminating: m.DeletionTimestamp != nil}
	switch kind {
	case "services":
		v.IPFamilies, v.SessionAffinity = s.IPFamilies, s.SessionAffinity
		v.InternalPolicy, v.ExternalPolicy = s.InternalTrafficPolicy, s.ExternalTrafficPolicy
		v.ServiceType, v.ClusterIPs, v.ExternalName = s.Type, s.ClusterIPs, s.ExternalName
		if len(v.ClusterIPs) == 0 && s.ClusterIP != "" {
			v.ClusterIPs = []string{s.ClusterIP}
		}
		v.Addresses = s.ExternalIPs
		for _, p := range s.Ports {
			var target string
			if json.Unmarshal(p.TargetPort, &target) != nil {
				var number int
				if json.Unmarshal(p.TargetPort, &number) == nil && number > 0 {
					target = strconv.Itoa(number)
				}
			}
			v.Ports = append(v.Ports, ServicePort{Name: p.Name, Port: p.Port, Protocol: p.Protocol, TargetPort: target, NodePort: p.NodePort})
		}
	case "ingresses":
		v.IngressClass = s.IngressClassName
		for _, tls := range s.TLS {
			v.TLSHosts = append(v.TLSHosts, tls.Hosts...)
		}
		if s.DefaultBackend != nil {
			d := s.DefaultBackend.route()
			d.Default = true
			v.Routes = append(v.Routes, d)
		}
		for _, rule := range s.Rules {
			for _, path := range rule.HTTP.Paths {
				route := path.Backend.route()
				route.Host, route.Path, route.PathType = rule.Host, path.Path, path.PathType
				v.Routes = append(v.Routes, route)
			}
		}
	case "persistentvolumeclaims":
		v.VolumeMode = s.VolumeMode
		v.Phase, v.StorageClass, v.Volume = o.Status.Phase, s.StorageClassName, s.VolumeName
		v.AccessModes, v.Requested, v.Capacity = s.AccessModes, s.Resources.Requests.Storage, o.Status.Capacity.Storage
	}
	if kind == "services" || kind == "ingresses" {
		for _, addr := range o.Status.LoadBalancer.Ingress {
			if addr.IP != "" {
				v.Addresses = append(v.Addresses, addr.IP)
			}
			if addr.Hostname != "" {
				v.Addresses = append(v.Addresses, addr.Hostname)
			}
		}
	}
	return m, v
}
