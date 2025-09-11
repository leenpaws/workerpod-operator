package controllers

import (
	"context"
	"fmt"
	"sort"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"
	"sigs.k8s.io/controller-runtime/pkg/log"
	"sigs.k8s.io/controller-runtime/pkg/metrics"

	orchestrationv1 "github.com/leenpaws/workerpod-operator/api/v1"
)

var (
	podsCreated = prometheus.NewCounterVec(
		prometheus.CounterOpts{
			Name: "workerpod_pods_created_total",
			Help: "Total number of worker pods created",
		},
		[]string{"workerpod"},
	)
)

func init() {
	metrics.Registry.MustRegister(podsCreated)
}

// WorkerPodReconciler reconciles a WorkerPod object
type WorkerPodReconciler struct {
	client.Client
	Scheme *runtime.Scheme
}

// +kubebuilder:rbac:groups=orchestration.example.com,resources=workerpods,verbs=get;list;watch;create;update;patch;delete
// +kubebuilder:rbac:groups=orchestration.example.com,resources=workerpods/status,verbs=get;update;patch
// +kubebuilder:rbac:groups=orchestration.example.com,resources=workerpods/finalizers,verbs=update
// +kubebuilder:rbac:groups="",resources=pods,verbs=get;list;watch;create;update;patch;delete
// +kubebuilder:rbac:groups="",resources=pods/status,verbs=get

func (r *WorkerPodReconciler) Reconcile(ctx context.Context, req ctrl.Request) (ctrl.Result, error) {
	log := log.FromContext(ctx)

	// Fetch the WorkerPod instance
	var workerPod orchestrationv1.WorkerPod
	if err := r.Get(ctx, req.NamespacedName, &workerPod); err != nil {
		if apierrors.IsNotFound(err) {
			log.Info("WorkerPod resource not found. Ignoring since object must be deleted")
			return ctrl.Result{}, nil
		}
		log.Error(err, "Failed to get WorkerPod")
		return ctrl.Result{}, err
	}

	// Get list of existing pods owned by this WorkerPod
	existingPods := &corev1.PodList{}
	listOpts := []client.ListOption{
		client.InNamespace(workerPod.Namespace),
		client.MatchingLabels(labelsForWorkerPod(workerPod.Name)),
	}

	if err := r.List(ctx, existingPods, listOpts...); err != nil {
		log.Error(err, "Failed to list existing pods", "WorkerPod.Namespace", workerPod.Namespace, "WorkerPod.Name", workerPod.Name)
		return ctrl.Result{}, err
	}

	// Count running pods
	runningPods := 0
	for _, pod := range existingPods.Items {
		if pod.Status.Phase == corev1.PodRunning || pod.Status.Phase == corev1.PodPending {
			runningPods++
		}
	}

	// Reconcile pod count to match desired replicas
	if int32(runningPods) < workerPod.Spec.Replicas {
		// Need to create more pods
		podsToCreate := int(workerPod.Spec.Replicas) - runningPods
		log.Info("Creating pods", "count", podsToCreate)

		for i := 0; i < podsToCreate; i++ {
			pod := r.podForWorkerPod(&workerPod)

			// Set WorkerPod as owner of the pod for garbage collection
			if err := controllerutil.SetControllerReference(&workerPod, pod, r.Scheme); err != nil {
				log.Error(err, "Failed to set owner reference on pod")
				return ctrl.Result{}, err
			}

			if err := r.Create(ctx, pod); err != nil {
				log.Error(err, "Failed to create pod")
				return ctrl.Result{}, err
			}
			log.Info("Created pod", "Pod.Name", pod.Name)
		}
		podsCreated.WithLabelValues(workerPod.Name).Add(float64(podsToCreate))

	} else if int32(runningPods) > workerPod.Spec.Replicas {
		// Need to delete excess pods
		podsToDelete := runningPods - int(workerPod.Spec.Replicas)
		log.Info("Deleting excess pods", "count", podsToDelete)

		// Sort pods to delete oldest/failed first
		sort.Slice(existingPods.Items, func(i, j int) bool {
			a, b := &existingPods.Items[i], &existingPods.Items[j]
			// Delete failed pods first
			if a.Status.Phase == corev1.PodFailed && b.Status.Phase != corev1.PodFailed {
				return true
			}
			if b.Status.Phase == corev1.PodFailed && a.Status.Phase != corev1.PodFailed {
				return false
			}
			// Then delete older pods
			return a.CreationTimestamp.Before(&b.CreationTimestamp)
		})

		for i := 0; i < podsToDelete && i < len(existingPods.Items); i++ {
			pod := &existingPods.Items[i]
			if err := r.Delete(ctx, pod); err != nil {
				log.Error(err, "Failed to delete pod", "Pod.Name", pod.Name)
				return ctrl.Result{}, err
			}
			log.Info("Deleted pod", "Pod.Name", pod.Name)
		}
	}

	// Update status
	workerPod.Status.AvailableReplicas = int32(runningPods)

	// Update condition
	readyCondition := metav1.Condition{
		Type:               "Ready",
		ObservedGeneration: workerPod.Generation,
		LastTransitionTime: metav1.Now(),
	}

	if runningPods == int(workerPod.Spec.Replicas) {
		readyCondition.Status = metav1.ConditionTrue
		readyCondition.Reason = "PodsReady"
		readyCondition.Message = fmt.Sprintf("All %d pods are running", runningPods)
	} else if runningPods < int(workerPod.Spec.Replicas) {
		readyCondition.Status = metav1.ConditionFalse
		readyCondition.Reason = "PodsScalingUp"
		readyCondition.Message = fmt.Sprintf("Scaling up: %d/%d pods ready", runningPods, workerPod.Spec.Replicas)
	} else {
		readyCondition.Status = metav1.ConditionFalse
		readyCondition.Reason = "PodsScalingDown"
		readyCondition.Message = fmt.Sprintf("Scaling down: %d/%d pods ready", runningPods, workerPod.Spec.Replicas)
	}

	meta.SetStatusCondition(&workerPod.Status.Conditions, readyCondition)

	if err := r.Status().Update(ctx, &workerPod); err != nil {
		log.Error(err, "Failed to update WorkerPod status")
		return ctrl.Result{}, err
	}

	// Improved requeue strategy
	if runningPods != int(workerPod.Spec.Replicas) {
		// Requeue faster when scaling
		return ctrl.Result{RequeueAfter: time.Second * 10}, nil
	}
	// Normal operation - check less frequently
	return ctrl.Result{RequeueAfter: time.Minute * 2}, nil
}

// podForWorkerPod returns a pod with the same name/namespace as the cr
func (r *WorkerPodReconciler) podForWorkerPod(wp *orchestrationv1.WorkerPod) *corev1.Pod {
	labels := labelsForWorkerPod(wp.Name)

	pod := &corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{
			GenerateName: wp.Name + "-",
			Namespace:    wp.Namespace,
			Labels:       labels,
		},
		Spec: corev1.PodSpec{
			Containers: []corev1.Container{{
				Name:    "worker",
				Image:   wp.Spec.Image,
				Command: []string{"sleep", "infinity"},
				Resources: corev1.ResourceRequirements{
					Limits: corev1.ResourceList{
						corev1.ResourceCPU:    resource.MustParse("100m"),
						corev1.ResourceMemory: resource.MustParse("128Mi"),
					},
					Requests: corev1.ResourceList{
						corev1.ResourceCPU:    resource.MustParse("50m"),
						corev1.ResourceMemory: resource.MustParse("64Mi"),
					},
				},
			}},
			RestartPolicy: corev1.RestartPolicyAlways,
		},
	}

	return pod
}

// labelsForWorkerPod returns the labels for selecting the resources belonging to the given WorkerPod CR name
func labelsForWorkerPod(name string) map[string]string {
	return map[string]string{
		"app":       "worker",
		"workerpod": name,
	}
}

// SetupWithManager sets up the controller with the Manager
func (r *WorkerPodReconciler) SetupWithManager(mgr ctrl.Manager) error {
	return ctrl.NewControllerManagedBy(mgr).
		For(&orchestrationv1.WorkerPod{}).
		Owns(&corev1.Pod{}).
		Complete(r)
}
