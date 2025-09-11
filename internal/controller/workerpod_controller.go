package controller

import (
	"context"
	"fmt"
	"sort"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"
	"sigs.k8s.io/controller-runtime/pkg/log"
	"sigs.k8s.io/controller-runtime/pkg/metrics"

	orchestrationv1 "github.com/leenpaws/workerpod-operator/api/v1"
)

var podsCreated = prometheus.NewCounterVec(
	prometheus.CounterOpts{
		Name: "workerpod_pods_created_total",
		Help: "Total number of worker pods created",
	},
	[]string{"workerpod"},
)

func init() {
	metrics.Registry.MustRegister(podsCreated)
}

// WorkerPodReconciler reconciles a WorkerPod object
type WorkerPodReconciler struct {
	client.Client
	Scheme *runtime.Scheme
}

// +kubebuilder:rbac:groups=orchestration.example.com,resources=workerpods,verbs=get;list;watch;create;update;patch
// +kubebuilder:rbac:groups=orchestration.example.com,resources=workerpods,verbs=delete
// +kubebuilder:rbac:groups=orchestration.example.com,resources=workerpods/status,verbs=get;update;patch
// +kubebuilder:rbac:groups=orchestration.example.com,resources=workerpods/finalizers,verbs=update
// +kubebuilder:rbac:groups="",resources=pods,verbs=get;list;watch;create;update;patch
// +kubebuilder:rbac:groups="",resources=pods,verbs=delete
// +kubebuilder:rbac:groups="",resources=pods/status,verbs=get

// Reconcile ensures the number of Pods matches the WorkerPod spec.
func (r *WorkerPodReconciler) Reconcile(ctx context.Context, req ctrl.Request) (ctrl.Result, error) {
	logger := log.FromContext(ctx)

	// Fetch the WorkerPod instance
	var workerPod orchestrationv1.WorkerPod
	if err := r.Get(ctx, req.NamespacedName, &workerPod); err != nil {
		if apierrors.IsNotFound(err) {
			logger.Info("WorkerPod not found; ignoring deletion")
			return ctrl.Result{}, nil
		}
		logger.Error(err, "Failed to get WorkerPod")
		return ctrl.Result{}, err
	}

	// List existing pods owned by this WorkerPod
	podList := &corev1.PodList{}
	listOpts := []client.ListOption{
		client.InNamespace(workerPod.Namespace),
		client.MatchingLabels(labelsForWorkerPod(workerPod.Name)),
	}
	if err := r.List(ctx, podList, listOpts...); err != nil {
		logger.Error(
			err,
			"Failed listing pods",
			"namespace", workerPod.Namespace,
			"workerPod", workerPod.Name,
		)
		return ctrl.Result{}, err
	}

	// Count running/pending pods
	running := 0
	for _, p := range podList.Items {
		if p.Status.Phase == corev1.PodRunning || p.Status.Phase == corev1.PodPending {
			running++
		}
	}

	// Scale up
	if int32(running) < workerPod.Spec.Replicas {
		toCreate := int(workerPod.Spec.Replicas) - running
		logger.Info("Scaling up pods", "count", toCreate)
		for i := 0; i < toCreate; i++ {
			pod := r.podForWorkerPod(&workerPod)
			if err := controllerutil.SetControllerReference(&workerPod, pod, r.Scheme); err != nil {
				logger.Error(err, "Failed setting owner reference")
				return ctrl.Result{}, err
			}
			if err := r.Create(ctx, pod); err != nil {
				logger.Error(err, "Failed to create pod")
				return ctrl.Result{}, err
			}
			logger.Info("Created pod", "pod", pod.Name)
		}
		podsCreated.WithLabelValues(workerPod.Name).Add(float64(toCreate))

		// Scale down
	} else if int32(running) > workerPod.Spec.Replicas {
		toDelete := running - int(workerPod.Spec.Replicas)
		logger.Info("Scaling down pods", "count", toDelete)
		sort.Slice(podList.Items, func(i, j int) bool {
			a, b := &podList.Items[i], &podList.Items[j]
			if a.Status.Phase == corev1.PodFailed && b.Status.Phase != corev1.PodFailed {
				return true
			}
			if b.Status.Phase == corev1.PodFailed && a.Status.Phase != corev1.PodFailed {
				return false
			}
			return a.CreationTimestamp.Before(&b.CreationTimestamp)
		})
		for i := 0; i < toDelete && i < len(podList.Items); i++ {
			p := &podList.Items[i]
			if err := r.Delete(ctx, p); err != nil {
				logger.Error(err, "Failed to delete pod", "pod", p.Name)
				return ctrl.Result{}, err
			}
			logger.Info("Deleted pod", "pod", p.Name)
		}
	}

	// Update status and condition
	workerPod.Status.AvailableReplicas = int32(running)
	cond := metav1.Condition{
		Type:               "Ready",
		ObservedGeneration: workerPod.Generation,
		LastTransitionTime: metav1.Now(),
	}
	switch {
	case running == int(workerPod.Spec.Replicas):
		cond.Status = metav1.ConditionTrue
		cond.Reason = "PodsReady"
		cond.Message = fmt.Sprintf("All %d pods are running", running)
	case running < int(workerPod.Spec.Replicas):
		cond.Status = metav1.ConditionFalse
		cond.Reason = "ScalingUp"
		cond.Message = fmt.Sprintf("Scaling up: %d/%d ready", running, workerPod.Spec.Replicas)
	default:
		cond.Status = metav1.ConditionFalse
		cond.Reason = "ScalingDown"
		cond.Message = fmt.Sprintf("Scaling down: %d/%d ready", running, workerPod.Spec.Replicas)
	}
	meta.SetStatusCondition(&workerPod.Status.Conditions, cond)

	if err := r.Status().Update(ctx, &workerPod); err != nil {
		logger.Error(err, "Failed to update status")
		return ctrl.Result{}, err
	}

	// Requeue strategy
	if running != int(workerPod.Spec.Replicas) {
		return ctrl.Result{RequeueAfter: 10 * time.Second}, nil
	}
	return ctrl.Result{RequeueAfter: 2 * time.Minute}, nil
}

// podForWorkerPod returns a Pod object for the given WorkerPod
func (r *WorkerPodReconciler) podForWorkerPod(wp *orchestrationv1.WorkerPod) *corev1.Pod {
	return &corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{
			GenerateName: wp.Name + "-",
			Namespace:    wp.Namespace,
			Labels:       labelsForWorkerPod(wp.Name),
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
}

// labelsForWorkerPod returns labels for selecting resources of a WorkerPod
func labelsForWorkerPod(name string) map[string]string {
	return map[string]string{"app": "worker", "workerpod": name}
}

// SetupWithManager registers the reconciler with the Manager
func (r *WorkerPodReconciler) SetupWithManager(mgr ctrl.Manager) error {
	return ctrl.NewControllerManagedBy(mgr).
		For(&orchestrationv1.WorkerPod{}).
		Owns(&corev1.Pod{}).
		Complete(r)
}
