package v1
package v1

import (
metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

// WorkerPodSpec defines the desired state of WorkerPod
type WorkerPodSpec struct {
	// Number of worker pods to maintain
	// +kubebuilder:validation:Minimum=0
	// +kubebuilder:validation:Maximum=100
	Replicas int32 `json:"replicas"`

	// Container image for worker pods
	// +kubebuilder:validation:Required
	Image string `json:"image"`
}

// WorkerPodStatus defines the observed state of WorkerPod
type WorkerPodStatus struct {
	// Number of pods currently available
	AvailableReplicas int32 `json:"availableReplicas,omitempty"`

	// Conditions represent the latest available observations
	Conditions []metav1.Condition `json:"conditions,omitempty"`
}

// +kubebuilder:object:root=true
// +kubebuilder:subresource:status
// +kubebuilder:resource:shortName=wp
// +kubebuilder:printcolumn:name="Replicas",type="integer",JSONPath=".spec.replicas"
// +kubebuilder:printcolumn:name="Available",type="integer",JSONPath=".status.availableReplicas"
// +kubebuilder:printcolumn:name="Image",type="string",JSONPath=".spec.image"

// WorkerPod is the Schema for the workerpods API
type WorkerPod struct {
	metav1.TypeMeta   `json:",inline"`
	metav1.ObjectMeta `json:"metadata,omitempty"`

	Spec   WorkerPodSpec   `json:"spec,omitempty"`
	Status WorkerPodStatus `json:"status,omitempty"`
}

// +kubebuilder:object:root=true

// WorkerPodList contains a list of WorkerPod
type WorkerPodList struct {
	metav1.TypeMeta `json:",inline"`
	metav1.ListMeta `json:"metadata,omitempty"`
	Items           []WorkerPod `json:"items"`
}

func init() {
	SchemeBuilder.Register(&WorkerPod{}, &WorkerPodList{})
}
