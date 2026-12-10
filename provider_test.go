package sk8s_test

import (
	"context"
	"errors"
	"io"
	"os"
	"strings"
	"testing"

	"github.com/docker-hardened-images/sk8s"
	ociv1 "github.com/opencontainers/image-spec/specs-go/v1"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"k8s.io/client-go/kubernetes"
)

// stubExternalProvider verifies that a package outside sk8s can implement ClusterProvider
// without needing access to unexported sk8s internals.
type stubExternalProvider struct {
	client *kubernetes.Clientset
}

func (p *stubExternalProvider) GetProviderCluster(_ *testing.T, _ context.Context) (*kubernetes.Clientset, error) {
	return p.client, nil
}

func (p *stubExternalProvider) GetKubeConfig(_ context.Context) ([]byte, error) {
	return []byte("kubeconfig-data"), nil
}

func (p *stubExternalProvider) LoadImages(_ context.Context, _ ...string) error {
	return errors.New("loadImages not supported")
}

func (p *stubExternalProvider) LoadImagesWithPlatform(_ context.Context, _ []string, _ *ociv1.Platform) error {
	return errors.New("loadImagesWithPlatform not supported")
}

func (p *stubExternalProvider) Exec(_ context.Context, _ []string, _ ...sk8s.CustomizeExecOption) (int, io.Reader, error) {
	return 0, strings.NewReader("ok"), nil
}

func (p *stubExternalProvider) CopyFileToCluster(_ context.Context, _, _ string, _ int64) error {
	return errors.New("copyFileToCluster not supported")
}

func (p *stubExternalProvider) CopyFileFromCluster(_ context.Context, _ string) (io.ReadCloser, error) {
	return nil, errors.New("copyFileFromCluster not supported")
}

func TestExternalClusterProvider(t *testing.T) {
	ctx := context.Background()
	client := &kubernetes.Clientset{}
	provider := &stubExternalProvider{client: client}

	cluster, err := sk8s.GetClusterWithProvider(t, ctx, provider)
	require.NoError(t, err)
	assert.Same(t, provider, cluster.Provider())
	assert.Same(t, client, cluster.Client())

	// GetClusterWithProvider initializes TestCluster's temp dir so HelmSettings works.
	settings, err := cluster.HelmSettings(ctx)
	require.NoError(t, err)
	data, err := os.ReadFile(settings.KubeConfig)
	require.NoError(t, err)
	assert.Equal(t, "kubeconfig-data", string(data))

	code, r, err := cluster.Exec(ctx, []string{"echo", "hi"})
	require.NoError(t, err)
	assert.Equal(t, 0, code)
	out, err := io.ReadAll(r)
	require.NoError(t, err)
	assert.Equal(t, "ok", string(out))

	// Unsupported provider methods propagate errors cleanly.
	assert.Error(t, cluster.LoadImages(ctx, "example:latest"))
}
