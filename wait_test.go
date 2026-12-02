package sk8s

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/rest"
)

func TestWaitForPodCompletedWaitsForSuccess(t *testing.T) {
	terminated := corev1.ContainerStatus{State: corev1.ContainerState{Terminated: &corev1.ContainerStateTerminated{ExitCode: 0}}}
	tests := []struct {
		name string
		pod  *corev1.Pod
	}{
		{name: "pod not created"},
		{name: "pending without container statuses", pod: &corev1.Pod{Status: corev1.PodStatus{Phase: corev1.PodPending}}},
		{
			name: "pending after first container exits",
			pod: &corev1.Pod{Status: corev1.PodStatus{
				Phase: corev1.PodPending,
				ContainerStatuses: []corev1.ContainerStatus{
					terminated,
					{State: corev1.ContainerState{Waiting: &corev1.ContainerStateWaiting{Reason: "ContainerCreating"}}},
				},
			}},
		},
		{
			name: "running after first container exits",
			pod: &corev1.Pod{Status: corev1.PodStatus{
				Phase: corev1.PodRunning,
				ContainerStatuses: []corev1.ContainerStatus{
					terminated,
					{State: corev1.ContainerState{Running: &corev1.ContainerStateRunning{}}},
				},
			}},
		},
		{
			name: "container will restart",
			pod: &corev1.Pod{Status: corev1.PodStatus{
				Phase:             corev1.PodRunning,
				ContainerStatuses: []corev1.ContainerStatus{terminated},
			}},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			c, calls := podWaitTestCluster(t, tt.pod, &corev1.Pod{Status: corev1.PodStatus{Phase: corev1.PodSucceeded}})
			ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
			defer cancel()

			if err := c.WaitForPod(ctx, "test", "example", "completed"); err != nil {
				t.Fatalf("WaitForPod: %v", err)
			}
			if got := calls.Load(); got != 2 {
				t.Fatalf("got %d pod requests, want 2 (wait until the pod succeeds)", got)
			}
		})
	}
}

func TestWaitForPodCompletedTerminalPhases(t *testing.T) {
	tests := []struct {
		name    string
		status  corev1.PodStatus
		wantErr string
	}{
		{name: "succeeded without container statuses", status: corev1.PodStatus{Phase: corev1.PodSucceeded}},
		{
			name: "failed container",
			status: corev1.PodStatus{
				Phase: corev1.PodFailed,
				ContainerStatuses: []corev1.ContainerStatus{{State: corev1.ContainerState{
					Terminated: &corev1.ContainerStateTerminated{ExitCode: 1},
				}}},
			},
			wantErr: "pod test/example failed",
		},
		{
			name:    "failed without container statuses",
			status:  corev1.PodStatus{Phase: corev1.PodFailed},
			wantErr: "pod test/example failed",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			c, calls := podWaitTestCluster(t, &corev1.Pod{Status: tt.status})
			ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
			defer cancel()

			err := c.WaitForPod(ctx, "test", "example", "completed")
			if tt.wantErr == "" {
				if err != nil {
					t.Fatalf("WaitForPod: %v", err)
				}
			} else if err == nil || !strings.Contains(err.Error(), tt.wantErr) {
				t.Fatalf("got error %v, want error containing %q", err, tt.wantErr)
			}
			if got := calls.Load(); got != 1 {
				t.Fatalf("got %d pod requests, want 1 for a terminal phase", got)
			}
		})
	}
}

func TestWaitForPodTerminatedAllowsFailedContainer(t *testing.T) {
	c, _ := podWaitTestCluster(t, &corev1.Pod{Status: corev1.PodStatus{
		Phase: corev1.PodFailed,
		ContainerStatuses: []corev1.ContainerStatus{{State: corev1.ContainerState{
			Terminated: &corev1.ContainerStateTerminated{ExitCode: 1},
		}}},
	}})
	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
	defer cancel()
	if err := c.WaitForPod(ctx, "test", "example", "terminated"); err != nil {
		t.Fatalf("WaitForPod: %v", err)
	}
}

func TestWaitForPodCompletedContextDeadline(t *testing.T) {
	c, calls := podWaitTestCluster(t, &corev1.Pod{Status: corev1.PodStatus{Phase: corev1.PodPending}})
	ctx, cancel := context.WithTimeout(t.Context(), 100*time.Millisecond)
	defer cancel()
	if err := c.WaitForPod(ctx, "test", "example", "completed"); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("got error %v, want context deadline exceeded", err)
	}
	if calls.Load() == 0 {
		t.Fatal("expected at least one pod request")
	}
}

func TestWaitForPodCompletedAPIError(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusForbidden)
		if err := json.NewEncoder(w).Encode(metav1.Status{
			TypeMeta: metav1.TypeMeta{APIVersion: "v1", Kind: "Status"},
			Status:   metav1.StatusFailure,
			Reason:   metav1.StatusReasonForbidden,
			Code:     http.StatusForbidden,
		}); err != nil {
			t.Errorf("encode API error: %v", err)
		}
	}))
	t.Cleanup(server.Close)
	client, err := kubernetes.NewForConfig(&rest.Config{Host: server.URL})
	if err != nil {
		t.Fatalf("create Kubernetes client: %v", err)
	}
	c := &TestCluster{client: client}
	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
	defer cancel()
	if err := c.WaitForPod(ctx, "test", "example", "completed"); !apierrors.IsForbidden(err) {
		t.Fatalf("got error %v, want forbidden API error", err)
	}
}

// podWaitTestCluster serves successive pod observations through the real Kubernetes
// client. A nil pod represents a pod that has not been created yet.
func podWaitTestCluster(t *testing.T, pods ...*corev1.Pod) (*TestCluster, *atomic.Int32) {
	t.Helper()
	calls := &atomic.Int32{}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || r.URL.Path != "/api/v1/namespaces/test/pods" || r.URL.Query().Get("fieldSelector") != "metadata.name=example" {
			t.Errorf("unexpected request: %s %s", r.Method, r.URL)
			http.Error(w, "unexpected request", http.StatusBadRequest)
			return
		}
		index := min(int(calls.Add(1))-1, len(pods)-1)
		list := corev1.PodList{TypeMeta: metav1.TypeMeta{APIVersion: "v1", Kind: "PodList"}}
		if pods[index] != nil {
			pod := pods[index].DeepCopy()
			pod.Name = "example"
			pod.Namespace = "test"
			list.Items = []corev1.Pod{*pod}
		}
		w.Header().Set("Content-Type", "application/json")
		if err := json.NewEncoder(w).Encode(list); err != nil {
			t.Errorf("encode pod list: %v", err)
		}
	}))
	t.Cleanup(server.Close)
	client, err := kubernetes.NewForConfig(&rest.Config{Host: server.URL})
	if err != nil {
		t.Fatalf("create Kubernetes client: %v", err)
	}
	return &TestCluster{client: client}, calls
}
