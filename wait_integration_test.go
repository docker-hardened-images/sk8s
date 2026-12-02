//go:build integration

package sk8s

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	tc "github.com/testcontainers/testcontainers-go"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

func TestIntegration_WaitForPodCompleted(t *testing.T) {
	tc.SkipIfProviderIsNotHealthy(t)
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Minute)
	defer cancel()

	c, err := GetCluster(t, ctx)
	require.NoError(t, err)

	const image = "busybox:1.37"
	pods := c.Client().CoreV1().Pods("default")
	pod, err := pods.Create(ctx, &corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{Name: "wait-for-completion"},
		Spec: corev1.PodSpec{
			RestartPolicy: corev1.RestartPolicyNever,
			Containers: []corev1.Container{
				{Name: "a-finished", Image: image, Command: []string{"true"}},
				// Keep the pod Pending after its first container exits successfully.
				{Name: "b-pending", Image: "sk8s-missing-image:completion-test", ImagePullPolicy: corev1.PullNever, Command: []string{"true"}},
			},
		},
	}, metav1.CreateOptions{})
	require.NoError(t, err)

	err = c.WaitFor(ctx, func(ctx context.Context) (bool, error) {
		pod, err := pods.Get(ctx, pod.Name, metav1.GetOptions{})
		if err != nil {
			return false, err
		}
		return pod.Status.Phase == corev1.PodPending &&
			len(pod.Status.ContainerStatuses) > 0 &&
			pod.Status.ContainerStatuses[0].Name == "a-finished" &&
			pod.Status.ContainerStatuses[0].State.Terminated != nil, nil
	})
	require.NoError(t, err)

	waitCtx, stopWait := context.WithTimeout(ctx, 2*time.Second)
	err = c.WaitForPod(waitCtx, pod.Namespace, pod.Name, "completed")
	stopWait()
	require.ErrorIs(t, err, context.DeadlineExceeded, "a terminated first container must not complete a Pending pod")

	// Allow the second container to start and verify the wait now completes.
	pod, err = pods.Get(ctx, pod.Name, metav1.GetOptions{})
	require.NoError(t, err)
	pod.Spec.Containers[1].Image = image
	_, err = pods.Update(ctx, pod, metav1.UpdateOptions{})
	require.NoError(t, err)
	require.NoError(t, c.WaitForPod(ctx, pod.Namespace, pod.Name, "completed"))

	pod, err = pods.Get(ctx, pod.Name, metav1.GetOptions{})
	require.NoError(t, err)
	require.Equal(t, corev1.PodSucceeded, pod.Status.Phase)
}
