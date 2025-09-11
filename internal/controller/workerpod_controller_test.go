package controller

import (
	"context"
	"time"

	// revive:disable:dot-imports
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	// revive:enable:dot-imports

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"

	orchestrationv1 "github.com/leenpaws/workerpod-operator/api/v1"
)

var _ = Describe("WorkerPod Controller", func() {
	const (
		timeout  = time.Second * 10
		interval = time.Millisecond * 250
	)

	Context("When creating a WorkerPod", func() {
		It("Should create the specified number of pods", func() {
			ctx := context.Background()

			workerPod := &orchestrationv1.WorkerPod{
				TypeMeta: metav1.TypeMeta{
					APIVersion: "orchestration.example.com/v1",
					Kind:       "WorkerPod",
				},
				ObjectMeta: metav1.ObjectMeta{
					Name:      "test-workerpod",
					Namespace: "default",
				},
				Spec: orchestrationv1.WorkerPodSpec{
					Replicas: 2,
					Image:    "busybox",
				},
			}

			Expect(k8sClient.Create(ctx, workerPod)).Should(Succeed())

			// Wait for reconciliation
			Eventually(func() int32 {
				key := types.NamespacedName{Name: "test-workerpod", Namespace: "default"}
				err := k8sClient.Get(ctx, key, workerPod)
				Expect(err).NotTo(HaveOccurred())
				return workerPod.Status.AvailableReplicas
			}, timeout, interval).Should(Equal(int32(2)))

			// Verify pods are created
			podList := &corev1.PodList{}
			Eventually(func() int {
				err := k8sClient.List(ctx, podList, client.InNamespace("default"),
					client.MatchingLabels{"workerpod": "test-workerpod"})
				Expect(err).NotTo(HaveOccurred())
				return len(podList.Items)
			}, timeout, interval).Should(Equal(2))
		})

		It("Should scale up when replicas increase", func() {
			ctx := context.Background()

			workerPod := &orchestrationv1.WorkerPod{
				ObjectMeta: metav1.ObjectMeta{
					Name:      "scale-test-workerpod",
					Namespace: "default",
				},
				Spec: orchestrationv1.WorkerPodSpec{
					Replicas: 1,
					Image:    "busybox",
				},
			}

			Expect(k8sClient.Create(ctx, workerPod)).Should(Succeed())

			// Wait for initial pod
			Eventually(func() int32 {
				key := types.NamespacedName{Name: "scale-test-workerpod", Namespace: "default"}
				err := k8sClient.Get(ctx, key, workerPod)
				Expect(err).NotTo(HaveOccurred())
				return workerPod.Status.AvailableReplicas
			}, timeout, interval).Should(Equal(int32(1)))

			// Scale up to 3 replicas
			workerPod.Spec.Replicas = 3
			Expect(k8sClient.Update(ctx, workerPod)).Should(Succeed())

			// Verify scaling up
			Eventually(func() int32 {
				key := types.NamespacedName{Name: "scale-test-workerpod", Namespace: "default"}
				err := k8sClient.Get(ctx, key, workerPod)
				Expect(err).NotTo(HaveOccurred())
				return workerPod.Status.AvailableReplicas
			}, timeout, interval).Should(Equal(int32(3)))
		})

		It("Should recreate failed pods", func() {
			ctx := context.Background()

			workerPod := &orchestrationv1.WorkerPod{
				ObjectMeta: metav1.ObjectMeta{
					Name:      "fault-test-workerpod",
					Namespace: "default",
				},
				Spec: orchestrationv1.WorkerPodSpec{
					Replicas: 2,
					Image:    "busybox",
				},
			}

			Expect(k8sClient.Create(ctx, workerPod)).Should(Succeed())

			// Wait for pods to be created
			Eventually(func() int32 {
				key := types.NamespacedName{Name: "fault-test-workerpod", Namespace: "default"}
				err := k8sClient.Get(ctx, key, workerPod)
				Expect(err).NotTo(HaveOccurred())
				return workerPod.Status.AvailableReplicas
			}, timeout, interval).Should(Equal(int32(2)))

			// Delete one pod to simulate failure
			podList := &corev1.PodList{}
			err := k8sClient.List(ctx, podList, client.InNamespace("default"),
				client.MatchingLabels{"workerpod": "fault-test-workerpod"})
			Expect(err).NotTo(HaveOccurred())

			if len(podList.Items) > 0 {
				Expect(k8sClient.Delete(ctx, &podList.Items[0])).Should(Succeed())
			}

			// Verify pod is recreated
			Eventually(func() int32 {
				key := types.NamespacedName{Name: "fault-test-workerpod", Namespace: "default"}
				err := k8sClient.Get(ctx, key, workerPod)
				Expect(err).NotTo(HaveOccurred())
				return workerPod.Status.AvailableReplicas
			}, timeout, interval).Should(Equal(int32(2)))
		})
	})
})
