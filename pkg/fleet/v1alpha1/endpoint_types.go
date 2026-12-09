package v1alpha1

import (
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

// EndpointSpec is an Endpoint object's spec: an Endpoint document of its cluster's config, which
// fields such as a Kubernetes Cluster's endpoint reference with an endpointRef.
type EndpointSpec struct {
	// ClusterRef names the cluster whose config holds the document.
	// +kubebuilder:validation:XValidation:rule="self == oldSelf",message="clusterRef is immutable"
	ClusterRef LocalRef `json:"clusterRef"`
	// Name is the Endpoint document's name in the cluster's config.
	// +kubebuilder:validation:Pattern=`^[a-z0-9]([-a-z0-9.]*[a-z0-9])?$`
	Name string `json:"name"`
	// Host is the endpoint's DNS name, which URLs name; every dial uses the addresses.
	// +optional
	Host string `json:"host,omitempty"`
	// Addresses are the endpoint's IP addresses.
	// +kubebuilder:validation:MinItems=1
	// +kubebuilder:validation:MaxItems=16
	// +kubebuilder:validation:items:MaxLength=45
	// +kubebuilder:validation:XValidation:rule="self.all(a, isIP(a))",message="addresses are IP addresses"
	Addresses []string `json:"addresses"`
	// Ports are the endpoint's named ports.
	// +listType=map
	// +listMapKey=name
	// +kubebuilder:validation:MaxItems=32
	// +optional
	Ports []EndpointPort `json:"ports,omitempty"`
}

// EndpointPort is a named port of an Endpoint.
type EndpointPort struct {
	// Name of the port, which an endpointRef's port names.
	// +kubebuilder:validation:MinLength=1
	// +kubebuilder:validation:MaxLength=63
	Name string `json:"name"`
	// Port number.
	// +kubebuilder:validation:Minimum=1
	// +kubebuilder:validation:Maximum=65535
	Port int32 `json:"port"`
}

// Endpoint is an Endpoint document of a cluster's config held as an object, such as the address
// a load balancer got. Its cluster's nodes get it next to the documents of the cluster's files; a
// document of the same name in those files is refused.
//
// +kubebuilder:object:root=true
// +kubebuilder:resource:shortName=cep,categories=chalkos
// +kubebuilder:printcolumn:name="Cluster",type=string,JSONPath=`.spec.clusterRef.name`
// +kubebuilder:printcolumn:name="Endpoint",type=string,JSONPath=`.spec.name`
// +kubebuilder:printcolumn:name="Addresses",type=string,JSONPath=`.spec.addresses`
// +kubebuilder:printcolumn:name="Age",type=date,JSONPath=`.metadata.creationTimestamp`
type Endpoint struct {
	metav1.TypeMeta   `json:",inline"`
	metav1.ObjectMeta `json:"metadata,omitempty"`

	// +required
	Spec EndpointSpec `json:"spec"`
}

// EndpointList is a list of Endpoints.
//
// +kubebuilder:object:root=true
type EndpointList struct {
	metav1.TypeMeta `json:",inline"`
	metav1.ListMeta `json:"metadata,omitempty"`
	Items           []Endpoint `json:"items"`
}
