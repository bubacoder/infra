package conversion

import (
	"slices"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
)

// Minimal typed subset of traefik.io/v1alpha1, validated against the upstream
// CRD schema. Do not pull a Traefik server/controller dependency into conversion.
type ingressRoute struct {
	metav1.TypeMeta   `json:",inline"`
	metav1.ObjectMeta `json:"metadata"`
	Spec              ingressRouteSpec `json:"spec"`
}

type ingressRouteSpec struct {
	EntryPoints []string    `json:"entryPoints"`
	Routes      []httpRoute `json:"routes"`
	TLS         *routeTLS   `json:"tls,omitempty"`
}

type httpRoute struct {
	Kind        string          `json:"kind"`
	Match       string          `json:"match"`
	Priority    int32           `json:"priority,omitempty"`
	Middlewares []middlewareRef `json:"middlewares,omitempty"`
	Services    []routeService  `json:"services"`
}

type middlewareRef struct {
	Name string `json:"name"`
}
type routeService struct {
	Name             string `json:"name"`
	Port             int32  `json:"port"`
	Scheme           string `json:"scheme"`
	ServersTransport string `json:"serversTransport,omitempty"`
}
type routeTLS struct {
	CertResolver string `json:"certResolver,omitempty"`
}

func (in *ingressRoute) DeepCopyObject() runtime.Object {
	if in == nil {
		return nil
	}
	out := *in
	out.ObjectMeta = *in.ObjectMeta.DeepCopy()
	out.Spec.EntryPoints = slices.Clone(in.Spec.EntryPoints)
	out.Spec.Routes = slices.Clone(in.Spec.Routes)
	for i := range out.Spec.Routes {
		out.Spec.Routes[i].Middlewares = slices.Clone(in.Spec.Routes[i].Middlewares)
		out.Spec.Routes[i].Services = slices.Clone(in.Spec.Routes[i].Services)
	}
	if in.Spec.TLS != nil {
		value := *in.Spec.TLS
		out.Spec.TLS = &value
	}
	return &out
}
